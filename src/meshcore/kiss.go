package meshcore

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

// A radio with MeshCore's modem firmware is nobody at all: it only sends and
// receives. That makes it the best kind for a box, but it has to be told how
// radios are set in this part of the world.
//
// It speaks KISS, which radio amateurs have used since 1986: every frame stands
// between two end marks, and the mark itself is written differently inside.
const (
	kissEnd, kissEscape       = 0xC0, 0xDB
	kissWasEnd, kissWasEscape = 0xDC, 0xDD

	kissData, kissHardware = 0, 6

	hwSetRadio, hwVersion, hwName = 0x09, 0x11, 0x16
	hwGotVersion, hwGotName       = 0x91, 0x96
	hwOK, hwError, hwSent         = 0xF0, 0xF1, 0xF8
)

type kiss struct {
	device io.ReadWriteCloser
	frames chan []byte
	what   about
	sent   chan bool
	gone   chan struct{}
}

func kissFrame(body ...byte) []byte {
	out := []byte{kissEnd}
	for _, b := range body {
		switch b {
		case kissEnd:
			out = append(out, kissEscape, kissWasEnd)
		case kissEscape:
			out = append(out, kissEscape, kissWasEscape)
		default:
			out = append(out, b)
		}
	}
	return append(out, kissEnd)
}

type kissFrames struct {
	have    []byte
	inside  bool
	escaped bool
}

func (f *kissFrames) add(data []byte) (out [][]byte) {
	for _, b := range data {
		switch {
		case b == kissEnd:
			if f.inside && len(f.have) > 1 {
				out = append(out, f.have)
			}
			f.have, f.inside, f.escaped = nil, true, false
		case !f.inside:
		case b == kissEscape:
			f.escaped = true
		default:
			if f.escaped {
				f.escaped = false
				switch b {
				case kissWasEnd:
					b = kissEnd
				case kissWasEscape:
					b = kissEscape
				}
			}
			if f.have = append(f.have, b); len(f.have) > 1024 {
				f.have, f.inside = nil, false
			}
		}
	}
	return out
}

func (r Region) setRadio() []byte {
	out := []byte{kissHardware, hwSetRadio}
	out = binary.LittleEndian.AppendUint32(out, r.Hertz)
	out = binary.LittleEndian.AppendUint32(out, r.Width)
	return append(out, r.SF, r.CR)
}

func (k *kiss) about() about { return k.what }

func (k *kiss) send(ctx context.Context, raw []byte) error {
	for len(k.sent) > 0 {
		<-k.sent
	}
	if _, err := k.device.Write(kissFrame(append([]byte{kissData}, raw...)...)); err != nil {
		return err
	}
	select {
	case ok := <-k.sent:
		if !ok {
			return errRefused
		}
		return nil
	case <-k.gone:
		return errGone
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(k.what.region.airtime(len(raw)) + 20*time.Second): // it waits while others talk
		return errors.New("no answer")
	}
}

func (k *kiss) run(heard func([]byte)) error {
	for body := range k.frames {
		switch {
		case body[0] == kissData:
			heard(body[1:])
		case body[0] == kissHardware && len(body) > 1 && (body[1] == hwSent || body[1] == hwError):
			select {
			case k.sent <- body[1] == hwSent && len(body) > 2 && body[2] == 1:
			default:
			}
		}
	}
	close(k.gone)
	return errGone
}
