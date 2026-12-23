package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// DesktopOutcomeDecision is the evidence gate for one execute-phase finish.
// Continue keeps the same user turn open. Message is shown to the model only.
// Replace, when the turn is not continuing, is the chat text in place of the
// unchecked draft.
type DesktopOutcomeDecision struct {
	Continue bool
	Message  string
	Replace  string
}

// DesktopOutcomeReviewer reviews a desktop bot's finished draft against the
// turn's tool results and the latest screenshot. The draft itself is not
// evidence: the worker that wrote it is the one that can claim a result the
// screen does not show.
type DesktopOutcomeReviewer interface {
	ReviewDesktopOutcome(userText, draft string, history []ConversationEntry, image *ToolModelImage) DesktopOutcomeDecision
}

const desktopOutcomeUnconfirmed = "这一步的结果还没有对照桌面确认。"

// DesktopOutcomeEvidenceOmission marks a middle the check itself removed.
// The command did not skip that part. The judge must not report it as truncated output.
const DesktopOutcomeEvidenceOmission = "…[核对时略去中间]"

const desktopOutcomeJudgeSystem = "你只判断这一步的结果是否已经满足用户要求。只回复一个 JSON 对象 {\"ok\":true或false,\"gap\":\"...\"}。\n" +
	"ok 为 true 只在给出的工具结果或附上的桌面截图本身显示要求已经达成。\n" +
	"工具报错或画面与要求不符时 ok 为 false。只有要求出现在这台桌面的画面上时，才以截图为准：桌面截图与桌面工具文字不一致时采用截图。要求必须由这台桌面的画面证明时，没有可看的截图，并且用户消息也没有把最后一条桌面结果里的 screen_vision 标成这次截到的画面，ok 为 false；但 ssh 输出、网页读数、对话答复或 bot_generate_pdf 的 Delivered/PDF 校验已经足以证明对应结果时，不因为没有桌面截图判 false。看不到图片时，用户消息写明这次判断带着当前截图，或写明最后一条桌面工具结果里的 screen_vision 是这次截到的画面，那段读数才是这一屏：它列出本地 OCR 和 OmniParser 读到的文字和控件。用它确认这是不是用户要的那一屏。更早一条桌面结果里的 screen_vision 不是现在的画面。用户消息写明没有当前截图、且没有把最后一条读数标成这次截到的画面时，那些读数是更早的画面。没有这段读数、也没有可看的截图时，不能把画面算成已经达成。命令打印出来的正文就是该命令的输出，桌面截图不能把这段正文说成缺失或被截断。工具结果里的「" + DesktopOutcomeEvidenceOmission + "」是核对篇幅删掉的，不是命令漏打了这一段，不要据此说输出不完整。ssh 的输出单独判断远程命令：输出写明已经达成时，没有桌面截图也可以 ok 为 true，桌面截图也不能把它判成未达成。\n" +
	"用户消息附上的回复正文只说明回复里写了什么：要求只是在对话里回答问题、给建议或写一段话给用户看，回复正文已经答到时 ok 为 true，不需要截图；要求涉及桌面、网页、文件或发送时，回复正文不能当作已经做成的证据。用户要求把已有文件放到另一台机器、桌面或指定路径时，工具结果写明落地路径即算完成；不要因为没有把原文件用 deliver 再发回聊天而判未完成。对这份原文件，工具结果写 NOT ATTACHED 是没有重复发回，不是缺交付。\n" +
	"web_search 和 web_fetch 的结果证明查到或读到的来源内容，但不证明文件已经生成或交付。bot_generate_pdf 的 Delivered 结果证明该 PDF 已由服务器生成并交给用户，不需要桌面截图证明这次交付。该结果里的「Server-checked PDF first-page text:」是服务器校验链路从交付的 PDF 第一页提取的文本，是对附件内容的直接校验：它与用户要求相符时，可以把对应 PDF 交付判为达成；它缺失或不足以证明正文时，只能说明缺少这部分证据。send_to_user 的结果证明这段文字已发给用户，不证明文件或桌面效果。\n" +
	"例外：最后一条桌面结果是浏览器页面本身的读数（script ok: url … 或 probed page …）且要求是网页上的结果时，这段读数就是当前页面，不需要截图。\n" +
	"gap 必须用自然、口语化、像真人同事沟通的简短一句话（不超过 40 字、使用用户的语言）说明最终没达成的原因或需要用户配合的地方；严禁出现任何内部机制或工具术语（如 publish_plan、发布计划、deliver、probe、读回、回执、本轮、工具被拒、给用户的回复等），也不要写操作步骤或声称已经完成。"

// desktopOutcomeJudgeSystemPrompt binds the judge's user-facing gap sentence
// to the user's message language instead of forcing Chinese.
func desktopOutcomeJudgeSystemPrompt() string {
	return AppendResponseLanguageRules(desktopOutcomeJudgeSystem, "")
}

// steerUnsaidRoom turns a hard stop into the say-only continuation when a
// group room still has no action=say. Other turns, and a room whose two
// looks are already spent, keep the original stop. The ending sentence is
// not posted into the room.
func steerUnsaidRoom(cb LoopCallbacks, conversation []interface{}, history []ConversationEntry, userText, text string, shot *ToolModelImage, iteration, maxIter int) ([]interface{}, []ConversationEntry, bool) {
	say, ok := cb.(DesktopRoomSayGate)
	if !ok || !say.DesktopRoomSayStillMissing() || iteration+1 >= maxIter {
		return conversation, history, false
	}
	_, nudge, cont, _ := gateDesktopReply(cb, userText, text, history, shot, true)
	if !cont {
		return conversation, history, false
	}
	conversation = append(conversation, map[string]interface{}{
		"role":    "user",
		"content": nudge,
	})
	history = append(history, HostUserEntry(nudge))
	return conversation, history, true
}

// gateDesktopReply is the last rewrite before a reply leaves the loop.
// room is false when this exit cannot take another model round.
// checked reports that the reviewer REPLACED the draft: the host examined the
// turn's evidence and supplied the text, so the reply is a checked outcome
// rather than an unchecked claim beside failed calls.
func gateDesktopReply(cb LoopCallbacks, userText, text string, history []ConversationEntry, shot *ToolModelImage, room bool) (next, nudge string, cont, checked bool) {
	reviewer, ok := cb.(DesktopOutcomeReviewer)
	if !ok {
		return text, "", false, false
	}
	return ApplyDesktopOutcome(text, reviewer.ReviewDesktopOutcome(userText, text, history, shot), room)
}

// ApplyDesktopOutcome applies one review. room is false when the loop cannot
// take another model round. An unchecked draft does not become the reply.
// checked is true only for a Replace verdict: the returned text is then the
// host's own statement, not the model's claim.
func ApplyDesktopOutcome(content string, decision DesktopOutcomeDecision, room bool) (next, message string, cont, checked bool) {
	if decision.Continue && strings.TrimSpace(decision.Message) != "" && room {
		return content, strings.TrimSpace(decision.Message), true, false
	}
	if gap := strings.TrimSpace(decision.Replace); gap != "" && (!decision.Continue || !room) {
		return gap, "", false, true
	}
	if decision.Continue && !room {
		return desktopOutcomeUnconfirmed, "", false, false
	}
	return content, "", false, false
}

// JudgeDesktopOutcome asks the same model, in a separate call, whether the
// evidence meets the request. The worker's draft is not part of that call.
func JudgeDesktopOutcome(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText, evidence string, image *ToolModelImage) (bool, string, error) {
	return JudgeDesktopOutcomeWithReply(ctx, cfg, httpClient, userText, "", evidence, image)
}

// JudgeDesktopOutcomeWithReply also shows the check the reply the worker
// wrote. A request answered in the conversation itself (a chat question, a
// sentence to show the person) has no desktop result at all; without the
// reply the check could only say "the answer is not shown" and the person got
// that verdict instead of the answer (run on 2026-10-28: "适合喝什么茶").
// The reply proves only what it says, never that something was done.
func JudgeDesktopOutcomeWithReply(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, userText, reply, evidence string, image *ToolModelImage) (bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	user := desktopOutcomeUserContentWithReply(cfg, userText, reply, evidence, image)
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": desktopOutcomeJudgeSystemPrompt()},
		map[string]interface{}{"role": "user", "content": user},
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

func desktopOutcomeComplete(ctx context.Context, cfg corelib.MaclawLLMConfig, httpClient *http.Client, messages []interface{}) (*llm.Response, error) {
	if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		return doLLMRequestWithTools(ctx, cfg, messages, nil, ToolSurfaceInvocationPolicy{}, httpClient)
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		return llm.DoAnthropicRequest(ctx, cfg, messages, nil, httpClient)
	}
	return llm.DoOpenAIRequestWithOptions(ctx, cfg, messages, nil, httpClient, llm.OpenAIChatRequestOptions{})
}

func desktopOutcomeUserContent(cfg corelib.MaclawLLMConfig, userText, evidence string, image *ToolModelImage) interface{} {
	return desktopOutcomeUserContentWithReply(cfg, userText, "", evidence, image)
}

func desktopOutcomeUserContentWithReply(cfg corelib.MaclawLLMConfig, userText, reply, evidence string, image *ToolModelImage) interface{} {
	return desktopOutcomeUserContentChecklist(cfg, userText, nil, reply, evidence, image)
}

func desktopOutcomeUserContentChecklist(cfg corelib.MaclawLLMConfig, userText string, items []string, reply, evidence string, image *ToolModelImage) interface{} {
	text := "用户要求：\n" + clipDesktopOutcome(userText, 800) + "\n\n"
	if len(items) > 0 {
		text += desktopDeliverablesJudgeBlock(items) + "\n\n"
	}
	if r := strings.TrimSpace(reply); r != "" {
		text += "要交给用户的回复正文（只说明回复里写了什么；要求本身就是在对话里回答或说一句话时，据此判断；它不能证明桌面上做成了任何事）：\n" + clipDesktopOutcome(r, 1200) + "\n\n"
	}
	text += "工具结果：\n"
	if strings.TrimSpace(evidence) == "" {
		text += "（没有桌面工具结果）"
	} else {
		text += evidence
	}
	if desktopOutcomeEvidenceHasRecord(evidence, "desktop: ") {
		text += "\n\n桌面工具文字里的命令输出就是该命令打印的正文，桌面截图不能把这段正文说成缺失或被截断。只有要求出现在这台桌面的画面上时，才以截图为准。"
	}
	if strings.Contains(evidence, DesktopOutcomeEvidenceOmission) {
		text += "\n\n「" + DesktopOutcomeEvidenceOmission + "」是这次核对删掉的篇幅，不是命令漏打了这一段。"
	}
	if desktopOutcomeEvidenceHasSSH(evidence) {
		text += "\n\nssh 的输出判断远程命令。桌面截图不是那台机器的画面，不能用来否定 ssh 的输出。"
	}
	if desktopOutcomeEvidenceHasSupport(evidence) {
		text += "\n\nweb_search/web_fetch 是来源内容证据；bot_generate_pdf 的 Delivered 记录本身就是 PDF 已交付的证据，Server-checked PDF first-page text 是服务器校验链路从该附件第一页提取的内容校验。这样的 PDF 交付不需要桌面截图证明；截图只用于判断必须在桌面画面上看到的结果。"
	}
	if desktopOutcomePageRead(evidence) {
		// A page script or probe reads the live DOM of the attached tab:
		// URL, title and body text. For a result on a web page that is the
		// page itself, closer than pixels. run_dd708d80 published and read
		// back /p/<id> by script, then the check kept asking for a
		// screenshot until the reply was replaced by a gap text.
		text += "\n\n最后一条桌面工具结果是浏览器对当前页面本身的读数（script ok / probed page，带 URL、标题和正文）。要求是网页上的结果（发布、填写、打开某页）时，这段读数就是现在的页面，可以直接据此判断，不需要截图；读数里的 URL、标题、正文长度与要求相符时 ok 为 true。"
	}
	if image == nil || strings.TrimSpace(image.Base64) == "" {
		// A shot that could not be attached still leaves its caption and
		// reading on the latest desktop result. A command that only prints
		// the word screen_vision is not that capture.
		if desktopOutcomeUnattachedShot(evidence) {
			text += "\n\n图片没有附上。最后一条桌面工具结果里的 screen_vision 是这次截到的画面的读数，用它确认画面是不是用户要的那一屏。更早的读数不算。没有写在这段里的画面不能算已经达成。"
			return text
		}
		if desktopOutcomePageRead(evidence) {
			return text
		}
		text += "\n\n没有当前桌面截图。更早的截图不能当作现在的画面。"
		if desktopOutcomeEvidenceHasScreenVision(evidence) {
			text += "工具结果里的 screen_vision 也是更早的画面，不能用来确认现在已经达成。"
		}
		return text
	}
	if !cfg.SupportsVision {
		if desktopOutcomeCurrentScreenVision(evidence) {
			text += "\n\n这次判断看不到图片。最后一条桌面工具结果里的 screen_vision 是当前截图的读数，用它确认画面是不是用户要的那一屏。更早的读数不算。没有写在这段里的画面不能算已经达成。"
			return text
		}
		if desktopOutcomeEvidenceHasScreenVision(evidence) {
			text += "\n\n这次判断看不到图片。工具结果里的 screen_vision 不是当前截图，不能用来确认现在的画面。没有写明在当前截图里的画面不能算已经达成。"
			return text
		}
		text += "\n\n桌面截图已采集，但这次判断看不到图片，也没有 screen_vision。只能根据工具结果判断。工具结果没有写明的画面不能算已经达成。"
		return text
	}
	mime := strings.TrimSpace(image.MIME)
	if mime == "" {
		mime = "image/png"
	}
	atts := []MessageAttachment{{MimeType: mime, Data: image.Base64}}
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		return BuildAnthropicVisionContent(text, atts)
	}
	return BuildOpenAIVisionContent(text, atts)
}

// desktopOutcomeEvidenceHasSSH reports a tool record. A continuation line is
// indented, so a command that prints "ssh:" is not a second record.
func desktopOutcomeEvidenceHasSSH(evidence string) bool {
	return desktopOutcomeEvidenceHasRecord(evidence, "ssh: ")
}

func desktopOutcomeEvidenceHasSupport(evidence string) bool {
	for _, prefix := range []string{"web_search: ", "web_fetch: ", "bot_generate_pdf: ", "send_to_user: "} {
		if desktopOutcomeEvidenceHasRecord(evidence, prefix) {
			return true
		}
	}
	return false
}

func desktopOutcomeEvidenceHasScreenVision(evidence string) bool {
	return strings.Contains(evidence, "screen_vision:")
}

// desktopOutcomeCurrentScreenVision reports a reading on the latest desktop
// tool result. A later desktop action replaces the screen, so a reading left
// on an earlier result is not the picture this check is holding.
func desktopOutcomeCurrentScreenVision(evidence string) bool {
	record := lastDesktopOutcomeRecord(evidence)
	return strings.Contains(record, "screen_vision:")
}

// desktopOutcomePageRead reports a latest desktop result that read the
// attached browser page itself (page script or probe).
func desktopOutcomePageRead(evidence string) bool {
	record := strings.TrimPrefix(lastDesktopOutcomeRecord(evidence), "desktop: ")
	record = strings.TrimSpace(record)
	return strings.HasPrefix(record, "script ok: url http") || strings.HasPrefix(record, "probed page ")
}

func desktopOutcomeUnattachedShot(evidence string) bool {
	record := lastDesktopOutcomeRecord(evidence)
	return strings.Contains(record, "Desktop screenshot of display ") && strings.Contains(record, "screen_vision:")
}

func lastDesktopOutcomeRecord(evidence string) string {
	const mark = "\ndesktop: "
	rest := evidence
	if idx := strings.LastIndex(evidence, mark); idx >= 0 {
		rest = evidence[idx+1:]
	} else if !strings.HasPrefix(evidence, "desktop: ") {
		return ""
	}
	for _, next := range []string{"\nssh: ", "\nweb_search: ", "\nweb_fetch: ", "\nbot_generate_pdf: ", "\nsend_to_user: "} {
		if idx := strings.Index(rest, next); idx >= 0 {
			rest = rest[:idx]
		}
	}
	return rest
}

// desktopOutcomeEvidenceHasRecord reports a tool line. Continuation lines are
// indented, so a command that prints the same prefix is not another record.
func desktopOutcomeEvidenceHasRecord(evidence, prefix string) bool {
	for _, line := range strings.Split(evidence, "\n") {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func parseDesktopOutcomeVerdict(raw string) (bool, string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSpace(strings.TrimSuffix(raw, "```"))
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return false, "", fmt.Errorf("desktop outcome check was not json")
	}
	var parsed struct {
		OK  bool   `json:"ok"`
		Gap string `json:"gap"`
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &parsed); err != nil {
		return false, "", err
	}
	return parsed.OK, cleanDesktopOutcomeGap(parsed.Gap), nil
}

func cleanDesktopOutcomeGap(gap string) string {
	gap = strings.TrimSpace(gap)
	gap = strings.ReplaceAll(gap, "\r", " ")
	gap = strings.ReplaceAll(gap, "\n", " ")
	return clipDesktopOutcome(gap, 120)
}

func clipDesktopOutcome(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit])
}
