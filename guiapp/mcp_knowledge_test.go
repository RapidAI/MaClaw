package guiapp

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
)

func newMCPKnowledgeMemoryStore(t *testing.T) *corememory.Store {
	t.Helper()
	store, err := corememory.NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(store.Stop)
	return store
}

func TestMCPMemoryRecallForKnowledgeReturnsOwnerMemoryFenced(t *testing.T) {
	store := newMCPKnowledgeMemoryStore(t)
	if err := store.SaveForUser(corememory.Entry{
		ID:        "macmini-conn",
		Content:   "Mac mini 的连接方式：主机 192.168.1.155，SSH 端口 22，用户名 znsoft。",
		Category:  corememory.CategoryUserFact,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}, desktopUserID); err != nil {
		t.Fatalf("SaveForUser: %v", err)
	}

	app := &App{memoryStore: store}
	out := app.mcpMemoryRecallForKnowledge("Mac mini 连接信息", 5)
	if out == "" {
		t.Fatal("expected memory recall output for a matching query")
	}
	if !strings.Contains(out, "192.168.1.155") {
		t.Fatalf("recall output should carry the saved fact, got: %s", out)
	}
	if !strings.Contains(out, "[untrusted memory]") || !strings.Contains(out, "[/untrusted]") {
		t.Fatalf("recall output must be fenced as untrusted reference data, got: %s", out)
	}
}

func TestMCPMemoryRecallForKnowledgeEmptyWhenNothingMatches(t *testing.T) {
	store := newMCPKnowledgeMemoryStore(t)
	if err := store.SaveForUser(corememory.Entry{
		ID:        "unrelated-fact",
		Content:   "办公室打印机的纸张规格是 A4。",
		Category:  corememory.CategoryUserFact,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}, desktopUserID); err != nil {
		t.Fatalf("SaveForUser: %v", err)
	}

	app := &App{memoryStore: store}
	if out := app.mcpMemoryRecallForKnowledge("zzqkxwv 完全不相关的查询词串", 5); out != "" {
		t.Fatalf("expected empty recall for an unrelated query, got: %s", out)
	}
}

func TestMCPMemoryRecallForKnowledgeDoesNotLeakOtherOwnersFacts(t *testing.T) {
	store := newMCPKnowledgeMemoryStore(t)
	if err := store.SaveForUser(corememory.Entry{
		ID:        "other-owner-secret",
		Content:   "zzqkxwv 别的会话的私密材料，不应出现在桌面记忆召回中。",
		Category:  corememory.CategoryUserFact,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}, "some-other-isolated-owner"); err != nil {
		t.Fatalf("SaveForUser: %v", err)
	}

	app := &App{memoryStore: store}
	out := app.mcpMemoryRecallForKnowledge("zzqkxwv 私密材料", 5)
	if strings.Contains(out, "私密材料") {
		t.Fatalf("recall must stay scoped to the desktop owner, got: %s", out)
	}
}
