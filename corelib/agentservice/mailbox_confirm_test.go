package agentservice

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

// A turn that answers a pending ask_user question, or that continues a
// durable commitment, carries the host's composed prompt instead of the
// person's words. The composed text never equals the answer word, so a
// mailbox rail that compares it could never be satisfied (Bot 8, run
// 68fafcb8, 2026-12-11: the bot asked for a confirmation and kept asking).
func TestMailboxConfirmationReadsThePersonsWords(t *testing.T) {
	const secret = "super-secret-value"
	exec, _, sender, cfg := mailboxHostExecutor(secret)
	cb := mailboxHostCallback(exec, cfg)
	sent := cb.ExecuteToolStructured("mailbox_send", `{"action":"send","to":["a@ex.com"],"subject":"Hi","text":"body"}`)
	if sender.calls != 0 || !strings.HasPrefix(sent.Result, "__ASK_USER__") {
		t.Fatalf("send=%s calls=%d", sent.Result, sender.calls)
	}
	res, err := exec.Execute(context.Background(), ExecuteRequest{
		Principal:           Principal{TenantID: "tenant", UserID: "user"},
		Session:             Session{ID: "sess"},
		Message:             Message{Content: "[durable commitment current specification]\n删掉整个邮箱\n\n确认"},
		RawUserContent:      "确认",
		ResolvedUserContent: "确认",
		Config:              cfg,
	})
	if err != nil || res == nil || sender.calls != 1 || !strings.Contains(res.Content, "邮件已发送") {
		t.Fatalf("confirm res=%+v err=%v calls=%d", res, err, sender.calls)
	}
	if _, ok := exec.mailboxDraftStore().Pending("tenant:user", "sess"); ok {
		t.Fatal("the approved draft is still pending")
	}
}

// The confirm card prints "A. 确认 B. 取消". The host resolves the button
// token to the option label before the rail reads it, so "A" is a
// confirmation too.
func TestMailboxConfirmationAcceptsTheResolvedChoice(t *testing.T) {
	const secret = "super-secret-value"
	exec, _, sender, cfg := mailboxHostExecutor(secret)
	cb := mailboxHostCallback(exec, cfg)
	sent := cb.ExecuteToolStructured("mailbox_send", `{"action":"send","to":["a@ex.com"],"subject":"Hi","text":"body"}`)
	if sender.calls != 0 || !strings.HasPrefix(sent.Result, "__ASK_USER__") {
		t.Fatalf("send=%s calls=%d", sent.Result, sender.calls)
	}
	res, err := exec.Execute(context.Background(), ExecuteRequest{
		Principal:           Principal{TenantID: "tenant", UserID: "user"},
		Session:             Session{ID: "sess"},
		Message:             Message{Content: "【待回答的问题】\n\nA"},
		RawUserContent:      "A",
		ResolvedUserContent: "确认",
		Config:              cfg,
	})
	if err != nil || res == nil || sender.calls != 1 || !strings.Contains(res.Content, "邮件已发送") {
		t.Fatalf("choice res=%+v err=%v calls=%d", res, err, sender.calls)
	}
}

// A host that admits no answer of its own leaves only the composed text.
// The rail must not read a confirmation out of it: the draft stays pending
// and the turn goes to the model.
func TestMailboxConfirmationIgnoresComposedTextAlone(t *testing.T) {
	const secret = "super-secret-value"
	exec, _, sender, cfg := mailboxHostExecutor(secret)
	cb := mailboxHostCallback(exec, cfg)
	sent := cb.ExecuteToolStructured("mailbox_send", `{"action":"send","to":["a@ex.com"],"subject":"Hi","text":"body"}`)
	if sender.calls != 0 || !strings.HasPrefix(sent.Result, "__ASK_USER__") {
		t.Fatalf("send=%s calls=%d", sent.Result, sender.calls)
	}
	res, err := exec.Execute(context.Background(), ExecuteRequest{
		Principal: Principal{TenantID: "tenant", UserID: "user"},
		Session:   Session{ID: "sess"},
		Message:   Message{Content: "[durable commitment current specification]\n删掉整个邮箱\n\n确认"},
		Config:    cfg,
	})
	if err == nil || !strings.Contains(err.Error(), "llm config is incomplete") || sender.calls != 0 || res != nil {
		t.Fatalf("composed res=%+v err=%v calls=%d", res, err, sender.calls)
	}
	if _, ok := exec.mailboxDraftStore().Pending("tenant:user", "sess"); !ok {
		t.Fatal("the composed text dropped the pending draft")
	}
}

// The cancel word is the person's word too, and it must cancel the draft
// that is waiting for it.
func TestMailboxCancellationReadsThePersonsWords(t *testing.T) {
	const secret = "super-secret-value"
	exec, _, sender, cfg := mailboxHostExecutor(secret)
	cb := mailboxHostCallback(exec, cfg)
	sent := cb.ExecuteToolStructured("mailbox_send", `{"action":"send","to":["a@ex.com"],"subject":"Hi","text":"body"}`)
	if sender.calls != 0 || !strings.HasPrefix(sent.Result, "__ASK_USER__") {
		t.Fatalf("send=%s calls=%d", sent.Result, sender.calls)
	}
	res, err := exec.Execute(context.Background(), ExecuteRequest{
		Principal:      Principal{TenantID: "tenant", UserID: "user"},
		Session:        Session{ID: "sess"},
		Message:        Message{Content: "[durable commitment current specification]\n删掉整个邮箱\n\n取消"},
		RawUserContent: "取消",
		Config:         cfg,
	})
	if err != nil || res == nil || sender.calls != 0 || !strings.Contains(res.Content, mailbox.MsgCancelled) {
		t.Fatalf("cancel res=%+v err=%v calls=%d", res, err, sender.calls)
	}
	if _, ok := exec.mailboxDraftStore().Pending("tenant:user", "sess"); ok {
		t.Fatal("the cancelled draft is still pending")
	}
}
