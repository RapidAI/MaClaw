package guiapp

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
)

const (
	maxAIAssistantUIStatePrompts = 100
)

var aiAssistantUIStateMu sync.Mutex

// AIAssistantPromptAttachment is a file that was attached to a submitted
// input. Paths are restored into the composer when that input is recalled.
// Thumbnails are not stored; the UI reloads a preview from the path.
type AIAssistantPromptAttachment struct {
	FilePath  string `json:"filePath"`
	FileName  string `json:"fileName"`
	Extension string `json:"extension"`
	IsImage   bool   `json:"isImage"`
}

// AIAssistantUIState stores frontend-only AI assistant UI history under the
// MaClaw data directory, avoiding WebView localStorage profile splits.
type AIAssistantUIState struct {
	Messages                 []map[string]interface{}        `json:"messages"`
	Prompts                  []string                        `json:"prompts"`
	PromptAttachments        [][]AIAssistantPromptAttachment `json:"prompt_attachments,omitempty"`
	ContextBoundaryMessageID string                          `json:"context_boundary_message_id,omitempty"`
	// ArchivedCount is how many earlier local messages sit outside the hot
	// transcript. It is filled on load so the view can offer "查看" without
	// parsing the archive.
	ArchivedCount int    `json:"archived_count,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
	StoragePath   string `json:"storage_path,omitempty"`
}

func (a *App) aiAssistantUIStatePath() string {
	return filepath.Join(a.GetDataDir(), "ai_assistant_ui_state.json")
}

func (a *App) aiAssistantUIArchivePath() string {
	return filepath.Join(a.GetDataDir(), "ai_assistant_ui_archive.json")
}

func (a *App) LoadAIAssistantUIState() (AIAssistantUIState, error) {
	path := a.aiAssistantUIStateDBPath()
	aiAssistantUIStateMu.Lock()
	state, err := a.loadAIAssistantUIStateLocked()
	aiAssistantUIStateMu.Unlock()
	if err != nil {
		return AIAssistantUIState{Messages: []map[string]interface{}{}, Prompts: []string{}, StoragePath: path}, err
	}
	// Bootstrapping conversation memory can apply a data-directory change.
	// Keep that work outside aiAssistantUIStateMu, which the reset path also uses.
	recoveryChanged := a.injectStartupRecoveryCard(&state)
	aiAssistantUIStateMu.Lock()
	if currentPath := a.aiAssistantUIStateDBPath(); currentPath != path {
		aiAssistantUIStateMu.Unlock()
		return a.LoadAIAssistantUIState()
	}
	if err := a.windowAIAssistantUIStateLocked(&state, false); err != nil {
		aiAssistantUIStateMu.Unlock()
		return AIAssistantUIState{Messages: []map[string]interface{}{}, Prompts: []string{}, StoragePath: path}, err
	}
	// Windowing merges the archive back in. A foreign slot copied there
	// would pin the local guide again, so strip after the merge. The
	// returned transcript is what the guide renders.
	if retargetForeignUnfinishedSlots(&state) {
		recoveryChanged = true
	}
	if recoveryChanged {
		storedPath := state.StoragePath
		state.StoragePath = ""
		state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := a.saveAIAssistantUIStateLocked(state); err != nil {
			log.Printf("[paths] ai_assistant_ui_state retarget save: %v", err)
		}
		state.StoragePath = storedPath
	}
	state.StoragePath = path
	log.Printf("[paths] ai_assistant_ui_state load path=%q messages=%d archived=%d prompts=%d boundary=%q", path, len(state.Messages), state.ArchivedCount, len(state.Prompts), state.ContextBoundaryMessageID)
	aiAssistantUIStateMu.Unlock()
	return state, nil
}

// injectStartupRecoveryCard projects a durable crash-recovery slot into the
// existing unfinished-task card UI. It never sends an LLM request and never
// replays a tool call; the user must explicitly choose a card action.
func (a *App) injectStartupRecoveryCard(state *AIAssistantUIState) bool {
	if a == nil || state == nil {
		return false
	}
	// A slot recorded for the local owner can still name another task.
	// Strip it off the local transcript before the "already projected"
	// scan, or the wake bubble keeps the card and the real task never
	// receives one.
	changed := retargetForeignUnfinishedSlots(state)
	mem := a.ensureConversationMemory()
	if mem == nil {
		return changed
	}
	// The card's session and the slot's owner have to be the same session.
	// A resume on the task looks the slot up there; leaving it on the guide
	// makes that click a no-op and blocks the guide's own turns.
	if adoptForeignRecoverySlots(mem) {
		changed = true
	}
	slots := make([]*agent.UnfinishedTaskSlot, 0)
	for _, candidate := range mem.UnfinishedSlots() {
		if candidate == nil || !candidate.Source.IsInFlightRecovery() || strings.TrimSpace(candidate.SlotID) == "" {
			continue
		}
		status := candidate.Status
		if status == agent.UnfinishedTaskSlotStatusResumed || status == agent.UnfinishedTaskSlotStatusCompleted {
			continue
		}
		slots = append(slots, candidate)
	}
	if len(slots) == 0 {
		return changed
	}
	// UnfinishedSlots traverses sharded maps, so impose a stable order before
	// projecting cards into the persisted UI timeline.
	sort.Slice(slots, func(i, j int) bool {
		if slots[i].CreatedAt.Equal(slots[j].CreatedAt) {
			if slots[i].UserID == slots[j].UserID {
				return slots[i].SlotID < slots[j].SlotID
			}
			return slots[i].UserID < slots[j].UserID
		}
		return slots[i].CreatedAt.Before(slots[j].CreatedAt)
	})
	existing := make(map[string]struct{}, len(state.Messages))
	for _, message := range state.Messages {
		if raw, ok := message["unfinishedSlot"].(map[string]interface{}); ok {
			if slotID, ok := raw["slotID"].(string); ok {
				existing[slotID] = struct{}{}
			}
		}
	}
	for _, slot := range slots {
		if _, alreadyProjected := existing[slot.SlotID]; alreadyProjected {
			continue
		}
		payload := startupRecoverySlotPayload(slot)
		state.Messages = append(state.Messages, map[string]interface{}{
			"id":             "startup-recovery-" + slot.SlotID,
			"role":           "assistant",
			"content":        buildUnfinishedSlotHint(slot),
			"sessionKey":     startupRecoverySessionKey(slot),
			"unfinishedSlot": payload,
			"timestamp":      time.Now().UnixMilli(),
		})
		changed = true
	}
	normalizeAIAssistantUIState(state)
	return changed
}

// startupRecoverySessionKey is the transcript that should show the card.
// A slot already filed under a project owner stays there. A local owner
// with another task's directory is filed on that task. The process
// default workspace, and a slot with no directory, stay on the local guide.
func startupRecoverySessionKey(slot *agent.UnfinishedTaskSlot) string {
	if slot == nil {
		return desktopUserID
	}
	userID := strings.TrimSpace(slot.UserID)
	if userID == "" {
		userID = desktopUserID
	}
	if userID != desktopUserID {
		return userID
	}
	return unfinishedSlotOwnerForGuide(userID, slot.ProjectPath)
}

// unfinishedSlotOwnerForGuide is the session that owns a recovery record.
// A guide turn that names another task's directory files the slot there.
// The process default workspace, and a slot with no directory, stay on the guide.
func unfinishedSlotOwnerForGuide(userID, projectPath string) string {
	owner := strings.TrimSpace(userID)
	if owner == "" {
		owner = desktopUserID
	}
	if owner != desktopUserID {
		return owner
	}
	if projectOwner := recoveryProjectSessionOwner(projectPath); projectOwner != "" && projectOwner != owner {
		return projectOwner
	}
	return owner
}

// recoveryProjectSessionOwner is the project session for a slot directory.
// Empty, and the process default workspace, are local work. A managed
// task's workspace sandbox belongs to the task directory above it.
func recoveryProjectSessionOwner(projectPath string) string {
	path := normalizeProjectSessionPath(projectPath)
	if path == "" || isProcessDefaultWorkspacePath(path) {
		return ""
	}
	if strings.EqualFold(filepath.Base(path), "workspace") {
		parent := normalizeProjectSessionPath(filepath.Dir(path))
		if parent != "" && parent != "." && !isProcessDefaultWorkspacePath(parent) && !strings.EqualFold(filepath.Base(parent), "workspace") {
			path = parent
		}
	}
	if path == "" || isProcessDefaultWorkspacePath(path) {
		return ""
	}
	return projectSessionOwnerID(path)
}

// adoptForeignRecoverySlots files a guide-owned slot onto the task its
// directory names. The guide is the new-task wizard, so it does not keep
// another task's recovery record. A slot with no task directory stays.
func adoptForeignRecoverySlots(mem *agent.ConversationMemory) bool {
	if mem == nil {
		return false
	}
	changed := false
	for _, slot := range mem.UnfinishedSlots() {
		if slot == nil || strings.TrimSpace(slot.SlotID) == "" {
			continue
		}
		from := strings.TrimSpace(slot.UserID)
		if from == "" {
			from = desktopUserID
		}
		if from != desktopUserID {
			continue
		}
		owner := unfinishedSlotOwnerForGuide(from, slot.ProjectPath)
		if owner == "" || owner == from {
			continue
		}
		slot.UserID = owner
		mem.UpsertUnfinishedSlot(owner, slot)
		mem.DismissUnfinishedSlot(from, slot.SlotID)
		log.Printf("[UnfinishedSlot] filed guide slot %s on %s (project=%q)", slot.SlotID, owner, slot.ProjectPath)
		changed = true
	}
	return changed
}

// retargetForeignUnfinishedSlots keeps another task's recovery card off
// the local guide. A dedicated recovery notice moves to that task. Any
// other local message, including a teammate-wake bubble, only loses the
// slot field so the bubble stays where it was written. Returns whether a
// message changed.
func retargetForeignUnfinishedSlots(state *AIAssistantUIState) bool {
	if state == nil {
		return false
	}
	changed := false
	for _, message := range state.Messages {
		if message == nil {
			continue
		}
		sessionKey, _ := message["sessionKey"].(string)
		sessionKey = strings.TrimSpace(sessionKey)
		if sessionKey != "" && sessionKey != desktopUserID {
			continue
		}
		raw, ok := message["unfinishedSlot"].(map[string]interface{})
		if !ok || raw == nil {
			continue
		}
		owner := recoveryProjectSessionOwner(unfinishedSlotProjectPath(raw))
		if owner == "" {
			continue
		}
		if dedicatedRecoveryCard(message) {
			if sessionKey != owner {
				message["sessionKey"] = owner
				changed = true
			}
			continue
		}
		delete(message, "unfinishedSlot")
		changed = true
	}
	return changed
}

func unfinishedSlotProjectPath(raw map[string]interface{}) string {
	if path, ok := raw["projectPath"].(string); ok && strings.TrimSpace(path) != "" {
		return path
	}
	if path, ok := raw["project_path"].(string); ok {
		return path
	}
	return ""
}

func dedicatedRecoveryCard(message map[string]interface{}) bool {
	id, _ := message["id"].(string)
	if strings.HasPrefix(strings.TrimSpace(id), "startup-recovery-") {
		return true
	}
	role, _ := message["role"].(string)
	if strings.TrimSpace(role) != "assistant" {
		return false
	}
	content, _ := message["content"].(string)
	content = strings.TrimSpace(content)
	// A blank assistant bubble is not a recovery card. Moving it would take
	// a placeholder, or a tool-only reply, off the transcript that wrote it.
	// The slot field is stripped by the caller; only the hint sentence moves.
	return strings.HasPrefix(content, "检测到未完成任务") ||
		strings.HasPrefix(content, "偵測到未完成任務") ||
		strings.HasPrefix(content, "Detected an unfinished task")
}

func startupRecoverySlotPayload(slot *agent.UnfinishedTaskSlot) map[string]interface{} {
	payload := buildUnfinishedTaskPayload(slot)
	if payload == nil {
		return nil
	}
	return map[string]interface{}{
		"slotID":          payload.SlotID,
		"title":           payload.Title,
		"summary":         payload.Summary,
		"projectPath":     payload.ProjectPath,
		"status":          payload.Status,
		"lastToolName":    payload.LastToolName,
		"sideEffectState": payload.SideEffectState,
		"recoveryMode":    payload.RecoveryMode,
		"actions":         payload.Actions,
	}
}

func (a *App) SaveAIAssistantUIState(state AIAssistantUIState) error {
	aiAssistantUIStateMu.Lock()
	defer aiAssistantUIStateMu.Unlock()

	path := a.aiAssistantUIStateDBPath()
	state.StoragePath = ""
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	normalizeAIAssistantUIState(&state)
	if err := a.windowAIAssistantUIStateLocked(&state, true); err != nil {
		return err
	}
	if err := a.saveAIAssistantUIStateLocked(state); err != nil {
		return err
	}
	log.Printf("[paths] ai_assistant_ui_state save path=%q messages=%d archived=%d prompts=%d boundary=%q", path, len(state.Messages), state.ArchivedCount, len(state.Prompts), state.ContextBoundaryMessageID)
	return nil
}

func (a *App) ClearAIAssistantUIState() error {
	aiAssistantUIStateMu.Lock()
	defer aiAssistantUIStateMu.Unlock()

	if err := a.clearAIAssistantUIStateLocked(); err != nil {
		return err
	}
	for _, path := range []string{a.aiAssistantUIStatePath(), a.aiAssistantUIArchivePath()} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	log.Printf("[paths] ai_assistant_ui_state clear path=%q", a.aiAssistantUIStateDBPath())
	return nil
}

func normalizeAIAssistantUIState(state *AIAssistantUIState) {
	if state == nil {
		return
	}
	state.ContextBoundaryMessageID = strings.TrimSpace(state.ContextBoundaryMessageID)
	if len(state.Messages) > 0 {
		messages := make([]map[string]interface{}, 0, len(state.Messages))
		for _, message := range state.Messages {
			normalizeAIAssistantUIMessage(message)
			if isPersistableAIAssistantUIMessage(message) {
				messages = append(messages, message)
			}
		}
		state.Messages = messages
	}
	if state.Messages == nil {
		state.Messages = []map[string]interface{}{}
	}
	normalizeAIAssistantPromptHistory(state)
}

func normalizeAIAssistantPromptHistory(state *AIAssistantUIState) {
	prompts := state.Prompts
	if prompts == nil {
		prompts = []string{}
	}
	keptPrompts := make([]string, 0, len(prompts))
	keptRows := make([][]AIAssistantPromptAttachment, 0, len(prompts))
	for i, prompt := range prompts {
		text := strings.TrimSpace(prompt)
		row := normalizeAIAssistantPromptAttachments(promptAttachmentRow(state.PromptAttachments, i))
		if text == "" && len(row) == 0 {
			continue
		}
		keptPrompts = append(keptPrompts, text)
		keptRows = append(keptRows, row)
	}
	if len(keptPrompts) > maxAIAssistantUIStatePrompts {
		start := len(keptPrompts) - maxAIAssistantUIStatePrompts
		keptPrompts = keptPrompts[start:]
		keptRows = keptRows[start:]
	}
	hasAttachment := false
	for _, row := range keptRows {
		if len(row) > 0 {
			hasAttachment = true
			break
		}
	}
	state.Prompts = keptPrompts
	if hasAttachment {
		state.PromptAttachments = keptRows
		return
	}
	state.PromptAttachments = nil
}

func promptAttachmentRow(rows [][]AIAssistantPromptAttachment, index int) []AIAssistantPromptAttachment {
	if index < 0 || index >= len(rows) {
		return nil
	}
	return rows[index]
}

func normalizeAIAssistantPromptAttachments(row []AIAssistantPromptAttachment) []AIAssistantPromptAttachment {
	if len(row) == 0 {
		return []AIAssistantPromptAttachment{}
	}
	out := make([]AIAssistantPromptAttachment, 0, len(row))
	seen := make(map[string]struct{}, len(row))
	for _, attachment := range row {
		filePath := strings.TrimSpace(attachment.FilePath)
		if filePath == "" {
			continue
		}
		if _, ok := seen[filePath]; ok {
			continue
		}
		seen[filePath] = struct{}{}
		fileName := strings.TrimSpace(attachment.FileName)
		if fileName == "" {
			fileName = filePath
			if slash := strings.LastIndexAny(filePath, `/\`); slash >= 0 && slash < len(filePath)-1 {
				fileName = filePath[slash+1:]
			}
		}
		out = append(out, AIAssistantPromptAttachment{
			FilePath:  filePath,
			FileName:  fileName,
			Extension: strings.TrimSpace(attachment.Extension),
			IsImage:   attachment.IsImage,
		})
	}
	return out
}

func normalizeAIAssistantUIMessage(message map[string]interface{}) {
	if message == nil {
		return
	}
	role, _ := message["role"].(string)
	if strings.TrimSpace(role) != "assistant" {
		return
	}
	if content, ok := message["content"].(string); ok && content != "" {
		message["content"] = sanitizeAIAssistantUIPersistedText(llm.StripAllExtra(content))
	}
	if reasoning, ok := message["reasoning"].(string); ok && reasoning != "" {
		message["reasoning"] = sanitizeAIAssistantUIPersistedText(reasoning)
	}
}

func sanitizeAIAssistantUIPersistedText(value string) string {
	// Same tofu set as the live bubble. A transcript reopened from disk must
	// not bring per-token U+0001 markers back as squares.
	return textutil.SanitizeVisibleChatText(value)
}

func isPersistableAIAssistantUIMessage(message map[string]interface{}) bool {
	if message == nil {
		return false
	}
	id, _ := message["id"].(string)
	role, _ := message["role"].(string)
	role = strings.TrimSpace(role)
	if strings.TrimSpace(id) == "" || role == "" {
		return false
	}
	switch role {
	case "progress", "system":
		return false
	}
	return true
}
