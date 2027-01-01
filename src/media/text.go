package media

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The words in a document make it possible to find it again. They stay on this
// person's box. What a document looks like doesn't matter here, so this only
// collects text, and a document that can't be read just isn't found by its words.

const (
	maxDocument = 60 << 20 // bytes read
	maxUnpacked = 80 << 20 // a small file can unpack into an enormous one
	maxWords    = 40 << 10 // bytes of different words kept per document
)

// ErrNoText means this kind of file has no words YourBook can read.
var ErrNoText = errors.New("no text in this kind of file")

// inside says which parts of a zipped document hold its text.
var inside = map[string]*regexp.Regexp{
	"docx": regexp.MustCompile(`^word/(document|footnotes|endnotes|header\d*|footer\d*)\.xml$`),
	"xlsx": regexp.MustCompile(`^xl/(sharedStrings|worksheets/sheet\d+)\.xml$`),
	"pptx": regexp.MustCompile(`^ppt/(slides|notesSlides)/[^/]+\.xml$`),
	"odt":  regexp.MustCompile(`^content\.xml$`),
	"ods":  regexp.MustCompile(`^content\.xml$`),
	"odp":  regexp.MustCompile(`^content\.xml$`),
	"epub": regexp.MustCompile(`(?i)\.x?html?$`),
}

// Words returns the different words in a document, in lower case.
func Words(name string, in io.Reader) (words string, err error) {
	// These files come from anywhere. A broken one must not stop YourBook.
	defer func() {
		if recover() != nil {
			words, err = "", ErrNoText
		}
	}()
	ext := extension(name)
	parts := inside[ext]
	if parts == nil && !slices.Contains([]string{"txt", "md", "csv", "rtf", "pdf"}, ext) {
		return "", ErrNoText
	}
	data, err := io.ReadAll(io.LimitReader(in, maxDocument+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxDocument {
		return "", ErrNoText
	}
	var text string
	switch {
	case parts != nil:
		text, err = zipped(data, parts)
	case ext == "pdf":
		text = pdfText(data)
	case ext == "rtf":
		text = rtfText(data)
	default:
		text = plainText(data)
	}
	return different(text), err
}

func plainText(data []byte) string {
	if len(data) >= 2 && (data[0] == 0xff && data[1] == 0xfe || data[0] == 0xfe && data[1] == 0xff) {
		return utf16Text(data[2:], data[0] == 0xfe)
	}
	if utf8.Valid(data) {
		return string(data)
	}
	return latin(data)
}

func latin(data []byte) string {
	out := make([]rune, len(data))
	for i, b := range data {
		out[i] = rune(b)
	}
	return string(out)
}

func zipped(data []byte, parts *regexp.Regexp) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrNoText
	}
	var out strings.Builder
	room := int64(maxUnpacked)
	for _, f := range z.File {
		if !parts.MatchString(path.Clean(f.Name)) || room <= 0 {
			continue
		}
		in, err := f.Open()
		if err != nil {
			continue
		}
		limited := &io.LimitedReader{R: in, N: room}
		xmlText(limited, &out)
		room = limited.N
		in.Close()
	}
	return out.String(), nil
}

// xmlText collects what is between the tags. A word can be spread over several
// pieces with different looks, so only the end of a paragraph or cell is a gap.
func xmlText(in io.Reader, out *strings.Builder) {
	d := xml.NewDecoder(in)
	d.Strict = false
	d.AutoClose, d.Entity = xml.HTMLAutoClose, xml.HTMLEntity
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	skip := 0
	for {
		t, err := d.Token()
		if err != nil {
			return
		}
		switch t := t.(type) {
		case xml.StartElement:
			if t.Name.Local == "script" || t.Name.Local == "style" {
				skip++
			}
			if slices.Contains([]string{"tab", "br", "s"}, t.Name.Local) {
				out.WriteByte(' ')
			}
		case xml.EndElement:
			if (t.Name.Local == "script" || t.Name.Local == "style") && skip > 0 {
				skip--
			}
			if !slices.Contains([]string{"t", "r", "span", "b", "i", "em", "strong", "a", "rPr"}, t.Name.Local) {
				out.WriteByte(' ')
			}
		case xml.CharData:
			if skip == 0 {
				out.Write(t)
			}
		}
	}
}

var (
	rtfHidden = regexp.MustCompile(`\{\\\*[^{}]*\}|\{\\(fonttbl|colortbl|stylesheet|info|pict)[^{}]*(\{[^{}]*\}[^{}]*)*\}`)
	rtfByte   = regexp.MustCompile(`\\'([0-9a-fA-F]{2})`)
	rtfLetter = regexp.MustCompile(`\\u(-?\d+) ?\??`)
	rtfWord   = regexp.MustCompile(`\\[a-zA-Z]+-?\d* ?|\\[^a-zA-Z]|[{}]`)
)

func rtfText(data []byte) string {
	s := rtfHidden.ReplaceAllString(latin(data), " ")
	s = rtfByte.ReplaceAllStringFunc(s, func(m string) string { return string(rune(number(m[2:], 16))) })
	s = rtfLetter.ReplaceAllStringFunc(s, func(m string) string {
		n := number(rtfLetter.FindStringSubmatch(m)[1], 10)
		return string(rune(uint16(n)))
	})
	return rtfWord.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, `\par`) || strings.HasPrefix(m, `\tab`) || strings.HasPrefix(m, `\line`) || strings.HasPrefix(m, `\cell`) {
			return " "
		}
		return ""
	})
}

// different keeps each word once.
func different(text string) string {
	var out strings.Builder
	seen := map[string]bool{}
	for w := range strings.FieldsFuncSeq(strings.ToLower(text), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == utf8.RuneError }) {
		w = strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
		if len(w) < 2 || len(w) > 100 || seen[w] {
			continue
		}
		if out.Len()+len(w) > maxWords {
			break
		}
		seen[w] = true
		out.WriteString(w)
		out.WriteByte(' ')
	}
	return out.String()
}
