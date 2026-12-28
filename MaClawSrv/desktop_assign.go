package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// desktopAssignmentsOn: MACLAW_ASSIGNMENTS=off hides the assignment tools.
func desktopAssignmentsOn() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_ASSIGNMENTS"))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

func desktopAssignmentToolHint() string {
	if !desktopAssignmentsOn() {
		return ""
	}
	return " action=report with state (progress, completed, blocked, failed, waiting_human), message, reply_to=<assignment id> is how a teammate reports; with expects_reply=true end the turn after it. action=list_assignments shows who is doing what. The main bot (or the named reviewer) checks a result and calls action=accept_result or action=return_result with assignment_id and note. If a site asks the person to sign in, report state=needs_login and stop; never type a password." + desktopSayHint()
}

// desktopRemoteAssign is set by tests; production posts to Hub.
var desktopRemoteAssign func(ctx context.Context, path string, body map[string]any) (map[string]any, error)

func desktopAssignmentAction(ctx context.Context, request agentruntime.TurnRequest, action string, args map[string]any) (string, error) {
	if !desktopAssignmentsOn() {
		return "", fmt.Errorf("%s is turned off on this server", action)
	}
	inst, ok := turnInstance(request)
	if !ok {
		return "", fmt.Errorf("%s: this run has no bot instance", action)
	}
	user := strings.TrimSpace(inst.Metadata["hub_user_id"])
	if user == "" {
		return "", fmt.Errorf("%s: this bot is not a Hub bot", action)
	}
	body := map[string]any{
		"tenant_id":   strings.TrimSpace(inst.Metadata["hub_tenant_id"]),
		"user_id":     user,
		"instance_id": inst.ID,
	}
	path := "/api/v1/desktop-services/assignments"
	if action != "list_assignments" {
		id := strings.TrimSpace(desktopArg(args, "assignment_id"))
		if id == "" {
			return "", fmt.Errorf("%s needs assignment_id (see action=list_assignments)", action)
		}
		path = "/api/v1/desktop-services/assignment-review"
		body["assignment_id"] = id
		body["verdict"] = map[string]string{"accept_result": "accepted", "return_result": "returned"}[action]
		body["note"] = strings.TrimSpace(firstNonEmptyString(desktopArg(args, "note"), desktopArg(args, "message")))
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out map[string]any
	var err error
	if desktopRemoteAssign != nil {
		out, err = desktopRemoteAssign(cctx, path, body)
	} else if client := desktopHubClientFromEnv(); client != nil {
		out = map[string]any{}
		err = client.post(cctx, path, body, &out)
	} else {
		err = fmt.Errorf("Hub is not configured on this server")
	}
	if err != nil {
		return "", fmt.Errorf("%s failed: %v", action, err)
	}
	if action == "list_assignments" {
		items, _ := out["items"].([]any)
		if len(items) == 0 {
			return "No assignments.", nil
		}
		var sb strings.Builder
		for i, it := range items {
			if i >= 20 {
				break
			}
			m, _ := it.(map[string]any)
			task := []rune(fmt.Sprint(m["task"]))
			if len(task) > 80 {
				task = task[:80]
			}
			fmt.Fprintf(&sb, "ASSIGNMENT id=%v to=%v state=%v", m["id"], m["target_bot"], m["state"])
			if q, _ := m["open_question"].(string); q != "" {
				fmt.Fprintf(&sb, " open_question=%s", q)
			}
			if r, _ := m["reviewer"].(string); r != "" {
				fmt.Fprintf(&sb, " reviewer=%s", r)
			}
			fmt.Fprintf(&sb, " task=%q\n", string(task))
		}
		return strings.TrimSpace(sb.String()), nil
	}
	raw, _ := json.Marshal(map[string]any{"id": out["id"], "state": out["state"]})
	return "REVIEWED " + string(raw), nil
}

func desktopSayOn() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_BOT_SAY"))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

func desktopSayHint() string {
	if !desktopSayOn() {
		return ""
	}
	return " action=say with message (and room for a group room) speaks to the person directly, in your own voice as yourself (first person, like a colleague talking, not a relay or a system notice); say only what is new to them (Hub refuses a repeat of what another bot already said). Only a router speaks: when you are working an assignment another bot gave you, never say; report to that bot instead. One say per run: put the result in that one message. A later say in the same run is refused unless it carries update=true for information the person has not had yet. Live progress (what you are doing now, step counts, \"正在…\") is shown in the person's status line automatically and is never a say: say only a stage result they can use, a changed plan, a blocker or a decision you need from them, or a failure; the final result is your final reply."
}

// desktopSayProgressOnly reports a say that only narrates what the run is
// doing ("正在整理表格", "I'm now opening the site"). Live progress belongs
// in the status line, not the chat (Daniel 11-12, rule 2). A line carrying a
// result (a number, link, file, a question or a decision) is not progress.
func desktopSayProgressOnly(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || utf8.RuneCountInString(t) > 80 {
		return false
	}
	lower := strings.ToLower(t)
	progress := false
	for _, head := range []string{"正在", "我正在", "我现在去", "我先去", "现在开始", "开始处理", "继续处理", "还在处理", "处理中", "进行中", "i'm now ", "i am now ", "now working on", "working on it", "still working", "starting to "} {
		if strings.HasPrefix(lower, head) {
			progress = true
			break
		}
	}
	if !progress {
		return false
	}
	if strings.ContainsAny(t, "?？0123456789%") || strings.Contains(lower, "http") || strings.Contains(t, "/") || strings.Contains(t, "需要你") || strings.Contains(t, "失败") || strings.Contains(t, "卡住") {
		return false
	}
	return true
}

// canonicalSayRoom drops the decorations models copy off the wake line
// ("room=room_xxx。", "room:room_xxx", brackets). It does not invent an id.
func canonicalSayRoom(room string) string {
	room = strings.TrimSpace(room)
	room = strings.TrimPrefix(room, "room:")
	room = strings.TrimPrefix(room, "room=")
	return strings.Trim(strings.TrimSpace(room), "。．.，,；;、\"'「」[]")
}

var (
	desktopSayConfirmAskRe = regexp.MustCompile(`(?i)要你点一下|点一下[「「"']?(?:同意|确认|批准)|點一下[「「"']?(?:同意|確認|批准)|同意的话我就|确认的话我就|同意吗[？?]|确认吗[？?]|同意嗎[？?]|確認嗎[？?]|现在推吗[？?]|可以推吗[？?]|现在改吗[？?]|要不要现在|需要你确认|需要你同意|请确认是否|是否同意|是否确认|\bplease\s+confirm\b|\bclick\s+(?:approve|confirm)\b`)
	desktopSayExternalAuthRe = regexp.MustCompile(`(?i)设备授权|确认授权|授权页面|/login/device|/oauth/device|浏览器里完成|桌面.*完成登录`)
	desktopSayPastDoneRe = regexp.MustCompile(`不需要你|不用你|无需你|已经确认|已确认|已经同意|已同意|刚确认|刚同意`)
)

func desktopSayIsConfirmationAsk(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || desktopSayExternalAuthRe.MatchString(t) {
		return false
	}
	if !desktopSayConfirmAskRe.MatchString(t) {
		return false
	}
	// Do not false-positive on past-tense/negated statements that are not asking a question.
	if desktopSayPastDoneRe.MatchString(t) && !strings.ContainsAny(t, "?？") {
		return false
	}
	return true
}

func desktopSay(ctx context.Context, request agentruntime.TurnRequest, args map[string]any) (string, error) {
	if !desktopSayOn() {
		return "", fmt.Errorf("say is turned off on this server")
	}
	text := strings.TrimSpace(firstNonEmptyString(desktopArg(args, "message"), desktopArg(args, "text")))
	if text == "" {
		return "", fmt.Errorf("say needs message")
	}
	// Asking the person for confirmation/approval via desktop action=say leaves
	// the run spinning and shows no clickable confirm buttons (often folded into
	// a live-process chip). Force the model to call ask_user instead (DM only;
	// group rooms do not support ask_user buttons).
	if canonicalSayRoom(desktopArg(args, "room")) == "" && !desktopRoomWake(request) && desktopSayIsConfirmationAsk(text) {
		return "NOT SENT use_ask_user: do not ask the person for confirmation or approval via desktop action=say (it does not pause the run or show confirm buttons). Call ask_user with clear options instead so the person gets clickable confirm buttons.", nil
	}
	claimed := desktopArg(args, "kind")
	kind := desktopMessageKind(claimed, false, claimed == desktopMsgNeedsUser)
	if kind == desktopMsgProcess {
		desktopRecordProcess(strings.TrimSpace(request.Scope.RunID), text)
	}
	if kind != desktopMsgProcess {
		// The host's own checks run before the text reaches the person: the
		// silent token is a machine word, the model's notes about the host's
		// machinery are not a message, and a wrong account of the cause is
		// the host's sentence instead of the model's.
		text = desktopGuardDeliveryText(request.Scope.RunID, text)
		if text == "" {
			return "NOT SENT nothing_to_say: that was the machine's own words, not a message the person can read. Say something the person can read, or end the turn.", nil
		}
	}
	inst, ok := turnInstance(request)
	if !ok {
		return "", fmt.Errorf("say: this run has no bot instance")
	}
	user := strings.TrimSpace(inst.Metadata["hub_user_id"])
	if user == "" {
		return "", fmt.Errorf("say: this bot is not a Hub bot")
	}
	runKey := inst.ID + "|" + firstNonEmptyString(strings.TrimSpace(request.Scope.RunID), strings.TrimSpace(request.Scope.SessionID))
	room := canonicalSayRoom(desktopArg(args, "room"))
	// This turn already names one room. A copied argument (a display name,
	// a trailing period, a different id) must not send the reply elsewhere
	// or make Hub reject it. An empty pinned id still uses the argument:
	// that wake named more than one room, and this call has to choose.
	if desktopRoomWake(request) {
		if pinned := strings.TrimSpace(desktopMessageMeta(request)["bot_room_id"]); pinned != "" {
			room = pinned
		}
	}
	if desktopRoomWake(request) && room == "" {
		return "NOT SENT room_required: the person is waiting in the group room. Call action=say again with room set to the room id and message set to your reply. An empty room is not shown in the group.", nil
	}
	// Hub only refuses near-identical text, so a reworded repeat of the same
	// result got through (seen live: one assignment, three says). The run is
	// the assignment's unit of work: it gets one say, plus one marked update.
	update := strings.EqualFold(strings.TrimSpace(desktopArg(args, "update")), "true")
	if !desktopSayRuns.allow(runKey+"|"+room, update, time.Now()) {
		return "SKIPPED already_said_this_run: you already told the person in this run. Do not say it again; only call say with update=true if there is information they have not had yet.", nil
	}
	body := map[string]any{
		"tenant_id":    strings.TrimSpace(inst.Metadata["hub_tenant_id"]),
		"user_id":      user,
		"instance_id":  inst.ID,
		"room":         room,
		"text":         text,
		"message_kind": kind,
		"key":          desktopMessageKey(runKey, "say", room, text),
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out map[string]any
	var err error
	if desktopRemoteAssign != nil {
		out, err = desktopRemoteAssign(cctx, "/api/v1/desktop-services/say", body)
	} else if client := desktopHubClientFromEnv(); client != nil {
		out = map[string]any{}
		err = client.post(cctx, "/api/v1/desktop-services/say", body, &out)
	} else {
		err = fmt.Errorf("Hub is not configured on this server")
	}
	noteRoom := room != ""
	if err != nil && strings.Contains(err.Error(), "WORKER_SAY") {
		// This run works an assignment for a router bot; only the router
		// speaks to the person.
		desktopSayRuns.undo(runKey+"|"+room, time.Now())
		return "NOT SENT worker_say: you are working an assignment, so you do not speak to the person. Put this in action=report (state=completed, blocked or waiting_human, reply_to=<assignment id>); the bot that gave you the work tells the person. " + err.Error(), nil
	}
	if err != nil {
		if !strings.Contains(err.Error(), "ALREADY_SAID") && !strings.Contains(err.Error(), "409") {
			// Nothing reached the person; the run may try again.
			desktopSayRuns.undo(runKey+"|"+room, time.Now())
		}
		if strings.Contains(err.Error(), "ALREADY_SAID") || strings.Contains(err.Error(), "409") {
			if noteRoom {
				desktopNoteRoomSaid(request.Scope.RunID)
			}
			return "SKIPPED already_said: another bot already told the person this. Stay silent on it.", nil
		}
		return "", fmt.Errorf("say failed: %v", err)
	}
	if noteRoom {
		desktopNoteRoomSaid(request.Scope.RunID)
	}
	if dup, _ := out["duplicate"].(bool); dup {
		return "SKIPPED duplicate: you already said this.", nil
	}
	if list, ok := out["answered_by"].([]any); ok && len(list) > 0 {
		names := make([]string, 0, len(list))
		for _, x := range list {
			names = append(names, fmt.Sprint(x))
		}
		return "SAID already_answered_by=" + strings.Join(names, ",") + ": others had already replied in this room; do not add more unless it is new.", nil
	}
	return desktopSaidResult(text), nil
}

// desktopRoomSaidRuns records a run whose action=say reached a group room.
// The outcome gate reads it so a prose ending cannot close the turn first.
var desktopRoomSaidRuns sync.Map

func desktopNoteRoomSaid(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	desktopRoomSaidRuns.Store(runID, struct{}{})
}

func desktopRoomSayMissing(runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	_, ok := desktopRoomSaidRuns.Load(runID)
	return !ok
}

// desktopRoomFinishBlocked refuses action=finish until the room has a say.
// The finish sentence is not posted to the group transcript.
func desktopRoomFinishBlocked(request agentruntime.TurnRequest) (string, bool) {
	if !desktopRoomWake(request) || !desktopRoomSayMissing(strings.TrimSpace(request.Scope.RunID)) {
		return "", false
	}
	return "NOT SENT room_say: the group room still has no reply from you. Call action=say before finish. room is the room id, message is your reply. finish text is not shown in the room.", true
}

// desktopSaidResult echoes what reached the person. A bare "SAID" left the
// run's outcome check without evidence of the sentence (seen live: "the tool
// only shows SAID", so a finished say task kept running for many minutes).
func desktopSaidResult(text string) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) > 600 {
		r = append(r[:600], '…')
	}
	return "SAID to the person: \u201c" + string(r) + "\u201d"
}

// desktopSayRunGate counts says per run and room.
type desktopSayRunGate struct {
	mu   sync.Mutex
	runs map[string]desktopSayRunCount
}

type desktopSayRunCount struct {
	n    int
	seen time.Time
}

const (
	desktopSayRunMax = 2 // first say, plus one update=true
	desktopSayRunTTL = 6 * time.Hour
)

var desktopSayRuns = &desktopSayRunGate{runs: map[string]desktopSayRunCount{}}

func (g *desktopSayRunGate) allow(key string, update bool, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, v := range g.runs {
		if now.Sub(v.seen) > desktopSayRunTTL {
			delete(g.runs, k)
		}
	}
	c := g.runs[key]
	if c.n >= 1 && (!update || c.n >= desktopSayRunMax) {
		return false
	}
	g.runs[key] = desktopSayRunCount{n: c.n + 1, seen: now}
	return true
}

func (g *desktopSayRunGate) undo(key string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.runs[key]; ok && c.n > 0 {
		g.runs[key] = desktopSayRunCount{n: c.n - 1, seen: now}
	}
}
