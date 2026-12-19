package guiapp

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
)

func TestSkillMarketMintedForHubUserStaysBounded(t *testing.T) {
	skillMarketMintedMu.Lock()
	saved := make(map[string]string, len(skillMarketMintedForHubUser))
	for key, value := range skillMarketMintedForHubUser {
		saved[key] = value
	}
	savedOrder := append([]string(nil), skillMarketMintedOrder...)
	skillMarketMintedForHubUser = map[string]string{}
	skillMarketMintedOrder = nil
	skillMarketMintedMu.Unlock()
	t.Cleanup(func() {
		skillMarketMintedMu.Lock()
		skillMarketMintedForHubUser = saved
		skillMarketMintedOrder = savedOrder
		skillMarketMintedMu.Unlock()
	})

	const prefix = "sm2.test-skillmarket-cache-"
	for i := 0; i < skillMarketMintedCacheMax+10; i++ {
		rememberSkillMarketMint("hub-user", fmt.Sprintf("%s%d", prefix, i))
	}
	skillMarketMintedMu.Lock()
	gotLen := len(skillMarketMintedForHubUser)
	skillMarketMintedMu.Unlock()
	if gotLen > skillMarketMintedCacheMax {
		t.Fatalf("minted token map size = %d, want <= %d", gotLen, skillMarketMintedCacheMax)
	}
	newest := fmt.Sprintf("%s%d", prefix, skillMarketMintedCacheMax+9)
	if !skillMarketMintMatchesHubUser("hub-user", newest) {
		t.Fatal("newest minted token was evicted or mismatched")
	}
	if skillMarketMintMatchesHubUser("hub-user", prefix+"0") {
		t.Fatal("oldest minted token should have been evicted")
	}
}

func TestCodingHintCachesStayBounded(t *testing.T) {
	root := t.TempDir()
	const prefix = "test-coding-hint-cache-"
	t.Cleanup(func() {
		codingHintCacheMu.Lock()
		for key := range codingFrameworkHintCache {
			if strings.Contains(key, prefix) {
				delete(codingFrameworkHintCache, key)
			}
		}
		for key := range codingLanguageHintCache {
			if strings.Contains(key, prefix) {
				delete(codingLanguageHintCache, key)
			}
		}
		codingHintCacheMu.Unlock()
	})

	for i := 0; i < codingHintCacheMaxEntries+20; i++ {
		dir := filepath.Join(root, fmt.Sprintf("%s%d", prefix, i))
		_ = inferCodingProjectLanguage(dir)
		_ = inferCodingFrameworks(dir, nil)
	}
	newest := filepath.Join(root, fmt.Sprintf("%s%d", prefix, codingHintCacheMaxEntries+19))
	_ = inferCodingProjectLanguage(newest)
	_ = inferCodingFrameworks(newest, nil)
	codingHintCacheMu.Lock()
	frameworkLen := len(codingFrameworkHintCache)
	languageLen := len(codingLanguageHintCache)
	_, hasFrameworkNewest := codingFrameworkHintCache[newest]
	_, hasLanguageNewest := codingLanguageHintCache[newest]
	codingHintCacheMu.Unlock()
	if frameworkLen > codingHintCacheMaxEntries {
		t.Fatalf("framework hint cache size = %d, want <= %d", frameworkLen, codingHintCacheMaxEntries)
	}
	if languageLen > codingHintCacheMaxEntries {
		t.Fatalf("language hint cache size = %d, want <= %d", languageLen, codingHintCacheMaxEntries)
	}
	if !hasFrameworkNewest || !hasLanguageNewest {
		t.Fatal("newest project hints were evicted")
	}
}

func TestCodingHooksCacheStaysBounded(t *testing.T) {
	root := t.TempDir()
	const prefix = "test-coding-hooks-cache-"
	t.Cleanup(func() {
		codingHooksCacheMu.Lock()
		for key := range codingHooksCache {
			if strings.Contains(key, prefix) {
				delete(codingHooksCache, key)
			}
		}
		codingHooksCacheMu.Unlock()
	})

	for i := 0; i < codingHooksCacheMaxEntries+20; i++ {
		dir := filepath.Join(root, fmt.Sprintf("%s%d", prefix, i))
		_ = loadCodingWorkbenchHooks(dir)
	}
	newest := filepath.Join(root, fmt.Sprintf("%s%d", prefix, codingHooksCacheMaxEntries+19))
	_ = loadCodingWorkbenchHooks(newest)
	codingHooksCacheMu.Lock()
	gotLen := len(codingHooksCache)
	_, hasNewest := codingHooksCache[newest]
	codingHooksCacheMu.Unlock()
	if gotLen > codingHooksCacheMaxEntries {
		t.Fatalf("coding hooks cache size = %d, want <= %d", gotLen, codingHooksCacheMaxEntries)
	}
	if !hasNewest {
		t.Fatal("newest coding hooks entry was evicted")
	}
}

func TestAgentsInstructionsCacheStaysBounded(t *testing.T) {
	agentsInstructionsCacheMu.Lock()
	saved := make(map[string]agentsInstructionsCacheEntry, len(agentsInstructionsCache))
	for key, value := range agentsInstructionsCache {
		saved[key] = value
	}
	agentsInstructionsCache = map[string]agentsInstructionsCacheEntry{}
	agentsInstructionsCacheMu.Unlock()
	t.Cleanup(func() {
		agentsInstructionsCacheMu.Lock()
		agentsInstructionsCache = saved
		agentsInstructionsCacheMu.Unlock()
	})

	base := time.Now()
	for i := 0; i < agentsInstructionsCacheMaxEntries+10; i++ {
		key := fmt.Sprintf("test-agents-cache-%d", i)
		agentsInstructionsCacheMu.Lock()
		storeAgentsInstructionsCacheLocked(key, agentsInstructionsCacheEntry{
			sig:      "sig",
			content:  "content",
			sources:  []string{"AGENTS.md"},
			cachedAt: base.Add(time.Duration(i) * time.Second),
		})
		agentsInstructionsCacheMu.Unlock()
	}
	agentsInstructionsCacheMu.Lock()
	gotLen := len(agentsInstructionsCache)
	_, hasNewest := agentsInstructionsCache[fmt.Sprintf("test-agents-cache-%d", agentsInstructionsCacheMaxEntries+9)]
	_, hasOldest := agentsInstructionsCache["test-agents-cache-0"]
	agentsInstructionsCacheMu.Unlock()
	if gotLen > agentsInstructionsCacheMaxEntries {
		t.Fatalf("agents instructions cache size = %d, want <= %d", gotLen, agentsInstructionsCacheMaxEntries)
	}
	if !hasNewest {
		t.Fatal("newest agents instructions entry was evicted")
	}
	if hasOldest {
		t.Fatal("oldest agents instructions entry should have been evicted")
	}
}

func TestSkillMarkdownProcedureCacheStaysBounded(t *testing.T) {
	skillMarkdownProcedureCacheMu.Lock()
	saved := make(map[string]skillMarkdownProcedureCacheEntry, len(skillMarkdownProcedureCache))
	for key, value := range skillMarkdownProcedureCache {
		saved[key] = value
	}
	skillMarkdownProcedureCache = map[string]skillMarkdownProcedureCacheEntry{}
	skillMarkdownProcedureCacheMu.Unlock()
	t.Cleanup(func() {
		skillMarkdownProcedureCacheMu.Lock()
		skillMarkdownProcedureCache = saved
		skillMarkdownProcedureCacheMu.Unlock()
	})

	base := time.Now()
	for i := 0; i < skillMarkdownProcedureCacheMaxEntries+10; i++ {
		key := fmt.Sprintf("test-skill-procedure-cache-%d", i)
		skillMarkdownProcedureCacheMu.Lock()
		storeSkillMarkdownProcedureCacheLocked(key, skillMarkdownProcedureCacheEntry{
			path:     key,
			guided:   true,
			cachedAt: base.Add(time.Duration(i) * time.Second),
		})
		skillMarkdownProcedureCacheMu.Unlock()
	}
	skillMarkdownProcedureCacheMu.Lock()
	gotLen := len(skillMarkdownProcedureCache)
	_, hasNewest := skillMarkdownProcedureCache[fmt.Sprintf("test-skill-procedure-cache-%d", skillMarkdownProcedureCacheMaxEntries+9)]
	_, hasOldest := skillMarkdownProcedureCache["test-skill-procedure-cache-0"]
	skillMarkdownProcedureCacheMu.Unlock()
	if gotLen > skillMarkdownProcedureCacheMaxEntries {
		t.Fatalf("skill markdown procedure cache size = %d, want <= %d", gotLen, skillMarkdownProcedureCacheMaxEntries)
	}
	if !hasNewest {
		t.Fatal("newest skill markdown procedure entry was evicted")
	}
	if hasOldest {
		t.Fatal("oldest skill markdown procedure entry should have been evicted")
	}
}

func TestRepairDraftReadCacheStaysBounded(t *testing.T) {
	repairDraftReadCacheMu.Lock()
	saved := make(map[string]repairDraftCacheEntry, len(repairDraftReadCache))
	for key, value := range repairDraftReadCache {
		saved[key] = value
	}
	repairDraftReadCache = map[string]repairDraftCacheEntry{}
	repairDraftReadCacheMu.Unlock()
	t.Cleanup(func() {
		repairDraftReadCacheMu.Lock()
		repairDraftReadCache = saved
		repairDraftReadCacheMu.Unlock()
	})

	now := time.Now()
	base := now.Add(-time.Hour)
	for i := 0; i < repairDraftReadCacheMaxEntries+10; i++ {
		key := fmt.Sprintf("test-repair-draft-cache-%d", i)
		repairDraftReadCacheMu.Lock()
		storeRepairDraftReadCacheLocked(key, repairDraftCacheEntry{
			size:     int64(i),
			draft:    cskill.RepairDraft{},
			cachedAt: base.Add(time.Duration(i) * time.Second),
		})
		repairDraftReadCacheMu.Unlock()
	}
	repairDraftReadCacheMu.Lock()
	gotLen := len(repairDraftReadCache)
	_, hasNewest := repairDraftReadCache[fmt.Sprintf("test-repair-draft-cache-%d", repairDraftReadCacheMaxEntries+9)]
	_, hasOldest := repairDraftReadCache["test-repair-draft-cache-0"]
	repairDraftReadCacheMu.Unlock()
	if gotLen > repairDraftReadCacheMaxEntries {
		t.Fatalf("repair draft read cache size = %d, want <= %d", gotLen, repairDraftReadCacheMaxEntries)
	}
	if !hasNewest {
		t.Fatal("newest repair draft entry was evicted")
	}
	if hasOldest {
		t.Fatal("oldest repair draft entry should have been evicted")
	}
}

func TestPptxExternalPreviewDecksStayBounded(t *testing.T) {
	const prefix = "test-pptx-external-preview-"
	t.Cleanup(func() {
		pptxExternalPreviewDecks.Range(func(key, _ any) bool {
			if name, _ := key.(string); strings.HasPrefix(name, prefix) {
				pptxExternalPreviewDecks.Delete(key)
			}
			return true
		})
	})
	for i := 0; i < pptxExternalPreviewDecksMaxEntries+20; i++ {
		rememberPptxExternalPreviewDeck(fmt.Sprintf("%s%d", prefix, i), fmt.Sprintf("deck-%d.pptx", i))
	}
	count := 0
	pptxExternalPreviewDecks.Range(func(_, _ any) bool {
		count++
		return true
	})
	if count > pptxExternalPreviewDecksMaxEntries {
		t.Fatalf("pptx external preview decks size = %d, want <= %d", count, pptxExternalPreviewDecksMaxEntries)
	}
	newestKey := fmt.Sprintf("%s%d", prefix, pptxExternalPreviewDecksMaxEntries+19)
	if _, ok := pptxExternalPreviewDecks.Load(newestKey); !ok {
		t.Fatal("newest pptx external preview deck was evicted")
	}
}

func TestTaskFileReadsStayBounded(t *testing.T) {
	taskFileReadsMu.Lock()
	saved := make(map[string]taskFileReadEntry, len(taskFileReads))
	for key, value := range taskFileReads {
		saved[key] = value
	}
	taskFileReads = map[string]taskFileReadEntry{}
	taskFileReadsMu.Unlock()
	t.Cleanup(func() {
		taskFileReadsMu.Lock()
		taskFileReads = saved
		taskFileReadsMu.Unlock()
	})

	base := time.Now().Add(-time.Hour)
	for i := 0; i < taskFileReadsMaxEntries+20; i++ {
		storeTaskFileRead(fmt.Sprintf("test-task-file-read-%d", i), fmt.Sprintf("sum-%d", i), base.Add(time.Duration(i)*time.Second))
	}
	taskFileReadsMu.Lock()
	gotLen := len(taskFileReads)
	taskFileReadsMu.Unlock()
	if gotLen > taskFileReadsMaxEntries {
		t.Fatalf("task file read cache size = %d, want <= %d", gotLen, taskFileReadsMaxEntries)
	}
	newestKey := fmt.Sprintf("test-task-file-read-%d", taskFileReadsMaxEntries+19)
	if sum, ok := lookupTaskFileRead(newestKey); !ok || sum != fmt.Sprintf("sum-%d", taskFileReadsMaxEntries+19) {
		t.Fatalf("newest task file read entry missing or wrong: ok=%v sum=%q", ok, sum)
	}
	if _, ok := lookupTaskFileRead("test-task-file-read-0"); ok {
		t.Fatal("oldest task file read entry should have been evicted")
	}
}

func TestExpertTitleSettledSetStaysBounded(t *testing.T) {
	expertTitleSettledMu.Lock()
	saved := make(map[string]struct{}, len(expertTitleSettled))
	for key, value := range expertTitleSettled {
		saved[key] = value
	}
	savedOrder := append([]string(nil), expertTitleSettledOrder...)
	expertTitleSettled = map[string]struct{}{}
	expertTitleSettledOrder = nil
	expertTitleSettledMu.Unlock()
	t.Cleanup(func() {
		expertTitleSettledMu.Lock()
		expertTitleSettled = saved
		expertTitleSettledOrder = savedOrder
		expertTitleSettledMu.Unlock()
	})

	for i := 0; i < expertTitleSettledMaxEntries+10; i++ {
		markExpertTitleSettled(fmt.Sprintf("test-expert-title-settled-%d", i))
	}
	expertTitleSettledMu.Lock()
	gotLen := len(expertTitleSettled)
	expertTitleSettledMu.Unlock()
	if gotLen > expertTitleSettledMaxEntries {
		t.Fatalf("expert title settled set size = %d, want <= %d", gotLen, expertTitleSettledMaxEntries)
	}
	if !expertTitleSettledAlready(fmt.Sprintf("test-expert-title-settled-%d", expertTitleSettledMaxEntries+9)) {
		t.Fatal("newest expert title settled entry was evicted")
	}
	if expertTitleSettledAlready("test-expert-title-settled-0") {
		t.Fatal("oldest expert title settled entry should have been evicted")
	}
}
