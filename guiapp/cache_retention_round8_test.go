package guiapp

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestPetPhraseMemCacheIsBounded(t *testing.T) {
	petPhraseMem.mu.Lock()
	saved := make(map[string]string, len(petPhraseMem.items))
	for k, v := range petPhraseMem.items {
		saved[k] = v
	}
	petPhraseMem.items = map[string]string{}
	petPhraseMem.mu.Unlock()
	t.Cleanup(func() {
		petPhraseMem.mu.Lock()
		petPhraseMem.items = saved
		petPhraseMem.mu.Unlock()
	})

	total := petPhraseMemMaxEntries + 8
	for i := 0; i < total; i++ {
		rememberPetPhrase("voice-a", fmt.Sprintf("line-%d", i), fmt.Sprintf("wav-%d", i))
	}
	petPhraseMem.mu.Lock()
	got := len(petPhraseMem.items)
	petPhraseMem.mu.Unlock()
	if got > petPhraseMemMaxEntries {
		t.Fatalf("pet phrase memory cache grew to %d entries, cap is %d", got, petPhraseMemMaxEntries)
	}
	if got != petPhraseMemMaxEntries {
		t.Fatalf("pet phrase memory cache = %d entries, want cap %d", got, petPhraseMemMaxEntries)
	}
	last := fmt.Sprintf("line-%d", total-1)
	if wav := lookupPetPhrase("voice-a", last); wav == "" {
		t.Fatal("most recently remembered phrase was evicted")
	}
	if wav := lookupPetPhrase("voice-a", "line-0"); wav == "wav-0" {
		t.Fatal("oldest phrase was not evicted")
	}
}

func TestPreviewReelStoreIsBounded(t *testing.T) {
	previewReelStore.mu.Lock()
	savedM := make(map[string]PetPreviewReel, len(previewReelStore.m))
	for k, v := range previewReelStore.m {
		savedM[k] = v
	}
	savedOrder := append([]string(nil), previewReelStore.order...)
	previewReelStore.m = map[string]PetPreviewReel{}
	previewReelStore.order = nil
	previewReelStore.mu.Unlock()
	t.Cleanup(func() {
		previewReelStore.mu.Lock()
		previewReelStore.m = savedM
		previewReelStore.order = savedOrder
		previewReelStore.mu.Unlock()
	})

	total := previewReelStoreMaxEntries + 4
	reel := PetPreviewReel{FrameMS: 80, Frames: []string{"data:image/png;base64,AA", "data:image/png;base64,BB"}}
	for i := 0; i < total; i++ {
		storePreviewReelLocked(fmt.Sprintf("pack-%d\nidle\n", i), reel)
	}
	previewReelStore.mu.Lock()
	got := len(previewReelStore.m)
	_, hasFirst := previewReelStore.m["pack-0\nidle\n"]
	lastKey := fmt.Sprintf("pack-%d\nidle\n", total-1)
	_, hasLast := previewReelStore.m[lastKey]
	if got > previewReelStoreMaxEntries || got != previewReelStoreMaxEntries {
		previewReelStore.mu.Unlock()
		t.Fatalf("preview reel cache = %d entries, want cap %d", got, previewReelStoreMaxEntries)
	}
	if hasFirst {
		previewReelStore.mu.Unlock()
		t.Fatal("oldest preview reel was not evicted")
	}
	if !hasLast {
		previewReelStore.mu.Unlock()
		t.Fatal("most recently stored preview reel was evicted")
	}
	// Updating an existing entry must not push the cache past its cap.
	storePreviewReelLocked(lastKey, PetPreviewReel{FrameMS: 40})
	got = len(previewReelStore.m)
	previewReelStore.mu.Unlock()
	if got != previewReelStoreMaxEntries {
		t.Fatalf("preview reel cache = %d entries after update, want %d", got, previewReelStoreMaxEntries)
	}
}

func TestCloudWorkspaceListingPublishTableIsBounded(t *testing.T) {
	cloudWorkspaceListingPublish.mu.Lock()
	savedGen := cloudWorkspaceListingPublish.gen
	savedSeq := cloudWorkspaceListingPublishSeq
	cloudWorkspaceListingPublish.gen = map[string]uint64{}
	cloudWorkspaceListingPublish.mu.Unlock()
	t.Cleanup(func() {
		cloudWorkspaceListingPublish.mu.Lock()
		cloudWorkspaceListingPublish.gen = savedGen
		cloudWorkspaceListingPublishSeq = savedSeq
		cloudWorkspaceListingPublish.mu.Unlock()
	})

	base := t.TempDir()
	total := cloudWorkspaceListingPublishMaxEntries + 16
	roots := make([]string, total)
	for i := range roots {
		roots[i] = filepath.Join(base, fmt.Sprintf("root-%d", i))
	}
	for _, root := range roots {
		if gen := cloudWorkspaceListingPublishGen(root); gen == 0 {
			t.Fatalf("root %q got zero generation", root)
		}
	}
	cloudWorkspaceListingPublish.mu.Lock()
	got := len(cloudWorkspaceListingPublish.gen)
	cloudWorkspaceListingPublish.mu.Unlock()
	if got > cloudWorkspaceListingPublishMaxEntries || got != cloudWorkspaceListingPublishMaxEntries {
		t.Fatalf("listing publish table = %d entries, want cap %d", got, cloudWorkspaceListingPublishMaxEntries)
	}
	lastRoot := roots[total-1]
	first := cloudWorkspaceListingPublishGen(lastRoot)
	second := cloudWorkspaceListingPublishGen(lastRoot)
	if first == 0 || first != second {
		t.Fatalf("current root generation not stable: %d then %d", first, second)
	}
	cloudWorkspaceListingPublish.mu.Lock()
	_, kept := cloudWorkspaceListingPublish.gen[normalizeProjectSessionPath(lastRoot)]
	cloudWorkspaceListingPublish.mu.Unlock()
	if !kept {
		t.Fatal("most recently used root was evicted")
	}
}

func TestCloudWorkspaceListingPublishEvictionKeepsGenerationUnique(t *testing.T) {
	cloudWorkspaceListingPublish.mu.Lock()
	savedGen := cloudWorkspaceListingPublish.gen
	savedSeq := cloudWorkspaceListingPublishSeq
	cloudWorkspaceListingPublish.gen = map[string]uint64{}
	cloudWorkspaceListingPublish.mu.Unlock()
	t.Cleanup(func() {
		cloudWorkspaceListingPublish.mu.Lock()
		cloudWorkspaceListingPublish.gen = savedGen
		cloudWorkspaceListingPublishSeq = savedSeq
		cloudWorkspaceListingPublish.mu.Unlock()
	})

	root := t.TempDir()
	stale := cloudWorkspaceListingPublishGen(root)
	if stale == 0 {
		t.Fatal("initial listing generation is zero")
	}
	// Simulate the root's generation being evicted by other roots.
	key := normalizeProjectSessionPath(root)
	cloudWorkspaceListingPublish.mu.Lock()
	delete(cloudWorkspaceListingPublish.gen, key)
	cloudWorkspaceListingPublish.mu.Unlock()
	reused := cloudWorkspaceListingPublishGen(root)
	if reused == 0 {
		t.Fatal("reused root got zero generation")
	}
	if reused == stale {
		t.Fatalf("generation collided after eviction: %d", reused)
	}
	// A sync that captured the generation before eviction must not overwrite
	// the index now that the root has been handed a fresh generation.
	manifest := &cloudWorkspaceManifest{Revision: "stale"}
	wrote, err := writeCloudWorkspaceListingIfCurrent(root, stale, manifest)
	if err != nil || wrote {
		t.Fatalf("stale sync after eviction wrote=%v err=%v", wrote, err)
	}
	wrote, err = writeCloudWorkspaceListingIfCurrent(root, reused, &cloudWorkspaceManifest{Revision: "fresh"})
	if err != nil || !wrote {
		t.Fatalf("current sync wrote=%v err=%v", wrote, err)
	}
	listing, err := readCloudWorkspaceListing(root)
	if err != nil || listing == nil || listing.Revision != "fresh" {
		t.Fatalf("listing=%+v err=%v", listing, err)
	}
}
