package embedding

import (
	"strings"
	"testing"
)

// TestQwen3PackedBatchMatchesSerial requires the packed CPU forward to
// reproduce the single-text vectors bit for bit on short batches (the
// shape the packed path takes).
func TestQwen3PackedBatchMatchesSerial(t *testing.T) {
	if !qwen3PackedBatch {
		t.Skip("packed batch disabled")
	}
	t.Setenv("MACLAW_QWEN3_VULKAN", "0")
	t.Setenv("MACLAW_QWEN3_METAL", "0")
	t.Setenv(EmbedDeviceEnv, DeviceCPU)
	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil {
		t.Fatalf("NewQwen3Embedder: %v", err)
	}
	defer q.Close()
	if !q.q8p {
		t.Skip("packed batch needs the Q8P weights")
	}
	cases := [][]string{
		{"打开计算器吧", "launch the calculator app", "帮我把这个季度报告整理成PDF发给财务部王经理"},
		{"alpha beta gamma", "hello world", "today the weather is fine", "今天北京的天气怎么样", "attention mechanism"},
	}
	for ci, texts := range cases {
		got, err := q.EmbedBatch(texts)
		if err != nil {
			t.Fatalf("case %d: EmbedBatch: %v", ci, err)
		}
		if len(got) != len(texts) {
			t.Fatalf("case %d: got %d vectors, want %d", ci, len(got), len(texts))
		}
		for i, txt := range texts {
			want, err := q.EmbedConcurrent(txt)
			if err != nil {
				t.Fatalf("case %d item %d: EmbedConcurrent: %v", ci, i, err)
			}
			if len(got[i]) != len(want) {
				t.Fatalf("case %d item %d: dim %d != %d", ci, i, len(got[i]), len(want))
			}
			for j := range want {
				if got[i][j] != want[j] {
					t.Fatalf("case %d item %d: dim %d: packed %v != serial %v", ci, i, j, got[i][j], want[j])
				}
			}
		}
	}
}

// TestQwen3PackedForwardLongSegment exercises forwardPacked directly with
// segments above the EmbedBatch gate: a 64+ token segment (tiled attention /
// fused attention output) and a two-segment concatenation, bit for bit
// against the single-text forward at both worker counts.
func TestQwen3PackedForwardLongSegment(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN", "0")
	t.Setenv("MACLAW_QWEN3_METAL", "0")
	t.Setenv(EmbedDeviceEnv, DeviceCPU)
	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil {
		t.Fatalf("NewQwen3Embedder: %v", err)
	}
	defer q.Close()
	if !q.q8p {
		t.Skip("packed forward needs the Q8P weights")
	}
	long := strings.Repeat("the quick brown fox jumps over the lazy dog and then runs through the forest ", 12)
	ids := q.Tokenize(long)
	if len(ids) < 64 {
		t.Skipf("long text tokenised to %d tokens, want >= 64", len(ids))
	}
	for _, nw := range []int{1, 12} {
		s1 := q.getScratch(len(ids) + 8)
		ref, err := q.forward(ids, s1, nw)
		if err != nil {
			t.Fatalf("forward nw=%d: %v", nw, err)
		}
		refCopy := append([]float32(nil), ref...)
		q.putScratch(s1)
		s2 := q.getScratch(len(ids) + 8)
		got, err := q.forwardPacked([]packedSegment{{ids: ids, seq: len(ids)}}, s2, nw)
		if err != nil {
			t.Fatalf("forwardPacked nw=%d: %v", nw, err)
		}
		q.putScratch(s2)
		for j := range refCopy {
			if got[0][j] != refCopy[j] {
				t.Fatalf("nw=%d dim %d: packed %v != forward %v", nw, j, got[0][j], refCopy[j])
			}
		}
	}
	s1 := q.getScratch(len(ids) + 8)
	ref, err := q.forward(ids, s1, 1)
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	refCopy := append([]float32(nil), ref...)
	q.putScratch(s1)
	s2 := q.getScratch(2*len(ids) + 8)
	got, err := q.forwardPacked([]packedSegment{{ids: ids, seq: len(ids)}, {ids: ids, seq: len(ids), row0: len(ids)}}, s2, 1)
	if err != nil {
		t.Fatalf("forwardPacked two segments: %v", err)
	}
	q.putScratch(s2)
	for si := range got {
		for j := range refCopy {
			if got[si][j] != refCopy[j] {
				t.Fatalf("segment %d dim %d: packed %v != forward %v", si, j, got[si][j], refCopy[j])
			}
		}
	}
}

// TestQwen3PackedBatchPrefixCache checks the packed path when every text
// starts with a cached instruct prefix: the prefix K/V blocks are assembled
// per segment from the cache, and the vectors stay bit-identical.
func TestQwen3PackedBatchPrefixCache(t *testing.T) {
	if !qwen3PackedBatch {
		t.Skip("packed batch disabled")
	}
	t.Setenv("MACLAW_QWEN3_VULKAN", "0")
	t.Setenv("MACLAW_QWEN3_METAL", "0")
	t.Setenv(EmbedDeviceEnv, DeviceCPU)
	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil {
		t.Fatalf("NewQwen3Embedder: %v", err)
	}
	defer q.Close()
	if !q.q8p {
		t.Skip("packed batch needs the Q8P weights")
	}
	if _, err := q.EmbedWithRole("hello world", RoleQuery); err != nil {
		t.Fatalf("EmbedWithRole: %v", err)
	}
	texts := []string{
		ApplyQwen3Prompt("hello world", RoleQuery),
		ApplyQwen3Prompt("search the docs", RoleQuery),
		ApplyQwen3Prompt("打开计算器吧", RoleQuery),
	}
	got, err := q.EmbedBatch(texts)
	if err != nil {
		t.Fatalf("EmbedBatch: %v", err)
	}
	for i, txt := range texts {
		want, err := q.EmbedConcurrent(txt)
		if err != nil {
			t.Fatalf("EmbedConcurrent(%d): %v", i, err)
		}
		for j := range want {
			if got[i][j] != want[j] {
				t.Fatalf("item %d dim %d: packed %v != serial %v", i, j, got[i][j], want[j])
			}
		}
	}
}

// TestQwen3PackedBatchDisabledFallsBack checks that turning the packed
// path off still returns the serial vectors (worker-pool schedule).
func TestQwen3PackedBatchDisabledFallsBack(t *testing.T) {
	old := qwen3PackedBatch
	qwen3PackedBatch = false
	defer func() { qwen3PackedBatch = old }()
	t.Setenv("MACLAW_QWEN3_VULKAN", "0")
	t.Setenv("MACLAW_QWEN3_METAL", "0")
	t.Setenv(EmbedDeviceEnv, DeviceCPU)
	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil {
		t.Fatalf("NewQwen3Embedder: %v", err)
	}
	defer q.Close()
	texts := []string{"打开计算器吧", "launch the calculator app", "hello world"}
	got, err := q.EmbedBatch(texts)
	if err != nil {
		t.Fatalf("EmbedBatch: %v", err)
	}
	for i, txt := range texts {
		want, err := q.EmbedConcurrent(txt)
		if err != nil {
			t.Fatalf("EmbedConcurrent(%d): %v", i, err)
		}
		for j := range want {
			if got[i][j] != want[j] {
				t.Fatalf("item %d dim %d: %v != %v", i, j, got[i][j], want[j])
			}
		}
	}
}
