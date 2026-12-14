package bm25

import (
	"fmt"
	"testing"
)

func TestIndex_AddUpdateRemovePostingsConsistency(t *testing.T) {
	idx := New()
	idx.Add(Doc{ID: "d1", Text: "kubernetes pod scheduling memory limit"})
	idx.Add(Doc{ID: "d2", Text: "golang sqlite wal mode benchmark"})
	idx.Add(Doc{ID: "d3", Text: "kubernetes deployment rolling update"})

	scores := idx.Score("kubernetes")
	if len(scores) != 2 || scores["d1"] <= 0 || scores["d3"] <= 0 {
		t.Fatalf("unexpected initial scores: %v", scores)
	}

	idx.Update(Doc{ID: "d1", Text: "rust borrow checker lifetime"})
	scores = idx.Score("kubernetes")
	if len(scores) != 1 || scores["d3"] <= 0 {
		t.Fatalf("expected only d3 after update, got %v", scores)
	}
	if s := idx.Score("borrow"); len(s) != 1 || s["d1"] <= 0 {
		t.Fatalf("expected d1 for updated term, got %v", s)
	}

	idx.Remove("d2")
	if s := idx.Score("sqlite"); len(s) != 0 {
		t.Fatalf("expected d2 removed, got %v", s)
	}
	// Verify d3 remained reachable even after swap-remove.
	if s := idx.Score("kubernetes"); len(s) != 1 || s["d3"] <= 0 {
		t.Fatalf("expected d3 still indexed after removing d2, got %v", s)
	}

	// Clone must remain isolated from subsequent mutations.
	cloned := idx.Clone()
	idx.Add(Doc{ID: "d4", Text: "kubernetes ingress controller"})
	if s := cloned.Score("ingress"); len(s) != 0 {
		t.Fatalf("clone mutated by original Add: %v", s)
	}
	if s := idx.Score("ingress"); len(s) != 1 || s["d4"] <= 0 {
		t.Fatalf("original missing d4: %v", s)
	}
}

func BenchmarkIndexAdd_500Docs(b *testing.B) {
	docs := make([]Doc, 500)
	for i := range docs {
		docs[i] = Doc{
			ID:   fmt.Sprintf("doc-%d", i),
			Text: fmt.Sprintf("service module_%d handles request routing cache latency metric_%d", i, i%37),
		}
	}
	// Warm up the gse dictionary before timing Index.Add itself.
	_ = Tokenize("warmup")
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		idx := New()
		for _, d := range docs {
			idx.Add(d)
		}
	}
}

func BenchmarkIndexScore_2000Docs(b *testing.B) {
	docs := make([]Doc, 2000)
	for i := range docs {
		docs[i] = Doc{
			ID:   fmt.Sprintf("doc-%d", i),
			Text: fmt.Sprintf("component_%d handler_%d pipeline latency throughput buffer_%d", i, i%97, i%23),
		}
	}
	idx := New()
	idx.Rebuild(docs)
	// Warm up the gse dictionary before timing Index.Add itself.
	_ = Tokenize("warmup")
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		_ = idx.Score("component_1234 handler_42")
	}
}
