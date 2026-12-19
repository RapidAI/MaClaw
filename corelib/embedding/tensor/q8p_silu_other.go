//go:build !amd64

package tensor

func siluQuantAsmAvailable() bool { return false }

func siluQuantRowAsm(buf, gate, up []float32, nb int,
	q []int8, s []float32, c []int32,
	q2 []int8, s2 []float32, c2 []int32, two bool) {
}
