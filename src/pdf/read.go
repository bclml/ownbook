// Package pdf changes PDF files: it puts pages together, takes them apart,
// turns them, fills in forms, and writes, highlights or signs on them.
// Everything happens on the box. The original file is never changed; each
// change gives a new one.
//
// A PDF is a pile of numbered objects that refer to each other. Like the
// reader in package media, this finds them by looking for them, in the order
// they were written, so it also works for files with a damaged index.
package pdf

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
)

type (
	name   string
	ref    int
	dict   map[string]any
	text   []byte
	raw    string // a number, true, false or null, as it was written
	stream struct {
		dict dict
		data []byte // as in the file
	}
)

const (
	// MaxFile is the largest file that is read.
	MaxFile     = 200 << 20
	maxUnpacked = 500 << 20
	maxDepth    = 100
	maxPages    = 20000
)

// Doc is an opened file.
type Doc struct {
	objects map[int]any
	root    dict
	pages   []page
	room    int
}

type page struct {
	id   int
	dict dict // with what it inherits
}

var (
	errBad    = errors.New("this PDF is damaged")
	errLocked = errors.New("this PDF is locked with a password")
	start     = regexp.MustCompile(`(\d{1,9})[ \r\n\t\x00\f]+\d{1,5}[ \r\n\t\x00\f]+obj\b|\btrailer\b`)
)

// Open reads a file.
func Open(data []byte) (*Doc, error) {
	if !bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-")) {
		return nil, errors.New("this is not a PDF")
	}
	d := &Doc{objects: map[int]any{}, room: maxUnpacked}
	var root any
	for at := 0; at < len(data); {
		m := start.FindSubmatchIndex(data[at:])
		if m == nil {
			break
		}
		p := &parser{in: data, at: at + m[1]}
		if m[2] < 0 { // a trailer
			if t, ok := p.value(0).(dict); ok {
				if t["Encrypt"] != nil {
					return nil, errLocked
				}
				if t["Root"] != nil {
					root = t["Root"]
				}
			}
			at = max(p.at, at+m[1])
			continue
		}
		id, _ := strconv.Atoi(string(data[at+m[2] : at+m[3]]))
		v := p.value(0)
		if h, ok := v.(dict); ok {
			if s, ok := p.stream(h, d); ok {
				v = s
				switch h["Type"] {
				case name("XRef"):
					if h["Encrypt"] != nil {
						return nil, errLocked
					}
					if h["Root"] != nil {
						root = h["Root"]
					}
				case name("ObjStm"):
					d.unpack(s)
				}
			}
		}
		d.objects[id] = v
		at = max(p.at, at+m[1])
	}
	d.root, _ = d.get(root).(dict)
	if d.root == nil || d.root["Pages"] == nil {
		for _, o := range d.objects {
			if c, ok := o.(dict); ok && c["Type"] == name("Catalog") && c["Pages"] != nil {
				d.root = c
			}
		}
	}
	if d.root == nil {
		return nil, errBad
	}
	d.walk(d.root["Pages"], dict{}, map[int]bool{}, 0)
	if len(d.pages) == 0 {
		return nil, errBad
	}
	return d, nil
}

// Pages is how many there are.
func (d *Doc) Pages() int { return len(d.pages) }

func (d *Doc) get(v any) any {
	for range 20 {
		r, ok := v.(ref)
		if !ok {
			return v
		}
		v = d.objects[int(r)]
	}
	return nil
}

func (d *Doc) dict(v any) dict {
	switch v := d.get(v).(type) {
	case dict:
		return v
	case *stream:
		return v.dict
	}
	return nil
}

func (d *Doc) array(v any) []any { a, _ := d.get(v).([]any); return a }

func (d *Doc) number(v any) float64 {
	r, _ := d.get(v).(raw)
	n, _ := strconv.ParseFloat(string(r), 64)
	return n
}

var inherited = []string{"Resources", "MediaBox", "CropBox", "Rotate"}

func (d *Doc) walk(v any, from dict, seen map[int]bool, depth int) {
	r, _ := v.(ref)
	p := d.dict(v)
	if p == nil || seen[int(r)] && r != 0 || depth > maxDepth || len(d.pages) >= maxPages {
		return
	}
	seen[int(r)] = true
	here := dict{}
	for _, k := range inherited {
		if here[k] = from[k]; p[k] != nil {
			here[k] = p[k]
		}
	}
	if kids := d.array(p["Kids"]); kids != nil && p["Type"] != name("Page") {
		for _, k := range kids {
			d.walk(k, here, seen, depth+1)
		}
		return
	}
	if kind, ok := p["Type"].(name); ok && kind != "Page" {
		return // a damaged file can point anywhere
	}
	full := dict{}
	for k, v := range p {
		full[k] = v
	}
	for k, v := range here {
		if v != nil {
			full[k] = v
		}
	}
	d.pages = append(d.pages, page{int(r), full})
}

func (d *Doc) unpack(s *stream) {
	all, err := d.plain(s)
	first, count := int(d.number(s.dict["First"])), int(d.number(s.dict["N"]))
	if err != nil || first <= 0 || first > len(all) {
		return
	}
	index := bytes.Fields(all[:first])
	for i := 0; i+1 < len(index) && i/2 < count; i += 2 {
		id, err1 := strconv.Atoi(string(index[i]))
		at, err2 := strconv.Atoi(string(index[i+1]))
		if err1 != nil || err2 != nil || at < 0 || first+at >= len(all) {
			continue
		}
		d.objects[id] = (&parser{in: all, at: first + at}).value(0)
	}
}

// plain unpacks a stream. Only the usual kind is needed here; pictures are
// copied as they are.
func (d *Doc) plain(s *stream) ([]byte, error) {
	f := d.get(s.dict["Filter"])
	if a, ok := f.([]any); ok && len(a) == 1 {
		f = d.get(a[0])
	} else if ok && len(a) == 0 {
		f = nil
	}
	if f == nil {
		return s.data, nil
	}
	parameters := d.dict(s.dict["DecodeParms"])
	if f != name("FlateDecode") || parameters != nil && d.number(parameters["Predictor"]) > 1 {
		return nil, errBad
	}
	in, err := zlib.NewReader(bytes.NewReader(s.data))
	if err != nil {
		return nil, err
	}
	out, _ := io.ReadAll(io.LimitReader(in, int64(d.room))) // what there is, is enough
	if d.room -= len(out); d.room <= 0 {
		return nil, errors.New("this PDF is too big")
	}
	return out, nil
}

type parser struct {
	in []byte
	at int
}

const delimiters = "()<>[]{}/%"

func space(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == 0 || c == '\f'
}

func (p *parser) skip() {
	for p.at < len(p.in) {
		if c := p.in[p.at]; c == '%' {
			for p.at < len(p.in) && p.in[p.at] != '\n' && p.in[p.at] != '\r' {
				p.at++
			}
		} else if !space(c) {
			return
		} else {
			p.at++
		}
	}
}

func (p *parser) word() string {
	from := p.at
	for p.at < len(p.in) && !space(p.in[p.at]) && bytes.IndexByte([]byte(delimiters), p.in[p.at]) < 0 {
		p.at++
	}
	return string(p.in[from:p.at])
}

var (
	whole  = regexp.MustCompile(`^\d{1,9}$`)
	isRef  = regexp.MustCompile(`^[ \r\n\t\x00\f]+\d{1,5}[ \r\n\t\x00\f]+R\b`)
	number = regexp.MustCompile(`^[+-]*\d*\.?\d*$`)
)

// value reads one thing. It gives nil for null, and for what it doesn't know.
func (p *parser) value(depth int) any {
	p.skip()
	if p.at >= len(p.in) || depth > maxDepth {
		p.at = len(p.in)
		return nil
	}
	switch c := p.in[p.at]; {
	case bytes.HasPrefix(p.in[p.at:], []byte("<<")):
		p.at += 2
		out := dict{}
		for {
			p.skip()
			if p.at >= len(p.in) {
				return out
			}
			if bytes.HasPrefix(p.in[p.at:], []byte(">>")) {
				p.at += 2
				return out
			}
			if p.in[p.at] != '/' {
				return out // damaged
			}
			k, _ := p.value(depth + 1).(name)
			if v := p.value(depth + 1); v != nil {
				out[string(k)] = v
			}
		}
	case c == '[':
		p.at++
		out := []any{}
		for {
			p.skip()
			if p.at >= len(p.in) {
				return out
			}
			if p.in[p.at] == ']' {
				p.at++
				return out
			}
			before := p.at
			out = append(out, p.value(depth+1))
			if p.at == before {
				return out // damaged
			}
		}
	case c == '/':
		p.at++
		return name(p.word())
	case c == '(':
		return p.round()
	case c == '<':
		p.at++
		hex := []byte{}
		for ; p.at < len(p.in) && p.in[p.at] != '>'; p.at++ {
			if !space(p.in[p.at]) {
				hex = append(hex, p.in[p.at])
			}
		}
		p.at++
		if len(hex)%2 == 1 {
			hex = append(hex, '0')
		}
		out := text{}
		for i := 0; i < len(hex); i += 2 {
			n, _ := strconv.ParseUint(string(hex[i:i+2]), 16, 8)
			out = append(out, byte(n))
		}
		return out
	default:
		w := p.word()
		switch {
		case whole.MatchString(w):
			if m := isRef.FindIndex(p.in[p.at:min(len(p.in), p.at+40)]); m != nil {
				p.at += m[1]
				n, _ := strconv.Atoi(w)
				return ref(n)
			}
			return raw(w)
		case w == "true" || w == "false" || w != "" && number.MatchString(w):
			return raw(w)
		}
		return nil
	}
}

func (p *parser) round() text {
	out, depth := text{}, 0
	for p.at < len(p.in) {
		c := p.in[p.at]
		p.at++
		switch c {
		case '(':
			if depth++; depth == 1 {
				continue
			}
		case ')':
			if depth--; depth == 0 {
				return out
			}
		case '\\':
			if p.at >= len(p.in) {
				return out
			}
			c = p.in[p.at]
			p.at++
			switch c {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case '\r':
				if p.at < len(p.in) && p.in[p.at] == '\n' {
					p.at++
				}
				continue
			case '\n':
				continue
			default:
				if c >= '0' && c <= '7' {
					n := int(c - '0')
					for i := 0; i < 2 && p.at < len(p.in) && p.in[p.at] >= '0' && p.in[p.at] <= '7'; i++ {
						n = n*8 + int(p.in[p.at]-'0')
						p.at++
					}
					c = byte(n)
				}
			}
		}
		out = append(out, c)
	}
	return out
}

func (p *parser) stream(h dict, d *Doc) (*stream, bool) {
	p.skip()
	if !bytes.HasPrefix(p.in[min(p.at, len(p.in)):], []byte("stream")) {
		return nil, false
	}
	p.at += 6
	if bytes.HasPrefix(p.in[p.at:], []byte("\r\n")) {
		p.at += 2
	} else if p.at < len(p.in) && (p.in[p.at] == '\n' || p.in[p.at] == '\r') {
		p.at++
	}
	from, end := p.at, []byte("endstream")
	// The length says where it ends, if it is right.
	if n := int(d.number(h["Length"])); n > 0 && from+n <= len(p.in) {
		rest := bytes.TrimLeft(p.in[from+n:min(len(p.in), from+n+20)], " \r\n\t")
		if bytes.HasPrefix(rest, end) {
			p.at = from + n + 9
			return &stream{h, p.in[from : from+n]}, true
		}
	}
	n := bytes.Index(p.in[from:], end)
	if n < 0 {
		p.at = len(p.in)
		return &stream{h, p.in[from:]}, true
	}
	p.at = from + n + 9
	data := p.in[from : from+n]
	data = bytes.TrimSuffix(bytes.TrimSuffix(data, []byte("\n")), []byte("\r"))
	return &stream{h, slices.Clip(data)}, true
}
