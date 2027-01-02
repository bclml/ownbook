package meshcore

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

// This is the hub's work with the radio itself: staying connected to it, and
// sending one packet at a time without filling the air.

func (h *Hub) usedNow(now time.Time) (sum time.Duration) {
	h.used = slices.DeleteFunc(h.used, func(s spent) bool { return now.Sub(s.at) > time.Hour })
	for _, s := range h.used {
		sum += s.took
	}
	return sum
}

// next picks what the radio sends now: answers first, then texts.
func (h *Hub) next(now time.Time) (o outgoing, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.air = slices.DeleteFunc(h.air, func(o outgoing) bool { return o.rank == rankAnswer && now.Sub(o.due) > staleAfter })
	if len(h.air) == 0 || h.usedNow(now) >= hourShare {
		return o, false
	}
	best := 0
	for i, o := range h.air {
		if o.rank < h.air[best].rank {
			best = i
		}
	}
	o = h.air[best]
	h.air = slices.Delete(h.air, best, best+1)
	return o, true
}

// transmit sends what waits, one at a time, until the radio is gone.
func (h *Hub) transmit(ctx context.Context, r radio) error {
	region := r.about().region
	again := time.NewTicker(5 * time.Second) // for when it had to rest
	defer again.Stop()
	for {
		o, ok := h.next(time.Now())
		if !ok {
			select {
			case <-ctx.Done():
				return nil
			case <-h.flash:
			case <-again.C:
			}
			continue
		}
		raw := o.packet.raw()
		took := region.airtime(len(raw))
		err := r.send(ctx, raw)
		if errors.Is(err, errRefused) { // this one packet, such as a long way
			h.log.Warn("the radio refused a packet", "bytes", len(raw))
			if o.done != nil {
				o.done(true, time.Second) // it is tried another way
			}
			continue
		}
		if o.done != nil {
			o.done(err == nil, patience(o.packet, took))
		}
		if err != nil {
			return err
		}
		h.mu.Lock()
		h.used = append(h.used, spent{time.Now(), took})
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(breath):
		}
	}
}

// patience is how long MeshCore's own firmware waits for an answer.
func patience(p packet, took time.Duration) time.Duration {
	if p.flooded() {
		return 500*time.Millisecond + 16*took
	}
	return 500*time.Millisecond + (6*took+250*time.Millisecond)*time.Duration(p.pathLen&63+1)
}

// airtime is how long a packet takes at these settings, by the formula of the
// maker of the radio chips.
func (r Region) airtime(size int) time.Duration {
	if r.Width == 0 || r.SF < 5 || r.SF > 12 {
		r = Regions[1] // a slow one, to be careful
	}
	sf, symbol := int(r.SF), time.Duration(1<<r.SF)*time.Second/time.Duration(r.Width)
	each := 4 * sf
	if symbol > 16*time.Millisecond {
		each -= 8
	}
	parts := max(0, (8*size-4*sf+44+each-1)/each) * max(5, int(r.CR))
	return symbol*time.Duration(16+8+parts) + symbol*17/4
}

var (
	errRefused = errors.New("the radio refused it")
	errRegion  = errors.New("choose where you live first")
)

// connect keeps the chosen radio connected.
func (h *Hub) connect(ctx context.Context) {
	wait := time.Second
	for ctx.Err() == nil {
		h.mu.Lock()
		file, changed := h.file, h.changed
		h.mu.Unlock()
		if file.Port != "" {
			began := time.Now()
			err := h.serve(ctx, file, changed)
			if file.Port == PhonePort {
				err = forPhone(err)
			}
			h.mu.Lock()
			if h.file == file {
				h.state.On = false
				if h.state.Problem = ""; err != nil {
					h.state.Problem = err.Error()
				}
			}
			waiting := h.air
			h.air = nil
			h.mu.Unlock()
			for _, o := range waiting {
				if o.done != nil {
					o.done(false, 0)
				}
			}
			if wait = min(wait*2, 30*time.Second); time.Since(began) > time.Minute {
				wait = time.Second
			}
		} else {
			wait = time.Hour
		}
		select {
		case <-ctx.Done():
		case <-changed:
			wait = time.Second
		case <-time.After(wait):
		}
	}
}

func (h *Hub) serve(ctx context.Context, file hubFile, changed <-chan struct{}) error {
	_, key, _ := strings.Cut(file.Port, "#")
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-ctx.Done():
		case <-changed:
			stop()
		}
	}()
	device, err := dial(ctx, file.Port)
	if err != nil {
		return errors.New("the radio isn't connected to the box")
	}
	// Closing the device is what ends every wait for it.
	closed := sync.OnceValue(device.Close)
	defer closed()
	defer context.AfterFunc(ctx, func() { closed() })()
	r, err := meet(ctx, device, file.Region, key)
	if err != nil {
		return err
	}
	a := r.about()
	h.mu.Lock()
	h.state.On, h.state.Problem, h.state.Name, h.state.Modem, h.state.MHz = true, "", a.name, a.modem, float64(a.region.Hertz)/1e6
	h.mu.Unlock()
	h.wakeUp()
	failed := make(chan error, 1)
	go func() {
		err := h.transmit(ctx, r)
		closed()
		failed <- err
	}()
	err = r.run(h.heard)
	stop()
	err = errors.Join(err, <-failed)
	select {
	case <-changed:
		return nil
	default:
	}
	if errors.Is(err, errOld) {
		return errOld
	}
	if err != nil {
		h.log.Info("the radio is gone", "error", err)
		return errors.New("the radio stopped answering. Check its cable")
	}
	return nil
}
