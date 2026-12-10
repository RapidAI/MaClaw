package agentservice

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// A delivery whose reply has not gone out yet is not a delivery to the
// person: the file may still be handed over, and the file's path is kept
// so that a continuation can hand over the SAME file.
func TestDesktopDeliveryPathIsKeptBeforeTheReplyGoesOut(t *testing.T) {
	db, _ := openDurableDB(t)
	const path = "/home/desktop/Desktop/报告.pdf"
	if err := db.RecordDesktopDeliveryPath("run-prep", "fp-prep", "报告.pdf", path, "sess-1"); err != nil {
		t.Fatal(err)
	}
	// It did not reach the person yet.
	published, err := db.DesktopDeliveryPublished("run-prep", "fp-prep")
	if err != nil || published {
		t.Fatalf("published=%v err=%v", published, err)
	}
	if found, _, err := db.DesktopDeliveryPublishedInSession("sess-1", "报告.pdf"); err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	// But the path is there.
	got, ok, err := db.DesktopDeliveryPath("run-prep", "fp-prep")
	if err != nil || !ok || got != path {
		t.Fatalf("path=%q ok=%v err=%v", got, ok, err)
	}
	// The reply goes out: the file reached the person.
	if err := db.RecordDesktopDeliveryPublishedPath("run-prep", "fp-prep", "报告.pdf", path, "sess-1"); err != nil {
		t.Fatal(err)
	}
	published, err = db.DesktopDeliveryPublished("run-prep", "fp-prep")
	if err != nil || !published {
		t.Fatalf("published=%v err=%v", published, err)
	}
	found, got, err := db.DesktopDeliveryPublishedInSession("sess-1", "报告.pdf")
	if err != nil || !found || got != path {
		t.Fatalf("found=%v path=%q err=%v", found, got, err)
	}
}

// The ledger remembers where the file is and which chat received it. A name
// alone cannot be handed over again, and the session is what tells a second
// copy of the same name apart from a fresh request.
func TestDesktopDeliveryLedgerRemembersThePathAndTheSession(t *testing.T) {
	db, _ := openDurableDB(t)
	const path = "/home/desktop/Desktop/北京今日天气报告_2026-12-10.pdf"
	if err := db.RecordDesktopDeliveryPublishedPath("run-1", "fp-1", "北京今日天气报告_2026-12-10.pdf", path, "sess-1"); err != nil {
		t.Fatal(err)
	}
	found, got, err := db.DesktopDeliveryPublishedInSession("sess-1", "北京今日天气报告_2026-12-10.pdf")
	if err != nil || !found || got != path {
		t.Fatalf("found=%v path=%q err=%v", found, got, err)
	}
	// Another chat never saw this file.
	if found, _, err := db.DesktopDeliveryPublishedInSession("sess-2", "北京今日天气报告_2026-12-10.pdf"); err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	// Another name is another file.
	if found, _, err := db.DesktopDeliveryPublishedInSession("sess-1", "别的.pdf"); err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
}

// A delivery recorded before the session column existed still counts: the
// row knows its run, and the run knows its session.
func TestDesktopDeliveryPublishedInSessionFindsAnOlderRowByItsRun(t *testing.T) {
	db, _ := openDurableDB(t)
	if err := db.SaveRun(Run{
		ID: "run-old-session", TenantID: "t", UserID: "u", InstanceID: "i",
		SessionID: "sess-old", Status: RunStatusSucceeded, StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	// The old writer knew the name and the run, but not the session.
	if err := db.RecordDesktopDelivery("run-old-session", "fp-old", "旧报告.pdf"); err != nil {
		t.Fatal(err)
	}
	found, _, err := db.DesktopDeliveryPublishedInSession("sess-old", "旧报告.pdf")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if found, _, err := db.DesktopDeliveryPublishedInSession("sess-other", "旧报告.pdf"); err != nil || found {
		t.Fatalf("another chat must not see it: found=%v err=%v", found, err)
	}
}

// A ledger written by an older binary has no path and no session. It is
// migrated in place: the old rows stay, and the new columns work.
func TestDesktopDeliveryLedgerMigratesAnOlderLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "service.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacySQL := "CREATE TABLE desktop_delivery_ledger (\n" +
		"  run_id TEXT NOT NULL,\n" +
		"  fingerprint TEXT NOT NULL,\n" +
		"  name TEXT NOT NULL DEFAULT '',\n" +
		"  created_at INTEGER NOT NULL,\n" +
		"  PRIMARY KEY (run_id, fingerprint)\n)"
	if _, err := raw.Exec(legacySQL); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO desktop_delivery_ledger(run_id,fingerprint,name,created_at) VALUES(?,?,?,?)`, "run-old", "fp-old", "旧文件.pdf", 1); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	_ = raw.Close()

	db, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	published, err := db.DesktopDeliveryPublished("run-old", "fp-old")
	if err != nil || !published {
		t.Fatalf("the old row must survive the migration: published=%v err=%v", published, err)
	}
	if err := db.RecordDesktopDeliveryPublishedPath("run-new", "fp-new", "新文件.pdf", "/x/新文件.pdf", "sess-9"); err != nil {
		t.Fatal(err)
	}
	found, got, err := db.DesktopDeliveryPublishedInSession("sess-9", "新文件.pdf")
	if err != nil || !found || got != "/x/新文件.pdf" {
		t.Fatalf("found=%v path=%q err=%v", found, got, err)
	}
}

// The recovery summary has to carry the path. A name alone cannot be
// delivered again, and rebuilding the file is what produced the same report
// twice under two different byte counts.
func TestDesktopStepRecoverySummaryCarriesTheDeliveredPath(t *testing.T) {
	db, _ := openDurableDB(t)
	const path = "/home/desktop/Desktop/北京今日天气报告_2026-12-10.pdf"
	if _, _, err := db.RunDesktopStep(desktopbot.Step{RunID: "run-path", Number: 1, Tool: "deliver", Key: "d1", Materialized: true}, "", func() (string, error) {
		return "Delivered 北京今日天气报告_2026-12-10.pdf (90072 bytes) on this chat reply.", nil
	}); err != nil {
		t.Fatal(err)
	}
	// The ledger keeps the path; the reply must not.
	if err := db.RecordDesktopDeliveryPath("run-path", "fp-path", "北京今日天气报告_2026-12-10.pdf", path, "sess-1"); err != nil {
		t.Fatal(err)
	}
	summary, err := db.DesktopStepRecoverySummary("run-path")
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.DeliveredArtifacts) != 1 {
		t.Fatalf("artifacts=%v", summary.DeliveredArtifacts)
	}
	if !strings.Contains(summary.DeliveredArtifacts[0], path) {
		t.Fatalf("the artifact must carry the path: %q", summary.DeliveredArtifacts[0])
	}
	paths, err := db.DesktopDeliveredArtifactPaths("run-path")
	if err != nil {
		t.Fatal(err)
	}
	if paths["北京今日天气报告_2026-12-10.pdf"] != path {
		t.Fatalf("paths=%v", paths)
	}
}

// The brief tells the model to reuse the delivered file instead of
// rebuilding it.
func TestRestartBriefTellsTheModelToReuseTheDeliveredFile(t *testing.T) {
	brief := commitmentRestartBrief(CommitmentCheckpoint{
		CommitmentID: "commit-2",
		GoalSummary:  "生成北京今日天气 PDF",
		ExternalRefs: `{"delivered_artifacts":"北京今日天气报告_2026-12-10.pdf（/home/desktop/Desktop/北京今日天气报告_2026-12-10.pdf）"}`,
	})
	if !strings.Contains(brief, "/home/desktop/Desktop/北京今日天气报告_2026-12-10.pdf") {
		t.Fatalf("the brief must carry the path: %q", brief)
	}
	if !strings.Contains(brief, "不要重新生成") {
		t.Fatalf("the brief must forbid rebuilding: %q", brief)
	}
}
