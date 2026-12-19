package cloudagent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agent/toolargs"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// The coding workbench plan mirrors the desktop flow: one planner call judges
// whether a request needs a step list, the plan waits on a confirmation card,
// and the approved run reports progress through update_plan_step. The record
// lives in the book so a watch snapshot (and a srv restart) restores it.

type planStep struct {
	Index       int    `json:"index"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Summary     string `json:"summary,omitempty"`
	UpdatedUnix int64  `json:"updated_unix,omitempty"`
}

const (
	planStatePending  = "pending"  // gate card is up, request is parked
	planStateApproved = "approved" // user confirmed; next turn runs the request
	planStateSkipped  = "skipped"  // user asked to run without the plan
	planStateRejected = "rejected" // user cancelled; next turn only says so
	planStateRunning  = "executing"
	planStateDone     = "done"
	planStateFailed   = "failed"
)

type planRecord struct {
	State       string     `json:"state"`
	Request     string     `json:"request"`
	Restatement string     `json:"restatement"`
	Plan        string     `json:"plan"`
	Steps       []planStep `json:"steps"`
	// Coverage is the pre-approval requirement coverage table (nil when the
	// cloud coverage gate is off or never ran for this plan).
	Coverage *planCoverageRecord `json:"coverage,omitempty"`
	Revision int                 `json:"revision"`
}

// --- book persistence ---

func (b *book) planLoad(taskID string) (*planRecord, error) {
	var rec planRecord
	var steps, coverage string
	err := b.db.QueryRow(`SELECT state, request, restatement, plan, steps, coverage, revision FROM plan_state WHERE task_id = ?`, taskID).
		Scan(&rec.State, &rec.Request, &rec.Restatement, &rec.Plan, &steps, &coverage, &rec.Revision)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(steps), &rec.Steps)
	if strings.TrimSpace(coverage) != "" {
		var cov planCoverageRecord
		if json.Unmarshal([]byte(coverage), &cov) == nil {
			rec.Coverage = &cov
		}
	}
	return &rec, nil
}

func (b *book) planLoadOrNil(taskID string) *planRecord {
	rec, err := b.planLoad(taskID)
	if err != nil {
		return nil
	}
	return rec
}

func (b *book) planSave(taskID string, rec *planRecord) error {
	steps, err := json.Marshal(rec.Steps)
	if err != nil {
		return err
	}
	coverage := ""
	if rec.Coverage != nil {
		raw, cerr := json.Marshal(rec.Coverage)
		if cerr != nil {
			return cerr
		}
		coverage = string(raw)
	}
	_, err = b.db.Exec(`INSERT INTO plan_state (task_id, state, request, restatement, plan, steps, coverage, revision, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET state = excluded.state, request = excluded.request,
			restatement = excluded.restatement, plan = excluded.plan, steps = excluded.steps,
			coverage = excluded.coverage, revision = excluded.revision, updated_at = excluded.updated_at`,
		taskID, rec.State, rec.Request, rec.Restatement, rec.Plan, string(steps), coverage, rec.Revision, formatTS(time.Now()))
	return err
}

func (b *book) planClear(taskID string) error {
	_, err := b.db.Exec(`DELETE FROM plan_state WHERE task_id = ?`, taskID)
	return err
}

// planPendingTask returns the task whose plan gate is still open, newest
// first. A bare send carries no task id, and the pending gate is exactly
// the state where no turn is running — so the running-task fallback in
// sendCoding cannot find it.
func (b *book) planPendingTask() string {
	var taskID string
	_ = b.db.QueryRow(`SELECT task_id FROM plan_state WHERE state = ? ORDER BY updated_at DESC LIMIT 1`,
		planStatePending).Scan(&taskID)
	return taskID
}

// planGateTask finds the newest plan a gate command can still act on. An
// approved/failed/executing record is not pending anymore, but it is still
// the task a bare "按计划开始" means; requiring pending here strands retries
// after a restart on a brand-new empty task. Terminal records are only a
// fallback: they make a duplicate click a harmless no-op instead of a new
// empty task, but they must not hide an older failed plan that can retry.
func (b *book) planGateTask() string {
	taskID, _ := b.planGateTaskActionable()
	return taskID
}

// planGateTaskActionable also reports whether the result can actually consume
// the command. That distinction matters while another task is running: an
// actionable gate wins over the running-task fallback, but a merely terminal
// record must not capture ordinary approval-shaped text from the live task.
func (b *book) planGateTaskActionable() (taskID string, actionable bool) {
	rows, err := b.db.Query(`SELECT task_id, state, steps FROM plan_state ORDER BY updated_at DESC`)
	if err != nil {
		return "", false
	}
	defer rows.Close()
	fallback := ""
	for rows.Next() {
		var taskID, state, stepsRaw string
		if err := rows.Scan(&taskID, &state, &stepsRaw); err != nil {
			continue
		}
		if fallback == "" {
			fallback = taskID
		}
		actionable := false
		switch state {
		case planStatePending, planStateApproved, planStateRunning, planStateFailed:
			actionable = true
		case planStateDone:
			var steps []planStep
			if json.Unmarshal([]byte(stepsRaw), &steps) == nil {
				for i := range steps {
					if steps[i].Status == "failed" {
						actionable = true
						break
					}
				}
			}
		}
		if actionable {
			return taskID, true
		}
	}
	return fallback, false
}

// --- plan answers ---

const (
	planAnswerApprove = "approve"
	planAnswerSkip    = "skip"
	planAnswerReject  = "reject"
)

// parsePlanAnswer recognizes the gate card's commands and their typed
// equivalents. Words the commit gate owns (仅这一次/本任务内允许/拒绝) are
// checked elsewhere; 拒绝 doubles as a plan rejection only while a plan is
// actually parked, which is the only caller of this.
func parsePlanAnswer(text string) string {
	norm := strings.Join(strings.Fields(strings.TrimSpace(text)), "")
	norm = strings.TrimRight(norm, "。.!！?？")
	switch norm {
	case "按计划开始", "按计划执行", "按计划实施", "按计划做", "开始执行", "开始吧", "按这个计划":
		return planAnswerApprove
	case "不用计划，直接做", "不用计划,直接做", "不用计划直接做", "不要计划，直接做", "不要计划直接做",
		"跳过计划", "跳过计划，直接做", "跳过计划直接做", "直接做", "直接开始", "不需要计划", "不需要计划，直接做":
		return planAnswerSkip
	case "取消这个计划", "取消计划", "取消", "不要做了", "不用做了", "拒绝":
		return planAnswerReject
	}
	return ""
}

// --- planner (one non-streaming model call per unplanned coding turn) ---

const planPrompt = `你是编程任务的规划器。只输出一个 JSON 对象，不要输出其它内容：
{"restatement":"一句话概括用户要做什么","needs_plan":true,"steps":[{"title":"短标题","summary":"这一步做什么"}]}
规则：
- needs_plan 仅当请求需要多步代码改动、新建项目或跨文件修改时才为 true；回答问题、查看代码、运行已有程序、单点小修改一律为 false。
- needs_plan 为 true 时给出 2 到 6 个步骤，title 不超过 15 个字。
- restatement 用一句话说出要做什么，不要描述过程。`

type planDecision struct {
	Restatement string
	NeedsPlan   bool
	Steps       []planStep
}

// planDecisionFor asks the model once whether this request warrants a plan.
// A failed call fails open (no gate) — the turn then runs directly, the same
// fallback the desktop uses when its classifier is unavailable.
func cloudPlanSystemPrompt() string {
	return agent.AppendResponseLanguageRules(planPrompt, "")
}

func (rt *Runtime) planDecisionFor(ctx context.Context, inst *instance, cfg corelib.MaclawLLMConfig, text string) planDecision {
	messages := []interface{}{
		map[string]any{"role": "system", "content": cloudPlanSystemPrompt()},
		map[string]any{"role": "user", "content": text},
	}
	resp, err := rt.llmOnce(withInstance(ctx, inst.meta.ID), cfg, messages)
	if err != nil || resp == nil {
		return planDecision{}
	}
	return parsePlanDecision(responseText(resp))
}

// llmOnce is the non-streaming counterpart of the loop's protocol dispatch.
func (rt *Runtime) llmOnce(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}) (*llm.Response, error) {
	if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		return llm.DoResponsesAPIRequest(ctx, cfg, messages, rt.httpClient)
	}
	if strings.EqualFold(cfg.Protocol, "anthropic") {
		return llm.DoAnthropicRequest(ctx, cfg, messages, nil, rt.httpClient)
	}
	return llm.DoOpenAIRequest(ctx, cfg, messages, nil, rt.httpClient)
}

func responseText(resp *llm.Response) string {
	if resp == nil {
		return ""
	}
	for _, choice := range resp.Choices {
		if text := strings.TrimSpace(choice.Message.Content); text != "" {
			return text
		}
	}
	return ""
}

// cloudDecodeLastJSONObject scans raw for JSON objects that decode into T and
// satisfy accept, returning the LAST accepted one. Slicing from the first "{"/
// to the last "}" failed whenever a trailing explanation contained a brace
// (the slice spanned prose and a valid answer was dropped) and could take an
// echoed example object over the real answer. The answer comes last in both
// shapes, so the last accepted object is the one to trust.
func cloudDecodeLastJSONObject[T any](raw string, accept func(T) bool) (T, bool) {
	var best T
	found := false
	rest := strings.TrimSpace(raw)
	for rest != "" {
		i := strings.Index(rest, "{")
		if i < 0 {
			break
		}
		var candidate T
		dec := json.NewDecoder(strings.NewReader(rest[i:]))
		if err := dec.Decode(&candidate); err == nil && (accept == nil || accept(candidate)) {
			best, found = candidate, true
		}
		rest = rest[i+1:]
	}
	return best, found
}

type planDecisionPayload struct {
	Restatement   string `json:"restatement"`
	Understanding string `json:"understanding"`
	NeedsPlan     *bool  `json:"needs_plan"`
	Steps         []struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	} `json:"steps"`
}

// parsePlanDecision tolerates the model wrapping the object in prose or a
// code fence and accepts a few key aliases. It scans every "{" and keeps the
// last object carrying a recognized field, so trailing prose with braces or a
// leading schema example cannot break the answer.
func parsePlanDecision(text string) planDecision {
	raw, ok := cloudDecodeLastJSONObject(text, func(p planDecisionPayload) bool {
		return strings.TrimSpace(p.Restatement) != "" || strings.TrimSpace(p.Understanding) != "" || p.NeedsPlan != nil || len(p.Steps) > 0
	})
	if !ok {
		return planDecision{}
	}
	decision := planDecision{Restatement: strings.TrimSpace(raw.Restatement)}
	if decision.Restatement == "" {
		decision.Restatement = strings.TrimSpace(raw.Understanding)
	}
	for i, step := range raw.Steps {
		title := strings.TrimSpace(step.Title)
		if title == "" || i >= 6 {
			continue
		}
		decision.Steps = append(decision.Steps, planStep{
			Index:   len(decision.Steps) + 1,
			Title:   title,
			Status:  "pending",
			Summary: strings.TrimSpace(step.Summary),
		})
	}
	if raw.NeedsPlan != nil {
		decision.NeedsPlan = *raw.NeedsPlan && len(decision.Steps) > 0
	} else {
		decision.NeedsPlan = len(decision.Steps) > 0
	}
	return decision
}

func planTextOf(steps []planStep) string {
	var lines []string
	for _, step := range steps {
		lines = append(lines, fmt.Sprintf("T%d %s", step.Index, step.Title))
	}
	return strings.Join(lines, "\n")
}

// --- workbench publication ---

// workbenchPayload is the RemoteWorkbenchState the frontend checklist reads.
// A nil record still emits the empty shape so a cleared plan retracts the bar.
func workbenchPayload(rec *planRecord) map[string]any {
	steps := []map[string]any{}
	if rec != nil {
		for _, step := range rec.Steps {
			row := map[string]any{
				"index":   step.Index,
				"title":   step.Title,
				"status":  step.Status,
				"summary": step.Summary,
			}
			if step.UpdatedUnix > 0 {
				row["updated_unix"] = step.UpdatedUnix
			}
			steps = append(steps, row)
		}
	}
	payload := map[string]any{
		"execution_plan":          "",
		"requirement_restatement": "",
		"pending_approval":        false,
		"steps_revision":          0,
		"step_statuses":           steps,
	}
	if rec == nil {
		return payload
	}
	executionPlan := rec.Plan
	if banner := cloudPlanCoverageBanner(rec.Coverage); banner != "" {
		executionPlan = banner + "\n\n" + executionPlan
	}
	payload["execution_plan"] = executionPlan
	payload["requirement_restatement"] = rec.Restatement
	payload["pending_approval"] = rec.State == planStatePending
	payload["steps_revision"] = rec.Revision
	if rec.Coverage != nil {
		rows := make([]map[string]any, 0, len(rec.Coverage.Items))
		for _, item := range rec.Coverage.Items {
			rows = append(rows, map[string]any{
				"requirement": item.Requirement,
				"step":        item.Step,
				"gap":         item.Gap,
			})
		}
		payload["plan_coverage"] = rows
		payload["plan_coverage_meta"] = map[string]any{
			"model":      rec.Coverage.Model,
			"same_model": rec.Coverage.SameModel,
			"rewritten":  rec.Coverage.Rewritten,
			"unchecked":  rec.Coverage.Unchecked,
		}
	}
	switch rec.State {
	case planStateRunning:
		payload["execution_status"] = "running"
	case planStateFailed:
		payload["execution_status"] = "failed"
	}
	return payload
}

func (rt *Runtime) publishWorkbench(inst *instance, taskID, requestID string, rec *planRecord) {
	rt.publish(inst, taskID, requestID, "workbench_steps", "", map[string]any{"workbench": workbenchPayload(rec)})
}

// workbenchSnapshot is the watch-reply copy — rebuilt from the book so it
// also survives a srv restart, which lanes do not.
func (rt *Runtime) workbenchSnapshot(inst *instance, taskID string) map[string]any {
	if inst == nil || inst.book == nil || strings.TrimSpace(taskID) == "" {
		return nil
	}
	rec := inst.book.planLoadOrNil(taskID)
	if rec == nil {
		return nil
	}
	return workbenchPayload(rec)
}

// --- gate ---

// planTerminal is the confirmation card parked on the gate response. Its
// commands are the exact strings parsePlanAnswer recognizes.
func planTerminal(taskID string) map[string]any {
	return map[string]any{
		"text":         "我先把这次任务拆成了执行计划，确认后开始实施。",
		"confirmation": map[string]any{"id": "plan-approval;" + taskID},
		"actions": []map[string]string{
			{"label": "开始执行", "command": "按计划开始"},
			{"label": "跳过计划", "command": "不用计划，直接做"},
			{"label": "取消", "command": "取消这个计划"},
		},
	}
}

// routePlanAnswer applies a gate answer before the turn is begun. It returns
// true when the text was a plan decision and the record moved on; the caller
// then runs (or refuses) rec.Request inside the new turn.
func (rt *Runtime) routePlanAnswer(inst *instance, taskID, text string) {
	if inst == nil || inst.book == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	rec := inst.book.planLoadOrNil(taskID)
	if rec == nil || rec.State != planStatePending {
		return
	}
	switch parsePlanAnswer(text) {
	case planAnswerApprove:
		rec.State = planStateApproved
	case planAnswerSkip:
		rec.State = planStateSkipped
	case planAnswerReject:
		rec.State = planStateRejected
	default:
		// A plain message while the gate is open drops the parked plan — the
		// new request plans for itself inside its own turn. Publish the empty
		// payload here: when that request needs no plan, no workbench_steps
		// frame follows, and without this retract the viewer would hold the
		// open gate card forever.
		_ = inst.book.planClear(taskID)
		rt.publishWorkbench(inst, taskID, "", nil)
		return
	}
	_ = inst.book.planSave(taskID, rec)
	// The decided payload already closes the gate on screen —
	// pending_approval flips false — instead of waiting for the turn's own
	// publish a moment later.
	rt.publishWorkbench(inst, taskID, "", rec)
}

// --- update_plan_step ---

func normalizePlanStepStatus(status string) string {
	// Trailing sentence punctuation is a shape models emit on status words
	// ("running.", "完成。").
	normalized := strings.Trim(strings.ToLower(strings.TrimSpace(status)), "。.!！?？,，;；")
	switch normalized {
	case "running", "in_progress", "in-progress", "in progress", "started", "进行中", "执行中", "运行中", "开始":
		return "running"
	case "passed", "pass", "done", "completed", "success", "完成", "已完成", "通过", "成功":
		return "passed"
	case "failed", "fail", "error", "verify_failed", "失败", "出错", "错误":
		return "failed"
	case "skipped", "skip", "cancelled", "canceled", "跳过", "已跳过", "取消":
		return "skipped"
	}
	return ""
}

// planStepIndexKeys are the argument names models use for the step number.
// index is the declared one; the rest are the aliases weak models emit.
var planStepIndexKeys = []string{"index", "step", "step_index", "step_number"}

// planStepArgIndex reads the step number in the shapes models actually send:
// a JSON number, a numeric string ("2"), a T-prefixed title ("T2"), 第2步,
// or a placeholder copied verbatim from the prompt (<步骤号>). The last case
// returns 0 so the cursor fallback can apply the status to the current step
// instead of rejecting the call and teaching the model to repeat it.
func planStepArgIndex(args map[string]any) int {
	for _, key := range planStepIndexKeys {
		if index := toolargs.Int(args, key, 0); index > 0 {
			return index
		}
	}
	for _, key := range planStepIndexKeys {
		if index := firstIntToken(toolargs.String(args, key)); index > 0 {
			return index
		}
	}
	return 0
}

// firstIntToken pulls the first integer out of a label such as "T2",
// "第2步" or "step 3". Callers only reach it after numeric strings failed.
func firstIntToken(raw string) int {
	start := -1
	for i, r := range raw {
		if r >= '0' && r <= '9' {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			value, _ := strconv.Atoi(raw[start:i])
			return value
		}
	}
	if start >= 0 {
		value, _ := strconv.Atoi(raw[start:])
		return value
	}
	return 0
}

// planStepCursorIndex resolves a status-only call to the step the plan
// cursor points at: the running row, else the first row still open. Reports
// come in plan order, so a status with no step number can only mean the
// cursor; the alternative is rejecting the call and watching the model
// repeat it.
func planStepCursorIndex(rec *planRecord) int {
	if rec == nil {
		return 0
	}
	for _, step := range rec.Steps {
		if step.Status == "running" {
			return step.Index
		}
	}
	for _, step := range rec.Steps {
		if step.Status == "pending" || step.Status == "failed" {
			return step.Index
		}
	}
	return 0
}

func planStepUsageHint(rec *planRecord) string {
	if rec == nil || len(rec.Steps) == 0 {
		return `请用 {"index":1,"status":"running"}，其中 index 是计划里的数字步骤号，status 用 running、passed、failed 或 skipped`
	}
	labels := make([]string, 0, len(rec.Steps))
	for _, step := range rec.Steps {
		labels = append(labels, fmt.Sprintf("T%d %s", step.Index, step.Title))
	}
	example := rec.Steps[0].Index
	if example <= 0 {
		example = 1
	}
	return fmt.Sprintf("请用数字步骤号指定要更新哪一步：%s；例如 {\"index\":%d,\"status\":\"running\"}，status 用 running、passed、failed 或 skipped",
		strings.Join(labels, "；"), example)
}

func (rt *Runtime) execUpdatePlanStep(inst *instance, taskID, requestID, argsJSON string) (string, bool) {
	rec := inst.book.planLoadOrNil(taskID)
	if rec == nil || rec.State != planStateRunning {
		return "当前没有正在执行的计划", true
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || args == nil {
		// The prompt names the argument format; a plain-text retry of the
		// instruction (or a bare null) is not a step update.
		return planStepUsageHint(rec), true
	}
	status := normalizePlanStepStatus(toolargs.String(args, "status"))
	if status == "" {
		return "status 只能是 running、passed、failed 或 skipped", true
	}
	index := planStepArgIndex(args)
	if index <= 0 {
		// The model named the status but not a usable step number. The plan
		// has one cursor, so apply the status to it instead of rejecting the
		// call: a rejected call only teaches a weak model to repeat the same
		// invalid arguments.
		index = planStepCursorIndex(rec)
		if index > 0 {
			// The call succeeded without naming a step. Keep the substitution
			// visible in diagnostics: the raw args are the only record of the
			// shape the model emitted.
			slog.Debug("cloudagent plan step follows cursor",
				slog.String("instance", inst.meta.ID),
				slog.String("task", taskID),
				slog.String("status", status),
				slog.Int("index", index),
				slog.String("args", collapseToolDetail(argsJSON)))
		}
	}
	if index <= 0 {
		return planStepUsageHint(rec), true
	}
	now := time.Now().Unix()
	found := false
	for i := range rec.Steps {
		if rec.Steps[i].Index != index {
			continue
		}
		if status == "running" {
			// One step runs at a time: starting a later one settles the
			// previous running row instead of leaving two spinners.
			for j := range rec.Steps[:i] {
				if rec.Steps[j].Status == "running" {
					rec.Steps[j].Status = "passed"
					rec.Steps[j].UpdatedUnix = now
				}
			}
		}
		rec.Steps[i].Status = status
		if summary := strings.TrimSpace(toolargs.String(args, "summary")); summary != "" {
			rec.Steps[i].Summary = summary
		}
		rec.Steps[i].UpdatedUnix = now
		found = true
		break
	}
	if !found {
		return fmt.Sprintf("计划里没有 T%d。%s", index, planStepUsageHint(rec)), true
	}
	rec.Revision++
	if err := inst.book.planSave(taskID, rec); err != nil {
		return err.Error(), true
	}
	rt.publishWorkbench(inst, taskID, requestID, rec)
	return fmt.Sprintf("已更新 T%d → %s", index, status), false
}

// settlePlan closes the cursor the turn left: a successful reply passes the
// running step, a failed reply marks it failed. Called once the model's turn
// is over so no row spins forever.
func (rt *Runtime) settlePlan(inst *instance, taskID, requestID string, asError bool) {
	if inst == nil || inst.book == nil {
		return
	}
	rec := inst.book.planLoadOrNil(taskID)
	if rec == nil || rec.State != planStateRunning {
		return
	}
	now := time.Now().Unix()
	for i := range rec.Steps {
		if rec.Steps[i].Status != "running" {
			continue
		}
		if asError {
			rec.Steps[i].Status = "failed"
		} else {
			rec.Steps[i].Status = "passed"
		}
		rec.Steps[i].UpdatedUnix = now
	}
	hasFailed := false
	for i := range rec.Steps {
		if rec.Steps[i].Status == "failed" {
			hasFailed = true
			break
		}
	}
	for i := range rec.Steps {
		if rec.Steps[i].Status != "pending" || asError || hasFailed {
			continue
		}
		// A cleanly finished turn must not leave a stale pending row in a
		// done plan: the model ended the work without touching it, which is
		// a skip, not a step still to come. When any row failed the plan is
		// not done, so the untouched tail remains honestly pending instead.
		rec.Steps[i].Status = "skipped"
		rec.Steps[i].UpdatedUnix = now
	}
	if asError || hasFailed {
		rec.State = planStateFailed
	} else {
		rec.State = planStateDone
	}
	rec.Revision++
	if err := inst.book.planSave(taskID, rec); err != nil {
		return
	}
	rt.publishWorkbench(inst, taskID, requestID, rec)
}
