package cloudagent

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// The checkpoint of an interrupted turn.
//
// A server restart must not leave the task with nothing but "it did not
// finish". The plan's own state is the checkpoint: the steps that passed
// are done and their result is not replayed, the rest is the agent's job
// to plan again. A write action is never replayed automatically — the
// agent has to start it again, and the policy check runs again with it.

// recoverySet stores the checkpoint of one task.
func (b *book) recoverySet(taskID, note string, now time.Time) error {
	if b == nil || b.db == nil {
		return nil
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	_, err := b.db.ExecContext(ctx,
		"INSERT INTO recovery_notes (task_id, note, created_at) VALUES (?, ?, ?)"+
			" ON CONFLICT(task_id) DO UPDATE SET note = excluded.note, created_at = excluded.created_at",
		taskID, note, formatTS(now))
	return err
}

// recoveryTimeout bounds the checkpoint read and write.
//
// The book keeps one connection, so a checkpoint read that waits for it
// can hold up the turn that asked for it. The checkpoint is a bonus, not
// a precondition: a turn that cannot get it in time starts without it.
const recoveryTimeout = 2 * time.Second

// recoveryLoad reads the checkpoint of one task.
func (b *book) recoveryLoad(taskID string) (string, error) {
	if b == nil || b.db == nil {
		return "", nil
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	var note string
	err := b.db.QueryRowContext(ctx, "SELECT note FROM recovery_notes WHERE task_id = ?", taskID).Scan(&note)
	if err != nil {
		return "", nil
	}
	return note, nil
}

// recoveryClear forgets the checkpoint of one task.
func (b *book) recoveryClear(taskID string) error {
	if b == nil || b.db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	_, err := b.db.ExecContext(ctx, "DELETE FROM recovery_notes WHERE task_id = ?", strings.TrimSpace(taskID))
	return err
}

// interruptedTasks returns the tasks whose turn was interrupted.
func (b *book) interruptedTasks() ([]string, error) {
	if b == nil || b.db == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	rows, err := b.db.QueryContext(ctx, "SELECT DISTINCT task_id FROM turns WHERE status = 'interrupted'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var task string
		if err := rows.Scan(&task); err != nil {
			return nil, err
		}
		if strings.TrimSpace(task) != "" {
			out = append(out, task)
		}
	}
	return out, rows.Err()
}

// recordRecovery writes the checkpoint of every interrupted task of one
// instance. A task that already has one keeps it: the first restart is
// the one that explains what was lost.
func (rt *Runtime) recordRecovery(inst *instance) {
	if rt == nil || inst == nil || inst.book == nil {
		return
	}
	tasks, err := inst.book.interruptedTasks()
	if err != nil {
		return
	}
	for _, taskID := range tasks {
		if existing, _ := inst.book.recoveryLoad(taskID); strings.TrimSpace(existing) != "" {
			continue
		}
		note := cloudRecoveryNote(inst.book, taskID)
		if note == "" {
			continue
		}
		_ = inst.book.recoverySet(taskID, note, time.Now())
	}
}

// cloudRecoveryNote describes what the interrupted turn had already done.
//
// The plan says which steps passed: those are done and are not replayed.
// The rest is named too, so the next turn plans the remaining part
// instead of starting over.
func cloudRecoveryNote(b *book, taskID string) string {
	var out strings.Builder
	out.WriteString("上一轮因为服务器重启中断。")
	rec := b.planLoadOrNil(taskID)
	if rec == nil || len(rec.Steps) == 0 {
		out.WriteString("请从记录里已经完成的部分继续，重新规划剩下的工作。")
		out.WriteString("写类操作（写文件、提交、推送、SSH 写命令）不要自动重放：需要重新发起，并按策略判定。")
		return out.String()
	}
	var done, todo []string
	for _, step := range rec.Steps {
		label := "T" + strconv.Itoa(step.Index) + " " + step.Title
		switch step.Status {
		case "passed", "skipped":
			done = append(done, label)
		default:
			todo = append(todo, label)
		}
	}
	if len(done) > 0 {
		out.WriteString("已完成的步骤（结果已经生效，不会重放）：" + strings.Join(done, "；") + "。")
	}
	if len(todo) > 0 {
		out.WriteString("还没做完的步骤：" + strings.Join(todo, "；") + "。")
	}
	out.WriteString("请重新规划剩余部分；写类操作（写文件、提交、推送、SSH 写命令）不要自动重放，需要重新发起并按策略判定。")
	return out.String()
}

// recoveryNote is the checkpoint the next turn of this task reads.
//
// The note rides in the turn's context: it was read when the turn started,
// before the start beat. Reading it while the prompt is built would put a
// database round trip between that beat and the model call, and a slow
// beat cancels the turn before it reaches the model.
func (h *agentHost) recoveryNote() string {
	if h == nil {
		return ""
	}
	return recoveryNoteOf(h.turn)
}

// recoveryNoteKey carries the checkpoint of an interrupted turn into the
// prompt of the turn that continues it.
type recoveryNoteKey struct{}

// withRecoveryNote puts the checkpoint into the turn's context.
func withRecoveryNote(ctx context.Context, note string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	note = strings.TrimSpace(note)
	if note == "" {
		return ctx
	}
	return context.WithValue(ctx, recoveryNoteKey{}, note)
}

// recoveryNoteOf returns the checkpoint the turn carries.
func recoveryNoteOf(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	note, _ := ctx.Value(recoveryNoteKey{}).(string)
	return strings.TrimSpace(note)
}

// turnRecoveryNote reads the checkpoint of an interrupted task.
//
// It is called when the turn starts, before the turn's start beat: a
// database round trip between that beat and the model call would let a
// slow beat cancel the turn before it reaches the model.
func (rt *Runtime) turnRecoveryNote(inst *instance, taskID string) string {
	if rt == nil || inst == nil || inst.book == nil {
		return ""
	}
	note, err := inst.book.recoveryLoad(taskID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(note)
}
