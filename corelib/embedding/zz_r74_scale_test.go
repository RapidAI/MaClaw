package embedding

// TEMPORARY PROBE (round 74): single-matmul worker scaling on the real
// packed weights, plus the full forward at maxWorkers 1 vs 12.

import (
	"os"
	"sort"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

func zzR74Med(ds []time.Duration) time.Duration {
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[len(ds)/2]
}

func TestZZR74MatMulScaling(t *testing.T) {
	model := os.Getenv("ZZ_BENCH_MODEL")
	if model == "" {
		t.Skip("ZZ_BENCH_MODEL not set")
	}
	emb, err := NewEmbedderFromFile(model, DefaultEmbeddingDim)
	if err != nil {
		t.Fatal(err)
	}
	defer emb.Close()
	q := emb.(*Qwen3Embedder)
	l := &q.layers[0]

	const rows = 26
	a := make([]float32, rows*q.hp.Dim)
	for i := range a {
		a[i] = float32((i*2654435761%1000)-500) / 500
	}
	act := tensor.QuantizeQ8Act(nil, a, rows, q.hp.Dim)
	out := make([]float32, rows*l.pq.N)

	// The weight traffic for this matmul: int8 payload + scales.
	bytes := int64(len(l.pq.QB) + 4*len(l.pq.SB))
	t.Logf("R74 pq N=%d K=%d bytes=%d MB", l.pq.N, l.pq.K, bytes>>20)

	for _, nw := range []int{1, 2, 4, 6, 8, 12, 16} {
		for i := 0; i < 3; i++ {
			tensor.MatMulQ8P(out, act, l.pq, false, nw)
		}
		var ds []time.Duration
		for i := 0; i < 30; i++ {
			t0 := time.Now()
			tensor.MatMulQ8P(out, act, l.pq, false, nw)
			ds = append(ds, time.Since(t0))
		}
		med := zzR74Med(ds)
		t.Logf("R74 pq nw=%2d median=%6.2f ms  effective %.1f GB/s", nw, float64(med.Microseconds())/1000, float64(bytes)/float64(med.Nanoseconds())*1e9)
	}

	// The FFN down projection: the largest single GEMM (3072 -> 1024).
	act2 := tensor.QuantizeQ8Act(nil, make([]float32, rows*q.hp.FFDim), rows, q.hp.FFDim)
	for i := range act2.Q {
		act2.Q[i] = 1
	}
	out2 := make([]float32, rows*l.pd.N)
	bytes2 := int64(len(l.pd.QB) + 4*len(l.pd.SB))
	t.Logf("R74 pd N=%d K=%d bytes=%d MB", l.pd.N, l.pd.K, bytes2>>20)
	for _, nw := range []int{1, 2, 4, 8, 12} {
		for i := 0; i < 2; i++ {
			tensor.MatMulQ8P(out2, act2, l.pd, false, nw)
		}
		var ds []time.Duration
		for i := 0; i < 30; i++ {
			t0 := time.Now()
			tensor.MatMulQ8P(out2, act2, l.pd, false, nw)
			ds = append(ds, time.Since(t0))
		}
		med := zzR74Med(ds)
		t.Logf("R74 pd nw=%2d median=%6.2f ms  effective %.1f GB/s", nw, float64(med.Microseconds())/1000, float64(bytes2)/float64(med.Nanoseconds())*1e9)
	}
}

func TestZZR74ForwardScaling(t *testing.T) {
	model := os.Getenv("ZZ_BENCH_MODEL")
	if model == "" {
		t.Skip("ZZ_BENCH_MODEL not set")
	}
	emb, err := NewEmbedderFromFile(model, DefaultEmbeddingDim)
	if err != nil {
		t.Fatal(err)
	}
	defer emb.Close()
	q := emb.(*Qwen3Embedder)
	ids := q.Tokenize(ApplyQwen3Prompt("帮我把这个文件发给张三", RoleClassification))
	for _, nw := range []int{1, 4, 12} {
		s := q.getScratch(len(ids) + 8)
		_, _ = q.forward(ids, s, nw)
		var ds []time.Duration
		for i := 0; i < 20; i++ {
			t0 := time.Now()
			_, _ = q.forward(ids, s, nw)
			ds = append(ds, time.Since(t0))
		}
		q.putScratch(s)
		t.Logf("R74 forward nw=%2d median=%.2f ms", nw, float64(zzR74Med(ds).Microseconds())/1000)
	}
}
