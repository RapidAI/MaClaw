//go:build !amd64

package tensor

func q8pFuseAvailable() bool { return false }

func quantTwoPassRowAsm(q1 []int8, s1 []float32, c1 []int32,
	q2 []int8, s2 []float32, c2 []int32, a []float32, nb int) {
}

func rmsNormQuantRowCall(q1 []int8, s1 []float32, c1 []int32,
	q2 []int8, s2 []float32, c2 []int32, xRow, weight []float32, nb int, eps float32) {
}
