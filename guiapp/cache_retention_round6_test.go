package guiapp

import (
	"fmt"
	"strings"
	"testing"
)

func TestPluginPromptTurnsStaysBounded(t *testing.T) {
	const prefix = "test-plugin-prompt-turns-"
	pluginPromptMu.Lock()
	saved := make(map[string]*pluginPromptTurn, len(pluginPromptTurns))
	for k, v := range pluginPromptTurns {
		saved[k] = v
	}
	pluginPromptMu.Unlock()
	t.Cleanup(func() {
		pluginPromptMu.Lock()
		pluginPromptTurns = saved
		pluginPromptMu.Unlock()
	})

	for i := 0; i < pluginPromptTurnsMaxEntries+10; i++ {
		st := pluginPromptState(fmt.Sprintf("%s%d", prefix, i))
		if st == nil {
			t.Fatalf("pluginPromptState returned nil for key %d", i)
		}
	}
	pluginPromptMu.Lock()
	live := len(pluginPromptTurns)
	newest := pluginPromptTurns[fmt.Sprintf("%s%d", prefix, pluginPromptTurnsMaxEntries+9)]
	pluginPromptMu.Unlock()
	if live > pluginPromptTurnsMaxEntries {
		t.Fatalf("plugin prompt turns size = %d, want <= %d", live, pluginPromptTurnsMaxEntries)
	}
	if newest == nil {
		t.Fatal("newest plugin prompt turn was evicted")
	}
}

func TestCloudWorkspacePublishGenCacheStaysBounded(t *testing.T) {
	const prefix = "test-cloud-workspace-publish-gen-"
	cloudWorkspaceRunMu.Lock()
	savedGen := make(map[string]uint64, len(cloudWorkspacePublishGen))
	for k, v := range cloudWorkspacePublishGen {
		savedGen[k] = v
	}
	savedSent := make(map[string]map[string][]byte, len(cloudWorkspaceSentSidecar))
	for k, v := range cloudWorkspaceSentSidecar {
		savedSent[k] = v
	}
	cloudWorkspaceRunMu.Unlock()
	t.Cleanup(func() {
		cloudWorkspaceRunMu.Lock()
		cloudWorkspacePublishGen = savedGen
		cloudWorkspaceSentSidecar = savedSent
		cloudWorkspaceRunMu.Unlock()
	})

	oldKey := prefix + "old"
	oldGen := cloudWorkspacePublishGeneration(oldKey)
	if oldGen == 0 {
		t.Fatal("initial publish generation is zero")
	}
	for i := 0; i < cloudWorkspacePublishGenMaxEntries+10; i++ {
		cloudWorkspacePublishGeneration(fmt.Sprintf("%s%d", prefix, i))
	}
	cloudWorkspaceRunMu.Lock()
	live := len(cloudWorkspacePublishGen)
	newestKey := fmt.Sprintf("%s%d", prefix, cloudWorkspacePublishGenMaxEntries+9)
	_, newestKept := cloudWorkspacePublishGen[newestKey]
	delete(cloudWorkspacePublishGen, oldKey) // simulate eviction of an old entry
	cloudWorkspaceRunMu.Unlock()
	if live > cloudWorkspacePublishGenMaxEntries {
		t.Fatalf("cloud workspace publish gen map size = %d, want <= %d", live, cloudWorkspacePublishGenMaxEntries)
	}
	if !newestKept {
		t.Fatal("newest cloud workspace publish generation was evicted")
	}

	rememberCloudWorkspaceSentSidecar(oldKey, "task.json", []byte("stale"), oldGen)
	cloudWorkspaceRunMu.Lock()
	_, staleStored := cloudWorkspaceSentSidecar[oldKey]
	cloudWorkspaceRunMu.Unlock()
	if staleStored {
		t.Fatal("evicted publish generation accepted a stale sidecar")
	}

	newKey := prefix + "new"
	newGen := cloudWorkspacePublishGeneration(newKey)
	rememberCloudWorkspaceSentSidecar(newKey, "task.json", []byte("fresh"), newGen)
	cloudWorkspaceRunMu.Lock()
	sent, freshStored := cloudWorkspaceSentSidecar[newKey]
	storedBytes := string(sent["task.json"])
	cloudWorkspaceRunMu.Unlock()
	if !freshStored || !strings.EqualFold(storedBytes, "fresh") {
		t.Fatalf("fresh sidecar was not remembered: stored=%v bytes=%q", freshStored, storedBytes)
	}
}
