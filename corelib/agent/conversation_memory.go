package agent

// Conversation memory: sharded in-memory session metadata with SQLite-backed
// entries, legacy JSON import/fallback, and automatic TTL-based eviction.
//
// Migrated from gui/im_conversation_memory.go as part of the agent-unification
// plan (Phase 1, Step 2). This is the single source of truth — gui/ will
// import and alias these types.

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"github.com/RapidAI/CodeClaw/corelib/security"
)

const (
	MaxConversationTurns   = 40
	MaxMemoryTokenEstimate = 60_000
	MemoryTTL              = 2 * time.Hour
	MemoryCleanupInterval  = 10 * time.Minute
	// MemoryEntryIdleTTL bounds how long an unmodified SQLite-backed session
	// may keep its decoded transcript in RAM. Session metadata stays resident
	// (session state, branch tip, recovery slots); the entries are reloaded
	// from SQLite on demand so idle desktop/project tabs do not accumulate
	// every transcript in memory.
	MemoryEntryIdleTTL         = 2 * time.Minute
	MemoryEntryReleaseInterval = 30 * time.Second
	MemoryPersistDebounce      = 150 * time.Millisecond
	MemoryPersistSignalBuffer  = 1
	MemoryShardCount           = 16
	InFlightTaskLease          = 30 * time.Minute
	InFlightTaskRenewInterval  = 2 * time.Minute
)

type UnfinishedTaskSlotSource string

const (
	UnfinishedTaskSlotSourceSessionExit          UnfinishedTaskSlotSource = "session_exit"
	UnfinishedTaskSlotSourceInFlightRecovery     UnfinishedTaskSlotSource = "in_flight_recovery"
	UnfinishedTaskSlotSourceInFlightLeaseExpired UnfinishedTaskSlotSource = "in_flight_lease_expired"
	UnfinishedTaskSlotSourceMaxRounds            UnfinishedTaskSlotSource = "max_rounds"
	// UnfinishedTaskSlotSourceAppExit marks a slot written during graceful app
	// shutdown for a session whose agent loop was still running. Unlike crash
	// recovery, the restored tab IS the user's resume intent, so the pipeline
	// binds these slots automatically without showing a resume banner.
	UnfinishedTaskSlotSourceAppExit UnfinishedTaskSlotSource = "app_exit"
)

// ConversationEntry represents a single message in a conversation.
type ConversationEntry struct {
	Role             string      `json:"role"`
	Content          interface{} `json:"content"`
	ReasoningContent string      `json:"reasoning_content,omitempty"`
	ToolCalls        interface{} `json:"tool_calls,omitempty"`
	// ThoughtSignature is a Gemini text-part signature. Tool-call signatures
	// stay on the tool call objects. ToMessage copies this so the next
	// generateContent turn can replay it.
	ThoughtSignature string `json:"thought_signature,omitempty"`
	ToolCallID       string `json:"tool_call_id,omitempty"`
	ToolName         string `json:"tool_name,omitempty"`
	ToolOutcome      string `json:"tool_outcome,omitempty"`
	// FailureKind is a structured tool failure, such as an admission that
	// waited out the memory ceiling. ToMessage omits it.
	FailureKind string `json:"failure_kind,omitempty"`
	// FinishReason is host/trajectory metadata only (not sent to the LLM API).
	// Typical values: stop, tool_calls, length.
	FinishReason string `json:"finish_reason,omitempty"`
	// TerminalClass is the loop stop code for this turn, such as no_progress.
	// It names the outcome. It is not the sentence, and ToMessage omits it.
	TerminalClass string `json:"terminal_class,omitempty"`
	// CancelSource names the loop cancellation origin when this turn was
	// abandoned (for example mcp_host.request_context_done). It is host
	// metadata that lets a reopened transcript explain why, and ToMessage
	// omits it.
	CancelSource string `json:"cancel_source,omitempty"`
	// HostContinuation is a loop-injected user row, such as a retry hint.
	// It keeps the model going inside the same person turn. ToMessage omits
	// it. Visible history does not treat it as a new request.
	HostContinuation bool `json:"host_continuation,omitempty"`
	// HostTask marks a user row the host opened as a task of its own (a
	// deploy, an ops run). It is not a request the person typed. ToMessage
	// omits it, so it never reaches the LLM. Visible history keeps it, so a
	// mirrored host task still ends the request in progress.
	HostTask bool `json:"host_task,omitempty"`
	// HostInitiated marks a user row the reader did not type in this
	// composer (a mirrored host round). ToMessage omits it, so it never
	// reaches the LLM. Visible history keeps it, so the row is not
	// presented as a request of this composer.
	HostInitiated bool `json:"host_initiated,omitempty"`
	// HostAuthored marks a user row whose words are the host's (a card
	// action label, a plan-gate command). ToMessage omits it, so it never
	// reaches the LLM. Visible history keeps it, so the row does not
	// become the goal of the round that follows.
	HostAuthored bool `json:"host_authored,omitempty"`
	// HostOpensOwnTask marks a user row that opens a task of its own, so
	// the round it opens does not inherit the request in progress.
	HostOpensOwnTask bool   `json:"host_opens_own_task,omitempty"`
	ID               string `json:"_id,omitempty"`
	ParentID         string `json:"_parent_id,omitempty"`
	Timestamp        int64  `json:"_ts,omitempty"`
	// CompactionID marks a context-checkpoint separator. An async summary
	// replaces that entry in place and does not rewrite newer messages.
	CompactionID string `json:"compaction_id,omitempty"`
	// CompactionSource is bounded material for the async summarizer. Cleared
	// once the summary is written. ToMessage omits it, so it is not sent to the LLM.
	CompactionSource string `json:"compaction_source,omitempty"`
	// CompactionFiles is the cumulative read/modified list carried on the checkpoint.
	CompactionFiles string `json:"compaction_files,omitempty"`
	// LocalFilePaths records files this turn delivered to the user, such as a
	// generated document. It is host metadata only: ToMessage omits it, so it
	// is never sent to the LLM. Remote-control task detail projects it so the
	// controlling desktop can offer the attachments for download.
	LocalFilePaths []string `json:"local_file_paths,omitempty"`
}

// ResolveAssistantFinishReason returns the LLM finish reason for trajectory/history
// metadata. When the provider omits it, defaults to tool_calls if the assistant
// issued tools, otherwise stop.
func ResolveAssistantFinishReason(finishReason string, hasToolCalls bool) string {
	fr := strings.TrimSpace(finishReason)
	if fr != "" {
		return fr
	}
	if hasToolCalls {
		return "tool_calls"
	}
	return "stop"
}

// ToMessage converts a ConversationEntry to a map suitable for the LLM API.
func (e ConversationEntry) ToMessage() interface{} {
	m := map[string]interface{}{"role": e.Role, "content": e.Content}
	if e.ReasoningContent != "" {
		m["reasoning_content"] = e.ReasoningContent
	} else if e.Role == "assistant" {
		// DeepSeek V4+ thinking mode: when tools are present in the request,
		// the API requires reasoning_content on ALL assistant messages — not
		// just those with tool_calls. Since MacLaw always sends tools in the
		// agent loop, we unconditionally include reasoning_content on every
		// assistant message. An empty string is accepted by the API.
		//
		// For non-DeepSeek providers, the field is simply ignored.
		//
		// See: https://api-docs.deepseek.com/guides/thinking_mode
		//   "With tools: drop_thinking is automatically disabled.
		//    All turns retain their reasoning."
		m["reasoning_content"] = ""
	}
	if e.ToolCalls != nil {
		m["tool_calls"] = e.ToolCalls
	}
	if sig := strings.TrimSpace(e.ThoughtSignature); sig != "" {
		m["thought_signature"] = sig
	}
	if e.ToolCallID != "" {
		m["tool_call_id"] = e.ToolCallID
	}
	return m
}

// terminalClassCode matches a loop status code. A sentence is not a class.
var terminalClassCode = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// IsTerminalClassCode reports a loop terminal class such as no_progress.
// Human error sentences do not match.
func IsTerminalClassCode(code string) bool {
	return terminalClassCode.MatchString(strings.TrimSpace(code))
}

// StampTurnTerminalClass records a loop terminal class on every displayable
// assistant entry of this turn. The reply the user saw can be an earlier
// line. A later line may only repeat reasoning into content, and that line
// is still part of the same unfinished turn. turnStart is the first index
// that belongs to the turn. Earlier turns stay as they were. The class is
// host metadata: ToMessage omits it, so the next model request does not see
// it. An empty code, a sentence, or a turn with no displayable assistant
// entry changes nothing.
func StampTurnTerminalClass(entries []ConversationEntry, turnStart int, class string) {
	class = strings.TrimSpace(class)
	if !IsTerminalClassCode(class) || len(entries) == 0 {
		return
	}
	if turnStart < 0 {
		turnStart = 0
	}
	if turnStart > len(entries) {
		turnStart = len(entries)
	}
	for i := turnStart; i < len(entries); i++ {
		if !assistantEntryDisplayable(entries[i]) {
			continue
		}
		entries[i].TerminalClass = class
	}
}

// StampTurnCancelSource records why the turn was abandoned on every
// displayable assistant entry of that turn, mirroring StampTurnTerminalClass.
// It keeps the reason visible after the task is reopened from memory.
func StampTurnCancelSource(entries []ConversationEntry, turnStart int, source string) {
	source = strings.TrimSpace(source)
	if source == "" || len(entries) == 0 {
		return
	}
	if turnStart < 0 {
		turnStart = 0
	}
	if turnStart > len(entries) {
		turnStart = len(entries)
	}
	for i := turnStart; i < len(entries); i++ {
		if !assistantEntryDisplayable(entries[i]) {
			continue
		}
		entries[i].CancelSource = source
	}
}

// AssistantContentRepeatsReasoning reports content that is only a copy of the
// thinking trace. A tool turn's copy is not the fallback reply. A closing
// answer can still use the same text.
func AssistantContentRepeatsReasoning(content, reasoning string) bool {
	content = strings.TrimSpace(content)
	reasoning = strings.TrimSpace(reasoning)
	return content != "" && content == reasoning
}

// AssistantPlanningEcho reports a tool turn whose content only repeats the
// thinking trace. Visible history can omit that line when the turn has a real
// reply. A closing answer with no tool call stays, even when the two fields
// match: the loop returns that text, and dropping it would hide the answer.
func AssistantPlanningEcho(content, reasoning, finishReason string, toolCalls any) bool {
	if !AssistantContentRepeatsReasoning(content, reasoning) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(finishReason), "tool_calls") {
		return true
	}
	return toolCallListNonEmpty(toolCalls)
}

// HostUserEntry is a user row the loop injected to continue the same person
// turn. It is not something the person typed.
func HostUserEntry(content string) ConversationEntry {
	return ConversationEntry{Role: "user", Content: content, HostContinuation: true}
}

func toolCallListNonEmpty(toolCalls any) bool {
	if toolCalls == nil {
		return false
	}
	value := reflect.ValueOf(toolCalls)
	switch value.Kind() {
	case reflect.Slice, reflect.Array:
		return value.Len() > 0
	case reflect.Pointer, reflect.Interface:
		if value.IsNil() {
			return false
		}
		return toolCallListNonEmpty(value.Elem().Interface())
	default:
		return false
	}
}

func assistantEntryDisplayable(entry ConversationEntry) bool {
	if !strings.EqualFold(strings.TrimSpace(entry.Role), "assistant") {
		return false
	}
	if strings.TrimSpace(entry.ReasoningContent) != "" {
		return true
	}
	switch content := entry.Content.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(content) != ""
	default:
		return true
	}
}

// UnfinishedTaskSlot tracks an incomplete task that can be resumed later.
type UnfinishedTaskSlot struct {
	SlotID           string                   `json:"slot_id"`
	UserID           string                   `json:"user_id"`
	ProjectPath      string                   `json:"project_path,omitempty"`
	Tool             string                   `json:"tool,omitempty"`
	Status           UnfinishedTaskSlotStatus `json:"status"`
	Summary          string                   `json:"summary,omitempty"`
	LastTask         string                   `json:"last_task,omitempty"`
	ResumePrompt     string                   `json:"resume_prompt,omitempty"`
	Source           UnfinishedTaskSlotSource `json:"source,omitempty"`
	EvidenceScopeKey string                   `json:"evidence_scope_key,omitempty"`
	// Recovery metadata is diagnostic evidence only. It must never be used to
	// replay an interrupted tool call automatically.
	LastCheckpointAt time.Time `json:"last_checkpoint_at,omitempty"`
	LastToolName     string    `json:"last_tool_name,omitempty"`
	SideEffectState  string    `json:"side_effect_state,omitempty"`
	RecoveryMode     string    `json:"recovery_mode,omitempty"`
	// MailboxResultBaseline is how many results for LastToolName were already
	// saved when a mailbox latch was taken. Zero is a real baseline, so
	// MailboxResultBaselineSet says the count was recorded. An unset baseline
	// is a marker written before that count existed.
	MailboxResultBaseline    int  `json:"mailbox_result_baseline,omitempty"`
	MailboxResultBaselineSet bool `json:"mailbox_result_baseline_set,omitempty"`
	// MailboxUncertainDropped means a transport-uncertain mailbox_send or
	// mailbox_delete result left the active branch while this latch was held.
	// That is empty text, MsgUncertain, MsgDeleteUncertain, or
	// [system unknown]. A confirmation card has not dialed, so it does not
	// set this flag. Later known results must not retire a dropped delivery:
	// it may already have landed, and recovery will not reload the row.
	MailboxUncertainDropped bool `json:"mailbox_uncertain_dropped,omitempty"`
	// RuntimeTaskID links UI-facing recovery state to the durable coding
	// execution ledger. It is an opaque identifier only—never a command,
	// tool payload, prompt, credential, or replay plan.
	RuntimeTaskID string `json:"runtime_task_id,omitempty"`
	// LegacySessionID is the removed slot key. Loading it here lets startup
	// rewrite a file that still has the key, without treating the same words
	// inside message text as a reason to rewrite the whole transcript.
	LegacySessionID json.RawMessage `json:"session_id,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	BoundAt         time.Time       `json:"bound_at,omitempty"`
}

func (s UnfinishedTaskSlotSource) IsSessionExit() bool {
	return s == UnfinishedTaskSlotSourceSessionExit
}

func (s UnfinishedTaskSlotSource) IsInFlightRecovery() bool {
	return s == UnfinishedTaskSlotSourceInFlightRecovery ||
		s == UnfinishedTaskSlotSourceInFlightLeaseExpired
}

func (s UnfinishedTaskSlotSource) IsAppExit() bool {
	return s == UnfinishedTaskSlotSourceAppExit
}

// CloneUnfinishedTaskSlot returns a deep copy of the slot.
func CloneUnfinishedTaskSlot(slot *UnfinishedTaskSlot) *UnfinishedTaskSlot {
	if slot == nil {
		return nil
	}
	clone := *slot
	clone.Status = NormalizeUnfinishedTaskSlotStatus(clone.Status.String())
	clone.LegacySessionID = nil
	return &clone
}

func unfinishedSlotHasRetiredSessionID(slot *UnfinishedTaskSlot) bool {
	if slot == nil {
		return false
	}
	raw := bytes.TrimSpace(slot.LegacySessionID)
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

// ConversationArchiver is an optional interface for archiving expired
// conversations to long-term memory. When nil, expired conversations
// are simply discarded.
type ConversationArchiver interface {
	Archive(userID string, entries []ConversationEntry) error
}

// --- Internal types ---

type conversationSession struct {
	entries          []ConversationEntry
	persistedEntries []ConversationEntry
	// persistedRawEntries is the raw entry snapshot that produced
	// persistedEntries. On the next flush, unchanged raw entries reuse the
	// already-sanitized persisted copy instead of re-running secret redaction
	// and role-prefix stripping over every tool result again.
	persistedRawEntries []ConversationEntry
	entryOrder          map[string]int
	entriesLoaded       bool
	// entriesEpoch bumps whenever a direct SQLite write commits for this
	// session. A concurrent full load compares the epoch it started with so
	// rows read before that commit are not installed as the current cache.
	entriesEpoch uint64
	// clearEntries deletes every stored node for this session on the next
	// SQLite flush without requiring the old transcript to be loaded first.
	clearEntries bool
	// entryCacheAt is when the decoded entry cache was last loaded or written.
	// SQLite sessions whose cache is clean and idle past MemoryEntryIdleTTL
	// release entries/persisted snapshots and reload them from the database.
	entryCacheAt        time.Time
	activeBranchTipID   string
	lastAccess          time.Time
	unfinishedSlot      *UnfinishedTaskSlot
	recoverySlots       []*UnfinishedTaskSlot
	activeSlotID        string
	inFlightTask        string // non-empty while an agent loop is executing; cleared on normal exit
	inFlightProjectPath string // project path when the in-flight task was set
	inFlightSetAt       time.Time
	inFlightRunID       string
	inFlightSequence    uint64
	inFlightLastTool    string
	inFlightSideEffect  string
	// inFlightMailboxResultBaseline is the number of results for the latched
	// mailbox tool already in history when the provisional latch was saved.
	// Older known results must not count as this call's outcome.
	inFlightMailboxResultBaseline int
	inFlightMailboxBaselineSet    bool
	// inFlightMailboxUncertainDropped sticks after a checkpoint trim removes
	// a transport-uncertain mailbox result. A confirmation card does not set
	// it. The next save no longer has that row to compare, so the bool is
	// what keeps the latch from retiring.
	inFlightMailboxUncertainDropped bool
	semanticResidue                 *SemanticSessionResidue
	producedDocument                *PersistedProducedDocument
	parentExecutionTools            []string
	parentExecutionKnown            bool
}

type persistedSession struct {
	Entries                         []ConversationEntry        `json:"entries"`
	ActiveBranchTipID               string                     `json:"active_branch_tip_id,omitempty"`
	LastAccess                      time.Time                  `json:"last_access"`
	UnfinishedSlot                  *UnfinishedTaskSlot        `json:"unfinished_slot,omitempty"`
	RecoverySlots                   []*UnfinishedTaskSlot      `json:"recovery_slots,omitempty"`
	ActiveSlotID                    string                     `json:"active_slot_id,omitempty"`
	InFlightTask                    string                     `json:"in_flight_task,omitempty"`
	InFlightProjectPath             string                     `json:"in_flight_project_path,omitempty"`
	InFlightSetAt                   time.Time                  `json:"in_flight_set_at,omitempty"`
	InFlightRunID                   string                     `json:"in_flight_run_id,omitempty"`
	InFlightSequence                uint64                     `json:"in_flight_sequence,omitempty"`
	InFlightLastTool                string                     `json:"in_flight_last_tool,omitempty"`
	InFlightSideEffect              string                     `json:"in_flight_side_effect,omitempty"`
	InFlightMailboxResultBaseline   int                        `json:"in_flight_mailbox_result_baseline,omitempty"`
	InFlightMailboxBaselineSet      bool                       `json:"in_flight_mailbox_baseline_set,omitempty"`
	InFlightMailboxUncertainDropped bool                       `json:"in_flight_mailbox_uncertain_dropped,omitempty"`
	SemanticSessionResidue          *SemanticSessionResidue    `json:"semantic_session_residue,omitempty"`
	ProducedDocument                *PersistedProducedDocument `json:"produced_document,omitempty"`
	// ParentExecutionTools are non-light tool names from the previous full
	// turn. They are not grants and carry no arguments.
	// ParentExecutionKnown distinguishes "cleared" from "never recorded"
	// so a restart does not rebuild a carry the last turn dropped.
	ParentExecutionTools []string `json:"parent_execution_tools,omitempty"`
	ParentExecutionKnown bool     `json:"parent_execution_known,omitempty"`
}

// InFlightCheckpoint is evidence for a durable conversation checkpoint. It
// intentionally contains no tool arguments or result payloads.
type InFlightCheckpoint struct {
	Sequence        uint64
	LastToolName    string
	SideEffectState string
}

// errPersistentLoadPending means a flush raced the background open and must
// not replace the store with the still-empty in-memory snapshot. The loader
// flushes after sessions are installed.
var errPersistentLoadPending = errors.New("conversation store is still loading")

// ErrInFlightCheckpointRunConflict means an older loop attempted to overwrite
// recovery evidence that is now owned by a different run. Callers must stop
// automatic execution rather than guessing which task owns the session.
var ErrInFlightCheckpointRunConflict = errors.New("in-flight checkpoint run conflict")

// memorySnapshotSchemaVersion marks a store whose entries have already been
// through sanitizeConversationEntriesForPersistence. Saving always sanitizes, so
// a snapshot written at this version or later can be loaded without re-running
// that pass.
//
// The pass is expensive: on a 38 MB / 16k-entry store it took 7.2s of a 7.4s
// load, and it changed nothing, because the file it was re-reading had itself
// just been written sanitized. Bump this constant whenever
// sanitizeConversationEntryForPersistence gains a transform that existing files
// must go through again.
const memorySnapshotSchemaVersion = 1

// snapshotEntriesNeedSanitize reports whether a loaded snapshot still has to go
// through sanitizeConversationEntriesForPersistence. Version 0 means the file
// predates versioning, so its entries are untrusted.
func snapshotEntriesNeedSanitize(schemaVersion int) bool {
	return schemaVersion < memorySnapshotSchemaVersion
}

type memorySnapshot struct {
	// SchemaVersion is 0 for stores written before versioning; those still get
	// the full sanitize pass on load.
	SchemaVersion int                         `json:"schema_version,omitempty"`
	Sessions      map[string]persistedSession `json:"sessions"`
}

type memoryShard struct {
	mu       sync.RWMutex
	sessions map[string]*conversationSession
}

// ConversationMemory is a sharded active conversation/session-state store with
// optional disk persistence and TTL-based eviction. Despite the historical
// name, it is not Maclaw long-term memory; durable user/agent memories,
// recall, audit, and surgery are owned by corelib/memory.Store.
type ConversationMemory struct {
	shards    [MemoryShardCount]*memoryShard
	Archiver  ConversationArchiver
	persistMu sync.Mutex
	// flushMu serializes the dirty-state check with the complete disk write.
	// Without it, a second FlushNow could observe dirty=false after another
	// goroutine claimed the pending write, then return before that write has
	// reached disk. Recovery checkpoints rely on FlushNow being a completion
	// barrier, not merely a request to start a flush.
	flushMu sync.Mutex
	// checkpointMu keeps a synchronous checkpoint snapshot and the following
	// same-run clear serialised. Without it a newer mutation can otherwise be
	// captured by saveToDisk while FlushNow is still reporting an older
	// checkpoint as durable.
	checkpointMu       sync.Mutex
	storePath          string
	sqlite             *conversationSQLiteStore
	legacyJSON         bool
	detachedMu         sync.Mutex
	detached           map[string]string // userID -> separate transcript file
	detachedRev        map[string]uint64 // bumps on each detached mutation
	detachedPendingGen map[string]uint64 // userID -> rev that still needs a side-file write
	evictionStopCh     chan struct{}
	persistStopCh      chan struct{}
	persistCh          chan struct{}
	persistStateMu     sync.Mutex
	dirty              bool
	dirtySessions      map[string]struct{}
	deletedSessions    map[string]struct{}
	// loadOnce is set only for a background open. nil means the store was loaded
	// before the constructor returned. loadFinished flips once that open has
	// installed every session, so a flush cannot snapshot the empty store.
	// loadBroken stays set when the background parse panics: readers unblock,
	// but a flush must not replace the on-disk transcript with a partial copy.
	loadOnce     *sync.Once
	loadFinished atomic.Bool
	loadBroken   atomic.Bool
	// afterLoad runs on the loader goroutine before readers are released.
	afterLoad  func(*ConversationMemory)
	stopOnce   sync.Once
	evictionWG sync.WaitGroup
	persistWG  sync.WaitGroup
}

// NewConversationMemory creates an in-memory conversation store.
func NewConversationMemory() *ConversationMemory {
	cm := &ConversationMemory{
		evictionStopCh: make(chan struct{}),
		persistStopCh:  make(chan struct{}),
		persistCh:      make(chan struct{}, MemoryPersistSignalBuffer),
	}
	for i := range cm.shards {
		cm.shards[i] = &memoryShard{
			sessions: make(map[string]*conversationSession),
		}
	}
	cm.evictionWG.Add(1)
	go cm.evictionLoop()
	cm.persistWG.Add(1)
	go cm.persistLoop()
	return cm
}

// NewPersistentConversationMemory creates a conversation store that
// persists to disk at the given path.
func NewPersistentConversationMemory(storePath string) *ConversationMemory {
	cm := NewConversationMemory()
	cm.storePath = storePath
	cm.loadPersistent()
	return cm
}

// NewBackgroundPersistentConversationMemory returns before the transcript is
// parsed. Reads and writes wait for that load, so startup can become interactive
// while a large store is still opening.
func NewBackgroundPersistentConversationMemory(storePath string) *ConversationMemory {
	return newBackgroundPersistentConversationMemory(storePath, nil)
}

// NewBackgroundPersistentConversationMemoryAfterLoad is the startup open.
// afterLoad runs on the loader goroutine after sessions are installed and
// before any reader or writer proceeds. It is how the pet transcript is bound
// without a later bind overwriting a message that arrived during the parse.
// The hook must not call back into a method that waits for the load.
func NewBackgroundPersistentConversationMemoryAfterLoad(storePath string, afterLoad func(*ConversationMemory)) *ConversationMemory {
	return newBackgroundPersistentConversationMemory(storePath, afterLoad)
}

func newBackgroundPersistentConversationMemory(storePath string, afterLoad func(*ConversationMemory)) *ConversationMemory {
	cm := NewConversationMemory()
	cm.storePath = storePath
	cm.afterLoad = afterLoad
	cm.loadOnce = new(sync.Once)
	go cm.ensureLoaded()
	return cm
}

func (cm *ConversationMemory) ensureLoaded() {
	if cm == nil || cm.loadOnce == nil {
		return
	}
	cm.loadOnce.Do(cm.loadPersistent)
}

func (cm *ConversationMemory) loadPersistent() {
	started := time.Now()
	err := cm.loadFromDiskRecover()
	if err != nil || cm.loadBroken.Load() {
		// Do not replace an unreadable store with an empty snapshot. The caller
		// can still use an empty in-memory instance, but the on-disk evidence
		// remains available for diagnosis/recovery.
		if err != nil {
			log.Printf("[ConversationMemory] load persistent store failed path=%q err=%v elapsed=%v", cm.storePath, err, time.Since(started))
		}
		cm.loadFinished.Store(true)
		return
	}
	if cm.afterLoad != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[ConversationMemory] after-load hook panic path=%q panic=%v", cm.storePath, r)
				}
			}()
			cm.afterLoad(cm)
		}()
	}
	// Readers wait until the hook returns, so a message cannot land in the
	// shared store and then be replaced by a side-file bind.
	cm.loadFinished.Store(true)
	// loadFromDisk may have atomically promoted a crash marker to a visible
	// recovery slot. Persist that transition before returning so a second crash
	// during startup cannot re-promote the same marker. A clean store is not
	// dirty, so this does not rewrite the file. Call flushDirty directly: this
	// function may already be inside ensureLoaded.
	if err := cm.flushDirty(); err != nil {
		log.Printf("[ConversationMemory] startup flush failed path=%q err=%v elapsed=%v", cm.storePath, err, time.Since(started))
		return
	}
	log.Printf("[ConversationMemory] persistent load elapsed=%v path=%q", time.Since(started), cm.storePath)
}

func (cm *ConversationMemory) loadFromDiskRecover() (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[ConversationMemory] persistent load panic path=%q panic=%v", cm.storePath, r)
			if cm.loadOnce == nil {
				panic(r)
			}
			// A partial in-memory copy must not be written back over the file.
			cm.loadBroken.Store(true)
			err = fmt.Errorf("conversation load panic: %v", r)
		}
	}()
	return cm.loadFromDisk()
}

func (cm *ConversationMemory) persistentLoadFinished() bool {
	if cm == nil || cm.loadBroken.Load() {
		return cm == nil
	}
	return cm.loadOnce == nil || cm.loadFinished.Load()
}

// shard returns the owner's shard after hydrating its transcript. Only
// callers that need the entries should use it; metadata-only accessors
// (semantic residue, parent execution tools, produced document) must use
// metadataShard so a long transcript is not loaded just to read a field.
func (cm *ConversationMemory) shard(userID string) *memoryShard {
	cm.ensureLoaded()
	cm.ensureSessionEntriesLoaded(userID)
	return cm.shardNoWait(userID)
}

func (cm *ConversationMemory) metadataShard(userID string) *memoryShard {
	cm.ensureLoaded()
	return cm.shardNoWait(userID)
}

func (cm *ConversationMemory) shardNoWait(userID string) *memoryShard {
	h := uint32(2166136261)
	for i := 0; i < len(userID); i++ {
		h ^= uint32(userID[i])
		h *= 16777619
	}
	return cm.shards[h&(MemoryShardCount-1)]
}

func (cm *ConversationMemory) evictionLoop() {
	defer cm.evictionWG.Done()
	ticker := time.NewTicker(MemoryCleanupInterval)
	defer ticker.Stop()
	entryTicker := time.NewTicker(MemoryEntryReleaseInterval)
	defer entryTicker.Stop()
	for {
		select {
		case <-ticker.C:
			cm.ExpireStaleInFlightTasks(time.Now(), InFlightTaskLease)
			cm.EvictExpired()
		case <-entryTicker.C:
			cm.ReleaseIdleEntries(time.Now(), MemoryEntryIdleTTL)
		case <-cm.evictionStopCh:
			return
		}
	}
}

// EvictExpired removes conversations that haven't been accessed within MemoryTTL.
// Exempt sessions (see conversationSessionEvictExempt) are kept: desktop app
// sessions are persistent by design, and a session holding a resumable
// unfinished slot must survive until the user decides.
func (cm *ConversationMemory) EvictExpired() {
	cm.ensureLoaded()
	// now is fixed before any transcript read so a session that was still
	// fresh is not judged stale by the time that read finishes. Each body is
	// read when that session is archived, not before.
	now := time.Now()
	type expiredEntry struct {
		userID string
		at     time.Time
	}
	var toArchive []expiredEntry
	changed := false

	cm.checkpointLockedMutation(func() {
		for _, sh := range cm.shards {
			sh.mu.Lock()
			for uid, s := range sh.sessions {
				if s == nil {
					delete(sh.sessions, uid)
					changed = true
					continue
				}
				if now.Sub(s.lastAccess) <= MemoryTTL || conversationSessionEvictExempt(uid, s) {
					continue
				}
				// Hold the detached map across the delete. A bind that lands
				// after the check and before the delete would otherwise drop
				// the session from the shared file without writing the side file.
				cm.detachedMu.Lock()
				if path := strings.TrimSpace(cm.detached[uid]); path != "" {
					cm.detachedMu.Unlock()
					continue
				}
				if cm.Archiver != nil {
					// Delete only after the archive accepts the body. A failed
					// archive used to drop the session and lose the transcript.
					// The body is read after this lock, one session at a time.
					// Reading every expiring transcript first kept them all
					// resident for the whole archive.
					toArchive = append(toArchive, expiredEntry{
						userID: uid,
						at:     s.lastAccess,
					})
					cm.detachedMu.Unlock()
					continue
				}
				delete(sh.sessions, uid)
				cm.detachedMu.Unlock()
				if cm.sqliteActive() {
					cm.markSessionDeleted(uid)
				}
				changed = true
			}
			sh.mu.Unlock()
		}

		if changed {
			cm.markDirtyAndScheduleFlush()
		}
	})

	for _, e := range toArchive {
		entries, ok := cm.snapshotExpiredSession(e.userID, e.at, now)
		if !ok {
			continue
		}
		if err := cm.Archiver.Archive(e.userID, entries); err != nil {
			fmt.Fprintf(os.Stderr, "conversation_archiver: failed to archive user %s: %v\n", e.userID, err)
			continue
		}
		cm.deleteArchivedSession(e.userID, e.at, now)
	}
}

// snapshotExpiredSession reads one expiring transcript and copies it when
// that session is still the one recorded at at. A failed read, a message
// that landed since, or an exemption leaves the session in place.
func (cm *ConversationMemory) snapshotExpiredSession(userID string, at, now time.Time) ([]ConversationEntry, bool) {
	if cm.sqliteActive() {
		cm.ensureSessionEntriesLoaded(userID)
	}
	sh := cm.shardNoWait(userID)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	s := sh.sessions[userID]
	if s == nil || !s.lastAccess.Equal(at) {
		return nil, false
	}
	if now.Sub(s.lastAccess) <= MemoryTTL || conversationSessionEvictExempt(userID, s) {
		return nil, false
	}
	cm.detachedMu.Lock()
	detached := strings.TrimSpace(cm.detached[userID]) != ""
	cm.detachedMu.Unlock()
	if detached {
		return nil, false
	}
	if cm.Archiver != nil && cm.sqliteActive() && !s.entriesLoaded {
		return nil, false
	}
	return append([]ConversationEntry(nil), s.entries...), true
}

// deleteArchivedSession removes a session whose archive just succeeded.
// A message that landed during the archive keeps the session.
func (cm *ConversationMemory) deleteArchivedSession(userID string, at, now time.Time) {
	changed := false
	cm.checkpointLockedMutation(func() {
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		defer sh.mu.Unlock()
		s := sh.sessions[userID]
		if s == nil || !s.lastAccess.Equal(at) {
			return
		}
		if now.Sub(s.lastAccess) <= MemoryTTL || conversationSessionEvictExempt(userID, s) {
			return
		}
		cm.detachedMu.Lock()
		if path := strings.TrimSpace(cm.detached[userID]); path != "" {
			cm.detachedMu.Unlock()
			return
		}
		delete(sh.sessions, userID)
		cm.detachedMu.Unlock()
		if cm.sqliteActive() {
			cm.markSessionDeleted(userID)
		}
		changed = true
	})
	if changed {
		cm.markDirtyAndScheduleFlush()
	}
}

// conversationSessionEvictExempt reports whether a session is immune to the
// in-memory MemoryTTL eviction. Desktop app sessions ("desktop-user" family:
// the main assistant tab and project/expert tabs) are persistent across
// restarts — project-tab sessions are already bounded by the 30-day rule in
// loadFromDisk and every session is turn-trimmed, so the 2h IM-oriented TTL
// would only cause "amnesia" after an idle gap or an overnight restart.
// Any session holding an unfinished task slot is also exempt regardless of
// platform: the slot is an explicit resume entry point and must not silently
// vanish while awaiting the user's decision.
func conversationSessionEvictExempt(userID string, s *conversationSession) bool {
	if userID == "desktop-user" || strings.HasPrefix(userID, "desktop-user:") {
		return true
	}
	if s != nil && s.unfinishedSlot != nil {
		return true
	}
	return false
}

func (cm *ConversationMemory) persistLoop() {
	defer cm.persistWG.Done()
	var timer *time.Timer
	var timerCh <-chan time.Time
	for {
		select {
		case <-cm.persistCh:
			if timer == nil {
				timer = time.NewTimer(MemoryPersistDebounce)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(MemoryPersistDebounce)
			}
			timerCh = timer.C
		case <-timerCh:
			timerCh = nil
			if err := cm.flushDirty(); err != nil {
				log.Printf("[conversation_memory] persist failed: %v", err)
			} else {
				cm.releaseCleanEntriesAfterFlush()
			}
		case <-cm.persistStopCh:
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			}
			if err := cm.flushDirty(); err != nil {
				log.Printf("[conversation_memory] final persist failed: %v", err)
			}
			return
		}
	}
}

func (cm *ConversationMemory) markDirtyAndScheduleFlush() {
	if cm.storePath == "" {
		return
	}
	cm.persistStateMu.Lock()
	cm.dirty = true
	cm.persistStateMu.Unlock()
	cm.signalPersist()
}

// markSessionDirty records a mutation for one owner. A detached transcript
// queues a side-file write and leaves the shared store alone.
func (cm *ConversationMemory) markSessionDirty(userID string) {
	if cm.sqliteActive() {
		cm.markSQLiteSessionDirty(userID)
		return
	}
	if _, ok := cm.detachedPath(userID); ok {
		cm.noteDetachedPending(userID)
		return
	}
	cm.markDirtyAndScheduleFlush()
}

func (cm *ConversationMemory) signalPersist() {
	if cm == nil || cm.persistCh == nil {
		return
	}
	select {
	case cm.persistCh <- struct{}{}:
	default:
	}
}

// noteDetachedPending queues one detached owner for a side-file write.
// The shared store is not marked dirty.
func (cm *ConversationMemory) noteDetachedPending(userID string) {
	if cm == nil || cm.storePath == "" {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	cm.detachedMu.Lock()
	if _, ok := cm.detached[userID]; !ok {
		cm.detachedMu.Unlock()
		return
	}
	if cm.detachedRev == nil {
		cm.detachedRev = map[string]uint64{}
	}
	if cm.detachedPendingGen == nil {
		cm.detachedPendingGen = map[string]uint64{}
	}
	cm.detachedRev[userID]++
	cm.detachedPendingGen[userID] = cm.detachedRev[userID]
	cm.detachedMu.Unlock()
	cm.signalPersist()
}

func (cm *ConversationMemory) detachedRevision(userID string) uint64 {
	cm.detachedMu.Lock()
	defer cm.detachedMu.Unlock()
	return cm.detachedRev[userID]
}

func (cm *ConversationMemory) clearDetachedPendingGen(userID string, gen uint64) {
	cm.detachedMu.Lock()
	defer cm.detachedMu.Unlock()
	if cm.detachedPendingGen[userID] == gen {
		delete(cm.detachedPendingGen, userID)
	}
}

func (cm *ConversationMemory) takeDetachedPending() map[string]uint64 {
	if cm == nil {
		return nil
	}
	cm.detachedMu.Lock()
	defer cm.detachedMu.Unlock()
	if len(cm.detachedPendingGen) == 0 {
		return nil
	}
	out := cm.detachedPendingGen
	cm.detachedPendingGen = nil
	return out
}

func (cm *ConversationMemory) restoreDetachedPending(pending map[string]uint64) {
	if cm == nil || len(pending) == 0 {
		return
	}
	cm.detachedMu.Lock()
	defer cm.detachedMu.Unlock()
	if cm.detachedPendingGen == nil {
		cm.detachedPendingGen = map[string]uint64{}
	}
	for userID, gen := range pending {
		if cm.detachedRev[userID] != gen {
			continue
		}
		if cur, ok := cm.detachedPendingGen[userID]; ok && cur != gen {
			continue
		}
		cm.detachedPendingGen[userID] = gen
	}
}

func (cm *ConversationMemory) copyDetached() map[string]string {
	if cm == nil {
		return nil
	}
	cm.detachedMu.Lock()
	defer cm.detachedMu.Unlock()
	out := make(map[string]string, len(cm.detached))
	for userID, path := range cm.detached {
		out[userID] = path
	}
	return out
}

func (cm *ConversationMemory) flushDirty() error {
	if cm.storePath == "" {
		return nil
	}
	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()
	return cm.flushDirtyLocked()
}

func (cm *ConversationMemory) flushDirtyLocked() error {
	if cm.sqliteActive() {
		err := cm.flushSQLiteDirty()
		if errors.Is(err, errPersistentLoadPending) {
			return nil
		}
		return err
	}
	cm.persistStateMu.Lock()
	dirty := cm.dirty
	if dirty {
		cm.dirty = false
	}
	cm.persistStateMu.Unlock()
	pending := cm.takeDetachedPending()
	if !dirty && len(pending) == 0 {
		return nil
	}
	var err error
	if dirty {
		err = cm.saveToDiskPending(pending)
	} else {
		err = cm.writeDetachedPending(pending)
	}
	if err != nil {
		if dirty {
			cm.persistStateMu.Lock()
			cm.dirty = true
			cm.persistStateMu.Unlock()
		}
		cm.restoreDetachedPending(pending)
		// The background open has not installed sessions yet. Keep the dirty
		// bit for the loader's own flush and do not log a failed persist.
		if errors.Is(err, errPersistentLoadPending) {
			return nil
		}
		return err
	}
	return nil
}

// FlushNow synchronously persists any dirty state to disk, bypassing the
// debounce timer. Call this before process exit to avoid data loss when the
// process may be killed before the async persist loop runs.
func (cm *ConversationMemory) FlushNow() error {
	cm.ensureLoaded()
	err := cm.flushDirty()
	if err == nil {
		cm.releaseCleanEntriesAfterFlush()
	}
	return err
}

// FlushUser durably writes one owner's session without rewriting unrelated
// sessions. Legacy detached owners use their side file; SQLite owners use a
// single-session transaction.
func (cm *ConversationMemory) FlushUser(userID string) error {
	if cm == nil {
		return nil
	}
	cm.ensureLoaded()
	userID = strings.TrimSpace(userID)
	if cm.sqliteActive() {
		err := func() error {
			cm.flushMu.Lock()
			defer cm.flushMu.Unlock()
			cm.markSQLiteSessionDirty(userID)
			return cm.flushSQLiteDirtyForUser(userID)
		}()
		if err == nil {
			cm.releaseCleanEntriesAfterFlush()
		}
		return err
	}
	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()
	if path, ok := cm.detachedPath(userID); ok && strings.TrimSpace(path) != "" {
		return cm.writeDetachedUser(userID)
	}
	cm.markDirtyAndScheduleFlush()
	return cm.flushDirtyLocked()
}

// StorePath returns the legacy path used to derive the SQLite database path,
// or empty for a memory-only store.
func (cm *ConversationMemory) StorePath() string {
	if cm == nil {
		return ""
	}
	return cm.storePath
}

// EnsureStoreFile writes the current snapshot when the store file is absent.
// An empty memory is not dirty, so NewPersistentConversationMemory's FlushNow
// leaves a missing file uncreated. The file-companion transcript needs that
// empty shell on disk before the first message is appended.
func (cm *ConversationMemory) EnsureStoreFile() error {
	if cm == nil || strings.TrimSpace(cm.storePath) == "" {
		return nil
	}
	if cm.sqliteActive() {
		return nil
	}
	if _, err := os.Stat(cm.storePath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	cm.markDirtyAndScheduleFlush()
	return cm.FlushNow()
}

// Stop gracefully shuts down eviction and persistence goroutines.
func (cm *ConversationMemory) Stop() {
	cm.ensureLoaded()
	cm.stopOnce.Do(func() {
		close(cm.evictionStopCh)
		cm.evictionWG.Wait()
		close(cm.persistStopCh)
		cm.persistWG.Wait()
		if cm.sqlite != nil {
			if err := cm.sqlite.db.Close(); err != nil {
				log.Printf("[conversation_memory] SQLite close failed: %v", err)
			}
		}
	})
}

// Load returns a freshly allocated copy of the active branch entries for a
// user (both the loaded-tree and the direct SQLite path build a new slice),
// so callers that append to it do not need to clone it first.
func (cm *ConversationMemory) Load(userID string) []ConversationEntry {
	return cm.LoadActiveBranch(userID)
}

// LoadAll returns every persisted conversation entry, including inactive
// branches. Most prompt-building code should use Load/LoadActiveBranch instead.
// For SQLite sessions that are not currently loaded in memory this reads the
// rows directly from the database without hydrating the in-memory cache.
func (cm *ConversationMemory) LoadAll(userID string) []ConversationEntry {
	cm.ensureLoaded()
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.RUnlock()
		return nil
	}
	if cm.sqliteReadable() && !s.entriesLoaded {
		sh.mu.RUnlock()
		entries, _, err := cm.sqlite.loadEntries(userID)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite all-entries load failed user=%q err=%v", userID, err)
			return nil
		}
		return entries
	}
	out := make([]ConversationEntry, len(s.entries))
	copy(out, s.entries)
	sh.mu.RUnlock()
	return out
}

// LoadActiveBranch returns the active path through the user's conversation tree.
func (cm *ConversationMemory) LoadActiveBranch(userID string) []ConversationEntry {
	sh := cm.metadataShard(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.RUnlock()
		return nil
	}
	if cm.sqliteReadable() && !s.entriesLoaded {
		tipID := s.activeBranchTipID
		sh.mu.RUnlock()
		entries, err := cm.sqlite.loadActiveBranch(userID, tipID)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite active-branch load failed user=%q err=%v", userID, err)
			return nil
		}
		return entries
	}
	entries := NewConversationTreeWithTip(s.entries, s.activeBranchTipID).ActiveBranch()
	sh.mu.RUnlock()
	return entries
}

// LoadActiveBranchTail returns at most the last limit entries of the active
// branch, oldest first. Callers that only scan the recent end of a transcript
// avoid decoding the whole branch: an unloaded SQLite session walks at most
// limit parent links instead of reading every row.
func (cm *ConversationMemory) LoadActiveBranchTail(userID string, limit int) []ConversationEntry {
	if limit <= 0 {
		return nil
	}
	sh := cm.metadataShard(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.RUnlock()
		return nil
	}
	if cm.sqliteReadable() && !s.entriesLoaded {
		tipID := s.activeBranchTipID
		sh.mu.RUnlock()
		entries, err := cm.sqlite.loadActiveBranchTail(userID, tipID, limit)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite active-branch tail load failed user=%q err=%v", userID, err)
			return nil
		}
		return entries
	}
	entries := NewConversationTreeWithTip(s.entries, s.activeBranchTipID).ActiveBranch()
	sh.mu.RUnlock()
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	return entries
}

// ActiveBranchTipID returns the currently selected branch tip ID.
func (cm *ConversationMemory) ActiveBranchTipID(userID string) string {
	sh := cm.metadataShard(userID)
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	if s := sh.sessions[userID]; s != nil {
		return s.activeBranchTipID
	}
	return ""
}

// Save stores conversation entries for a user and treats the final entry as the
// active branch tip. Existing inactive branches are preserved when entries carry
// branch metadata.
func (cm *ConversationMemory) Save(userID string, entries []ConversationEntry) {
	cm.checkpointLockedMutation(func() {
		entries = deduplicateAdjacentAssistantEntriesForActiveBranch(entries)
		now := time.Now()
		if cm.sqliteActive() && len(entries) == 0 {
			// Clearing via Save does not need the old transcript loaded just to
			// delete every node.
			sh := cm.shardNoWait(userID)
			sh.mu.Lock()
			s := sh.sessions[userID]
			if s == nil {
				s = &conversationSession{entriesLoaded: true}
				sh.sessions[userID] = s
			}
			cm.clearSessionEntriesLocked(s)
			s.activeBranchTipID = ""
			s.lastAccess = now
			s.entryCacheAt = now
			noteMailboxLatchBaselineAfterHistorySave(s)
			sh.mu.Unlock()
			cm.persistSavedEntries(userID)
			return
		}
		if cm.sqliteActive() {
			if handled, err := cm.saveEntriesSQLiteUnloaded(userID, entries, nil, now); handled {
				if err == nil {
					return
				}
				log.Printf("[ConversationMemory] SQLite direct save failed user=%q err=%v; falling back to full load", userID, err)
			}
		}
		if !cm.ensureSessionEntriesLoaded(userID) {
			log.Printf("[ConversationMemory] Save skipped: transcript load failed user=%q", userID)
			return
		}
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			s = &conversationSession{entriesLoaded: true}
			sh.sessions[userID] = s
		}
		if s != nil {
			entries = adoptCompletedCompactionSummaries(s.entries, entries)
		}
		cm.saveEntriesLocked(s, entries, now)
		// Checkpoint trim can drop older mailbox rows. This save puts the
		// wider branch back. Those rows are not a new result, so the baseline
		// has to match the branch just written. Otherwise a known result from
		// an earlier call makes an unreported send look settled.
		noteMailboxLatchBaselineAfterHistorySave(s)
		sh.mu.Unlock()
		cm.persistSavedEntries(userID)
	})
}

// persistSavedEntries schedules the write-behind for a session whose entries
// were just stored. Callers must already hold checkpointMu.
func (cm *ConversationMemory) persistSavedEntries(userID string) {
	if cm.sqliteActive() {
		if _, detached := cm.detachedPath(userID); detached {
			if err := cm.writeDetachedUser(userID); err != nil {
				log.Printf("[conversation_memory] detached save failed user=%q err=%v", userID, err)
			}
		} else {
			cm.markSQLiteSessionDirty(userID)
		}
		return
	}
	if _, detached := cm.detachedPath(userID); detached {
		if err := cm.writeDetachedUser(userID); err != nil {
			log.Printf("[conversation_memory] detached save failed user=%q err=%v", userID, err)
		}
		return
	}
	cm.markDirtyAndScheduleFlush()
}

// UpdateEntries rewrites a session's active-branch entries through update in
// one locked step — the atomic form of Load+Save for patching a stored entry
// after the turn that owns it already wrote its history. Without this the
// read-modify-write window can overwrite rows another writer just appended.
// It reports whether update changed the list; an unchanged result saves
// nothing. update runs under the mutation lock — it must be pure and must
// not call back into ConversationMemory (Save inside it would deadlock).
func (cm *ConversationMemory) UpdateEntries(userID string, update func(entries []ConversationEntry) ([]ConversationEntry, bool)) bool {
	if cm == nil || update == nil {
		return false
	}
	changed := false
	cm.checkpointLockedMutation(func() {
		baseline := cm.LoadActiveBranch(userID)
		// update may rewrite the slice it receives in place; keep the
		// pre-update active branch as the direct-write diff baseline.
		original := append([]ConversationEntry(nil), baseline...)
		next, did := update(baseline)
		if !did {
			return
		}
		entries := deduplicateAdjacentAssistantEntriesForActiveBranch(next)
		now := time.Now()
		if cm.sqliteActive() {
			if handled, err := cm.saveEntriesSQLiteUnloaded(userID, entries, original, now); handled {
				if err == nil {
					changed = true
					return
				}
				log.Printf("[ConversationMemory] SQLite direct update failed user=%q err=%v; falling back to full load", userID, err)
			}
		}
		if !cm.ensureSessionEntriesLoaded(userID) {
			log.Printf("[ConversationMemory] UpdateEntries skipped: transcript load failed user=%q", userID)
			return
		}
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			s = &conversationSession{entriesLoaded: true}
			sh.sessions[userID] = s
		}
		if s != nil {
			entries = adoptCompletedCompactionSummaries(s.entries, entries)
		}
		cm.saveEntriesLocked(s, entries, now)
		noteMailboxLatchBaselineAfterHistorySave(s)
		sh.mu.Unlock()
		cm.persistSavedEntries(userID)
		changed = true
	})
	return changed
}

// FinishHandoffCompaction clears a pending summarizer source and leaves the
// deterministic memo in place. An empty ReplaceCompactionPlaceholder must not
// be used for this: that call is the placeholder-failure path.
func (cm *ConversationMemory) FinishHandoffCompaction(userID, compactionID string) bool {
	if cm == nil || strings.TrimSpace(compactionID) == "" {
		return false
	}
	updated := false
	cm.checkpointLockedMutation(func() {
		if cm.sqliteActive() {
			sh := cm.metadataShard(userID)
			sh.mu.RLock()
			s := sh.sessions[userID]
			direct := s != nil && !s.entriesLoaded
			sh.mu.RUnlock()
			if direct {
				changed, err := cm.updateCompactionEntrySQLite(userID, compactionID, "", false)
				if err != nil {
					log.Printf("[ConversationMemory] SQLite finish compaction failed user=%q id=%q err=%v", userID, compactionID, err)
					return
				}
				if changed {
					updated = true
					cm.noteDirectEntryUpdateSQLite(userID, time.Now())
				}
				return
			}
		}
		if !cm.ensureSessionEntriesLoaded(userID) {
			return
		}
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			sh.mu.Unlock()
			return
		}
		cloned := false
		for i := range s.entries {
			if s.entries[i].CompactionID != compactionID {
				continue
			}
			if strings.TrimSpace(s.entries[i].CompactionSource) == "" {
				continue
			}
			// s.entries and persistedEntries share one slice after a lazy
			// load; clone before the first in-place edit so the next flush
			// diff still sees this rewrite as a change.
			if !cloned {
				s.entries = append([]ConversationEntry(nil), s.entries...)
				cloned = true
			}
			s.entries[i].CompactionSource = ""
			updated = true
		}
		if updated {
			now := time.Now()
			s.lastAccess = now
			s.entryCacheAt = now
		}
		sh.mu.Unlock()
		if updated {
			cm.markSessionDirty(userID)
		}
	})
	return updated
}

// ReplaceCompactionPlaceholder writes an async checkpoint summary onto the
// separator entry with compactionID. An empty content clears the pending
// source and leaves the placeholder text. Entries whose source is already
// cleared are left alone. Newer messages are not rewritten.
func (cm *ConversationMemory) ReplaceCompactionPlaceholder(userID, compactionID, content string) bool {
	if cm == nil || strings.TrimSpace(compactionID) == "" {
		return false
	}
	updated := false
	cm.checkpointLockedMutation(func() {
		if cm.sqliteActive() {
			sh := cm.metadataShard(userID)
			sh.mu.RLock()
			s := sh.sessions[userID]
			direct := s != nil && !s.entriesLoaded
			sh.mu.RUnlock()
			if direct {
				changed, err := cm.updateCompactionEntrySQLite(userID, compactionID, content, true)
				if err != nil {
					log.Printf("[ConversationMemory] SQLite replace compaction failed user=%q id=%q err=%v", userID, compactionID, err)
					return
				}
				if changed {
					updated = true
					cm.noteDirectEntryUpdateSQLite(userID, time.Now())
				}
				return
			}
		}
		if !cm.ensureSessionEntriesLoaded(userID) {
			return
		}
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			sh.mu.Unlock()
			return
		}
		cloned := false
		for i := range s.entries {
			if s.entries[i].CompactionID != compactionID {
				continue
			}
			if strings.TrimSpace(s.entries[i].CompactionSource) == "" {
				continue
			}
			// See FinishHandoffCompaction: clone before the first in-place
			// edit while the persisted baseline shares this slice.
			if !cloned {
				s.entries = append([]ConversationEntry(nil), s.entries...)
				cloned = true
			}
			if strings.TrimSpace(content) != "" {
				s.entries[i].Content = content
			}
			s.entries[i].CompactionSource = ""
			updated = true
		}
		if updated {
			now := time.Now()
			s.lastAccess = now
			s.entryCacheAt = now
		}
		sh.mu.Unlock()
		if updated {
			cm.markSessionDirty(userID)
		}
	})
	return updated
}

// adoptCompletedCompactionSummaries copies a finished checkpoint back onto a
// stale snapshot that still carries the placeholder source. Save then keeps
// the summary even if the caller loaded history before the async write landed.
func adoptCompletedCompactionSummaries(stored, incoming []ConversationEntry) []ConversationEntry {
	if len(stored) == 0 || len(incoming) == 0 {
		return incoming
	}
	completed := make(map[string]ConversationEntry)
	for _, entry := range stored {
		if entry.CompactionID == "" || strings.TrimSpace(entry.CompactionSource) != "" {
			continue
		}
		completed[entry.CompactionID] = entry
	}
	if len(completed) == 0 {
		return incoming
	}
	out := append([]ConversationEntry(nil), incoming...)
	for i := range out {
		if out[i].CompactionID == "" || strings.TrimSpace(out[i].CompactionSource) == "" {
			continue
		}
		done, ok := completed[out[i].CompactionID]
		if !ok {
			continue
		}
		out[i].Content = done.Content
		out[i].CompactionSource = ""
		out[i].CompactionFiles = done.CompactionFiles
	}
	return out
}

// saveEntriesLocked is Save's branch-preserving mutation. The caller must
// hold the owning user shard write lock.
func (cm *ConversationMemory) saveEntriesLocked(s *conversationSession, entries []ConversationEntry, now time.Time) {
	if s != nil {
		s.entryCacheAt = now
		s.entriesLoaded = true
	}
	if len(entries) == 0 {
		s.entries = nil
		s.activeBranchTipID = ""
		s.lastAccess = now
		return
	}
	hasBranchMetadata := false
	for _, entry := range entries {
		if entry.ID != "" {
			hasBranchMetadata = true
			break
		}
	}
	if !hasBranchMetadata {
		if all, tip, ok := mergeLinearEntriesIntoExistingTree(s.entries, s.activeBranchTipID, entries); ok {
			s.activeBranchTipID = tip
			s.entries = all
			s.lastAccess = now
			return
		}
		tree := NewConversationTree(entries)
		s.activeBranchTipID = tree.TipID()
		s.entries = tree.AllConversationEntries()
		s.lastAccess = now
		return
	}
	tree := NewConversationTreeWithTip(s.entries, s.activeBranchTipID)
	for _, entry := range entries {
		if entry.ID == "" {
			tree.Append(entry)
			continue
		}
		branchEntry := entryToBranchable(entry)
		if branchEntry.Timestamp == 0 {
			branchEntry.Timestamp = now.UnixMilli()
		}
		tree.entries[branchEntry.ID] = branchEntry
		if branchEntry.ParentID == "" && !containsString(tree.rootIDs, branchEntry.ID) {
			tree.rootIDs = append(tree.rootIDs, branchEntry.ID)
		}
		tree.tipID = branchEntry.ID
	}
	s.activeBranchTipID = tree.TipID()
	s.entries = tree.AllConversationEntries()
	s.lastAccess = now
}

// Append atomically appends entries to a user's conversation history.
// Unlike Load→append→Save, this is safe to call concurrently with Save
// because the read-modify-write happens under a single lock acquisition.
// Used by /btw side queries that run concurrently with the main agent loop.
func (cm *ConversationMemory) Append(userID string, entries ...ConversationEntry) {
	if len(entries) == 0 {
		return
	}
	cm.checkpointLockedMutation(func() {
		entries = deduplicateAdjacentAssistantEntriesForActiveBranch(entries)
		if len(entries) == 0 {
			return
		}
		now := time.Now()
		if cm.sqliteActive() {
			if handled, err := cm.appendSQLiteUnloaded(userID, entries, now); handled {
				if err == nil {
					return
				}
				log.Printf("[ConversationMemory] SQLite direct append failed user=%q err=%v; falling back to full load", userID, err)
			}
		}
		if !cm.ensureSessionEntriesLoaded(userID) {
			log.Printf("[ConversationMemory] Append skipped: transcript load failed user=%q", userID)
			return
		}
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			s = &conversationSession{entriesLoaded: true}
			sh.sessions[userID] = s
		}
		tree := NewConversationTreeWithTip(s.entries, s.activeBranchTipID)
		for _, entry := range entries {
			tree.Append(entry)
		}
		s.activeBranchTipID = tree.TipID()
		s.entries = tree.AllConversationEntries()
		s.lastAccess = now
		s.entryCacheAt = now
		s.entriesLoaded = true
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

// SetActiveBranchTip rewinds or switches the visible conversation branch while
// keeping every node in the tree.
func (cm *ConversationMemory) SetActiveBranchTip(userID, tipID string) bool {
	changed := false
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		defer sh.mu.Unlock()
		s := sh.sessions[userID]
		if s == nil {
			return
		}
		if cm.sqliteReadable() && !s.entriesLoaded {
			_, found, err := cm.sqlite.loadEntry(userID, tipID)
			if err != nil || !found {
				return
			}
			s.activeBranchTipID = tipID
		} else {
			tree := NewConversationTreeWithTip(s.entries, s.activeBranchTipID)
			if !tree.BranchAt(tipID) {
				return
			}
			s.activeBranchTipID = tree.TipID()
		}
		s.lastAccess = time.Now()
		cm.markSessionDirty(userID)
		changed = true
	})
	return changed
}

// DeduplicateAdjacentAssistantEntries removes exact adjacent assistant text
// duplicates. Streaming UI reconciliation and final response persistence can
// occasionally race and hand the same completed message back twice; keeping both
// pollutes future prompts and makes the assistant repeat stale task summaries.
func DeduplicateAdjacentAssistantEntries(entries []ConversationEntry) []ConversationEntry {
	return deduplicateAdjacentAssistantEntries(entries, false)
}

func deduplicateAdjacentAssistantEntriesForActiveBranch(entries []ConversationEntry) []ConversationEntry {
	return deduplicateAdjacentAssistantEntries(entries, true)
}

func deduplicateAdjacentAssistantEntries(entries []ConversationEntry, respectBranchMetadata bool) []ConversationEntry {
	if len(entries) < 2 {
		return entries
	}
	dupAt := -1
	for i := 1; i < len(entries); i++ {
		if isDuplicateAssistantEntry(entries[i-1], entries[i], respectBranchMetadata) {
			dupAt = i
			break
		}
	}
	if dupAt < 0 {
		return entries
	}
	result := make([]ConversationEntry, 0, len(entries)-1)
	result = append(result, entries[:dupAt]...)
	for _, entry := range entries[dupAt:] {
		if len(result) > 0 && isDuplicateAssistantEntry(result[len(result)-1], entry, respectBranchMetadata) {
			// The later copy can be the turn that received the stop code.
			// Dropping it must not drop that outcome.
			if result[len(result)-1].TerminalClass == "" && strings.TrimSpace(entry.TerminalClass) != "" {
				result[len(result)-1].TerminalClass = entry.TerminalClass
			}
			if result[len(result)-1].CancelSource == "" && strings.TrimSpace(entry.CancelSource) != "" {
				result[len(result)-1].CancelSource = entry.CancelSource
			}
			continue
		}
		result = append(result, entry)
	}
	return result
}

func isDuplicateAssistantEntry(left, right ConversationEntry, respectBranchMetadata bool) bool {
	if left.Role != "assistant" || right.Role != "assistant" {
		return false
	}
	if respectBranchMetadata && (left.ID != "" || right.ID != "") {
		return left.ID != "" &&
			right.ID != "" &&
			left.ID == right.ID &&
			left.ParentID == right.ParentID
	}
	if left.ToolCalls != nil || right.ToolCalls != nil || left.ToolCallID != "" || right.ToolCallID != "" {
		return false
	}
	leftText, leftOK := left.Content.(string)
	rightText, rightOK := right.Content.(string)
	if !leftOK || !rightOK {
		return false
	}
	return strings.TrimSpace(leftText) != "" && strings.TrimSpace(leftText) == strings.TrimSpace(rightText)
}

func mergeLinearEntriesIntoExistingTree(all []ConversationEntry, activeTipID string, entries []ConversationEntry) ([]ConversationEntry, string, bool) {
	if len(all) == 0 || len(entries) == 0 {
		return nil, "", false
	}
	tree := NewConversationTreeWithTip(all, activeTipID)
	active := tree.ActiveBranch()
	if len(active) == 0 {
		return nil, "", false
	}
	common := 0
	for common < len(entries) && common < len(active) && sameConversationEntryPayload(entries[common], active[common]) {
		common++
	}
	if common == 0 {
		return nil, "", false
	}
	// A tool-batch checkpoint stores this turn before the loop knows it
	// stopped. The later save carries the same lines plus the terminal
	// class. Matching only the model payload would keep the unstamped
	// copy and the outcome would not survive reopen.
	for i := 0; i < common; i++ {
		if class := strings.TrimSpace(entries[i].TerminalClass); class != "" && active[i].TerminalClass != class {
			if node := tree.entries[active[i].ID]; node != nil {
				node.TerminalClass = class
			}
		}
		if source := strings.TrimSpace(entries[i].CancelSource); source != "" && active[i].CancelSource != source {
			if node := tree.entries[active[i].ID]; node != nil {
				node.CancelSource = source
			}
		}
	}
	if !tree.BranchAt(active[common-1].ID) {
		return nil, "", false
	}
	for _, entry := range entries[common:] {
		tree.Append(entry)
	}
	return tree.AllConversationEntries(), tree.TipID(), true
}

func sameConversationEntryPayload(left, right ConversationEntry) bool {
	return left.Role == right.Role &&
		reflect.DeepEqual(left.Content, right.Content) &&
		left.ReasoningContent == right.ReasoningContent &&
		reflect.DeepEqual(left.ToolCalls, right.ToolCalls) &&
		left.ToolCallID == right.ToolCallID &&
		left.ToolName == right.ToolName &&
		left.ToolOutcome == right.ToolOutcome &&
		left.FailureKind == right.FailureKind
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// Clear removes all conversation data for a user.
func (cm *ConversationMemory) Clear(userID string) {
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		delete(sh.sessions, userID)
		sh.mu.Unlock()
		// Drop the side file too. Leaving it in place reloads the cleared
		// transcript on the next start, because the shared snapshot no longer
		// has this owner to win the timestamp check.
		cm.forgetDetachedSession(userID)
		if cm.sqliteActive() {
			cm.markSessionDeleted(userID)
			return
		}
		cm.markDirtyAndScheduleFlush()
	})
}

// LastAccessTime returns the last access time for a user's session.
func (cm *ConversationMemory) LastAccessTime(userID string) time.Time {
	sh := cm.metadataShard(userID)
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	if s, ok := sh.sessions[userID]; ok {
		return s.lastAccess
	}
	return time.Time{}
}

// --- Unfinished task slot methods ---

func (cm *ConversationMemory) GetUnfinishedSlot(userID string) *UnfinishedTaskSlot {
	sh := cm.metadataShard(userID)
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	s := sh.sessions[userID]
	if s == nil {
		return nil
	}
	return CloneUnfinishedTaskSlot(s.unfinishedSlot)
}

// UnfinishedSlots returns a stable snapshot of recovery slots for startup UI
// projection. It never binds or resumes a slot.
func (cm *ConversationMemory) UnfinishedSlots() []*UnfinishedTaskSlot {
	cm.ensureLoaded()
	slots := make([]*UnfinishedTaskSlot, 0)
	for _, sh := range cm.shards {
		sh.mu.RLock()
		for _, s := range sh.sessions {
			if s == nil {
				continue
			}
			if s.unfinishedSlot != nil {
				slots = append(slots, CloneUnfinishedTaskSlot(s.unfinishedSlot))
			}
			for _, slot := range s.recoverySlots {
				slots = append(slots, CloneUnfinishedTaskSlot(slot))
			}
		}
		sh.mu.RUnlock()
	}
	return slots
}

func cloneRecoverySlots(slots []*UnfinishedTaskSlot) []*UnfinishedTaskSlot {
	if len(slots) == 0 {
		return nil
	}
	clones := make([]*UnfinishedTaskSlot, 0, len(slots))
	for _, slot := range slots {
		clones = append(clones, CloneUnfinishedTaskSlot(slot))
	}
	return clones
}

func queueUnfinishedSlotLocked(s *conversationSession, slot *UnfinishedTaskSlot) {
	if s == nil || slot == nil {
		return
	}
	if s.unfinishedSlot != nil && s.unfinishedSlot.SlotID == slot.SlotID {
		s.unfinishedSlot = slot
		return
	}
	for i, queued := range s.recoverySlots {
		if queued != nil && queued.SlotID == slot.SlotID {
			s.recoverySlots = append(s.recoverySlots[:i], s.recoverySlots[i+1:]...)
			break
		}
	}
	if unfinishedSlotIsPendingDecision(s.unfinishedSlot) {
		s.recoverySlots = append(s.recoverySlots, s.unfinishedSlot)
	}
	s.unfinishedSlot = slot
}

func promoteNextRecoverySlotLocked(s *conversationSession) {
	if s == nil {
		return
	}
	droppedID := ""
	if s.unfinishedSlot != nil {
		droppedID = s.unfinishedSlot.SlotID
	}
	if s.activeSlotID == "" || s.activeSlotID == droppedID {
		s.activeSlotID = ""
	}
	s.unfinishedSlot = nil
	for len(s.recoverySlots) > 0 {
		last := len(s.recoverySlots) - 1
		slot := s.recoverySlots[last]
		s.recoverySlots = s.recoverySlots[:last]
		if unfinishedSlotIsPendingDecision(slot) {
			s.unfinishedSlot = slot
			return
		}
	}
}

func (cm *ConversationMemory) ActiveUnfinishedSlot(userID string) *UnfinishedTaskSlot {
	sh := cm.metadataShard(userID)
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	s := sh.sessions[userID]
	if s == nil || s.unfinishedSlot == nil || strings.TrimSpace(s.activeSlotID) == "" {
		return nil
	}
	if s.unfinishedSlot.SlotID != s.activeSlotID {
		return nil
	}
	return CloneUnfinishedTaskSlot(s.unfinishedSlot)
}

func (cm *ConversationMemory) UpsertUnfinishedSlot(userID string, slot *UnfinishedTaskSlot) {
	if slot == nil {
		return
	}
	clone := CloneUnfinishedTaskSlot(slot)
	if strings.TrimSpace(clone.UserID) == "" {
		clone.UserID = userID
	}
	if clone.CreatedAt.IsZero() {
		clone.CreatedAt = time.Now()
	}
	clone.UpdatedAt = time.Now()
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			s = &conversationSession{entriesLoaded: true}
			sh.sessions[userID] = s
		}
		queueUnfinishedSlotLocked(s, clone)
		if s.lastAccess.IsZero() {
			s.lastAccess = time.Now()
		}
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

// ReplaceInFlightWithUnfinishedSlot atomically records a recovery slot and
// clears the marker. Older pending work stays queued behind the newer snapshot.
func (cm *ConversationMemory) ReplaceInFlightWithUnfinishedSlot(userID string, slot *UnfinishedTaskSlot) bool {
	if slot == nil {
		return false
	}
	clone := CloneUnfinishedTaskSlot(slot)
	if strings.TrimSpace(clone.UserID) == "" {
		clone.UserID = userID
	}
	now := time.Now()
	if clone.CreatedAt.IsZero() {
		clone.CreatedAt = now
	}
	clone.UpdatedAt = now
	replaced := false
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			s = &conversationSession{entriesLoaded: true}
			sh.sessions[userID] = s
		}
		queueUnfinishedSlotLocked(s, clone)
		s.activeSlotID = ""
		clearInFlightFields(s)
		s.lastAccess = now
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
		replaced = true
	})
	return replaced
}

func (cm *ConversationMemory) BindUnfinishedSlot(userID, slotID string) bool {
	slotID = strings.TrimSpace(slotID)
	if slotID == "" {
		return false
	}
	bound := false
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil || s.unfinishedSlot == nil {
			sh.mu.Unlock()
			return
		}
		if s.unfinishedSlot.SlotID != slotID {
			for _, queued := range s.recoverySlots {
				if queued != nil && queued.SlotID == slotID {
					queueUnfinishedSlotLocked(s, queued)
					break
				}
			}
			if s.unfinishedSlot.SlotID != slotID {
				sh.mu.Unlock()
				return
			}
		}
		now := time.Now()
		s.activeSlotID = slotID
		s.unfinishedSlot.Status = UnfinishedTaskSlotStatusResumed
		s.unfinishedSlot.BoundAt = now
		s.unfinishedSlot.UpdatedAt = now
		s.lastAccess = now
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
		bound = true
	})
	return bound
}

func (cm *ConversationMemory) ClearActiveSlot(userID string) {
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		if s := sh.sessions[userID]; s != nil {
			s.activeSlotID = ""
			s.lastAccess = time.Now()
		}
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

func (cm *ConversationMemory) DismissUnfinishedSlot(userID, slotID string) {
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		if s := sh.sessions[userID]; s != nil {
			slotID = strings.TrimSpace(slotID)
			if slotID == "" {
				s.recoverySlots = nil
				s.activeSlotID = ""
				promoteNextRecoverySlotLocked(s)
			} else if s.unfinishedSlot != nil && s.unfinishedSlot.SlotID == slotID {
				promoteNextRecoverySlotLocked(s)
			} else {
				for i, slot := range s.recoverySlots {
					if slot != nil && slot.SlotID == slotID {
						s.recoverySlots = append(s.recoverySlots[:i], s.recoverySlots[i+1:]...)
						break
					}
				}
			}
			s.lastAccess = time.Now()
		}
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

func (cm *ConversationMemory) CompleteUnfinishedSlot(userID, slotID string) {
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		if s := sh.sessions[userID]; s != nil && s.unfinishedSlot != nil {
			if slotID == "" || s.unfinishedSlot.SlotID == strings.TrimSpace(slotID) {
				promoteNextRecoverySlotLocked(s)
				s.lastAccess = time.Now()
			}
		}
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

func (cm *ConversationMemory) ClearConversationButKeepSlot(userID string) {
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			sh.mu.Unlock()
			return
		}
		now := time.Now()
		cm.clearSessionEntriesLocked(s)
		s.activeBranchTipID = ""
		s.activeSlotID = ""
		s.lastAccess = now
		s.entryCacheAt = now
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

func (cm *ConversationMemory) ClearConversationAndDismissSlot(userID string) {
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			sh.mu.Unlock()
			return
		}
		now := time.Now()
		cm.clearSessionEntriesLocked(s)
		s.activeBranchTipID = ""
		s.unfinishedSlot = nil
		s.recoverySlots = nil
		s.activeSlotID = ""
		s.lastAccess = now
		s.entryCacheAt = now
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

// clearSessionEntriesLocked drops the in-memory transcript. On SQLite the
// flush marks the session for a full node delete, so a lazily loaded session
// does not have to read the whole transcript back just to clear it. The caller
// holds the owning shard lock.
func (cm *ConversationMemory) clearSessionEntriesLocked(s *conversationSession) {
	s.entries = nil
	s.persistedEntries = nil
	s.persistedRawEntries = nil
	s.entryOrder = nil
	s.entriesLoaded = true
	if cm.sqliteActive() {
		s.clearEntries = true
	}
}

// --- In-flight task marker ---
//
// The in-flight task marker tracks an agent loop that has produced
// recoverable intermediate state. It is set lazily after useful tool work is
// committed to history, then cleared at the END (normal exit, cancel,
// max-rounds, etc.). A loop that returns with a required effect still open
// releases this run's lock and leaves the unfinished slot. An unreviewed
// external send stays after the loop returns: the next message must not
// replay it. If the process is killed, the marker remains on disk. On the
// next app startup, that leftover marker means the previous task was
// interrupted abnormally, and the conversation history should be treated as
// an incomplete task regardless of what the user's next message says.

// SetInFlightTask marks recoverable in-flight work for this user. The task
// string is a brief description (e.g., the user's original request,
// truncated). Callers that need crash recovery should follow this with a
// synchronous FlushNow().
//
// Optional args are kept for older call sites: projectPath[0] records the
// project path and projectPath[1], when supplied, records the loop run ID. New
// code should prefer SetInFlightTaskForRun for clarity.
func (cm *ConversationMemory) SetInFlightTask(userID, task string, projectPath ...string) {
	runID := ""
	if len(projectPath) > 1 {
		runID = projectPath[1]
	}
	path := ""
	if len(projectPath) > 0 {
		path = projectPath[0]
	}
	cm.SetInFlightTaskForRun(userID, task, path, runID)
}

func (cm *ConversationMemory) SetInFlightTaskForRun(userID, task, projectPath, runID string) {
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			s = &conversationSession{entriesLoaded: true}
			sh.sessions[userID] = s
		}
		now := time.Now()
		s.inFlightTask = task
		s.inFlightSetAt = now
		s.inFlightProjectPath = projectPath
		s.inFlightRunID = strings.TrimSpace(runID)
		s.inFlightSequence = 0
		s.inFlightLastTool = ""
		s.inFlightSideEffect = ""
		s.inFlightMailboxResultBaseline = 0
		s.inFlightMailboxBaselineSet = false
		s.inFlightMailboxUncertainDropped = false
		s.lastAccess = now
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
}

// PersistInFlightCheckpoint writes the complete conversation and recovery
// marker under a single user-shard lock, then synchronously persists that
// snapshot. This prevents intentionally creating a marker-only recovery state.
func (cm *ConversationMemory) PersistInFlightCheckpoint(userID string, entries []ConversationEntry, task, projectPath, runID string, checkpoint InFlightCheckpoint) error {
	cm.ensureLoaded()
	cm.checkpointMu.Lock()
	defer cm.checkpointMu.Unlock()
	return cm.persistInFlightCheckpointLocked(userID, entries, task, projectPath, runID, checkpoint)
}

func (cm *ConversationMemory) persistInFlightCheckpointLocked(userID string, entries []ConversationEntry, task, projectPath, runID string, checkpoint InFlightCheckpoint) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("%w: empty run ID", ErrInFlightCheckpointRunConflict)
	}
	entries = deduplicateAdjacentAssistantEntriesForActiveBranch(entries)
	if cm.sqliteActive() {
		if handled, err := cm.persistInFlightCheckpointSQLiteUnloaded(userID, entries, task, projectPath, runID, checkpoint); handled {
			return err
		}
	}
	if !cm.ensureSessionEntriesLoaded(userID) {
		return fmt.Errorf("conversation memory: transcript load failed for %q", userID)
	}
	sh := cm.shardNoWait(userID)
	sh.mu.Lock()
	s := sh.sessions[userID]
	createdSession := false
	if s == nil {
		s = &conversationSession{entriesLoaded: true}
		sh.sessions[userID] = s
		createdSession = true
	}
	// A synthetic slot promoted from this same run is not a user decision.
	// Lease expiry can fire while the run is still inside a long model call;
	// the next checkpoint of that run supersedes the slot. A slot from another
	// run, or one the user has not answered, still blocks the write.
	sameRunSlot := pendingSameRunRecoverySlot(s.unfinishedSlot, inFlightRunScopeKey(runID))
	if unfinishedSlotIsPendingDecision(s.unfinishedSlot) && !sameRunSlot {
		slotID := s.unfinishedSlot.SlotID
		if createdSession {
			delete(sh.sessions, userID)
		}
		sh.mu.Unlock()
		return fmt.Errorf("%w: user=%q pending_slot=%q", ErrInFlightCheckpointRunConflict, userID, slotID)
	}
	if existingTask := strings.TrimSpace(s.inFlightTask); existingTask != "" && strings.TrimSpace(s.inFlightRunID) != runID {
		ownerRunID := strings.TrimSpace(s.inFlightRunID)
		if createdSession {
			delete(sh.sessions, userID)
		}
		sh.mu.Unlock()
		return fmt.Errorf("%w: user=%q checkpoint_run=%q owner_run=%q", ErrInFlightCheckpointRunConflict, userID, runID, ownerRunID)
	}
	before := cloneConversationSession(s)
	now := time.Now()
	cm.saveEntriesLocked(s, entries, now)
	// A later tool in this run must not erase an uncertain external send.
	// History and the sequence still advance; only that evidence stays.
	// Lease expiry moves that evidence onto the slot and clears the marker,
	// so a continuing checkpoint has to read it before dropping the slot.
	incomingTool := strings.TrimSpace(checkpoint.LastToolName)
	incomingEffect := strings.TrimSpace(checkpoint.SideEffectState)
	lastTool := incomingTool
	sideEffect := incomingEffect
	if s.inFlightRunID == runID && ExternalSendCheckpointEvidence(s.inFlightLastTool, s.inFlightSideEffect) {
		lastTool = s.inFlightLastTool
		sideEffect = s.inFlightSideEffect
	} else if sameRunSlot && ExternalSendCheckpointEvidence(s.unfinishedSlot.LastToolName, s.unfinishedSlot.SideEffectState) {
		lastTool = s.unfinishedSlot.LastToolName
		sideEffect = s.unfinishedSlot.SideEffectState
	}
	// Lease expiry moved a dropped delivery onto the slot and cleared the
	// marker. This continuing checkpoint is about to drop that slot, so the
	// flag has to come back first. A later known result must not retire it.
	if sameRunSlot && s.unfinishedSlot.MailboxUncertainDropped {
		s.inFlightMailboxUncertainDropped = true
	}
	// The pre-tool marker is provisional. mailbox_send and mailbox_delete
	// record external_uncertain before the call, including when the host
	// refuses before any server is contacted. Once this checkpoint has put
	// a new known result for that tool on the active branch, that latch is
	// stale. A confirmation card that is still visible has not contacted the
	// server and does not keep the latch. A new confirmation card is not this
	// call's result. A trimmed checkpoint can drop
	// older rows, so a smaller count is not evidence that this call failed
	// to report. The checkpoint being written is the remaining effect: a
	// channel send, a still-open mailbox call, a local edit, or no external
	// effect. A missing result stays latched: the process may have died
	// during SMTP or IMAP. A known result from an earlier call is not this
	// call's outcome. A transport-uncertain result that left the active
	// branch is remembered on the marker. A confirmation card is not: SMTP
	// or IMAP has not been attempted. The next checkpoint no longer contains
	// that row, and a later known result must not retire the delivery.
	previousActive := activeCheckpointEntries(before)
	currentActive := activeCheckpointEntries(s)
	if mailboxUncertainLeftActiveBranch(lastTool, previousActive, currentActive) {
		s.inFlightMailboxUncertainDropped = true
	}
	if !s.inFlightMailboxUncertainDropped && retireProvisionalMailboxLatch(lastTool, sideEffect, previousActive, currentActive) {
		lastTool, sideEffect = remainingEffectAfterMailboxLatch(incomingTool, incomingEffect, lastTool, previousActive, currentActive)
	}
	// A current-channel send_file is latched external_uncertain before the
	// call, the same way a mailbox send is. Once this checkpoint has the
	// commit that attaches the file to this chat, that latch is stale. The
	// sentence says this is not a send. im_message and send_to_im do not
	// retire here. A send_file result that is not that commit stays latched.
	// A consumed-grant denial does not, once a current-channel commit is
	// already on the branch: the denial did not send. An older send_file
	// that is still on the branch belongs to an earlier call and does not
	// keep this one.
	if !s.inFlightMailboxUncertainDropped && retireProvisionalCurrentChannelAttach(lastTool, sideEffect, previousActive, currentActive) {
		lastTool, sideEffect = remainingEffectAfterMailboxLatch(incomingTool, incomingEffect, lastTool, previousActive, currentActive)
	}
	noteMailboxLatchBaseline(s, lastTool, sideEffect)
	if sameRunSlot {
		dropUnfinishedSlotLocked(s)
	}
	s.inFlightTask = task
	s.inFlightProjectPath = projectPath
	s.inFlightSetAt = now
	s.inFlightRunID = runID
	s.inFlightSequence = checkpoint.Sequence
	s.inFlightLastTool = lastTool
	s.inFlightSideEffect = sideEffect
	candidate := cloneConversationSession(s)
	sh.mu.Unlock()
	if err := cm.FlushUser(userID); err != nil {
		cm.restoreCheckpointMutation(userID, before, candidate, createdSession)
		return err
	}
	return nil
}

// RetireUserCancelCheckpoint drops this run's in-flight marker and any pending
// recovery slot promoted from that same run. An empty run ID is refused so a
// missing identifier cannot clear another run. A crash that never reaches
// this call still promotes on the next launch.
func (cm *ConversationMemory) RetireUserCancelCheckpoint(userID, runID string) error {
	if cm == nil {
		return nil
	}
	cm.ensureLoaded()
	cm.checkpointMu.Lock()
	defer cm.checkpointMu.Unlock()
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil
	}
	scope := inFlightRunScopeKey(runID)
	sh := cm.metadataShard(userID)
	sh.mu.Lock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.Unlock()
		return nil
	}
	clearMarker := s.inFlightRunID == runID
	clearSlot := pendingSameRunRecoverySlot(s.unfinishedSlot, scope)
	if !clearMarker && !clearSlot {
		sh.mu.Unlock()
		return nil
	}
	before := cloneConversationSession(s)
	if clearMarker {
		clearInFlightFields(s)
	}
	if clearSlot {
		dropUnfinishedSlotLocked(s)
	}
	candidate := cloneConversationSession(s)
	sh.mu.Unlock()
	if err := cm.FlushUser(userID); err != nil {
		cm.restoreCheckpointMutation(userID, before, candidate, false)
		return err
	}
	return nil
}

func dropUnfinishedSlotLocked(s *conversationSession) {
	if s == nil || s.unfinishedSlot == nil {
		return
	}
	promoteNextRecoverySlotLocked(s)
}

func pendingSameRunRecoverySlot(slot *UnfinishedTaskSlot, scope string) bool {
	if slot == nil || scope == "" || slot.EvidenceScopeKey != scope || !unfinishedSlotIsPendingDecision(slot) {
		return false
	}
	return slot.Source == UnfinishedTaskSlotSourceInFlightLeaseExpired || slot.Source == UnfinishedTaskSlotSourceInFlightRecovery
}

// CompleteInFlightCheckpointForRun clears the marker only when the same run
// still owns it, then durably flushes the transition. It closes the window
// where a normal completion could otherwise leave a stale marker on disk.
//
// Lease expiry can already have consumed the marker and published a recovery
// slot for this run. Completion still owns that slot: the run finished, so
// the slot is not an unfinished task. A marker owned by a newer run is left
// alone.
func (cm *ConversationMemory) CompleteInFlightCheckpointForRun(userID, runID string) error {
	cm.ensureLoaded()
	cm.checkpointMu.Lock()
	defer cm.checkpointMu.Unlock()
	runID = strings.TrimSpace(runID)
	sh := cm.metadataShard(userID)
	sh.mu.Lock()
	s := sh.sessions[userID]
	if s == nil || runID == "" {
		sh.mu.Unlock()
		return nil
	}
	ownsMarker := s.inFlightRunID == runID
	clearSlot := runID != "" && pendingSameRunRecoverySlot(s.unfinishedSlot, inFlightRunScopeKey(runID))
	markerLive := s.inFlightTask != "" || s.inFlightProjectPath != "" || !s.inFlightSetAt.IsZero() || s.inFlightRunID != ""
	if !ownsMarker && !clearSlot {
		sh.mu.Unlock()
		return nil
	}
	if ownsMarker && !markerLive && !clearSlot {
		sh.mu.Unlock()
		return nil
	}
	before := cloneConversationSession(s)
	// A dropped uncertain mailbox result is still unresolved. Completing the
	// marker here would let the next message send again.
	if ownsMarker && s.inFlightMailboxUncertainDropped {
		sh.mu.Unlock()
		return nil
	}
	if clearSlot && s.unfinishedSlot != nil && s.unfinishedSlot.MailboxUncertainDropped {
		sh.mu.Unlock()
		return nil
	}
	if ownsMarker {
		clearInFlightFields(s)
	}
	if clearSlot {
		dropUnfinishedSlotLocked(s)
	}
	candidate := cloneConversationSession(s)
	sh.mu.Unlock()
	if err := cm.FlushUser(userID); err != nil {
		cm.restoreCheckpointMutation(userID, before, candidate, false)
		return err
	}
	return nil
}

// ReleaseInFlightRunLock clears this run's checkpoint lock and flushes that
// transition. The unfinished slot stays: a required effect can still be open,
// and the slot is the record the next turn resumes. An unreviewed external
// send and a dropped uncertain mailbox stay on the marker. A different run's
// lock is left alone.
func (cm *ConversationMemory) ReleaseInFlightRunLock(userID, runID string) error {
	_, err := cm.releaseNonSendInFlightLock(userID, strings.TrimSpace(runID), true)
	return err
}

// ReleaseHiddenNonSendLock clears a returned run's checkpoint lock when an
// unfinished slot already records the interruption. The slot stays. An
// unreviewed external send stays. The released run id is empty when nothing
// was cleared.
func (cm *ConversationMemory) ReleaseHiddenNonSendLock(userID string) (string, error) {
	return cm.releaseNonSendInFlightLock(userID, "", false)
}

func (cm *ConversationMemory) releaseNonSendInFlightLock(userID, runID string, matchRun bool) (string, error) {
	if cm == nil {
		return "", nil
	}
	if matchRun && runID == "" {
		return "", nil
	}
	cm.ensureLoaded()
	cm.checkpointMu.Lock()
	defer cm.checkpointMu.Unlock()
	sh := cm.metadataShard(userID)
	sh.mu.Lock()
	s := sh.sessions[userID]
	if s == nil || !inFlightMarkerLive(s) {
		sh.mu.Unlock()
		return "", nil
	}
	if matchRun && s.inFlightRunID != runID {
		sh.mu.Unlock()
		return "", nil
	}
	// A marker with no slot is the crash record. Only a slot that already
	// records the interruption may hide it. Completion of that slot removes
	// it; a completed row does not hide a newer crash.
	if !matchRun && !slotHidesInFlightLock(s.unfinishedSlot) {
		sh.mu.Unlock()
		return "", nil
	}
	if s.inFlightMailboxUncertainDropped || ExternalSendCheckpointEvidence(s.inFlightLastTool, s.inFlightSideEffect) {
		sh.mu.Unlock()
		return "", nil
	}
	owner := s.inFlightRunID
	before := cloneConversationSession(s)
	clearInFlightFields(s)
	s.lastAccess = time.Now()
	candidate := cloneConversationSession(s)
	sh.mu.Unlock()
	if err := cm.FlushUser(userID); err != nil {
		cm.restoreCheckpointMutation(userID, before, candidate, false)
		return "", err
	}
	return owner, nil
}

func slotHidesInFlightLock(slot *UnfinishedTaskSlot) bool {
	return slot != nil && slot.Status != UnfinishedTaskSlotStatusCompleted
}

func inFlightMarkerLive(s *conversationSession) bool {
	if s == nil {
		return false
	}
	return strings.TrimSpace(s.inFlightTask) != "" || strings.TrimSpace(s.inFlightProjectPath) != "" || !s.inFlightSetAt.IsZero() || strings.TrimSpace(s.inFlightRunID) != ""
}

func clearInFlightFields(s *conversationSession) {
	if s == nil {
		return
	}
	s.inFlightTask = ""
	s.inFlightProjectPath = ""
	s.inFlightSetAt = time.Time{}
	s.inFlightRunID = ""
	s.inFlightSequence = 0
	s.inFlightLastTool = ""
	s.inFlightSideEffect = ""
	s.inFlightMailboxResultBaseline = 0
	s.inFlightMailboxBaselineSet = false
	s.inFlightMailboxUncertainDropped = false
}

// SaveAndCompleteInFlightCheckpointForRun atomically replaces a run's
// conversation history and retires that same run's in-flight marker before
// synchronously writing the snapshot. It is for interactive pauses whose
// paired tool result becomes the durable continuation state; writing history
// and clearing the pre-tool marker as separate transitions can otherwise
// resurrect a duplicate crash-recovery card after restart.
func (cm *ConversationMemory) SaveAndCompleteInFlightCheckpointForRun(userID, runID string, entries []ConversationEntry) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("%w: empty run ID", ErrInFlightCheckpointRunConflict)
	}
	entries = deduplicateAdjacentAssistantEntriesForActiveBranch(entries)
	cm.ensureLoaded()
	cm.checkpointMu.Lock()
	defer cm.checkpointMu.Unlock()

	if cm.sqliteActive() {
		if handled, err := cm.saveAndCompleteInFlightCheckpointSQLiteUnloaded(userID, runID, entries); handled {
			return err
		}
	}
	if !cm.ensureSessionEntriesLoaded(userID) {
		return fmt.Errorf("conversation memory: transcript load failed for %q", userID)
	}
	sh := cm.shardNoWait(userID)
	sh.mu.Lock()
	s := sh.sessions[userID]
	createdSession := false
	if s == nil {
		s = &conversationSession{entriesLoaded: true}
		sh.sessions[userID] = s
		createdSession = true
	}
	if unfinishedSlotIsPendingDecision(s.unfinishedSlot) &&
		!pendingSameRunRecoverySlot(s.unfinishedSlot, inFlightRunScopeKey(runID)) {
		slotID := s.unfinishedSlot.SlotID
		if createdSession {
			delete(sh.sessions, userID)
		}
		sh.mu.Unlock()
		return fmt.Errorf("%w: user=%q pending_slot=%q", ErrInFlightCheckpointRunConflict, userID, slotID)
	}
	if existingTask := strings.TrimSpace(s.inFlightTask); existingTask != "" && strings.TrimSpace(s.inFlightRunID) != runID {
		ownerRunID := strings.TrimSpace(s.inFlightRunID)
		if createdSession {
			delete(sh.sessions, userID)
		}
		sh.mu.Unlock()
		return fmt.Errorf("%w: user=%q completion_run=%q owner_run=%q", ErrInFlightCheckpointRunConflict, userID, runID, ownerRunID)
	}
	before := cloneConversationSession(s)
	now := time.Now()
	cm.saveEntriesLocked(s, entries, now)
	// The ask-user pause returns before turn-end completion. A delivery that
	// may already have landed has to become a review slot first; clearing
	// only the marker would let the next message send again.
	queueDroppedMailboxReviewLocked(s, userID, runID, now)
	if s.inFlightRunID == runID {
		s.inFlightTask = ""
		s.inFlightProjectPath = ""
		s.inFlightSetAt = time.Time{}
		s.inFlightRunID = ""
		s.inFlightSequence = 0
		s.inFlightLastTool = ""
		s.inFlightSideEffect = ""
		s.inFlightMailboxResultBaseline = 0
		s.inFlightMailboxBaselineSet = false
		s.inFlightMailboxUncertainDropped = false
	}
	// A synthetic slot for this exact run is not a user decision. The paired
	// pause is the durable state, so that slot goes away with the marker.
	// The slot just queued for a dropped delivery stays: the pause must not
	// forget a result the server may already have accepted.
	if slot := s.unfinishedSlot; pendingSameRunRecoverySlot(slot, inFlightRunScopeKey(runID)) && !slot.MailboxUncertainDropped {
		dropUnfinishedSlotLocked(s)
	}
	s.lastAccess = now
	candidate := cloneConversationSession(s)
	sh.mu.Unlock()
	if err := cm.FlushUser(userID); err != nil {
		cm.restoreCheckpointMutation(userID, before, candidate, createdSession)
		return err
	}
	return nil
}

// queueDroppedMailboxReviewLocked publishes a review slot for a mailbox
// result that left the active branch before this pause. The marker is cleared
// by the caller. The slot keeps MailboxUncertainDropped so a later known
// result cannot release it.
func queueDroppedMailboxReviewLocked(s *conversationSession, userID, runID string, now time.Time) {
	if s == nil || s.inFlightRunID != runID || !s.inFlightMailboxUncertainDropped {
		return
	}
	queueUnfinishedSlotLocked(s, &UnfinishedTaskSlot{
		SlotID:                   newRecoverySlotID("inflight-recovery", now),
		UserID:                   userID,
		ProjectPath:              s.inFlightProjectPath,
		Tool:                     "agent",
		Status:                   UnfinishedTaskSlotStatusInterrupted,
		Summary:                  "An uncertain mailbox result left the active branch. Review it before sending again.",
		LastTask:                 s.inFlightTask,
		ResumePrompt:             recoveryResumePrompt(s.inFlightSideEffect),
		Source:                   UnfinishedTaskSlotSourceInFlightRecovery,
		EvidenceScopeKey:         inFlightRunScopeKey(runID),
		LastCheckpointAt:         s.inFlightSetAt,
		LastToolName:             s.inFlightLastTool,
		SideEffectState:          s.inFlightSideEffect,
		RecoveryMode:             recoveryModeForSideEffect(s.inFlightSideEffect),
		MailboxResultBaseline:    s.inFlightMailboxResultBaseline,
		MailboxResultBaselineSet: s.inFlightMailboxBaselineSet,
		MailboxUncertainDropped:  true,
		CreatedAt:                now,
		UpdatedAt:                now,
	})
}

// cloneConversationSession snapshots the mutable state touched by a checkpoint
// operation. It is used only while checkpointMu serializes durable mutations.
func cloneConversationSession(s *conversationSession) *conversationSession {
	if s == nil {
		return nil
	}
	copy := *s
	copy.entries = append([]ConversationEntry(nil), s.entries...)
	copy.unfinishedSlot = CloneUnfinishedTaskSlot(s.unfinishedSlot)
	copy.recoverySlots = cloneRecoverySlots(s.recoverySlots)
	return &copy
}

// restoreCheckpointMutation rolls back only the parts that still match the
// failed candidate. Other mutations are allowed while FlushNow writes; blindly
// restoring the whole session here would erase a newer user turn, slot action,
// or lease update that happened during that write.
func (cm *ConversationMemory) restoreCheckpointMutation(userID string, before, candidate *conversationSession, createdSession bool) {
	sh := cm.metadataShard(userID)
	sh.mu.Lock()
	current := sh.sessions[userID]
	if current == nil || candidate == nil {
		sh.mu.Unlock()
		return
	}
	if createdSession && reflect.DeepEqual(current, candidate) {
		delete(sh.sessions, userID)
		sh.mu.Unlock()
		return
	}
	if before != nil {
		if reflect.DeepEqual(current.entries, candidate.entries) && current.activeBranchTipID == candidate.activeBranchTipID {
			current.entries = append([]ConversationEntry(nil), before.entries...)
			current.activeBranchTipID = before.activeBranchTipID
		}
		if sameInFlightCheckpointState(current, candidate) {
			current.inFlightTask = before.inFlightTask
			current.inFlightProjectPath = before.inFlightProjectPath
			current.inFlightSetAt = before.inFlightSetAt
			current.inFlightRunID = before.inFlightRunID
			current.inFlightSequence = before.inFlightSequence
			current.inFlightLastTool = before.inFlightLastTool
			current.inFlightSideEffect = before.inFlightSideEffect
			current.inFlightMailboxResultBaseline = before.inFlightMailboxResultBaseline
			current.inFlightMailboxBaselineSet = before.inFlightMailboxBaselineSet
			current.inFlightMailboxUncertainDropped = before.inFlightMailboxUncertainDropped
		}
		if reflect.DeepEqual(current.unfinishedSlot, candidate.unfinishedSlot) &&
			reflect.DeepEqual(current.recoverySlots, candidate.recoverySlots) && current.activeSlotID == candidate.activeSlotID {
			current.unfinishedSlot = CloneUnfinishedTaskSlot(before.unfinishedSlot)
			current.recoverySlots = cloneRecoverySlots(before.recoverySlots)
			current.activeSlotID = before.activeSlotID
		}
	}
	sh.mu.Unlock()
	// flushDirty marks the store dirty again when saveToDisk fails. Do not clear
	// that retry signal: unrelated concurrent mutations may also be pending and
	// the restored durable state still needs a later successful snapshot.
}

func sameInFlightCheckpointState(a, b *conversationSession) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.inFlightTask == b.inFlightTask &&
		a.inFlightProjectPath == b.inFlightProjectPath &&
		a.inFlightSetAt.Equal(b.inFlightSetAt) &&
		a.inFlightRunID == b.inFlightRunID &&
		a.inFlightSequence == b.inFlightSequence &&
		a.inFlightLastTool == b.inFlightLastTool &&
		a.inFlightSideEffect == b.inFlightSideEffect &&
		a.inFlightMailboxResultBaseline == b.inFlightMailboxResultBaseline &&
		a.inFlightMailboxBaselineSet == b.inFlightMailboxBaselineSet &&
		a.inFlightMailboxUncertainDropped == b.inFlightMailboxUncertainDropped
}

// RewriteAllSessions applies rewrite to every stored conversation. A nil return
// leaves that session unchanged. Used when the user deletes warehouse facts so
// live agent histories stop treating the removed text as current.
func (cm *ConversationMemory) RewriteAllSessions(rewrite func(userID string, entries []ConversationEntry) []ConversationEntry) {
	if cm == nil || rewrite == nil {
		return
	}
	cm.checkpointLockedMutation(func() {
		now := time.Now()
		if cm.sqliteActive() {
			cm.rewriteAllSQLiteSessions(rewrite, now)
			return
		}
		changed := false
		for i := range cm.shards {
			sh := cm.shards[i]
			sh.mu.Lock()
			for userID, s := range sh.sessions {
				if s == nil || len(s.entries) == 0 {
					continue
				}
				// rewrite may edit the slice in place; hand it a copy so the
				// persisted baseline sharing s.entries still detects the change.
				next := rewrite(userID, append([]ConversationEntry(nil), s.entries...))
				if next == nil {
					continue
				}
				s.entries = next
				s.lastAccess = now
				s.entryCacheAt = now
				changed = true
				cm.markSessionDirty(userID)
			}
			sh.mu.Unlock()
		}
		if changed {
			cm.markDirtyAndScheduleFlush()
		}
	})
}

// rewriteAllSQLiteSessions walks one session at a time and flushes it
// immediately, releasing transcripts that were not already resident before the
// rewrite. Loading every session first (the old behavior) multiplied the whole
// store's transcript size in memory at once.
func (cm *ConversationMemory) rewriteAllSQLiteSessions(rewrite func(userID string, entries []ConversationEntry) []ConversationEntry, now time.Time) {
	var userIDs []string
	for _, sh := range cm.shards {
		sh.mu.RLock()
		for userID, s := range sh.sessions {
			if s != nil {
				userIDs = append(userIDs, userID)
			}
		}
		sh.mu.RUnlock()
	}
	releaseLoaded := func(userID string) {
		cm.flushMu.Lock()
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		if cur := sh.sessions[userID]; cur != nil && cur.entriesLoaded {
			cur.entries = nil
			cur.persistedEntries = nil
			cur.persistedRawEntries = nil
			cur.entryOrder = nil
			cur.entriesLoaded = false
			cur.entryCacheAt = time.Time{}
		}
		sh.mu.Unlock()
		cm.flushMu.Unlock()
	}
	for _, userID := range userIDs {
		sh := cm.shardNoWait(userID)
		sh.mu.RLock()
		s := sh.sessions[userID]
		wasLoaded := s != nil && s.entriesLoaded
		sh.mu.RUnlock()
		if !wasLoaded {
			if !cm.ensureSessionEntriesLoaded(userID) {
				log.Printf("[ConversationMemory] rewrite skipped: transcript load failed user=%q", userID)
				continue
			}
		}
		sh.mu.Lock()
		s = sh.sessions[userID]
		if s == nil || len(s.entries) == 0 {
			sh.mu.Unlock()
			if !wasLoaded {
				releaseLoaded(userID)
			}
			continue
		}
		// rewrite may edit the slice in place; hand it a copy so the
		// persisted baseline sharing s.entries still detects the change.
		next := rewrite(userID, append([]ConversationEntry(nil), s.entries...))
		if next == nil {
			sh.mu.Unlock()
			if !wasLoaded {
				releaseLoaded(userID)
			}
			continue
		}
		s.entries = next
		s.lastAccess = now
		s.entryCacheAt = now
		sh.mu.Unlock()
		if err := cm.FlushUser(userID); err != nil {
			// Keep the rewritten rows resident so a retry can persist them;
			// dropping the cache after a failed write would lose the rewrite.
			log.Printf("[ConversationMemory] rewrite flush failed user=%q err=%v", userID, err)
			continue
		}
		if !wasLoaded {
			releaseLoaded(userID)
		}
	}
}

// checkpointLockedMutation serializes a non-checkpoint session mutation with
// checkpoint snapshotting. A tool-progress checkpoint must not restore an old
// session after a concurrent normal Save/Append/slot update committed while
// its FlushNow was in progress.
func (cm *ConversationMemory) checkpointLockedMutation(mutate func()) {
	if cm == nil || mutate == nil {
		return
	}
	// The background loader takes this lock from inside loadOnce. Waiting
	// after the lock is held deadlocks that load, so the load has to finish
	// before the lock is acquired.
	cm.ensureLoaded()
	cm.checkpointLock(mutate)
}

// checkpointLock is the loader-safe form of checkpointLockedMutation. The
// loader is already inside loadOnce and must not call ensureLoaded again.
func (cm *ConversationMemory) checkpointLock(mutate func()) {
	if cm == nil || mutate == nil {
		return
	}
	cm.checkpointMu.Lock()
	defer cm.checkpointMu.Unlock()
	mutate()
}

// RefreshInFlightTaskForRun extends the activity lease for the marker owned by
// runID. A long model call or tool does not write a new checkpoint, so without
// this the eviction loop treats a live run as idle and publishes an unfinished
// slot. When that already happened, the same live run takes the synthetic slot
// back: the slot is the marker in another form, not a second task. It returns
// false when this run owns neither the marker nor such a slot, and it will not
// replace a marker owned by a different run.
func (cm *ConversationMemory) RefreshInFlightTaskForRun(userID, runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	found := false
	reclaimed := false
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil {
			sh.mu.Unlock()
			return
		}
		scope := inFlightRunScopeKey(runID)
		ownsMarker := strings.TrimSpace(s.inFlightTask) != "" && s.inFlightRunID == runID
		otherOwner := strings.TrimSpace(s.inFlightTask) != "" && s.inFlightRunID != runID
		reclaimSlot := !ownsMarker && !otherOwner && pendingSameRunRecoverySlot(s.unfinishedSlot, scope) &&
			strings.TrimSpace(s.unfinishedSlot.LastTask) != ""
		if !ownsMarker && !reclaimSlot {
			sh.mu.Unlock()
			return
		}
		found = true
		now := time.Now()
		if ownsMarker && !s.inFlightSetAt.IsZero() && now.Sub(s.inFlightSetAt) < InFlightTaskRenewInterval {
			sh.mu.Unlock()
			return
		}
		if reclaimSlot {
			slot := s.unfinishedSlot
			s.inFlightTask = slot.LastTask
			s.inFlightProjectPath = slot.ProjectPath
			s.inFlightRunID = runID
			s.inFlightLastTool = slot.LastToolName
			s.inFlightSideEffect = slot.SideEffectState
			s.inFlightMailboxResultBaseline = slot.MailboxResultBaseline
			s.inFlightMailboxBaselineSet = slot.MailboxResultBaselineSet
			s.inFlightMailboxUncertainDropped = slot.MailboxUncertainDropped
			s.inFlightSequence = 0
			dropUnfinishedSlotLocked(s)
			reclaimed = true
		}
		// ExpireStaleInFlightTasks reads this timestamp in memory. A crash
		// reloads the last tool checkpoint and promotes it, so moving the
		// lease alone must not rewrite the conversation file.
		s.inFlightSetAt = now
		s.lastAccess = now
		sh.mu.Unlock()
		if reclaimed {
			if _, detached := cm.detachedPath(userID); detached {
				if err := cm.writeDetachedUser(userID); err != nil {
					log.Printf("[conversation_memory] detached lease reclaim flush failed user=%q err=%v", userID, err)
				}
			} else {
				cm.markSessionDirty(userID)
			}
		}
	})
	return found
}

// RefreshInFlightTask extends the activity lease for an existing in-flight
// marker. It returns false when there is no active marker for userID.
func (cm *ConversationMemory) RefreshInFlightTask(userID string) bool {
	found := false
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		if s == nil || strings.TrimSpace(s.inFlightTask) == "" {
			sh.mu.Unlock()
			return
		}
		found = true
		now := time.Now()
		if !s.inFlightSetAt.IsZero() && now.Sub(s.inFlightSetAt) < InFlightTaskRenewInterval {
			sh.mu.Unlock()
			return
		}
		s.inFlightSetAt = now
		s.lastAccess = now
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
	return found
}

// ClearInFlightTask removes the in-flight marker, indicating the agent
// loop completed normally.
func (cm *ConversationMemory) ClearInFlightTask(userID string) {
	changed := false
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		if s := sh.sessions[userID]; s != nil {
			if s.inFlightTask != "" || s.inFlightProjectPath != "" || !s.inFlightSetAt.IsZero() || s.inFlightRunID != "" {
				s.inFlightTask = ""
				s.inFlightProjectPath = ""
				s.inFlightSetAt = time.Time{}
				s.inFlightRunID = ""
				s.inFlightSequence = 0
				s.inFlightLastTool = ""
				s.inFlightSideEffect = ""
				s.inFlightMailboxResultBaseline = 0
				s.inFlightMailboxBaselineSet = false
				s.inFlightMailboxUncertainDropped = false
				changed = true
			}
		}
		sh.mu.Unlock()
		if changed {
			cm.markSessionDirty(userID)
		}
	})
}

func (cm *ConversationMemory) ClearInFlightTaskForRun(userID, runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	changed := false
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		if s := sh.sessions[userID]; s != nil {
			if s.inFlightRunID == runID {
				if s.inFlightTask != "" || s.inFlightProjectPath != "" || !s.inFlightSetAt.IsZero() || s.inFlightRunID != "" {
					clearInFlightFields(s)
					changed = true
				}
			}
			if pendingSameRunRecoverySlot(s.unfinishedSlot, inFlightRunScopeKey(runID)) {
				dropUnfinishedSlotLocked(s)
				changed = true
			}
		}
		sh.mu.Unlock()
		if changed {
			cm.markSessionDirty(userID)
		}
	})
}

// ExpireStaleInFlightTasks converts stale in-flight markers into unfinished
// slots. This keeps the recoverability invariant while preventing a durable
// busy flag from making the UI spin forever after a stuck or interrupted loop.
func (cm *ConversationMemory) ExpireStaleInFlightTasks(now time.Time, lease time.Duration) int {
	cm.ensureLoaded()
	return cm.expireStaleInFlightTasks(now, lease)
}

func (cm *ConversationMemory) expireStaleInFlightTasks(now time.Time, lease time.Duration) int {
	if now.IsZero() {
		now = time.Now()
	}
	if lease <= 0 {
		lease = InFlightTaskLease
	}
	expired := 0
	changed := false
	cm.checkpointLock(func() {
		for _, sh := range cm.shards {
			cm.loadMailboxLatchHistory(sh)
			sh.mu.Lock()
			for userID, s := range sh.sessions {
				if s == nil {
					continue
				}
				if strings.TrimSpace(s.inFlightTask) != "" {
					setAt := s.inFlightSetAt
					if setAt.IsZero() {
						setAt = s.lastAccess
					}
					if !setAt.IsZero() && now.Sub(setAt) > lease {
						if settledMailboxMarker(s) {
							// The mailbox call already has a known result. A lease
							// slot here would be the generic unfinished card.
							log.Printf("[InFlightRecovery] skipped settled mailbox latch on lease user=%s tool=%s", userID, s.inFlightLastTool)
							clearInFlightFields(s)
						} else {
							cm.convertExpiredInFlightLocked(userID, s, now)
						}
						s.lastAccess = now
						cm.markSessionDirty(userID)
						expired++
					}
				}
				if releaseSettledMailboxSlotsLocked(s) {
					s.lastAccess = now
					cm.markSessionDirty(userID)
					changed = true
				}
			}
			sh.mu.Unlock()
		}
		if expired > 0 || changed {
			cm.markDirtyAndScheduleFlush()
		}
	})
	return expired
}

func (cm *ConversationMemory) convertExpiredInFlightLocked(userID string, s *conversationSession, now time.Time) {
	task := s.inFlightTask
	projectPath := s.inFlightProjectPath
	runID := s.inFlightRunID
	queueUnfinishedSlotLocked(s, &UnfinishedTaskSlot{
		SlotID:                   newRecoverySlotID("inflight-expired", now),
		UserID:                   userID,
		ProjectPath:              projectPath,
		Tool:                     "agent",
		Status:                   UnfinishedTaskSlotStatusInterrupted,
		Summary:                  "Previous task stopped making progress and was moved to recovery.",
		LastTask:                 task,
		ResumePrompt:             expiredInFlightResumePrompt(s.inFlightSideEffect),
		Source:                   UnfinishedTaskSlotSourceInFlightLeaseExpired,
		EvidenceScopeKey:         inFlightRunScopeKey(runID),
		LastCheckpointAt:         s.inFlightSetAt,
		LastToolName:             s.inFlightLastTool,
		SideEffectState:          s.inFlightSideEffect,
		RecoveryMode:             recoveryModeForSideEffect(s.inFlightSideEffect),
		MailboxResultBaseline:    s.inFlightMailboxResultBaseline,
		MailboxResultBaselineSet: s.inFlightMailboxBaselineSet,
		MailboxUncertainDropped:  s.inFlightMailboxUncertainDropped,
		CreatedAt:                now,
		UpdatedAt:                now,
	})
	clearInFlightFields(s)
	s.lastAccess = now
}

// ExternalSendCheckpointEvidence reports an im or file send whose result is
// still uncertain. Callers use it to keep that evidence, not to replay the tool.
func ExternalSendCheckpointEvidence(toolName, sideEffect string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "im_message", "send_file", "send_to_im", "mailbox_send", "mailbox_delete":
	default:
		return false
	}
	switch strings.TrimSpace(sideEffect) {
	case "external_uncertain", "unknown", "":
		return true
	default:
		return false
	}
}

// retireProvisionalMailboxLatch is true only when the latched tool is a
// mailbox mutation and this checkpoint saved a new result for it that is
// already known. Results that were already stored when the latch was taken
// belong to an earlier call. Zero new results means this call has not reported.
func retireProvisionalMailboxLatch(lastTool, sideEffect string, previous, current []ConversationEntry) bool {
	if !ExternalSendCheckpointEvidence(lastTool, sideEffect) {
		return false
	}
	return mailboxLatchAdvanced(lastTool, previous, current)
}

// retireProvisionalCurrentChannelAttach is the same retirement for a
// send_file latch. The pre-tool marker says external_uncertain because the
// name can also be an external send. Once this checkpoint has a new result
// that attaches the file to this chat, that latch is stale: the result says
// this is not a send. im_message and send_to_im do not retire here. A
// send_file result that is not that commit stays latched, and a known result
// from an earlier call does not settle a send_file that has not reported.
func retireProvisionalCurrentChannelAttach(lastTool, sideEffect string, previous, current []ConversationEntry) bool {
	if !strings.EqualFold(strings.TrimSpace(lastTool), "send_file") {
		return false
	}
	if !ExternalSendCheckpointEvidence(lastTool, sideEffect) {
		return false
	}
	return currentChannelAttachAdvanced(previous, current)
}

// mailboxUncertainLeftActiveBranch reports a transport-uncertain result for
// the latched mailbox tool that this save did not keep. That row may have
// been a real SMTP or IMAP delivery. A confirmation card is not remembered:
// the server has not been contacted. Callers store the transport case on
// the marker so a later checkpoint can still see it.
func mailboxUncertainLeftActiveBranch(toolName string, previous, current []ConversationEntry) bool {
	if !mailboxMutationTool(toolName) {
		return false
	}
	prev := mailboxMutationResults(toolName, previous)
	cur := mailboxMutationResults(toolName, current)
	pairedPrev, _ := pairMailboxMutationResults(prev, cur)
	for i := range prev {
		if !pairedPrev[i] && mailbox.ExternalMutationUncertain(prev[i].content) {
			return true
		}
	}
	return false
}

// mailboxLatchAdvanced reports that this checkpoint placed a new known result
// for the tool on the active branch. A confirmation card that is still visible
// is not a delivery and does not keep the latch; a new confirmation card is
// not this call's result. Checkpoint trim can drop older rows, so the branch
// count is not monotonic. A result is new when its tool-call id was not on the
// previous branch. Rows that have no id match by text. A transport-uncertain or
// other unknown result removed in this same save still blocks this
// retirement. A confirmation card does not: the server was not contacted,
// and recording that known result as the baseline would leave the latch
// stuck after the card is gone.
func mailboxLatchAdvanced(toolName string, previous, current []ConversationEntry) bool {
	if !mailboxMutationResultsRetired(toolName, current) {
		return false
	}
	prev := mailboxMutationResults(toolName, previous)
	cur := mailboxMutationResults(toolName, current)
	pairedPrev, pairedCur := pairMailboxMutationResults(prev, cur)
	for i := range prev {
		if pairedPrev[i] || prev[i].known || mailbox.ExternalMutationConfirmation(prev[i].content) {
			continue
		}
		return false
	}
	for i := range cur {
		// A new confirmation card is not this call's outcome. Only a new
		// known result retires the latch while an older card stays visible.
		if !pairedCur[i] && cur[i].known {
			return true
		}
	}
	return false
}

type mailboxMutationResult struct {
	id      string
	content string
	known   bool
}

func mailboxMutationResults(toolName string, entries []ConversationEntry) []mailboxMutationResult {
	if !mailboxMutationTool(toolName) {
		return nil
	}
	want := strings.TrimSpace(toolName)
	out := make([]mailboxMutationResult, 0)
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(entry.ToolName), want) {
			continue
		}
		text := conversationContentText(entry.Content)
		out = append(out, mailboxMutationResult{
			id:      strings.TrimSpace(entry.ToolCallID),
			content: text,
			known:   mailbox.ExternalMutationKnown(text),
		})
	}
	return out
}

// pairMailboxMutationResults matches current results to previous ones.
// Tool-call ids pair first. A row with no id pairs to one previous row that
// also has no id and the same text, so two identical refusals stay distinct.
func pairMailboxMutationResults(prev, cur []mailboxMutationResult) (pairedPrev, pairedCur []bool) {
	pairedPrev = make([]bool, len(prev))
	pairedCur = make([]bool, len(cur))
	for i := range cur {
		if cur[i].id == "" {
			continue
		}
		for j := range prev {
			if pairedPrev[j] || prev[j].id != cur[i].id {
				continue
			}
			pairedPrev[j] = true
			pairedCur[i] = true
			break
		}
	}
	for i := range cur {
		if pairedCur[i] || cur[i].id != "" {
			continue
		}
		for j := range prev {
			if pairedPrev[j] || prev[j].id != "" || prev[j].content != cur[i].content {
				continue
			}
			pairedPrev[j] = true
			pairedCur[i] = true
			break
		}
	}
	return pairedPrev, pairedCur
}

// activeCheckpointEntries is the branch recovery reloads. Inactive branches
// stay in the stored tree and must not change this call's latch.
func activeCheckpointEntries(s *conversationSession) []ConversationEntry {
	if s == nil {
		return nil
	}
	if strings.TrimSpace(s.activeBranchTipID) == "" || len(s.entries) == 0 {
		return s.entries
	}
	active := NewConversationTreeWithTip(s.entries, s.activeBranchTipID).ActiveBranch()
	if len(active) == 0 {
		return s.entries
	}
	return active
}

func mailboxToolResultCount(toolName string, entries []ConversationEntry) int {
	if !mailboxMutationTool(toolName) {
		return 0
	}
	want := strings.TrimSpace(toolName)
	n := 0
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(entry.ToolName), want) {
			n++
		}
	}
	return n
}

// noteMailboxLatchBaseline records how many results for this mailbox tool are
// already saved, so a later checkpoint can tell a new result from that history.
// Any other marker clears the baseline.
func noteMailboxLatchBaseline(s *conversationSession, tool, effect string) {
	if s == nil {
		return
	}
	if mailboxMutationTool(tool) && ExternalSendCheckpointEvidence(tool, effect) {
		s.inFlightMailboxResultBaseline = mailboxToolResultCount(tool, activeCheckpointEntries(s))
		s.inFlightMailboxBaselineSet = true
		return
	}
	s.inFlightMailboxResultBaseline = 0
	s.inFlightMailboxBaselineSet = false
}

// noteMailboxLatchBaselineAfterHistorySave keeps the baseline on the branch
// a history save just wrote. Retirement stays on the checkpoint path, which
// sees the paired tool delta. A dropped transport-uncertain row keeps the
// baseline the checkpoint recorded.
func noteMailboxLatchBaselineAfterHistorySave(s *conversationSession) {
	if s == nil || strings.TrimSpace(s.inFlightTask) == "" || s.inFlightMailboxUncertainDropped {
		return
	}
	noteMailboxLatchBaseline(s, s.inFlightLastTool, s.inFlightSideEffect)
}

// MailboxLatchSettled reports that this mailbox latch already has a known
// result of its own. A confirmation card is neither that result nor a reason
// to keep the latch. An unset baseline is a marker from before the count was
// stored: any known result settles it. A recorded baseline settles only when
// a newer result exists, so an earlier known refusal does not erase a send
// that has not reported yet.
func MailboxLatchSettled(toolName string, entries []ConversationEntry, baseline int, baselineSet bool) bool {
	if !mailboxMutationResultsRetired(toolName, entries) {
		return false
	}
	if !baselineSet {
		return true
	}
	return mailboxToolResultCount(toolName, entries) > baseline
}

// remainingEffectAfterMailboxLatch replaces a resolved provisional latch
// with the effect this checkpoint actually recorded. The stored latch is
// not evidence once its own new results are known. previous is the branch
// before this save, so an older send_file row is not this call.
func remainingEffectAfterMailboxLatch(incomingTool, incomingEffect, latchedTool string, previous, entries []ConversationEntry) (string, string) {
	incomingTool = strings.TrimSpace(incomingTool)
	incomingEffect = strings.TrimSpace(incomingEffect)
	switch strings.ToLower(incomingTool) {
	case "send_file":
		if currentChannelAttachAdvanced(previous, entries) {
			switch incomingEffect {
			case "", "none", "external_uncertain", "unknown":
				// The file is already on this chat. Keeping the pre-tool
				// latch would refuse the next message as an external send.
				return incomingTool, "none"
			}
			return incomingTool, incomingEffect
		}
		if incomingEffect == "" || incomingEffect == "none" || incomingEffect == "local_committed" {
			incomingEffect = "external_uncertain"
		}
		return incomingTool, incomingEffect
	case "im_message", "send_to_im":
		if incomingEffect == "" || incomingEffect == "none" || incomingEffect == "local_committed" {
			incomingEffect = "external_uncertain"
		}
		return incomingTool, incomingEffect
	case "mailbox_send", "mailbox_delete":
		if !mailboxMutationResultsRetired(incomingTool, entries) {
			if incomingEffect == "" || incomingEffect == "none" {
				incomingEffect = "external_uncertain"
			}
			return incomingTool, incomingEffect
		}
	}
	if incomingEffect == "local_committed" {
		tool := incomingTool
		if tool == "" || mailboxMutationTool(tool) {
			tool = latchedTool
		}
		return tool, "local_committed"
	}
	if (incomingEffect == "external_uncertain" || incomingEffect == "unknown") && incomingTool != "" && !mailboxMutationResultsRetired(incomingTool, entries) {
		return incomingTool, incomingEffect
	}
	return latchedTool, "none"
}

func mailboxMutationTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mailbox_send", "mailbox_delete":
		return true
	default:
		return false
	}
}

func knownMailboxMutationTool(name string, entries []ConversationEntry) bool {
	return mailboxMutationTool(name) && MailboxMutationResultsKnown(name, entries)
}

// mailboxMutationResultsRetired reports that a mailbox latch can close.
// A known result is enough when every other saved result for that tool is a
// confirmation card. The card has not contacted the server. An empty,
// transport-uncertain, or unrecognized result still blocks. This is looser
// than MailboxMutationResultsKnown, which a single open card must still fail
// so the tool batch stays unresolved.
func mailboxMutationResultsRetired(toolName string, entries []ConversationEntry) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "mailbox_send", "mailbox_delete":
	default:
		return false
	}
	sawKnown := false
	want := strings.TrimSpace(toolName)
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(entry.ToolName), want) {
			continue
		}
		text := conversationContentText(entry.Content)
		if mailbox.ExternalMutationConfirmation(text) {
			continue
		}
		if !mailbox.ExternalMutationKnown(text) {
			return false
		}
		sawKnown = true
	}
	return sawKnown
}

// MailboxMutationResultsKnown reports that every saved result for this
// mailbox_send or mailbox_delete is a known outcome. Another tool, a missing
// result, a confirmation card, or any still-unknown result is not known.
// im_message, send_file, and send_to_im are never known by this check.
func MailboxMutationResultsKnown(toolName string, entries []ConversationEntry) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "mailbox_send", "mailbox_delete":
	default:
		return false
	}
	saw := false
	want := strings.TrimSpace(toolName)
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(entry.ToolName), want) {
			continue
		}
		saw = true
		if !mailbox.ExternalMutationKnown(conversationContentText(entry.Content)) {
			return false
		}
	}
	return saw
}

const currentChannelAttachLead = "Delivery committed to the current channel (delivery record "

// CurrentChannelAttachResult is the send_file result for a file attached to
// this chat. Hosts emit this sentence and nothing after it. The recovery
// classifier accepts only this sentence, so a desktop IM confirmation or a
// quoted fragment does not count as the commit.
func CurrentChannelAttachResult(selectionID string) string {
	return currentChannelAttachLead + selectionID + "). The file is attached to this chat. This is not a send. The step is complete. No further tool or confirmation step exists. Do not say the file was only prepared or is pending."
}

// CurrentChannelAttachCommitted reports that text is CurrentChannelAttachResult
// for the selection id it names. A rejection or an unknown marker wins, so a
// failure that quotes the commit sentence stays uncertain.
func CurrentChannelAttachCommitted(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || strings.Contains(text, "[system rejected]") || strings.Contains(text, "[system unknown]") {
		return false
	}
	rest, ok := strings.CutPrefix(text, currentChannelAttachLead)
	if !ok {
		return false
	}
	selection, _, ok := strings.Cut(rest, "). ")
	if !ok || strings.ContainsAny(selection, "\r\n") {
		return false
	}
	return text == CurrentChannelAttachResult(selection)
}

// SendFileConsumedGrantDenial reports the host refusal that this send_file
// call did not run because the same tool already succeeded in this turn.
// Only the two host sentences count. A quote, a rejection, and the desktop
// IM sender sentence do not.
func SendFileConsumedGrantDenial(text string) bool {
	text = strings.TrimSpace(text)
	name, ok := consumedGrantDenialName(text)
	if !ok {
		return false
	}
	return text == consumedGrantToolCallDeniedMessage(name) || text == RetiredSelectionSuccessDenial(name)
}

func consumedGrantDenialName(text string) (string, bool) {
	const lead = `Error: tool "`
	rest, ok := strings.CutPrefix(text, lead)
	if !ok {
		return "", false
	}
	name, _, ok := strings.Cut(rest, `" already ran successfully earlier in this turn.`)
	if !ok || name == "" || strings.ContainsAny(name, "\"\r\n") {
		return "", false
	}
	return name, true
}

// currentChannelSendFileKnown reports that every send_file result in entries
// is the current-channel commit. The committed-batch classifier passes this
// batch only, so an older send on the conversation is not in entries. A
// missing result is invisible. One result in this batch that is not the
// commit keeps the batch uncertain: the desktop IM sender, a rejection, and
// an empty result are still external sends.
func currentChannelSendFileKnown(entries []ConversationEntry) bool {
	rows := sendFileCheckpointResults(entries)
	if len(rows) == 0 {
		return false
	}
	for _, row := range rows {
		if !row.known {
			return false
		}
	}
	return true
}

// currentChannelAttachAdvanced reports that this checkpoint placed a new
// current-channel commit on the active branch. Only rows added by this save
// have to be that commit. A send_file already stored when the latch was
// taken belongs to an earlier call, including a desktop IM sender
// confirmation that is still on the branch. Tool-call ids pair first; a row
// with no id pairs by text. A non-commit that this save dropped is still an
// external send and blocks retirement. A new row that is not the commit
// blocks too. A consumed-grant denial is not a send: it retires this call
// only when a current-channel commit is already on the branch. A denial
// with no commit stays latched, because the earlier run may have been an
// external send.
func currentChannelAttachAdvanced(previous, current []ConversationEntry) bool {
	prev := sendFileCheckpointResults(previous)
	cur := sendFileCheckpointResults(current)
	pairedPrev, pairedCur := pairMailboxMutationResults(prev, cur)
	for i := range prev {
		if pairedPrev[i] || prev[i].known {
			continue
		}
		return false
	}
	sawNewCommit := false
	sawReplay := false
	for i := range cur {
		if pairedCur[i] {
			continue
		}
		if cur[i].known {
			sawNewCommit = true
			continue
		}
		if SendFileConsumedGrantDenial(cur[i].content) {
			sawReplay = true
			continue
		}
		return false
	}
	if sawNewCommit {
		return true
	}
	if !sawReplay {
		return false
	}
	for i := range cur {
		if cur[i].known {
			return true
		}
	}
	return false
}

func sendFileCheckpointResults(entries []ConversationEntry) []mailboxMutationResult {
	out := make([]mailboxMutationResult, 0)
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(entry.ToolName), "send_file") {
			continue
		}
		text := conversationContentText(entry.Content)
		out = append(out, mailboxMutationResult{
			id:      strings.TrimSpace(entry.ToolCallID),
			content: text,
			known:   CurrentChannelAttachCommitted(text),
		})
	}
	return out
}

func recoveryModeForSideEffect(sideEffect string) string {
	switch strings.TrimSpace(sideEffect) {
	case "none":
		return "resume_context"
	default:
		// A local mutation may already be visible in the workspace, just as an
		// external mutation may already have reached its destination. Neither is
		// safe for blind continuation; the UI must require an explicit review.
		return "requires_review"
	}
}

func recoveryResumePrompt(sideEffect string) string {
	if recoveryModeForSideEffect(sideEffect) == "resume_context" {
		return "Resume from saved context. The last checkpoint only inspected state and did not change the workspace or an external system. Continue the original task."
	}
	return "Resume from saved context. Do not repeat a previously executed tool call; review its side effects first."
}

func expiredInFlightResumePrompt(sideEffect string) string {
	if recoveryModeForSideEffect(sideEffect) == "resume_context" {
		return recoveryResumePrompt(sideEffect)
	}
	return "The previous task stopped making progress. Continue from the saved conversation history and avoid repeating completed work.\n"
}

// newRecoverySlotID keeps independently interrupted sessions distinguishable
// even when they are promoted or snapshotted during the same millisecond.
// The timestamp is useful in diagnostics; the random suffix prevents a UI
// action for one slot from accidentally addressing another user's slot.
func newRecoverySlotID(prefix string, now time.Time) string {
	var entropy [8]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		// crypto/rand failure is extraordinarily rare; preserve uniqueness across
		// the normal process lifetime rather than returning an empty identifier.
		return fmt.Sprintf("%s-%d-%d", prefix, now.UnixNano(), time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%d-%x", prefix, now.UnixMilli(), entropy[:])
}

// PromoteRecoverableCheckpoints turns markers loaded from a prior process into
// explicit recovery slots immediately. A fresh process has no active owner, so
// this intentionally does not wait for the normal in-flight lease. The slot and
// marker transition is atomic per user and idempotent on later launches.
func (cm *ConversationMemory) PromoteRecoverableCheckpoints(now time.Time) int {
	cm.ensureLoaded()
	return cm.promoteRecoverableCheckpoints(now)
}

// loadMailboxLatchHistory loads transcripts for mailbox latches that can be
// judged only from saved tool results. SQLite startup installs the marker
// before those rows.
func (cm *ConversationMemory) loadMailboxLatchHistory(sh *memoryShard) {
	if cm == nil || sh == nil {
		return
	}
	sh.mu.Lock()
	ids := make([]string, 0)
	for userID, s := range sh.sessions {
		if sessionNeedsMailboxLatchHistory(s) {
			ids = append(ids, userID)
		}
	}
	sh.mu.Unlock()
	for _, userID := range ids {
		cm.ensureSessionEntriesLoaded(userID)
	}
}

func sessionNeedsMailboxLatchHistory(s *conversationSession) bool {
	if s == nil || s.entriesLoaded {
		return false
	}
	return sessionRequiresLatchHistory(s)
}

// sessionRequiresLatchHistory reports whether resolving this session's
// mailbox latch needs the transcript rows, regardless of whether they are
// currently loaded. Idle release skips these sessions so the next expiry tick
// does not immediately reload them.
func sessionRequiresLatchHistory(s *conversationSession) bool {
	if s == nil {
		return false
	}
	if strings.TrimSpace(s.inFlightTask) != "" && mailboxMutationTool(s.inFlightLastTool) && !s.inFlightMailboxUncertainDropped {
		return true
	}
	if mailboxSlotNeedsHistory(s.unfinishedSlot) {
		return true
	}
	for _, slot := range s.recoverySlots {
		if mailboxSlotNeedsHistory(slot) {
			return true
		}
	}
	return false
}

func mailboxSlotNeedsHistory(slot *UnfinishedTaskSlot) bool {
	if slot == nil || slot.MailboxUncertainDropped || !unfinishedSlotIsPendingDecision(slot) {
		return false
	}
	return mailboxMutationTool(slot.LastToolName)
}

// settledMailboxMarker is a mailbox latch whose saved results are already
// known. Promoting it would show the generic unfinished card.
func settledMailboxMarker(s *conversationSession) bool {
	if s == nil || strings.TrimSpace(s.inFlightTask) == "" || s.inFlightMailboxUncertainDropped {
		return false
	}
	return MailboxLatchSettled(s.inFlightLastTool, activeCheckpointEntries(s), s.inFlightMailboxResultBaseline, s.inFlightMailboxBaselineSet)
}

// releaseSettledMailboxSlotsLocked completes mailbox review slots whose
// results are already known. History stays. A dropped transport-uncertain
// row stays latched. Parked recovery slots are included: startup projection
// lists them even when another slot is current.
func releaseSettledMailboxSlotsLocked(s *conversationSession) bool {
	if s == nil {
		return false
	}
	released := dropSettledParkedMailboxSlotsLocked(s)
	seen := map[string]struct{}{}
	for {
		slot := s.unfinishedSlot
		if slot == nil {
			break
		}
		if _, dup := seen[slot.SlotID]; dup {
			break
		}
		seen[slot.SlotID] = struct{}{}
		if !mailboxSlotSettled(s, slot) {
			break
		}
		log.Printf("[InFlightRecovery] released settled mailbox slot user=%s slot=%s tool=%s", slot.UserID, slot.SlotID, slot.LastToolName)
		promoteNextRecoverySlotLocked(s)
		released = true
	}
	return released
}

func dropSettledParkedMailboxSlotsLocked(s *conversationSession) bool {
	if s == nil || len(s.recoverySlots) == 0 {
		return false
	}
	kept := make([]*UnfinishedTaskSlot, 0, len(s.recoverySlots))
	released := false
	for _, slot := range s.recoverySlots {
		if mailboxSlotSettled(s, slot) {
			log.Printf("[InFlightRecovery] released parked settled mailbox slot user=%s slot=%s tool=%s", slot.UserID, slot.SlotID, slot.LastToolName)
			if s.activeSlotID != "" && s.activeSlotID == slot.SlotID {
				s.activeSlotID = ""
			}
			released = true
			continue
		}
		kept = append(kept, slot)
	}
	if released {
		s.recoverySlots = kept
	}
	return released
}

func mailboxSlotSettled(s *conversationSession, slot *UnfinishedTaskSlot) bool {
	if !mailboxSlotNeedsHistory(slot) {
		return false
	}
	return MailboxLatchSettled(slot.LastToolName, activeCheckpointEntries(s), slot.MailboxResultBaseline, slot.MailboxResultBaselineSet)
}

func (cm *ConversationMemory) promoteRecoverableCheckpoints(now time.Time) int {
	if now.IsZero() {
		now = time.Now()
	}
	promoted, changed := 0, false
	cm.checkpointLock(func() {
		for _, sh := range cm.shards {
			cm.loadMailboxLatchHistory(sh)
			sh.mu.Lock()
			for userID, s := range sh.sessions {
				if s == nil {
					continue
				}
				if strings.TrimSpace(s.inFlightTask) != "" {
					if settledMailboxMarker(s) {
						log.Printf("[InFlightRecovery] skipped settled mailbox latch user=%s tool=%s", userID, s.inFlightLastTool)
						clearInFlightFields(s)
						s.lastAccess = now
						changed = true
						cm.markSessionDirty(userID)
					} else {
						queueUnfinishedSlotLocked(s, &UnfinishedTaskSlot{
							SlotID:                   newRecoverySlotID("inflight-recovery", now),
							UserID:                   userID,
							ProjectPath:              s.inFlightProjectPath,
							Tool:                     "agent",
							Status:                   UnfinishedTaskSlotStatusInterrupted,
							Summary:                  "Previous task was interrupted after a durable tool-progress checkpoint.",
							LastTask:                 s.inFlightTask,
							ResumePrompt:             recoveryResumePrompt(s.inFlightSideEffect),
							Source:                   UnfinishedTaskSlotSourceInFlightRecovery,
							EvidenceScopeKey:         inFlightRunScopeKey(s.inFlightRunID),
							LastCheckpointAt:         s.inFlightSetAt,
							LastToolName:             s.inFlightLastTool,
							SideEffectState:          s.inFlightSideEffect,
							RecoveryMode:             recoveryModeForSideEffect(s.inFlightSideEffect),
							MailboxResultBaseline:    s.inFlightMailboxResultBaseline,
							MailboxResultBaselineSet: s.inFlightMailboxBaselineSet,
							MailboxUncertainDropped:  s.inFlightMailboxUncertainDropped,
							CreatedAt:                now,
							UpdatedAt:                now,
						})
						promoted++
						clearInFlightFields(s)
						s.lastAccess = now
						changed = true
						cm.markSessionDirty(userID)
					}
				}
				if releaseSettledMailboxSlotsLocked(s) {
					s.lastAccess = now
					changed = true
					cm.markSessionDirty(userID)
				}
			}
			sh.mu.Unlock()
		}
		if changed {
			cm.markDirtyAndScheduleFlush()
		}
	})
	return promoted
}

func unfinishedSlotIsPendingDecision(slot *UnfinishedTaskSlot) bool {
	if slot == nil {
		return false
	}
	return slot.Status != UnfinishedTaskSlotStatusResumed && slot.Status != UnfinishedTaskSlotStatusCompleted
}

func inFlightRunScopeKey(runID string) string {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ""
	}
	return "in_flight_run:" + runID
}

// InFlightRecovery is the checkpoint evidence cleared together with the
// in-flight marker. It carries no tool arguments or result payload.
type InFlightRecovery struct {
	Task                     string
	ProjectPath              string
	RunID                    string
	EvidenceScopeKey         string
	LastToolName             string
	SideEffectState          string
	RecoveryMode             string
	MailboxResultBaseline    int
	MailboxResultBaselineSet bool
	MailboxUncertainDropped  bool
	SetAt                    time.Time
}

// ConsumeInFlightTask atomically reads and clears the in-flight marker.
// Returns the task description and project path if the marker was set
// (meaning the previous agent loop was interrupted), or empty strings
// if no interruption occurred.
// This is a one-shot operation — calling it twice returns empty on the
// second call.
func (cm *ConversationMemory) ConsumeInFlightTask(userID string) (string, string) {
	recovered := cm.ConsumeInFlightRecovery(userID)
	return recovered.Task, recovered.ProjectPath
}

func inFlightRecoverySnapshot(s *conversationSession) InFlightRecovery {
	if s == nil || strings.TrimSpace(s.inFlightTask) == "" {
		return InFlightRecovery{}
	}
	recovered := InFlightRecovery{
		Task:                     s.inFlightTask,
		ProjectPath:              s.inFlightProjectPath,
		RunID:                    s.inFlightRunID,
		EvidenceScopeKey:         inFlightRunScopeKey(s.inFlightRunID),
		LastToolName:             s.inFlightLastTool,
		SideEffectState:          s.inFlightSideEffect,
		MailboxResultBaseline:    s.inFlightMailboxResultBaseline,
		MailboxResultBaselineSet: s.inFlightMailboxBaselineSet,
		MailboxUncertainDropped:  s.inFlightMailboxUncertainDropped,
		SetAt:                    s.inFlightSetAt,
	}
	if strings.TrimSpace(s.inFlightLastTool) != "" || strings.TrimSpace(s.inFlightSideEffect) != "" {
		recovered.RecoveryMode = recoveryModeForSideEffect(s.inFlightSideEffect)
	}
	return recovered
}

// PeekInFlightRecovery reads the checkpoint marker without clearing it.
// Callers use it to tell a returned run from an unreviewed external send
// before deciding whether recovery may consume the marker.
func (cm *ConversationMemory) PeekInFlightRecovery(userID string) InFlightRecovery {
	var recovered InFlightRecovery
	if cm == nil {
		return recovered
	}
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		recovered = inFlightRecoverySnapshot(sh.sessions[userID])
		sh.mu.Unlock()
	})
	return recovered
}

// ConsumeInFlightRecovery clears the in-flight marker and returns the
// checkpoint evidence that restart promotion would have copied onto a slot.
// A marker with no tool checkpoint leaves LastToolName, SideEffectState, and
// RecoveryMode empty.
func (cm *ConversationMemory) ConsumeInFlightRecovery(userID string) InFlightRecovery {
	var recovered InFlightRecovery
	if cm == nil {
		return recovered
	}
	cm.checkpointLockedMutation(func() {
		sh := cm.metadataShard(userID)
		sh.mu.Lock()
		s := sh.sessions[userID]
		recovered = inFlightRecoverySnapshot(s)
		if strings.TrimSpace(recovered.Task) == "" {
			sh.mu.Unlock()
			return
		}
		s.inFlightTask = ""
		s.inFlightProjectPath = ""
		s.inFlightSetAt = time.Time{}
		s.inFlightRunID = ""
		s.inFlightSequence = 0
		s.inFlightLastTool = ""
		s.inFlightSideEffect = ""
		s.inFlightMailboxResultBaseline = 0
		s.inFlightMailboxBaselineSet = false
		s.inFlightMailboxUncertainDropped = false
		sh.mu.Unlock()
		cm.markSessionDirty(userID)
	})
	return recovered
}

// --- Disk persistence ---

func (cm *ConversationMemory) saveToDisk() error {
	pending := cm.takeDetachedPending()
	if err := cm.saveToDiskPending(pending); err != nil {
		cm.restoreDetachedPending(pending)
		return err
	}
	return nil
}

// saveToDiskPending writes the shared store and any detached owners in
// pending. Detached owners are omitted from the shared file. Owners that are
// not pending keep the side file they already have.
func (cm *ConversationMemory) saveToDiskPending(pending map[string]uint64) error {
	if cm.storePath == "" {
		return nil
	}
	if !cm.persistentLoadFinished() {
		return errPersistentLoadPending
	}
	detached := cm.copyDetached()
	if err := cm.writeSharedSnapshot(detached, pending); err != nil {
		return err
	}
	for userID, gen := range pending {
		cm.clearDetachedPendingGen(userID, gen)
	}
	return nil
}

func (cm *ConversationMemory) writeSharedSnapshot(detached map[string]string, pending map[string]uint64) error {
	cm.persistMu.Lock()
	defer cm.persistMu.Unlock()
	snapshot := memorySnapshot{Sessions: make(map[string]persistedSession)}
	side := make(map[string]persistedSession, len(pending))
	for _, sh := range cm.shards {
		sh.mu.RLock()
		for userID, session := range sh.sessions {
			if session == nil {
				continue
			}
			if _, isDetached := detached[userID]; isDetached {
				if _, want := pending[userID]; want {
					side[userID] = persistedFromSession(session)
				}
				continue
			}
			snapshot.Sessions[userID] = persistedFromSession(session)
		}
		sh.mu.RUnlock()
	}
	if err := cm.writePendingSideFiles(detached, pending, side); err != nil {
		return err
	}
	return writeMemorySnapshotFile(cm.storePath, snapshot)
}

// writeDetachedPending writes side files for owners that changed without
// touching the shared store.
func (cm *ConversationMemory) writeDetachedPending(pending map[string]uint64) error {
	if len(pending) == 0 {
		return nil
	}
	if !cm.persistentLoadFinished() {
		return errPersistentLoadPending
	}
	detached := cm.copyDetached()
	if err := cm.writeSideSnapshot(detached, pending); err != nil {
		return err
	}
	for userID, gen := range pending {
		cm.clearDetachedPendingGen(userID, gen)
	}
	return nil
}

func (cm *ConversationMemory) writeSideSnapshot(detached map[string]string, pending map[string]uint64) error {
	cm.persistMu.Lock()
	defer cm.persistMu.Unlock()
	side := make(map[string]persistedSession, len(pending))
	for _, sh := range cm.shards {
		sh.mu.RLock()
		for userID, session := range sh.sessions {
			if session == nil {
				continue
			}
			if _, want := pending[userID]; !want {
				continue
			}
			side[userID] = persistedFromSession(session)
		}
		sh.mu.RUnlock()
	}
	return cm.writePendingSideFiles(detached, pending, side)
}

func (cm *ConversationMemory) writePendingSideFiles(detached map[string]string, pending map[string]uint64, side map[string]persistedSession) error {
	for userID := range pending {
		path := strings.TrimSpace(detached[userID])
		if path == "" {
			continue
		}
		session, ok := side[userID]
		if !ok {
			// The owner is no longer in memory. Leave the existing side file
			// in place; writing an empty snapshot would erase it.
			continue
		}
		snap := memorySnapshot{Sessions: map[string]persistedSession{userID: session}}
		if err := writeMemorySnapshotFile(path, snap); err != nil {
			return err
		}
	}
	return nil
}

// UseSeparateSessionFile marks one owner as detached. SQLite keeps the detached
// path as isolation metadata in the same database; legacy JSON mode writes the
// owner to that side file. A repeated bind never reloads over live turns.
func (cm *ConversationMemory) UseSeparateSessionFile(userID, path string) error {
	if cm == nil {
		return fmt.Errorf("nil conversation memory")
	}
	cm.ensureLoaded()
	return cm.BindSeparateSessionFile(userID, path)
}

// BindSeparateSessionFile moves one owner onto a side transcript. The
// background-load hook uses this directly: UseSeparateSessionFile would wait
// for that same load and deadlock the loader.
func (cm *ConversationMemory) BindSeparateSessionFile(userID, path string) error {
	if cm == nil {
		return fmt.Errorf("nil conversation memory")
	}
	userID = strings.TrimSpace(userID)
	path = strings.TrimSpace(path)
	if userID == "" || path == "" {
		return fmt.Errorf("missing separate session file")
	}
	if cm.sqliteActive() {
		if current, ok := cm.detachedPath(userID); ok && current == path {
			return nil
		}
		if err := cm.bindSQLiteDetachedSession(userID, path); err != nil {
			return err
		}
		dbPath := cm.storePath
		if ext := filepath.Ext(dbPath); strings.EqualFold(ext, ".json") {
			dbPath = strings.TrimSuffix(dbPath, ext) + ".db"
		}
		log.Printf("[conversation_memory] detached session user=%q db=%q session_key=%q storage=sqlite", userID, dbPath, path)
		return nil
	}
	already, err := cm.bindDetachedSession(userID, path)
	if err != nil {
		return err
	}
	if already {
		return nil
	}
	log.Printf("[conversation_memory] detached session user=%q path=%q", userID, path)
	return cm.loadDetachedSession(userID, path)
}

func (cm *ConversationMemory) detachedPath(userID string) (string, bool) {
	if cm == nil {
		return "", false
	}
	cm.detachedMu.Lock()
	defer cm.detachedMu.Unlock()
	path, ok := cm.detached[userID]
	return path, ok && strings.TrimSpace(path) != ""
}

func (cm *ConversationMemory) detachedIndexPath() string {
	if cm == nil || strings.TrimSpace(cm.storePath) == "" {
		return ""
	}
	return cm.storePath + ".detached.json"
}

type detachedSessionIndex struct {
	Sessions map[string]string `json:"sessions"`
}

// bindDetachedSession records userID -> path and persists the index. already
// is true when that exact binding was already durable, so the caller must not
// reload the side file over the live session.
func (cm *ConversationMemory) bindDetachedSession(userID, path string) (already bool, err error) {
	cm.detachedMu.Lock()
	defer cm.detachedMu.Unlock()
	if cm.detached == nil {
		cm.detached = map[string]string{}
	}
	if existing, ok := cm.detached[userID]; ok && existing == path {
		return true, nil
	}
	prev, had := cm.detached[userID]
	cm.detached[userID] = path
	index := make(map[string]string, len(cm.detached))
	for id, sessionPath := range cm.detached {
		index[id] = sessionPath
	}
	if err := cm.writeDetachedIndex(index); err != nil {
		if had {
			cm.detached[userID] = prev
		} else {
			delete(cm.detached, userID)
		}
		return false, err
	}
	return false, nil
}

// forgetDetachedSession removes one owner's side-file binding and deletes the
// side file. The caller has already dropped the in-memory session.
func (cm *ConversationMemory) forgetDetachedSession(userID string) {
	if cm == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	cm.detachedMu.Lock()
	path, bound := "", false
	if cm.detached != nil {
		path, bound = cm.detached[userID]
	}
	if !bound {
		cm.detachedMu.Unlock()
		return
	}
	delete(cm.detached, userID)
	delete(cm.detachedPendingGen, userID)
	delete(cm.detachedRev, userID)
	if cm.sqliteActive() {
		cm.detachedMu.Unlock()
		return
	}
	index := make(map[string]string, len(cm.detached))
	for id, sessionPath := range cm.detached {
		index[id] = sessionPath
	}
	if err := cm.writeDetachedIndex(index); err != nil {
		if path != "" {
			if cm.detached == nil {
				cm.detached = map[string]string{}
			}
			cm.detached[userID] = path
		}
		cm.detachedMu.Unlock()
		log.Printf("[conversation_memory] detach index update failed user=%q err=%v", userID, err)
		return
	}
	cm.detachedMu.Unlock()
	if strings.TrimSpace(path) == "" {
		return
	}
	// persistMu serializes this delete with a side-file write that already
	// snapshotted the old transcript.
	cm.persistMu.Lock()
	err := os.Remove(path)
	cm.persistMu.Unlock()
	if err != nil && !os.IsNotExist(err) {
		log.Printf("[conversation_memory] detach file remove failed user=%q path=%q err=%v", userID, path, err)
	}
}

func (cm *ConversationMemory) writeDetachedIndex(sessions map[string]string) error {
	indexPath := cm.detachedIndexPath()
	if indexPath == "" {
		return nil
	}
	data, err := json.Marshal(detachedSessionIndex{Sessions: sessions})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(indexPath), 0o755); err != nil {
		return err
	}
	tmpPath := indexPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, indexPath)
}

func (cm *ConversationMemory) readDetachedIndex() (map[string]string, error) {
	indexPath := cm.detachedIndexPath()
	if indexPath == "" {
		return nil, nil
	}
	data, err := os.ReadFile(indexPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var index detachedSessionIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, err
	}
	return index.Sessions, nil
}

func (cm *ConversationMemory) overlayDetachedSessions() error {
	index, err := cm.readDetachedIndex()
	if err != nil {
		return err
	}
	if len(index) == 0 {
		return nil
	}
	now := time.Now()
	const projectTabSessionMaxAge = 30 * 24 * time.Hour
	for userID, path := range index {
		userID = strings.TrimSpace(userID)
		path = strings.TrimSpace(path)
		if userID == "" || path == "" {
			continue
		}
		cm.detachedMu.Lock()
		if cm.detached == nil {
			cm.detached = map[string]string{}
		}
		if _, exists := cm.detached[userID]; !exists {
			cm.detached[userID] = path
		}
		cm.detachedMu.Unlock()
		side, ok, err := cm.readDetachedPersistedSession(path, userID)
		if err != nil {
			log.Printf("[ConversationMemory] detached session load failed user=%q path=%q err=%v", userID, path, err)
			continue
		}
		if !ok {
			cm.noteDetachedPendingIfLoaded(userID)
			continue
		}
		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		current := sh.sessions[userID]
		projectTab := strings.HasPrefix(userID, "desktop-user:") && len(userID) > len("desktop-user:")
		staleSide := projectTab && !side.LastAccess.IsZero() && now.Sub(side.LastAccess) > projectTabSessionMaxAge
		replace := sideReplacesCurrent(current, side)
		if staleSide && current == nil {
			replace = false
		}
		sh.mu.Unlock()
		if !replace {
			// Queue a side rewrite only when the shared copy is strictly newer.
			// An equal timestamp is not enough evidence to overwrite the side file.
			if current != nil && !side.LastAccess.IsZero() && side.LastAccess.Before(current.lastAccess) {
				cm.markSessionDirty(userID)
			}
			continue
		}
		cm.installPersistedSession(userID, side)
	}
	return nil
}

// sideReplacesCurrent reports whether the detached file is the copy to keep.
// A newer session already loaded from the shared store wins, so a stale side
// file cannot wipe turns that were flushed there before the owner was detached.
func sideReplacesCurrent(current *conversationSession, side persistedSession) bool {
	if current == nil {
		return true
	}
	if side.LastAccess.IsZero() {
		return current.lastAccess.IsZero()
	}
	if current.lastAccess.IsZero() {
		return true
	}
	return side.LastAccess.After(current.lastAccess)
}

// sanitizeSideSessionIfLegacy sanitizes one side-file snapshot that predates
// the schema version.
//
// Side files are not covered by loadFromDisk's sanitize pass, which only walks
// the shared snapshot. Without this, a side file written by an older version (or
// edited by hand) entered memory unredacted even though the shared store was
// clean. The rewrite is queued so the next start takes the fast path.
func (cm *ConversationMemory) sanitizeSideSessionIfLegacy(userID string, snapshot memorySnapshot, session persistedSession) persistedSession {
	if snapshot.SchemaVersion >= memorySnapshotSchemaVersion {
		return session
	}
	if sanitized, changed := sanitizeConversationEntriesForPersistence(session.Entries); changed {
		session.Entries = sanitized
	}
	cm.noteDetachedPending(userID)
	return session
}

func (cm *ConversationMemory) readDetachedPersistedSession(path, userID string) (persistedSession, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return persistedSession{}, false, nil
		}
		return persistedSession{}, false, err
	}
	var snapshot memorySnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return persistedSession{}, false, err
	}
	session, ok := snapshot.Sessions[userID]
	if !ok {
		return persistedSession{}, false, nil
	}
	return cm.sanitizeSideSessionIfLegacy(userID, snapshot, session), true, nil
}

func (cm *ConversationMemory) installPersistedSession(userID string, session persistedSession) {
	sh := cm.shardNoWait(userID)
	sh.mu.Lock()
	sh.sessions[userID] = conversationSessionFromPersisted(session)
	sh.mu.Unlock()
}

func conversationSessionFromPersisted(session persistedSession) *conversationSession {
	return &conversationSession{
		entries:                         append([]ConversationEntry(nil), session.Entries...),
		entriesLoaded:                   true,
		activeBranchTipID:               session.ActiveBranchTipID,
		lastAccess:                      session.LastAccess,
		unfinishedSlot:                  CloneUnfinishedTaskSlot(session.UnfinishedSlot),
		recoverySlots:                   cloneRecoverySlots(session.RecoverySlots),
		activeSlotID:                    session.ActiveSlotID,
		inFlightTask:                    session.InFlightTask,
		inFlightProjectPath:             session.InFlightProjectPath,
		inFlightSetAt:                   session.InFlightSetAt,
		inFlightRunID:                   session.InFlightRunID,
		inFlightSequence:                session.InFlightSequence,
		inFlightLastTool:                session.InFlightLastTool,
		inFlightSideEffect:              session.InFlightSideEffect,
		inFlightMailboxResultBaseline:   session.InFlightMailboxResultBaseline,
		inFlightMailboxBaselineSet:      session.InFlightMailboxBaselineSet,
		inFlightMailboxUncertainDropped: session.InFlightMailboxUncertainDropped,
		semanticResidue:                 clonePersistedSemanticResidue(session.SemanticSessionResidue),
		producedDocument:                clonePersistedProducedDocument(session.ProducedDocument),
		parentExecutionTools:            cloneParentExecutionTools(session.ParentExecutionTools),
		parentExecutionKnown:            session.ParentExecutionKnown,
	}
}

func (cm *ConversationMemory) writeDetachedUser(userID string) error {
	if cm.sqliteActive() {
		cm.markSQLiteSessionDirty(userID)
		cm.flushMu.Lock()
		defer cm.flushMu.Unlock()
		return cm.flushSQLiteDirtyForUser(userID)
	}
	path, ok := cm.detachedPath(userID)
	if !ok {
		return fmt.Errorf("session %q is not detached", userID)
	}
	// Capture the revision before the snapshot. A mutation that lands after
	// this point bumps the revision and stays pending.
	gen := cm.detachedRevision(userID)
	err := func() error {
		cm.persistMu.Lock()
		defer cm.persistMu.Unlock()
		sh := cm.shardNoWait(userID)
		sh.mu.RLock()
		session := sh.sessions[userID]
		var snap persistedSession
		present := session != nil
		if present {
			snap = persistedFromSession(session)
		}
		sh.mu.RUnlock()
		side := memorySnapshot{Sessions: map[string]persistedSession{}}
		if present {
			side.Sessions[userID] = snap
		}
		return writeMemorySnapshotFile(path, side)
	}()
	if err != nil {
		// Keep the shared file intact. A later side-file retry picks this up.
		// Marking the shared store dirty here would omit this owner from the
		// main snapshot before the side file exists.
		cm.noteDetachedPending(userID)
		return err
	}
	cm.clearDetachedPendingGen(userID, gen)
	return nil
}

func sanitizeConversationEntriesWithBaseline(entries, rawBaseline, sanitizedBaseline []ConversationEntry) []ConversationEntry {
	if len(entries) == 0 {
		return entries
	}
	if len(rawBaseline) == 0 && len(sanitizedBaseline) > 0 {
		// Rows loaded from SQLite are already sanitized; the sanitized
		// baseline doubles as the raw comparison baseline until the next
		// flush stores an explicit raw snapshot.
		rawBaseline = sanitizedBaseline
	}
	// Fast path: an untouched transcript is the common flush. Comparing it
	// position by position avoids allocating the whole rawIndex map for
	// entries that are about to be shared as the sanitized baseline. A
	// duplicate or empty ID falls through to the map path so alignment keeps
	// its original meaning.
	if len(entries) == len(rawBaseline) && len(entries) == len(sanitizedBaseline) {
		aligned := true
		for i := range entries {
			if entries[i].ID == "" || entries[i].ID != rawBaseline[i].ID || !conversationEntriesEqual(entries[i], rawBaseline[i]) {
				aligned = false
				break
			}
		}
		if aligned {
			return sanitizedBaseline
		}
	}
	rawIndex := make(map[string]int, len(rawBaseline))
	for i, entry := range rawBaseline {
		if entry.ID == "" {
			continue
		}
		if _, exists := rawIndex[entry.ID]; !exists {
			rawIndex[entry.ID] = i
		}
	}
	baselineMatch := func(entry ConversationEntry) (int, bool) {
		if entry.ID == "" {
			return 0, false
		}
		rawIdx, ok := rawIndex[entry.ID]
		if !ok || rawIdx >= len(sanitizedBaseline) || !conversationEntriesEqual(rawBaseline[rawIdx], entry) {
			return 0, false
		}
		return rawIdx, true
	}
	var out []ConversationEntry
	aligned := len(entries) == len(sanitizedBaseline)
	for i, entry := range entries {
		if rawIdx, ok := baselineMatch(entry); ok {
			if aligned && rawIdx != i {
				aligned = false
			}
			if out != nil {
				out[i] = sanitizedBaseline[rawIdx]
			}
			continue
		}
		aligned = false
		if out == nil {
			out = make([]ConversationEntry, len(entries))
			for j := 0; j < i; j++ {
				if rawIdx, ok := baselineMatch(entries[j]); ok {
					out[j] = sanitizedBaseline[rawIdx]
				}
			}
		}
		next, _ := sanitizeConversationEntryForPersistence(entry)
		out[i] = next
	}
	if out != nil {
		return out
	}
	if aligned {
		// The whole transcript still matches the sanitized baseline; share it
		// instead of cloning every struct header on an unchanged flush.
		return sanitizedBaseline
	}
	out = make([]ConversationEntry, len(entries))
	for i, entry := range entries {
		rawIdx, _ := baselineMatch(entry)
		out[i] = sanitizedBaseline[rawIdx]
	}
	return out
}

func persistedFromSession(session *conversationSession) persistedSession {
	entries := sanitizeConversationEntriesWithBaseline(session.entries, session.persistedRawEntries, session.persistedEntries)
	return persistedSession{
		Entries:                         entries,
		ActiveBranchTipID:               session.activeBranchTipID,
		LastAccess:                      session.lastAccess,
		UnfinishedSlot:                  CloneUnfinishedTaskSlot(session.unfinishedSlot),
		RecoverySlots:                   cloneRecoverySlots(session.recoverySlots),
		ActiveSlotID:                    session.activeSlotID,
		InFlightTask:                    session.inFlightTask,
		InFlightProjectPath:             session.inFlightProjectPath,
		InFlightSetAt:                   session.inFlightSetAt,
		InFlightRunID:                   session.inFlightRunID,
		InFlightSequence:                session.inFlightSequence,
		InFlightLastTool:                session.inFlightLastTool,
		InFlightSideEffect:              session.inFlightSideEffect,
		InFlightMailboxResultBaseline:   session.inFlightMailboxResultBaseline,
		InFlightMailboxBaselineSet:      session.inFlightMailboxBaselineSet,
		InFlightMailboxUncertainDropped: session.inFlightMailboxUncertainDropped,
		SemanticSessionResidue:          clonePersistedSemanticResidue(session.semanticResidue),
		ProducedDocument:                clonePersistedProducedDocument(session.producedDocument),
		ParentExecutionTools:            cloneParentExecutionTools(session.parentExecutionTools),
		ParentExecutionKnown:            session.parentExecutionKnown,
	}
}

func (cm *ConversationMemory) noteDetachedPendingIfLoaded(userID string) {
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	present := sh.sessions[userID] != nil
	sh.mu.RUnlock()
	if present {
		cm.noteDetachedPending(userID)
	}
}

func (cm *ConversationMemory) loadDetachedSession(userID, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cm.noteDetachedPendingIfLoaded(userID)
			return nil
		}
		return err
	}
	var snapshot memorySnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return err
	}
	session, ok := snapshot.Sessions[userID]
	if !ok {
		cm.noteDetachedPendingIfLoaded(userID)
		return nil
	}
	session = cm.sanitizeSideSessionIfLegacy(userID, snapshot, session)
	// shardNoWait: this runs from loadFromDisk, which may already be inside
	// the background loadOnce. shard() would re-enter that Once and deadlock.
	sh := cm.shardNoWait(userID)
	sh.mu.Lock()
	current := sh.sessions[userID]
	replace := sideReplacesCurrent(current, session)
	sh.mu.Unlock()
	if !replace {
		if current != nil && !session.LastAccess.IsZero() && session.LastAccess.Before(current.lastAccess) {
			cm.noteDetachedPending(userID)
		}
		return nil
	}
	cm.installPersistedSession(userID, session)
	return nil
}

// LoadSeparateSessionEntries reads one owner's entries using the legacy detached
// path as a lookup key. It supports JSON and SQLite without starting an agent loop.
func LoadSeparateSessionEntries(path, userID string) ([]ConversationEntry, error) {
	userID = strings.TrimSpace(userID)
	path = strings.TrimSpace(path)
	if userID == "" || path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return loadSQLiteSeparateSessionEntries(path, userID)
		}
		return nil, err
	}
	var snapshot memorySnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, err
	}
	session, ok := snapshot.Sessions[userID]
	if !ok || len(session.Entries) == 0 {
		return nil, nil
	}
	return append([]ConversationEntry(nil), session.Entries...), nil
}

func writeMemorySnapshotFile(path string, snapshot memorySnapshot) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	// Every writer goes through here, and every writer sanitizes its entries
	// before building persistedSession. Stamping the version is what lets the
	// loader skip that same pass when it reads the file back.
	snapshot.SchemaVersion = memorySnapshotSchemaVersion
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(snapshot); err != nil {
		return err
	}
	data := bytes.TrimRight(buf.Bytes(), "\n")
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func (cm *ConversationMemory) loadFromDisk() error {
	if cm.storePath == "" {
		return nil
	}
	if !cm.legacyJSON {
		store, err := openConversationSQLite(cm.storePath)
		if err == nil {
			cm.sqlite = store
			return cm.loadFromSQLite()
		}
		cm.legacyJSON = true
		log.Printf("[ConversationMemory] SQLite open/migration failed; using legacy JSON path=%q err=%v", cm.storePath, err)
	}
	return cm.loadFromDiskLegacyJSON()
}

func (cm *ConversationMemory) loadFromDiskLegacyJSON() error {
	data, err := os.ReadFile(cm.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var snapshot memorySnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return err
	}
	needsRewrite := false
	now := time.Now()
	// A store written by this version (or newer) already holds sanitized
	// entries: writeMemorySnapshotFile stamps the version and every writer
	// sanitizes first. Re-running the pass costs seconds on a large transcript
	// and changes nothing, so only pre-versioning files pay for it.
	entriesAlreadyClean := !snapshotEntriesNeedSanitize(snapshot.SchemaVersion)
	if !entriesAlreadyClean {
		log.Printf("[ConversationMemory] legacy store schema=%d; sanitizing entries on load", snapshot.SchemaVersion)
	}
	const projectTabSessionMaxAge = 30 * 24 * time.Hour
	for userID, session := range snapshot.Sessions {
		// T18: Skip project tab sessions that haven't been accessed in 30 days.
		// Project tab sessions have userID format "desktop-user:{path}" (contains
		// a colon after the "desktop-user" prefix, distinguishing them from the
		// plain "desktop-user" local session).
		if strings.HasPrefix(userID, "desktop-user:") && len(userID) > len("desktop-user:") {
			hasRecoveryWork := unfinishedSlotIsPendingDecision(session.UnfinishedSlot) || len(session.RecoverySlots) > 0 || strings.TrimSpace(session.InFlightTask) != ""
			if !hasRecoveryWork && !session.LastAccess.IsZero() && now.Sub(session.LastAccess) > projectTabSessionMaxAge {
				log.Printf("[ConversationMemory] evicting stale project tab session user=%s (last_access=%v, age=%v)",
					userID, session.LastAccess, now.Sub(session.LastAccess))
				needsRewrite = true
				continue
			}
		}
		entries := session.Entries
		if !entriesAlreadyClean {
			sanitized, sanitizedChanged := sanitizeConversationEntriesForPersistence(entries)
			if sanitizedChanged {
				entries = sanitized
			}
			// Either way the file must be rewritten, so the next load can skip
			// this pass.
			needsRewrite = true
		}

		// Enforce structural invariant: no orphaned tool messages.
		// A tool entry is orphaned if no preceding assistant entry declares
		// its tool_call_id. This can happen if a previous version of
		// applyHistoryCompression or trimHistoryWithSummary split a tool-call group.
		// Repair on load so no downstream code ever sees corrupted data.
		repaired := repairOrphanedToolEntries(entries)
		if len(repaired) != len(entries) {
			log.Printf("[ConversationMemory] repaired %d orphaned tool entries for user=%s on load",
				len(entries)-len(repaired), userID)
			entries = repaired
			needsRewrite = true
		}
		deduped := DeduplicateAdjacentAssistantEntries(entries)
		if len(deduped) != len(entries) {
			log.Printf("[ConversationMemory] removed %d duplicate assistant entries for user=%s on load",
				len(entries)-len(deduped), userID)
			entries = deduped
			needsRewrite = true
		}
		inFlightSetAt := session.InFlightSetAt
		if strings.TrimSpace(session.InFlightTask) != "" && inFlightSetAt.IsZero() {
			inFlightSetAt = session.LastAccess
			needsRewrite = true
		}
		if unfinishedSlotHasRetiredSessionID(session.UnfinishedSlot) {
			needsRewrite = true
		}

		sh := cm.shardNoWait(userID)
		sh.mu.Lock()
		// Same field set as the SQLite loader. A hand-written literal here
		// dropped the mailbox baseline on the JSON fallback.
		loaded := conversationSessionFromPersisted(session)
		loaded.entries = entries
		loaded.inFlightSetAt = inFlightSetAt
		sh.sessions[userID] = loaded
		sh.mu.Unlock()
	}
	if err := cm.overlayDetachedSessions(); err != nil {
		log.Printf("[ConversationMemory] detached session overlay failed path=%q err=%v", cm.detachedIndexPath(), err)
	}
	if cm.promoteRecoverableCheckpoints(time.Now()) > 0 {
		needsRewrite = true
	} else if cm.expireStaleInFlightTasks(time.Now(), InFlightTaskLease) > 0 {
		needsRewrite = true
	}
	if needsRewrite {
		cm.markDirtyAndScheduleFlush()
	}
	return nil
}

func sanitizeConversationEntriesForPersistence(entries []ConversationEntry) ([]ConversationEntry, bool) {
	if len(entries) == 0 {
		return entries, false
	}
	var out []ConversationEntry
	for i, entry := range entries {
		next, entryChanged := sanitizeConversationEntryForPersistence(entry)
		if !entryChanged {
			continue
		}
		if out == nil {
			out = make([]ConversationEntry, len(entries))
			copy(out, entries)
		}
		out[i] = next
	}
	if out == nil {
		return entries, false
	}
	return out, true
}

func sanitizeConversationEntryForPersistence(entry ConversationEntry) (ConversationEntry, bool) {
	changed := false
	content := sanitizeConversationPersistenceValue("content", entry.Content)
	if text, ok := content.(string); ok {
		content = stripPlainToolCallPersistenceLeak(StripRolePrefixHallucination(llm.StripLeakedReasoningProtocol(text)))
	}
	if !persistenceValueUnchanged(entry.Content, content) {
		entry.Content = content
		changed = true
	}
	reasoning := stripPlainToolCallPersistenceLeak(StripRolePrefixHallucinationLeading(llm.StripLeakedReasoningProtocol(security.RedactSensitiveString(entry.ReasoningContent))))
	if reasoning != entry.ReasoningContent {
		entry.ReasoningContent = reasoning
		changed = true
	}
	if entry.ToolCalls != nil {
		toolCalls := sanitizeConversationPersistenceValue("tool_calls", entry.ToolCalls)
		if !persistenceValueUnchanged(entry.ToolCalls, toolCalls) {
			entry.ToolCalls = toolCalls
			changed = true
		}
	}
	if toolCallID := security.RedactSensitiveString(entry.ToolCallID); toolCallID != entry.ToolCallID {
		entry.ToolCallID = toolCallID
		changed = true
	}
	if toolName := security.RedactSensitiveString(entry.ToolName); toolName != entry.ToolName {
		entry.ToolName = toolName
		changed = true
	}
	if toolOutcome := security.RedactSensitiveString(entry.ToolOutcome); toolOutcome != entry.ToolOutcome {
		entry.ToolOutcome = toolOutcome
		changed = true
	}
	return entry, changed
}

func persistenceValueUnchanged(before, after interface{}) bool {
	beforeText, beforeIsText := before.(string)
	afterText, afterIsText := after.(string)
	if beforeIsText || afterIsText {
		return beforeIsText && afterIsText && beforeText == afterText
	}
	return reflect.DeepEqual(before, after)
}

// stripPlainToolCallPersistenceLeak truncates content at the first leaked
// tool-call markup (<tool_call>, <longcat_tool_call>, "tool_call": {...},
// <|tool_call_begin|>…). A bare English mention of the word "tool_call" —
// common in reasoning text such as "I'll issue a tool_call to bash" — is not
// markup and must not truncate the entry.
func hasASCIIFold(value, needle string) bool {
	if needle == "" || len(value) < len(needle) {
		return false
	}
	for i := 0; i+len(needle) <= len(value); i++ {
		matched := true
		for j := 0; j < len(needle); j++ {
			c := value[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func stripPlainToolCallPersistenceLeak(content string) string {
	if !hasASCIIFold(content, "tool_call") {
		return content
	}
	lower := strings.ToLower(content)
	idx := strings.Index(lower, "tool_call")
	for idx >= 0 {
		if cut, ok := toolCallMarkupCutIndex(lower, idx); ok {
			return strings.TrimSpace(content[:cut])
		}
		next := strings.Index(lower[idx+len("tool_call"):], "tool_call")
		if next < 0 {
			return content
		}
		idx += len("tool_call") + next
	}
	return content
}

// toolCallMarkupCutIndex reports whether the "tool_call" occurrence at idx is
// part of tool-call markup — wrapped in tag/quote/sentinel characters, used
// as a JSON key ("tool_call":), or immediately followed by a JSON payload
// (TOOL_CALL\n{...}) — and returns the index where truncation should start
// (including an immediately preceding markup opener such as '<' or '"').
// Plain-English uses ("the tool_call failed") are not markup.
func toolCallMarkupCutIndex(lower string, idx int) (int, bool) {
	if cut, ok := longcatToolCallCut(lower, idx); ok {
		return cut, true
	}
	if idx > 0 {
		switch lower[idx-1] {
		case '<', '"', '\'', '|', '`':
			// Walk back over consecutive opener characters so sentinels like
			// <|tool_call_begin|> are cut at the '<', not the '|'.
			cut := idx - 1
			for cut > 0 {
				switch lower[cut-1] {
				case '<', '"', '\'', '|', '`':
					cut--
				default:
					return cut, true
				}
			}
			return cut, true
		}
	}
	end := idx + len("tool_call")
	for end < len(lower) && (lower[end] == ' ' || lower[end] == '\t' || lower[end] == '\n' || lower[end] == '\r') {
		end++
	}
	if end < len(lower) {
		switch lower[end] {
		case '>', '"', '\'', ':', '|', '`', '{', '[':
			return idx, true
		}
	}
	return 0, false
}

// longcatToolCallCut recognizes <longcat_tool_call> and </longcat_tool_call>.
// The word tool_call sits after an underscore, so the generic opener check
// would leave the "<longcat_" prefix in the stored message.
func longcatToolCallCut(lower string, idx int) (int, bool) {
	const prefix = "longcat_"
	if idx < len(prefix) || lower[idx-len(prefix):idx] != prefix {
		return 0, false
	}
	start := idx - len(prefix)
	if start > 0 && lower[start-1] == '/' {
		start--
	}
	if start == 0 || lower[start-1] != '<' {
		return 0, false
	}
	return start - 1, true
}

func sanitizeConversationPersistenceValue(key string, value interface{}) interface{} {
	sanitized := security.SanitizeSensitiveValue(key, value)
	if !reflect.DeepEqual(sanitized, value) {
		return sanitized
	}
	switch value.(type) {
	case nil, string, map[string]interface{}, map[string]string, []interface{}, []string:
		return sanitized
	}
	data, err := json.Marshal(value)
	if err != nil {
		return sanitized
	}
	var decoded interface{}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return sanitized
	}
	return security.SanitizeSensitiveValue(key, decoded)
}

// repairOrphanedToolEntries removes tool entries whose tool_call_id has no
// matching assistant(tool_calls) declaration. Returns the input slice
// unchanged if no orphans are found (zero allocation fast path).
func repairOrphanedToolEntries(entries []ConversationEntry) []ConversationEntry {
	// Fast path: check if any tool entries exist at all.
	hasToolEntries := false
	for _, e := range entries {
		if e.Role == "tool" {
			hasToolEntries = true
			break
		}
	}
	if !hasToolEntries {
		return entries
	}

	// Build set of declared tool_call IDs from assistant entries.
	declaredIDs := make(map[string]bool)
	for _, e := range entries {
		if e.Role != "assistant" || e.ToolCalls == nil {
			continue
		}
		for _, id := range extractToolCallIDs(e.ToolCalls) {
			declaredIDs[id] = true
		}
	}

	// Check if all tool entries are valid.
	allValid := true
	for _, e := range entries {
		if e.Role == "tool" && (e.ToolCallID == "" || !declaredIDs[e.ToolCallID]) {
			allValid = false
			break
		}
	}
	if allValid {
		return entries // zero allocation — no orphans found
	}

	// Remove orphaned tool entries.
	result := make([]ConversationEntry, 0, len(entries))
	for _, e := range entries {
		if e.Role == "tool" && (e.ToolCallID == "" || !declaredIDs[e.ToolCallID]) {
			continue
		}
		result = append(result, e)
	}
	return result
}

// extractToolCallIDs extracts tool_call IDs from a ToolCalls field.
// Handles both []interface{} (from JSON round-trip) and typed slices
// (from in-process construction) via json.Marshal fallback.
func extractToolCallIDs(toolCalls interface{}) []string {
	// Fast path: after JSON round-trip, ToolCalls is []interface{}.
	if arr, ok := toolCalls.([]interface{}); ok {
		ids := make([]string, 0, len(arr))
		for _, item := range arr {
			if m, ok := item.(map[string]interface{}); ok {
				if id, ok := m["id"].(string); ok && id != "" {
					ids = append(ids, id)
				}
			}
		}
		return ids
	}
	// Fallback: typed slice — marshal/unmarshal to extract IDs.
	data, err := json.Marshal(toolCalls)
	if err != nil {
		return nil
	}
	var calls []struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &calls) != nil {
		return nil
	}
	ids := make([]string, 0, len(calls))
	for _, c := range calls {
		if c.ID != "" {
			ids = append(ids, c.ID)
		}
	}
	return ids
}
