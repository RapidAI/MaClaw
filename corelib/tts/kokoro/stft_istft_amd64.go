//go:build amd64

package kokoro

// istft20Across overlap-adds an nFFT=20 inverse by streaming each coefficient
// across frames. k is applied from low to high, matching idftFrameInto, and
// the overlap-add stays in frame order. Other sizes return false.
func istft20Across(out, den, reFull, imFull, win []float32, frames, nFFT, hop int) bool {
	if nFFT != 20 || frames <= 0 || hop <= 0 {
		return false
	}
	const nFFT20 = 20
	const bins = 11
	const chunk = 256
	tables := getDFTTables(nFFT20)
	sums := make([]float64, nFFT20*chunk)
	frame := make([]float32, nFFT20)
	for t0 := 0; t0 < frames; t0 += chunk {
		nFrames := chunk
		if t0+nFrames > frames {
			nFrames = frames - t0
		}
		for i := range sums[:nFFT20*nFrames] {
			sums[i] = 0
		}
		for n := 0; n < nFFT20; n++ {
			row := sums[n*nFrames : (n+1)*nFrames]
			for k := 0; k < bins; k++ {
				cos := tables.cosInv[k*nFFT20+n]
				sin := tables.sinInv[k*nFFT20+n]
				reRow := reFull[k*frames+t0 : k*frames+t0+nFrames]
				imRow := imFull[k*frames+t0 : k*frames+t0+nFrames]
				idftAccum(row, reRow, imRow, cos, sin, k != 0 && k != bins-1)
			}
		}
		for t := 0; t < nFrames; t++ {
			for n := 0; n < nFFT20; n++ {
				frame[n] = float32(sums[n*nFrames+t] / float64(nFFT20))
			}
			start := (t0 + t) * hop
			for i := 0; i < nFFT20; i++ {
				w := win[i]
				out[start+i] += frame[i] * w
				den[start+i] += w * w
			}
		}
	}
	return true
}
