package knowledge

import (
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

const (
	SourceKindURL              = "url"
	SourceKindHTML             = "html"
	SourceKindDOCX             = "docx"
	SourceKindDOC              = "doc"
	SourceKindPDF              = "pdf"
	SourceKindPPTX             = "pptx"
	SourceKindPPT              = "ppt"
	SourceKindXLSX             = "xlsx"
	SourceKindXLS              = "xls"
	SourceKindCSV              = "csv"
	SourceKindMarkdown         = "markdown"
	SourceKindText             = "text"
	SourceKindImage            = "image"
	SourceKindConversation     = "conversation"
	SourceKindWorkflowArtifact = "workflow_artifact"

	StatusPending   = "pending"
	StatusParsed    = "parsed"
	StatusDistilled = "distilled"
	StatusFailed    = "failed"
	StatusStale     = "stale"
	StatusDisabled  = "disabled"

	ImportStatusScanned = "scanned"
	ImportStatusQueued  = "queued"
	ImportStatusRunning = "running"
	// ImportStatusIndexing means file ingest finished and background post-work
	// (topic linking + node embeddings) is still running.
	ImportStatusIndexing  = "indexing"
	ImportStatusCompleted = "completed"
	ImportStatusFailed    = "failed"
	ImportStatusCancelled = "cancelled"

	ItemStatusQueued           = "queued"
	ItemStatusImported         = "imported"
	ItemStatusSkippedDuplicate = "skipped_duplicate"
	ItemStatusSkippedTooLarge  = "skipped_too_large"
	ItemStatusSkippedHidden    = "skipped_hidden"
	ItemStatusSkippedType      = "skipped_unsupported_type"
	ItemStatusSkippedSymlink   = "skipped_symlink"
	ItemStatusSkippedExcluded  = "skipped_excluded"
	ItemStatusFailed           = "failed"

	SaveScopeSession   = "session"
	SaveScopeProject   = "project"
	SaveScopePersonal  = "personal"
	SaveScopeLocalOnly = "local_only"
)

const DefaultMaxFileBytes int64 = 100 * 1024 * 1024

// DefaultMaxUploadBytes is the HTTP ingest cap when
// MACLAW_KNOWLEDGE_MAX_FILE_SIZE is unset. Directory scans use
// DefaultMaxFileBytes instead. Hub online-help uploads share this cap so a
// help PDF is not rejected before MaClawSrv's importer sees it.
const DefaultMaxUploadBytes int64 = 50 << 20

var DefaultIncludeExts = []string{".docx", ".pdf", ".ppt", ".pptx", ".xlsx", ".csv", ".md", ".txt", ".doc", ".xls"}

// ImageIncludeExts are image file extensions supported for knowledge import.
// These are NOT in DefaultIncludeExts — they are only included when the user
// explicitly enables "include images" (knowledge_include_images config or --include-images flag).
var ImageIncludeExts = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp"}

// DocumentNode type constants for image nodes.
const (
	NodeTypeImage = "image" // image node extracted from document or imported standalone
)

// DocumentNode metadata keys for image nodes.
const (
	// MetaImageAssetPath is a deprecated, pre-managed-assets key. New imports
	// deliberately do not persist it because it could be an absolute host path.
	// Use MetaImageAssetID for all lookup and display flows.
	MetaImageAssetPath = "image_asset_path"
	MetaImageAssetID   = "image_asset_id"  // stable asset identifier, safe to expose to clients
	MetaImageWidth     = "image_width"     // pixel width
	MetaImageHeight    = "image_height"    // pixel height
	MetaImageFormat    = "image_format"    // "png", "jpeg", "gif", "bmp", "webp"
	MetaImageOCRText   = "ocr_text"        // OCR-extracted text from image
	MetaImageRefSource = "ref_source_id"   // source ID of the document referencing this image
	MetaImageRefNode   = "ref_node_id"     // node ID of the paragraph referencing this image
	MetaImageIsVector  = "image_is_vector" // "true" for EMF/WMF/SVG (skip OCR)
	MetaImageAltText   = "image_alt_text"  // alt text from markdown/html/ooxml
)

// SaveStatusCreated indicates the source was newly created.
const SaveStatusCreated = "created"

// SaveStatusDuplicate indicates the source content already existed and was updated in place.
const SaveStatusDuplicate = "duplicate"

// Source is a persisted original knowledge input: a URL, uploaded file,
// imported local file, or derived conversation/workflow artifact.
type Source struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	URI          string    `json:"uri"`
	CanonicalURI string    `json:"canonical_uri,omitempty"`
	Title        string    `json:"title,omitempty"`
	Author       string    `json:"author,omitempty"`
	SiteName     string    `json:"site_name,omitempty"`
	PublishedAt  time.Time `json:"published_at,omitempty"`
	FetchedAt    time.Time `json:"fetched_at"`
	ContentHash  string    `json:"content_hash"`
	OwnerID      string    `json:"owner_id,omitempty"`
	TenantID     string    `json:"tenant_id,omitempty"`
	ProjectPath  string    `json:"project_path,omitempty"`
	TopicHint    string    `json:"topic_hint,omitempty"`
	SourceTrust  float64   `json:"source_trust,omitempty"`
	BatchID      string    `json:"batch_id,omitempty"`
	RelativePath string    `json:"relative_path,omitempty"`
	Status       string    `json:"status"`
	ErrorMessage string    `json:"error_message,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	NodeCount    int       `json:"node_count,omitempty"`
	CardCount    int       `json:"card_count,omitempty"`
	FactCount    int       `json:"fact_count,omitempty"`
	Labels       []string  `json:"labels,omitempty"`
	// MachineID is the computer this source came from. The person may have
	// several computers, each with its own library and its own network, and
	// a note has to say which one it was written on. It is stored beside the
	// source row, not in it.
	MachineID string `json:"machine_id,omitempty"`
	// machineKnown says the caller knows which computer the note came
	// from, including when it knows there is none. It is transient (not
	// persisted): it decides whether the machine of this write is the
	// caller's answer or this store's own guess.
	machineKnown bool
	// SaveStatus is set by SaveText/SaveURL to indicate whether this was a new
	// creation ("created") or an update of an existing duplicate ("duplicate").
	// It is transient (not persisted) and only meaningful in the return value of save operations.
	SaveStatus string `json:"save_status,omitempty"`
}

type SourceVersion struct {
	ID           string    `json:"id"`
	SourceID     string    `json:"source_id"`
	Kind         string    `json:"kind,omitempty"`
	URI          string    `json:"uri,omitempty"`
	CanonicalURI string    `json:"canonical_uri,omitempty"`
	Title        string    `json:"title,omitempty"`
	ContentHash  string    `json:"content_hash,omitempty"`
	Status       string    `json:"status,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	FetchedAt    time.Time `json:"fetched_at,omitempty"`
	NodeCount    int       `json:"node_count,omitempty"`
	CardCount    int       `json:"card_count,omitempty"`
	FactCount    int       `json:"fact_count,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type SourceTimelineEvent struct {
	ID              string    `json:"id"`
	SourceID        string    `json:"source_id"`
	Kind            string    `json:"kind"`
	Action          string    `json:"action,omitempty"`
	Title           string    `json:"title,omitempty"`
	Detail          string    `json:"detail,omitempty"`
	Status          string    `json:"status,omitempty"`
	Relation        string    `json:"relation,omitempty"`
	RelatedSourceID string    `json:"related_source_id,omitempty"`
	Score           float64   `json:"score,omitempty"`
	Terms           []string  `json:"terms,omitempty"`
	Evidence        []string  `json:"evidence,omitempty"`
	VersionID       string    `json:"version_id,omitempty"`
	ContentHash     string    `json:"content_hash,omitempty"`
	NodeCount       int       `json:"node_count,omitempty"`
	CardCount       int       `json:"card_count,omitempty"`
	FactCount       int       `json:"fact_count,omitempty"`
	OccurredAt      time.Time `json:"occurred_at"`
}

type SourceTimelineResult struct {
	SourceID    string                `json:"source_id"`
	Source      Source                `json:"source"`
	Count       int                   `json:"count"`
	Limit       int                   `json:"limit"`
	Events      []SourceTimelineEvent `json:"events"`
	Notes       []string              `json:"notes,omitempty"`
	GeneratedAt time.Time             `json:"generated_at"`
}

type SourceDigestResult struct {
	SourceID      string                `json:"source_id"`
	Source        Source                `json:"source"`
	Title         string                `json:"title,omitempty"`
	Labels        []string              `json:"labels,omitempty"`
	Topics        []string              `json:"topics,omitempty"`
	Entities      []string              `json:"entities,omitempty"`
	Tags          []string              `json:"tags,omitempty"`
	NodeCount     int                   `json:"node_count"`
	CardCount     int                   `json:"card_count"`
	FactCount     int                   `json:"fact_count"`
	LinkCount     int                   `json:"link_count"`
	TimelineCount int                   `json:"timeline_count"`
	Nodes         []DocumentNode        `json:"nodes,omitempty"`
	Cards         []Card                `json:"cards,omitempty"`
	Facts         []Fact                `json:"facts,omitempty"`
	Links         []SourceLink          `json:"links,omitempty"`
	Timeline      []SourceTimelineEvent `json:"timeline,omitempty"`
	Notes         []string              `json:"notes,omitempty"`
	GeneratedAt   time.Time             `json:"generated_at"`
}

type SourceLabel struct {
	SourceID  string    `json:"source_id"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

type SourceLabelSummary struct {
	Label       string   `json:"label"`
	Count       int      `json:"count"`
	SourceIDs   []string `json:"source_ids,omitempty"`
	SourceNames []string `json:"source_names,omitempty"`
}

// DocumentNode is a structure-preserving parsed node from a Source.
type DocumentNode struct {
	ID         string            `json:"id"`
	SourceID   string            `json:"source_id"`
	ParentID   string            `json:"parent_id,omitempty"`
	Type       string            `json:"type"`
	Title      string            `json:"title,omitempty"`
	Text       string            `json:"text,omitempty"`
	Level      int               `json:"level,omitempty"`
	Page       int               `json:"page,omitempty"`
	SheetName  string            `json:"sheet_name,omitempty"`
	RowRange   string            `json:"row_range,omitempty"`
	ColRange   string            `json:"col_range,omitempty"`
	XPath      string            `json:"xpath,omitempty"`
	Offset     int               `json:"offset,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	TokenCount int               `json:"token_count,omitempty"`
}

// DocumentNodePreview is the bounded, display-only projection of a document
// node. It deliberately excludes arbitrary node metadata and limits text at
// the storage query boundary so a GUI preview cannot turn a few large indexed
// nodes into an unbounded IPC payload.
type DocumentNodePreview struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Title        string `json:"title,omitempty"`
	Text         string `json:"text,omitempty"`
	Page         int    `json:"page,omitempty"`
	SheetName    string `json:"sheet_name,omitempty"`
	Offset       int    `json:"offset,omitempty"`
	Extractor    string `json:"extractor,omitempty"`
	ImageAssetID string `json:"image_asset_id,omitempty"`
	Truncated    bool   `json:"truncated,omitempty"`
}

// KnowledgeTable represents one structured sheet/table imported from a source.
type KnowledgeTable struct {
	ID             string    `json:"id"`
	SourceID       string    `json:"source_id"`
	SheetName      string    `json:"sheet_name"`
	TableTitle     string    `json:"table_title,omitempty"`
	HeaderRowIndex int       `json:"header_row_index,omitempty"`
	RowCount       int       `json:"row_count,omitempty"`
	ColumnCount    int       `json:"column_count,omitempty"`
	SchemaJSON     string    `json:"schema_json,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// KnowledgeTableColumn stores a normalized spreadsheet column definition.
type KnowledgeTableColumn struct {
	ID             string    `json:"id"`
	TableID        string    `json:"table_id"`
	ColumnIndex    int       `json:"column_index"`
	ColumnName     string    `json:"column_name"`
	NormalizedName string    `json:"normalized_name"`
	ValueType      string    `json:"value_type"`
	AliasesJSON    string    `json:"aliases_json,omitempty"`
	StatsJSON      string    `json:"stats_json,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// KnowledgeTableRow is the primary recall unit for structured spreadsheet data.
type KnowledgeTableRow struct {
	ID             string    `json:"id"`
	TableID        string    `json:"table_id"`
	SourceID       string    `json:"source_id"`
	RowIndex       int       `json:"row_index"`
	PrimaryKeyText string    `json:"primary_key_text,omitempty"`
	RowText        string    `json:"row_text,omitempty"`
	RowJSON        string    `json:"row_json,omitempty"`
	Embedding      []float32 `json:"embedding,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// KnowledgeTableCell stores typed values for exact and range filtering.
type KnowledgeTableCell struct {
	ID                   string    `json:"id"`
	RowID                string    `json:"row_id"`
	TableID              string    `json:"table_id"`
	ColumnID             string    `json:"column_id"`
	ColumnName           string    `json:"column_name"`
	NormalizedColumnName string    `json:"normalized_column_name"`
	RawValue             string    `json:"raw_value,omitempty"`
	NormalizedValue      string    `json:"normalized_value,omitempty"`
	ValueType            string    `json:"value_type"`
	NumberValue          *float64  `json:"number_value,omitempty"`
	DateValue            string    `json:"date_value,omitempty"`
	BoolValue            *bool     `json:"bool_value,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// Card is the primary recall unit distilled from one or more nodes.
type Card struct {
	ID          string    `json:"id"`
	SourceID    string    `json:"source_id"`
	NodeID      string    `json:"node_id,omitempty"`
	Title       string    `json:"title,omitempty"`
	Claim       string    `json:"claim"`
	Summary     string    `json:"summary,omitempty"`
	Entities    []string  `json:"entities,omitempty"`
	Topics      []string  `json:"topics,omitempty"`
	Tags        []string  `json:"tags,omitempty"`
	Facts       []Fact    `json:"facts,omitempty"`
	ProjectPath string    `json:"project_path,omitempty"`
	OwnerID     string    `json:"owner_id,omitempty"`
	TenantID    string    `json:"tenant_id,omitempty"`
	ValidAt     time.Time `json:"valid_at,omitempty"`
	InvalidAt   time.Time `json:"invalid_at,omitempty"`
	Confidence  float64   `json:"confidence,omitempty"`
	Importance  float64   `json:"importance,omitempty"`
	SourceTrust float64   `json:"source_trust,omitempty"`
	Embedding   []float32 `json:"embedding,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Fact is an entity-relation fact grounded in a Card and Source.
type Fact struct {
	ID         string    `json:"id"`
	CardID     string    `json:"card_id"`
	SourceID   string    `json:"source_id"`
	Subject    string    `json:"subject"`
	Predicate  string    `json:"predicate"`
	Object     string    `json:"object"`
	Negated    bool      `json:"negated,omitempty"`
	ValidAt    time.Time `json:"valid_at,omitempty"`
	InvalidAt  time.Time `json:"invalid_at,omitempty"`
	Confidence float64   `json:"confidence,omitempty"`
}

type FactGraphNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
	Count int    `json:"count,omitempty"`
}

type FactGraphEdge struct {
	ID          string  `json:"id"`
	FactID      string  `json:"fact_id"`
	CardID      string  `json:"card_id,omitempty"`
	SourceID    string  `json:"source_id,omitempty"`
	Subject     string  `json:"subject"`
	Predicate   string  `json:"predicate"`
	Object      string  `json:"object"`
	SourceTitle string  `json:"source_title,omitempty"`
	Citation    string  `json:"citation,omitempty"`
	Confidence  float64 `json:"confidence,omitempty"`
}

type FactGraphResult struct {
	Query         string          `json:"query,omitempty"`
	Entity        string          `json:"entity,omitempty"`
	Predicate     string          `json:"predicate,omitempty"`
	Count         int             `json:"count"`
	Nodes         []FactGraphNode `json:"nodes,omitempty"`
	Edges         []FactGraphEdge `json:"edges,omitempty"`
	TopEntities   []FactGraphNode `json:"top_entities,omitempty"`
	TopPredicates []FactGraphNode `json:"top_predicates,omitempty"`
	Notes         []string        `json:"notes,omitempty"`
}

type FactIndexOptions struct {
	SearchOptions
	Kind string `json:"kind,omitempty"`
}

type FactIndexItem struct {
	Label       string   `json:"label"`
	Kind        string   `json:"kind"`
	Count       int      `json:"count"`
	SourceCount int      `json:"source_count,omitempty"`
	CardCount   int      `json:"card_count,omitempty"`
	Predicates  []string `json:"predicates,omitempty"`
	Examples    []string `json:"examples,omitempty"`
}

type FactIndexResult struct {
	Query string          `json:"query,omitempty"`
	Kind  string          `json:"kind,omitempty"`
	Count int             `json:"count"`
	Items []FactIndexItem `json:"items,omitempty"`
	Notes []string        `json:"notes,omitempty"`
}

type EntityProfileResult struct {
	Entity          string          `json:"entity"`
	Count           int             `json:"count"`
	Facts           []FactGraphEdge `json:"facts,omitempty"`
	RelatedEntities []FactIndexItem `json:"related_entities,omitempty"`
	Predicates      []FactIndexItem `json:"predicates,omitempty"`
	Citations       []Citation      `json:"citations,omitempty"`
	Notes           []string        `json:"notes,omitempty"`
}

type KnowledgeSuggestOptions struct {
	SearchOptions
	Kinds []string `json:"kinds,omitempty"`
}

type KnowledgeSuggestion struct {
	Label       string   `json:"label"`
	Kind        string   `json:"kind"`
	Count       int      `json:"count,omitempty"`
	SourceID    string   `json:"source_id,omitempty"`
	SourceKind  string   `json:"source_kind,omitempty"`
	Domain      string   `json:"domain,omitempty"`
	SourceLabel string   `json:"source_label,omitempty"`
	URI         string   `json:"uri,omitempty"`
	Examples    []string `json:"examples,omitempty"`
}

type KnowledgeSuggestResult struct {
	Query string                `json:"query,omitempty"`
	Count int                   `json:"count"`
	Items []KnowledgeSuggestion `json:"items,omitempty"`
	Notes []string              `json:"notes,omitempty"`
}

type DuplicateCardGroup struct {
	Key         string   `json:"key"`
	Claim       string   `json:"claim"`
	Count       int      `json:"count"`
	CardIDs     []string `json:"card_ids,omitempty"`
	SourceIDs   []string `json:"source_ids,omitempty"`
	Examples    []string `json:"examples,omitempty"`
	OwnerID     string   `json:"owner_id,omitempty"`
	TenantID    string   `json:"tenant_id,omitempty"`
	ProjectPath string   `json:"project_path,omitempty"`
}

type CardSuppression struct {
	CardID       string    `json:"card_id"`
	SourceID     string    `json:"source_id,omitempty"`
	Claim        string    `json:"claim,omitempty"`
	SourceTitle  string    `json:"source_title,omitempty"`
	RelativePath string    `json:"relative_path,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	CreatedAt    time.Time `json:"created_at,omitempty"`
}

type DuplicateCardSuppressionRequest struct {
	Key         string `json:"key"`
	KeepCardID  string `json:"keep_card_id,omitempty"`
	OwnerID     string `json:"owner_id,omitempty"`
	TenantID    string `json:"tenant_id,omitempty"`
	ProjectPath string `json:"project_path,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type CardSuppressionResult struct {
	Suppressed int               `json:"suppressed"`
	Restored   int               `json:"restored,omitempty"`
	KeptCardID string            `json:"kept_card_id,omitempty"`
	CardIDs    []string          `json:"card_ids,omitempty"`
	Items      []CardSuppression `json:"items,omitempty"`
}

type SensitiveFinding struct {
	Kind         string `json:"kind"`
	Severity     string `json:"severity"`
	SourceID     string `json:"source_id,omitempty"`
	SourceTitle  string `json:"source_title,omitempty"`
	RelativePath string `json:"relative_path,omitempty"`
	URI          string `json:"uri,omitempty"`
	NodeID       string `json:"node_id,omitempty"`
	CardID       string `json:"card_id,omitempty"`
	Field        string `json:"field,omitempty"`
	Redacted     string `json:"redacted,omitempty"`
	Snippet      string `json:"snippet,omitempty"`
}

type SensitiveScanResult struct {
	Count       int                `json:"count"`
	MaxSeverity string             `json:"max_severity,omitempty"`
	Findings    []SensitiveFinding `json:"findings,omitempty"`
}

type SensitiveIsolationResult struct {
	Scan      SensitiveScanResult      `json:"scan"`
	SourceIDs []string                 `json:"source_ids,omitempty"`
	Update    SourceStatusUpdateResult `json:"update"`
}

type SourceQualityItem struct {
	Source            Source   `json:"source"`
	Score             int      `json:"score"`
	Grade             string   `json:"grade"`
	Signals           []string `json:"signals,omitempty"`
	Actions           []string `json:"actions,omitempty"`
	SensitiveFindings int      `json:"sensitive_findings,omitempty"`
	DuplicateClaims   int      `json:"duplicate_claims,omitempty"`
}

type SourceQualityReport struct {
	Count        int                 `json:"count"`
	AverageScore float64             `json:"average_score,omitempty"`
	Grades       map[string]int      `json:"grades,omitempty"`
	Signals      map[string]int      `json:"signals,omitempty"`
	Actions      map[string]int      `json:"actions,omitempty"`
	Items        []SourceQualityItem `json:"items,omitempty"`
	Notes        []string            `json:"notes,omitempty"`
}

type SourceQualityMaintenanceAction struct {
	Kind        string                 `json:"kind"`
	Title       string                 `json:"title,omitempty"`
	Description string                 `json:"description,omitempty"`
	Severity    string                 `json:"severity,omitempty"`
	Count       int                    `json:"count"`
	SourceIDs   []string               `json:"source_ids,omitempty"`
	Signals     []string               `json:"signals,omitempty"`
	Tool        string                 `json:"tool,omitempty"`
	Args        map[string]interface{} `json:"args,omitempty"`
}

type SourceQualityMaintenancePlan struct {
	Quality SourceQualityReport              `json:"quality"`
	Count   int                              `json:"count"`
	Actions []SourceQualityMaintenanceAction `json:"actions,omitempty"`
	Notes   []string                         `json:"notes,omitempty"`
}

type SourceQualityMaintenancePolicy struct {
	Name                      string   `json:"name"`
	Title                     string   `json:"title,omitempty"`
	Description               string   `json:"description,omitempty"`
	Actions                   []string `json:"actions,omitempty"`
	DefaultDryRun             bool     `json:"default_dry_run,omitempty"`
	DistillMode               string   `json:"distill_mode,omitempty"`
	MaxSourcesPerAction       int      `json:"max_sources_per_action,omitempty"`
	AllowSensitiveDisable     bool     `json:"allow_sensitive_disable,omitempty"`
	AllowDuplicateSuppression bool     `json:"allow_duplicate_suppression,omitempty"`
	QueryRequiresLLM          bool     `json:"query_requires_llm"`
	MayUseLLMForStructuring   bool     `json:"may_use_llm_for_structuring,omitempty"`
	RequiresExplicitWrite     bool     `json:"requires_explicit_write,omitempty"`
	RequiresExplicitSensitive bool     `json:"requires_explicit_sensitive,omitempty"`
	RequiresExplicitDuplicate bool     `json:"requires_explicit_duplicate,omitempty"`
	Notes                     []string `json:"notes,omitempty"`
}

type SourceQualityMaintenanceExecuteRequest struct {
	Filter                    ListSourcesOptions `json:"filter,omitempty"`
	Policy                    string             `json:"policy,omitempty"`
	Actions                   []string           `json:"actions,omitempty"`
	DryRun                    bool               `json:"dry_run,omitempty"`
	DistillMode               string             `json:"distill_mode,omitempty"`
	MaxSourcesPerAction       int                `json:"max_sources_per_action,omitempty"`
	AllowSensitiveDisable     bool               `json:"allow_sensitive_disable,omitempty"`
	AllowDuplicateSuppression bool               `json:"allow_duplicate_suppression,omitempty"`
}

type SourceQualityMaintenanceActionResult struct {
	Kind      string      `json:"kind"`
	Requested int         `json:"requested"`
	Updated   int         `json:"updated,omitempty"`
	Failed    int         `json:"failed,omitempty"`
	Skipped   int         `json:"skipped,omitempty"`
	DryRun    bool        `json:"dry_run,omitempty"`
	SourceIDs []string    `json:"source_ids,omitempty"`
	Result    interface{} `json:"result,omitempty"`
	Warnings  []string    `json:"warnings,omitempty"`
	Error     string      `json:"error,omitempty"`
}

type SourceQualityMaintenanceExecuteResult struct {
	Plan     SourceQualityMaintenancePlan           `json:"plan"`
	DryRun   bool                                   `json:"dry_run,omitempty"`
	Count    int                                    `json:"count"`
	Results  []SourceQualityMaintenanceActionResult `json:"results,omitempty"`
	Warnings []string                               `json:"warnings,omitempty"`
	Notes    []string                               `json:"notes,omitempty"`
}

// ImportBatch tracks one directory import operation.
type ImportBatch struct {
	ID           string    `json:"id"`
	RootPath     string    `json:"root_path"`
	OwnerID      string    `json:"owner_id,omitempty"`
	TenantID     string    `json:"tenant_id,omitempty"`
	ProjectPath  string    `json:"project_path,omitempty"`
	TopicHint    string    `json:"topic_hint,omitempty"`
	Recursive    bool      `json:"recursive"`
	IncludeExts  []string  `json:"include_exts,omitempty"`
	ExcludeGlobs []string  `json:"exclude_globs,omitempty"`
	MaxFileBytes int64     `json:"max_file_bytes,omitempty"`
	Status       string    `json:"status"`
	TotalFiles   int       `json:"total_files"`
	QueuedFiles  int       `json:"queued_files"`
	Imported     int       `json:"imported_files"`
	Skipped      int       `json:"skipped_files"`
	Failed       int       `json:"failed_files"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type ListImportBatchesOptions struct {
	OwnerID  string `json:"owner_id,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}

type ImportBatchPage struct {
	Batches []ImportBatch `json:"batches"`
	Total   int           `json:"total"`
	Limit   int           `json:"limit"`
	Offset  int           `json:"offset"`
}

// ImportItem tracks one file within an import batch.
type ImportItem struct {
	ID           string    `json:"id"`
	BatchID      string    `json:"batch_id"`
	SourceID     string    `json:"source_id,omitempty"`
	FilePath     string    `json:"file_path"`
	RelativePath string    `json:"relative_path,omitempty"`
	FileHash     string    `json:"file_hash,omitempty"`
	FileSize     int64     `json:"file_size"`
	Kind         string    `json:"kind,omitempty"`
	Status       string    `json:"status"`
	ErrorMessage string    `json:"error_message,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type DirectoryImportRequest struct {
	RootPath     string   `json:"root_path"`
	OwnerID      string   `json:"owner_id,omitempty"`
	TenantID     string   `json:"tenant_id,omitempty"`
	ProjectPath  string   `json:"project_path,omitempty"`
	TopicHint    string   `json:"topic_hint,omitempty"`
	SaveScope    string   `json:"save_scope,omitempty"`
	DistillMode  string   `json:"distill_mode,omitempty"`
	Labels       []string `json:"labels,omitempty"`
	AutoLabels   bool     `json:"auto_labels,omitempty"`
	Recursive    bool     `json:"recursive"`
	IncludeExts  []string `json:"include_exts,omitempty"`
	ExcludeGlobs []string `json:"exclude_globs,omitempty"`
	MaxFileBytes int64    `json:"max_file_bytes,omitempty"`
	DryRun       bool     `json:"dry_run,omitempty"`
	// OfficeReadConfig is a trusted, request-scoped host policy. It is kept out
	// of JSON so callers cannot select parser rollout behavior through public
	// import payloads. A nil value preserves the desktop provider behavior.
	OfficeReadConfig *agent.OfficeReadConfig `json:"-"`
}

// ImportFailedItem is a compact failed-file summary for progress/finish events.
// Cap list size at the producer (importScannedItems) to avoid large payloads.
type ImportFailedItem struct {
	FilePath string `json:"file_path"`
	Error    string `json:"error"`
}

type DirectoryImportResult struct {
	BatchID        string             `json:"batch_id,omitempty"`
	Status         string             `json:"status"`
	RootPath       string             `json:"root_path"`
	TotalFiles     int                `json:"total_files"`
	QueuedFiles    int                `json:"queued_files"`
	DuplicateFiles int                `json:"duplicate_files"`
	SkippedFiles   int                `json:"skipped_files"`
	ImportedFiles  int                `json:"imported_files"`
	FailedFiles    int                `json:"failed_files"`
	ProcessedFiles int                `json:"processed_files,omitempty"`
	CurrentFile    string             `json:"current_file,omitempty"`
	CurrentStep    string             `json:"current_step,omitempty"`     // e.g. "parsing", "indexing", "distilling"
	StepProgress   int                `json:"step_progress,omitempty"`    // 0-100 within current file
	TotalSteps     int                `json:"total_steps,omitempty"`      // total steps for current file (e.g. 5)
	CurrentStepNum int                `json:"current_step_num,omitempty"` // which step (1-based)
	EstimatedBytes int64              `json:"estimated_bytes"`
	Warnings       []string           `json:"warnings,omitempty"`
	Items          []ImportItem       `json:"items,omitempty"`
	FailedItems    []ImportFailedItem `json:"failed_items,omitempty"`     // up to 20 failure details
	LastItemPath   string             `json:"last_item_path,omitempty"`   // just-finished file (relative when available)
	LastItemStatus string             `json:"last_item_status,omitempty"` // "imported" | "skipped" | "failed"
	LastItemReason string             `json:"last_item_reason,omitempty"` // skip/fail reason
	ExtCounts      map[string]int     `json:"ext_counts,omitempty"`       // extension histogram from scan/precheck
}

type ImportRetryRequest struct {
	BatchID        string   `json:"batch_id"`
	ItemIDs        []string `json:"item_ids,omitempty"`
	Statuses       []string `json:"statuses,omitempty"`
	IncludeSkipped bool     `json:"include_skipped,omitempty"`
	IncludeExts    []string `json:"include_exts,omitempty"`
	MaxFileBytes   int64    `json:"max_file_bytes,omitempty"`
	TopicHint      string   `json:"topic_hint,omitempty"`
	DistillMode    string   `json:"distill_mode,omitempty"`
	// OfficeReadConfig is injected only by a trusted host when retrying a
	// request-scoped import. It is deliberately excluded from public JSON.
	OfficeReadConfig *agent.OfficeReadConfig `json:"-"`
}

type ImportBatchDeleteRequest struct {
	BatchID  string `json:"batch_id"`
	OwnerID  string `json:"owner_id,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
}

type ImportBatchDeleteResult struct {
	BatchID        string `json:"batch_id"`
	DeletedSources int    `json:"deleted_sources"`
	DeletedBatches int    `json:"deleted_batches"`
}

type ListSourcesOptions struct {
	OwnerID string `json:"owner_id,omitempty"`
	// IncludeEmptyOwner also matches sources whose owner_id is empty. Zero
	// value keeps the existing exact-owner filter.
	IncludeEmptyOwner bool `json:"-"`
	// OwnerLineage also matches owner_id values that start with OwnerID and a
	// colon. Zero value keeps an exact owner_id match.
	OwnerLineage bool `json:"-"`
	// UseMembership filters by knowledge_memberships. IncludeEmptyOwner is
	// ignored on that path. Zero value keeps the owner_id and project_path filters.
	UseMembership   bool     `json:"-"`
	TenantID        string   `json:"tenant_id,omitempty"`
	BatchID         string   `json:"batch_id,omitempty"`
	SearchScope     string   `json:"search_scope,omitempty"`
	ProjectPath     string   `json:"project_path,omitempty"`
	SourceIDs       []string `json:"source_ids,omitempty"`
	SourceID        string   `json:"source_id,omitempty"`
	Status          string   `json:"status,omitempty"`
	IncludeDisabled bool     `json:"include_disabled,omitempty"`
	Kind            string   `json:"kind,omitempty"`
	SourceKinds     []string `json:"source_kinds,omitempty"`
	Domain          string   `json:"domain,omitempty"`
	Label           string   `json:"label,omitempty"`
	Labels          []string `json:"labels,omitempty"`
	Query           string   `json:"query,omitempty"`
	CoverageFilter  string   `json:"coverage_filter,omitempty"`
	QualityGrade    string   `json:"quality_grade,omitempty"`
	QualityGrades   []string `json:"quality_grades,omitempty"`
	MinQualityScore int      `json:"min_quality_score,omitempty"`
	MaxQualityScore int      `json:"max_quality_score,omitempty"`
	Limit           int      `json:"limit,omitempty"`
	// Offset skips the first N matching rows (ORDER BY updated_at DESC). Used for admin pagination.
	Offset int `json:"offset,omitempty"`
}

type URLSaveRequest struct {
	URL         string   `json:"url"`
	OwnerID     string   `json:"owner_id,omitempty"`
	TenantID    string   `json:"tenant_id,omitempty"`
	ProjectPath string   `json:"project_path,omitempty"`
	TopicHint   string   `json:"topic_hint,omitempty"`
	SaveScope   string   `json:"save_scope,omitempty"`
	DistillMode string   `json:"distill_mode,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	AutoLabels  bool     `json:"auto_labels,omitempty"`
	MaxBytes    int64    `json:"max_bytes,omitempty"`
	TimeoutSec  int      `json:"timeout_sec,omitempty"`
	BatchID     string   `json:"batch_id,omitempty"`
	// MachineID is the computer the content came from. The person may have
	// several computers, each with its own library and its own network, and
	// a note has to keep the identity of the machine it was written on.
	MachineID string `json:"machine_id,omitempty"`
	// MachineKnown says the request knows which computer the content came
	// from. True makes MachineID the answer of the content itself: it is
	// kept as it is (even when it is empty, which says the origin is
	// unknown), and it replaces a computer that is already on record. False
	// leaves the question to the store, and the store's own computer never
	// replaces a computer that is already on record.
	MachineKnown bool `json:"machine_known,omitempty"`

	// PrefetchedHTML allows callers (e.g. deep crawl) to supply already-fetched HTML content.
	// When non-empty, SaveURL skips the HTTP fetch and uses this content directly.
	// The URL field is still required for metadata (canonical URI, domain, title extraction).
	PrefetchedHTML string `json:"-"`
}

type URLBatchSaveRequest struct {
	URLs        []string `json:"urls"`
	OwnerID     string   `json:"owner_id,omitempty"`
	TenantID    string   `json:"tenant_id,omitempty"`
	ProjectPath string   `json:"project_path,omitempty"`
	TopicHint   string   `json:"topic_hint,omitempty"`
	SaveScope   string   `json:"save_scope,omitempty"`
	DistillMode string   `json:"distill_mode,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	AutoLabels  bool     `json:"auto_labels,omitempty"`
	MaxBytes    int64    `json:"max_bytes,omitempty"`
	TimeoutSec  int      `json:"timeout_sec,omitempty"`
}

type URLDiscoveryRequest struct {
	Text           string `json:"text"`
	BaseURL        string `json:"base_url,omitempty"`
	SameDomainOnly bool   `json:"same_domain_only,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

type URLDiscoveryItem struct {
	URL    string             `json:"url"`
	Host   string             `json:"host,omitempty"`
	Status URLDiscoveryStatus `json:"status"`
	Reason string             `json:"reason,omitempty"`
}

type URLDiscoveryResult struct {
	Requested  int                `json:"requested"`
	Candidates int                `json:"candidates"`
	Rejected   int                `json:"rejected"`
	Skipped    int                `json:"skipped"`
	Items      []URLDiscoveryItem `json:"items,omitempty"`
	URLs       []string           `json:"urls,omitempty"`
}

type URLBatchSaveItem struct {
	URL      string             `json:"url"`
	SourceID string             `json:"source_id,omitempty"`
	Title    string             `json:"title,omitempty"`
	Status   URLBatchSaveStatus `json:"status"`
	Error    string             `json:"error,omitempty"`
}

type URLBatchSaveResult struct {
	Requested  int                `json:"requested"`
	Saved      int                `json:"saved"`
	Duplicates int                `json:"duplicates"`
	Failed     int                `json:"failed"`
	Skipped    int                `json:"skipped"`
	Items      []URLBatchSaveItem `json:"items,omitempty"`
	Sources    []Source           `json:"sources,omitempty"`
}

type URLDomainPolicy struct {
	Domain    string    `json:"domain"`
	Action    string    `json:"action"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type URLDomainPolicyUpdateRequest struct {
	AllowDomains []string `json:"allow_domains,omitempty"`
	BlockDomains []string `json:"block_domains,omitempty"`
	Replace      bool     `json:"replace,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

type URLDomainPolicyUpdateResult struct {
	Policies []URLDomainPolicy `json:"policies,omitempty"`
	Updated  int               `json:"updated"`
	Deleted  int               `json:"deleted,omitempty"`
}

type URLDomainPolicyCheck struct {
	URL           string           `json:"url,omitempty"`
	Host          string           `json:"host,omitempty"`
	Allowed       bool             `json:"allowed"`
	Reason        string           `json:"reason,omitempty"`
	MatchedPolicy *URLDomainPolicy `json:"matched_policy,omitempty"`
}

type TextSaveRequest struct {
	Text        string   `json:"text"`
	Title       string   `json:"title,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	OwnerID     string   `json:"owner_id,omitempty"`
	TenantID    string   `json:"tenant_id,omitempty"`
	ProjectPath string   `json:"project_path,omitempty"`
	TopicHint   string   `json:"topic_hint,omitempty"`
	SaveScope   string   `json:"save_scope,omitempty"`
	DistillMode string   `json:"distill_mode,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	AutoLabels  bool     `json:"auto_labels,omitempty"`
	BatchID     string   `json:"batch_id,omitempty"`
	// ForceID keeps a stable source id after delete+reindex (e.g. coding experience update).
	// When set, content-hash dedup remapping to a different id is skipped.
	ForceID string `json:"force_id,omitempty"`
	// ForceCreatedAt preserves original created_at when ForceID is used.
	ForceCreatedAt time.Time `json:"force_created_at,omitempty"`
	// MachineID is the computer the content came from. Empty means the
	// computer this store belongs to.
	MachineID string `json:"machine_id,omitempty"`
	// MachineKnown says the request knows which computer the content came
	// from. True makes MachineID the answer of the content itself: it is
	// kept as it is (even when it is empty, which says the origin is
	// unknown), and it replaces a computer that is already on record. False
	// leaves the question to the store, and the store's own computer never
	// replaces a computer that is already on record.
	MachineKnown bool `json:"machine_known,omitempty"`
}

type SourceUpdateRequest struct {
	ID          string   `json:"id"`
	Title       string   `json:"title,omitempty"`
	TopicHint   string   `json:"topic_hint,omitempty"`
	SourceTrust float64  `json:"source_trust,omitempty"`
	Labels      []string `json:"labels,omitempty"`
}

type SourceLabelUpdateRequest struct {
	SourceIDs     []string           `json:"source_ids,omitempty"`
	Filter        ListSourcesOptions `json:"filter,omitempty"`
	AddLabels     []string           `json:"add_labels,omitempty"`
	RemoveLabels  []string           `json:"remove_labels,omitempty"`
	ReplaceLabels []string           `json:"replace_labels,omitempty"`
	RenameFrom    string             `json:"rename_from,omitempty"`
	RenameTo      string             `json:"rename_to,omitempty"`
	ClearLabels   bool               `json:"clear_labels,omitempty"`
	DryRun        bool               `json:"dry_run,omitempty"`
	Limit         int                `json:"limit,omitempty"`
}

type SourceAutoLabelBackfillRequest struct {
	SourceIDs []string           `json:"source_ids,omitempty"`
	Filter    ListSourcesOptions `json:"filter,omitempty"`
	DryRun    bool               `json:"dry_run,omitempty"`
	Limit     int                `json:"limit,omitempty"`
}

type SourceLabelUpdateResult struct {
	Requested    int                     `json:"requested"`
	Updated      int                     `json:"updated"`
	Failed       int                     `json:"failed"`
	DryRun       bool                    `json:"dry_run,omitempty"`
	Mode         string                  `json:"mode,omitempty"`
	SourceIDs    []string                `json:"source_ids,omitempty"`
	Sources      []Source                `json:"sources,omitempty"`
	LabelChanges []SourceLabelChange     `json:"label_changes,omitempty"`
	Failures     []SourceLabelUpdateFail `json:"failures,omitempty"`
}

type SourceLabelChange struct {
	SourceID string   `json:"source_id"`
	Before   []string `json:"before,omitempty"`
	After    []string `json:"after,omitempty"`
}

type SourceLabelUpdateFail struct {
	SourceID string `json:"source_id"`
	Error    string `json:"error"`
}

type SearchOptions struct {
	Query   string `json:"query"`
	OwnerID string `json:"owner_id,omitempty"`
	// OwnerLineage also matches owner_id values that start with OwnerID and a
	// colon. IncludeEmptyOwner also matches a blank owner_id. Both default off
	// so an OwnerID stays an exact match.
	OwnerLineage      bool `json:"-"`
	IncludeEmptyOwner bool `json:"-"`
	// UseMembership filters by knowledge_memberships. IncludeEmptyOwner is
	// ignored on that path. Zero value keeps the owner_id and project_path filters.
	UseMembership   bool     `json:"-"`
	TenantID        string   `json:"tenant_id,omitempty"`
	ProjectPath     string   `json:"project_path,omitempty"`
	SearchScope     string   `json:"search_scope,omitempty"`
	TopicHint       string   `json:"topic_hint,omitempty"`
	ContextTerms    []string `json:"context_terms,omitempty"`
	ResultTypes     []string `json:"result_types,omitempty"`
	SourceKinds     []string `json:"source_kinds,omitempty"`
	SourceIDs       []string `json:"source_ids,omitempty"`
	SourceID        string   `json:"source_id,omitempty"`
	Labels          []string `json:"labels,omitempty"`
	CollectionIDs   []string `json:"collection_ids,omitempty"`
	Domain          string   `json:"domain,omitempty"`
	Entity          string   `json:"entity,omitempty"`
	Predicate       string   `json:"predicate,omitempty"`
	Limit           int      `json:"limit,omitempty"`
	IncludeDisabled bool     `json:"include_disabled,omitempty"`
	// PreferEmbedding forces the hybrid embedding path even when FTS already
	// returned medium-confidence hits. Auto-recall leaves this false so Search
	// still runs embedding when FTS is empty or best FTS score < 2.0.
	PreferEmbedding bool `json:"prefer_embedding,omitempty"`
	// Retrieval selects the indexed route. Empty and "auto" keep the heuristic
	// above. "fts" stays lexical, "vector" returns only embedding hits, and
	// "hybrid" always fuses both when an embedder is attached. A composite or
	// unknown name still suppresses embedding on every route.
	Retrieval string `json:"retrieval,omitempty"`
	// rawFTSQuery, when set, replaces the FTS5 MATCH expression derived from
	// Query. It is package-private so only internal recall paths (for example
	// the coding experience OR fallback) can provide an expression built with
	// the segmentation contract. Query still drives embedding and reranking.
	rawFTSQuery string
}

// ImageSearchOptions limits a knowledge query to image evidence. Results are
// retrieved from the text indexed for each image (OCR, vision caption, filename
// and surrounding document context), then returned as image nodes that can be
// resolved through SearchResult.Media by the delivery layer.
//
// It deliberately embeds SearchOptions so image search shares the same tenant,
// source, label, and semantic-ranking filters as normal knowledge retrieval.
// A query image is not accepted here: image-to-image retrieval requires a
// shared multimodal embedding model and is intentionally not simulated by text
// metadata matching.
type ImageSearchOptions struct {
	SearchOptions
}

type NumberRange struct {
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
}

type DateRange struct {
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
}

type StructuredSearchOptions struct {
	Query             string                 `json:"query,omitempty"`
	OwnerID           string                 `json:"owner_id,omitempty"`
	OwnerLineage      bool                   `json:"-"`
	IncludeEmptyOwner bool                   `json:"-"`
	UseMembership     bool                   `json:"-"`
	TenantID          string                 `json:"tenant_id,omitempty"`
	ProjectPath       string                 `json:"project_path,omitempty"`
	SearchScope       string                 `json:"search_scope,omitempty"`
	SourceIDs         []string               `json:"source_ids,omitempty"`
	SourceID          string                 `json:"source_id,omitempty"`
	SourceKinds       []string               `json:"source_kinds,omitempty"`
	Labels            []string               `json:"labels,omitempty"`
	Domain            string                 `json:"domain,omitempty"`
	SheetNames        []string               `json:"sheet_names,omitempty"`
	ColumnEquals      map[string]string      `json:"column_equals,omitempty"`
	ColumnContains    map[string]string      `json:"column_contains,omitempty"`
	NumberRanges      map[string]NumberRange `json:"number_ranges,omitempty"`
	DateRanges        map[string]DateRange   `json:"date_ranges,omitempty"`
	Limit             int                    `json:"limit,omitempty"`
	IncludeDisabled   bool                   `json:"include_disabled,omitempty"`
}

type StructuredCatalogOptions struct {
	OwnerID           string   `json:"owner_id,omitempty"`
	OwnerLineage      bool     `json:"-"`
	IncludeEmptyOwner bool     `json:"-"`
	UseMembership     bool     `json:"-"`
	TenantID          string   `json:"tenant_id,omitempty"`
	ProjectPath       string   `json:"project_path,omitempty"`
	SearchScope       string   `json:"search_scope,omitempty"`
	SourceIDs         []string `json:"source_ids,omitempty"`
	SourceID          string   `json:"source_id,omitempty"`
	SheetNames        []string `json:"sheet_names,omitempty"`
	Limit             int      `json:"limit,omitempty"`
	IncludeDisabled   bool     `json:"include_disabled,omitempty"`
}

type StructuredTableCatalog struct {
	ID          string                 `json:"id"`
	SourceID    string                 `json:"source_id"`
	SourceTitle string                 `json:"source_title,omitempty"`
	SourceKind  string                 `json:"source_kind,omitempty"`
	SheetName   string                 `json:"sheet_name"`
	TableTitle  string                 `json:"table_title,omitempty"`
	RowCount    int                    `json:"row_count"`
	ColumnCount int                    `json:"column_count"`
	Columns     []KnowledgeTableColumn `json:"columns,omitempty"`
}

type StructuredCatalogResult struct {
	Count  int                      `json:"count"`
	Tables []StructuredTableCatalog `json:"tables,omitempty"`
}

type SearchResult struct {
	Source Source `json:"source"`
	// LibraryID is set when the source belongs to an enterprise library.
	// Display adds [企业] from this field. Titles are not rewritten.
	LibraryID  string `json:"library_id,omitempty"`
	ResultType string `json:"result_type,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	// ParentNodeID, Language and Script are hydrated from the originating
	// document node. They keep chunked multilingual evidence inspectable by
	// clients without changing the original citation target.
	ParentNodeID string             `json:"parent_node_id,omitempty"`
	Language     string             `json:"language,omitempty"`
	Script       string             `json:"script,omitempty"`
	NodeTitle    string             `json:"node_title,omitempty"`
	NodeType     string             `json:"node_type,omitempty"`
	Page         int                `json:"page,omitempty"`
	SheetName    string             `json:"sheet_name,omitempty"`
	RowRange     string             `json:"row_range,omitempty"`
	ColRange     string             `json:"col_range,omitempty"`
	Citation     string             `json:"citation,omitempty"`
	CardID       string             `json:"card_id,omitempty"`
	CardTitle    string             `json:"card_title,omitempty"`
	FactID       string             `json:"fact_id,omitempty"`
	TableID      string             `json:"table_id,omitempty"`
	RowID        string             `json:"row_id,omitempty"`
	CellID       string             `json:"cell_id,omitempty"`
	RowIndex     int                `json:"row_index,omitempty"`
	ColumnName   string             `json:"column_name,omitempty"`
	Subject      string             `json:"subject,omitempty"`
	Predicate    string             `json:"predicate,omitempty"`
	Object       string             `json:"object,omitempty"`
	Claim        string             `json:"claim,omitempty"`
	Summary      string             `json:"summary,omitempty"`
	Snippet      string             `json:"snippet,omitempty"`
	Score        float64            `json:"score,omitempty"`
	Media        *SearchResultMedia `json:"media,omitempty"`
}

// SearchResultMedia is a display-safe reference to an image matched by a
// knowledge search. URLs are populated by the delivery layer; filesystem paths
// and image bytes must never be stored here.
type SearchResultMedia struct {
	AssetID      string `json:"asset_id"`
	ThumbnailURL string `json:"thumbnail_url,omitempty"`
	PreviewURL   string `json:"preview_url,omitempty"`
	OriginalURL  string `json:"original_url,omitempty"`
	Alt          string `json:"alt,omitempty"`
	Caption      string `json:"caption,omitempty"`
}

type TopicRelevanceSource struct {
	Source       Source   `json:"source"`
	Score        float64  `json:"score,omitempty"`
	MatchedTerms []string `json:"matched_terms,omitempty"`
	LabelMatches []string `json:"label_matches,omitempty"`
	SourceHits   int      `json:"source_hits,omitempty"`
	CardHits     int      `json:"card_hits,omitempty"`
	FactHits     int      `json:"fact_hits,omitempty"`
	NodeHits     int      `json:"node_hits,omitempty"`
}

type TopicRelevanceReport struct {
	TopicHint string                 `json:"topic_hint,omitempty"`
	Query     string                 `json:"query,omitempty"`
	Terms     []string               `json:"terms,omitempty"`
	Count     int                    `json:"count"`
	Sources   []TopicRelevanceSource `json:"sources,omitempty"`
	Notes     []string               `json:"notes,omitempty"`
}

type SourceLink struct {
	SourceID        string    `json:"source_id"`
	RelatedSourceID string    `json:"related_source_id"`
	Relation        string    `json:"relation"`
	Score           float64   `json:"score,omitempty"`
	Terms           []string  `json:"terms,omitempty"`
	Evidence        []string  `json:"evidence,omitempty"`
	Status          string    `json:"status,omitempty"`
	RelatedSource   Source    `json:"related_source,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type Collection struct {
	ID          string    `json:"id"`
	OwnerUser   string    `json:"owner_user"`
	Title       string    `json:"title"`
	Kind        string    `json:"kind"`
	FolderPath  string    `json:"folder_path,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	MemberCount int       `json:"member_count,omitempty"`
}

type CollectionMember struct {
	CollectionID string    `json:"collection_id"`
	SourceID     string    `json:"source_id"`
	AddedBy      string    `json:"added_by"`
	CreatedAt    time.Time `json:"created_at"`
	Source       Source    `json:"source,omitempty"`
}

type SourceCollectionRef struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Kind       string `json:"kind"`
	FolderPath string `json:"folder_path,omitempty"`
	SourceID   string `json:"source_id"`
}

type SourceTopicLinkBuildResult struct {
	SourceID   string       `json:"source_id"`
	Scanned    int          `json:"scanned"`
	Candidates int          `json:"candidates,omitempty"`
	Linked     int          `json:"linked"`
	Skipped    int          `json:"skipped,omitempty"`
	Links      []SourceLink `json:"links,omitempty"`
	Notes      []string     `json:"notes,omitempty"`
}

type SourceUnlinkResult struct {
	SourceID        string   `json:"source_id"`
	RelatedSourceID string   `json:"related_source_id"`
	Relation        string   `json:"relation"`
	Deleted         int      `json:"deleted"`
	Notes           []string `json:"notes,omitempty"`
}

type SourceLinkEvent struct {
	ID              string    `json:"id"`
	SourceID        string    `json:"source_id"`
	RelatedSourceID string    `json:"related_source_id"`
	Relation        string    `json:"relation"`
	Action          string    `json:"action"`
	Score           float64   `json:"score,omitempty"`
	Terms           []string  `json:"terms,omitempty"`
	Evidence        []string  `json:"evidence,omitempty"`
	Note            string    `json:"note,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type SourceGraphNode struct {
	ID           string   `json:"id"`
	Label        string   `json:"label,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	Status       string   `json:"status,omitempty"`
	TopicHint    string   `json:"topic_hint,omitempty"`
	ProjectPath  string   `json:"project_path,omitempty"`
	Labels       []string `json:"labels,omitempty"`
	NodeCount    int      `json:"node_count,omitempty"`
	CardCount    int      `json:"card_count,omitempty"`
	FactCount    int      `json:"fact_count,omitempty"`
	Degree       int      `json:"degree,omitempty"`
	ComponentID  int      `json:"component_id,omitempty"`
	SourceTrust  float64  `json:"source_trust,omitempty"`
	RelativePath string   `json:"relative_path,omitempty"`
	URI          string   `json:"uri,omitempty"`
}

type SourceGraphEdge struct {
	ID              string   `json:"id"`
	SourceID        string   `json:"source_id"`
	RelatedSourceID string   `json:"related_source_id"`
	Relation        string   `json:"relation"`
	Score           float64  `json:"score,omitempty"`
	Terms           []string `json:"terms,omitempty"`
	Evidence        []string `json:"evidence,omitempty"`
}

type SourceGraphComponent struct {
	ID            int      `json:"id"`
	Count         int      `json:"count"`
	EdgeCount     int      `json:"edge_count"`
	Density       float64  `json:"density,omitempty"`
	AverageDegree float64  `json:"average_degree,omitempty"`
	TopNodeIDs    []string `json:"top_node_ids,omitempty"`
	TopLabels     []string `json:"top_labels,omitempty"`
	Terms         []string `json:"terms,omitempty"`
	Isolated      bool     `json:"isolated,omitempty"`
}

type SourceGraphResult struct {
	Count                int                    `json:"count"`
	EdgeCount            int                    `json:"edge_count"`
	FocusSourceID        string                 `json:"focus_source_id,omitempty"`
	Depth                int                    `json:"depth,omitempty"`
	ComponentCount       int                    `json:"component_count,omitempty"`
	LargestComponentSize int                    `json:"largest_component_size,omitempty"`
	Density              float64                `json:"density,omitempty"`
	Nodes                []SourceGraphNode      `json:"nodes,omitempty"`
	Edges                []SourceGraphEdge      `json:"edges,omitempty"`
	Components           []SourceGraphComponent `json:"components,omitempty"`
	Isolates             []SourceGraphNode      `json:"isolates,omitempty"`
	Notes                []string               `json:"notes,omitempty"`
}

type SourcePathStep struct {
	FromSourceID string   `json:"from_source_id"`
	ToSourceID   string   `json:"to_source_id"`
	Relation     string   `json:"relation"`
	Score        float64  `json:"score,omitempty"`
	Terms        []string `json:"terms,omitempty"`
	Evidence     []string `json:"evidence,omitempty"`
}

type SourcePathResult struct {
	FromSourceID      string            `json:"from_source_id"`
	ToSourceID        string            `json:"to_source_id"`
	Found             bool              `json:"found"`
	HopCount          int               `json:"hop_count,omitempty"`
	MaxDepth          int               `json:"max_depth"`
	VisitedCount      int               `json:"visited_count,omitempty"`
	SearchedEdgeCount int               `json:"searched_edge_count,omitempty"`
	Truncated         bool              `json:"truncated,omitempty"`
	Nodes             []SourceGraphNode `json:"nodes,omitempty"`
	Steps             []SourcePathStep  `json:"steps,omitempty"`
	Notes             []string          `json:"notes,omitempty"`
}

type Citation struct {
	Label        string  `json:"label"`
	SourceID     string  `json:"source_id,omitempty"`
	SourceTitle  string  `json:"source_title,omitempty"`
	SourceKind   string  `json:"source_kind,omitempty"`
	URI          string  `json:"uri,omitempty"`
	RelativePath string  `json:"relative_path,omitempty"`
	ResultType   string  `json:"result_type,omitempty"`
	NodeID       string  `json:"node_id,omitempty"`
	CardID       string  `json:"card_id,omitempty"`
	FactID       string  `json:"fact_id,omitempty"`
	Page         int     `json:"page,omitempty"`
	SheetName    string  `json:"sheet_name,omitempty"`
	RowRange     string  `json:"row_range,omitempty"`
	ColRange     string  `json:"col_range,omitempty"`
	Snippet      string  `json:"snippet,omitempty"`
	Score        float64 `json:"score,omitempty"`
}

type ExplainResult struct {
	Query     string         `json:"query"`
	Count     int            `json:"count"`
	Results   []SearchResult `json:"results"`
	Citations []Citation     `json:"citations"`
	Notes     []string       `json:"notes,omitempty"`
}

type SearchFacetBucket struct {
	Label        string   `json:"label"`
	Kind         string   `json:"kind,omitempty"`
	Count        int      `json:"count"`
	SourceID     string   `json:"source_id,omitempty"`
	SourceKind   string   `json:"source_kind,omitempty"`
	Domain       string   `json:"domain,omitempty"`
	CollectionID string   `json:"collection_id,omitempty"`
	Examples     []string `json:"examples,omitempty"`
}

type SearchFacetsResult struct {
	Query       string              `json:"query"`
	Count       int                 `json:"count"`
	ResultTypes []SearchFacetBucket `json:"result_types,omitempty"`
	SourceKinds []SearchFacetBucket `json:"source_kinds,omitempty"`
	Domains     []SearchFacetBucket `json:"domains,omitempty"`
	Labels      []SearchFacetBucket `json:"labels,omitempty"`
	Collections []SearchFacetBucket `json:"collections,omitempty"`
	Sources     []SearchFacetBucket `json:"sources,omitempty"`
	Entities    []SearchFacetBucket `json:"entities,omitempty"`
	Predicates  []SearchFacetBucket `json:"predicates,omitempty"`
	Notes       []string            `json:"notes,omitempty"`
}

type ContextPackOptions struct {
	SearchOptions
	MaxItems int `json:"max_items,omitempty"`
	MaxChars int `json:"max_chars,omitempty"`
}

type ContextPackItem struct {
	Label      string  `json:"label"`
	ResultType string  `json:"result_type,omitempty"`
	Title      string  `json:"title,omitempty"`
	Text       string  `json:"text,omitempty"`
	SourceID   string  `json:"source_id,omitempty"`
	Citation   string  `json:"citation,omitempty"`
	Score      float64 `json:"score,omitempty"`
}

type ContextPackResult struct {
	Query          string `json:"query"`
	Count          int    `json:"count"`
	CharacterCount int    `json:"character_count"`
	// TokenCount is the deterministic local estimate for injected text. Context
	// packs use it as a hard budget boundary; CharacterCount remains for legacy
	// callers and UI display.
	TokenCount int               `json:"token_count"`
	Items      []ContextPackItem `json:"items"`
	Citations  []Citation        `json:"citations"`
	Notes      []string          `json:"notes,omitempty"`
}

type Stats struct {
	Sources             int              `json:"sources"`
	DocumentNodes       int              `json:"document_nodes"`
	Cards               int              `json:"cards"`
	Facts               int              `json:"facts"`
	SourceLinks         int              `json:"source_links,omitempty"`
	SourceLinkEvents    int              `json:"source_link_events,omitempty"`
	Batches             int              `json:"batches"`
	SourcesWithoutNodes int              `json:"sources_without_nodes,omitempty"`
	SourcesWithoutCards int              `json:"sources_without_cards,omitempty"`
	SourcesWithoutFacts int              `json:"sources_without_facts,omitempty"`
	SourcesRebuildCards int              `json:"sources_rebuild_cards,omitempty"`
	SourcesRebuildFacts int              `json:"sources_rebuild_facts,omitempty"`
	SourcesWithoutLinks int              `json:"sources_without_links,omitempty"`
	SourcesByKind       map[string]int   `json:"sources_by_kind,omitempty"`
	SourcesByStatus     map[string]int   `json:"sources_by_status,omitempty"`
	SourcesByDomain     map[string]int   `json:"sources_by_domain,omitempty"`
	SourcesByLabel      map[string]int   `json:"sources_by_label,omitempty"`
	LinkEventsByAction  map[string]int   `json:"link_events_by_action,omitempty"`
	BatchesByStatus     map[string]int   `json:"batches_by_status,omitempty"`
	ImportItemsByStatus map[string]int   `json:"import_items_by_status,omitempty"`
	Languages           map[string]int   `json:"languages,omitempty"`
	Scripts             map[string]int   `json:"scripts,omitempty"`
	VectorIndex         VectorIndexStats `json:"vector_index,omitempty"`
}

type DoctorFinding struct {
	Severity  string              `json:"severity"`
	Code      string              `json:"code"`
	Title     string              `json:"title"`
	Detail    string              `json:"detail,omitempty"`
	Count     int                 `json:"count,omitempty"`
	Action    string              `json:"action,omitempty"`
	SourceIDs []string            `json:"source_ids,omitempty"`
	Examples  []string            `json:"examples,omitempty"`
	Filter    *ListSourcesOptions `json:"filter,omitempty"`
}

type DoctorResult struct {
	Status      string          `json:"status"`
	Score       int             `json:"score"`
	Stats       Stats           `json:"stats"`
	Findings    []DoctorFinding `json:"findings,omitempty"`
	GeneratedAt time.Time       `json:"generated_at"`
}

type FormatCapability struct {
	Kind          string   `json:"kind"`
	Extensions    []string `json:"extensions,omitempty"`
	Parser        string   `json:"parser"`
	SearchUnit    string   `json:"search_unit,omitempty"`
	Status        string   `json:"status"`
	Refreshable   bool     `json:"refreshable"`
	DefaultImport bool     `json:"default_import"`
	Notes         string   `json:"notes,omitempty"`
}

type KnowledgeCapabilities struct {
	DefaultIncludeExts []string                   `json:"default_include_exts,omitempty"`
	DefaultAutoLabels  bool                       `json:"default_auto_labels"`
	AutoLabelRules     []string                   `json:"auto_label_rules,omitempty"`
	Formats            []FormatCapability         `json:"formats,omitempty"`
	QueryRequiresLLM   bool                       `json:"query_requires_llm"`
	WriteLLMOptional   bool                       `json:"write_llm_optional"`
	DistillModes       []string                   `json:"distill_modes,omitempty"`
	CoverageFilters    []string                   `json:"coverage_filters,omitempty"`
	CoverageAliases    map[string]string          `json:"coverage_aliases,omitempty"`
	LocalIndexes       []string                   `json:"local_indexes,omitempty"`
	StorageBackend     string                     `json:"storage_backend,omitempty"`
	SearchBackend      string                     `json:"search_backend,omitempty"`
	ImageRetrieval     ImageRetrievalCapabilities `json:"image_retrieval,omitempty"`
	GeneratedAt        time.Time                  `json:"generated_at"`
}

// ImageRetrievalCapabilities makes the image-search contract discoverable to
// clients and agents. It distinguishes the implemented text-to-image route
// from image-to-image retrieval, which requires an actual shared multimodal
// encoder rather than a text embedding model.
type ImageRetrievalCapabilities struct {
	TextToImage        bool     `json:"text_to_image"`
	ImageToImage       bool     `json:"image_to_image"`
	SearchEndpoint     string   `json:"search_endpoint,omitempty"`
	AgentTool          string   `json:"agent_tool,omitempty"`
	IndexEvidence      []string `json:"index_evidence,omitempty"`
	Ranking            string   `json:"ranking,omitempty"`
	ImageToImageReason string   `json:"image_to_image_reason,omitempty"`
}

type MaintenanceResult struct {
	IntegrityOK    bool      `json:"integrity_ok"`
	IntegrityCheck string    `json:"integrity_check,omitempty"`
	OptimizedFTS   []string  `json:"optimized_fts,omitempty"`
	Checkpointed   bool      `json:"checkpointed"`
	Vacuumed       bool      `json:"vacuumed"`
	Warnings       []string  `json:"warnings,omitempty"`
	Errors         []string  `json:"errors,omitempty"`
	StartedAt      time.Time `json:"started_at"`
	CompletedAt    time.Time `json:"completed_at"`
}

type ExportOptions struct {
	OutputPath string `json:"output_path,omitempty"`
	// Format selects the local export encoding: "jsonl" (full snapshot, default)
	// or "package" (editable maclaw.knowledge.package JSON for exchange/import).
	Format          string   `json:"format,omitempty"`
	RedactSensitive bool     `json:"redact_sensitive"`
	SourceIDs       []string `json:"source_ids,omitempty"`
	TenantID        string   `json:"tenant_id,omitempty"`
	OwnerID         string   `json:"owner_id,omitempty"`
	// Title/Description are used when Format is "package".
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

type ExportResult struct {
	OutputPath       string    `json:"output_path"`
	Format           string    `json:"format"`
	RedactSensitive  bool      `json:"redact_sensitive"`
	Scoped           bool      `json:"scoped,omitempty"`
	SourceIDs        []string  `json:"source_ids,omitempty"`
	URLPolicies      int       `json:"url_policies,omitempty"`
	Sources          int       `json:"sources"`
	SourceLabels     int       `json:"source_labels,omitempty"`
	SourceVersions   int       `json:"source_versions,omitempty"`
	SourceLinks      int       `json:"source_links,omitempty"`
	SourceLinkEvents int       `json:"source_link_events,omitempty"`
	Nodes            int       `json:"nodes"`
	Cards            int       `json:"cards"`
	Facts            int       `json:"facts"`
	Bytes            int64     `json:"bytes,omitempty"`
	GeneratedAt      time.Time `json:"generated_at"`
}

type SnapshotImportOptions struct {
	InputPath          string `json:"input_path"`
	DryRun             bool   `json:"dry_run,omitempty"`
	Overwrite          bool   `json:"overwrite,omitempty"`
	ReplaceAll         bool   `json:"replace_all,omitempty"`
	AbortOnError       bool   `json:"abort_on_error,omitempty"`
	SkipSafetyBackup   bool   `json:"skip_safety_backup,omitempty"`
	SafetyBackupPath   string `json:"safety_backup_path,omitempty"`
	SafetyBackupRedact bool   `json:"safety_backup_redact,omitempty"`
}

type SnapshotImportFailure struct {
	Line  int    `json:"line,omitempty"`
	Type  string `json:"type,omitempty"`
	ID    string `json:"id,omitempty"`
	Error string `json:"error"`
}

type SnapshotImportConflict struct {
	Line int    `json:"line,omitempty"`
	Type string `json:"type,omitempty"`
	ID   string `json:"id,omitempty"`
}

type SnapshotImportResult struct {
	InputPath         string                   `json:"input_path"`
	DryRun            bool                     `json:"dry_run,omitempty"`
	Overwrite         bool                     `json:"overwrite,omitempty"`
	SafetyBackupPath  string                   `json:"safety_backup_path,omitempty"`
	SafetyBackup      *ExportResult            `json:"safety_backup,omitempty"`
	Records           int                      `json:"records"`
	WouldImport       int                      `json:"would_import,omitempty"`
	Imported          int                      `json:"imported"`
	Skipped           int                      `json:"skipped"`
	Conflicts         int                      `json:"conflicts,omitempty"`
	UnknownRecords    int                      `json:"unknown_records,omitempty"`
	MissingReferences int                      `json:"missing_references,omitempty"`
	Failed            int                      `json:"failed"`
	URLPolicies       int                      `json:"url_policies,omitempty"`
	Sources           int                      `json:"sources"`
	SourceLabels      int                      `json:"source_labels,omitempty"`
	SourceVersions    int                      `json:"source_versions,omitempty"`
	SourceLinks       int                      `json:"source_links,omitempty"`
	SourceLinkEvents  int                      `json:"source_link_events,omitempty"`
	Nodes             int                      `json:"nodes"`
	Cards             int                      `json:"cards"`
	Facts             int                      `json:"facts"`
	ConflictItems     []SnapshotImportConflict `json:"conflict_items,omitempty"`
	Failures          []SnapshotImportFailure  `json:"failures,omitempty"`
	StartedAt         time.Time                `json:"started_at"`
	CompletedAt       time.Time                `json:"completed_at"`
}

type SourceRefreshFailure struct {
	SourceID string `json:"source_id"`
	Error    string `json:"error"`
}

type SourceRefreshResult struct {
	Requested int                    `json:"requested"`
	Refreshed int                    `json:"refreshed"`
	Failed    int                    `json:"failed"`
	Sources   []Source               `json:"sources,omitempty"`
	Failures  []SourceRefreshFailure `json:"failures,omitempty"`
	Warnings  []string               `json:"warnings,omitempty"`
}

type SourceRebuildFailure struct {
	SourceID string `json:"source_id"`
	Error    string `json:"error"`
}

type SourceRebuildResult struct {
	Requested int                    `json:"requested"`
	Rebuilt   int                    `json:"rebuilt"`
	Failed    int                    `json:"failed"`
	Sources   []Source               `json:"sources,omitempty"`
	Failures  []SourceRebuildFailure `json:"failures,omitempty"`
	Warnings  []string               `json:"warnings,omitempty"`
}

type SourceChangeSample struct {
	Kind    string `json:"kind"`
	Title   string `json:"title,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

type SourceChangePreview struct {
	SourceID        string               `json:"source_id"`
	Source          Source               `json:"source"`
	NextSource      Source               `json:"next_source,omitempty"`
	Refreshable     bool                 `json:"refreshable"`
	Changed         bool                 `json:"changed"`
	HashChanged     bool                 `json:"hash_changed"`
	RequiresRefresh bool                 `json:"requires_refresh"`
	OldHash         string               `json:"old_hash,omitempty"`
	NewHash         string               `json:"new_hash,omitempty"`
	OldStatus       string               `json:"old_status,omitempty"`
	NewStatus       string               `json:"new_status,omitempty"`
	OldNodeCount    int                  `json:"old_node_count"`
	NewNodeCount    int                  `json:"new_node_count"`
	AddedNodes      int                  `json:"added_nodes,omitempty"`
	RemovedNodes    int                  `json:"removed_nodes,omitempty"`
	UnchangedNodes  int                  `json:"unchanged_nodes,omitempty"`
	Error           string               `json:"error,omitempty"`
	Samples         []SourceChangeSample `json:"samples,omitempty"`
	GeneratedAt     time.Time            `json:"generated_at"`
}

type SourceChangePreviewFailure struct {
	SourceID string `json:"source_id"`
	Error    string `json:"error"`
}

type SourceChangePreviewResult struct {
	Requested int                          `json:"requested"`
	Changed   int                          `json:"changed"`
	Unchanged int                          `json:"unchanged"`
	Failed    int                          `json:"failed"`
	Previews  []SourceChangePreview        `json:"previews,omitempty"`
	Failures  []SourceChangePreviewFailure `json:"failures,omitempty"`
}

type ChangedSourceRefreshResult struct {
	Preview   SourceChangePreviewResult `json:"preview"`
	Refresh   SourceRefreshResult       `json:"refresh"`
	SourceIDs []string                  `json:"source_ids,omitempty"`
}

type SourceStatusUpdateFailure struct {
	SourceID string `json:"source_id"`
	Error    string `json:"error"`
}

type SourceStatusUpdateResult struct {
	Requested int                         `json:"requested"`
	Updated   int                         `json:"updated"`
	Failed    int                         `json:"failed"`
	Status    string                      `json:"status,omitempty"`
	Sources   []Source                    `json:"sources,omitempty"`
	Failures  []SourceStatusUpdateFailure `json:"failures,omitempty"`
}
