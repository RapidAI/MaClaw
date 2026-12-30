package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/projectnotes"
)

func TestDesktopProjectNoteToolFlowAndRepoAutoBind(t *testing.T) {
	store, err := projectnotes.Open(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		setDesktopProjectNotesStore(nil)
		_ = store.Close()
	})
	setDesktopProjectNotesStore(store)

	ctx := context.Background()
	// Simulate repo tool auto-binding sess_1 to znsoftm/diamond_dream.
	desktopProjectNoteBindRepo(ctx, "ten1", "user1", "sess_1", "znsoftm/diamond_dream")

	// Bot 1 saves a rule without explicitly passing project; it inherits sess_1's binding.
	out, err := desktopProjectNoteCall(ctx, agentservice.ProjectNoteCall{
		TenantID:  "ten1",
		UserID:    "user1",
		BotID:     "bot_1",
		RunID:     "run_1",
		SessionID: "sess_1",
		Args: map[string]interface{}{
			"action":   "save",
			"category": "rule",
			"title":    "Gradle 堆上限",
			"summary":  "Gradle 堆内存必须压到 3G 以内",
			"pinned":   true,
		},
	})
	if err != nil || !strings.Contains(out, "saved note_id=") {
		t.Fatalf("save failed: out=%q err=%v", out, err)
	}

	// Bot 5 starts cold without a bound session and sees the project directory.
	coldPrompt := desktopProjectNotesPrompt(ctx, "ten1", "user1", "sess_bot5", "bot_5")
	if !strings.Contains(coldPrompt, "znsoftm/diamond_dream") {
		t.Fatalf("expected cold-start directory to list project, got %q", coldPrompt)
	}

	// Bot 5 binds to the project and immediately receives the shared L1 rule.
	bindOut, err := desktopProjectNoteCall(ctx, agentservice.ProjectNoteCall{
		TenantID:  "ten1",
		UserID:    "user1",
		BotID:     "bot_5",
		RunID:     "run_5",
		SessionID: "sess_bot5",
		Args: map[string]interface{}{
			"action":  "bind",
			"project": "znsoftm/diamond_dream",
		},
	})
	if err != nil || !strings.Contains(bindOut, "Gradle 堆上限") {
		t.Fatalf("bind failed: out=%q err=%v", bindOut, err)
	}
	l1 := desktopProjectNotesPrompt(ctx, "ten1", "user1", "sess_bot5", "bot_5")
	if !strings.Contains(l1, "Gradle 堆内存必须压到 3G 以内") {
		t.Fatalf("expected L1 block on Bot 5 to contain Bot 1's rule, got %q", l1)
	}

	// Read-only list on another project must NOT hijack sess_bot5's active binding.
	otherProj, err := store.ResolveOrCreateProject(ctx, "ten1", "user1", projectnotes.AliasName, "另一个项目", "另一个项目")
	if err != nil {
		t.Fatalf("create other project: %v", err)
	}
	if _, err := desktopProjectNoteCall(ctx, agentservice.ProjectNoteCall{
		TenantID:  "ten1",
		UserID:    "user1",
		BotID:     "bot_5",
		RunID:     "run_6",
		SessionID: "sess_bot5",
		Args: map[string]interface{}{
			"action":  "list",
			"project": otherProj.DisplayName,
		},
	}); err != nil {
		t.Fatalf("read-only list failed: %v", err)
	}
	bound, err := store.SessionProject(ctx, "ten1", "user1", "sess_bot5")
	if err != nil || bound.PrimaryRepo != "znsoftm/diamond_dream" {
		t.Fatalf("read-only list hijacked session project binding: got=%+v err=%v", bound, err)
	}
}
