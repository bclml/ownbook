package maps

import (
	"encoding/binary"
	"errors"
	"math"
)

// This reads just enough of a vector tile (MVT) to find the names in it. The
// page draws the tiles itself.

type place struct {
	name, kind string
	x, y       float64 // in the tile, 0 to 1
}

// fields walks the parts of a protocol buffer.
func fields(b []byte, each func(number int, value uint64, part []byte) error) error {
	bad := errors.New("the map is damaged")
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return bad
		}
		b = b[n:]
		var value uint64
		var part []byte
		switch key & 7 {
		case 0:
			if value, n = binary.Uvarint(b); n <= 0 {
				return bad
			}
			b = b[n:]
		case 1, 5:
			size := 8
			if key&7 == 5 {
				size = 4
			}
			if len(b) < size {
				return bad
			}
			b = b[size:]
		case 2:
			size, n := binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return bad
			}
			part, b = b[n:n+int(size)], b[n+int(size):]
		default:
			return bad
		}
		if err := each(int(key>>3), value, part); err != nil {
			return err
		}
	}
	return nil
}

var named = map[string]bool{"places": true, "pois": true, "roads": true}

func names(tile []byte) ([]place, error) {
	out := []place{}
	err := fields(tile, func(number int, _ uint64, layer []byte) error {
		if number != 3 {
			return nil
		}
		name, extent := "", 4096.0
		keys, values, features := []string{}, []string{}, [][]byte{}
		if err := fields(layer, func(number int, value uint64, part []byte) error {
			switch number {
			case 1:
				name = string(part)
			case 2:
				features = append(features, part)
			case 3:
				keys = append(keys, string(part))
			case 4:
				text := ""
				err := fields(part, func(number int, _ uint64, part []byte) error {
					if number == 1 {
						text = string(part)
					}
					return nil
				})
				values = append(values, text)
				return err
			case 5:
				extent = float64(max(1, value))
			}
			return nil
		}); err != nil || !named[name] {
			return err
		}
		for _, f := range features {
			p := place{kind: name}
			if err := fields(f, func(number int, _ uint64, part []byte) error {
				all := []uint64{}
				for (number == 2 || number == 4) && len(part) > 0 && (number == 2 || len(all) < 3) {
					v, n := binary.Uvarint(part)
					if n <= 0 {
						return errors.New("the map is damaged")
					}
					all, part = append(all, v), part[n:]
				}
				if number == 4 && len(all) == 3 {
					p.x, p.y = zigzag(all[1])/extent, zigzag(all[2])/extent
				}
				for i := 0; number == 2 && i+1 < len(all); i += 2 {
					if all[i] >= uint64(len(keys)) || all[i+1] >= uint64(len(values)) {
						return errors.New("the map is damaged")
					}
					switch keys[all[i]] {
					case "name":
						p.name = values[all[i+1]]
					case "kind":
						if name != "roads" {
							p.kind = values[all[i+1]]
						}
					}
				}
				return nil
			}); err != nil {
				return err
			}
			if p.name != "" && p.x >= 0 && p.x <= 1 && p.y >= 0 && p.y <= 1 {
				out = append(out, p)
			}
		}
		return nil
	})
	return out, err
}

func zigzag(v uint64) float64 { return float64(int64(v>>1) ^ -int64(v&1)) }

func tileAt(z uint32, lon, lat float64) (x, y uint32) {
	n := float64(uint32(1) << z)
	lat = math.Max(-85.05, math.Min(85.05, lat)) * math.Pi / 180
	fx, fy := (lon+180)/360*n, (1-math.Log(math.Tan(lat)+1/math.Cos(lat))/math.Pi)/2*n
	return uint32(math.Max(0, math.Min(n-1, fx))), uint32(math.Max(0, math.Min(n-1, fy)))
}

func placeAt(z, x, y uint32, px, py float64) (lon, lat float64) {
	n := float64(uint32(1) << z)
	return (float64(x)+px)/n*360 - 180, math.Atan(math.Sinh(math.Pi*(1-2*(float64(y)+py)/n))) * 180 / math.Pi
}
