// Package knowledgetool provides the shared core for knowledge-base tool
// actions. The GUI desktop agent and the MaClawSrv cloud executor are both
// thin wrappers over this logic: the core owns argument parsing, search
// option construction and the canonical result payload; each surface keeps
// only its own presentation (JSON for the desktop contract, annotated text
// or enterprise/help enrichment for the cloud executor).
package knowledgetool

import (
	"encoding/json"
	"fmt"

	"github.com/RapidAI/CodeClaw/corelib/agent/toolargs"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// BuildSearchOptions parses knowledge_search arguments into search options.
// This is the union of the desktop and cloud parsers: either side may pass
// any subset and gets identical semantics.
func BuildSearchOptions(args map[string]interface{}, tenantID, userID string) knowledge.SearchOptions {
	opts := knowledge.SearchOptions{
		Query:       StringArg(args, "query"),
		OwnerID:     userID,
		TenantID:    tenantID,
		Retrieval:   StringArg(args, "retrieval"),
		SearchScope: StringArg(args, "search_scope"),
		TopicHint:   StringArg(args, "topic_hint"),
		Domain:      StringArg(args, "domain"),
		ProjectPath: StringArg(args, "project_path"),
		Limit:       IntArg(args, "limit", 8),
	}
	if opts.Limit <= 0 {
		opts.Limit = 8
	}
	if opts.Limit > 50 {
		opts.Limit = 50
	}
	opts.ContextTerms = StringSlice(args["context_terms"])
	opts.ResultTypes = StringSlice(args["result_types"])
	opts.SourceKinds = StringSlice(args["source_kinds"])
	opts.SourceIDs = SourceIDs(args)
	opts.Labels = StringSlice(args["labels"])
	opts.IncludeDisabled = BoolArg(args, "include_disabled", false)
	return opts
}

// SourceIDs reads explicit source id filters with the legacy fallbacks both
// surfaces accept.
func SourceIDs(args map[string]interface{}) []string {
	sourceIDs := StringSlice(args["source_ids"])
	if len(sourceIDs) == 0 {
		sourceIDs = StringSlice(args["ids"])
	}
	if len(sourceIDs) == 0 {
		for _, key := range []string{"source_id", "id"} {
			if ids := StringSlice(args[key]); len(ids) > 0 {
				return ids
			}
		}
	}
	return sourceIDs
}

// SearchJSONPayload builds the canonical knowledge_search JSON payload. The
// desktop agent has shipped this contract; the cloud executor converges to
// it so both agents read the same shape.
func SearchJSONPayload(query string, results interface{}, err error) string {
	count := 0
	if results != nil {
		switch r := results.(type) {
		case []knowledge.SearchResult:
			count = len(r)
		}
	}
	response := map[string]interface{}{"query": query, "count": count, "results": results}
	if count == 0 && err == nil {
		response["guidance"] = knowledge.EmptySearchResultMessage
	} else if count > 0 {
		response["guidance"] = knowledge.SearchResultsHeader
	}
	return JSONPayload(response, err)
}

// JSONPayload renders a tool payload with the shared ok/error envelope.
func JSONPayload(payload map[string]interface{}, err error) string {
	if payload == nil {
		payload = map[string]interface{}{}
	}
	if err != nil {
		payload["ok"] = false
		payload["error"] = err.Error()
	} else {
		payload["ok"] = true
	}
	data, marshalErr := json.MarshalIndent(payload, "", "  ")
	if marshalErr != nil {
		return fmt.Sprintf("{\"ok\":false,\"error\":%q}", marshalErr.Error())
	}
	return string(data)
}

// --- argument helpers ---

func StringArg(args map[string]interface{}, key string) string {
	return toolargs.String(args, key)
}

// FirstString returns the first non-empty trimmed string for any of keys,
// unwrapping single values out of arrays the way the desktop agent does.
func FirstString(args map[string]interface{}, keys ...string) string {
	return toolargs.FirstString(args, keys...)
}

func IntArg(args map[string]interface{}, key string, fallback int) int {
	return toolargs.Int(args, key, fallback)
}

func BoolArg(args map[string]interface{}, key string, fallback bool) bool {
	return toolargs.Bool(args, key, fallback)
}

// BoolToken coerces the extended boolean token set models emit.
func BoolToken(value string) (bool, bool) {
	return toolargs.BoolToken(value)
}

func StringSlice(value interface{}) []string {
	return toolargs.StringSlice(value)
}

// isListSeparator matches the desktop agent's accepted list separators,
// including the CJK variants models frequently emit.

// BuildListSourcesOptions parses knowledge_list_sources arguments. Identity
// is caller-authoritative: a non-empty tenantID/ownerID (cloud executor
// principal) always wins; empty identity falls back to the arguments, which
// matches the single-user desktop agent's historical behavior.
func BuildListSourcesOptions(args map[string]interface{}, tenantID, ownerID string, defaultLimit, maxLimit int) knowledge.ListSourcesOptions {
	limit := IntArg(args, "limit", defaultLimit)
	if limit <= 0 {
		limit = defaultLimit
	}
	if maxLimit > 0 && limit > maxLimit {
		limit = maxLimit
	}
	if tenantID == "" {
		tenantID = StringArg(args, "tenant_id")
	}
	if ownerID == "" {
		ownerID = StringArg(args, "owner_id")
	}
	return knowledge.ListSourcesOptions{
		TenantID:        tenantID,
		OwnerID:         ownerID,
		BatchID:         StringArg(args, "batch_id"),
		SearchScope:     StringArg(args, "search_scope"),
		ProjectPath:     StringArg(args, "project_path"),
		SourceIDs:       SourceIDs(args),
		SourceID:        FirstString(args, "source_id", "id"),
		Status:          StringArg(args, "status"),
		IncludeDisabled: BoolArg(args, "include_disabled", false),
		Kind:            StringArg(args, "kind"),
		SourceKinds:     StringSlice(args["source_kinds"]),
		Domain:          StringArg(args, "domain"),
		Label:           StringArg(args, "label"),
		Labels:          StringSlice(args["labels"]),
		Query:           StringArg(args, "query"),
		CoverageFilter:  StringArg(args, "coverage_filter"),
		QualityGrade:    StringArg(args, "quality_grade"),
		QualityGrades:   StringSlice(args["quality_grades"]),
		MinQualityScore: IntArg(args, "min_quality_score", 0),
		MaxQualityScore: IntArg(args, "max_quality_score", 0),
		Limit:           limit,
	}
}
