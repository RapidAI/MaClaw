package memory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestMemoryProfileModeOffBlocksConsolidationWriteAndRead(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)

	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "memory.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Stop()

	book := NewLayerBook(user.DesktopOwnerID)
	book.SetRoot(dir)
	if res := book.Write(WriteRequest{Layer: LayerProfile, Content: "prefers concise Go answers"}); res.Error != "" {
		t.Fatalf("Write LayerProfile in on mode failed: %+v", res)
	}
	if err := store.Save(Entry{
		Content:  "prefers concise Go answers",
		Category: CategoryProfile,
		OwnerID:  user.DesktopOwnerID,
	}); err != nil {
		t.Fatalf("store.Save CategoryProfile: %v", err)
	}
	if err := store.Save(Entry{
		Content:  "project uses SQLite",
		Category: CategoryProjectKnowledge,
		OwnerID:  user.DesktopOwnerID,
	}); err != nil {
		t.Fatalf("store.Save CategoryProjectKnowledge: %v", err)
	}

	// Switch to off: LayerProfile read/excerpt/search/EndTurn are blocked,
	// Store recall omits CategoryProfile, and ProfileConsolidator becomes a no-op.
	_ = book.Excerpt() // warm cached excerpt while mode=on
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOff)
	if body := book.Render(); strings.Contains(body, "prefers concise Go answers") {
		t.Fatalf("LayerBook.Render leaked profile under mode=off: %q", body)
	}
	if ex := book.Excerpt(); strings.Contains(ex, "prefers concise Go answers") {
		t.Fatalf("LayerBook.Excerpt leaked cached profile under mode=off: %q", ex)
	}
	if texts := book.ProfileTexts(); len(texts) != 0 {
		t.Fatalf("LayerBook.ProfileTexts leaked under mode=off: %v", texts)
	}
	if hits := book.Search("concise", LayerProfile); strings.Contains(hits, "prefers concise Go answers") {
		t.Fatalf("LayerBook.Search leaked profile under mode=off: %q", hits)
	}
	if res := book.Write(WriteRequest{Layer: LayerProfile, Content: "should be blocked"}); res.Error != ProfileOffError {
		t.Fatalf("LayerBook.Write(LayerProfile) under mode=off = %+v, want Error=%q", res, ProfileOffError)
	}
	book.EndTurn(TurnInput{ID: "turn-off-1", UserLines: []string{"endturn should not write profile"}})
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)
	if body := book.Render(); strings.Contains(body, "endturn should not write profile") {
		t.Fatalf("EndTurn wrote LayerProfile while mode=off: %q", body)
	}
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOff)
	if recalled := store.RecallDynamicForTool("concise", CategoryProfile, "", user.DesktopOwnerID); len(recalled) != 0 {
		t.Fatalf("Store recall leaked CategoryProfile under mode=off: %+v", recalled)
	}
	consolidator := NewProfileConsolidator(store, nil, nil)
	if err := store.Save(Entry{
		Content:  "extra fact under off",
		Category: CategoryUserFact,
		OwnerID:  user.DesktopOwnerID,
	}); err != nil {
		t.Fatalf("store.Save fact: %v", err)
	}
	consolidator.ConsolidateForOwner(context.Background(), user.DesktopOwnerID)
	if got := len(store.List(CategoryProfile, "")); got != 1 {
		t.Fatalf("ProfileConsolidator wrote CategoryProfile under mode=off: count=%d", got)
	}
}

func TestMemoryClearProfileEntriesAndLayerBook(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)

	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "memory.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Stop()

	if err := store.Save(Entry{
		Content:   "desktop profile line",
		Category:  CategoryProfile,
		OwnerID:   user.DesktopOwnerID,
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("save desktop profile: %v", err)
	}
	if err := store.Save(Entry{
		Content:   "legacy empty-owner profile line",
		Category:  CategoryProfile,
		OwnerID:   "",
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("save legacy profile: %v", err)
	}
	if err := store.Save(Entry{
		Content:   "other owner profile line",
		Category:  CategoryProfile,
		OwnerID:   "bot-other",
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("save other owner profile: %v", err)
	}
	if err := store.Save(Entry{
		Content:   "keep project knowledge",
		Category:  CategoryProjectKnowledge,
		OwnerID:   user.DesktopOwnerID,
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("save project knowledge: %v", err)
	}

	book := NewLayerBook(user.DesktopOwnerID)
	book.SetRoot(dir)
	if res := book.Write(WriteRequest{Layer: LayerProfile, Content: "warm profile line"}); res.Error != "" {
		t.Fatalf("book.Write: %+v", res)
	}
	profileMD := filepath.Join(dir, "memory", "profile.md")
	if _, err := os.Stat(profileMD); err != nil {
		t.Fatalf("expected profile.md to exist: %v", err)
	}

	helper := book.Helper("sub-1")
	if ex := helper.Excerpt(); !strings.Contains(ex, "warm profile line") {
		t.Fatalf("expected helper excerpt to see warm profile before clear, got %q", ex)
	}

	book.ClearProfile()
	if _, err := os.Stat(profileMD); !os.IsNotExist(err) {
		t.Fatalf("expected profile.md to be removed, stat err = %v", err)
	}
	if body := book.Render(); strings.Contains(body, "warm profile line") {
		t.Fatalf("LayerBook still contains cleared profile line: %q", body)
	}
	if ex := helper.Excerpt(); strings.Contains(ex, "warm profile line") {
		t.Fatalf("helper Excerpt still contains cleared parent profile line: %q", ex)
	}

	removed, err := store.ClearProfileEntries(user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("ClearProfileEntries: %v", err)
	}
	if removed != 2 {
		t.Fatalf("ClearProfileEntries removed = %d, want 2", removed)
	}
	// Other owner's profile and desktop project knowledge must remain untouched.
	if got := len(store.List(CategoryProfile, "")); got != 1 {
		t.Fatalf("remaining CategoryProfile count = %d, want 1 (other owner)", got)
	}
	if got := len(store.List(CategoryProjectKnowledge, "")); got != 1 {
		t.Fatalf("remaining CategoryProjectKnowledge count = %d, want 1", got)
	}
}
