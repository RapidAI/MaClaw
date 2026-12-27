package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agent/knowledgetool"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

func tuiKnowledgeProjectPath(args map[string]interface{}, scope string) string {
	if p, ok := args["project_path"].(string); ok && strings.TrimSpace(p) != "" {
		return strings.TrimSpace(p)
	}
	if strings.EqualFold(strings.TrimSpace(scope), knowledge.SaveScopeProject) {
		if cwd, err := os.Getwd(); err == nil {
			return strings.TrimSpace(cwd)
		}
	}
	return ""
}

func tuiKnowledgeStringSlice(raw interface{}) []string {
	switch v := raw.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	}
	return nil
}

func tuiKnowledgeFirstString(args map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if s, ok := args[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func tuiKnowledgeBool(args map[string]interface{}, key string, fallback bool) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return fallback
}

func tuiKnowledgeInt(args map[string]interface{}, key string, fallback int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return fallback
}

// toolKnowledgeSearch performs an FTS/hybrid search against the knowledge store.
func (app *TUIApp) toolKnowledgeSearch(args map[string]interface{}) string {
	if app.knowledgeStore == nil {
		return "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"
	}
	query, _ := args["query"].(string)
	if strings.TrimSpace(query) == "" {
		return "Error: query parameter is required"
	}

	opts := knowledgetool.BuildSearchOptions(args, "", "")
	if opts.ProjectPath == "" {
		opts.ProjectPath = tuiKnowledgeProjectPath(args, opts.SearchScope)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	results, err := app.knowledgeStore.Search(ctx, opts)
	if err != nil {
		return fmt.Sprintf("Error: knowledge search failed: %v", err)
	}
	if len(results) == 0 {
		return knowledge.EmptySearchResultMessage
	}
	results = knowledge.ProjectImageSearchResultsForTool(results)
	return formatKnowledgeSearchResults(results)
}

// toolKnowledgeImageSearch searches imported images in the local knowledge store.
func (app *TUIApp) toolKnowledgeImageSearch(args map[string]interface{}) string {
	if app.knowledgeStore == nil {
		return "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"
	}
	query, _ := args["query"].(string)
	if strings.TrimSpace(query) == "" {
		return "Error: query parameter is required"
	}

	opts := knowledgetool.BuildSearchOptions(args, "", "")
	if opts.ProjectPath == "" {
		opts.ProjectPath = tuiKnowledgeProjectPath(args, opts.SearchScope)
	}
	if opts.Limit <= 0 || opts.Limit > 10 {
		opts.Limit = 5
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	results, err := app.knowledgeStore.SearchImages(ctx, knowledge.ImageSearchOptions{SearchOptions: opts})
	if err != nil {
		return fmt.Sprintf("Error: knowledge image search failed: %v", err)
	}
	if len(results) == 0 {
		return knowledge.EmptySearchResultMessage
	}
	results = knowledge.ProjectImageSearchResultsForTool(results)
	return formatKnowledgeSearchResults(results)
}

// toolKnowledgeContextPack builds a citation-backed context bundle under a character budget.
func (app *TUIApp) toolKnowledgeContextPack(args map[string]interface{}) string {
	if app.knowledgeStore == nil {
		return "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"
	}
	query, _ := args["query"].(string)
	if strings.TrimSpace(query) == "" {
		return "Error: query parameter is required"
	}

	searchOpts := knowledgetool.BuildSearchOptions(args, "", "")
	if searchOpts.ProjectPath == "" {
		searchOpts.ProjectPath = tuiKnowledgeProjectPath(args, searchOpts.SearchScope)
	}
	if searchOpts.Limit < 20 {
		searchOpts.Limit = 20
	}

	maxItems := tuiKnowledgeInt(args, "max_items", 8)
	if maxItems <= 0 {
		maxItems = 8
	}
	if maxItems > 30 {
		maxItems = 30
	}
	maxChars := tuiKnowledgeInt(args, "max_chars", 6000)
	if maxChars <= 0 {
		maxChars = 6000
	}
	if maxChars > 20000 {
		maxChars = 20000
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result, err := app.knowledgeStore.ContextPack(ctx, knowledge.ContextPackOptions{
		SearchOptions: searchOpts,
		MaxItems:      maxItems,
		MaxChars:      maxChars,
	})
	if err != nil {
		return fmt.Sprintf("Error: knowledge context pack failed: %v", err)
	}
	if len(result.Items) == 0 {
		return knowledge.EmptyContextPackMessage
	}
	return knowledge.FormatContextPackForLLM(result)
}

// toolKnowledgeSaveText persists the provided text as a new source in the knowledge store.
func (app *TUIApp) toolKnowledgeSaveText(args map[string]interface{}) string {
	if app.knowledgeStore == nil {
		return "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"
	}
	text := tuiKnowledgeFirstString(args, "text", "content")
	if text == "" {
		return "Error: text parameter is required"
	}

	title := tuiKnowledgeFirstString(args, "title")
	topicHint := tuiKnowledgeFirstString(args, "topic_hint")
	saveScope := tuiKnowledgeFirstString(args, "save_scope")
	kind := tuiKnowledgeFirstString(args, "kind")
	labels := tuiKnowledgeStringSlice(args["labels"])
	projectPath := tuiKnowledgeProjectPath(args, saveScope)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	source, err := app.knowledgeStore.SaveText(ctx, knowledge.TextSaveRequest{
		Text:        text,
		Title:       title,
		Kind:        kind,
		TopicHint:   topicHint,
		SaveScope:   saveScope,
		ProjectPath: projectPath,
		Labels:      labels,
		AutoLabels:  tuiKnowledgeBool(args, "auto_labels", len(labels) == 0),
	})
	if err != nil {
		return fmt.Sprintf("Error: failed to save text: %v", err)
	}
	result := fmt.Sprintf("Text saved to knowledge base. Source ID: %s", source.ID)
	if source.Title != "" {
		result += fmt.Sprintf(", Title: %s", source.Title)
	}
	if facts := agent.ClaimsFromText(text, "knowledge save"); len(facts) > 0 {
		for _, fact := range facts {
			app.syncVerifiedFactMemory(fact)
		}
	} else if fact, ok := agent.ExtractSessionFactFromMemoryContent(text); ok {
		app.syncVerifiedFactMemory(fact)
	}
	return result
}

func (app *TUIApp) syncVerifiedFactToStores(fact agent.SessionFact) {
	app.syncVerifiedFactMemory(fact)
	app.syncVerifiedFactKnowledge(fact)
}

func (app *TUIApp) syncVerifiedFactMemory(fact agent.SessionFact) {
	if app == nil || app.memoryStore == nil || strings.TrimSpace(fact.Claim) == "" {
		return
	}
	_ = app.memoryStore.ApplyVerifiedFact(memory.VerifiedFact{
		Entity:   fact.Entity,
		Claim:    fact.Claim,
		Evidence: fact.Evidence,
		Aliases:  append([]string(nil), fact.Aliases...),
	}, "")
}

func (app *TUIApp) syncVerifiedFactKnowledge(fact agent.SessionFact) {
	if app == nil || app.knowledgeStore == nil || strings.TrimSpace(fact.Claim) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if _, err := app.knowledgeStore.ApplyVerifiedFact(ctx, knowledge.VerifiedFactRequest{
		Entity:   fact.Entity,
		Claim:    fact.Claim,
		Evidence: fact.Evidence,
		Aliases:  append([]string(nil), fact.Aliases...),
	}); err != nil {
		log.Printf("[session-facts] knowledge verified-fact sync failed: %v", err)
	}
}

// toolKnowledgeSaveURL fetches the URL content and persists it as a new source.
func (app *TUIApp) toolKnowledgeSaveURL(args map[string]interface{}) string {
	if app.knowledgeStore == nil {
		return "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"
	}
	rawURL := tuiKnowledgeFirstString(args, "url", "link", "href", "uri", "target")
	if rawURL == "" {
		return "Error: url parameter is required"
	}

	topicHint := tuiKnowledgeFirstString(args, "topic_hint")
	saveScope := tuiKnowledgeFirstString(args, "save_scope")
	labels := tuiKnowledgeStringSlice(args["labels"])
	projectPath := tuiKnowledgeProjectPath(args, saveScope)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	source, err := app.knowledgeStore.SaveURL(ctx, knowledge.URLSaveRequest{
		URL:         rawURL,
		TopicHint:   topicHint,
		SaveScope:   saveScope,
		ProjectPath: projectPath,
		Labels:      labels,
		AutoLabels:  tuiKnowledgeBool(args, "auto_labels", len(labels) == 0),
	})
	if err != nil {
		return fmt.Sprintf("Error: failed to save URL: %v", err)
	}
	result := fmt.Sprintf("URL saved to knowledge base. Source ID: %s", source.ID)
	if source.Title != "" {
		result += fmt.Sprintf(", Title: %s", source.Title)
	}
	return result
}

func (app *TUIApp) toolKnowledgeImportDirectory(args map[string]interface{}) string {
	if app.knowledgeStore == nil {
		return "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"
	}
	rootPath := tuiKnowledgeFirstString(args, "root_path", "path", "dir", "directory", "folder", "root")
	if rootPath == "" {
		return "Error: root_path parameter is required"
	}
	action := strings.ToLower(tuiKnowledgeFirstString(args, "action"))
	saveScope := tuiKnowledgeFirstString(args, "save_scope")
	includeExts := tuiKnowledgeStringSlice(args["include_exts"])
	if len(includeExts) == 0 && app.appConfig.KnowledgeIncludeImages {
		includeExts = append(append([]string(nil), knowledge.DefaultIncludeExts...), knowledge.ImageIncludeExts...)
	}
	var maxFileBytes int64
	if mb := tuiKnowledgeInt(args, "max_file_mb", 0); mb > 0 {
		maxFileBytes = int64(mb) * 1024 * 1024
	}
	req := knowledge.NormalizeDirectoryImportRequest(knowledge.DirectoryImportRequest{
		RootPath:     rootPath,
		SaveScope:    saveScope,
		ProjectPath:  tuiKnowledgeProjectPath(args, saveScope),
		TopicHint:    tuiKnowledgeFirstString(args, "topic_hint"),
		Recursive:    tuiKnowledgeBool(args, "recursive", true),
		IncludeExts:  includeExts,
		ExcludeGlobs: tuiKnowledgeStringSlice(args["exclude_globs"]),
		MaxFileBytes: maxFileBytes,
		Labels:       tuiKnowledgeStringSlice(args["labels"]),
		DistillMode:  tuiKnowledgeFirstString(args, "distill_mode"),
		AutoLabels:   tuiKnowledgeBool(args, "auto_labels", false),
		DryRun:       action == "scan",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if action == "scan" {
		scan, err := app.knowledgeStore.ScanDirectory(ctx, req)
		if err != nil {
			return fmt.Sprintf("Error: knowledge directory scan failed: %v", err)
		}
		return fmt.Sprintf("Scanned directory %s: total=%d, queued=%d, skipped=%d", rootPath, scan.TotalFiles, scan.QueuedFiles, scan.SkippedFiles)
	}
	res, err := app.knowledgeStore.ImportDirectory(ctx, req)
	if err != nil {
		return fmt.Sprintf("Error: knowledge directory import failed: %v", err)
	}
	return fmt.Sprintf("Imported directory %s: imported=%d, skipped=%d, duplicate=%d, failed=%d", rootPath, res.ImportedFiles, res.SkippedFiles, res.DuplicateFiles, res.FailedFiles)
}

func (app *TUIApp) toolKnowledgeImportFiles(args map[string]interface{}) string {
	if app.knowledgeStore == nil {
		return "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"
	}
	filePaths := tuiKnowledgeStringSlice(args["file_paths"])
	if len(filePaths) == 0 {
		filePaths = tuiKnowledgeStringSlice(args["paths"])
	}
	if len(filePaths) == 0 {
		filePaths = tuiKnowledgeStringSlice(args["files"])
	}
	if len(filePaths) == 0 {
		if single := tuiKnowledgeFirstString(args, "file_path", "path"); single != "" {
			filePaths = []string{single}
		}
	}
	if len(filePaths) == 0 {
		return "Error: file_paths parameter is required"
	}
	action := strings.ToLower(tuiKnowledgeFirstString(args, "action"))
	saveScope := tuiKnowledgeFirstString(args, "save_scope")
	var maxFileBytes int64
	if mb := tuiKnowledgeInt(args, "max_file_mb", 0); mb > 0 {
		maxFileBytes = int64(mb) * 1024 * 1024
	}
	req := knowledge.DirectoryImportRequest{
		RootPath:     tuiKnowledgeFirstString(args, "root_path"),
		SaveScope:    saveScope,
		ProjectPath:  tuiKnowledgeProjectPath(args, saveScope),
		TopicHint:    tuiKnowledgeFirstString(args, "topic_hint"),
		IncludeExts:  tuiKnowledgeStringSlice(args["include_exts"]),
		ExcludeGlobs: tuiKnowledgeStringSlice(args["exclude_globs"]),
		MaxFileBytes: maxFileBytes,
		Labels:       tuiKnowledgeStringSlice(args["labels"]),
		DistillMode:  tuiKnowledgeFirstString(args, "distill_mode"),
		AutoLabels:   tuiKnowledgeBool(args, "auto_labels", false),
		DryRun:       action == "scan",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if action == "scan" {
		scan, err := app.knowledgeStore.ScanFiles(ctx, req, filePaths)
		if err != nil {
			return fmt.Sprintf("Error: knowledge files scan failed: %v", err)
		}
		return fmt.Sprintf("Scanned %d files: queued=%d, skipped=%d", len(filePaths), scan.QueuedFiles, scan.SkippedFiles)
	}
	res, err := app.knowledgeStore.ImportFiles(ctx, req, filePaths)
	if err != nil {
		return fmt.Sprintf("Error: knowledge files import failed: %v", err)
	}
	return fmt.Sprintf("Imported %d files: imported=%d, skipped=%d, duplicate=%d, failed=%d", len(filePaths), res.ImportedFiles, res.SkippedFiles, res.DuplicateFiles, res.FailedFiles)
}

// formatKnowledgeSearchResults formats search results for terminal/LLM consumption.
// Base64 [KB_IMAGE:...] markers are intentionally omitted in TUI because terminal
// output cannot render inline data URLs.
func formatKnowledgeSearchResults(results []knowledge.SearchResult, _ ...string) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Found %d results:\n\n", len(results)))
	b.WriteString(knowledge.SearchResultsHeader)
	for i, r := range results {
		source := r.Source.Title
		if source == "" {
			source = r.Source.RelativePath
		}
		if source == "" {
			source = r.Source.URI
		}
		text := tuiKnowledgeSnippet(r)
		if text == "" {
			text = "(no snippet)"
		}

		if r.NodeType == knowledge.NodeTypeImage || r.Source.Kind == knowledge.SourceKindImage {
			displayTitle := knowledge.SafeImageDisplayText(source)
			if displayTitle == "" {
				displayTitle = "knowledge image"
			}
			assetID := ""
			if r.Media != nil && knowledge.IsSafeImageAssetID(r.Media.AssetID) {
				assetID = r.Media.AssetID
			} else if knowledge.IsSafeImageAssetID(r.Source.ID) {
				assetID = r.Source.ID
			}
			b.WriteString(fmt.Sprintf("%d. [%.2f] [图片] %s", i+1, r.Score, displayTitle))
			if assetID != "" {
				b.WriteString(fmt.Sprintf(" (asset_id: %s)", assetID))
			}
			b.WriteString(fmt.Sprintf("\n   %s\n", text))
			if cite := knowledge.FormatImageCitationLabel(r); cite != "" {
				b.WriteString(fmt.Sprintf("   引用: %s\n", cite))
			}
		} else {
			b.WriteString(fmt.Sprintf("%d. [%.2f] %s\n   %s\n", i+1, r.Score, source, text))
		}
	}
	return b.String()
}
