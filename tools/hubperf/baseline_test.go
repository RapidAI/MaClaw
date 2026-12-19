package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseMaintenanceLine(t *testing.T) {
	line := "2026/12/19 12:00:00 [hubcenter][db] maintenance file_bytes=1048576 wal_bytes=4096 freelist_pages=12 auto_vacuum=INCREMENTAL pending_ops=7 ack_known=true ack_seq=42 free_bytes=8192 conversion=space_below_headroom"
	sample, ok := parseMaintenanceLine(line)
	if !ok {
		t.Fatal("expected valid maintenance line")
	}
	if sample.Timestamp != "2026/12/19 12:00:00" {
		t.Fatalf("timestamp = %q", sample.Timestamp)
	}
	if sample.FileBytes != 1048576 || sample.WALBytes != 4096 || sample.FreelistPages != 12 {
		t.Fatalf("unexpected sizes: %+v", sample)
	}
	if !sample.AckKnown || sample.AckSeq != 42 || sample.PendingOps != 7 || sample.FreeBytes != 8192 {
		t.Fatalf("unexpected counters: %+v", sample)
	}
	if sample.AutoVacuum != "INCREMENTAL" || sample.Conversion != "space_below_headroom" {
		t.Fatalf("unexpected strings: %+v", sample)
	}
	if _, ok := parseMaintenanceLine("2026/12/19 12:00:00 [hubcenter][db] maintenance file_bytes=bad"); ok {
		t.Fatal("malformed line should not parse")
	}
}

func TestParseProcStatus(t *testing.T) {
	status := "Name:\tmaclaw-hub\nVmHWM:\t  20480 kB\nVmRSS:\t  10240 kB\nThreads:\t18\n"
	rss, peak, threads, err := parseProcStatus(status)
	if err != nil {
		t.Fatal(err)
	}
	if rss != 10240 || peak != 20480 || threads != 18 {
		t.Fatalf("rss=%d peak=%d threads=%d", rss, peak, threads)
	}
	if _, _, _, err := parseProcStatus("Name:\tx\n"); err == nil {
		t.Fatal("missing VmRSS should fail")
	}
}

func TestCollectSQLiteFiles(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "hub.db")
	if err := os.WriteFile(dbPath, []byte(strings.Repeat("a", 10)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+"-wal", []byte(strings.Repeat("b", 4)), 0o644); err != nil {
		t.Fatal(err)
	}
	got := collectSQLiteFiles(dbPath)
	if !got.Exists || got.Bytes != 10 || !got.WALExists || got.WALBytes != 4 || got.SHMExists || got.SHMBytes != 0 {
		t.Fatalf("unexpected sizes: %+v", got)
	}
}

func TestRunBaselineCollectsArtifactsAndReports(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/debug/pprof/profile":
			if r.URL.Query().Get("seconds") != "1" {
				t.Errorf("profile seconds = %q", r.URL.Query().Get("seconds"))
			}
			_, _ = w.Write([]byte("cpu-profile"))
		case "/debug/pprof/heap":
			_, _ = w.Write([]byte("heap-profile"))
		case "/debug/pprof/allocs":
			_, _ = w.Write([]byte("allocs-profile"))
		case "/debug/pprof/goroutine":
			if r.URL.Query().Get("debug") != "2" {
				t.Errorf("goroutine debug = %q", r.URL.Query().Get("debug"))
			}
			_, _ = w.Write([]byte("goroutine-text"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	outDir := t.TempDir()
	hubDB := filepath.Join(t.TempDir(), "hub.db")
	if err := os.WriteFile(hubDB, []byte(strings.Repeat("h", 10)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hubDB+"-wal", []byte(strings.Repeat("w", 4)), 0o644); err != nil {
		t.Fatal(err)
	}
	hcDB := filepath.Join(t.TempDir(), "hubcenter.db")
	if err := os.WriteFile(hcDB, []byte(strings.Repeat("c", 20)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hcDB+"-wal", []byte(strings.Repeat("v", 6)), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "hubcenter.log")
	logBody := strings.Join([]string{
		"2026/12/19 12:00:00 [hubcenter][db] maintenance file_bytes=1000 wal_bytes=100 freelist_pages=3 auto_vacuum=INCREMENTAL pending_ops=5 ack_known=true ack_seq=10 free_bytes=200 conversion=space_ok",
		"2026/12/19 12:00:01 [hubcenter] unrelated line",
		"2026/12/19 12:30:00 [hubcenter][db] maintenance file_bytes=2000 wal_bytes=200 freelist_pages=4 auto_vacuum=INCREMENTAL pending_ops=6 ack_known=false ack_seq=11 free_bytes=300 conversion=",
		"2026/12/19 12:31:00 [hubcenter][db] maintenance malformed",
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(logBody), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runBaseline([]string{
		"-out", outDir,
		"-hub-pprof", srv.URL,
		"-hubcenter-pprof", srv.URL,
		"-profile-seconds", "1",
		"-hub-db", hubDB,
		"-hubcenter-db", hcDB,
		"-hubcenter-log", logPath,
	})
	if err != nil {
		t.Fatalf("runBaseline: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(outDir, "baseline-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report baselineReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Profiles) != 8 {
		t.Fatalf("profiles = %d, want 8", len(report.Profiles))
	}
	if len(report.Errors) != 0 {
		t.Fatalf("errors = %v", report.Errors)
	}
	for _, p := range report.Profiles {
		if p.Bytes == 0 || p.File == "" {
			t.Fatalf("missing artifact: %+v", p)
		}
		if _, err := os.Stat(filepath.Join(outDir, p.File)); err != nil {
			t.Fatalf("artifact %s: %v", p.File, err)
		}
	}
	if got := report.Databases["hub"]; got.Bytes != 10 || got.WALBytes != 4 {
		t.Fatalf("hub db sizes = %+v", got)
	}
	if got := report.Databases["hubcenter"]; got.Bytes != 20 || got.WALBytes != 6 {
		t.Fatalf("hubcenter db sizes = %+v", got)
	}
	if report.Maintenance == nil {
		t.Fatal("missing maintenance report")
	}
	m := report.Maintenance
	if m.MatchedLines != 3 || m.ParsedSamples != 2 || m.MalformedLines != 1 {
		t.Fatalf("maintenance counts = %+v", m)
	}
	if m.First == nil || m.Last == nil || m.First.FileBytes != 1000 || m.Last.FileBytes != 2000 || m.Last.AckKnown {
		t.Fatalf("maintenance samples = %+v / %+v", m.First, m.Last)
	}
	if _, err := os.Stat(m.RawLinesFile); err != nil {
		t.Fatalf("raw maintenance lines: %v", err)
	}
	summary, err := os.ReadFile(filepath.Join(outDir, "baseline-summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Hub / HubCenter baseline capture", "hubcenter", "hub-cpu.pb.gz", "Matched lines: 3"} {
		if !strings.Contains(string(summary), want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
}

func TestRunBaselineStrictFailsOnProfileError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "pprof disabled", http.StatusInternalServerError)
	}))
	defer srv.Close()
	outDir := t.TempDir()
	err := runBaseline([]string{"-out", outDir, "-hub-pprof", srv.URL, "-hubcenter-pprof", srv.URL, "-profile-seconds", "1", "-skip-hubcenter", "-strict"})
	if err == nil {
		t.Fatal("expected strict baseline error")
	}
	data, readErr := os.ReadFile(filepath.Join(outDir, "baseline-report.json"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	var report baselineReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Errors) != 4 || len(report.Profiles) != 4 {
		t.Fatalf("errors=%v profiles=%d", report.Errors, len(report.Profiles))
	}
	outDir2 := t.TempDir()
	if err := runBaseline([]string{"-out", outDir2, "-hub-pprof", srv.URL, "-hubcenter-pprof", srv.URL, "-profile-seconds", "1", "-skip-hubcenter"}); err != nil {
		t.Fatalf("non-strict baseline should not fail: %v", err)
	}
}

func TestParseWindowsProcessMetrics(t *testing.T) {
	rss, peak, priv, threads, err := parseWindowsProcessMetrics("63455232,70000000,89313280,21\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if rss != 63455232 || peak != 70000000 || priv != 89313280 || threads != 21 {
		t.Fatalf("parsed = %d %d %d %d", rss, peak, priv, threads)
	}
	if _, _, _, _, err := parseWindowsProcessMetrics("1,2,3"); err == nil {
		t.Fatal("expected error for missing field")
	}
	if _, _, _, _, err := parseWindowsProcessMetrics("a,b,c,d"); err == nil {
		t.Fatal("expected error for non-numeric field")
	}
}

func TestCollectProcessMetricsCurrentProcess(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("process metrics not implemented for " + runtime.GOOS)
	}
	pm := collectProcessMetrics(os.Getpid())
	if pm.Error != "" {
		t.Fatalf("process metrics error: %s", pm.Error)
	}
	if pm.RSSBytes <= 0 {
		t.Fatalf("rss = %d", pm.RSSBytes)
	}
}
