package agentservice

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/memory"
)

// A bot's memory belongs to that bot.
//
// One account may own several bots, and the person talks to each of them
// from a different channel. Two bots that share one book end up remembering
// each other's facts, so every bot turn works in its own scope and the same
// bot answers with the same memory from every channel.
func TestBotTurnMemoryIsScopedToItsOwnBot(t *testing.T) {
	memory.ResetDesktopBooks()
	t.Cleanup(memory.ResetDesktopBooks)

	botA := &coreAgentCallbacks{
		botID:     "bot-a",
		session:   Session{ID: "conv-a"},
		user:      User{ID: "user-scope"},
		principal: Principal{TenantID: "tenant", UserID: "user-scope"},
	}
	botB := &coreAgentCallbacks{
		botID:     "bot-b",
		session:   Session{ID: "conv-b"},
		user:      User{ID: "user-scope"},
		principal: Principal{TenantID: "tenant", UserID: "user-scope"},
	}
	assistant := &coreAgentCallbacks{
		session:   Session{ID: "conv-plain"},
		user:      User{ID: "user-scope"},
		principal: Principal{TenantID: "tenant", UserID: "user-scope"},
	}

	if got := botA.memoryOwner(); got != "tenant:user-scope:bot:bot-a" {
		t.Fatalf("bot A owner = %q", got)
	}
	if got := botB.memoryOwner(); got != "tenant:user-scope:bot:bot-b" {
		t.Fatalf("bot B owner = %q", got)
	}
	// An ordinary assistant conversation keeps the account's own memory.
	if got := assistant.memoryOwner(); got != "tenant:user-scope" {
		t.Fatalf("assistant owner = %q", got)
	}

	wrote := botA.desktopMemoryCall("memory_write", map[string]interface{}{
		"layer": "profile", "content": "住在杭州", "source": "user",
	})
	if !strings.HasPrefix(wrote, "已写入") {
		t.Fatalf("write = %q", wrote)
	}
	if !strings.Contains(memory.DesktopBook("tenant:user-scope:bot:bot-a").Render(), "住在杭州") {
		t.Fatal("the bot's own book did not take the write")
	}
	// Another bot of the same account must not read it.
	if strings.Contains(memory.DesktopBook("tenant:user-scope:bot:bot-b").Render(), "住在杭州") {
		t.Fatal("another bot of the same account read this bot's memory")
	}
	if found := botB.desktopMemoryCall("memory_search", map[string]interface{}{"query": "住在杭州"}); strings.Contains(found, "住在杭州") {
		t.Fatalf("search crossed the bot scope: %q", found)
	}
	// The account's own memory is a different scope too.
	if strings.Contains(memory.DesktopBook("tenant:user-scope").Render(), "住在杭州") {
		t.Fatal("the bot's memory leaked into the account scope")
	}
}

// The memory API works in the same scope the turns read, so what the person
// sees for a bot is what that bot remembers.
func TestUserMemoryAPIIsScopedToTheBot(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(
		Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"},
		NewMemoryStore(),
		&CoreAgentExecutor{},
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}

	if _, err := svc.SaveUserMemory(ctx, p, UserMemorySaveInput{
		Content:  "主 bot 知道的事",
		Category: string(memory.CategoryUserFact),
		BotID:    "bot-a",
	}); err != nil {
		t.Fatalf("SaveUserMemory: %v", err)
	}
	own, err := svc.ListUserMemories(ctx, p, UserMemoryListInput{BotID: "bot-a"})
	if err != nil || own.Total != 1 {
		t.Fatalf("bot scope list = %+v err=%v", own, err)
	}
	other, err := svc.ListUserMemories(ctx, p, UserMemoryListInput{BotID: "bot-b"})
	if err != nil || other.Total != 0 {
		t.Fatalf("another bot saw this bot's memory: %+v err=%v", other, err)
	}
	account, err := svc.ListUserMemories(ctx, p, UserMemoryListInput{})
	if err != nil || account.Total != 0 {
		t.Fatalf("the account scope saw this bot's memory: %+v err=%v", account, err)
	}

	// Durable task-management rows live in the same memory store as the
	// sidebar task list; they must not show up as account/bot memories.
	if _, err := svc.SaveUserMemory(ctx, p, UserMemorySaveInput{
		Content:  "# 生成打地鼠游戏\n\nCreated from task management.\nTask ID: 1",
		Category: string(memory.CategoryTaskArtifact),
		Tags:     []string{"manual_task", "recent_task", "task_management"},
		BotID:    "bot-a",
	}); err != nil {
		t.Fatalf("SaveUserMemory task row: %v", err)
	}
	withTask, err := svc.ListUserMemories(ctx, p, UserMemoryListInput{BotID: "bot-a"})
	if err != nil {
		t.Fatalf("ListUserMemories after task row: %v", err)
	}
	if withTask.Total != 1 || withTask.CategoryCounts[string(memory.CategoryTaskArtifact)] != 0 {
		t.Fatalf("task-management row leaked into memory list: %+v", withTask)
	}
}
