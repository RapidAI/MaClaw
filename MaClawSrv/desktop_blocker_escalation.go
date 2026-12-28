package main

import (
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// desktopPersonBlockerRepeatThreshold is how often the same person blocker
// may show up in one run before the bot stops working on it and hands the
// desktop over. The first occurrence is a normal wall: the bot still gets its
// own try, and a person is only interrupted when the mechanical loop is
// proven to be stuck.
const desktopPersonBlockerRepeatThreshold = 2

// desktopBlockerNeedsPerson reports the failure classes that only a person
// can clear. The bot does not log in for the person, does not read their
// verification code, and cannot move a bot to a node that has a desktop.
//
// Payment is deliberately not here. The checkout gate
// (desktop_checkout_gate.go) owns the payment takeover, its episode and its
// grace window; a second path taking the same payment over would ask twice
// and break that grace.
func desktopBlockerNeedsPerson(class string) bool {
	switch strings.TrimSpace(class) {
	case "login_wall", "mfa", "desktop_unavailable":
		return true
	case "payment_confirm", "payment_authorization", "payment_canceled":
		return false
	}
	return false
}

// desktopPersonBlocker is the decision to hand a desktop to a person: the
// blocker is one a person has to clear, and this run either hit it again or
// already tried and failed to clear it by itself.
type desktopPersonBlocker struct {
	Class    string // the recorded failure class
	Kind     string // the person-readable blocker kind (login, computer)
	Hits     int    // how often the class showed up in this run
	Tried    bool   // the bot already tried to remove it by itself
	Detail   string // the concrete cause, in the receipt's own words
	Question string // what the person has to do
	Marker   string // the ask_user marker of that question
}

// desktopPersonEscalated remembers the runs that already handed the desktop
// over. One run asks once: the receipt of the same run may be recomposed
// later (a watcher recomputes it), and a second takeover ask for the same
// stuck step is noise, not help.
var desktopPersonEscalated sync.Map // run id -> struct{}

// desktopPersonBlockerAssess decides whether this run's blocker has to be
// handed to a person. It stays false on the first occurrence: the bot still
// gets its own try.
//
// The honest paths stay untouched: a turn that already asked the person (the
// ask is in the message metadata) is not asked again, and a run that got
// past the blocker (the desktop ran on after it) is not interrupted.
func desktopPersonBlockerAssess(runID string, fact desktopRunFact, class string, msg agentservice.Message) (desktopPersonBlocker, bool) {
	runID = strings.TrimSpace(runID)
	if runID == "" || !desktopBlockerNeedsPerson(class) {
		return desktopPersonBlocker{}, false
	}
	if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["ask_user_question"]) != "" {
		// The person was already asked in this turn. The takeover is open.
		return desktopPersonBlocker{}, false
	}
	if _, done := desktopPersonEscalated.Load(runID); done {
		return desktopPersonBlocker{}, false
	}
	hits := fact.hits[class]
	tried := fact.heals > 0
	if _, ok := desktopContinueTried.Load(runID); ok {
		// This run was started to remove a blocker, and it is the same one.
		tried = true
	}
	if hits < desktopPersonBlockerRepeatThreshold && !tried {
		return desktopPersonBlocker{}, false
	}
	if desktopPersonBlockerCleared(runID) {
		// The desktop ran on after the blocker: the person already cleared
		// it, or the run got past it. Nothing to hand over.
		return desktopPersonBlocker{}, false
	}
	kind, _ := desktopBlockerKind(class)
	pb := desktopPersonBlocker{Class: class, Kind: kind, Hits: hits, Tried: tried}
	pb.Detail = desktopPersonBlockerDetail(class, kind, runID)
	pb.Question = desktopPersonBlockerQuestion(kind)
	pb.Marker = agent.AskUserResultMarker(&agent.AskUserRequest{
		Question:  pb.Question,
		InputType: "text",
		Takeover:  true,
	})
	return pb, true
}

// desktopPersonBlockerCleared reports that this run's desktop got past the
// blocker: its last recorded step did not fail. A run without a desktop state
// cannot prove that, so it never counts as cleared.
func desktopPersonBlockerCleared(runID string) bool {
	st := desktopRunForID(runID)
	if st == nil {
		return false
	}
	st.mu.Lock()
	failed := st.lastFailed
	st.mu.Unlock()
	return !failed
}

// desktopPersonBlockerDetail names the concrete cause of the stuck step, in
// the receipt's own words. The receipt has to say what the person is taking
// over, not only that something went wrong.
func desktopPersonBlockerDetail(class, kind, runID string) string {
	switch kind {
	case "desktop_offline":
		return "这台远程桌面暂时连不上，反复出现"
	case "computer":
		if detail := desktopComputerBlockerDetail(desktopRunLastErr(runID)); detail != "" {
			return detail + "，反复出现"
		}
		return "这台 Bot 的电脑反复连不上桌面服务"
	case "login":
		if strings.TrimSpace(class) == "mfa" {
			return "验证码/二次验证这一关反复出现"
		}
		return "登录/验证这一关反复出现"
	}
	return "同一个卡点反复出现"
}

// desktopPersonBlockerQuestion says what the person has to do. A takeover is
// not a status update: the person reads one sentence and knows which step is
// theirs and what happens after it.
func desktopPersonBlockerQuestion(kind string) string {
	switch kind {
	case "login":
		return "同一个卡点反复出现，我自己试过也过不去，需要你接手。请点「人类接管」，在这个桌面的浏览器里完成登录或验证；做完点「交还给 MBot」，我从这一页接着做。"
	case "desktop_offline":
		return "这台远程桌面暂时连不上，我先停下来并定期复查，桌面恢复在线后会自动接着做。"
	case "computer":
		return "这台 Bot 的电脑反复连不上桌面服务，我换过做法还是不行，需要你接手。请点「人类接管」自己在这台电脑上把这一步做完；这台电脑实在起不来，就把它换到有桌面服务的节点，或改用云端电脑。"
	}
	return "这一步反复做不成，我自己修不掉，需要你接手。请点「人类接管」，在这个桌面上把这一步做完，然后点「交还给 MBot」，我接着往下做。"
}

// desktopEscalationAskMetadata is the structured ask the escalation leaves
// on the reply. It is the same shape the ask_user tool produces, so the
// client renders the takeover question and the takeover bit from metadata
// instead of guessing them out of the reply text.
func desktopEscalationAskMetadata(fin desktopRunFinish) map[string]string {
	question := strings.TrimSpace(fin.AskQuestion)
	if question == "" {
		return nil
	}
	out := map[string]string{
		"ask_user_question":   question,
		"ask_user_input_type": "text",
		"send_to_user":        question,
		"send_to_user_kind":   "ask",
	}
	if fin.AskTakeover {
		out["ask_user_takeover"] = "1"
	}
	return out
}

// desktopPersonBlockerScope resolves the account the takeover flags are keyed
// by. The reply path reads them with the desktop account of this instance,
// not with the ids of whoever called the API.
func desktopPersonBlockerScope(runID string, msg agentservice.Message) (agentruntime.Scope, bool) {
	runID = strings.TrimSpace(runID)
	scope := agentruntime.Scope{
		TenantID:   strings.TrimSpace(msg.TenantID),
		UserID:     strings.TrimSpace(msg.UserID),
		InstanceID: strings.TrimSpace(msg.InstanceID),
		RunID:      runID,
	}
	// The desktop runtime's own scope for this run is the account its own
	// takeover flags used, so it is the one the reply path reads back.
	if st := desktopRunForID(runID); st != nil {
		st.mu.Lock()
		runtimeScope := st.scope
		st.mu.Unlock()
		if strings.TrimSpace(runtimeScope.InstanceID) != "" {
			runtimeScope.RunID = runID
			scope = runtimeScope
		}
	}
	if scope.InstanceID == "" {
		return scope, false
	}
	scope = desktopOwner(scope)
	if scope.UserID == "" {
		return scope, false
	}
	return scope, true
}

// desktopPersonBlockerHandoff wires the takeover flags of this run. The run
// id is passed on purpose: a flag belongs to the run that asked for it, and
// the reply that carries it has to be that run's reply.
func desktopPersonBlockerHandoff(scope agentruntime.Scope, pb desktopPersonBlocker) {
	noteDesktopHandoffReason(scope.TenantID, scope.UserID, scope.InstanceID, pb.Class, scope.RunID)
	noteDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID, pb.Class, scope.RunID)
	noteDesktopResume(scope)
	desktopNoteRunBlocker(scope.RunID, pb.Class)
	desktopPersonEscalated.Store(scope.RunID, struct{}{})
}

// desktopPersonBlockerApplyAsk puts the takeover ask on the message metadata.
// This is the same channel the ask_user tool uses, so the client renders the
// takeover question and the takeover bit without a second mechanism. The
// marker is the source of both: the ask is one ask_user request.
func desktopPersonBlockerApplyAsk(msg *agentservice.Message, pb desktopPersonBlocker) {
	if msg == nil || msg.Metadata == nil {
		return
	}
	if strings.TrimSpace(msg.Metadata["ask_user_question"]) != "" {
		return
	}
	req, ok := agent.ParseAskUserResult(pb.Marker)
	if !ok || req == nil {
		return
	}
	msg.Metadata["ask_user_question"] = req.Question
	if inputType := strings.TrimSpace(req.InputType); inputType != "" {
		msg.Metadata["ask_user_input_type"] = inputType
	}
	if req.Takeover {
		msg.Metadata["ask_user_takeover"] = "1"
	}
}
