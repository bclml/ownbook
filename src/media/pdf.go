package media

import (
	"bytes"
	"compress/zlib"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// A PDF is a pile of numbered objects. Pages point to their fonts and to the
// instructions that draw them, and some of those instructions show text. Each
// font can use its own numbers for letters, with a list of what they mean.
//
// This reads the objects by looking for them instead of trusting the file's own
// index, so it also works for slightly damaged files. Scanned pages have no
// text, and locked PDFs are skipped.

type pdf struct {
	objects map[int]pdfObject
	room    int // bytes that may still be unpacked
	letters int // letters that fonts may still explain
	fonts   map[int]*pdfFont
}

type pdfObject struct{ dict, stream []byte }

type pdfFont struct {
	letters map[int]string
	wide    bool // two bytes per letter
	unknown bool // no way to tell what the numbers mean
}

var (
	pdfStart  = regexp.MustCompile(`(?:^|[\s])(\d{1,9})\s+\d{1,5}\s+obj\b`)
	pdfRef    = regexp.MustCompile(`(\d{1,9})\s+\d{1,5}\s+R\b`)
	pdfNamed  = regexp.MustCompile(`/([^\s/<>\[\]()]+)\s+(\d{1,9})\s+\d{1,5}\s+R\b`)
	pdfLocked = regexp.MustCompile(`/Encrypt\s*(\d+\s+\d+\s+R|<<)`)
	pdfPage   = regexp.MustCompile(`/Type\s*/Page\b[^s]`)
	pdfForm   = regexp.MustCompile(`/Subtype\s*/Form\b`)
	pdfPacked = regexp.MustCompile(`/Type\s*/ObjStm\b`)
	pdfFilter = regexp.MustCompile(`/Filter\s*(?:\[\s*)?/(\w+)`)
	cmapPart  = regexp.MustCompile(`(?s)begin(codespacerange|bfchar|bfrange)(.*?)end`)
	cmapPiece = regexp.MustCompile(`<([0-9a-fA-F\s]*)>|\[|\]`)
)

func number(s string, base int) int {
	n, _ := strconv.ParseInt(s, base, 32)
	return int(n)
}

func pdfText(data []byte) string {
	if pdfLocked.Match(data) {
		return ""
	}
	p := &pdf{objects: map[int]pdfObject{}, room: maxUnpacked, letters: 1 << 20, fonts: map[int]*pdfFont{}}
	starts := pdfStart.FindAllSubmatchIndex(data, -1)
	var packed []pdfObject
	for i, at := range starts {
		end := len(data)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		body := data[at[1]:end]
		o := pdfObject{dict: body}
		if s := bytes.Index(body, []byte("stream")); s >= 0 {
			o.dict = body[:s]
			o.stream = bytes.TrimPrefix(bytes.TrimPrefix(body[s+6:], []byte("\r")), []byte("\n"))
			if e := bytes.LastIndex(o.stream, []byte("endstream")); e >= 0 {
				o.stream = o.stream[:e]
			}
		}
		p.objects[number(string(data[at[2]:at[3]]), 10)] = o
		if pdfPacked.Match(o.dict) {
			packed = append(packed, o)
		}
	}
	for _, o := range packed {
		p.unpack(o)
	}
	var out strings.Builder
	for _, o := range p.objects {
		switch {
		case o.stream != nil && pdfForm.Match(o.dict):
			p.read(p.content(o), p.fontsOf(o.dict, 0), &out)
		case o.stream == nil && pdfPage.Match(append(bytes.Clone(o.dict), ' ')):
			var content []byte
			for _, ref := range pdfRef.FindAllSubmatch(p.value(o.dict, "/Contents"), -1) {
				part := p.objects[number(string(ref[1]), 10)]
				if part.stream == nil { // a list of parts
					for _, ref := range pdfRef.FindAllSubmatch(part.dict, -1) {
						content = append(append(content, p.content(p.objects[number(string(ref[1]), 10)])...), ' ')
					}
					continue
				}
				content = append(append(content, p.content(part)...), ' ')
			}
			p.read(content, p.fontsOf(o.dict, 0), &out)
		}
	}
	return out.String()
}

// unpack adds the objects that are stored together in one stream.
func (p *pdf) unpack(o pdfObject) {
	all := p.content(o)
	first := number(string(p.value(o.dict, "/First")), 10)
	if first <= 0 || first > len(all) {
		return
	}
	index := bytes.Fields(all[:first])
	for i := 0; i+1 < len(index); i += 2 {
		from, to := first+number(string(index[i+1]), 10), len(all)
		if i+3 < len(index) {
			to = first + number(string(index[i+3]), 10)
		}
		if from < first || to > len(all) || from > to {
			continue
		}
		id := number(string(index[i]), 10)
		if _, newer := p.objects[id]; !newer {
			p.objects[id] = pdfObject{dict: all[from:to]}
		}
	}
}

func (p *pdf) content(o pdfObject) []byte {
	f := pdfFilter.FindSubmatch(o.dict)
	if f == nil {
		// Also counted: a page can ask for the same part over and over.
		if p.room -= len(o.stream); p.room < 0 {
			return nil
		}
		return o.stream
	}
	if string(f[1]) != "FlateDecode" || p.room <= 0 {
		return nil
	}
	in, err := zlib.NewReader(bytes.NewReader(o.stream))
	if err != nil {
		return nil
	}
	out, _ := io.ReadAll(io.LimitReader(in, int64(p.room))) // what there is, is enough
	p.room -= len(out)
	return out
}

// value finds what belongs to a name in a dictionary.
func (p *pdf) value(dict []byte, name string) []byte {
	for from := 0; ; {
		at := bytes.Index(dict[from:], []byte(name))
		if at < 0 {
			return nil
		}
		rest := dict[from+at+len(name):]
		from += at + len(name)
		if len(rest) == 0 || strings.IndexByte(" \r\n\t\x00/<[(", rest[0]) < 0 {
			continue // a longer name that starts the same
		}
		rest = bytes.TrimLeft(rest, " \r\n\t\x00")
		depth := 0
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case '<', '[':
				depth++
			case '>', ']':
				if depth--; depth == 0 {
					return rest[:i+1]
				} else if depth < 0 {
					return rest[:i]
				}
			case '/':
				if depth == 0 && i > 0 {
					return rest[:i]
				}
			}
		}
		return rest
	}
}

// follow returns a dictionary, wherever it is kept.
func (p *pdf) follow(v []byte) []byte {
	if ref := pdfRef.FindSubmatch(v); ref != nil && !bytes.HasPrefix(v, []byte("<<")) {
		return p.objects[number(string(ref[1]), 10)].dict
	}
	return v
}

// fontsOf finds the fonts of a page. They can also belong to a group of pages.
func (p *pdf) fontsOf(dict []byte, depth int) map[string]*pdfFont {
	resources := p.follow(p.value(dict, "/Resources"))
	if resources == nil {
		if parent := p.value(dict, "/Parent"); parent != nil && depth < 20 {
			return p.fontsOf(p.follow(parent), depth+1)
		}
	}
	out := map[string]*pdfFont{}
	for _, m := range pdfNamed.FindAllSubmatch(p.follow(p.value(resources, "/Font")), -1) {
		id := number(string(m[2]), 10)
		if p.fonts[id] == nil {
			p.fonts[id] = p.font(p.objects[id].dict)
		}
		out[string(m[1])] = p.fonts[id]
	}
	return out
}

func (p *pdf) font(dict []byte) *pdfFont {
	f := &pdfFont{wide: bytes.Contains(dict, []byte("/Type0"))}
	ref := pdfRef.FindSubmatch(p.value(dict, "/ToUnicode"))
	if ref == nil {
		f.unknown = f.wide
		return f
	}
	f.letters = map[int]string{}
	for _, part := range cmapPart.FindAllSubmatch(p.content(p.objects[number(string(ref[1]), 10)]), -1) {
		var pieces []string // hex numbers, and brackets
		for _, m := range cmapPiece.FindAllSubmatch(part[2], -1) {
			if m[0][0] == '<' {
				pieces = append(pieces, string(bytes.Join(bytes.Fields(m[1]), nil)))
			} else {
				pieces = append(pieces, string(m[0]))
			}
		}
		switch string(part[1]) {
		case "codespacerange":
			if len(pieces) > 0 {
				f.wide = len(pieces[0]) > 2
			}
		case "bfchar":
			for i := 0; i+1 < len(pieces); i += 2 {
				f.letters[number(pieces[i], 16)] = hexText(pieces[i+1])
			}
		case "bfrange":
			for i := 0; i+2 < len(pieces); i += 3 {
				from, to := number(pieces[i], 16), number(pieces[i+1], 16)
				if pieces[i+2] == "[" {
					for i += 3; i < len(pieces) && pieces[i] != "]"; i++ {
						f.letters[from] = hexText(pieces[i])
						from++
					}
					i -= 2
					continue
				}
				first := []rune(hexText(pieces[i+2]))
				for n := from; n <= to && n-from < 1<<16 && len(first) > 0 && p.letters > 0; n++ {
					p.letters -= len(first)
					f.letters[n] = string(first)
					first[len(first)-1]++
				}
			}
		}
	}
	return f
}

func hexText(s string) string {
	var out []byte
	for i := 0; i+1 < len(s); i += 2 {
		out = append(out, byte(number(s[i:i+2], 16)))
	}
	return utf16Text(out, true)
}

func utf16Text(data []byte, big bool) string {
	units := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		a, b := uint16(data[i]), uint16(data[i+1])
		if !big {
			a, b = b, a
		}
		units = append(units, a<<8|b)
	}
	return string(utf16.Decode(units))
}

func (f *pdfFont) text(s []byte) string {
	if f == nil || !f.unknown && f.letters == nil {
		return latin(s)
	}
	if f.unknown {
		return ""
	}
	var out strings.Builder
	step := 1
	if f.wide {
		step = 2
	}
	for i := 0; i+step <= len(s); i += step {
		n := int(s[i])
		if f.wide {
			n = n<<8 | int(s[i+1])
		}
		out.WriteString(f.letters[n])
	}
	return out.String()
}

// read follows the drawing instructions and writes down the text they show.
func (p *pdf) read(in []byte, fonts map[string]*pdfFont, out *strings.Builder) {
	var font *pdfFont
	name := ""
	inList := false
	for i := 0; i < len(in) && out.Len() < maxUnpacked; {
		switch c := in[i]; {
		case c == '(':
			s, n := pdfString(in[i:])
			out.WriteString(font.text(s))
			i += n
		case c == '<' && i+1 < len(in) && in[i+1] != '<':
			end := bytes.IndexByte(in[i:], '>')
			if end < 0 {
				return
			}
			var s []byte
			hex := bytes.Join(bytes.Fields(in[i+1:i+end]), nil)
			for k := 0; k+1 < len(hex); k += 2 {
				s = append(s, byte(number(string(hex[k:k+2]), 16)))
			}
			out.WriteString(font.text(s))
			i += end + 1
		case c == '[' || c == ']':
			inList = c == '['
			i++
		case c == '/':
			n := 1 + wordEnd(in[i+1:])
			name = string(in[i+1 : i+n])
			i += n
		case c <= ' ' || strings.IndexByte("<>{}%)", c) >= 0:
			i++
		default:
			n := max(1, wordEnd(in[i:]))
			word := string(in[i : i+n])
			i += n
			if inList {
				// A big step to the right between letters is a space.
				if v, err := strconv.ParseFloat(word, 64); err == nil && v < -180 {
					out.WriteByte(' ')
				}
				continue
			}
			switch word {
			case "Tf":
				font = fonts[name]
			case "Td", "TD", "Tm", "T*", "ET", "'", `"`:
				out.WriteByte(' ')
			case "ID": // a small picture inside the instructions
				end := bytes.Index(in[i:], []byte("EI"))
				if end < 0 {
					return
				}
				i += end + 2
			}
		}
	}
}

func wordEnd(b []byte) int {
	n := bytes.IndexAny(b, " \r\n\t\x00\f/<>[](){}%")
	if n < 0 {
		return len(b)
	}
	return n
}

// pdfString reads text between round brackets, and how long it was.
func pdfString(in []byte) (out []byte, n int) {
	depth := 0
	for n < len(in) {
		c := in[n]
		n++
		switch c {
		case '(':
			if depth++; depth == 1 {
				continue
			}
		case ')':
			if depth--; depth == 0 {
				return out, n
			}
		case '\\':
			if n >= len(in) {
				return out, n
			}
			c = in[n]
			n++
			switch {
			case c == 'n' || c == 'r' || c == 't':
				c = ' '
			case c == '\r' || c == '\n':
				continue
			case c >= '0' && c <= '7':
				v := int(c - '0')
				for k := 0; k < 2 && n < len(in) && in[n] >= '0' && in[n] <= '7'; k++ {
					v = v*8 + int(in[n]-'0')
					n++
				}
				c = byte(v)
			}
		}
		out = append(out, c)
	}
	return out, n
}
