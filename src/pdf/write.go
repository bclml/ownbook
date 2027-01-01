package pdf

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
)

// Pick is one page of a new file.
type Pick struct {
	Doc  *Doc
	Page int // from 0
	Turn int // degrees to the right, more than it is now
}

// writer numbers the objects of a new file and writes them.
type writer struct {
	out  bytes.Buffer
	at   []int // where each object starts
	todo []func() error
	done map[from]int
	// What points to a page that isn't taken along, points nowhere.
	pages map[from]int
	skip  map[from]bool
}

type from struct {
	d  *Doc
	id int
}

func newWriter() *writer {
	w := &writer{done: map[from]int{}, pages: map[from]int{}, skip: map[from]bool{}}
	w.out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	return w
}

func (w *writer) next() int {
	w.at = append(w.at, 0)
	return len(w.at)
}

// Build puts pages together.
func Build(picks []Pick) ([]byte, error) {
	if len(picks) == 0 || len(picks) > maxPages {
		return nil, errors.New("choose some pages")
	}
	w := newWriter()
	root, tree := w.next(), w.next()
	ids := []int{}
	for _, p := range picks {
		if p.Page < 0 || p.Page >= len(p.Doc.pages) {
			return nil, errors.New("there is no such page")
		}
		id := w.next()
		ids = append(ids, id)
		w.pages[from{p.Doc, p.Doc.pages[p.Page].id}] = id
	}
	for _, p := range picks {
		for _, o := range p.Doc.pages {
			w.skip[from{p.Doc, o.id}] = true
		}
	}
	kids := []any{}
	for i, p := range picks {
		page := maps.Clone(p.Doc.pages[p.Page].dict)
		for _, k := range []string{"Parent", "B", "StructParents", "Metadata"} {
			delete(page, k)
		}
		page["Type"] = name("Page")
		turn := (int(p.Doc.number(page["Rotate"])) + p.Turn) % 360
		if turn < 0 {
			turn += 360
		}
		page["Rotate"] = raw(strconv.Itoa(turn))
		if page["MediaBox"] == nil {
			page["MediaBox"] = []any{raw("0"), raw("0"), raw("612"), raw("792")}
		}
		w.object(ids[i], p.Doc, page, dict{"Parent": ref(tree)})
		kids = append(kids, ref(ids[i]))
	}
	w.object(tree, nil, dict{"Type": name("Pages"), "Count": raw(strconv.Itoa(len(ids)))}, dict{"Kids": kids})
	w.object(root, nil, dict{"Type": name("Catalog")}, dict{"Pages": ref(tree)})
	return w.end(root)
}

// Save writes the whole file, after changes.
func (d *Doc) Save() ([]byte, error) {
	w := newWriter()
	root := w.next()
	w.object(root, d, d.root, nil)
	return w.end(root)
}

func (w *writer) end(root int) ([]byte, error) {
	for len(w.todo) > 0 {
		do := w.todo[0]
		w.todo = w.todo[1:]
		if err := do(); err != nil {
			return nil, err
		}
	}
	at := w.out.Len()
	fmt.Fprintf(&w.out, "xref\n0 %d\n0000000000 65535 f \n", len(w.at)+1)
	for _, p := range w.at {
		fmt.Fprintf(&w.out, "%010d 00000 n \n", p)
	}
	fmt.Fprintf(&w.out, "trailer\n<</Size %d/Root %d 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(w.at)+1, root, at)
	return w.out.Bytes(), nil
}

// object writes one object. What is in new already has its final numbers.
func (w *writer) object(id int, d *Doc, v any, new dict) {
	w.todo = append(w.todo, func() error {
		var b bytes.Buffer
		if h, ok := v.(dict); ok && new != nil {
			b.WriteString("<<")
			w.entries(&b, d, h, 0)
			w.entries(&b, nil, new, 0)
			b.WriteString(">>")
		} else {
			w.value(&b, d, v, 0)
		}
		if w.out.Len()+b.Len() > 2*MaxFile {
			return errors.New("the new file would be too big")
		}
		w.at[id-1] = w.out.Len()
		fmt.Fprintf(&w.out, "%d 0 obj\n", id)
		w.out.Write(b.Bytes())
		w.out.WriteString("\nendobj\n")
		return nil
	})
}

func (w *writer) entries(b *bytes.Buffer, d *Doc, h dict, depth int) {
	for _, k := range slices.Sorted(maps.Keys(h)) {
		b.WriteString("/" + k + " ")
		w.value(b, d, h[k], depth+1)
	}
}

func (w *writer) value(b *bytes.Buffer, d *Doc, v any, depth int) {
	if depth > 2*maxDepth {
		b.WriteString("null")
		return
	}
	switch v := v.(type) {
	case name:
		b.WriteString("/" + string(v))
	case raw:
		b.WriteString(string(v))
	case text:
		fmt.Fprintf(b, "<%x>", []byte(v))
	case []any:
		b.WriteByte('[')
		for i, o := range v {
			if i > 0 {
				b.WriteByte(' ')
			}
			w.value(b, d, o, depth+1)
		}
		b.WriteByte(']')
	case dict:
		b.WriteString("<<")
		w.entries(b, d, v, depth)
		b.WriteString(">>")
	case *stream:
		h := maps.Clone(v.dict)
		h["Length"] = raw(strconv.Itoa(len(v.data)))
		b.WriteString("<<")
		w.entries(b, d, h, depth)
		b.WriteString(">>\nstream\n")
		b.Write(v.data)
		b.WriteString("\nendstream")
	case ref:
		if d == nil {
			fmt.Fprintf(b, "%d 0 R", v)
			return
		}
		at := from{d, int(v)}
		id := w.pages[at]
		if id == 0 {
			id = w.done[at]
		}
		if id == 0 {
			o, known := d.objects[int(v)]
			if !known || o == nil || w.skip[at] {
				b.WriteString("null")
				return
			}
			id = w.next()
			w.done[at] = id
			w.object(id, d, o, nil)
		}
		fmt.Fprintf(b, "%d 0 R", id)
	default:
		b.WriteString("null")
	}
}

// add puts a new object in an opened file.
func (d *Doc) add(v any) ref {
	id := 1
	for k := range d.objects {
		id = max(id, k+1)
	}
	d.objects[id] = v
	return ref(id)
}

func pack(h dict, data []byte) *stream {
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	_, err := io.Copy(z, bytes.NewReader(data))
	if errors.Join(err, z.Close()) != nil { // memory doesn't refuse
		return &stream{h, data}
	}
	h["Filter"] = name("FlateDecode")
	return &stream{h, b.Bytes()}
}
