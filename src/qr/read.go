package qr

import (
	"errors"
	"math"
	"slices"
)

// ErrNone means that a picture holds no code that could be read.
var ErrNone = errors.New("no code to read yet")

const maxTries = 40 // of three corners, in a busy picture

// Read finds a code like those that Draw makes in a picture. Gray holds one
// byte per dot, row by row, and 0 is black. It reads level M only.
func Read(gray []byte, width int) (string, error) {
	if width < 21 || width > 4096 || len(gray)%width != 0 || len(gray)/width < 21 || len(gray)/width > 4096 {
		return "", errors.New("that is not a picture")
	}
	p := &picture{width: width, height: len(gray) / width}
	p.dark = sharpen(gray, p.width, p.height)
	for _, t := range p.corners() {
		if text, ok := p.readAt(t); ok {
			return text, nil
		}
	}
	return "", ErrNone
}

type picture struct {
	width, height int
	dark          []bool
}

func (p *picture) at(x, y float64) bool {
	i, j := int(math.Floor(x)), int(math.Floor(y))
	return i >= 0 && j >= 0 && i < p.width && j < p.height && p.dark[j*p.width+i]
}

// sharpen decides which dots are dark, compared with what is around them, so
// that shadows don't matter.
func sharpen(gray []byte, w, h int) []bool {
	sums := make([]int, (w+1)*(h+1))
	for y := range h {
		row := 0
		for x := range w {
			row += int(gray[y*w+x])
			sums[(y+1)*(w+1)+x+1] = sums[y*(w+1)+x+1] + row
		}
	}
	out := make([]bool, w*h)
	r := max(8, min(w, h)/12)
	for y := range h {
		y0, y1 := max(0, y-r), min(h, y+r+1)
		for x := range w {
			x0, x1 := max(0, x-r), min(w, x+r+1)
			sum := sums[y1*(w+1)+x1] - sums[y0*(w+1)+x1] - sums[y1*(w+1)+x0] + sums[y0*(w+1)+x0]
			n := (x1 - x0) * (y1 - y0)
			out[y*w+x] = int(gray[y*w+x])*n < sum-5*n
		}
	}
	return out
}

type point struct{ x, y float64 }

func (a point) to(b point) float64 { return math.Hypot(b.x-a.x, b.y-a.y) }

// eye is one of the three big squares in a code's corners.
type eye struct {
	point
	unit float64 // the size of one of the code's squares
	seen int
}

type triple struct {
	top, right, bottom eye // top is the corner between the other two
	fault              float64
}

// like checks for dark, light, dark, light, dark in sizes 1:1:3:1:1.
func like(runs [5]int) (unit float64, ok bool) {
	total := 0
	for _, n := range runs {
		if n == 0 {
			return 0, false
		}
		total += n
	}
	unit = float64(total) / 7
	for i, n := range runs {
		want := unit
		if i == 2 {
			want = 3 * unit
		}
		if math.Abs(float64(n)-want) > want*0.55+0.5 {
			return 0, false
		}
	}
	return unit, total >= 7
}

// cross looks through a point along one direction, and finds the middle.
func (p *picture) cross(x, y, dx, dy int, limit float64) (shift, unit float64, ok bool) {
	dark := func(n int) (on, in bool) {
		i, j := x+n*dx, y+n*dy
		if i < 0 || j < 0 || i >= p.width || j >= p.height {
			return false, false
		}
		return p.dark[j*p.width+i], true
	}
	if on, in := dark(0); !on || !in {
		return 0, 0, false
	}
	var runs [5]int
	ends := [2]int{}
	for side, step := range []int{-1, 1} {
		n := 0
		for part := range 3 {
			for {
				on, in := dark(n)
				if !in || on != (part%2 == 0) || float64(runs[2+step*part]) > 4*limit {
					break
				}
				runs[2+step*part]++
				n += step
			}
			if part == 0 {
				ends[side] = n
			}
		}
	}
	runs[2]-- // the middle dot was counted twice
	unit, ok = like(runs)
	return float64(ends[0]+ends[1]) / 2, unit, ok
}

func (p *picture) eyes() []eye {
	var out []eye
	for y := range p.height {
		var runs [5]int
		x, on := 0, false
		note := func() {
			unit, ok := like(runs)
			if !ok {
				return
			}
			middle := x - runs[4] - runs[3] - runs[2]/2 - 1
			up, unitY, ok := p.cross(middle, y, 0, 1, unit*3)
			if !ok {
				return
			}
			cy := y + int(math.Round(up))
			side, unitX, ok := p.cross(middle, cy, 1, 0, unit*3)
			if !ok || unitX > 2*unitY || unitY > 2*unitX {
				return
			}
			e := eye{point{float64(middle) + side + 0.5, float64(y) + up + 0.5}, (unitX + unitY) / 2, 1}
			for i := range out {
				if o := &out[i]; o.to(e.point) < 2*o.unit {
					n := float64(o.seen)
					o.x, o.y, o.unit = (o.x*n+e.x)/(n+1), (o.y*n+e.y)/(n+1), (o.unit*n+e.unit)/(n+1)
					o.seen++
					return
				}
			}
			out = append(out, e)
		}
		for ; x < p.width; x++ {
			if d := p.dark[y*p.width+x]; d != on {
				if on {
					note()
				}
				copy(runs[:], runs[1:])
				runs[4], on = 0, d
			}
			runs[4]++
		}
		if on {
			note()
		}
	}
	return out
}

// corners lists groups of three eyes that could belong to one code, the most
// likely first.
func (p *picture) corners() []triple {
	eyes := p.eyes()
	slices.SortFunc(eyes, func(a, b eye) int { return b.seen - a.seen })
	eyes = eyes[:min(len(eyes), 14)]
	var out []triple
	for i, a := range eyes {
		for j, b := range eyes {
			for k, c := range eyes {
				if i == j || i == k || j >= k {
					continue
				}
				ab, ac, bc := a.to(b.point), a.to(c.point), b.to(c.point)
				small, big := min(a.unit, b.unit, c.unit), max(a.unit, b.unit, c.unit)
				if big > 1.8*small || ab < 10*small || ac < 10*small {
					continue
				}
				fault := math.Abs(ab-ac)/max(ab, ac) + math.Abs(bc-math.Hypot(ab, ac))/bc + (big-small)/big
				if fault > 0.9 {
					continue
				}
				t := triple{a, b, c, fault}
				if (b.x-a.x)*(c.y-a.y)-(b.y-a.y)*(c.x-a.x) < 0 {
					t.right, t.bottom = c, b
				}
				out = append(out, t)
			}
		}
	}
	slices.SortFunc(out, func(a, b triple) int {
		if a.fault < b.fault {
			return -1
		}
		return 1
	})
	return out[:min(len(out), maxTries)]
}

func (p *picture) readAt(t triple) (string, bool) {
	// Across a code lie its size in squares, less the half eyes at both ends.
	across := t.top.to(t.right.point)/((t.top.unit+t.right.unit)/2) + t.top.to(t.bottom.point)/((t.top.unit+t.bottom.unit)/2)
	// The eyes were measured straight across the picture, which is further when
	// the code is turned.
	turn := math.Mod(math.Abs(math.Atan2(t.right.y-t.top.y, t.right.x-t.top.x)), math.Pi/2)
	across /= math.Cos(min(turn, math.Pi/2-turn))
	guess := int(math.Round((across/2 + 7 - 17) / 4))
	for _, off := range []int{0, 1, -1, 2, -2, 3, -3} {
		v := guess + off
		if v < 1 || v > 40 {
			continue
		}
		size := float64(17 + 4*v)
		far := point{t.right.x + t.bottom.x - t.top.x, t.right.y + t.bottom.y - t.top.y}
		views := []view{newView([4]point{t.top.point, t.right.point, far, t.bottom.point}, size, 3.5)}
		if v >= 2 {
			if at, ok := p.alignment(views[0], size); ok {
				views = append([]view{newView([4]point{t.top.point, t.right.point, at, t.bottom.point}, size, 6.5)}, views...)
			}
		}
		for _, w := range views {
			if text, ok := p.decode(w, v); ok {
				return text, true
			}
		}
	}
	return "", false
}

// view turns a place in the code into a place in the picture, which may have
// been taken at an angle.
type view [8]float64

func (v view) at(x, y float64) point {
	d := v[6]*x + v[7]*y + 1
	return point{(v[0]*x + v[1]*y + v[2]) / d, (v[3]*x + v[4]*y + v[5]) / d}
}

// newView works it out from four known places: the middles of the eyes, and a
// fourth one that is a distance in from the last corner.
func newView(at [4]point, size, in float64) view {
	from := [4]point{{3.5, 3.5}, {size - 3.5, 3.5}, {size - in, size - in}, {3.5, size - 3.5}}
	var m [8][9]float64
	for i := range 4 {
		f, t := from[i], at[i]
		m[2*i] = [9]float64{f.x, f.y, 1, 0, 0, 0, -f.x * t.x, -f.y * t.x, t.x}
		m[2*i+1] = [9]float64{0, 0, 0, f.x, f.y, 1, -f.x * t.y, -f.y * t.y, t.y}
	}
	for col := range 8 {
		best := col
		for r := col; r < 8; r++ {
			if math.Abs(m[r][col]) > math.Abs(m[best][col]) {
				best = r
			}
		}
		m[col], m[best] = m[best], m[col]
		if m[col][col] == 0 {
			return view{}
		}
		for r := range 8 {
			if r == col {
				continue
			}
			by := m[r][col] / m[col][col]
			for c := col; c < 9; c++ {
				m[r][c] -= by * m[col][c]
			}
		}
	}
	var v view
	for i := range v {
		v[i] = m[i][8] / m[i][i]
	}
	return v
}

// alignment finds the small square near the last corner.
func (p *picture) alignment(v view, size float64) (point, bool) {
	middle := size - 6.5
	best, most := point{}, 0
	reach := 2 + size/12
	for dy := -reach; dy <= reach; dy += 0.25 {
		for dx := -reach; dx <= reach; dx += 0.25 {
			score := 0
			for j := -2.0; j <= 2; j++ {
				for i := -2.0; i <= 2; i++ {
					at := v.at(middle+dx+i, middle+dy+j)
					if p.at(at.x, at.y) == (max(math.Abs(i), math.Abs(j)) != 1) {
						score++
					}
				}
			}
			at := v.at(middle+dx, middle+dy)
			here := v.at(middle, middle)
			if score > most || score == most && at.to(here) < best.to(here) {
				best, most = at, score
			}
		}
	}
	return best, most >= 22
}

func (p *picture) decode(v view, version int) (string, bool) {
	c := &code{version: version, size: 17 + 4*version}
	for range c.size {
		c.dark = append(c.dark, make([]bool, c.size))
		c.fixed = append(c.fixed, make([]bool, c.size))
	}
	c.patterns()
	wrong, all := 0, 0
	seen := make([][]bool, c.size)
	for y := range c.size {
		seen[y] = make([]bool, c.size)
		for x := range c.size {
			at := v.at(float64(x)+0.5, float64(y)+0.5)
			seen[y][x] = p.at(at.x, at.y)
			if y == 6 || x == 6 {
				all++
				if seen[y][x] != c.dark[y][x] {
					wrong++
				}
			}
		}
	}
	if wrong*4 > all { // the lines between the eyes don't fit this size
		return "", false
	}
	// The mask is written twice. Take the one that is closest to either.
	mask, least := 0, 99
	for m := range 8 {
		c.format(m)
		a, b := 0, 0
		for i := range 9 {
			if i != 6 {
				a += differ(seen[i][8], c.dark[i][8]) + differ(seen[8][i], c.dark[8][i])
			}
		}
		for i := range 8 {
			b += differ(seen[8][c.size-1-i], c.dark[8][c.size-1-i]) + differ(seen[c.size-1-i][8], c.dark[c.size-1-i][8])
		}
		if n := min(a, b); n < least {
			mask, least = m, n
		}
	}
	if least > 4 {
		return "", false
	}
	c.dark = seen
	c.mask(mask)
	raw := make([]byte, rawBits(version)/8)
	i := 0
	c.walk(func(x, y int) {
		if i < len(raw)*8 && c.dark[y][x] {
			raw[i/8] |= 1 << (7 - i%8)
		}
		i++
	})
	data, ok := unprotect(raw, version)
	if !ok {
		return "", false
	}
	return unpack(data, version)
}

func differ(a, b bool) int {
	if a == b {
		return 0
	}
	return 1
}

func unprotect(raw []byte, version int) ([]byte, bool) {
	count, ecc := blocks[version], eccBytes[version]
	short := count - len(raw)%count
	length := len(raw)/count - ecc
	parts := make([][]byte, count)
	for i := range length + 1 {
		for b := range parts {
			if i < length || b >= short {
				parts[b] = append(parts[b], raw[0])
				raw = raw[1:]
			}
		}
	}
	for range ecc {
		for b := range parts {
			parts[b] = append(parts[b], raw[0])
			raw = raw[1:]
		}
	}
	var out []byte
	for _, part := range parts {
		if !mend(part, ecc) {
			return nil, false
		}
		out = append(out, part[:len(part)-ecc]...)
	}
	return out, true
}

func unpack(data []byte, version int) (string, bool) {
	used := 0
	take := func(n int) int {
		v := 0
		for range n {
			if used < len(data)*8 {
				v = v<<1 | int(data[used/8]>>(7-used%8)&1)
			}
			used++
		}
		return v
	}
	if take(4) != 4 {
		return "", false // not plain bytes
	}
	n := take(lengthBits(version))
	if used+8*n > len(data)*8 {
		return "", false
	}
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(take(8))
	}
	return string(out), true
}

// The arithmetic of error correction, with powers of 2 and their logarithms.
var powers, logs = func() (p [510]byte, l [256]int) {
	v := byte(1)
	for i := range 255 {
		p[i], p[i+255], l[v] = v, v, i
		v = multiply(v, 2)
	}
	return p, l
}()

func times(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return powers[logs[a]+logs[b]]
}

func inverse(a byte) byte { return powers[255-logs[a]] }

// value of a polynomial, whose first number belongs to the lowest power.
func value(poly []byte, x byte) byte {
	out := byte(0)
	for _, c := range slices.Backward(poly) {
		out = times(out, x) ^ c
	}
	return out
}

// mend corrects damaged bytes in a block, in place. It reports false if there
// were too many.
func mend(block []byte, ecc int) bool {
	check := func() ([]byte, bool) {
		s, good := make([]byte, ecc), true
		for i := range s {
			for _, b := range block {
				s[i] = times(s[i], powers[i]) ^ b
			}
			good = good && s[i] == 0
		}
		return s, good
	}
	s, good := check()
	if good {
		return true
	}
	// Berlekamp and Massey's way to find a polynomial whose roots are where the
	// damage is.
	where, last := []byte{1}, []byte{1}
	size, gap, lastOff := 0, 1, byte(1)
	for n := range ecc {
		off := s[n]
		for i := 1; i <= size && i < len(where); i++ {
			off ^= times(where[i], s[n-i])
		}
		if off == 0 {
			gap++
			continue
		}
		before := slices.Clone(where)
		by := times(off, inverse(lastOff))
		for len(where) < len(last)+gap {
			where = append(where, 0)
		}
		for i, c := range last {
			where[i+gap] ^= times(by, c)
		}
		if 2*size <= n {
			size, last, lastOff, gap = n+1-size, before, off, 1
		} else {
			gap++
		}
	}
	if size > ecc/2 {
		return false
	}
	// How large the damage is follows from Forney's formula.
	much := make([]byte, ecc)
	for i := range much {
		for j := 0; j <= i && j < len(where); j++ {
			much[i] ^= times(where[j], s[i-j])
		}
	}
	found := 0
	for i := range block {
		power := len(block) - 1 - i
		back := powers[(255-power%255)%255]
		if value(where, back) != 0 {
			continue
		}
		slope := byte(0) // of where
		for j := 1; j < len(where); j += 2 {
			slope ^= times(where[j], powers[logs[back]*(j-1)%255])
		}
		if slope == 0 {
			return false
		}
		block[i] ^= times(powers[power%255], times(value(much, back), inverse(slope)))
		found++
	}
	_, good = check()
	return found == size && good
}
