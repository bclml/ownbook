// Package media understands just enough of photos and videos to sort and show
// them: what a file is, when it was made, and how to draw it small.
package media

import (
	"bytes"
	"encoding/binary"
	"path"
	"strings"
	"time"
)

// Kind is what a file is to a person.
type Kind string

const (
	Photo    Kind = "photo"
	Video    Kind = "video"
	Music    Kind = "music"
	Document Kind = "document"
	Other    Kind = "other"
)

var kinds = map[string]Kind{}

func init() {
	for kind, list := range map[Kind]string{
		Photo:    "jpg jpeg jfif png gif webp heic heif avif bmp tif tiff dng cr2 cr3 nef arw raf orf rw2",
		Video:    "mp4 m4v mov 3gp avi mkv webm mpg mpeg wmv mts m2ts",
		Music:    "mp3 m4a aac flac ogg opus wav wma",
		Document: "pdf doc docx odt rtf txt md xls xlsx ods csv ppt pptx odp epub pages numbers key",
	} {
		for _, ext := range strings.Fields(list) {
			kinds[ext] = kind
		}
	}
}

func extension(name string) string {
	return strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
}

// KindOf goes by the file's name.
func KindOf(name string) Kind {
	if k, ok := kinds[extension(name)]; ok {
		return k
	}
	return Other
}

// shown are the types a browser can safely show by itself. Anything that could
// run a program inside YourBook's page, such as HTML or SVG, is never here.
var shown = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "jfif": "image/jpeg", "png": "image/png", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif", "bmp": "image/bmp", "heic": "image/heic", "heif": "image/heif",
	"mp4": "video/mp4", "m4v": "video/mp4", "mov": "video/mp4", "webm": "video/webm", "3gp": "video/3gpp",
	"mp3": "audio/mpeg", "m4a": "audio/mp4", "aac": "audio/aac", "flac": "audio/flac", "ogg": "audio/ogg", "opus": "audio/ogg", "wav": "audio/wav",
}

// ShownAs returns the type to show a file as, or nothing if it should only be
// downloaded.
func ShownAs(name string) string { return shown[extension(name)] }

// Taken finds when a photo or video was made, from a part of the file. It
// returns zero when that part does not say.
func Taken(name string, part []byte) time.Time {
	var t time.Time
	switch KindOf(name) {
	case Photo:
		t = readExif(part).taken
	case Video:
		t = movieTime(part)
	}
	// Cameras whose clock was never set say 1970, 1980 or 2000-01-01.
	if t.Year() < 1985 || t.After(time.Now().Add(48*time.Hour)) {
		return time.Time{}
	}
	return t.UTC()
}

// movieTime reads the header of MP4 and QuickTime files, which counts seconds
// since 1904.
func movieTime(b []byte) time.Time {
	at := bytes.Index(b, []byte("mvhd"))
	if at < 0 || at+16 > len(b) {
		return time.Time{}
	}
	b = b[at+4:]
	var seconds uint64
	switch b[0] {
	case 0:
		seconds = uint64(binary.BigEndian.Uint32(b[4:]))
	case 1:
		seconds = binary.BigEndian.Uint64(b[4:])
	}
	if seconds == 0 || seconds > 1<<33 {
		return time.Time{}
	}
	return time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(seconds) * time.Second)
}

type exif struct {
	taken time.Time
	turn  int // 1 to 8, as cameras number them
}

const (
	tagTurn     = 0x0112
	tagDetails  = 0x8769
	tagTaken    = 0x9003
	tagTimezone = 0x9011
	maxTags     = 512
)

// readExif reads the notes cameras leave in JPEG and HEIC files.
func readExif(b []byte) exif {
	var out exif
	at := bytes.Index(b, []byte("Exif\x00\x00"))
	if at < 0 {
		return out
	}
	b = b[at+6:]
	if len(b) < 8 {
		return out
	}
	var order binary.ByteOrder
	switch string(b[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return out
	}
	var when, zone string
	text := func(entry []byte) string {
		n := uint64(order.Uint32(entry[4:]))
		from := uint64(order.Uint32(entry[8:]))
		if n <= 4 || n > 64 || from+n > uint64(len(b)) {
			return ""
		}
		return strings.TrimRight(string(b[from:from+n]), "\x00 ")
	}
	read := func(from uint64, each func(tag uint16, entry []byte)) {
		if from+2 > uint64(len(b)) {
			return
		}
		count := uint64(order.Uint16(b[from:]))
		for i := range min(count, maxTags) {
			start := from + 2 + 12*i
			if start+12 > uint64(len(b)) {
				return
			}
			entry := b[start : start+12]
			each(order.Uint16(entry), entry)
		}
	}
	read(uint64(order.Uint32(b[4:])), func(tag uint16, entry []byte) {
		switch tag {
		case tagTurn:
			out.turn = int(order.Uint16(entry[8:]))
		case tagDetails:
			read(uint64(order.Uint32(entry[8:])), func(tag uint16, entry []byte) {
				switch tag {
				case tagTaken:
					when = text(entry)
				case tagTimezone:
					zone = text(entry)
				}
			})
		}
	})
	if t, err := time.Parse("2006:01:02 15:04:05-07:00", when+zone); err == nil {
		out.taken = t
	} else if t, err := time.ParseInLocation("2006:01:02 15:04:05", when, time.Local); err == nil {
		out.taken = t
	}
	return out
}
