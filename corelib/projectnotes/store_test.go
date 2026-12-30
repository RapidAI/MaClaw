package projectnotes

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestCrossBotProjectSharingAndAliasResolution(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	// Bot 1 creates project by repo slug and adds Chinese display name alias.
	proj, err := s.ResolveOrCreateProject(ctx, "ten1", "u1", AliasRepo, "znsoftm/diamond_dream", "钻石迷情")
	if err != nil {
		t.Fatalf("ResolveOrCreateProject: %v", err)
	}
	saved, err := s.SaveNote(ctx, SaveInput{
		TenantID:    "ten1",
		UserID:      "u1",
		ScopeType:   ScopeProject,
		ScopeID:     proj.ID,
		Category:    CategoryRule,
		Title:       "算法块保留原文",
		Summary:     "算法块连同标题行整块保留原文不动",
		Content:     "PDF 翻译时算法块连同标题行整块保留原文不动。",
		Pinned:      true,
		EditedBy:    EditedByBot,
		SourceBotID: "bot_1",
		SourceRunID: "run_1",
	})
	if err != nil {
		t.Fatalf("SaveNote: %v", err)
	}

	// Bot 5 (mobile QA bot) resolves the exact same project by Chinese name.
	resolved, err := s.ResolveProject(ctx, "ten1", "u1", "钻石迷情")
	if err != nil || resolved.ID != proj.ID {
		t.Fatalf("Bot 5 alias resolve failed: got=%+v err=%v", resolved, err)
	}
	if err := s.BindSessionProject(ctx, "ten1", "u1", "sess_bot5", resolved.ID, "note_tool"); err != nil {
		t.Fatalf("BindSessionProject: %v", err)
	}
	block := s.BuildL1PromptBlock(ctx, "ten1", "u1", "sess_bot5", "bot_5")
	if !strings.Contains(block, saved.Note.ID) || !strings.Contains(block, "算法块连同标题行整块保留原文不动") {
		t.Fatalf("Bot 5 L1 block missing shared note: %s", block)
	}

	// Another user must never see u1's project or notes.
	if otherBlock := s.BuildL1PromptBlock(ctx, "ten1", "u2", "sess_bot5", "bot_5"); otherBlock != "" {
		t.Fatalf("cross-user leak: %s", otherBlock)
	}
}

func TestSupersedeRemovesOldFromSearchAndRestoreRevives(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	proj, err := s.ResolveOrCreateProject(ctx, "ten1", "u1", AliasRepo, "acme/app", "Acme App")
	if err != nil {
		t.Fatalf("ResolveOrCreateProject: %v", err)
	}
	oldRes, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeProject, ScopeID: proj.ID,
		Category: CategoryRule, Title: "打包方式", Summary: "使用本地打包出 APK", Content: "local gradle build",
		EditedBy: EditedByBot, SourceRunID: "run_a",
	})
	if err != nil {
		t.Fatalf("SaveNote old: %v", err)
	}

	newNote, err := s.SupersedeNote(ctx, oldRes.Note.ID, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeProject, ScopeID: proj.ID,
		Category: CategoryRule, Title: "打包方式", Summary: "改走 GitHub Actions 自动发版", Content: "github actions workflow release",
		EditedBy: EditedByBot, SourceRunID: "run_b",
	})
	if err != nil {
		t.Fatalf("SupersedeNote: %v", err)
	}
	if newNote.ID == oldRes.Note.ID {
		t.Fatalf("expected new note id on supersede")
	}

	hits, err := s.SearchNotes(ctx, "ten1", "u1", ScopeProject, proj.ID, "gradle", 10)
	if err != nil {
		t.Fatalf("SearchNotes: %v", err)
	}
	for _, h := range hits {
		if h.ID == oldRes.Note.ID {
			t.Fatalf("superseded note leaked into active search results: %+v", h)
		}
	}
	newHits, err := s.SearchNotes(ctx, "ten1", "u1", ScopeProject, proj.ID, "github actions", 10)
	if err != nil || len(newHits) == 0 || newHits[0].ID != newNote.ID {
		t.Fatalf("expected active replacement note in search results, got=%+v err=%v", newHits, err)
	}

	// Restore revives archived/superseded note within 30-day window.
	revived, err := s.RestoreNote(ctx, "ten1", "u1", oldRes.Note.ID)
	if err != nil || revived.Status != StatusActive {
		t.Fatalf("RestoreNote failed: revived=%+v err=%v", revived, err)
	}
}

func TestUserPinnedProtectionCredentialRefusalAndRunQuota(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	// Plaintext credential must be refused.
	if _, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeBot, ScopeID: "bot_1",
		Title: "Token", Summary: "ghp_1234567890abcdefghij1234567890", Content: "secret",
		EditedBy: EditedByBot,
	}); !errors.Is(err, ErrCredentialRefused) {
		t.Fatalf("expected ErrCredentialRefused, got %v", err)
	}

	// User-edited pinned note cannot be overwritten or deleted by bot.
	res, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeBot, ScopeID: "bot_1",
		Title: "固定地址", Summary: "默认寄西直门", Pinned: true, EditedBy: EditedByUser,
	})
	if err != nil {
		t.Fatalf("SaveNote user: %v", err)
	}
	if _, err := s.UpdateNote(ctx, UpdateInput{
		TenantID: "ten1", UserID: "u1", NoteID: res.Note.ID, Summary: "改地址", Actor: EditedByBot,
	}); !errors.Is(err, ErrProtectedUserNote) {
		t.Fatalf("expected ErrProtectedUserNote on bot update, got %v", err)
	}
	if err := s.DeleteNote(ctx, "ten1", "u1", res.Note.ID, EditedByBot); !errors.Is(err, ErrProtectedUserNote) {
		t.Fatalf("expected ErrProtectedUserNote on bot delete, got %v", err)
	}

	// Per-run write cap (5 writes per run).
	for i := 0; i < MaxWritesPerRun; i++ {
		if _, err := s.SaveNote(ctx, SaveInput{
			TenantID: "ten1", UserID: "u1", ScopeType: ScopeBot, ScopeID: "bot_1",
			Title: "Rule " + string(rune('A'+i)), Summary: "ok", EditedBy: EditedByBot, SourceRunID: "run_cap",
		}); err != nil {
			t.Fatalf("write %d failed: %v", i, err)
		}
	}
	if _, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeBot, ScopeID: "bot_1",
		Title: "Rule Overflow", Summary: "ok", EditedBy: EditedByBot, SourceRunID: "run_cap",
	}); !errors.Is(err, ErrRunWriteLimit) {
		t.Fatalf("expected ErrRunWriteLimit, got %v", err)
	}
}

func TestMergeProjectsUnifiesAliasesAndNotes(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	pName, err := s.ResolveOrCreateProject(ctx, "ten1", "u1", AliasName, "钻石迷情", "钻石迷情")
	if err != nil {
		t.Fatalf("create by name: %v", err)
	}
	pRepo, err := s.ResolveOrCreateProject(ctx, "ten1", "u1", AliasRepo, "znsoftm/diamond_dream", "diamond_dream")
	if err != nil {
		t.Fatalf("create by repo: %v", err)
	}
	if _, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeProject, ScopeID: pName.ID,
		Title: "按钮样式", Summary: "半透明毛玻璃", EditedBy: EditedByBot,
	}); err != nil {
		t.Fatalf("SaveNote: %v", err)
	}

	merged, err := s.MergeProjects(ctx, "ten1", "u1", pName.ID, pRepo.ID)
	if err != nil {
		t.Fatalf("MergeProjects: %v", err)
	}
	if merged.ActiveNotes != 1 {
		t.Fatalf("expected 1 active note after merge, got %d", merged.ActiveNotes)
	}
	gotByName, err := s.ResolveProject(ctx, "ten1", "u1", "钻石迷情")
	if err != nil || gotByName.ID != pRepo.ID {
		t.Fatalf("alias should resolve to merged project: got=%+v err=%v", gotByName, err)
	}
	// Migrated notes must be immediately searchable under the target project via L2 search.
	hits, err := s.SearchNotes(ctx, "ten1", "u1", ScopeProject, pRepo.ID, "毛玻璃", 10)
	if err != nil || len(hits) == 0 {
		t.Fatalf("expected merged note to be searchable under target project, got hits=%d err=%v", len(hits), err)
	}
}

func TestColdStartDirectoryShownEvenWithBotNotesAndSupersedeRollback(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	proj, err := s.ResolveOrCreateProject(ctx, "ten1", "u1", AliasRepo, "znsoftm/diamond_dream", "钻石迷情")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	// Bot has a personal bot-scoped rule, yet session is NOT bound to any project.
	if _, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeBot, ScopeID: "bot_5",
		Category: CategoryRule, Title: "汇报简洁", Summary: "汇报控制在三行以内", Pinned: true, EditedBy: EditedByBot,
	}); err != nil {
		t.Fatalf("SaveNote bot: %v", err)
	}
	block := s.BuildL1PromptBlock(ctx, "ten1", "u1", "sess_unbound", "bot_5")
	if !strings.Contains(block, "汇报控制在三行以内") || !strings.Contains(block, "Known user projects") || !strings.Contains(block, "钻石迷情") {
		t.Fatalf("expected both bot note and cold-start project directory, got:\n%s", block)
	}

	// Supersede collision with another active note must roll back the old note cleanly.
	n1, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeProject, ScopeID: proj.ID,
		Title: "规则A", Summary: "内容A", EditedBy: EditedByBot,
	})
	if err != nil {
		t.Fatalf("SaveNote n1: %v", err)
	}
	if _, err := s.SaveNote(ctx, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeProject, ScopeID: proj.ID,
		Title: "规则B", Summary: "内容B", EditedBy: EditedByBot,
	}); err != nil {
		t.Fatalf("SaveNote n2: %v", err)
	}
	if _, err := s.SupersedeNote(ctx, n1.Note.ID, SaveInput{
		TenantID: "ten1", UserID: "u1", ScopeType: ScopeProject, ScopeID: proj.ID,
		Title: "规则B", Summary: "冲突替换", EditedBy: EditedByBot,
	}); err == nil {
		t.Fatalf("expected conflict error when superseding onto existing active title")
	}
	stillActive, err := s.GetNote(ctx, "ten1", "u1", n1.Note.ID)
	if err != nil || stillActive.Status != StatusActive {
		t.Fatalf("old note should have rolled back to active, got=%+v err=%v", stillActive, err)
	}
}
