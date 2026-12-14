package agentservice

import "testing"

// Without a live classifier, intakeFallbackDecision does not apply keyword
// heuristics to guess whether a modal/politeness sentence is a new order or an
// answer to an open question; it fails safe as Undecided across all languages.
func TestIntakeFallbackDoesNotGuessViaKeywordsWhileAQuestionIsOpen(t *testing.T) {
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
		if got.Kind != "reply" || !got.Undecided {
			t.Fatalf("intakeFallbackDecision(%q) = %+v, want Undecided fail-safe", content, got)
		}
		if got.CommitmentID != "" {
			t.Fatalf("intakeFallbackDecision(%q).CommitmentID = %q, want empty", content, got.CommitmentID)
		}
	}
}
