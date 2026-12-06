package guiapp

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func newDesktopBotLocalStoreTestApp(t *testing.T) *App {
	t.Helper()
	return &App{testHomeDir: t.TempDir()}
}

func decodeDesktopBotLocalStore(t *testing.T, raw string) desktopBotLocalStoreFile {
	t.Helper()
	var file desktopBotLocalStoreFile
	if err := json.Unmarshal([]byte(raw), &file); err != nil {
		t.Fatalf("decode store snapshot: %v", err)
	}
	return file
}

func TestDesktopBotLocalStoreRoundTrip(t *testing.T) {
	app := newDesktopBotLocalStoreTestApp(t)

	payload := `{
		"transcripts": [{"user_id": "u_1", "bot_id": "bot_a", "messages": [{"id": "m1", "role": "assistant", "content": "答一"}]}],
		"seen": [{"user_id": "u_1", "bot_id": "bot_a", "ids": ["m1", "m2"]}],
		"cleared": [{"user_id": "u_1", "bot_id": "bot_b", "before": 42}]
	}`
	if err := app.SaveDesktopBotLocalStore(payload); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := app.LoadDesktopBotLocalStore("", "", "")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	file := decodeDesktopBotLocalStore(t, raw)
	if len(file.Transcripts) != 1 || file.Transcripts[0].UserID != "u_1" || file.Transcripts[0].BotID != "bot_a" || len(file.Transcripts[0].Messages) != 1 {
		t.Fatalf("transcript row mismatch: %+v", file.Transcripts)
	}
	if len(file.Seen) != 1 || len(file.Seen[0].IDs) != 2 || file.Seen[0].IDs[1] != "m2" {
		t.Fatalf("seen row mismatch: %+v", file.Seen)
	}
	if len(file.Cleared) != 1 || file.Cleared[0].Before != 42 {
		t.Fatalf("cleared row mismatch: %+v", file.Cleared)
	}
}

func TestDesktopBotLocalStoreUpsertReplacesRow(t *testing.T) {
	app := newDesktopBotLocalStoreTestApp(t)
	if err := app.SaveDesktopBotLocalStore(`{"seen": [{"user_id": "u", "bot_id": "bot_a", "ids": ["m1"]}]}`); err != nil {
		t.Fatalf("save 1: %v", err)
	}
	// The latest push is the authority: a shorter list replaces a longer one.
	if err := app.SaveDesktopBotLocalStore(`{"seen": [{"user_id": "u", "bot_id": "bot_a", "ids": []}]}`); err != nil {
		t.Fatalf("save 2: %v", err)
	}
	raw, err := app.LoadDesktopBotLocalStore("", "", "")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	file := decodeDesktopBotLocalStore(t, raw)
	if len(file.Seen) != 1 || len(file.Seen[0].IDs) != 0 {
		t.Fatalf("expected the replaced empty list, got %+v", file.Seen)
	}
}

func TestDesktopBotLocalStoreLegacyImportFillsOnlyAbsentRows(t *testing.T) {
	app := newDesktopBotLocalStoreTestApp(t)
	// A row pushed before the import is the authority; the legacy document
	// must not clobber it.
	if err := app.SaveDesktopBotLocalStore(`{"seen": [{"user_id": "u", "bot_id": "bot_a", "ids": ["pushed"]}]}`); err != nil {
		t.Fatalf("save: %v", err)
	}
	legacyTranscripts := `{"u": {"bot_b": [{"id": "m9", "role": "assistant", "content": "旧回复"}]}}`
	legacySeen := `{"seen": {"u": {"bot_a": ["legacy-never-wins"], "bot_b": ["m9"]}}}`
	legacyCleared := `{"u": {"bot_b": 7}}`
	raw, err := app.LoadDesktopBotLocalStore(legacyTranscripts, legacySeen, legacyCleared)
	if err != nil {
		t.Fatalf("load with legacy: %v", err)
	}
	file := decodeDesktopBotLocalStore(t, raw)
	var seenA []string
	for _, row := range file.Seen {
		if row.BotID == "bot_a" {
			seenA = row.IDs
		}
	}
	if len(seenA) != 1 || seenA[0] != "pushed" {
		t.Fatalf("legacy import clobbered a stored row: %+v", file.Seen)
	}
	foundTranscript := false
	var cleared int64
	for _, row := range file.Transcripts {
		if row.BotID == "bot_b" && len(row.Messages) == 1 {
			foundTranscript = true
		}
	}
	for _, row := range file.Cleared {
		if row.BotID == "bot_b" {
			cleared = row.Before
		}
	}
	if !foundTranscript || cleared != 7 {
		t.Fatalf("legacy rows missing: transcripts %+v cleared %+v", file.Transcripts, file.Cleared)
	}

	// A second call with a DIFFERENT legacy document changes nothing: the
	// imported rows are already stored.
	raw2, err := app.LoadDesktopBotLocalStore(`{"u": {"bot_b": [{"id": "other", "role": "assistant", "content": "另一份"}]}}`, "", "")
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	file2 := decodeDesktopBotLocalStore(t, raw2)
	for _, row := range file2.Transcripts {
		if row.BotID == "bot_b" && len(row.Messages) != 1 {
			t.Fatalf("second import replaced a stored row: %+v", row)
		}
	}
}

func TestDesktopBotLocalStoreRejectsBadRowsAndKeepsGoodOnes(t *testing.T) {
	app := newDesktopBotLocalStoreTestApp(t)
	payload := `{
		"transcripts": [
			{"user_id": "u", "bot_id": " ", "messages": [{"id": "x"}]},
			{"user_id": "u", "bot_id": "bot_ok", "messages": [{"id": "m1", "role": "assistant", "content": "好的"}]}
		],
		"cleared": [{"user_id": "u", "bot_id": "", "before": 5}]
	}`
	if err := app.SaveDesktopBotLocalStore(payload); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := app.LoadDesktopBotLocalStore("", "", "")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	file := decodeDesktopBotLocalStore(t, raw)
	if len(file.Transcripts) != 1 || file.Transcripts[0].BotID != "bot_ok" || len(file.Cleared) != 0 {
		t.Fatalf("bad rows were not skipped: %+v", file)
	}
}

func TestDesktopBotLocalStoreEmptyPayloadIsANoOp(t *testing.T) {
	app := newDesktopBotLocalStoreTestApp(t)
	if err := app.SaveDesktopBotLocalStore(""); err != nil {
		t.Fatalf("empty save: %v", err)
	}
	if _, err := os.Stat(app.desktopBotLocalStoreDBPath()); !os.IsNotExist(err) {
		t.Fatalf("an empty save must not create the database: %v", err)
	}
	raw, err := app.LoadDesktopBotLocalStore("", "", "")
	if err != nil {
		t.Fatalf("load from empty store: %v", err)
	}
	file := decodeDesktopBotLocalStore(t, raw)
	if len(file.Transcripts) != 0 || len(file.Seen) != 0 || len(file.Cleared) != 0 {
		t.Fatalf("empty store returned rows: %+v", file)
	}
}

func TestDesktopBotLocalStorePrunesOldestRowsBeyondTheBound(t *testing.T) {
	app := newDesktopBotLocalStoreTestApp(t)
	// 700 seen rows over saves spaced a few ms apart, so updated_at differs
	// per batch and the prune's newest-window is deterministic.
	for i := 0; i < 7; i++ {
		rows := make([]string, 0, 100)
		for j := 0; j < 100; j++ {
			rows = append(rows, fmt.Sprintf(`{"user_id": "u", "bot_id": "bot_%03d", "ids": ["m%d"]}`, i*100+j, j))
		}
		payload := `{"seen": [` + strings.Join(rows, ",") + `]}`
		if err := app.SaveDesktopBotLocalStore(payload); err != nil {
			t.Fatalf("save batch %d: %v", i, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	raw, err := app.LoadDesktopBotLocalStore("", "", "")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	file := decodeDesktopBotLocalStore(t, raw)
	if len(file.Seen) > maxDesktopBotLocalStoreKeepRows+maxDesktopBotLocalStoreRows {
		t.Fatalf("table not pruned: %d rows", len(file.Seen))
	}
	bots := map[string]bool{}
	for _, row := range file.Seen {
		bots[row.BotID] = true
	}
	// the oldest batch is gone, the newest survives
	if bots["bot_000"] {
		t.Fatalf("oldest row survived the prune")
	}
	if !bots["bot_699"] {
		t.Fatalf("newest row was pruned")
	}
}
