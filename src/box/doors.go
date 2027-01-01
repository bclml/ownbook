package box

import (
	"encoding/json"
	"net/http"
	"net/netip"

	"github.com/bclml/yourbook/src/share"
)

// door answers a friend's box. What it returns is sent back as JSON.
func door[In any](b *Box, mux *http.ServeMux, path string, most int64, do func(friend string, in In) (any, error)) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		address, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "who are you?", http.StatusBadRequest)
			return
		}
		c, ok := b.node.FriendAt(address.Addr(), share.Hello)
		if !ok {
			http.Error(w, "not a friend", http.StatusForbidden)
			return
		}
		id, err := c.Fingerprint()
		var in In
		if err == nil {
			err = json.NewDecoder(http.MaxBytesReader(w, r.Body, most)).Decode(&in)
		}
		var out any
		if err == nil {
			out, err = do(id, in)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(out)
	})
}

// doors adds what friends' boxes may ask for besides a hello.
func (b *Box) doors(mux *http.ServeMux) {
	door(b, mux, "/hold", 2*maxHeld, func(_ string, in heldMessage) (any, error) { return struct{}{}, b.keepFor(in) })
	door(b, mux, "/collect", 2<<20, func(friend string, in collect) (any, error) { return b.handOver(friend, in) })
	door(b, mux, "/keep", maxKept, func(friend string, in kept) (any, error) { return struct{}{}, b.keep(friend, in) })
	door(b, mux, "/replaced", 64<<10, func(friend string, in replacement) (any, error) { return struct{}{}, b.friendReplaced(friend, in) })
	door(b, mux, "/rescue", 64<<10, func(friend string, in RescuePart) (any, error) { return struct{}{}, b.TakeRescue(friend, in) })
	b.pleaDoor(mux)
}
