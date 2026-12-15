package chat

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestStoreInsertMessageSingleConnNoDeadlockAndQueryAttachments(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "chat.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	// Single connection pins the exact condition where calling s.GetChannel on
	// s.db while tx holds the connection would deadlock.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)
	t.Cleanup(func() { _ = db.Close() })

	st, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	ch := &Channel{
		ID:        "ch_perf_1",
		TenantID:  "tenant_alpha",
		Type:      ChannelGroup,
		Name:      "perf",
		CreatedBy: "u1",
		CreatedAt: now,
	}
	if err := st.CreateChannel(ch); err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	msg1 := &Message{
		ID:          "m1",
		ChannelID:   ch.ID,
		SenderID:    "u1",
		Content:     "hello plain text",
		MsgType:     0,
		CreatedAt:   now,
		ClientMsgID: "c1",
	}
	seq1, err := st.InsertMessage(msg1)
	if err != nil {
		t.Fatalf("InsertMessage(msg1): %v", err)
	}
	if seq1 != 1 {
		t.Fatalf("expected seq 1, got %d", seq1)
	}

	// Idempotent dedup by (channel_id, client_msg_id).
	dupSeq, err := st.InsertMessage(msg1)
	if err != nil {
		t.Fatalf("InsertMessage(dup): %v", err)
	}
	if dupSeq != 1 {
		t.Fatalf("expected dedup seq 1, got %d", dupSeq)
	}

	// Message with non-empty attachments.
	msg2 := &Message{
		ID:        "m2",
		ChannelID: ch.ID,
		SenderID:  "u1",
		Content:   "with attachment",
		MsgType:   1,
		Attachments: []Attachment{
			{Type: "file", URL: "https://example.invalid/doc.pdf", Size: 1234},
		},
		CreatedAt:   now.Add(time.Second),
		ClientMsgID: "c2",
	}
	seq2, err := st.InsertMessage(msg2)
	if err != nil {
		t.Fatalf("InsertMessage(msg2): %v", err)
	}
	if seq2 != 2 {
		t.Fatalf("expected seq 2, got %d", seq2)
	}

	// Verify tenant_id propagated directly from UPDATE ... RETURNING.
	var storedTenant string
	if err := db.QueryRow(`SELECT tenant_id FROM chat_messages WHERE id = ?`, msg1.ID).Scan(&storedTenant); err != nil {
		t.Fatalf("query tenant_id: %v", err)
	}
	if storedTenant != "tenant_alpha" {
		t.Fatalf("expected tenant_alpha, got %q", storedTenant)
	}

	msgs, err := st.GetMessagesAfter(ch.ID, 0, 10)
	if err != nil {
		t.Fatalf("GetMessagesAfter: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if len(msgs[0].Attachments) != 0 {
		t.Fatalf("expected 0 attachments on msg1, got %d", len(msgs[0].Attachments))
	}
	if len(msgs[1].Attachments) != 1 || msgs[1].Attachments[0].URL != "https://example.invalid/doc.pdf" {
		t.Fatalf("expected 1 attachment on msg2, got %+v", msgs[1].Attachments)
	}
}
