package browser

import "testing"

func TestStopAgentSessionDeletesFileChooserState(t *testing.T) {
	sess := &BrowserAgentSession{ID: "sess-file-chooser-cleanup"}
	browserAgentMu.Lock()
	browserAgentSessions[sess.ID] = sess
	browserAgentMu.Unlock()
	t.Cleanup(func() {
		browserAgentMu.Lock()
		delete(browserAgentSessions, sess.ID)
		browserAgentMu.Unlock()
		fileChoosers.Delete(sess)
	})

	_ = sess.chooserState()
	if _, ok := fileChoosers.Load(sess); !ok {
		t.Fatal("expected fileChoosers entry before StopAgentSession")
	}
	if err := StopAgentSession(sess.ID, false); err != nil {
		t.Fatalf("StopAgentSession: %v", err)
	}
	if _, ok := fileChoosers.Load(sess); ok {
		t.Fatal("fileChoosers retained stopped BrowserAgentSession")
	}
}
