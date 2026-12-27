package drop

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type fileSpec struct {
	Filename string `json:"filename"`
	MIMEType string `json:"mime_type"`
	Size     int64  `json:"size"`
}

type uploadSpec struct {
	draft
	Files []fileSpec `json:"files"`
}

func (u *uploadSpec) validate(maxBytes int64) bool {
	if !u.draft.validate() || len(u.Files) == 0 || len(u.Files) > maxFiles {
		return false
	}
	var size int64
	for _, f := range u.Files {
		if strings.TrimSpace(f.Filename) == "" || f.Filename == "." || f.Filename == ".." ||
			len(f.Filename) > 1024 || strings.ContainsAny(f.Filename, "/\\") ||
			strings.IndexFunc(f.Filename, unicode.IsControl) >= 0 ||
			len(f.MIMEType) > 255 || f.Size < 0 || f.Size > maxBytes-size {
			return false
		}
		size += f.Size
	}
	return true
}

func (u uploadSpec) bytes() int64 {
	var size int64
	for _, f := range u.Files {
		size += f.Size
	}
	return size
}

func loadUpload(path string) (uploadSpec, error) {
	var u uploadSpec
	raw, err := os.ReadFile(filepath.Join(path, "upload.json"))
	if err == nil {
		err = json.Unmarshal(raw, &u)
	}
	return u, err
}

func (a *App) uploadLock(id string) *sync.Mutex {
	firstByte, _ := strconv.ParseUint(id[:2], 16, 8)
	return &a.uploads[firstByte%uint64(len(a.uploads))]
}

func (a *App) uploadPath(r *http.Request) (string, string, bool) {
	id := r.PathValue("id")
	if !validID(id) {
		return "", "", false
	}
	return id, filepath.Join(a.cfg.DataDir, "tmp", id), true
}

func (a *App) removeStaging(path string) error {
	a.staging.Lock()
	defer a.staging.Unlock()
	return os.RemoveAll(path)
}

func (a *App) initUpload(w http.ResponseWriter, r *http.Request) {
	trace := a.newUploadLog(w, r, "init", "")
	defer trace.finish()
	w = trace
	var u uploadSpec
	if !readJSON(w, r, &u, (maxTextBytes+maxFiles*1280)*6+4096) {
		return
	}
	if !u.validate(a.cfg.MaxBytes) {
		fail(w, http.StatusBadRequest, "文件信息无效，或该组文件超过容量限制")
		return
	}
	trace.detail += fmt.Sprintf(" files=%d bytes=%d", len(u.Files), u.bytes())
	a.staging.Lock()
	defer a.staging.Unlock()
	root := filepath.Join(a.cfg.DataDir, "tmp")
	entries, err := os.ReadDir(root)
	if err != nil {
		serverError(w, err)
		return
	}
	remaining := a.cfg.MaxBytes - u.bytes()
	for _, entry := range entries {
		if !validID(entry.Name()) {
			continue
		}
		other, err := loadUpload(filepath.Join(root, entry.Name()))
		if err != nil {
			continue // Failed initializations and expired data are removed by the janitor.
		}
		if other.bytes() > remaining {
			fail(w, http.StatusServiceUnavailable, "其他上传正在使用暂存空间，请稍后重试")
			return
		}
		remaining -= other.bytes()
	}
	id := randomID()
	trace.id = id[:8]
	path := filepath.Join(root, id)
	if err := os.Mkdir(path, 0700); err != nil {
		serverError(w, err)
		return
	}
	raw, err := json.Marshal(u)
	if err == nil {
		err = os.Mkdir(filepath.Join(path, "parts"), 0700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(path, "upload.json"), raw, 0600)
	}
	if err != nil {
		_ = os.RemoveAll(path)
		serverError(w, err)
		return
	}
	reply := map[string]any{"id": id, "chunk_size": maxChunkBytes}
	if a.cfg.UploadTrace {
		reply["trace"] = true
	}
	writeJSON(w, http.StatusCreated, reply)
}

func (a *App) putChunk(w http.ResponseWriter, r *http.Request) {
	id, path, ok := a.uploadPath(r)
	trace := a.newUploadLog(w, r, "chunk", id)
	defer trace.finish()
	w = trace
	if !ok {
		fail(w, http.StatusNotFound, "上传任务不存在")
		return
	}
	idx, idxErr := strconv.Atoi(r.PathValue("file"))
	offset, offErr := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if idxErr != nil || offErr != nil || idx < 0 || offset < 0 || offset%maxChunkBytes != 0 {
		fail(w, http.StatusBadRequest, "分片位置无效")
		return
	}
	trace.beginChunk(idx, offset, r.ContentLength)
	// Release the upload lock before flushing so a lost reply cannot block a probe.
	committed := a.storeChunk(trace, r, id, path, idx, offset)
	if committed == 0 {
		return // An error response was already written.
	}
	body := []byte(fmt.Sprintf(`{"offset":%d}`, committed))
	w.Header().Set("Upload-Offset", strconv.FormatInt(committed, 10))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body); err != nil {
		trace.failure("response_failed", err)
		return
	}
	start := time.Now()
	err := http.NewResponseController(trace.ResponseWriter).Flush()
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		trace.failure("flush_failed", err)
	} else if err == nil && trace.verbose {
		trace.detail += fmt.Sprintf(" flush_us=%d", time.Since(start).Microseconds())
	}
}

func (a *App) storeChunk(w *uploadLog, r *http.Request, id, path string, idx int, offset int64) int64 {
	lock := a.uploadLock(id)
	lock.Lock()
	defer lock.Unlock()
	u, err := loadUpload(path)
	if err != nil {
		serverError(w, err)
		return 0
	}
	if idx >= len(u.Files) || offset >= u.Files[idx].Size {
		fail(w, http.StatusBadRequest, "分片超出文件范围")
		return 0
	}
	size := min(int64(maxChunkBytes), u.Files[idx].Size-offset)
	if r.ContentLength != size {
		w.result = "size_mismatch"
		fail(w, http.StatusBadRequest, "分片大小不匹配")
		return 0
	}
	part, err := os.OpenFile(filepath.Join(path, "parts", strconv.Itoa(idx)), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		serverError(w, err)
		return 0
	}
	defer part.Close()
	info, err := part.Stat()
	if err != nil {
		serverError(w, err)
		return 0
	}
	if info.Size() < offset {
		w.result = "offset_gap"
		fail(w, http.StatusConflict, "前面的分片尚未上传")
		return 0
	}
	if info.Size() >= offset+size {
		if _, err := io.CopyN(io.Discard, r.Body, size); err != nil {
			w.failure("duplicate_interrupted", err)
			fail(w, http.StatusServiceUnavailable, "分片传输中断")
			return 0
		}
		// Reconfirm durability even if this is a retry after a process restart.
		if err := part.Sync(); err != nil {
			w.failure("sync_failed", err)
			fail(w, http.StatusServiceUnavailable, "文件暂时无法写入磁盘")
			return 0
		}
		w.result = "duplicate"
	} else {
		if _, err := part.Seek(offset, io.SeekStart); err != nil {
			serverError(w, err)
			return 0
		}
		n, err := io.CopyN(part, r.Body, size)
		w.detail += fmt.Sprintf(" received=%d", n)
		failure := "copy_failed"
		if err == nil {
			start := time.Now()
			err = part.Sync()
			if w.verbose {
				w.detail += fmt.Sprintf(" sync_ms=%d", time.Since(start).Milliseconds())
			}
			failure = "sync_failed"
		}
		if err != nil {
			w.failure(failure, err)
			_ = part.Truncate(offset)
			// A short body is safe for the client to retry at the same offset.
			fail(w, http.StatusServiceUnavailable, "分片传输中断或暂时无法写入磁盘")
			return 0
		}
		w.result = "stored"
	}
	now := time.Now()
	if err := os.Chtimes(path, now, now); err != nil {
		serverError(w, err)
		return 0
	}
	return max(info.Size(), offset+size)
}

func (a *App) uploadProgress(w http.ResponseWriter, r *http.Request) {
	id, path, ok := a.uploadPath(r)
	trace := a.newUploadLog(w, r, "progress", id)
	defer trace.finish()
	if !ok {
		fail(trace, http.StatusNotFound, "上传任务不存在")
		return
	}
	lock := a.uploadLock(id)
	lock.Lock()
	defer lock.Unlock()
	u, err := loadUpload(path)
	if err != nil {
		serverError(trace, err)
		return
	}
	idx, err := strconv.Atoi(r.PathValue("file"))
	if err != nil || idx < 0 || idx >= len(u.Files) {
		fail(trace, http.StatusBadRequest, "文件序号无效")
		return
	}
	total := u.Files[idx].Size
	var offset int64
	// PUTs are contiguous and serialized. Re-sync on this exceptional path and
	// exclude any partial chunk left by an interrupted process.
	part, err := os.OpenFile(filepath.Join(path, "parts", strconv.Itoa(idx)), os.O_RDWR, 0)
	if err == nil {
		defer part.Close()
		if err := part.Sync(); err != nil {
			serverError(trace, err)
			return
		}
		info, err := part.Stat()
		if err != nil {
			serverError(trace, err)
			return
		}
		offset = info.Size()
		if offset > total {
			fail(trace, http.StatusConflict, "文件分片大小异常")
			return
		}
		if offset != total {
			offset -= offset % maxChunkBytes
		}
	} else if !os.IsNotExist(err) {
		serverError(trace, err)
		return
	}
	trace.detail += fmt.Sprintf(" file=%d offset=%d total=%d", idx, offset, total)
	writeJSON(trace, http.StatusOK, map[string]int64{"offset": offset, "total": total})
}

func (a *App) abortUpload(w http.ResponseWriter, r *http.Request) {
	id, path, ok := a.uploadPath(r)
	trace := a.newUploadLog(w, r, "abort", id)
	defer trace.finish()
	w = trace
	if !ok {
		fail(w, http.StatusNotFound, "上传任务不存在")
		return
	}
	lock := a.uploadLock(id)
	lock.Lock()
	defer lock.Unlock()
	if err := a.removeStaging(path); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) completeUpload(w http.ResponseWriter, r *http.Request) {
	id, path, ok := a.uploadPath(r)
	trace := a.newUploadLog(w, r, "complete", id)
	defer trace.finish()
	w = trace
	if !ok {
		fail(w, http.StatusNotFound, "上传任务不存在")
		return
	}
	lock := a.uploadLock(id)
	lock.Lock()
	defer lock.Unlock()

	m, err := a.db.message(id)
	if err == nil {
		trace.result = "duplicate"
		writeJSON(w, http.StatusOK, m)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	u, err := loadUpload(path)
	if err != nil {
		serverError(w, err)
		return
	}
	parts := filepath.Join(path, "parts")
	for i, spec := range u.Files {
		part := filepath.Join(parts, strconv.Itoa(i))
		if spec.Size == 0 {
			f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				serverError(w, err)
				return
			}
			f.Close()
		}
		info, err := os.Stat(part)
		if os.IsNotExist(err) || (err == nil && info.Size() != spec.Size) {
			fail(w, http.StatusConflict, "文件分片尚未传完")
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
	}
	m = Message{ID: id, SenderName: u.SenderName, Content: u.Content}
	thumbs := filepath.Join(path, "thumbs")
	if err := os.MkdirAll(thumbs, 0700); err != nil {
		serverError(w, err)
		return
	}
	images := 0
	for i, spec := range u.Files {
		if r.Context().Err() != nil {
			return
		}
		name := strconv.Itoa(i)
		file := filepath.Join(parts, name)
		mediaType, err := detectMIME(file, spec)
		if err != nil {
			serverError(w, err)
			return
		}
		attachment := Attachment{ID: randomID(), Filename: spec.Filename,
			MIMEType: mediaType, Size: spec.Size, StoragePath: filepath.ToSlash(filepath.Join("uploads", id, name))}
		if strings.HasPrefix(attachment.MIMEType, "image/") {
			images++
			width, height, ok := makeThumbnail(file, filepath.Join(thumbs, name+".jpg"))
			attachment.Width, attachment.Height = width, height
			if ok {
				attachment.ThumbPath = filepath.ToSlash(filepath.Join("thumbs", id, name+".jpg"))
			}
		}
		m.Attachments = append(m.Attachments, attachment)
	}
	m.Kind = "mixed"
	switch {
	case strings.TrimSpace(m.Content) != "":
	case images == len(u.Files):
		m.Kind = "image"
	case images == 0:
		m.Kind = "file"
	}
	a.mutations.Lock()
	defer a.mutations.Unlock()
	var pinnedBytes int64
	if err := a.db.QueryRow(`SELECT coalesce(sum(a.size),0) FROM attachments a
		JOIN messages m ON m.id=a.message_id WHERE m.pinned=1`).Scan(&pinnedBytes); err != nil {
		serverError(w, err)
		return
	}
	if u.bytes() > a.cfg.MaxBytes-pinnedBytes {
		fail(w, http.StatusConflict, "置顶文件占用的空间过多，无法保存这组文件")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	m.CreatedAt = time.Now().UTC().Truncate(time.Millisecond)
	if err := a.commitUpload(m, parts, thumbs); err != nil {
		serverError(w, err)
		return
	}
	if err := a.removeStaging(path); err != nil {
		// The committed message still makes retries idempotent.
		_ = os.Chtimes(path, time.Time{}, time.Now().Add(-uploadLifetime))
	}
	a.hub.publish(event{Type: "message.created", Message: &m})
	a.broadcastStorage()
	a.requestCleanup()
	writeJSON(w, http.StatusCreated, m)
}

func (a *App) commitUpload(m Message, parts, thumbs string) error {
	filesDestination := filepath.Join(a.cfg.DataDir, "uploads", m.ID)
	thumbDestination := filepath.Join(a.cfg.DataDir, "thumbs", m.ID)
	if err := os.Rename(parts, filesDestination); err != nil {
		return err
	}
	if err := os.Rename(thumbs, thumbDestination); err != nil {
		return errors.Join(err, os.Rename(filesDestination, parts))
	}
	if err := a.db.insert(m); err != nil {
		return errors.Join(err, os.Rename(filesDestination, parts), os.Rename(thumbDestination, thumbs))
	}
	return nil
}
