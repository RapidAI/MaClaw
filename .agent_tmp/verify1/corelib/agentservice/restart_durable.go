package agentservice

import (
	"context"
	"strings"
)

// restartDurableMaterial is what a restarted service still knows about an
// interrupted run after the process died with the conversation in memory.
// The trajectory is the loop's committed history; the material is the durable
// fact set a continuation can be built from instead: the commitment's
// authoritative specification, its recovery checkpoint and the person's own
// request. A SIGKILL or an OOM takes the trajectory with the process. It does
// not take these.
type restartDurableMaterial struct {
	// CommitmentID is the durable responsibility this run belongs to.
	CommitmentID string
	// Spec is the authoritative task boundary: the request plus the
	// supplements accepted while no run was live.
	Spec string
	// BriefBody is the recovery checkpoint's body: where the task was, what
	// is already done and must not be repeated, what is still uncertain.
	BriefBody string
	// Ask is the message the person sent.
	Ask string
	// OpenCalls are the side-effecting calls that were dispatched and had
	// not returned when the process died. Their outcome is unknown: the
	// trajectory rewrite that normally says so could not happen.
	OpenCalls []string
}

// usable reports whether this material can carry a continuation. Without any
// of it there is no task boundary left, and the run ends the way an
// impossible resume ends.
func (m restartDurableMaterial) usable() bool {
	return strings.TrimSpace(m.Spec) != "" ||
		strings.TrimSpace(m.BriefBody) != "" ||
		strings.TrimSpace(m.Ask) != ""
}

// brief renders the recovery brief of a continuation that has no trajectory
// to continue from. It states what the process lost, what the durable facts
// say, and which calls must be verified before anything is repeated.
func (m restartDurableMaterial) brief() string {
	var b strings.Builder
	b.WriteString("[任务恢复检查点]\n")
	b.WriteString("服务进程在这次任务执行中异常退出，重启前的过程记录只存在于内存，已经丢失；下面的检查点来自持久化事实。\n")
	if body := strings.TrimSpace(m.BriefBody); body != "" {
		b.WriteString(body)
		b.WriteString("\n")
	}
	if len(m.OpenCalls) > 0 {
		b.WriteString("崩溃时仍在执行、结果未知的调用（先核实真实结果，不要重复执行）：" + strings.Join(m.OpenCalls, "、") + "\n")
	}
	b.WriteString("先核实当前真实状态，再继续；不要从头重做。")
	return b.String()
}

// restartDurableDecision says whether a run whose trajectory is gone may
// continue, and why not when it may not.
type restartDurableDecision struct {
	Material restartDurableMaterial
	// Allowed is false when nothing durable survived, or when another edge
	// already owns the duty. The run then ends the way an impossible resume
	// ends.
	Allowed bool
}

// restartDurableMaterialFor collects the durable recovery material of a run
// whose in-memory trajectory was lost with the process.
//
// It also decides whether this run may continue at all. A duty another
// recovery edge owns is not continued here: continuing it twice runs the
// same task twice, and the task writes to the person's world.
func (s *Service) restartDurableMaterialFor(ctx context.Context, run Run) restartDurableDecision {
	material := restartDurableMaterial{
		Ask: clipTaskRequest(restartPersonAsk(s, run)),
	}
	// The calls that were dispatched and had not returned when the process
	// died. Their outcome is unknown, and the trajectory rewrite that
	// normally says so could not happen. This is collected before the
	// commitment lookup: a run without a durable responsibility still has
	// this one fact.
	for _, call := range s.listInFlight(run.ID) {
		name := strings.TrimSpace(call.Name)
		if name == "" {
			continue
		}
		if !containsString(material.OpenCalls, name) {
			material.OpenCalls = append(material.OpenCalls, name)
		}
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return restartDurableDecision{Material: material, Allowed: material.usable()}
	}
	commitment, err := db.CommitmentForRun(ctx, run.ID)
	if err != nil {
		// No durable responsibility: the person's own request is all that
		// survived. The resumed run backfills its commitment.
		return restartDurableDecision{Material: material, Allowed: material.usable()}
	}
	material.CommitmentID = commitment.ID
	if commitment.Status != CommitmentStatusInProgress {
		// Only a duty that was being executed continues here. A duty that
		// provably never started belongs to the commitment recovery edge;
		// one that is waiting belongs to its own wakeup.
		return restartDurableDecision{Material: material}
	}
	if owner := strings.TrimSpace(commitment.ActiveRunID); owner != "" && owner != strings.TrimSpace(run.ID) {
		// Another attempt already took this duty over.
		return restartDurableDecision{Material: material}
	}
	if commitment.ExecutionHealth == CommitmentHealthHealthy {
		// A live worker holds the lease: the duty is running somewhere else.
		return restartDurableDecision{Material: material}
	}
	material.Spec = clipTaskRequest(firstNonEmpty(commitment.CurrentSpec, commitment.OriginalRequest))
	if checkpoint, err := db.LatestCommitmentCheckpoint(ctx, commitment.ID); err == nil {
		material.BriefBody = commitmentRestartBriefBody(checkpoint)
	}
	return restartDurableDecision{Material: material, Allowed: material.usable()}
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
