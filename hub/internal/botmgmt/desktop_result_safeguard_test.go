package botmgmt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDesktopResultUnfetchedOnlyWhileNotAcked(t *testing.T) {
	s := &Service{desktopAdmits: map[string]*desktopAdmitState{}}
	key := desktopAdmitKey("t", "u", "bot_1", "run_1")
	s.desktopAdmits[key] = &desktopAdmitState{done: true, finished: time.Now()}
	if !s.desktopResultUnfetched("t", "u", "bot_1", "run_1") {
		t.Fatal("finished and not acked is unfetched")
	}
	s.desktopAdmits[key].delivered = true
	if s.desktopResultUnfetched("t", "u", "bot_1", "run_1") {
		t.Fatal("acked result is fetched")
	}
	delete(s.desktopAdmits, key)
	if s.desktopResultUnfetched("t", "u", "bot_1", "run_1") {
		t.Fatal("removed admit is fetched")
	}
	// A quiet finish (no sentence) never starts the wait.
	s.sayUnfetchedResultLater("t", "u", "bot_1", "run_2", Reply{Text: "prose only"})
}

func TestUnfetchedAttachmentNoteNamesFiles(t *testing.T) {
	note, has := unfetchedAttachmentNote(Reply{Files: []ReplyFile{{Name: "snake.html"}}, Images: []ReplyImage{{MIME: "image/png"}}})
	if !has || !strings.Contains(note, "snake.html") || !strings.Contains(note, "1 张图片") {
		t.Fatalf("note %q has %v", note, has)
	}
	if n, h := unfetchedAttachmentNote(Reply{Text: "x"}); n != "" || h {
		t.Fatalf("text-only %q %v", n, h)
	}
}

// papers 11-11 22:12: the said copy of Bot 2's snake result lost its files.
// Now the files and pictures ride on the said note itself.
func TestUnfetchedResultFilesRideOnTheSaidNote(t *testing.T) {
	s := &Service{MailFileDir: t.TempDir()}
	reply := Reply{
		Files:  []ReplyFile{{Name: "snake.html", MIME: "text/html", Data: base64.StdEncoding.EncodeToString([]byte("<html>"))}},
		Images: []ReplyImage{{MIME: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("png"))}},
	}
	files, ok := s.storeReplyFiles("t", reply)
	if !ok || len(files) != 2 || files[0].Name != "snake.html" || files[1].Name != "截图1.png" {
		t.Fatalf("files = %+v %v", files, ok)
	}
	bad := Reply{Files: []ReplyFile{{Name: "x", Data: "%%%"}}}
	if _, ok := s.storeReplyFiles("t", bad); ok {
		t.Fatal("undecodable file counted as stored")
	}
	if f, ok := s.storeReplyFiles("t", Reply{}); !ok || f != nil {
		t.Fatal("no files")
	}
}

func safeguardService(t *testing.T) (*Service, *memSettings) {
	t.Helper()
	settings := &memSettings{}
	seedRecord(t, settings, "t", record{
		Bots:   []Bot{{ID: "bot_a", Name: "a", InstanceID: "i", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	svc := NewService(settings)
	if svc.desktopAdmits == nil {
		svc.desktopAdmits = map[string]*desktopAdmitState{}
	}
	return svc, settings
}

func admitFinished(svc *Service, userID, botID, runID string) {
	key := desktopAdmitKey("t", userID, botID, runID)
	svc.desktopAdmits[key] = &desktopAdmitState{done: true, finished: time.Now(), userID: userID, botID: botID, runID: runID}
}

func crossSayTexts(t *testing.T, settings *memSettings) []string {
	t.Helper()
	rec := storedRecord(t, settings, "t")
	out := []string{}
	for _, n := range rec.CrossNotes {
		if n.Kind == "say" {
			out = append(out, n.Text)
		}
	}
	return out
}

func waitForCondition(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// papers 2026-12-03: every bot's progress line showed twice — once as the
// transcript bubble the GUI wrote, once as the safeguard say two minutes
// later, because the ack never landed. The synced transcript row is the
// stronger delivery proof: the say must not repeat what is already visible.
func TestSayUnfetchedResultSkipsWhenTranscriptAlreadyHasTheRun(t *testing.T) {
	svc, settings := safeguardService(t)
	old := desktopResultFetchWait
	desktopResultFetchWait = 30 * time.Millisecond
	defer func() { desktopResultFetchWait = old }()

	ctx := context.Background()
	if _, err := svc.WriteConversation(ctx, "t", "alice", "A", []ConversationWrite{
		convMsg("bot_a", "m-result", `{"role":"assistant","content":"进展：已实测可连通","runId":"run_x"}`),
	}); err != nil {
		t.Fatal(err)
	}
	admitFinished(svc, "alice", "bot_a", "run_x")
	svc.sayUnfetchedResultLater("t", "alice", "bot_a", "run_x", Reply{SendToUser: "进展：已实测可连通"})

	waitForCondition(t, "admit settled without a say", func() bool {
		svc.mu.Lock()
		_, stillThere := svc.desktopAdmits[desktopAdmitKey("t", "alice", "bot_a", "run_x")]
		svc.mu.Unlock()
		return !stillThere
	})
	if says := crossSayTexts(t, settings); len(says) != 0 {
		t.Fatalf("transcript-visible result was said again: %#v", says)
	}
}

// A delegated worker run must never be said into the worker's human chat
// (hub3 2026-12-13: Bot 3's Iron Dawn result leaked / hit WORKER_SAY).
func TestSayUnfetchedResultSkipsDelegatedWorkerRun(t *testing.T) {
	settings := &memSettings{}
	seedRecord(t, settings, "t", record{
		Bots: []Bot{
			{ID: "bot_a", Name: "a", InstanceID: "i_a", OwnerUserID: "alice"},
			{ID: "bot_b", Name: "b", InstanceID: "i_b", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		CrossNotes: []BotCrossNote{{
			ID: "note_del", Owner: "alice", From: "bot_a", Target: "bot_b", Kind: "delegate",
			Text: "测一局", RunID: "run_del", CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}},
	})
	svc := NewService(settings)
	if svc.desktopAdmits == nil {
		svc.desktopAdmits = map[string]*desktopAdmitState{}
	}
	admitFinished(svc, "alice", "bot_b", "run_del")
	svc.sayUnfetchedResultLater("t", "alice", "bot_b", "run_del", Reply{SendToUser: "只做完了一部分，还没有完成。"})
	waitForCondition(t, "delegated admit settled without a say", func() bool {
		svc.mu.Lock()
		_, stillThere := svc.desktopAdmits[desktopAdmitKey("t", "alice", "bot_b", "run_del")]
		svc.mu.Unlock()
		return !stillThere
	})
	if says := crossSayTexts(t, settings); len(says) != 0 {
		t.Fatalf("delegated result was said to the person: %#v", says)
	}
}

// A mailbox wake (non-delegate run) on a bot that also holds an open worker
// assignment hits WORKER_SAY when the safeguard tries to say its result.
// The admit must still be settled instead of leaking forever in tasks_json.
func TestSayUnfetchedResultSettlesOnWorkerSayAndQuietFinish(t *testing.T) {
	old := desktopResultFetchWait
	desktopResultFetchWait = 30 * time.Millisecond
	defer func() { desktopResultFetchWait = old }()

	settings := &memSettings{}
	now := time.Now().UTC().Format(time.RFC3339)
	seedRecord(t, settings, "t", record{
		Bots: []Bot{
			{ID: "bot_a", Name: "a", InstanceID: "i_a", OwnerUserID: "alice"},
			{ID: "bot_b", Name: "b", InstanceID: "i_b", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		CrossNotes: []BotCrossNote{{
			ID: "note_del", Owner: "alice", From: "bot_a", Target: "bot_b", Kind: "delegate",
			Text: "测一局", StartedAt: now, StartedBy: "hub", CreatedAt: now,
		}},
	})
	svc := NewService(settings)
	if svc.desktopAdmits == nil {
		svc.desktopAdmits = map[string]*desktopAdmitState{}
	}

	admitFinished(svc, "alice", "bot_b", "run_wake")
	svc.sayUnfetchedResultLater("t", "alice", "bot_b", "run_wake", Reply{SendToUser: "收到队友消息"})
	waitForCondition(t, "worker wake admit settled on WORKER_SAY", func() bool {
		svc.mu.Lock()
		_, stillThere := svc.desktopAdmits[desktopAdmitKey("t", "alice", "bot_b", "run_wake")]
		svc.mu.Unlock()
		return !stillThere
	})
	if says := crossSayTexts(t, settings); len(says) != 0 {
		t.Fatalf("worker wake leaked a say: %#v", says)
	}

	admitFinished(svc, "alice", "bot_a", "run_quiet")
	svc.sayUnfetchedResultLater("t", "alice", "bot_a", "run_quiet", Reply{})
	waitForCondition(t, "quiet finish admit settled", func() bool {
		svc.mu.Lock()
		_, stillThere := svc.desktopAdmits[desktopAdmitKey("t", "alice", "bot_a", "run_quiet")]
		svc.mu.Unlock()
		return !stillThere
	})
}

// The control case: no transcript row carries the run, so the safeguard say
// still fires and settles the admit.
func TestSayUnfetchedResultStillSaysWhenTranscriptLacksTheRun(t *testing.T) {
	svc, settings := safeguardService(t)
	old := desktopResultFetchWait
	desktopResultFetchWait = 30 * time.Millisecond
	defer func() { desktopResultFetchWait = old }()

	admitFinished(svc, "alice", "bot_a", "run_y")
	svc.sayUnfetchedResultLater("t", "alice", "bot_a", "run_y", Reply{SendToUser: "后台任务还在跑"})

	waitForCondition(t, "safeguard say", func() bool {
		return len(crossSayTexts(t, settings)) == 1
	})
	says := crossSayTexts(t, settings)
	if says[0] != "后台任务还在跑" {
		t.Fatalf("say text %q", says[0])
	}
}

func TestConvEntryCarriesRun(t *testing.T) {
	if !convEntryCarriesRun(json.RawMessage(`{"runId":"run_1"}`), "run_1") {
		t.Fatal("camelCase runId")
	}
	if !convEntryCarriesRun(json.RawMessage(`{"run_id":"run_1"}`), "run_1") {
		t.Fatal("snake_case run_id")
	}
	if convEntryCarriesRun(json.RawMessage(`{"runId":"run_2"}`), "run_1") {
		t.Fatal("other run matched")
	}
	if convEntryCarriesRun(json.RawMessage(`{"content":"run_1"}`), "run_1") {
		t.Fatal("prose mention matched")
	}
	if convEntryCarriesRun(nil, "run_1") || convEntryCarriesRun(json.RawMessage(`not-json`), "run_1") {
		t.Fatal("empty/invalid matched")
	}
}
