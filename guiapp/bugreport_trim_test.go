package guiapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func withBugReportLimits(t *testing.T, limit, budget int64) {
	t.Helper()
	prevLimit, prevBudget := bugReportArchiveLimitBytes, bugReportTrimBudgetBytes
	bugReportArchiveLimitBytes, bugReportTrimBudgetBytes = limit, budget
	t.Cleanup(func() {
		bugReportArchiveLimitBytes, bugReportTrimBudgetBytes = prevLimit, prevBudget
	})
}

func bugReportTestNoise(n int, seed int64) string {
	rng := rand.New(rand.NewSource(seed))
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = alphabet[rng.Intn(len(alphabet))]
	}
	return string(buf)
}

func bugReportLogLine(ts time.Time, marker, noise string) string {
	return fmt.Sprintf("%s maclaw.go:1: %s %s\n", ts.Format("2006/01/02 15:04:05"), marker, noise)
}

func writeBugReportLogFixture(t *testing.T, base, name string, lines ...string) {
	t.Helper()
	dir := filepath.Join(base, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
}

type bugReportTestEntry struct {
	ts      time.Time
	content string
}

func writeBugReportTrajectoryFixture(t *testing.T, base, name string, start time.Time, entries []bugReportTestEntry) {
	t.Helper()
	rawEntries := make([]map[string]interface{}, 0, len(entries))
	for _, entry := range entries {
		rawEntries = append(rawEntries, map[string]interface{}{
			"timestamp": entry.ts.Format(time.RFC3339Nano),
			"role":      "user",
			"content":   entry.content,
		})
	}
	payload := map[string]interface{}{
		"session_id": name,
		"start_time": start.Format(time.RFC3339Nano),
		"provider":   "test",
		"model":      "test",
		"protocol":   "openai",
		"user_id":    "test-user",
		"platform":   "test",
		"entries":    rawEntries,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "trajectories")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBugReportParseLogRecordsKeepsContinuationLinesWithRecord(t *testing.T) {
	data := []byte("preamble line\n" +
		"2026/12/18 10:00:00 old.go:1: OLD\n" +
		"continuation.Old\n" +
		"2026/12/18 10:05:00 new.go:2: NEW\n" +
		"continuation without timestamp\n")
	records := bugReportParseLogRecords(data)
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	if records[0].start != 0 {
		t.Fatalf("first record start = %d, want 0 (preamble belongs to first record)", records[0].start)
	}
	first := string(data[records[0].start:records[0].end])
	if !strings.Contains(first, "preamble line") || !strings.Contains(first, "OLD") || !strings.Contains(first, "continuation.Old") {
		t.Fatalf("first record = %q", first)
	}
	if strings.Contains(first, "NEW") || strings.Contains(first, "continuation without timestamp") {
		t.Fatalf("first record swallowed the second record: %q", first)
	}
	newStart := bytes.Index(data, []byte("2026/12/18 10:05:00"))
	if records[1].start != int64(newStart) {
		t.Fatalf("second record start = %d, want %d", records[1].start, newStart)
	}
	second := string(data[records[1].start:records[1].end])
	if !strings.Contains(second, "NEW") || !strings.Contains(second, "continuation without timestamp") {
		t.Fatalf("second record = %q", second)
	}
	cutoff := time.Date(2026, 12, 18, 10, 2, 0, 0, time.Local)
	if !records[0].ts.Before(cutoff) || records[1].ts.Before(cutoff) {
		t.Fatalf("record times = %v, %v; cutoff = %v", records[0].ts, records[1].ts, cutoff)
	}
}

func TestAnalyzeBugReportDiagnosticsUsesModTimeForUntimedLog(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "program.log")
	if err := os.WriteFile(path, []byte("plain tool output without timestamp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 12, 17, 9, 30, 0, 0, time.Local)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	files, units, err := analyzeBugReportDiagnostics(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || len(units) != 1 {
		t.Fatalf("files=%d units=%d, want 1/1", len(files), len(units))
	}
	if units[0].kind != bugReportUnitWholeFile {
		t.Fatalf("kind = %v, want whole file", units[0].kind)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !units[0].ts.Equal(info.ModTime()) {
		t.Fatalf("untimed unit ts = %v, want mtime %v", units[0].ts, info.ModTime())
	}
}

func TestBugReportTrimDropsOlderLogsAndTrajectoriesAtSameCutoff(t *testing.T) {
	withBugReportLimits(t, 64<<10, 44<<10)
	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	base := app.getMaclawBaseDir()
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local)
	t2 := t0.Add(2 * time.Minute)
	t3 := t0.Add(3 * time.Minute)
	writeBugReportLogFixture(t, base, "maclaw.log",
		bugReportLogLine(t0, "OLD_LOG_MARKER", bugReportTestNoise(80<<10, 1)),
		bugReportLogLine(t2, "KEEP_LOG_MARKER", bugReportTestNoise(12<<10, 2)),
		bugReportLogLine(t3, "NEW_LOG_MARKER", bugReportTestNoise(8<<10, 3)),
	)
	writeBugReportTrajectoryFixture(t, base, "old.json", t0, []bugReportTestEntry{
		{ts: t0, content: "OLD_TRAJ_MARKER " + bugReportTestNoise(60<<10, 4)},
	})
	writeBugReportTrajectoryFixture(t, base, "recent.json", t0, []bugReportTestEntry{
		{ts: t0, content: "OLD_TRAJ_ENTRY_MARKER " + bugReportTestNoise(120<<10, 5)},
		{ts: t2, content: "KEEP_TRAJ_MARKER " + bugReportTestNoise(6<<10, 6)},
		{ts: t3, content: "NEW_TRAJ_MARKER " + bugReportTestNoise(4<<10, 7)},
	})
	got := captureBugReportUpload(t, app, func() (map[string]interface{}, error) {
		return app.SubmitBugReport("Windows 11", "trim symmetric", nil)
	})
	logBody, ok := got.files["logs/maclaw.log"]
	if !ok {
		t.Fatal("trimmed archive is missing logs/maclaw.log")
	}
	if strings.Contains(string(logBody), "OLD_LOG_MARKER") {
		t.Fatal("old log record survived the cutoff")
	}
	if !strings.Contains(string(logBody), "KEEP_LOG_MARKER") || !strings.Contains(string(logBody), "NEW_LOG_MARKER") {
		t.Fatalf("recent log records were dropped: %q", truncateForTest(logBody))
	}
	if _, ok := got.files["trajectories/old.json"]; ok {
		t.Fatal("old trajectory file survived the cutoff")
	}
	recentBody, ok := got.files["trajectories/recent.json"]
	if !ok {
		t.Fatal("trimmed archive is missing trajectories/recent.json")
	}
	if strings.Contains(string(recentBody), "OLD_TRAJ_ENTRY_MARKER") {
		t.Fatal("old trajectory entry survived the cutoff")
	}
	if !strings.Contains(string(recentBody), "KEEP_TRAJ_MARKER") || !strings.Contains(string(recentBody), "NEW_TRAJ_MARKER") {
		t.Fatalf("recent trajectory entries were dropped")
	}
	var recent map[string]json.RawMessage
	if err := json.Unmarshal(recentBody, &recent); err != nil {
		t.Fatalf("trimmed trajectory is not valid JSON: %v", err)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(recent["entries"], &entries); err != nil || len(entries) != 2 {
		t.Fatalf("trimmed entries = %d err=%v, want 2 valid entries", len(entries), err)
	}
	manifest, ok := got.files[bugReportTrimManifestName]
	if !ok {
		t.Fatal("trimmed archive is missing the trim manifest")
	}
	manifestText := string(manifest)
	for _, want := range []string{"mode: time-cutoff", "cutoff_time:", "records_dropped=1", "entries_dropped=2"} {
		if !strings.Contains(manifestText, want) {
			t.Fatalf("manifest missing %q:\n%s", want, manifestText)
		}
	}
}

func truncateForTest(data []byte) []byte {
	if len(data) > 200 {
		return data[:200]
	}
	return data
}

func TestBugReportTrimTailTruncatesNewestOversizedLogRecord(t *testing.T) {
	withBugReportLimits(t, 40<<10, 30<<10)
	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	base := app.getMaclawBaseDir()
	t0 := time.Date(2026, 12, 18, 11, 0, 0, 0, time.Local)
	noise := bugReportTestNoise(120<<10, 11)
	writeBugReportLogFixture(t, base, "maclaw.log", bugReportLogLine(t0, "HUGE_LOG_MARKER", noise))
	got := captureBugReportUpload(t, app, func() (map[string]interface{}, error) {
		return app.SubmitBugReport("Windows 11", "trim fallback log", nil)
	})
	logBody, ok := got.files["logs/maclaw.log"]
	if !ok {
		t.Fatal("tail-truncated log entry is missing")
	}
	if len(logBody) == 0 || len(logBody) >= len(noise) {
		t.Fatalf("tail-truncated log size = %d, want 0 < size < %d", len(logBody), len(noise))
	}
	if len(logBody) > 48<<10 {
		t.Fatalf("tail-truncated log size = %d, exceeds fallback budget", len(logBody))
	}
	manifest, ok := got.files[bugReportTrimManifestName]
	if !ok {
		t.Fatal("fallback archive is missing the trim manifest")
	}
	manifestText := string(manifest)
	for _, want := range []string{"mode: fallback-newest-first", "tail_truncated_units: 1"} {
		if !strings.Contains(manifestText, want) {
			t.Fatalf("manifest missing %q:\n%s", want, manifestText)
		}
	}
}

func TestBugReportTrimDropsOversizedTrajectoryEntryAndUploadsManifestOnly(t *testing.T) {
	withBugReportLimits(t, 20<<10, 16<<10)
	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	base := app.getMaclawBaseDir()
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	writeBugReportTrajectoryFixture(t, base, "big.json", t0, []bugReportTestEntry{
		{ts: t0, content: "HUGE_TRAJ_MARKER " + bugReportTestNoise(80<<10, 21)},
	})
	got := captureBugReportUpload(t, app, func() (map[string]interface{}, error) {
		return app.SubmitBugReport("Windows 11", "trim fallback trajectory", nil)
	})
	if _, ok := got.files["trajectories/big.json"]; ok {
		t.Fatal("oversized trajectory entry was partially kept")
	}
	manifest, ok := got.files[bugReportTrimManifestName]
	if !ok {
		t.Fatal("fallback archive is missing the trim manifest")
	}
	if !strings.Contains(string(manifest), "mode: root-files-only") {
		t.Fatalf("manifest mode = %q, want root-files-only", string(manifest))
	}
	if !strings.Contains(string(manifest), "entries_dropped=1") {
		t.Fatalf("manifest missing dropped entry count:\n%s", string(manifest))
	}
}

func TestBugReportTrimErrorsWhenRootFilesAloneExceedLimit(t *testing.T) {
	withBugReportLimits(t, 64, 64)
	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubCenterURL:      "https://hubcenter.example",
		SkillMarketSessionToken: "test-token",
	}); err != nil {
		t.Fatal(err)
	}
	base := app.getMaclawBaseDir()
	t0 := time.Date(2026, 12, 18, 13, 0, 0, 0, time.Local)
	writeBugReportLogFixture(t, base, "maclaw.log", bugReportLogLine(t0, "LOG_MARKER", bugReportTestNoise(4<<10, 31)))
	root := bugReportRootFile{name: "bugreports.txt", data: []byte(bugReportTestNoise(20<<10, 32))}
	_, err := app.submitBugReport("Windows 11", "root too large", nil, []bugReportRootFile{root}, true, "bug")
	if err == nil || !strings.Contains(err.Error(), "root files alone are too large") {
		t.Fatalf("err = %v, want root-files-too-large rejection", err)
	}
	matches, globErr := filepath.Glob(filepath.Join(app.GetTempDir(), "maclaw-diagnostics-*.zip"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(matches) != 0 {
		t.Fatalf("partial archive left behind: %v", matches)
	}
}

func TestBugReportTrimPreservesGUIRootFilesAndAddsManifest(t *testing.T) {
	withBugReportLimits(t, 32<<10, 28<<10)
	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	base := app.getMaclawBaseDir()
	t0 := time.Date(2026, 12, 18, 14, 0, 0, 0, time.Local)
	t1 := t0.Add(5 * time.Minute)
	writeBugReportLogFixture(t, base, "maclaw.log",
		bugReportLogLine(t0, "OLD_GUI_LOG", bugReportTestNoise(60<<10, 41)),
		bugReportLogLine(t1, "NEW_GUI_LOG", bugReportTestNoise(3<<10, 42)),
	)
	pngBytes := tinyBugReportPNG(t)
	shot := filepath.Join(app.GetTempDir(), "gui-screen-shot-trim.png")
	if err := os.WriteFile(shot, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	app.guiBugReportShot = shot
	description := "窗口卡住，保留截图与描述"
	got := captureBugReportUpload(t, app, func() (map[string]interface{}, error) {
		return app.SubmitGUIBugReport(description, "")
	})
	if !bytes.Equal(got.files["screen_shot.png"], pngBytes) {
		t.Fatal("trimmed GUI report altered or dropped screen_shot.png")
	}
	if !strings.Contains(string(got.files["bugreports.txt"]), description) {
		t.Fatalf("bugreports.txt = %q", got.files["bugreports.txt"])
	}
	logBody := string(got.files["logs/maclaw.log"])
	if strings.Contains(logBody, "OLD_GUI_LOG") || !strings.Contains(logBody, "NEW_GUI_LOG") {
		t.Fatalf("trimmed GUI log cutoff mismatch: %q", truncateForTest([]byte(logBody)))
	}
	if _, ok := got.files[bugReportTrimManifestName]; !ok {
		t.Fatal("trimmed GUI archive is missing the trim manifest")
	}
}
