// 生成测试用 800x600 渐变 PNG（stdlib only）
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

func main() {
	const w, h = 800, 600
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// 平滑渐变 + 圆形高光，PNG 体积可观
			r := uint8(128 + 127*math.Sin(float64(x)/40))
			g := uint8(128 + 127*math.Sin(float64(y)/30))
			b := uint8((x*255)/w/2 + (y*255)/h/2)
			dx, dy := float64(x-w/2), float64(y-h/2)
			if dx*dx+dy*dy < 90000 {
				r, g, b = 255, 255, 240
			}
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	f, err := os.Create(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}
