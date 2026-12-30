package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectIndex_ReplacePrefixedTags(t *testing.T) {
	pi := NewProjectIndex()
	path := `D:\work\tasks\remote-1`
	pi.IndexEntry(&Entry{
		ID:        "e1",
		Content:   "# remote task",
		Category:  CategoryTaskArtifact,
		Tags:      []string{"manual_task", "recent_task", path, "remote_coding_dev", "remote_host:10.0.0.1", "remote_workdir:/old"},
		SourceURL: filepath.Join(path, "task.md"),
		UpdatedAt: time.Now(),
	})
	pi.ReplacePrefixedTags(path, []string{"remote_host:", "remote_workdir:"}, []string{
		"remote_host:10.0.0.9",
		"remote_workdir:/new",
	})
	rec := pi.Get(path)
	if rec == nil {
		t.Fatal("record missing")
	}
	has := func(target string) bool {
		for _, tag := range rec.Tags {
			if tag == target {
				return true
			}
		}
		return false
	}
	if !has("remote_host:10.0.0.9") || has("remote_host:10.0.0.1") {
		t.Fatalf("host tags: %#v", rec.Tags)
	}
	if !has("remote_workdir:/new") || has("remote_workdir:/old") {
		t.Fatalf("workdir tags: %#v", rec.Tags)
	}
	if !has("remote_coding_dev") {
		t.Fatalf("non-prefixed tags should remain: %#v", rec.Tags)
	}
}

func TestProjectIndex_TracksEarliestProjectCreationTime(t *testing.T) {
	pi := NewProjectIndex()
	created := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	updated := created.Add(48 * time.Hour)
	projectPath := `D:\work\tasks\creation-time`

	pi.Rebuild([]Entry{
		{
			ID:        "first",
			Content:   "# Creation time task",
			Category:  CategoryTaskArtifact,
			Tags:      []string{projectPath},
			SourceURL: filepath.Join(projectPath, "task.md"),
			CreatedAt: created,
			UpdatedAt: created,
		},
		{
			ID:        "later",
			Content:   "Task was updated later",
			Category:  CategoryProjectKnowledge,
			Tags:      []string{projectPath},
			SourceURL: filepath.Join(projectPath, "notes.md"),
			CreatedAt: updated,
			UpdatedAt: updated,
		},
	})

	rec := pi.Get(projectPath)
	if rec == nil {
		t.Fatal("project record missing")
	}
	if !rec.CreatedAt.Equal(created) {
		t.Fatalf("CreatedAt = %s, want earliest entry time %s", rec.CreatedAt, created)
	}
	if !rec.LastActivity.Equal(updated) {
		t.Fatalf("LastActivity = %s, want %s", rec.LastActivity, updated)
	}
}

func TestProjectIndex_Rebuild(t *testing.T) {
	pi := NewProjectIndex()

	entries := []Entry{
		{
			ID:        "e1",
			Content:   "# Snake Game Requirements\nA classic snake game with keyboard controls.",
			Category:  CategoryTaskArtifact,
			Tags:      []string{"snake", "game", "workflow:coding"},
			SourceURL: "D:\\workprj\\snake\\requirements.md",
			UpdatedAt: time.Now().Add(-2 * time.Hour),
		},
		{
			ID:        "e2",
			Content:   "Technical design: use HTML5 Canvas for rendering.",
			Category:  CategoryProjectKnowledge,
			Tags:      []string{"snake", "canvas"},
			SourceURL: "D:\\workprj\\snake\\design.md",
			UpdatedAt: time.Now().Add(-1 * time.Hour),
		},
		{
			ID:        "e3",
			Content:   "# PPT Presentation Design\nProduct launch presentation.",
			Category:  CategoryTaskArtifact,
			Tags:      []string{"ppt", "presentation", "workflow:presentation_design"},
			SourceURL: "/home/user/projects/launch-ppt/slides.md",
			UpdatedAt: time.Now(),
		},
		{
			// Non-project entry (user_fact) — should be ignored.
			ID:       "e4",
			Content:  "User prefers dark mode.",
			Category: CategoryUserFact,
		},
	}

	pi.Rebuild(entries)

	if pi.Count() != 2 {
		t.Fatalf("expected 2 projects, got %d", pi.Count())
	}

	// Check snake project.
	snake := pi.Get("D:\\workprj\\snake")
	if snake == nil {
		t.Fatal("expected snake project to be indexed")
	}
	if snake.Name != "Snake Game Requirements" {
		t.Errorf("expected name 'Snake Game Requirements', got %q", snake.Name)
	}
	if snake.WorkflowType != "coding" {
		t.Errorf("expected workflow type 'coding', got %q", snake.WorkflowType)
	}
	if snake.EntryCount != 2 {
		t.Errorf("expected 2 entries, got %d", snake.EntryCount)
	}
}

func TestProjectIndex_ForgetProjectSurvivesRebuild(t *testing.T) {
	pi := NewProjectIndex()
	entries := []Entry{
		{
			ID:        "e1",
			Content:   "# Snake Game Requirements\nA classic snake game with keyboard controls.",
			Category:  CategoryTaskArtifact,
			Tags:      []string{"snake", "game", "workflow:coding"},
			SourceURL: "D:\\workprj\\snake\\requirements.md",
			UpdatedAt: time.Now().Add(-2 * time.Hour),
		},
		{
			ID:        "e3",
			Content:   "# PPT Presentation Design\nProduct launch presentation.",
			Category:  CategoryTaskArtifact,
			Tags:      []string{"ppt", "presentation"},
			SourceURL: "/home/user/projects/launch-ppt/slides.md",
			UpdatedAt: time.Now(),
		},
	}
	pi.Rebuild(entries)
	if pi.Get(`D:\workprj\snake`) == nil {
		t.Fatal("snake missing before forget")
	}
	pi.ForgetProject(`D:/workprj/snake`)
	if pi.Get(`D:\workprj\snake`) != nil {
		t.Fatal("forget left the snake record")
	}
	pi.Rebuild(entries)
	if pi.Get(`D:\workprj\snake`) != nil {
		t.Fatal("rebuild restored a forgotten project")
	}
	if pi.Get("/home/user/projects/launch-ppt") == nil {
		t.Fatal("rebuild dropped the project that was not forgotten")
	}
	pi.IndexEntry(&entries[0])
	if pi.Get(`D:\workprj\snake`) != nil {
		t.Fatal("index entry restored a forgotten project")
	}
	if pi.Count() != 1 {
		t.Fatalf("project count = %d, want 1", pi.Count())
	}
}

func TestProjectIndex_RebuildKeepsEditsThatLandedDuringBuild(t *testing.T) {
	pi := NewProjectIndex()
	var notified int
	pi.OnChanged = func(string) { notified++ }
	gen := pi.BeginRebuild()
	if gen == 0 {
		t.Fatal("BeginRebuild returned 0")
	}
	pi.IndexEntry(&Entry{
		ID:        "fact",
		Content:   "User prefers dark mode.",
		Category:  CategoryUserFact,
		UpdatedAt: time.Now(),
	})
	pi.IndexEntry(&Entry{
		ID:        "late",
		Content:   "# Weather\nBeijing today.",
		Category:  CategoryTaskArtifact,
		SourceURL: `D:\workprj\weather\notes.md`,
		UpdatedAt: time.Now(),
	})
	if notified != 1 {
		t.Fatalf("OnChanged calls = %d, want 1", notified)
	}
	pi.finishRebuild(gen, []Entry{
		{
			ID:        "e1",
			Content:   "# Snake Game Requirements\nA classic snake game.",
			Category:  CategoryTaskArtifact,
			SourceURL: `D:\workprj\snake\requirements.md`,
			UpdatedAt: time.Now().Add(-time.Hour),
		},
	})
	if notified != 1 {
		t.Fatalf("replay fired OnChanged, calls = %d", notified)
	}
	if pi.Get(`D:\workprj\snake`) == nil {
		t.Fatal("snapshot project was dropped")
	}
	if pi.Get(`D:\workprj\weather`) == nil {
		t.Fatal("project saved during the rebuild was dropped")
	}
	if pi.Count() != 2 {
		t.Fatalf("project count = %d, want 2", pi.Count())
	}
}

func TestProjectIndex_ForgetDuringRebuildStaysForgotten(t *testing.T) {
	pi := NewProjectIndex()
	entries := []Entry{
		{
			ID:        "e1",
			Content:   "# Snake Game Requirements",
			Category:  CategoryTaskArtifact,
			SourceURL: `D:\workprj\snake\requirements.md`,
			UpdatedAt: time.Now().Add(-time.Hour),
		},
		{
			ID:        "e3",
			Content:   "# PPT Presentation Design",
			Category:  CategoryTaskArtifact,
			SourceURL: "/home/user/projects/launch-ppt/slides.md",
			UpdatedAt: time.Now(),
		},
	}
	pi.Rebuild(entries)
	gen := pi.BeginRebuild()
	pi.ForgetProject(`D:/workprj/snake`)
	pi.finishRebuild(gen, entries)
	if pi.Get(`D:\workprj\snake`) != nil {
		t.Fatal("rebuild restored a project forgotten during the build")
	}
	if pi.Get("/home/user/projects/launch-ppt") == nil {
		t.Fatal("rebuild dropped the project that was not forgotten")
	}
}

func TestProjectIndex_TagEditDuringRebuildSurvivesSwap(t *testing.T) {
	pi := NewProjectIndex()
	path := `D:\work\tasks\remote-1`
	entry := Entry{
		ID:        "e1",
		Content:   "# remote task",
		Category:  CategoryTaskArtifact,
		Tags:      []string{"manual_task", "recent_task", path, "remote_host:10.0.0.1"},
		SourceURL: filepath.Join(path, "task.md"),
		UpdatedAt: time.Now(),
	}
	pi.IndexEntry(&entry)
	gen := pi.BeginRebuild()
	pi.ReplacePrefixedTags(path, []string{"remote_host:"}, []string{"remote_host:10.0.0.9"})
	pi.finishRebuild(gen, []Entry{entry})
	rec := pi.Get(path)
	if rec == nil {
		t.Fatal("record missing after rebuild")
	}
	has := func(target string) bool {
		for _, tag := range rec.Tags {
			if tag == target {
				return true
			}
		}
		return false
	}
	if !has("remote_host:10.0.0.9") || has("remote_host:10.0.0.1") {
		t.Fatalf("host tags: %#v", rec.Tags)
	}
}

func TestProjectIndex_StaleRebuildDoesNotDropLaterEdit(t *testing.T) {
	pi := NewProjectIndex()
	first := pi.BeginRebuild()
	second := pi.BeginRebuild()
	if second == first {
		t.Fatal("second rebuild reused the first generation")
	}
	pi.IndexEntry(&Entry{
		ID:        "late",
		Content:   "# Weather\nBeijing today.",
		Category:  CategoryTaskArtifact,
		SourceURL: `D:\workprj\weather\notes.md`,
		UpdatedAt: time.Now(),
	})
	pi.finishRebuild(first, nil)
	if pi.Get(`D:\workprj\weather`) == nil {
		t.Fatal("stale rebuild removed the live project")
	}
	pi.finishRebuild(second, []Entry{
		{
			ID:        "e1",
			Content:   "# Snake Game Requirements",
			Category:  CategoryTaskArtifact,
			SourceURL: `D:\workprj\snake\requirements.md`,
			UpdatedAt: time.Now().Add(-time.Hour),
		},
	})
	if pi.Get(`D:\workprj\weather`) == nil {
		t.Fatal("current rebuild dropped the project saved during the build")
	}
	if pi.Get(`D:\workprj\snake`) == nil {
		t.Fatal("current rebuild did not install the snapshot")
	}
}

func TestProjectIndex_NewerSnapshotDropsDeletedPendingEntry(t *testing.T) {
	pi := NewProjectIndex()
	snake := Entry{
		ID:        "e1",
		Content:   "# Snake Game Requirements",
		Category:  CategoryTaskArtifact,
		SourceURL: `D:\workprj\snake\requirements.md`,
		UpdatedAt: time.Now().Add(-time.Hour),
	}
	weather := Entry{
		ID:        "late",
		Content:   "# Weather\nBeijing today.",
		Category:  CategoryTaskArtifact,
		SourceURL: `D:\workprj\weather\notes.md`,
		UpdatedAt: time.Now(),
	}
	pi.Rebuild([]Entry{snake})
	first := pi.BeginRebuild()
	pi.IndexEntry(&weather)
	if pi.Get(`D:\workprj\weather`) == nil {
		t.Fatal("save during the first rebuild did not apply live")
	}
	second := pi.BeginRebuild()
	if second == first {
		t.Fatal("second rebuild reused the first generation")
	}
	// The first snapshot still contains the deleted project. It must not install.
	pi.finishRebuild(first, []Entry{snake, weather})
	if pi.Get(`D:\workprj\weather`) == nil {
		t.Fatal("stale rebuild cleared the live project before the new snapshot")
	}
	// The newer snapshot was taken after the delete, so weather is absent.
	// Replaying the entry queued for the first generation would resurrect it.
	pi.finishRebuild(second, []Entry{snake})
	if pi.Get(`D:\workprj\weather`) != nil {
		t.Fatal("newer snapshot restored a project deleted before it was taken")
	}
	if pi.Get(`D:\workprj\snake`) == nil {
		t.Fatal("newer snapshot dropped the project it still contains")
	}
}

func TestProjectIndex_TagEditSurvivesNewerSnapshot(t *testing.T) {
	pi := NewProjectIndex()
	path := `D:\work\tasks\remote-1`
	entry := Entry{
		ID:        "e1",
		Content:   "# remote task",
		Category:  CategoryTaskArtifact,
		Tags:      []string{"manual_task", "recent_task", path, "remote_host:10.0.0.1"},
		SourceURL: filepath.Join(path, "task.md"),
		UpdatedAt: time.Now(),
	}
	pi.IndexEntry(&entry)
	first := pi.BeginRebuild()
	pi.ReplacePrefixedTags(path, []string{"remote_host:"}, []string{"remote_host:10.0.0.9"})
	second := pi.BeginRebuild()
	if second == first {
		t.Fatal("second rebuild reused the first generation")
	}
	pi.finishRebuild(first, []Entry{entry})
	pi.finishRebuild(second, []Entry{entry})
	rec := pi.Get(path)
	if rec == nil {
		t.Fatal("record missing after the newer snapshot")
	}
	has := func(target string) bool {
		for _, tag := range rec.Tags {
			if tag == target {
				return true
			}
		}
		return false
	}
	if !has("remote_host:10.0.0.9") || has("remote_host:10.0.0.1") {
		t.Fatalf("host tags: %#v", rec.Tags)
	}
}

func TestProjectIndex_TagEditStaysAfterLaterEntryReplay(t *testing.T) {
	pi := NewProjectIndex()
	path := `D:\work\tasks\remote-1`
	entry := Entry{
		ID:        "e1",
		Content:   "# remote task",
		Category:  CategoryTaskArtifact,
		Tags:      []string{"manual_task", "recent_task", path, "remote_host:10.0.0.1"},
		SourceURL: filepath.Join(path, "task.md"),
		UpdatedAt: time.Now(),
	}
	pi.IndexEntry(&entry)
	first := pi.BeginRebuild()
	pi.ReplacePrefixedTags(path, []string{"remote_host:"}, []string{"remote_host:10.0.0.9"})
	second := pi.BeginRebuild()
	if second == first {
		t.Fatal("second rebuild reused the first generation")
	}
	// A save after the host change still carries the old prefix. IndexEntry
	// unions tags, and this entry is not in the snapshot that is about to install.
	later := entry
	later.ID = "e2"
	later.Tags = append(append([]string{}, entry.Tags...), "origin:diagnosis")
	later.UpdatedAt = time.Now().Add(time.Minute)
	pi.IndexEntry(&later)
	pi.finishRebuild(first, []Entry{entry})
	pi.finishRebuild(second, []Entry{entry})
	rec := pi.Get(path)
	if rec == nil {
		t.Fatal("record missing after replay")
	}
	has := func(target string) bool {
		for _, tag := range rec.Tags {
			if tag == target {
				return true
			}
		}
		return false
	}
	if !has("remote_host:10.0.0.9") || has("remote_host:10.0.0.1") {
		t.Fatalf("host tags: %#v", rec.Tags)
	}
	if !has("origin:diagnosis") {
		t.Fatalf("entry tag dropped: %#v", rec.Tags)
	}
	if rec.EntryCount != 2 {
		t.Fatalf("entry count = %d, want 2", rec.EntryCount)
	}
}

func TestProjectIndex_Search(t *testing.T) {
	pi := NewProjectIndex()

	now := time.Now()
	entries := []Entry{
		{
			ID: "e1", Content: "# Snake Game\nClassic snake.", Category: CategoryTaskArtifact,
			Tags: []string{"snake", "game"}, SourceURL: "D:\\workprj\\snake\\req.md", UpdatedAt: now.Add(-3 * time.Hour),
		},
		{
			ID: "e2", Content: "# Chat App\nReal-time messaging.", Category: CategoryTaskArtifact,
			Tags: []string{"chat", "websocket"}, SourceURL: "D:\\workprj\\chat\\req.md", UpdatedAt: now.Add(-1 * time.Hour),
		},
		{
			ID: "e3", Content: "# Todo List\nSimple task manager.", Category: CategoryProjectKnowledge,
			Tags: []string{"todo", "task"}, SourceURL: "D:\\workprj\\todo\\notes.md", UpdatedAt: now,
		},
	}

	pi.Rebuild(entries)

	// Search for "snake".
	results := pi.Search("snake", 10)
	if len(results) == 0 {
		t.Fatal("expected at least 1 result for 'snake'")
	}
	if results[0].Name != "Snake Game" {
		t.Errorf("expected first result to be 'Snake Game', got %q", results[0].Name)
	}

	// Search for "chat".
	results = pi.Search("chat", 10)
	if len(results) == 0 {
		t.Fatal("expected at least 1 result for 'chat'")
	}
	if results[0].Name != "Chat App" {
		t.Errorf("expected first result to be 'Chat App', got %q", results[0].Name)
	}

	// Empty query returns output-backed projects sorted by recency.
	results = pi.Search("", 10)
	if len(results) != 2 {
		t.Fatalf("expected 2 output results for empty query, got %d", len(results))
	}
	if results[0].Name != "Chat App" {
		t.Errorf("expected most recent project first, got %q", results[0].Name)
	}
}

func TestProjectIndex_RecentRequiresTangibleOutput(t *testing.T) {
	pi := NewProjectIndex()
	now := time.Now()

	pi.Rebuild([]Entry{
		{
			ID:         "chat",
			Title:      "Continue",
			Content:    "Task: continue\nResult: ok",
			Category:   CategoryProjectKnowledge,
			SourceType: "task_sediment",
			Tags:       []string{"task_sediment", "D:\\workprj\\chatty"},
			UpdatedAt:  now,
		},
		{
			ID:         "output",
			Title:      "Improve Recent Tasks Filtering",
			Content:    "Task: filter recent tasks\nResult: Added has_output filter and tests",
			Category:   CategoryProjectKnowledge,
			SourceType: "task_sediment",
			Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", "D:\\workprj\\maclaw"},
			UpdatedAt:  now.Add(-time.Minute),
		},
	})

	recent := pi.ListRecent(10)
	if len(recent) != 1 {
		t.Fatalf("ListRecent returned %d records, want 1", len(recent))
	}
	if recent[0].Name != "Improve Recent Tasks Filtering" || !recent[0].HasOutput {
		t.Fatalf("recent[0] = %+v, want output-backed task", recent[0])
	}
	if got := pi.Search("continue", 10); len(got) != 0 {
		t.Fatalf("Search returned non-output small talk: %+v", got)
	}
}

func TestIsDurableTaskManagementEntry(t *testing.T) {
	if IsDurableTaskManagementEntry(nil) {
		t.Fatal("nil entry should not be durable")
	}
	if IsDurableTaskManagementEntry(&Entry{Category: CategoryProjectKnowledge, Tags: []string{"task_management", "task_sediment"}}) {
		t.Fatal("non-artifact entries should not be durable")
	}
	if !IsDurableTaskManagementEntry(&Entry{Category: CategoryTaskArtifact, Tags: []string{"task_management", "C:/tasks/one"}}) {
		t.Fatal("task_management should be durable")
	}
	if !IsDurableTaskManagementEntry(&Entry{Category: CategoryTaskArtifact, Tags: []string{"manual_task", "recent_task", "C:/tasks/legacy"}}) {
		t.Fatal("legacy manual+recent tags should be durable")
	}
	if IsDurableTaskManagementEntry(&Entry{Category: CategoryTaskArtifact, Tags: []string{"manual_task"}}) {
		t.Fatal("manual_task alone should not be durable")
	}
}

func TestProjectIndex_ListRecentMatchingFiltersBeforeSorting(t *testing.T) {
	pi := NewProjectIndex()
	now := time.Now()
	pi.Rebuild([]Entry{
		{
			ID: "automatic", Title: "Automatic", Content: "automatic", Category: CategoryTaskArtifact,
			Tags: []string{"tangible_output", "automatic", "C:/tasks/automatic"}, CreatedAt: now, UpdatedAt: now.Add(2 * time.Minute),
		},
		{
			ID: "older-task", Title: "Older task", Content: "older", Category: CategoryTaskArtifact,
			Tags: []string{"tangible_output", "task_management", "C:/tasks/older"}, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "newer-task", Title: "Newer task", Content: "newer", Category: CategoryTaskArtifact,
			Tags: []string{"tangible_output", "task_management", "C:/tasks/newer"}, CreatedAt: now, UpdatedAt: now.Add(time.Minute),
		},
	})

	matching := pi.ListRecentMatching(1, func(rec ProjectRecord) bool {
		for _, tag := range rec.Tags {
			if tag == "task_management" {
				return true
			}
		}
		return false
	})
	if len(matching) != 1 || matching[0].Name != "Newer task" {
		t.Fatalf("ListRecentMatching = %+v, want newest matching task", matching)
	}
}

func TestProjectIndex_ListAllMatchingIncludesHiddenAndArchived(t *testing.T) {
	pi := NewProjectIndex()
	now := time.Now()
	pi.Rebuild([]Entry{
		{ID: "visible", Title: "Visible", Content: "visible", Category: CategoryTaskArtifact, SourceType: "task_artifact", SourceURL: "C:/tasks/visible/task", Tags: []string{"tangible_output", "task_management", "C:/tasks/visible"}, CreatedAt: now, UpdatedAt: now},
		{ID: "hidden", Title: "Hidden", Content: "hidden", Category: CategoryTaskArtifact, SourceType: "task_artifact", SourceURL: "C:/tasks/hidden/task", Tags: []string{"tangible_output", "task_management", "C:/tasks/hidden"}, CreatedAt: now, UpdatedAt: now.Add(time.Minute)},
		{ID: "archived", Title: "Archived", Content: "archived", Category: CategoryTaskArtifact, SourceType: "task_artifact", SourceURL: "C:/tasks/archived/task", Tags: []string{"tangible_output", "task_management", "C:/tasks/archived"}, CreatedAt: now, UpdatedAt: now.Add(2 * time.Minute)},
	})
	pi.SetHidden("C:/tasks/hidden", true)
	pi.SetArchived("C:/tasks/archived", true)

	matching := pi.ListAllMatching(func(rec ProjectRecord) bool {
		return strings.Contains(rec.ProjectPath, "tasks")
	})
	if len(matching) != 3 {
		t.Fatalf("ListAllMatching returned %d records, want 3: %+v", len(matching), matching)
	}
	if matching[0].Name != "Archived" || matching[1].Name != "Hidden" || matching[2].Name != "Visible" {
		t.Fatalf("ListAllMatching order = %+v", matching)
	}
}

func TestProjectIndex_SearchMatchingFiltersBeforeLimit(t *testing.T) {
	pi := NewProjectIndex()
	now := time.Now()
	pi.Rebuild([]Entry{
		{
			ID: "automatic", Title: "Automatic build", Content: "automatic", Category: CategoryTaskArtifact,
			Tags: []string{"tangible_output", "automatic", "C:/tasks/automatic"}, CreatedAt: now, UpdatedAt: now.Add(2 * time.Minute),
		},
		{
			ID: "managed", Title: "Managed build", Content: "managed", Category: CategoryTaskArtifact,
			Tags: []string{"tangible_output", "task_management", "C:/tasks/managed"}, CreatedAt: now, UpdatedAt: now,
		},
	})

	matching := pi.SearchMatching("build", 1, func(rec ProjectRecord) bool {
		for _, tag := range rec.Tags {
			if tag == "task_management" {
				return true
			}
		}
		return false
	})
	if len(matching) != 1 || matching[0].Name != "Managed build" {
		t.Fatalf("SearchMatching = %+v, want matching managed task", matching)
	}
}

func TestProjectIndex_OutputTitleAndPreviewWin(t *testing.T) {
	pi := NewProjectIndex()
	now := time.Now()
	projectPath := "D:\\workprj\\maclaw"

	pi.IndexEntry(&Entry{
		ID:        "note",
		Title:     "Review/Fix/Optimize",
		Content:   "Review/Fix/Optimize",
		Category:  CategoryProjectKnowledge,
		Tags:      []string{projectPath},
		UpdatedAt: now.Add(-2 * time.Hour),
	})
	pi.IndexEntry(&Entry{
		ID:         "older-output",
		Title:      "Filter Recent Tasks By Output",
		Content:    "Task: recent tasks\nResult: Hidden small talk from the sidebar",
		Category:   CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", projectPath},
		UpdatedAt:  now.Add(-time.Hour),
	})
	pi.IndexEntry(&Entry{
		ID:         "newer-output",
		Title:      "Improve Recent Task Titles",
		Content:    "Task: title quality\nResult: Generated descriptive titles from task results",
		Category:   CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", projectPath},
		UpdatedAt:  now,
	})

	recent := pi.ListRecent(1)
	if len(recent) != 1 {
		t.Fatalf("ListRecent len = %d, want 1", len(recent))
	}
	if recent[0].Name != "Improve Recent Task Titles" {
		t.Fatalf("Name = %q, want latest output title", recent[0].Name)
	}
	if recent[0].Preview != "Generated descriptive titles from task results" {
		t.Fatalf("Preview = %q, want output result preview", recent[0].Preview)
	}
}

func TestProjectIndex_SearchArchivedByEnglishAndChineseKeywords(t *testing.T) {
	pi := NewProjectIndex()
	projectPath := "D:\\workprj\\archived-task"
	pi.IndexEntry(&Entry{
		ID:         "archived-output",
		Title:      "Archived Task Notes",
		Content:    "Task: archive search\nResult: Saved archive summary",
		Category:   CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", projectPath},
		UpdatedAt:  time.Now(),
	})
	pi.SetArchived(projectPath, true)

	if got := pi.Search("Task Notes", 10); len(got) != 0 {
		t.Fatalf("Search without archive keyword returned archived task: %+v", got)
	}
	for _, query := range []string{"archive", "archived", "\u5f52\u6863", "\u6b78\u6a94"} {
		got := pi.Search(query, 10)
		if len(got) != 1 || got[0].ProjectPath != projectPath || !got[0].Archived {
			t.Fatalf("Search(%q) = %+v, want archived project", query, got)
		}
	}
}

func TestProjectIndex_TaskPrefsNormalizeSlashVariants(t *testing.T) {
	pi := NewProjectIndex()
	projectPath := "D:\\workprj\\slash-pref-task"
	slashPath := "D:/workprj/slash-pref-task"
	pi.IndexEntry(&Entry{
		ID:         "slash-pref-output",
		Title:      "Slash Pref Task",
		Content:    "Task: slash prefs\nResult: Saved prefs across path slash styles",
		Category:   CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", projectPath},
		UpdatedAt:  time.Now(),
	})

	pi.SetCustomName(slashPath, "Custom Slash Name")
	pi.SetPinned(slashPath, true)
	if got := pi.CustomName(projectPath); got != "Custom Slash Name" {
		t.Fatalf("CustomName(%q) = %q, want slash-variant custom name", projectPath, got)
	}
	if !pi.IsPinned(projectPath) {
		t.Fatalf("IsPinned(%q) = false, want true from slash-variant pref", projectPath)
	}

	pi.SetHidden(slashPath, true)
	if !pi.IsHidden(projectPath) {
		t.Fatalf("IsHidden(%q) = false, want true from slash-variant pref", projectPath)
	}
	if got := pi.ListRecent(10); len(got) != 0 {
		t.Fatalf("ListRecent after slash-variant hide = %+v, want hidden task omitted", got)
	}
}

func TestProjectIndex_TaskLLMPinSurvivesCleanupAndSlashVariants(t *testing.T) {
	pi := NewProjectIndex()
	projectPath := "D:\\workprj\\llm-pin-task"
	slashPath := "D:/workprj/llm-pin-task"

	pi.SetTaskLLM(slashPath, "local", "custom:model")
	if id, model := pi.TaskLLM(projectPath); id != "local" || model != "custom:model" {
		t.Fatalf("TaskLLM(%q) = %q %q", projectPath, id, model)
	}
	pi.SetCustomName(projectPath, "")
	if id, model := pi.TaskLLM(slashPath); id != "local" || model != "custom:model" {
		t.Fatalf("clearing the name dropped the pin: %q %q", id, model)
	}

	pi.SetTaskLLM(projectPath, "local", "")
	if id, model := pi.TaskLLM(projectPath); id != "" || model != "" {
		t.Fatalf("one-sided pin = %q %q, want cleared", id, model)
	}
	if pi.CustomName(projectPath) != "" {
		t.Fatalf("cleared pin left a pref name %q", pi.CustomName(projectPath))
	}

	tempDir := t.TempDir()
	prefsPath := filepath.Join(tempDir, "task_prefs.json")
	if err := os.WriteFile(prefsPath, []byte(`{
  "prefs": {
    "D:/workprj/llm-pin-task": { "llmProviderId": "prov-a", "llmModel": "model-a" },
    "D:\\workprj\\llm-pin-task": { "name": "Kept" }
  }
}`), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	loaded := NewProjectIndex(tempDir)
	t.Cleanup(func() { _ = loaded.Close() })
	if id, model := loaded.TaskLLM(projectPath); id != "prov-a" || model != "model-a" {
		t.Fatalf("merged pin = %q %q", id, model)
	}
	if loaded.CustomName(slashPath) != "Kept" {
		t.Fatalf("merged name = %q", loaded.CustomName(slashPath))
	}
}

func TestProjectIndex_CodingPinKeptSeparate(t *testing.T) {
	pi := NewProjectIndex()
	projectPath := "D:\\workprj\\coding-pin-task"
	slashPath := "D:/workprj/coding-pin-task"

	pi.SetTaskCodingLLM(slashPath, "local", "only-coder")
	if id, model := pi.TaskLLM(projectPath); id != "" || model != "" {
		t.Fatalf("coding pin filled review %q %q", id, model)
	}
	if id, model := pi.TaskCodingLLM(projectPath); id != "local" || model != "only-coder" {
		t.Fatalf("TaskCodingLLM(%q) = %q %q", projectPath, id, model)
	}
	pi.SetCustomName(projectPath, "")
	if id, model := pi.TaskCodingLLM(slashPath); id != "local" || model != "only-coder" {
		t.Fatalf("clearing the name dropped the coding pin: %q %q", id, model)
	}
	pi.SetTaskLLM(projectPath, "local", "review-model")
	if id, model := pi.TaskCodingLLM(projectPath); id != "local" || model != "only-coder" {
		t.Fatalf("review pin replaced coding %q %q", id, model)
	}
	pi.SetTaskCodingLLM(projectPath, "", "only-coder")
	if id, model := pi.TaskCodingLLM(projectPath); id != "" || model != "" {
		t.Fatalf("one-sided coding pin = %q %q", id, model)
	}
	if id, model := pi.TaskLLM(projectPath); id != "local" || model != "review-model" {
		t.Fatalf("clearing coding dropped review %q %q", id, model)
	}

	tempDir := t.TempDir()
	prefsPath := filepath.Join(tempDir, "task_prefs.json")
	// version 1 = the file already passed the v0→v1 coding-as-base migration,
	// so a review-only entry keeps the coding slot empty (it falls back to the
	// assigned coding model). A v0 file (no version) would have its review pin
	// materialized into the coding slot by the migration — that is a different
	// case, covered by the migration's own tests.
	if err := os.WriteFile(prefsPath, []byte(`{
  "version": 1,
  "prefs": {
    "D:/workprj/coding-pin-task": { "llmProviderId": "prov-a", "llmModel": "model-a" }
  }
}`), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	loaded := NewProjectIndex(tempDir)
	t.Cleanup(func() { _ = loaded.Close() })
	if id, model := loaded.TaskLLM(projectPath); id != "prov-a" || model != "model-a" {
		t.Fatalf("legacy pin = %q %q", id, model)
	}
	if id, model := loaded.TaskCodingLLM(slashPath); id != "" || model != "" {
		t.Fatalf("v1 review-only json filled coding %q %q", id, model)
	}
}

func TestProjectIndex_LoadPrefsNormalizesSlashVariants(t *testing.T) {
	tempDir := t.TempDir()
	prefsPath := filepath.Join(tempDir, "task_prefs.json")
	if err := os.WriteFile(prefsPath, []byte(`{
  "prefs": {
    "D:/workprj/persisted-pref-task": { "name": "Persisted Slash Name", "hidden": true }
  }
}`), 0o644); err != nil {
		t.Fatalf("WriteFile(task_prefs.json): %v", err)
	}
	projectPath := "D:\\workprj\\persisted-pref-task"
	pi := NewProjectIndex(tempDir)
	t.Cleanup(func() { _ = pi.Close() })
	pi.IndexEntry(&Entry{
		ID:         "persisted-pref-output",
		Title:      "Persisted Pref Task",
		Content:    "Task: persisted prefs\nResult: Loaded prefs across path slash styles",
		Category:   CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", projectPath},
		UpdatedAt:  time.Now(),
	})

	if got := pi.CustomName(projectPath); got != "Persisted Slash Name" {
		t.Fatalf("CustomName(%q) = %q, want persisted slash-variant custom name", projectPath, got)
	}
	if !pi.IsHidden(projectPath) {
		t.Fatalf("IsHidden(%q) = false, want true from persisted slash-variant pref", projectPath)
	}
	if got := pi.ListRecent(10); len(got) != 0 {
		t.Fatalf("ListRecent after loading slash-variant hidden pref = %+v, want hidden task omitted", got)
	}
}

func TestProjectIndex_PathlessOutputArtifactIgnored(t *testing.T) {
	pi := NewProjectIndex()
	pi.IndexEntry(&Entry{
		ID:         "pathless",
		Title:      "Generated Report",
		Content:    "Result: Generated report",
		Category:   CategoryTaskArtifact,
		SourceType: "workflow_output",
		UpdatedAt:  time.Now(),
	})
	if pi.Count() != 0 {
		t.Fatalf("pathless output should not create project, count=%d", pi.Count())
	}
}

func TestProjectIndex_IncrementalUpdate(t *testing.T) {
	pi := NewProjectIndex()

	// Start with one entry.
	e1 := Entry{
		ID: "e1", Content: "# My Project\nInitial setup.", Category: CategoryProjectKnowledge,
		Tags: []string{"myproj"}, SourceURL: "D:\\dev\\myproj\\readme.md", UpdatedAt: time.Now(),
	}
	pi.IndexEntry(&e1)

	if pi.Count() != 1 {
		t.Fatalf("expected 1 project, got %d", pi.Count())
	}

	// Add another entry to the same project.
	e2 := Entry{
		ID: "e2", Content: "Added authentication module.", Category: CategoryProjectKnowledge,
		Tags: []string{"auth"}, SourceURL: "D:\\dev\\myproj\\auth.md", UpdatedAt: time.Now().Add(time.Hour),
	}
	pi.IndexEntry(&e2)

	if pi.Count() != 1 {
		t.Fatalf("expected still 1 project, got %d", pi.Count())
	}

	rec := pi.Get("D:\\dev\\myproj")
	if rec == nil {
		t.Fatal("expected project to exist")
	}
	if rec.EntryCount != 2 {
		t.Errorf("expected 2 entries, got %d", rec.EntryCount)
	}
}

func TestProjectIndex_DormantEntriesIgnored(t *testing.T) {
	pi := NewProjectIndex()

	e := Entry{
		ID: "e1", Content: "Old project.", Category: CategoryProjectKnowledge,
		SourceURL: "D:\\old\\proj\\readme.md", UpdatedAt: time.Now(),
		Status: StatusDormant,
	}
	pi.IndexEntry(&e)

	if pi.Count() != 0 {
		t.Errorf("expected dormant entries to be ignored, got %d projects", pi.Count())
	}
}

func TestProjectIndex_ReindexSameEntryNoDuplicateCount(t *testing.T) {
	pi := NewProjectIndex()

	e := Entry{
		ID: "e1", Content: "# My Project\nSome content.", Category: CategoryProjectKnowledge,
		Tags: []string{"myproj"}, SourceURL: "D:\\dev\\myproj\\readme.md", UpdatedAt: time.Now(),
	}

	// Index the same entry three times (simulates hash dedup + substring dedup
	// paths calling IndexEntry after tag merge).
	pi.IndexEntry(&e)
	pi.IndexEntry(&e)
	pi.IndexEntry(&e)

	rec := pi.Get("D:\\dev\\myproj")
	if rec == nil {
		t.Fatal("expected project to exist")
	}
	if rec.EntryCount != 1 {
		t.Errorf("expected EntryCount=1 after re-indexing same entry, got %d", rec.EntryCount)
	}
}

func TestInferProjectPath(t *testing.T) {
	tests := []struct {
		name     string
		entry    Entry
		expected string
	}{
		{
			name:     "Windows file path in SourceURL",
			entry:    Entry{SourceURL: "D:\\workprj\\snake\\requirements.md"},
			expected: "D:\\workprj\\snake",
		},
		{
			name:     "Unix file path in SourceURL",
			entry:    Entry{SourceURL: "/home/user/projects/app/design.md"},
			expected: "/home/user/projects/app",
		},
		{
			name:     "Directory path in tags",
			entry:    Entry{Tags: []string{"D:\\workprj\\myapp"}},
			expected: "D:\\workprj\\myapp",
		},
		{
			name:     "memory_refs SourceURL prefers project tag",
			entry:    Entry{SourceURL: "/home/user/.maclaw/memory_refs/workflow_output/u/2026-05/out.md", Tags: []string{"/home/user/project"}},
			expected: "/home/user/project",
		},
		{
			name:     "No path info",
			entry:    Entry{Tags: []string{"snake", "game"}},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := inferProjectPath(&tt.entry)
			if got != tt.expected {
				t.Errorf("inferProjectPath() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestProjectIndex_DurableTaskRecordSurvivesMissingOutput(t *testing.T) {
	pi := NewProjectIndex()
	taskPath := `D:\work\tasks\no-output-task`
	plainPath := `D:\work\plain-no-output`

	// A task-management row whose only indexed entry is a non-output ref (the
	// durable artifact entry was lost to eviction/supersession) must stay
	// listed; a non-task record in the same state stays hidden.
	pi.Rebuild([]Entry{
		{
			ID:         "trim-task",
			Content:    "trimmed conversation ref",
			Category:   CategoryTaskArtifact,
			SourceType: "conversation_trim_ref",
			Tags:       []string{"task_management", taskPath},
			UpdatedAt:  time.Now(),
		},
		{
			ID:         "trim-plain",
			Content:    "trimmed conversation ref",
			Category:   CategoryTaskArtifact,
			SourceType: "conversation_trim_ref",
			Tags:       []string{plainPath},
			UpdatedAt:  time.Now(),
		},
	})

	rec := pi.Get(taskPath)
	if rec == nil {
		t.Fatal("task record missing")
	}
	if rec.HasOutput {
		t.Fatal("expected HasOutput=false for ref-only task record")
	}

	if got := pi.ListRecentMatching(10, nil); len(got) != 1 || got[0].ProjectPath != normalizeProjectPath(toForwardSlash(taskPath)) {
		t.Fatalf("ListRecentMatching should keep the durable task row only, got %#v", got)
	}
	if got := pi.ListAllMatching(nil); len(got) != 1 {
		t.Fatalf("ListAllMatching should keep the durable task row only, got %#v", got)
	}
	if got := pi.SearchMatching("no-output-task", 10, nil); len(got) != 1 {
		t.Fatalf("SearchMatching should find the durable task row, got %#v", got)
	}
}

func TestNormalizeProjectPathUppercasesDriveLetter(t *testing.T) {
	t.Parallel()
	lower := normalizeProjectPath("d:/workprj/aicoder/tasks/x")
	upper := normalizeProjectPath("D:/workprj/aicoder/tasks/x")
	if lower != upper {
		t.Fatalf("drive letter casing must not change the key: %q vs %q", lower, upper)
	}
	if upper != `D:\workprj\aicoder\tasks\x` {
		t.Fatalf("normalizeProjectPath = %q, want backslash form with uppercase drive", upper)
	}
	if got := normalizeProjectPath("/home/me/proj"); got != "/home/me/proj" {
		t.Fatalf("posix path must pass through unchanged, got %q", got)
	}
}

// TestTaskPrefsMigrationMaterializesLegacyFollow pins the v0→v1 migration:
// a v0 file (review pin, empty coding slot, no version) meant both roles ran
// the review pair. Coding-as-base reads an empty coding slot as the
// assignment coding model, which can differ — so the migration materializes
// the follow into an explicit coding pin and marks the file v1.
func TestTaskPrefsMigrationMaterializesLegacyFollow(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "task_prefs.json")
	v0 := `{"prefs":{"/home/work/tasks/legacy":{"name":"legacy","llmProviderId":"local","llmModel":"pinned-model"}}}`
	if err := os.WriteFile(prefsPath, []byte(v0), 0o644); err != nil {
		t.Fatal(err)
	}
	pi := NewProjectIndex(dir)
	t.Cleanup(func() { _ = pi.Close() })
	if id, model := pi.TaskLLM("/home/work/tasks/legacy"); id != "local" || model != "pinned-model" {
		t.Fatalf("review pin = %q %q", id, model)
	}
	cid, cmodel := pi.TaskCodingLLM("/home/work/tasks/legacy")
	if cid != "local" || cmodel != "pinned-model" {
		t.Fatalf("legacy follow not materialized: %q %q", cid, cmodel)
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("legacy task_prefs.json should be renamed after SQLite migration, err=%v", err)
	}
	if _, err := os.Stat(prefsPath + ".migrated"); err != nil {
		t.Fatalf("expected task_prefs.json.migrated backup: %v", err)
	}
	// A second load is a no-op: the materialized coding pin survives in SQLite.
	pi2 := NewProjectIndex(dir)
	t.Cleanup(func() { _ = pi2.Close() })
	if cid, cmodel := pi2.TaskCodingLLM("/home/work/tasks/legacy"); cid != "local" || cmodel != "pinned-model" {
		t.Fatalf("reloaded coding pin = %q %q", cid, cmodel)
	}
}
