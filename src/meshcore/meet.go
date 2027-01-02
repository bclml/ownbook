package meshcore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"
)

var (
	errGone   = errors.New("the radio is gone")
	errSilent = errors.New("no MeshCore radio answers there. It needs the USB companion or the modem firmware, which you put on it at flasher.meshcore.io")
	errLocked = errors.New("mcIRC wants its key. Copy the whole link from its settings again")
	errOld    = errors.New("this radio's firmware is too old. Put the newest USB companion firmware on it at flasher.meshcore.io")
)

// Port is a USB device that could be a radio.
type Port struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// networked tells an address from a USB port. Some radios are on the Wi-Fi.
//
// What comes after a # is the key of mcIRC's add-on.
func networked(port string) bool {
	port, _, _ = strings.Cut(port, "#")
	host, number, err := net.SplitHostPort(port)
	return err == nil && host != "" && number != "" && !strings.ContainsAny(port, `/\`)
}

// PhonePort is a radio that the phone app reaches over Bluetooth. The app passes
// its frames on through a socket, which PhoneSocket names, in the same form as
// over a USB cable. See android's Radio.java.
const (
	PhonePort   = "phone"
	PhoneSocket = "YOURBOOK_RADIO"
)

func dial(ctx context.Context, port string) (io.ReadWriteCloser, error) {
	if port == PhonePort {
		return dialPhone(ctx)
	}
	if networked(port) {
		port, _, _ = strings.Cut(port, "#")
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", port)
	}
	return openSerial(port)
}

// dialPhone waits until the app has the radio, however long that takes. The app
// then sends a first byte.
func dialPhone(ctx context.Context) (io.ReadWriteCloser, error) {
	c, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", os.Getenv(PhoneSocket))
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	_, err = io.ReadFull(c, make([]byte, 1))
	if !stop() || err != nil {
		c.Close()
		return nil, errGone
	}
	return c, nil
}

// forPhone is how a problem is told when the radio is a phone's own.
func forPhone(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errSilent), errors.Is(err, errOld):
		return errors.New("your radio needs MeshCore's newest companion firmware for Bluetooth. You put it on at flasher.meshcore.io")
	}
	return errors.New("looking for your radio. Check that it is on, and close to your phone")
}

// Near finds mcIRC on this computer, if its add-on for YourBook is switched on.
// Two programs can't use one USB radio, so it shares the ones it has.
func Near(ctx context.Context) []Port {
	const at = "127.0.0.1:5055"
	conn, err := (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(ctx, "tcp", at)
	if err != nil {
		return nil
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	if _, err = conn.Write(frame(cmdQuery, protocolIs)); err != nil {
		return nil
	}
	buf := make([]byte, maxFrame)
	n, _ := conn.Read(buf)
	c := companion{}
	for _, body := range (&companionFrames{}).add(buf[:n]) {
		c.learn(body)
	}
	if c.what.name == "" {
		return nil
	}
	return []Port{{ID: at, Name: c.what.name + " on this computer, with its radios"}}
}

// prove answers that the box has a key, without sending the key itself.
func prove(key string, nonce []byte) []byte {
	sum := hmac.New(sha256.New, []byte(key))
	sum.Write([]byte("ownbook radio 1"))
	sum.Write(nonce)
	return frame(append([]byte{proof}, sum.Sum(nil)...)...)
}

// meet finds out which firmware a device has. Each ignores the other's
// language. Some devices start over when they are connected to, so it asks a few
// times.
func meet(ctx context.Context, device io.ReadWriteCloser, region, key string) (radio, error) {
	data := make(chan []byte, 64)
	go func() {
		defer close(data)
		for {
			buf := make([]byte, 1024)
			n, err := device.Read(buf)
			if n > 0 {
				select {
				case data <- buf[:n]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	c := &companion{device: device, answer: make(chan error, 4), gone: make(chan struct{})}
	k := &kiss{device: device, sent: make(chan bool, 4), gone: make(chan struct{})}
	var ours companionFrames
	var theirs kissFrames
	var text textLines // of a HopCell radio
	ask := time.NewTicker(1500 * time.Millisecond)
	defer ask.Stop()
	hello := func() error {
		_, err := device.Write(slices.Concat(
			frame(cmdQuery, protocolIs), frame(append([]byte{cmdStart, 0, 0, 0, 0, 0, 0, 0}, "YourBook"...)...),
			kissFrame(kissHardware, hwName), kissFrame(kissHardware, hwVersion),
			// Others skip this as a modem's frame. mcIRC's add-on would hang up on plain text.
			kissFrame([]byte("\n"+hopcellOn+"\n")...),
		))
		return err
	}
	if err := hello(); err != nil {
		return nil, errGone
	}
	asked := false
	tooLong := time.After(15 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tooLong:
			return nil, errSilent
		case <-ask.C:
			if err := hello(); err != nil {
				return nil, errGone
			}
		case some, ok := <-data:
			if !ok && asked {
				return nil, errLocked // it hangs up on a wrong key
			}
			if !ok {
				return nil, errGone
			}
			for _, body := range ours.add(some) {
				if body[0] == proof && len(body) == 17 {
					if key == "" {
						return nil, errLocked
					}
					if _, err := device.Write(prove(key, body[1:])); err != nil {
						return nil, errGone
					}
					if err := hello(); err != nil {
						return nil, errGone
					}
					asked = true
					continue
				}
				if c.learn(body) {
					c.frames = spread(data, ours.add)
					return c, nil
				}
			}
			for _, line := range text.add(some) {
				if strings.TrimSpace(string(line)) == hopcellIsOn {
					r := &hopcell{device: device, answer: make(chan error, 4), gone: make(chan struct{})}
					// The end of the frame around the question is still waiting
					// there, and would spoil the first packet.
					if _, err := io.WriteString(device, "\n"); err != nil {
						return nil, errGone
					}
					r.frames = spread(data, text.add)
					return r, nil
				}
			}
			for _, body := range theirs.add(some) {
				if body[0] != kissHardware || len(body) < 2 {
					continue
				}
				switch body[1] {
				case hwGotName:
					k.what.name = clean(body[2:])
				case hwGotVersion:
					at := slices.IndexFunc(Regions, func(r Region) bool { return r.ID == region })
					if at < 0 {
						return nil, errRegion
					}
					k.what.modem, k.what.region = true, Regions[at]
					if _, err := device.Write(kissFrame(Regions[at].setRadio()...)); err != nil {
						return nil, errGone
					}
					k.frames = spread(data, theirs.add)
					return k, nil
				}
			}
		}
	}
}

// spread turns what the device says into frames, until it is gone.
func spread(data <-chan []byte, add func([]byte) [][]byte) chan []byte {
	out := make(chan []byte, 64)
	go func() {
		defer close(out)
		for some := range data {
			for _, body := range add(some) {
				select {
				case out <- body:
				case <-time.After(10 * time.Second): // nobody reads any more
					return
				}
			}
		}
	}()
	return out
}
