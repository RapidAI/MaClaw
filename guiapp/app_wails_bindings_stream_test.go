package guiapp

import (
	"strings"
	"testing"
)

func TestAIAssistantStreamDeltaNormalizerKeepsDeltas(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	inputs := []string{"hello", " ", "world", "!"}
	var got string
	for _, input := range inputs {
		got += normalizer.Normalize(input)
	}
	if got != "hello world!" {
		t.Fatalf("normalized stream = %q, want %q", got, "hello world!")
	}
}

func TestAIAssistantStreamDeltaNormalizerConvertsSnapshotsToDeltas(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	first := "Step 1: update step2b_detect_nontext_pii prompt to request bbox coordinates."
	second := first + "\n\nFix 1: broaden the non-text detection marker."

	gotFirst := normalizer.Normalize(first)
	gotSecond := normalizer.Normalize(second)

	if gotFirst != first {
		t.Fatalf("first delta = %q, want %q", gotFirst, first)
	}
	if gotSecond != "\n\nFix 1: broaden the non-text detection marker." {
		t.Fatalf("second delta = %q", gotSecond)
	}
}

func TestAIAssistantStreamDeltaNormalizerHandlesUnicodeOverlap(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	unicodeToken := "\u5750\u6807"
	first := "prefix " + strings.Repeat(unicodeToken, 14)
	second := strings.Repeat(unicodeToken, 14) + " suffix"

	if got := normalizer.Normalize(first); got != first {
		t.Fatalf("first delta = %q, want %q", got, first)
	}
	if got := normalizer.Normalize(second); got != " suffix" {
		t.Fatalf("unicode overlap delta = %q, want %q", got, " suffix")
	}
}

func TestAIAssistantStreamDeltaNormalizerDropsDuplicateSnapshots(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	first := "Now I have a clear plan. Let me make the changes step by step."
	second := first + "\nI will update the prompt, run tests, and summarize the result."

	if got := normalizer.Normalize(first); got != first {
		t.Fatalf("first delta = %q, want %q", got, first)
	}
	if got := normalizer.Normalize(second); got != "\nI will update the prompt, run tests, and summarize the result." {
		t.Fatalf("snapshot extension delta = %q", got)
	}
	if got := normalizer.Normalize(second); got != "" {
		t.Fatalf("duplicate snapshot delta = %q, want empty", got)
	}
}

func TestAIAssistantStreamDeltaNormalizerPreservesRepeatedLongDeltas(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	text := "Repeat this exact substantial sentence intentionally.\n"

	if got := normalizer.Normalize(text); got != text {
		t.Fatalf("first delta = %q, want %q", got, text)
	}
	if got := normalizer.Normalize(text); got != text {
		t.Fatalf("intentional repeated delta = %q, want %q", got, text)
	}
}

func TestAIAssistantStreamDeltaNormalizerSeparatesReasoningAndContent(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	reasoningFirst := "\x01Analyze the issue and draft the implementation plan."
	reasoningSecond := reasoningFirst + "\nContinue checking the code path."
	content := "Final answer"

	if got := normalizer.Normalize(reasoningFirst); got != reasoningFirst {
		t.Fatalf("first reasoning delta = %q, want %q", got, reasoningFirst)
	}
	if got := normalizer.Normalize(reasoningSecond); got != "\x01\nContinue checking the code path." {
		t.Fatalf("second reasoning delta = %q", got)
	}
	if got := normalizer.Normalize(content); got != content {
		t.Fatalf("content delta = %q, want %q", got, content)
	}
}

func TestAIAssistantStreamDeltaNormalizerPassesRejectedContentMarker(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	forecast := "根据搜索到的公开预报信息：北京今天 26°C。"
	if got := normalizer.Normalize(forecast); got != forecast {
		t.Fatalf("forecast delta = %q", got)
	}
	if got := normalizer.Normalize(rejectedRoundContentToken); got != rejectedRoundContentToken {
		t.Fatalf("reject marker = %q", got)
	}
	if normalizer.content != "" {
		t.Fatalf("content after reject = %q", normalizer.content)
	}
	// A suffix glued to the marker is still the reset. Treating only the
	// exact token as special would append the suffix as the next answer.
	if got := normalizer.Normalize(rejectedRoundContentToken + "kept"); got != rejectedRoundContentToken+"kept" || normalizer.content != "" {
		t.Fatalf("prefixed reject = %q content=%q", got, normalizer.content)
	}
	if got := normalizer.Normalize(rejectedRoundContentToken + "ke\x01pt"); got != rejectedRoundContentToken+"kept" || normalizer.content != "" {
		t.Fatalf("reject suffix = %q content=%q", got, normalizer.content)
	}
	next := "真正的回答"
	if got := normalizer.Normalize(next); got != next {
		t.Fatalf("text after reject = %q, want a fresh delta", got)
	}
}

func TestStreamTrimRuneCountsMatchesTrimSpace(t *testing.T) {
	var counts streamTrimRuneCounts
	full := ""
	for _, piece := range []string{"  hello", " world\t\t", "\n中文", "  ", "\u00a0end  ", "tail"} {
		counts.append(piece)
		full += piece
		wantTotal := len([]rune(full))
		wantTrimmed := len([]rune(strings.TrimSpace(full)))
		if counts.total != wantTotal || counts.trimmed() != wantTrimmed {
			t.Fatalf("after %q: total=%d want %d; trimmed=%d want %d", piece, counts.total, wantTotal, counts.trimmed(), wantTrimmed)
		}
	}
}

func TestAIAssistantStreamDeltaNormalizerResetStartsNewRound(t *testing.T) {
	var normalizer aiAssistantStreamDeltaNormalizer
	first := "Shared prefix from the first assistant round."
	firstSnapshot := first + "\nMore text in the first round."
	secondRound := first + "\nDifferent text in the second round."

	if got := normalizer.Normalize(first); got != first {
		t.Fatalf("first delta = %q, want %q", got, first)
	}
	if got := normalizer.Normalize(firstSnapshot); got != "\nMore text in the first round." {
		t.Fatalf("first snapshot delta = %q", got)
	}

	normalizer.Reset()

	if got := normalizer.Normalize(secondRound); got != secondRound {
		t.Fatalf("second round delta = %q, want %q", got, secondRound)
	}
}
