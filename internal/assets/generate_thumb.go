//go:build ignore

// Generator thumbnail bawaan (placeholder untuk video yang cover-nya tidak
// tersedia). Hasilnya harus BUKAN hitam: video dengan thumbnail hitam tampak
// seperti pesan rusak di Telegram.
//
// Jalankan dari folder ini:
//
//	go run generate_thumb.go
package main

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
)

func main() {
	const (
		width  = 320
		height = 180
		radius = 34.0
	)

	cx, cy := float64(width)/2, float64(height)/2

	// Titik segitiga tombol play.
	ax, ay := cx-10, cy-15
	bx, by := cx-10, cy+15
	px, py := cx+16, cy

	img := image.NewRGBA(image.Rect(0, 0, width, height))

	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5

			// Gradien diagonal biru-gelap, bukan hitam pekat.
			t := fx/width*0.5 + fy/height*0.5
			r := clamp(36 - 18*t)
			g := clamp(48 - 24*t)
			b := clamp(64 - 28*t)

			// Lingkaran putih lembut di tengah.
			dx, dy := fx-cx, fy-cy
			if dx*dx+dy*dy <= radius*radius {
				r, g, b = blend(r, g, b, 255, 255, 255, 0.92)
			}

			// Segitiga play gelap di atas lingkaran.
			if pointInTriangle(fx, fy, ax, ay, bx, by, px, py) {
				r, g, b = blend(r, g, b, 30, 41, 59, 1)
			}

			img.Set(x, y, color.RGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 255})
		}
	}

	f, err := os.Create("default_thumb.jpg")
	if err != nil {
		panic(err)
	}
	defer func() { _ = f.Close() }()

	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 88}); err != nil {
		panic(err)
	}
}

func clamp(v float64) float64 {
	if v < 8 {
		return 8
	}
	if v > 255 {
		return 255
	}
	return v
}

func blend(dstR, dstG, dstB float64, r, g, b uint8, alpha float64) (float64, float64, float64) {
	return dstR*(1-alpha) + float64(r)*alpha,
		dstG*(1-alpha) + float64(g)*alpha,
		dstB*(1-alpha) + float64(b)*alpha
}

// pointInTriangle memakai uji tanda cross product (barycentric sederhana).
func pointInTriangle(px, py, ax, ay, bx, by, cx, cy float64) bool {
	d1 := sign(px, py, ax, ay, bx, by)
	d2 := sign(px, py, bx, by, cx, cy)
	d3 := sign(px, py, cx, cy, ax, ay)

	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0

	return !(hasNeg && hasPos)
}

func sign(px, py, ax, ay, bx, by float64) float64 {
	return (px-bx)*(ay-by) - (ax-bx)*(py-by)
}
