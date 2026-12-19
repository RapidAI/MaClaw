package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseBenchOutputNormalizesGOMAXPROCS(t *testing.T) {
	data := "goos: windows\ngoarch: amd64\npkg: github.com/RapidAI/CodeClaw/hub/internal/store/sqlite\ncpu: test\n" +
		"BenchmarkAlpha-16 100 1000 ns/op 800 B/op 12 allocs/op\nPASS\nok pkg 1s\n"
	col, err := parseBenchOutput(data)
	if err != nil {
		t.Fatal(err)
	}
	key := "github.com/RapidAI/CodeClaw/hub/internal/store/sqlite::BenchmarkAlpha"
	res := col.byKey[key]
	if res == nil {
		t.Fatalf("missing normalized benchmark for %q: %#v", key, col.byKey)
	}
	vals := res.samples["BenchmarkAlpha"]
	if vals == nil {
		t.Fatal("missing sample values")
	}
	if got := median(vals.nsPerOp); got != 1000 {
		t.Fatalf("ns/op median = %v, want 1000", got)
	}
	if got := median(vals.bytesPerOp); got != 800 {
		t.Fatalf("B/op median = %v, want 800", got)
	}
	if got := median(vals.allocsPerOp); got != 12 {
		t.Fatalf("allocs/op median = %v, want 12", got)
	}
}

func TestParseBenchOutputHandlesMBPerSec(t *testing.T) {
	data := "pkg: example/pkg\n" +
		"BenchmarkStream-8 10 500 ns/op 12.50 MB/s 400 B/op 3 allocs/op\nPASS\n"
	col, err := parseBenchOutput(data)
	if err != nil {
		t.Fatal(err)
	}
	res := col.byKey["example/pkg::BenchmarkStream"]
	if res == nil {
		t.Fatalf("missing benchmark: %#v", col.byKey)
	}
	vals := res.samples["BenchmarkStream"]
	if got := median(vals.nsPerOp); got != 500 {
		t.Fatalf("ns/op = %v, want 500", got)
	}
	if got := median(vals.bytesPerOp); got != 400 {
		t.Fatalf("B/op = %v, want 400", got)
	}
	if got := median(vals.allocsPerOp); got != 3 {
		t.Fatalf("allocs/op = %v, want 3", got)
	}
}

func TestLoadScenarioResolvesRelativeBodyFile(t *testing.T) {
	t.Setenv("HUBPERF_TEST_TENANT", "acme")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "body.json"), []byte(`{"tenant":"${HUBPERF_TEST_TENANT}"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	scenarioPath := filepath.Join(dir, "scenario.json")
	if err := os.WriteFile(scenarioPath, []byte(`{"name":"body","base_url":"http://example.local","requests":[{"path":"/x","method":"POST","body_file":"body.json"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, _, err := loadScenarioFile(scenarioPath)
	if err != nil {
		t.Fatal(err)
	}
	reqs, err := prepareRequests(sc, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || string(reqs[0].body) != `{"tenant":"acme"}` {
		t.Fatalf("body = %q", string(reqs[0].body))
	}
}

func TestRunBenchGatePassesAndDetectsRegressions(t *testing.T) {
	baseHeader := "pkg: github.com/RapidAI/CodeClaw/hub/internal/store/sqlite\n"
	base := writeTempFile(t, "base.txt", baseHeader+
		"BenchmarkAlpha-16 100 1000 ns/op 800 B/op 12 allocs/op\n"+
		"BenchmarkAlpha-16 110 1010 ns/op 800 B/op 12 allocs/op\n"+
		"BenchmarkAlpha-16 90 990 ns/op 800 B/op 12 allocs/op\nPASS\n")
	pass := writeTempFile(t, "pass.txt", baseHeader+
		"BenchmarkAlpha-16 100 1040 ns/op 810 B/op 12 allocs/op\nPASS\n")
	if err := runBenchGate([]string{"-baseline", base, "-current", pass}); err != nil {
		t.Fatalf("expected passing gate: %v", err)
	}
	fail := writeTempFile(t, "fail.txt", baseHeader+
		"BenchmarkAlpha-16 100 1400 ns/op 800 B/op 12 allocs/op\nPASS\n")
	reportPath := filepath.Join(t.TempDir(), "report.json")
	if err := runBenchGate([]string{"-baseline", base, "-current", fail, "-report", reportPath}); err == nil {
		t.Fatal("expected regression error")
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var report gateReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Passed || report.Regressions == 0 {
		t.Fatalf("expected failed report, got %+v", report)
	}
	missing := writeTempFile(t, "missing.txt", baseHeader+
		"BenchmarkOther-16 10 50 ns/op 8 B/op 1 allocs/op\nPASS\n")
	if err := runBenchGate([]string{"-baseline", base, "-current", missing}); err == nil {
		t.Fatal("expected missing benchmark to fail")
	}
	if err := runBenchGate([]string{"-baseline", base, "-current", missing, "-allow-missing"}); err != nil {
		t.Fatalf("allow-missing should pass: %v", err)
	}
	thresholds := writeTempFile(t, "thresholds.json", `{"default":{"ns_per_op_max_regress_pct":50,"bytes_per_op_max_regress_pct":50,"allocs_per_op_max_regress_pct":50}}`)
	if err := runBenchGate([]string{"-baseline", base, "-current", fail, "-thresholds", thresholds}); err != nil {
		t.Fatalf("looser thresholds should pass: %v", err)
	}
}

func TestParseBenchstatCSV(t *testing.T) {
	csvData := strings.Join([]string{
		"goos: linux",
		"pkg: example/a",
		",base.txt,,cur.txt,,,",
		",sec/op,CI,sec/op,CI,vs base,P",
		"HubRepoGetByID-16,1e-06,0%,1.2e-06,0%,+20.00%,p=0.000 n=8",
		"geomean,1e-06,,1.2e-06,,+20.00%,",
		",B/op,CI,B/op,CI,vs base,P",
		"HubRepoGetByID-16,100,0%,100,0%,~,p=1.000 n=8",
	}, "\n")
	table, err := parseBenchstatCSV(csvData)
	if err != nil {
		t.Fatal(err)
	}
	row, ok := table.lookup("example/a", "BenchmarkHubRepoGetByID", "ns/op")
	if !ok {
		t.Fatal("missing ns/op benchstat row")
	}
	if row.Base < 999 || row.Base > 1001 || row.Current < 1199 || row.Current > 1201 {
		t.Fatalf("unexpected ns/op row: %+v", row)
	}
	if !row.Significant || row.DeltaPct != 20 || row.Samples != 8 {
		t.Fatalf("unexpected ns/op row: %+v", row)
	}
	bRow, ok := table.lookup("example/a", "BenchmarkHubRepoGetByID", "B/op")
	if !ok || bRow.Significant || bRow.Samples != 8 {
		t.Fatalf("unexpected B/op row: %+v ok=%v", bRow, ok)
	}
	if _, ok := table.lookup("example/a", "BenchmarkHubRepoGetByID", "allocs/op"); ok {
		t.Fatal("allocs/op row should be absent")
	}
	if _, err := parseBenchstatCSV("pkg: example/a\n"); err == nil {
		t.Fatal("expected error for CSV with no rows")
	}
}

func TestRunBenchGateUsesBenchstatCSV(t *testing.T) {
	header := "pkg: example/a\n"
	baseRaw := header + "BenchmarkAlpha-8 100 1000 ns/op 100 B/op 5 allocs/op\nBenchmarkAlpha-8 100 1000 ns/op 100 B/op 5 allocs/op\n"
	curFastRaw := header + "BenchmarkAlpha-8 100 2000 ns/op 100 B/op 5 allocs/op\nBenchmarkAlpha-8 100 2000 ns/op 100 B/op 5 allocs/op\n"
	base := writeTempFile(t, "base.txt", baseRaw)
	cur := writeTempFile(t, "cur.txt", curFastRaw)
	csvSignificantRegress := writeTempFile(t, "benchstat-regress.csv", strings.Join([]string{
		"pkg: example/a",
		",sec/op,CI,sec/op,CI,vs base,P",
		"Alpha-8,1e-06,∞,1.4e-06,∞,+40.00%,p=0.000 n=8",
		",B/op,CI,B/op,CI,vs base,P",
		"Alpha-8,100,0%,100,0%,~,p=1.000 n=8",
		",allocs/op,CI,allocs/op,CI,vs base,P",
		"Alpha-8,5,0%,5,0%,~,p=1.000 n=8",
	}, "\n"))
	reportPath := filepath.Join(t.TempDir(), "gate.json")
	err := runBenchGate([]string{"-baseline", base, "-current", base, "-benchstat-csv", csvSignificantRegress, "-report", reportPath})
	if err == nil {
		t.Fatal("expected benchstat regression to fail the gate")
	}
	data, readErr := os.ReadFile(reportPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	var report gateReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.BenchstatCSV == "" || report.Regressions != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if len(report.Comparisons) != 3 || report.Comparisons[0].Source != "benchstat" || report.Comparisons[0].Status != "regressed" {
		t.Fatalf("unexpected comparisons: %+v", report.Comparisons)
	}
	csvNotSignificant := writeTempFile(t, "benchstat-ns.csv", strings.Join([]string{
		"pkg: example/a",
		",sec/op,CI,sec/op,CI,vs base,P",
		"Alpha-8,2e-06,∞,2e-06,∞,~,p=0.500 n=8",
		",B/op,CI,B/op,CI,vs base,P",
		"Alpha-8,100,0%,100,0%,~,p=1.000 n=8",
		",allocs/op,CI,allocs/op,CI,vs base,P",
		"Alpha-8,5,0%,5,0%,~,p=1.000 n=8",
	}, "\n"))
	if err := runBenchGate([]string{"-baseline", base, "-current", cur, "-benchstat-csv", csvNotSignificant}); err != nil {
		t.Fatalf("non-significant benchstat change should pass: %v", err)
	}
	csvTooFewSamples := writeTempFile(t, "benchstat-n3.csv", strings.Join([]string{
		"pkg: example/a",
		",sec/op,CI,sec/op,CI,vs base,P",
		"Alpha-8,2e-06,∞,2e-06,∞,~,p=1.000 n=3",
		",B/op,CI,B/op,CI,vs base,P",
		"Alpha-8,100,0%,100,0%,~,p=1.000 n=3",
		",allocs/op,CI,allocs/op,CI,vs base,P",
		"Alpha-8,5,0%,5,0%,~,p=1.000 n=3",
	}, "\n"))
	if err := runBenchGate([]string{"-baseline", base, "-current", cur, "-benchstat-csv", csvTooFewSamples}); err == nil {
		t.Fatal("expected median fallback to catch the regression with <4 samples")
	}
}

func TestPrepareRequestsExpandsEnvPlaceholders(t *testing.T) {
	t.Setenv("HUBPERF_TEST_TENANT", "acme")
	t.Setenv("HUBPERF_TEST_TOKEN", "secret-token")
	sc := &loadScenario{
		Name:    "test",
		BaseURL: "http://127.0.0.1:9999/${HUBPERF_TEST_TENANT}/",
		Requests: []scenarioRequest{
			{Name: "get", Weight: 2, Path: "items?tenant=${HUBPERF_TEST_TENANT}", Headers: map[string]string{"Authorization": "Bearer ${HUBPERF_TEST_TOKEN}"}},
			{URL: "http://other.local/ping", Body: `{"tenant":"${HUBPERF_TEST_TENANT}"}`},
		},
	}
	reqs, err := prepareRequests(sc, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 2 {
		t.Fatalf("len(reqs) = %d, want 2", len(reqs))
	}
	if reqs[0].url != "http://127.0.0.1:9999/acme/items?tenant=acme" {
		t.Fatalf("url = %q", reqs[0].url)
	}
	if reqs[0].headers["Authorization"] != "Bearer secret-token" {
		t.Fatalf("Authorization = %q", reqs[0].headers["Authorization"])
	}
	if reqs[0].method != http.MethodGet || reqs[0].weight != 2 {
		t.Fatalf("method/weight = %q/%d", reqs[0].method, reqs[0].weight)
	}
	if reqs[1].method != http.MethodGet || string(reqs[1].body) != `{"tenant":"acme"}` {
		t.Fatalf("second request = %+v body=%s", reqs[1], string(reqs[1].body))
	}
	missing := &loadScenario{BaseURL: "http://x/${HUBPERF_MISSING_VAR_XYZ}", Requests: []scenarioRequest{{Path: "/x"}}}
	if _, err := prepareRequests(missing, ""); err == nil || !strings.Contains(err.Error(), "HUBPERF_MISSING_VAR_XYZ") {
		t.Fatalf("expected missing env error, got %v", err)
	}
}

func TestRunLoadGenAgainstTestServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test") != "1" {
			http.Error(w, "missing header", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	scenarioPath := writeTempFile(t, "scenario.json", `{"name":"smoke","requests":[{"name":"ping","path":"/ping","headers":{"X-Test":"1"}}]}`)
	reportPath := filepath.Join(t.TempDir(), "report.json")
	err := runLoadGen([]string{"-scenario", scenarioPath, "-base-url", srv.URL, "-concurrency", "4",
		"-duration", "5s", "-requests", "20", "-report", reportPath})
	if err != nil {
		t.Fatalf("runLoadGen: %v", err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var summary loadSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != 20 {
		t.Fatalf("total = %d, want 20", summary.Total)
	}
	if summary.Errors != 0 {
		t.Fatalf("errors = %d, want 0", summary.Errors)
	}
	if !summary.Passed {
		t.Fatalf("expected passed summary: %+v", summary)
	}
}

func TestRunWSLoadAgainstEchoServer(t *testing.T) {
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(mt, data); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	reportPath := filepath.Join(t.TempDir(), "ws.json")
	err := runWSLoad([]string{"-url", wsURL, "-concurrency", "2", "-duration", "150ms",
		"-message", "ping", "-expect-response", "-report", reportPath})
	if err != nil {
		t.Fatalf("runWSLoad: %v", err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var summary loadSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total == 0 {
		t.Fatal("expected at least one websocket iteration")
	}
	if summary.Errors != 0 {
		t.Fatalf("errors = %d, want 0", summary.Errors)
	}
	if !summary.Passed {
		t.Fatalf("expected passed summary: %+v", summary)
	}
}

func TestRunWSLoadWithMessageFileEchoServer(t *testing.T) {
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(mt, data); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	t.Setenv("HUBPERF_WS_TOKEN", "tok-1")
	messagePath := writeTempFile(t, "messages.json",
		`[{"type":"auth.machine","payload":{"machine_token":"${HUBPERF_WS_TOKEN}"}},{"type":"machine.heartbeat","payload":{"active_sessions":1}}]`)
	messages, err := loadWSMessages("", messagePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || !strings.Contains(messages[0], "tok-1") || !strings.Contains(messages[1], "machine.heartbeat") {
		t.Fatalf("messages = %#v", messages)
	}
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	reportPath := filepath.Join(t.TempDir(), "ws-seq.json")
	err = runWSLoad([]string{"-url", wsURL, "-concurrency", "2", "-duration", "150ms",
		"-message-file", messagePath, "-expect-response", "-report", reportPath})
	if err != nil {
		t.Fatalf("runWSLoad: %v", err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var summary loadSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total == 0 || summary.Errors != 0 || !summary.Passed {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if _, err := loadWSMessages("ping", messagePath); err == nil {
		t.Fatal("expected mutual exclusion error")
	}
	if _, err := loadWSMessages("", writeTempFile(t, "bad.json", "[]")); err == nil {
		t.Fatal("expected empty array error")
	}
	if _, err := loadWSMessages("", writeTempFile(t, "malformed.json", "[\"unterminated\"")); err == nil {
		t.Fatal("expected malformed JSON error")
	}
	plain, err := loadWSMessages("", writeTempFile(t, "plain.txt", "ping ${HUBPERF_WS_TOKEN}"))
	if err != nil || len(plain) != 1 || plain[0] != "ping tok-1" {
		t.Fatalf("plain = %#v err = %v", plain, err)
	}
}

func TestRunWSLoadRequiresMessage(t *testing.T) {
	err := runWSLoad([]string{"-url", "ws://127.0.0.1:1/ws", "-duration", "100ms"})
	if err == nil || !strings.Contains(err.Error(), "-message") {
		t.Fatalf("expected missing message error, got %v", err)
	}
	t.Setenv("HUBPERF_WS_EMPTY", "")
	emptyPath := writeTempFile(t, "empty-messages.json", `["${HUBPERF_WS_EMPTY}", "   "]`)
	if _, err := loadWSMessages("", emptyPath); err == nil {
		t.Fatal("expected all-empty message array error")
	}
	if _, err := loadWSMessages("${HUBPERF_WS_EMPTY}", ""); err == nil {
		t.Fatal("expected empty expanded message error")
	}
}
func TestFinalizeLoadSummaryThresholds(t *testing.T) {
	outcomes := []*workerOutcome{newWorkerOutcome(1, 16)}
	outcomes[0].total = 10
	outcomes[0].errors = 2
	outcomes[0].status["200"] = 8
	outcomes[0].status["500"] = 2
	outcomes[0].latency.add(5)
	s := finalizeLoadSummary("loadgen", "t", 1, 1, outcomes, loadThresholds{MaxErrorRate: 0.1, MaxP99MS: 100, MinRPS: 5}, nil)
	if s.Passed {
		t.Fatalf("expected threshold failure: %+v", s)
	}
	if len(s.Notes) == 0 {
		t.Fatal("expected threshold notes")
	}
}

func TestRunLoadGenPhaseDeadlineIsNotAnError(t *testing.T) {
	// A slow handler guarantees requests are still in flight when the
	// measurement window expires. The phase deadline cancels them with
	// context.DeadlineExceeded; like wsload's phase-end handling, those
	// cancellations must be dropped instead of counted as server errors
	// (they used to show up as a small non-zero error_rate on a clean run).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(80 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	scenarioPath := writeTempFile(t, "slow.json", `{"name":"slow","requests":[{"path":"/slow"}]}`)
	reportPath := filepath.Join(t.TempDir(), "report.json")
	err := runLoadGen([]string{"-scenario", scenarioPath, "-base-url", srv.URL, "-concurrency", "2",
		"-duration", "250ms", "-max-error-rate", "0.000001", "-report", reportPath})
	if err != nil {
		t.Fatalf("runLoadGen: %v", err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var summary loadSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Errors != 0 {
		t.Fatalf("phase-end cancellations counted as errors: %+v", summary)
	}
	if summary.Total == 0 {
		t.Fatalf("expected completed requests before the deadline: %+v", summary)
	}
	if !summary.Passed {
		t.Fatalf("clean run should pass a strict error-rate threshold: %+v", summary)
	}
}
