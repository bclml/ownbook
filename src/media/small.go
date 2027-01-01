package media

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
)

const (
	smallSide  = 360
	friendSide = 1600
	maxPixels  = 120_000_000
	maxInput   = 80 << 20
)

// oneAtATime keeps many large pictures from filling the memory.
var oneAtATime = make(chan struct{}, 2)

// ErrCannotDraw means there is no small version of this kind of picture.
var ErrCannotDraw = errors.New("no preview for this kind of file")

// Small draws a small JPEG of a picture, the right way up.
func Small(in io.Reader) ([]byte, error) { return draw(in, smallSide) }

// ForFriends draws a picture to show to friends. Drawing it again leaves out
// everything the camera wrote in the file, such as where it was taken.
func ForFriends(in io.Reader) ([]byte, error) { return draw(in, friendSide) }

func draw(in io.Reader, side int) ([]byte, error) {
	oneAtATime <- struct{}{}
	defer func() { <-oneAtATime }()
	data, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil {
		return nil, err
	}
	// Looking at the size first stops a tiny file that claims to be enormous.
	size, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || len(data) > maxInput || size.Width <= 0 || size.Height <= 0 || size.Width > maxPixels/size.Height {
		return nil, ErrCannotDraw
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrCannotDraw
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, shrink(img, readExif(data[:min(len(data), 1<<20)]).turn, side), &jpeg.Options{Quality: 80})
	return out.Bytes(), err
}

// shrink averages blocks of pixels, and turns the picture the way the camera
// was held.
func shrink(img image.Image, turn, side int) image.Image {
	from := img.Bounds()
	w, h := from.Dx(), from.Dy()
	scale := min(1, float64(side)/float64(max(w, h)))
	sw, sh := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	sideways := turn >= 5 && turn <= 8
	bounds := image.Rect(0, 0, sw, sh)
	if sideways {
		bounds = image.Rect(0, 0, sh, sw)
	}
	out := image.NewRGBA(bounds)
	for y := range sh {
		for x := range sw {
			c := average(img, image.Rect(from.Min.X+x*w/sw, from.Min.Y+y*h/sh, from.Min.X+(x+1)*w/sw, from.Min.Y+(y+1)*h/sh))
			tx, ty := x, y
			switch turn {
			case 2:
				tx = sw - 1 - x
			case 3:
				tx, ty = sw-1-x, sh-1-y
			case 4:
				ty = sh - 1 - y
			case 5:
				tx, ty = y, x
			case 6:
				tx, ty = sh-1-y, x
			case 7:
				tx, ty = sh-1-y, sw-1-x
			case 8:
				tx, ty = y, sw-1-x
			}
			out.SetRGBA(tx, ty, c)
		}
	}
	return out
}

// average samples up to 4 by 4 points of a block, on white where see-through.
func average(img image.Image, block image.Rectangle) color.RGBA {
	var r, g, b, n uint32
	stepX, stepY := max(1, block.Dx()/4), max(1, block.Dy()/4)
	for y := block.Min.Y; y < max(block.Max.Y, block.Min.Y+1); y += stepY {
		for x := block.Min.X; x < max(block.Max.X, block.Min.X+1); x += stepX {
			pr, pg, pb, pa := img.At(x, y).RGBA()
			white := 0xffff - pa
			r, g, b, n = r+(pr+white)>>8, g+(pg+white)>>8, b+(pb+white)>>8, n+1
		}
	}
	return color.RGBA{uint8(min(255, r/n)), uint8(min(255, g/n)), uint8(min(255, b/n)), 255}
}
