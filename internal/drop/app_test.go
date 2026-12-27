package drop

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func testApp(t *testing.T, pin string) *App {
	t.Helper()
	a, err := Open(Config{DataDir: t.TempDir(), Port: "8090", LANHost: "192.168.3.7",
		RetentionDays: DefaultRetentionDays, MaxBytes: DefaultMaxBytes, AccessPIN: pin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func call(t *testing.T, h http.Handler, method, url string, body []byte, headers map[string]string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, url, bytes.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, url, w.Code, status, w.Body.String())
	}
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func encode(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func initTestUpload(t *testing.T, h http.Handler, u uploadSpec) string {
	t.Helper()
	res := decode[struct {
		ID   string `json:"id"`
		Size int    `json:"chunk_size"`
	}](t, call(t, h, "POST", "/api/uploads/init", encode(t, u), nil, http.StatusCreated))
	if !validID(res.ID) || res.Size != 1_835_008 {
		t.Fatalf("invalid init response: %+v", res)
	}
	return "/api/uploads/" + res.ID
}

func putTestChunk(t *testing.T, h http.Handler, path string, file, offset int, b []byte, status int) {
	t.Helper()
	w := call(t, h, "PUT", path+"/chunk/"+strconv.Itoa(file), b,
		map[string]string{"Upload-Offset": strconv.Itoa(offset)}, status)
	if status == http.StatusOK {
		want := offset + len(b)
		if w.Header().Get("Upload-Offset") != strconv.Itoa(want) || !w.Flushed ||
			w.Header().Get("Connection") != "" ||
			w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) ||
			w.Header().Get("Content-Type") != "application/json" ||
			decode[struct{ Offset int }](t, w).Offset != want {
			t.Fatalf("wrong chunk response: %v %s", w.Header(), w.Body)
		}
	}
}

func uploadFixture(t *testing.T, h http.Handler, caption string, names []string, bodies [][]byte) Message {
	t.Helper()
	u := uploadSpec{draft: draft{Content: caption, SenderName: "iPhone"}}
	for i, name := range names {
		u.Files = append(u.Files, fileSpec{Filename: name, Size: int64(len(bodies[i]))})
	}
	path := initTestUpload(t, h, u)
	for i, body := range bodies {
		for offset := 0; offset < len(body); offset += maxChunkBytes {
			putTestChunk(t, h, path, i, offset, body[offset:min(offset+maxChunkBytes, len(body))], http.StatusOK)
		}
	}
	return decode[Message](t, call(t, h, "POST", path+"/complete", nil, nil, http.StatusCreated))
}

func pngFixture(t *testing.T) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 800, 800, 1200))
	picture.Set(20, 820, color.RGBA{R: 200, A: 255})
	var output bytes.Buffer
	if err := png.Encode(&output, picture); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestMessagesCRUDSearchAndPin(t *testing.T) {
	a := testApp(t, "")
	h := a.Handler()
	info := decode[struct {
		storageInfo
		URL string `json:"lan_url"`
	}](t, call(t, h, "GET", "/api/info", nil, nil, 200))
	if info.URL != "http://192.168.3.7:8090" || info.MaxBytes != 21474836480 || info.RetentionDays != 7 {
		t.Fatalf("invalid info: %+v", info)
	}
	txt := decode[Message](t, call(t, h, "POST", "/api/messages",
		encode(t, draft{Content: "文字 Hello 100%", SenderName: " Mac "}), nil, 201))
	if txt.Kind != "text" || txt.SenderName != "Mac" || txt.Attachments == nil || txt.CreatedAt.IsZero() {
		t.Fatalf("invalid text: %+v", txt)
	}
	pic := pngFixture(t)
	group := uploadFixture(t, h, "出游", []string{"截图.png", "清单 Notes.txt"}, [][]byte{pic, []byte("abc")})
	if group.Kind != "mixed" || len(group.Attachments) != 2 {
		t.Fatalf("invalid grouped message: %+v", group)
	}
	for _, test := range []struct {
		query string
		id    string
	}{
		{"kind=text", txt.ID}, {"q=hello", txt.ID}, {"q=%25", txt.ID},
		{"kind=image", group.ID}, {"kind=file&q=notes", group.ID}, {"q=清单", group.ID},
	} {
		records := decode[[]Message](t, call(t, h, "GET", "/api/messages?"+test.query, nil, nil, 200))
		if len(records) != 1 || records[0].ID != test.id {
			t.Fatalf("filter %q: %+v", test.query, records)
		}
		if test.id == group.ID && len(records[0].Attachments) != 2 {
			t.Fatal("search dropped unrelated attachments in the matching message")
		}
	}
	msgURL := "/api/messages/" + group.ID
	pinned := decode[Message](t, call(t, h, "PATCH", msgURL, []byte(`{"pinned":true}`), nil, 200))
	if !pinned.Pinned || len(decode[[]Message](t, call(t, h, "GET", "/api/messages?kind=pinned", nil, nil, 200))) != 1 {
		t.Fatal("pin missing")
	}
	unpinned := decode[Message](t, call(t, h, "PATCH", msgURL, []byte(`{"pinned":false}`), nil, 200))
	if unpinned.Pinned {
		t.Fatal("still pinned")
	}
	call(t, h, "PATCH", msgURL, []byte(`{}`), nil, 400)
	call(t, h, "DELETE", msgURL, nil, nil, 204)
	call(t, h, "DELETE", msgURL, nil, nil, 404)
	for _, item := range group.Attachments {
		call(t, h, "GET", "/api/attachments/"+item.ID, nil, nil, 404)
		for _, path := range []string{item.StoragePath, item.ThumbPath} {
			if path != "" {
				if _, err := os.Stat(filepath.Join(a.cfg.DataDir, path)); !os.IsNotExist(err) {
					t.Fatalf("disk asset remains: %s: %v", path, err)
				}
			}
		}
	}
}

func TestChunkRetryCompleteAbortAndRange(t *testing.T) {
	a := testApp(t, "")
	h := a.Handler()
	spec := uploadSpec{Files: []fileSpec{{Filename: "示例 文件💾.bin", Size: maxChunkBytes + 5}, {Filename: "空文件.txt"}}}
	path := initTestUpload(t, h, spec)
	call(t, h, "POST", path+"/complete", nil, nil, 409)
	putTestChunk(t, h, path, 0, maxChunkBytes, []byte("12345"), 409)
	putTestChunk(t, h, path, 0, 0, []byte("short"), 400)
	prefix := bytes.Repeat([]byte("x"), maxChunkBytes)
	putTestChunk(t, h, path, 0, 0, prefix, 200)
	putTestChunk(t, h, path, 0, 0, prefix, 200)
	putTestChunk(t, h, path, 0, maxChunkBytes, []byte("12345"), 200)
	result := decode[Message](t, call(t, h, "POST", path+"/complete", nil, nil, 201))
	retry := decode[Message](t, call(t, h, "POST", path+"/complete", nil, nil, 200))
	if len(result.Attachments) != 2 || result.ID != retry.ID || result.Attachments[0].ID != retry.Attachments[0].ID {
		t.Fatalf("complete retry changed the result: %+v %+v", result, retry)
	}
	item := result.Attachments[0]
	res := call(t, h, "GET", "/api/attachments/"+item.ID+"?download=1", nil,
		map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", maxChunkBytes-2, maxChunkBytes+2)}, 206)
	if res.Body.String() != "xx123" || res.Header().Get("Accept-Ranges") != "bytes" ||
		res.Header().Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", maxChunkBytes-2, maxChunkBytes+2, item.Size) {
		t.Fatalf("wrong ranged download: %q %+v", res.Body, res.Header())
	}
	disposition := res.Header().Get("Content-Disposition")
	mode, params, err := mime.ParseMediaType(disposition)
	if err != nil || mode != "attachment" || params["filename"] != spec.Files[0].Filename ||
		!strings.Contains(disposition, "filename*=UTF-8''") {
		t.Fatalf("invalid UTF-8 disposition %q: %v", disposition, err)
	}
	aborted := initTestUpload(t, h, uploadSpec{Files: []fileSpec{{Filename: "abort.bin", Size: 3}}})
	putTestChunk(t, h, aborted, 0, 0, []byte("abc"), 200)
	call(t, h, "DELETE", aborted+"/abort", nil, nil, 204)
	call(t, h, "DELETE", aborted+"/abort", nil, nil, 204)
	call(t, h, "POST", aborted+"/complete", nil, nil, 404)
	entries, err := os.ReadDir(filepath.Join(a.cfg.DataDir, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging remains: %v %v", entries, err)
	}
}

func TestInterruptedChunkRetryAndPrivateLogs(t *testing.T) {
	a := testApp(t, "")
	a.cfg.UploadTrace = true
	h := a.Handler()
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	spec := uploadSpec{draft: draft{SenderName: "private-device", Content: "private-message"},
		Files: []fileSpec{{Filename: "private-video.mov", Size: 5}}}
	path := initTestUpload(t, h, spec)
	req := httptest.NewRequest("PUT", path+"/chunk/0", strings.NewReader("abc"))
	req.Header.Set("Upload-Offset", "0")
	req.Header.Set("Authorization", "Bearer private-token")
	req.ContentLength = 5
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Upload-Offset") != "" {
		t.Fatalf("short body returned %d", w.Code)
	}
	if decode[struct{ Offset int }](t, call(t, h, "GET", path+"/progress/0", nil, nil, 200)).Offset != 0 {
		t.Fatal("partial chunk reported as committed")
	}
	putTestChunk(t, h, path, 0, 0, []byte("12345"), 200)
	putTestChunk(t, h, path, 0, 0, []byte("12345"), 200)
	msg := decode[Message](t, call(t, h, "POST", path+"/complete", nil, nil, 201))
	res := call(t, h, "GET", "/api/attachments/"+msg.Attachments[0].ID+"?download=1", nil, nil, 200)
	if res.Body.String() != "12345" {
		t.Fatal("incorrect data after retry")
	}
	for _, field := range []string{"op=init", "op=chunk id=" + msg.ID[:8], "result=receiving",
		"received=3 error_type=", "status=503 result=copy_failed", "sync_ms=", "status=200 result=stored",
		"flush_us=", "result=duplicate", "op=complete", "elapsed_ms="} {
		if !strings.Contains(logs.String(), field) {
			t.Errorf("missing %q in upload logs", field)
		}
	}
	if strings.Contains(logs.String(), "private-") || strings.Contains(logs.String(), msg.ID) {
		t.Error("upload logs contain private data or full ID")
	}
}

func TestZipThumbnailsAndMediaRange(t *testing.T) {
	a := testApp(t, "")
	h := a.Handler()
	pngData := pngFixture(t)
	heic := []byte("\x00\x00\x00\x14ftypheic\x00\x00\x00\x00mif1")
	pdf := []byte("%PDF-1.7\n%test document")
	m := uploadFixture(t, h, "", []string{"截图.png", "截图.png", "原图.heic", "手册.pdf"}, [][]byte{pngData, pngData, heic, pdf})
	if m.Kind != "mixed" {
		t.Fatalf("unexpected kind: %s", m.Kind)
	}
	first := m.Attachments[0]
	thumb := call(t, h, "GET", "/api/attachments/"+first.ID+"?thumb=1", nil, nil, 200)
	dim, err := jpeg.DecodeConfig(thumb.Body)
	if err != nil || dim.Width != 480 || dim.Height != 240 || first.Width != 800 || first.Height != 400 {
		t.Fatalf("bad thumbnail: %+v %+v %v", dim, first, err)
	}
	original := call(t, h, "GET", "/api/attachments/"+first.ID, nil, nil, 200)
	if !bytes.Equal(original.Body.Bytes(), pngData) {
		t.Fatal("original contents changed")
	}
	fallback := m.Attachments[2]
	got := call(t, h, "GET", "/api/attachments/"+fallback.ID+"?thumb=1", nil, nil, 200)
	if fallback.ThumbPath != "" || got.Header().Get("Content-Type") != "image/heic" || !bytes.Equal(got.Body.Bytes(), heic) {
		t.Fatalf("bad fallback: %+v", fallback)
	}
	pdfRes := call(t, h, "GET", "/api/attachments/"+m.Attachments[3].ID, nil, map[string]string{"Range": "bytes=0-7"}, 206)
	if pdfRes.Header().Get("Content-Type") != "application/pdf" ||
		!strings.HasPrefix(pdfRes.Header().Get("Content-Disposition"), "inline") || pdfRes.Body.String() != "%PDF-1.7" {
		t.Fatal("bad PDF range")
	}
	z := call(t, h, "GET", "/api/messages/"+m.ID+"/zip", nil, nil, 200)
	archive, err := zip.NewReader(bytes.NewReader(z.Body.Bytes()), int64(z.Body.Len()))
	if err != nil || len(archive.File) != 4 || z.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("bad ZIP: %v", err)
	}
	wantNames := []string{"截图.png", "截图 (2).png", "原图.heic", "手册.pdf"}
	wantBytes := [][]byte{pngData, pngData, heic, pdf}
	for i, f := range archive.File {
		reader, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || f.Name != wantNames[i] || !bytes.Equal(data, wantBytes[i]) {
			t.Fatalf("wrong zip member: %q, %v", f.Name, err)
		}
	}
}

func TestThumbnailFormats(t *testing.T) {
	a := testApp(t, "")
	h := a.Handler()
	picture := image.NewRGBA(image.Rect(0, 0, 4, 3))
	var jpegBytes, gifBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, picture, nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifBytes, picture, nil); err != nil {
		t.Fatal(err)
	}
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAAAAAAfQ/4j+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	m := uploadFixture(t, h, "", []string{"照片.jpg", "动画.gif", "图片.webp"},
		[][]byte{jpegBytes.Bytes(), gifBytes.Bytes(), webpBytes})
	if m.Kind != "image" {
		t.Fatalf("wrong image group kind: %s", m.Kind)
	}
	for i, item := range m.Attachments {
		wantMIME := []string{"image/jpeg", "image/gif", "image/webp"}[i]
		if item.MIMEType != wantMIME || item.ThumbPath == "" || item.Width == 0 || item.Height == 0 {
			t.Fatalf("missing dimensions or thumbnail for %s: %+v", wantMIME, item)
		}
		res := call(t, h, "GET", "/api/attachments/"+item.ID+"?thumb=1", nil, nil, 200)
		if _, err := jpeg.Decode(res.Body); err != nil {
			t.Fatalf("undecodable %s thumbnail: %v", wantMIME, err)
		}
	}
}

func TestRetentionQuotaAndStaleStaging(t *testing.T) {
	a := testApp(t, "")
	now := time.Now().UTC()
	stage := func(age time.Duration) string {
		path := filepath.Join(a.cfg.DataDir, "tmp", randomID())
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale, fresh := stage(25*time.Hour), stage(23*time.Hour)
	makeMessage := func(age int, size int64, pinned bool) Message {
		id := randomID()
		m := Message{ID: id, Kind: "file", SenderName: "Mac", CreatedAt: now.AddDate(0, 0, -age), Pinned: pinned,
			Attachments: []Attachment{{ID: randomID(), Filename: "archive", Size: size, MIMEType: "application/octet-stream",
				StoragePath: "uploads/" + id + "/0", ThumbPath: "thumbs/" + id + "/0.jpg"}}}
		for _, path := range []string{m.Attachments[0].StoragePath, m.Attachments[0].ThumbPath} {
			file := filepath.Join(a.cfg.DataDir, path)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.db.insert(m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	old := makeMessage(8, 1<<30, false)
	pinned := makeMessage(15, 12<<30, true)
	older := makeMessage(6, 5<<30, false)
	newer := makeMessage(1, 4<<30, false)
	if err := a.clean(now); err != nil {
		t.Fatal(err)
	}
	current, err := a.db.list("all", "")
	if err != nil || len(current) != 2 || current[0].ID != newer.ID || current[1].ID != pinned.ID {
		t.Fatalf("wrong retention set: %+v %v", current, err)
	}
	used, err := a.db.usedBytes()
	if err != nil || used != 16<<30 {
		t.Fatalf("wrong quota after cleanup: %d %v", used, err)
	}
	for _, path := range []string{stale, filepath.Join(a.cfg.DataDir, old.Attachments[0].StoragePath),
		filepath.Join(a.cfg.DataDir, older.Attachments[0].ThumbPath)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("cleanup left %s: %v", path, err)
		}
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal(err)
	}
}

func TestPINAndWebSocketBroadcast(t *testing.T) {
	a := testApp(t, "0627")
	h := a.Handler()
	call(t, h, "GET", "/api/info", nil, nil, 401)
	call(t, h, "GET", "/api/messages", nil, nil, 401)
	call(t, h, "POST", "/api/auth", []byte(`{"pin":"1234"}`), nil, 401)
	call(t, h, "POST", "/api/auth", []byte(`{"pin":"0627"}`), map[string]string{"Origin": "http://foreign.test"}, 403)
	login := call(t, h, "POST", "/api/auth", []byte(`{"pin":"0627"}`), nil, 204)
	cookies := login.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("missing hardened session cookie")
	}
	token := cookies[0].Value
	call(t, h, "GET", "/api/info", nil, map[string]string{"Authorization": "Bearer " + token}, 200)
	server := httptest.NewServer(h)
	defer server.Close()
	addr := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/ws"
	if conn, response, err := websocket.DefaultDialer.Dial(addr, nil); err == nil || response == nil || response.StatusCode != 401 {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("unprotected WebSocket: %v %v", response, err)
	} else {
		response.Body.Close()
	}
	auth := http.Header{"Cookie": []string{cookies[0].Name + "=" + token}}
	ws, _, err := websocket.DefaultDialer.Dial(addr, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	read := func(kind string) event {
		t.Helper()
		for {
			var got event
			if err := ws.ReadJSON(&got); err != nil {
				t.Fatalf("waiting for %s: %v", kind, err)
			}
			if got.Type == kind {
				return got
			}
		}
	}
	online := read("online.updated").Online
	if online == nil || *online != 1 {
		t.Fatalf("incorrect online count: %v", online)
	}
	headers := map[string]string{"Cookie": auth.Get("Cookie")}
	m := decode[Message](t, call(t, h, "POST", "/api/messages", []byte(`{"content":"live","sender_name":"Windows"}`), headers, 201))
	if got := read("message.created"); got.Message == nil || got.Message.ID != m.ID {
		t.Fatalf("wrong create event: %+v", got)
	}
	call(t, h, "PATCH", "/api/messages/"+m.ID, []byte(`{"pinned":true}`), headers, 200)
	if got := read("message.updated"); got.Message == nil || !got.Message.Pinned {
		t.Fatalf("wrong update event: %+v", got)
	}
	call(t, h, "DELETE", "/api/messages/"+m.ID, nil, headers, 204)
	if got := read("message.deleted"); got.ID != m.ID {
		t.Fatalf("wrong delete event: %+v", got)
	}
	if got := read("storage.updated"); got.Storage == nil || got.Storage.UsedBytes != 0 {
		t.Fatalf("wrong storage event: %+v", got)
	}
}

func TestUploadProgressPerFile(t *testing.T) {
	a := testApp(t, "")
	h := a.Handler()
	spec := uploadSpec{Files: []fileSpec{{Filename: "first.bin", Size: maxChunkBytes + 3}, {Filename: "second.bin", Size: 7}}}
	path := initTestUpload(t, h, spec)
	check := func(index, want int) {
		t.Helper()
		w := call(t, h, "GET", path+"/progress/"+strconv.Itoa(index), nil, nil, 200)
		got := decode[map[string]int64](t, w)
		if w.Header().Get("Cache-Control") != "no-store" || len(got) != 2 ||
			got["offset"] != int64(want) || got["total"] != spec.Files[index].Size {
			t.Fatalf("wrong progress: %+v %v", got, w.Header())
		}
	}
	check(0, 0)
	call(t, h, "GET", path+"/progress/2", nil, nil, 400)
	call(t, h, "GET", path+"/progress/-1", nil, nil, 400)
	call(t, h, "GET", "/api/uploads/bad/progress/0", nil, nil, 404)
	first := make([]byte, maxChunkBytes)
	putTestChunk(t, h, path, 0, 0, first, 200)
	check(0, maxChunkBytes)
	check(1, 0)
	putTestChunk(t, h, path, 0, maxChunkBytes, []byte("end"), 200)
	check(0, maxChunkBytes+3)
	w := call(t, h, "PUT", path+"/chunk/0", first, map[string]string{"Upload-Offset": "0"}, 200)
	if decode[struct{ Offset int }](t, w).Offset != maxChunkBytes+3 {
		t.Fatal("old duplicate regressed committed offset")
	}
	call(t, h, "DELETE", path+"/abort", nil, nil, 204)
	call(t, h, "GET", path+"/progress/0", nil, nil, 404)
}
