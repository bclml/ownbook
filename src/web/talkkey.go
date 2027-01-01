package web

import (
	"net/http"
	"slices"
	"time"

	"github.com/bclml/yourbook/src/hotkey"
)

// talkKey tells the page when the key for talking goes down and up. It runs on
// the computer in front of the person, while the page listens.
func (s *Server) talkKey(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if !hotkey.Works() || !slices.Contains(hotkey.Keys, key) {
		w.WriteHeader(http.StatusNoContent) // the page looks for itself
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	control := http.NewResponseController(w)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	held, told := false, time.Time{}
	for {
		if now := hotkey.Held(key); now != held || time.Since(told) > 5*time.Second {
			held, told = now, time.Now()
			b := byte('0')
			if held {
				b = '1'
			}
			if _, err := w.Write([]byte{b}); err != nil || control.Flush() != nil {
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
	}
}
