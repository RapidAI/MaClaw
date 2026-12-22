package memory

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestDormantDecaySkipsPinnedEntries(t *testing.T) {
	now := time.Now()
	old := now.Add(-60 * 24 * time.Hour)

	pinned := Entry{
		ID:        "pinned-fact",
		Content:   "pinned user preference",
		Category:  CategoryPreference,
		Pinned:    true,
		Strength:  1.0,
		CreatedAt: old,
		UpdatedAt: old,
	}
	unpinned := Entry{
		ID:        "unpinned-fact",
		Content:   "old unpinned project knowledge",
		Category:  CategoryProjectKnowledge,
		Pinned:    false,
		Strength:  1.0,
		CreatedAt: old,
		UpdatedAt: old,
	}

	if n := batchDecayAndMark([]Entry{pinned, unpinned}, now); n != 1 {
		t.Fatalf("batchDecayAndMark count = %d, want 1", n)
	}
	updates := dormantDecayUpdates([]Entry{pinned, unpinned}, now)
	if len(updates) != 1 || updates[0].ID != "unpinned-fact" {
		t.Fatalf("dormantDecayUpdates = %#v, want only unpinned-fact", updates)
	}
	if isEffectivelyDormant(pinned, now) {
		t.Fatal("pinned entry must not be treated as effectively dormant")
	}
	if !isEffectivelyDormant(unpinned, now) {
		t.Fatal("old unpinned entry should be treated as effectively dormant")
	}
}

func TestEvictAndGCPrioritizeDormantOverActiveEntries(t *testing.T) {
	now := time.Now()

	// Dormant entry has a NEWER UpdatedAt and HIGHER AccessCount (simulating
	// UpdatedAt refresh during dormantDecayUpdates), yet must be evicted before
	// an older active entry.
	dormant := Entry{
		ID:          "dormant-zombie",
		Content:     "dormant zombie memory",
		Category:    CategoryProjectKnowledge,
		Status:      StatusDormant,
		AccessCount: 10,
		Strength:    0.05,
		CreatedAt:   now.Add(-90 * 24 * time.Hour),
		UpdatedAt:   now,
	}
	activeOld := Entry{
		ID:          "active-old",
		Content:     "still active memory",
		Category:    CategoryProjectKnowledge,
		Status:      StatusActive,
		AccessCount: 1,
		Strength:    1.0,
		CreatedAt:   now.Add(-5 * 24 * time.Hour),
		UpdatedAt:   now.Add(-5 * 24 * time.Hour),
	}

	keep, drop := splitEvictableByPriority([]Entry{dormant, activeOld}, 1)
	if len(keep) != 1 || keep[0].ID != "active-old" {
		t.Fatalf("splitEvictableByPriority keep = %#v, want active-old", keep)
	}
	if len(drop) != 1 || drop[0].ID != "dormant-zombie" {
		t.Fatalf("splitEvictableByPriority drop = %#v, want dormant-zombie", drop)
	}

	// Verify Compressor.RunGC applies the same dormant-first eviction order.
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()
	store.SetEntries([]Entry{dormant, activeOld})

	comp := NewCompressor(store, nil, nil)
	comp.SetGCThreshold(1)
	res, err := comp.RunGC(context.Background())
	if err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	if res.ArchivedCount != 1 {
		t.Fatalf("ArchivedCount = %d, want 1", res.ArchivedCount)
	}
	remaining := store.AllEntries()
	if len(remaining) != 1 || remaining[0].ID != "active-old" {
		t.Fatalf("remaining entries after RunGC = %#v, want only active-old", remaining)
	}
}

func TestReviveArchivedEntriesResetsDormantStatusAndStrength(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	dormant := Entry{
		ID:        "archived-dormant",
		Content:   "archived dormant knowledge",
		Category:  CategoryProjectKnowledge,
		Status:    StatusDormant,
		Strength:  0.03,
		CreatedAt: now.Add(-60 * 24 * time.Hour),
		UpdatedAt: now.Add(-60 * 24 * time.Hour),
	}
	if err := store.archive.AddDurable(dormant); err != nil {
		t.Fatalf("archive.AddDurable: %v", err)
	}

	revived, err := store.ReviveArchivedEntries([]string{"archived-dormant"})
	if err != nil {
		t.Fatalf("ReviveArchivedEntries: %v", err)
	}
	if len(revived) != 1 {
		t.Fatalf("revived len = %d, want 1", len(revived))
	}
	if revived[0].Status != StatusActive {
		t.Fatalf("revived Status = %q, want %q", revived[0].Status, StatusActive)
	}
	if revived[0].Strength < 1.0 {
		t.Fatalf("revived Strength = %v, want >= 1.0", revived[0].Strength)
	}

	stored := store.SearchDirectByID("archived-dormant")
	if len(stored) != 1 || !stored[0].IsActive() || stored[0].Strength < 1.0 {
		t.Fatalf("stored revived entry = %#v, want active with Strength >= 1.0", stored)
	}
}

func TestRecallFiltersEffectivelyDormantBeforePipelineRuns(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	old := now.Add(-60 * 24 * time.Hour)
	store.SetEntries([]Entry{
		{
			ID:        "stale-decayed",
			Content:   "quantum-widget-alpha deployment token config",
			Category:  CategoryProjectKnowledge,
			Strength:  1.0,
			CreatedAt: old,
			UpdatedAt: old,
		},
		{
			ID:        "pinned-old",
			Content:   "quantum-widget-beta pinned architecture rule",
			Category:  CategoryProjectKnowledge,
			Pinned:    true,
			Strength:  1.0,
			CreatedAt: old,
			UpdatedAt: old,
		},
		{
			ID:        "fresh-active",
			Content:   "quantum-widget-gamma current build script",
			Category:  CategoryProjectKnowledge,
			Strength:  1.0,
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
	store.WaitRebuild()

	// Without running Pipeline.RunOnce, live recall must skip the decayed
	// unpinned entry while still recalling pinned and fresh entries.
	gotDynamic := store.RecallDynamic("quantum-widget", "", "")
	for _, e := range gotDynamic {
		if e.ID == "stale-decayed" {
			t.Fatalf("RecallDynamic should filter effectively dormant entry %q", e.ID)
		}
	}
	foundPinned, foundFresh := false, false
	for _, e := range gotDynamic {
		if e.ID == "pinned-old" {
			foundPinned = true
		}
		if e.ID == "fresh-active" {
			foundFresh = true
		}
	}
	if !foundPinned || !foundFresh {
		t.Fatalf("RecallDynamic = %#v, want both pinned-old and fresh-active", gotDynamic)
	}

	gotProject := store.RecallForProject("quantum-widget", "")
	for _, e := range gotProject {
		if e.ID == "stale-decayed" {
			t.Fatalf("RecallForProject should filter effectively dormant entry %q", e.ID)
		}
	}
}

func TestGraphExpandSkipsEffectivelyDormantNeighbors(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	old := now.Add(-60 * 24 * time.Hour)
	store.SetEntries([]Entry{
		{
			ID:           "seed-active",
			Content:      "phoenix-router primary config",
			Category:     CategoryProjectKnowledge,
			Strength:     1.0,
			RelatedIDs:   []string{"neighbor-decayed"},
			RelatedEdges: []RelatedEdge{{ID: "neighbor-decayed", Strength: 0.9}},
			CreatedAt:    now,
			UpdatedAt:    now,
		},
		{
			ID:        "neighbor-decayed",
			Content:   "old unrelated legacy setting",
			Category:  CategoryProjectKnowledge,
			Strength:  1.0,
			CreatedAt: old,
			UpdatedAt: old,
		},
	})
	store.WaitRebuild()

	store.mu.RLock()
	expanded := store.graphExpand([]recallScored{{entry: store.entries[0], score: 10}}, 1)
	store.mu.RUnlock()

	for _, c := range expanded {
		if c.entry.ID == "neighbor-decayed" {
			t.Fatal("graphExpand should not re-introduce effectively dormant neighbor")
		}
	}
}

func TestTouchAccessReactivatesDormantNonCandidate(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	store.SetEntries([]Entry{
		{
			ID:        "dormant-normal",
			Content:   "previously dormant normal entry",
			Category:  CategoryProjectKnowledge,
			Status:    StatusDormant,
			Strength:  0.04,
			CreatedAt: now.Add(-60 * 24 * time.Hour),
			UpdatedAt: now.Add(-60 * 24 * time.Hour),
		},
		{
			ID:        "dormant-candidate",
			Content:   "quarantined candidate entry",
			Category:  CategoryProjectKnowledge,
			Tags:      []string{memoryCandidateTag},
			Status:    StatusDormant,
			Strength:  0.5,
			CreatedAt: now,
			UpdatedAt: now,
		},
	})

	store.TouchAccess([]string{"dormant-normal", "dormant-candidate"})

	normal := store.SearchDirectByID("dormant-normal")
	if len(normal) != 1 || normal[0].Status != StatusActive || normal[0].Strength < 1.0 {
		t.Fatalf("normal dormant entry after TouchAccess = %#v, want active with Strength >= 1.0", normal)
	}

	cand := store.SearchDirectByID("dormant-candidate")
	if len(cand) != 1 || cand[0].Status != StatusDormant {
		t.Fatalf("quarantined candidate after TouchAccess = %#v, must remain dormant", cand)
	}
}

func TestPromptSummariesSkipEffectivelyDormant(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	old := now.Add(-60 * 24 * time.Hour)
	store.SetEntries([]Entry{
		{
			ID:        "fact-decayed",
			Content:   "decayed-fact-marker",
			Category:  CategoryUserFact,
			Strength:  1.0,
			CreatedAt: old,
			UpdatedAt: old,
		},
		{
			ID:        "fact-pinned",
			Content:   "pinned-fact-marker",
			Category:  CategoryUserFact,
			Pinned:    true,
			Strength:  1.0,
			CreatedAt: old,
			UpdatedAt: old,
		},
		{
			ID:        "pref-decayed",
			Content:   "decayed-pref-marker",
			Category:  CategoryPreference,
			Strength:  1.0,
			CreatedAt: old,
			UpdatedAt: old,
		},
	})

	if summary := store.UserFactSummary(400); summary != "pinned-fact-marker" {
		t.Fatalf("UserFactSummary = %q, want only pinned-fact-marker", summary)
	}
	if summary := store.userFactSummaryForPrompt(400, "", false); summary != "pinned-fact-marker" {
		t.Fatalf("userFactSummaryForPrompt = %q, want only pinned-fact-marker", summary)
	}
	if summary := store.userPreferenceSummaryForPrompt(400, "", false); summary != "" {
		t.Fatalf("userPreferenceSummaryForPrompt = %q, want empty", summary)
	}

	// StrengthForTool diagnostic snapshot must agree with isProtectedFromDecay
	// (pinned entry is never marked Dormant, while decayed unpinned entries are).
	snapshots := store.StrengthForTool(now)
	for _, snap := range snapshots {
		switch snap.Entry.ID {
		case "fact-pinned":
			if snap.Dormant {
				t.Fatalf("StrengthForTool marked pinned entry %q as dormant", snap.Entry.ID)
			}
		case "fact-decayed", "pref-decayed":
			if !snap.Dormant {
				t.Fatalf("StrengthForTool did not mark decayed entry %q as dormant", snap.Entry.ID)
			}
		}
	}
}

func TestPinEntryReactivatesDormantNonCandidate(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	now := time.Now()
	store.SetEntries([]Entry{
		{
			ID:        "dormant-pin-target",
			Content:   "dormant entry pinned by user",
			Category:  CategoryProjectKnowledge,
			Status:    StatusDormant,
			Strength:  0.04,
			CreatedAt: now.Add(-60 * 24 * time.Hour),
			UpdatedAt: now.Add(-60 * 24 * time.Hour),
		},
		{
			ID:        "dormant-pin-candidate",
			Content:   "quarantined candidate",
			Category:  CategoryProjectKnowledge,
			Tags:      []string{memoryCandidateTag},
			Status:    StatusDormant,
			Strength:  0.5,
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
	store.WaitRebuild()

	if err := store.PinEntry("dormant-pin-target"); err != nil {
		t.Fatalf("PinEntry normal: %v", err)
	}
	if err := store.PinEntry("dormant-pin-candidate"); err != nil {
		t.Fatalf("PinEntry candidate: %v", err)
	}

	normal := store.SearchDirectByID("dormant-pin-target")
	if len(normal) != 1 || !normal[0].Pinned || normal[0].Status != StatusActive || normal[0].Strength < 1.0 {
		t.Fatalf("pinned dormant entry = %#v, want pinned + active + Strength >= 1.0", normal)
	}
	cand := store.SearchDirectByID("dormant-pin-candidate")
	if len(cand) != 1 || !cand[0].Pinned || cand[0].Status != StatusDormant {
		t.Fatalf("pinned candidate = %#v, must remain dormant", cand)
	}
}
