//go:build arm64

package tensor

// wsumBatched8Add128DualNEON: out_t[i] += wa[t]*va[i] + wb[t]*vb[i], i < 128.
//
//go:noescape
func wsumBatched8Add128DualNEON(o0, o1, o2, o3, o4, o5, o6, o7, va, vb, wa, wb *float32)

func wsumBatched8Add128DualAsm(o0, o1, o2, o3, o4, o5, o6, o7, va, vb []float32, wa, wb *[8]float32) bool {
	if len(va) < 128 || len(vb) < 128 ||
		len(o0) < 128 || len(o1) < 128 || len(o2) < 128 || len(o3) < 128 ||
		len(o4) < 128 || len(o5) < 128 || len(o6) < 128 || len(o7) < 128 {
		return false
	}
	wsumBatched8Add128DualNEON(&o0[0], &o1[0], &o2[0], &o3[0], &o4[0], &o5[0], &o6[0], &o7[0],
		&va[0], &vb[0], &wa[0], &wb[0])
	return true
}
