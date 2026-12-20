package embedding

// TEMPORARY PROBE (round 74): how much int8 work does one embed actually
// do, and how fast is it? The kernel microbenchmark says 208-231
// Gint8MAC/s per core; this measures the forward's effective rate.

import (
	"os"
	"runtime/pprof"
	"sort"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

func TestZZR74EffectiveRate(t *testing.T) {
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

	short := ApplyQwen3Prompt("帮我把这个文件发给张三", RoleClassification)
	ids := q.Tokenize(short)
	t.Logf("R74 tokens=%d dim=%d layers=%d qDim=%d kvDim=%d ffDim=%d isa=%s twoPass=%v/%v/%v/%v",
		len(ids), q.hp.Dim, q.hp.NLayers, q.hp.QDim, q.hp.KVDim, q.hp.FFDim, tensor.Q8PISAName(),
		qwen3Q8PTwoPass.qkv, qwen3Q8PTwoPass.o, qwen3Q8PTwoPass.gu, qwen3Q8PTwoPass.down)

	// Analytic MAC count for one row through the whole model.
	hp := q.hp
	perLayer := int64(hp.QDim+2*hp.KVDim)*int64(hp.Dim) + // qkv
		int64(hp.Dim)*int64(hp.QDim) + // o
		2*int64(hp.FFDim)*int64(hp.Dim) + // gate + up
		int64(hp.Dim)*int64(hp.FFDim) // down
	macs := perLayer * int64(hp.NLayers)
	attnMacs := int64(hp.NHeads) * int64(len(ids)) * int64(len(ids)) * int64(hp.HeadDim)
	t.Logf("R74 one-pass GEMM macs/embed=%d attention macs=%d two-pass GEMM=%d", macs, attnMacs, 2*macs)

	for i := 0; i < 3; i++ {
		_, _ = emb.Embed(short)
	}
	var ds []time.Duration
	for i := 0; i < 40; i++ {
		t0 := time.Now()
		_, _ = emb.Embed(short)
		ds = append(ds, time.Since(t0))
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	med := ds[len(ds)/2]
	t.Logf("R74 embed median=%.2f ms  => effective %.2f Gint8MAC/s (two-pass) on %d workers",
		float64(med.Microseconds())/1000,
		float64(2*macs)/float64(med.Nanoseconds()), tensor.PoolWorkers())

	if p := os.Getenv("ZZ_PROF_OUT"); p != "" {
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		pprof.StartCPUProfile(f)
		for i := 0; i < 40; i++ {
			_, _ = emb.Embed(short)
		}
		pprof.StopCPUProfile()
		f.Close()
		t.Logf("R74 profile written to %s", p)
	}
}
