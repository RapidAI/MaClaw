package guiapp

import (
	"context"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// KnowledgeOntologyRequest is the settings-page body for ontology list,
// confirm, reject, edit, recompile, and try. Membership fields are normalized
// the same way as KnowledgeStructuredCatalog. The desktop overwrites an empty
// owner with the desktop principal.
type KnowledgeOntologyRequest struct {
	OwnerID     string   `json:"owner_id,omitempty"`
	TenantID    string   `json:"tenant_id,omitempty"`
	ProjectPath string   `json:"project_path,omitempty"`
	SearchScope string   `json:"search_scope,omitempty"`
	SourceID    string   `json:"source_id,omitempty"`
	DatasetID   string   `json:"dataset_id,omitempty"`
	TermID      string   `json:"term_id,omitempty"`
	MetricID    string   `json:"metric_id,omitempty"`
	JoinID      string   `json:"join_id,omitempty"`
	Question    string   `json:"question,omitempty"`
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Synonyms    []string `json:"synonyms,omitempty"`
}

// KnowledgeOntologyTryResult is check_answerable, plus the ask result only
// when that check says the question is covered.
type KnowledgeOntologyTryResult struct {
	Coverage knowledge.OntologyCoverage `json:"coverage"`
	Answer   *knowledge.OntologyAnswer  `json:"answer,omitempty"`
}

func (a *App) prepareKnowledgeOntology(ctx context.Context, store *knowledge.SQLiteStore) error {
	if a == nil || store == nil {
		return nil
	}
	knowledge.SetOntologyCompileHost(a.ontologyCompileHost)
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil
	}
	return store.SetDataOntologyEnabled(ctx, cfg.DataOntologyIsEnabled())
}

func (a *App) ontologyCompileHost(ctx context.Context, system, user string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if a == nil || a.imHandler == nil {
		return "", knowledge.ErrOntologyModelUnavailable
	}
	cfg := a.imHandler.getLightweightLLMConfig()
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", knowledge.ErrOntologyModelUnavailable
	}
	text := a.imHandler.callLightweightLLM(cfg, system, user, 30)
	if strings.TrimSpace(text) == "" {
		return "", knowledge.ErrOntologyModelUnavailable
	}
	return text, nil
}

func (a *App) ontologyReadOptions(req KnowledgeOntologyRequest) knowledge.OntologyReadOptions {
	catalog := knowledge.StructuredCatalogOptions{
		OwnerID:     req.OwnerID,
		TenantID:    req.TenantID,
		ProjectPath: req.ProjectPath,
		SearchScope: req.SearchScope,
		SourceID:    req.SourceID,
	}
	if a != nil {
		catalog = a.normalizeKnowledgeStructuredCatalogOptions(catalog)
	}
	return knowledge.OntologyReadOptions{
		OwnerID:           catalog.OwnerID,
		OwnerLineage:      catalog.OwnerLineage,
		IncludeEmptyOwner: catalog.IncludeEmptyOwner,
		UseMembership:     catalog.UseMembership,
		TenantID:          catalog.TenantID,
		ProjectPath:       catalog.ProjectPath,
		SearchScope:       catalog.SearchScope,
		SourceID:          catalog.SourceID,
		DatasetID:         strings.TrimSpace(req.DatasetID),
		TermID:            strings.TrimSpace(req.TermID),
	}
}

func (a *App) ontologySearchOptions(req KnowledgeOntologyRequest) knowledge.SearchOptions {
	read := a.ontologyReadOptions(req)
	return knowledge.SearchOptions{
		Query:             strings.TrimSpace(req.Question),
		OwnerID:           read.OwnerID,
		OwnerLineage:      read.OwnerLineage,
		IncludeEmptyOwner: read.IncludeEmptyOwner,
		UseMembership:     read.UseMembership,
		TenantID:          read.TenantID,
		ProjectPath:       read.ProjectPath,
		SearchScope:       read.SearchScope,
		SourceID:          read.SourceID,
	}
}

func (a *App) openOntologyStore() (*knowledge.SQLiteStore, context.Context, error) {
	store, err := a.openKnowledgeStore()
	if err != nil {
		return nil, nil, err
	}
	return store, a.knowledgeContext(), nil
}

// KnowledgeListDatasets lists sheets, column stability, and broken bindings
// for one source.
func (a *App) KnowledgeListDatasets(req KnowledgeOntologyRequest) ([]knowledge.OntologyDataset, error) {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return store.OntologyListDatasets(ctx, a.ontologyReadOptions(req))
}

// KnowledgeListOntology lists the terms, joins, and metrics the caller can see.
func (a *App) KnowledgeListOntology(req KnowledgeOntologyRequest) (knowledge.OntologyCatalog, error) {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return knowledge.OntologyCatalog{}, err
	}
	defer store.Close()
	return store.OntologyList(ctx, a.ontologyReadOptions(req))
}

// KnowledgeOntologyTry runs check_answerable, then OntologyAsk only when the
// question is covered.
func (a *App) KnowledgeOntologyTry(req KnowledgeOntologyRequest) (KnowledgeOntologyTryResult, error) {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return KnowledgeOntologyTryResult{}, err
	}
	defer store.Close()
	opts := a.ontologySearchOptions(req)
	coverage, err := store.OntologyCheckAnswerable(ctx, opts)
	if err != nil {
		return KnowledgeOntologyTryResult{}, err
	}
	out := KnowledgeOntologyTryResult{Coverage: coverage}
	if !coverage.Covered {
		return out, nil
	}
	answer, err := store.OntologyAsk(ctx, opts)
	if err != nil {
		return KnowledgeOntologyTryResult{}, err
	}
	out.Answer = &answer
	return out, nil
}

// KnowledgeUpdateOntologyTerm saves human text and re-embeds the term.
func (a *App) KnowledgeUpdateOntologyTerm(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.UpdateOntologyTerm(ctx, a.ontologyReadOptions(req), knowledge.OntologyTermEdit{
		TermID:      req.TermID,
		Name:        req.Name,
		Description: req.Description,
		Synonyms:    req.Synonyms,
	})
}

// KnowledgeConfirmOntologyTerm moves a visible term to confirmed.
func (a *App) KnowledgeConfirmOntologyTerm(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.ConfirmOntologyTerm(ctx, a.ontologyReadOptions(req), req.TermID)
}

// KnowledgeRejectOntologyTerm deletes a local term and writes a suppression.
// A synced term records the rejection as an overlay and leaves the baseline.
func (a *App) KnowledgeRejectOntologyTerm(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.RejectOntologyTerm(ctx, a.ontologyReadOptions(req), req.TermID)
}

// KnowledgeDiscardOntologyOverlay drops a subscriber's unpublished notes for
// one synced term. The Hub baseline stays in place.
func (a *App) KnowledgeDiscardOntologyOverlay(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.DiscardOntologyOverlay(ctx, a.ontologyReadOptions(req), req.TermID)
}

// KnowledgeConfirmOntologyMetric is the only binding that confirms a metric.
func (a *App) KnowledgeConfirmOntologyMetric(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.ConfirmOntologyMetric(ctx, a.ontologyReadOptions(req), req.MetricID)
}

// KnowledgeRejectOntologyMetric suppresses a metric expression.
func (a *App) KnowledgeRejectOntologyMetric(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.RejectOntologyMetric(ctx, a.ontologyReadOptions(req), req.MetricID)
}

// KnowledgeRejectOntologyJoin suppresses a join pair.
func (a *App) KnowledgeRejectOntologyJoin(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.RejectOntologyJoin(ctx, a.ontologyReadOptions(req), req.JoinID)
}

// KnowledgeRecompileOntology queues a compile for the visible spreadsheets.
func (a *App) KnowledgeRecompileOntology(req KnowledgeOntologyRequest) error {
	store, ctx, err := a.openOntologyStore()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.RecompileOntology(ctx, a.ontologyReadOptions(req))
}
