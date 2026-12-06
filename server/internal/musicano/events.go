package musicano

import (
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func (a *App) publish(event string) {
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	for ch := range a.watchers {
		select {
		case ch <- event:
		default:
		}
	}
}

func (a *App) events(w http.ResponseWriter, r *http.Request) {
	a.eventMu.Lock()
	if len(a.watchers) >= 128 {
		a.eventMu.Unlock()
		jsonError(w, 503, "event connection limit reached")
		return
	}
	ch := make(chan string, 8)
	a.watchers[ch] = struct{}{}
	a.eventMu.Unlock()
	defer func() { a.eventMu.Lock(); delete(a.watchers, ch); a.eventMu.Unlock() }()
	upgrader := websocket.Upgrader{}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(128)
	_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(45 * time.Second)) })
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	for {
		select {
		case <-r.Context().Done():
			return
		case <-closed:
			return
		case <-ticker.C:
			var valid bool
			err := a.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM sessions WHERE access_hash=? AND access_until>?)", hash(token), time.Now().Unix()).Scan(&valid)
			if err != nil || !valid {
				return
			}
			if err = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		case event := <-ch:
			if actor(r).Role != "admin" && event != "library.changed" {
				continue
			}
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err = conn.WriteJSON(map[string]string{"type": event}); err != nil {
				return
			}
		}
	}
}
