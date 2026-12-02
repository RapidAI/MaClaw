package knowledgetool

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func TestBuildSearchOptionsSuperset(t *testing.T) {
	args := map[string]interface{}{
		"query":            "q",
		"retrieval":        "hybrid",
		"search_scope":     "project",
		"limit":            float64(12),
		"source_ids":       []interface{}{"s1", "s2"},
		"labels":           []interface{}{"lab"},
		"domain":           "ops",
		"context_terms":    []interface{}{"a", "b"},
		"result_types":     []interface{}{"card"},
		"include_disabled": true,
	}
	opts := BuildSearchOptions(args, "tenant1", "user1")
	if opts.Query != "q" || opts.Retrieval != "hybrid" || opts.TenantID != "tenant1" || opts.OwnerID != "user1" {
		t.Fatalf("basic fields mismatch: %+v", opts)
	}
	if opts.Limit != 12 {
		t.Fatalf("limit = %d, want 12", opts.Limit)
	}
	if len(opts.SourceIDs) != 2 || opts.SourceIDs[0] != "s1" {
		t.Fatalf("source ids mismatch: %v", opts.SourceIDs)
	}
	if len(opts.ContextTerms) != 2 || !opts.IncludeDisabled {
		t.Fatalf("slices/disabled mismatch: %+v", opts)
	}
}

func TestBuildSearchOptionsLimitBounds(t *testing.T) {
	if got := BuildSearchOptions(map[string]interface{}{"limit": float64(0)}, "", "").Limit; got != 8 {
		t.Fatalf("zero limit floor = %d, want 8", got)
	}
	if got := BuildSearchOptions(map[string]interface{}{"limit": float64(500)}, "", "").Limit; got != 50 {
		t.Fatalf("limit cap = %d, want 50", got)
	}
}

func TestSourceIDsFallbacks(t *testing.T) {
	if ids := SourceIDs(map[string]interface{}{"ids": []interface{}{"x"}}); len(ids) != 1 || ids[0] != "x" {
		t.Fatalf("ids fallback: %v", ids)
	}
	if ids := SourceIDs(map[string]interface{}{"source_id": "y"}); len(ids) != 1 || ids[0] != "y" {
		t.Fatalf("source_id fallback: %v", ids)
	}
	if ids := SourceIDs(map[string]interface{}{}); len(ids) != 0 {
		t.Fatalf("empty: %v", ids)
	}
}

func TestSearchJSONPayloadGuidance(t *testing.T) {
	empty := SearchJSONPayload("q", []knowledge.SearchResult{}, nil)
	if !strings.Contains(empty, knowledge.EmptySearchResultMessage[:20]) {
		t.Fatalf("empty guidance missing: %s", empty)
	}
	if !strings.Contains(empty, "\"ok\": true") {
		t.Fatalf("ok envelope missing: %s", empty)
	}
	hit := SearchJSONPayload("q", []knowledge.SearchResult{{}}, nil)
	if !strings.Contains(hit, "\"count\": 1") {
		t.Fatalf("count mismatch: %s", hit)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(hit), &decoded); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
}

func TestBuildListSourcesOptionsIdentityPrecedence(t *testing.T) {
	args := map[string]interface{}{"tenant_id": "argT", "owner_id": "argU", "limit": float64(10)}
	// Cloud executor: explicit principal identity wins over model-supplied args.
	opts := BuildListSourcesOptions(args, "principalT", "principalU", 50, 500)
	if opts.TenantID != "principalT" || opts.OwnerID != "principalU" {
		t.Fatalf("principal identity must win: %+v", opts)
	}
	// Desktop agent: empty identity falls back to args.
	opts = BuildListSourcesOptions(args, "", "", 50, 500)
	if opts.TenantID != "argT" || opts.OwnerID != "argU" {
		t.Fatalf("args fallback missing: %+v", opts)
	}
}

func TestBuildListSourcesOptionsBoundsAndFilters(t *testing.T) {
	opts := BuildListSourcesOptions(map[string]interface{}{"limit": float64(99999)}, "t", "u", 50, 500)
	if opts.Limit != 500 {
		t.Fatalf("cap = %d, want 500", opts.Limit)
	}
	opts = BuildListSourcesOptions(map[string]interface{}{
		"batch_id": "b1", "quality_grade": "A", "min_quality_score": float64(3),
		"source_id": "sid", "coverage_filter": "full",
	}, "t", "u", 50, 500)
	if opts.BatchID != "b1" || opts.QualityGrade != "A" || opts.MinQualityScore != 3 || opts.SourceID != "sid" || opts.CoverageFilter != "full" {
		t.Fatalf("superset fields mismatch: %+v", opts)
	}
}
