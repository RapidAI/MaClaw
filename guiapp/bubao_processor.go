package guiapp

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	bubaoTurnEventName    = "bubao:turn:event"
	bubaoProcessorWorkers = 4
	bubaoProcessorQueue   = 64
)

// BubaoTurnRequest is one asynchronous turn submitted by the workbench UI.
// BubaoSubmitTurn enqueues it and returns immediately so the composer never
// blocks while model calls or task surveys are running.
type BubaoTurnRequest struct {
	Kind string `json:"kind"` // "casual_chat" | "delete_targets" | "dispatch" | "scope_and_breakdown"
	Text string `json:"text"`
	Lang string `json:"lang,omitempty"`

	// casual_chat
	ForceChat bool                  `json:"force_chat,omitempty"`
	History   []BubaoCasualChatTurn `json:"history,omitempty"`

	// delete_targets
	DeleteCandidates []BubaoDeleteCandidate `json:"delete_candidates,omitempty"`

	// dispatch
	DispatchRows []BubaoDispatchCandidate `json:"dispatch_rows,omitempty"`

	// scope_and_breakdown
	ScopeRows   []BubaoScopeRow `json:"scope_rows,omitempty"`
	Goal        string          `json:"goal,omitempty"`
	TaskName    string          `json:"task_name,omitempty"`
	Files       []string        `json:"files,omitempty"`
	Intent      string          `json:"intent,omitempty"`
}

// BubaoTurnAck is returned synchronously when the processor accepts a turn.
type BubaoTurnAck struct {
	Accepted bool   `json:"accepted"`
	TurnID   string `json:"turn_id,omitempty"`
	Phase    string `json:"phase,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// BubaoTurnEvent is pushed to the frontend via Wails EventsEmit whenever a
// background turn reaches a terminal state.
type BubaoTurnEvent struct {
	TurnID    string `json:"turn_id"`
	Kind      string `json:"kind"`
	Phase     string `json:"phase"` // "completed" | "failed"
	Handled   bool   `json:"handled"`
	Reply     string `json:"reply,omitempty"`
	Source    string `json:"source,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latency_ms,omitempty"`

	// delete_targets result
	Delete *BubaoDeleteSelectResult `json:"delete,omitempty"`

	// dispatch result (trigger + plan combined in one background job)
	DispatchArrange bool                     `json:"dispatch_arrange,omitempty"`
	DispatchPlan    *BubaoDispatchPlanResult `json:"dispatch_plan,omitempty"`

	// scope_and_breakdown result
	Scope     *BubaoScopeMatchResult `json:"scope,omitempty"`
	Breakdown *BubaoBreakdownResult  `json:"breakdown,omitempty"`
}

// BubaoProcessorStatusResult reports live queue/worker occupancy.
type BubaoProcessorStatusResult struct {
	Workers int `json:"workers"`
	Queued  int `json:"queued"`
	Running int `json:"running"`
}

type bubaoTurnJob struct {
	app    *App
	turnID string
	req    BubaoTurnRequest
}

type bubaoProcessor struct {
	once    sync.Once
	jobs    chan bubaoTurnJob
	seq     atomic.Int64
	running atomic.Int64
}

var (
	globalBubaoProcessor bubaoProcessor
	bubaoProcessorEmitFn = func(a *App, event BubaoTurnEvent) {
		if a == nil {
			return
		}
		a.emitEvent(bubaoTurnEventName, event)
	}
	bubaoProcessorCasualChatFn = func(a *App, req BubaoCasualChatRequest) BubaoCasualChatResult {
		if a == nil {
			return BubaoCasualChatResult{Handled: false, Reason: "no app"}
		}
		return a.BubaoCasualChat(req)
	}
	bubaoProcessorDeleteSelectFn = func(a *App, req BubaoDeleteSelectRequest) BubaoDeleteSelectResult {
		if a == nil {
			return BubaoDeleteSelectResult{Used: false, Reason: "no app"}
		}
		return a.BubaoSelectDeleteTargets(req)
	}
	bubaoProcessorDispatchTriggerFn = func(a *App, req BubaoDispatchTriggerRequest) BubaoDispatchTriggerResult {
		if a == nil {
			return BubaoDispatchTriggerResult{Arrange: false, Reason: "no app"}
		}
		return a.BubaoDispatchTrigger(req)
	}
	bubaoProcessorDispatchPlanFn = func(a *App, req BubaoDispatchPlanRequest) BubaoDispatchPlanResult {
		if a == nil {
			return BubaoDispatchPlanResult{Reason: "no app"}
		}
		return a.BubaoDispatchPlan(req)
	}
	bubaoProcessorScopeMatchFn = func(a *App, req BubaoScopeMatchRequest) BubaoScopeMatchResult {
		if a == nil {
			return BubaoScopeMatchResult{Matched: false, Reason: "no app"}
		}
		return a.BubaoScopeMatch(req)
	}
	bubaoProcessorBreakdownFn = func(a *App, req BubaoBreakdownRequest) BubaoBreakdownResult {
		if a == nil {
			return BubaoBreakdownResult{}
		}
		return a.BubaoBreakdown(req)
	}
)

func isSupportedBubaoTurnKind(kind string) bool {
	switch kind {
	case "casual_chat", "delete_targets", "dispatch", "scope_and_breakdown":
		return true
	default:
		return false
	}
}

func (p *bubaoProcessor) ensureStarted() {
	p.once.Do(func() {
		p.jobs = make(chan bubaoTurnJob, bubaoProcessorQueue)
		for i := 0; i < bubaoProcessorWorkers; i++ {
			go p.worker()
		}
	})
}

func (p *bubaoProcessor) worker() {
	for job := range p.jobs {
		p.running.Add(1)
		p.execute(job)
		p.running.Add(-1)
	}
}

func (p *bubaoProcessor) execute(job bubaoTurnJob) {
	started := time.Now()
	kind := strings.TrimSpace(job.req.Kind)
	defer func() {
		if r := recover(); r != nil {
			bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
				TurnID:    job.turnID,
				Kind:      kind,
				Phase:     "failed",
				Handled:   false,
				Error:     fmt.Sprintf("panic: %v", r),
				LatencyMs: time.Since(started).Milliseconds(),
			})
		}
	}()
	switch kind {
	case "casual_chat":
		res := bubaoProcessorCasualChatFn(job.app, BubaoCasualChatRequest{
			Text:      job.req.Text,
			Lang:      job.req.Lang,
			ForceChat: job.req.ForceChat,
			History:   job.req.History,
		})
		bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
			TurnID:    job.turnID,
			Kind:      kind,
			Phase:     "completed",
			Handled:   res.Handled,
			Reply:     res.Reply,
			Source:    res.Source,
			Reason:    res.Reason,
			LatencyMs: time.Since(started).Milliseconds(),
		})
	case "delete_targets":
		res := bubaoProcessorDeleteSelectFn(job.app, BubaoDeleteSelectRequest{
			Text:       job.req.Text,
			Lang:       job.req.Lang,
			Candidates: job.req.DeleteCandidates,
		})
		bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
			TurnID:    job.turnID,
			Kind:      kind,
			Phase:     "completed",
			Handled:   res.Used,
			Reason:    res.Reason,
			Delete:    &res,
			LatencyMs: time.Since(started).Milliseconds(),
		})
	case "dispatch":
		trigger := bubaoProcessorDispatchTriggerFn(job.app, BubaoDispatchTriggerRequest{
			Text: job.req.Text,
			Lang: job.req.Lang,
			Rows: job.req.DispatchRows,
		})
		if !trigger.Arrange {
			bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
				TurnID:          job.turnID,
				Kind:            kind,
				Phase:           "completed",
				Handled:         false,
				DispatchArrange: false,
				Reason:          trigger.Reason,
				LatencyMs:       time.Since(started).Milliseconds(),
			})
			return
		}
		plan := bubaoProcessorDispatchPlanFn(job.app, BubaoDispatchPlanRequest{
			Text:  job.req.Text,
			Lang:  job.req.Lang,
			Rows:  job.req.DispatchRows,
			Focus: trigger.Focus,
		})
		bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
			TurnID:          job.turnID,
			Kind:            kind,
			Phase:           "completed",
			Handled:         true,
			DispatchArrange: true,
			DispatchPlan:    &plan,
			Reason:          plan.Reason,
			LatencyMs:       time.Since(started).Milliseconds(),
		})
	case "scope_and_breakdown":
		goal := strings.TrimSpace(job.req.Goal)
		if goal == "" {
			goal = strings.TrimSpace(job.req.Text)
		}
		if len(job.req.ScopeRows) >= 2 {
			scopeRes := bubaoProcessorScopeMatchFn(job.app, BubaoScopeMatchRequest{
				Text: goal,
				Lang: job.req.Lang,
				Rows: job.req.ScopeRows,
			})
			if scopeRes.Matched && len(scopeRes.Rows) >= 2 {
				bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
					TurnID:    job.turnID,
					Kind:      kind,
					Phase:     "completed",
					Handled:   true,
					Scope:     &scopeRes,
					LatencyMs: time.Since(started).Milliseconds(),
				})
				return
			}
		}
		breakdownRes := bubaoProcessorBreakdownFn(job.app, BubaoBreakdownRequest{
			UserText: job.req.Text,
			Goal:     goal,
			Name:     job.req.TaskName,
			Lang:     job.req.Lang,
			Files:    job.req.Files,
			Intent:   job.req.Intent,
		})
		bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
			TurnID:    job.turnID,
			Kind:      kind,
			Phase:     "completed",
			Handled:   len(breakdownRes.Subtasks) >= 2,
			Breakdown: &breakdownRes,
			LatencyMs: time.Since(started).Milliseconds(),
		})
	default:
		bubaoProcessorEmitFn(job.app, BubaoTurnEvent{
			TurnID:    job.turnID,
			Kind:      kind,
			Phase:     "failed",
			Handled:   false,
			Error:     "unsupported turn kind",
			LatencyMs: time.Since(started).Milliseconds(),
		})
	}
}

// BubaoSubmitTurn accepts a turn into Bubao's background processor and returns
// immediately with a turn_id. Results arrive asynchronously on bubao:turn:event.
func (a *App) BubaoSubmitTurn(req BubaoTurnRequest) BubaoTurnAck {
	if a == nil {
		return BubaoTurnAck{Accepted: false, Reason: "no app"}
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		return BubaoTurnAck{Accepted: false, Reason: "empty kind"}
	}
	if strings.TrimSpace(req.Text) == "" {
		return BubaoTurnAck{Accepted: false, Reason: "empty text"}
	}
	if !isSupportedBubaoTurnKind(kind) {
		return BubaoTurnAck{Accepted: false, Reason: "unsupported kind"}
	}
	globalBubaoProcessor.ensureStarted()
	id := fmt.Sprintf("bturn-%d-%d", time.Now().UnixMilli(), globalBubaoProcessor.seq.Add(1))
	req.Kind = kind
	job := bubaoTurnJob{
		app:    a,
		turnID: id,
		req:    req,
	}
	select {
	case globalBubaoProcessor.jobs <- job:
		return BubaoTurnAck{
			Accepted: true,
			TurnID:   id,
			Phase:    "accepted",
		}
	default:
		return BubaoTurnAck{
			Accepted: false,
			Reason:   "processor queue full",
		}
	}
}

// BubaoProcessorStatus returns the live worker and queue counts for Bubao's
// background processor.
func (a *App) BubaoProcessorStatus() BubaoProcessorStatusResult {
	globalBubaoProcessor.ensureStarted()
	return BubaoProcessorStatusResult{
		Workers: bubaoProcessorWorkers,
		Queued:  len(globalBubaoProcessor.jobs),
		Running: int(globalBubaoProcessor.running.Load()),
	}
}
