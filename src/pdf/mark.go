package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"maps"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Mark is something put on a page. Places and sizes are parts of the page as it
// is seen, from 0 to 1, from the top left.
type Mark struct {
	Page   int     `json:"page"`
	Kind   string  `json:"kind"` // "text", "highlight", "box" or "picture"
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Text   string  `json:"text,omitempty"`
	Size   float64 `json:"size,omitempty"` // of letters, in points
}

// Put draws marks over pages. The picture is for marks of that kind, such as a
// signature.
func (d *Doc) Put(marks []Mark, picture image.Image) error {
	var stamp ref
	if picture != nil {
		stamp = d.picture(picture)
	}
	font := d.add(dict{"Type": name("Font"), "Subtype": name("Type1"), "BaseFont": name("Helvetica"), "Encoding": name("WinAnsiEncoding")})
	through := d.add(dict{"Type": name("ExtGState"), "BM": name("Multiply")})
	for n := range d.pages {
		p := &d.pages[n]
		var draw strings.Builder
		for _, m := range marks {
			if m.Page != n {
				continue
			}
			if m.Kind == "picture" && stamp == 0 {
				return errors.New("there is no signature yet")
			}
			if !(m.X >= 0 && m.X <= 1 && m.Y >= 0 && m.Y <= 1 && m.Width >= 0 && m.Width <= 1 && m.Height >= 0 && m.Height <= 1) {
				return errors.New("a mark is outside the page")
			}
			d.draw(&draw, *p, m)
		}
		if draw.Len() == 0 {
			continue
		}
		// What was there may leave things changed, so it is fenced in.
		before, after := d.add(pack(dict{}, []byte("q\n"))), d.add(pack(dict{}, []byte("\nQ\n"+draw.String())))
		content := []any{before}
		if old := d.array(p.dict["Contents"]); old != nil {
			content = append(content, old...)
		} else if p.dict["Contents"] != nil {
			content = append(content, p.dict["Contents"])
		}
		p.dict["Contents"] = append(content, after)
		resources := maps.Clone(d.dict(p.dict["Resources"]))
		if resources == nil {
			resources = dict{}
		}
		with := func(kind, key string, v any) {
			all := maps.Clone(d.dict(resources[kind]))
			if all == nil {
				all = dict{}
			}
			all[key] = v
			resources[kind] = all
		}
		with("Font", "YourBookF", font)
		with("ExtGState", "YourBookG", through)
		if stamp != 0 {
			with("XObject", "YourBookS", stamp)
		}
		p.dict["Resources"] = resources
		if p.id != 0 {
			d.objects[p.id] = p.dict
		}
	}
	return nil
}

// box gives the page's corner and size, and how it is turned.
func (d *Doc) box(p page) (x, y, w, h float64, turn int) {
	b := d.array(p.dict["CropBox"])
	if len(b) != 4 {
		b = d.array(p.dict["MediaBox"])
	}
	x, y, w, h = 0, 0, 612, 792
	if len(b) == 4 {
		x0, y0, x1, y1 := d.number(b[0]), d.number(b[1]), d.number(b[2]), d.number(b[3])
		x, y, w, h = min(x0, x1), min(y0, y1), max(x0, x1)-min(x0, x1), max(y0, y1)-min(y0, y1)
	}
	turn = ((int(d.number(p.dict["Rotate"]))%360 + 360) % 360) / 90 * 90
	return
}

func (d *Doc) draw(out *strings.Builder, p page, m Mark) {
	x, y, w, h, turn := d.box(p)
	// The page as it is seen has its own corner at the bottom left.
	wide, high := w, h
	if turn == 90 || turn == 270 {
		wide, high = h, w
	}
	out.WriteString("q ")
	switch turn {
	case 90:
		fmt.Fprintf(out, "0 1 -1 0 %.3f %.3f cm ", x+w, y)
	case 180:
		fmt.Fprintf(out, "-1 0 0 -1 %.3f %.3f cm ", x+w, y+h)
	case 270:
		fmt.Fprintf(out, "0 -1 1 0 %.3f %.3f cm ", x, y+h)
	default:
		fmt.Fprintf(out, "1 0 0 1 %.3f %.3f cm ", x, y)
	}
	left, top, mw, mh := m.X*wide, high-m.Y*high, m.Width*wide, m.Height*high
	switch m.Kind {
	case "highlight":
		fmt.Fprintf(out, "/YourBookG gs 1 0.92 0.3 rg %.3f %.3f %.3f %.3f re f ", left, top-mh, mw, mh)
	case "box":
		fmt.Fprintf(out, "0.85 0.1 0.1 RG 1.5 w %.3f %.3f %.3f %.3f re S ", left, top-mh, mw, mh)
	case "picture":
		fmt.Fprintf(out, "%.3f 0 0 %.3f %.3f %.3f cm /YourBookS Do ", mw, mh, left, top-mh)
	case "text":
		size := max(4, min(m.Size, 144))
		fmt.Fprintf(out, "BT 0 g /YourBookF %.2f Tf %.2f TL %.3f %.3f Td ", size, size*1.2, left, top-size)
		for _, line := range strings.Split(m.Text, "\n") {
			fmt.Fprintf(out, "<%x> Tj T* ", western(line))
		}
		out.WriteString("ET ")
	}
	out.WriteString("Q\n")
}

// picture stores an image with its transparency.
func (d *Doc) picture(p image.Image) ref {
	b := p.Bounds()
	dots, clear := make([]byte, 0, 3*b.Dx()*b.Dy()), make([]byte, 0, b.Dx()*b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(p.At(x, y)).(color.NRGBA)
			dots, clear = append(dots, c.R, c.G, c.B), append(clear, c.A)
		}
	}
	like := func(space string) dict {
		return dict{"Type": name("XObject"), "Subtype": name("Image"), "Width": raw(strconv.Itoa(b.Dx())), "Height": raw(strconv.Itoa(b.Dy())), "BitsPerComponent": raw("8"), "ColorSpace": name(space)}
	}
	h := like("DeviceRGB")
	h["SMask"] = d.add(pack(like("DeviceGray"), clear))
	return d.add(pack(h, dots))
}

var beyond = map[rune]byte{'€': 128, '‚': 130, '„': 132, '…': 133, '‘': 145, '’': 146, '“': 147, '”': 148, '•': 149, '–': 150, '—': 151, '™': 153, 'œ': 156, 'Œ': 140}

// western turns text into the letters of the built-in font.
func western(s string) []byte {
	out := []byte{}
	for _, r := range s {
		switch b, ok := beyond[r]; {
		case ok:
			out = append(out, b)
		case r >= ' ' && r < 127 || r >= 160 && r < 256:
			out = append(out, byte(r))
		default:
			out = append(out, '?')
		}
	}
	return out
}

// Field is a place to fill in.
type Field struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"` // "text", "tick" or "choice"
	Value   string   `json:"value"`
	Choices []string `json:"choices,omitempty"`
}

type field struct {
	Field
	dict  dict
	boxes []dict // where it shows
}

func (d *Doc) fields() []*field {
	form := d.dict(d.root["AcroForm"])
	out := []*field{}
	var walk func(v any, parent dict, title string, depth int)
	walk = func(v any, parent dict, title string, depth int) {
		f := d.dict(v)
		if f == nil || depth > maxDepth || len(out) > 5000 {
			return
		}
		for _, k := range []string{"FT", "Ff", "V", "DA"} { // what belongs to all parts
			if f[k] == nil && parent[k] != nil {
				f[k] = parent[k]
			}
		}
		if t, ok := d.get(f["T"]).(text); ok {
			title = strings.TrimPrefix(title+"."+read(t), ".")
		}
		kids, own := d.array(f["Kids"]), []dict{}
		for _, k := range kids {
			if kid := d.dict(k); kid != nil && kid["T"] == nil {
				own = append(own, kid)
			}
		}
		if len(kids) > 0 && len(own) == 0 {
			for _, k := range kids {
				walk(k, f, title, depth+1)
			}
			return
		}
		if len(own) == 0 {
			own = []dict{f}
		}
		o := &field{Field: Field{Name: title}, dict: f, boxes: own}
		flags := int(d.number(f["Ff"]))
		switch value := d.get(f["V"]).(type) {
		case text:
			o.Value = read(value)
		case name:
			o.Value = string(value)
		}
		switch d.get(f["FT"]) {
		case name("Tx"):
			o.Kind = "text"
		case name("Btn"):
			if flags&(1<<16) != 0 {
				return // a button that does something
			}
			o.Kind = "tick"
			for _, b := range own {
				for k := range d.dict(d.dict(b["AP"])["N"]) {
					if k != "Off" {
						o.Choices = append(o.Choices, k)
					}
				}
			}
			if o.Value == "Off" {
				o.Value = ""
			}
		case name("Ch"):
			o.Kind = "choice"
			for _, c := range d.array(f["Opt"]) {
				if pair := d.array(c); len(pair) == 2 {
					c = pair[1]
				}
				if t, ok := d.get(c).(text); ok {
					o.Choices = append(o.Choices, read(t))
				}
			}
		default:
			return
		}
		out = append(out, o)
	}
	for _, f := range d.array(form["Fields"]) {
		walk(f, dict{}, "", 0)
	}
	return out
}

// Fields lists what can be filled in.
func (d *Doc) Fields() []Field {
	out := []Field{}
	for _, f := range d.fields() {
		out = append(out, f.Field)
	}
	return out
}

// Fill writes in the fields that have a value here.
func (d *Doc) Fill(values map[string]string) error {
	font := d.add(dict{"Type": name("Font"), "Subtype": name("Type1"), "BaseFont": name("Helvetica"), "Encoding": name("WinAnsiEncoding")})
	for _, f := range d.fields() {
		v, ok := values[f.Name]
		if !ok || v == f.Value {
			continue
		}
		if f.Kind == "tick" {
			state := name("Off")
			for _, c := range f.Choices {
				if c == v {
					state = name(c)
				}
			}
			f.dict["V"] = state
			for _, b := range f.boxes {
				b["AS"] = name("Off")
				if d.dict(d.dict(b["AP"])["N"])[string(state)] != nil {
					b["AS"] = state
				}
			}
			continue
		}
		f.dict["V"] = write(v)
		for _, b := range f.boxes {
			r := d.array(b["Rect"])
			if len(r) != 4 {
				continue
			}
			w, h := d.number(r[2])-d.number(r[0]), d.number(r[3])-d.number(r[1])
			size, y := min(12, max(5, h*0.7)), 0.0
			lines := []string{v}
			if int(d.number(f.dict["Ff"]))&(1<<12) != 0 { // more than one line
				size, lines = 10, wrap(v, int(w/5))
				y = h - size - 2
			} else {
				y = (h - size*0.7) / 2
			}
			var s strings.Builder
			fmt.Fprintf(&s, "/Tx BMC q 1 1 %.2f %.2f re W n BT /YourBookF %.2f Tf %.2f TL 0 g 2 %.2f Td ", max(0, w-2), max(0, h-2), size, size*1.15, y)
			for _, l := range lines {
				fmt.Fprintf(&s, "<%x> Tj T* ", western(l))
			}
			s.WriteString("ET Q EMC")
			look := pack(dict{"Type": name("XObject"), "Subtype": name("Form"), "BBox": []any{raw("0"), raw("0"), raw(fmt.Sprintf("%.2f", w)), raw(fmt.Sprintf("%.2f", h))},
				"Resources": dict{"Font": dict{"YourBookF": font}}}, []byte(s.String()))
			b["AP"] = dict{"N": d.add(look)}
		}
	}
	if form := d.dict(d.root["AcroForm"]); form != nil {
		delete(form, "XFA") // another copy of the form, which would be out of date
	}
	return nil
}

func wrap(s string, wide int) (out []string) {
	for _, line := range strings.Split(s, "\n") {
		now := ""
		for _, w := range strings.Fields(line) {
			if now != "" && len(now)+1+len(w) > max(10, wide) {
				out, now = append(out, now), ""
			}
			now = strings.TrimSpace(now + " " + w)
		}
		out = append(out, now)
	}
	return out
}

func read(t text) string {
	if !bytes.HasPrefix(t, []byte{0xfe, 0xff}) {
		r := []rune{}
		for _, b := range t {
			r = append(r, rune(b))
		}
		return string(r)
	}
	units := []uint16{}
	for i := 2; i+1 < len(t); i += 2 {
		units = append(units, uint16(t[i])<<8|uint16(t[i+1]))
	}
	return string(utf16.Decode(units))
}

func write(s string) text {
	out := text{0xfe, 0xff}
	for _, u := range utf16.Encode([]rune(s)) {
		out = append(out, byte(u>>8), byte(u))
	}
	return out
}
