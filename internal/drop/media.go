package drop

import (
	"archive/zip"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func detectMIME(path string, spec fileSpec) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	var header [512]byte
	n, err := io.ReadFull(file, header[:])
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	detected := http.DetectContentType(header[:n])
	ext := strings.ToLower(filepath.Ext(spec.Filename))
	switch ext {
	case ".heic", ".heif", ".avif", ".mov":
		if n >= 12 && string(header[4:8]) == "ftyp" {
			switch ext {
			case ".heic":
				return "image/heic", nil
			case ".heif":
				return "image/heif", nil
			case ".avif":
				return "image/avif", nil
			case ".mov":
				return "video/quicktime", nil
			}
		}
		if ext == ".mov" && n >= 8 && (string(header[4:8]) == "moov" || string(header[4:8]) == "mdat") {
			return "video/quicktime", nil
		}
	case ".svg":
		return "image/svg+xml", nil
	}
	if detected == "application/octet-stream" {
		if mediaType, _, err := mime.ParseMediaType(spec.MIMEType); err == nil &&
			!inlineMedia(mediaType) && !strings.HasPrefix(mediaType, "image/") {
			return mediaType, nil
		}
	}
	return detected, nil
}

func makeThumbnail(source, destination string) (int, int, bool) {
	file, err := os.Open(source)
	if err != nil {
		return 0, 0, false
	}
	defer file.Close()
	cfg, _, err := image.DecodeConfig(file)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	if cfg.Width > 12000 || cfg.Height > 12000 || int64(cfg.Width)*int64(cfg.Height) > 25_000_000 {
		return cfg.Width, cfg.Height, false
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return cfg.Width, cfg.Height, false
	}
	original, _, err := image.Decode(file)
	if err != nil {
		return cfg.Width, cfg.Height, false
	}
	w, h := cfg.Width, cfg.Height
	const maxSide = 480
	if longest := max(w, h); longest > maxSide {
		w, h = max(1, maxSide*w/longest), max(1, maxSide*h/longest)
	}
	thumb := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(thumb, thumb.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(thumb, thumb.Bounds(), original, original.Bounds(), draw.Over, nil)
	output, err := os.Create(destination)
	if err != nil {
		return cfg.Width, cfg.Height, false
	}
	encodeErr := jpeg.Encode(output, thumb, &jpeg.Options{Quality: 78})
	closeErr := output.Close()
	if encodeErr != nil || closeErr != nil {
		_ = os.Remove(destination)
		return cfg.Width, cfg.Height, false
	}
	return cfg.Width, cfg.Height, true
}

func inlineMedia(mediaType string) bool {
	switch mediaType {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp", "image/x-icon",
		"image/avif", "image/heic", "image/heif", "video/mp4", "video/webm", "video/quicktime", "application/pdf":
		return true
	}
	return false
}

func disposition(mode, filename string) string {
	var fallback, utf8Name strings.Builder
	for _, c := range filename {
		if c >= 0x20 && c < 0x7f && c != '%' {
			fallback.WriteRune(c)
		} else {
			fallback.WriteByte('_')
		}
	}
	for i := range len(filename) {
		c := filename[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.ContainsRune("!#$&+-.^_`|~", rune(c)) {
			utf8Name.WriteByte(c)
		} else {
			fmt.Fprintf(&utf8Name, "%%%02X", c)
		}
	}
	return mime.FormatMediaType(mode, map[string]string{"filename": fallback.String()}) +
		"; filename*=UTF-8''" + utf8Name.String()
}

func (a *App) serveAttachment(w http.ResponseWriter, r *http.Request) {
	a.mutations.Lock()
	item, err := a.db.attachment(r.PathValue("id"))
	if err != nil {
		a.mutations.Unlock()
		serverError(w, err)
		return
	}
	path, mediaType := item.StoragePath, item.MIMEType
	if r.URL.Query().Get("thumb") == "1" && item.ThumbPath != "" {
		path, mediaType = item.ThumbPath, "image/jpeg"
	}
	file, err := os.Open(filepath.Join(a.cfg.DataDir, path))
	a.mutations.Unlock()
	if err != nil {
		serverError(w, err)
		return
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil {
		serverError(w, err)
		return
	}
	mode := "inline"
	if r.URL.Query().Get("download") == "1" || !inlineMedia(mediaType) {
		mode = "attachment"
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", disposition(mode, item.Filename))
	http.ServeContent(w, r, item.Filename, fi.ModTime(), file)
}

func (a *App) serveZip(w http.ResponseWriter, r *http.Request) {
	a.mutations.Lock()
	m, err := a.db.message(r.PathValue("id"))
	if err != nil {
		a.mutations.Unlock()
		serverError(w, err)
		return
	}
	if len(m.Attachments) == 0 {
		a.mutations.Unlock()
		fail(w, http.StatusNotFound, "这条消息没有附件")
		return
	}
	files := make([]*os.File, 0, len(m.Attachments))
	defer func() {
		for _, file := range files {
			file.Close()
		}
	}()
	for _, item := range m.Attachments {
		file, err := os.Open(filepath.Join(a.cfg.DataDir, item.StoragePath))
		if err != nil {
			a.mutations.Unlock()
			serverError(w, err)
			return
		}
		files = append(files, file)
	}
	a.mutations.Unlock()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", disposition("attachment", "lan-drop-"+m.ID[:8]+".zip"))
	if r.Method == http.MethodHead {
		return
	}
	writer := zip.NewWriter(w)
	names := make(map[string]bool)
	for i, item := range m.Attachments {
		name := item.Filename
		ext := filepath.Ext(name)
		for suffix := 2; names[strings.ToLower(name)]; suffix++ {
			name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(item.Filename, ext), suffix, ext)
		}
		names[strings.ToLower(name)] = true
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: m.CreatedAt})
		if err == nil {
			_, err = io.Copy(entry, files[i])
		}
		if err != nil {
			log.Printf("stream zip %s: %v", m.ID, err)
			panic(http.ErrAbortHandler)
		}
	}
	if err := writer.Close(); err != nil {
		log.Printf("close zip %s: %v", m.ID, err)
		panic(http.ErrAbortHandler)
	}
}
