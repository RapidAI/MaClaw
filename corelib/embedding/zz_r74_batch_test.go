package embedding

// TEMPORARY PROBE (round 74): batch efficiency vs serial embeds.

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestZZR74BatchEfficiency(t *testing.T) {
	model := os.Getenv("ZZ_BENCH_MODEL")
	if model == "" {
		t.Skip("ZZ_BENCH_MODEL not set")
	}
	emb, err := NewEmbedderFromFile(model, DefaultEmbeddingDim)
	if err != nil {
		t.Fatal(err)
	}
	defer emb.Close()

	short := ApplyQwen3Prompt("帮我把这个文件发给张三", RoleClassification)
	if os.Getenv("ZZ_SHORT_BATCH") == "1" {
		// All 24 texts identical and short: pure weight-streaming regime.
		texts := make([]string, 24)
		for i := range texts {
			texts[i] = short
		}
		_ = texts
	}
	texts := make([]string, 24)
	for i := range texts {
		texts[i] = short + " " + strings.Repeat("补充说明 ", i+1)
	}
	for i := 0; i < 2; i++ {
		_, _ = emb.EmbedBatch(texts)
	}
	var db []time.Duration
	for i := 0; i < 12; i++ {
		t0 := time.Now()
		_, _ = emb.EmbedBatch(texts)
		db = append(db, time.Since(t0))
	}
	var ds []time.Duration
	for i := 0; i < 4; i++ {
		t0 := time.Now()
		for _, txt := range texts {
			_, _ = emb.Embed(txt)
		}
		ds = append(ds, time.Since(t0))
	}
	bm, sm := zzR74Med(db), zzR74Med(ds)
	t.Logf("R74 batch24 median=%.1f ms  serial24 median=%.1f ms  batch=%.2fx faster", float64(bm.Microseconds())/1000, float64(sm.Microseconds())/1000, float64(sm)/float64(bm))
	t.Logf("R74 batch per-text=%.1f ms  serial per-text=%.1f ms", float64(bm.Microseconds())/1000/24, float64(sm.Microseconds())/1000/24)
}
