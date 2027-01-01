package dos

import (
	"context"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bclml/ownbook/src/backup"
)

// This file is the talking itself. The packets are in the note of this package.

// work is what one computer is doing. Only the listening loop touches it.
type work struct {
	seq   uint16
	name  string
	facts string
	date  time.Time
	file  *os.File
	at    int64
	size  int64
	sum   hash.Hash32
	flag  byte
	ended byte
	files []backup.File
	have  map[string]string
	last  time.Time
	out   io.ReadSeekCloser
	outID string
	sentX string
}

// letters are the upper half of the letters DOS uses (code page 437).
var letters = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■\u00a0")

// pathOf turns C:\DOS\FILE.TXT into C/DOS/FILE.TXT.
func pathOf(name []byte) (string, bool) {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c < 32 || c == 127 || c == '/':
			return "", false
		case c == '\\':
			b.WriteByte('/')
		case c < 128:
			b.WriteByte(c)
		default:
			b.WriteRune(letters[c-128])
		}
	}
	drive, rest, ok := strings.Cut(b.String(), ":/")
	if !ok || len(drive) != 1 || strings.ToUpper(drive) < "A" || strings.ToUpper(drive) > "Z" {
		return "", false
	}
	for _, part := range strings.Split(rest, "/") {
		if part == "" || part == "." || part == ".." || strings.Contains(part, ":") {
			return "", false
		}
	}
	return strings.ToUpper(drive) + "/" + rest, true
}

func (s *Service) loop(conn *net.UDPConn, done chan struct{}) {
	defer close(done)
	all := map[string]*work{}
	defer func() {
		for id, w := range all {
			s.finish(id, w)
		}
	}()
	in := make([]byte, 2048)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		n, from, err := conn.ReadFromUDPAddrPort(in)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		for id, w := range all { // one that was switched off in the middle
			if time.Since(w.last) > quietTime {
				s.finish(id, w)
				delete(all, id)
			}
		}
		if err != nil {
			continue // nothing came, or Windows tells about an answer that got lost
		}
		if n < headSize || string(in[:3]) != "OB\x01" || !atHome(from.Addr()) {
			continue
		}
		id := s.who(in[4:headSize])
		if id == "" {
			continue // no answer, so nobody can guess codes quickly
		}
		w := all[id]
		if w == nil {
			w = &work{have: s.has(id)}
			all[id] = w
		}
		w.last = time.Now()
		if out := s.answer(id, w, in[3], in[headSize:n]); out != nil {
			_, _ = conn.WriteToUDPAddrPort(append([]byte("OB\x01"), out...), from) // it asks again
		}
	}
}

func atHome(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast()
}

func (s *Service) who(code []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.saved.Computers {
		if subtle.ConstantTimeCompare([]byte(k.Code), code) == 1 {
			return k.ID
		}
	}
	return ""
}

func (s *Service) has(id string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	if k, err := s.find(id); err == nil {
		for name, facts := range k.Have {
			out[name] = facts
		}
	}
	return out
}

var le = binary.LittleEndian

func (s *Service) answer(id string, w *work, what byte, p []byte) []byte {
	switch what {
	case 'H':
		return append([]byte{'h'}, ascii(s.box.Owner)...)
	case 'F':
		if len(p) < 11 || len(p) < 11+int(p[10]) {
			return nil
		}
		seq := le.Uint16(p)
		if seq != w.seq || w.flag == 0 {
			s.begin(w, seq, p)
		}
		return append([]byte{'f'}, p[0], p[1], w.flag)
	case 'D':
		if len(p) < 7 || len(p) > 6+block || w.file == nil || le.Uint16(p) != w.seq {
			return nil
		}
		at := int64(le.Uint32(p[2:]))
		if at+int64(len(p)-6) > w.size {
			return nil // more than it said, which could fill the disk
		}
		if at == w.at { // else it was already written, and its answer got lost
			if _, err := w.file.Write(p[6:]); err != nil {
				return nil
			}
			w.sum.Write(p[6:])
			w.at += int64(len(p) - 6)
		}
		if at > w.at {
			return nil
		}
		return append([]byte{'d'}, p[:6]...)
	case 'E':
		if len(p) < 10 || le.Uint16(p) != w.seq {
			return nil
		}
		if w.ended == 0 {
			w.ended = 'R'
			if w.file != nil && le.Uint32(p[2:]) == w.sum.Sum32() && int64(le.Uint32(p[6:])) == w.at && w.at == w.size && s.keep(w) == nil {
				w.ended = 'K'
			}
			w.drop()
		}
		return []byte{'e', p[0], p[1], w.ended}
	case 'B':
		s.finish(id, w)
		return []byte{'b'}
	case 'L', 'G', 'X':
		return s.give(id, w, what, p)
	}
	return nil
}

func (w *work) drop() {
	if w.file != nil {
		w.file.Close()
		os.Remove(w.file.Name())
		w.file = nil
	}
}

func (s *Service) begin(w *work, seq uint16, p []byte) {
	w.drop()
	w.seq, w.flag, w.ended, w.at, w.sum = seq, 'N', 0, 0, crc32.NewIEEE()
	w.size = int64(le.Uint32(p[2:]))
	clock, day := le.Uint16(p[6:]), le.Uint16(p[8:])
	name, ok := pathOf(p[11 : 11+int(p[10])])
	if !ok {
		return
	}
	w.name, w.facts = name, fmt.Sprintf("%d %d %d", w.size, day, clock)
	w.date = time.Date(1980+int(day>>9), time.Month(day>>5&15), int(day&31), int(clock>>11), int(clock>>5&63), int(clock&31)*2, 0, time.Local)
	if w.have[name] == w.facts || w.size == 0 {
		w.flag = 'S'
		return
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), "dos-*.tmp")
	if err != nil {
		return
	}
	w.file, w.flag = f, 'G'
}

func (s *Service) keep(w *work) error {
	to, err := s.box.Store()
	if err != nil {
		return err
	}
	if _, err := w.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	f := backup.File{Path: w.name, Size: -1, Modified: w.date.UTC()}
	if _, err := backup.Fill(context.Background(), &f, w.file, to); err != nil {
		return err
	}
	w.files, w.have[w.name] = append(w.files, f), w.facts
	return nil
}

// finish puts everything that came into the library at once.
func (s *Service) finish(id string, w *work) {
	w.drop()
	w.flag = 0
	if w.out != nil {
		w.out.Close()
		w.out = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.find(id)
	if err != nil {
		return
	}
	if len(w.files) > 0 {
		to, err := s.box.Store()
		if err == nil {
			_, err = to.Save(backup.Snapshot{Source: "dos " + id, Import: k.Name, Time: time.Now().UTC(), Files: w.files})
		}
		if err != nil {
			for _, f := range w.files {
				delete(w.have, f.Path) // it sends them again the next time
			}
			w.files = nil
			return
		}
	}
	w.files = nil
	k.Have, k.Last = map[string]string{}, time.Now().UTC()
	for name, facts := range w.have {
		k.Have[name] = facts
	}
	_ = s.save() // the next backup only sends more than needed
}

// give sends the first file that waits.
func (s *Service) give(id string, w *work, what byte, p []byte) []byte {
	if what == 'X' && len(p) >= 8 && w.sentX == string(p[:8]) {
		return []byte{'x', 'K'} // the answer before this one got lost
	}
	s.mu.Lock()
	k, err := s.find(id)
	var next Send
	if err == nil && len(k.Waiting) > 0 {
		next = k.Waiting[0]
	}
	s.mu.Unlock()
	if next.ID == "" {
		return []byte{'l', 'N'}
	}
	if w.out == nil || w.outID != next.ID {
		if w.out != nil {
			w.out.Close()
			w.out = nil
		}
		in, err := s.box.Open(next.ID)
		if err != nil {
			s.sent(id, next.ID) // it is gone from the library
			return nil
		}
		w.out, w.outID = in, next.ID
	}
	switch {
	case what == 'L':
		w.sentX = ""
		out := le.AppendUint32([]byte{'l', 'Y'}, uint32(next.Size))
		name := make([]byte, 12)
		copy(name, next.Name)
		return append(out, name...)
	case what == 'G' && len(p) >= 4:
		buf := make([]byte, block)
		if _, err := w.out.Seek(int64(le.Uint32(p)), io.SeekStart); err != nil {
			return nil
		}
		n, err := io.ReadFull(w.out, buf)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return nil
		}
		return append(append([]byte{'g'}, p[:4]...), buf[:n]...)
	case what == 'X' && len(p) >= 8:
		sum := crc32.NewIEEE()
		if _, err := w.out.Seek(0, io.SeekStart); err != nil {
			return nil
		}
		if n, err := io.Copy(sum, w.out); err != nil || n != int64(le.Uint32(p[4:])) || sum.Sum32() != le.Uint32(p) {
			return []byte{'x', 'R'}
		}
		w.sentX = string(p[:8])
		s.sent(id, next.ID)
		return []byte{'x', 'K'}
	}
	return nil
}

func (s *Service) sent(id, item string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, err := s.find(id); err == nil && len(k.Waiting) > 0 && k.Waiting[0].ID == item {
		k.Waiting = k.Waiting[1:]
		_ = s.save() // at worst it gets the file twice
	}
}
