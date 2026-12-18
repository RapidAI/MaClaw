package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// skydiveToolCall is the one foreground action a wake may run.
// Tool "none" and a done/oscillation reply do not click.
type skydiveToolCall struct {
	Tool string
	Args map[string]interface{}
	Done bool
}

type skydiveBeat struct {
	actions    int
	epoch      uint64
	observeGen uint64
}

// bound reports that the beat carries a concrete arm epoch. Unit tests that
// only exercise action accounting may keep using the zero beat.
func (b *skydiveBeat) bound() bool {
	return b != nil && b.epoch != 0
}

// commitAllowed checks the arm epoch and the observation generation right
// before a tool call is dispatched. It runs again after the inject lock is
// held, so a stop that landed while waiting still blocks the action.
func (b *skydiveBeat) commitAllowed() bool {
	if !b.bound() {
		return true
	}
	if !skydiveRuntimeEpochValid(b.epoch) {
		return false
	}
	if b.observeGen != 0 && b.observeGen != skydiveCurrentObserveGen() {
		return false
	}
	return true
}

// skydiveObserveForWake captures the current foreground through the existing
// observe path, bound to the skydive owner. Tests replace it.
var skydiveObserveForWake = func(window string) (msg, image string, visionW, visionH int) {
	armed, epoch := skydiveRuntimeSnapshot()
	if !armed || epoch == 0 {
		return "", "", 0, 0
	}
	ok := skydiveRunToolEpoch(epoch, func() {
		res := computerUseObserve(0, window, true, true)
		msg = res.Message
		globalComputerUse.mu.Lock()
		image = globalComputerUse.pendingModelImage
		globalComputerUse.mu.Unlock()
		if sess := cuSessionForOwner(skydiveOwner); sess != nil {
			if last := sess.LastObserve(); last != nil {
				visionW = last.Meta.VisionWidth
				visionH = last.Meta.VisionHeight
			}
		}
	})
	if !ok {
		return "", "", 0, 0
	}
	return msg, image, visionW, visionH
}

// skydiveAskModel asks the current assistant model for one action.
// The playbook is already in the prompt. Tests replace it.
var skydiveAskModel = func(ctx context.Context, a *App, prompt, observeText, image string, visionW, visionH int) (skydiveToolCall, error) {
	if a == nil {
		return skydiveToolCall{Tool: "none"}, nil
	}
	cfg := a.aiAssistantUpstreamLLMConfig()
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return skydiveToolCall{Tool: "none"}, nil
	}
	messages := skydiveModelMessages(prompt, observeText, image, visionW, visionH)
	callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	resp, err := doSimpleLLMRequest(callCtx, cfg, messages, &http.Client{Timeout: 45 * time.Second}, 45*time.Second)
	if err != nil {
		return skydiveToolCall{}, err
	}
	if resp == nil {
		return skydiveToolCall{Tool: "none"}, nil
	}
	return skydiveParseAction(resp.Content), nil
}

// skydiveModelMessages attaches the observe image only when its pixel size
// equals this turn's VisionWidth and VisionHeight. A diff crop and a
// session ScreenshotB64 of a different size stay out of the request.
func skydiveModelMessages(prompt, observeText, image string, visionW, visionH int) []interface{} {
	var messages []interface{}
	messages = append(messages, map[string]string{"role": "system", "content": prompt})
	user := observeText
	if image != "" && visionW > 0 && visionH > 0 && computerUseLLMSupportsVision() {
		if w, h, ok := decodeImageSizeB64(image); ok && w == visionW && h == visionH {
			messages = append(messages, map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{"type": "text", "text": observeText},
					map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64," + image}},
				},
			})
			user = ""
		}
	}
	if user != "" || len(messages) == 1 {
		messages = append(messages, map[string]string{"role": "user", "content": observeText})
	}
	return messages
}

func skydiveCheckPrompt() string {
	return "只回答三个字段，不要点击：做完了没有、要不要继续、下一步。"
}

// skydiveAskCheck is the second question after the model claims it is done
// or repeats the last action. The question itself never clicks.
var skydiveAskCheck = func(a *App, observed, image string, visionW, visionH int) {
	_, _ = skydiveAskModel(context.Background(), a, skydiveCheckPrompt(), observed, image, visionW, visionH)
}

func skydiveRepeatsLast(call skydiveToolCall) bool {
	if !skydiveMovesForeground(call.Tool) {
		return false
	}
	sig := skydiveActionSig(call)
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return sig != "" && sig == skydiveRT.lastAction
}

func skydiveWakePrompt() string {
	skydiveRT.mu.Lock()
	said := strings.TrimSpace(skydiveRT.utterance)
	skydiveRT.mu.Unlock()
	var b strings.Builder
	b.WriteString(computeruse.PlaybookBeforePerception())
	b.WriteString("\n这一轮最多一个会动前台的动作。跟当前要做的事无关就回答 {\"tool\":\"none\"}。")
	b.WriteString("只输出 JSON：{\"tool\":\"computer_click|computer_scroll|computer_focus|computer_type|computer_key|none\",\"ref\":\"\",\"x\":0,\"y\":0,\"done\":false}。")
	if said != "" {
		b.WriteString("\n操作者刚才说：")
		b.WriteString(said)
	}
	return b.String()
}

func skydiveParseAction(raw string) skydiveToolCall {
	text := strings.TrimSpace(raw)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return skydiveToolCall{Tool: "none"}
	}
	var payload struct {
		Tool string                 `json:"tool"`
		Ref  string                 `json:"ref"`
		X    int                    `json:"x"`
		Y    int                    `json:"y"`
		Text string                 `json:"text"`
		Key  string                 `json:"key"`
		Done bool                   `json:"done"`
		Args map[string]interface{} `json:"args"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		return skydiveToolCall{Tool: "none"}
	}
	args := payload.Args
	if args == nil {
		args = map[string]interface{}{}
	}
	if payload.Ref != "" {
		args["ref"] = payload.Ref
	}
	if _, ok := args["x"]; !ok && (payload.X != 0 || payload.Y != 0) {
		args["x"] = payload.X
		args["y"] = payload.Y
	}
	if payload.Text != "" {
		args["text"] = payload.Text
	}
	if payload.Key != "" {
		args["key"] = payload.Key
	}
	tool := strings.TrimSpace(payload.Tool)
	if tool == "" {
		tool = "none"
	}
	return skydiveToolCall{Tool: tool, Args: args, Done: payload.Done}
}

func skydiveMovesForeground(tool string) bool {
	switch tool {
	case "computer_click", "computer_type", "computer_key", "computer_scroll",
		"computer_drag", "computer_focus", "computer_select", "computer_scroll_into_view":
		return true
	default:
		return false
	}
}

func skydiveBeatPerform(beat *skydiveBeat, call skydiveToolCall) string {
	if call.Done || call.Tool == "" || call.Tool == "none" {
		return ""
	}
	if !beat.commitAllowed() {
		return ""
	}
	if skydiveMovesForeground(call.Tool) {
		if beat != nil && beat.actions >= 1 {
			return call.Tool + ": refused, this wake already acted"
		}
		if beat != nil {
			beat.actions++
		}
	}
	sig := skydiveActionSig(call)
	skydiveRT.mu.Lock()
	repeat := sig != "" && sig == skydiveRT.lastAction
	skydiveRT.mu.Unlock()
	if repeat {
		if beat != nil && beat.actions > 0 {
			beat.actions--
		}
		return ""
	}
	var out string
	ran := skydiveRunToolBeat(beat, func() {
		if skydiveToolDispatch != nil {
			out = skydiveToolDispatch(call)
		} else {
			out = skydiveDispatchTool(call)
		}
	})
	if !ran {
		return ""
	}
	if skydiveMovesForeground(call.Tool) && beat.commitAllowed() {
		skydiveRT.mu.Lock()
		skydiveRT.lastAction = sig
		skydiveRT.mu.Unlock()
		skydiveMarkActing()
	}
	return out
}

func skydiveActionSig(call skydiveToolCall) string {
	raw, err := json.Marshal(call.Args)
	if err != nil {
		return call.Tool
	}
	return call.Tool + " " + string(raw)
}

// skydiveToolDispatch replaces the tool handler in tests.
var skydiveToolDispatch func(skydiveToolCall) string

func skydiveDispatchTool(call skydiveToolCall) string {
	switch call.Tool {
	case "computer_click":
		return cuHandleClick(call.Args)
	case "computer_type":
		return cuHandleType(call.Args)
	case "computer_key":
		return cuHandleKey(call.Args)
	case "computer_scroll":
		return cuHandleScroll(call.Args)
	case "computer_focus":
		return cuHandleFocus(call.Args)
	case "computer_drag":
		return cuHandleDrag(call.Args)
	case "computer_select":
		return cuHandleSelect(call.Args)
	case "computer_scroll_into_view":
		return cuHandleScrollIntoView(call.Args)
	default:
		return ""
	}
}

// skydiveRunWake is one screen wake. It holds the chat screen gate across
// the model call and the inject lock only around observe and the one action.
func skydiveRunWake(a *App) {
	if !skydiveArmed() || skydiveYieldToAcceptance() {
		return
	}
	defer skydiveClearWakeObserved()
	skydiveClearWakeObserved()
	release, msg := skydiveBeginWake()
	if msg != "" || release == nil {
		return
	}
	defer release()
	defer skydiveFinishWakeSteps()

	key := ""
	if a != nil {
		skydiveRT.mu.Lock()
		key = skydiveRT.sessionKey
		skydiveRT.mu.Unlock()
	}
	if strings.TrimSpace(key) == "" {
		key = desktopUserID
	}
	requestID := fmt.Sprintf("skydive-%d", time.Now().UnixNano())
	if a != nil {
		a.emitAIAssistantForegroundRoundStarted(requestID, key, "", "Skydive")
	}

	armed, epoch := skydiveRuntimeSnapshot()
	if !armed || epoch == 0 {
		return
	}
	window := strings.TrimSpace(cuForegroundTitle())
	observed, image, visionW, visionH := skydiveObserveForWake(window)
	if strings.Contains(observed, "not in the foreground") || strings.Contains(observed, "could not bring") {
		return
	}
	if !skydiveRuntimeEpochValid(epoch) {
		return
	}
	beat := &skydiveBeat{epoch: epoch, observeGen: skydiveMarkWakeObserved()}
	ctx := skydiveModelContext()
	if ctx == nil {
		return
	}
	call, err := skydiveAskModel(ctx, a, skydiveWakePrompt(), observed, image, visionW, visionH)
	if err != nil {
		return
	}
	if !beat.commitAllowed() || skydiveYieldToAcceptance() {
		return
	}
	if call.Done || skydiveRepeatsLast(call) {
		skydiveAskCheck(a, observed, image, visionW, visionH)
		return
	}
	_ = skydiveBeatPerform(beat, call)
	if a != nil && strings.TrimSpace(observed) != "" {
		a.emitAIAssistantStreamEvent("ai-assistant-token", AIAssistantStreamEvent{
			RequestID:  requestID,
			SessionKey: key,
			Text:       skydiveCaption(call),
		})
	}
}

func skydiveCaption(call skydiveToolCall) string {
	if call.Tool == "" || call.Tool == "none" {
		return ""
	}
	return call.Tool
}

func skydiveFinishWakeSteps() {
	sess := cuSessionForOwner(skydiveOwner)
	if sess == nil {
		return
	}
	if paused, stopped := sess.ControlState(); paused || stopped {
		return
	}
	if skydiveSessionShouldStop(sess) {
		skydiveStopForSession(sess)
	}
}

func skydiveSessionShouldStop(sess *computeruse.Session) bool {
	if sess == nil {
		return false
	}
	if sess.WindowHung() || sess.InputDenied() {
		return true
	}
	_, exhausted := sess.StepsExhausted()
	return exhausted
}

func skydiveStopForSession(sess *computeruse.Session) {
	msg := "Skydive 已停止。"
	switch {
	case sess != nil && sess.WindowHung():
		msg = "Skydive 已停止：前台窗口没有响应。"
	case sess != nil && sess.InputDenied():
		msg = "Skydive 已停止：前台窗口拒绝了输入。"
	default:
		msg = "Skydive 已停止：这一轮的步数用完了。"
	}
	if a := skydiveCurrentApp(); a != nil {
		a.ShowToast(msg, "warning")
	}
	skydiveDisarmFromControl()
}
