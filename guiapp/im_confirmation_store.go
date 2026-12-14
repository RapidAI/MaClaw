package guiapp

import (
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"
)

const confirmationTTL = 2 * time.Hour

type pendingConfirmation struct {
	ID              string             `json:"id"`
	UserID          string             `json:"user_id"`
	OriginalText    string             `json:"original_text"`
	ResumeText      string             `json:"resume_text"`
	Summary         string             `json:"summary"`
	TaskType        string             `json:"task_type"`
	TargetPaths     []string           `json:"target_paths,omitempty"`
	PlannedActions  []string           `json:"planned_actions,omitempty"`
	RiskFlags       []string           `json:"risk_flags,omitempty"`
	RevisionHints   []string           `json:"revision_hints,omitempty"`
	Status          confirmationStatus `json:"status"`
	CreatedAt       time.Time          `json:"created_at"`
	UpdatedAt       time.Time          `json:"updated_at"`
	LastProjectPath string             `json:"last_project_path,omitempty"`

	// EnhancedSummary is the LLM-generated structured understanding of the
	// user's request. When non-empty, it replaces the raw-text Summary in
	// the confirmation card shown to the user.
	EnhancedSummary string `json:"enhanced_summary,omitempty"`

	// EnhancedInstruction is the LLM-generated structured instruction that
	// replaces OriginalText as the agent loop input after user confirms.
	// This gives the agent a clearer, more actionable directive than the
	// user's raw conversational input.
	EnhancedInstruction string `json:"enhanced_instruction,omitempty"`

	// Workflow confirmation fields are set when the user is asked whether to
	// start a matched multi-phase workflow. If the user declines, the original
	// request falls through to the normal agent loop once.
	WorkflowType        string   `json:"workflow_type,omitempty"`
	WorkflowSummary     string   `json:"workflow_summary,omitempty"`
	WorkflowGoals       []string `json:"workflow_goals,omitempty"`
	WorkflowConstraints []string `json:"workflow_constraints,omitempty"`
	WorkflowConfidence  float64  `json:"workflow_confidence,omitempty"`
	WorkflowStartReply  string   `json:"workflow_start_reply,omitempty"`
}

type confirmationSnapshot struct {
	Items map[string]*pendingConfirmation `json:"items"`
}

type aiConfirmationStore struct {
	mu           sync.RWMutex
	items        map[string]*pendingConfirmation
	storePath    string
	dbMu         sync.Mutex
	db           *sql.DB
	dbPath       string
	jsonPath     string
	legacySealed bool
}

func newAIConfirmationStore(storePath string) *aiConfirmationStore {
	s := &aiConfirmationStore{
		items:     make(map[string]*pendingConfirmation),
		storePath: strings.TrimSpace(storePath),
	}
	_ = s.loadFromDisk()
	return s
}

func (s *aiConfirmationStore) get(userID string) *pendingConfirmation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item := s.items[userID]
	if item == nil {
		return nil
	}
	clone := *item
	clone.Status = normalizeConfirmationStatus(clone.Status.String())
	clone.TargetPaths = append([]string(nil), item.TargetPaths...)
	clone.PlannedActions = append([]string(nil), item.PlannedActions...)
	clone.RiskFlags = append([]string(nil), item.RiskFlags...)
	clone.RevisionHints = append([]string(nil), item.RevisionHints...)
	clone.WorkflowGoals = append([]string(nil), item.WorkflowGoals...)
	clone.WorkflowConstraints = append([]string(nil), item.WorkflowConstraints...)
	return &clone
}

func (s *aiConfirmationStore) set(item *pendingConfirmation) {
	if item == nil || strings.TrimSpace(item.UserID) == "" {
		return
	}
	clone := *item
	clone.Status = normalizeConfirmationStatus(clone.Status.String())
	clone.TargetPaths = append([]string(nil), item.TargetPaths...)
	clone.PlannedActions = append([]string(nil), item.PlannedActions...)
	clone.RiskFlags = append([]string(nil), item.RiskFlags...)
	clone.RevisionHints = append([]string(nil), item.RevisionHints...)
	clone.WorkflowGoals = append([]string(nil), item.WorkflowGoals...)
	clone.WorkflowConstraints = append([]string(nil), item.WorkflowConstraints...)
	s.mu.Lock()
	s.items[item.UserID] = &clone
	s.mu.Unlock()
	_ = s.saveToDisk()
}

func (s *aiConfirmationStore) clear(userID string) {
	s.mu.Lock()
	_, existed := s.items[userID]
	if existed {
		delete(s.items, userID)
	}
	s.mu.Unlock()
	if existed {
		_ = s.saveToDisk()
	}
}

func (s *aiConfirmationStore) clearExpired(now time.Time) {
	s.mu.Lock()
	changed := false
	for userID, item := range s.items {
		if item == nil || now.Sub(item.UpdatedAt) > confirmationTTL {
			delete(s.items, userID)
			changed = true
		}
	}
	s.mu.Unlock()
	if changed {
		_ = s.saveToDisk()
	}
}

func (s *aiConfirmationStore) stop() {
	if s == nil {
		return
	}
	s.dbMu.Lock()
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
	s.dbMu.Unlock()
}

func (s *aiConfirmationStore) saveToDisk() error {
	if s == nil || strings.TrimSpace(s.storePath) == "" {
		return nil
	}
	s.mu.RLock()
	items := cloneConfirmations(s.items)
	s.mu.RUnlock()
	// Under test keep per-call open/close so tests that discard the store
	// without calling stop() never leave a Windows TempDir SQLite file locked.
	if testing.Testing() {
		return saveConfirmations(s.storePath, items)
	}
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db == nil {
		jsonPath, dbPath := confirmationStorePaths(s.storePath)
		if dbPath == "" {
			return nil
		}
		db, err := openConfirmationDB(dbPath)
		if err != nil {
			return err
		}
		s.db = db
		s.dbPath = dbPath
		s.jsonPath = jsonPath
	}
	if err := saveConfirmationsWithDB(s.db, s.jsonPath, items, &s.legacySealed); err != nil {
		// Drop the cached handle on write error so the next call re-opens cleanly.
		_ = s.db.Close()
		s.db = nil
		s.legacySealed = false
		return err
	}
	return nil
}

func (s *aiConfirmationStore) loadFromDisk() error {
	if s == nil || strings.TrimSpace(s.storePath) == "" {
		return nil
	}
	items, err := loadConfirmations(s.storePath)
	if len(items) > 0 {
		s.mu.Lock()
		for userID, item := range items {
			s.items[userID] = item
		}
		s.mu.Unlock()
	}
	return err
}
