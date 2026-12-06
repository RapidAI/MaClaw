package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The computer the person typed on travels with the turn. The relay answers a
// request on the newest live computer of that person, and when that is
// another computer it answers with another computer's knowledge base. The
// sender's machine lets MaClawSrv ask the right computer.
func TestAdmitDesktopMessageCarriesTheSenderMachine(t *testing.T) {
	srvSvc := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(srvSvc.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)

	ctx := WithDesktopSenderMachine(context.Background(), "m_47f5d71d0cb9b98a")
	if _, err := svc.AdmitDesktopMessage(ctx, "tenant-a", "alice", "bot_alice", "查一下知识库", "execute", "turn-machine-1"); err != nil {
		t.Fatal(err)
	}
	srvSvc.mu.Lock()
	messages := append([]string(nil), srvSvc.messages...)
	srvSvc.mu.Unlock()
	if len(messages) != 1 {
		t.Fatalf("messages = %d", len(messages))
	}
	if !strings.Contains(messages[0], `"bot_sender_machine":"m_47f5d71d0cb9b98a"`) {
		t.Fatalf("message body = %s", messages[0])
	}
}

// A turn that no computer sent (a scheduled run, a bot-to-bot wake) keeps the
// old behaviour: the relay may answer on any computer of that person.
func TestAdmitDesktopMessageWithoutASenderMachineCarriesNone(t *testing.T) {
	srvSvc := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(srvSvc.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)

	if _, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "查一下知识库", "execute", "turn-machine-2"); err != nil {
		t.Fatal(err)
	}
	srvSvc.mu.Lock()
	messages := append([]string(nil), srvSvc.messages...)
	srvSvc.mu.Unlock()
	if len(messages) != 1 {
		t.Fatalf("messages = %d", len(messages))
	}
	if strings.Contains(messages[0], "bot_sender_machine") {
		t.Fatalf("message body = %s", messages[0])
	}
}
