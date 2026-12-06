package guiapp

import (
	"path/filepath"
	"strings"
	"testing"
)

func newTrailTestCallbacks(t *testing.T, searches []CodingSubAgentSearchResult, commands []CodingSubAgentCommandResult, filesRead, filesModified, filesCreated []string) *codingSubAgentCallbacks {
	t.Helper()
	cb := &codingSubAgentCallbacks{}
	cb.searchesRun = searches
	cb.commandsRun = commands
	if len(filesRead) > 0 {
		cb.filesRead = make(map[string]bool, len(filesRead))
		for _, path := range filesRead {
			cb.filesRead[path] = true
		}
	}
	if len(filesModified) > 0 {
		cb.filesModified = make(map[string]bool, len(filesModified))
		for _, path := range filesModified {
			cb.filesModified[path] = true
		}
	}
	if len(filesCreated) > 0 {
		cb.filesCreated = make(map[string]bool, len(filesCreated))
		for _, path := range filesCreated {
			cb.filesCreated[path] = true
		}
	}
	return cb
}

func resetCodingChildTrailsForTest(t *testing.T) {
	t.Helper()
	guiCodingChildTrails.mu.Lock()
	defer guiCodingChildTrails.mu.Unlock()
	guiCodingChildTrails.live = map[string]*codingSubAgentCallbacks{}
	guiCodingChildTrails.done = map[string]codingSessionChildTrail{}
	guiCodingChildTrails.doneOrder = nil
}

func TestCodingChildTrailLiveAndDoneSnapshot(t *testing.T) {
	resetCodingChildTrailsForTest(t)
	cb := newTrailTestCallbacks(t,
		[]CodingSubAgentSearchResult{{Tool: "ripgrep", Query: "locator", Succeeded: true, seq: 1}},
		[]CodingSubAgentCommandResult{{Command: "go test ./...", Succeeded: false, seq: 2}},
		[]string{"guiapp/a.go", "guiapp/b.go"},
		nil, nil,
	)
	registerCodingChildTrail("child-1", cb)

	trail, ok := codingChildTrailFor("child-1")
	if !ok {
		t.Fatal("live trail missing after registration")
	}
	if trail.SearchCount != 1 || trail.CommandCount != 1 || trail.ReadCount != 2 {
		t.Fatalf("unexpected counts: %+v", trail)
	}
	if len(trail.Steps) != 2 || trail.Steps[0].Kind != "search" || trail.Steps[1].Kind != "command" {
		t.Fatalf("steps not merged in execution order: %+v", trail.Steps)
	}
	// The audit getters push stored paths through displayProjectPath, which
	// cleans them into the platform separator.
	if len(trail.FilesRead) != 2 || trail.FilesRead[0] != filepath.FromSlash("guiapp/a.go") {
		t.Fatalf("unexpected files read: %+v", trail.FilesRead)
	}
	if len(trail.FilesModified) != 0 || len(trail.FilesCreated) != 0 {
		t.Fatalf("unexpected write lists: %+v %+v", trail.FilesModified, trail.FilesCreated)
	}

	releaseCodingChildTrail("child-1")
	doneTrail, ok := codingChildTrailFor("child-1")
	if !ok {
		t.Fatal("done snapshot missing after release")
	}
	if doneTrail.SearchCount != 1 || len(doneTrail.Steps) != 2 {
		t.Fatalf("done snapshot diverged from live audit: %+v", doneTrail)
	}

	// A release without a live entry keeps the done snapshot (double release
	// must not wipe the finished child's detail).
	releaseCodingChildTrail("child-1")
	if _, ok := codingChildTrailFor("child-1"); !ok {
		t.Fatal("done snapshot dropped by a second release")
	}
}

func TestCodingChildTrailUnknownChildIsEmpty(t *testing.T) {
	resetCodingChildTrailsForTest(t)
	if _, ok := codingChildTrailFor("never-registered"); ok {
		t.Fatal("unknown child reported a trail")
	}
	releaseCodingChildTrail("never-registered") // must stay a no-op
}

func TestCodingChildTrailSnapshotOrdersBySeqAndCapsSteps(t *testing.T) {
	resetCodingChildTrailsForTest(t)
	searches := make([]CodingSubAgentSearchResult, 0, 15)
	for i := 0; i < 15; i++ {
		searches = append(searches, CodingSubAgentSearchResult{Tool: "ripgrep", Query: "q" + strings.Repeat("x", i+1), Succeeded: true, seq: uint64(i + 1)})
	}
	commands := []CodingSubAgentCommandResult{{Command: "go vet ./...", Succeeded: true, seq: 16}}
	cb := newTrailTestCallbacks(t, searches, commands, nil, nil, nil)

	trail := snapshotCodingChildTrail(cb)
	if trail.SearchCount != 15 || trail.CommandCount != 1 {
		t.Fatalf("counts must reflect totals, got search=%d command=%d", trail.SearchCount, trail.CommandCount)
	}
	if len(trail.Steps) != codingChildTrailStepsMax {
		t.Fatalf("steps not capped to %d: %d", codingChildTrailStepsMax, len(trail.Steps))
	}
	// The cap keeps the LATEST entries: the first kept search is seq 5 (the
	// 5th of 15), followed by the rest and the command at seq 16.
	if trail.Steps[0].Seq != 5 {
		t.Fatalf("cap dropped the wrong side: first kept seq %d", trail.Steps[0].Seq)
	}
	if trail.Steps[len(trail.Steps)-1].Kind != "command" {
		t.Fatalf("command did not stay last by seq: %+v", trail.Steps[len(trail.Steps)-1])
	}
}

func TestCodingChildTrailDoneCapEvictsOldest(t *testing.T) {
	resetCodingChildTrailsForTest(t)
	cb := newTrailTestCallbacks(t, nil, nil, nil, nil, nil)
	for i := 0; i < codingChildTrailDoneCap+6; i++ {
		id := "child-" + string(rune('a'+i%26)) + string(rune('0'+i/26))
		registerCodingChildTrail(id, cb)
		releaseCodingChildTrail(id)
	}
	guiCodingChildTrails.mu.Lock()
	doneLen := len(guiCodingChildTrails.done)
	orderLen := len(guiCodingChildTrails.doneOrder)
	guiCodingChildTrails.mu.Unlock()
	if doneLen != codingChildTrailDoneCap || orderLen != codingChildTrailDoneCap {
		t.Fatalf("done map not capped: done=%d order=%d cap=%d", doneLen, orderLen, codingChildTrailDoneCap)
	}
}

func TestCodingSessionChildrenWithTrailsFoldsAndSkips(t *testing.T) {
	resetCodingChildTrailsForTest(t)
	cb := newTrailTestCallbacks(t,
		[]CodingSubAgentSearchResult{{Tool: "glob", Query: "**/*.go", Succeeded: true, seq: 1}},
		nil, []string{"guiapp/a.go"}, nil, nil,
	)
	registerCodingChildTrail("child-1", cb)
	t.Cleanup(func() { releaseCodingChildTrail("child-1") })

	views := []codingSessionChildView{
		{ChildTaskID: "child-1", Work: "explore", Status: "running"},
		{ChildTaskID: "child-2", Work: "review", Status: "completed", Summary: "3 处建议"},
	}
	folded := codingSessionChildrenWithTrails(views)
	if len(folded) != 2 {
		t.Fatalf("views must be returned in place: %d", len(folded))
	}
	if folded[0].SearchCount != 1 || len(folded[0].Steps) != 1 || len(folded[0].FilesRead) != 1 {
		t.Fatalf("trail not folded into the running child: %+v", folded[0])
	}
	if folded[1].Steps != nil || folded[1].FilesRead != nil || folded[1].Summary != "3 处建议" {
		t.Fatalf("child without trail must keep the summary-only view: %+v", folded[1])
	}
}
