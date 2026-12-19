package embedding

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

func zzMedW(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[len(s)/2]
}

func zzWTexts(words []int) []string {
	ws := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta", "iota", "kappa"}
	out := make([]string, len(words))
	for i, cnt := range words {
		var b strings.Builder
		for j := 0; j < cnt; j++ {
			b.WriteString(ws[(i+j)%len(ws)])
			b.WriteByte(' ')
		}
		out[i] = b.String()
	}
	return out
}

func zzWeightedWorkers(texts []string, equalPerText int) []int {
	n := len(texts)
	total := n * equalPerText
	sum := 0
	for _, t := range texts {
		sum += len(t)
	}
	ps := make([]int, n)
	for i, t := range texts {
		p := total * len(t) / sum
		if p < 1 {
			p = 1
		}
		ps[i] = p
	}
	return ps
}

func zzRunWeighted(q *Qwen3Embedder, texts []string, ps []int) ([][]float32, error) {
	res := make([][]float32, len(texts))
	errs := make([]error, len(texts))
	done := make(chan struct{}, len(texts))
	for i := range texts {
		go func(i int) {
			res[i], errs[i] = q.embed(context.Background(), texts[i], ps[i])
			done <- struct{}{}
		}(i)
	}
	for range texts {
		<-done
	}
	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}
	return res, nil
}

func TestZZWeightedSmallBatch(t *testing.T) {
	model := os.Getenv("ZZ_BENCH_MODEL")
	if model == "" {
		t.Skip("no model")
	}
	emb, err := NewEmbedderFromFile(model, DefaultEmbeddingDim)
	if err != nil {
		t.Fatal(err)
	}
	defer emb.Close()
	q := emb.(*Qwen3Embedder)
	budget := qwen3BatchWorkers()
	cases := []struct {
		name  string
		words []int
	}{
		{"n2 skew 15/180", []int{15, 180}},
		{"n4 skew 15/180/15/15", []int{15, 180, 15, 15}},
		{"n8 mixed", []int{15, 120, 20, 180, 30, 15, 90, 40}},
		{"n4 equal 60", []int{60, 60, 60, 60}},
		{"n8 equal 60", []int{60, 60, 60, 60, 60, 60, 60, 60}},
	}
	blocks := 3
	for _, c := range cases {
		texts := zzWTexts(c.words)
		_, equalPerText := qwen3BatchPlan(len(texts), budget)
		ps := zzWeightedWorkers(texts, equalPerText)
		ref, err := q.EmbedBatch(texts)
		if err != nil {
			t.Fatal(err)
		}
		got, err := zzRunWeighted(q, texts, ps)
		if err != nil {
			t.Fatal(err)
		}
		for i := range ref {
			for j := range ref[i] {
				if ref[i][j] != got[i][j] {
					t.Fatalf("%s mismatch at [%d][%d]", c.name, i, j)
				}
			}
		}
		base := func() float64 {
			st := time.Now()
			if _, err := q.EmbedBatch(texts); err != nil {
				t.Fatal(err)
			}
			return float64(time.Since(st).Nanoseconds())
		}
		cand := func() float64 {
			st := time.Now()
			if _, err := zzRunWeighted(q, texts, ps); err != nil {
				t.Fatal(err)
			}
			return float64(time.Since(st).Nanoseconds())
		}
		as := make([]float64, 0, 2*blocks)
		bs := make([]float64, 0, 2*blocks)
		diff := make([]float64, 0, blocks)
		for blk := 0; blk < blocks; blk++ {
			var a1, a2, b1, b2 float64
			if blk%2 == 0 {
				a1 = base()
				b1 = cand()
				b2 = cand()
				a2 = base()
			} else {
				b1 = cand()
				a1 = base()
				a2 = base()
				b2 = cand()
			}
			as = append(as, a1, a2)
			bs = append(bs, b1, b2)
			diff = append(diff, (b1+b2)/2-(a1+a2)/2)
		}
		am, bm := zzMedW(as), zzMedW(bs)
		neg := 0
		for _, d := range diff {
			if d < 0 {
				neg++
			}
		}
		fmt.Printf("%s equalP=%d weighted=%v: equal=%.1fms weighted=%.1fms %+.2f%% pairdiff=%+.1fms (faster %d/%d)\n",
			c.name, equalPerText, ps, am/1e6, bm/1e6, (bm-am)/am*100, zzMedW(diff)/1e6, neg, blocks)
	}
}
