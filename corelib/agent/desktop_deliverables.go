package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// A desktop run knows, from its start, what the person explicitly asked to
// receive, and may finish only when each item has reached the chat or the
// reply names what is missing and why. Bot 2 (papers 11-11 20:26-20:53) was
// asked for a running game's screenshot, produced it at step ~22, then spent
// ~30 steps re-verifying pixels before delivering; afterwards the outcome
// check still asked for a new screenshot of the delivered image. The items
// come from a model reading the request, never from keyword rules.

const desktopDeliverablesMax = 8

const desktopDeliverablesSystem = "从用户这条要求里列出用户明确要求交给他、发给他、发布或展示给他的交付物（例如：某个文件、截图、链接、发布后的帖子、一段答案或数字）。" +
	"用户打不开这台电脑上的文件：这一轮新做出来给他看的文件或截图（即使只说保存、给出路径），也是交给他的交付物，写成发到聊天里。消息里 [素材] 列出的是用户已经附上的原件，不是新做的文件。" +
	"用户写了成功标准、验收条件或数值目标时，每条可核对的标准也列一项，以「标准：」开头，结束前要逐条核对。" +
	"要求是训练、评估、基准测试、调参或其它实验时，另加一项「结果评估：对比基线或目标、检查结果是否可信（如验证集与测试集差距、类别不平衡、过拟合、抽样推理）、说明能否使用，并建议继续训练/调整数据或超参/停止及理由」，写进最后的报告。" +
	"若说明这一轮是定时器到点，周期和重复次数由定时器负责，不要列「每N分钟」「持续」这类标准。" +
	"用户把已经在手里的文件放到另一台机器、某个桌面或某个路径上时，那不是要发回聊天的文件：交付物写成一句确认（放到了哪里），kind 用 text。" +
	"只列用户明确要的，不要推测，不要列步骤或中间产物。每项用一句不超过 40 字，写清是什么、交到哪里。" +
	"用户只是让做一件事、没有要求交付任何东西时返回空列表。只回复 JSON：" +
	"{\"items\":[{\"id\":\"d1\",\"kind\":\"file\",\"text\":\"要交给用户的文件\"},{\"id\":\"d2\",\"kind\":\"post\",\"text\":\"要发布的帖子\"},{\"id\":\"d3\",\"kind\":\"text\",\"text\":\"要写在回复里的答案\"}],\"required_effects\":[]}。" +
	"kind 只能是 file、post 或 text。id 用 d1、d2 这种稳定编号，同一份清单里不重复。" +
	"required_effects 是本轮用户明确要求执行的外部写操作/不可逆副作用枚举数组，仅从以下值中选取：" +
	"publish_confirmed（对外发布/发帖/发布Release）、payment_confirmed（支付/付款/下单购买）、download_verified（下载文件到本地）、install_verified（安装软件/包）、deploy_verified（部署上线）、delete_verified（删除外部资源）、submit_verified（提交外部表单/PR/工单）、upload_verified（上传文件到远端）、message_sent_confirmed（发邮件/短信/给他人发消息）。" +
	"如果用户只是查询状态、检查构建、获取链接、回答问题或读取信息（即使文字里带有「如果还没发布/尚未上传就去查看链接」这类条件句），没有要求本轮执行上述写操作，required_effects 必须返回空数组 []。"

// desktopDeliverablesSystemPrompt binds the deliverable checklist wording to
// the user's message language instead of forcing Chinese.
func desktopDeliverablesSystemPrompt() string {
	return AppendResponseLanguageRules(desktopDeliverablesSystem, "")
}

// DesktopDeliverable is one required output read from the model. Kind is
// file, post, or text. ID is the model's stable id for this item. A legacy
// string item has an empty ID and Kind.
type DesktopDeliverable struct {
	ID   string `json:"id,omitempty"`
	Kind string `json:"kind,omitempty"`
	Text string `json:"text,omitempty"`
}

// CompleteDesktopOutcome is the model call ExtractDesktopDeliverableContract
// uses. Tests replace it with a canned response.
var CompleteDesktopOutcome = desktopOutcomeComplete

// ExtractDesktopDeliverables asks the model, in a separate call, for the
// explicit deliverables of a request. An error or empty list leaves the
// existing outcome check unchanged. The returned strings are the item texts.
func ExtractDesktopDeliverables(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText string) ([]string, error) {
	items, err := ExtractDesktopDeliverableContract(ctx, cfg, httpClient, userText)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text := strings.TrimSpace(item.Text); text != "" {
			out = append(out, text)
		}
	}
	return out, nil
}

// ExtractDesktopDeliverableContract is ExtractDesktopDeliverables with the
// parsed items. A parse failure is returned and must not be treated as an
// empty checklist.
func ExtractDesktopDeliverableContract(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText string) ([]DesktopDeliverable, error) {
	items, _, err := ExtractDesktopDeliverableContractRaw(ctx, cfg, httpClient, userText)
	return items, err
}

// ExtractDesktopDeliverableContractRaw is ExtractDesktopDeliverableContract
// that also returns the raw model text. Callers that may run one bounded
// correction need the malformed output to ground the retry on.
func ExtractDesktopDeliverableContractRaw(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText string) ([]DesktopDeliverable, string, error) {
	items, _, _, raw, err := ExtractDesktopDeliverableContractWithEffectsRaw(ctx, cfg, httpClient, userText)
	return items, raw, err
}

// ExtractDesktopDeliverableContractWithEffectsRaw extracts both the deliverable
// checklist and the model-declared required_effects list from one model call.
func ExtractDesktopDeliverableContractWithEffectsRaw(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText string) ([]DesktopDeliverable, []string, bool, string, error) {
	userText = strings.TrimSpace(userText)
	if userText == "" {
		return nil, nil, false, "", nil
	}
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": desktopDeliverablesSystemPrompt()},
		map[string]interface{}{"role": "user", "content": clipDesktopOutcome(userText, 1500)},
	}
	return desktopDeliverableContractWithEffectsFromMessages(ctx, cfg, httpClient, messages)
}

func desktopDeliverableContractWithEffectsFromMessages(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, messages []interface{}) (items []DesktopDeliverable, effects []string, hasEffects bool, raw string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	resp, err := CompleteDesktopOutcome(ctx, cfg, httpClient, messages)
	if err != nil {
		return nil, nil, false, "", err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return nil, nil, false, "", fmt.Errorf("deliverables extraction returned nothing")
	}
	raw = resp.Choices[0].Message.Content
	parsed, effects, hasEffects, err := ParseDesktopDeliverableContractWithEffects(raw)
	if err != nil {
		return nil, nil, false, raw, err
	}
	return parsed, effects, hasEffects, raw, nil
}

// RepairDesktopDeliverableContract is the single bounded correction after a
// first extraction failed. It does not re-ask the identical prompt: when the
// model already produced output that failed to parse, it asks the model to
// re-emit that same answer strictly as the contract JSON — a grounded repair,
// not another guess. When there is no prior output to repair (transport error
// or an empty completion) it re-issues the original request once; the bound
// still holds because the caller invokes this at most once per turn.
func RepairDesktopDeliverableContract(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText string, priorRaw string) ([]DesktopDeliverable, error) {
	items, _, _, err := RepairDesktopDeliverableContractWithEffects(ctx, cfg, httpClient, userText, priorRaw)
	return items, err
}

// RepairDesktopDeliverableContractWithEffects is RepairDesktopDeliverableContract
// that also preserves any declared required_effects list.
func RepairDesktopDeliverableContractWithEffects(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText string, priorRaw string) ([]DesktopDeliverable, []string, bool, error) {
	userText = strings.TrimSpace(userText)
	if userText == "" {
		return nil, nil, false, nil
	}
	priorRaw = strings.TrimSpace(priorRaw)
	var user string
	if priorRaw != "" {
		user = "你上一次对这条交付物抽取的回答不是可用的 JSON：" + clipDesktopOutcome(priorRaw, 800) +
			"。请把同一份交付物清单只按规定的 JSON 结构重新输出，不要解释、不要改动清单内容。原始要求：" +
			clipDesktopOutcome(userText, 1500)
	} else {
		user = clipDesktopOutcome(userText, 1500)
	}
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": desktopDeliverablesSystemPrompt()},
		map[string]interface{}{"role": "user", "content": user},
	}
	items, effects, hasEffects, _, err := desktopDeliverableContractWithEffectsFromMessages(ctx, cfg, httpClient, messages)
	return items, effects, hasEffects, err
}

// ParseDesktopDeliverables reads {"items":[...]} from a model reply.
// A string element stays a legacy text. Object elements are read by
// ParseDesktopDeliverableContract; this helper returns only their text.
func ParseDesktopDeliverables(raw string) ([]string, error) {
	items, err := ParseDesktopDeliverableContract(raw)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text := strings.TrimSpace(item.Text); text != "" {
			out = append(out, text)
		}
	}
	return out, nil
}

// ParseDesktopDeliverableContract reads the model checklist. A string array
// is the legacy contract: items have text and no id or kind. An object array
// requires kind file, post, or text. A missing id becomes d1, d2, … in order.
// Invalid JSON or an unknown kind is an error.
func ParseDesktopDeliverableContract(raw string) ([]DesktopDeliverable, error) {
	items, _, _, err := ParseDesktopDeliverableContractWithEffects(raw)
	return items, err
}

// ParseDesktopDeliverableContractWithEffects parses both items and the
// optional required_effects declaration from the model JSON reply.
func ParseDesktopDeliverableContractWithEffects(raw string) ([]DesktopDeliverable, []string, bool, error) {
	raw = strings.TrimSpace(raw)
	start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return nil, nil, false, fmt.Errorf("deliverables extraction was not json")
	}
	var parsed struct {
		Items           json.RawMessage `json:"items"`
		RequiredEffects json.RawMessage `json:"required_effects"`
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &parsed); err != nil {
		return nil, nil, false, err
	}
	effects, hasEffects := parseDesktopDeliverableRequiredEffects(parsed.RequiredEffects)
	if len(bytesTrim(parsed.Items)) == 0 || string(bytesTrim(parsed.Items)) == "null" {
		return nil, effects, hasEffects, nil
	}
	var stringsOnly []string
	if err := json.Unmarshal(parsed.Items, &stringsOnly); err == nil {
		return legacyDeliverables(stringsOnly), effects, hasEffects, nil
	}
	var objects []DesktopDeliverable
	if err := json.Unmarshal(parsed.Items, &objects); err != nil {
		return nil, nil, false, fmt.Errorf("deliverables extraction was not a checklist")
	}
	items, err := normalizeDeliverables(objects)
	if err != nil {
		return nil, nil, false, err
	}
	return items, effects, hasEffects, nil
}

func parseDesktopDeliverableRequiredEffects(raw json.RawMessage) ([]string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, false
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		var single string
		if err2 := json.Unmarshal(raw, &single); err2 != nil {
			return nil, false
		}
		if strings.EqualFold(strings.TrimSpace(single), "none") || strings.TrimSpace(single) == "" {
			return nil, true
		}
		list = []string{single}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(list))
	for _, entry := range list {
		kind := strings.ToLower(strings.TrimSpace(entry))
		if kind == "" || kind == "none" || seen[kind] {
			continue
		}
		seen[kind] = true
		out = append(out, kind)
	}
	return out, true
}

func bytesTrim(raw json.RawMessage) json.RawMessage {
	return json.RawMessage(strings.TrimSpace(string(raw)))
}

func legacyDeliverables(items []string) []DesktopDeliverable {
	var out []DesktopDeliverable
	seen := map[string]bool{}
	for _, item := range items {
		item = clipDesktopOutcome(strings.Join(strings.Fields(item), " "), 80)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, DesktopDeliverable{Text: item})
		if len(out) == desktopDeliverablesMax {
			break
		}
	}
	return out
}

func normalizeDeliverables(items []DesktopDeliverable) ([]DesktopDeliverable, error) {
	var out []DesktopDeliverable
	seen := map[string]bool{}
	for i, item := range items {
		kind := strings.ToLower(strings.TrimSpace(item.Kind))
		switch kind {
		case "file", "post", "text":
		default:
			return nil, fmt.Errorf("deliverable kind %q is not file, post, or text", item.Kind)
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = "d" + strconv.Itoa(i+1)
		}
		if seen[id] {
			return nil, fmt.Errorf("deliverable id %q is repeated", id)
		}
		seen[id] = true
		text := clipDesktopOutcome(strings.Join(strings.Fields(item.Text), " "), 80)
		out = append(out, DesktopDeliverable{ID: id, Kind: kind, Text: text})
		if len(out) == desktopDeliverablesMax {
			break
		}
	}
	return out, nil
}

func desktopDeliverablesList(items []string) string {
	var b strings.Builder
	for i, item := range items {
		b.WriteString(strconv.Itoa(i+1) + ". " + item + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// DesktopDeliverablesNote is the run-start checklist shown to the worker.
func DesktopDeliverablesNote(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return "[系统] 用户这次明确要的交付物（结束前每一项都要交到用户聊天里。用户这次带来的原文件，以及 kind 为 text、内容是把原文件放到另一台机器或路径的，用落地路径在回复里确认，不要 deliver 那份原文件。其余文件和图片用 deliver 或 bot_generate_pdf，并把清单项 id 填进工具的 item_id；链接和答案写进回复；做不到的项要在回复里点名说明原因）：\n" +
		desktopDeliverablesList(items) +
		"\n某项的证据已经有了（例如截图已经截好）就直接交付，不要反复核对同一件事。"
}

func desktopDeliverablesJudgeBlock(items []string) string {
	return "交付清单（从用户要求里提取的明确交付物）：\n" + desktopDeliverablesList(items) + "\n" +
		"逐项核对这份清单：每一项都要在工具结果里有交到用户聊天的证据——deliver 成功（Delivered …）、bot_generate_pdf 的 Delivered 记录、send_to_user，或发布后读回的链接和页面；答案类的项可以由回复正文给出。" +
		"要的是图片或文件时，工具结果显示它已经用 deliver 或 bot_generate_pdf 交付、且更早的工具结果说明了它是怎么得到的（例如在程序运行时截取），这一项就算已交付：不要再要求当前截图去核对这张图的内容。" +
		"把用户已有的文件放到另一台机器或指定路径时，local_computer、ssh 或命令结果里的落地路径就是证据，不要求 deliver 把原文件再发回聊天。对这份原文件，工具结果写 NOT ATTACHED 是没有重复发回，不是缺交付。" +
		"清单每一项都有证据时 ok 为 true；否则 ok 为 false，gap 写出还缺哪几项。"
}

// JudgeDesktopOutcomeWithChecklist is JudgeDesktopOutcomeWithReply with the
// run's deliverables. With no items it is the same check.
func JudgeDesktopOutcomeWithChecklist(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText, reply, evidence string, image *ToolModelImage, items []string) (bool, string, error) {
	if len(items) == 0 {
		return JudgeDesktopOutcomeWithReply(ctx, cfg, httpClient, userText, reply, evidence, image)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": desktopOutcomeJudgeSystemPrompt()},
		map[string]interface{}{"role": "user", "content": desktopOutcomeUserContentChecklist(cfg, userText, items, reply, evidence, image)},
	}
	resp, err := desktopOutcomeComplete(ctx, cfg, httpClient, messages)
	if err != nil {
		return false, "", err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return false, "", fmt.Errorf("desktop outcome check returned nothing")
	}
	return parseDesktopOutcomeVerdict(resp.Choices[0].Message.Content)
}
