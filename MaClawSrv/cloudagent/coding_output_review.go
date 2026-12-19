package cloudagent

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// Post-turn cloud output review (plan §11.3 item 3). The cloud already has
// read-only reviewer children that conclude into child_results and reach the
// next parent turn as "Runtime child-result review" (§11.5). This file adds
// the trigger policy: after a successful coding turn that changed files, the
// cloud admits one reviewer child on the review model to check the produced
// change against the user request (and the plan, when one ran). The conclusion
// rides the existing child-result handover — one-time consumption, next turn.
//
// Red line (§11.4): the reviewer never runs on the implement model. When the
// instance has only one model slot (no implement row), review and implement
// are the same model: the check still runs on the single-slot fallback, and
// the child is told explicitly that its verdict is a same-model self-check,
// not an independent review.
//
// The gate is its own cloud switch, default off like the desktop
// coding_final_review_enabled gray gate: MACLAW_CLOUD_OUTPUT_REVIEW=on.

const cloudOutputReviewEnv = "MACLAW_CLOUD_OUTPUT_REVIEW"

// Bounds for the reviewer materials. Goal/plan/summary are clipped too;
// file and verification lists come from host facts and have no natural cap,
// so the rendered context caps them the same way the summary fields are.
const (
	cloudOutputReviewMaxFileRows     = 60
	cloudOutputReviewMaxVerifyRows   = 20
	cloudOutputReviewMaxPathRunes    = 300
	cloudOutputReviewMaxCommandRunes = 300
)

func cloudOutputReviewEnabled() bool {
	return cloudEnvTruthy(os.Getenv(cloudOutputReviewEnv))
}

const cloudOutputReviewTaskText = `你是只读复核者。本轮编码已经结束，请复核产出的改动是否覆盖了用户的请求（以及执行计划，如果有）：
- 有没有漏掉的要求、或明显越界、与请求不符的改动；
- 有没有声明已完成却缺少验证依据的结论。
只依据你读到的工作区文件、git_diff 与只读命令给出结论，不要声称自己改过文件。
结论格式：先给一句“通过”或“发现问题”，再逐条列出具体问题（涉及文件/步骤 + 事实依据）；没有问题时不要编造要求。`

// cloudOutputReviewLaunch is the admission seam; production starts the
// read-only reviewer child in the background. Tests replace it to observe the
// hand-off without a live provider.
var cloudOutputReviewLaunch = func(rt *Runtime, inst *instance, taskID, requestID, childID string, policy codingagent.ToolPolicy, task, contextText string) {
	go rt.runCloudChild(inst, taskID, requestID, childID, codingagent.RoleReviewer, policy, task, contextText)
}

type cloudOutputReviewInput struct {
	Goal         string
	FinalText    string
	PlanText     string
	Created      []string
	Modified     []string
	Changes      []codingagent.FinalAnswerFileChangeFact
	Verification []codingagent.FinalAnswerVerificationFact
}

// cloudOutputReviewContext renders the bounded materials a reviewer child
// sees. The child reads no transcript, so the request, the worker's own
// report, the changed-file list, the diff facts and the verification audit
// are spelled out here.
func cloudOutputReviewContext(in cloudOutputReviewInput) string {
	var b strings.Builder
	if goal := strings.TrimSpace(in.Goal); goal != "" {
		b.WriteString("用户请求：\n")
		b.WriteString(cloudClipRunes(goal, 2000))
		b.WriteString("\n")
	}
	if plan := strings.TrimSpace(in.PlanText); plan != "" {
		b.WriteString("\n执行计划：\n")
		b.WriteString(cloudClipRunes(plan, 1500))
		b.WriteString("\n")
	}
	if summary := strings.TrimSpace(in.FinalText); summary != "" {
		b.WriteString("\n本轮答复摘要：\n")
		b.WriteString(cloudClipRunes(summary, 2500))
		b.WriteString("\n")
	}
	type fileRow struct{ label, path string }
	fileRows := make([]fileRow, 0, len(in.Created)+len(in.Modified))
	for _, path := range in.Created {
		if p := strings.TrimSpace(path); p != "" {
			fileRows = append(fileRows, fileRow{"新建", p})
		}
	}
	for _, path := range in.Modified {
		if p := strings.TrimSpace(path); p != "" {
			fileRows = append(fileRows, fileRow{"修改", p})
		}
	}
	if len(fileRows) > 0 {
		b.WriteString("\n改动文件：\n")
		for i, row := range fileRows {
			if i >= cloudOutputReviewMaxFileRows {
				b.WriteString("- （其余文件省略）\n")
				break
			}
			b.WriteString("- " + row.label + " " + cloudClipRunes(row.path, cloudOutputReviewMaxPathRunes) + "\n")
		}
	}
	if len(in.Changes) > 0 {
		b.WriteString("\nDiff 概览：\n")
		for i, change := range in.Changes {
			if i >= cloudOutputReviewMaxFileRows {
				b.WriteString("- （其余文件省略）\n")
				break
			}
			path := cloudClipRunes(strings.TrimSpace(change.Path), cloudOutputReviewMaxPathRunes)
			switch {
			case change.Created:
				b.WriteString("- 新建 " + path)
			case change.Deleted:
				b.WriteString("- 删除 " + path)
			default:
				b.WriteString("- " + path)
			}
			if change.HasCounts {
				b.WriteString(fmt.Sprintf(" (+%d -%d)", change.Added, change.Removed))
			}
			b.WriteString("\n")
		}
	}
	if len(in.Verification) > 0 {
		b.WriteString("\n验证命令（宿主实测）：\n")
		for i, v := range in.Verification {
			if i >= cloudOutputReviewMaxVerifyRows {
				b.WriteString("- （其余验证省略）\n")
				break
			}
			state := "失败"
			if v.Succeeded {
				state = "通过"
			}
			after := ""
			if !v.AfterFinalEdit {
				after = "，但早于最终修改"
			}
			b.WriteString("- [" + state + after + "] " + cloudClipRunes(strings.TrimSpace(v.Command), cloudOutputReviewMaxCommandRunes) + "\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// cloudOutputReviewSameModelNote marks a single-slot fallback honestly: the
// reviewer ran on the same model that produced the change, so its verdict is
// a self-check and must not be read as an independent review.
func cloudOutputReviewSameModelNote(contextText string, sameModel bool) string {
	contextText = strings.TrimSpace(contextText)
	if !sameModel {
		return contextText
	}
	if contextText != "" {
		contextText += "\n\n"
	}
	return contextText + "注意：本次复核与编码使用同一模型（同款），属于单槽回落的自审，不计独立复核。"
}

func cloudOutputReviewChangedFiles(in cloudOutputReviewInput) (created, modified []string, total int) {
	seen := map[string]bool{}
	for _, path := range in.Created {
		path = strings.TrimSpace(path)
		if path != "" && !seen[path] {
			seen[path] = true
			created = append(created, path)
		}
	}
	for _, path := range in.Modified {
		path = strings.TrimSpace(path)
		if path != "" && !seen[path] {
			seen[path] = true
			modified = append(modified, path)
		}
	}
	// A change fact for a file the explicit list missed still counts: the
	// turn did modify the workspace.
	for _, change := range in.Changes {
		path := strings.TrimSpace(change.Path)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		if change.Created {
			created = append(created, path)
		} else {
			modified = append(modified, path)
		}
	}
	return created, modified, len(created) + len(modified)
}

// cloudOutputReviewSkipReason answers why a turn would not trigger the review.
// Empty means eligible. Used by the caller and pinned by tests.
func cloudOutputReviewSkipReason(in cloudOutputReviewInput) string {
	_, _, total := cloudOutputReviewChangedFiles(in)
	if total == 0 {
		return "no_files_changed"
	}
	return ""
}

// maybeLaunchCloudOutputReview admits one read-only reviewer child when the
// gate is on and the finished turn changed files. Returns true when a child
// was admitted. Advisory only: it never blocks or changes the turn outcome.
func (rt *Runtime) maybeLaunchCloudOutputReview(inst *instance, taskID, requestID string, in cloudOutputReviewInput) bool {
	if rt == nil || inst == nil || inst.book == nil {
		return false
	}
	if !cloudOutputReviewEnabled() {
		return false
	}
	if cloudOutputReviewSkipReason(in) != "" {
		return false
	}
	created, modified, _ := cloudOutputReviewChangedFiles(in)
	policy, err := cloudChildRolePolicy(codingagent.RoleReviewer)
	if err != nil {
		return false
	}
	contextText := cloudOutputReviewSameModelNote(
		cloudOutputReviewContext(in),
		cloudSameModelPair(rt.cloudChildCfg(inst), rt.implementCfg(inst)),
	)
	childID := newID("cor_")
	if err := inst.book.childAdmit(taskID, childID, string(codingagent.RoleReviewer), time.Now()); err != nil {
		slog.Warn("cloudagent output review admit failed",
			slog.String("instance", inst.meta.ID),
			slog.String("task", taskID),
			slog.Any("err", err))
		return false
	}
	slog.Info("cloudagent output review admitted",
		slog.String("instance", inst.meta.ID),
		slog.String("task", taskID),
		slog.String("child", childID),
		slog.Int("files", len(created)+len(modified)))
	cloudOutputReviewLaunch(rt, inst, taskID, requestID, childID, policy, cloudOutputReviewTaskText, contextText)
	return true
}
