package embedding

import (
	"math"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// TestQwen3FusedFFNMatchesSeparate runs the model with the fused gate/up+SiLU
// block on and off; the fused block produces the same quantized bytes, so the
// embeddings must be bit-identical.
func TestQwen3FusedFFNMatchesSeparate(t *testing.T) {
	if !tensor.Q8PAvailable() {
		t.Skip("Q8P kernel unavailable on this CPU")
	}
	path := qwen3TestModel(t)
	t.Setenv("MACLAW_QWEN3_VULKAN", "0")
	texts := []string{
		"打开计算器吧",
		"a",
		"帮我把这个文件发给张三，然后打开设置页面确认一下",
		strings.Repeat("The quick brown fox jumps over the lazy dog while the committee reviews the quarterly budget report. ", 6),
	}
	old := qwen3FusedFFN
	defer func() { qwen3FusedFFN = old }()
	run := func(fused bool) [][]float32 {
		qwen3FusedFFN = fused
		e, err := NewQwen3Embedder(path, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		if !e.q8p {
			t.Fatalf("Q8P path not active (fallback %q)", e.q8pFallback)
		}
		out := make([][]float32, 0, len(texts)*2)
		for _, role := range []Role{RoleNone, RoleClassification} {
			for _, s := range texts {
				v, err := EmbedAs(e, s, role)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, v)
			}
		}
		return out
	}
	sep := run(false)
	fus := run(true)
	for i := range sep {
		var maxd float64
		for j := range sep[i] {
			if d := math.Abs(float64(sep[i][j] - fus[i][j])); d > maxd {
				maxd = d
			}
		}
		if maxd != 0 {
			t.Fatalf("embedding %d differs: max abs diff %g", i, maxd)
		}
	}
}
