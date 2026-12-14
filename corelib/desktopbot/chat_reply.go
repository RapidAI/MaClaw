package desktopbot

// The two lines the chat path uses when the model did not write one.
//
// They are shared on purpose: srv's intake and Hub's fallback must not
// drift apart, the same contract DetectSmallTalk keeps.

// UndecidedChatReply is the line a message gets when the decision about it
// never arrived.
//
// It is what the person reads when the model that tells a new task from a
// chat line missed twice, or when the server could not be reached at all.
// The message then stays a discussion: no run is started, and the person is
// told that plainly.
//
// The wording has to be honest about the gap. It must not read like a
// receipt for a task (「收到，这就开始做」), because no task was started,
// and it must not blame the person. It says the work was not started and
// asks for the order once more.
func UndecidedChatReply() string {
	return "这句我还没判断出是要做事还是聊天，所以没有自己开任务。你再说一句要做什么，我就去做。"
}

// UndecidedOrderReply is the line a message gets when nobody could
// classify it and the words were kept instead of dropped.
//
// It is the second line of the same contract as UndecidedChatReply: that one
// says the message was thrown away, this one says the order is still here.
// The person gets one word to answer with, and the work starts from the words
// they already wrote. It must not read like a receipt for a task — nothing
// has started yet.
func UndecidedOrderReply() string {
	return "这句我先按活记着，还没开工。你说一句「开工」，我就按这句去做。"
}

// AskFallbackReply is the line a question gets when the model asked one
// but wrote no question.
//
// A question with no words in it is still a question: it asks for nothing
// to be started, so it must not become a task with the person's own words
// as the order.
func AskFallbackReply() string {
	return "有一点需要你确认，可这次没读出来。你再说一下要做的事。"
}

// NothingRunningReply is the line a 「继续」 gets when nothing is running.
//
// A continue with nothing to continue is a chat line, not an order. It
// says plainly that there is no job to pick up and asks what to do, so the
// person is never handed a task named 「继续」.
func NothingRunningReply() string {
	return "现在没有正在进行的任务可以直接接着做。你说要做什么，我就去做。"
}
