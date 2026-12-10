// Draws apk-launcher's icon: a phone with a play button on a rounded
// square. go run ./packaging/icon <out.png> [size]
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"strconv"
)

func main() {
	out, size := "icon.png", 256
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	if len(os.Args) > 2 {
		size, _ = strconv.Atoi(os.Args[2])
	}
	const ss = 4 // supersampling, for smooth edges
	n := size * ss
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	f := float64(n)
	inRound := func(x, y, x0, y0, x1, y1, r float64) bool {
		cx := math.Max(x0+r, math.Min(x, x1-r))
		cy := math.Max(y0+r, math.Min(y, y1-r))
		return x >= x0 && x <= x1 && y >= y0 && y <= y1 && (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
	}
	// the play triangle, pointing right
	tri := func(x, y float64) bool {
		ax, ay := 0.44*f, 0.36*f
		bx, by := 0.44*f, 0.62*f
		cx, cy := 0.64*f, 0.49*f
		s := func(px, py, qx, qy float64) float64 { return (x-qx)*(py-qy) - (px-qx)*(y-qy) }
		d1, d2, d3 := s(ax, ay, bx, by), s(bx, by, cx, cy), s(cx, cy, ax, ay)
		neg := d1 < 0 || d2 < 0 || d3 < 0
		pos := d1 > 0 || d2 > 0 || d3 > 0
		return !(neg && pos)
	}
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					x, y := float64(px*ss+sx)+0.5, float64(py*ss+sy)+0.5
					if !inRound(x, y, 0.04*f, 0.04*f, 0.96*f, 0.96*f, 0.2*f) {
						continue
					}
					// background: teal to deep blue, top-left to bottom-right
					t := (x + y) / (2 * f)
					cr, cg, cb := 0x1d+t*(0x3a-0x1d), 0xc8+t*(0x4c-0xc8), 0xb0+t*(0xd9-0xb0)
					switch {
					case inRound(x, y, 0.29*f, 0.16*f, 0.71*f, 0.84*f, 0.07*f) &&
						!inRound(x, y, 0.33*f, 0.22*f, 0.67*f, 0.76*f, 0.03*f):
						cr, cg, cb = 255, 255, 255 // the phone's frame
					case inRound(x, y, 0.45*f, 0.785*f, 0.55*f, 0.81*f, 0.012*f):
						cr, cg, cb = 255, 255, 255 // its button
					case tri(x, y):
						cr, cg, cb = 255, 255, 255
					case inRound(x, y, 0.33*f, 0.22*f, 0.67*f, 0.76*f, 0.03*f):
						cr, cg, cb = cr*0.55, cg*0.55, cb*0.55 // the screen
					}
					r, g, b, a = r+cr, g+cg, b+cb, a+1
				}
			}
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(255 * a / ss / ss)})
			}
		}
	}
	fh, err := os.Create(out)
	if err != nil {
		panic(err)
	}
	defer fh.Close()
	if err := png.Encode(fh, img); err != nil {
		panic(err)
	}
}
