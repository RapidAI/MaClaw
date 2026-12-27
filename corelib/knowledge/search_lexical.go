package knowledge

import (
	"context"
	"strings"
)

// collectLexicalResults runs the FTS, table-row, and no-space LIKE scans.
// candidateLimit is the per-index FTS limit. likeLimit is the CJK LIKE limit;
// a non-positive value keeps opts.Limit. Table rows stay on opts.Limit.
func (s *SQLiteStore) collectLexicalResults(ctx context.Context, opts SearchOptions, ftsQuery string, candidateLimit, likeLimit int) ([]SearchResult, error) {
	results := make([]SearchResult, 0, candidateLimit)
	var unreadErr error
	resultTypes := normalizeSearchResultTypes(opts.ResultTypes)
	seenCards := make(map[string]struct{})
	seenFacts := make(map[string]struct{})

	if wantsSearchType(resultTypes, "card") {
		cardWhere := []string{"knowledge_cards_fts MATCH ?", "NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id)", "COALESCE(c.invalid_at, '') = ''"}
		cardArgs := []interface{}{ftsQuery}
		cardWhere, cardArgs = appendSearchFilters(cardWhere, cardArgs, "s", opts)
		cardArgs = append(cardArgs, candidateLimit)
		cardQuery := `SELECT c.id, COALESCE(c.node_id, ''), c.title, c.claim, c.summary,
		COALESCE(n.title, ''), COALESCE(n.type, ''), COALESCE(n.page, 0), COALESCE(n.sheet_name, ''), COALESCE(n.row_range, ''), COALESCE(n.col_range, ''),
		s.id, s.kind, s.uri, s.canonical_uri, s.title, s.author, s.site_name, s.published_at, s.fetched_at, s.content_hash,
		s.owner_id, s.tenant_id, s.project_path, s.topic_hint, s.source_trust, s.batch_id, s.relative_path, s.status, s.error_message, s.created_at, s.updated_at,
		snippet(knowledge_cards_fts, 2, '', '', '...', 32), bm25(knowledge_cards_fts)
		FROM knowledge_cards_fts
		JOIN knowledge_cards c ON c.id = knowledge_cards_fts.card_id
		LEFT JOIN document_nodes n ON n.id = c.node_id
		JOIN knowledge_sources s ON s.id = c.source_id
		WHERE ` + strings.Join(cardWhere, " AND ") + ` ORDER BY bm25(knowledge_cards_fts) LIMIT ?`
		cardRows, err := s.db.QueryContext(ctx, cardQuery, cardArgs...)
		if err != nil {
			return nil, err
		}
		for cardRows.Next() {
			var result SearchResult
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			var snippet string
			var rank float64
			if err := cardRows.Scan(&result.CardID, &result.NodeID, &result.CardTitle, &result.Claim, &result.Summary,
				&result.NodeTitle, &result.NodeType, &result.Page, &result.SheetName, &result.RowRange, &result.ColRange,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt, &snippet, &rank); err != nil {
				_ = cardRows.Close()
				return nil, err
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "card"
			result.Snippet = strings.TrimSpace(snippet)
			result.Score = scoreSearchResult(result, opts, -rank)
			result.Citation = formatResultCitation(result)
			seenCards[result.CardID] = struct{}{}
			results = append(results, result)
		}
		if err := cardRows.Close(); err != nil {
			return nil, err
		}
		if err := cardRows.Err(); err != nil {
			return nil, err
		}
		kbCardResults, err := s.searchKBTableCardsFTS(ctx, opts, candidateLimit)
		if err != nil {
			return nil, err
		}
		for _, result := range kbCardResults {
			if _, ok := seenCards[result.CardID]; ok {
				continue
			}
			seenCards[result.CardID] = struct{}{}
			results = append(results, result)
		}
	}

	if wantsSearchType(resultTypes, "fact") {
		factWhere := []string{"knowledge_facts_fts MATCH ?", "NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id)", "COALESCE(f.invalid_at, '') = ''"}
		factArgs := []interface{}{ftsQuery}
		factWhere, factArgs = appendSearchFilters(factWhere, factArgs, "s", opts)
		factArgs = append(factArgs, candidateLimit)
		factQuery := `SELECT f.id, f.card_id, f.subject, f.predicate, f.object, c.title, COALESCE(c.node_id, ''), c.claim, c.summary,
		COALESCE(n.title, ''), COALESCE(n.type, ''), COALESCE(n.page, 0), COALESCE(n.sheet_name, ''), COALESCE(n.row_range, ''), COALESCE(n.col_range, ''),
		s.id, s.kind, s.uri, s.canonical_uri, s.title, s.author, s.site_name, s.published_at, s.fetched_at, s.content_hash,
		s.owner_id, s.tenant_id, s.project_path, s.topic_hint, s.source_trust, s.batch_id, s.relative_path, s.status, s.error_message, s.created_at, s.updated_at,
		bm25(knowledge_facts_fts)
		FROM knowledge_facts_fts
		JOIN knowledge_facts f ON f.id = knowledge_facts_fts.fact_id
		JOIN knowledge_cards c ON c.id = f.card_id
		LEFT JOIN document_nodes n ON n.id = c.node_id
		JOIN knowledge_sources s ON s.id = f.source_id
		WHERE ` + strings.Join(factWhere, " AND ") + ` ORDER BY bm25(knowledge_facts_fts) LIMIT ?`
		factRows, err := s.db.QueryContext(ctx, factQuery, factArgs...)
		if err != nil {
			return nil, err
		}
		for factRows.Next() {
			var result SearchResult
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			var rank float64
			if err := factRows.Scan(&result.FactID, &result.CardID, &result.Subject, &result.Predicate, &result.Object, &result.CardTitle, &result.NodeID, &result.Claim, &result.Summary,
				&result.NodeTitle, &result.NodeType, &result.Page, &result.SheetName, &result.RowRange, &result.ColRange,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt, &rank); err != nil {
				_ = factRows.Close()
				return nil, err
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "fact"
			result.Snippet = strings.TrimSpace(result.Subject + " " + result.Predicate + " " + result.Object)
			result.Score = scoreSearchResult(result, opts, -rank)
			result.Citation = formatResultCitation(result)
			seenFacts[result.FactID] = struct{}{}
			seenCards[result.CardID] = struct{}{}
			results = append(results, result)
		}
		if err := factRows.Close(); err != nil {
			return nil, err
		}
		if err := factRows.Err(); err != nil {
			return nil, err
		}
		kbFactResults, err := s.searchKBTableFactsFTS(ctx, opts, candidateLimit)
		if err != nil {
			return nil, err
		}
		for _, result := range kbFactResults {
			if _, ok := seenFacts[result.FactID]; ok {
				continue
			}
			seenFacts[result.FactID] = struct{}{}
			results = append(results, result)
		}
	}

	if wantsSearchType(resultTypes, "node") {
		nodeWhere := []string{"document_nodes_fts MATCH ?"}
		nodeArgs := []interface{}{ftsQuery}
		nodeWhere, nodeArgs = appendSearchFilters(nodeWhere, nodeArgs, "s", opts)
		nodeArgs = append(nodeArgs, candidateLimit)
		nodeQuery := `SELECT n.id, n.title, n.type, n.page, n.sheet_name, n.row_range, n.col_range,
		s.id, s.kind, s.uri, s.canonical_uri, s.title, s.author, s.site_name, s.published_at, s.fetched_at, s.content_hash,
		s.owner_id, s.tenant_id, s.project_path, s.topic_hint, s.source_trust, s.batch_id, s.relative_path, s.status, s.error_message, s.created_at, s.updated_at,
		snippet(document_nodes_fts, 2, '', '', '...', 32), bm25(document_nodes_fts)
		FROM document_nodes_fts
		JOIN document_nodes n ON n.id = document_nodes_fts.node_id
		JOIN knowledge_sources s ON s.id = n.source_id
		WHERE ` + strings.Join(nodeWhere, " AND ") + ` ORDER BY bm25(document_nodes_fts) LIMIT ?`
		nodeRows, err := s.db.QueryContext(ctx, nodeQuery, nodeArgs...)
		if err != nil {
			return nil, err
		}
		for nodeRows.Next() {
			var result SearchResult
			var snippet string
			var rank float64
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			if err := nodeRows.Scan(&result.NodeID, &result.NodeTitle, &result.NodeType, &result.Page, &result.SheetName, &result.RowRange, &result.ColRange,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt, &snippet, &rank); err != nil {
				_ = nodeRows.Close()
				return nil, err
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "node"
			result.Snippet = strings.TrimSpace(snippet)
			result.Score = scoreSearchResult(result, opts, -rank)
			result.Citation = formatResultCitation(result)
			results = append(results, result)
		}
		if err := nodeRows.Close(); err != nil {
			return nil, err
		}
		if err := nodeRows.Err(); err != nil {
			return nil, err
		}
	}

	if wantsSearchType(resultTypes, "table_row") {
		seenRows := make(map[string]struct{})
		appendRows := func(rowResults []SearchResult) {
			for _, result := range rowResults {
				if _, ok := seenRows[result.RowID]; ok {
					continue
				}
				seenRows[result.RowID] = struct{}{}
				results = append(results, result)
			}
		}
		rowResults, rowErr := s.searchTableRowsFTS(ctx, opts)
		if rowErr != nil {
			unreadErr = rowErr
		} else {
			appendRows(rowResults)
		}
		if containsNoSpaceScriptRunes(opts.Query) {
			likeRows, likeErr := s.searchTableRowsLikeFallback(ctx, structuredSearchOptionsFromSearch(opts), opts.Limit)
			if likeErr != nil {
				if unreadErr == nil {
					unreadErr = likeErr
				}
			} else {
				appendRows(likeRows)
				// LIKE finished this table read. An earlier FTS error is no
				// longer an unread library.
				unreadErr = nil
			}
		}
	}

	// FTS fallback for languages whose scripts do not consistently expose word
	// boundaries to SQLite unicode61 (CJK, Japanese, Korean, and Thai).
	// This handles three cases:
	// 1. FTS index not yet rebuilt with segmentation (rebuild pending/failed)
	// 2. FTS tokenization mismatch (new words not in gse dictionary)
	// 3. FTS found card/fact results but missed relevant document_nodes content
	//    (distillation loss: cards/facts may not cover all original document text)
	if containsNoSpaceScriptRunes(opts.Query) && !strictAnchorsAlreadyCovered(opts.Query, results, likeLimit) {
		likeOpts := opts
		if likeLimit > 0 {
			likeOpts.Limit = likeLimit
		}
		likeResults, likeErr := s.searchCJKLikeFallback(ctx, likeOpts)
		// Merge before judging the error. A later LIKE pass can fail after an
		// earlier pass already read hits; those hits are still a finished read.
		results = appendFinishedRecall(results, likeResults)
		if err := unreadRecallError(results, likeErr); err != nil {
			return nil, err
		}
	} else if !containsNoSpaceScriptRunes(opts.Query) && strings.TrimSpace(opts.rawFTSQuery) == "" {
		// Multi-word non-CJK queries default to strict AND in buildFTSQuery.
		// When strict AND yields no matches (e.g. "Redis cache timeout" against
		// a doc mentioning "Redis" and "timeout", or substring/identifier/title/
		// label queries like "auth" -> "auth_token"), relax to OR FTS and a
		// bounded LIKE fallback over node text + source metadata/labels.
		if len(results) == 0 {
			if orQuery := buildFTSQueryOR(opts.Query); orQuery != "" && orQuery != ftsQuery {
				orOpts := opts
				orOpts.rawFTSQuery = orQuery
				orResults, orErr := s.collectLexicalResults(ctx, orOpts, orQuery, candidateLimit, likeLimit)
				if orErr == nil {
					for i := range orResults {
						orResults[i].Score *= 0.85
					}
					results = appendFinishedRecall(results, orResults)
				} else if unreadErr == nil {
					unreadErr = orErr
				}
			}
		}
		if len(results) < opts.Limit {
			likeOpts := opts
			if likeLimit > 0 {
				likeOpts.Limit = likeLimit
			}
			likeResults, likeErr := s.searchLatinLikeFallback(ctx, likeOpts)
			results = appendFinishedRecall(results, likeResults)
			if err := unreadRecallError(results, likeErr); err != nil {
				return nil, err
			}
		}
	}
	if err := unreadRecallError(results, unreadErr); err != nil {
		return nil, err
	}
	return results, nil
}

// unreadRecallError keeps hits the lexical scan already read. An extra recall
// scan that fails after that is not an unread library. The same failure with
// no hits still is: an empty page would claim the library was consulted.
func unreadRecallError(have []SearchResult, err error) error {
	if err == nil || len(have) > 0 {
		return nil
	}
	return err
}

// finishedRecall keeps hits an earlier extra scan already finished when a
// later scan fails. The error stays attached so a still-empty page can report
// the unread scan. committed is only the finished prefix: rows from the scan
// that failed are not a complete page.
func finishedRecall(committed []SearchResult, err error) ([]SearchResult, error) {
	if err != nil && len(committed) == 0 {
		return nil, err
	}
	return committed, err
}

// appendFinishedRecall merges hits a completed extra scan returned, including
// when a later pass of that scan failed. Dropping those hits would make a
// finished read look unread. IDs are namespaced: a card id must not suppress
// an unrelated fact id.
func appendFinishedRecall(have, extra []SearchResult) []SearchResult {
	if len(extra) == 0 {
		return have
	}
	indexByKey := make(map[string]int, len(have))
	seen := make(map[string]struct{}, len(have)+len(extra))
	for i, result := range have {
		markSearchResultIDs(seen, result)
		if key := searchResultEntityKey(result); key != "" {
			if _, exists := indexByKey[key]; !exists {
				indexByKey[key] = i
			}
		}
	}
	for _, extraResult := range extra {
		if searchResultIDsSeen(seen, extraResult) {
			// An exact FTS hit on a small corpus can have a small positive BM25
			// score (< 1.0) while LIKE fallback assigns a synthetic >= 1.0 score.
			// Ensure an item matched by both FTS and LIKE always outranks a
			// LIKE-only partial hit instead of keeping its lower raw BM25 score.
			if key := searchResultEntityKey(extraResult); key != "" {
				if idx, ok := indexByKey[key]; ok {
					boosted := extraResult.Score + 0.5
					if boosted > have[idx].Score {
						have[idx].Score = boosted
					}
				}
			}
			continue
		}
		indexByKey[searchResultEntityKey(extraResult)] = len(have)
		have = append(have, extraResult)
		markSearchResultIDs(seen, extraResult)
	}
	return have
}
