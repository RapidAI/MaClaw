package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

const projectTabConversationProtocolVersion = 1

type projectTabConversationSaveResult struct {
	Saved        bool
	Cleared      bool
	Stale        bool
	Conflict     bool
	Version      int64
	Messages     []interface{}
	ArchiveCount int
	ProjectPath  string
}

func conversationHasUniqueMessageIDs(messages []interface{}) bool {
	if len(messages) == 0 {
		return false
	}
	seen := make(map[string]struct{}, len(messages))
	for _, raw := range messages {
		id := strings.TrimSpace(conversationMessageID(raw))
		if id == "" {
			return false
		}
		if _, dup := seen[id]; dup {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}

func conversationStorageKeyBaseID(key string) (string, bool) {
	if !strings.HasPrefix(key, "id:") {
		return "", false
	}
	id := strings.TrimPrefix(key, "id:")
	if idx := strings.Index(id, "#"); idx >= 0 {
		id = id[:idx]
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return "", false
	}
	return id, true
}

// foldProjectTabConversationWindowIncremental applies the same archive/window
// merge as foldProjectTabConversationWindow, but only materializes the message
// payloads near the hot/archive boundary. Older archived rows stay untouched
// in tab_conversation_messages instead of being decoded and rewritten as one
// JSON document on every save.
func foldProjectTabConversationWindowIncremental(persist *ProjectTabSessionPersist, tabID string, conversation []interface{}, archiveIDs []string) ([]interface{}, []string, []string, map[string]string, error) {
	if persist == nil {
		return conversation, nil, nil, nil, fmt.Errorf("session persist is nil")
	}
	if !conversationHasUniqueMessageIDs(conversation) {
		return nil, nil, nil, nil, fmt.Errorf("incremental fold requires messages with unique ids")
	}
	convIDs := make(map[string]int, len(conversation))
	for i, raw := range conversation {
		convIDs[strings.TrimSpace(conversationMessageID(raw))] = i
	}
	// mergeConversationSnapshots restores a coding timeline from an archived
	// copy when the newer snapshot lost it. Only archive rows whose id appears
	// in the incoming snapshot need to be read for that handoff.
	overlapArchiveKeys := make([]string, 0)
	archiveRemaining := make([]string, 0, len(archiveIDs))
	convKeySet := make(map[string]struct{}, len(conversation))
	for _, raw := range conversation {
		convKeySet[conversationStorageKeyFromID(conversationMessageID(raw))] = struct{}{}
	}
	for _, key := range archiveIDs {
		if id, ok := conversationStorageKeyBaseID(key); ok {
			if _, present := convIDs[id]; present {
				overlapArchiveKeys = append(overlapArchiveKeys, key)
				continue
			}
			archiveRemaining = append(archiveRemaining, key)
			continue
		}
		if _, present := convKeySet[key]; present {
			continue
		}
		archiveRemaining = append(archiveRemaining, key)
	}
	if len(overlapArchiveKeys) > 0 {
		rawOverlaps, err := persist.LoadConversationPayloads(tabID, overlapArchiveKeys)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for _, key := range overlapArchiveKeys {
			raw, ok := rawOverlaps[key]
			if !ok {
				continue
			}
			var archivedMessage interface{}
			if json.Unmarshal([]byte(raw), &archivedMessage) != nil {
				continue
			}
			archivedID := strings.TrimSpace(conversationMessageID(archivedMessage))
			index, ok := convIDs[archivedID]
			if !ok || codingTimelineValue(conversation[index]) != nil {
				continue
			}
			if timeline := codingTimelineValue(archivedMessage); timeline != nil {
				conversation[index] = messageWithCodingTimeline(conversation[index], timeline)
			}
		}
	}
	convKeys, convPayloads, err := conversationStorageKeysAndPayloads(conversation)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	convMessageByKey := make(map[string]interface{}, len(conversation))
	for i, key := range convKeys {
		convMessageByKey[key] = conversation[i]
	}
	fullOrder := make([]string, 0, len(archiveRemaining)+len(convKeys))
	fullOrder = append(fullOrder, archiveRemaining...)
	fullOrder = append(fullOrder, convKeys...)
	n := len(fullOrder)
	loadedRaw := make(map[string]string)
	if n > conversationViewHotMessages && conversationViewHotMessages >= 1 {
		start := n - conversationViewHotMessages - conversationViewOpenCardLookback
		if start < 0 {
			start = 0
		}
		tailKeys := fullOrder[start:]
		missingKeys := make([]string, 0)
		for _, key := range tailKeys {
			if _, present := convPayloads[key]; present {
				continue
			}
			if _, present := convMessageByKey[key]; present {
				continue
			}
			if _, loaded := loadedRaw[key]; loaded {
				continue
			}
			missingKeys = append(missingKeys, key)
		}
		if len(missingKeys) > 0 {
			rawLoaded, loadErr := persist.LoadConversationPayloads(tabID, missingKeys)
			if loadErr != nil {
				return nil, nil, nil, nil, loadErr
			}
			for key, raw := range rawLoaded {
				loadedRaw[key] = raw
			}
		}
		tailMessages := make(map[string]interface{}, len(tailKeys))
		for _, key := range tailKeys {
			if message, ok := convMessageByKey[key]; ok {
				tailMessages[key] = message
				continue
			}
			raw, ok := loadedRaw[key]
			if !ok {
				return nil, nil, nil, nil, fmt.Errorf("conversation message %q missing for tab %q", key, tabID)
			}
			var message interface{}
			if json.Unmarshal([]byte(raw), &message) != nil {
				return nil, nil, nil, nil, fmt.Errorf("decode conversation message %q for tab %q", key, tabID)
			}
			tailMessages[key] = message
		}
		roleAt := func(i int) string {
			if i < 0 || i >= len(fullOrder) {
				return ""
			}
			message := conversationViewMap(tailMessages[fullOrder[i]])
			if message == nil {
				return ""
			}
			role, _ := message["role"].(string)
			return strings.ToLower(strings.TrimSpace(role))
		}
		stayHot := func(i int) bool {
			if i < 0 || i >= len(fullOrder) {
				return false
			}
			return conversationViewStayHot(tailMessages[fullOrder[i]])
		}
		_ = start
		cutForTail := conversationViewCut(n, roleAt, stayHot)
		hotKeys := append([]string{}, fullOrder[cutForTail:]...)
		archiveKeys := append([]string{}, fullOrder[:cutForTail]...)
		if len(archiveKeys) > conversationViewArchiveMax {
			archiveKeys = archiveKeys[len(archiveKeys)-conversationViewArchiveMax:]
		}
		return finishIncrementalWindow(persist, tabID, hotKeys, archiveKeys, convPayloads, loadedRaw)
	}
	hotKeys := append([]string{}, fullOrder...)
	return finishIncrementalWindow(persist, tabID, hotKeys, []string{}, convPayloads, loadedRaw)
}

func finishIncrementalWindow(persist *ProjectTabSessionPersist, tabID string, hotKeys, archiveKeys []string, convPayloads map[string]string, loadedRaw map[string]string) ([]interface{}, []string, []string, map[string]string, error) {
	hotRaw := make(map[string]string, len(hotKeys))
	missing := make([]string, 0)
	for _, key := range hotKeys {
		if raw, ok := convPayloads[key]; ok {
			hotRaw[key] = raw
			continue
		}
		if raw, ok := loadedRaw[key]; ok {
			hotRaw[key] = raw
			continue
		}
		missing = append(missing, key)
	}
	if len(missing) > 0 {
		loaded, err := persist.LoadConversationPayloads(tabID, missing)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for key, raw := range loaded {
			hotRaw[key] = raw
		}
	}
	hotMessages := make([]interface{}, 0, len(hotKeys))
	for _, key := range hotKeys {
		raw, ok := hotRaw[key]
		if !ok {
			return nil, nil, nil, nil, fmt.Errorf("conversation message %q missing for tab %q", key, tabID)
		}
		var message interface{}
		if json.Unmarshal([]byte(raw), &message) != nil {
			return nil, nil, nil, nil, fmt.Errorf("decode conversation message %q for tab %q", key, tabID)
		}
		hotMessages = append(hotMessages, message)
	}
	convKeys := make([]string, 0, len(convPayloads))
	for key := range convPayloads {
		convKeys = append(convKeys, key)
	}
	existing, err := persist.LoadConversationPayloads(tabID, convKeys)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	upserts := make(map[string]string)
	for key, raw := range convPayloads {
		if existing[key] != raw {
			upserts[key] = raw
		}
	}
	return hotMessages, hotKeys, archiveKeys, upserts, nil
}

// saveProjectTabConversationResult runs the tab save under the shared lifecycle
// lock and the per-tab conversation stripe. expectedVersion enables optimistic
// concurrency for the versioned sync protocol; nil keeps the legacy snapshot
// semantics for the original Wails binding.
func (a *App) saveProjectTabConversationResult(tabID string, conversation []interface{}, expectedVersion *int64) (projectTabConversationSaveResult, error) {
	result := projectTabConversationSaveResult{}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return result, nil
	}
	a.tabWorkingDirMu.RLock()
	tabLock := a.tabConversationLock(tabID)
	tabLock.Lock()
	persist := a.ensureProjectTabSessionPersist()
	var cloudProjectPath string
	defer func() {
		tabLock.Unlock()
		a.tabWorkingDirMu.RUnlock()
		if cloudProjectPath != "" {
			go a.flushCloudWorkspaceSessionBestEffort(cloudProjectPath)
		}
	}()
	if a.projectTabDeleting(tabID) {
		log.Printf("[SaveProjectTabConversation] skipped deleting task tab=%s", tabID)
		return result, nil
	}
	if len(conversation) == 0 {
		if err := persist.ClearSessionConversation(tabID); err != nil {
			log.Printf("[SaveProjectTabConversation] clear tab=%s err=%v", tabID, err)
			return result, err
		}
		version, _ := persist.ConversationVersion(tabID)
		if cached, ok := a.tabProjectPaths.Load(tabID); ok {
			cloudProjectPath, _ = cached.(string)
		}
		result.Cleared = true
		result.Saved = true
		result.Version = version
		result.Messages = []interface{}{}
		result.ProjectPath = cloudProjectPath
		return result, nil
	}
	_, archiveIDs, stateVersion, stateExists, stateErr := persist.ConversationState(tabID)
	if stateErr != nil {
		return result, stateErr
	}
	if expectedVersion != nil && *expectedVersion != stateVersion {
		result.Conflict = true
		result.Version = stateVersion
		result.ArchiveCount = len(archiveIDs)
		if session, err := persist.LoadSession(tabID); err == nil && session != nil {
			result.Messages = append([]interface{}{}, session.Conversation...)
		} else {
			result.Messages = []interface{}{}
		}
		return result, nil
	}
	if !stateExists {
		saved, err := a.saveProjectTabConversationLegacyLocked(persist, tabID, conversation)
		if err != nil {
			return result, err
		}
		cloudProjectPath = saved.ProjectPath
		return saved, nil
	}
	session, err := persist.LoadSession(tabID)
	if err != nil {
		return result, err
	}
	if session == nil {
		session = &TabSessionData{
			TabID:     tabID,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		if cached, ok := a.tabProjectPaths.Load(tabID); ok {
			session.ProjectPath, _ = cached.(string)
		}
	}
	sessionPath := strings.TrimSpace(session.ProjectPath)
	if sessionPath == "" {
		sessionPath = projectPathFromConversation(conversation)
	}
	if sessionPath != "" && a.projectHasStagedTaskTranscript(sessionPath) {
		saved, err := a.saveProjectTabConversationLegacyLocked(persist, tabID, conversation)
		if err != nil {
			return result, err
		}
		cloudProjectPath = saved.ProjectPath
		return saved, nil
	}
	if !tabConversationPassesClearFence(session, conversation) {
		log.Printf("[SaveProjectTabConversation] ignored stale tab=%s clear_at=%d", tabID, session.ConversationClearedAt)
		result.Conflict = true
		result.Stale = true
		result.Version = stateVersion
		result.Messages = append([]interface{}{}, session.Conversation...)
		result.ArchiveCount = len(archiveIDs)
		return result, nil
	}
	next, kept := preserveCodingProcessRows(session.Conversation, conversation)
	session.Conversation = next
	if strings.TrimSpace(session.ProjectPath) == "" {
		session.ProjectPath = sessionPath
	}
	if kept {
		log.Printf("[SaveProjectTabConversation] kept coding process rows tab=%s", tabID)
	}
	session.Conversation = mergeConversationWithExpertArchive(persist, tabID, session.ProjectPath, session.Conversation, session.ConversationClearedAt)
	if !conversationHasUniqueMessageIDs(session.Conversation) {
		saved, err := a.saveProjectTabConversationLegacyLocked(persist, tabID, conversation)
		if err != nil {
			return result, err
		}
		cloudProjectPath = saved.ProjectPath
		return saved, nil
	}
	hotMessages, hotKeys, archiveKeys, upserts, foldErr := foldProjectTabConversationWindowIncremental(persist, tabID, session.Conversation, archiveIDs)
	if foldErr != nil {
		saved, err := a.saveProjectTabConversationLegacyLocked(persist, tabID, conversation)
		if err != nil {
			return result, err
		}
		cloudProjectPath = saved.ProjectPath
		return saved, nil
	}
	if a.projectTabDeleting(tabID) || a.projectTaskDeleting(session.ProjectPath) {
		log.Printf("[SaveProjectTabConversation] skipped deleting task tab=%s project=%q", tabID, session.ProjectPath)
		return result, nil
	}
	session.Conversation = hotMessages
	session.LastActiveAt = time.Now().UTC().Format(time.RFC3339Nano)
	expected := stateVersion
	version, err := persist.SaveConversationState(tabID, conversationStateWrite{
		ReplaceHot:      true,
		HotIDs:          hotKeys,
		ReplaceArchive:  true,
		ArchiveIDs:      archiveKeys,
		Upserts:         upserts,
		Session:         session,
		ExpectedVersion: &expected,
	})
	if errors.Is(err, errConversationVersionConflict) {
		result.Conflict = true
		result.Version, _ = persist.ConversationVersion(tabID)
		_, freshArchiveIDs, _, _, _ := persist.ConversationState(tabID)
		result.ArchiveCount = len(freshArchiveIDs)
		if fresh, loadErr := persist.LoadSession(tabID); loadErr == nil && fresh != nil {
			result.Messages = append([]interface{}{}, fresh.Conversation...)
		} else {
			result.Messages = []interface{}{}
		}
		return result, nil
	}
	if err != nil {
		return result, err
	}
	cloudProjectPath = session.ProjectPath
	result.Saved = true
	result.Version = version
	result.ArchiveCount = len(archiveKeys)
	result.ProjectPath = session.ProjectPath
	return result, nil
}

// saveProjectTabConversationLegacyLocked preserves the pre-incremental save
// pipeline for legacy rows and edge cases (staged transcripts, idless
// snapshots). It still persists through the normalized versioned store.
func (a *App) saveProjectTabConversationLegacyLocked(persist *ProjectTabSessionPersist, tabID string, conversation []interface{}) (projectTabConversationSaveResult, error) {
	result := projectTabConversationSaveResult{}
	if a.projectTabDeleting(tabID) {
		log.Printf("[SaveProjectTabConversation] skipped deleting task tab=%s", tabID)
		return result, nil
	}
	session, err := persist.LoadSession(tabID)
	if err != nil || session == nil {
		session = &TabSessionData{
			TabID:        tabID,
			Conversation: conversation,
			CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		}
		if cached, ok := a.tabProjectPaths.Load(tabID); ok {
			session.ProjectPath, _ = cached.(string)
		}
	} else {
		if !tabConversationPassesClearFence(session, conversation) {
			log.Printf("[SaveProjectTabConversation] ignored stale tab=%s clear_at=%d", tabID, session.ConversationClearedAt)
			result.Stale = true
			result.Conflict = true
			result.Version, _ = persist.ConversationVersion(tabID)
			result.Messages = append([]interface{}{}, session.Conversation...)
			return result, nil
		}
		next, kept := preserveCodingProcessRows(session.Conversation, conversation)
		session.Conversation = next
		if strings.TrimSpace(session.ProjectPath) == "" {
			session.ProjectPath = projectPathFromConversation(conversation)
		}
		if full := a.stagedCodingTranscript(persist, session.ProjectPath); len(full) > 0 {
			var also bool
			next, also = preserveCodingProcessRows(full, session.Conversation)
			if also {
				session.Conversation = next
				kept = true
			}
			if a.healTabCodingProcessArchive(persist, tabID, full) {
				kept = true
			}
		}
		if kept {
			log.Printf("[SaveProjectTabConversation] kept coding process rows tab=%s", tabID)
		}
	}
	if strings.TrimSpace(session.ProjectPath) == "" {
		session.ProjectPath = projectPathFromConversation(conversation)
	}
	session.Conversation = mergeConversationWithExpertArchive(persist, tabID, session.ProjectPath, session.Conversation, session.ConversationClearedAt)
	session.Conversation = foldProjectTabConversationWindow(persist, tabID, session.Conversation)
	if a.projectTabDeleting(tabID) || a.projectTaskDeleting(session.ProjectPath) {
		log.Printf("[SaveProjectTabConversation] skipped deleting task tab=%s project=%q", tabID, session.ProjectPath)
		return result, nil
	}
	version, err := persist.SaveSessionWithVersion(session)
	if err != nil {
		log.Printf("[SaveProjectTabConversation] tab=%s err=%v", tabID, err)
		return result, err
	}
	result.Saved = true
	result.Version = version
	result.ProjectPath = session.ProjectPath
	_, archiveIDs, _, _, _ := persist.ConversationState(tabID)
	result.ArchiveCount = len(archiveIDs)
	return result, nil
}

// LoadProjectTabConversationVersioned returns the canonical hot transcript
// plus the optimistic-concurrency version used by SyncProjectTabConversation.
// This is a Wails binding method.
func (a *App) LoadProjectTabConversationVersioned(tabID string) map[string]interface{} {
	response := map[string]interface{}{
		"protocol":      projectTabConversationProtocolVersion,
		"version":       int64(0),
		"messages":      []interface{}{},
		"archive_count": 0,
		"cleared_at":    int64(0),
	}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return response
	}
	messages := a.LoadProjectTabConversation(tabID)
	if messages == nil {
		messages = []interface{}{}
	}
	persist := a.ensureProjectTabSessionPersist()
	version, _ := persist.ConversationVersion(tabID)
	archiveCount, _ := persist.ConversationViewArchiveCount(tabID)
	clearedAt := int64(0)
	if session, err := persist.LoadSession(tabID); err == nil && session != nil {
		clearedAt = session.ConversationClearedAt
	}
	response["version"] = version
	response["messages"] = messages
	response["archive_count"] = archiveCount
	response["cleared_at"] = clearedAt
	return response
}

// SyncProjectTabConversation applies a versioned incremental transcript
// mutation. manifest is the ordered client snapshot of message ids; upserts
// carries only new/changed message payloads. The response reports the new
// version or a conflict plus the canonical hot transcript. This is a Wails
// binding method.
func (a *App) SyncProjectTabConversation(tabID string, baseVersion int64, manifest []string, upserts []interface{}, clear bool) map[string]interface{} {
	response := map[string]interface{}{
		"protocol": projectTabConversationProtocolVersion,
		"ok":       false,
		"version":  baseVersion,
		"conflict": false,
	}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		response["error"] = "tab id is required"
		return response
	}
	if clear || len(manifest) == 0 {
		result, err := a.saveProjectTabConversationResult(tabID, []interface{}{}, nil)
		if err != nil {
			response["error"] = err.Error()
			response["version"], _ = a.ensureProjectTabSessionPersist().ConversationVersion(tabID)
			return response
		}
		response["ok"] = true
		response["applied"] = result.Saved
		response["cleared"] = result.Cleared
		response["version"] = result.Version
		response["archive_count"] = result.ArchiveCount
		response["messages"] = []interface{}{}
		return response
	}
	upsertByID := make(map[string]interface{}, len(upserts))
	for i, raw := range upserts {
		id := strings.TrimSpace(conversationMessageID(raw))
		if id == "" {
			response["error"] = fmt.Sprintf("upsert %d has no message id", i)
			return response
		}
		if _, dup := upsertByID[id]; dup {
			response["error"] = fmt.Sprintf("duplicate upsert message id %q", id)
			return response
		}
		upsertByID[id] = raw
	}
	manifestIDs := make([]string, 0, len(manifest))
	seen := make(map[string]struct{}, len(manifest))
	for _, rawID := range manifest {
		id := strings.TrimSpace(rawID)
		if id == "" {
			response["error"] = "manifest contains an empty message id"
			return response
		}
		if _, dup := seen[id]; dup {
			response["error"] = fmt.Sprintf("manifest contains duplicate message id %q", id)
			return response
		}
		seen[id] = struct{}{}
		manifestIDs = append(manifestIDs, id)
	}
	for id := range upsertByID {
		if _, ok := seen[id]; !ok {
			response["error"] = fmt.Sprintf("upsert message %q is not in manifest", id)
			return response
		}
	}
	persist := a.ensureProjectTabSessionPersist()
	resolved := make(map[string]interface{}, len(manifestIDs))
	for id, raw := range upsertByID {
		resolved[id] = raw
	}
	missingIDs := make([]string, 0)
	for _, id := range manifestIDs {
		if _, ok := resolved[id]; !ok {
			missingIDs = append(missingIDs, id)
		}
	}
	if len(missingIDs) > 0 {
		storageKeys := make([]string, 0, len(missingIDs))
		for _, id := range missingIDs {
			storageKeys = append(storageKeys, conversationStorageKeyFromID(id))
		}
		payloads, loadErr := persist.LoadConversationPayloads(tabID, storageKeys)
		if loadErr != nil {
			response["error"] = loadErr.Error()
			return response
		}
		for _, id := range missingIDs {
			raw, ok := payloads[conversationStorageKeyFromID(id)]
			if !ok {
				continue
			}
			var message interface{}
			if json.Unmarshal([]byte(raw), &message) != nil {
				continue
			}
			resolved[id] = message
		}
		stillMissing := make([]string, 0)
		for _, id := range manifestIDs {
			if _, ok := resolved[id]; !ok {
				stillMissing = append(stillMissing, id)
			}
		}
		if len(stillMissing) > 0 {
			// Legacy rows have no normalized payload table yet; resolve from
			// the hot tail and archive once so the first sync can migrate.
			if session, err := persist.LoadSession(tabID); err == nil && session != nil {
				for _, message := range session.Conversation {
					if id := strings.TrimSpace(conversationMessageID(message)); id != "" {
						if _, present := resolved[id]; !present {
							resolved[id] = message
						}
					}
				}
			}
			if archive, err := persist.LoadConversationViewArchive(tabID); err == nil {
				for _, message := range archive {
					if id := strings.TrimSpace(conversationMessageID(message)); id != "" {
						if _, present := resolved[id]; !present {
							resolved[id] = message
						}
					}
				}
			}
			for _, id := range stillMissing {
				if _, ok := resolved[id]; !ok {
					version, _ := persist.ConversationVersion(tabID)
					_, archiveIDs, _, _, _ := persist.ConversationState(tabID)
					response["conflict"] = true
					response["version"] = version
					response["archive_count"] = len(archiveIDs)
					if session, err := persist.LoadSession(tabID); err == nil && session != nil {
						response["messages"] = append([]interface{}{}, session.Conversation...)
					} else {
						response["messages"] = []interface{}{}
					}
					response["error"] = fmt.Sprintf("manifest message %q is unavailable", id)
					return response
				}
			}
		}
	}
	conversation := make([]interface{}, 0, len(manifestIDs))
	for _, id := range manifestIDs {
		conversation = append(conversation, resolved[id])
	}
	result, err := a.saveProjectTabConversationResult(tabID, conversation, &baseVersion)
	if err != nil {
		response["error"] = err.Error()
		version, _ := persist.ConversationVersion(tabID)
		response["version"] = version
		return response
	}
	if result.Conflict || result.Stale {
		response["conflict"] = true
		response["stale"] = result.Stale
		response["version"] = result.Version
		response["archive_count"] = result.ArchiveCount
		response["messages"] = result.Messages
		return response
	}
	response["ok"] = true
	response["applied"] = result.Saved
	response["version"] = result.Version
	response["archive_count"] = result.ArchiveCount
	return response
}
