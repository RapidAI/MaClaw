//go:build !amd64 && !arm64

package tensor

func wsumBatched8Add128DualAsm(o0, o1, o2, o3, o4, o5, o6, o7, va, vb []float32, wa, wb *[8]float32) bool {
	return false
}

func fmaddIntoAsm(out, a, b []float32) bool { return false }

func fmaddPlusOneIntoAsm(out, a, b []float32) bool { return false }

func mul2IntoAsm(o0, o1, a0, a1, b []float32) bool { return false }

func fmadd2IntoAsm(o0, o1, a0, a1, b []float32) bool { return false }

func fmaddPlusOne2IntoAsm(o0, o1, a0, a1, b []float32) bool { return false }

func mul4IntoAsm(o0, o1, o2, o3, a0, a1, a2, a3, b []float32) bool { return false }

func fmadd4IntoAsm(o0, o1, o2, o3, a0, a1, a2, a3, b []float32) bool { return false }

func fmaddPlusOne4IntoAsm(o0, o1, o2, o3, a0, a1, a2, a3, b []float32) bool { return false }

func addIntoAsm(out, a []float32) bool { return false }

func add2IntoAsm(out, a, b []float32) bool { return false }
