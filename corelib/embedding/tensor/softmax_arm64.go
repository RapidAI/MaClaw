//go:build arm64

package tensor

// softmaxInplaceInvASM: NEON exp pass (softmaxExp4NEON is bit-identical per
// element to fastExp) plus a scalar sum pass in the original grouping order,
// so both the exponent values and 1/sum match softmaxInplaceInvScalar bit for bit.
func softmaxInplaceInvASM(scores []float32) float32 {
	n := len(scores)
	if n < 4 {
		return softmaxInplaceInvScalar(scores)
	}
	max := scores[0]
	i := 1
	for ; i+3 < n; i += 4 {
		v0, v1, v2, v3 := scores[i], scores[i+1], scores[i+2], scores[i+3]
		if v0 > max {
			max = v0
		}
		if v1 > max {
			max = v1
		}
		if v2 > max {
			max = v2
		}
		if v3 > max {
			max = v3
		}
	}
	for ; i < n; i++ {
		if scores[i] > max {
			max = scores[i]
		}
	}
	const (
		a     = float32(12102203.0)
		b     = float32(1065353216.0 - 60801.0)
		neg88 = float32(-88.0)
	)
	n4 := n &^ 3
	softmaxExp4NEON(&scores[0], n4, max, a, b, neg88)
	for i := n4; i < n; i++ {
		scores[i] = fastExp(scores[i] - max)
	}
	var sum float32
	i = 0
	for ; i+3 < n; i += 4 {
		sum += scores[i] + scores[i+1] + scores[i+2] + scores[i+3]
	}
	for ; i < n; i++ {
		sum += scores[i]
	}
	if sum == 0 {
		return 0
	}
	return 1.0 / sum
}

func softmaxInplaceInvDualASM(sc0, sc1 []float32) (float32, float32) {
	return softmaxInplaceInvASM(sc0), softmaxInplaceInvASM(sc1)
}
