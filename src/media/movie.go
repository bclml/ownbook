package media

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
)

// ErrCannotShare means a video may hold things its owner can't see, such as
// where it was filmed, that YourBook doesn't know how to leave out.
var ErrCannotShare = errors.New("this kind of video can't be shared yet")

// MovieForFriends reads an MP4 or QuickTime video without the notes the camera
// left in it, such as the place. The notes are blanked instead of cut out, so
// every position in the file stays the same and nothing is converted.
func MovieForFriends(in io.ReadSeeker, size int64) (io.ReadSeeker, error) {
	m := &movie{in: in, size: size}
	if err := m.boxes(0, size, "", 0); err != nil {
		return nil, err
	}
	if !m.playable {
		return nil, ErrCannotShare
	}
	_, err := in.Seek(0, io.SeekStart)
	return m, err
}

type blank struct{ from, to int64 } // from is where the box's type starts

type movie struct {
	in       io.ReadSeeker
	size     int64
	at       int64
	blanks   []blank // in order
	count    int
	playable bool
}

// kept lists what a player needs, by where it is. Everything else is blanked,
// so that notes nobody has heard of are left out too.
var kept = map[string][]string{
	"":     {"ftyp", "styp", "moov", "mdat", "moof", "sidx", "mfra", "free", "skip", "wide"},
	"moov": {"mvhd", "trak", "mvex", "iods", "free"},
	"trak": {"tkhd", "mdia", "edts", "tref", "load", "tapt", "clef", "free"},
}

const maxBoxes = 200_000

func (m *movie) read(at int64, n int) ([]byte, error) {
	if _, err := m.in.Seek(at, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(m.in, buf)
	return buf, err
}

func (m *movie) boxes(from, to int64, parent string, depth int) error {
	for at := from; at < to; {
		if m.count++; m.count > maxBoxes || to-at < 8 {
			return ErrCannotShare
		}
		head, err := m.read(at, 8)
		if err != nil {
			return err
		}
		length, name, body := int64(binary.BigEndian.Uint32(head)), string(head[4:]), at+8
		switch length {
		case 0:
			length = to - at
		case 1:
			long, err := m.read(at+8, 8)
			if err != nil {
				return ErrCannotShare
			}
			length, body = int64(binary.BigEndian.Uint64(long)), at+16
		}
		if length < body-at || length > to-at {
			return ErrCannotShare
		}
		end := at + length
		keep := slices.Contains(kept[parent], name)
		if name == "trak" && keep {
			if keep, err = m.wanted(body, end); err != nil {
				return err
			}
		}
		switch {
		case !keep || name == "free" || name == "skip":
			if body == at+16 { // notes are never this long
				return ErrCannotShare
			}
			m.blanks = append(m.blanks, blank{at + 4, end})
		case name == "moov" || name == "trak":
			if depth > 2 {
				return ErrCannotShare
			}
			if err := m.boxes(body, end, name, depth+1); err != nil {
				return err
			}
			m.playable = m.playable || name == "trak"
		}
		at = end
	}
	return nil
}

// wanted keeps only pictures and sound. Some cameras record their position all
// along the video, mixed in with the pictures; those are refused.
func (m *movie) wanted(from, to int64) (bool, error) {
	if to-from > 64<<20 {
		return false, ErrCannotShare
	}
	track, err := m.read(from, int(to-from))
	if err != nil {
		return false, err
	}
	handler := child(child(track, "mdia"), "hdlr")
	if len(handler) < 12 {
		return false, ErrCannotShare
	}
	switch string(handler[8:12]) {
	case "vide", "soun":
		return true, nil
	}
	formats := child(child(child(child(track, "mdia"), "minf"), "stbl"), "stsd")
	if len(formats) >= 16 {
		switch string(formats[12:16]) {
		case "gpmd", "camm", "mebx":
			return false, ErrCannotShare
		}
	}
	return false, nil
}

// child finds a box directly inside another.
func child(b []byte, name string) []byte {
	for len(b) >= 8 {
		n := int64(binary.BigEndian.Uint32(b))
		if n < 8 || n > int64(len(b)) {
			return nil
		}
		if string(b[4:8]) == name {
			return b[8:n]
		}
		b = b[n:]
	}
	return nil
}

func (m *movie) Seek(offset int64, whence int) (int64, error) {
	at, err := m.in.Seek(offset, whence)
	m.at = at
	return at, err
}

func (m *movie) Read(p []byte) (int, error) {
	if _, err := m.in.Seek(m.at, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := m.in.Read(p)
	start, end := m.at, m.at+int64(n)
	for _, b := range m.blanks {
		if b.to <= start || b.from >= end {
			continue
		}
		for at := max(b.from, start); at < min(b.to, end); at++ {
			p[at-start] = 0
			if i := at - b.from; i < 4 {
				p[at-start] = "free"[i]
			}
		}
	}
	m.at = end
	return n, err
}
