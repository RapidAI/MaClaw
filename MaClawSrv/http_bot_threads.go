package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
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
	if schedErr := persistDesktopBotSchedule(p, r.PathValue("instanceId"), in, out); schedErr != nil {
		msg := "定时任务未能生效：" + schedErr.Error()
		out.Kind = "reply"
		out.Pace = "reply"
		out.Ack = msg
		out.Told = msg
		out.Schedule = nil
		out.Reason = "schedule failed"
	}
	if out.Spec && out.Phase == "plan" {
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
		cfg, err := s.svc.DecisionLLMConfig(p)
		if err != nil {
			log.Printf("[bot-intake] classify user=%s pass=%s config_err=%v dur_ms=%d", p.UserID, pass, err, time.Since(started).Milliseconds())
			return "", err
		}
		cfg = srvIntentLLMConfig(cfg)
		if cfg.MaxOutputTokens == 0 || cfg.MaxOutputTokens > 500 {
			cfg.MaxOutputTokens = 500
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
		resp, err := agent.DoSimpleLLMRequestContext(ctx, cfg, messages, client, budget)
		if err != nil {
			// The ack the person reads depends on this call. A timeout or a
			// provider error both surface in the chat as the same canned
			// receipt, so the cause has to live here.
			log.Printf("[bot-intake] classify user=%s pass=%s model=%s err=%v dur_ms=%d", p.UserID, pass, cfg.Model, err, time.Since(started).Milliseconds())
			return "", err
		}
		log.Printf("[bot-intake] classify user=%s pass=%s model=%s ok dur_ms=%d out_len=%d", p.UserID, pass, cfg.Model, time.Since(started).Milliseconds(), len(resp.Content))
		return resp.Content, nil
	}
}

// specRefineClassifier is the background spec. It is not the 2s intake call:
// the person already has the question, and this rewrite can take longer.
func (s *HTTPServer) specRefineClassifier(p agentservice.Principal) agentservice.BotIntakeClassifier {
	if botIntakeClassifierOverride != nil {
		return botIntakeClassifierOverride
	}
	return func(ctx context.Context, system, user string) (string, error) {
		cfg, err := s.svc.ControlPlaneLLMConfig(p)
		if err != nil {
			return "", err
		}
		cfg = srvIntentLLMConfig(cfg)
		if cfg.MaxOutputTokens == 0 || cfg.MaxOutputTokens > 800 {
			cfg.MaxOutputTokens = 800
		}
		messages := []interface{}{
			map[string]string{"role": "system", "content": system},
			map[string]string{"role": "user", "content": user},
		}
		client := &http.Client{Timeout: agentservice.SpecRefineBudget + time.Second}
		resp, err := agent.DoSimpleLLMRequestContext(ctx, cfg, messages, client, agentservice.SpecRefineBudget)
		if err != nil {
			return "", err
		}
		return resp.Content, nil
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
		cfg, err := s.svc.DecisionLLMConfig(p)
		if err != nil {
			return "", err
		}
		cfg = srvIntentLLMConfig(cfg)
		if cfg.MaxOutputTokens == 0 || cfg.MaxOutputTokens > 200 {
			cfg.MaxOutputTokens = 200
		}
		messages := []interface{}{
			map[string]string{"role": "system", "content": system},
			map[string]string{"role": "user", "content": user},
		}
		client := &http.Client{Timeout: agentservice.BotRouteBudget + time.Second}
		resp, err := agent.DoSimpleLLMRequestContext(ctx, cfg, messages, client, agentservice.BotRouteBudget)
		if err != nil {
			return "", err
		}
		return resp.Content, nil
	}
}
