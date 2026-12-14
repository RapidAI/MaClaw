package desktopbot

import "testing"

// A new order must not be swallowed by the question that is open. The
// request vocabulary does not always sit at the very front of the
// sentence: a modal or a politeness word can come first
// (「能不能帮我装一下」), and a request verb can be part of a longer
// word (「检查一下」).
//
// The cost of getting this wrong is the one this table exists to avoid:
// the person ordered work, and the order was eaten by a question that
// was open. The message then goes to the work that is waiting and the
// order is never done.
func TestDetectPendingAnswerKeepsANewOrderBehindAModal(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连上的入口。"
	cases := []struct {
		name string
		text string
	}{
		{"a can-you order", "能不能帮我装一下安卓环境"},
		{"a may-you order", "可以帮我查一下天气吗"},
		{"a now order", "现在查一下日志"},
		{"a check order", "检查一下日志"},
		{"a then order", "然后帮我把桌面上那个文件删了"},
		{"an english need order", "i need the android sdk installed"},
		{"an english can order", "can you install the android sdk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := DetectWorkOrder(tc.text); !ok {
				t.Fatalf("DetectWorkOrder(%q) = not a work order, want a work order", tc.text)
			}
			if _, ok := DetectPendingAnswer(tc.text, question); ok {
				t.Fatalf("DetectPendingAnswer(%q) = an answer, want not an answer", tc.text)
			}
		})
	}
}

// The answers the table exists for stay answers. A request word inside
// an answer does not turn the answer into an order, and a leading
// politeness word does not turn the answer into an order either.
func TestDetectPendingAnswerKeepsTheDocumentedAnswers(t *testing.T) {
	question := "要在 mini 上训练，我需要一个能连到的入口。"
	cases := []struct {
		name string
		text string
	}{
		{"an option letter", "A"},
		{"an option letter in a sentence", "C，mini 和这台 Windows 在同一个局域网"},
		{"the facts the question asked for", "mini 的地址是 192.168.1.155，用户名 znsoft"},
		{"where the person put the facts", "已经存入知识库，你检索下"},
		{"what the person did", "我查了一下"},
		{"a report that starts with a politeness word", "还是不行"},
		{"a go-ahead", "确认"},
		{"a go-ahead with a particle", "好的"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := DetectPendingAnswer(tc.text, question); !ok {
				t.Fatalf("DetectPendingAnswer(%q) = not an answer, want an answer", tc.text)
			}
		})
	}
}
