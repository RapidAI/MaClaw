package sqlitex

import (
	"context"
	"strings"
	"testing"
)

func TestReportPoolIsQueryOnlyAndServesReads(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true, ReportReadOpenConns: 2, ReportReadIdleConns: 1})
	if p.Report == nil {
		t.Fatal("Report pool is nil with ReportReadOpenConns=2")
	}
	if _, err := p.Write.ExecContext(context.Background(), "CREATE TABLE report_probe (id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
		t.Fatalf("write schema: %v", err)
	}
	if _, err := p.Write.ExecContext(context.Background(), "INSERT INTO report_probe (id, v) VALUES (1, 'ok')"); err != nil {
		t.Fatalf("write row: %v", err)
	}
	var got string
	if err := p.Report.QueryRowContext(context.Background(), "SELECT v FROM report_probe WHERE id = 1").Scan(&got); err != nil {
		t.Fatalf("report read: %v", err)
	}
	if got != "ok" {
		t.Fatalf("report read = %q, want ok", got)
	}
	if _, err := p.Report.ExecContext(context.Background(), "INSERT INTO report_probe (id, v) VALUES (2, 'nope')"); err == nil {
		t.Fatal("report pool accepted a write; query_only is not applied to every connection")
	} else if !strings.Contains(strings.ToLower(err.Error()), "readonly") && !strings.Contains(strings.ToLower(err.Error()), "read-only") && !strings.Contains(strings.ToLower(err.Error()), "write") {
		t.Fatalf("report write error = %v, want read-only rejection", err)
	}
}
