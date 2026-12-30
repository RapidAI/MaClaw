//go:build windows

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
