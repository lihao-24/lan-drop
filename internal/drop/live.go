package drop

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type event struct {
	Type    string       `json:"type"`
	ID      string       `json:"id,omitempty"`
	Message *Message     `json:"message,omitempty"`
	Storage *storageInfo `json:"storage,omitempty"`
	Online  *int         `json:"online_count,omitempty"`
}

type hub struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
	closed  bool
}

func newHub() *hub { return &hub{clients: make(map[chan []byte]struct{})} }

func (h *hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func (h *hub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for client := range h.clients {
		close(client)
		delete(h.clients, client)
	}
}

func (h *hub) fanOut(data []byte) {
	for client := range h.clients {
		select {
		case client <- data:
		default:
			close(client)
			delete(h.clients, client)
		}
	}
}

func (h *hub) broadcastOnline() {
	for {
		count := len(h.clients)
		data, _ := json.Marshal(event{Type: "online.updated", Online: &count})
		h.fanOut(data)
		if len(h.clients) == count {
			return
		}
	}
}

func (h *hub) publish(e event) {
	data, err := json.Marshal(e)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	count := len(h.clients)
	h.fanOut(data)
	if len(h.clients) != count {
		h.broadcastOnline()
	}
}

func (h *hub) serve(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: sameOrigin, HandshakeTimeout: 5 * time.Second}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	out := make(chan []byte, 32)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.clients[out] = struct{}{}
	h.broadcastOnline()
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if _, ok := h.clients[out]; ok {
			delete(h.clients, out)
			close(out)
			h.broadcastOnline()
		}
		h.mu.Unlock()
	}()

	done := make(chan struct{})
	ws.SetReadLimit(1024)
	const pongWait = 60 * time.Second
	_ = ws.SetReadDeadline(time.Now().Add(pongWait))
	ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(pongWait)) })
	go func() {
		defer close(done)
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}()

	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case data, ok := <-out:
			if !ok {
				return
			}
			_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if ws.WriteMessage(websocket.TextMessage, data) != nil {
				return
			}
		case <-tick.C:
			if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		}
	}
}
