package agentservice

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A delivery is materialized on the reply that is published, so a committed
// journal row must not suppress the body. The journal commits when the tool
// returns, but the file reaches the person only when the reply goes out: a
// turn continued after a restart used to replay the old text, attach
// nothing, and tell the person the task was half done (Bot 1, run_a8eac3bb,
// 2026-12-10).
func TestMaterializedDesktopStepRunsAgainInsteadOfReplaying(t *testing.T) {
	db, _ := openDurableDB(t)
	calls := 0
	body := func() (string, error) {
		calls++
		return "Delivered a.pdf (10 bytes) on this chat reply.", nil
	}
	step := desktopbot.Step{RunID: "run-materialized", Number: 1, Tool: "deliver", Key: "deliver-1", Materialized: true}
	if _, replayed, err := db.RunDesktopStep(step, "", body); err != nil || replayed {
		t.Fatalf("first call replayed=%v err=%v", replayed, err)
	}
	if _, replayed, err := db.RunDesktopStep(step, "", body); err != nil || replayed {
		t.Fatalf("second call replayed=%v err=%v", replayed, err)
	}
	if calls != 2 {
		t.Fatalf("the body must run again: calls=%d", calls)
	}
	// A machine side effect still replays: the effect is on the machine.
	mails := 0
	mailBody := func() (string, error) {
		mails++
		return "已发送", nil
	}
	mail := desktopbot.Step{RunID: "run-materialized", Number: 2, Tool: "email", Key: "mail-1"}
	if _, _, err := db.RunDesktopStep(mail, "", mailBody); err != nil {
		t.Fatal(err)
	}
	text, replayed, err := db.RunDesktopStep(mail, "", mailBody)
	if err != nil || !replayed || text != "已发送" {
		t.Fatalf("mail replayed=%v text=%q err=%v", replayed, text, err)
	}
	if mails != 1 {
		t.Fatalf("mails=%d", mails)
	}
}

// The agent must not answer a delivery from the journal: the recorded text
// says the file is on the message, and no bytes are ever attached.
func TestAgentDoesNotReplayADeliveryFromTheJournal(t *testing.T) {
	db, _ := openDurableDB(t)
	if _, err := db.SaveDesktopStep(desktopbot.Step{
		RunID: "run-deliver-replay", Tool: "deliver", Key: "call-deliver",
		Result: "Delivered 北京今日天气报告_2026-12-10.pdf (90072 bytes) on this chat reply.", Done: true,
	}); err != nil {
		t.Fatal(err)
	}
	exec := &CoreAgentExecutor{}
	exec.SetDesktopSteps(db)
	got := (&coreAgentCallbacks{executor: exec, runtimeRequest: ExecuteRequest{RunID: "run-deliver-replay"}}).
		executeToolCallLegacy("desktop", `{"action":"deliver","name":"北京今日天气报告_2026-12-10.pdf"}`, "call-deliver")
	if strings.Contains(got.Result, "on this chat reply") {
		t.Fatalf("a delivery must not be replayed from the journal: %q", got.Result)
	}
}

// The recovery summary names the files a delivery produced and keeps them
// out of the do-not-repeat list: the person may never have received them.
func TestDesktopStepRecoverySummaryNamesDeliveredArtifacts(t *testing.T) {
	db, _ := openDurableDB(t)
	if _, _, err := db.RunDesktopStep(desktopbot.Step{RunID: "run-artifact", Number: 1, Tool: "deliver", Key: "d1", Materialized: true}, "", func() (string, error) {
		return "Delivered 北京今日天气报告_2026-12-10.pdf (90072 bytes) on this chat reply. Tell the user the file is attached to this message.", nil
	}); err != nil {
		t.Fatal(err)
	}
	summary, err := db.DesktopStepRecoverySummary("run-artifact")
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.DeliveredArtifacts) != 1 || summary.DeliveredArtifacts[0] != "北京今日天气报告_2026-12-10.pdf" {
		t.Fatalf("artifacts=%v", summary.DeliveredArtifacts)
	}
	for _, effect := range summary.CompletedEffects {
		if strings.HasPrefix(effect, "deliver:") {
			t.Fatalf("a delivery is not a do-not-repeat effect: %v", summary.CompletedEffects)
		}
	}
}

// The continuation brief tells the model which files already exist, so it
// delivers the file again instead of rebuilding the whole pipeline.
func TestRestartBriefNamesTheDeliveredFile(t *testing.T) {
	brief := commitmentRestartBrief(CommitmentCheckpoint{
		CommitmentID: "commit-1",
		GoalSummary:  "生成北京今日天气 PDF",
		ExternalRefs: `{"delivered_artifacts":"北京今日天气报告_2026-12-10.pdf"}`,
	})
	if !strings.Contains(brief, "北京今日天气报告_2026-12-10.pdf") {
		t.Fatalf("brief=%q", brief)
	}
	if !strings.Contains(brief, "重新 deliver") {
		t.Fatalf("brief=%q", brief)
	}
}

// A delivery whose attempt died is not an unknown side effect: the file is
// materialized again on the reply that is published now, so the resume is
// not held for a person to confirm.
func TestUnknownDeliveryIsNotAHoldForTheResume(t *testing.T) {
	db, _ := openDurableDB(t)
	db.mu.Lock()
	if err := db.ensureDesktopStepTableLocked(); err != nil {
		db.mu.Unlock()
		t.Fatal(err)
	}
	_, err := db.db.Exec(`INSERT INTO desktop_step_journal(idempotency_key, run_id, step_no, tool, result, done) VALUES('d1','run-unknown-deliver',1,'deliver','',0)`)
	db.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	summary, err := db.DesktopStepRecoverySummary("run-unknown-deliver")
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.UnknownEffects) != 0 {
		t.Fatalf("a delivery is materialized again, not held for a person: %v", summary.UnknownEffects)
	}
}

// The delivery ledger is the durable record of the files that reached the
// person. It is run-scoped: the same bytes in another run are a new
// delivery.
func TestDesktopDeliveryLedgerRemembersPublishedFiles(t *testing.T) {
	db, _ := openDurableDB(t)
	if err := db.RecordDesktopDelivery("run-1", "fp-1", "a.pdf"); err != nil {
		t.Fatal(err)
	}
	published, err := db.DesktopDeliveryPublished("run-1", "fp-1")
	if err != nil || !published {
		t.Fatalf("published=%v err=%v", published, err)
	}
	published, err = db.DesktopDeliveryPublished("run-1", "fp-2")
	if err != nil || published {
		t.Fatalf("published=%v err=%v", published, err)
	}
	published, err = db.DesktopDeliveryPublished("run-2", "fp-1")
	if err != nil || published {
		t.Fatalf("published=%v err=%v", published, err)
	}
}
