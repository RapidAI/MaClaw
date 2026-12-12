//go:build amd64

package kokoro

import (
	"testing"
	"time"
)

func benchDot4x2(b *testing.B, inC, taps, positions int) {
	if !useKokoroStridedFMA() {
		b.Skip()
	}
	x := make([]float32, (positions+taps+1)*inC)
	w := make([]float32, 4*taps*inC)
	b.SetBytes(int64(positions / 2 * 8 * taps * inC * 4))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		acc := float32(0)
		for it := 0; it+1 < positions; it += 2 {
			r0, r1, r2, r3, r4, r5, r6, r7 := dotStridedFMA4x2(x[it*inC:], inC, w, inC, taps*inC, taps, inC)
			acc += r0 + r1 + r2 + r3 + r4 + r5 + r6 + r7
		}
		if acc == 12345.678 {
			b.Fatal(acc)
		}
	}
}

func BenchmarkDotStridedFMA4x2K7C128(b *testing.B) { benchDot4x2(b, 128, 7, 35041) }

func benchDot4x4(b *testing.B, inC, taps, positions int) {
	if !cpuSupportsKokoroAVX512VL() {
		b.Skip()
	}
	x := make([]float32, (positions+taps+4)*inC)
	w := make([]float32, 4*taps*inC)
	b.SetBytes(int64(positions / 4 * 16 * taps * inC * 4))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		acc := float32(0)
		for it := 0; it+3 < positions; it += 4 {
			r0, r1, r2, r3, r4, r5, r6, r7, r8, r9, r10, r11, r12, r13, r14, r15 := dotStridedFMA4x4(x[it*inC:], inC, w, inC, taps*inC, taps, inC)
			acc += r0 + r1 + r2 + r3 + r4 + r5 + r6 + r7 + r8 + r9 + r10 + r11 + r12 + r13 + r14 + r15
		}
		if acc == 12345.678 {
			b.Fatal(acc)
		}
	}
}

func BenchmarkDotStridedFMA4x4K7C128(b *testing.B) { benchDot4x4(b, 128, 7, 35040) }

func benchGMACFloat(b *testing.B, n, taps, positions int) {
	if !cpuSupportsKokoroAVX512VL() {
		b.Skip()
	}
	x := make([]float32, (positions+taps+4)*n)
	w := make([]float32, 4*taps*n)
	for i := range x {
		x[i] = 0.01
	}
	for i := range w {
		w[i] = 0.02
	}
	macs := int64(positions/4) * 4 * 4 * int64(taps) * int64(n)
	b.ResetTimer()
	t0 := time.Now()
	for i := 0; i < b.N; i++ {
		acc := float32(0)
		for it := 0; it+3 < positions; it += 4 {
			r0, r1, r2, r3, r4, r5, r6, r7, r8, r9, r10, r11, r12, r13, r14, r15 := dotStridedFMA4x4(x[it*n:], n, w, n, taps*n, taps, n)
			acc += r0 + r1 + r2 + r3 + r4 + r5 + r6 + r7 + r8 + r9 + r10 + r11 + r12 + r13 + r14 + r15
		}
		if acc == 12345.678 {
			b.Fatal(acc)
		}
	}
	b.ReportMetric(float64(macs)*float64(b.N)/time.Since(t0).Seconds()/1e9, "GMAC/s")
}

func benchGMACVNNI(b *testing.B, n, taps, positions int) {
	if !cpuSupportsKokoroVNNI256() {
		b.Skip()
	}
	x := make([]int8, (positions+taps+4)*n)
	raw := make([]int8, taps*8*n)
	for i := range x {
		x[i] = int8(i%7) - 3
	}
	for i := range raw {
		raw[i] = int8(i%5) - 2
	}
	pack := packVNNI8(raw, taps, n)
	dst := make([]int32, 32)
	wStride := (n / 4) * 32
	macs := int64(positions/4) * 8 * 4 * int64(taps) * int64(n)
	b.ResetTimer()
	t0 := time.Now()
	for i := 0; i < b.N; i++ {
		acc := int32(0)
		for it := 0; it+3 < positions; it += 4 {
			dotVNNI4x8(&x[it*n], n, n, &pack[0], wStride, taps, n, &dst[0])
			acc += dst[0]
		}
		if acc == 123456789 {
			b.Fatal(acc)
		}
	}
	b.ReportMetric(float64(macs)*float64(b.N)/time.Since(t0).Seconds()/1e9, "GMAC/s")
}

func BenchmarkDotVNNI4x8K7C128(b *testing.B)        { benchGMACVNNI(b, 128, 7, 8192) }
func BenchmarkDotStridedFMA4x4GMACK7(b *testing.B)  { benchGMACFloat(b, 128, 7, 8192) }
func BenchmarkDotStridedFMA4x4K3C256(b *testing.B)  { benchDot4x4(b, 256, 3, 5840) }
func BenchmarkDotStridedFMA4x2K3C256(b *testing.B)  { benchDot4x2(b, 256, 3, 5841) }
func BenchmarkDotStridedFMA4x2K11C128(b *testing.B) { benchDot4x2(b, 128, 11, 35041) }
func BenchmarkDotStridedFMA4x2K7C1090(b *testing.B) { benchDot4x2(b, 1090, 7, 580) }

func benchDot2(b *testing.B, inC, taps, positions int) {
	if !useKokoroStridedFMA() {
		b.Skip()
	}
	x := make([]float32, (positions+taps+1)*inC)
	w := make([]float32, taps*inC)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		acc := float32(0)
		for it := 0; it+1 < positions; it += 2 {
			r0, r1 := dotStridedFMA2(x[it*inC:], inC, w, inC, taps, inC)
			acc += r0 + r1
		}
		if acc == 12345.678 {
			b.Fatal(acc)
		}
	}
}

func BenchmarkDotStridedFMA2K7C128(b *testing.B) { benchDot2(b, 128, 7, 35041) }

func benchConv4x2G(b *testing.B, inC, taps, positions int) {
	if !useKokoroStridedFMA() {
		b.Skip()
	}
	x := make([]float32, (positions+taps+1)*inC)
	w := make([]float32, 4*taps*inC)
	bias := make([]float32, 4)
	out := make([]float32, 4*positions)
	b.SetBytes(int64(positions / 2 * 8 * taps * inC * 4))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for it := 0; it+1 < positions; it += 2 {
			conv4x2G(x[it*inC:], inC, w, inC, taps*inC, taps, inC, inC,
				out[it:], positions, 1, bias, nil)
		}
	}
}

func BenchmarkConv4x2GK7C128(b *testing.B)  { benchConv4x2G(b, 128, 7, 35041) }
func BenchmarkConv4x2GK11C128(b *testing.B) { benchConv4x2G(b, 128, 11, 35041) }
func BenchmarkConv4x2GK3C256(b *testing.B)  { benchConv4x2G(b, 256, 3, 5841) }
