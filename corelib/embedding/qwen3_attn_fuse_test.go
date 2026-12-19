package embedding

import (
	"math"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// TestQwen3FusedAttnQMatchesSeparate runs the model with the attention-output
// two-pass quantization fused into the attention epilogue and with the
// separate attention + quantize phases; the fused path produces the same
// quantized bytes, so the embeddings must be bit-identical. The texts cover a
// single token, the short pooled path, lengths on both sides of the tiled
// attention threshold and a cached prefix.
func TestQwen3FusedAttnQMatchesSeparate(t *testing.T) {
	if !tensor.Q8PAvailable() || !tensor.AttnQ8TwoPassAvailable() {
		t.Skip("Q8P fused attention quantizer unavailable on this CPU")
	}
	path := qwen3TestModel(t)
	t.Setenv("MACLAW_QWEN3_VULKAN", "0")
	texts := []string{
		"a",
		"打开计算器吧",
		"帮我把这个文件发给张三，然后打开设置页面确认一下",
		strings.Repeat("The quick brown fox jumps over the lazy dog while the committee reviews the quarterly budget report. ", 6),
		strings.Repeat("Quarterly budget review committee notes for the regional logistics planning session. ", 12),
	}
	old := qwen3FusedAttnQ
	defer func() { qwen3FusedAttnQ = old }()
	run := func(fused bool) [][]float32 {
		qwen3FusedAttnQ = fused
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
			t.Fatalf("embedding %d (%q): max abs diff %g", i, texts[i%len(texts)], maxd)
		}
	}
}
