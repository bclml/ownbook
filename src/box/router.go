package box

import (
	"context"
	"net/netip"
	"time"

	"github.com/bclml/yourbook/src/router"
)

// RouterStatus is whether the home router lets friends' boxes in.
type RouterStatus struct {
	On      bool   `json:"on"`   // the owner allowed it
	Open    bool   `json:"open"` // the router did it
	Problem string `json:"problem,omitempty"`
}

// OpenRouter lets this box ask the router to open its port, or stop that. It is
// off until the owner chooses it, because it changes their router.
func (b *Box) OpenRouter(on bool) error {
	err := b.change(func(s *settings) error { s.Router = on; return nil })
	if err == nil {
		select {
		case b.routerNow <- struct{}{}:
		default:
		}
	}
	return err
}

// routerLoop keeps the port open while the box runs, and closes it after.
func (b *Box) routerLoop(ctx context.Context) {
	listen, err := netip.ParseAddrPort(b.opts.Listen)
	if err != nil || !listen.Addr().IsUnspecified() {
		return // nobody outside can reach this box anyway
	}
	var port router.Port
	shut := func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		port.Close(ctx)
		port = router.Port{}
	}
	defer func() { shut() }()
	tick := time.NewTicker(router.Lease / 3)
	defer tick.Stop()
	for {
		b.mu.Lock()
		on := b.settings.Router && !b.settings.HomeOnly
		b.mu.Unlock()
		state := RouterStatus{}
		if on {
			got, err := router.Open(ctx, listen.Port())
			if ctx.Err() != nil {
				if err == nil {
					port = got
				}
				return
			}
			if err == nil {
				port, state.Open = got, true
			} else {
				state.Problem = err.Error()
			}
		} else {
			shut()
		}
		b.mu.Lock()
		b.router = state
		b.opened = port.Outside
		b.mu.Unlock()
		if b.findEndpoints(ctx) {
			b.Wake()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-b.routerNow:
		}
	}
}
