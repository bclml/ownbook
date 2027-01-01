// Package maps shows street maps without the internet. A map is one file in the
// open PMTiles format, with data from OpenStreetMap. People download just the
// region they want, straight from the public world map that the Protomaps
// project makes, or add a file they have.
package maps

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"sync"
)

const (
	headSize    = 127
	maxRoot     = 16384 - headSize // readers fetch the start of a file at once
	leafEntries = 4096
	maxDir      = 32 << 20
	plain, zip  = 1, 2
	vector      = 1
)

var magic = []byte("PMTiles\x03")

// Box is a region: west, south, east, north, in degrees.
type Box [4]float64

type header struct {
	rootAt, rootLen, metaAt, metaLen, leafAt, leafLen, dataAt, dataLen uint64
	inside, tiles, kind, min, max                                      byte
	box                                                                Box
}

// entry is a run of tiles that look the same, or a further list if run is 0.
type entry struct {
	id, at    uint64
	size, run uint32
}

type pack struct {
	in io.ReaderAt
	h  header

	mu     sync.Mutex
	lists  map[uint64][]entry // by place in the file
	recent []uint64
}

func open(in io.ReaderAt) (*pack, error) {
	b := make([]byte, headSize)
	if n, err := in.ReadAt(b, 0); n < headSize {
		return nil, fmt.Errorf("read the map: %w", err)
	}
	if !bytes.HasPrefix(b, magic) {
		return nil, errors.New("that is not a map in the PMTiles format")
	}
	u, f := func(at int) uint64 { return binary.LittleEndian.Uint64(b[at:]) }, func(at int) float64 { return float64(int32(binary.LittleEndian.Uint32(b[at:]))) / 1e7 }
	h := header{u(8), u(16), u(24), u(32), u(40), u(48), u(56), u(64), b[97], b[98], b[99], b[100], b[101], Box{f(102), f(106), f(110), f(114)}}
	if h.inside != plain && h.inside != zip || h.tiles != plain && h.tiles != zip && h.kind == vector || h.max > 22 || h.rootLen > maxDir {
		return nil, errors.New("this map is packed in a way YourBook can't read")
	}
	return &pack{in: in, h: h, lists: map[uint64][]entry{}}, nil
}

func (h header) bytes() []byte {
	b := make([]byte, headSize)
	copy(b, magic)
	for i, v := range []uint64{h.rootAt, h.rootLen, h.metaAt, h.metaLen, h.leafAt, h.leafLen, h.dataAt, h.dataLen} {
		binary.LittleEndian.PutUint64(b[8+8*i:], v)
	}
	b[96], b[97], b[98], b[99], b[100], b[101] = 0, h.inside, h.tiles, h.kind, h.min, h.max
	for i, v := range h.box {
		binary.LittleEndian.PutUint32(b[102+4*i:], uint32(int32(v*1e7)))
	}
	b[118] = min(h.max, 10)
	binary.LittleEndian.PutUint32(b[119:], uint32(int32((h.box[0]+h.box[2])/2*1e7)))
	binary.LittleEndian.PutUint32(b[123:], uint32(int32((h.box[1]+h.box[3])/2*1e7)))
	return b
}

func unzip(data []byte, most int64) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(r, most+1))
	if err == nil && int64(len(out)) > most {
		err = errors.New("too big")
	}
	return out, err
}

func zipped(data []byte) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write(data) // into memory: can't fail
	w.Close()
	return b.Bytes()
}

// list reads one list of tiles. Lists used lately stay in memory.
func (p *pack) list(at, size uint64) ([]entry, error) {
	p.mu.Lock()
	l, ok := p.lists[at]
	p.mu.Unlock()
	if ok {
		return l, nil
	}
	if size > maxDir {
		return nil, errors.New("the map is damaged")
	}
	data := make([]byte, size)
	if n, err := p.in.ReadAt(data, int64(at)); uint64(n) < size {
		return nil, fmt.Errorf("read the map: %w", err)
	}
	if p.h.inside == zip {
		var err error
		if data, err = unzip(data, maxDir); err != nil {
			return nil, errors.New("the map is damaged")
		}
	}
	l, err := parseList(data)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.recent = append(p.recent, at); len(p.recent) > 64 {
		delete(p.lists, p.recent[0])
		p.recent = p.recent[1:]
	}
	p.lists[at] = l
	return l, nil
}

func parseList(data []byte) ([]entry, error) {
	bad := false
	next := func() uint64 {
		v, n := binary.Uvarint(data)
		if n <= 0 {
			bad = true
			return 0
		}
		data = data[n:]
		return v
	}
	count := next()
	if bad || count > maxDir/4 || count > uint64(len(data)) {
		return nil, errors.New("the map is damaged")
	}
	l, id := make([]entry, count), uint64(0)
	for i := range l {
		id += next()
		l[i].id = id
	}
	for i := range l {
		l[i].run = uint32(next())
	}
	for i := range l {
		l[i].size = uint32(next())
	}
	for i := range l {
		if v := next(); v > 0 {
			l[i].at = v - 1
		} else if i > 0 {
			l[i].at = l[i-1].at + uint64(l[i-1].size)
		}
	}
	if bad {
		return nil, errors.New("the map is damaged")
	}
	return l, nil
}

func packList(l []entry) []byte {
	b := binary.AppendUvarint(nil, uint64(len(l)))
	last := uint64(0)
	for _, e := range l {
		b = binary.AppendUvarint(b, e.id-last)
		last = e.id
	}
	for _, e := range l {
		b = binary.AppendUvarint(b, uint64(e.run))
	}
	for _, e := range l {
		b = binary.AppendUvarint(b, uint64(e.size))
	}
	for i, e := range l {
		if i > 0 && e.at == l[i-1].at+uint64(l[i-1].size) {
			b = append(b, 0)
		} else {
			b = binary.AppendUvarint(b, e.at+1)
		}
	}
	return zipped(b)
}

// find looks a tile up. The place is inside the tiles' part of the file.
func (p *pack) find(id uint64) (entry, bool, error) {
	at, size := p.h.rootAt, p.h.rootLen
	for range 4 {
		l, err := p.list(at, size)
		if err != nil {
			return entry{}, false, err
		}
		i := sort.Search(len(l), func(i int) bool { return l[i].id > id }) - 1
		if i < 0 {
			return entry{}, false, nil
		}
		if e := l[i]; e.run > 0 {
			return e, id < e.id+uint64(e.run), nil
		}
		at, size = p.h.leafAt+l[i].at, uint64(l[i].size)
	}
	return entry{}, false, errors.New("the map is damaged")
}

func (p *pack) tile(z, x, y uint32) ([]byte, error) {
	if z < uint32(p.h.min) || z > uint32(p.h.max) {
		return nil, nil
	}
	e, ok, err := p.find(number(z, x, y))
	if err != nil || !ok {
		return nil, err
	}
	if e.size > 8<<20 {
		return nil, errors.New("the map is damaged")
	}
	data := make([]byte, e.size)
	if n, err := p.in.ReadAt(data, int64(p.h.dataAt+e.at)); n < len(data) {
		return nil, fmt.Errorf("read the map: %w", err)
	}
	if p.h.tiles == zip {
		return unzip(data, 32<<20)
	}
	return data, nil
}

// number is the place of a tile along a line that visits all of them, so that
// neighbours are near each other in the file (a Hilbert curve).
func number(z, x, y uint32) uint64 {
	n := uint64(0)
	for i := range z {
		n += 1 << (2 * i)
	}
	for s := uint32(1) << z >> 1; s > 0; s >>= 1 {
		var rx, ry uint32
		if x&s > 0 {
			rx = 1
		}
		if y&s > 0 {
			ry = 1
		}
		n += uint64(s) * uint64(s) * uint64((3*rx)^ry)
		if ry == 0 {
			if rx == 1 {
				x, y = s-1-x&(s-1), s-1-y&(s-1)
			}
			x, y = y, x
		}
		x, y = x&(s-1), y&(s-1)
	}
	return n
}

// lists makes the root list and, if there are too many tiles, further ones.
func lists(all []entry) (root, leaves []byte) {
	slices.SortFunc(all, func(a, b entry) int {
		if a.id < b.id {
			return -1
		}
		return 1
	})
	if root = packList(all); len(root) <= maxRoot {
		return root, nil
	}
	for size := leafEntries; ; size *= 2 {
		top := []entry{}
		leaves = nil
		for part := range slices.Chunk(all, size) {
			data := packList(part)
			top = append(top, entry{id: part[0].id, at: uint64(len(leaves)), size: uint32(len(data))})
			leaves = append(leaves, data...)
		}
		if root = packList(top); len(root) <= maxRoot {
			return root, leaves
		}
	}
}
