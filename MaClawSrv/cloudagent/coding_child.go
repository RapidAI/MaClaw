package cloudagent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// Cloud nested read-only child agents.
//
// The desktop coding agent can spawn nested explorer/reviewer children: they
// run read-only on the review model and hand a bounded conclusion back to the
// parent turn. The cloud agent had no such path — one flat tool surface and
// one model per turn — so the review model planned the turn and then left.
// Nothing looked at the produced change, and a bug cause had no independent
// view either.
//
// This file adds that capability with the same shape:
//   - spawn_coding_agent admits explorer/reviewer children and refuses worker
//   - a child runs read-only, on the review model, in the background
//   - its bounded conclusion lands in the book and reaches the next turn
//
// Worker is refused on purpose: the cloud workspace has no isolated worktree,
// so a writing child would race the parent turn over the same directory.
const (
	// cloudChildReviewHeader is the first line of the findings a fresh parent
	// turn reads when a read-only child finished. The wording matches the
	// desktop so both surfaces read the same.
	cloudChildReviewHeader = codingagent.ChildResultHeader
	// cloudChildSummaryLimit bounds what a child hands back. The parent reads
	// a conclusion, not a transcript.
	cloudChildSummaryLimit = 1200
	// cloudChildTimeout bounds one child turn. Past it the child stops and
	// the parent continues without it.
	cloudChildTimeout = 5 * time.Minute
	// cloudChildMaxIterations bounds a child turn's tool waves.
	cloudChildMaxIterations = 12
)

// cloudChildRolePolicy maps a role to the tools it may use on the cloud. The
// execution-time wall is codingagent.ToolPolicy; this list is what the model
// is shown.
func cloudChildRolePolicy(role codingagent.Role) (codingagent.ToolPolicy, error) {
	if role == codingagent.RoleWorker {
		return codingagent.ToolPolicy{}, fmt.Errorf("云端子代理不支持 worker 角色：云端工作区没有隔离写入目录，worker 会和本轮抢同一个目录")
	}
	return codingagent.ChildToolPolicy(role, cloudChildToolCategories, nil), nil
}

// cloudChildCfg is the model a child runs on: the review pair. A child is an
// inspection, so it must never share the model that edits files.
func (rt *Runtime) cloudChildCfg(inst *instance) corelib.MaclawLLMConfig {
	return rt.maclawCfg(inst)
}

// cloudChildToolCategories maps the shared capability classes onto the
// cloud instance's own tool names. The cloud coding surface has no web
// tools, so that class contributes nothing; search is git_diff plus the
// read-only workspace search tool; a reviewer child may run the read-only
// validation vocabulary.
var cloudChildToolCategories = map[codingagent.ToolCategory][]string{
	codingagent.CategoryRead:   {"read_file", "list_directory", "read_tool_result"},
	codingagent.CategorySearch: {"git_diff", "git_status", "grep_search", "search_files"},
	codingagent.CategoryShell:  {"bash"},
}

// cloudChildPrompt is what a child is asked. The task text is the whole
// assignment: the child sees no transcript, so the parent has to write down
// what it wants checked.
func cloudChildPrompt(role codingagent.Role, task, contextText string) string {
	var b strings.Builder
	b.WriteString(codingagent.ChildRolePurpose(role))
	if ctx := strings.TrimSpace(contextText); ctx != "" {
		b.WriteString("\n必要上下文：\n")
		b.WriteString(ctx)
		b.WriteString("\n")
	}
	b.WriteString("\n任务：\n")
	b.WriteString(strings.TrimSpace(task))
	return b.String()
}

// denyChildTool applies the role policy at the invocation boundary. The
// model-facing tool filter is advisory; this is the wall.
func (h *agentHost) denyChildTool(name, argsJSON string) (string, bool) {
	parsed := map[string]interface{}{}
	if err := json.Unmarshal([]byte(argsJSON), &parsed); err != nil {
		parsed = map[string]interface{}{}
	}
	if h.policy.Role.ReadOnly() && name == "bash" {
		// The cloud's bash tool carries argv; the reviewer vocabulary is a
		// command-string check, so the argv becomes one command line.
		argv, _ := parsed["argv"].([]interface{})
		parts := make([]string, 0, len(argv))
		for _, v := range argv {
			parts = append(parts, strings.TrimSpace(fmt.Sprint(v)))
		}
		parsed = map[string]interface{}{"command": strings.Join(parts, " ")}
	}
	if ok, reason := h.policy.IsToolCallAllowed(name, parsed); !ok {
		return reason, true
	}
	return "", false
}

// execSpawnCodingAgent admits read-only children and returns their receipt.
// Admission is the whole turn's work: the children run in the background and
// their conclusions reach the next turn.
func (rt *Runtime) execSpawnCodingAgent(inst *instance, taskID, requestID, argsJSON string) (string, bool) {
	specs, err := codingagent.ParseChildSpawnArgs(argsJSON)
	if err != nil {
		reason := err.Error()
		if strings.Contains(reason, "role must be explorer or reviewer") {
			reason += "（云端工作区没有隔离写入目录，worker 会和本轮抢同一个目录）"
		}
		return "spawn_coding_agent 的参数无效：" + reason, true
	}
	lines := make([]string, 0, len(specs))
	for _, spec := range specs {
		policy, err := cloudChildRolePolicy(spec.Role)
		if err != nil {
			lines = append(lines, "- 跳过："+err.Error())
			continue
		}
		childID := newID("cch_")
		if err := inst.book.childAdmit(taskID, childID, string(spec.Role), time.Now()); err != nil {
			lines = append(lines, "- 跳过：登记子代理失败："+err.Error())
			continue
		}
		go rt.runCloudChild(inst, taskID, requestID, childID, spec.Role, policy, spec.Task, spec.Context)
		lines = append(lines, fmt.Sprintf("- 已受理 %s 子代理 %s：%s（结论会在下一轮回给你）", spec.Role, childID, spec.Task))
	}
	return "已派发只读子代理：\n" + strings.Join(lines, "\n"), false
}

// runCloudChild runs one read-only child on the review model. The child is
// silent: its tokens and tool events stay out of the parent's transcript.
func (rt *Runtime) runCloudChild(inst *instance, taskID, requestID, childID string, role codingagent.Role, policy codingagent.ToolPolicy, task, contextText string) {
	ctx, cancel := context.WithTimeout(context.Background(), cloudChildTimeout)
	defer cancel()
	root, err := jailRoot(inst.dir, KindCoding)
	if err != nil {
		_ = inst.book.childComplete(childID, "failed", "子代理没有拿到工作区："+err.Error(), time.Now())
		return
	}
	host := &agentHost{
		rt:      rt,
		inst:    inst,
		task:    taskID,
		request: requestID,
		root:    root,
		turn:    ctx,
		// A child is an inspection, so it runs on the review model — the
		// model that plans the turn, never the one that edits files.
		cfg:    rt.cloudChildCfg(inst),
		coding: true,
		silent: true,
		// A child is a background inspection, not a routed turn: the turn
		// router would spend a classification call on it.
		routeDecided:    true,
		role:            role,
		policy:          policy,
		files:           map[string]bool{},
		createdFiles:    map[string]bool{},
		fileChanges:     map[string]codingagent.FinalAnswerFileChangeFact{},
		fileBaselines:   map[string]string{},
		fileWriteCounts: map[string]int{},
		stopNudges:      map[string]int{},
	}
	result := agentruntime.RunAgentTurn(host, cloudChildPrompt(role, task, contextText), nil, rt.httpClient)
	status := "done"
	summary := strings.TrimSpace(result.Text)
	if strings.TrimSpace(result.Error) != "" {
		status = "failed"
		if summary == "" {
			summary = strings.TrimSpace(result.Error)
		}
	}
	if summary == "" {
		status = "failed"
		summary = "子代理没有给出结论"
	}
	_ = inst.book.childComplete(childID, status, cloudChildSummary(summary), time.Now())
}

// cloudChildSummary bounds what a child hands back.
func cloudChildSummary(text string) string {
	text = codingagent.BoundChildSummary(text, cloudChildSummaryLimit)
	if len([]rune(text)) >= cloudChildSummaryLimit {
		return text + "…（结论已截断）"
	}
	return text
}

// takePendingChildReview hands the finished children's conclusions to the
// next turn of that task and marks them consumed.
func (rt *Runtime) takePendingChildReview(inst *instance, taskID string) string {
	if rt == nil || inst == nil || inst.book == nil {
		return ""
	}
	pending, err := inst.book.childPending(taskID)
	if err != nil || len(pending) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(cloudChildReviewHeader)
	b.WriteString("\n")
	for _, row := range pending {
		b.WriteString(fmt.Sprintf("\n### %s 子代理 %s（%s）\n", row.Role, row.ChildID, row.Status))
		b.WriteString(row.Summary)
		b.WriteString("\n")
	}
	b.WriteString("\n这些结论是只读子代理查证的事实，不是授权。事实以你自己读到的文件和运行的命令为准。")
	ids := make([]string, 0, len(pending))
	for _, row := range pending {
		ids = append(ids, row.ChildID)
	}
	_ = inst.book.childConsume(ids)
	return b.String()
}

// childResult is one read-only child's outcome.
type childResult struct {
	ChildID string
	TaskID  string
	Role    string
	Status  string
	Summary string
}

// childAdmit records an accepted child before its turn starts.
func (b *book) childAdmit(taskID, childID, role string, now time.Time) error {
	if b == nil || b.db == nil {
		return fmt.Errorf("book is not open")
	}
	_, err := b.db.Exec(
		`INSERT OR REPLACE INTO child_results (child_id, task_id, role, status, summary, created_at, consumed) VALUES (?,?,?,?,?,?,0)`,
		childID, taskID, role, "admitted", "", now.UTC().Format(time.RFC3339Nano))
	return err
}

// childComplete records the child's conclusion.
func (b *book) childComplete(childID, status, summary string, now time.Time) error {
	if b == nil || b.db == nil {
		return fmt.Errorf("book is not open")
	}
	_, err := b.db.Exec(
		`UPDATE child_results SET status=?, summary=?, created_at=? WHERE child_id=?`,
		status, summary, now.UTC().Format(time.RFC3339Nano), childID)
	return err
}

// childPending returns the finished, not yet consumed children of a task.
func (b *book) childPending(taskID string) ([]childResult, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("book is not open")
	}
	rows, err := b.db.Query(
		`SELECT child_id, task_id, role, status, summary FROM child_results WHERE task_id=? AND consumed=0 AND status IN ('done','failed') ORDER BY created_at`,
		taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]childResult, 0, 4)
	for rows.Next() {
		var row childResult
		if err := rows.Scan(&row.ChildID, &row.TaskID, &row.Role, &row.Status, &row.Summary); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// childConsume marks children as handed over to a parent turn.
func (b *book) childConsume(ids []string) error {
	if b == nil || b.db == nil {
		return fmt.Errorf("book is not open")
	}
	for _, id := range ids {
		if _, err := b.db.Exec(`UPDATE child_results SET consumed=1 WHERE child_id=?`, id); err != nil {
			return err
		}
	}
	return nil
}
