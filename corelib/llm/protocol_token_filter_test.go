package llm

import (
	"strings"
	"testing"
)

func TestStripModelProtocolTokensRemovesReservedTokens(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	input := "前文" + strings.Repeat(token, 3) + "中间<｜begin▁of▁sentence｜>后文 < b <think>x</think> <|DSML|invoke name=\"a\">"
	got := StripModelProtocolTokens(input)
	want := "前文中间后文 < b <think>x</think> <|DSML|invoke name=\"a\">"
	if got != want {
		t.Fatalf("StripModelProtocolTokens() = %q, want %q", got, want)
	}
	if got := StripModelProtocolTokens("尾部的残片<|place_holder_mm_sp"); got != "尾部的残片" {
		t.Fatalf("unterminated token kept: %q", got)
	}
}

func TestStripAllExtraRemovesReservedProtocolTokens(t *testing.T) {
	input := "答复正文<｜begin▁of▁sentence｜><|place_holder_mm_span_0442|>"
	if got := StripAllExtra(input); got != "答复正文" {
		t.Fatalf("StripAllExtra() = %q, want 答复正文", got)
	}
}

func TestFilterModelProtocolTokensHandlesSplitDeltas(t *testing.T) {
	var out strings.Builder
	write, flush := FilterModelProtocolTokens(func(delta string) { out.WriteString(delta) })
	for _, d := range []string{"Hello <｜beg", "in▁of▁sentence｜>wor", "<|place_holder_", "mm_span_0442|>ld <"} {
		write(d)
	}
	flush()
	if got, want := out.String(), "Hello world <"; got != want {
		t.Fatalf("stream = %q, want %q", got, want)
	}
}

func TestFilterModelProtocolTokensStreamsMarkupAcrossDeltas(t *testing.T) {
	var out strings.Builder
	write, flush := FilterModelProtocolTokens(func(delta string) { out.WriteString(delta) })
	input := "<div><span>a</span><b>b</b></div><|place_holder_mm_span_0442|><p>x</p>"
	for i := 0; i < len(input); i += 3 {
		write(input[i:min(i+3, len(input))])
	}
	flush()
	if got, want := out.String(), "<div><span>a</span><b>b</b></div><p>x</p>"; got != want {
		t.Fatalf("stream = %q, want %q", got, want)
	}
}

func TestFilterModelProtocolTokensDropsUnterminatedTokenAtFlush(t *testing.T) {
	var out strings.Builder
	write, flush := FilterModelProtocolTokens(func(delta string) { out.WriteString(delta) })
	write("ok<|place_holder_mm_span_0442")
	flush()
	if got, want := out.String(), "ok"; got != want {
		t.Fatalf("stream = %q, want %q", got, want)
	}
}

func TestFilterModelProtocolTokensPreservesResetMarker(t *testing.T) {
	var out strings.Builder
	write, flush := FilterModelProtocolTokens(func(delta string) { out.WriteString(delta) })
	write("\x02")
	write("ab")
	flush()
	if got, want := out.String(), "\x02ab"; got != want {
		t.Fatalf("stream = %q, want %q", got, want)
	}
}
