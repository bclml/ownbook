package qr

import (
	"slices"
)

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
