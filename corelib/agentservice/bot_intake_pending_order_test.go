package agentservice

import "testing"

// A new order must not be eaten by the question that is open, even when
// the order does not open with the request word itself: a modal or a
// politeness word can come first (「能不能帮我装一下」).
//
// The fallback reads the pending answer first, so a message the answer
// table claims is a reply goes to the work that is waiting and the order
// the person gave is never done.
func TestIntakeFallbackKeepsANewOrderBehindAModalWhileAQuestionIsOpen(t *testing.T) {
	pending := Commitment{
		ID:           "commitment_open_question",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "Mac mini 现在够不到。你方便怎么给？",
	}
	for _, content := range []string{
		"能不能帮我装一下安卓环境",
		"可以帮我查一下天气吗",
		"现在查一下日志",
		"检查一下日志",
		"然后帮我把桌面上那个文件删了",
		"i need the android sdk installed",
		"can you install the android sdk",
	} {
		got := intakeFallbackDecision(content, "timeout", "", "", &pending)
		if got.Kind != "new" {
			t.Fatalf("intakeFallbackDecision(%q).Kind = %q, want new: the order must not be swallowed by the open question", content, got.Kind)
		}
		if got.CommitmentID != "" {
			t.Fatalf("intakeFallbackDecision(%q).CommitmentID = %q, want empty", content, got.CommitmentID)
		}
	}
}
