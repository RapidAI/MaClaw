package embedding

import (
	"math"
	"testing"
)

func cosF32(a, b []float32) float64 {
	var d, na, nb float64
	for i := range a {
		d += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return d / math.Sqrt(na*nb)
}

// Pooled last-token == EmbedWithRole (up to unpruned-row float noise); mean
// with the prefix cache == mean without it; mean is not the last token.
func TestQwen3PooledEmbed(t *testing.T) {
	e := loadQwen3(t)
	// Pins the CPU pooled path (prefix-sum split) against the last-token path;
	// see disableGPU.
	disableGPU(t, e)
	for _, txt := range qwen3GoldenTexts {
		ref, err := e.EmbedWithRole(txt, RoleClassification)
		if err != nil {
			t.Fatal(err)
		}
		last, mean, err := e.EmbedPooledWithRole(txt, RoleClassification)
		if err != nil {
			t.Fatal(err)
		}
		if c := cosF32(ref, last); c < 0.9999 {
			t.Fatalf("%q pooled last vs EmbedWithRole cos %.6f", txt, c)
		}
		qwen3PrefixKVEnabled = false
		_, mean2, err := e.EmbedPooledWithRole(txt, RoleClassification)
		qwen3PrefixKVEnabled = true
		if err != nil {
			t.Fatal(err)
		}
		if c := cosF32(mean, mean2); c < 0.9999 {
			t.Fatalf("%q mean cached-prefix vs full cos %.6f", txt, c)
		}
		if c := cosF32(mean, last); c > 0.99 {
			t.Fatalf("%q mean ~ last (cos %.4f): pooling not applied", txt, c)
		}
		t.Logf("%q last~ref %.6f mean cache~full %.6f mean~last %.3f", txt, cosF32(ref, last), cosF32(mean, mean2), cosF32(mean, last))
	}
}

// disableGPU reserves the GPU backends for the duration of a test. Tests that
// pin CPU-specific machinery (the prefix KV cache, the pooled mean split) must
// use it: with a GPU backend active those paths are bypassed, so the test would
// compare the GPU against itself and pass without exercising anything.
func disableGPU(t *testing.T, e *Qwen3Embedder) {
	t.Helper()
	if saved := e.vkGPU.Swap(nil); saved != nil {
		t.Cleanup(func() { e.vkGPU.Store(saved) })
	}
	if saved := e.gpu.Swap(nil); saved != nil {
		t.Cleanup(func() { e.gpu.Store(saved) })
	}
}

func TestMakeHiddenRowsDisjointSlices(t *testing.T) {
	hid := makeHiddenRows(4, 16)
	if len(hid) != 4 {
		t.Fatalf("len = %d", len(hid))
	}
	for i := range hid {
		for j := range hid[i] {
			hid[i][j] = float32(i*100 + j)
		}
	}
	for i := range hid {
		for j := range hid[i] {
			if want := float32(i*100 + j); hid[i][j] != want {
				t.Fatalf("rows alias: hid[%d][%d] = %v, want %v", i, j, hid[i][j], want)
			}
		}
	}
	hid[0] = append(hid[0], 999) // exceeding len must not write into hid[1]
	if hid[1][0] != 100 {
		t.Fatalf("row capacity not capped: append to row 0 overwrote row 1 (%v)", hid[1][0])
	}
}

func TestPoolVectorsReusesScratchAndKeepsVectorsIndependent(t *testing.T) {
	const dim, hidDim = 64, 128
	q := &Qwen3Embedder{dim: dim, hp: Qwen3HParams{Dim: hidDim, RMSNormEps: 1e-5}, outputNorm: make([]float32, hidDim)}
	for i := range q.outputNorm {
		q.outputNorm[i] = 1
	}
	hid := makeHiddenRows(8, hidDim)
	for i := range hid {
		for j := range hid[i] {
			hid[i][j] = float32(j%7+1) * 0.25
		}
	}
	out := q.poolVectors(hid)
	for i := range out {
		for j := range out[i] {
			if out[i][j] != out[0][j] {
				t.Fatalf("rows %d and 0 should produce identical vectors (all rows have identical input)", i)
			}
		}
	}
	out[0][0] = 12345
	if out[1][0] == 12345 {
		t.Fatal("returned vectors share backing storage")
	}
	// 1 vecs slice + 1 shared scratch + 8 per-vector outputs = 10 allocs
	// (old code allocated a separate scratch per row -> 17 allocs).
	if allocs := testing.AllocsPerRun(100, func() { _ = q.poolVectors(hid) }); allocs > 11 {
		t.Fatalf("poolVectors allocated %.2f objects per 8-row call, want <= 11 (1 vecs + 1 scratch + 8 outputs)", allocs)
	}
}

func TestPrefixCacheEnabledForBackendSkipsGPUBypass(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "")
	q := &Qwen3Embedder{}
	if !q.prefixCacheEnabledForBackend() {
		t.Fatal("CPU-only embedder should build CPU prefix cache")
	}
	q.vkGPU.Store(&qwen3VKGPU{})
	if q.prefixCacheEnabledForBackend() {
		t.Fatal("Vulkan-active embedder must skip CPU prefix build when CPU route is off")
	}
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "1")
	q.q8p = true
	q.setGPUGate(GPUGate{Backend: BackendVulkan, Accepted: true, Ratio: 1.0})
	if !q.prefixCacheEnabledForBackend() {
		t.Fatal("opt-in prefix CPU route on Vulkan must still build CPU prefix cache")
	}
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "")
	q2 := &Qwen3Embedder{}
	q2.gpu.Store(&qwen3GPU{})
	if q2.prefixCacheEnabledForBackend() {
		t.Fatal("Metal-active embedder must also skip CPU prefix build by default")
	}
}

func TestQwen3MetalPoolRowsMathMatchesReference(t *testing.T) {
	const rows, dim = 5, 16
	x := make([]float32, rows*dim)
	outputNorm := make([]float32, dim)
	for i := range outputNorm {
		outputNorm[i] = 0.5 + float32(i%5)*0.25
	}
	for r := 0; r < rows; r++ {
		for i := 0; i < dim; i++ {
			x[r*dim+i] = float32((r+1)*(i+3)%11) + 0.3
		}
	}
	last := make([]float32, dim)
	mean := make([]float32, dim)
	qwen3MetalPoolRows(x, rows, dim, outputNorm, 1e-5, last, mean)

	// Reference computed independently from RMSNorm definition.
	refLast := make([]float32, dim)
	refMean := make([]float32, dim)
	rn := make([]float32, dim)
	for r := 0; r < rows; r++ {
		var ss float32
		for i := 0; i < dim; i++ {
			v := x[r*dim+i]
			ss += v * v
		}
		scale := 1.0 / float32(math.Sqrt(float64(ss/dim)+1e-5))
		for i := 0; i < dim; i++ {
			rn[i] = x[r*dim+i] * scale * outputNorm[i]
			refMean[i] += rn[i]
		}
	}
	_ = refLast
	for i := 0; i < dim; i++ {
		refMean[i] /= rows
	}
	// Check last row explicitly via a fresh single-row call.
	l1, m1 := make([]float32, dim), make([]float32, dim)
	qwen3MetalPoolRows(x[(rows-1)*dim:], 1, dim, outputNorm, 1e-5, l1, m1)
	for i := 0; i < dim; i++ {
		if math.Abs(float64(last[i]-l1[i])) > 1e-6 || math.Abs(float64(mean[i]-refMean[i])) > 1e-5 {
			t.Fatalf("component %d: last=%v mean=%v refMean=%v", i, last[i], mean[i], refMean[i])
		}
	}
	// Second call with different values must not bleed state from first call.
	last[0] = 999 // caller mutation must not affect subsequent calls
	qwen3MetalPoolRows(x[:dim], 1, dim, outputNorm, 1e-5, l1, m1)
	for i := 0; i < dim; i++ {
		if l1[i] != m1[i] {
			t.Fatalf("single-row last and mean must be identical (component %d: %v vs %v)", i, l1[i], m1[i])
		}
	}
}

func TestPooledMetalGPURespectsPooledOKAndRetiresOnError(t *testing.T) {
	q := &Qwen3Embedder{}
	q.dim = 8
	q.hp.Dim = 8

	// pooledOK=false: disabled without touching q.gpu or calling forward.
	gOff := &qwen3GPU{pooledOK: false}
	q.gpu.Store(gOff)
	if _, _, ok := q.pooledMetalGPU(gOff, []int{1, 2}); ok {
		t.Fatal("pooledOK=false must not run Metal pooled")
	}
	if q.gpu.Load() != gOff {
		t.Fatal("disabled Metal pooled must NOT retire plain Metal forward")
	}

	// pooledOK=true but forward errors (non-darwin stub returns error): falls back
	// to CPU and retires only on real forward failure.
	gOn := &qwen3GPU{pooledOK: true}
	q.gpu.Store(gOn)
	q.embedLog.Store(newEmbedAccelLogState())
	if _, _, ok := q.pooledMetalGPU(gOn, []int{1, 2, 3}); ok {
		t.Fatal("stub failing forwardPooled must report ok=false")
	}
	if q.gpu.Load() != nil {
		t.Fatal("real pooled forward failure must retire Metal backend (q.gpu)")
	}
	if q.embedLog.Load().gpuSeqs.Load() != 0 {
		t.Fatal("failed Metal pooled must not increment GPU seqs counter")
	}
}
