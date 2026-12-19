//go:build amd64

package tensor

//go:noescape
func siluMulToAVX512(dst, gate, up *float32, n int)

func siluQuantAsmAvailable() bool {
	return hasAVX512 && enableQ8P && q8pISA == q8pISAAVX512
}

// siluQuantRowAsm computes y = silu(gate)*up into buf and quantizes y (and,
// when two, the residual y - dequant(q1)) straight into the row's Q8Act lanes.
func siluQuantRowAsm(buf, gate, up []float32, nb int,
	q []int8, s []float32, c []int32,
	q2 []int8, s2 []float32, c2 []int32, two bool) {
	siluMulToAVX512(&buf[0], &gate[0], &up[0], nb*32)
	if two {
		q8pQuantizeTwoPassAVX512(&q[0], &s[0], &c[0], &q2[0], &s2[0], &c2[0], &buf[0], nb)
		return
	}
	q8pQuantizeAVX512(&q[0], &s[0], &c[0], &buf[0], nb)
}
