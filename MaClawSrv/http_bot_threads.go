package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// GET /api/v1/instances/{instanceId}/bot-threads?bot_id=…: the owner's
// registry of one bot's tasks (main conversation and per-run threads),
// bounded to 7 days and 50 rows; max_age_hours, limit, exclude_running and
// threads_only narrow it further.
func (s *HTTPServer) handleListBotThreads(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	q := agentservice.BotThreadQuery{}
	if v := strings.TrimSpace(r.URL.Query().Get("max_age_hours")); v != "" {
		hours, err := strconv.Atoi(v)
		if err != nil || hours <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "max_age_hours must be a positive integer"})
			return
		}
		q.MaxAge = time.Duration(hours) * time.Hour
	}
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return
		}
		q.Limit = n
	}
	q.ExcludeRunning = r.URL.Query().Get("exclude_running") == "true" || r.URL.Query().Get("exclude_running") == "1"
	q.ThreadsOnly = r.URL.Query().Get("threads_only") == "true" || r.URL.Query().Get("threads_only") == "1"
	items, err := s.svc.ListBotThreads(p, r.PathValue("instanceId"), r.URL.Query().Get("bot_id"), q)
	if errors.Is(err, agentservice.ErrBotThreadsBadBot) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	if items == nil {
		items = []agentservice.BotThread{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// POST /api/v1/instances/{instanceId}/bot-threads/route: which of the bot's
// conversations a message with no explicit hint belongs to. Hub calls it
// before admitting the message; clients only show the answer.
func (s *HTTPServer) handleRouteBotMessage(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.BotRouteInput
	if !decodeJSON(w, r, &in) {
		return
	}
	route, err := s.svc.RouteBotMessage(r.Context(), p, r.PathValue("instanceId"), in, s.botRouteClassifier(p))
	if errors.Is(err, agentservice.ErrBotThreadsBadBot) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, route)
}

// POST /api/v1/instances/{instanceId}/bot-intake: what a message does
// (new task, supplement, stop, pause, continue, reply, ask, schedule,
// status). Hub applies the result. A decision that never arrived leaves
// the message a chat: it starts no task.
func (s *HTTPServer) handleBotIntake(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.BotIntakeInput
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Timers = desktopIntakeTimers(r.PathValue("instanceId"), in.BotID)
	out, err := s.svc.IntakeBotMessage(r.Context(), p, r.PathValue("instanceId"), in, s.botIntakeClassifier(p))
	if errors.Is(err, agentservice.ErrBotThreadsBadBot) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	desktopRecordIntakeAutoPay(p, r.PathValue("instanceId"), out)
	if schedErr := persistDesktopBotSchedule(p, r.PathValue("instanceId"), in, out); schedErr != nil {
		msg := "Schedule could not be saved: " + schedErr.Error()
		if scheduleErrorPrefersChinese(in.Lang, in.Content) {
			msg = "定时任务未能生效：" + schedErr.Error()
		}
		out.Kind = "reply"
		out.Pace = "reply"
		out.Ack = msg
		out.Told = msg
		out.Schedule = nil
		out.Reason = "schedule failed"
	}
	// Record the outcome after the schedule failure rewrite: the shadow
	// remote line must carry the outcome the caller actually receives.
	srvRecordIntakeRemote(p, r.PathValue("instanceId"), in, out)
	if out.Spec && out.Phase == "plan" && !out.Undecided {
		gen, draft := agentservice.SpecDraftForRefine(p.TenantID, p.UserID, in.BotID, out.Instruction)
		noDesktop := in.NoDesktop || scheduleTurnHasNoDesktop(r.Context(), s.svc, p, r.PathValue("instanceId"))
		go agentservice.RefineOpenSpec(context.Background(), p.TenantID, p.UserID, in.BotID, gen, draft, in.Content, in.Earlier, noDesktop, s.specRefineClassifier(p))
	}
	writeJSON(w, http.StatusOK, out)
}

// botIntakeClassifierOverride lets tests answer for the model.
var botIntakeClassifierOverride agentservice.BotIntakeClassifier

// botRouteClassifierOverride lets tests answer for the model.
var botRouteClassifierOverride agentservice.BotRouteClassifier

func (s *HTTPServer) botIntakeClassifier(p agentservice.Principal) agentservice.BotIntakeClassifier {
	if botIntakeClassifierOverride != nil {
		return botIntakeClassifierOverride
	}
	return func(ctx context.Context, system, user string) (string, error) {
		started := time.Now()
		// A greeting and a decision both run here. The log has to say
		// which one it was: they use different budgets, and a slow
		// greeting that looks like a slow decision sends the reader to
		// the wrong place.
		pass := "decision"
		if agentservice.IsBotSmallTalkPrompt(system) {
			pass = "chat"
		}
		// The decision may run on its own model (the Decision role, the
		// owner's intent route or their auxiliary model). It is a fixed
		// question asked on every message, and it cannot wait for a slow
		// conversation model.
		//
		// One slow model must not end the decision. grok-4.7 needs 6-26s on
		// this prompt while the budget is 8s plus a 5s late pass, so every
		// message fell through to the local fallback and the request was
		// thrown away (hub3, 2026-12-12). The candidates are tried in turn
		// instead: the next model answers when the one before it could not.
		chain, err := s.svc.DecisionLLMConfigChain(p)
		if err != nil {
			log.Printf("[bot-intake] classify user=%s pass=%s config_err=%v dur_ms=%d", p.UserID, pass, err, time.Since(started).Milliseconds())
			return "", err
		}
		messages := []interface{}{
			map[string]string{"role": "system", "content": system},
			map[string]string{"role": "user", "content": user},
		}
		// The pass answers on the deadline it is handed: the first pass
		// gets the full intake budget, the late pass its own shorter one.
		// The client's own timeout has to cover both, or the late pass
		// never leaves this machine.
		budget := agentservice.BotIntakeBudget
		if deadline, ok := ctx.Deadline(); ok {
			if left := time.Until(deadline); left > 0 && left < budget {
				budget = left
			}
		}
		client := &http.Client{Timeout: agentservice.BotIntakeBudget + agentservice.BotIntakeFallbackBudget + time.Second}
		var lastErr error
		for i, candidate := range chain {
			if ctx.Err() != nil {
				if lastErr == nil {
					lastErr = ctx.Err()
				}
				break
			}
			remaining := budget - time.Since(started)
			if remaining <= 0 {
				break
			}
			cfg := srvIntentLLMConfig(candidate)
			isChat := pass == "chat"
			maxTokens := 750
			if isChat {
				maxTokens = 350
			}
			if corelib.ProbeNeedsReasoningRoom(cfg) {
				maxTokens = srvIntentReasoningMaxOutputTokens
			}
			if cfg.MaxOutputTokens == 0 || cfg.MaxOutputTokens > maxTokens {
				cfg.MaxOutputTokens = maxTokens
			}
			// The first candidate keeps most of the remaining budget; when it
			// fails fast (e.g. HTTP 429/503), the next candidate receives the
			// full unused time because remaining is computed from elapsed time.
			share := remaining
			if i+1 < len(chain) {
				share = remaining - decisionFailoverReserve(remaining)
				if share < 100*time.Millisecond {
					share = 100 * time.Millisecond
				}
				if share > remaining {
					share = remaining
				}
			}
			isDecisionPrompt := !isChat && agentservice.IsBotIntakeDecisionPrompt(system)
			var opts agent.SimpleLLMRequestOptions
			if isChat {
				opts = agent.SimpleLLMRequestOptions{
					ResponseFormat:         agentservice.BotChatReplyResponseFormat(),
					PreserveResponseFormat: true,
				}
			} else if isDecisionPrompt {
				opts = agent.SimpleLLMRequestOptions{
					ResponseFormat:         agentservice.BotIntakeResponseFormat(),
					PreserveResponseFormat: true,
				}
			}
			attemptStart := time.Now()
			resp, err := agent.DoSimpleLLMRequestContextWithOptions(ctx, cfg, messages, client, share, opts)
			emptyWithSchema := (err == nil && (resp == nil || strings.TrimSpace(resp.Content) == "")) || isEmptySimpleResponseError(err)
			unreadableWithSchema := err == nil && !emptyWithSchema && isDecisionPrompt && !agentservice.CanParseBotIntake(resp.Content)
			// Some OpenAI-compatible or Anthropic relays reject json_schema /
			// forced tool_choice with HTTP 400/422 (or return empty/unparseable
			// content); retry once without ResponseFormat within this
			// candidate's remaining share.
			if opts.ResponseFormat != nil && ctx.Err() == nil && (emptyWithSchema || unreadableWithSchema || (err != nil && isResponseFormatRejection(err))) {
				if left := share - time.Since(attemptStart); left > 500*time.Millisecond {
					resp, err = agent.DoSimpleLLMRequestContext(ctx, cfg, messages, client, left)
				}
			}
			if err == nil && (resp == nil || strings.TrimSpace(resp.Content) == "") {
				err = errors.New("empty model response")
			}
			if err == nil && isDecisionPrompt && !agentservice.CanParseBotIntake(resp.Content) {
				if i+1 < len(chain) {
					log.Printf("[bot-intake] classify user=%s pass=%s model=%s unreadable dur_ms=%d out_len=%d preview=%q; failing over", p.UserID, pass, cfg.Model, time.Since(started).Milliseconds(), len(resp.Content), clipIntakeLogPreview(resp.Content, 120))
					lastErr = errors.New("unreadable intake decision")
					continue
				}
				return resp.Content, nil
			}
			if err == nil {
				log.Printf("[bot-intake] classify user=%s pass=%s model=%s ok dur_ms=%d out_len=%d", p.UserID, pass, cfg.Model, time.Since(started).Milliseconds(), len(resp.Content))
				return resp.Content, nil
			}
			// The ack the person reads depends on this call. A timeout or a
			// provider error both surface in the chat as the same canned
			// receipt, so the cause has to live here.
			lastErr = err
			log.Printf("[bot-intake] classify user=%s pass=%s model=%s err=%v dur_ms=%d", p.UserID, pass, cfg.Model, err, time.Since(started).Milliseconds())
		}
		if lastErr == nil {
			lastErr = errors.New("no decision model answered")
		}
		return "", lastErr
	}
}

// clipIntakeLogPreview returns a UTF-8 safe, single-line snippet for intake
// diagnostics without slicing mid-rune on multibyte CJK text.
func clipIntakeLogPreview(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

// isEmptySimpleResponseError reports whether DoSimpleLLMRequestContextWithOptions
// returned an empty-content error (e.g. a provider returned HTTP 200 with empty
// text or truncated inside thinking when json_schema / tool_choice was set).
func isEmptySimpleResponseError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no response from model") ||
		strings.Contains(msg, "no text response from model")
}

// isResponseFormatRejection reports whether an upstream error looks like a
// relay rejecting json_schema / response_format (commonly HTTP 400 or 422).
func isResponseFormatRejection(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *llm.HTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusBadRequest || statusErr.StatusCode == http.StatusUnprocessableEntity
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "http 400") ||
		strings.Contains(msg, "http 422") ||
		strings.Contains(msg, "response_format") ||
		strings.Contains(msg, "json_schema") ||
		strings.Contains(msg, "tool_choice")
}

// decisionFailoverReserve is the time the next decision model gets when the
// one before it could not answer.
//
// A model that answers the decision in 1.6-2.8s needs this much; a model that
// needs more has to give way, because the person has already waited for the
// first one. The reserve is half the budget when the budget is small, so a
// short late pass still leaves the next candidate something to answer with.
func decisionFailoverReserve(budget time.Duration) time.Duration {
	reserve := 3 * time.Second
	if budget <= 2*reserve {
		reserve = budget / 2
	}
	if reserve < 100*time.Millisecond {
		reserve = 100 * time.Millisecond
	}
	if reserve > budget {
		reserve = budget
	}
	return reserve
}

func scheduleErrorPrefersChinese(lang, content string) bool {
	if trimmed := strings.ToLower(strings.TrimSpace(lang)); trimmed != "" {
		return strings.HasPrefix(trimmed, "zh")
	}
	for _, r := range content {
		if (r >= 0x3040 && r <= 0x30ff) || (r >= 0x31f0 && r <= 0x31ff) {
			return false
		}
	}
	for _, r := range content {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// specRefineClassifier is the background spec. It is not the 2s intake call:
// the person already has the question, and this rewrite can take longer.
func (s *HTTPServer) specRefineClassifier(p agentservice.Principal) agentservice.BotIntakeClassifier {
	if botIntakeClassifierOverride != nil {
		return botIntakeClassifierOverride
	}
	return func(ctx context.Context, system, user string) (string, error) {
		started := time.Now()
		chain, err := s.svc.DecisionLLMConfigChain(p)
		if err != nil {
			return "", err
		}
		messages := []interface{}{
			map[string]string{"role": "system", "content": system},
			map[string]string{"role": "user", "content": user},
		}
		budget := agentservice.SpecRefineBudget
		if deadline, ok := ctx.Deadline(); ok {
			if left := time.Until(deadline); left > 0 && left < budget {
				budget = left
			}
		}
		client := &http.Client{Timeout: agentservice.SpecRefineBudget + time.Second}
		var lastErr error
		for i, candidate := range chain {
			if ctx.Err() != nil {
				if lastErr == nil {
					lastErr = ctx.Err()
				}
				break
			}
			remaining := budget - time.Since(started)
			if remaining <= 0 {
				break
			}
			cfg := srvIntentLLMConfig(candidate)
			if cfg.MaxOutputTokens == 0 || cfg.MaxOutputTokens > 800 {
				cfg.MaxOutputTokens = 800
			}
			share := remaining
			if i+1 < len(chain) {
				share = remaining - decisionFailoverReserve(remaining)
				if share < 100*time.Millisecond {
					share = 100 * time.Millisecond
				}
				if share > remaining {
					share = remaining
				}
			}
			resp, err := agent.DoSimpleLLMRequestContext(ctx, cfg, messages, client, share)
			if err == nil && (resp == nil || strings.TrimSpace(resp.Content) == "") {
				err = errors.New("empty model response")
			}
			if err == nil {
				return resp.Content, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = errors.New("no spec refine model answered")
		}
		return "", lastErr
	}
}

// botRouteClassifier asks the decision model (the same one the intake
// classifier uses: the Decision role, the owner's intent route or their
// auxiliary model, and the foreground role when none of those is set),
// with the lightweight hints and thinking off, within the routing budget.
func (s *HTTPServer) botRouteClassifier(p agentservice.Principal) agentservice.BotRouteClassifier {
	if botRouteClassifierOverride != nil {
		return botRouteClassifierOverride
	}
	return func(ctx context.Context, system, user string) (string, error) {
		started := time.Now()
		chain, err := s.svc.DecisionLLMConfigChain(p)
		if err != nil {
			return "", err
		}
		messages := []interface{}{
			map[string]string{"role": "system", "content": system},
			map[string]string{"role": "user", "content": user},
		}
		budget := agentservice.BotRouteBudget
		if deadline, ok := ctx.Deadline(); ok {
			if left := time.Until(deadline); left > 0 && left < budget {
				budget = left
			}
		}
		client := &http.Client{Timeout: agentservice.BotRouteBudget + time.Second}
		var lastErr error
		for i, candidate := range chain {
			if ctx.Err() != nil {
				if lastErr == nil {
					lastErr = ctx.Err()
				}
				break
			}
			remaining := budget - time.Since(started)
			if remaining <= 0 {
				break
			}
			cfg := srvIntentLLMConfig(candidate)
			if cfg.MaxOutputTokens == 0 || cfg.MaxOutputTokens > 200 {
				cfg.MaxOutputTokens = 200
			}
			share := remaining
			if i+1 < len(chain) {
				share = remaining - decisionFailoverReserve(remaining)
				if share < 100*time.Millisecond {
					share = 100 * time.Millisecond
				}
				if share > remaining {
					share = remaining
				}
			}
			resp, err := agent.DoSimpleLLMRequestContext(ctx, cfg, messages, client, share)
			if err == nil && (resp == nil || strings.TrimSpace(resp.Content) == "") {
				err = errors.New("empty model response")
			}
			if err == nil {
				return resp.Content, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = errors.New("no route model answered")
		}
		return "", lastErr
	}
}
