// Package books reads whole websites that were packed into one file, such as
// Wikipedia, first aid guides, and repair handbooks. The files are in the open
// ZIM format of the Kiwix project, which offers thousands of them for free.
// Nothing here needs the internet.
package books

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
)

const (
	magic      = 72173914
	headSize   = 80
	redirect   = 0xffff
	unusable   = 0xfffd // and 0xfffe: deleted, or only a link
	maxCluster = 64 << 20
	maxName    = 4096
	keepLast   = 8
)

var errDamaged = errors.New("this book is damaged")

type zim struct {
	in                            io.ReaderAt
	entries, clusters, home       uint32
	urls, titles, parts, mimeList uint64
	size                          uint64
	kinds                         []string
	newStyle                      bool   // articles are under C, and not under A
	order                         []byte // entries by title, if the book has its own list
	orderCount                    uint32

	mu     sync.Mutex
	opened map[uint32][]byte
	recent []uint32
}

type item struct {
	kind       string
	space      byte
	url, title string
	cluster    uint32
	blob       uint32
	to         uint32 // if it only leads elsewhere
	leads      bool
}

func (z *zim) at(place uint64, n int) ([]byte, error) {
	if place > z.size || uint64(n) > z.size-place {
		return nil, errDamaged
	}
	b := make([]byte, n)
	if got, err := z.in.ReadAt(b, int64(place)); got < n {
		return nil, fmt.Errorf("read the book: %w", err)
	}
	return b, nil
}

func open(f *os.File) (*zim, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	z := &zim{in: f, size: uint64(info.Size()), opened: map[uint32][]byte{}}
	b, err := z.at(0, headSize)
	if err != nil {
		return nil, err
	}
	u32, u64 := binary.LittleEndian.Uint32, binary.LittleEndian.Uint64
	if u32(b) != magic {
		return nil, errors.New("that is not a book in the ZIM format")
	}
	z.entries, z.clusters = u32(b[24:]), u32(b[28:])
	z.urls, z.titles, z.parts, z.mimeList, z.home = u64(b[32:]), u64(b[40:]), u64(b[48:]), u64(b[56:]), u32(b[64:])
	z.newStyle = b[6] >= 1 && binary.LittleEndian.Uint16(b[4:]) >= 6
	if z.entries == 0 || z.mimeList < headSize || z.mimeList >= z.size {
		return nil, errDamaged
	}
	list, err := z.at(z.mimeList, int(min(z.size-z.mimeList, 16<<10)))
	if err != nil {
		return nil, err
	}
	for {
		kind, rest, ok := bytes.Cut(list, []byte{0})
		if !ok {
			return nil, errDamaged
		}
		if len(kind) == 0 {
			break
		}
		z.kinds, list = append(z.kinds, string(kind)), rest
	}
	// Newer books list only real articles here, and not every picture.
	if i, _, err := z.find('X', "listing/titleOrdered/v1"); err == nil && !i.leads {
		if data, err := z.data(i); err == nil {
			z.order, z.orderCount = data, uint32(len(data)/4)
		}
	}
	return z, nil
}

func (z *zim) entry(n uint32) (item, error) {
	if n >= z.entries {
		return item{}, errDamaged
	}
	b, err := z.at(z.urls+8*uint64(n), 8)
	if err != nil {
		return item{}, err
	}
	place := binary.LittleEndian.Uint64(b)
	if place >= z.size {
		return item{}, errDamaged
	}
	if b, err = z.at(place, int(min(z.size-place, maxName))); err != nil {
		return item{}, err
	}
	if len(b) < 16 {
		return item{}, errDamaged
	}
	kind := binary.LittleEndian.Uint16(b)
	i, names := item{space: b[3]}, b[12:]
	switch {
	case kind == redirect:
		i.leads, i.to = true, binary.LittleEndian.Uint32(b[8:])
	case kind >= unusable || int(kind) >= len(z.kinds):
		return item{space: b[3], url: cut(names)}, nil
	default:
		i.kind, i.cluster, i.blob, names = z.kinds[kind], binary.LittleEndian.Uint32(b[8:]), binary.LittleEndian.Uint32(b[12:]), b[16:]
	}
	i.url = cut(names)
	i.title = cut(names[min(len(names), len(i.url)+1):])
	if i.title == "" {
		i.title = i.url
	}
	return i, nil
}

func cut(b []byte) string {
	s, _, _ := bytes.Cut(b, []byte{0})
	return string(s)
}

// find looks an address up. Entries are in the order of their addresses.
func (z *zim) find(space byte, url string) (item, uint32, error) {
	var bad error
	n := uint32(sort.Search(int(z.entries), func(n int) bool {
		i, err := z.entry(uint32(n))
		if err != nil {
			bad = err
			return true
		}
		return i.space > space || i.space == space && i.url >= url
	}))
	if bad != nil {
		return item{}, 0, bad
	}
	if n < z.entries {
		if i, err := z.entry(n); err == nil && i.space == space && i.url == url {
			return i, n, nil
		}
	}
	return item{}, n, errors.New("that page is not in this book")
}

func (z *zim) follow(i item) (item, error) {
	for range 8 {
		if !i.leads {
			if i.kind == "" {
				break
			}
			return i, nil
		}
		var err error
		if i, err = z.entry(i.to); err != nil {
			return i, err
		}
	}
	return i, errors.New("that page is not in this book")
}

// cluster opens a bundle of pages that were packed together.
func (z *zim) cluster(n uint32) (data []byte, big bool, err error) {
	z.mu.Lock()
	data, ok := z.opened[n]
	z.mu.Unlock()
	if ok {
		return data[1:], data[0]&0x10 != 0, nil
	}
	if n >= z.clusters {
		return nil, false, errDamaged
	}
	b, err := z.at(z.parts+8*uint64(n), 8)
	if err != nil {
		return nil, false, err
	}
	start := binary.LittleEndian.Uint64(b)
	head, err := z.at(start, 1)
	if err != nil {
		return nil, false, err
	}
	var in io.Reader = io.NewSectionReader(z.in, int64(start)+1, int64(z.size-start-1))
	switch head[0] & 0x0f {
	case 0, 1:
		return nil, head[0]&0x10 != 0, errPlain
	case 5:
		d, err := zstd.NewReader(in, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxCluster*2))
		if err != nil {
			return nil, false, err
		}
		defer d.Close()
		in = d
	default:
		return nil, false, errors.New("this book is from before 2021 and packed in an old way. Get a newer one")
	}
	// The end isn't noted anywhere, so read until the last page in it ends.
	size := 4
	if head[0]&0x10 != 0 {
		size = 8
	}
	first := make([]byte, size)
	if _, err := io.ReadFull(in, first); err != nil {
		return nil, false, errDamaged
	}
	table := number(first)
	if table < uint64(size) || table > maxCluster || table%uint64(size) != 0 {
		return nil, false, errDamaged
	}
	rest := make([]byte, table-uint64(size))
	if _, err := io.ReadFull(in, rest); err != nil {
		return nil, false, errDamaged
	}
	data = append(append([]byte{head[0]}, first...), rest...)
	end := number(data[len(data)-size:])
	if end < table || end > maxCluster {
		return nil, false, errDamaged
	}
	body := make([]byte, end-table)
	if _, err := io.ReadFull(in, body); err != nil {
		return nil, false, errDamaged
	}
	data = append(data, body...)
	z.mu.Lock()
	defer z.mu.Unlock()
	if _, already := z.opened[n]; already { // someone else opened it meanwhile
		return data[1:], size == 8, nil
	}
	if z.recent = append(z.recent, n); len(z.recent) > keepLast {
		delete(z.opened, z.recent[0])
		z.recent = z.recent[1:]
	}
	z.opened[n] = data
	return data[1:], size == 8, nil
}

var errPlain = errors.New("not packed")

func number(b []byte) uint64 {
	if len(b) == 4 {
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

// reader gives an item's content, which may be a long video.
func (z *zim) reader(i item) (io.ReadSeeker, error) {
	data, big, err := z.cluster(i.cluster)
	size := 4
	if big {
		size = 8
	}
	if errors.Is(err, errPlain) {
		b, err := z.at(z.parts+8*uint64(i.cluster), 8)
		if err != nil {
			return nil, err
		}
		start := binary.LittleEndian.Uint64(b) + 1
		if b, err = z.at(start+uint64(size)*uint64(i.blob), 2*size); err != nil {
			return nil, err
		}
		from, to := number(b[:size]), number(b[size:])
		if from > to || to > z.size-start {
			return nil, errDamaged
		}
		return io.NewSectionReader(z.in, int64(start+from), int64(to-from)), nil
	}
	if err != nil {
		return nil, err
	}
	at := uint64(size) * uint64(i.blob)
	if at+uint64(2*size) > uint64(len(data)) {
		return nil, errDamaged
	}
	from, to := number(data[at:at+uint64(size)]), number(data[at+uint64(size):at+uint64(2*size)])
	if from > to || to > uint64(len(data)) {
		return nil, errDamaged
	}
	return bytes.NewReader(data[from:to]), nil
}

func (z *zim) data(i item) ([]byte, error) {
	r, err := z.reader(i)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(r, maxCluster))
}

func (z *zim) articles() byte {
	if z.newStyle {
		return 'C'
	}
	return 'A'
}

// byTitle gives the nth article in the order of titles.
func (z *zim) byTitle(n uint32) (item, error) {
	if z.order != nil {
		return z.entry(binary.LittleEndian.Uint32(z.order[4*n:]))
	}
	b, err := z.at(z.titles+4*uint64(n), 4)
	if err != nil {
		return item{}, err
	}
	return z.entry(binary.LittleEndian.Uint32(b))
}

// search finds articles whose title starts with the words.
func (z *zim) search(typed string, most int) []item {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil
	}
	first, size := utf8.DecodeRuneInString(typed)
	tries := []string{typed, string(unicode.ToUpper(first)) + typed[size:], title(typed), strings.ToLower(typed)}
	count := z.entries
	if z.order != nil {
		count = z.orderCount
	} else if z.titles == 0 || z.titles >= z.size {
		return nil
	}
	out, seen := []item{}, map[string]bool{}
	for _, t := range tries {
		start := sort.Search(int(count), func(n int) bool {
			i, err := z.byTitle(uint32(n))
			return err != nil || i.space > z.articles() || i.space == z.articles() && i.title >= t
		})
		for n := uint32(start); n < count && len(out) < most; n++ {
			i, err := z.byTitle(n)
			if err != nil || i.space != z.articles() || !strings.HasPrefix(i.title, t) {
				break
			}
			if !seen[i.url] && (i.leads || strings.HasPrefix(i.kind, "text/html")) {
				seen[i.url] = true
				out = append(out, i)
			}
		}
	}
	return out
}

func title(s string) string {
	up := true
	return strings.Map(func(r rune) rune {
		defer func() { up = r == ' ' || r == '-' }()
		if up {
			return unicode.ToUpper(r)
		}
		return r
	}, s)
}
