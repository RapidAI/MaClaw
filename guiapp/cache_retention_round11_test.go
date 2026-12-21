package guiapp

import (
	"fmt"
	"testing"
)

func TestMobileBackendSSHOutputMapStaysBounded(t *testing.T) {
	client := &RemoteHubClient{}
	const prefix = "test-mobile-ssh-output-"
	for i := 0; i < mobileBackendSSHOutputMapMaxEntries+16; i++ {
		sessionID := fmt.Sprintf("%s%d", prefix, i)
		preview := fmt.Sprintf("line-%d", i)
		if got := client.mobileBackendSSHOutputChunk(sessionID, preview); got != preview {
			t.Fatalf("first chunk for %s = %q, want %q", sessionID, got, preview)
		}
	}
	live := 0
	client.mobileBackendSSHOutput.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > mobileBackendSSHOutputMapMaxEntries {
		t.Fatalf("mobile backend ssh output map size = %d, want <= %d", live, mobileBackendSSHOutputMapMaxEntries)
	}
	newest := fmt.Sprintf("%s%d", prefix, mobileBackendSSHOutputMapMaxEntries+15)
	if got, ok := client.mobileBackendSSHOutput.Load(newest); !ok || got != fmt.Sprintf("line-%d", mobileBackendSSHOutputMapMaxEntries+15) {
		t.Fatalf("newest mobile backend ssh output entry missing: ok=%v got=%v", ok, got)
	}
}

func TestACPAllowAlwaysSessionsStayBounded(t *testing.T) {
	session := &acpHostSession{}
	session.rememberAllowAlways("*", "read_file")
	for i := 0; i < acpAllowAlwaysMaxSessions+16; i++ {
		session.rememberAllowAlways(fmt.Sprintf("sess-%d", i), "write_file")
	}
	session.allowAlwaysMu.Lock()
	live := len(session.allowAlways)
	session.allowAlwaysMu.Unlock()
	if live > acpAllowAlwaysMaxSessions {
		t.Fatalf("acp allowAlways sessions = %d, want <= %d", live, acpAllowAlwaysMaxSessions)
	}
	if !session.isAllowAlways("any-session", "read_file") {
		t.Fatal("global wildcard allowAlways entry \"*\" was evicted")
	}
	newest := fmt.Sprintf("sess-%d", acpAllowAlwaysMaxSessions+15)
	if !session.isAllowAlways(newest, "write_file") {
		t.Fatalf("newest acp allowAlways session %q was evicted", newest)
	}
}

func TestRemoteCodegraphIndexReadyCacheStaysBounded(t *testing.T) {
	const prefix = "test-remote-codegraph-ready-"
	t.Cleanup(func() {
		remoteCodegraphIndexReadyCache.Range(func(k, _ any) bool {
			remoteCodegraphIndexReadyCache.Delete(k)
			return true
		})
	})
	for i := 0; i < remoteCodegraphIndexReadyCacheMax+20; i++ {
		remoteCodegraphRememberIndex(fmt.Sprintf("%s%d", prefix, i))
	}
	live := 0
	remoteCodegraphIndexReadyCache.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > remoteCodegraphIndexReadyCacheMax {
		t.Fatalf("remoteCodegraphIndexReadyCache size = %d, want <= %d", live, remoteCodegraphIndexReadyCacheMax)
	}
	newest := fmt.Sprintf("%s%d", prefix, remoteCodegraphIndexReadyCacheMax+19)
	if _, ok := remoteCodegraphIndexReadyCache.Load(newest); !ok {
		t.Fatalf("newest remoteCodegraphIndexReadyCache entry %q was evicted", newest)
	}
}
