// Package icon draws YourBook's icon: an open book on a blue square. It is the
// same one as the Android app's, in android/res/drawable/icon.xml.
package icon

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// PNG gives the icon as a picture of size by size dots.
func PNG(size int) []byte {
	const fine = 4 // each dot is the average of 4 by 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var square, book int
			for i := range fine * fine {
				px := (float64(x) + (float64(i%fine)+.5)/fine) / float64(size) * 108
				py := (float64(y) + (float64(i/fine)+.5)/fine) / float64(size) * 108
				if inSquare(px, py) {
					square++
				}
				if inBook(px, py) {
					book++
				}
			}
			if square == 0 {
				continue
			}
			mix := func(c float64) uint8 {
				part := float64(book) / float64(square)
				return uint8(c*(1-part) + 255*part)
			}
			img.SetNRGBA(x, y, color.NRGBA{mix(0x1F), mix(0x5F), mix(0xBF), uint8(square * 255 / (fine * fine))})
		}
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img) // a buffer takes everything
	return out.Bytes()
}

// The drawing is 108 wide and high. The corners have a radius of 20.
func inSquare(x, y float64) bool {
	dx, dy := math.Max(0, math.Abs(x-54)-30), math.Max(0, math.Abs(y-54)-30)
	return dx*dx+dy*dy <= 20*20
}

// Two pages with a gap of 4. Their upper and lower edges are a little curved.
func inBook(x, y float64) bool {
	d := math.Abs(x - 54)
	if d < 2 || d > 26 {
		return false
	}
	t := (26 - d) / 24
	curve := func(a, b, c, e float64) float64 {
		u := 1 - t
		return u*u*u*a + 3*u*u*t*b + 3*u*t*t*c + t*t*t*e
	}
	return y >= curve(30, 26, 26, 32) && y <= curve(76, 72, 72, 78)
}
