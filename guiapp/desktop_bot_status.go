package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// QueryDesktopBotTaskStatus asks Hub how this bot's recent runs are doing and
// returns the sentence to show. hint is the person's words about which task
// they mean. The desktop worker is not called.
func (a *App) QueryDesktopBotTaskStatus(botID, hint, lang string) (string, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return "", fmt.Errorf("bot id is required")
	}
	q := url.Values{}
	q.Set("q", strings.TrimSpace(hint))
	q.Set("lang", strings.TrimSpace(lang))
	var out struct {
		Text string `json:"text"`
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/tasks?" + q.Encode()
	if err := a.desktopBotCall(context.Background(), http.MethodGet, path, nil, &out, 20*time.Second); err != nil {
		return "", err
	}
	text := strings.TrimSpace(out.Text)
	if text == "" {
		return "", fmt.Errorf("没有查到任务状态")
	}
	return text, nil
}

// DesktopBotTaskItem is one row from Hub's task list. An empty run id is not
// a row the person can open; a posting reserve still arrives as status running.
type DesktopBotTaskItem struct {
	RunID  string `json:"run_id"`
	BotID  string `json:"bot_id"`
	Status string `json:"status"`
	Task   string `json:"task"`
}

// ListDesktopBotTasks reads this bot's recent runs. The window uses the list
// to see when this bot's desktop is free. The desktop worker is not called.
func (a *App) ListDesktopBotTasks(botID string) ([]DesktopBotTaskItem, error) {
	return a.listDesktopBotTasks(context.Background(), botID)
}

func (a *App) listDesktopBotTasks(ctx context.Context, botID string) ([]DesktopBotTaskItem, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out struct {
		Items []DesktopBotTaskItem `json:"items"`
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/tasks"
	if err := a.desktopBotCall(ctx, http.MethodGet, path, nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	if out.Items == nil {
		return []DesktopBotTaskItem{}, nil
	}
	return out.Items, nil
}

// CancelDesktopBotRun stops one admitted desktop run. The person said stop.
// The chat reading is not given a tool for this; the GUI calls Hub's cancel
// route with the run id it already has.
func (a *App) CancelDesktopBotRun(botID, runID string) error {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	if botID == "" || runID == "" {
		return fmt.Errorf("bot id and run id are required")
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/runs/" + url.PathEscape(runID) + "/cancel"
	return a.desktopBotCall(context.Background(), http.MethodPost, path, map[string]string{}, nil, 20*time.Second)
}

// CancelDesktopBotCommitment cancels a durable commitment that is waiting
// without an active run. Hub validates bot ownership and forwards the command
// to MaClawSrv's commitment authority.
func (a *App) CancelDesktopBotCommitment(botID, commitmentID string) error {
	return a.postDesktopBotCommitmentCommand(botID, commitmentID, "cancel", map[string]string{})
}

// CompleteDesktopBotCommitment confirms that a waiting or unverified durable
// commitment is already completed so it leaves the active task list cleanly.
func (a *App) CompleteDesktopBotCommitment(botID, commitmentID string) error {
	return a.postDesktopBotCommitmentCommand(botID, commitmentID, "complete", map[string]string{})
}

func (a *App) postDesktopBotCommitmentCommand(botID, commitmentID, action string, body any) error {
	botID = strings.TrimSpace(botID)
	commitmentID = strings.TrimSpace(commitmentID)
	action = strings.Trim(strings.TrimSpace(action), "/")
	if botID == "" || commitmentID == "" || action == "" {
		return fmt.Errorf("bot id, commitment id and action are required")
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/commitments/" + url.PathEscape(commitmentID) + "/" + action
	return a.desktopBotCall(context.Background(), http.MethodPost, path, body, nil, 20*time.Second)
}

// PauseDesktopBotCommitment holds the live execution attempt at the next safe
// step boundary. MaClawSrv owns the pause semantics; the GUI only forwards the
// person's command through Hub.
func (a *App) PauseDesktopBotCommitment(botID, commitmentID string) error {
	return a.postDesktopBotCommitmentCommand(botID, commitmentID, "pause", map[string]string{})
}

// ResumeDesktopBotCommitment releases the same paused run. It does not create
// a replacement execution attempt.
func (a *App) ResumeDesktopBotCommitment(botID, commitmentID string) error {
	return a.postDesktopBotCommitmentCommand(botID, commitmentID, "resume", map[string]string{})
}

var desktopTaskAnswerSeq uint64

// AnswerDesktopBotCommitment answers the durable open question shown on the
// task row. The answer is committed before any wakeup is fired. Each
// submission carries a unique message_id so answering two sequential prompts
// with the same wording (e.g. clicking "确认" or "我已完成这一步，请继续"
// twice across separate steps) gets its own recovery wakeup key even when
// Windows clock ticks share the same UnixNano timestamp.
func (a *App) AnswerDesktopBotCommitment(botID, commitmentID, answer string) error {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return fmt.Errorf("answer is required")
	}
	seq := atomic.AddUint64(&desktopTaskAnswerSeq, 1)
	messageID := fmt.Sprintf("task-answer-%d-%d", time.Now().UnixNano(), seq)
	return a.postDesktopBotCommitmentCommand(botID, commitmentID, "answers", map[string]string{
		"answer":     answer,
		"message_id": messageID,
	})
}

// ReprioritizeDesktopBotCommitment records the person's manual priority for
// queued or waiting work. Positive is more urgent, negative less urgent.
func (a *App) ReprioritizeDesktopBotCommitment(botID, commitmentID string, priority int) error {
	if priority < -100 || priority > 100 {
		return fmt.Errorf("priority must be between -100 and 100")
	}
	return a.postDesktopBotCommitmentCommand(botID, commitmentID, "reprioritize", map[string]any{"priority": priority})
}

// PullDesktopBotDeliveries pushes finished runs the GUI missed while it was
// offline. A run this process is still waiting on is left for that wait. The
// pull itself never acks: Hub's delivered mark means the frontend received
// the event and wrote the transcript, so the acknowledgement is sent by the
// frontend after that write. Until then the item remains pending on Hub.
func (a *App) PullDesktopBotDeliveries() error {
	if a == nil {
		return fmt.Errorf("AI assistant backend is unavailable")
	}
	var out struct {
		Items []desktopBotDelivery `json:"items"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/pending", nil, &out, 20*time.Second); err != nil {
		return err
	}
	owner := a.desktopBotAccountUserID()
	for _, item := range out.Items {
		botID := strings.TrimSpace(item.BotID)
		runID := strings.TrimSpace(item.RunID)
		if botID == "" || runID == "" {
			continue
		}
		if !claimDesktopRunShow(botID, runID) {
			continue
		}
		if !a.emitDesktopBotDelivery(owner, item) {
			forgetDesktopRunShown(botID, runID)
			continue
		}
		botlog.Write(botID, "gui.delivery_emit", nil, "run", runID, "status", strings.TrimSpace(item.Status))
	}
	return nil
}

// desktopDeliveryReemitAfter bounds the frontend confirmation window. It is
// deliberately short: a duplicate event is harmless because the transcript is
// keyed by run id/request id, while a lost event must not become a lost result.
var desktopDeliveryReemitAfter = 45 * time.Second

const desktopRunDeliveryMapMaxEntries = 256

// pruneDesktopRunDeliveryMapsLocked bounds the delivery replay caches. Caller
// holds activeDesktopRunsMu. Dropping an old marker only lets an evicted run
// be announced or acked again; it never drops a live one.
func pruneDesktopRunDeliveryMapsLocked() {
	for len(shownDesktopRuns) > desktopRunDeliveryMapMaxEntries {
		var oldestKey string
		var oldest time.Time
		first := true
		for key, at := range shownDesktopRuns {
			if first || at.Before(oldest) {
				oldestKey, oldest, first = key, at, false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(shownDesktopRuns, oldestKey)
	}
	for len(ackedDesktopRuns) > desktopRunDeliveryMapMaxEntries {
		removed := false
		for key := range ackedDesktopRuns {
			delete(ackedDesktopRuns, key)
			removed = true
			break
		}
		if !removed {
			break
		}
	}
	for len(shownDesktopDeliveryPayloads) > desktopRunDeliveryMapMaxEntries {
		removed := false
		for key := range shownDesktopDeliveryPayloads {
			if _, live := shownDesktopRuns[key]; live {
				continue
			}
			delete(shownDesktopDeliveryPayloads, key)
			removed = true
			break
		}
		if !removed {
			for key := range shownDesktopDeliveryPayloads {
				delete(shownDesktopDeliveryPayloads, key)
				break
			}
		}
	}
}

// claimDesktopRunShow reserves one run so concurrent pulls do not emit it at
// the same time. The reservation expires instead of becoming permanent: only
// a successful frontend ack retires the Hub delivery.
func claimDesktopRunShow(botID, runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	key := desktopRunKey(botID, runID)
	if _, ok := activeDesktopRuns[key]; ok {
		return false
	}
	if _, acked := ackedDesktopRuns[key]; acked {
		return false
	}
	if shown, ok := shownDesktopRuns[key]; ok && time.Since(shown) < desktopDeliveryReemitAfter {
		return false
	}
	shownDesktopRuns[key] = time.Now()
	pruneDesktopRunDeliveryMapsLocked()
	return true
}

func forgetDesktopRunShown(botID, runID string) {
	activeDesktopRunsMu.Lock()
	key := desktopRunKey(botID, runID)
	delete(shownDesktopRuns, key)
	delete(ackedDesktopRuns, key)
	activeDesktopRunsMu.Unlock()
}

func noteDesktopRunAcked(botID, runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	activeDesktopRunsMu.Lock()
	key := desktopRunKey(botID, runID)
	ackedDesktopRuns[key] = struct{}{}
	delete(shownDesktopRuns, key)
	delete(shownDesktopDeliveryPayloads, key)
	pruneDesktopRunDeliveryMapsLocked()
	activeDesktopRunsMu.Unlock()
}

func noteDesktopRunShown(botID, runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	activeDesktopRunsMu.Lock()
	shownDesktopRuns[desktopRunKey(botID, runID)] = time.Now()
	pruneDesktopRunDeliveryMapsLocked()
	activeDesktopRunsMu.Unlock()
}

// AckDesktopBotDelivery is the frontend confirmation that a run result has
// been written into the visible transcript. It is intentionally exported to
// the page: EventsEmit only means the backend queued an event, not that any
// listener received or persisted it.
func (a *App) AckDesktopBotDelivery(botID, runID string) error {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	if botID == "" || runID == "" {
		return fmt.Errorf("bot id and run id are required")
	}
	if !a.ackDesktopBotDelivery(botID, runID) {
		forgetDesktopRunShown(botID, runID)
		return fmt.Errorf("desktop result acknowledgement did not reach Hub")
	}
	noteDesktopRunShown(botID, runID)
	noteDesktopRunAcked(botID, runID)
	return nil
}

func (a *App) ackDesktopBotDelivery(botID, runID string) bool {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	if a == nil || botID == "" || runID == "" {
		return false
	}
	// A test that replaces the whole relay never opened a Hub run to ack.
	// Skipping here keeps that test off the network. A test of the pull loop
	// sets the exchange override and still records the ack.
	if desktopBotRelayOverride != nil && desktopBotExchangeOverride == nil {
		return false
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/runs/" + url.PathEscape(runID) + "/ack"
	if err := a.desktopBotCall(context.Background(), http.MethodPost, path, nil, nil, 15*time.Second); err != nil {
		botlog.Write(botID, "gui.delivery_ack_failed", err, "run", runID)
		return false
	}
	botlog.Write(botID, "gui.delivery_ack", nil, "run", runID)
	return true
}

type desktopBotDelivery struct {
	BotID  string `json:"bot_id"`
	RunID  string `json:"run_id"`
	Task   string `json:"task"`
	Status string `json:"status"`
	Phase  string `json:"phase"`
	// ClientMessageID is the original turn key chosen before admission. It is
	// the only stable correlation a restarted GUI can have before it learns
	// the run id.
	ClientMessageID string `json:"client_message_id"`
	Session         string `json:"session"`
	// Continuation is Hub's mark that Task holds control text (a hand-back
	// or resume instruction), not the person's request.
	Continuation bool `json:"continuation"`
	// ControlInput is Hub's mark that Task holds a machine-injected engine
	// instruction (the long-job outcome brief and its siblings): it must
	// never be quoted as the person's request either.
	ControlInput bool `json:"control_input"`
	Reply        struct {
		Text               string `json:"text"`
		SendToUser         string `json:"send_to_user"`
		NovncURL           string `json:"novnc_url"`
		Handoff            bool   `json:"handoff"`
		AttentionReason    string `json:"attention_reason"`
		AskUserInputType   string `json:"ask_user_input_type"`
		AskUserSecretName  string `json:"ask_user_secret_name"`
		AskUserQuestion    string `json:"ask_user_question"`
		AskUserOptionsJSON string `json:"ask_user_options_json"`
		// AskUserTakeover is the structured mark that this turn needs a human
		// on the desktop. The client trusts it; the reply text is a fallback.
		AskUserTakeover bool              `json:"ask_user_takeover"`
		Images          []DesktopBotImage `json:"images"`
		Files           []DesktopBotFile  `json:"files"`
		TaskOutcome     string            `json:"task_outcome"`
	} `json:"reply"`
	Error string `json:"error"`
}

func (a *App) emitDesktopBotDelivery(owner string, item desktopBotDelivery) bool {
	if a == nil {
		return false
	}
	botID := strings.TrimSpace(item.BotID)
	owner = strings.TrimSpace(owner)
	if owner == "" {
		owner = "local"
	}
	cacheKey := ""
	if botID != "" && strings.TrimSpace(item.RunID) != "" {
		cacheKey = desktopRunKey(botID, item.RunID)
	}
	fingerprint := ""
	if cacheKey != "" {
		fingerprint = desktopDeliveryFingerprint(owner, item)
		activeDesktopRunsMu.Lock()
		cached := shownDesktopDeliveryPayloads[cacheKey]
		activeDesktopRunsMu.Unlock()
		if cached.Payload != "" && cached.Fingerprint == fingerprint {
			if desktopBotReportSink != nil {
				desktopBotReportSink(cached.Payload)
			}
			a.emitEvent("desktop-bot-report", cached.Payload)
			return true
		}
	}
	failed := item.Status == "failed" || item.Status == "cancelled"
	visible := desktopbot.Visible(desktopbot.Turn{
		Prose:      item.Reply.Text,
		SendToUser: item.Reply.SendToUser,
		Error:      item.Error,
	})
	if len(item.Reply.Files) > 0 {
		a.multiBot().recordDeliveryArtifacts(botID, strings.TrimSpace(item.RunID), item.Reply.Files)
	}
	shots, local, ids := landDesktopBotMedia(botID, item.Reply.Images, item.Reply.Files)
	payload := map[string]any{
		"request_id":      "desktop-bot-deliver-" + strings.TrimSpace(item.RunID),
		"session_key":     desktopBotLocalSessionKey(owner, botID),
		"bot_id":          botID,
		"owner_id":        owner,
		"run_id":          strings.TrimSpace(item.RunID),
		"delivery_report": true,
		"status":          strings.TrimSpace(item.Status),
	}
	if clientMessageID := strings.TrimSpace(item.ClientMessageID); clientMessageID != "" {
		payload["client_message_id"] = clientMessageID
	}
	if session := strings.TrimSpace(item.Session); session != "" {
		payload["conversation"] = session
	}
	// The run's own request travels with its result. A delivery arrives out of
	// band — a run started elsewhere, or one this window missed — so without
	// it the result would read as the answer to whatever was said last. A
	// continuation's task is the control instruction, not that request.
	if task := strings.TrimSpace(item.Task); task != "" && !item.Continuation && !item.ControlInput && !desktopbot.HasCommandText(task) {
		payload["task"] = task
	}
	// send_to_user is the only sentence. Assistant prose stays off the event.
	// A real transport error stays on error.
	if visible.Bubble && !visible.Failed {
		payload["send_to_user"] = localizeDesktopPaths(visible.Sentence, append(append([]string{}, shots...), local...))
	}
	if len(shots) > 0 {
		payload["desktop_shot_paths"] = shots
	}
	if len(local) > 0 {
		payload["local_file_paths"] = local
	}
	if failed {
		errText := strings.TrimSpace(item.Error)
		if errText != "" && !desktopbot.Filler(errText) && !(item.Status == "cancelled" && desktopbot.IsCancellationText(errText)) {
			payload["error"] = errText
		}
	}
	if len(ids) > 0 {
		payload["desktop_attachment_ids"] = ids
	}
	if o := desktopTaskOutcomeOf(item.Reply.TaskOutcome); o != "" {
		payload["task_outcome"] = o
	}
	switch strings.TrimSpace(item.Phase) {
	case "plan", "execute":
		payload["phase"] = strings.TrimSpace(item.Phase)
	}
	if item.Reply.Handoff || strings.TrimSpace(item.Reply.AttentionReason) != "" {
		payload["desktop_handoff_url"] = a.absoluteHubPath(item.Reply.NovncURL)
		payload["desktop_user_control"] = item.Reply.Handoff
		payload["attention_reason"] = strings.TrimSpace(item.Reply.AttentionReason)
	}
	// The takeover bit is MaClawSrv's structured "a human has to take over
	// the desktop" mark. It travels on its own: the client trusts this bit,
	// and the reply wording stays a fallback for an older server.
	if item.Reply.AskUserTakeover {
		payload["desktop_ask_user_takeover"] = true
	}
	question := strings.TrimSpace(item.Reply.AskUserQuestion)
	options := strings.TrimSpace(item.Reply.AskUserOptionsJSON)
	if question != "" || strings.TrimSpace(item.Reply.AskUserSecretName) != "" || desktopAskHasOptions(options) {
		payload["ask_user_input_type"] = strings.TrimSpace(item.Reply.AskUserInputType)
		payload["ask_user_secret_name"] = strings.TrimSpace(item.Reply.AskUserSecretName)
		payload["ask_user_question"] = question
		payload["ask_user_options_json"] = options
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	if cacheKey != "" {
		activeDesktopRunsMu.Lock()
		shownDesktopDeliveryPayloads[cacheKey] = shownDesktopDeliveryPayload{Fingerprint: fingerprint, Payload: string(raw)}
		pruneDesktopRunDeliveryMapsLocked()
		activeDesktopRunsMu.Unlock()
	}
	if desktopBotReportSink != nil {
		desktopBotReportSink(string(raw))
	}
	a.emitEvent("desktop-bot-report", string(raw))
	return true
}

// DesktopBotActiveRun is one ongoing run for the 任务 tab. Source "server" is
// a run MaClawSrv still marks running that Hub does not follow; Stale marks
// one whose process is probably gone. Status "queued" has no run id yet.
type DesktopBotActiveRun struct {
	RunID          string `json:"run_id"`
	BotID          string `json:"bot_id"`
	Source         string `json:"source"`
	Status         string `json:"status"`
	Task           string `json:"task"`
	Step           string `json:"step"`
	NextStep       string `json:"next_step"`
	Phase          string `json:"phase"`
	WaitingForUser bool   `json:"waiting_for_user"`
	Stale          bool   `json:"stale"`
	StartedAt      string `json:"started_at"`
	// Paused is set by a Hub that supports pause while the run is held at
	// a step boundary; older Hubs never send it.
	Paused         bool   `json:"paused,omitempty"`
	PauseExpiresAt string `json:"pause_expires_at,omitempty"`

	// Commitment fields are Hub's read-only projection of MaClawSrv's durable
	// task state. The GUI may render them, but it does not become the owner of
	// task state or recovery semantics.
	CommitmentID              string `json:"commitment_id,omitempty"`
	CommitmentStatus          string `json:"commitment_status,omitempty"`
	CommitmentWaitReason      string `json:"commitment_wait_reason,omitempty"`
	CommitmentExecutionHealth string `json:"commitment_execution_health,omitempty"`
	CommitmentPriority        int    `json:"commitment_priority,omitempty"`
	CommitmentProgressSummary string `json:"commitment_progress_summary,omitempty"`
	CommitmentNextAction      string `json:"commitment_next_action,omitempty"`
	CommitmentOpenQuestion    string `json:"commitment_open_question,omitempty"`
	CommitmentBlocker         string `json:"commitment_blocker,omitempty"`
	// CommitmentPendingAsk is the question the task waits on, with the choices
	// the bot offered. The task list shows them next to the task, so a person
	// who missed the question in the chat can still answer it.
	CommitmentPendingAsk *DesktopBotPendingAsk `json:"commitment_pending_ask,omitempty"`
}

// DesktopBotPendingAsk is one question a task waits on, with the options the
// bot offered for it.
type DesktopBotPendingAsk struct {
	Question       string   `json:"question,omitempty"`
	InputType      string   `json:"input_type,omitempty"`
	Options        []string `json:"options,omitempty"`
	HandoffAnswers bool     `json:"handoff_answers,omitempty"`
	// Requirement / DefaultAnswer / AskedAt / DefaultApplyAt describe how the
	// duty waits: required, or defaultable with a safe option the host applies
	// once DefaultApplyAt passes without a reply. Hub sends RFC3339 strings
	// (or omits the times), matching StartedAt above, so the task list can
	// render the default badge and countdown.
	Requirement    string `json:"requirement,omitempty"`
	DefaultAnswer  string `json:"default_answer,omitempty"`
	AskedAt        string `json:"asked_at,omitempty"`
	DefaultApplyAt string `json:"default_apply_at,omitempty"`
}

// ListDesktopBotActiveRuns reads this bot's ongoing runs from Hub.
func (a *App) ListDesktopBotActiveRuns(botID string) ([]DesktopBotActiveRun, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out struct {
		Items []DesktopBotActiveRun `json:"items"`
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/runs/active"
	if err := a.desktopBotCall(context.Background(), http.MethodGet, path, nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	if out.Items == nil {
		return []DesktopBotActiveRun{}, nil
	}
	return out.Items, nil
}

// CancelDesktopBotQueueItem removes one message Hub has accepted but not yet
// started. It is separate from ArmDesktopBotAdmitCancel: that one covers an
// admission still being posted, while this one covers the durable per-bot queue.
func (a *App) CancelDesktopBotQueueItem(botID, clientMessageID string) error {
	botID = strings.TrimSpace(botID)
	clientMessageID = strings.TrimSpace(clientMessageID)
	if botID == "" || clientMessageID == "" {
		return fmt.Errorf("bot id and client message id are required")
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/queue/" + url.PathEscape(clientMessageID)
	return a.desktopBotCall(context.Background(), http.MethodDelete, path, nil, nil, 20*time.Second)
}
