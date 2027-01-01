package media

import (
	"bytes"
	"image"
	"image/color"
	"io"
	"math/bits"
)

// Look describes what a picture looks like, so that a smaller or squeezed copy
// of it gives nearly the same answer. Each bit says whether one part of the
// picture is brighter than the part next to it.
type Look struct {
	Across uint64 `json:"a"`
	Down   uint64 `json:"d"`
	Width  int    `json:"w"`
	Height int    `json:"h"`
}

// maxDiffer is how many of the 128 bits may differ. Two photos taken right
// after each other usually differ in more.
const maxDiffer = 5

// LookOf works from a small picture, and the size of the real one.
func LookOf(small io.Reader, original io.Reader) (Look, error) {
	img, _, err := image.Decode(small)
	if err != nil {
		return Look{}, ErrCannotDraw
	}
	head, err := io.ReadAll(io.LimitReader(original, 1<<20))
	if err != nil {
		return Look{}, err
	}
	size, _, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil {
		return Look{}, ErrCannotDraw
	}
	l := Look{Width: size.Width, Height: size.Height}
	if img.Bounds().Dx() > img.Bounds().Dy() != (l.Width > l.Height) { // turned by the camera
		l.Width, l.Height = l.Height, l.Width
	}
	var grid [9][9]int
	b := img.Bounds()
	for y := range 9 {
		for x := range 9 {
			block := image.Rect(b.Min.X+x*b.Dx()/9, b.Min.Y+y*b.Dy()/9, b.Min.X+(x+1)*b.Dx()/9, b.Min.Y+(y+1)*b.Dy()/9)
			grid[y][x] = brightness(img, block)
		}
	}
	for y := range 8 {
		for x := range 8 {
			if grid[y][x+1] > grid[y][x]+1 {
				l.Across |= 1 << (8*y + x)
			}
			if grid[y+1][x] > grid[y][x]+1 {
				l.Down |= 1 << (8*y + x)
			}
		}
	}
	return l, nil
}

func brightness(img image.Image, block image.Rectangle) int {
	sum, n := 0, 0
	for y := block.Min.Y; y < block.Max.Y; y++ {
		for x := block.Min.X; x < block.Max.X; x++ {
			sum += int(color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y)
			n++
		}
	}
	return sum / max(n, 1)
}

// Plain pictures, such as a white page, all look alike and can't be told apart.
func (l Look) Plain() bool {
	n := bits.OnesCount64(l.Across) + bits.OnesCount64(l.Down)
	return n < 20 || n > 108
}

// Alike reports whether two pictures are copies of each other, possibly in
// another size or quality.
func (l Look) Alike(o Look) bool {
	if l.Plain() || o.Plain() || l.Height == 0 || o.Height == 0 {
		return false
	}
	shape := float64(l.Width) * float64(o.Height) / (float64(l.Height) * float64(o.Width))
	return shape > 0.97 && shape < 1.03 && bits.OnesCount64(l.Across^o.Across)+bits.OnesCount64(l.Down^o.Down) <= maxDiffer
}

// Keys are short pieces of a look. Two alike pictures always share at least
// one, so only pictures that share one need to be compared.
func (l Look) Keys() [8]uint32 {
	var out [8]uint32
	for i := range 4 {
		out[i] = uint32(i)<<16 | uint32(l.Across>>(16*i)&0xffff)
		out[i+4] = uint32(i+4)<<16 | uint32(l.Down>>(16*i)&0xffff)
	}
	return out
}
