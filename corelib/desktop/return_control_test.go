package desktop

import "testing"

func TestIsReturnControlMessage(t *testing.T) {
	positives := []string{
		"登录完成，继续",
		"我已完成这一步，请继续",
		"我已完成這一步，請繼續",
		"我已完成这一步，请继续。",
		"done, continue!",
		"handed the desktop back",
	}
	for _, msg := range positives {
		if !IsReturnControlMessage(msg) {
			t.Errorf("IsReturnControlMessage(%q) = false, want true", msg)
		}
	}
	negatives := []string{
		"",
		"登录完成，继续发帖",
		"这一步我过不去，请帮我换个方式",
		"我已完成这一步，请继续帮我买两件",
	}
	for _, msg := range negatives {
		if IsReturnControlMessage(msg) {
			t.Errorf("IsReturnControlMessage(%q) = true, want false", msg)
		}
	}
}
