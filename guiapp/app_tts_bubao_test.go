package guiapp

import "testing"

func TestSpeakBubaoMessageStaysSilentUnderTests(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SpeakBubaoMessage("布宝消息"); err != nil {
		t.Fatalf("SpeakBubaoMessage error = %v", err)
	}
	if err := app.SpeakBubaoMessage("   "); err != nil {
		t.Fatalf("blank SpeakBubaoMessage error = %v", err)
	}
}
