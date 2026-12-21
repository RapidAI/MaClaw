package guiapp

import (
	"fmt"
	"log"
	"strings"
)

type conversationViewArchiveDocument struct {
	Messages []interface{} `json:"messages"`
	// Count is the number of messages the archive-scope count endpoint
	// reports for this file (local-session rows for the desktop archive,
	// all rows for tab archives). Writers stamp it atomically with the
	// archive; readers fall back to a full count when it is absent, which
	// covers archives written before the field existed.
	Count *int `json:"count,omitempty"`
}

func (a *App) readAIAssistantUIArchiveMapsLocked() []map[string]interface{} {
	if a == nil {
		return []map[string]interface{}{}
	}
	db, err := a.aiAssistantUIStateDBLocked()
	if err != nil {
		return []map[string]interface{}{}
	}
	// Do not retain the decoded archive in memory: the archive can hold
	// hundreds of large messages, and most saves never need their bodies.
	messages, err := loadAIAssistantUIMessageRows(db, aiAssistantUIArchiveLocation)
	if err != nil {
		return []map[string]interface{}{}
	}
	return messages
}

func (a *App) readAIAssistantUIMessagesLocked() []map[string]interface{} {
	if a == nil {
		return nil
	}
	db, err := a.aiAssistantUIStateDBLocked()
	if err != nil {
		return nil
	}
	messages, err := loadAIAssistantUIMessageRows(db, aiAssistantUIHotLocation)
	if err != nil {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(messages))
	for _, message := range messages {
		if message == nil {
			continue
		}
		normalizeAIAssistantUIMessage(message)
		if isPersistableAIAssistantUIMessage(message) {
			out = append(out, message)
		}
	}
	return out
}

func (a *App) writeAIAssistantUIArchiveLocked(messages []interface{}) error {
	db, err := a.aiAssistantUIStateDBLocked()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := writeAIAssistantUIArchiveTx(tx, messages); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Never retain a clone of the full archive as a signature cache; only the
	// small hot tail is worth caching across streaming saves.
	if store := a.aiAssistantUIStateDB; store != nil && store.messageSignatures != nil {
		delete(store.messageSignatures, aiAssistantUIArchiveLocation)
	}
	return nil
}

// readAIAssistantUIArchiveCountLocked reports the archived local-message
// count directly from the indexed archive rows without decoding message bodies.
func (a *App) readAIAssistantUIArchiveCountLocked() int {
	if a == nil {
		return 0
	}
	db, err := a.aiAssistantUIStateDBLocked()
	if err != nil {
		return 0
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ai_assistant_ui_messages WHERE location=? AND is_local=1`, aiAssistantUIArchiveLocation).Scan(&count); err != nil {
		return 0
	}
	return count
}

// windowAIAssistantUIStateLocked keeps the hot tail in the UI state table and
// older turns in the archive table. includeDisk merges the previous hot rows
// so a client that only saved the tail cannot drop the archive.
// The caller holds aiAssistantUIStateMu. Archive rows are written here. Hot
// rows are written here only when includeDisk is false and the loaded
// transcript was longer than the hot tail.
//
// The common path decides the window from a lightweight archive index (ids,
// roles, stay-hot flags) and reads/writes only the archive rows that move or
// change. Full message bodies are decoded only for the hot tail and for rows
// that leave the archive.
func (a *App) windowAIAssistantUIStateLocked(state *AIAssistantUIState, includeDisk bool) error {
	if a == nil || state == nil {
		return nil
	}
	db, err := a.aiAssistantUIStateDBLocked()
	if err != nil {
		return err
	}
	meta, ok, err := loadAIAssistantUIArchiveMeta(db)
	if err != nil {
		return err
	}
	if !ok {
		return a.windowAIAssistantUIStateFullLocked(state, includeDisk)
	}
	storedCount := len(state.Messages)
	newer := append([]map[string]interface{}(nil), state.Messages...)
	if includeDisk {
		merged, fast, err := a.mergeDiskHotMessagesForWindowLocked(db, newer)
		if err != nil {
			return err
		}
		if fast {
			newer = merged
		} else {
			newer = mergeConversationViewMaps(a.readAIAssistantUIMessagesLocked(), newer)
		}
	}
	newerByID := make(map[string]int, len(newer))
	for i, message := range newer {
		id := conversationMessageID(message)
		if id == "" {
			return a.windowAIAssistantUIStateFullLocked(state, includeDisk)
		}
		if _, dup := newerByID[id]; dup {
			return a.windowAIAssistantUIStateFullLocked(state, includeDisk)
		}
		newerByID[id] = i
	}
	overlapPositions := make([]int, 0)
	for _, entry := range meta {
		if _, overridden := newerByID[entry.ID]; overridden {
			overlapPositions = append(overlapPositions, entry.Position)
		}
	}
	// archivedFullByID holds archive copies that still carry the process
	// detail a compacted hot row retired. The compacted copy stays in the hot
	// view; the archive copy stays expandable through LoadAIAssistantUIMessageDetail.
	archivedFullByID := make(map[string]map[string]interface{})
	archivedSignatureByID := make(map[string]string)
	if len(overlapPositions) > 0 {
		payloads, err := loadAIAssistantUIMessageRowsAtPositions(db, aiAssistantUIArchiveLocation, overlapPositions)
		if err != nil {
			return err
		}
		for _, entry := range meta {
			index, overridden := newerByID[entry.ID]
			if !overridden {
				continue
			}
			archived := payloads[entry.Position]
			if archived == nil {
				continue
			}
			if timeline := codingTimelineValue(archived); timeline != nil && codingTimelineValue(newer[index]) == nil {
				if next, ok := messageWithCodingTimeline(newer[index], timeline).(map[string]interface{}); ok {
					newer[index] = next
				}
			}
			// A compacted copy must not overwrite the fuller archived body:
			// the save would replace the transcript with the terminal answer
			// and 查看详情 would have nothing to expand. Reusing the meta
			// signature also keeps this row out of the archive rewrite.
			if conversationViewCompacted(newer[index]) && !conversationViewCompacted(archived) && archivedBodyFuller(archived) {
				archivedFullByID[entry.ID] = archived
				archivedSignatureByID[entry.ID] = entry.Signature
			}
		}
	}
	records := make([]aiUIRecord, 0, len(meta)+len(newer))
	for _, entry := range meta {
		if _, overridden := newerByID[entry.ID]; overridden {
			continue
		}
		records = append(records, aiUIRecord{
			id:              entry.ID,
			role:            strings.ToLower(strings.TrimSpace(entry.Role)),
			stayHot:         entry.StayHot,
			local:           entry.Local,
			fromArchive:     true,
			archivePosition: entry.Position,
			signature:       entry.Signature,
		})
	}
	for _, message := range newer {
		role, _ := message["role"].(string)
		records = append(records, aiUIRecord{
			id:      conversationMessageID(message),
			role:    strings.ToLower(strings.TrimSpace(role)),
			stayHot: conversationViewStayHot(message),
			local:   conversationViewIsLocal(message),
			message: message,
		})
	}
	n := len(records)
	roleAt := func(i int) string {
		if i < 0 || i >= n {
			return ""
		}
		return records[i].role
	}
	stayHotAt := func(i int) bool {
		if i < 0 || i >= n {
			return false
		}
		return records[i].stayHot
	}
	cut := conversationViewCut(n, roleAt, stayHotAt)
	hotRecords := records[cut:]
	earlierRecords := records[:cut]
	if len(earlierRecords) > conversationViewArchiveMax {
		earlierRecords = earlierRecords[len(earlierRecords)-conversationViewArchiveMax:]
	}
	hotArchivePositions := make([]int, 0)
	for _, record := range hotRecords {
		if record.fromArchive {
			hotArchivePositions = append(hotArchivePositions, record.archivePosition)
		}
	}
	hotPayloads := map[int]map[string]interface{}{}
	if len(hotArchivePositions) > 0 {
		hotPayloads, err = loadAIAssistantUIMessageRowsAtPositions(db, aiAssistantUIArchiveLocation, hotArchivePositions)
		if err != nil {
			return err
		}
	}
	hot := make([]map[string]interface{}, 0, len(hotRecords))
	for _, record := range hotRecords {
		if !record.fromArchive {
			hot = append(hot, record.message)
			continue
		}
		message := hotPayloads[record.archivePosition]
		if message == nil {
			return fmt.Errorf("archived message %q at position %d is missing", record.id, record.archivePosition)
		}
		hot = append(hot, message)
	}
	// Swap the archive-side copy of a compacted row back to the fuller
	// archived payload. Only archive-position records are swapped: a hot
	// record keeps the compacted copy the frontend sent.
	for i := range earlierRecords {
		record := earlierRecords[i]
		if record.fromArchive {
			continue
		}
		archived, preserved := archivedFullByID[record.id]
		if !preserved {
			continue
		}
		earlierRecords[i] = aiUIRecord{
			id:        record.id,
			role:      record.role,
			stayHot:   record.stayHot,
			local:     record.local,
			message:   archived,
			signature: archivedSignatureByID[record.id],
		}
	}
	archivedCount := 0
	for _, record := range earlierRecords {
		if record.local {
			archivedCount++
		}
	}
	state.Messages = hot
	state.ArchivedCount = archivedCount

	archiveSame := len(earlierRecords) == len(meta)
	if archiveSame {
		for i := range earlierRecords {
			record := earlierRecords[i]
			old := meta[i]
			if record.id != old.ID {
				archiveSame = false
				break
			}
			if record.fromArchive {
				continue
			}
			signature := record.signature
			if signature == "" {
				signature, err = aiAssistantUIMessageSignature(record.message)
				if err != nil {
					return err
				}
				earlierRecords[i].signature = signature
			}
			if signature != old.Signature {
				archiveSame = false
				break
			}
		}
	}
	if archiveSame {
		if includeDisk || storedCount == len(hot) {
			return nil
		}
		// Load path: the archive did not change, but a wider stored hot tail
		// still needs to be normalized.
		path := a.aiAssistantUIStateDBPath()
		state.StoragePath = ""
		if err := a.saveAIAssistantUIStateLocked(*state); err != nil {
			return err
		}
		log.Printf("[paths] ai_assistant_ui_state windowed path=%q hot=%d archived=%d", path, len(hot), len(earlierRecords))
		return nil
	}
	if err := a.writeAIAssistantUIArchiveRecordsLocked(db, meta, earlierRecords); err != nil {
		return err
	}
	if includeDisk {
		return nil
	}
	path := a.aiAssistantUIStateDBPath()
	state.StoragePath = ""
	if err := a.saveAIAssistantUIStateLocked(*state); err != nil {
		return err
	}
	log.Printf("[paths] ai_assistant_ui_state windowed path=%q hot=%d archived=%d", path, len(hot), len(earlierRecords))
	return nil
}

// windowAIAssistantUIStateFullLocked is the legacy full-map fallback for
// archive rows without usable ids (or duplicate ids) that need the rewrite
// path. It decodes the archive once and writes it through the generic row
// writer.
func (a *App) windowAIAssistantUIStateFullLocked(state *AIAssistantUIState, includeDisk bool) error {
	if a == nil || state == nil {
		return nil
	}
	archive := a.readAIAssistantUIArchiveMapsLocked()
	older := archive
	if includeDisk {
		older = mergeConversationViewMaps(archive, a.readAIAssistantUIMessagesLocked())
	}
	merged := mergeConversationViewMaps(older, state.Messages)
	hot, earlier := splitConversationViewMaps(merged)
	earlierAny := preserveFullArchivedBodies(mapsToAny(older), mapsToAny(earlier))
	earlierAny = capConversationViewArchive(earlierAny)
	storedCount := len(state.Messages)
	state.Messages = hot
	state.ArchivedCount = conversationViewLocalCount(earlierAny)
	archiveSame := sameConversationViewIDs(mapsToAny(archive), earlierAny)
	if archiveSame && (includeDisk || storedCount == len(hot)) {
		return nil
	}
	if err := a.writeAIAssistantUIArchiveLocked(earlierAny); err != nil {
		return err
	}
	if includeDisk {
		return nil
	}
	path := a.aiAssistantUIStateDBPath()
	state.StoragePath = ""
	if err := a.saveAIAssistantUIStateLocked(*state); err != nil {
		return err
	}
	log.Printf("[paths] ai_assistant_ui_state windowed path=%q hot=%d archived=%d", path, len(hot), len(earlierAny))
	return nil
}

// LoadAIAssistantUIArchive returns earlier desktop transcript messages.
// Project-scoped rows that share the UI file stay on disk and out of this view.
func (a *App) LoadAIAssistantUIArchive() []map[string]interface{} {
	aiAssistantUIStateMu.Lock()
	defer aiAssistantUIStateMu.Unlock()

	if a == nil {
		return []map[string]interface{}{}
	}
	db, err := a.aiAssistantUIStateDBLocked()
	if err != nil {
		return []map[string]interface{}{}
	}
	// Filter in SQL so project-scoped rows sharing the archive table are never
	// decoded for the desktop archive view.
	messages, err := loadAIAssistantUILocalMessageRows(db, aiAssistantUIArchiveLocation)
	if err != nil {
		return []map[string]interface{}{}
	}
	out := make([]map[string]interface{}, 0, len(messages))
	for _, message := range messages {
		if message == nil || !conversationViewIsLocal(message) {
			continue
		}
		out = append(out, message)
	}
	return out
}

// LoadAIAssistantUIMessageDetail returns one archived transcript row by id so
// a compacted hot row (terminal answer only, compactedToolTurn set) can
// expand to the full body the archive keeps. scope is "desktop" or
// "tab:<tabID>". A row that is not archived — or archived only in compacted
// form — resolves to nil.
func (a *App) LoadAIAssistantUIMessageDetail(scope string, id string) map[string]interface{} {
	scope = strings.TrimSpace(scope)
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	switch {
	case scope == "desktop":
		aiAssistantUIStateMu.Lock()
		defer aiAssistantUIStateMu.Unlock()
		if a == nil {
			return nil
		}
		db, err := a.aiAssistantUIStateDBLocked()
		if err != nil {
			return nil
		}
		meta, ok, err := loadAIAssistantUIArchiveMeta(db)
		if err != nil {
			return nil
		}
		if ok {
			for _, entry := range meta {
				if entry.ID != id {
					continue
				}
				payloads, err := loadAIAssistantUIMessageRowsAtPositions(db, aiAssistantUIArchiveLocation, []int{entry.Position})
				if err != nil {
					return nil
				}
				return payloads[entry.Position]
			}
			return nil
		}
		// A legacy archive written before the meta table has no position
		// index: scan once. The next save rebuilds the meta, so this runs at
		// most until then.
		rows, err := loadAIAssistantUIMessageRows(db, aiAssistantUIArchiveLocation)
		if err != nil {
			return nil
		}
		for _, row := range rows {
			if rowID, _ := row["id"].(string); strings.TrimSpace(rowID) == id {
				return row
			}
		}
		return nil
	case strings.HasPrefix(scope, "tab:"):
		tabID := strings.TrimSpace(strings.TrimPrefix(scope, "tab:"))
		if a == nil || tabID == "" {
			return nil
		}
		rows, err := a.ensureProjectTabSessionPersist().LoadConversationViewArchive(tabID)
		if err != nil {
			return nil
		}
		for _, raw := range rows {
			if conversationMessageID(raw) != id {
				continue
			}
			if mapped := conversationViewMap(raw); mapped != nil {
				return mapped
			}
			return nil
		}
		return nil
	default:
		return nil
	}
}

// ConversationViewArchiveCount reports how many archived messages a view can open.
// scope is "desktop" or "tab:<tabID>".
func (a *App) ConversationViewArchiveCount(scope string) int {	scope = strings.TrimSpace(scope)
	switch {
	case scope == "desktop":
		aiAssistantUIStateMu.Lock()
		defer aiAssistantUIStateMu.Unlock()
		return a.readAIAssistantUIArchiveCountLocked()
	case strings.HasPrefix(scope, "tab:"):
		tabID := strings.TrimSpace(strings.TrimPrefix(scope, "tab:"))
		if a == nil || tabID == "" {
			return 0
		}
		count, err := a.ensureProjectTabSessionPersist().ConversationViewArchiveCount(tabID)
		if err != nil {
			return 0
		}
		return count
	default:
		return 0
	}
}
