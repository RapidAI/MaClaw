package desktopbot

import (
	"strings"
	"unicode"
)

// A work order asks the assistant to do something: 「需要flutter+3d的native
// 游戏」, 「帮我把安卓编译环境装好」, 「install the android sdk」.
//
// The other three tables (small talk, status question, bare confirmation)
// say what must never become a task. This one says the other half of the
// same rule: what must not be dropped when the decision never arrived.
//
// Why this table exists (2026-12-12): on hub3 the decision model behind
// intake timed out for 181 of 223 messages. The model is a reasoning
// model, and this decision makes it reason for 20-80 seconds over a
// prompt the decision budget (8s) cannot hold, so the decision was
// missing four times out of five. The fallback then answered 「这句我还
// 没判断出是要做事还是聊天」 and threw the message away: a person who
// asked for a Flutter game got no work and was told to ask again.
//
// The list is narrow on purpose, the same contract the other tables
// keep:
//
//   - A marker alone is not an order. The words after it have to name
//     something: 「需要」 on its own asks for nothing, and neither does
//     「帮我」.
//   - A refusal is not an order: the marker has to be free of a
//     negation right in front of it, so 「别安装那个」 is not an
//     install.
//   - The tables that claim a message asks for no work come first. A
//     greeting, a status question and a bare confirmation are never a
//     work order, whatever else they contain.
//
// Both sides read this one list — srv's intake and Hub's fallback — so
// the two cannot drift apart, the same contract DetectSmallTalk keeps.
const (
	// WorkOrderRequest asks the assistant to do something.
	WorkOrderRequest = "request"
)

// WorkOrder is one detected work order.
type WorkOrder struct {
	// Kind is one of the WorkOrder constants.
	Kind string
	// Core is the message with punctuation and spaces removed.
	Core string
	// Marker is the request marker that matched.
	Marker string
}

// workOrderMarkers are the request markers. A marker says the person is
// asking for something rather than talking.
//
// The list holds phrases, not single verbs: 「装」 on its own is as often
// a description ("这个包装好了") as an order, while 「安装」 is one.
var workOrderMarkers = []string{
	// asking for something to exist
	"需要", "我要", "我想", "我需要", "我想要", "我打算",
	"帮我", "帮忙", "给我", "替我", "麻烦", "请你", "请帮", "请给",
	"做个", "做一个", "写个", "写一个", "写份", "写段", "搭个", "画个",
	// doing something to the machine
	"安装", "下载", "部署", "编译", "打包", "生成", "制作", "创建",
	"搭建", "构建", "配置", "启动", "运行", "打开", "关闭", "测试",
	"搜索", "查找", "检索", "截图", "打印", "复制",
	"发送", "发到", "发布", "订阅", "定时", "提醒",
	"修复", "调试", "重构", "实现", "开发", "设计",
	"翻译", "整理", "分析", "总结", "提取", "导出", "上传", "导入",
	"换成", "改成", "变成", "加上", "补上", "接上", "去掉", "删除", "清理",
	// a named thing to do next
	"查一下", "查下", "看一下", "看下", "找一下", "找下",
	"跑一下", "跑个", "试一下", "试试", "讲讲", "解释一下", "解释下",
	"列一下", "列个", "统计一下", "整理一下", "接一下", "上报",
}

// workOrderVerbStarts are the single verbs that open a message as an
// order: 「查北京天气」, 「改成重庆」, 「删掉那个文件」.
//
// They only count in that position. 「我查了一下」 is what the person
// did, not what they are asking for, and 「把安卓环境装好」 is counted by
// its own marker.
var workOrderVerbStarts = []string{
	"查", "找", "写", "做", "装", "跑", "修", "开", "建", "画",
	"读", "录", "发", "改", "删", "配", "加", "拉", "抓", "爬",
	"把",
	// 「检查」与「查」是同一件事的两个说法（「查一下」是动词 + 一下，
	// 「检查一下」也是）。它不在 workOrderMarkers 里 —— 「检查」单独出现
	// 时多半是在描述（「这个检查很奇怪」），只有**开头**才是下单。
	"检查",
	// 开头直接下达重试/重连动作（「重试连接你自己的云桌面」「重连云桌面」）
	// 属于新指令；单独两个字「重试」后面没有宾语，仍按短回复放行。
	"重新连接", "重试", "重连",
}

// workOrderEnglishMarkers are the English request markers. They are
// matched as whole words, so "installation" is not an "install".
var workOrderEnglishMarkers = []string{
	"build", "create", "make", "write", "generate", "install", "download",
	"search", "find", "open", "close", "setup", "configure", "deploy",
	"compile", "run", "test", "fix", "refactor", "implement", "translate",
	"organize", "clean", "delete", "export", "import", "screenshot",
	"print", "copy", "send", "publish", "schedule", "remind", "need",
	"want", "please", "help", "show", "list", "explain", "draw", "design",
	"develop", "convert", "extract", "summarize", "report", "check", "retry", "reconnect",
}

// workOrderNegations are the words that turn a marker into a refusal.
// The marker has to be free of one right in front of it.
var workOrderNegations = []string{
	"不", "别", "甭", "勿", "没", "无需", "不用", "不要", "不必",
	"没必要", "取消", "停止", "算了", "无需再", "不用再", "别再",
}

// workOrderNegationEnds are the English negations.
var workOrderNegationEnds = []string{
	"don't", "dont", "do not", "no", "never", "stop", "cancel",
}

// DetectWorkOrder reports whether a message asks for work to be done.
//
// It is local and exact, so it costs nothing and cannot time out. That
// matters for the same reason the other local tables matter: the
// decision model behind intake is the one that timed out in the field,
// and a message that waited for it came back with nothing done.
func DetectWorkOrder(text string) (WorkOrder, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return WorkOrder{}, false
	}
	// The tables that claim a message asks for no work come first. They
	// are exact, so a message they claim is never a work order.
	if _, ok := DetectSmallTalk(trimmed); ok {
		return WorkOrder{}, false
	}
	if _, ok := DetectStatusQuestion(trimmed); ok {
		return WorkOrder{}, false
	}
	if _, ok := DetectBareConfirmation(trimmed); ok {
		return WorkOrder{}, false
	}
	core := smallTalkCore(trimmed)
	if core == "" {
		return WorkOrder{}, false
	}
	if marker, ok := matchWorkOrderMarker(core); ok {
		return WorkOrder{Kind: WorkOrderRequest, Core: core, Marker: marker}, true
	}
	flat := workOrderFlat(trimmed)
	if marker, ok := matchWorkOrderEnglishMarker(flat); ok {
		return WorkOrder{Kind: WorkOrderRequest, Core: core, Marker: marker}, true
	}
	return WorkOrder{}, false
}

// matchWorkOrderMarker finds the request marker in a message that has
// lost its punctuation and spaces.
func matchWorkOrderMarker(core string) (string, bool) {
	for _, marker := range workOrderMarkers {
		offset := 0
		for offset < len(core) {
			rest := core[offset:]
			idx := strings.Index(rest, marker)
			if idx < 0 {
				break
			}
			absIdx := offset + idx
			after := rest[idx+len(marker):]
			offset = absIdx + len(marker)
			if workOrderNegatedBefore(core[:absIdx]) {
				continue
			}
			if !workOrderHasContentAfter(after) {
				continue
			}
			return marker, true
		}
	}
	// A verb that opens the message is an order in that position only.
	for _, verb := range workOrderVerbStarts {
		if !strings.HasPrefix(core, verb) {
			continue
		}
		rest := core[len(verb):]
		if !workOrderHasContentAfter(rest) {
			continue
		}
		return verb, true
	}
	return "", false
}

// matchWorkOrderEnglishMarker finds an English request marker as a whole
// word, with a word after it.
func matchWorkOrderEnglishMarker(flat string) (string, bool) {
	words := strings.Fields(flat)
	if len(words) < 2 {
		return "", false
	}
	for i, word := range words {
		for _, marker := range workOrderEnglishMarkers {
			if word != marker {
				continue
			}
			if i+1 >= len(words) {
				// The marker is the last word: "install" alone asks for
				// nothing in particular.
				continue
			}
			if workOrderNegatedEnglishBefore(words[:i]) {
				continue
			}
			return marker, true
		}
	}
	return "", false
}

// workOrderNegatedBefore reports whether the text right before a marker
// refuses it.
func workOrderNegatedBefore(before string) bool {
	for _, negation := range workOrderNegations {
		if strings.HasSuffix(before, negation) {
			return true
		}
	}
	return false
}

// workOrderNegatedEnglishBefore reports whether the words before an
// English marker refuse it.
func workOrderNegatedEnglishBefore(words []string) bool {
	if len(words) == 0 {
		return false
	}
	last := words[len(words)-1]
	for _, negation := range workOrderNegationEnds {
		if last == negation {
			return true
		}
	}
	return false
}

// workOrderHasContentAfter reports whether anything is left after a
// marker. A marker with nothing after it asks for nothing.
func workOrderHasContentAfter(rest string) bool {
	for _, r := range rest {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// workOrderFlat keeps the words of a message apart: punctuation becomes
// a space, so an English marker is matched as a word and not inside
// another word.
func workOrderFlat(text string) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
			continue
		}
		if !lastSpace {
			b.WriteRune(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}
