package drop

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"syscall"
	"time"
)

// Only log validated numeric fields and a short correlation ID. Upload metadata,
// request headers and raw filesystem errors may contain private information.
type uploadLog struct {
	http.ResponseWriter
	start                  time.Time
	op, id, detail, result string
	status                 int
	verbose                bool
}

func (a *App) newUploadLog(w http.ResponseWriter, r *http.Request, op, id string) *uploadLog {
	if validID(id) {
		id = id[:8]
	} else {
		id = "-"
	}
	l := &uploadLog{ResponseWriter: w, start: time.Now(), op: op, id: id, verbose: a.cfg.UploadTrace}
	if l.verbose {
		l.detail = " peer=" + uploadPeer(r)
	}
	return l
}

func (l *uploadLog) WriteHeader(status int) {
	l.status = status
	l.ResponseWriter.WriteHeader(status)
}

func (l *uploadLog) finish() {
	// Normal transfers only need init and complete. Keep retries and errors visible.
	if !l.verbose && l.result == "stored" && l.status == http.StatusOK {
		return
	}
	if l.result == "" {
		switch {
		case l.status == 0:
			l.result = "interrupted"
		case l.status >= 400:
			l.result = "rejected"
		default:
			l.result = "ok"
		}
	}
	log.Printf("upload op=%s id=%s%s status=%d result=%s elapsed_ms=%d",
		l.op, l.id, l.detail, l.status, l.result, time.Since(l.start).Milliseconds())
}

func (l *uploadLog) beginChunk(index int, offset, size int64) {
	l.detail += fmt.Sprintf(" file=%d offset=%d bytes=%d", index, offset, size)
	if l.verbose {
		log.Printf("upload op=chunk id=%s%s result=receiving", l.id, l.detail)
	}
}

func (l *uploadLog) failure(result string, err error) {
	l.result = result
	l.detail += fmt.Sprintf(" error_type=%T", err)
	var errno syscall.Errno
	if errors.As(err, &errno) {
		l.detail += fmt.Sprintf(" errno=%d", errno)
	}
}
