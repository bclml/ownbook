package maps

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	world    = "https://build.protomaps.com/"
	maxTiles = 600000
	most     = 15 // the most detail there is
	gap      = 128 << 10
	batch    = 8 << 20
	notice   = `{"name":"YourBook region","attribution":"Map data © OpenStreetMap contributors, made by Protomaps","vector_layers":[]}`
)

// far reads a file on the internet piece by piece.
type far struct {
	ctx     context.Context
	address string
}

func (f far) ReadAt(p []byte, at int64) (int, error) {
	var err error
	for try := range 4 {
		if try > 0 {
			select {
			case <-f.ctx.Done():
				return 0, f.ctx.Err()
			case <-time.After(time.Duration(try*try) * 2 * time.Second):
			}
		}
		var n int
		if n, err = f.once(p, at); err == nil || f.ctx.Err() != nil || errors.Is(err, errNone) {
			return n, err
		}
	}
	return 0, err
}

var errNone = errors.New("there is no such map")

func (f far) once(p []byte, at int64) (int, error) {
	ctx, cancel := context.WithTimeout(f.ctx, 2*time.Minute) // a stalled line is tried again
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.address, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", at, at+int64(len(p))-1))
	req.Header.Set("User-Agent", "YourBook")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, errors.New("the world map can't be reached")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return 0, errNone
	}
	if res.StatusCode != http.StatusPartialContent {
		return 0, errors.New("the world map can't be reached right now")
	}
	return io.ReadFull(res.Body, p)
}

// newest finds the latest world map. There is a new one most days.
func newest(ctx context.Context) (*pack, error) {
	for back := range 10 {
		p, err := open(far{ctx, world + time.Now().UTC().AddDate(0, 0, -back).Format("20060102") + ".pmtiles"})
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, errNone) {
			return nil, err
		}
	}
	return nil, errors.New("the world map can't be found")
}

func (b Box) check() error {
	if !(b[0] < b[2] && b[1] < b[3] && b[0] >= -180 && b[2] <= 180 && b[1] >= -85.1 && b[3] <= 85.1) {
		return errors.New("choose a region on the map")
	}
	return nil
}

func (b Box) tiles(detail uint32) ([]uint64, error) {
	if err := b.check(); err != nil {
		return nil, err
	}
	out := []uint64{}
	for z := range detail + 1 {
		x0, y0 := tileAt(z, b[0], b[3])
		x1, y1 := tileAt(z, b[2], b[1])
		if len(out)+int(x1-x0+1)*int(y1-y0+1) > maxTiles {
			return nil, errors.New("that region is too big for this much detail. Choose a smaller one, or less detail")
		}
		for x := x0; x <= x1; x++ {
			for y := y0; y <= y1; y++ {
				out = append(out, number(z, x, y))
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// wanted finds the tiles of a region in the world map.
func wanted(ctx context.Context, from *pack, ids []uint64, tell func(float64)) ([]entry, error) {
	out := []entry{}
	for i, id := range ids {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e, ok, err := from.find(id)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, entry{id: id, at: e.at, size: e.size, run: 1})
		}
		if i%500 == 0 {
			tell(float64(i) / float64(len(ids)))
		}
	}
	return out, nil
}

// extract copies a region into a file of its own.
func extract(ctx context.Context, from *pack, b Box, detail uint32, path string, tell func(step string, part float64)) (err error) {
	detail = min(detail, uint32(from.h.max))
	ids, err := b.tiles(detail)
	if err != nil {
		return err
	}
	tell("looking", 0)
	all, err := wanted(ctx, from, ids, func(p float64) { tell("looking", p) })
	if err != nil {
		return err
	}
	if len(all) == 0 {
		return errors.New("the map is empty there")
	}
	// Many tiles are the same, such as the sea. Each is fetched once.
	parts := slices.Clone(all)
	slices.SortFunc(parts, func(a, b entry) int {
		if a.at != b.at {
			if a.at < b.at {
				return -1
			}
			return 1
		}
		return int(a.size) - int(b.size)
	})
	parts = slices.CompactFunc(parts, func(a, b entry) bool { return a.at == b.at })
	total := uint64(0)
	for _, p := range parts {
		total += uint64(p.size)
	}
	tiles, err := os.CreateTemp("", "yourbook-map")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tiles.Close(), os.Remove(tiles.Name())) }()
	moved, size := map[uint64]uint64{}, uint64(0)
	for i := 0; i < len(parts); {
		start, end, j := parts[i].at, parts[i].at+uint64(parts[i].size), i+1
		for ; j < len(parts) && parts[j].at <= end+gap && parts[j].at+uint64(parts[j].size)-start < batch; j++ {
			end = max(end, parts[j].at+uint64(parts[j].size))
		}
		data := make([]byte, end-start)
		if n, err := from.in.ReadAt(data, int64(from.h.dataAt+start)); n < len(data) {
			return err
		}
		for _, p := range parts[i:j] {
			if _, err := tiles.Write(data[p.at-start : p.at-start+uint64(p.size)]); err != nil {
				return err
			}
			moved[p.at], size = size, size+uint64(p.size)
		}
		i = j
		tell("downloading", float64(size)/float64(total))
	}
	for i := range all {
		all[i].at = moved[all[i].at]
	}
	root, leaves := lists(all)
	meta := zipped([]byte(notice))
	h := header{rootAt: headSize, rootLen: uint64(len(root)), metaLen: uint64(len(meta)), leafLen: uint64(len(leaves)), dataLen: size, inside: zip, tiles: from.h.tiles, kind: from.h.kind, max: byte(detail), box: b}
	h.metaAt = h.rootAt + h.rootLen
	h.leafAt = h.metaAt + h.metaLen
	h.dataAt = h.leafAt + h.leafLen
	out, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	for _, part := range [][]byte{h.bytes(), root, meta, leaves} {
		if _, err = out.Write(part); err != nil {
			return errors.Join(err, out.Close())
		}
	}
	if _, err = tiles.Seek(0, io.SeekStart); err == nil {
		_, err = io.Copy(out, tiles)
	}
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	return os.Rename(path+".part", path)
}

// index writes the names on a map next to it, so that places can be searched.
// Each line is a name, a kind and a place.
func index(ctx context.Context, p *pack, path string, tell func(float64)) error {
	if p.h.kind != vector {
		return nil
	}
	out, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	z := gzip.NewWriter(out)
	w := bufio.NewWriter(z)
	detail := uint32(p.h.max)
	x0, y0 := tileAt(detail, p.h.box[0], p.h.box[3])
	x1, y1 := tileAt(detail, p.h.box[2], p.h.box[1])
	seen := map[string]bool{}
	err = func() error {
		if uint64(x1-x0+1)*uint64(y1-y0+1) > maxTiles {
			return nil // somebody's own huge map: it can be looked at, not searched
		}
		for x := x0; x <= x1; x++ {
			for y := y0; y <= y1; y++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				tile, err := p.tile(detail, x, y)
				if err != nil {
					return err
				}
				found, err := names(tile)
				if err != nil {
					continue // one damaged tile doesn't matter
				}
				for _, f := range found {
					// A long road is in many tiles: one place every few blocks.
					key := fmt.Sprintf("%s\x00%s\x00%d\x00%d", f.name, f.kind, x>>3, y>>3)
					if seen[key] || strings.ContainsAny(f.name, "\t\n") {
						continue
					}
					seen[key] = true
					lon, lat := placeAt(detail, x, y, f.x, f.y)
					if _, err := fmt.Fprintf(w, "%s\t%s\t%.5f\t%.5f\n", f.name, f.kind, lon, lat); err != nil {
						return err
					}
				}
			}
			tell(float64(x-x0) / float64(x1-x0+1))
		}
		return nil
	}()
	if err = errors.Join(err, w.Flush(), z.Close(), out.Close()); err != nil {
		return errors.Join(err, os.Remove(path+".part"))
	}
	return os.Rename(path+".part", path)
}
