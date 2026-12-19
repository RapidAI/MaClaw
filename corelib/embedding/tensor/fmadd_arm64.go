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

// Elementwise NEON kernels (rounding contract in fmadd_arm64.s).
//
//go:noescape
func fmaddNEON(out, a, b *float32, iters int)

//go:noescape
func fmaddPlusOneNEON(out, a, b *float32, iters int)

//go:noescape
func mul2NEON(o0, o1, a0, a1, b *float32, iters int)

//go:noescape
func fmadd2NEON(o0, o1, a0, a1, b *float32, iters int)

//go:noescape
func fmaddPlusOne2NEON(o0, o1, a0, a1, b *float32, iters int)

//go:noescape
func mul4NEON(o0, o1, o2, o3, a0, a1, a2, a3, b *float32, iters int)

//go:noescape
func fmadd4NEON(o0, o1, o2, o3, a0, a1, a2, a3, b *float32, iters int)

//go:noescape
func fmaddPlusOne4NEON(o0, o1, o2, o3, a0, a1, a2, a3, b *float32, iters int)

//go:noescape
func addNEON(out, a *float32, iters int)

//go:noescape
func add2NEON(out, a, b *float32, iters int)

func fmaddIntoAsm(out, a, b []float32) bool {
	n := len(out)
	if n < 4 || len(a) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	fmaddNEON(&out[0], &a[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		out[i] += a[i] * b[i]
	}
	return true
}

func fmaddPlusOneIntoAsm(out, a, b []float32) bool {
	n := len(out)
	if n < 4 || len(a) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	fmaddPlusOneNEON(&out[0], &a[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		out[i] += a[i]*b[i] + a[i]
	}
	return true
}

func mul2IntoAsm(o0, o1, a0, a1, b []float32) bool {
	n := len(o0)
	if n < 4 || len(o1) < n || len(a0) < n || len(a1) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	mul2NEON(&o0[0], &o1[0], &a0[0], &a1[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		bi := b[i]
		o0[i] = a0[i] * bi
		o1[i] = a1[i] * bi
	}
	return true
}

func fmadd2IntoAsm(o0, o1, a0, a1, b []float32) bool {
	n := len(o0)
	if n < 4 || len(o1) < n || len(a0) < n || len(a1) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	fmadd2NEON(&o0[0], &o1[0], &a0[0], &a1[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		bi := b[i]
		o0[i] += a0[i] * bi
		o1[i] += a1[i] * bi
	}
	return true
}

func fmaddPlusOne2IntoAsm(o0, o1, a0, a1, b []float32) bool {
	n := len(o0)
	if n < 4 || len(o1) < n || len(a0) < n || len(a1) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	fmaddPlusOne2NEON(&o0[0], &o1[0], &a0[0], &a1[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		bp1 := b[i] + 1
		o0[i] += a0[i] * bp1
		o1[i] += a1[i] * bp1
	}
	return true
}

func mul4IntoAsm(o0, o1, o2, o3, a0, a1, a2, a3, b []float32) bool {
	n := len(o0)
	if n < 4 || len(o1) < n || len(o2) < n || len(o3) < n ||
		len(a0) < n || len(a1) < n || len(a2) < n || len(a3) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	mul4NEON(&o0[0], &o1[0], &o2[0], &o3[0], &a0[0], &a1[0], &a2[0], &a3[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		bi := b[i]
		o0[i] = a0[i] * bi
		o1[i] = a1[i] * bi
		o2[i] = a2[i] * bi
		o3[i] = a3[i] * bi
	}
	return true
}

func fmadd4IntoAsm(o0, o1, o2, o3, a0, a1, a2, a3, b []float32) bool {
	n := len(o0)
	if n < 4 || len(o1) < n || len(o2) < n || len(o3) < n ||
		len(a0) < n || len(a1) < n || len(a2) < n || len(a3) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	fmadd4NEON(&o0[0], &o1[0], &o2[0], &o3[0], &a0[0], &a1[0], &a2[0], &a3[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		bi := b[i]
		o0[i] += a0[i] * bi
		o1[i] += a1[i] * bi
		o2[i] += a2[i] * bi
		o3[i] += a3[i] * bi
	}
	return true
}

func fmaddPlusOne4IntoAsm(o0, o1, o2, o3, a0, a1, a2, a3, b []float32) bool {
	n := len(o0)
	if n < 4 || len(o1) < n || len(o2) < n || len(o3) < n ||
		len(a0) < n || len(a1) < n || len(a2) < n || len(a3) < n || len(b) < n {
		return false
	}
	n4 := n &^ 3
	fmaddPlusOne4NEON(&o0[0], &o1[0], &o2[0], &o3[0], &a0[0], &a1[0], &a2[0], &a3[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		bp1 := b[i] + 1
		o0[i] += a0[i] * bp1
		o1[i] += a1[i] * bp1
		o2[i] += a2[i] * bp1
		o3[i] += a3[i] * bp1
	}
	return true
}

func addIntoAsm(out, a []float32) bool {
	n := len(out)
	if len(a) < n {
		n = len(a)
	}
	if n < 4 || len(out) < n {
		return false
	}
	n4 := n &^ 3
	addNEON(&out[0], &a[0], n4>>2)
	for i := n4; i < n; i++ {
		out[i] += a[i]
	}
	return true
}

func add2IntoAsm(out, a, b []float32) bool {
	n := len(out)
	if len(a) < n {
		n = len(a)
	}
	if len(b) < n {
		n = len(b)
	}
	if n < 4 {
		return false
	}
	n4 := n &^ 3
	add2NEON(&out[0], &a[0], &b[0], n4>>2)
	for i := n4; i < n; i++ {
		out[i] += a[i] + b[i]
	}
	return true
}
