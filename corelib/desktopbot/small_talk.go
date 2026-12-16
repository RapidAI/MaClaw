package desktopbot

import (
	"strings"
	"unicode"
)

// Small talk: a greeting, a thank-you, a question about what the bot is,
// or a question about how the bot is doing. It asks for no work, so it is
// answered in words and never becomes a task.
//
// The list is narrow on purpose and the match is exact. The whole
// message, once punctuation and emoji are removed, has to be one of these
// phrases: "你好，顺便查一下北京天气" carries a request, so it is work
// and must never be answered with a greeting.
//
// Both sides read this one list. MaClawSrv answers a greeting with a
// reply, and the Hub keeps a greeting from becoming a work order when
// the decision never arrives. One list, so the two cannot drift apart.
//
// 2026-12-11: the bot on hub3 answered "你好：）" with a form letter and
// answered "你不好" with "收到「你不好」，这就开始做。", then opened a
// desktop run for it. The cause was not the wording. The intake decision
// timed out twice, so the message came back as a new task with the
// person's own words as the order.

const (
	// SmallTalkGreeting is a hello.
	SmallTalkGreeting = "greeting"
	// SmallTalkThanks is a thank-you.
	SmallTalkThanks = "thanks"
	// SmallTalkIdentity is a question about what the bot is.
	SmallTalkIdentity = "identity"
	// SmallTalkMood is a question about how the bot is doing.
	SmallTalkMood = "mood"
	// SmallTalkReaction is a message that is only punctuation or an emoji.
	SmallTalkReaction = "reaction"
)

// smallTalkMaxRunes bounds a message that can be small talk. A greeting
// is short; a long sentence carries work or a question, and that belongs
// to the decision, not to this list.
const smallTalkMaxRunes = 14

// smallTalkPhrases is the whole list. The key is the message with
// punctuation and spaces removed and letters lowercased; the value is the
// category it belongs to.
//
// The list holds whole phrases only. "好的" and "嗯" are left out on
// purpose: they answer a question as often as they greet, and answering
// one of them with a greeting would drop the answer.
var smallTalkPhrases = map[string]string{
	// greetings
	"你好":    SmallTalkGreeting,
	"您好":    SmallTalkGreeting,
	"大家好":   SmallTalkGreeting,
	"哈喽":    SmallTalkGreeting,
	"哈啰":    SmallTalkGreeting,
	"嗨":     SmallTalkGreeting,
	"嗨喽":    SmallTalkGreeting,
	"早上好":   SmallTalkGreeting,
	"中午好":   SmallTalkGreeting,
	"下午好":   SmallTalkGreeting,
	"晚上好":   SmallTalkGreeting,
	"早安":    SmallTalkGreeting,
	"午安":    SmallTalkGreeting,
	"晚安":    SmallTalkGreeting,
	"hi":    SmallTalkGreeting,
	"hello": SmallTalkGreeting,
	"hey":   SmallTalkGreeting,
	"yo":    SmallTalkGreeting,
	"hiya":  SmallTalkGreeting,
	"在吗":    SmallTalkGreeting,
	"在么":    SmallTalkGreeting,
	"有人吗":   SmallTalkGreeting,
	"有人么":   SmallTalkGreeting,

	// thanks
	"谢谢":       SmallTalkThanks,
	"谢谢你":      SmallTalkThanks,
	"多谢":       SmallTalkThanks,
	"多谢你":      SmallTalkThanks,
	"感谢":       SmallTalkThanks,
	"感谢你":      SmallTalkThanks,
	"辛苦了":      SmallTalkThanks,
	"麻烦你了":     SmallTalkThanks,
	"thx":      SmallTalkThanks,
	"thanks":   SmallTalkThanks,
	"thankyou": SmallTalkThanks,
	"thanku":   SmallTalkThanks,
	"ta":       SmallTalkThanks,

	// what the bot is
	"你是谁":     SmallTalkIdentity,
	"你叫什么":    SmallTalkIdentity,
	"你叫什么名字":  SmallTalkIdentity,
	"你的名字是什么": SmallTalkIdentity,
	"你是ai吗":   SmallTalkIdentity,
	"你是机器人吗":  SmallTalkIdentity,
	"你是人吗":    SmallTalkIdentity,
	"你是真人吗":   SmallTalkIdentity,
	"你能做什么":   SmallTalkIdentity,
	"你会做什么":   SmallTalkIdentity,
	"你是什么":    SmallTalkIdentity,
	"你是什么bot": SmallTalkIdentity,
	"你是什么助手":  SmallTalkIdentity,
	"你是什么机器人": SmallTalkIdentity,
	"你是哪个bot": SmallTalkIdentity,
	"介绍一下你自己": SmallTalkIdentity,

	// how the bot is doing
	"你好吗":    SmallTalkMood,
	"你还好吗":   SmallTalkMood,
	"你怎么样":   SmallTalkMood,
	"你好不好":   SmallTalkMood,
	"你还好吧":   SmallTalkMood,
	"你还好不好":  SmallTalkMood,
	"你没事吧":   SmallTalkMood,
	"你没事儿吧":  SmallTalkMood,
	"你累吗":    SmallTalkMood,
	"你累不累":   SmallTalkMood,
	"你开心吗":   SmallTalkMood,
	"你不好":    SmallTalkMood,
	"你心情怎么样": SmallTalkMood,
	"最近怎么样":  SmallTalkMood,
}

// smallTalkParticles are the soft endings a person puts on a greeting
// ("你好呀", "谢谢啦"). Only the end is trimmed, and the words before it
// still have to match on their own.
var smallTalkParticles = "呀啊哦噢喔嗯呢吧啦嘞哟嘛咯呵嘿嘻哈"

// SmallTalk is one detected small-talk message.
type SmallTalk struct {
	// Category is one of the SmallTalk constants.
	Category string
	// Core is the message with punctuation and spaces removed.
	Core string
}

// DetectSmallTalk reports whether a message asks for no work: a
// greeting, a thank-you, or a question about the bot itself.
//
// It is local and exact, so it costs nothing and cannot time out. That
// matters: the decision model behind intake is the one that timed out in
// the field, and a greeting that waited for it came back as a new task
// with the person's own words as the order.
func DetectSmallTalk(text string) (SmallTalk, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return SmallTalk{}, false
	}
	core := smallTalkCore(trimmed)
	if core == "" {
		// Only punctuation and emoji. That is a greeting with no words.
		return SmallTalk{Category: SmallTalkReaction, Core: core}, true
	}
	if r := []rune(core); len(r) > smallTalkMaxRunes {
		return SmallTalk{}, false
	}
	if category, ok := smallTalkPhrases[core]; ok {
		return SmallTalk{Category: category, Core: core}, true
	}
	if trimmedCore := trimSmallTalkParticles(core); trimmedCore != core {
		if category, ok := smallTalkPhrases[trimmedCore]; ok {
			return SmallTalk{Category: category, Core: trimmedCore}, true
		}
	}
	return SmallTalk{}, false
}

// smallTalkCore drops everything that carries no word: spaces,
// punctuation and emoji. What is left has to match a phrase on its own.
func smallTalkCore(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// trimSmallTalkParticles drops the soft endings one at a time, so
// "你好呀呀" loses both and "谢谢啦" loses one.
func trimSmallTalkParticles(core string) string {
	for {
		r := []rune(core)
		if len(r) < 2 {
			return core
		}
		last := r[len(r)-1]
		if !strings.ContainsRune(smallTalkParticles, last) {
			return core
		}
		core = string(r[:len(r)-1])
	}
}

// SmallTalkReply is the line a small-talk message gets when no model
// wrote one.
//
// It is the last resort: the model writes the answer when it answers at
// all, and this is what the person reads when it does not. The lines are
// short, warm and open no work, because the message they answer asked
// for none.
func SmallTalkReply(category string) string {
	return smallTalkReplyLine(category, smallTalkReplyTableHans)
}

// SmallTalkReplyForLang picks the same table by the operator's language,
// falling back to the message script when no tag is offered.
func SmallTalkReplyForLang(lang, content, category string) string {
	if !HostLangPrefersChinese(lang, content) {
		return smallTalkReplyLine(category, smallTalkReplyTableEn)
	}
	return smallTalkReplyLine(category, smallTalkReplyLineForLang(lang))
}

func smallTalkReplyLine(category string, table map[string]string) string {
	// No category: a reply that is not a greeting. It still has to
	// sound like a person waiting for work, not like a form letter.
	if line, ok := table[category]; ok && line != "" {
		return line
	}
	return table[""]
}

func smallTalkReplyLineForLang(lang string) map[string]string {
	if NormalizeHostLang(lang) == LangZhHant {
		return smallTalkReplyTableHant
	}
	return smallTalkReplyTableHans
}

var smallTalkReplyTableHans = map[string]string{
	SmallTalkThanks:   "不客气，随时吩咐。",
	SmallTalkIdentity: "我是这个群里的助手，你把要做的事直接说给我就行。",
	SmallTalkMood:     "我这边一直都在，你把要做的事说给我就行。",
	SmallTalkReaction: "我在，说吧。",
	SmallTalkGreeting: "你好呀，我在的。有什么要我做的？",
	"":                "我在，有什么要我做的？",
}

var smallTalkReplyTableHant = map[string]string{
	SmallTalkThanks:   "不客氣，隨時吩咐。",
	SmallTalkIdentity: "我是這個群裡的助手，你把要做的事直接說給我就行。",
	SmallTalkMood:     "我這邊一直都在，你把要做的事說給我就行。",
	SmallTalkReaction: "我在，說吧。",
	SmallTalkGreeting: "你好呀，我在的。有什麼要我做的？",
	"":                "我在，有什麼要我做的？",
}

var smallTalkReplyTableEn = map[string]string{
	// The English fallback never branched per category before the
	// localization pass: every non-reaction message got one line, and a
	// bare reaction got the other. Keep those exact wordings.
	SmallTalkThanks:   "I'm here — tell me what you'd like to do.",
	SmallTalkIdentity: "I'm here — tell me what you'd like to do.",
	SmallTalkMood:     "I'm here — tell me what you'd like to do.",
	SmallTalkGreeting: "I'm here — tell me what you'd like to do.",
	SmallTalkReaction: "Got it — let me know if you need anything.",
	"":                "I'm here — tell me what you'd like to do.",
}
