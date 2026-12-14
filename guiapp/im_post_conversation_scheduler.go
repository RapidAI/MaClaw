package guiapp

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

type postConversationTask struct {
	UserID           string
	RequestID        string
	History          []agent.ConversationEntry
	DeferredMessages []memory.ConversationMessage
	EnqueuedAt       time.Time
}

const defaultPostConversationWorkerIdleTimeout = 2 * time.Minute

type postConversationScheduler struct {
	h           *IMMessageHandler
	runTask     func(context.Context, postConversationTask)
	idleTimeout time.Duration

	mu     sync.Mutex
	owners map[string]*postConversationOwnerWorker
}

type postConversationOwnerWorker struct {
	scheduler *postConversationScheduler
	userID    string
	queue     chan postConversationTask

	activeMu     sync.Mutex
	activeCancel context.CancelFunc
}

func newPostConversationScheduler(h *IMMessageHandler) *postConversationScheduler {
	s := &postConversationScheduler{
		h:           h,
		idleTimeout: defaultPostConversationWorkerIdleTimeout,
		owners:      make(map[string]*postConversationOwnerWorker),
	}
	s.runTask = func(ctx context.Context, task postConversationTask) {
		if h != nil {
			h.runPostConversationProcessing(ctx, task.UserID, task.RequestID, task.History, task.DeferredMessages)
		}
	}
	return s
}

func (s *postConversationScheduler) Enqueue(task postConversationTask) {
	if s == nil || s.h == nil {
		return
	}
	task.UserID = strings.TrimSpace(task.UserID)
	if task.EnqueuedAt.IsZero() {
		task.EnqueuedAt = time.Now()
	}
	// Coordinate lookup/spawn and non-blocking enqueue under s.mu so an idle
	// worker exiting its loop cannot race with a new task for the same owner.
	s.mu.Lock()
	if s.owners == nil {
		s.owners = make(map[string]*postConversationOwnerWorker)
	}
	worker := s.owners[task.UserID]
	if worker == nil {
		worker = &postConversationOwnerWorker{
			scheduler: s,
			userID:    task.UserID,
			queue:     make(chan postConversationTask, 1),
		}
		s.owners[task.UserID] = worker
		go worker.run()
	}
	worker.cancelActive("replace")
	select {
	case worker.queue <- task:
		log.Printf("[post-conversation-scheduler] enqueue user=%s request_id=%q history_len=%d deferred=%d", task.UserID, task.RequestID, len(task.History), len(task.DeferredMessages))
	default:
		select {
		case dropped := <-worker.queue:
			log.Printf("[post-conversation-scheduler] replace_pending user=%s request_id=%q dropped_request_id=%q dropped_history_len=%d new_history_len=%d", task.UserID, task.RequestID, dropped.RequestID, len(dropped.History), len(task.History))
		default:
		}
		worker.queue <- task
	}
	s.mu.Unlock()
}

func (s *postConversationScheduler) CancelOwner(userID, reason string) bool {
	if s == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	worker := s.owners[userID]
	s.mu.Unlock()
	if worker != nil {
		activeCancelled := worker.cancelActive(reason)
		pendingDropped := worker.dropPending(reason)
		return activeCancelled || pendingDropped
	}
	return false
}

func (s *postConversationScheduler) CancelAll(reason string) int {
	if s == nil {
		return 0
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "cancel-all"
	}
	s.mu.Lock()
	workers := make([]*postConversationOwnerWorker, 0, len(s.owners))
	for _, w := range s.owners {
		if w != nil {
			workers = append(workers, w)
		}
	}
	s.mu.Unlock()
	cancelled := 0
	for _, worker := range workers {
		if worker.cancelActive(reason) {
			cancelled++
		}
		if worker.dropPending(reason) {
			cancelled++
		}
	}
	if cancelled > 0 {
		log.Printf("[post-conversation-scheduler] cancel_all reason=%s cancelled=%d", reason, cancelled)
	}
	return cancelled
}

func (w *postConversationOwnerWorker) run() {
	idleTimeout := w.scheduler.idleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultPostConversationWorkerIdleTimeout
	}
	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()

	for {
		var task postConversationTask
		select {
		case task = <-w.queue:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
			// Retire idle worker goroutine under s.mu if no task arrived in the window.
			w.scheduler.mu.Lock()
			if len(w.queue) == 0 {
				if w.scheduler.owners[w.userID] == w {
					delete(w.scheduler.owners, w.userID)
				}
				w.scheduler.mu.Unlock()
				return
			}
			task = <-w.queue
			w.scheduler.mu.Unlock()
		}

		ctx, cancel := context.WithCancel(context.Background())
		w.activeMu.Lock()
		w.activeCancel = cancel
		w.activeMu.Unlock()

		waited := time.Since(task.EnqueuedAt)
		log.Printf("[post-conversation-scheduler] start user=%s request_id=%q wait=%s history_len=%d deferred=%d", task.UserID, task.RequestID, waited.Round(time.Millisecond), len(task.History), len(task.DeferredMessages))
		if app := w.scheduler.h.app; app != nil && !app.waitForForegroundAgentIdle(ctx, "post-conversation", task.UserID) {
			log.Printf("[post-conversation-scheduler] skip user=%s request_id=%q reason=foreground_wait_cancelled", task.UserID, task.RequestID)
		} else if w.scheduler.runTask != nil {
			w.scheduler.runTask(ctx, task)
		}

		w.activeMu.Lock()
		w.activeCancel = nil
		w.activeMu.Unlock()
		wasCancelled := ctx.Err() != nil
		cancel()
		log.Printf("[post-conversation-scheduler] finish user=%s request_id=%q cancelled=%v total=%s", task.UserID, task.RequestID, wasCancelled, time.Since(task.EnqueuedAt).Round(time.Millisecond))

		timer.Reset(idleTimeout)
	}
}

func (w *postConversationOwnerWorker) cancelActive(reason string) bool {
	w.activeMu.Lock()
	cancel := w.activeCancel
	w.activeMu.Unlock()
	if cancel != nil {
		log.Printf("[post-conversation-scheduler] cancel_active user=%s reason=%s", w.userID, strings.TrimSpace(reason))
		cancel()
		return true
	}
	return false
}

func (w *postConversationOwnerWorker) dropPending(reason string) bool {
	if w == nil {
		return false
	}
	dropped := false
	for {
		select {
		case task := <-w.queue:
			log.Printf("[post-conversation-scheduler] drop_pending user=%s request_id=%q reason=%s history_len=%d", task.UserID, task.RequestID, strings.TrimSpace(reason), len(task.History))
			dropped = true
		default:
			return dropped
		}
	}
}
