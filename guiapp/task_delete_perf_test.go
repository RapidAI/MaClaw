package guiapp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoveManagedDirWithStagingRemovesPathImmediatelyAndCleansAsync(t *testing.T) {
	tasksRoot := filepath.Join(t.TempDir(), "tasks")
	taskDir := filepath.Join(tasksRoot, "demo-task-1234567890123456")
	nestedDir := filepath.Join(taskDir, "workspace", "sub")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "data.txt"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := removeManagedDirWithStaging(taskDir, true); err != nil {
		t.Fatalf("removeManagedDirWithStaging failed: %v", err)
	}

	// Original path must be gone immediately after return.
	if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
		t.Fatalf("expected %q to disappear immediately, stat err=%v", taskDir, err)
	}

	// Background goroutine should drain the staging folder promptly.
	trashRoot := filepath.Join(tasksRoot, managedTaskDeletingDirName)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(trashRoot); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	entries, _ := os.ReadDir(trashRoot)
	if len(entries) > 0 {
		t.Fatalf("expected staging dir %q to be drained, remaining entries=%d", trashRoot, len(entries))
	}
}
