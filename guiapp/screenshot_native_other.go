//go:build !windows

package guiapp

import "fmt"

// nativeScreenshot is not available on non-Windows platforms.
// Falls back to the command-line approach.
func nativeScreenshot() (string, error) {
	return "", fmt.Errorf("native screenshot not supported on this platform")
}

// nativeScreenshotThumbRect is not available on non-Windows platforms; the
// Skydive diff falls back to the PNG capture path.
func nativeScreenshotThumbRect(x, y, w, h, gridW, gridH int) ([]byte, error) {
	return nil, fmt.Errorf("native thumbnail not supported on this platform")
}

// nativeScreenshotThumbScreen is not available on non-Windows platforms.
func nativeScreenshotThumbScreen(gridW, gridH int) ([]byte, int, int, error) {
	return nil, 0, 0, fmt.Errorf("native thumbnail not supported on this platform")
}

// downsampleBGRAToLuminance is the platform-neutral implementation the
// Windows GDI path uses; it is compiled on every platform so tests and stubs
// stay buildable.
func downsampleBGRAToLuminance(pixelData []byte, w, h, gridW, gridH int) []byte {
	out := make([]byte, gridW*gridH)
	for gy := 0; gy < gridH; gy++ {
		y0 := gy * h / gridH
		y1 := (gy + 1) * h / gridH
		if y1 <= y0 {
			y1 = y0 + 1
			if y1 > h {
				y1 = h
			}
		}
		for gx := 0; gx < gridW; gx++ {
			x0 := gx * w / gridW
			x1 := (gx + 1) * w / gridW
			if x1 <= x0 {
				x1 = x0 + 1
				if x1 > w {
					x1 = w
				}
			}
			var sum, n uint64
			for py := y0; py < y1; py++ {
				row := py * w * 4
				for px := x0; px < x1; px++ {
					i := row + px*4
					if i+2 >= len(pixelData) {
						continue
					}
					sum += uint64(pixelData[i] + pixelData[i+1] + pixelData[i+2]) / 3
					n++
				}
			}
			if n > 0 {
				out[gy*gridW+gx] = byte(sum / n)
			}
		}
	}
	return out
}
