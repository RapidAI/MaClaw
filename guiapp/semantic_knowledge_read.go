package guiapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/enterpriseknowledge"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	semanticTrustedKnowledgeReadAdapter        = "semantic_read_trusted_knowledge"
	semanticTrustedKnowledgeReadImplementation = "trusted-knowledge-read-v1"
	semanticTrustedKnowledgeReadLimit          = 8
	semanticTrustedKnowledgeReadTimeout        = 10 * time.Second
	semanticTrustedKnowledgeMinScore           = 0.25
	semanticTrustedKnowledgeMaxProjectionBytes = 6 * 1024
)

func semanticUnpublishedLegacyKnowledgeReadProvider(registered RegisteredTool) bool {
	for _, provision := range registered.CapabilityProvisions {
		if provision.Capability == tool.CapabilityKnowledgeReadLocal {
			return true
		}
	}
	return false
}

func semanticTrustedKnowledgeReadDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        semanticTrustedKnowledgeReadAdapter,
			"description": "Search the current principal's local knowledge store. Only a query is accepted.",
			"parameters":  semanticTrustedKnowledgeReadInvocationSchema(),
		},
	}
}

func semanticTrustedKnowledgeReadInvocationSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"query": map[string]interface{}{"type": "string"},
		},
		"required":             []string{"query"},
		"additionalProperties": false,
	}
}

func semanticTrustedKnowledgeReadArgsAllowed(args map[string]interface{}) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("trusted_knowledge_read_arguments_rejected")
	}
	raw, ok := args["query"]
	if !ok {
		return "", fmt.Errorf("trusted_knowledge_read_arguments_rejected")
	}
	query, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("trusted_knowledge_read_arguments_rejected")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("trusted_knowledge_read_query_required")
	}
	return query, nil
}

func (h *IMMessageHandler) readTrustedKnowledge(principalID, query string) (string, error) {
	if h == nil {
		return "", fmt.Errorf("trusted_knowledge_read_unavailable")
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return "", fmt.Errorf("trusted_knowledge_read_principal_required")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("trusted_knowledge_read_query_required")
	}
	if h.semanticTrustedKnowledgeRead != nil {
		return h.semanticTrustedKnowledgeRead(principalID, query)
	}
	if h.app == nil {
		return "", fmt.Errorf("trusted_knowledge_read_unavailable")
	}
	store, err := h.app.openKnowledgeStore()
	if err != nil {
		h.app.log("[knowledge] readTrustedKnowledge openKnowledgeStore failed: " + err.Error())
		return "", fmt.Errorf("trusted_knowledge_read_unavailable")
	}
	defer store.Close()
	ctx, cancel := trustedKnowledgeReadContext(knowledgeSearchContext(h.app.knowledgeContext()))
	defer cancel()
	owner, lineage, _ := knowledgeOwnerScope(principalID)
	searchScope := ""
	if trustedDesktopPrincipal(principalID) {
		searchScope = "all"
	}
	results, err := store.Search(ctx, knowledge.SearchOptions{
		Query:             query,
		OwnerID:           owner,
		OwnerLineage:      lineage,
		SearchScope:       searchScope,
		IncludeEmptyOwner: false,
		UseMembership:     true,
		Limit:             semanticTrustedKnowledgeReadLimit,
	})
	if err != nil {
		return "", err
	}
	owned := make([]knowledge.SearchResult, 0, len(results))
	isDesktop := trustedDesktopPrincipal(principalID)
	for _, item := range results {
		if item.Score > 0 && item.Score < semanticTrustedKnowledgeMinScore {
			continue
		}
		if trustedKnowledgeSourceOwned(item.Source, principalID) || (isDesktop && strings.TrimSpace(item.LibraryID) != "") {
			owned = append(owned, item)
		}
	}
	if isDesktop {
		if entResults, entErr := h.app.EnterpriseKnowledgeSearch(query, ""); entErr == nil && len(entResults) > 0 {
			owned = enterpriseknowledge.MergeSearchResults(owned, entResults, semanticTrustedKnowledgeReadLimit, true)
		}
	}
	owned, err = store.AttachSearchNodeContext(ctx, query, owned)
	if err != nil {
		return "", err
	}
	return semanticTrustedKnowledgeReadProjectionWithAssets(owned, store.ImageAssetBaseDir()), nil
}

func trustedKnowledgeReadContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if _, hasDeadline := parent.Deadline(); hasDeadline {
		return parent, func() {}
	}
	return context.WithTimeout(parent, semanticTrustedKnowledgeReadTimeout)
}

func semanticTrustedKnowledgeReadProjection(results []knowledge.SearchResult) string {
	return semanticTrustedKnowledgeReadProjectionWithAssets(results, "")
}

func semanticTrustedKnowledgeReadProjectionWithAssets(results []knowledge.SearchResult, assetBaseDir string) string {
	projected := knowledge.ProjectImageSearchResultsForTool(results)
	if len(projected) == 0 {
		return "No matching knowledge found."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d knowledge hits:\n", len(projected))
	for i, item := range projected {
		if b.Len() >= semanticTrustedKnowledgeMaxProjectionBytes {
			fmt.Fprintf(&b, "\n... (其余 %d 条低优先级命中已省略)", len(projected)-i)
			break
		}
		title := strings.TrimSpace(item.CardTitle)
		if title == "" {
			title = strings.TrimSpace(item.Source.Title)
		}
		if title == "" {
			title = strings.TrimSpace(item.Source.ID)
		}
		if title == "" {
			title = "knowledge hit"
		}
		fmt.Fprintf(&b, "%d. %s\n", i+1, title)
		if body := strings.TrimSpace(knowledge.SearchEvidenceText(item)); body != "" && body != title {
			remaining := semanticTrustedKnowledgeMaxProjectionBytes - b.Len()
			if remaining <= 0 {
				fmt.Fprintf(&b, "\n... (其余 %d 条低优先级命中已省略)", len(projected)-i)
				break
			}
			if len(body) > remaining {
				runes := []rune(body)
				capRunes := remaining / 3
				if capRunes < 40 {
					capRunes = 40
				}
				if len(runes) > capRunes {
					body = string(runes[:capRunes]) + "..."
				}
			}
			fmt.Fprintf(&b, "   %s\n", body)
		}
		if assetBaseDir != "" && (item.NodeType == knowledge.NodeTypeImage || item.Source.Kind == knowledge.SourceKindImage) {
			if embed := knowledge.EmbedImageThumbForSearchResult(results[i], assetBaseDir); embed != nil {
				if marker := knowledge.FormatKBImageMarker(embed); marker != "" {
					fmt.Fprintf(&b, "   %s\n", marker)
				}
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func semanticTrustedKnowledgeReadResultProjection(text string) (string, error) {
	if strings.Contains(text, "[voice_base64") || strings.Contains(text, "[file_base64") {
		return "", fmt.Errorf("trusted_knowledge_read_delivery_token")
	}
	if strings.Contains(text, "knowledge_search") || strings.Contains(text, "knowledge_context_pack") || strings.Contains(text, "knowledge_image_search") {
		return "", fmt.Errorf("trusted_knowledge_read_legacy_name")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("trusted_knowledge_read_empty")
	}
	return text, nil
}
