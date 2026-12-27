package drop

import (
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"
)

// RemoteAddr is the immediate TCP peer, which may be Docker's gateway.
// Keep private IPv4 addresses for LAN diagnostics, never ports or forwarding headers.
func uploadPeer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if err == nil && ip.To4() != nil && (ip.IsPrivate() || ip.IsLoopback()) {
		return ip.String()
	}
	return "redacted"
}

func clientFamily(r *http.Request) string {
	for _, family := range []string{"iPhone", "iPad", "Android", "Macintosh", "Windows"} {
		if strings.Contains(r.UserAgent(), family) {
			return family
		}
	}
	return "other"
}

var tracePhases = []string{
	"upload_start", "chunk_read_start", "chunk_read_done", "chunk_read_timeout", "chunk_read_error",
	"chunk_xhr_open_send", "chunk_xhr_upload_progress_end", "chunk_xhr_headers_received", "chunk_xhr_onload",
	"chunk_xhr_loading", "fast_confirm",
	"chunk_xhr_error", "chunk_xhr_timeout", "chunk_xhr_abort", "chunk_xhr_loadend",
	"progress_start", "progress_done", "progress_error", "visibilitychange", "pagehide",
	"retry", "complete_start", "complete_done", "upload_failed", "upload_cancelled",
}

func uploadTrace(w http.ResponseWriter, r *http.Request) {
	var e struct {
		UploadID, Phase, Detail, VisibilityState, Mime                           string
		Version, Seq, FileIndex, ChunkIndex, Chunks, Attempt, Status, ReadyState int
		Offset, ElapsedMs, DurationMs, Ack, Bytes, ResponseLength                int64
	}
	if !readJSON(w, r, &e, 1024) {
		return
	}
	_, err := hex.DecodeString(e.UploadID)
	if len(e.UploadID) != 8 || err != nil || e.Seq < 1 || !slices.Contains(tracePhases, e.Phase) ||
		!slices.Contains([]string{"visible", "hidden", "prerender"}, e.VisibilityState) ||
		!slices.Contains([]string{"", "read", "send", "confirm", "cancel", "network", "offset", "http", "save", "timeout", "abort"}, e.Detail) {
		fail(w, http.StatusBadRequest, "诊断事件无效")
		return
	}
	if !slices.Contains([]string{"video/quicktime", "video/mp4", "video/webm", "image/jpeg", "image/png", "image/heic", "application/pdf", "multiple"}, e.Mime) {
		e.Mime = "other"
	}
	log.Printf("upload_trace id=%s peer=%s ua=%s v=%d seq=%d phase=%s elapsed_ms=%d duration_ms=%d visibility=%s file=%d chunk=%d offset=%d attempt=%d status=%d ack=%d bytes=%d mime=%s chunks=%d detail=%s ready_state=%d response_length=%d",
		e.UploadID, uploadPeer(r), clientFamily(r), e.Version, e.Seq, e.Phase, e.ElapsedMs, e.DurationMs, e.VisibilityState,
		e.FileIndex, e.ChunkIndex, e.Offset, e.Attempt, e.Status, e.Ack, e.Bytes, e.Mime, e.Chunks, e.Detail, e.ReadyState, e.ResponseLength)
	w.WriteHeader(http.StatusNoContent)
}
