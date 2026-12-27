package drop

import (
	"bytes"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDefaultUploadLogs(t *testing.T) {
	a := testApp(t, "")
	h := a.Handler()
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	spec := uploadSpec{Files: []fileSpec{{Filename: "private.mov", Size: 3}}}
	init := call(t, h, "POST", "/api/uploads/init", encode(t, spec), nil, 201)
	reply := decode[struct {
		ID    string `json:"id"`
		Trace bool   `json:"trace"`
	}](t, init)
	if reply.Trace {
		t.Fatal("unexpected trace opt-in")
	}
	path := "/api/uploads/" + reply.ID
	putTestChunk(t, h, path, 0, 0, []byte("abc"), 200)
	call(t, h, "POST", path+"/complete", nil, nil, 201)
	out := logs.String()
	if strings.Count(out, "\n") != 2 || !strings.Contains(out, "op=init") || !strings.Contains(out, "op=complete") ||
		strings.Contains(out, "peer=") || strings.Contains(out, "private.mov") || strings.Contains(out, reply.ID) {
		t.Fatal("default logs must contain only redacted init and complete events")
	}
	putTestChunk(t, h, path, 0, 0, []byte("abc"), 404)
	if !strings.Contains(logs.String(), "op=chunk") || !strings.Contains(logs.String(), "status=404") {
		t.Fatal("default logs must retain chunk errors")
	}
}

func TestUploadTraceOptInAndRedaction(t *testing.T) {
	a := testApp(t, "")
	const path = "/api/debug/upload-trace"
	body := []byte(`{"uploadId":"abcd1234","phase":"fast_confirm","seq":2,"version":4,"status":200,"ack":1835008,"readyState":3,"responseLength":18,"visibilityState":"visible","mime":"private-data"}`)
	call(t, a.Handler(), "POST", path, body, nil, 404)
	a.cfg.UploadTrace = true
	h := a.Handler()
	call(t, h, "POST", path, body, map[string]string{"Origin": "https://other.invalid"}, 403)
	call(t, h, "POST", path, append(body, bytes.Repeat([]byte(" "), 1025)...), nil, 400)
	call(t, h, "POST", path, bytes.ReplaceAll(body, []byte("fast_confirm"), []byte("private-data")), nil, 400)
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	req := httptest.NewRequest("POST", path, bytes.NewReader(body))
	req.RemoteAddr = "192.168.3.11:53234"
	req.Header.Set("User-Agent", "iPhone private-data")
	req.Header.Set("X-Forwarded-For", "private-data")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 204 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("trace request failed")
	}
	if !strings.Contains(logs.String(), "id=abcd1234 peer=192.168.3.11 ua=iPhone") ||
		!strings.Contains(logs.String(), "status=200 ack=1835008") ||
		!strings.Contains(logs.String(), "ready_state=3 response_length=18") ||
		strings.Contains(logs.String(), "private-data") || strings.Contains(logs.String(), "53234") {
		t.Fatal("incorrect trace logging")
	}
	req.RemoteAddr = "203.0.113.20:53333"
	if uploadPeer(req) != "redacted" {
		t.Fatal("public peer exposed")
	}
	spec := uploadSpec{Files: []fileSpec{{Filename: "private-data.mov", Size: 2}}}
	init := call(t, h, "POST", "/api/uploads/init", encode(t, spec), nil, 201)
	if !decode[struct{ Trace bool }](t, init).Trace {
		t.Fatal("no trace opt-in")
	}
	if !strings.Contains(logs.String(), "peer=redacted files=1 bytes=2") || strings.Contains(logs.String(), "private-data") {
		t.Fatal("incorrect upload logging")
	}
}
