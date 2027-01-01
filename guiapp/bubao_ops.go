package guiapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// 布宝的运维执行循环。
//
// 借鉴 Bunny 的做法：管家不是「把话转给模型就完了」，而是——
//
//   - 宿主给出事实和边界：目录（BubaoDataCatalog）是布宝能做的全部动作，
//     模型只在登记过的动作里规划，没登记的它调不动；
//   - 宿主执行、校验：动作由宿主去跑，配置写后有读回核对与回滚，异常进台账；
//   - 有界循环：最多几轮、每轮几个动作、全程动作有上限，不让模型无限试；
//   - 确认门：删除、密钥、部署、花钱这类动作停下来等人点头（pending token），
//     模型自己写的 confirm 不算数，只有人点过确认才执行；
//   - 模型不可用或没接手时如实返回 not_handled，交给前端走原来的派活路径。

const (
	// bubaoOpsTimeout 是一次模型规划调用的上限。
	bubaoOpsTimeout = 25 * time.Second
	// bubaoOpsTurnTimeout 是一整个运维回合的上限。
	bubaoOpsTurnTimeout = 100 * time.Second
	// bubaoOpsMaxRounds 是一次运维回合最多问模型几次。
	bubaoOpsMaxRounds = 5
	// bubaoOpsMaxActionsPerRound 是每轮最多执行几个动作（支持批量停止/删除任务）。
	bubaoOpsMaxActionsPerRound = 20
	// bubaoOpsMaxActionsTotal 是一整个回合最多执行几个动作。
	bubaoOpsMaxActionsTotal = 40
	// bubaoOpsObservationMaxRunes 是回填给模型的动作结果长度上限（足够容纳百条任务清单）。
	bubaoOpsObservationMaxRunes = 12000
	// bubaoOpsReplyMaxRunes 是给用户看的回复长度上限。
	bubaoOpsReplyMaxRunes = 1200
	// bubaoOpsPendingTTL 是待确认动作的有效期。
	bubaoOpsPendingTTL = 10 * time.Minute
)

// 运维回合的状态。
const (
	// bubaoOpsStatusDone 办完了。
	bubaoOpsStatusDone = "done"
	// bubaoOpsStatusNeedsConfirm 停在确认门上等用户点头。
	bubaoOpsStatusNeedsConfirm = "needs_confirm"
	// bubaoOpsStatusFailed 没办成（照实说原因）。
	bubaoOpsStatusFailed = "failed"
	// bubaoOpsStatusNotHandled 模型没接手，调用方走回退路径。
	bubaoOpsStatusNotHandled = "not_handled"
)

const (
	// bubaoOpsIncidentActionFailed 是运维动作没做成的异常种类。
	bubaoOpsIncidentActionFailed = "ops_action_failed"
	// bubaoOpsIncidentTurnFailed 是整个运维回合没处理完的异常种类。
	bubaoOpsIncidentTurnFailed = "ops_turn_failed"
)

// BubaoOpsStep 是模型规划出来的一个动作。
//
// 字段和 BubaoDataReadRequest / BubaoDataWriteRequest 对齐：模型只填它
// 要什么，怎么执行由宿主决定（mode 也不作数 —— 读/写由目录里的动作定）。
type BubaoOpsStep struct {
	Mode        string                 `json:"mode,omitempty"`
	Action      string                 `json:"action"`
	ID          string                 `json:"id,omitempty"`
	Name        string                 `json:"name,omitempty"`
	Description string                 `json:"description,omitempty"`
	WorkingDir  string                 `json:"working_dir,omitempty"`
	Provider    string                 `json:"provider,omitempty"`
	Model       string                 `json:"model,omitempty"`
	SSHHost     string                 `json:"ssh_host,omitempty"`
	SSHUser     string                 `json:"ssh_user,omitempty"`
	SSHPort     int                    `json:"ssh_port,omitempty"`
	SSHWorkDir  string                 `json:"ssh_work_dir,omitempty"`
	Content     string                 `json:"content,omitempty"`
	Tags        []string               `json:"tags,omitempty"`
	Category    string                 `json:"category,omitempty"`
	Query       string                 `json:"query,omitempty"`
	Fields      map[string]interface{} `json:"fields,omitempty"`
	Entry       map[string]interface{} `json:"entry,omitempty"`
	Kind        string                 `json:"kind,omitempty"`
	Limit       int                    `json:"limit,omitempty"`
	Detail      string                 `json:"detail,omitempty"`
	Targets     []string               `json:"targets,omitempty"`
	Confirm     bool                   `json:"confirm,omitempty"`
}

// BubaoOpsMentionedTask 是用户在输入框中通过 @ 明确点名的任务目标。
type BubaoOpsMentionedTask struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	ProjectPath string `json:"project_path"`
	Status      string `json:"status,omitempty"`
	WorkingDir  string `json:"working_dir,omitempty"`
}

// BubaoOpsTurnRequest 是用户这一轮的请求。
type BubaoOpsTurnRequest struct {
	// Text 是用户说的话。
	Text string `json:"text"`
	// Lang 是界面语言（回复用同一种语言）。
	Lang string `json:"lang,omitempty"`
	// MentionedTasks 是用户通过 @ 明确指定的任务列表（可选）。
	MentionedTasks []BubaoOpsMentionedTask `json:"mentioned_tasks,omitempty"`
	// FilePaths 是用户随消息附带的本地文件/图片路径（可选，供知识库导入使用）。
	FilePaths []string `json:"file_paths,omitempty"`
}

// BubaoOpsStepResult 是一个动作的执行结果。
type BubaoOpsStepResult struct {
	Action  string `json:"action"`
	Mode    string `json:"mode,omitempty"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Error   string `json:"error,omitempty"`
}

// BubaoOpsTurnResult 是一个运维回合的结果。
type BubaoOpsTurnResult struct {
	// Handled 是布宝接下了这一轮没有（false 时调用方走回退路径）。
	Handled bool `json:"handled"`
	// Status 是 done / needs_confirm / failed / not_handled。
	Status string `json:"status"`
	// Reply 是给用户看的那句话。
	Reply string `json:"reply,omitempty"`
	// Steps 是这一轮已经执行的动作结果。
	Steps []BubaoOpsStepResult `json:"steps,omitempty"`
	// PendingToken 是确认门用的令牌（Status == needs_confirm 时有值）。
	PendingToken string `json:"pending_token,omitempty"`
	// PendingActions 是等用户点头才做的动作。
	PendingActions []BubaoOpsStep `json:"pending_actions,omitempty"`
}

// bubaoOpsPlan 是模型一次回答的结构。
type bubaoOpsPlan struct {
	Handled *bool          `json:"handled"`
	Reply   string         `json:"reply"`
	Actions []BubaoOpsStep `json:"actions"`
}

// bubaoOpsPendingProposal 是等用户确认的动作提案。
type bubaoOpsPendingProposal struct {
	token     string
	actions   []BubaoOpsStep
	reply     string
	createdAt time.Time
}

// bubaoOpsPendingStore 存待确认的提案（进程内，有 TTL，单次使用）。
var bubaoOpsPendingStore = struct {
	sync.Mutex
	items map[string]*bubaoOpsPendingProposal
}{items: map[string]*bubaoOpsPendingProposal{}}

// 模型调用与模型配置的测试接缝。
var (
	bubaoOpsLLMConfigFn = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
		return a.bubaoReplyLLMConfig(availability)
	}
	bubaoOpsAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}) (string, error) {
		traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-ops"})
		client := &http.Client{Timeout: bubaoOpsTimeout}
		resp, err := doSimpleLLMRequest(traceCtx, cfg, messages, client, bubaoOpsTimeout)
		if err != nil {
			return "", err
		}
		if resp == nil {
			return "", errors.New("bubao ops: empty response")
		}
		return resp.Content, nil
	}
)

// BubaoOpsTurn 跑一个受控的运维回合。
//
// 读动作直接执行并把结果回填给模型；写动作在目录里登记过才执行，执行后
// 由宿主校验；碰到要确认的动作就停下、生成 pending token，等用户点头。
func (a *App) BubaoOpsTurn(req BubaoOpsTurnRequest) (result BubaoOpsTurnResult) {
	if a == nil {
		return BubaoOpsTurnResult{Handled: false, Status: bubaoOpsStatusNotHandled}
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return BubaoOpsTurnResult{Handled: false, Status: bubaoOpsStatusNotHandled}
	}
	ctx, cancel := context.WithTimeout(context.Background(), bubaoOpsTurnTimeout)
	defer cancel()
	messages := []interface{}{
		map[string]string{"role": "system", "content": bubaoOpsSystemPrompt()},
		map[string]string{"role": "user", "content": bubaoOpsUserPromptWithFiles(text, req.Lang, req.MentionedTasks, req.FilePaths)},
	}
	result = BubaoOpsTurnResult{Handled: true}
	defer func() {
		log.Printf("[bubao] ops turn handled=%t status=%s steps=%d pending=%d", result.Handled, result.Status, len(result.Steps), len(result.PendingActions))
	}()
	totalActions := 0
	lastReply := ""
	var imageMarkers []string
	for round := 1; round <= bubaoOpsMaxRounds; round++ {
		raw, err := a.bubaoOpsCallLLM(ctx, messages)
		if err != nil {
			if round == 1 {
				// 模型不可用不算办砸了：这一轮交给老路径，用户照常能派活。
				return BubaoOpsTurnResult{Handled: false, Status: bubaoOpsStatusNotHandled}
			}
			a.bubaoOpsConcludeInterrupted(&result, lastReply, "模型没回上来："+clipBubaoRunes(err.Error(), 160), err.Error())
			result.Reply = appendBubaoImageMarkers(result.Reply, imageMarkers)
			return result
		}
		plan, err := parseBubaoOpsPlan(raw)
		if err != nil {
			if round == 1 {
				return BubaoOpsTurnResult{Handled: false, Status: bubaoOpsStatusNotHandled}
			}
			a.bubaoOpsConcludeInterrupted(&result, lastReply, "模型的回答我没看懂："+clipBubaoRunes(err.Error(), 160), err.Error())
			result.Reply = appendBubaoImageMarkers(result.Reply, imageMarkers)
			return result
		}
		if round == 1 && (plan.Handled == nil || !*plan.Handled) {
			return BubaoOpsTurnResult{Handled: false, Status: bubaoOpsStatusNotHandled}
		}
		if round > 1 && plan.Handled != nil && !*plan.Handled && !bubaoOpsStepsHaveWrite(result.Steps) {
			// 先做了只读探测，再判断需要新开业务任务：只要还没落过任何写操作，
			// 就交回宿主创建新任务，而不是把模型拒绝句当成“已办完”回给用户。
			return BubaoOpsTurnResult{Handled: false, Status: bubaoOpsStatusNotHandled}
		}
		if reply := strings.TrimSpace(plan.Reply); reply != "" {
			lastReply = reply
		}
		if len(plan.Actions) == 0 {
			// 第一轮一个动作都没做却声称办好了：没有宿主执行过的事实作依据，
			// 不能当成办完 —— 交回老路径，不让模型空口报成。
			if round == 1 {
				return BubaoOpsTurnResult{Handled: false, Status: bubaoOpsStatusNotHandled}
			}
			result.Status = bubaoOpsStatusDone
			result.Reply = appendBubaoImageMarkers(bubaoOpsFinalReply(lastReply, result.Steps), imageMarkers)
			a.bubaoIncidentResolve(bubaoOpsIncidentTurnFailed, "turn")
			return result
		}
		if len(plan.Actions) > bubaoOpsMaxActionsPerRound {
			plan.Actions = plan.Actions[:bubaoOpsMaxActionsPerRound]
		}
		observations := make([]string, 0, len(plan.Actions))
		pendingFrom := -1
		for i, step := range plan.Actions {
			// 模型自己写的 confirm 不算数：确认只能由人在确认门之后给。
			step.Confirm = false
			if bubaoOpsStepRequiresConfirm(step) {
				pendingFrom = i
				break
			}
			if totalActions >= bubaoOpsMaxActionsTotal {
				a.bubaoOpsConcludeInterrupted(&result, lastReply, "这次要做的动作太多，我先停在这里。", "动作数超过上限")
				result.Reply = appendBubaoImageMarkers(result.Reply, imageMarkers)
				return result
			}
			totalActions++
			sr, obs, markers := a.bubaoOpsExecuteStepWithMarkers(step, false)
			if len(markers) > 0 {
				imageMarkers = appendUniqueBubaoMarkers(imageMarkers, markers, 3)
			}
			result.Steps = append(result.Steps, sr)
			observations = append(observations, bubaoOpsObservationLine(i+1, step, sr, obs))
		}
		if pendingFrom >= 0 {
			pending := make([]BubaoOpsStep, 0, len(plan.Actions)-pendingFrom)
			for _, step := range plan.Actions[pendingFrom:] {
				step.Confirm = false
				pending = append(pending, step)
			}
			token := bubaoOpsStorePending(pending, lastReply)
			result.Status = bubaoOpsStatusNeedsConfirm
			result.PendingToken = token
			// 回给调用方的提案遮掉密钥值：真实值只留在宿主进程内的 pending
			// 提案里，用户点头后由宿主执行。
			result.PendingActions = bubaoOpsRedactSteps(pending)
			result.Reply = bubaoOpsConfirmPrompt(lastReply, pending)
			return result
		}
		messages = append(messages,
			map[string]string{"role": "assistant", "content": raw},
			map[string]string{"role": "user", "content": "动作执行结果：\n" + strings.Join(observations, "\n") + "\n\n如果没有下一步，就只输出最终回复（handled 为 true，actions 为空数组）；如果查完发现需要新开 Agent 执行业务任务（且还没做过写操作），就输出 {\"handled\": false, \"actions\": []} 交回宿主创建新任务，不要回复没有新建任务权限；还有下一步就继续给动作。"},
		)
	}
	// 轮数用完：照实说办到哪了，能总结的总结，不能的如实说没做完。
	fallback := bubaoOpsFallbackReply(bubaoOpsStepsSummary(result.Steps), "这件事我查了几轮还没处理完，先停在这里。")
	a.bubaoOpsConcludeInterrupted(&result, lastReply, fallback, "轮数用完了")
	result.Reply = appendBubaoImageMarkers(result.Reply, imageMarkers)
	return result
}

// bubaoOpsConcludeInterrupted 处理「中途断了」的收尾：已经执行过的动作都成功
// 就按已完成的算并总结；有失败或没做过事就照实说没做完并记异常台账。
func (a *App) bubaoOpsConcludeInterrupted(result *BubaoOpsTurnResult, lastReply, fallback, detail string) {
	if len(result.Steps) > 0 && bubaoOpsStepsAllOK(result.Steps) {
		result.Status = bubaoOpsStatusDone
		result.Reply = bubaoOpsFinalReply(lastReply, result.Steps)
		a.bubaoIncidentResolve(bubaoOpsIncidentTurnFailed, "turn")
		return
	}
	result.Status = bubaoOpsStatusFailed
	result.Reply = bubaoOpsFallbackReply(lastReply, fallback)
	if detail == "" {
		detail = fallback
	}
	a.bubaoIncidentRecord(bubaoOpsIncidentTurnFailed, "turn", "运维回合没处理完", detail)
}

// BubaoOpsConfirm 执行用户在确认门上点过头的动作。
func (a *App) BubaoOpsConfirm(token string) BubaoOpsTurnResult {
	if a == nil {
		return BubaoOpsTurnResult{Handled: true, Status: bubaoOpsStatusFailed, Reply: "现在没法确认。"}
	}
	proposal, ok := bubaoOpsTakePending(token)
	if !ok {
		return BubaoOpsTurnResult{Handled: true, Status: bubaoOpsStatusFailed, Reply: "这条确认已经过期或者不存在了。"}
	}
	result := BubaoOpsTurnResult{Handled: true, Status: bubaoOpsStatusDone}
	for _, step := range proposal.actions {
		sr, _ := a.bubaoOpsExecuteStep(step, true)
		result.Steps = append(result.Steps, sr)
	}
	summary := bubaoOpsStepsSummary(result.Steps)
	if bubaoOpsStepsAllOK(result.Steps) && len(result.Steps) > 0 {
		if summary == "" {
			result.Reply = "照你点头的办好了。"
		} else {
			result.Reply = "照你点头的办了：" + summary
		}
		a.bubaoIncidentResolve(bubaoOpsIncidentTurnFailed, "turn")
		return result
	}
	result.Status = bubaoOpsStatusFailed
	if summary != "" {
		result.Reply = "没全办成：" + summary
	} else {
		result.Reply = "没办成。"
	}
	return result
}

// bubaoOpsCallLLM 取布宝绑的模型问一次；限流/临时故障时退回官方 auto。
func (a *App) bubaoOpsCallLLM(ctx context.Context, messages []interface{}) (string, error) {
	cfg, ok := bubaoOpsLLMConfigFn(a, "")
	if !ok {
		return "", errors.New("布宝没有可用的模型")
	}
	raw, err := bubaoOpsAskLLM(ctx, a, cfg, messages)
	if err != nil && (isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error())) {
		if fallback, found := bubaoOpsLLMConfigFn(a, "rate_limited"); found && !sameBubaoReplyEndpoint(cfg, fallback) {
			raw, err = bubaoOpsAskLLM(ctx, a, fallback, messages)
		}
	}
	return raw, err
}

// bubaoOpsSystemPrompt 告诉模型它是谁、能做什么、边界在哪。
//
// 目录是从 BubaoDataCatalog 现拼的：目录里没有的动作，提示词里就没有，
// 宿主执行时也会再拒一次。
func bubaoOpsSystemPrompt() string {
	var b strings.Builder
	b.WriteString("你是布宝的运维执行器。用户让你管这台电脑上的配置、任务和其他数据，你只能使用下面登记过的动作，一步一步来：先读现状，再改，再看结果。\n\n")
	b.WriteString("规则：\n")
	b.WriteString("- 只输出一个 JSON 对象，不要解释，不要加代码块标记。\n")
	b.WriteString("- 格式：{\"handled\": true, \"reply\": \"给用户的一句话\", \"actions\": [动作, ...]}。\n")
	b.WriteString("- handled 表示这件事该你管：凡是查询/筛选/查找/列举/修改/改名/继续/恢复/发命令/插话/纠偏/停止/暂停/重试/改进/删除本机任务（task.*）、定时排期（schedule.*）、设置（config.*）、Skill、MCP、会话、记忆、知识库、异常台账的请求，都必须 handled=true 直接用下面的动作办完，绝不要交给外部新任务；只有真正需要新开 Agent 干活的业务请求（如查天气、写代码、写文章/报告、调研、翻译、处理文件等）才返回 handled=false 且 actions=[]。\n")
	b.WriteString("- 如果用户消息附带了「用户通过 @ 明确指定了以下任务」，必须 handled=true 并直接针对这些指定任务的 id 执行相应 task.* 动作（继续/恢复用 task.resume，发新指令/要求用 task.command，运行中插话/改方向/抢占/下一轮用 task.steer，暂停用 task.pause，停止用 task.stop，重试用 task.retry，改进用 task.improve，查详情/进度用 task.read 或 task.progress，改名用 task.rename，改配置用 task.edit，删除用 task.delete），绝不要返回 handled=false 去新建任务，也不要操作未指定的其他任务。\n")
	b.WriteString("- task.list 返回每件任务的 id、name、status、messages（聊天消息数）、empty_chat（true 表示没有聊天记录的空任务）、pinned、created、updated、project；查找空任务或按条件筛选/批量停止/删除任务时，先调 task.list 再基于真实结果回复或继续调 task.stop / task.delete。\n")
	b.WriteString("- 停止任务用 task.stop，步骤边界暂停用 task.pause，恢复/继续用 task.resume；如涉及定时/周期任务可一并查 schedule.list 并按需调 schedule.pause。如果筛选后没有正在运行或启用的相关任务，如实告诉用户即可，不要编造已经停止。\n")
	b.WriteString("- 每轮只给这一步要做的动作；动作执行结果会在下一轮告诉你。没有下一步时 actions 留空数组，reply 写最终一句；如果只读查询后发现没有对应现有任务、需要新开 Agent 干业务活（写代码、开发游戏、查天气、写报告等），请返回 {\"handled\": false, \"actions\": []} 交回宿主创建新任务，不要回复没有新建任务权限。\n")
	b.WriteString("- 动作字段：action（必填）, id, query, limit, detail, targets, name, description, working_dir, provider, model, ssh_host, ssh_user, ssh_port, ssh_work_dir, content, tags, category, fields, entry, kind。task.progress 可用 targets 一次查多件（最多 8 件，超出折叠）。\n")
	b.WriteString("- 知识库操作：检索内容用 knowledge.search（query 填关键词）；找图/看图用 knowledge.image_search（宿主会自动把找到的缩略图附到回复里，无需你手写图片编码）；看某份资料正文用 knowledge.get（id 填资料 ID）；存文字用 knowledge.save（content 填正文，name 填标题，tags 填标签）；存网址用 knowledge.save_url（content 填网址）；导入本地文件/图片/目录用 knowledge.import_file（targets 填路径列表）。\n")
	b.WriteString("- 改配置用 config.patch，fields 里是「配置键: 值」；键必须是 config.schema 里 patchable 为 true 的。不确定当前值就先 config.read（可用 query 过滤键）。\n")
	b.WriteString("- config.read 里密钥显示为 ***，不要试图改密钥；确实要改密钥类字段时把动作交出来，宿主会停下来问用户。\n")
	b.WriteString("- 删除、断开、改密钥这类动作要用户点头：你只管把动作交出来，不要自己写 confirm，也不要假装已经做了。\n")
	b.WriteString("- 动作失败时看错误原因调整；同一件事不要反复试同一个动作。\n")
	b.WriteString("- reply 用用户用的语言写，一两句话；不要编造动作没做出来的结果。\n")
	b.WriteString("- 异常台账用 incident.list / incident.read 查，处理完用 incident.resolve 标掉。\n\n")
	b.WriteString("登记过的动作：\n")
	for _, domain := range BubaoDataCatalog() {
		fmt.Fprintf(&b, "- %s（%s）：%s\n", domain.ID, domain.Title, domain.Summary)
		for _, action := range domain.Actions {
			fmt.Fprintf(&b, "  - %s：%s —— %s", action.ID, action.Title, action.Summary)
			if action.RequiresConfirm {
				b.WriteString("【需要用户确认】")
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

func sanitizeBubaoPromptField(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	replacer := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")
	return strings.TrimSpace(replacer.Replace(trimmed))
}

func bubaoOpsUserPrompt(text, lang string, mentioned []BubaoOpsMentionedTask) string {
	return bubaoOpsUserPromptWithFiles(text, lang, mentioned, nil)
}

func bubaoOpsUserPromptWithFiles(text, lang string, mentioned []BubaoOpsMentionedTask, filePaths []string) string {
	var b strings.Builder
	b.WriteString("当前时间：")
	b.WriteString(bubaoDeleteSelectNow().Local().Format("2006-01-02 15:04"))
	b.WriteString("\n用户说：")
	b.WriteString(clipBubaoRunes(strings.TrimSpace(text), 1200))
	if len(filePaths) > 0 {
		b.WriteString("\n\n用户随消息附带了以下本地文件/图片路径（如用户要求导入或存进知识库，请直接调用 knowledge.import_file 并将这些路径填入 targets；如果是其它文件处理任务则返回 handled=false）：")
		for _, p := range filePaths {
			if clean := sanitizeBubaoPromptField(p); clean != "" {
				b.WriteString("\n- ")
				b.WriteString(clean)
			}
		}
	}
	if len(mentioned) > 0 {
		b.WriteString("\n\n用户通过 @ 明确指定了以下任务（请直接对这些任务使用对应的 id 操作，不要新建任务，也不要猜其他任务）：")
		for _, item := range mentioned {
			id := strings.TrimSpace(item.ProjectPath)
			if id == "" {
				id = strings.TrimSpace(item.ID)
			}
			id = sanitizeBubaoPromptField(id)
			if id == "" {
				continue
			}
			b.WriteString("\n- id=")
			b.WriteString(id)
			if name := sanitizeBubaoPromptField(item.Name); name != "" {
				b.WriteString(" | name=")
				b.WriteString(clipBubaoRunes(name, 80))
			}
			if status := sanitizeBubaoPromptField(item.Status); status != "" {
				b.WriteString(" | status=")
				b.WriteString(status)
			}
			if proj := sanitizeBubaoPromptField(bubaoWorkingDirLabel(item.WorkingDir)); proj != "" {
				b.WriteString(" | project=")
				b.WriteString(proj)
			}
		}
	}
	b.WriteString("\n回复语言：")
	b.WriteString(bubaoReplyLanguage(lang))
	return b.String()
}

func parseBubaoOpsPlan(raw string) (bubaoOpsPlan, error) {
	text := extractJSONObject(raw)
	if text == "" {
		return bubaoOpsPlan{}, errors.New("回答里没有 JSON")
	}
	var plan bubaoOpsPlan
	if err := json.Unmarshal([]byte(text), &plan); err != nil {
		return bubaoOpsPlan{}, err
	}
	plan.Reply = clipBubaoRunes(strings.TrimSpace(plan.Reply), bubaoOpsReplyMaxRunes)
	for i := range plan.Actions {
		plan.Actions[i].Action = strings.TrimSpace(plan.Actions[i].Action)
		plan.Actions[i].Mode = strings.ToLower(strings.TrimSpace(plan.Actions[i].Mode))
	}
	return plan, nil
}

// bubaoOpsStepRequiresConfirm 报告一个动作要不要人在确认门上点头。
func bubaoOpsStepRequiresConfirm(step BubaoOpsStep) bool {
	action := strings.TrimSpace(step.Action)
	meta, ok := bubaoDataAction(action)
	if !ok || bubaoDataActionIsRead(action) {
		return false
	}
	if meta.RequiresConfirm {
		return true
	}
	if action == "config.patch" {
		for key := range step.Fields {
			if bubaoConfigSecretKey(key) {
				return true
			}
		}
	}
	return false
}

// bubaoOpsExecuteStep 执行一个动作。confirmed 只能由宿主给（确认门之后）。
func (a *App) bubaoOpsExecuteStep(step BubaoOpsStep, confirmed bool) (BubaoOpsStepResult, string) {
	res, obs, _ := a.bubaoOpsExecuteStepWithMarkers(step, confirmed)
	return res, obs
}

func (a *App) bubaoOpsExecuteStepWithMarkers(step BubaoOpsStep, confirmed bool) (BubaoOpsStepResult, string, []string) {
	action := strings.TrimSpace(step.Action)
	res := BubaoOpsStepResult{Action: action}
	if action == "" {
		res.Error = "动作是空的"
		res.Message = res.Error
		return res, res.Error, nil
	}
	if _, ok := bubaoDataAction(action); !ok {
		res.Error = fmt.Sprintf("布宝不认识这个动作：%s", action)
		res.Message = res.Error
		a.bubaoIncidentRecord(bubaoOpsIncidentActionFailed, action, "运维动作没做成", res.Error)
		return res, res.Error, nil
	}
	if bubaoDataActionIsRead(action) {
		res.Mode = "read"
		data, err := a.BubaoDataRead(bubaoOpsStepToReadRequest(step))
		if err != nil {
			res.Error = err.Error()
			res.Message = "读取失败：" + res.Error
			a.bubaoIncidentRecord(bubaoOpsIncidentActionFailed, action, "运维动作没做成", res.Error)
			return res, "读取失败：" + res.Error, nil
		}
		res.OK = true
		res.Message = "读取成功"
		var markers []string
		if action == "knowledge.image_search" {
			if rawMarkers, ok := data["display_markers"].([]string); ok && len(rawMarkers) > 0 {
				markers = append(markers, rawMarkers...)
				delete(data, "display_markers")
			}
		}
		if action == "task.list" {
			if compact := bubaoOpsCompactTaskListObs(data); compact != "" {
				return res, clipBubaoRunes(compact, bubaoOpsObservationMaxRunes), markers
			}
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return res, "读取成功", markers
		}
		return res, clipBubaoRunes(string(raw), bubaoOpsObservationMaxRunes), markers
	}
	res.Mode = "write"
	if bubaoOpsStepRequiresConfirm(step) && !confirmed {
		res.Error = "这一步要用户确认：" + action
		res.Message = res.Error
		return res, res.Error, nil
	}
	target := action + "|" + strings.TrimSpace(step.ID)
	out, err := a.BubaoDataWrite(bubaoOpsStepToWriteRequest(step, confirmed))
	if err != nil {
		res.Error = err.Error()
		res.Message = "没做成：" + res.Error
		a.bubaoIncidentRecord(bubaoOpsIncidentActionFailed, target, "运维动作没做成", res.Error)
		return res, fmt.Sprintf("动作 %s 失败：%s", action, res.Error), nil
	}
	res.OK = true
	res.Message = out.Message
	a.bubaoIncidentResolve(bubaoOpsIncidentActionFailed, target)
	raw, err := json.Marshal(map[string]interface{}{"message": out.Message, "changed": out.Changed})
	if err != nil {
		return res, out.Message, nil
	}
	return res, clipBubaoRunes(string(raw), bubaoOpsObservationMaxRunes), nil
}

func appendUniqueBubaoMarkers(dst, incoming []string, maxCount int) []string {
	seen := make(map[string]struct{}, len(dst))
	for _, m := range dst {
		seen[m] = struct{}{}
	}
	for _, m := range incoming {
		if maxCount > 0 && len(dst) >= maxCount {
			break
		}
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		dst = append(dst, m)
	}
	return dst
}

func appendBubaoImageMarkers(reply string, markers []string) string {
	if len(markers) == 0 {
		return reply
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(reply))
	for _, m := range markers {
		if strings.Contains(reply, m) {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(m)
	}
	return b.String()
}

func bubaoOpsStepToReadRequest(step BubaoOpsStep) BubaoDataReadRequest {
	return BubaoDataReadRequest{
		Action:   step.Action,
		ID:       step.ID,
		Query:    step.Query,
		Category: step.Category,
		Limit:    step.Limit,
		Detail:   step.Detail,
		Targets:  step.Targets,
	}
}

func bubaoOpsStepToWriteRequest(step BubaoOpsStep, confirmed bool) BubaoDataWriteRequest {
	return BubaoDataWriteRequest{
		Action:      step.Action,
		ID:          step.ID,
		Name:        step.Name,
		Description: step.Description,
		WorkingDir:  step.WorkingDir,
		Provider:    step.Provider,
		Model:       step.Model,
		SSHHost:     step.SSHHost,
		SSHUser:     step.SSHUser,
		SSHPort:     step.SSHPort,
		SSHWorkDir:  step.SSHWorkDir,
		Content:     step.Content,
		Tags:        step.Tags,
		Category:    step.Category,
		Fields:      step.Fields,
		Entry:       step.Entry,
		Kind:        step.Kind,
		Targets:     step.Targets,
		Confirm:     confirmed,
	}
}

// bubaoOpsRedactSteps 生成待确认动作的脱敏副本（不改动宿主存着的原动作）。
func bubaoOpsRedactSteps(steps []BubaoOpsStep) []BubaoOpsStep {
	out := make([]BubaoOpsStep, len(steps))
	for i, step := range steps {
		out[i] = step
		if len(step.Fields) > 0 {
			out[i].Fields = bubaoOpsRedactedMap(step.Fields)
		}
		if len(step.Entry) > 0 {
			out[i].Entry = bubaoOpsRedactedMap(step.Entry)
		}
	}
	return out
}

func bubaoOpsRedactedMap(m map[string]interface{}) map[string]interface{} {
	clone := bubaoOpsCloneMap(m)
	if clone == nil {
		// 复制不出来就整块不给：宁可少给字段，也不能把密钥原样带出去。
		return nil
	}
	bubaoDataRedactConfigMap(clone)
	return clone
}

func bubaoOpsCloneMap(m map[string]interface{}) map[string]interface{} {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func bubaoOpsCompactTaskListObs(data map[string]interface{}) string {
	rawItems, ok := data["items"].([]map[string]interface{})
	if !ok {
		return ""
	}
	if len(rawItems) == 0 {
		return "共 0 件任务。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "共 %d 件任务：\n", len(rawItems))
	for _, item := range rawItems {
		id, _ := item["id"].(string)
		name, _ := item["name"].(string)
		status, _ := item["status"].(string)
		msgCount, _ := item["message_count"].(int)
		pinned, _ := item["pinned"].(bool)
		created, _ := item["created_at"].(string)
		updated, _ := item["last_activity"].(string)
		workingDir, _ := item["working_dir"].(string)
		fmt.Fprintf(&b, "- id=%s | name=%s | status=%s | messages=%d | empty_chat=%t",
			strings.TrimSpace(id),
			truncateDeleteRunes(name, 60),
			strings.TrimSpace(status),
			msgCount,
			msgCount == 0,
		)
		if ts := bubaoShortTimestamp(created); ts != "" {
			fmt.Fprintf(&b, " | created=%s", ts)
		}
		if ts := bubaoShortTimestamp(updated); ts != "" {
			fmt.Fprintf(&b, " | updated=%s", ts)
		}
		if proj := bubaoWorkingDirLabel(workingDir); proj != "" {
			fmt.Fprintf(&b, " | project=%s", proj)
		}
		if pinned {
			b.WriteString(" | pinned=true")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func bubaoOpsObservationLine(index int, step BubaoOpsStep, res BubaoOpsStepResult, obs string) string {
	status := "成功"
	if !res.OK {
		status = "失败"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d. %s（%s）%s：%s", index, step.Action, res.Mode, status, clipBubaoRunes(obs, bubaoOpsObservationMaxRunes))
	return b.String()
}

func bubaoOpsStepsAllOK(steps []BubaoOpsStepResult) bool {
	for _, s := range steps {
		if !s.OK {
			return false
		}
	}
	return true
}

func bubaoOpsStepsHaveWrite(steps []BubaoOpsStepResult) bool {
	for _, s := range steps {
		if s.Mode == "write" {
			return true
		}
	}
	return false
}

// bubaoOpsStepsSummary 把动作结果收成一句给人看的话。
func bubaoOpsStepsSummary(steps []BubaoOpsStepResult) string {
	msgs := make([]string, 0, len(steps))
	seen := map[string]bool{}
	for _, s := range steps {
		text := strings.TrimSpace(s.Message)
		if !s.OK {
			if strings.TrimSpace(s.Error) != "" {
				text = "没做成：" + strings.TrimSpace(s.Error)
			}
		}
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		msgs = append(msgs, strings.TrimSuffix(text, "。"))
	}
	if len(msgs) == 0 {
		return ""
	}
	return strings.Join(msgs, "；") + "。"
}

func bubaoOpsFinalReply(lastReply string, steps []BubaoOpsStepResult) string {
	if reply := strings.TrimSpace(lastReply); reply != "" {
		return clipBubaoRunes(reply, bubaoOpsReplyMaxRunes)
	}
	if summary := bubaoOpsStepsSummary(steps); summary != "" {
		return clipBubaoRunes(summary, bubaoOpsReplyMaxRunes)
	}
	return "处理完了。"
}

func bubaoOpsFallbackReply(lastReply, fallback string) string {
	if reply := strings.TrimSpace(lastReply); reply != "" {
		return clipBubaoRunes(reply, bubaoOpsReplyMaxRunes)
	}
	return clipBubaoRunes(strings.TrimSpace(fallback), bubaoOpsReplyMaxRunes)
}

func bubaoOpsConfirmPrompt(lastReply string, actions []BubaoOpsStep) string {
	titles := make([]string, 0, len(actions))
	for _, step := range actions {
		title := strings.TrimSpace(step.Action)
		if meta, ok := bubaoDataAction(step.Action); ok {
			title = meta.Title
		}
		if strings.TrimSpace(step.ID) != "" {
			title += "（" + clipBubaoRunes(step.ID, 60) + "）"
		}
		titles = append(titles, title)
	}
	base := strings.TrimSpace(lastReply)
	if base == "" {
		base = "这一步要你点头我才能做：" + strings.Join(titles, "、") + "。"
	}
	return clipBubaoRunes(base, bubaoOpsReplyMaxRunes)
}

func bubaoOpsStorePending(actions []BubaoOpsStep, reply string) string {
	token := bubaoOpsNewToken()
	now := time.Now()
	bubaoOpsPendingStore.Lock()
	defer bubaoOpsPendingStore.Unlock()
	for key, item := range bubaoOpsPendingStore.items {
		if now.Sub(item.createdAt) > bubaoOpsPendingTTL {
			delete(bubaoOpsPendingStore.items, key)
		}
	}
	bubaoOpsPendingStore.items[token] = &bubaoOpsPendingProposal{
		token:     token,
		actions:   actions,
		reply:     reply,
		createdAt: now,
	}
	return token
}

func bubaoOpsTakePending(token string) (bubaoOpsPendingProposal, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return bubaoOpsPendingProposal{}, false
	}
	bubaoOpsPendingStore.Lock()
	defer bubaoOpsPendingStore.Unlock()
	item, ok := bubaoOpsPendingStore.items[token]
	if !ok {
		return bubaoOpsPendingProposal{}, false
	}
	delete(bubaoOpsPendingStore.items, token)
	if time.Since(item.createdAt) > bubaoOpsPendingTTL {
		return bubaoOpsPendingProposal{}, false
	}
	return *item, true
}

// bubaoOpsPendingSnapshot 是待确认提案的只读副本（动作已脱敏）。
//
// 列举不消费提案：只有 BubaoOpsConfirm 经 bubaoOpsTakePending 才会删条目。
type bubaoOpsPendingSnapshot struct {
	token     string
	actions   []BubaoOpsStep
	reply     string
	createdAt time.Time
	expiresAt time.Time
}

// bubaoOpsListPending 列出未过期的待确认提案。过期项顺手清掉，有效项保留。
func bubaoOpsListPending() []bubaoOpsPendingSnapshot {
	now := time.Now()
	bubaoOpsPendingStore.Lock()
	defer bubaoOpsPendingStore.Unlock()
	out := make([]bubaoOpsPendingSnapshot, 0, len(bubaoOpsPendingStore.items))
	for token, item := range bubaoOpsPendingStore.items {
		if item == nil {
			delete(bubaoOpsPendingStore.items, token)
			continue
		}
		if now.Sub(item.createdAt) > bubaoOpsPendingTTL {
			delete(bubaoOpsPendingStore.items, token)
			continue
		}
		out = append(out, bubaoOpsPendingSnapshot{
			token:     token,
			actions:   bubaoOpsRedactSteps(item.actions),
			reply:     item.reply,
			createdAt: item.createdAt,
			expiresAt: item.createdAt.Add(bubaoOpsPendingTTL),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].createdAt.Equal(out[j].createdAt) {
			return out[i].token < out[j].token
		}
		return out[i].createdAt.Before(out[j].createdAt)
	})
	return out
}

func bubaoOpsNewToken() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("ops-%d", time.Now().UnixNano())
	}
	return "ops-" + hex.EncodeToString(buf[:])
}
