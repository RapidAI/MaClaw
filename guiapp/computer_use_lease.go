package guiapp

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// computerUseLeaseProvider names this app in the host-wide lease file.
const computerUseLeaseProvider = "maclaw-gui"

var (
	computerUseLeaseMu sync.Mutex
	computerUseLease   *computeruse.Lease
	// computerUseLeaseBroken records that the lease file could not be
	// created or read. A broken lease file is an infrastructure problem,
	// not a conflict, and it must not take Computer Use away.
	computerUseLeaseBroken bool
)

// computerUseLeasePath is the host-wide claim file.
//
// One desktop, one driver. Two providers injecting clicks and keystrokes
// into the same screen fight each other, and the person cannot tell which
// one moved the mouse. The lease is advisory and file-backed so the rule
// holds across processes, not just inside this one.
func computerUseLeasePath() string {
	return filepath.Join(maclawpath.BaseDir(), "computer-use", "lease.json")
}

// ensureComputerUseLease claims the desktop lease once per process.
//
// Tests never take the lease: a test binary sharing the file with a
// running app would refuse every Computer Use call.
func ensureComputerUseLease() error {
	if testing.Testing() {
		return nil
	}
	computerUseLeaseMu.Lock()
	defer computerUseLeaseMu.Unlock()
	if computerUseLease != nil {
		if !computerUseLease.Lost() {
			return nil
		}
		// Another provider took the desktop over. Drop the claim and let
		// this call decide again: the next acquire either wins the lease
		// or reports the conflict.
		computerUseLease.Release()
		computerUseLease = nil
	}
	if computerUseLeaseBroken {
		return nil
	}
	lease, err := computeruse.AcquireLease(computerUseLeasePath(), computerUseLeaseProvider)
	if err != nil {
		if errors.Is(err, computeruse.ErrLeaseHeld) {
			return err
		}
		computerUseLeaseBroken = true
		log.Printf("[computer-use] lease unavailable (%v); the desktop protection is off", err)
		return nil
	}
	computerUseLease = lease
	return nil
}

// releaseComputerUseLease gives the desktop back.
func releaseComputerUseLease() {
	computerUseLeaseMu.Lock()
	lease := computerUseLease
	computerUseLease = nil
	computerUseLeaseMu.Unlock()
	if lease != nil {
		lease.Release()
	}
}

// computerUseLeaseRefusal names the provider that holds the desktop.
//
// Only a real conflict refuses the call. A lease file that cannot be
// written is logged once and left alone: refusing every Computer Use
// call because a directory is read-only would take the feature away.
func computerUseLeaseRefusal(tool string) string {
	err := ensureComputerUseLease()
	if err == nil {
		return ""
	}
	if errors.Is(err, computeruse.ErrLeaseHeld) {
		return fmt.Sprintf("%s: %v. Close that app's computer-use session, then try again.", tool, err)
	}
	return ""
}

// computerUseLeaseHolder reports the current holder, for the status surface.
func computerUseLeaseHolder() string {
	state, ok := computeruse.ReadLease(computerUseLeasePath())
	if !ok {
		return ""
	}
	return strings.TrimSpace(state.Provider)
}
