package agentservice

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

const (
	sessionMetaPendingAskUser                = "pending_ask_user"
	sessionMetaPendingAskUserQuestion        = "pending_ask_user_question"
	sessionMetaPendingAskUserContext         = "pending_ask_user_context"
	sessionMetaPendingAskUserInputType       = "pending_ask_user_input_type"
	sessionMetaPendingAskUserSecretName      = "pending_ask_user_secret_name"
	sessionMetaPendingAskUserOptions         = "pending_ask_user_options_json"
	sessionMetaPendingRouteClarification     = "pending_route_clarification"
	sessionMetaPendingRouteClarificationJSON = "pending_route_candidates_json"

	sessionMetaPendingAskUserRequirement    = "pending_ask_user_requirement"
	sessionMetaPendingAskUserDefaultAnswer  = "pending_ask_user_default_answer"
	sessionMetaPendingAskUserAskedAt        = "pending_ask_user_asked_at"
	sessionMetaPendingAskUserDefaultApplyAt = "pending_ask_user_default_apply_at"
)

// sessionMetaPendingAskUserHandoffAnswers marks a pending handoff ask whose
// answer set is known: the person did the step on the computer, or the step
// is not theirs to do. The chat keeps such an ask free text (the phone renders
// it as a takeover card), so the task list is where the choices belong.
const sessionMetaPendingAskUserHandoffAnswers = "pending_ask_user_handoff_answers"

func buildEffectiveUserContent(sess Session, raw string) (string, *agent.AskUserRequest, string) {
	if sess.Metadata == nil || sess.Metadata[sessionMetaPendingAskUser] != "true" {
		return raw, nil, raw
	}
	question := strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserQuestion])
	inputType := strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserInputType])
	options := parsePendingAskUserOptions(sess.Metadata[sessionMetaPendingAskUserOptions])
	answer := resolveAskUserAnswer(raw, options)
	req := &agent.AskUserRequest{Question: question, Context: strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserContext]), InputType: inputType, Options: options}
	text := agent.FormatPendingAskUserAnswerHint(question, answer, "")
	if strings.TrimSpace(sess.Metadata[sessionMetaPendingRouteClarification]) == "1" {
		if clarification := routeClarificationAnswerInstruction(sess.Metadata[sessionMetaPendingRouteClarificationJSON]); clarification != "" {
			text += "\n\n" + clarification
		}
	}
	if strings.Contains(question, "登录状态会留在这个浏览器里") {
		text += "\nContinue the original task in that same browser. If this site opens a window, continue there; the website login stays in this browser. Do not open another site, profile, or browser."
	}
	return text, req, answer
}

func parsePendingAskUserOptions(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// pendingAskOfSession reads the question a session is parked on.
//
// The session keeps the question and the choices the bot offered while it
// waits, and nowhere else does that choice list survive: a run that ends
// with a question has already finished, so the session metadata is the only
// place the options still live. A task list that wants to offer the same
// buttons reads them from here.
//
// A session that is not waiting has no pending question, and one whose
// question and options are both empty is not an answerable wait either.
func pendingAskOfSession(sess Session) *SessionPendingAsk {
	if sess.Metadata == nil || sess.Metadata[sessionMetaPendingAskUser] != "true" {
		return nil
	}
	ask := &SessionPendingAsk{
		Question:       strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserQuestion]),
		InputType:      strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserInputType]),
		SecretName:     strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserSecretName]),
		Options:        parsePendingAskUserOptions(sess.Metadata[sessionMetaPendingAskUserOptions]),
		HandoffAnswers: strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserHandoffAnswers]) == "1",
		Requirement:    strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserRequirement]),
		DefaultAnswer:  strings.TrimSpace(sess.Metadata[sessionMetaPendingAskUserDefaultAnswer]),
		AskedAt:        parsePendingAskTime(sess.Metadata[sessionMetaPendingAskUserAskedAt]),
		DefaultApplyAt: parsePendingAskTime(sess.Metadata[sessionMetaPendingAskUserDefaultApplyAt]),
	}
	if ask.Question == "" && len(ask.Options) == 0 {
		return nil
	}
	return ask
}

func resolveAskUserAnswer(raw string, options []string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(options) == 0 {
		return raw
	}
	if mapped := mapAskUserChoiceTokens(trimmed, options); mapped != "" {
		return mapped
	}
	for idx, option := range options {
		if trimmed == option || trimmed == fmt.Sprintf("%d", idx+1) {
			return option
		}
	}
	return raw
}

// mapAskUserChoiceTokens turns "A", "B；C", or "1;2" into the option labels.
func mapAskUserChoiceTokens(raw string, options []string) string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case '；', ';', '、', ',', '|':
			return true
		default:
			return false
		}
	})
	if len(parts) == 0 {
		return ""
	}
	mapped := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		label := ""
		upper := strings.ToUpper(token)
		if len(upper) == 1 && upper[0] >= 'A' && upper[0] <= 'Z' {
			idx := int(upper[0] - 'A')
			if idx < len(options) {
				label = strings.TrimSpace(options[idx])
			}
		}
		if label == "" {
			for idx, option := range options {
				if token == option || token == fmt.Sprintf("%d", idx+1) {
					label = strings.TrimSpace(option)
					break
				}
			}
		}
		if label == "" || seen[label] {
			continue
		}
		seen[label] = true
		mapped = append(mapped, label)
	}
	if len(mapped) == 0 || len(mapped) < len(parts) {
		// Partial map means free text mixed in — keep the raw reply.
		if len(mapped) != len(parts) {
			return ""
		}
	}
	return agent.FormatAskUserSelectedReply(mapped)
}

func clearPendingAskUserMetadata(metadata map[string]string) map[string]string {
	if len(metadata) == 0 {
		return metadata
	}
	next := cloneMap(metadata)
	delete(next, sessionMetaPendingAskUser)
	delete(next, sessionMetaPendingAskUserQuestion)
	delete(next, sessionMetaPendingAskUserContext)
	delete(next, sessionMetaPendingAskUserInputType)
	delete(next, sessionMetaPendingAskUserSecretName)
	delete(next, sessionMetaPendingAskUserOptions)
	delete(next, sessionMetaPendingAskUserHandoffAnswers)
	delete(next, sessionMetaPendingRouteClarification)
	delete(next, sessionMetaPendingRouteClarificationJSON)
	delete(next, sessionMetaPendingAskUserRequirement)
	delete(next, sessionMetaPendingAskUserDefaultAnswer)
	delete(next, sessionMetaPendingAskUserAskedAt)
	delete(next, sessionMetaPendingAskUserDefaultApplyAt)
	return next
}

func setPendingAskUserMetadata(metadata map[string]string, values map[string]string) map[string]string {
	next := clearPendingAskUserMetadata(metadata)
	if next == nil {
		next = map[string]string{}
	}
	next[sessionMetaPendingAskUser] = "true"
	next[sessionMetaPendingAskUserQuestion] = values[metaAskUserQuestion]
	if context := strings.TrimSpace(values[metaAskUserContext]); context != "" {
		next[sessionMetaPendingAskUserContext] = context
	}
	next[sessionMetaPendingAskUserInputType] = values[metaAskUserInputType]
	if secretName := strings.TrimSpace(values[metaAskUserSecretName]); secretName != "" {
		next[sessionMetaPendingAskUserSecretName] = secretName
	}
	if options := values[metaAskUserOptionsJSON]; strings.TrimSpace(options) != "" {
		next[sessionMetaPendingAskUserOptions] = options
	}
	if strings.TrimSpace(values[metaAskUserHandoffAnswers]) == "1" {
		next[sessionMetaPendingAskUserHandoffAnswers] = "1"
	}
	if requirement := strings.TrimSpace(values[metaAskUserRequirement]); requirement != "" {
		next[sessionMetaPendingAskUserRequirement] = requirement
	}
	if defaultAnswer := strings.TrimSpace(values[metaAskUserDefaultAnswer]); defaultAnswer != "" {
		next[sessionMetaPendingAskUserDefaultAnswer] = defaultAnswer
	}
	if askedAt := strings.TrimSpace(values[metaAskUserAskedAt]); askedAt != "" {
		next[sessionMetaPendingAskUserAskedAt] = askedAt
	}
	if applyAt := strings.TrimSpace(values[metaAskUserDefaultApplyAt]); applyAt != "" {
		next[sessionMetaPendingAskUserDefaultApplyAt] = applyAt
	}
	return next
}
