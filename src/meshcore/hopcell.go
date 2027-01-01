package meshcore

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"
)

// A HopCell radio (github.com/bclml/hopcell) passes MeshCore's packets on over
// HaLow to a tower, which has the LoRa radio. Over its USB cable it speaks in
// lines of text. After "packets on" it tells of every packet that the tower
// hears, still locked, and it hands the tower whole packets made by others. Its
// own name and key stay unused.
const (
	hopcellOn      = "packets on"
	hopcellIsOn    = "Packets are on."
	hopcellPacket  = "packet "
	hopcellSent    = "Packet sent."
	hopcellNotSent = "Packet not sent."
	hopcellNot     = "Not a packet."

	maxLine = 4096
)

type hopcell struct {
	device io.ReadWriteCloser
	frames chan []byte // lines
	answer chan error
	gone   chan struct{}
}

// textLines finds the lines in what the device says.
type textLines struct {
	have []byte
	skip bool // the rest of one that is too long
}

func (l *textLines) add(data []byte) (out [][]byte) {
	for _, b := range data {
		switch {
		case b == '\n' || b == '\r':
			if len(l.have) > 0 && !l.skip {
				out = append(out, l.have)
			}
			l.have, l.skip = nil, false
		case l.skip:
		default:
			if l.have = append(l.have, b); len(l.have) > maxLine {
				l.have, l.skip = nil, true
			}
		}
	}
	return out
}

// The tower knows the local settings, and this side doesn't need them. Without
// them a slow region is assumed, which is careful with the time in the air.
func (r *hopcell) about() about { return about{name: "HopCell"} }

func (r *hopcell) send(ctx context.Context, raw []byte) error {
	if len(raw) == 0 || len(raw) > 255 {
		return errRefused
	}
	for len(r.answer) > 0 {
		<-r.answer
	}
	if _, err := io.WriteString(r.device, hopcellPacket+hex.EncodeToString(raw)+"\n"); err != nil {
		return err
	}
	select {
	case err := <-r.answer:
		return err
	case <-r.gone:
		return errGone
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Second):
		return errors.New("no answer")
	}
}

func (r *hopcell) run(heard func([]byte)) error {
	tell := func(err error) {
		select {
		case r.answer <- err:
		default:
		}
	}
	for body := range r.frames {
		switch line := strings.TrimSpace(string(body)); line {
		case hopcellSent:
			tell(nil)
		case hopcellNotSent, hopcellNot: // no tower in range, or too many in a minute
			tell(errRefused)
		default:
			if text, ok := strings.CutPrefix(line, hopcellPacket); ok {
				if raw, err := hex.DecodeString(text); err == nil && len(raw) > 0 {
					heard(raw)
				}
			}
		}
	}
	close(r.gone)
	return errGone
}
