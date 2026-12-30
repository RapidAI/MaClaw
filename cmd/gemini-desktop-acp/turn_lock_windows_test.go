//go:build windows

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTurnLockSerialisesAcrossProcesses(t *testing.T) {
	name := `Local\MaClaw.GeminiDesktopACP.Test.` + randomHex(6)
	cmd := exec.Command(os.Args[0], "-test.run=TestTurnLockHelperProcess")
	cmd.Env = append(os.Environ(), "GODESK_LOCK_HELPER=1", "GODESK_LOCK_NAME="+name)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "LOCKED" {
		t.Fatalf("helper did not report LOCKED: %q err=%v", line, err)
	}

	// While the helper process holds the mutex, another owner must wait.
	waitCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if unlock, err := acquireTurnLock(waitCtx, name); err == nil {
		unlock()
		t.Fatal("acquired the turn lock while another process held it")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second acquire err=%v, want DeadlineExceeded", err)
	}

	if _, err := stdin.Write([]byte("release\n")); err != nil {
		t.Fatalf("release helper: %v", err)
	}
	line, err = reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "RELEASED" {
		t.Fatalf("helper did not report RELEASED: %q err=%v", line, err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper exit: %v", err)
	}

	againCtx, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	unlock, err := acquireTurnLock(againCtx, name)
	if err != nil {
		t.Fatalf("acquire after helper release: %v", err)
	}
	unlock()
}

// TestTurnLockHelperProcess is the child side of the cross-process lock test.
func TestTurnLockHelperProcess(t *testing.T) {
	if os.Getenv("GODESK_LOCK_HELPER") != "1" {
		return
	}
	name := os.Getenv("GODESK_LOCK_NAME")
	unlock, err := acquireTurnLock(context.Background(), name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper acquire: %v\n", err)
		os.Exit(2)
	}
	fmt.Println("LOCKED")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	unlock()
	fmt.Println("RELEASED")
	os.Exit(0)
}

// TestTurnLockReleasesAfterGoroutineReschedules exercises the thread-affinity
// fix: a Windows mutex belongs to the OS thread that acquired it, so a Go
// goroutine that yields while holding the lock must still release it after
// being scheduled on (possibly) another thread. Without runtime.LockOSThread
// ReleaseMutex silently fails and every later acquire blocks until timeout.
func TestTurnLockReleasesAfterGoroutineReschedules(t *testing.T) {
	prev := runtime.GOMAXPROCS(0)
	if prev < 2 {
		runtime.GOMAXPROCS(2)
		t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	}
	name := `LocalMaClaw.GeminiDesktopACP.Test.Reschedule.` + randomHex(6)
	for i := 0; i < 40; i++ {
		released := make(chan bool, 1)
		go func() {
			unlock, err := acquireTurnLock(context.Background(), name)
			if err != nil {
				released <- false
				return
			}
			// Yield and sleep while holding the mutex so the goroutine may be
			// rescheduled onto a different OS thread before unlock runs.
			for j := 0; j < 5; j++ {
				runtime.Gosched()
				time.Sleep(time.Millisecond)
			}
			unlock()
			released <- true
		}()
		select {
		case ok := <-released:
			if !ok {
				t.Fatalf("iter %d: acquire failed", i)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("iter %d: holder goroutine did not finish", i)
		}
		waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		unlock, err := acquireTurnLock(waitCtx, name)
		cancel()
		if err != nil {
			t.Fatalf("iter %d: mutex was not released after goroutine rescheduled: %v", i, err)
		}
		unlock()
	}
}

func TestTurnLockDisabledNameAndCancelledCtx(t *testing.T) {
	unlock, err := acquireTurnLock(context.Background(), "")
	if err != nil {
		t.Fatalf("empty name should be a no-op: %v", err)
	}
	unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := acquireTurnLock(ctx, `Local\MaClaw.GeminiDesktopACP.Test.Cancelled`); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ctx err=%v, want Canceled", err)
	}
}
