package database

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestClassifiedExportsStaysBounded(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < classifiedExportsMaxEntries+32; i++ {
		p := filepath.Join(dir, fmt.Sprintf("export-%d.xlsx", i))
		NoteClassifiedExport(p, "confidential")
	}
	classifiedExportsMu.RLock()
	live := len(classifiedExports)
	classifiedExportsMu.RUnlock()
	if live > classifiedExportsMaxEntries {
		t.Fatalf("classifiedExports size = %d, want <= %d", live, classifiedExportsMaxEntries)
	}
	newest := filepath.Join(dir, fmt.Sprintf("export-%d.xlsx", classifiedExportsMaxEntries+31))
	if class, ok := ClassifiedExport(newest); !ok || class != "confidential" {
		t.Fatalf("newest classified export missing: ok=%v class=%q", ok, class)
	}
}
