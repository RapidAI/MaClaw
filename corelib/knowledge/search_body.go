package knowledge

import (
	"context"
	"sort"
	"strings"
)

const searchBodyWindowRunes = 360

// searchBodyStoredNodeTokenBudget is one chunk plus the overlap the splitter
// may leave on a child. estimateTokens counts about two runes per token.
const searchBodyStoredNodeTokenBudget = targetTextNodeTokens + chunkOverlapTokens

// searchBodyStoredNodeWindowRunes is the query-centered window for a stored
// node larger than one chunk. It matches the whole-text budget so a node one
// rune over that budget is not cut shorter than a node that still fits.
const searchBodyStoredNodeWindowRunes = (searchBodyStoredNodeTokenBudget - 1) * 2

// searchResultTypeBonus preserves the historical auto-route thresholds after
// relevance scores stopped carrying type-specific adjustments.
func searchResultTypeBonus(resultType string) float64 {
	switch strings.ToLower(strings.TrimSpace(resultType)) {
	case "card":
		return 0.30
	case "fact":
		return 0.18
	case "node":
		return 0.08
	default:
		return 0
	}
}

// searchBodyScore compares lexical, vector, and fused scores without inventing
// a type-bonus adjustment. Type priority belongs only in tie-breaking.
func searchBodyScore(result SearchResult) float64 {
	return result.Score
}

// searchBodyKey is the carrier a hit belongs to. A table row wins over a node.
// Cards and facts with neither id are not a default-search body.
func searchBodyKey(result SearchResult) string {
	if rowID := strings.TrimSpace(result.RowID); rowID != "" {
		return "row:" + rowID
	}
	if nodeID := strings.TrimSpace(result.NodeID); nodeID != "" {
		return "node:" + nodeID
	}
	return ""
}

type searchBodyGroup struct {
	key         string
	score       float64
	seen        bool
	hasBody     bool
	body        SearchResult
	hasCard     bool
	card        SearchResult
	hasFact     bool
	fact        SearchResult
	hasFallback bool
	fallback    SearchResult
}

func (g *searchBodyGroup) add(result SearchResult) {
	score := searchBodyScore(result)
	if !g.seen || score > g.score {
		g.score = score
		g.seen = true
	}
	if !g.hasFallback {
		g.fallback = result
		g.hasFallback = true
	}
	switch result.ResultType {
	case "table_row":
		if !g.hasBody || searchBodyScore(g.body) < score {
			g.body = result
			g.hasBody = true
		}
	case "node":
		if strings.HasPrefix(g.key, "row:") {
			return
		}
		if !g.hasBody || searchBodyScore(g.body) < score {
			g.body = result
			g.hasBody = true
		}
	case "card":
		if !g.hasCard || searchBodyScore(g.card) < score {
			g.card = result
			g.hasCard = true
		}
	case "fact":
		if !g.hasFact || searchBodyScore(g.fact) < score {
			g.fact = result
			g.hasFact = true
		}
	}
}

func (g searchBodyGroup) result() SearchResult {
	out := g.fallback
	if g.hasBody {
		out = g.body
	}
	if strings.HasPrefix(g.key, "row:") {
		out.ResultType = "table_row"
		if !g.hasBody {
			out.Snippet = ""
			out.Summary = ""
		}
	} else if strings.HasPrefix(g.key, "node:") {
		out.ResultType = "node"
		if !g.hasBody {
			out.Snippet = ""
			out.Summary = ""
		}
	}
	out.Score = g.score
	if g.hasCard {
		if g.card.CardID != "" {
			out.CardID = g.card.CardID
		}
		if title := strings.TrimSpace(g.card.CardTitle); title != "" {
			out.CardTitle = title
		}
		if claim := strings.TrimSpace(g.card.Claim); claim != "" {
			out.Claim = claim
		}
		out = fillSearchBodyProvenance(out, g.card)
	}
	if g.hasFact {
		if g.fact.FactID != "" {
			out.FactID = g.fact.FactID
		}
		if out.CardID == "" {
			out.CardID = g.fact.CardID
		}
		if strings.TrimSpace(g.fact.Subject) != "" {
			out.Subject = g.fact.Subject
			out.Predicate = g.fact.Predicate
			out.Object = g.fact.Object
		}
		if strings.TrimSpace(out.Claim) == "" {
			out.Claim = strings.TrimSpace(g.fact.Claim)
		}
		if strings.TrimSpace(out.CardTitle) == "" {
			out.CardTitle = strings.TrimSpace(g.fact.CardTitle)
		}
		out = fillSearchBodyProvenance(out, g.fact)
	}
	out.Citation = formatResultCitation(out)
	return out
}

func fillSearchBodyProvenance(out, from SearchResult) SearchResult {
	if out.NodeID == "" {
		out.NodeID = from.NodeID
	}
	if out.RowID == "" {
		out.RowID = from.RowID
	}
	if out.Source.ID == "" {
		out.Source = from.Source
	}
	if out.Page == 0 {
		out.Page = from.Page
	}
	if out.SheetName == "" {
		out.SheetName = from.SheetName
	}
	if out.NodeTitle == "" {
		out.NodeTitle = from.NodeTitle
	}
	if out.NodeType == "" {
		out.NodeType = from.NodeType
	}
	if out.RowIndex == 0 {
		out.RowIndex = from.RowIndex
	}
	if out.RowRange == "" {
		out.RowRange = from.RowRange
	}
	if out.ColRange == "" {
		out.ColRange = from.ColRange
	}
	if out.TableID == "" {
		out.TableID = from.TableID
	}
	if out.LibraryID == "" {
		out.LibraryID = from.LibraryID
	}
	return out
}

// collapseSearchBodies keeps one hit per row or node. Standalone cards and
// facts remain searchable when legacy or imported data has no body association.
func collapseSearchBodies(results []SearchResult) []SearchResult {
	if len(results) == 0 {
		return results
	}
	order := make([]string, 0, len(results))
	groups := make(map[string]*searchBodyGroup, len(results))
	for _, result := range results {
		key := searchBodyKey(result)
		if key == "" {
			key = embeddingResultKey(result)
			if key == "node:" {
				key = result.ResultType + ":" + result.Citation
			}
		}
		group, ok := groups[key]
		if !ok {
			group = &searchBodyGroup{key: key}
			groups[key] = group
			order = append(order, key)
		}
		group.add(result)
	}
	out := make([]SearchResult, 0, len(order))
	for _, key := range order {
		out = append(out, groups[key].result())
	}
	return out
}

func sortSearchResultsByBodyScore(results []SearchResult) {
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		return results[i].Citation < results[j].Citation
	})
}

const knowledgeHydrateBatchSize = 200

func (s *SQLiteStore) loadStoredNodeTextsBatch(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if s == nil || s.db == nil || len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += knowledgeHydrateBatchSize {
		end := start + knowledgeHydrateBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(text, '') FROM document_nodes WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, text string
			if err := rows.Scan(&id, &text); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = strings.TrimSpace(text)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func (s *SQLiteStore) loadStoredRowTextsBatch(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if s == nil || s.db == nil || len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += knowledgeHydrateBatchSize {
		end := start + knowledgeHydrateBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(row_text, '') FROM kb_rows WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, text string
			if err := rows.Scan(&id, &text); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = strings.TrimSpace(text)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func (s *SQLiteStore) hydrateCollapsedBodyText(ctx context.Context, query string, results []SearchResult) error {
	if s == nil || s.db == nil || len(results) == 0 {
		return nil
	}
	var nodeIDs, rowIDs []string
	var seenNodes, seenRows map[string]struct{}
	for i := range results {
		switch results[i].ResultType {
		case "node":
			// Filled before the limit so rerank can see a hit that arrived
			// without text. The page replaces any highlight afterwards.
			if strings.TrimSpace(results[i].Snippet) != "" {
				continue
			}
			id := strings.TrimSpace(results[i].NodeID)
			if id == "" {
				continue
			}
			if seenNodes == nil {
				seenNodes = make(map[string]struct{})
			}
			if _, ok := seenNodes[id]; !ok {
				seenNodes[id] = struct{}{}
				nodeIDs = append(nodeIDs, id)
			}
		case "table_row":
			if strings.TrimSpace(results[i].Summary) != "" || strings.TrimSpace(results[i].Snippet) != "" {
				continue
			}
			id := strings.TrimSpace(results[i].RowID)
			if id == "" {
				continue
			}
			if seenRows == nil {
				seenRows = make(map[string]struct{})
			}
			if _, ok := seenRows[id]; !ok {
				seenRows[id] = struct{}{}
				rowIDs = append(rowIDs, id)
			}
		}
	}
	var nodeTexts map[string]string
	if len(nodeIDs) > 0 {
		var err error
		nodeTexts, err = s.loadStoredNodeTextsBatch(ctx, nodeIDs)
		if err != nil {
			return err
		}
	}
	var rowTexts map[string]string
	if len(rowIDs) > 0 {
		var err error
		rowTexts, err = s.loadStoredRowTextsBatch(ctx, rowIDs)
		if err != nil {
			return err
		}
	}
	for i := range results {
		switch results[i].ResultType {
		case "node":
			if strings.TrimSpace(results[i].Snippet) != "" {
				continue
			}
			id := strings.TrimSpace(results[i].NodeID)
			if id == "" {
				continue
			}
			text := nodeTexts[id]
			if text == "" {
				continue
			}
			results[i].Snippet = searchBodyTextWindow(text, query)
		case "table_row":
			if strings.TrimSpace(results[i].Summary) != "" || strings.TrimSpace(results[i].Snippet) != "" {
				continue
			}
			id := strings.TrimSpace(results[i].RowID)
			if id == "" {
				continue
			}
			text, ok := rowTexts[id]
			if !ok {
				continue
			}
			results[i].Summary = text
			results[i].Snippet = text
		}
	}
	return nil
}

// attachStoredNodeText replaces a page hit's highlight with the stored node.
// A chunk that fits is returned whole. A larger unsplit node keeps a
// query-centered window of the same budget. Empty chunk parents stay as they are.
// loaded is node id → excerpt already read in this search. A hit in that map
// is not queried again. An empty excerpt leaves the highlight in place.
func (s *SQLiteStore) attachStoredNodeText(ctx context.Context, query string, results []SearchResult, loaded map[string]string) error {
	if s == nil || s.db == nil || len(results) == 0 {
		return nil
	}
	var missingIDs []string
	var seenMissing map[string]struct{}
	for i := range results {
		if results[i].ResultType != "node" {
			continue
		}
		id := strings.TrimSpace(results[i].NodeID)
		if id == "" {
			continue
		}
		if loaded != nil {
			if _, ok := loaded[id]; ok {
				continue
			}
		}
		if seenMissing == nil {
			seenMissing = make(map[string]struct{})
		}
		if _, ok := seenMissing[id]; !ok {
			seenMissing[id] = struct{}{}
			missingIDs = append(missingIDs, id)
		}
	}
	var fetched map[string]string
	if len(missingIDs) > 0 {
		var err error
		fetched, err = s.loadStoredNodeTextsBatch(ctx, missingIDs)
		if err != nil {
			return err
		}
	}
	for i := range results {
		if results[i].ResultType != "node" {
			continue
		}
		id := strings.TrimSpace(results[i].NodeID)
		if id == "" {
			continue
		}
		if loaded != nil {
			if excerpt, ok := loaded[id]; ok {
				if excerpt != "" {
					results[i].Snippet = excerpt
				}
				continue
			}
		}
		text, ok := fetched[id]
		if !ok || text == "" {
			if loaded != nil {
				loaded[id] = ""
			}
			continue
		}
		excerpt := storedNodeExcerpt(text, query)
		results[i].Snippet = excerpt
		if loaded != nil {
			loaded[id] = excerpt
		}
	}
	return nil
}

// storedNodeExcerpt is the stored node when it fits in one chunk, otherwise a
// query-centered window of that same budget.
func storedNodeExcerpt(text, query string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if estimateTokens(text) <= searchBodyStoredNodeTokenBudget {
		return text
	}
	return searchBodyTextWindowLimit(text, query, searchBodyStoredNodeWindowRunes)
}

// AttachSearchNodeContext adds neighboring chunk text for a model-facing read.
// A hit with no parent already carries its stored node from Search, so this
// does not read it again. Header search does not call this, and the neighbor
// text is the stored sibling rather than the short context-pack window.
func (s *SQLiteStore) AttachSearchNodeContext(ctx context.Context, query string, results []SearchResult) ([]SearchResult, error) {
	if s == nil || len(results) == 0 {
		return results, nil
	}
	// Neighbor text is read after Search has already consulted the library.
	// The caller's deadline ending during that extra read leaves the hits in
	// place. A live-context SQL error is still a failed read.
	if ctx != nil && ctx.Err() != nil {
		return results, nil
	}
	expanded, _, err := s.expandNodeContext(ctx, query, results, true)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return results, nil
		}
		return nil, err
	}
	return expanded, nil
}

func searchBodyTextWindow(text, query string) string {
	return searchBodyTextWindowLimit(text, query, searchBodyWindowRunes)
}

func searchBodyTextWindowLimit(text, query string, limit int) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	terms := extractQueryTermsForSnippet(query)
	lower := strings.ToLower(text)
	for _, term := range terms {
		if strings.Contains(lower, strings.ToLower(term)) {
			return extractLikeSnippet(text, terms, limit)
		}
	}
	return strings.TrimSpace(string(runes[:limit])) + "..."
}
