package drop

import (
	"database/sql"
	"encoding/json"
	"errors"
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
	var u uploadSpec
	if !readJSON(w, r, &u, (maxTextBytes+maxFiles*1280)*6+4096) {
		return
	}
	if !u.validate(a.cfg.MaxBytes) {
		fail(w, http.StatusBadRequest, "文件信息无效，或该组文件超过容量限制")
		return
	}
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
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "chunk_size": maxChunkBytes})
}

func (a *App) putChunk(w http.ResponseWriter, r *http.Request) {
	id, path, ok := a.uploadPath(r)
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
	lock := a.uploadLock(id)
	lock.Lock()
	defer lock.Unlock()
	u, err := loadUpload(path)
	if err != nil {
		serverError(w, err)
		return
	}
	if idx >= len(u.Files) || offset >= u.Files[idx].Size {
		fail(w, http.StatusBadRequest, "分片超出文件范围")
		return
	}
	size := min(int64(maxChunkBytes), u.Files[idx].Size-offset)
	if r.ContentLength != size {
		fail(w, http.StatusBadRequest, "分片大小不匹配")
		return
	}
	part, err := os.OpenFile(filepath.Join(path, "parts", strconv.Itoa(idx)), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		serverError(w, err)
		return
	}
	defer part.Close()
	info, err := part.Stat()
	if err != nil {
		serverError(w, err)
		return
	}
	if info.Size() < offset {
		fail(w, http.StatusConflict, "前面的分片尚未上传")
		return
	}
	if info.Size() >= offset+size {
		if _, err := io.CopyN(io.Discard, r.Body, size); err != nil {
			fail(w, http.StatusBadRequest, "分片传输中断")
			return
		}
	} else {
		if _, err := part.Seek(offset, io.SeekStart); err != nil {
			serverError(w, err)
			return
		}
		_, err := io.CopyN(part, r.Body, size)
		if err == nil {
			err = part.Sync()
		}
		if err != nil {
			_ = part.Truncate(offset)
			// A short body is safe for the client to retry at the same offset.
			fail(w, http.StatusServiceUnavailable, "分片传输中断或暂时无法写入磁盘")
			return
		}
	}
	now := time.Now()
	if err := os.Chtimes(path, now, now); err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(offset+size, 10))
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) abortUpload(w http.ResponseWriter, r *http.Request) {
	id, path, ok := a.uploadPath(r)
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
	if !ok {
		fail(w, http.StatusNotFound, "上传任务不存在")
		return
	}
	lock := a.uploadLock(id)
	lock.Lock()
	defer lock.Unlock()

	m, err := a.db.message(id)
	if err == nil {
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
