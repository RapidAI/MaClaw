package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// Continuation turns. The plan-or-execute choice is the intake phase
// (desktopbot.ApplyTurnPhase). The client's bot_phase is ignored except
// the arrange/run button. Publish approval is remembered here, separate
// from that phase.

const desktopTurnMemoryTTL = 3 * time.Hour

type desktopTurnMemory struct {
	approved   bool
	approvedAt time.Time
}

var (
	desktopTurnMemMu sync.Mutex
	desktopTurnMem   = map[string]*desktopTurnMemory{}
)

// desktopPublishIntentRe: the person asked for the post itself ("发到知乎",
// "发布到小红书"); that is the approval to press 发布 once the body is in.
// desktopPublishIntentRe: the same site-free publish-request test as the
// coach's (site names come from the site profiles).
var desktopPublishIntentRe = desktopPublishAskRe

func desktopTurnRawUserContent(request agentruntime.TurnRequest) string {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return strings.TrimSpace(input.RawUserContent)
	case *agentservice.ExecuteRequest:
		if input != nil {
			return strings.TrimSpace(input.RawUserContent)
		}
	}
	return ""
}

func desktopTurnMessage(request agentruntime.TurnRequest) (string, map[string]string) {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		// Host control-plane parsing reads the person's raw answer, not the
		// prompt wrapper that carries the pending question for the model.
		if answer := strings.TrimSpace(input.ResolvedUserContent); answer != "" {
			return answer, input.Message.Metadata
		}
		if raw := strings.TrimSpace(input.RawUserContent); raw != "" {
			return raw, input.Message.Metadata
		}
		return input.Message.Content, input.Message.Metadata
	case *agentservice.ExecuteRequest:
		if input != nil {
			if answer := strings.TrimSpace(input.ResolvedUserContent); answer != "" {
				return answer, input.Message.Metadata
			}
			if raw := strings.TrimSpace(input.RawUserContent); raw != "" {
				return raw, input.Message.Metadata
			}
			return input.Message.Content, input.Message.Metadata
		}
	}
	return "", nil
}

func desktopTurnMemKey(request agentruntime.TurnRequest, meta map[string]string) string {
	bot := strings.TrimSpace(meta["bot_id"])
	if bot == "" {
		return ""
	}
	return request.Scope.TenantID + "\x00" + request.Scope.UserID + "\x00" + bot
}

// desktopTurnPhase stamps the intake's plan-or-execute choice. A raw client
// phase is not used. bot_phase_button is the arrange/run control.
// bot_ask_id / bot_ask_run match one plan-phase question.
func desktopTurnPhase(request agentruntime.TurnRequest) string {
	_, meta := desktopTurnMessage(request)
	if meta != nil && strings.TrimSpace(meta["bot_phase_decided"]) == "1" {
		phase := strings.TrimSpace(meta["bot_phase"])
		if phase == "plan" || phase == "execute" {
			return phase
		}
	}
	bot := ""
	intake, askID, askRun := "", "", ""
	button := false
	if meta != nil {
		bot = meta["bot_id"]
		intake = meta["bot_intake_phase"]
		askID = meta["bot_ask_id"]
		askRun = meta["bot_ask_run"]
		button = meta["bot_phase_button"] == "1"
	}
	phase := desktopbot.ApplyTurnPhase(desktopbot.TurnPhaseInput{
		Button: button,
		Intake: intake,
		AskID:  askID,
		AskRun: askRun,
		Tenant: request.Scope.TenantID,
		User:   request.Scope.UserID,
		Bot:    bot,
	})
	if meta != nil {
		meta["bot_phase"] = phase
		meta["bot_phase_decided"] = "1"
	}
	return phase
}

// desktopPersonOwnText: the person's own words for this turn — the text
// they typed, or the option they picked from a card. It never falls back
// to the wrapper the host puts around the message, so a bot-authored or
// host-authored continuation cannot approve a publish.
func desktopPersonOwnText(request agentruntime.TurnRequest) string {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		if answer := strings.TrimSpace(input.ResolvedUserContent); answer != "" {
			return answer
		}
		return strings.TrimSpace(input.RawUserContent)
	case *agentservice.ExecuteRequest:
		if input != nil {
			if answer := strings.TrimSpace(input.ResolvedUserContent); answer != "" {
				return answer
			}
			return strings.TrimSpace(input.RawUserContent)
		}
	}
	return ""
}

// desktopPersonConfirmedPublish: the person said yes to the publish in
// their own words. A refusal or a status/result question approves nothing.
func desktopPersonConfirmedPublish(request agentruntime.TurnRequest) bool {
	text := desktopPersonOwnText(request)
	if text == "" {
		return false
	}
	if desktopPublishConfirmNegationRe.MatchString(text) {
		return false
	}
	if desktopPublishConfirmNonApprovalRe.MatchString(text) {
		return false
	}
	return desktopPublishConfirmPhraseRe.MatchString(text)
}

// desktopTurnPublishApproved: explicit "publish without asking", or the
// person's own request to post it, in this turn or earlier in the same bot
// conversation. The empty-body / title-only check still runs on every click.
func desktopTurnPublishApproved(request agentruntime.TurnRequest) bool {
	content, meta := desktopTurnMessage(request)
	approved := desktopPreapproveRe.MatchString(content) || desktopPublishIntentRe.MatchString(content)
	if !approved {
		// Also check the user's raw original words before bot_intake rewrote
		// them into ResolvedUserContent so paraphrasing never drops publish intent.
		if raw := desktopTurnRawUserContent(request); raw != "" && raw != content {
			approved = desktopPreapproveRe.MatchString(raw) || desktopPublishIntentRe.MatchString(raw)
		}
	}
	if !approved {
		// The person confirmed the publish in their own words (the card
		// option they picked). Only their own answer counts here.
		approved = desktopPersonConfirmedPublish(request)
	}
	// The restart sentence is not an ask. The original message, kept on
	// task_request, is. Without it a resumed posting task is refused.
	if !approved && meta != nil {
		if t := strings.TrimSpace(meta["task_request"]); t != "" {
			approved = desktopPreapproveRe.MatchString(t) || desktopPublishIntentRe.MatchString(t)
		}
	}
	// A run whose TaskSpec already parsed target publish sites from the
	// user's original request (e.g. a multi-site run continuing to site 2/3
	// after a takeover or restart) is already an approved publish task.
	if !approved && strings.TrimSpace(request.Scope.RunID) != "" {
		if desktopTaskSpecBase(request.Scope.RunID).namesASite() {
			approved = true
		}
	}
	key := desktopTurnMemKey(request, meta)
	if key == "" {
		return approved
	}
	now := time.Now()
	desktopTurnMemMu.Lock()
	defer desktopTurnMemMu.Unlock()
	mem := desktopTurnMem[key]
	if mem == nil {
		mem = &desktopTurnMemory{}
		desktopTurnMem[key] = mem
	}
	dataDir := desktopTurnDataDir(request)
	if approved {
		mem.approved, mem.approvedAt = true, now
		desktopSavePublishApproval(dataDir, key, now)
		return true
	}
	if mem.approved && now.Sub(mem.approvedAt) < desktopTurnMemoryTTL {
		return true
	}
	if at, ok := desktopLoadPublishApproval(dataDir, key, now); ok {
		mem.approved, mem.approvedAt = true, at
		return true
	}
	return false
}

// desktopIsPublishApprovedForScope reports whether the given bot/run already
// has an active publish approval (from TaskSpec, in-memory turn memory, or
// persisted approval state). Used by the ask_user guard to stop redundant
// "confirm publish?" interruptions once the user already ordered publishing.
func desktopIsPublishApprovedForScope(tenantID, userID, botID, runID string) bool {
	if strings.TrimSpace(runID) != "" && desktopTaskSpecBase(runID).namesASite() {
		return true
	}
	bot := strings.TrimSpace(botID)
	if bot == "" {
		return false
	}
	key := tenantID + "\x00" + userID + "\x00" + bot
	now := time.Now()
	desktopTurnMemMu.Lock()
	defer desktopTurnMemMu.Unlock()
	if mem := desktopTurnMem[key]; mem != nil && mem.approved && now.Sub(mem.approvedAt) < desktopTurnMemoryTTL {
		return true
	}
	if at, ok := desktopLoadPublishApproval("", key, now); ok {
		desktopTurnMem[key] = &desktopTurnMemory{approved: true, approvedAt: at}
		return true
	}
	return false
}

func desktopPublishApprovalPath(dataDir, key string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("MACLAW_SRV_DATA_DIR"))
	}
	if dir == "" && !testing.Testing() {
		dir = filepath.Join(os.TempDir(), "maclawsrv-desktop-state")
	}
	if dir == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, "desktop-publish-approvals", hex.EncodeToString(sum[:16])+".json")
}

func desktopSavePublishApproval(dataDir, key string, at time.Time) {
	path := desktopPublishApprovalPath(dataDir, key)
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(struct {
		ApprovedAt time.Time `json:"approved_at"`
	}{ApprovedAt: at})
	if err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o600)
}

func desktopLoadPublishApproval(dataDir, key string, now time.Time) (time.Time, bool) {
	path := desktopPublishApprovalPath(dataDir, key)
	if path == "" {
		return time.Time{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	var payload struct {
		ApprovedAt time.Time `json:"approved_at"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.ApprovedAt.IsZero() {
		return time.Time{}, false
	}
	if now.Sub(payload.ApprovedAt) >= desktopTurnMemoryTTL {
		_ = os.Remove(path)
		return time.Time{}, false
	}
	return payload.ApprovedAt, true
}
