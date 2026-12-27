package drop

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

type App struct {
	cfg         Config
	db          store
	hub         *hub
	token       string
	mutations   sync.Mutex
	staging     sync.Mutex
	uploads     [64]sync.Mutex
	cleanup     chan struct{}
	janitorDone chan struct{}
}

func Open(cfg Config) (*App, error) {
	for _, name := range []string{"uploads", "thumbs", "tmp"} {
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, name), 0700); err != nil {
			return nil, err
		}
	}
	db, err := openStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	a := &App{cfg: cfg, db: db, hub: newHub(), token: randomID() + randomID(),
		cleanup: make(chan struct{}, 1), janitorDone: make(chan struct{})}
	if err := a.sweepOrphans(); err != nil {
		a.Close()
		return nil, err
	}
	if err := a.clean(time.Now()); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *App) Close() {
	close(a.janitorDone)
	a.hub.close()
	_ = a.db.Close()
}

func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validID(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}

func (a *App) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/info", a.info)
	api.HandleFunc("GET /api/messages", a.listMessages)
	api.HandleFunc("POST /api/messages", a.createText)
	api.HandleFunc("PATCH /api/messages/{id}", a.pinMessage)
	api.HandleFunc("DELETE /api/messages/{id}", a.deleteMessage)
	api.HandleFunc("GET /api/messages/{id}/zip", a.serveZip)
	api.HandleFunc("GET /api/attachments/{id}", a.serveAttachment)
	api.HandleFunc("POST /api/uploads/init", a.initUpload)
	api.HandleFunc("PUT /api/uploads/{id}/chunk/{file}", a.putChunk)
	api.HandleFunc("GET /api/uploads/{id}/progress/{file}", a.uploadProgress)
	api.HandleFunc("POST /api/uploads/{id}/complete", a.completeUpload)
	api.HandleFunc("DELETE /api/uploads/{id}/abort", a.abortUpload)
	api.HandleFunc("GET /api/ws", a.hub.serve)
	if a.cfg.UploadTrace {
		api.HandleFunc("POST /api/debug/upload-trace", uploadTrace)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth", a.login)
	mux.Handle("/api/", a.authorize(api))
	mux.Handle("/", http.FileServer(http.Dir(a.cfg.WebDir)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if a.cfg.UploadTrace || strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
				fail(w, http.StatusForbidden, "请求来源不匹配")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return err == nil && u.Scheme == scheme && strings.EqualFold(u.Host, r.Host)
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PIN string `json:"pin"`
	}
	if !readJSON(w, r, &body, 4096) {
		return
	}
	got, want := sha256.Sum256([]byte(body.PIN)), sha256.Sum256([]byte(a.cfg.AccessPIN))
	if a.cfg.AccessPIN != "" && subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		fail(w, http.StatusUnauthorized, "访问 PIN 不正确")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "lan_drop_session", Value: a.token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: 30 * 86400,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.AccessPIN != "" {
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if cookie, err := r.Cookie("lan_drop_session"); err == nil && token == "" {
				token = cookie.Value
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(a.token)) != 1 {
				fail(w, http.StatusUnauthorized, "请输入访问 PIN")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := d.Decode(dst); err != nil {
		fail(w, http.StatusBadRequest, "请求内容无效或过大")
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "请求内容无效")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func serverError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
		fail(w, http.StatusNotFound, "内容已删除或不存在")
		return
	}
	if upload, ok := w.(*uploadLog); ok {
		upload.failure("server_error", err)
	} else {
		log.Print(err)
	}
	fail(w, http.StatusInternalServerError, "服务器无法处理请求")
}

type storageInfo struct {
	UsedBytes     int64 `json:"used_bytes"`
	MaxBytes      int64 `json:"max_bytes"`
	RetentionDays int   `json:"retention_days"`
}

func (a *App) storageInfo() (storageInfo, error) {
	used, err := a.db.usedBytes()
	return storageInfo{used, a.cfg.MaxBytes, a.cfg.RetentionDays}, err
}

func (a *App) info(w http.ResponseWriter, r *http.Request) {
	storage, err := a.storageInfo()
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		storageInfo
		LANURL string `json:"lan_url"`
		Online int    `json:"online_count"`
	}{
		storageInfo: storage,
		LANURL:      "http://" + net.JoinHostPort(a.cfg.LANHost, a.cfg.Port),
		Online:      a.hub.count(),
	})
}

type draft struct {
	Content    string `json:"content"`
	SenderName string `json:"sender_name"`
}

func (d *draft) validate() bool {
	d.SenderName = strings.TrimSpace(d.SenderName)
	if d.SenderName == "" {
		d.SenderName = "设备"
	}
	return len(d.Content) <= maxTextBytes && len([]rune(d.SenderName)) <= 40 &&
		strings.IndexFunc(d.SenderName, unicode.IsControl) == -1
}

func (a *App) listMessages(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("kind")
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	switch filter {
	case "", "all", "text", "image", "file", "pinned":
	default:
		fail(w, http.StatusBadRequest, "筛选类型无效")
		return
	}
	messages, err := a.db.list(filter, keyword)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, messages)
}

func (a *App) createText(w http.ResponseWriter, r *http.Request) {
	var d draft
	if !readJSON(w, r, &d, maxTextBytes*6+4096) {
		return
	}
	if !d.validate() || strings.TrimSpace(d.Content) == "" {
		fail(w, http.StatusBadRequest, "文字为空、过长或设备名无效")
		return
	}
	m := Message{ID: randomID(), Kind: "text", Content: d.Content, SenderName: d.SenderName,
		CreatedAt: time.Now().UTC().Truncate(time.Millisecond), Attachments: []Attachment{}}
	a.mutations.Lock()
	defer a.mutations.Unlock()
	if err := a.db.insert(m); err != nil {
		serverError(w, err)
		return
	}
	a.hub.publish(event{Type: "message.created", Message: &m})
	writeJSON(w, http.StatusCreated, m)
}

func (a *App) pinMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pinned *bool `json:"pinned"`
	}
	if !readJSON(w, r, &body, 64) {
		return
	}
	if body.Pinned == nil {
		fail(w, http.StatusBadRequest, "缺少置顶状态")
		return
	}
	a.mutations.Lock()
	defer a.mutations.Unlock()
	id := r.PathValue("id")
	if _, err := a.db.Exec("UPDATE messages SET pinned=? WHERE id=?", *body.Pinned, id); err != nil {
		serverError(w, err)
		return
	}
	m, err := a.db.message(id)
	if err != nil {
		serverError(w, err)
		return
	}
	a.hub.publish(event{Type: "message.updated", Message: &m})
	if !m.Pinned {
		a.requestCleanup()
	}
	writeJSON(w, http.StatusOK, m)
}

func (a *App) deleteMessage(w http.ResponseWriter, r *http.Request) {
	a.mutations.Lock()
	defer a.mutations.Unlock()
	if err := a.removeMessage(r.PathValue("id")); err != nil {
		serverError(w, err)
		return
	}
	a.broadcastStorage()
	w.WriteHeader(http.StatusNoContent)
}

// The caller holds mutations. Open download handles survive unlinking.
func (a *App) removeMessage(id string) error {
	result, err := a.db.Exec("DELETE FROM messages WHERE id=?", id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	a.hub.publish(event{Type: "message.deleted", ID: id})
	var removeErr error
	for _, folder := range []string{"uploads", "thumbs"} {
		removeErr = errors.Join(removeErr, os.RemoveAll(filepath.Join(a.cfg.DataDir, folder, id)))
	}
	return removeErr
}

func (a *App) broadcastStorage() {
	info, err := a.storageInfo()
	if err != nil {
		log.Print(err)
		return
	}
	a.hub.publish(event{Type: "storage.updated", Storage: &info})
}

func (a *App) requestCleanup() {
	select {
	case a.cleanup <- struct{}{}:
	default:
	}
}

func (a *App) RunJanitor(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.janitorDone:
			return
		case <-ticker.C:
		case <-a.cleanup:
		}
		if err := a.clean(time.Now()); err != nil {
			log.Printf("cleanup: %v", err)
		}
	}
}
