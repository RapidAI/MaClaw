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
	"strings"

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
	return FirstString(args, key)
}

// FirstString returns the first non-empty trimmed string for any of keys,
// unwrapping single values out of arrays the way the desktop agent does.
func FirstString(args map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if args == nil {
			return ""
		}
		switch typed := args[key].(type) {
		case string:
			if value := strings.TrimSpace(typed); value != "" {
				return value
			}
		case []string:
			for _, item := range typed {
				if value := strings.TrimSpace(item); value != "" {
					return value
				}
			}
		case []interface{}:
			for _, item := range typed {
				if text, ok := item.(string); ok {
					if value := strings.TrimSpace(text); value != "" {
						return value
					}
				}
			}
		}
	}
	return ""
}

// firstScalarValue unwraps array-wrapped scalar arguments: models sometimes
// emit ["x"] where "x" belongs.
func firstScalarValue(value interface{}) (interface{}, bool) {
	switch typed := value.(type) {
	case nil:
		return nil, false
	case []interface{}:
		for _, item := range typed {
			if v, ok := firstScalarValue(item); ok {
				return v, true
			}
		}
	case []string:
		for _, item := range typed {
			if v := strings.TrimSpace(item); v != "" {
				return v, true
			}
		}
	case string:
		if strings.TrimSpace(typed) == "" {
			return nil, false
		}
		return typed, true
	default:
		return typed, true
	}
	return nil, false
}

func IntArg(args map[string]interface{}, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	value, ok := firstScalarValue(args[key])
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float32:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
		if parsed, err := typed.Float64(); err == nil {
			return int(parsed)
		}
	case string:
		var parsed int
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err == nil {
			return parsed
		}
	}
	return fallback
}

func BoolArg(args map[string]interface{}, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	value, ok := firstScalarValue(args[key])
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		if v, ok2 := BoolToken(typed); ok2 {
			return v
		}
	}
	return fallback
}

// BoolToken coerces the extended boolean token set models emit.
func BoolToken(value string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "y", "on", "enabled":
		return true, true
	case "false", "0", "no", "n", "off", "disabled", "optional":
		return false, true
	default:
		return false, false
	}
}

func StringSlice(value interface{}) []string {
	unique := func(items []string) []string {
		result := make([]string, 0, len(items))
		seen := map[string]struct{}{}
		for _, item := range items {
			for _, part := range strings.FieldsFunc(item, isListSeparator) {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				if _, ok := seen[part]; ok {
					continue
				}
				seen[part] = struct{}{}
				result = append(result, part)
			}
		}
		return result
	}
	switch typed := value.(type) {
	case []string:
		return unique(typed)
	case []interface{}:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				items = append(items, text)
			}
		}
		return unique(items)
	case string:
		if strings.TrimSpace(typed) == "" {
			return nil
		}
		return unique([]string{typed})
	default:
		return nil
	}
}

// isListSeparator matches the desktop agent's accepted list separators,
// including the CJK variants models frequently emit.
func isListSeparator(r rune) bool {
	switch r {
	case ',', ';', '\n', '\r', '\t', '\uFF0C', '\uFF1B', '\u3001':
		return true
	default:
		return false
	}
}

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

