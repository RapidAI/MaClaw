package desktopbot

import (
	"strings"
)

// A status question asks how work already under way is going, or what it
// already produced. It asks for no new work, so it is answered with the
// state of the running tasks and never becomes a task of its own.
//
// The list is narrow on purpose and the match is exact, like
// DetectSmallTalk's: the whole message, once punctuation and emoji are
// removed, has to be one of these phrases. "顺便把进度条做了" carries work,
// so it is work and must never be answered with a status.
//
// The reason this table exists (2026-12-12): the decision model that tells
// "new task" from "status question" timed out on hub3 for every message
// (srv 8s + late 5s, both exhausted), so every status question fell back
// to "a task that was never understood" and opened a desktop run. The
// person's question about their running job turned into a second job.
//
// Both sides read this one list — srv's intake and Hub's fallback — so the
// two cannot drift apart, the same contract DetectSmallTalk keeps.
const (
	// StatusQuestionDone asks whether the work is finished.
	StatusQuestionDone = "done"
	// StatusQuestionProgress asks how far the work has got.
	StatusQuestionProgress = "progress"
)

// statusQuestionMaxRunes bounds a message that can be a status question.
// A question about the running work is short; a long sentence carries an
// order, and that belongs to the decision, not to this list.
const statusQuestionMaxRunes = 40

// statusQuestionPhrases is the whole list. The key is the message with
// punctuation and spaces removed and letters lowercased; the value is the
// kind of question it is.
//
// The list holds whole phrases only. "进度" alone is left out on purpose:
// it is a word inside an order as often as it is a question, and answering
// an order with a status line would lose the order.
var statusQuestionPhrases = map[string]string{
	// is it done
	"好了吗":   StatusQuestionDone,
	"好了没":   StatusQuestionDone,
	"完成了吗":  StatusQuestionDone,
	"完成没":   StatusQuestionDone,
	"做完了吗":  StatusQuestionDone,
	"做完了没":  StatusQuestionDone,
	"做完了":   StatusQuestionDone,
	"改完了吗":  StatusQuestionDone,
	"改完了没":  StatusQuestionDone,
	"改完了":   StatusQuestionDone,
	"改好了吗":  StatusQuestionDone,
	"弄完了吗":  StatusQuestionDone,
	"弄好了吗":  StatusQuestionDone,
	"写完了吗":  StatusQuestionDone,
	"修好了吗":  StatusQuestionDone,
	"装好了吗":  StatusQuestionDone,
	"配置好了吗": StatusQuestionDone,
	"办完了吗":  StatusQuestionDone,
	"已经好了":  StatusQuestionDone,
	"已经做完了": StatusQuestionDone,
	"已经完成了": StatusQuestionDone,
	"已经改完了": StatusQuestionDone,
	"已经弄完了": StatusQuestionDone,
	"已经写完了": StatusQuestionDone,
	"已经跑完了": StatusQuestionDone,
	"已经发完了": StatusQuestionDone,
	"可以了吗":  StatusQuestionDone,
	"能了吗":   StatusQuestionDone,
	"结束了吗":  StatusQuestionDone,
	"搞定了吗":  StatusQuestionDone,
	"发了吗":   StatusQuestionDone,
	"发送了吗":  StatusQuestionDone,
	"发完了吗":  StatusQuestionDone,
	"下载完了吗": StatusQuestionDone,
	"买好了吗":  StatusQuestionDone,
	"下单了吗":  StatusQuestionDone,
	"到货了吗":  StatusQuestionDone,
	"部署好了吗": StatusQuestionDone,
	"编译好了吗": StatusQuestionDone,
	"测试完了吗": StatusQuestionDone,
	// The key is the message with punctuation AND spaces removed, so an
	// English phrase is written without its spaces.
	"isitdone":   StatusQuestionDone,
	"areyoudone": StatusQuestionDone,
	"doneyet":    StatusQuestionDone,
	"finished":   StatusQuestionDone,

	// how far is it
	"进度怎么样了":     StatusQuestionProgress,
	"进度怎么样":      StatusQuestionProgress,
	"进展怎么样了":     StatusQuestionProgress,
	"进展怎么样":      StatusQuestionProgress,
	"做到哪了":       StatusQuestionProgress,
	"做到哪儿了":      StatusQuestionProgress,
	"到哪一步了":      StatusQuestionProgress,
	"到哪一步":       StatusQuestionProgress,
	"怎么样了":       StatusQuestionProgress,
	"现在什么情况":     StatusQuestionProgress,
	"什么情况了":      StatusQuestionProgress,
	"还在跑吗":       StatusQuestionProgress,
	"还在跑":        StatusQuestionProgress,
	"跑完了吗":       StatusQuestionProgress,
	"任务进度":       StatusQuestionProgress,
	"任务状态":       StatusQuestionProgress,
	"后台任务状态":     StatusQuestionProgress,
	"后台任务进度":     StatusQuestionProgress,
	"wherearewe": StatusQuestionProgress,
	"howfar":     StatusQuestionProgress,
	"status":     StatusQuestionProgress,
	"progress":   StatusQuestionProgress,
}

// StatusQuestion is one detected status question.
type StatusQuestion struct {
	// Kind is one of the StatusQuestion constants.
	Kind string
	// Core is the message with punctuation and spaces removed.
	Core string
}

// DetectStatusQuestion reports whether a message asks about work that is
// already running rather than asking for work of its own.
//
// It is local and exact, so it costs nothing and cannot time out. That
// matters for the same reason DetectSmallTalk's local check matters: the
// decision model behind intake is the one that timed out in the field, and
// a question that waited for it came back as a new task with the person's
// own words as the order.
func DetectStatusQuestion(text string) (StatusQuestion, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return StatusQuestion{}, false
	}
	core := smallTalkCore(trimmed)
	if core == "" {
		return StatusQuestion{}, false
	}
	if r := []rune(core); len(r) > statusQuestionMaxRunes {
		return StatusQuestion{}, false
	}
	if kind, ok := statusQuestionPhrases[core]; ok {
		return StatusQuestion{Kind: kind, Core: core}, true
	}
	return StatusQuestion{}, false
}

// StatusQuestionReply is the line a status question gets when no status
// could be read. It says that nothing is known yet instead of reading like
// a receipt for a task the person did not ask for.
//
// It is the last resort: the model's own answer is what the person reads
// when there is one.
func StatusQuestionReply() string {
	return "现在还没有正在进行的任务，可以直接说要做什么。"
}
