package memory

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneRedundantTaskArtifactsDeduplicatesAndArchivesTrimRefs(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	// Seed 3 pre-existing legacy duplicate conversation_trim_ref entries plus a
	// pinned trim ref and a durable task_management entry.
	seeded := []Entry{
		{
			ID:          "trim-dup-0",
			Content:     "Repeated bot status report dropped during conversation trim.",
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			Tags:        []string{"trimmed", "auto_salvaged", "ref:C:/tmp/20261211-0.md"},
			AccessCount: 1,
			Strength:    1,
			CreatedAt:   now.Add(-10 * time.Hour),
			UpdatedAt:   now.Add(-10 * time.Hour),
		},
		{
			ID:          "trim-dup-1",
			Content:     "Repeated bot status report dropped during conversation trim.",
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			Tags:        []string{"trimmed", "auto_salvaged", "ref:C:/tmp/20261211-1.md"},
			AccessCount: 1,
			Strength:    1,
			CreatedAt:   now.Add(-9 * time.Hour),
			UpdatedAt:   now.Add(-9 * time.Hour),
		},
		{
			ID:          "trim-dup-2",
			Content:     "Repeated bot status report dropped during conversation trim.",
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			Tags:        []string{"trimmed", "auto_salvaged", "ref:C:/tmp/20261211-2.md"},
			AccessCount: 1,
			Strength:    1,
			CreatedAt:   now.Add(-8 * time.Hour),
			UpdatedAt:   now.Add(-8 * time.Hour),
		},
		{
			ID:          "trim-pinned",
			Content:     "Pinned trim ref that the user explicitly kept.",
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			Pinned:      true,
			AccessCount: 1,
			Strength:    1,
			CreatedAt:   now.Add(-5 * time.Hour),
			UpdatedAt:   now.Add(-5 * time.Hour),
		},
		{
			ID:          "durable-task",
			Title:       "Deploy DeepSeek",
			Content:     "# Deploy DeepSeek\n\nCreated from task management.",
			Category:    CategoryTaskArtifact,
			SourceType:  "manual",
			Tags:        []string{"manual_task", "recent_task", "task_management", "C:/tasks/deepseek"},
			AccessCount: 1,
			Strength:    1,
			CreatedAt:   now.Add(-20 * time.Hour),
			UpdatedAt:   now.Add(-20 * time.Hour),
		},
	}
	store.SetEntries(seeded)

	res := store.PruneRedundantTaskArtifacts()
	if res.DedupRemoved != 2 {
		t.Fatalf("DedupRemoved = %d, want 2 (res=%+v)", res.DedupRemoved, res)
	}
	if res.TrimRefsArchived != 1 {
		t.Fatalf("TrimRefsArchived = %d, want 1 (res=%+v)", res.TrimRefsArchived, res)
	}

	active := store.List(CategoryTaskArtifact, "")
	if len(active) != 2 {
		t.Fatalf("active task_artifacts = %d, want 2 (pinned + durable): %+v", len(active), active)
	}
	archived := store.ListArchive(CategoryTaskArtifact, "")
	if len(archived) != 1 {
		t.Fatalf("archived task_artifacts = %d, want 1", len(archived))
	}
}

func TestPruneRedundantTaskArtifactsCapsSessionSummariesPerOwner(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	total := maxActiveSessionSummariesPerOwner + 4
	for i := 0; i < total; i++ {
		if err := store.Save(Entry{
			ID:          fmt.Sprintf("sess-%d", i),
			Title:       fmt.Sprintf("Session %d", i),
			Content:     fmt.Sprintf("Unique session summary number %d for multi-bot coordination.", i),
			Category:    CategoryTaskArtifact,
			SourceType:  "session_start_extraction",
			DerivedKind: "summary:session_start",
			OwnerID:     "desktop-user",
			Tags:        []string{"session_extraction", "auto", "desktop-user", fmt.Sprintf("session:%d", i)},
			AccessCount: 10,
			CreatedAt:   now.Add(-time.Duration(total-i) * time.Hour),
			UpdatedAt:   now.Add(-time.Duration(total-i) * time.Hour),
		}); err != nil {
			t.Fatalf("save sess-%d: %v", i, err)
		}
	}

	res := store.PruneRedundantTaskArtifacts()
	if res.SessionSummariesCapped != 4 {
		t.Fatalf("SessionSummariesCapped = %d, want 4 (res=%+v)", res.SessionSummariesCapped, res)
	}
	active := store.List(CategoryTaskArtifact, "")
	if len(active) != maxActiveSessionSummariesPerOwner {
		t.Fatalf("active session summaries = %d, want %d", len(active), maxActiveSessionSummariesPerOwner)
	}
	// Verify the newest entries survived.
	activeIDs := make(map[string]bool, len(active))
	for _, e := range active {
		activeIDs[e.ID] = true
	}
	for i := 4; i < total; i++ {
		id := fmt.Sprintf("sess-%d", i)
		if !activeIDs[id] {
			t.Fatalf("expected newest summary %q to stay active, got %v", id, activeIDs)
		}
	}
	archived := store.ListArchive(CategoryTaskArtifact, "")
	if len(archived) != 4 {
		t.Fatalf("archived summaries = %d, want 4", len(archived))
	}
}

func TestPipelineRunOnceRunsArtifactHygieneEvenWithAutoCompressOff(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	if err := store.Save(Entry{
		ID:          "stale-trim-1",
		Content:     "Old trimmed chat fragment saved before lossless checkpoints.",
		Category:    CategoryTaskArtifact,
		SourceType:  "conversation_trim_ref",
		OwnerID:     "desktop-user",
		Tags:        []string{"trimmed", "auto_salvaged"},
		AccessCount: 1,
		CreatedAt:   now.Add(-48 * time.Hour),
		UpdatedAt:   now.Add(-48 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	maintenance := NewMaintenance(store, nil, nil)
	maintenance.Pipeline().SetAutoCompressEnabled(false)
	result := maintenance.Pipeline().RunOnce(context.Background())

	if result.Compress != nil {
		t.Fatalf("expected result.Compress == nil when autoCompress is off, got %+v", result.Compress)
	}
	if result.ArtifactCleanup == nil || result.ArtifactCleanup.TrimRefsArchived != 1 {
		t.Fatalf("expected zero-LLM artifact hygiene to archive 1 trim ref, got %+v", result.ArtifactCleanup)
	}
	if got := len(store.List(CategoryTaskArtifact, "")); got != 0 {
		t.Fatalf("expected 0 active trim refs after pipeline hygiene, got %d", got)
	}
}

func TestBoostStrengthCapsAtMaxEntryStrength(t *testing.T) {
	now := time.Now()
	entry := Entry{Strength: 1.0, UpdatedAt: now}
	for i := 0; i < 100; i++ {
		boostStrength(&entry, now.Add(time.Duration(i)*time.Second))
	}
	if entry.Strength > maxEntryStrength {
		t.Fatalf("Strength = %v, want <= %v", entry.Strength, maxEntryStrength)
	}
	if entry.Strength != maxEntryStrength {
		t.Fatalf("Strength = %v, want %v", entry.Strength, maxEntryStrength)
	}
}

func TestPruneRedundantTaskArtifactsClampsInflatedStrengthAndArchivesDormantTrimRefs(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	entries := []Entry{
		{
			ID:          "inflated-session",
			Title:       "Hot session",
			Content:     "Frequently recalled session summary with legacy strength=500.",
			Category:    CategoryTaskArtifact,
			SourceType:  "session_start_extraction",
			OwnerID:     "desktop-user",
			AccessCount: 500,
			Strength:    499.99,
			CreatedAt:   now.Add(-2 * time.Hour),
			UpdatedAt:   now.Add(-1 * time.Hour),
		},
		{
			ID:          "dormant-trim",
			Content:     "Dormant trimmed chat snippet still occupying memory store.",
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			Status:      StatusDormant,
			AccessCount: 1,
			Strength:    0.05,
			CreatedAt:   now.Add(-240 * time.Hour),
			UpdatedAt:   now.Add(-240 * time.Hour),
		},
	}
	// Also seed 30 excess trim refs (> hygieneArchiveChunkSize=25) to verify chunked archiving.
	for i := 0; i < 30; i++ {
		entries = append(entries, Entry{
			ID:          fmt.Sprintf("chunk-trim-%d", i),
			Content:     fmt.Sprintf("Unique stale trimmed message number %d.", i),
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			AccessCount: 1,
			Strength:    1.0,
			CreatedAt:   now.Add(-time.Duration(i+1) * time.Hour),
			UpdatedAt:   now.Add(-time.Duration(i+1) * time.Hour),
		})
	}
	store.SetEntries(entries)

	res := store.PruneRedundantTaskArtifacts()
	if res.TrimRefsArchived != 31 {
		t.Fatalf("TrimRefsArchived = %d, want 31 (30 active + 1 dormant), res=%+v", res.TrimRefsArchived, res)
	}
	if res.StrengthsClamped != 1 {
		t.Fatalf("StrengthsClamped = %d, want 1, res=%+v", res.StrengthsClamped, res)
	}
	got := store.SearchDirectByID("inflated-session")
	if len(got) != 1 || got[0].Strength != maxEntryStrength {
		t.Fatalf("inflated entry after clamp = %+v, want Strength=%v", got, maxEntryStrength)
	}
}

func TestPruneRedundantTaskArtifactsArchivesScheduledSummariesAndHighAccessTrimRefs(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	store.SetEntries([]Entry{
		{
			ID:          "sched-sess-1",
			Title:       "Scheduled report",
			Content:     "Recurring 10-minute status check summary.",
			Category:    CategoryTaskArtifact,
			SourceType:  "session_start_extraction",
			OwnerID:     "scheduled_task",
			AccessCount: 100,
			Strength:    10,
			CreatedAt:   now.Add(-time.Hour),
			UpdatedAt:   now.Add(-time.Hour),
		},
		{
			ID:          "sched-sess-lansenger",
			Title:       "Lansenger scheduled report",
			Content:     "Lansenger bot recurring health check.",
			Category:    CategoryTaskArtifact,
			SourceType:  "session_start_extraction",
			OwnerID:     "lansenger-scheduled:3:bot:4:t1",
			AccessCount: 5,
			Strength:    5,
			CreatedAt:   now.Add(-time.Hour),
			UpdatedAt:   now.Add(-time.Hour),
		},
		{
			ID:          "dormant-sess-summary",
			Title:       "Dormant session summary",
			Content:     "Old dormant session summary still occupying store capacity.",
			Category:    CategoryTaskArtifact,
			SourceType:  "session_start_extraction",
			OwnerID:     "desktop-user",
			Status:      StatusDormant,
			AccessCount: 1,
			Strength:    0.1,
			CreatedAt:   now.Add(-48 * time.Hour),
			UpdatedAt:   now.Add(-48 * time.Hour),
		},
		{
			ID:          "hot-trim-ref",
			Content:     "Old trimmed chat fragment with bumped access count.",
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			AccessCount: 9,
			Strength:    5,
			CreatedAt:   now.Add(-2 * time.Hour),
			UpdatedAt:   now.Add(-2 * time.Hour),
		},
	})

	res := store.PruneRedundantTaskArtifacts()
	if res.TrimRefsArchived != 1 || res.SessionSummariesCapped != 3 {
		t.Fatalf("expected 1 trim ref + 3 session summaries (2 scheduled + 1 dormant) archived, got %+v", res)
	}
	if active := store.List(CategoryTaskArtifact, ""); len(active) != 0 {
		t.Fatalf("expected 0 active entries, got %+v", active)
	}
	if hr := store.HealthReport(); hr.ActiveEntries != 0 {
		t.Fatalf("expected 0 entries remaining in primary store (including dormant), got %d", hr.ActiveEntries)
	}
}

func TestBoilerplateTaskManagementStubExcludedFromGeneralRecall(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	if err := store.Save(Entry{
		ID:         "stub-deepseek",
		Title:      "deploy-deepseek-probe",
		Content:    "# deploy-deepseek-probe\n\ndeploy-deepseek-probe\n\nCreated from task management.\nTask ID: 12345\nWorking directory: C:\\work\\deepseek",
		Category:   CategoryTaskArtifact,
		SourceType: "manual",
		Tags:       []string{"manual_task", "recent_task", "task_management", "C:/tasks/deepseek-probe"},
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Entry{
		ID:         "stub-legacy-no-marker",
		Title:      "清理系统",
		Content:    "# 清理系统\n\n清理系统\n\nWorking directory: C:\\work\\clean",
		Category:   CategoryTaskArtifact,
		SourceType: "manual",
		Tags:       []string{"manual_task", "recent_task", "task_management", "C:/tasks/clean"},
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Entry{
		ID:        "real-knowledge",
		Content:   "deploy-deepseek-probe uses vLLM tensor parallel 8 on 192.168.1.201 and 192.168.1.202.",
		Category:  CategoryProjectKnowledge,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	general := store.RecallDynamic("deploy-deepseek-probe", "", "")
	for _, e := range general {
		if e.ID == "stub-deepseek" {
			t.Fatalf("boilerplate task_management stub leaked into general recall: %+v", e)
		}
	}
	// Legacy task-management rows predate the marker and must also stay out of
	// general recall.
	if legacy := store.SearchDirectByID("stub-legacy-no-marker"); len(legacy) != 1 || !isBoilerplateTaskManagementStub(&legacy[0]) {
		t.Fatalf("markerless task-management stub not recognized: %+v", legacy)
	}
	for _, e := range store.RecallDynamic("清理系统", "", "") {
		if e.ID == "stub-legacy-no-marker" {
			t.Fatalf("markerless task_management stub leaked into general recall: %+v", e)
		}
	}
	// Explicit CategoryTaskArtifact lookup / ProjectIndex still sees both.
	if listed := store.List(CategoryTaskArtifact, "deploy-deepseek-probe"); len(listed) != 1 {
		t.Fatalf("explicit task_artifact listing lost durable stub: %+v", listed)
	}
	if listed := store.List(CategoryTaskArtifact, "清理系统"); len(listed) != 1 {
		t.Fatalf("explicit task_artifact listing lost legacy durable stub: %+v", listed)
	}
}

func TestManualMaintenanceCompressRunsArtifactHygieneAndReportsArchivedCount(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	store.SetEntries([]Entry{
		{
			ID:         "trim-manual-1",
			Content:    "Legacy trim ref A waiting for manual compress.",
			Category:   CategoryTaskArtifact,
			SourceType: "conversation_trim_ref",
			OwnerID:    "desktop-user",
			CreatedAt:  now.Add(-time.Hour),
			UpdatedAt:  now.Add(-time.Hour),
		},
		{
			ID:         "sched-manual-1",
			Content:    "Scheduled polling summary waiting for manual compress.",
			Category:   CategoryTaskArtifact,
			SourceType: "session_start_extraction",
			OwnerID:    "scheduled_task",
			CreatedAt:  now.Add(-time.Hour),
			UpdatedAt:  now.Add(-time.Hour),
		},
	})

	maintenance := NewMaintenance(store, nil, nil)
	res, err := maintenance.Compress(context.Background())
	if err != nil {
		t.Fatalf("maintenance.Compress: %v", err)
	}
	if res.ArchivedCount != 2 {
		t.Fatalf("expected ArchivedCount=2 from manual compress hygiene, got %+v", res)
	}
	if active := store.List(CategoryTaskArtifact, ""); len(active) != 0 {
		t.Fatalf("expected 0 remaining redundant artifacts after manual compress, got %+v", active)
	}
}

func TestPruneRedundantTaskArtifactsRetriesAcrossRelatedMutation(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	total := hygieneArchiveChunkSize + 10
	entries := make([]Entry, 0, total)
	for i := 0; i < total; i++ {
		rel := "trim-00"
		if i == 0 {
			rel = "trim-01"
		}
		entries = append(entries, Entry{
			ID:          fmt.Sprintf("trim-%02d", i),
			Content:     fmt.Sprintf("Trimmed bot status fragment %d dropped during conversation trim.", i),
			Category:    CategoryTaskArtifact,
			SourceType:  "conversation_trim_ref",
			OwnerID:     "desktop-user",
			Tags:        []string{"trimmed", "auto_salvaged"},
			RelatedIDs:  []string{rel},
			AccessCount: 1,
			Strength:    1,
			CreatedAt:   now.Add(-time.Hour),
			UpdatedAt:   now.Add(-time.Hour),
		})
	}
	store.SetEntries(entries)

	// Archiving the first chunk strips trim-00 out of the later entries'
	// relations, bumping their Version/UpdatedAt. The retry must re-read the
	// live rows instead of reusing the pre-batch snapshot.
	res := store.PruneRedundantTaskArtifacts()
	if res.TrimRefsArchived != total {
		t.Fatalf("TrimRefsArchived = %d, want %d (res=%+v)", res.TrimRefsArchived, total, res)
	}
	if active := store.List(CategoryTaskArtifact, ""); len(active) != 0 {
		t.Fatalf("active task_artifacts = %d, want 0: %+v", len(active), active)
	}
	if archived := store.ListArchive(CategoryTaskArtifact, ""); len(archived) != total {
		t.Fatalf("archived task_artifacts = %d, want %d", len(archived), total)
	}
}
