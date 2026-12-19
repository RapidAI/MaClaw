//go:build !amd64 && !arm64

package tensor

func wsumBatched8Add128DualAsm(o0, o1, o2, o3, o4, o5, o6, o7, va, vb []float32, wa, wb *[8]float32) bool {
	return false
}
