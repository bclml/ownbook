// Package qr draws and reads QR codes, so that an address can be scanned from a poster or
// a screen. It always uses bytes and error correction level M, which still
// reads with about 15% of the code damaged.
package qr

import (
	"bytes"
	"errors"
	"fmt"
)

// For level M, by version: error correction bytes per block, and blocks.
var (
	eccBytes = [41]int{0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28}
	blocks   = [41]int{0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49}
)

type code struct {
	version, size int
	dark, fixed   [][]bool // row, column
}

// Draw returns the squares of a code, by row and column. True is dark.
func Draw(text string) ([][]bool, error) {
	version := 1
	for ; version <= 40; version++ {
		if 4+lengthBits(version)+8*len(text) <= 8*dataBytes(version) {
			break
		}
	}
	if version > 40 {
		return nil, errors.New("that is too long for a QR code")
	}
	c := &code{version: version, size: 17 + 4*version}
	for range c.size {
		c.dark = append(c.dark, make([]bool, c.size))
		c.fixed = append(c.fixed, make([]bool, c.size))
	}
	c.patterns()
	c.place(c.protect(pack(text, version)))
	best, least := 0, -1
	for mask := range 8 {
		c.mask(mask)
		c.format(mask)
		if p := c.penalty(); least < 0 || p < least {
			best, least = mask, p
		}
		c.mask(mask) // doing it twice undoes it
	}
	c.mask(best)
	c.format(best)
	return c.dark, nil
}

func lengthBits(version int) int {
	if version < 10 {
		return 8
	}
	return 16
}

// rawBits is how many squares are left for data and error correction.
func rawBits(v int) int {
	n := (16*v+128)*v + 64
	if v >= 2 {
		a := v/7 + 2
		n -= (25*a-10)*a - 55
		if v >= 7 {
			n -= 36
		}
	}
	return n
}

func dataBytes(v int) int { return rawBits(v)/8 - eccBytes[v]*blocks[v] }

func pack(text string, version int) []byte {
	var out []byte
	used := 0
	add := func(value, bits int) {
		for i := bits - 1; i >= 0; i-- {
			if used%8 == 0 {
				out = append(out, 0)
			}
			out[used/8] |= byte(value>>i&1) << (7 - used%8)
			used++
		}
	}
	add(4, 4) // bytes
	add(len(text), lengthBits(version))
	for i := range len(text) {
		add(int(text[i]), 8)
	}
	limit := dataBytes(version)
	add(0, min(4, limit*8-used))
	for pad := byte(0xEC); len(out) < limit; pad ^= 0xEC ^ 0x11 {
		out = append(out, pad)
	}
	return out
}

func multiply(x, y byte) byte {
	z := 0
	for i := 7; i >= 0; i-- {
		z = z<<1 ^ z>>7*0x11D
		z ^= int(y>>i&1) * int(x)
	}
	return byte(z)
}

func divisor(degree int) []byte {
	out := make([]byte, degree)
	out[degree-1] = 1
	root := byte(1)
	for range degree {
		for j := range out {
			out[j] = multiply(out[j], root)
			if j+1 < degree {
				out[j] ^= out[j+1]
			}
		}
		root = multiply(root, 2)
	}
	return out
}

func remainder(data, by []byte) []byte {
	out := make([]byte, len(by))
	for _, b := range data {
		factor := b ^ out[0]
		copy(out, out[1:])
		out[len(out)-1] = 0
		for i := range out {
			out[i] ^= multiply(by[i], factor)
		}
	}
	return out
}

// protect splits the data in blocks, adds error correction, and mixes them.
func (c *code) protect(data []byte) []byte {
	count, ecc := blocks[c.version], eccBytes[c.version]
	raw := rawBits(c.version) / 8
	short := count - raw%count // blocks with one byte less
	length := raw/count - ecc
	by := divisor(ecc)
	var parts, checks [][]byte
	for i := range count {
		n := length
		if i >= short {
			n++
		}
		parts = append(parts, data[:n])
		checks = append(checks, remainder(data[:n], by))
		data = data[n:]
	}
	var out []byte
	for i := range length + 1 {
		for _, p := range parts {
			if i < len(p) {
				out = append(out, p[i])
			}
		}
	}
	for i := range ecc {
		for _, p := range checks {
			out = append(out, p[i])
		}
	}
	return out
}

func (c *code) set(x, y int, dark bool) { c.dark[y][x], c.fixed[y][x] = dark, true }

func abs(n int) int { return max(n, -n) }

// patterns draws everything that helps a camera find and read the code.
func (c *code) patterns() {
	for i := range c.size {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	for _, at := range [][2]int{{3, 3}, {c.size - 4, 3}, {3, c.size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y, d := at[0]+dx, at[1]+dy, max(abs(dx), abs(dy))
				if x >= 0 && x < c.size && y >= 0 && y < c.size {
					c.set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	spots := c.spots()
	last := len(spots) - 1
	for i, x := range spots {
		for j, y := range spots {
			if i == 0 && j == 0 || i == 0 && j == last || i == last && j == 0 {
				continue // a corner has its own pattern
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(x+dx, y+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	c.format(0) // keeps its place free
	if c.version < 7 {
		return
	}
	rest := c.version
	for range 12 {
		rest = rest<<1 ^ rest>>11*0x1F25
	}
	bits := c.version<<12 | rest
	for i := range 18 {
		dark := bits>>i&1 == 1
		c.set(c.size-11+i%3, i/3, dark)
		c.set(i/3, c.size-11+i%3, dark)
	}
}

func (c *code) spots() []int {
	if c.version == 1 {
		return nil
	}
	n := c.version/7 + 2
	step := (c.version*8 + n*3 + 5) / (n*4 - 4) * 2
	out := make([]int, n)
	out[0] = 6
	for i, at := n-1, c.size-7; i > 0; i, at = i-1, at-step {
		out[i] = at
	}
	return out
}

// format writes the error correction level and the mask, twice.
func (c *code) format(mask int) {
	data := mask // level M is 00
	rest := data
	for range 10 {
		rest = rest<<1 ^ rest>>9*0x537
	}
	bits := (data<<10 | rest) ^ 0x5412
	on := func(i int) bool { return bits>>i&1 == 1 }
	for i := range 6 {
		c.set(8, i, on(i))
	}
	c.set(8, 7, on(6))
	c.set(8, 8, on(7))
	c.set(7, 8, on(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, on(i))
	}
	for i := range 8 {
		c.set(c.size-1-i, 8, on(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, c.size-15+i, on(i))
	}
	c.set(8, c.size-8, true)
}

// place writes the data.
func (c *code) place(data []byte) {
	i := 0
	c.walk(func(x, y int) {
		if i < len(data)*8 {
			c.dark[y][x] = data[i/8]>>(7-i%8)&1 == 1
			i++
		}
	})
}

// walk visits the squares for data, in a zigzag from the bottom right.
func (c *code) walk(visit func(x, y int)) {
	for right := c.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for step := range c.size {
			for j := range 2 {
				x, y := right-j, step
				if (right+1)&2 == 0 {
					y = c.size - 1 - step
				}
				if !c.fixed[y][x] {
					visit(x, y)
				}
			}
		}
	}
}

func (c *code) mask(n int) {
	for y := range c.size {
		for x := range c.size {
			var flip bool
			switch n {
			case 0:
				flip = (x+y)%2 == 0
			case 1:
				flip = y%2 == 0
			case 2:
				flip = x%3 == 0
			case 3:
				flip = (x+y)%3 == 0
			case 4:
				flip = (x/3+y/2)%2 == 0
			case 5:
				flip = x*y%2+x*y%3 == 0
			case 6:
				flip = (x*y%2+x*y%3)%2 == 0
			case 7:
				flip = ((x+y)%2+x*y%3)%2 == 0
			}
			if flip && !c.fixed[y][x] {
				c.dark[y][x] = !c.dark[y][x]
			}
		}
	}
}

// penalty is higher for codes that are harder to read.
func (c *code) penalty() int {
	total, count := 0, 0
	look := []bool{true, false, true, true, true, false, true}
	for _, across := range []bool{true, false} {
		at := func(i, j int) bool {
			if j < 0 || j >= c.size {
				return false
			}
			if across {
				return c.dark[i][j]
			}
			return c.dark[j][i]
		}
		for i := range c.size {
			run := 1
			for j := 1; j <= c.size; j++ {
				if j < c.size && at(i, j) == at(i, j-1) {
					run++
					continue
				}
				if run >= 5 {
					total += run - 2
				}
				run = 1
			}
			for j := 0; j+7 <= c.size; j++ {
				match := true
				for k, want := range look {
					match = match && at(i, j+k) == want
				}
				if !match {
					continue
				}
				before, after := true, true
				for k := 1; k <= 4; k++ {
					before, after = before && !at(i, j-k), after && !at(i, j+6+k)
				}
				if before {
					total += 40
				}
				if after {
					total += 40
				}
			}
		}
	}
	for y := range c.size {
		for x := range c.size {
			if c.dark[y][x] {
				count++
			}
			if x > 0 && y > 0 {
				d := c.dark[y][x]
				if c.dark[y-1][x] == d && c.dark[y][x-1] == d && c.dark[y-1][x-1] == d {
					total += 3
				}
			}
		}
	}
	all := c.size * c.size
	return total + max(0, (abs(count*20-all*10)+all-1)/all-1)*10
}

// SVG draws a code as a picture that stays sharp at any size.
func SVG(text string) ([]byte, error) {
	squares, err := Draw(text)
	if err != nil {
		return nil, err
	}
	var path bytes.Buffer
	for y, row := range squares {
		for x, dark := range row {
			if dark {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", x+4, y+4)
			}
		}
	}
	size := len(squares) + 8 // with the empty edge that readers need
	return fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%dv%dH0z"/><path fill="#000" d="%s"/></svg>`, size, size, size, size, path.String()), nil
}
