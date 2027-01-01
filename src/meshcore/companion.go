package meshcore

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"
)

// A companion radio is one that normally belongs to a phone. Its USB firmware
// can also send packets that someone else made, and tells of every packet it
// hears, which is all that is needed here. Its own name and key stay unused.
//
// Every frame is a letter, the length in two bytes, and the contents, of which
// the first byte is the command.
const (
	cmdStart   = 1
	cmdQuery   = 22
	cmdSendRaw = 65

	gotOK     = 0
	gotError  = 1
	gotSelf   = 5
	gotDevice = 13
	gotPacket = 0x88
	// An add-on of mcIRC shares its radios in this language too. From another
	// computer it wants proof that the box has its key. See meet.go.
	proof    = 0x70
	notKnown = 1 // the error for a command that the firmware doesn't have

	maxFrame   = 176
	protocolIs = 9 // the version of this that YourBook was written for
)

type companion struct {
	device io.ReadWriteCloser
	frames chan []byte
	what   about
	answer chan error
	gone   chan struct{}
}

func frame(body ...byte) []byte {
	return append(binary.LittleEndian.AppendUint16([]byte{'<'}, uint16(len(body))), body...)
}

// companionFrames finds frames in what the device says. Devices that start also
// print other things.
type companionFrames struct{ have []byte }

func (f *companionFrames) add(data []byte) (out [][]byte) {
	f.have = append(f.have, data...)
	for {
		at := bytes.IndexByte(f.have, '>')
		if at < 0 {
			f.have = f.have[:0]
			return out
		}
		f.have = f.have[at:]
		if len(f.have) < 3 {
			return out
		}
		size := int(binary.LittleEndian.Uint16(f.have[1:]))
		if size == 0 || size > maxFrame {
			f.have = f.have[1:]
			continue
		}
		if len(f.have) < 3+size {
			return out
		}
		out = append(out, bytes.Clone(f.have[3:3+size]))
		f.have = f.have[3+size:]
	}
}

// learn reads what the radio says of itself. It is known after the second part.
func (c *companion) learn(body []byte) (known bool) {
	switch {
	case body[0] == gotDevice && len(body) >= 60:
		c.what.name = clean(body[20:60])
		return false
	case body[0] == gotSelf && len(body) >= 58:
		r := &c.what.region
		r.Hertz, r.Width = binary.LittleEndian.Uint32(body[48:])*1000, binary.LittleEndian.Uint32(body[52:])
		r.SF, r.CR = body[56], body[57]
		return true
	}
	return false
}

func clean(b []byte) string {
	b, _, _ = bytes.Cut(b, []byte{0})
	return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
}

func (c *companion) about() about { return c.what }

func (c *companion) send(ctx context.Context, raw []byte) error {
	if len(raw)+2 > maxFrame {
		return errRefused
	}
	for len(c.answer) > 0 {
		<-c.answer
	}
	if _, err := c.device.Write(frame(append([]byte{cmdSendRaw, 0}, raw...)...)); err != nil {
		return err
	}
	select {
	case err := <-c.answer:
		if err != nil {
			return err
		}
	case <-c.gone:
		return errGone
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(25 * time.Second): // mcIRC waits for its own radio first
		return errors.New("no answer")
	}
	// It only said that it will. Its turn in the air comes a moment later.
	select {
	case <-time.After(c.what.region.airtime(len(raw))):
	case <-ctx.Done():
	}
	return nil
}

func (c *companion) run(heard func([]byte)) error {
	for body := range c.frames {
		switch body[0] {
		case gotPacket:
			if len(body) > 3 {
				heard(body[3:]) // after how loud it was
			}
		case gotOK, gotError:
			var err error
			if body[0] == gotError {
				if err = errRefused; len(body) > 1 && body[1] == notKnown {
					err = errOld
				}
			}
			select {
			case c.answer <- err:
			default:
			}
		}
	}
	close(c.gone)
	return errGone
}
