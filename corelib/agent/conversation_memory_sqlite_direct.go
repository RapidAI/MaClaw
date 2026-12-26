package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// directSQLiteEntryPlan diffs the resolved entries against the already
// persisted active-branch baseline. Rows loaded from SQLite are already
// sanitized, so an unchanged entry is skipped before the sanitize pass; only
// new or rewritten entries pay for it. Deletes are intentionally dropped:
// Save/UpdateEntries never remove inactive branches, and the session's stored
// rows that were not on the active path stay untouched.
func directSQLiteEntryPlan(allEntries, baseline []ConversationEntry) (sqliteEntryPlan, error) {
	baselineIndex := make(map[string]int, len(baseline))
	for i := range baseline {
		if baseline[i].ID == "" {
			continue
		}
		if _, exists := baselineIndex[baseline[i].ID]; !exists {
			baselineIndex[baseline[i].ID] = i
		}
	}
	var plan sqliteEntryPlan
	for i := range allEntries {
		entry := allEntries[i]
		if entry.ID == "" {
			return sqliteEntryPlan{}, fmt.Errorf("conversation entry is missing a node ID")
		}
		if index, ok := baselineIndex[entry.ID]; ok && conversationEntriesEqual(baseline[index], entry) {
			continue
		}
		next, _ := sanitizeConversationEntryForPersistence(entry)
		if index, ok := baselineIndex[next.ID]; ok && conversationEntriesEqual(baseline[index], next) {
			continue
		}
		payload, err := json.Marshal(next)
		if err != nil {
			return sqliteEntryPlan{}, err
		}
		plan.upserts = append(plan.upserts, sqlitePlannedEntry{
			id:          next.ID,
			parentID:    next.ParentID,
			payload:     string(payload),
			created:     next.Timestamp * int64(time.Millisecond),
			role:        next.Role,
			toolName:    next.ToolName,
			toolCallID:  next.ToolCallID,
			contentText:  conversationEntrySearchText(next),
			tsNS:         next.Timestamp * int64(time.Millisecond),
			compactionID: next.CompactionID,
		})
	}
	return plan, nil
}

// persistedSessionMetadata returns only the session metadata that lives in the
// sessions row. Transcript slices stay out of the JSON document.
func persistedSessionMetadata(s *conversationSession) persistedSession {
	if s == nil {
		return persistedSession{}
	}
	meta := *s
	meta.entries = nil
	meta.persistedEntries = nil
	meta.persistedRawEntries = nil
	meta.entryOrder = nil
	return persistedFromSession(&meta)
}

// copyConversationSessionMetadata copies every metadata field from src onto
// dst while leaving dst's transcript cache fields untouched.
func copyConversationSessionMetadata(dst, src *conversationSession) {
	if dst == nil || src == nil {
		return
	}
	dst.activeBranchTipID = src.activeBranchTipID
	dst.lastAccess = src.lastAccess
	dst.entryCacheAt = src.entryCacheAt
	dst.unfinishedSlot = CloneUnfinishedTaskSlot(src.unfinishedSlot)
	dst.recoverySlots = cloneRecoverySlots(src.recoverySlots)
	dst.activeSlotID = src.activeSlotID
	dst.inFlightTask = src.inFlightTask
	dst.inFlightProjectPath = src.inFlightProjectPath
	dst.inFlightSetAt = src.inFlightSetAt
	dst.inFlightRunID = src.inFlightRunID
	dst.inFlightSequence = src.inFlightSequence
	dst.inFlightLastTool = src.inFlightLastTool
	dst.inFlightSideEffect = src.inFlightSideEffect
	dst.inFlightMailboxResultBaseline = src.inFlightMailboxResultBaseline
	dst.inFlightMailboxBaselineSet = src.inFlightMailboxBaselineSet
	dst.inFlightMailboxUncertainDropped = src.inFlightMailboxUncertainDropped
	dst.semanticResidue = clonePersistedSemanticResidue(src.semanticResidue)
	dst.producedDocument = clonePersistedProducedDocument(src.producedDocument)
	dst.parentExecutionTools = cloneParentExecutionTools(src.parentExecutionTools)
	dst.parentExecutionKnown = src.parentExecutionKnown
}

func hasBranchMetadataEntries(entries []ConversationEntry) bool {
	for _, entry := range entries {
		if entry.ID != "" {
			return true
		}
	}
	return false
}

// resolveDirectSQLiteSave resolves incoming entries against the current
// active branch without loading inactive branches. The returned allEntries
// covers the previous active branch plus any new or rewritten nodes, which is
// what the persistence diff needs; inactive branches stay in SQLite untouched.
// ok is false when the legacy linear replacement case needs the full loaded
// path to delete the old transcript.
//
// The active-branch slice is intentionally not built here: only the mailbox
// latch checks look at it, so callers materialize it with
// activeBranchFromEntries when those checks can actually fire. Building it on
// every tool-batch checkpoint cost a second full-transcript slice plus
// ConversationEntryWithBranchMetadata work for ordinary tools.
func resolveDirectSQLiteSave(previousActive []ConversationEntry, previousTip string, entries []ConversationEntry, now time.Time) (allEntries []ConversationEntry, tipID string, ok bool) {
	if hasBranchMetadataEntries(entries) {
		tree := NewConversationTreeWithTip(previousActive, previousTip)
		// Children already persisted on the previous active branch. The
		// checkpoint history carries the persisted prefix with node IDs but
		// leaves the current turn's entries without IDs; matching those
		// against the existing children keeps every tool-batch checkpoint on
		// the same chain instead of branching another duplicate copy per save.
		children := make(map[string][]string, len(previousActive))
		for i := range previousActive {
			parent := previousActive[i].ParentID
			id := previousActive[i].ID
			if parent != "" && id != "" {
				children[parent] = append(children[parent], id)
			}
		}
		reused := make(map[string]bool, len(previousActive))
		for _, entry := range entries {
			if entry.ID == "" {
				if id := matchPersistedActiveChild(tree, children, reused, entry); id != "" {
					reused[id] = true
					tree.tipID = id
					if node := tree.entries[id]; node != nil {
						// match mergeLinearEntriesIntoExistingTree: a reused
						// node keeps the terminal outcome this save carries.
						if class := strings.TrimSpace(entry.TerminalClass); class != "" && node.TerminalClass != class {
							node.TerminalClass = class
						}
						if source := strings.TrimSpace(entry.CancelSource); source != "" && node.CancelSource != source {
							node.CancelSource = source
						}
					}
					continue
				}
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
		return tree.AllConversationEntries(), tree.TipID(), true
	}
	if len(entries) == 0 {
		if len(previousActive) == 0 {
			return nil, "", true
		}
		// Clearing an existing transcript must delete rows; use the full path.
		return nil, "", false
	}
	if len(previousActive) == 0 {
		tree := NewConversationTree(entries)
		return tree.AllConversationEntries(), tree.TipID(), true
	}
	all, tip, merged := mergeLinearEntriesIntoExistingTree(previousActive, previousTip, entries)
	if !merged {
		return nil, "", false
	}
	return all, tip, true
}

// matchPersistedActiveChild returns the persisted child of the tree's current
// tip whose model payload matches entry. The incoming entry may still hold
// in-process typed tool calls or unsanitized content, so a raw compare that
// fails falls back to the persisted (sanitized, JSON-normalized) form.
func matchPersistedActiveChild(tree *ConversationTree, children map[string][]string, reused map[string]bool, entry ConversationEntry) string {
	if tree == nil || tree.tipID == "" {
		return ""
	}
	candidates := children[tree.tipID]
	if len(candidates) == 0 {
		return ""
	}
	var sanitized *ConversationEntry
	for _, id := range candidates {
		if reused[id] {
			continue
		}
		node := tree.entries[id]
		if node == nil {
			continue
		}
		if sameConversationEntryPayload(node.ConversationEntry, entry) {
			return id
		}
		if sanitized == nil {
			next, _ := sanitizeConversationEntryForPersistence(entry)
			sanitized = &next
		}
		if sameConversationEntryPayload(node.ConversationEntry, *sanitized) {
			return id
		}
	}
	return ""
}

// activeBranchFromEntries builds the active branch slice on demand for the
// few direct-SQLite save paths whose mailbox latch checks need it.
func activeBranchFromEntries(entries []ConversationEntry, tipID string) []ConversationEntry {
	if len(entries) == 0 || strings.TrimSpace(tipID) == "" {
		return nil
	}
	return NewConversationTreeWithTip(entries, tipID).ActiveBranch()
}

// adoptCompactionSummariesSQLite mirrors adoptCompletedCompactionSummaries
// for an unloaded SQLite session. It only reads rows when the incoming
// transcript still carries pending compaction placeholders.
func (cm *ConversationMemory) adoptCompactionSummariesSQLite(userID string, incoming []ConversationEntry) []ConversationEntry {
	if cm == nil || cm.sqlite == nil || len(incoming) == 0 {
		return incoming
	}
	candidates := map[string]struct{}{}
	for _, entry := range incoming {
		if entry.CompactionID != "" && strings.TrimSpace(entry.CompactionSource) != "" {
			candidates[entry.CompactionID] = struct{}{}
		}
	}
	if len(candidates) == 0 {
		return incoming
	}
	var completed []ConversationEntry
	for compactionID := range candidates {
		rows, err := cm.sqlite.db.Query(`SELECT node_id, entry_json FROM conversation_entries
			WHERE session_id=? AND compaction_id=?`, userID, compactionID)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite compaction lookup failed user=%q id=%q err=%v", userID, compactionID, err)
			continue
		}
		for rows.Next() {
			var nodeID, payload string
			if err := rows.Scan(&nodeID, &payload); err != nil {
				continue
			}
			var entry ConversationEntry
			if err := json.Unmarshal([]byte(payload), &entry); err != nil {
				continue
			}
			if entry.CompactionID != compactionID || strings.TrimSpace(entry.CompactionSource) != "" {
				continue
			}
			completed = append(completed, entry)
		}
		_ = rows.Close()
	}
	if len(completed) == 0 {
		return incoming
	}
	return adoptCompletedCompactionSummaries(completed, incoming)
}

// applyHistorySaveMailboxBaseline mirrors noteMailboxLatchBaselineAfterHistorySave
// for an unloaded session, counting on the freshly saved active branch.
func applyHistorySaveMailboxBaseline(s *conversationSession, activeBranch []ConversationEntry) {
	if s == nil || strings.TrimSpace(s.inFlightTask) == "" || s.inFlightMailboxUncertainDropped {
		return
	}
	tool := s.inFlightLastTool
	effect := s.inFlightSideEffect
	if mailboxMutationTool(tool) && ExternalSendCheckpointEvidence(tool, effect) {
		s.inFlightMailboxResultBaseline = mailboxToolResultCount(tool, activeBranch)
		s.inFlightMailboxBaselineSet = true
		return
	}
	s.inFlightMailboxResultBaseline = 0
	s.inFlightMailboxBaselineSet = false
}

// writeDirectSQLiteSessionTx writes session metadata plus only the changed
// rows. Existing rows keep their original entry_order; new rows append after
// the session's current highest order.
func writeDirectSQLiteSessionTx(tx *sql.Tx, userID string, session persistedSession, detachedPath string, plan sqliteEntryPlan) error {
	if len(plan.upserts) == 0 {
		_, err := writePlannedSQLiteSession(tx, userID, session, detachedPath, plan, nil, false, true)
		return err
	}
	orders := make(map[string]int, len(plan.upserts))
	var maxOrder int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(entry_order), 0) FROM conversation_entries WHERE session_id=?`, userID).Scan(&maxOrder); err != nil {
		return err
	}
	lookup, err := tx.Prepare(`SELECT entry_order FROM conversation_entries WHERE session_id=? AND node_id=?`)
	if err != nil {
		return err
	}
	defer lookup.Close()
	for _, entry := range plan.upserts {
		var order int
		err := lookup.QueryRow(userID, entry.id).Scan(&order)
		if err == nil {
			orders[entry.id] = order
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		maxOrder++
		orders[entry.id] = maxOrder
	}
	_, err = writePlannedSQLiteSession(tx, userID, session, detachedPath, plan, orders, true, true)
	return err
}

// installDirectSQLiteSession publishes the metadata written by a direct
// transaction. The transcript stays unloaded; a cache a concurrent reader
// hydrated from the pre-write rows is dropped so the next read reloads it.
func (cm *ConversationMemory) installDirectSQLiteSession(userID string, work *conversationSession) {
	sh := cm.shardNoWait(userID)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	cur := sh.sessions[userID]
	if cur == nil {
		work.entries = nil
		work.persistedEntries = nil
		work.persistedRawEntries = nil
		work.entryOrder = nil
		work.entriesLoaded = false
		work.clearEntries = false
		sh.sessions[userID] = work
		return
	}
	cur.entriesEpoch++
	if cur.entriesLoaded {
		cur.entries = nil
		cur.persistedEntries = nil
		cur.persistedRawEntries = nil
		cur.entryOrder = nil
		cur.entriesLoaded = false
	}
	copyConversationSessionMetadata(cur, work)
}

// unloadedSQLiteSnapshot returns a private copy of an existing SQLite-backed
// session whose transcript is not loaded in memory. False means the caller
// must use the existing full-load path.
func (cm *ConversationMemory) unloadedSQLiteSnapshot(userID string) (*conversationSession, bool) {
	if cm == nil || !cm.sqliteActive() {
		return nil, false
	}
	if blockSessionEntriesLoad != nil && blockSessionEntriesLoad(userID) {
		return nil, false
	}
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	current := sh.sessions[userID]
	if current == nil || current.entriesLoaded {
		sh.mu.RUnlock()
		return nil, false
	}
	snapshot := cloneConversationSession(current)
	sh.mu.RUnlock()
	return snapshot, true
}

// commitDirectSQLiteSession diffs work.entries against baseline, writes the
// metadata and changed rows in one transaction, and publishes the metadata to
// the shard. The caller holds checkpointMu and flushMu.
func (cm *ConversationMemory) commitDirectSQLiteSession(userID string, work *conversationSession, baseline []ConversationEntry, now time.Time) error {
	plan, err := directSQLiteEntryPlan(work.entries, baseline)
	if err != nil {
		return err
	}
	persisted := persistedSessionMetadata(work)
	detachedPath := ""
	if path, ok := cm.detachedPath(userID); ok {
		detachedPath = path
	}
	tx, err := cm.sqlite.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := writeDirectSQLiteSessionTx(tx, userID, persisted, detachedPath, plan); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	cm.installDirectSQLiteSession(userID, work)
	return nil
}

// saveEntriesSQLiteUnloaded is the direct SQLite Save/UpdateEntries path for
// a session whose transcript is not loaded in memory. It resolves against the
// active branch only, diffs with the persisted active rows, and commits the
// changed rows plus session metadata in one transaction. handled=false falls
// back to the existing full-load path.
//
// The caller holds checkpointMu. baseline may be supplied by UpdateEntries
// (which already loaded the active branch for its callback); nil lets this
// method load it from SQLite.
func (cm *ConversationMemory) saveEntriesSQLiteUnloaded(userID string, entries, baseline []ConversationEntry, now time.Time) (bool, error) {
	if cm == nil || !cm.sqliteActive() {
		return false, nil
	}
	if blockSessionEntriesLoad != nil && blockSessionEntriesLoad(userID) {
		return false, nil
	}
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	current := sh.sessions[userID]
	if current != nil && current.entriesLoaded {
		sh.mu.RUnlock()
		return false, nil
	}
	snapshot := cloneConversationSession(current)
	sh.mu.RUnlock()

	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()

	previousActive := baseline
	tipID := ""
	if snapshot != nil {
		tipID = snapshot.activeBranchTipID
	}
	if previousActive == nil && snapshot != nil {
		loaded, err := cm.sqlite.loadActiveBranch(userID, tipID)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite active-branch read failed user=%q err=%v; falling back to full load", userID, err)
			return false, nil
		}
		previousActive = loaded
	}

	entries = cm.adoptCompactionSummariesSQLite(userID, entries)
	allEntries, newTip, ok := resolveDirectSQLiteSave(previousActive, tipID, entries, now)
	if !ok {
		return false, nil
	}

	work := cloneConversationSession(snapshot)
	if work == nil {
		work = &conversationSession{}
	}
	work.entries = allEntries
	work.activeBranchTipID = newTip
	work.entriesLoaded = true
	work.lastAccess = now
	work.entryCacheAt = now
	// Only a latched mailbox send counts results on the active branch; every
	// other save skips the branch slice copy and just clears the baseline.
	var activeBranch []ConversationEntry
	if strings.TrimSpace(work.inFlightTask) != "" && !work.inFlightMailboxUncertainDropped &&
		mailboxMutationTool(work.inFlightLastTool) && ExternalSendCheckpointEvidence(work.inFlightLastTool, work.inFlightSideEffect) {
		activeBranch = activeBranchFromEntries(allEntries, newTip)
	}
	applyHistorySaveMailboxBaseline(work, activeBranch)

	if err := cm.commitDirectSQLiteSession(userID, work, previousActive, now); err != nil {
		return true, err
	}
	return true, nil
}

// appendSQLiteUnloaded appends new entries to an unloaded SQLite session
// without hydrating the existing transcript. The loaded path assigns new IDs
// and parents through ConversationTree.Append; this mirrors that chain and
// inserts only the new rows.
func (cm *ConversationMemory) appendSQLiteUnloaded(userID string, entries []ConversationEntry, now time.Time) (bool, error) {
	if cm == nil || !cm.sqliteActive() || len(entries) == 0 {
		return false, nil
	}
	if blockSessionEntriesLoad != nil && blockSessionEntriesLoad(userID) {
		return false, nil
	}
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	current := sh.sessions[userID]
	if current != nil && current.entriesLoaded {
		sh.mu.RUnlock()
		return false, nil
	}
	snapshot := cloneConversationSession(current)
	sh.mu.RUnlock()

	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()

	work := cloneConversationSession(snapshot)
	if work == nil {
		work = &conversationSession{}
	}
	parentID := work.activeBranchTipID
	if strings.TrimSpace(parentID) != "" {
		var exists int
		err := cm.sqlite.db.QueryRow(`SELECT 1 FROM conversation_entries WHERE session_id=? AND node_id=?`, userID, parentID).Scan(&exists)
		if err != nil {
			parentID = ""
		}
	}
	if strings.TrimSpace(parentID) == "" {
		if latest, err := cm.sqlite.latestEntryID(userID); err == nil {
			parentID = latest
		}
	}
	ts := now.UnixMilli()
	appended := make([]ConversationEntry, 0, len(entries))
	for _, entry := range entries {
		be := entryToBranchable(entry)
		be.ID = generateEntryID()
		be.ParentID = parentID
		be.Timestamp = ts
		parentID = be.ID
		appended = append(appended, be.ConversationEntryWithBranchMetadata())
	}
	work.entries = appended
	work.activeBranchTipID = parentID
	work.entriesLoaded = true
	work.lastAccess = now
	work.entryCacheAt = now

	if err := cm.commitDirectSQLiteSession(userID, work, nil, now); err != nil {
		return true, err
	}
	return true, nil
}

// persistInFlightCheckpointSQLiteUnloaded mirrors persistInFlightCheckpointLocked
// for a session whose transcript is not loaded. It reads only the active
// branch, applies the same marker and mailbox-latch transition on a private
// copy, and commits metadata plus changed rows in one transaction.
func (cm *ConversationMemory) persistInFlightCheckpointSQLiteUnloaded(userID string, entries []ConversationEntry, task, projectPath, runID string, checkpoint InFlightCheckpoint) (bool, error) {
	snapshot, ok := cm.unloadedSQLiteSnapshot(userID)
	if !ok {
		return false, nil
	}
	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()

	tipID := snapshot.activeBranchTipID
	previousActive, err := cm.sqlite.loadActiveBranch(userID, tipID)
	if err != nil {
		log.Printf("[ConversationMemory] SQLite checkpoint active-branch read failed user=%q err=%v; falling back to full load", userID, err)
		return false, nil
	}
	scope := inFlightRunScopeKey(runID)
	sameRunSlot := pendingSameRunRecoverySlot(snapshot.unfinishedSlot, scope)
	if unfinishedSlotIsPendingDecision(snapshot.unfinishedSlot) && !sameRunSlot {
		return true, fmt.Errorf("%w: user=%q pending_slot=%q", ErrInFlightCheckpointRunConflict, userID, snapshot.unfinishedSlot.SlotID)
	}
	if existingTask := strings.TrimSpace(snapshot.inFlightTask); existingTask != "" && strings.TrimSpace(snapshot.inFlightRunID) != runID {
		return true, fmt.Errorf("%w: user=%q checkpoint_run=%q owner_run=%q", ErrInFlightCheckpointRunConflict, userID, runID, strings.TrimSpace(snapshot.inFlightRunID))
	}
	now := time.Now()
	allEntries, newTip, resolved := resolveDirectSQLiteSave(previousActive, tipID, entries, now)
	if !resolved {
		return false, nil
	}
	work := cloneConversationSession(snapshot)
	work.entries = allEntries
	work.activeBranchTipID = newTip
	work.entriesLoaded = true
	work.entryCacheAt = now
	work.lastAccess = now

	incomingTool := strings.TrimSpace(checkpoint.LastToolName)
	incomingEffect := strings.TrimSpace(checkpoint.SideEffectState)
	lastTool := incomingTool
	sideEffect := incomingEffect
	if work.inFlightRunID == runID && ExternalSendCheckpointEvidence(work.inFlightLastTool, work.inFlightSideEffect) {
		lastTool = work.inFlightLastTool
		sideEffect = work.inFlightSideEffect
	} else if sameRunSlot && ExternalSendCheckpointEvidence(work.unfinishedSlot.LastToolName, work.unfinishedSlot.SideEffectState) {
		lastTool = work.unfinishedSlot.LastToolName
		sideEffect = work.unfinishedSlot.SideEffectState
	}
	if sameRunSlot && work.unfinishedSlot.MailboxUncertainDropped {
		work.inFlightMailboxUncertainDropped = true
	}
	// The mailbox latch checks below only inspect the active branch for a
	// mailbox send or a send_file attach latch. Ordinary tools skip the
	// full active-branch slice copy for this checkpoint.
	var currentActive []ConversationEntry
	if mailboxMutationTool(lastTool) || ExternalSendCheckpointEvidence(lastTool, sideEffect) {
		currentActive = activeBranchFromEntries(allEntries, newTip)
	}
	if mailboxUncertainLeftActiveBranch(lastTool, previousActive, currentActive) {
		work.inFlightMailboxUncertainDropped = true
	}
	if !work.inFlightMailboxUncertainDropped && retireProvisionalMailboxLatch(lastTool, sideEffect, previousActive, currentActive) {
		lastTool, sideEffect = remainingEffectAfterMailboxLatch(incomingTool, incomingEffect, lastTool, previousActive, currentActive)
	}
	if !work.inFlightMailboxUncertainDropped && retireProvisionalCurrentChannelAttach(lastTool, sideEffect, previousActive, currentActive) {
		lastTool, sideEffect = remainingEffectAfterMailboxLatch(incomingTool, incomingEffect, lastTool, previousActive, currentActive)
	}
	noteMailboxLatchBaseline(work, lastTool, sideEffect)
	if sameRunSlot {
		dropUnfinishedSlotLocked(work)
	}
	work.inFlightTask = task
	work.inFlightProjectPath = projectPath
	work.inFlightSetAt = now
	work.inFlightRunID = runID
	work.inFlightSequence = checkpoint.Sequence
	work.inFlightLastTool = lastTool
	work.inFlightSideEffect = sideEffect

	if err := cm.commitDirectSQLiteSession(userID, work, previousActive, now); err != nil {
		return true, err
	}
	return true, nil
}

// saveAndCompleteInFlightCheckpointSQLiteUnloaded mirrors
// SaveAndCompleteInFlightCheckpointForRun for an unloaded SQLite session.
func (cm *ConversationMemory) saveAndCompleteInFlightCheckpointSQLiteUnloaded(userID, runID string, entries []ConversationEntry) (bool, error) {
	snapshot, ok := cm.unloadedSQLiteSnapshot(userID)
	if !ok {
		return false, nil
	}
	cm.flushMu.Lock()
	defer cm.flushMu.Unlock()

	tipID := snapshot.activeBranchTipID
	previousActive, err := cm.sqlite.loadActiveBranch(userID, tipID)
	if err != nil {
		log.Printf("[ConversationMemory] SQLite completion active-branch read failed user=%q err=%v; falling back to full load", userID, err)
		return false, nil
	}
	scope := inFlightRunScopeKey(runID)
	if unfinishedSlotIsPendingDecision(snapshot.unfinishedSlot) &&
		!pendingSameRunRecoverySlot(snapshot.unfinishedSlot, scope) {
		return true, fmt.Errorf("%w: user=%q pending_slot=%q", ErrInFlightCheckpointRunConflict, userID, snapshot.unfinishedSlot.SlotID)
	}
	if existingTask := strings.TrimSpace(snapshot.inFlightTask); existingTask != "" && strings.TrimSpace(snapshot.inFlightRunID) != runID {
		return true, fmt.Errorf("%w: user=%q completion_run=%q owner_run=%q", ErrInFlightCheckpointRunConflict, userID, runID, strings.TrimSpace(snapshot.inFlightRunID))
	}
	now := time.Now()
	allEntries, newTip, resolved := resolveDirectSQLiteSave(previousActive, tipID, entries, now)
	if !resolved {
		return false, nil
	}
	work := cloneConversationSession(snapshot)
	work.entries = allEntries
	work.activeBranchTipID = newTip
	work.entriesLoaded = true
	work.entryCacheAt = now
	work.lastAccess = now

	queueDroppedMailboxReviewLocked(work, userID, runID, now)
	if work.inFlightRunID == runID {
		work.inFlightTask = ""
		work.inFlightProjectPath = ""
		work.inFlightSetAt = time.Time{}
		work.inFlightRunID = ""
		work.inFlightSequence = 0
		work.inFlightLastTool = ""
		work.inFlightSideEffect = ""
		work.inFlightMailboxResultBaseline = 0
		work.inFlightMailboxBaselineSet = false
		work.inFlightMailboxUncertainDropped = false
	}
	if slot := work.unfinishedSlot; pendingSameRunRecoverySlot(slot, scope) && !slot.MailboxUncertainDropped {
		dropUnfinishedSlotLocked(work)
	}
	work.lastAccess = now

	if err := cm.commitDirectSQLiteSession(userID, work, previousActive, now); err != nil {
		return true, err
	}
	return true, nil
}

// directSQLiteEntryCount returns the number of stored nodes for one session
// without decoding rows.
func (s *conversationSQLiteStore) entryCount(userID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM conversation_entries WHERE session_id=?`, userID).Scan(&n)
	return n, err
}

// branchPoints reads only the branch parents (parents with more than one
// child) and their child entries, so branch metadata never requires decoding
// the inactive branches of a long session.
func (s *conversationSQLiteStore) branchPoints(userID string) ([]BranchInfo, error) {
	rows, err := s.db.Query(`
		SELECT e.parent_id, e.node_id, e.entry_json
		FROM (
			SELECT session_id, parent_id
			FROM conversation_entries
			WHERE session_id=? AND parent_id<>''
			GROUP BY session_id, parent_id
			HAVING COUNT(*) > 1
		) p
		JOIN conversation_entries e
			ON e.session_id = p.session_id AND e.parent_id = p.parent_id
		ORDER BY e.parent_id, e.node_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byParent := map[string]*BranchInfo{}
	var order []string
	for rows.Next() {
		var parentID, nodeID, payload string
		if err := rows.Scan(&parentID, &nodeID, &payload); err != nil {
			return nil, err
		}
		var entry ConversationEntry
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			continue
		}
		info := byParent[parentID]
		if info == nil {
			info = &BranchInfo{EntryID: parentID}
			byParent[parentID] = info
			order = append(order, parentID)
		}
		childID := entry.ID
		if childID == "" {
			childID = nodeID
		}
		info.BranchIDs = append(info.BranchIDs, childID)
		info.Labels = append(info.Labels, entryPreviewLabel(&BranchableEntry{ConversationEntry: entry}))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]BranchInfo, 0, len(order))
	for _, parentID := range order {
		out = append(out, *byParent[parentID])
	}
	return out, nil
}

// BranchPointsForUser returns branch point metadata keyed by entry ID. For an
// unloaded SQLite session it reads branch structure from SQLite instead of
// hydrating the full transcript; loaded and legacy sessions use the in-memory
// tree with identical semantics.
func (cm *ConversationMemory) BranchPointsForUser(userID string) map[string]BranchInfo {
	out := map[string]BranchInfo{}
	if cm == nil {
		return out
	}
	cm.ensureLoaded()
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.RUnlock()
		return out
	}
	unloadedSQLite := cm.sqliteReadable() && !s.entriesLoaded
	tipID := s.activeBranchTipID
	var entries []ConversationEntry
	if !unloadedSQLite {
		entries = append([]ConversationEntry(nil), s.entries...)
	}
	sh.mu.RUnlock()
	if unloadedSQLite {
		infos, err := cm.sqlite.branchPoints(userID)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite branch points read failed user=%q err=%v", userID, err)
			return out
		}
		for _, info := range infos {
			out[info.EntryID] = info
		}
		return out
	}
	tree := NewConversationTreeWithTip(entries, tipID)
	for _, info := range tree.BranchPoints() {
		out[info.EntryID] = info
	}
	return out
}

// branchCountsForEntries counts, per requested branch parent, how many
// children it has, keeping only parents with more than one child. Each chunk
// looks parents up through the (session_id, parent_id) covering index and
// never reads entry_json, so counting the branch points on one active branch
// avoids scanning the session's other history rows.
func (s *conversationSQLiteStore) branchCountsForEntries(userID string, entryIDs []string) (map[string]int, error) {
	out := map[string]int{}
	const batchSize = 400
	for start := 0; start < len(entryIDs); start += batchSize {
		end := start + batchSize
		if end > len(entryIDs) {
			end = len(entryIDs)
		}
		chunk := entryIDs[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.db.Query(`
			SELECT parent_id, COUNT(*)
			FROM conversation_entries
			WHERE session_id=? AND parent_id<>'' AND parent_id IN (`+placeholders+`)
			GROUP BY parent_id
			HAVING COUNT(*) > 1`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var parentID string
			var count int
			if err := rows.Scan(&parentID, &count); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[parentID] = count
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// BranchCountsForEntries returns, for the given entry IDs, how many children
// each entry has when it has more than one child. It matches
// len(BranchPointsForUser(userID)[entryID].BranchIDs) without decoding branch
// child payloads or building labels: an unloaded SQLite session counts rows
// through the parent index, and a loaded session counts the in-memory
// transcript's children. Pass the entries of the active branch to avoid
// counting branch points the caller will never look up.
func (cm *ConversationMemory) BranchCountsForEntries(userID string, entryIDs []string) map[string]int {
	out := map[string]int{}
	if cm == nil || len(entryIDs) == 0 {
		return out
	}
	wanted := make(map[string]struct{}, len(entryIDs))
	ids := make([]string, 0, len(entryIDs))
	for _, id := range entryIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if _, dup := wanted[id]; dup {
			continue
		}
		wanted[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out
	}
	cm.ensureLoaded()
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.RUnlock()
		return out
	}
	if cm.sqliteReadable() && !s.entriesLoaded {
		sh.mu.RUnlock()
		counts, err := cm.sqlite.branchCountsForEntries(userID, ids)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite branch counts read failed user=%q err=%v", userID, err)
			return out
		}
		return counts
	}
	// Mirror the tree map: duplicate IDs collapse to one node.
	seen := make(map[string]struct{}, len(s.entries))
	children := map[string]int{}
	for i := range s.entries {
		entry := s.entries[i]
		if entry.ID == "" {
			continue
		}
		if _, dup := seen[entry.ID]; dup {
			continue
		}
		seen[entry.ID] = struct{}{}
		if entry.ParentID == "" {
			continue
		}
		if _, ok := wanted[entry.ParentID]; ok {
			children[entry.ParentID]++
		}
	}
	sh.mu.RUnlock()
	for parentID, count := range children {
		if count > 1 {
			out[parentID] = count
		}
	}
	return out
}

// EntryCount returns the total number of stored entries across every branch.
// For an unloaded SQLite session it counts rows directly without decoding the
// transcript.
func (cm *ConversationMemory) EntryCount(userID string) int {
	if cm == nil {
		return 0
	}
	cm.ensureLoaded()
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.RUnlock()
		return 0
	}
	if cm.sqliteReadable() && !s.entriesLoaded {
		sh.mu.RUnlock()
		n, err := cm.sqlite.entryCount(userID)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite entry count failed user=%q err=%v", userID, err)
			return 0
		}
		return n
	}
	n := len(s.entries)
	sh.mu.RUnlock()
	return n
}

// LoadEntriesByRole returns stored entries for one role in chronological
// order. It avoids decoding tool payloads when a caller only inspects user or
// assistant turns.
func (cm *ConversationMemory) LoadEntriesByRole(userID, role string) []ConversationEntry {
	if cm == nil || strings.TrimSpace(role) == "" {
		return nil
	}
	role = strings.ToLower(strings.TrimSpace(role))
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
		rows, err := cm.sqlite.db.Query(`SELECT entry_json FROM conversation_entries
			WHERE session_id=? AND LOWER(role)=?
			ORDER BY ts_ns ASC, entry_order ASC, node_id ASC`, userID, role)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite role-entries read failed user=%q role=%q err=%v", userID, role, err)
			return nil
		}
		defer rows.Close()
		var out []ConversationEntry
		for rows.Next() {
			var payload string
			if err := rows.Scan(&payload); err != nil {
				continue
			}
			var entry ConversationEntry
			if err := json.Unmarshal([]byte(payload), &entry); err != nil {
				continue
			}
			out = append(out, entry)
		}
		return out
	}
	all := append([]ConversationEntry(nil), s.entries...)
	sh.mu.RUnlock()
	var out []ConversationEntry
	for _, entry := range all {
		if strings.EqualFold(strings.TrimSpace(entry.Role), role) {
			out = append(out, entry)
		}
	}
	return out
}

// WalkEntriesByRole visits entries of one role in the same order that
// LoadEntriesByRole returns them without retaining the decoded rows. A caller
// that scans a long history for one matching entry (for example the session's
// first substantive user request) would otherwise materialize a slice of
// every role entry across all branches. Returning true from fn stops the walk.
// fn must not call back into cm: the loaded path holds the shard read lock
// while visiting entries.
func (cm *ConversationMemory) WalkEntriesByRole(userID, role string, fn func(ConversationEntry) bool) {
	if cm == nil || fn == nil || strings.TrimSpace(role) == "" {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	cm.ensureLoaded()
	sh := cm.shardNoWait(userID)
	sh.mu.RLock()
	s := sh.sessions[userID]
	if s == nil {
		sh.mu.RUnlock()
		return
	}
	if cm.sqliteReadable() && !s.entriesLoaded {
		sh.mu.RUnlock()
		rows, err := cm.sqlite.db.Query(`SELECT entry_json FROM conversation_entries
			WHERE session_id=? AND LOWER(role)=?
			ORDER BY ts_ns ASC, entry_order ASC, node_id ASC`, userID, role)
		if err != nil {
			log.Printf("[ConversationMemory] SQLite role-entries walk failed user=%q role=%q err=%v", userID, role, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var payload string
			if err := rows.Scan(&payload); err != nil {
				continue
			}
			var entry ConversationEntry
			if err := json.Unmarshal([]byte(payload), &entry); err != nil {
				continue
			}
			if fn(entry) {
				return
			}
		}
		return
	}
	defer sh.mu.RUnlock()
	for i := range s.entries {
		entry := s.entries[i]
		if !strings.EqualFold(strings.TrimSpace(entry.Role), role) {
			continue
		}
		if fn(entry) {
			return
		}
	}
}
