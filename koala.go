// Picture to C64 multicolour bitmap (160x200, Koala layout): scaled to fit
// the screen, one background colour for the whole picture and three more per
// 4x8 cell, chosen with ordered dithering.
//
// Sid Choudhuri (m0nde). GPL-3.0-or-later.
package main

import (
	"image"
	"math"
)

// The C64 palette (Colodore)
var c64Palette = [16][3]float64{
	{0x00, 0x00, 0x00}, {0xFF, 0xFF, 0xFF}, {0x81, 0x33, 0x38}, {0x75, 0xCE, 0xC8},
	{0x8E, 0x3C, 0x97}, {0x56, 0xAC, 0x4D}, {0x2E, 0x2C, 0x9B}, {0xED, 0xF1, 0x71},
	{0x8E, 0x50, 0x29}, {0x55, 0x38, 0x00}, {0xC4, 0x6C, 0x71}, {0x4A, 0x4A, 0x4A},
	{0x7B, 0x7B, 0x7B}, {0xA9, 0xFF, 0x9F}, {0x70, 0x6D, 0xEB}, {0xB2, 0xB2, 0xB2},
}

// 4x4 Bayer matrix, -0.5..0.5
var bayer4 = [4][4]float64{
	{0, 8, 2, 10}, {12, 4, 14, 6}, {3, 11, 1, 9}, {15, 7, 13, 5},
}

const ditherAmount = 40.0 // 0-255 scale

type rgb [3]float64

func dist(a, b rgb) float64 {
	// Weighted RGB, close enough to perception for 16 colours
	dr, dg, db := a[0]-b[0], a[1]-b[1], a[2]-b[2]
	return 2*dr*dr + 4*dg*dg + 3*db*db
}

// Scale to fit 320x184 (keeping the shape), then to 160 wide pixels,
// centred on black. The top and bottom character rows stay black: the C64
// shows a title and the keys there.
func fitC64(img image.Image) [200][160]rgb {
	var out [200][160]rgb
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	if w < 1 || h < 1 {
		return out
	}
	scale := math.Min(320/w, 184/h)
	dw, dh := w*scale/2, h*scale // in wide pixels
	ox, oy := (160-dw)/2, 8+(184-dh)/2

	for y := 0; y < 200; y++ {
		for x := 0; x < 160; x++ {
			// Area of the source covered by this wide pixel
			fx0 := (float64(x) - ox) / dw * w
			fx1 := (float64(x+1) - ox) / dw * w
			fy0 := (float64(y) - oy) / dh * h
			fy1 := (float64(y+1) - oy) / dh * h
			if fx1 <= 0 || fy1 <= 0 || fx0 >= w || fy0 >= h {
				continue
			}
			out[y][x] = average(img, b, fx0, fy0, fx1, fy1)
		}
	}
	return out
}

// Average colour of a source rectangle (sampled on a grid, up to 6x6)
func average(img image.Image, b image.Rectangle, x0, y0, x1, y1 float64) rgb {
	x0, y0 = math.Max(x0, 0), math.Max(y0, 0)
	x1, y1 = math.Min(x1, float64(b.Dx())), math.Min(y1, float64(b.Dy()))
	nx := int(math.Min(6, math.Max(1, math.Ceil(x1-x0))))
	ny := int(math.Min(6, math.Max(1, math.Ceil(y1-y0))))
	var s rgb
	for j := 0; j < ny; j++ {
		for i := 0; i < nx; i++ {
			px := b.Min.X + int(x0+(float64(i)+0.5)*(x1-x0)/float64(nx))
			py := b.Min.Y + int(y0+(float64(j)+0.5)*(y1-y0)/float64(ny))
			r, g, bb, _ := img.At(px, py).RGBA()
			s[0] += float64(r >> 8)
			s[1] += float64(g >> 8)
			s[2] += float64(bb >> 8)
		}
	}
	n := float64(nx * ny)
	return rgb{s[0] / n, s[1] / n, s[2] / n}
}

func nearest(c rgb, set []int) (int, float64) {
	best, bd := set[0], math.MaxFloat64
	for _, i := range set {
		if d := dist(c, rgb(c64Palette[i])); d < bd {
			best, bd = i, d
		}
	}
	return best, bd
}

var all16 = []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// Pixel with its ordered-dither offset added
func dithered(pix *[200][160]rgb, x, y int) rgb {
	t := (bayer4[y&3][x&3]/16 - 0.47) * ditherAmount
	c := pix[y][x]
	return rgb{c[0] + t, c[1] + t, c[2] + t}
}

// The cell's colours, background first, and the error with them
func bestCell(pix *[200][160]rgb, cx, cy, bg int) ([4]int, float64) {
	// Candidates: the colours most often nearest to the cell's pixels
	var count [16]int
	for y := 0; y < 8; y++ {
		for x := 0; x < 4; x++ {
			n, _ := nearest(dithered(pix, cx*4+x, cy*8+y), all16)
			count[n]++
		}
	}
	var cand []int
	for k := 0; k < 7; k++ {
		bi, bc := -1, 0
		for i, c := range count {
			if c > bc && i != bg {
				bi, bc = i, c
			}
		}
		if bi < 0 {
			break
		}
		cand = append(cand, bi)
		count[bi] = 0
	}
	for len(cand) < 3 {
		for _, i := range all16 {
			if i != bg && !contains(cand, i) {
				cand = append(cand, i)
				break
			}
		}
	}

	best := [4]int{bg, cand[0], cand[1], cand[2]}
	bestErr := math.MaxFloat64
	for a := 0; a < len(cand); a++ {
		for b := a + 1; b < len(cand); b++ {
			for c := b + 1; c < len(cand); c++ {
				set := []int{bg, cand[a], cand[b], cand[c]}
				e := 0.0
				for y := 0; y < 8; y++ {
					for x := 0; x < 4; x++ {
						_, d := nearest(dithered(pix, cx*4+x, cy*8+y), set)
						e += d
					}
				}
				if e < bestErr {
					bestErr = e
					best = [4]int{bg, cand[a], cand[b], cand[c]}
				}
			}
		}
	}
	return best, bestErr
}

func contains(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Koala layout: bitmap 8000, screen 1000, colour 1000, background 1
func toKoala(img image.Image) []byte {
	pix := fitC64(img)

	// Background: try the most common nearest colours over the whole picture
	var count [16]int
	for y := 0; y < 200; y += 2 {
		for x := 0; x < 160; x += 2 {
			n, _ := nearest(pix[y][x], all16)
			count[n]++
		}
	}
	var bgs []int
	for k := 0; k < 3; k++ {
		bi, bc := 0, -1
		for i, c := range count {
			if c > bc && !contains(bgs, i) {
				bi, bc = i, c
			}
		}
		bgs = append(bgs, bi)
	}

	var cells [25][40][4]int
	bestBG, bestTotal := bgs[0], math.MaxFloat64
	for _, bg := range bgs {
		var cs [25][40][4]int
		total := 0.0
		for cy := 0; cy < 25; cy++ {
			for cx := 0; cx < 40; cx++ {
				c, e := bestCell(&pix, cx, cy, bg)
				cs[cy][cx] = c
				total += e
			}
		}
		if total < bestTotal {
			bestTotal, bestBG, cells = total, bg, cs
		}
	}

	out := make([]byte, koalaSize)
	for cy := 0; cy < 25; cy++ {
		for cx := 0; cx < 40; cx++ {
			set := cells[cy][cx]
			for y := 0; y < 8; y++ {
				var b byte
				for x := 0; x < 4; x++ {
					c, _ := nearest(dithered(&pix, cx*4+x, cy*8+y), set[:])
					var bits byte
					switch c {
					case set[0]:
						bits = 0
					case set[1]:
						bits = 1
					case set[2]:
						bits = 2
					default:
						bits = 3
					}
					b |= bits << (6 - 2*x)
				}
				out[(cy*40+cx)*8+y] = b
			}
			out[8000+cy*40+cx] = byte(set[1]<<4 | set[2])
			out[9000+cy*40+cx] = byte(set[3])
		}
	}
	out[10000] = byte(bestBG)
	return out
}
