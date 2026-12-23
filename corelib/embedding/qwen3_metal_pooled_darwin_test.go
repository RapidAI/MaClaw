//go:build darwin

package embedding

import "testing"

func newMetalTestEmbedder(t *testing.T) *Qwen3Embedder {
	t.Helper()
	t.Setenv("MACLAW_QWEN3_METAL", "")
	t.Setenv("MACLAW_QWEN3_METAL_POOLED", "")
	prevPref, prevPrefSet := hwAccelPref.Load(), hwAccelPrefSet.Load()
	SetHWAccelPreferred(true)
	t.Cleanup(func() { hwAccelPref.Store(prevPref); hwAccelPrefSet.Store(prevPrefSet) })

	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil {
		t.Fatalf("NewQwen3Embedder: %v", err)
	}
	t.Cleanup(func() { q.Close() })
	if q.gpu.Load() == nil {
		t.Skipf("Metal backend not active on this Mac: %s", q.GPUReason())
	}
	return q
}

func TestMetalForwardPooledAndSelfCheckOnMac(t *testing.T) {
	q := newMetalTestEmbedder(t)
	g := q.gpu.Load()
	if !g.pooledOK {
		t.Fatalf("Metal active but pooled self-check failed on Mac (GPUReason=%s); pooled must pass self-check here", q.GPUReason())
	}
	for _, text := range []string{"hello world", "帮我打开计算器并核对今天的天气情况"} {
		ids := q.Tokenize(text)
		dim := q.hp.Dim
		hidL, hidM := make([]float32, dim), make([]float32, dim)
		if err := g.forwardPooled(q, ids, hidL, hidM); err != nil {
			t.Fatalf("forwardPooled: %v", err)
		}
		rl, rm := cpuPooledReference(t, q, ids)
		gl, gm := q.finishVector(hidL), q.finishVector(hidM)
		cl, cm := qwen3MetalCos(gl, rl), qwen3MetalCos(gm, rm)
		t.Logf("%q pooled cos(last)=%.7f cos(mean)=%.7f cos(mean,last)=%.4f", text, cl, cm, qwen3MetalCos(gm, gl))
		if cl < qwen3MetalPooledSelfCheckMinCos || cm < qwen3MetalPooledSelfCheckMinCos {
			t.Fatalf("pooled cos below %.4f: last=%.6f mean=%.6f", qwen3MetalPooledSelfCheckMinCos, cl, cm)
		}
	}
}

// cpuPooledReference runs the exact CPU pooled math on ids via forwardPool
// (forwardPool is pure CPU and never touches q.gpu).
func cpuPooledReference(t *testing.T, q *Qwen3Embedder, ids []int) (last, mean []float32) {
	t.Helper()
	s := q.getScratch(len(ids) + 8)
	defer q.putScratch(s)
	sum := make([]float32, q.hp.Dim)
	h, err := q.forwardPool(ids, nil, nil, s, EmbedThreads(), sum, nil)
	if err != nil {
		t.Fatalf("cpu pooled reference: %v", err)
	}
	inv := 1 / float32(len(ids))
	for i := range sum {
		sum[i] *= inv
	}
	return q.finishVector(h), q.finishVector(sum)
}

func TestMetalEmbedPooledWithRoleUsesMetalGPUOnMac(t *testing.T) {
	q := newMetalTestEmbedder(t)
	if !q.gpu.Load().pooledOK {
		t.Fatal("expected Metal pooledOK on capable Mac")
	}
	const text = "帮我打开计算器"
	ids := q.Tokenize(ApplyQwen3Prompt(text, RoleClassification))
	rl, rm := cpuPooledReference(t, q, ids)

	st := q.embedLog.Load()
	if st == nil {
		t.Fatal("embed accel log state nil after initBackends")
	}
	cpu0, gpu0 := st.cpuSeqs.Load(), st.gpuSeqs.Load()
	last, mean, err := q.EmbedPooledWithRole(text, RoleClassification)
	if err != nil {
		t.Fatalf("EmbedPooledWithRole: %v", err)
	}
	if d := st.cpuSeqs.Load() - cpu0; d != 0 {
		t.Fatalf("GPU pooled call ran %d CPU forwards, want 0 (CPU fallback taken)", d)
	}
	if d := st.gpuSeqs.Load() - gpu0; d != 1 {
		t.Fatalf("GPU pooled call incremented gpuSeqs by %d, want 1 (did not run on Metal)", d)
	}
	if c := qwen3MetalCos(last, rl); c < qwen3MetalPooledSelfCheckMinCos {
		t.Fatalf("last cos vs CPU pooled = %.7f < %.4f", c, qwen3MetalPooledSelfCheckMinCos)
	}
	if c := qwen3MetalCos(mean, rm); c < qwen3MetalPooledSelfCheckMinCos {
		t.Fatalf("mean cos vs CPU pooled = %.7f < %.4f", c, qwen3MetalPooledSelfCheckMinCos)
	}
	// last view from pooled forward must also match EmbedWithRole on Metal.
	l2, err := q.EmbedWithRole(text, RoleClassification)
	if err != nil {
		t.Fatalf("EmbedWithRole: %v", err)
	}
	if c := qwen3MetalCos(last, l2); c < 0.9999 {
		t.Fatalf("pooled last vs EmbedWithRole cos = %.7f < 0.9999", c)
	}
}
