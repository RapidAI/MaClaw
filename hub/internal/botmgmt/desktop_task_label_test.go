package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

type postedDesktopMessage struct {
	Content  string            `json:"content"`
	Metadata map[string]string `json:"metadata"`
}

// The task list names a duty by its label. A continuation carries the name of
// the work it continues; one without a name says so in words, so the host's
// instruction never becomes the title of the task.
func TestDesktopContinuationCarriesTheTaskLabel(t *testing.T) {
	srvSvc := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(srvSvc.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv, Bot{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated})

	admission, err := svc.AdmitDesktopMessage(WithDesktopContinuation(context.Background()), "tenant-a", "alice", "bot_alice", "我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务。", "execute", "turn-cont")
	if err != nil || !admission.Accepted {
		t.Fatalf("continuation admission = %+v %v", admission, err)
	}

	srvSvc.mu.Lock()
	bodies := append([]string(nil), srvSvc.messages...)
	srvSvc.mu.Unlock()
	if len(bodies) == 0 {
		t.Fatal("no message posted")
	}
	var posted postedDesktopMessage
	if err := json.Unmarshal([]byte(bodies[0]), &posted); err != nil {
		t.Fatalf("posted body = %q: %v", bodies[0], err)
	}
	if posted.Metadata["bot_task"] != desktopContinuationTaskLabel {
		t.Fatalf("task label = %q", posted.Metadata["bot_task"])
	}
	if posted.Metadata["desktop_continuation"] != "1" {
		t.Fatalf("continuation mark = %q", posted.Metadata["desktop_continuation"])
	}

	// The person's own words still name their task: only a continuation is
	// labelled by the host. A fresh host is used because the desktop of the
	// first bot is still busy with the continuation's run.
	plainSvc := &turnKeySrv{}
	plainSrv := httptest.NewServer(http.HandlerFunc(plainSvc.handler))
	defer plainSrv.Close()
	plain := newTurnKeyService(t, plainSrv, Bot{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated})
	admission, err = plain.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "帮我买瓶水", "execute", "turn-plain")
	if err != nil || !admission.Accepted {
		t.Fatalf("plain admission = %+v %v", admission, err)
	}
	plainSvc.mu.Lock()
	plainBodies := append([]string(nil), plainSvc.messages...)
	plainSvc.mu.Unlock()
	if len(plainBodies) == 0 {
		t.Fatal("no plain message posted")
	}
	var plainPosted postedDesktopMessage
	if err := json.Unmarshal([]byte(plainBodies[0]), &plainPosted); err != nil {
		t.Fatalf("posted body = %q: %v", plainBodies[0], err)
	}
	if plainPosted.Metadata["bot_task"] != "" || plainPosted.Metadata["desktop_continuation"] != "" {
		t.Fatalf("plain message metadata = %#v", plainPosted.Metadata)
	}
}
