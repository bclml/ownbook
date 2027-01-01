package media

import (
	"bytes"
	"encoding/binary"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Song is what a music file says about itself.
type Song struct {
	Title  string `json:"title,omitempty"`
	Artist string `json:"artist,omitempty"`
	Album  string `json:"album,omitempty"`
	Track  int    `json:"track,omitempty"`
}

const maxTag = 8 << 20 // covers are part of it

// SongOf reads the notes in an MP3, FLAC, Ogg, Opus or M4A file. Files without
// any give an empty Song.
func SongOf(in io.ReadSeeker) (Song, error) {
	head := make([]byte, 64<<10)
	n, err := io.ReadFull(in, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return Song{}, err
	}
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte("ID3")) && n > 10:
		size := min(unsync(head[6:10])+10, maxTag)
		tag := make([]byte, size)
		if _, err := in.Seek(0, io.SeekStart); err != nil {
			return Song{}, err
		}
		n, err := io.ReadFull(in, tag)
		if err != nil && err != io.ErrUnexpectedEOF {
			return Song{}, err
		}
		return id3(tag[:n]), nil
	case bytes.HasPrefix(head, []byte("fLaC")):
		return flac(in)
	case bytes.HasPrefix(head, []byte("OggS")):
		for _, mark := range []string{"\x03vorbis", "OpusTags"} {
			if at := bytes.Index(head, []byte(mark)); at >= 0 {
				return vorbis(head[at+len(mark):]), nil
			}
		}
	case n > 8 && string(head[4:8]) == "ftyp":
		return m4a(in)
	}
	return Song{}, nil
}

// unsync is a number with 7 bits in each byte.
func unsync(b []byte) int {
	return int(b[0]&127)<<21 | int(b[1]&127)<<14 | int(b[2]&127)<<7 | int(b[3]&127)
}

func clean(s string) string {
	s = strings.ToValidUTF8(strings.SplitN(s, "\x00", 2)[0], "")
	if s = strings.TrimSpace(s); utf8.RuneCountInString(s) > 200 {
		s = string([]rune(s)[:200])
	}
	return s
}

func trackNumber(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(strings.SplitN(s, "/", 2)[0]))
	return max(0, min(n, 9999))
}

func (s *Song) set(what, text string) {
	text = clean(text)
	switch strings.ToUpper(what) {
	case "TITLE", "TIT2", "TT2", "M4A NAM":
		s.Title = text
	case "ARTIST", "TPE1", "TP1", "M4A ART":
		s.Artist = text
	case "ALBUM", "TALB", "TAL", "M4A ALB":
		s.Album = text
	case "TRACKNUMBER", "TRCK", "TRK":
		s.Track = trackNumber(text)
	}
}

func id3(tag []byte) (s Song) {
	version, at := tag[3], 10
	name, header := 4, 10
	if version == 2 {
		name, header = 3, 6
	}
	for at+header < len(tag) && tag[at] != 0 {
		id, size := string(tag[at:at+name]), 0
		switch version {
		case 2:
			size = int(tag[at+3])<<16 | int(tag[at+4])<<8 | int(tag[at+5])
		case 4:
			size = unsync(tag[at+4 : at+8])
		default:
			size = int(binary.BigEndian.Uint32(tag[at+4 : at+8]))
		}
		at += header
		if size <= 0 || size > len(tag)-at {
			break
		}
		if id[0] == 'T' {
			s.set(id, id3Text(tag[at:at+size]))
		}
		at += size
	}
	return s
}

func id3Text(b []byte) string {
	kind, b := b[0], b[1:]
	switch kind {
	case 1, 2:
		var order binary.ByteOrder = binary.BigEndian
		if len(b) > 1 && b[0] == 0xff && b[1] == 0xfe {
			order = binary.LittleEndian
		}
		if len(b) > 1 && (b[0] == 0xff && b[1] == 0xfe || b[0] == 0xfe && b[1] == 0xff) {
			b = b[2:]
		}
		words := make([]uint16, len(b)/2)
		for i := range words {
			words[i] = order.Uint16(b[2*i:])
		}
		return string(utf16.Decode(words))
	case 3:
		return string(b)
	}
	out := make([]rune, len(b)) // Latin-1
	for i, c := range b {
		out[i] = rune(c)
	}
	return string(out)
}

func flac(in io.ReadSeeker) (Song, error) {
	at := int64(4)
	for range 64 {
		var h [4]byte
		if _, err := in.Seek(at, io.SeekStart); err != nil {
			return Song{}, err
		}
		if _, err := io.ReadFull(in, h[:]); err != nil {
			return Song{}, nil
		}
		size := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		if h[0]&127 == 4 {
			b := make([]byte, min(size, 1<<20))
			n, _ := io.ReadFull(in, b)
			return vorbis(b[:n]), nil
		}
		if h[0]&128 != 0 {
			break
		}
		at += 4 + size
	}
	return Song{}, nil
}

func vorbis(b []byte) (s Song) {
	next := func() (string, bool) {
		if len(b) < 4 {
			return "", false
		}
		n := binary.LittleEndian.Uint32(b)
		if b = b[4:]; uint64(n) > uint64(len(b)) {
			return "", false
		}
		t := string(b[:n])
		b = b[n:]
		return t, true
	}
	if _, ok := next(); !ok || len(b) < 4 {
		return s
	}
	count := binary.LittleEndian.Uint32(b)
	b = b[4:]
	for range min(count, 1000) {
		t, ok := next()
		if !ok {
			break
		}
		if key, value, ok := strings.Cut(t, "="); ok {
			s.set(key, value)
		}
	}
	return s
}

// m4a walks the boxes moov, udta, meta and ilst, where such files keep notes.
func m4a(in io.ReadSeeker) (Song, error) {
	end, err := in.Seek(0, io.SeekEnd)
	if err != nil {
		return Song{}, err
	}
	var at int64
	for range 200 {
		var h [16]byte
		if _, err := in.Seek(at, io.SeekStart); err != nil || at+8 > end {
			return Song{}, err
		}
		n, _ := io.ReadFull(in, h[:])
		if n < 8 {
			return Song{}, nil
		}
		size, head := int64(binary.BigEndian.Uint32(h[:])), int64(8)
		if size == 1 && n == 16 {
			size, head = int64(binary.BigEndian.Uint64(h[8:])), 16
		}
		if size < head || size > end-at {
			return Song{}, nil
		}
		if string(h[4:8]) == "moov" {
			b := make([]byte, min(size-head, maxTag))
			if _, err := in.Seek(at+head, io.SeekStart); err != nil {
				return Song{}, err
			}
			n, _ := io.ReadFull(in, b)
			b = boxIn(boxIn(b[:n], "udta"), "meta")
			if len(b) < 4 {
				return Song{}, nil
			}
			return ilst(boxIn(b[4:], "ilst")), nil
		}
		at += size
	}
	return Song{}, nil
}

// parts calls do with each box in b, until it returns false.
func parts(b []byte, do func(name string, content []byte) bool) {
	for len(b) >= 8 {
		size := binary.BigEndian.Uint32(b)
		if size < 8 || uint64(size) > uint64(len(b)) || !do(string(b[4:8]), b[8:size]) {
			return
		}
		b = b[size:]
	}
}

func boxIn(b []byte, want string) (out []byte) {
	parts(b, func(name string, content []byte) bool {
		if name == want {
			out = content
			return false
		}
		return true
	})
	return out
}

func ilst(b []byte) (s Song) {
	parts(b, func(name string, content []byte) bool {
		data := boxIn(content, "data")
		if len(data) <= 8 {
			return true
		}
		if data = data[8:]; name == "trkn" && len(data) >= 4 {
			s.Track = int(binary.BigEndian.Uint16(data[2:]))
			return true
		}
		s.set("M4A "+name[1:], string(data)) // the first byte is a © sign
		return true
	})
	return s
}
