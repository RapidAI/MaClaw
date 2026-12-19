package guiapp

import (
	"fmt"
	"testing"
	"time"
)

func TestAgentActivityStorePrunesExpiredAndCapsEntries(t *testing.T) {
	store := NewAgentActivityStore()
	now := time.Now()
	staleKey := agentActivityKey("gui", "stale-owner")
	store.items[staleKey] = &AgentActivity{
		Source:    "gui",
		OwnerID:   "stale-owner",
		UpdatedAt: now.Add(-agentActivityTTL - time.Minute),
	}
	store.Update(&AgentActivity{Source: "gui", OwnerID: "fresh-owner", Task: "fresh task"})
	if _, ok := store.items[staleKey]; ok {
		t.Fatal("expired activity entry survived the next update")
	}
	freshKey := agentActivityKey("gui", "fresh-owner")
	if activity := store.items[freshKey]; activity == nil || activity.Task != "fresh task" {
		t.Fatalf("fresh activity = %#v, want kept", activity)
	}

	for i := 0; i < agentActivityMaxEntries+16; i++ {
		store.Update(&AgentActivity{Source: "im", OwnerID: fmt.Sprintf("owner-%d", i)})
	}
	if len(store.items) > agentActivityMaxEntries {
		t.Fatalf("activity store grew to %d entries, cap is %d", len(store.items), agentActivityMaxEntries)
	}
	if len(store.items) != agentActivityMaxEntries {
		t.Fatalf("activity store = %d entries, want cap %d", len(store.items), agentActivityMaxEntries)
	}
	newestKey := agentActivityKey("im", fmt.Sprintf("owner-%d", agentActivityMaxEntries+15))
	if _, ok := store.items[newestKey]; !ok {
		t.Fatal("most recently updated activity entry was evicted")
	}
	oldestKey := agentActivityKey("im", "owner-0")
	if _, ok := store.items[oldestKey]; ok {
		t.Fatal("oldest activity entry was not evicted by the cap")
	}
}

func TestFileCompanionShareFiguresLedgerIsBounded(t *testing.T) {
	fileCompanionShareFigures.mu.Lock()
	savedLoaded := fileCompanionShareFigures.loaded
	savedByToken := fileCompanionShareFigures.byToken
	savedUnsupported := fileCompanionShareFigures.unsupported
	fileCompanionShareFigures.loaded = true
	fileCompanionShareFigures.byToken = map[string]map[string]string{}
	fileCompanionShareFigures.unsupported = nil
	fileCompanionShareFigures.mu.Unlock()
	t.Cleanup(func() {
		fileCompanionShareFigures.mu.Lock()
		fileCompanionShareFigures.loaded = savedLoaded
		fileCompanionShareFigures.byToken = savedByToken
		fileCompanionShareFigures.unsupported = savedUnsupported
		fileCompanionShareFigures.mu.Unlock()
	})

	app := &App{testHomeDir: t.TempDir(), configCacheValid: true}

	tokenFor := func(i int) string { return fmt.Sprintf("cd_%032x", i) }
	for i := 0; i < fileCompanionShareFiguresMaxTokens+8; i++ {
		app.noteFileCompanionShareFigureUploaded(tokenFor(i), "fig.png", "sha")
	}
	fileCompanionShareFigures.mu.Lock()
	tokenCount := len(fileCompanionShareFigures.byToken)
	fileCompanionShareFigures.mu.Unlock()
	if tokenCount > fileCompanionShareFiguresMaxTokens || tokenCount != fileCompanionShareFiguresMaxTokens {
		t.Fatalf("share figure ledger holds %d tokens, want cap %d", tokenCount, fileCompanionShareFiguresMaxTokens)
	}
	newestToken := tokenFor(fileCompanionShareFiguresMaxTokens + 7)
	if got := app.fileCompanionShareFigureUploaded(newestToken, "fig.png"); got != "sha" {
		t.Fatalf("newest share ledger entry = %q, want sha", got)
	}

	// Start the per-token figure map from this token alone so the count below
	// is not offset by the placeholder entry inserted with the token cap check.
	fileCompanionShareFigures.mu.Lock()
	fileCompanionShareFigures.byToken = map[string]map[string]string{newestToken: {}}
	fileCompanionShareFigures.mu.Unlock()
	for i := 0; i < fileCompanionShareFiguresMaxNamesPerToken+8; i++ {
		app.noteFileCompanionShareFigureUploaded(newestToken, fmt.Sprintf("fig-%d.png", i), "sha")
	}
	fileCompanionShareFigures.mu.Lock()
	nameCount := len(fileCompanionShareFigures.byToken[newestToken])
	fileCompanionShareFigures.mu.Unlock()
	if nameCount > fileCompanionShareFiguresMaxNamesPerToken || nameCount != fileCompanionShareFiguresMaxNamesPerToken {
		t.Fatalf("share ledger token holds %d figure names, want cap %d", nameCount, fileCompanionShareFiguresMaxNamesPerToken)
	}
	newestName := fmt.Sprintf("fig-%d.png", fileCompanionShareFiguresMaxNamesPerToken+7)
	if got := app.fileCompanionShareFigureUploaded(newestToken, newestName); got != "sha" {
		t.Fatalf("newest figure ledger entry = %q, want sha", got)
	}
	presentNames := 0
	fileCompanionShareFigures.mu.Lock()
	for i := 0; i < fileCompanionShareFiguresMaxNamesPerToken+8; i++ {
		if _, ok := fileCompanionShareFigures.byToken[newestToken][fmt.Sprintf("fig-%d.png", i)]; ok {
			presentNames++
		}
	}
	fileCompanionShareFigures.mu.Unlock()
	if presentNames != fileCompanionShareFiguresMaxNamesPerToken {
		t.Fatalf("share ledger token kept %d inserted figure names, want %d", presentNames, fileCompanionShareFiguresMaxNamesPerToken)
	}

	for i := 0; i < fileCompanionShareFiguresMaxUnsupported+8; i++ {
		app.noteFileCompanionShareFiguresUnsupported(tokenFor(i))
	}
	fileCompanionShareFigures.mu.Lock()
	unsupportedCount := len(fileCompanionShareFigures.unsupported)
	fileCompanionShareFigures.mu.Unlock()
	if unsupportedCount > fileCompanionShareFiguresMaxUnsupported || unsupportedCount != fileCompanionShareFiguresMaxUnsupported {
		t.Fatalf("unsupported share map holds %d tokens, want cap %d", unsupportedCount, fileCompanionShareFiguresMaxUnsupported)
	}
	newestUnsupported := tokenFor(fileCompanionShareFiguresMaxUnsupported + 7)
	if !app.fileCompanionShareFiguresUnsupported(newestUnsupported) {
		t.Fatal("newest unsupported share marker was evicted")
	}
	keptUnsupported := 0
	fileCompanionShareFigures.mu.Lock()
	for i := 0; i < fileCompanionShareFiguresMaxUnsupported+8; i++ {
		if fileCompanionShareFigures.unsupported[tokenFor(i)] {
			keptUnsupported++
		}
	}
	fileCompanionShareFigures.mu.Unlock()
	if keptUnsupported != fileCompanionShareFiguresMaxUnsupported {
		t.Fatalf("unsupported share map kept %d inserted markers, want %d", keptUnsupported, fileCompanionShareFiguresMaxUnsupported)
	}
}
