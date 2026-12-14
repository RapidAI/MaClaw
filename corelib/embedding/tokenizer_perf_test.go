package embedding

import (
	"fmt"
	"strings"
	"testing"
)

func buildGemmaLikeTokenizer() *Tokenizer {
	tokens := make([]string, 0, 6300)
	scores := make([]float32, 0, 6300)
	types := make([]int32, 0, 6300)

	add := func(tok string, typ int32) {
		tokens = append(tokens, tok)
		scores = append(scores, 0)
		types = append(types, typ)
	}
	add("<pad>", tokTypeControl)
	add("<eos>", tokTypeControl)
	add("<bos>", tokTypeControl)
	add("<start_of_turn>", tokTypeControl)
	add("<end_of_turn>", tokTypeControl)
	for i := 0; i < 6251; i++ {
		add(fmt.Sprintf("<unused%d>", i), tokTypeControl)
	}
	for n := 2; n <= 32; n++ {
		add(strings.Repeat(" ", n), tokTypeUserDefined)
	}
	add("\t\t", tokTypeUserDefined)
	add("a", tokTypeNormal)
	return NewTokenizer(tokens, scores, types, NewTokenizerOptions())
}

func TestTokenizerPartition_SpecialTrieMatchesExact(t *testing.T) {
	tok := buildGemmaLikeTokenizer()
	input := "    if a < b && c < d {\n        <start_of_turn>hello<unused42>world<end_of_turn>\n    }"
	frags := tok.partition(input)

	var reconstructed strings.Builder
	var seenTokens []string
	for _, f := range frags {
		if f.isToken {
			s := tok.vocab[f.id]
			reconstructed.WriteString(s)
			seenTokens = append(seenTokens, s)
		} else {
			reconstructed.WriteString(input[f.off : f.off+f.length])
		}
	}
	if reconstructed.String() != input {
		t.Fatalf("partition lost or altered input:\ngot:  %q\nwant: %q", reconstructed.String(), input)
	}
	joined := strings.Join(seenTokens, "|")
	for _, want := range []string{"<start_of_turn>", "<unused42>", "<end_of_turn>", "        ", "    "} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected special token %q in matched tokens %q", want, joined)
		}
	}
}

func BenchmarkTokenizerPartition_WithAngleBracket(b *testing.B) {
	tok := buildGemmaLikeTokenizer()
	var sb strings.Builder
	for i := 0; i < 60; i++ {
		sb.WriteString("        if count < limit && value < maxVal { return fmt.Sprintf(\"<div>%d</div>\", i) }\n")
	}
	input := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = tok.partition(input)
	}
}
