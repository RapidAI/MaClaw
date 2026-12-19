package guiapp

import (
	"fmt"
	"testing"
	"time"
)

func TestKnowledgeImportJobsStayBounded(t *testing.T) {
	base := time.Now().Add(-48 * time.Hour)
	ids := make([]string, 0, knowledgeImportJobsKeep+8)
	for i := 0; i < knowledgeImportJobsKeep+8; i++ {
		id := fmt.Sprintf("kjob-retention-%02d", i)
		ids = append(ids, id)
		knowledgeImportJobs.Store(id, KnowledgeImportJob{
			ID:        id,
			Status:    "completed",
			UpdatedAt: base.Add(time.Duration(i) * time.Second),
		})
		knowledgeImportToastSent.Store(id, struct{}{})
		knowledgeImportProgressLastEmit.Store(id, base)
	}
	activeID := "kjob-retention-active"
	knowledgeImportJobs.Store(activeID, KnowledgeImportJob{
		ID:        activeID,
		Status:    "running",
		UpdatedAt: base,
	})
	t.Cleanup(func() {
		for _, id := range append(ids, activeID) {
			knowledgeImportJobs.Delete(id)
			knowledgeImportToastSent.Delete(id)
			knowledgeImportProgressLastEmit.Delete(id)
		}
	})

	knowledgeImportJobsMu.Lock()
	pruneKnowledgeImportJobsLocked()
	knowledgeImportJobsMu.Unlock()

	if _, ok := knowledgeImportJobs.Load(activeID); !ok {
		t.Fatal("active import job was pruned")
	}
	if _, ok := knowledgeImportJobs.Load(ids[0]); ok {
		t.Fatal("oldest finished import job was not pruned")
	}
	if _, ok := knowledgeImportToastSent.Load(ids[0]); ok {
		t.Fatal("toast marker of a pruned import job was kept")
	}
	if _, ok := knowledgeImportProgressLastEmit.Load(ids[0]); ok {
		t.Fatal("progress throttle of a pruned import job was kept")
	}
	total := 0
	knowledgeImportJobs.Range(func(_, _ any) bool {
		total++
		return true
	})
	if total > knowledgeImportJobsKeep {
		t.Fatalf("import jobs = %d, want <= %d", total, knowledgeImportJobsKeep)
	}
}

func TestDesktopAttachmentCachePrunesExpiredAndCaps(t *testing.T) {
	now := time.Now()
	staleKey := "retention-bot\x00stale-shot"
	keys := make([]string, 0, desktopAttachmentCacheMaxEntries+9)
	keys = append(keys, staleKey)
	desktopAttachmentCache.Store(staleKey, cachedDesktopPicture{
		mime: "image/png",
		data: "old",
		at:   now.Add(-2 * desktopAttachmentTTL),
	})
	for i := 0; i < desktopAttachmentCacheMaxEntries+8; i++ {
		key := fmt.Sprintf("retention-bot\x00fresh-%02d", i)
		keys = append(keys, key)
		desktopAttachmentCache.Store(key, cachedDesktopPicture{
			mime: "image/png",
			data: "fresh",
			at:   now,
		})
	}
	t.Cleanup(func() {
		for _, key := range keys {
			desktopAttachmentCache.Delete(key)
		}
	})

	pruneDesktopAttachmentCache(now)

	if _, ok := desktopAttachmentCache.Load(staleKey); ok {
		t.Fatal("expired attachment stayed cached")
	}
	live := 0
	desktopAttachmentCache.Range(func(_, value any) bool {
		pic, ok := value.(cachedDesktopPicture)
		if ok && now.Sub(pic.at) <= desktopAttachmentTTL {
			live++
		}
		return true
	})
	if live >= desktopAttachmentCacheMaxEntries {
		t.Fatalf("live attachments = %d, want < %d", live, desktopAttachmentCacheMaxEntries)
	}
}

func TestFileCompanionDiscussionNoteCacheStaysBounded(t *testing.T) {
	keys := make([]string, 0, fileCompanionDiscussionNoteCacheCap+16)
	for i := 0; i < fileCompanionDiscussionNoteCacheCap+16; i++ {
		key := fmt.Sprintf("retention-note-cache\x00doc-%02d", i)
		keys = append(keys, key)
		fileCompanionDiscussionNoteCache.Store(key, fileCompanionDiscussionNoteCacheHit{notes: []byte("[]")})
	}
	newest := keys[len(keys)-1]
	t.Cleanup(func() {
		for _, key := range keys {
			fileCompanionDiscussionNoteCache.Delete(key)
		}
	})

	fileCompanionDiscussionNoteCacheMu.Lock()
	pruneFileCompanionDiscussionNoteCacheLocked(newest)
	fileCompanionDiscussionNoteCacheMu.Unlock()

	count := 0
	fileCompanionDiscussionNoteCache.Range(func(_, _ any) bool {
		count++
		return true
	})
	if count > fileCompanionDiscussionNoteCacheCap {
		t.Fatalf("cached note documents = %d, want <= %d", count, fileCompanionDiscussionNoteCacheCap)
	}
	if _, ok := fileCompanionDiscussionNoteCache.Load(newest); !ok {
		t.Fatal("newest cached note document was evicted")
	}
}

func TestFileCompanionShareDiscussionStatePrunesAgedEntries(t *testing.T) {
	savedReplies := fileCompanionShareDiscussionReplies
	savedFailures := fileCompanionShareDiscussionFailures
	savedReady := fileCompanionShareDiscussionReady
	fileCompanionShareDiscussionReplies = map[string][]time.Time{}
	fileCompanionShareDiscussionFailures = map[string]time.Time{}
	fileCompanionShareDiscussionReady = map[string]fileCompanionShareDiscussionReadyReply{}
	t.Cleanup(func() {
		fileCompanionShareDiscussionReplies = savedReplies
		fileCompanionShareDiscussionFailures = savedFailures
		fileCompanionShareDiscussionReady = savedReady
	})

	now := time.Now()
	fileCompanionShareDiscussionReplies["token-old"] = []time.Time{now.Add(-2 * time.Hour)}
	fileCompanionShareDiscussionReplies["token-mixed"] = []time.Time{now.Add(-2 * time.Hour), now.Add(-time.Minute)}
	fileCompanionShareDiscussionFailures["token-old|n1"] = now.Add(-48 * time.Hour)
	fileCompanionShareDiscussionFailures["token-fresh|n1"] = now.Add(-time.Minute)
	fileCompanionShareDiscussionReady["token-old|n1"] = fileCompanionShareDiscussionReadyReply{Text: "old", At: now.Add(-fileCompanionShareDiscussionReadyTTL - time.Minute)}
	fileCompanionShareDiscussionReady["token-fresh|n1"] = fileCompanionShareDiscussionReadyReply{Text: "fresh", At: now.Add(-time.Minute)}

	pruneFileCompanionShareDiscussionState(now)

	if _, ok := fileCompanionShareDiscussionReplies["token-old"]; ok {
		t.Fatal("empty aged reply budget was kept")
	}
	if got := fileCompanionShareDiscussionReplies["token-mixed"]; len(got) != 1 || now.Sub(got[0]) >= time.Hour {
		t.Fatalf("mixed reply budget = %+v, want only the recent attempt", got)
	}
	if _, ok := fileCompanionShareDiscussionFailures["token-old|n1"]; ok {
		t.Fatal("aged share discussion failure was kept")
	}
	if _, ok := fileCompanionShareDiscussionFailures["token-fresh|n1"]; !ok {
		t.Fatal("fresh share discussion failure was pruned")
	}
	if _, ok := fileCompanionShareDiscussionReady["token-old|n1"]; ok {
		t.Fatal("expired ready reply was kept")
	}
	if _, ok := fileCompanionShareDiscussionReady["token-fresh|n1"]; !ok {
		t.Fatal("fresh ready reply was pruned")
	}

	fileCompanionShareDiscussionReplies["token-budget"] = []time.Time{now.Add(-2 * time.Hour)}
	if !fileCompanionShareDiscussionBudget("token-budget", now) {
		t.Fatal("aged reply budget should allow an answer")
	}
	if _, ok := fileCompanionShareDiscussionReplies["token-budget"]; ok {
		t.Fatal("budget check kept an empty token entry")
	}
}
