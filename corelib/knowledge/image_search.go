package knowledge

import (
	"context"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

// SearchImages retrieves image nodes using their indexed OCR/caption/context
// text. It is the canonical text-to-image route for local knowledge stores.
//
// It queries image nodes at the database boundary rather than calling Search
// and filtering afterwards: otherwise normal document nodes can consume the
// bounded candidate window before a relevant image is considered.
func (s *SQLiteStore) SearchImages(ctx context.Context, opts ImageSearchOptions) ([]SearchResult, error) {
	searchOpts := opts.SearchOptions
	if err := validateSearchResultTypes(searchOpts.ResultTypes); err != nil {
		return nil, err
	}
	if resultTypes := normalizeSearchResultTypes(searchOpts.ResultTypes); len(resultTypes) > 0 && !wantsSearchType(resultTypes, "node") {
		return []SearchResult{}, nil
	}
	if strings.TrimSpace(searchOpts.Query) == "" {
		return []SearchResult{}, nil
	}
	if searchOpts.Limit <= 0 {
		searchOpts.Limit = 8
	}
	if searchOpts.Limit > 50 {
		searchOpts.Limit = 50
	}

	results, err := s.searchImageNodesFTS(ctx, searchOpts)
	if err != nil {
		return nil, err
	}
	if containsNoSpaceScriptRunes(searchOpts.Query) || len(results) == 0 {
		likeResults, err := s.searchImageNodesLike(ctx, searchOpts)
		if err != nil {
			return nil, err
		}
		results = mergeImageSearchResults(results, likeResults)
	}

	// Image nodes already receive text embeddings from the normal node-indexing
	// lifecycle. Reuse them only for text-to-image caption/OCR paraphrase recall;
	// this is deliberately not an image-to-image embedding implementation.
	// A composite name stays lexical: fusion would keep Limit neighbors and
	// drop the real caption before the evidence filter runs.
	if _, strict := bm25.QueryAnchors(normalizeKnowledgeLexicalText(searchOpts.Query)); !strict && !skipQueryEmbeddingDuringRefresh(ctx) {
		if emb, generation := s.currentEmbedderSnapshot(); emb != nil && !embedding.IsNoop(emb) && s.hasCurrentModelImageEmbeddings(ctx, embeddingModelIdentifier(emb), emb.Dim()) {
			queryVec, embedErr := embedQueryWithinCaller(ctx, emb, searchOpts.Query)
			if embedErr == nil && validEmbeddingVector(queryVec, emb.Dim()) && s.isEmbedderGenerationCurrent(generation) {
				embResults, vectorErr := s.searchNodesByEmbedding(ctx, queryVec, embeddingModelIdentifier(emb), generation, searchOpts, NodeTypeImage)
				if vectorErr != nil && (ctx == nil || ctx.Err() == nil) {
					return nil, vectorErr
				}
				if vectorErr == nil && len(embResults) > 0 {
					results = rrfFuse(results, embResults, searchOpts.Limit)
				}
			}
		}
	}

	results = retainEntityMentionEvidence(searchOpts.Query, results)
	sortSearchResults(results)
	if len(results) > searchOpts.Limit {
		results = results[:searchOpts.Limit]
	}
	if ctx != nil && ctx.Err() != nil {
		return results, nil
	}
	if err := s.hydrateSearchResultNodeMetadata(ctx, results); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return results, nil
		}
		return nil, err
	}
	if err := s.hydrateSearchResultSourceLabels(ctx, results); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return results, nil
		}
		return nil, err
	}
	if err := s.hydrateSearchResultLibraryIDs(ctx, results); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return results, nil
		}
		return nil, err
	}
	return results, nil
}

func (s *SQLiteStore) hasCurrentModelImageEmbeddings(ctx context.Context, modelID string, dimension int) bool {
	if s == nil || s.db == nil || strings.TrimSpace(modelID) == "" || dimension <= 0 {
		return false
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM document_nodes n
		WHERE n.type = ?
		AND EXISTS (
			SELECT 1 FROM knowledge_embedding_metadata em
			WHERE em.entity_type = ? AND em.entity_id = n.id AND em.model_id = ? AND em.dimension = ?
		) LIMIT 1`, NodeTypeImage, embeddingEntityNode, modelID, dimension).Scan(&one)
	return err == nil && one == 1
}

func (s *SQLiteStore) searchImageNodesFTS(ctx context.Context, opts SearchOptions) ([]SearchResult, error) {
	query := buildFTSQuerySegmented(opts.Query)
	if query == "" {
		return nil, nil
	}
	candidateLimit := opts.Limit * 4
	if candidateLimit > 200 {
		candidateLimit = 200
	}
	where := []string{"document_nodes_fts MATCH ?", "n.type = ?"}
	args := []interface{}{query, NodeTypeImage}
	where, args = appendSearchFilters(where, args, "s", opts)
	args = append(args, candidateLimit)
	rows, err := s.db.QueryContext(ctx, `SELECT n.id, COALESCE(n.title, ''), n.type, n.page, COALESCE(n.sheet_name, ''), COALESCE(n.row_range, ''), COALESCE(n.col_range, ''),
		s.id, s.kind, s.uri, COALESCE(s.canonical_uri, ''), COALESCE(s.title, ''), COALESCE(s.author, ''), COALESCE(s.site_name, ''), COALESCE(s.published_at, ''), s.fetched_at, s.content_hash,
		COALESCE(s.owner_id, ''), COALESCE(s.tenant_id, ''), COALESCE(s.project_path, ''), COALESCE(s.topic_hint, ''), s.source_trust, COALESCE(s.batch_id, ''), COALESCE(s.relative_path, ''), s.status, COALESCE(s.error_message, ''), s.created_at, s.updated_at,
		snippet(document_nodes_fts, 2, '', '', '...', 32), bm25(document_nodes_fts)
		FROM document_nodes_fts JOIN document_nodes n ON n.id = document_nodes_fts.node_id
		JOIN knowledge_sources s ON s.id = n.source_id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY bm25(document_nodes_fts) LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanImageSearchRows(rows, opts, false)
}

func (s *SQLiteStore) searchImageNodesLike(ctx context.Context, opts SearchOptions) ([]SearchResult, error) {
	searchCols := []string{"COALESCE(n.text, '')", "COALESCE(n.title, '')", "COALESCE(s.title, '')", "COALESCE(s.relative_path, '')", "COALESCE(s.topic_hint, '')"}
	whereSQL := ""
	patternArgs := []interface{}{}
	var rankExprs []string
	var rankArgs []interface{}
	if anchors, strict := bm25.QueryAnchors(normalizeKnowledgeLexicalText(opts.Query)); strict && len(anchors) > 0 {
		whereSQL, patternArgs = likeAllAnchorsWhere(searchCols, anchors)
	}
	if whereSQL == "" {
		terms := imageSearchTerms(opts.Query)
		if len(terms) == 0 {
			return nil, nil
		}
		conditions := make([]string, 0, len(terms)*(len(searchCols)+1))
		patternArgs = make([]interface{}, 0, len(terms)*(len(searchCols)+1))
		for _, term := range terms {
			pattern := "%" + escapeLikePattern(term) + "%"
			termConds := make([]string, 0, len(searchCols)+1)
			for _, col := range searchCols {
				termConds = append(termConds, col+" LIKE ? ESCAPE '\\'")
				patternArgs = append(patternArgs, pattern)
			}
			termConds = append(termConds, "EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = s.id AND sl.label LIKE ? ESCAPE '\\')")
			patternArgs = append(patternArgs, pattern)
			group := "(" + strings.Join(termConds, " OR ") + ")"
			conditions = append(conditions, group)
			weight := 1
			if len([]rune(term)) >= 2 {
				weight = 3
			}
			rankExprs = append(rankExprs, "CASE WHEN "+group+" THEN "+itoa(weight)+" ELSE 0 END")
			for range searchCols {
				rankArgs = append(rankArgs, pattern)
			}
			rankArgs = append(rankArgs, pattern)
		}
		whereSQL = "(" + strings.Join(conditions, " OR ") + ")"
	}
	where := []string{"n.type = ?", whereSQL}
	args := make([]interface{}, 0, len(rankArgs)+len(patternArgs)+16)
	orderExpr := "s.fetched_at DESC, n.id ASC"
	if len(rankExprs) > 0 {
		orderExpr = "(" + strings.Join(rankExprs, " + ") + ") DESC, s.fetched_at DESC, n.id ASC"
	}
	args = append(args, NodeTypeImage)
	args = append(args, patternArgs...)
	where, args = appendSearchFilters(where, args, "s", opts)
	args = append(args, rankArgs...)
	args = append(args, opts.Limit*4)
	rows, err := s.db.QueryContext(ctx, `SELECT n.id, COALESCE(n.title, ''), n.type, n.page, COALESCE(n.sheet_name, ''), COALESCE(n.row_range, ''), COALESCE(n.col_range, ''),
		s.id, s.kind, s.uri, COALESCE(s.canonical_uri, ''), COALESCE(s.title, ''), COALESCE(s.author, ''), COALESCE(s.site_name, ''), COALESCE(s.published_at, ''), s.fetched_at, s.content_hash,
		COALESCE(s.owner_id, ''), COALESCE(s.tenant_id, ''), COALESCE(s.project_path, ''), COALESCE(s.topic_hint, ''), s.source_trust, COALESCE(s.batch_id, ''), COALESCE(s.relative_path, ''), s.status, COALESCE(s.error_message, ''), s.created_at, s.updated_at,
		COALESCE(n.text, ''), 0.0
		FROM document_nodes n JOIN knowledge_sources s ON s.id = n.source_id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY `+orderExpr+` LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanImageSearchRows(rows, opts, true)
}

func scanImageSearchRows(rows interface {
	Next() bool
	Scan(...interface{}) error
	Err() error
}, opts SearchOptions, isLike bool) ([]SearchResult, error) {
	results := make([]SearchResult, 0, opts.Limit)
	for rows.Next() {
		var result SearchResult
		var source Source
		var publishedAt, fetchedAt, createdAt, updatedAt, snippet string
		var rank float64
		if err := rows.Scan(&result.NodeID, &result.NodeTitle, &result.NodeType, &result.Page, &result.SheetName, &result.RowRange, &result.ColRange,
			&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
			&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
			&source.Status, &source.ErrorMessage, &createdAt, &updatedAt, &snippet, &rank); err != nil {
			return nil, err
		}
		source.PublishedAt, source.FetchedAt = parseTime(publishedAt), parseTime(fetchedAt)
		source.CreatedAt, source.UpdatedAt = parseTime(createdAt), parseTime(updatedAt)
		result.Source, result.ResultType, result.Snippet = source, "node", strings.TrimSpace(snippet)
		base := -rank
		if isLike {
			matches := 0.0
			text := strings.ToLower(strings.Join([]string{result.NodeTitle, result.Snippet, source.Title, source.RelativePath, source.TopicHint}, "\n"))
			for _, term := range imageSearchTerms(opts.Query) {
				if strings.Contains(text, strings.ToLower(term)) {
					if len([]rune(term)) >= 2 {
						matches += 1.0
					} else {
						matches += 0.35
					}
				}
			}
			base = 0.8 + 0.45*matches
		}
		result.Score = scoreSearchResult(result, opts, base)
		result.Citation = formatResultCitation(result)
		results = append(results, result)
	}
	return results, rows.Err()
}

func isGenericImageSearchChar(r rune) bool {
	switch r {
	case '图', '片', '照', '截', '影', '像', '画', '看', '找', '搜', '查':
		return true
	}
	return false
}

func imageSearchTerms(query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	seen := make(map[string]struct{})
	terms := make([]string, 0, 12)
	add := func(term string) bool {
		term = strings.TrimSpace(term)
		if term == "" {
			return false
		}
		key := strings.ToLower(term)
		if _, exists := seen[key]; exists {
			return false
		}
		seen[key] = struct{}{}
		terms = append(terms, term)
		return len(terms) >= 12
	}

	// 1. Multi-char CJK words, Latin/alphanumeric tokens, and CJK bigrams first.
	queryLower := strings.ToLower(query)
	for _, field := range strings.Fields(query) {
		field = strings.Trim(field, `"'()[]{}.,;:!?，。；：！？`)
		if len([]rune(field)) >= 2 && !containsNoSpaceScriptRunes(field) {
			if add(field) {
				return terms
			}
		}
	}
	for _, term := range append(bm25.Tokenize(query), scriptNGrams(query, 2)...) {
		term = strings.TrimSpace(term)
		if len([]rune(term)) < 2 || !strings.Contains(queryLower, strings.ToLower(term)) {
			continue
		}
		if add(term) {
			return terms
		}
	}
	// 2. Single-character CJK fallback only when multi-char terms leave room,
	// excluding ultra-generic image words ('图', '片', '照', ...) when we already
	// have specific multi-char terms so one character never floods the candidate window.
	hasSpecific := len(terms) > 0
	for _, r := range query {
		if isNoSpaceScriptRune(r) && !isCJKStopChar(r) {
			if hasSpecific && isGenericImageSearchChar(r) {
				continue
			}
			if add(string(r)) {
				return terms
			}
		}
	}
	if len(terms) == 0 {
		add(query)
	}
	return terms
}

func mergeImageSearchResults(left, right []SearchResult) []SearchResult {
	seen := make(map[string]struct{}, len(left)+len(right))
	merged := make([]SearchResult, 0, len(left)+len(right))
	for _, result := range append(left, right...) {
		if result.NodeID == "" {
			continue
		}
		if _, exists := seen[result.NodeID]; exists {
			continue
		}
		seen[result.NodeID] = struct{}{}
		merged = append(merged, result)
	}
	return merged
}
