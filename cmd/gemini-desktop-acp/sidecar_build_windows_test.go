//go:build windows

package main

import (
	"os"
	"strings"
	"sync"
	"testing"
)

// TestSidecarCompileConcurrentFirstUse pins the single-flight / per-process
// source build: concurrent first-use callers on a cold cache must all receive a
// usable exe and must never race on one shared .cs source file.
func TestSidecarCompileConcurrentFirstUse(t *testing.T) {
	if findCscExe() == "" || len(findSidecarRefAssemblies()) < 3 {
		t.Skip("csc.exe or UIAutomation assemblies unavailable")
	}
	dir := t.TempDir()
	t.Setenv("GEMINI_DESKTOP_ACP_CACHE_DIR", dir)

	const workers = 4
	results := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = sidecarExePath()
		}(i)
	}
	close(start)
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if results[i] != results[0] {
			t.Fatalf("worker %d got %q, want %q", i, results[i], results[0])
		}
	}
	if st, err := os.Stat(results[0]); err != nil || st.Size() == 0 {
		t.Fatalf("compiled sidecar missing or empty: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".cs") {
			t.Fatalf("temporary source left behind: %s", e.Name())
		}
	}
}
