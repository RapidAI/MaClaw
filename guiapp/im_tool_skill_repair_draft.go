package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
)

// This file implements the human-reviewed repair-draft flow for file-backed
// skills (P0-4 of the skill self-evolution fix plan). The evolution pipeline
// never auto-applies repairs to file-backed skills; it writes a draft under
// <skill_dir>/.evolution-drafts/ and emits skill:repair_draft_ready. The
// manage_skill actions below list, apply (write back skill.yaml + config) or
// reject those drafts.

// repairDraftStepsSummary is a compact, LLM/UI-friendly view of a step list.
type repairDraftStepsSummary struct {
	Count   int      `json:"count"`
	Actions []string `json:"actions,omitempty"`
}

func summarizeRepairDraftSteps(steps []corelib.NLSkillStep) repairDraftStepsSummary {
	out := repairDraftStepsSummary{Count: len(steps)}
	for _, s := range steps {
		action := strings.TrimSpace(s.Action)
		if action == "" {
			continue
		}
		out.Actions = append(out.Actions, action)
	}
	return out
}

// repairDraftStepView is the frontend contract for one step inside a listed
// repair draft: action + params (passed through untruncated) plus the
// advanced fields apply will write back verbatim, so reviewers can see them.
type repairDraftStepView struct {
	Action    string                 `json:"action"`
	Params    map[string]interface{} `json:"params"`
	OnError   string                 `json:"on_error"`
	Name      string                 `json:"name,omitempty"`
	Label     string                 `json:"label,omitempty"`
	When      string                 `json:"when,omitempty"`
	Capture   map[string]string      `json:"capture,omitempty"`
	Condition string                 `json:"condition,omitempty"`
}

func repairDraftStepViews(steps []corelib.NLSkillStep) []repairDraftStepView {
	out := make([]repairDraftStepView, 0, len(steps))
	for _, s := range steps {
		out = append(out, repairDraftStepView{
			Action:    s.Action,
			Params:    s.Params,
			OnError:   s.OnError,
			Name:      s.Name,
			Label:     s.Label,
			When:      s.When,
			Capture:   s.Capture,
			Condition: s.Condition,
		})
	}
	return out
}

// sameRepairDraftSteps reports whether two step lists are semantically equal.
// Comparison goes through canonical JSON so numeric params surviving the
// draft's JSON round-trip (int → float64) don't register as false mismatches.
// Both sides are normalized like the scanner does (empty on_error → "stop",
// nil params → empty map) so a draft captured before/without hydration and a
// fresh disk re-parse don't falsely conflict over representation defaults.
func sameRepairDraftSteps(a, b []corelib.NLSkillStep) bool {
	normalize := func(steps []corelib.NLSkillStep) []corelib.NLSkillStep {
		out := make([]corelib.NLSkillStep, len(steps))
		for i, s := range steps {
			if s.OnError == "" {
				s.OnError = "stop"
			}
			if s.Params == nil {
				s.Params = map[string]interface{}{}
			}
			out[i] = s
		}
		return out
	}
	aj, _ := json.Marshal(normalize(a))
	bj, _ := json.Marshal(normalize(b))
	return string(aj) == string(bj)
}

// truncateRepairExplanation caps the explanation embedded into a LastError
// artifact marker so the marker stays a compact one-liner.
func truncateRepairExplanation(s string) string {
	const max = 200
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "..."
}

// findFileBackedSkillEntry loads the skill list and returns the entry matching
// name when it exists and is file-backed (source=file + skill_dir). The
// returned entry is a deep copy safe to mutate.
func findFileBackedSkillEntry(app *App, name string) (*corelib.NLSkillEntry, string) {
	if app == nil {
		return nil, "app not initialized"
	}
	app.ensureInteractionInfra()
	if app.skillExecutor == nil {
		return nil, "skill executor not initialized"
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "name is required"
	}
	skills := app.skillExecutor.loadSkills()
	for i := range skills {
		if !skills[i].MatchesName(name) {
			continue
		}
		entry := cskill.CloneNLSkillEntry(&skills[i])
		if !cskill.IsFileBackedSkill(*entry) {
			return nil, fmt.Sprintf("skill %q is not file-backed; repair drafts only apply to file-backed skills", entry.Name)
		}
		return entry, ""
	}
	return nil, fmt.Sprintf("skill %q not found", name)
}

// resolveRepairDraftPath validates that draftName refers to a *.json file
// directly inside <skillDir>/.evolution-drafts/ and returns its absolute path.
// Any path traversal (../, absolute paths, separators) is rejected.
func resolveRepairDraftPath(skillDir, draftName string) (string, error) {
	draftName = strings.TrimSpace(draftName)
	if draftName == "" {
		return "", fmt.Errorf("draft file name is required")
	}
	if filepath.Base(draftName) != draftName || strings.Contains(draftName, "..") ||
		strings.ContainsAny(draftName, `/\`) || filepath.IsAbs(draftName) {
		return "", fmt.Errorf("invalid draft file name %q: must be a plain file name inside %s", draftName, cskill.RepairDraftsDirName)
	}
	if !strings.HasSuffix(strings.ToLower(draftName), ".json") {
		return "", fmt.Errorf("invalid draft file name %q: must end with .json", draftName)
	}
	dir := filepath.Join(strings.TrimSpace(skillDir), cskill.RepairDraftsDirName)
	path := filepath.Join(dir, draftName)
	// Defense in depth: the resolved path must stay inside the drafts dir.
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("draft path %q escapes %s", draftName, cskill.RepairDraftsDirName)
	}
	return path, nil
}

func readRepairDraftFile(path string) (cskill.RepairDraft, error) {
	var draft cskill.RepairDraft
	data, err := os.ReadFile(path)
	if err != nil {
		return draft, err
	}
	if err := json.Unmarshal(data, &draft); err != nil {
		return draft, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return draft, nil
}

type repairDraftCacheEntry struct {
	info         os.FileInfo
	size         int64
	modTimeNanos int64
	draft        cskill.RepairDraft
	err          error
	cachedAt     time.Time
}

const repairDraftReadCacheMaxEntries = 128

var (
	repairDraftReadCacheMu sync.Mutex
	repairDraftReadCache   = map[string]repairDraftCacheEntry{}
)

func storeRepairDraftReadCacheLocked(path string, ent repairDraftCacheEntry) {
	if len(repairDraftReadCache) >= repairDraftReadCacheMaxEntries {
		oldestKey := ""
		var oldest time.Time
		for key, cached := range repairDraftReadCache {
			if key == path {
				continue
			}
			if oldestKey == "" || cached.cachedAt.Before(oldest) {
				oldestKey, oldest = key, cached.cachedAt
			}
		}
		if oldestKey != "" {
			delete(repairDraftReadCache, oldestKey)
		}
	}
	repairDraftReadCache[path] = ent
}

func deleteRepairDraftReadCache(path string) {
	repairDraftReadCacheMu.Lock()
	delete(repairDraftReadCache, path)
	repairDraftReadCacheMu.Unlock()
}

func readRepairDraftFileCached(path string, info os.FileInfo) (cskill.RepairDraft, error) {
	repairDraftReadCacheMu.Lock()
	entry, ok := repairDraftReadCache[path]
	repairDraftReadCacheMu.Unlock()
	if ok && entry.size == info.Size() && entry.modTimeNanos == info.ModTime().UnixNano() && entry.info != nil && os.SameFile(entry.info, info) {
		return entry.draft, entry.err
	}
	draft, err := readRepairDraftFile(path)
	repairDraftReadCacheMu.Lock()
	storeRepairDraftReadCacheLocked(path, repairDraftCacheEntry{
		info:         info,
		size:         info.Size(),
		modTimeNanos: info.ModTime().UnixNano(),
		draft:        draft,
		err:          err,
		cachedAt:     time.Now(),
	})
	repairDraftReadCacheMu.Unlock()
	return draft, err
}

// toolListSkillRepairDrafts lists pending repair-draft summaries for
// file-backed skills. Args: name (optional skill name filter).
func (h *IMMessageHandler) toolListSkillRepairDrafts(args map[string]interface{}) string {
	if h == nil || h.app == nil {
		return `{"ok":false,"error":"app not initialized"}`
	}
	if h.app.skillExecutor == nil {
		return `{"ok":false,"error":"skill executor not initialized"}`
	}
	h.app.skillExecutor.suspendStatusOverlayPersistence()
	defer h.app.skillExecutor.resumeStatusOverlayPersistence()
	h.app.ensureInteractionInfra()
	if h.app.skillExecutor == nil {
		return `{"ok":false,"error":"skill executor not initialized"}`
	}
	filter := strings.TrimSpace(stringVal(args, "name"))
	if filter == "" {
		filter = strings.TrimSpace(stringVal(args, "skill"))
	}

	type draftItem struct {
		Skill           string                  `json:"skill"`
		Draft           string                  `json:"draft"`
		Explanation     string                  `json:"explanation,omitempty"`
		LastError       string                  `json:"last_error,omitempty"`
		CreatedAt       string                  `json:"created_at,omitempty"`
		Unreadable      bool                    `json:"unreadable,omitempty"`
		Disable         bool                    `json:"disable,omitempty"`
		OldStepsSummary repairDraftStepsSummary `json:"old_steps_summary"`
		NewStepsSummary repairDraftStepsSummary `json:"new_steps_summary"`
	}
	items := make([]draftItem, 0)
	skills := h.app.skillExecutor.loadSkills()
	for i := range skills {
		entry := skills[i]
		if !cskill.IsFileBackedSkill(entry) {
			continue
		}
		if filter != "" && !entry.MatchesName(filter) {
			continue
		}
		dir := filepath.Join(entry.SkillDir, cskill.RepairDraftsDirName)
		files, err := os.ReadDir(dir)
		if err != nil {
			continue // no drafts dir — nothing pending
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(strings.ToLower(f.Name()), ".json") {
				continue
			}
			path := filepath.Join(dir, f.Name())
			info, infoErr := f.Info()
			if infoErr != nil {
				if os.IsNotExist(infoErr) {
					continue
				}
				log.Printf("[skill-repair-draft] stat draft %s/%s: %v", entry.Name, f.Name(), infoErr)
				items = append(items, draftItem{Skill: entry.Name, Draft: f.Name(), Unreadable: true})
				continue
			}
			draft, err := readRepairDraftFileCached(path, info)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				log.Printf("[skill-repair-draft] list unreadable draft %s/%s: %v", entry.Name, f.Name(), err)
				items = append(items, draftItem{Skill: entry.Name, Draft: f.Name(), Unreadable: true})
				continue
			}
			items = append(items, draftItem{
				Skill:           entry.Name,
				Draft:           f.Name(),
				Explanation:     draft.Explanation,
				LastError:       draft.LastError,
				CreatedAt:       draft.CreatedAt,
				Disable:         draft.Disable,
				OldStepsSummary: summarizeRepairDraftSteps(draft.OldSteps),
				NewStepsSummary: summarizeRepairDraftSteps(draft.NewSteps),
			})
		}
	}
	payload := map[string]interface{}{
		"ok":            true,
		"non_executing": true,
		"boundary":      "read-only repair draft listing",
		"count":         len(items),
		"drafts":        items,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Sprintf("List repair drafts marshal failed: %v", err)
	}
	return string(data)
}

// skillYAMLPath returns the skill.yaml / skill.yml path inside skillDir, or ""
// when neither exists (SKILL.md-only skills have no machine-applicable steps
// file).
func skillYAMLPath(skillDir string) string {
	for _, name := range []string{"skill.yaml", "skill.yml"} {
		p := filepath.Join(skillDir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// recordReviewedDraftRepair mirrors corelib recordRepairAttempt for the
// human-reviewed draft channel: bumps the attempt counter (so max_attempts
// also gates the draft flow, including repeated rejections) and appends a
// history row tagged with the given via marker. On a successful apply it also
// rewrites LastError into a repair artifact marker (aligned with the
// automatic ApplyRepair path) so failure notifications queued before the
// apply don't regenerate drafts from the stale error.
func recordReviewedDraftRepair(skill *corelib.NLSkillEntry, draft cskill.RepairDraft, via string, success bool) {
	if skill == nil {
		return
	}
	// A reviewed apply is a successful candidate application and keeps the
	// current lifecycle status. A rejection, however, is a failed repair
	// attempt and must use the shared max-attempt policy so the draft path
	// cannot bypass automatic/force repair limits.
	if !success {
		cskill.RecordRepairAttemptFailure(skill, cskill.ExtractErrorClass(draft.LastError), draft.Explanation)
		if n := len(skill.RepairHistory); n > 0 {
			skill.RepairHistory[n-1].Via = via
		}
		return
	} else {
		skill.RepairAttemptCount++
		skill.LastRepairAt = time.Now().Format(time.RFC3339)
	}
	skill.RepairHistory = append(skill.RepairHistory, corelib.SkillRepairRecord{
		Timestamp:   skill.LastRepairAt,
		ErrorClass:  cskill.ExtractErrorClass(draft.LastError),
		Explanation: draft.Explanation,
		Success:     success,
		Via:         via,
	})
	if len(skill.RepairHistory) > 5 {
		skill.RepairHistory = skill.RepairHistory[len(skill.RepairHistory)-5:]
	}
	if success {
		prefix := "auto-repaired: "
		if draft.Disable {
			prefix = "auto-disabled: "
		}
		skill.LastError = prefix + truncateRepairExplanation(draft.Explanation)
	}
}

// recordRejectedDraftAttempt bumps only the attempt counter for a rejected
// draft whose file could not be parsed — no history row is possible without
// the draft content, but the counter must still advance so max_attempts
// eventually gates the LLM cost loop.
func recordRejectedDraftAttempt(skill *corelib.NLSkillEntry) {
	if skill == nil {
		return
	}
	before := len(skill.RepairHistory)
	cskill.RecordRepairAttemptFailure(skill, "draft_unreadable", "reviewed repair draft could not be parsed")
	// The unreadable file has no trustworthy explanation to retain. Keep the
	// counter/status transition, but preserve the historical contract that a
	// corrupt draft does not create a fabricated history row.
	if len(skill.RepairHistory) > before {
		skill.RepairHistory = skill.RepairHistory[:before]
	}
}

// saveRepairDraftSkills is indirected so tests can simulate a config persist
// failure and verify the skill.yaml rollback in toolApplySkillRepairDraft.
var saveRepairDraftSkills = func(exec *SkillExecutor, skills []corelib.NLSkillEntry) error {
	return exec.saveSkills(skills)
}

// removeReviewedRepairDraft is indirected so cleanup failures can be tested
// without changing the durable transaction code or relying on platform-specific
// file-lock behavior. Production uses the ordinary unlink operation.
var removeReviewedRepairDraft = func(path string) error {
	return os.Remove(path)
}

// persistReviewedDraftCompensation records the complete pre-mutation snapshot
// when a reviewed-draft transaction cannot finish its rollback. The durable
// queue is consumed by the evolution pipeline on startup; until recovery
// succeeds the affected skill must remain out of the executable path.
func persistReviewedDraftCompensation(requestID string, entry *corelib.NLSkillEntry, action, yamlPath string, yamlBackup []byte, yamlExists bool, config []corelib.NLSkillEntry, draftPath string, draftBackup []byte, draftExists bool, reason string) error {
	if entry == nil {
		return fmt.Errorf("missing skill for compensation")
	}
	record := cskill.NewEvolutionCompensationRecord(requestID, entry.Name, action, yamlPath, yamlBackup, yamlExists, config, reason)
	record.SetDraftBackup(draftPath, draftBackup, draftExists)
	return cskill.PersistEvolutionCompensation(record)
}

// commitReviewedDraftRejection records the rejection attempt through the
// shared committer. Reject does not rewrite skill.yaml; it only updates the
// config overlay and removes the draft after the final audit succeeds.
func (h *IMMessageHandler) commitReviewedDraftRejection(entry *corelib.NLSkillEntry, draft cskill.RepairDraft, draftErr error, draftPath string, draftBytes []byte, auditData map[string]string) string {
	fail := func(extra map[string]interface{}, msg string) string {
		payload := map[string]interface{}{"ok": false, "error": msg}
		for k, v := range extra {
			payload[k] = v
		}
		data, _ := json.MarshalIndent(payload, "", "  ")
		return string(data)
	}
	if h == nil || h.app == nil || h.app.skillExecutor == nil || entry == nil {
		return fail(nil, "skill executor not initialized")
	}
	exec := h.app.skillExecutor
	candidate := *entry
	committer := &cskill.SkillCommitter{
		SkillLoader: func() []corelib.NLSkillEntry { return exec.loadSkills() },
		SkillSaver: func(skills []corelib.NLSkillEntry) error {
			return exec.withSkillListMutate(func() error { return saveRepairDraftSkills(exec, skills) })
		},
		RollbackSkillSaver: func(skills []corelib.NLSkillEntry) error {
			// Keep the rejection path's injectable saver on rollback as well. This
			// preserves the durable-compensation guarantee when the config store
			// itself is unavailable (and lets fault-injection tests exercise both
			// forward and restore writes).
			return exec.withSkillListMutate(func() error { return saveRepairDraftSkills(exec, skills) })
		},
		EntryMerger: func(dst, _ *corelib.NLSkillEntry) {
			if dst == nil {
				return
			}
			if draftErr != nil {
				recordRejectedDraftAttempt(dst)
			} else {
				recordReviewedDraftRepair(dst, draft, "reviewed_draft_rejected", false)
			}
		},
		DefinitionWriter: func(*corelib.NLSkillEntry) error { return nil },
		IndexRefresher:   func() error { return h.app.refreshSkillIndexesAfterMutationChecked(entry.Name) },
		FinalAuditor: func(event string, data map[string]string) error {
			return cskill.RecordEvolutionEventStrict(event, data, "desktop")
		},
		CompensationMutator: func(record *cskill.EvolutionCompensationRecord) {
			record.SetDraftBackup(draftPath, draftBytes, true)
			record.SetPostCommitCleanupPaths([]string{draftPath})
		},
		PostCommitCleanup: func() error {
			err := removeReviewedRepairDraft(draftPath)
			if err == nil || os.IsNotExist(err) {
				deleteRepairDraftReadCache(draftPath)
				return nil
			}
			return err
		},
		ConfigRevision: auditData["config_revision"],
	}
	commitCtx := cskill.WithEvolutionRequestMetadata(context.Background(), auditData["request_id"], 1)
	// Serialize the final config/YAML/index publication with every other App
	// owned Skill mutation. Draft parsing and validation stay outside the lock;
	// only the durable commit boundary is serialized so a stale full-list
	// snapshot cannot overwrite a concurrent install/delete/status update.
	result := func() cskill.EvolutionCommitResult {
		h.app.installMutex.Lock()
		defer h.app.installMutex.Unlock()
		return committer.Commit(commitCtx, entry.Name, &candidate, cskill.EventSkillRepairDraftReady, auditData)
	}()
	if result.State != "committed" || result.CleanupStatus != "clear" {
		return fail(map[string]interface{}{"skill": entry.Name, "draft": auditData["draft"], "state": result.State, "cleanup_status": result.CleanupStatus}, fmt.Sprintf("reviewed draft rejection not committed: %s (%s)", result.State, result.FailureReason))
	}
	h.app.emitEvent(EventSkillRepairDraftReady, auditData)
	data, _ := json.MarshalIndent(map[string]interface{}{
		"ok": true, "skill": entry.Name, "draft": auditData["draft"], "rejected": true,
		"message": "repair draft rejected and removed", "state": result.State,
		"cleanup_status": result.CleanupStatus,
	}, "", "  ")
	return string(data)
}

// toolApplySkillRepairDraft applies a reviewed repair draft: validates the
// draft steps, writes them back to skill.yaml (hard gate — the yaml file is
// the only durable store for file-backed skills), persists the thin config
// overlay with repair counters, deletes the draft file, records an audit row
// and notifies the frontend.
// Args: name (required), draft (required file name).
func (h *IMMessageHandler) toolApplySkillRepairDraft(args map[string]interface{}) string {
	fail := func(extra map[string]interface{}, msg string) string {
		payload := map[string]interface{}{"ok": false, "error": msg}
		for k, v := range extra {
			payload[k] = v
		}
		data, _ := json.MarshalIndent(payload, "", "  ")
		return string(data)
	}
	if h == nil || h.app == nil {
		return `{"ok":false,"error":"app not initialized"}`
	}
	if h.app.skillExecutor == nil {
		return `{"ok":false,"error":"skill executor not initialized"}`
	}
	h.app.skillExecutor.suspendStatusOverlayPersistence()
	defer h.app.skillExecutor.resumeStatusOverlayPersistence()
	name := strings.TrimSpace(stringVal(args, "name"))
	if name == "" {
		name = strings.TrimSpace(stringVal(args, "skill"))
	}
	draftName := strings.TrimSpace(stringVal(args, "draft"))
	entry, errMsg := findFileBackedSkillEntry(h.app, name)
	if entry == nil {
		return fail(nil, errMsg)
	}
	if err := ensureSkillEvolutionMutationAdmission(h.app, entry.Name); err != nil {
		return fail(map[string]interface{}{"skill": entry.Name}, err.Error())
	}
	base := map[string]interface{}{"skill": entry.Name, "draft": draftName}
	draftPath, err := resolveRepairDraftPath(entry.SkillDir, draftName)
	if err != nil {
		return fail(map[string]interface{}{"skill": entry.Name}, err.Error())
	}
	draftBytes, draftBytesErr := os.ReadFile(draftPath)
	if draftBytesErr != nil {
		return fail(map[string]interface{}{"skill": entry.Name}, "read draft backup failed: "+draftBytesErr.Error())
	}
	var draft cskill.RepairDraft
	if err := json.Unmarshal(draftBytes, &draft); err != nil {
		return fail(map[string]interface{}{"skill": entry.Name}, fmt.Sprintf("parse %s: %v", filepath.Base(draftPath), err))
	}
	requestID := fmt.Sprintf("evo_reviewed_draft_%d", time.Now().UnixNano())
	auditBase := map[string]string{
		"skill":           entry.Name,
		"draft":           draftName,
		"request_id":      requestID,
		"attempt":         "1",
		"config_revision": skillEvolutionConfigRevision(h.app),
		"schema_version":  "2",
		"evidence_mode":   "real",
	}

	if draft.Disable {
		// "Disable suggestion" draft (LLM judged the skill unfixable): no step
		// validation, no TOCTOU check and no skill.yaml write-back — only the
		// stored status flips to disabled. The shared committer still owns the
		// config/index/final-audit boundary and removes the draft only after the
		// business commit is durable.
		auditBase["via"] = "reviewed_draft_disable"
		auditBase["action"] = "disable"
		auditBase["reason"] = "reviewed_draft"
		if err := cskill.RecordEvolutionEventStrict("skill:repair_draft_apply_started", auditBase, "desktop"); err != nil {
			return fail(base, "audit unavailable: "+err.Error())
		}
		exec := h.app.skillExecutor
		auditData := cloneStringMap(auditBase)
		auditData["decision"] = "applied"
		auditData["explanation"] = draft.Explanation
		candidate := *entry
		candidate.Status = "disabled"
		committer := &cskill.SkillCommitter{
			SkillLoader: func() []corelib.NLSkillEntry { return exec.loadSkills() },
			SkillSaver: func(skills []corelib.NLSkillEntry) error {
				return exec.withSkillListMutate(func() error { return saveRepairDraftSkills(exec, skills) })
			},
			RollbackSkillSaver: func(skills []corelib.NLSkillEntry) error {
				return exec.withSkillListMutate(func() error { return exec.restoreSkillsSnapshot(skills) })
			},
			EntryMerger: func(dst, src *corelib.NLSkillEntry) {
				if dst == nil || src == nil {
					return
				}
				dst.Status = "disabled"
				recordReviewedDraftRepair(dst, draft, "reviewed_draft_disable", true)
			},
			// Disable is a config-overlay mutation. Keep the YAML backup in the
			// compensation record for authoritative rollback, but do not rewrite
			// the definition file as a side effect of changing status.
			DefinitionWriter: func(*corelib.NLSkillEntry) error { return nil },
			IndexRefresher:   func() error { return h.app.refreshSkillIndexesAfterMutationChecked(entry.Name) },
			FinalAuditor: func(event string, data map[string]string) error {
				return cskill.RecordEvolutionEventStrict(event, data, "desktop")
			},
			CompensationMutator: func(record *cskill.EvolutionCompensationRecord) {
				record.SetDraftBackup(draftPath, draftBytes, true)
				record.SetPostCommitCleanupPaths([]string{draftPath})
			},
			PostCommitCleanup: func() error {
				err := removeReviewedRepairDraft(draftPath)
				if err == nil || os.IsNotExist(err) {
					deleteRepairDraftReadCache(draftPath)
					return nil
				}
				return err
			},
			ConfigRevision: auditBase["config_revision"],
		}
		commitCtx := cskill.WithEvolutionRequestMetadata(context.Background(), auditData["request_id"], 1)
		result := func() cskill.EvolutionCommitResult {
			h.app.installMutex.Lock()
			defer h.app.installMutex.Unlock()
			return committer.Commit(commitCtx, entry.Name, &candidate, cskill.EventSkillRepaired, auditData)
		}()
		if result.State != "committed" || result.CleanupStatus != "clear" {
			base["state"] = result.State
			base["cleanup_status"] = result.CleanupStatus
			return fail(base, fmt.Sprintf("reviewed disable not committed: %s (%s)", result.State, result.FailureReason))
		}
		h.app.emitEvent(EventSkillRepaired, auditData)
		data, _ := json.MarshalIndent(map[string]interface{}{
			"ok": true, "skill": entry.Name, "draft": draftName, "applied": true,
			"disabled": true, "explanation": draft.Explanation,
			"message": "skill disabled per reviewed draft (config overlay) and draft removed",
			"state":   result.State, "cleanup_status": result.CleanupStatus,
		}, "", "  ")
		return string(data)
	}

	// Hard gate: file-backed skills persist through skill.yaml only — the
	// config overlay strips steps, so without a yaml file the applied repair
	// would silently vanish on reload. SKILL.md-form skills are not supported.
	yamlPath := skillYAMLPath(entry.SkillDir)
	if yamlPath == "" {
		return fail(base, "skill has no skill.yaml/skill.yml (SKILL.md-form skills do not support automatic draft apply); merge manually or reject the draft")
	}

	// Optimistic concurrency (TOCTOU): the draft's old_steps were captured at
	// generation time; if the user hand-edited the skill since, applying would
	// silently overwrite those edits. The comparison must NOT use entry.Steps:
	// loadSkills serves a two-layer 10-minute cache (skillCache +
	// CachedSkillScanner), so its steps can be stale. Re-parse skill.yaml from
	// disk instead. freshSteps doubles as the pre-apply state used to roll
	// skill.yaml back when the config save below fails. Drafts without
	// old_steps (hand-written) skip the check — there is nothing to compare
	// against. Note a residual micro-window remains between this read and the
	// re-read inside WriteBackOptimizedSteps; it is inherent to lock-free
	// optimistic concurrency and only affects same-moment hand edits.
	freshSteps, freshDescription, err := cskill.LoadSkillMetaFromDir(entry.SkillDir)
	if err != nil {
		return fail(base, "re-read "+filepath.Base(yamlPath)+" for concurrency check failed: "+err.Error())
	}
	if len(draft.OldSteps) > 0 && !sameRepairDraftSteps(freshSteps, draft.OldSteps) {
		return fail(base, "skill was modified after the draft was generated; please regenerate the draft")
	}
	if len(draft.NewSteps) == 0 {
		return fail(base, "draft has no new_steps; reject it instead")
	}
	// Hard gate: reviewed drafts must still satisfy the GUI runner action
	// whitelist — the draft file is on disk and could have been hand-edited.
	if err := cskill.ValidateRepairSteps(draft.NewSteps); err != nil {
		return fail(base, "draft new_steps invalid: "+err.Error())
	}
	// Hard gate: WriteBackOptimizedSteps does not round-trip poll/loop configs.
	// Applying to a skill whose steps carry them (or a hand-edited draft that
	// adds them) would silently strip the configs — refuse and let the user
	// merge manually. The pipeline already skips such skills at generation.
	if cskill.StepsHavePollLoop(freshSteps) || cskill.StepsHavePollLoop(draft.NewSteps) {
		return fail(base, "skill steps carry poll/loop configs which the draft flow cannot round-trip; merge manually or reject the draft")
	}
	auditBase["via"] = "reviewed_draft"
	auditBase["action"] = "repair"
	auditBase["reason"] = "reviewed_draft"
	if err := cskill.RecordEvolutionEventStrict("skill:repair_draft_apply_started", auditBase, "desktop"); err != nil {
		return fail(base, "audit unavailable: "+err.Error())
	}

	// The shared committer owns config/YAML/index/final-audit ordering and the
	// durable rollback snapshot. Draft removal is explicitly post-commit cleanup:
	// a cleanup failure keeps the committed version blocked instead of being
	// reported as a successful apply.
	entry.Steps = draft.NewSteps
	entry.Description = freshDescription
	exec := h.app.skillExecutor
	auditData := cloneStringMap(auditBase)
	auditData["decision"] = "applied"
	auditData["explanation"] = draft.Explanation
	committer := &cskill.SkillCommitter{
		SkillLoader: func() []corelib.NLSkillEntry { return exec.loadSkills() },
		SkillSaver: func(skills []corelib.NLSkillEntry) error {
			return exec.withSkillListMutate(func() error { return saveRepairDraftSkills(exec, skills) })
		},
		RollbackSkillSaver: func(skills []corelib.NLSkillEntry) error {
			return exec.withSkillListMutate(func() error { return exec.restoreSkillsSnapshot(skills) })
		},
		EntryMerger: func(dst, src *corelib.NLSkillEntry) {
			if dst == nil || src == nil {
				return
			}
			dst.Steps = src.Steps
			dst.Description = src.Description
			recordReviewedDraftRepair(dst, draft, "reviewed_draft", true)
		},
		DefinitionWriter: func(e *corelib.NLSkillEntry) error {
			if e != nil && strings.TrimSpace(e.SkillDir) != "" {
				versioner := &cskill.Versioner{}
				if ver, berr := versioner.BackupCurrent(e.SkillDir); berr == nil {
					log.Printf("[skill-repair-draft] backed up skill=%s to v%d before draft apply", e.Name, ver)
					_ = versioner.CleanOldVersions(e.SkillDir, 10)
				}
			}
			return cskill.WriteBackOptimizedSteps(e)
		},
		IndexRefresher: func() error { return h.app.refreshSkillIndexesAfterMutationChecked(entry.Name) },
		FinalAuditor: func(event string, data map[string]string) error {
			return cskill.RecordEvolutionEventStrict(event, data, "desktop")
		},
		CompensationMutator: func(record *cskill.EvolutionCompensationRecord) {
			record.SetDraftBackup(draftPath, draftBytes, true)
			record.SetPostCommitCleanupPaths([]string{draftPath})
		},
		PostCommitCleanup: func() error {
			err := removeReviewedRepairDraft(draftPath)
			if err == nil || os.IsNotExist(err) {
				deleteRepairDraftReadCache(draftPath)
				return nil
			}
			return err
		},
		ConfigRevision: auditBase["config_revision"],
	}
	commitCtx := cskill.WithEvolutionRequestMetadata(context.Background(), auditData["request_id"], 1)
	result := func() cskill.EvolutionCommitResult {
		h.app.installMutex.Lock()
		defer h.app.installMutex.Unlock()
		return committer.Commit(commitCtx, entry.Name, entry, cskill.EventSkillRepaired, auditData)
	}()
	if result.State != "committed" || result.CleanupStatus != "clear" {
		base["state"] = result.State
		base["cleanup_status"] = result.CleanupStatus
		message := fmt.Sprintf("reviewed draft not committed: %s (%s)", result.State, result.FailureReason)
		if strings.Contains(result.FailureReason, "persistence_failed") ||
			strings.Contains(result.FailureReason, "config_write_failed") {
			message = "save config failed; reviewed draft rolled back: " + result.FailureReason
		}
		return fail(base, message)
	}
	h.app.emitEvent(EventSkillRepaired, auditData)
	payload := map[string]interface{}{
		"ok": true, "skill": entry.Name, "draft": draftName, "applied": true,
		"explanation":       draft.Explanation,
		"new_steps_summary": summarizeRepairDraftSteps(draft.NewSteps),
		"message":           "repair draft applied (skill.yaml + config overlay) and removed",
		"state":             result.State, "cleanup_status": result.CleanupStatus,
	}
	data, _ := json.MarshalIndent(payload, "", "  ")
	return string(data)
}

// toolGetSkillRepairDraft returns one expanded repair draft so the review
// panel can show its full step diff. Args: name (required), draft (required
// file name). The response wraps the draft so the frontend can validate it.
func (h *IMMessageHandler) toolGetSkillRepairDraft(args map[string]interface{}) string {
	fail := func(msg string) string {
		data, _ := json.MarshalIndent(map[string]interface{}{"ok": false, "error": msg}, "", "  ")
		return string(data)
	}
	if h == nil || h.app == nil {
		return fail("app not initialized")
	}
	if h.app.skillExecutor == nil {
		return fail("skill executor not initialized")
	}
	skillName := strings.TrimSpace(stringVal(args, "name"))
	if skillName == "" {
		skillName = strings.TrimSpace(stringVal(args, "skill"))
	}
	if skillName == "" {
		return fail("skill name is required")
	}
	draftName := strings.TrimSpace(stringVal(args, "draft"))
	if draftName == "" {
		return fail("draft file name is required")
	}

	h.app.skillExecutor.suspendStatusOverlayPersistence()
	defer h.app.skillExecutor.resumeStatusOverlayPersistence()
	h.app.ensureInteractionInfra()
	if h.app.skillExecutor == nil {
		return fail("skill executor not initialized")
	}

	var skillDir string
	for _, entry := range h.app.skillExecutor.loadSkills() {
		if cskill.IsFileBackedSkill(entry) && entry.MatchesName(skillName) {
			skillDir = entry.SkillDir
			break
		}
	}
	if skillDir == "" {
		return fail("skill not found: " + skillName)
	}
	path, err := resolveRepairDraftPath(skillDir, draftName)
	if err != nil {
		return fail(err.Error())
	}
	draft, err := readRepairDraftFile(path)
	if err != nil {
		return fail(err.Error())
	}
	payload := map[string]interface{}{
		"ok": true,
		"draft": map[string]interface{}{
			"skill":       skillName,
			"draft":       draftName,
			"explanation": draft.Explanation,
			"last_error":  draft.LastError,
			"created_at":  draft.CreatedAt,
			"disable":     draft.Disable,
			"old_steps":   repairDraftStepViews(draft.OldSteps),
			"new_steps":   repairDraftStepViews(draft.NewSteps),
		},
	}
	data, _ := json.MarshalIndent(payload, "", "  ")
	return string(data)
}

// toolRejectSkillRepairDraft deletes a pending repair draft without applying
// it. The rejection still bumps the repair attempt counter (plus a
// via="reviewed_draft_rejected" history row when the draft is parseable) so
// max_attempts eventually gates the regenerate → reject LLM cost loop, and it
// records an audit row. Unreadable drafts skip the history row but still
// count, so they can always be cleaned up.
// Args: name (required), draft (required file name).
func (h *IMMessageHandler) toolRejectSkillRepairDraft(args map[string]interface{}) string {
	fail := func(extra map[string]interface{}, msg string) string {
		payload := map[string]interface{}{"ok": false, "error": msg}
		for k, v := range extra {
			payload[k] = v
		}
		data, _ := json.MarshalIndent(payload, "", "  ")
		return string(data)
	}
	if h == nil || h.app == nil {
		return `{"ok":false,"error":"app not initialized"}`
	}
	if h.app.skillExecutor == nil {
		return `{"ok":false,"error":"skill executor not initialized"}`
	}
	h.app.skillExecutor.suspendStatusOverlayPersistence()
	defer h.app.skillExecutor.resumeStatusOverlayPersistence()
	name := strings.TrimSpace(stringVal(args, "name"))
	if name == "" {
		name = strings.TrimSpace(stringVal(args, "skill"))
	}
	draftName := strings.TrimSpace(stringVal(args, "draft"))
	entry, errMsg := findFileBackedSkillEntry(h.app, name)
	if entry == nil {
		return fail(nil, errMsg)
	}
	if err := ensureSkillEvolutionMutationAdmission(h.app, entry.Name); err != nil {
		return fail(map[string]interface{}{"skill": entry.Name}, err.Error())
	}
	draftPath, err := resolveRepairDraftPath(entry.SkillDir, draftName)
	if err != nil {
		return fail(map[string]interface{}{"skill": entry.Name}, err.Error())
	}

	// Best-effort parse from a single read: an unreadable draft is still
	// rejected (counted + deleted + audited), only the history row is skipped.
	draftBytes, readBytesErr := os.ReadFile(draftPath)
	if readBytesErr != nil {
		return fail(map[string]interface{}{"skill": entry.Name, "draft": draftName}, "read draft for rollback failed: "+readBytesErr.Error())
	}
	var draft cskill.RepairDraft
	draftErr := json.Unmarshal(draftBytes, &draft)
	requestID := fmt.Sprintf("evo_reviewed_draft_reject_%d", time.Now().UnixNano())
	auditData := map[string]string{"skill": entry.Name, "draft": draftName, "status": "rejected", "request_id": requestID, "attempt": "1", "config_revision": skillEvolutionConfigRevision(h.app), "schema_version": "2", "evidence_mode": "none", "via": "reviewed_draft_rejected", "action": "reject", "decision": "rejected"}
	if draftErr == nil {
		auditData["explanation"] = draft.Explanation
	}
	if err := cskill.RecordEvolutionEventStrict("skill:repair_draft_reject_started", auditData, "desktop"); err != nil {
		return fail(map[string]interface{}{"skill": entry.Name, "draft": draftName}, "audit unavailable: "+err.Error())
	}
	// Rejection mutates the config overlay (attempt/history), so use the same
	// durable commit boundary as apply/disable. The historical implementation
	// has been removed so this entry cannot accidentally bypass the shared
	// transaction protocol.
	return h.commitReviewedDraftRejection(entry, draft, draftErr, draftPath, draftBytes, auditData)
}

// ListSkillRepairDrafts is a Wails binding for the Skills panel "pending
// review" list. Returns the same JSON payload as the manage_skill action.
func (a *App) ListSkillRepairDrafts() string {
	h := &IMMessageHandler{app: a}
	return h.toolListSkillRepairDrafts(map[string]interface{}{})
}

// GetSkillRepairDraft is a Wails binding for one expanded repair draft.
func (a *App) GetSkillRepairDraft(skill, draft string) string {
	h := &IMMessageHandler{app: a}
	return h.toolGetSkillRepairDraft(map[string]interface{}{
		"name":  skill,
		"draft": draft,
	})
}

// ApplySkillRepairDraft is a Wails binding for the "apply" button on a pending
// repair draft.
func (a *App) ApplySkillRepairDraft(skill, draft string) string {
	h := &IMMessageHandler{app: a}
	return h.toolApplySkillRepairDraft(map[string]interface{}{
		"name":  skill,
		"draft": draft,
	})
}

// RejectSkillRepairDraft is a Wails binding for the "reject" button on a
// pending repair draft.
func (a *App) RejectSkillRepairDraft(skill, draft string) string {
	h := &IMMessageHandler{app: a}
	return h.toolRejectSkillRepairDraft(map[string]interface{}{
		"name":  skill,
		"draft": draft,
	})
}
