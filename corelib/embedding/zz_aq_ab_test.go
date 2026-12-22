package embedding

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/vk"
)

func TestZZAqLayoutAB(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0")
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv(EmbedMemGuardEnv, "0")
	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil { t.Fatal(err) }
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil || !g.dev.Info.Int8Dot { t.Skip("no int8") }

	tmp := `C:\Users\ma139\AppData\Local\Temp\`
	comp := func(n string) *vk.Pipeline {
		b, err := os.ReadFile(tmp + n)
		if err != nil { t.Fatal(err) }
		p, err := g.dev.Compile(b, 8, 64)
		if err != nil { t.Fatal(err) }
		return p
	}
	oq, o1, o2 := comp("aq_old_quant.spv"), comp("aq_old_mm1.spv"), comp("aq_old_mm2.spv")
	defer oq.Release(); defer o1.Release(); defer o2.Release()

	nq, n1, n2 := g.pipes["quant_act2"], g.pipes["matmul_i8dot1"], g.pipes["matmul_i8dot2"]
	nAq1, nAq2 := g.aq1, g.aq2
	oldAq1, err := g.dev.NewBuffer(nAq1.Size)
	if err != nil { t.Fatal(err) }
	defer oldAq1.Release()
	oldAq2, err := g.dev.NewBuffer(nAq2.Size)
	if err != nil { t.Fatal(err) }
	defer oldAq2.Release()

	setPath := func(old bool) {
		if old {
			g.aq1, g.aq2 = oldAq1, oldAq2
			g.pipes["quant_act2"] = oq
			g.pipes["matmul_i8dot1"] = o1
			g.pipes["matmul_i8dot2"] = o2
		} else {
			g.aq1, g.aq2 = nAq1, nAq2
			g.pipes["quant_act2"] = nq
			g.pipes["matmul_i8dot1"] = n1
			g.pipes["matmul_i8dot2"] = n2
		}
	}
	defer func() { setPath(false) }()

	words := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta"}
	makeIDs := func(n int) []int {
		var sb strings.Builder
		for i := 0; ; i++ {
			sb.WriteString(words[i%len(words)]); sb.WriteByte(' ')
			if len(q.Tokenize(sb.String())) >= n { break }
		}
		return q.Tokenize(sb.String())[:n]
	}
	pct := func(ds []float64, qv float64) float64 {
		s := append([]float64(nil), ds...)
		for i := 1; i < len(s); i++ { for j := i; j > 0 && s[j] < s[j-1]; j-- { s[j], s[j-1] = s[j-1], s[j] } }
		return s[int(float64(len(s)-1)*qv)]
	}

	for _, mask := range []int{5, 0} {
		qwen3VKSinglePassMask = mask
		cases := []struct {
			name string
			lens []int
		}{{"s40", []int{40}}, {"s64", []int{64}}, {"s96", []int{96}}, {"s128", []int{128}}, {"s192", []int{192}}, {"p37,59", []int{37, 59}}, {"p64,64,64", []int{64, 64, 64}}}
		for _, tc := range cases {
			seqs := make([][]int, len(tc.lens))
			for i, l := range tc.lens { seqs[i] = makeIDs(l) }
			outA := make([][]float32, len(seqs))
			outB := make([][]float32, len(seqs))
			for i := range outA { outA[i] = make([]float32, q.hp.Dim); outB[i] = make([]float32, q.hp.Dim) }
			setPath(true)
			if err := g.forward(q, seqs, outA); err != nil { t.Fatal(err) }
			setPath(false)
			if err := g.forward(q, seqs, outB); err != nil { t.Fatal(err) }
			bm := 0
			for i := range outA { for j := range outA[i] { if math.Float32bits(outA[i][j]) != math.Float32bits(outB[i][j]) { bm++ } } }

			dsA, dsB := []float64{}, []float64{}
			for r := 0; r < 60; r++ {
				setPath(true)
				t0 := time.Now()
				if err := g.forward(q, seqs, outA); err != nil { t.Fatal(err) }
				if r >= 10 { dsA = append(dsA, float64(time.Since(t0).Nanoseconds())/1e6) }
				setPath(false)
				t1 := time.Now()
				if err := g.forward(q, seqs, outB); err != nil { t.Fatal(err) }
				if r >= 10 { dsB = append(dsB, float64(time.Since(t1).Nanoseconds())/1e6) }
			}
			fmt.Printf("AQAB mask=%d %-11s bitMism=%d | old p10=%.2f med=%.2f | new p10=%.2f med=%.2f | p10 ratio=%.3f med ratio=%.3f\n",
				mask, tc.name, bm, pct(dsA, 0.1), pct(dsA, 0.5), pct(dsB, 0.1), pct(dsB, 0.5), pct(dsA, 0.1)/pct(dsB, 0.1), pct(dsA, 0.5)/pct(dsB, 0.5))
		}
	}
}
