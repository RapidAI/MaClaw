package cloudagent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

const (
	cloudAdvisorMaxCallsPerTurn = 4
	cloudAdvisorTimeout         = 90 * time.Second
)

func consultAdvisorToolDef() map[string]interface{} {
	return fnTool(codingagent.AdvisorToolName, "向运行在审查模型槽（review）上的顾问咨询第二意见（只读，不读文件、不跑命令、不授予任何权限）。适用于动手前、卡住时、准备换方向时、认为完成前。", map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"question": map[string]interface{}{"type": "string", "description": "想请顾问核对的具体问题"},
			"context":  map[string]interface{}{"type": "string", "description": "需要顾问看到的关键事实（如失败输出、语义边界、权衡点），可选"},
		},
		"required": []string{"question"},
	})
}

// execConsultAdvisor runs the shared corelib/codingagent advisor contract on
// the cloud instance's review model slot (rt.maclawCfg). It never adds a
// third model slot, honestly sets SameModel when review == implement, and
// degrades cleanly to "顾问未复核" on any transport/budget failure.
func (h *agentHost) execConsultAdvisor(argsJSON string) (string, bool) {
	if h == nil || h.rt == nil || h.inst == nil {
		return "顾问未复核（云端运行时未就绪），请按你自己的判断继续推进。", false
	}
	var args struct {
		Question string `json:"question"`
		Context  string `json:"context"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "consult_advisor 参数无效", true
	}
	question := strings.TrimSpace(args.Question)
	if question == "" {
		return "consult_advisor 缺少 question 参数", true
	}
	if h.advisorCalls >= cloudAdvisorMaxCallsPerTurn {
		return fmt.Sprintf("顾问未复核（本轮咨询次数已达上限 %d 次），请按你自己的判断继续推进。", cloudAdvisorMaxCallsPerTurn), false
	}
	reviewCfg := h.rt.maclawCfg(h.inst)
	if strings.TrimSpace(reviewCfg.URL) == "" || strings.TrimSpace(reviewCfg.Model) == "" {
		return "顾问未复核（审查模型未配置），请按你自己的判断继续推进。", false
	}
	h.advisorCalls++

	sameModel := strings.EqualFold(strings.TrimSpace(reviewCfg.URL), strings.TrimSpace(h.cfg.URL)) &&
		strings.EqualFold(strings.TrimSpace(reviewCfg.Model), strings.TrimSpace(h.cfg.Model))

	planSummary := ""
	if h.plan != nil && len(h.plan.Steps) > 0 {
		planSummary = planTextOf(h.plan.Steps)
	}
	changesSummary := h.advisorChangesSummary()
	verificationSummary := h.advisorVerificationSummary()
	diffExcerpt, diffScope := h.advisorDiffExcerpt()

	userPrompt := codingagent.BuildAdvisorUserPrompt(codingagent.AdvisorRequest{
		Requirement:   h.userRequirement,
		Plan:          planSummary,
		Changes:       changesSummary,
		Diff:          diffExcerpt,
		DiffScope:     diffScope,
		Verification:  verificationSummary,
		Context:       strings.TrimSpace(args.Context),
		Question:      question,
		AdviceHistory: append([]string(nil), h.advisorHistory...),
		SameModel:     sameModel,
		AdvisorModel:  reviewCfg.Model,
	})

	parentCtx := h.turn
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	advCtx, cancel := context.WithTimeout(parentCtx, cloudAdvisorTimeout)
	defer cancel()

	messages := []interface{}{
		map[string]string{"role": "system", "content": codingagent.AdvisorSystemPrompt()},
		map[string]string{"role": "user", "content": userPrompt},
	}
	resp, err := h.rt.llmOnce(advCtx, reviewCfg, messages)
	if err != nil {
		return "顾问未复核（调用失败：" + err.Error() + "），请按你自己的判断继续推进。", false
	}
	answer := codingagent.TruncateAdvisorAdvice(responseText(resp))
	if answer == "" {
		return "顾问未复核（审查模型返回空内容），请按你自己的判断继续推进。", false
	}
	h.advisorHistory = append(h.advisorHistory, answer)
	if len(h.advisorHistory) > codingagent.AdvisorMaxAdviceEntries {
		h.advisorHistory = h.advisorHistory[len(h.advisorHistory)-codingagent.AdvisorMaxAdviceEntries:]
	}
	header := fmt.Sprintf("【顾问意见（模型：%s）】\n", reviewCfg.Model)
	if sameModel {
		header = fmt.Sprintf("【顾问自检意见（与主模型相同：%s，非独立复核）】\n", reviewCfg.Model)
	}
	return header + answer, false
}

func (h *agentHost) advisorChangesSummary() string {
	facts := h.fileChangeFactsLocked()
	if len(facts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range facts {
		status := "修改"
		if f.Created {
			status = "新建"
		} else if f.Deleted {
			status = "删除"
		}
		fmt.Fprintf(&b, "- %s %s (+%d/-%d)\n", status, f.Path, f.Added, f.Removed)
	}
	return strings.TrimSpace(b.String())
}

func (h *agentHost) advisorVerificationSummary() string {
	facts := h.verificationFacts()
	if len(facts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range facts {
		state := "通过"
		if !f.Succeeded {
			state = "失败"
		}
		timing := ""
		if !f.AfterFinalEdit {
			timing = "（早于最新修改）"
		}
		fmt.Fprintf(&b, "- [%s]%s %s\n", state, timing, f.Command)
	}
	return strings.TrimSpace(b.String())
}

func (h *agentHost) advisorDiffExcerpt() (string, string) {
	if h == nil || strings.TrimSpace(h.root) == "" {
		return "", codingagent.AdvisorDiffScopeWorkTree
	}
	ctx := h.turn
	if ctx == nil {
		ctx = context.Background()
	}
	diffText, nonGit, err := codingagent.GitDiffInspect(ctx, cloudGitDiffRunner{}, h.root, false)
	if err != nil || nonGit {
		return "", codingagent.AdvisorDiffScopeWorkTree
	}
	return diffText, codingagent.AdvisorDiffScopeWorkTree
}
