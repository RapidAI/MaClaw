package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// dataOntologyToolNames is the fixed read-only set. GUI managed turns append
// only the last two. Coding and MCP append all five from DataOntologyToolDefs.
var dataOntologyToolNames = []string{
	"data_ontology_readiness",
	"data_ontology_search_terms",
	"data_ontology_get_term",
	"data_ontology_check_answerable",
	"data_ontology_ask",
}

func dataOntologyReadTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return false
	}
}

func dataOntologyCheckOrAsk(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return false
	}
}

// dataOntologyTurnAdmits is the managed-turn exception for check and ask.
// Those names are not grants: putting them in the grant map would mint
// selections. A closed surface does not fall through to the light allowlist,
// so this admit runs before each grant-miss return.
func (c *sharedAgentLoopCallbacks) dataOntologyTurnAdmits(name string) bool {
	return c != nil && c.dataOntologyAuth != nil && dataOntologyCheckOrAsk(name)
}

// appendDataOntologyTools lists check and ask only when this turn already
// holds a live knowledge read, the switch is on, and a visible dataset is
// active. It records a copy of that grant's scope for the later route fence.
// Browse names stay off the managed list.
func (c *sharedAgentLoopCallbacks) appendDataOntologyTools(definitions []map[string]interface{}) []map[string]interface{} {
	if c == nil {
		return definitions
	}
	c.dataOntologyAuth = nil
	if c.semanticSurface == nil || c.handler == nil || c.handler.app == nil {
		return definitions
	}
	grantName := semanticLiveGrantNameForCapability(c.semanticSurface, tool.CapabilityKnowledgeReadLocal)
	if grantName == "" {
		return definitions
	}
	grant, ok := c.semanticSurface.grants[grantName]
	if !ok {
		return definitions
	}
	store, err := c.handler.app.openKnowledgeStore()
	if err != nil || store == nil {
		return definitions
	}
	defer store.Close()
	if !store.DataOntologyEnabled() {
		return definitions
	}
	read := c.handler.app.ontologyReadOptions(KnowledgeOntologyRequest{OwnerID: grant.Scope.PrincipalID})
	if !store.OntologyHasActiveDataset(c.handler.app.knowledgeContext(), read) {
		return definitions
	}
	scope := grant.Scope
	c.dataOntologyAuth = &scope
	return appendUniqueToolDefs(definitions, dataOntologyCheckAskDefinitions())
}

func dataOntologyCheckAskDefinitions() []map[string]interface{} {
	out := make([]map[string]interface{}, 0, 2)
	for _, def := range knowledge.DataOntologyToolDefs() {
		if dataOntologyCheckOrAsk(extractToolName(def)) {
			out = append(out, def)
		}
	}
	return out
}

func appendCodingDataOntologyTools(tools []map[string]interface{}) []map[string]interface{} {
	return append(tools, knowledge.DataOntologyToolDefs()...)
}

// executeDataOntologyHostTool runs check and ask on the personal store before
// the semantic dispatcher. A stale or missing route cancels the turn. The
// result stays outcome OK, including a plain refusal, so it is not a retryable
// tool failure. Refusal text is not JSON, so the finish rewriter does not
// treat it as a judged measure.
func (c *sharedAgentLoopCallbacks) executeDataOntologyHostTool(name, argsJSON string) (string, bool) {
	if !c.dataOntologyTurnAdmits(name) {
		return "", false
	}
	if c.semanticSurface == nil || c.semanticSurface.routeState == nil || c.dataOntologyAuth == nil {
		return c.semanticRouteAuthorityLossResult(fmt.Errorf("route_revision_superseded"), semanticRouteAuthorityLostResult), true
	}
	if err := c.semanticSurface.routeState.IsCurrent(*c.dataOntologyAuth); err != nil {
		if !semanticRouteAuthorityError(err) {
			err = fmt.Errorf("route_revision_superseded: %w", err)
		}
		return c.semanticRouteAuthorityLossResult(err, semanticRouteAuthorityLostResult), true
	}
	if c.handler == nil || c.handler.app == nil {
		return "data ontology off", true
	}
	app := c.handler.app
	store, err := app.openKnowledgeStore()
	if err != nil || store == nil {
		return "data ontology off", true
	}
	defer store.Close()
	req := KnowledgeOntologyRequest{OwnerID: c.dataOntologyAuth.PrincipalID}
	text, err := runDataOntologyTool(store, app.knowledgeContext(), name, argsJSON, app.ontologySearchOptions(req), app.ontologyReadOptions(req))
	if err != nil {
		return err.Error(), true
	}
	return text, true
}

// runDataOntologyTool is the one dispatcher for the five read-only tools.
// The switch is checked first. Only check, ask, and the ask relay refuse
// when no visible dataset is active. Readiness still reports a zero count.
// A refusal is a plain string with a nil error so callers can keep a
// successful outcome.
func runDataOntologyTool(store *knowledge.SQLiteStore, ctx context.Context, name, argsJSON string, search knowledge.SearchOptions, read knowledge.OntologyReadOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if store == nil || !store.DataOntologyEnabled() {
		return "data ontology off", nil
	}
	if dataOntologyCheckOrAsk(name) && !store.OntologyHasActiveDataset(ctx, read) {
		return "no active dataset", nil
	}
	args := map[string]any{}
	if strings.TrimSpace(argsJSON) != "" && strings.TrimSpace(argsJSON) != "null" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return err.Error(), nil
		}
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "data_ontology_readiness":
		out, err := store.OntologyReadiness(ctx, read)
		return ontologyToolJSON(out, err)
	case "data_ontology_search_terms":
		query, _ := args["query"].(string)
		if strings.TrimSpace(query) == "" {
			return "query is required", nil
		}
		read.Query = strings.TrimSpace(query)
		read.Limit = ontologyArgLimit(args["limit"])
		out, err := store.OntologySearchTerms(ctx, read)
		return ontologyToolJSON(out, err)
	case "data_ontology_get_term":
		if term, _ := args["term_id"].(string); strings.TrimSpace(term) != "" {
			read.TermID = strings.TrimSpace(term)
		}
		if dataset, _ := args["dataset_id"].(string); strings.TrimSpace(dataset) != "" {
			read.DatasetID = strings.TrimSpace(dataset)
		}
		out, err := store.OntologyGetTerm(ctx, read)
		return ontologyToolJSON(out, err)
	case "data_ontology_check_answerable":
		question, _ := args["question"].(string)
		if strings.TrimSpace(question) == "" {
			return "question is required", nil
		}
		search.Query = strings.TrimSpace(question)
		out, err := store.OntologyCheckAnswerable(ctx, search)
		return ontologyToolJSON(out, err)
	case "data_ontology_ask":
		question, _ := args["question"].(string)
		if strings.TrimSpace(question) == "" {
			return "question is required", nil
		}
		search.Query = strings.TrimSpace(question)
		out, err := store.OntologyAsk(ctx, search)
		return ontologyToolJSON(out, err)
	default:
		return "data ontology off", nil
	}
}

func ontologyToolJSON(value any, err error) (string, error) {
	if err != nil {
		return err.Error(), nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err.Error(), nil
	}
	return string(raw), nil
}

func ontologyArgLimit(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case json.Number:
		n, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(n)
	default:
		return 0
	}
}

// codingDataOntologyResult answers from the coding agent's general knowledge
// store. Desktop-owned sessions use the same membership read as chat.
// The text is the runner result, including a plain refusal.
func codingDataOntologyResult(store *knowledge.SQLiteStore, projectPath, ownerID, name, argsJSON string) string {
	search := codingKnowledgeReadOptions(knowledge.SearchOptions{}, projectPath, ownerID)
	read := knowledge.OntologyReadOptions{
		OwnerID:           search.OwnerID,
		OwnerLineage:      search.OwnerLineage,
		IncludeEmptyOwner: search.IncludeEmptyOwner,
		UseMembership:     search.UseMembership,
		TenantID:          search.TenantID,
		ProjectPath:       search.ProjectPath,
		SearchScope:       search.SearchScope,
		SourceID:          search.SourceID,
	}
	text, err := runDataOntologyTool(store, context.Background(), name, argsJSON, search, read)
	if err != nil {
		return err.Error()
	}
	return text
}
