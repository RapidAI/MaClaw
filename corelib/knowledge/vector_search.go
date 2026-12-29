package knowledge

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

type nodeEmbeddingRow struct {
	id, title, text string
	textLen         int
}

type tableRowEmbeddingRow struct {
	id, primaryKey, text string
}

// cardEmbeddingText returns the text to embed for a card.
// Combines title + claim for a concise semantic representation.
func cardEmbeddingText(card Card) string {
	parts := []string{}
	if card.Title != "" {
		parts = append(parts, card.Title)
	}
	if card.Claim != "" {
		parts = append(parts, card.Claim)
	}
	if len(parts) == 0 && card.Summary != "" {
		parts = append(parts, card.Summary)
	}
	return strings.Join(parts, " ")
}

// One interactive query embed occupies the shared model. The id distinguishes
// the owner so a late finish cannot clear a newer holder.
var (
	interactiveQueryEmbedToken   atomic.Uint64
	interactiveQueryEmbedHeld    atomic.Uint64
	errInteractiveQueryEmbedBusy = errors.New("knowledge: interactive query embed already running")
)

func beginInteractiveQueryEmbed() (uint64, bool) {
	id := interactiveQueryEmbedToken.Add(1)
	if interactiveQueryEmbedHeld.CompareAndSwap(0, id) {
		return id, true
	}
	return 0, false
}

func endInteractiveQueryEmbed(id uint64) {
	interactiveQueryEmbedHeld.CompareAndSwap(id, 0)
}

// embedQueryWithinCaller embeds one query without letting that forward outlive
// the search that asked for it. The search goroutine returns when ctx ends.
// The forward keeps the single slot until it stops, so a retry does not line
// up another context-blind embed behind the one the deadline already abandoned.
// A busy slot is errInteractiveQueryEmbedBusy. Callers that already finished
// the lexical read treat that as "no vectors". A vector-only read has nothing
// else to return, so the error stays a failed search.
func embedQueryWithinCaller(ctx context.Context, emb embedding.Embedder, text string) ([]float32, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	id, ok := beginInteractiveQueryEmbed()
	if !ok {
		return nil, errInteractiveQueryEmbedBusy
	}
	type got struct {
		v   []float32
		err error
	}
	ch := make(chan got, 1)
	go func() {
		defer endInteractiveQueryEmbed(id)
		defer func() {
			if rec := recover(); rec != nil {
				ch <- got{err: fmt.Errorf("knowledge: query embed panicked: %v", rec)}
			}
		}()
		v, err := embedding.EmbedAsContext(ctx, emb, text, embedding.RoleQuery)
		ch <- got{v, err}
	}()
	if ctx == nil {
		r := <-ch
		return r.v, r.err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.v, r.err
	}
}

// searchByEmbedding searches both distilled cards and original document nodes.
// Card vectors keep older and partially backfilled libraries searchable while
// body collapsing still prefers the original node for display.
func (s *SQLiteStore) searchByEmbedding(ctx context.Context, opts SearchOptions) ([]SearchResult, error) {
	emb, generation := s.currentEmbedderSnapshot()
	if emb == nil || embedding.IsNoop(emb) {
		return nil, nil
	}
	resultTypes := normalizeSearchResultTypes(opts.ResultTypes)
	wantTextVectors := wantsSearchType(resultTypes, "card") || wantsSearchType(resultTypes, "node")
	wantRowVectors := len(resultTypes) > 0 && wantsSearchType(resultTypes, "table_row")
	if !wantTextVectors && !wantRowVectors {
		return nil, nil
	}
	if skipQueryEmbeddingDuringRefresh(ctx) {
		return nil, nil
	}
	modelID := embeddingModelIdentifier(emb)
	if wantTextVectors && !wantRowVectors {
		has, err := s.hasCurrentModelEmbeddings(ctx, modelID, emb.Dim())
		if err != nil {
			// A locked or cancelled probe is not an empty vector index.
			// Vector-only has nothing else to return.
			return nil, err
		}
		if !has {
			return nil, nil
		}
	}
	if wantRowVectors && !wantTextVectors && !s.hasCurrentModelEmbeddingsFor(ctx, embeddingEntityRow, modelID, emb.Dim()) {
		return nil, nil
	}
	queryVec, err := embedQueryWithinCaller(ctx, emb, opts.Query)
	if err != nil {
		// A missed query embed is not an empty vector index. Search decides
		// whether the lexical page already answers the read.
		return nil, err
	}
	queryNorm, ok := embeddingVectorNorm(queryVec, emb.Dim())
	if !ok {
		return nil, nil
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil, nil
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = 5
	}
	type candidate struct {
		result SearchResult
		vector []float32
		norm   float64
		sim    float64
	}
	var candidates []candidate

	if wantsSearchType(resultTypes, "card") {
		where := []string{"c.embedding IS NOT NULL", "LENGTH(c.embedding) > 0"}
		args := make([]interface{}, 0)
		where, args = appendSearchFilters(where, args, "s", opts)
		if modelID != "" {
			where = append(where, `EXISTS (SELECT 1 FROM knowledge_embedding_metadata em WHERE em.entity_type = 'card' AND em.entity_id = c.id AND em.model_id = ? AND em.dimension = ?)`)
			args = append(args, modelID, len(queryVec))
		}
		// Phase 1: load only (id, embedding) to score vectors without hydrating
		// 30+ metadata/text columns or parsing 4 timestamps per non-matching card.
		sqlQuery := `SELECT c.id, c.embedding
		FROM knowledge_cards c
		JOIN knowledge_sources s ON s.id = c.source_id
		WHERE ` + strings.Join(where, " AND ") + `
		AND NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id)`
		rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return nil, err
		}
		type scoredCardStub struct {
			id     string
			vector []float32
			norm   float64
		}
		type matchedCard struct {
			id  string
			sim float64
		}
		useANN := s.approximateVectorSearchEnabled()
		var cardStubs []scoredCardStub
		var vectorCandidates []vectorANNVector
		var exactMatches []matchedCard
		var scratchVec []float32
		if !useANN {
			scratchVec = make([]float32, len(queryVec))
		}
		for rows.Next() {
			var cardID string
			var embBlob []byte
			if err := rows.Scan(&cardID, &embBlob); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if !useANN {
				cardNorm, ok := bytesToFloat32SliceIntoWithNorm(embBlob, scratchVec)
				if !ok {
					continue
				}
				sim := cosineSimilarityPrecomputed(queryVec, queryNorm, scratchVec, cardNorm)
				if sim < 0.3 {
					continue
				}
				exactMatches = append(exactMatches, matchedCard{id: cardID, sim: sim})
				continue
			}
			cardVec, cardNorm, ok := bytesToFloat32SliceWithNorm(embBlob, len(queryVec))
			if !ok {
				continue
			}
			cardStubs = append(cardStubs, scoredCardStub{id: cardID, vector: cardVec, norm: cardNorm})
			vectorCandidates = append(vectorCandidates, vectorANNVector{key: "card:" + cardID, vector: cardVec, norm: cardNorm})
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if !useANN && len(exactMatches) > 0 {
			sort.SliceStable(exactMatches, func(i, j int) bool {
				if exactMatches[i].sim == exactMatches[j].sim {
					return exactMatches[i].id < exactMatches[j].id
				}
				return exactMatches[i].sim > exactMatches[j].sim
			})
			want := limit * 4
			if len(resultTypes) > 0 {
				want = limit
			}
			if want > len(exactMatches) {
				want = len(exactMatches)
			}
			hydrated := make(map[string]SearchResult, want)
			attempted := make(map[string]struct{}, want)
			for {
				top := exactMatches[:want]
				missingIDs := make([]string, 0, len(top))
				for _, m := range top {
					if _, seen := attempted[m.id]; !seen {
						attempted[m.id] = struct{}{}
						missingIDs = append(missingIDs, m.id)
					}
				}
				if len(missingIDs) > 0 {
					batch, err := s.hydrateCardSearchResultsBatch(ctx, missingIDs)
					if err != nil {
						return nil, err
					}
					for id, res := range batch {
						hydrated[id] = res
					}
				}
				candidates = candidates[:0]
				for _, m := range top {
					res, ok := hydrated[m.id]
					if !ok {
						continue
					}
					res.Score = 1.0 + (m.sim-0.3)*4.3
					res.Citation = formatResultCitation(res)
					candidates = append(candidates, candidate{result: res, sim: m.sim})
				}
				if want >= len(exactMatches) {
					break
				}
				if len(resultTypes) > 0 {
					if len(candidates) >= limit {
						break
					}
				} else {
					bodyResults := make([]SearchResult, 0, len(candidates))
					for _, c := range candidates {
						bodyResults = append(bodyResults, c.result)
					}
					if len(collapseSearchBodies(bodyResults)) >= limit {
						break
					}
				}
				want *= 2
				if want > len(exactMatches) {
					want = len(exactMatches)
				}
			}
		} else if len(cardStubs) > 0 {
			want := limit * 4
			var cachedSpaceKey string
			hydrated := make(map[string]SearchResult)
			attempted := make(map[string]struct{})
			for {
				indexes := s.vectorANNCandidatesWithKey("card:"+modelID, generation, vectorCandidates, queryVec, queryNorm, want, &cachedSpaceKey)
				matched := make([]matchedCard, 0, len(indexes))
				missingIDs := make([]string, 0, len(indexes))
				for _, index := range indexes {
					stub := cardStubs[index]
					sim := cosineSimilarityPrecomputed(queryVec, queryNorm, stub.vector, stub.norm)
					if sim < 0.3 {
						continue
					}
					matched = append(matched, matchedCard{id: stub.id, sim: sim})
					if _, seen := attempted[stub.id]; !seen {
						attempted[stub.id] = struct{}{}
						missingIDs = append(missingIDs, stub.id)
					}
				}
				if len(missingIDs) > 0 {
					batch, err := s.hydrateCardSearchResultsBatch(ctx, missingIDs)
					if err != nil {
						return nil, err
					}
					for id, res := range batch {
						hydrated[id] = res
					}
				}
				candidates = candidates[:0]
				for _, m := range matched {
					res, ok := hydrated[m.id]
					if !ok {
						continue
					}
					res.Score = 1.0 + (m.sim-0.3)*4.3
					res.Citation = formatResultCitation(res)
					candidates = append(candidates, candidate{result: res, sim: m.sim})
				}
				if len(resultTypes) > 0 || len(indexes) == len(vectorCandidates) || want >= len(vectorCandidates) {
					break
				}
				bodyResults := make([]SearchResult, 0, len(candidates))
				for _, candidate := range candidates {
					bodyResults = append(bodyResults, candidate.result)
				}
				if len(collapseSearchBodies(bodyResults)) >= limit {
					break
				}
				want *= 2
			}
		}
	}

	if wantsSearchType(resultTypes, "node") {
		nodeResults, nodeErr := s.searchNodesByEmbedding(ctx, queryVec, modelID, generation, opts)
		if nodeErr != nil {
			return nil, nodeErr
		}
		for _, nr := range nodeResults {
			sim := (nr.Score-1.0)/4.0 + 0.25
			candidates = append(candidates, candidate{result: nr, sim: sim})
		}
	}
	if wantRowVectors {
		rowResults, rowErr := s.searchTableRowsByEmbedding(ctx, structuredSearchOptionsFromSearch(opts), limit)
		if rowErr != nil {
			return nil, rowErr
		}
		for _, row := range rowResults {
			sim := (row.Score-1.0)/4.0 + 0.25
			candidates = append(candidates, candidate{result: row, sim: sim})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].sim == candidates[j].sim {
			return embeddingResultKey(candidates[i].result) < embeddingResultKey(candidates[j].result)
		}
		return candidates[i].sim > candidates[j].sim
	})
	results := make([]SearchResult, 0, len(candidates))
	for _, c := range candidates {
		results = append(results, c.result)
	}
	if len(resultTypes) == 0 {
		results = collapseSearchBodies(results)
	}
	if len(results) > limit {
		results = results[:limit]
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil, nil
	}
	return results, nil
}

func (s *SQLiteStore) hydrateCardSearchResultsBatch(ctx context.Context, ids []string) (map[string]SearchResult, error) {
	out := make(map[string]SearchResult, len(ids))
	if s == nil || s.db == nil || len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += knowledgeHydrateBatchSize {
		end := start + knowledgeHydrateBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(batch)), ",")
		args := make([]interface{}, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		sqlQuery := `SELECT c.id, COALESCE(c.node_id, ''), COALESCE(c.title, ''), COALESCE(c.claim, ''), COALESCE(c.summary, ''),
		COALESCE(n.title, ''), COALESCE(n.type, ''), COALESCE(n.page, 0), COALESCE(n.sheet_name, ''), COALESCE(n.row_range, ''), COALESCE(n.col_range, ''),
		s.id, s.kind, s.uri, COALESCE(s.canonical_uri, ''), COALESCE(s.title, ''), COALESCE(s.author, ''), COALESCE(s.site_name, ''), COALESCE(s.published_at, ''), s.fetched_at, s.content_hash,
		COALESCE(s.owner_id, ''), COALESCE(s.tenant_id, ''), COALESCE(s.project_path, ''), COALESCE(s.topic_hint, ''), COALESCE(s.source_trust, 0.5), COALESCE(s.batch_id, ''), COALESCE(s.relative_path, ''), s.status, COALESCE(s.error_message, ''), s.created_at, s.updated_at
		FROM knowledge_cards c
		LEFT JOIN document_nodes n ON n.id = c.node_id
		JOIN knowledge_sources s ON s.id = c.source_id
		WHERE c.id IN (` + placeholders + `)`
		rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var result SearchResult
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			if err := rows.Scan(&result.CardID, &result.NodeID, &result.CardTitle, &result.Claim, &result.Summary,
				&result.NodeTitle, &result.NodeType, &result.Page, &result.SheetName, &result.RowRange, &result.ColRange,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt); err != nil {
				_ = rows.Close()
				return nil, err
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "card"
			result.Snippet = result.Claim
			out[result.CardID] = result
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SearchResultLocator is the stable identity of one hit. Callers that merge
// corpora use it as the displayed locator. The same key is the RRF identity,
// so a card and a fact from that card stay distinct.
func SearchResultLocator(result SearchResult) string {
	return embeddingResultKey(result)
}

func embeddingResultKey(r SearchResult) string {
	// A fact carries its parent CardID and a table row can also carry derived
	// card/fact fields. Use the explicit result type before looking at optional
	// provenance IDs, otherwise hybrid RRF treats distinct facts from one card as
	// the same card and silently drops evidence.
	switch r.ResultType {
	case "table_row":
		if r.RowID != "" {
			return "row:" + r.RowID
		}
	case "fact":
		if r.FactID != "" {
			return "fact:" + r.FactID
		}
	case "card":
		if r.CardID != "" {
			return "card:" + r.CardID
		}
	case "node":
		if r.NodeID != "" {
			return "node:" + r.NodeID
		}
	}
	if r.RowID != "" {
		return "row:" + r.RowID
	}
	if r.FactID != "" {
		return "fact:" + r.FactID
	}
	if r.CardID != "" {
		return "card:" + r.CardID
	}
	return "node:" + r.NodeID
}

// float32SliceToBytes converts a float32 slice to a byte slice for SQLite BLOB storage.
func float32SliceToBytes(v []float32) []byte {
	if len(v) == 0 {
		return nil
	}
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

// bytesToFloat32Slice converts a byte slice from SQLite BLOB back to float32 slice.
func bytesToFloat32Slice(b []byte) []float32 {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v
}

// bytesToFloat32SliceIntoWithNorm decodes a little-endian float32 BLOB into
// dst without allocating, validates exact length matching len(dst) and rejects
// NaN/Inf/zero vectors, returning the Euclidean norm in a single pass.
func bytesToFloat32SliceIntoWithNorm(b []byte, dst []float32) (float64, bool) {
	n := len(dst)
	if n == 0 || len(b) != n*4 {
		return 0, false
	}
	var sum float64
	for i := 0; i < n; i++ {
		f := math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
		asFloat := float64(f)
		if math.IsNaN(asFloat) || math.IsInf(asFloat, 0) {
			return 0, false
		}
		dst[i] = f
		sum += asFloat * asFloat
	}
	if sum <= 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return 0, false
	}
	return math.Sqrt(sum), true
}

// bytesToFloat32SliceWithNorm decodes a little-endian float32 BLOB, validates
// dimension and rejects NaN/Inf/zero vectors, and returns the Euclidean norm
// in a single memory pass.
func bytesToFloat32SliceWithNorm(b []byte, dimension int) ([]float32, float64, bool) {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil, 0, false
	}
	n := len(b) / 4
	if dimension > 0 && n != dimension {
		return nil, 0, false
	}
	v := make([]float32, n)
	norm, ok := bytesToFloat32SliceIntoWithNorm(b, v)
	if !ok {
		return nil, 0, false
	}
	return v, norm, true
}

// cosineSimilarity computes the cosine similarity between two vectors using
// single-pass validation+norm and SIMD-accelerated tensor.Dot.
func cosineSimilarity(a, b []float32) float64 {
	normA, okA := embeddingVectorNorm(a, 0)
	if !okA {
		return 0
	}
	normB, okB := embeddingVectorNorm(b, len(a))
	if !okB {
		return 0
	}
	return cosineSimilarityPrecomputed(a, normA, b, normB)
}

func cosineSimilarityPrecomputed(a []float32, normA float64, b []float32, normB float64) float64 {
	denom := normA * normB
	if denom == 0 {
		return 0
	}
	return float64(tensor.Dot(a, b)) / denom
}

// embeddingVectorNorm validates vector length and rejects NaN/Inf/zero vectors
// while computing the Euclidean norm in a single pass so callers never scan
// the same vector multiple times.
func embeddingVectorNorm(vector []float32, dimension int) (float64, bool) {
	if len(vector) == 0 || (dimension > 0 && len(vector) != dimension) {
		return 0, false
	}
	var sum float64
	for _, value := range vector {
		asFloat := float64(value)
		if math.IsNaN(asFloat) || math.IsInf(asFloat, 0) {
			return 0, false
		}
		sum += asFloat * asFloat
	}
	if sum <= 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return 0, false
	}
	return math.Sqrt(sum), true
}

// validEmbeddingVector rejects malformed model output and legacy corrupt blobs
// before they reach cosine or LSH. A zero/NaN/Inf vector has no meaningful
// direction; accepting it makes ordering non-deterministic and can poison an
// otherwise valid model space.
func validEmbeddingVector(vector []float32, dimension int) bool {
	_, ok := embeddingVectorNorm(vector, dimension)
	return ok
}

// validateEmbeddingBatchOutput keeps every persistence path aligned with the
// embedder contract. A short batch used to silently leave records stale, while
// a long batch could index past the pending table-row slice. Failing the batch
// lets a later retry repair all of its records without partial ambiguity.
func validateEmbeddingBatchOutput(entity string, vectors [][]float32, expected, dimension int) error {
	if len(vectors) != expected {
		return fmt.Errorf("%s embedder returned %d vectors for %d inputs", entity, len(vectors), expected)
	}
	for i, vector := range vectors {
		if !validEmbeddingVector(vector, dimension) {
			return fmt.Errorf("%s embedder returned invalid vector at batch index %d", entity, i)
		}
	}
	return nil
}

type rrfScoredResult struct {
	result SearchResult
	score  float64
}

// rrfFuse merges FTS results and embedding results using Reciprocal Rank Fusion.
// k=60 is the standard RRF constant.
func rrfFuse(ftsResults, embResults []SearchResult, limit int) []SearchResult {
	const k = 60.0

	// Build a score map by the concrete result entity. Provenance fields (for
	// example Fact.CardID) must not collapse different result types.
	scoreMap := make(map[string]*rrfScoredResult)

	for rank, r := range ftsResults {
		key := embeddingResultKey(r)
		if s, ok := scoreMap[key]; ok {
			s.score += 1.0 / (k + float64(rank+1))
		} else {
			scoreMap[key] = &rrfScoredResult{result: r, score: 1.0 / (k + float64(rank+1))}
		}
	}
	for rank, r := range embResults {
		key := embeddingResultKey(r)
		if s, ok := scoreMap[key]; ok {
			s.score += 1.0 / (k + float64(rank+1))
			// If embedding result has higher individual score, use its score for display
			if r.Score > s.result.Score {
				s.result.Score = r.Score
			}
		} else {
			scoreMap[key] = &rrfScoredResult{result: r, score: 1.0 / (k + float64(rank+1))}
		}
	}
	// Different indexes can surface the same evidence through different entity
	// types (for example a distilled card plus its source node). Merge only exact
	// normalized evidence duplicates; distinct facts from one card remain intact.
	scoreMap = mergeExactEvidenceDuplicates(scoreMap)

	// Sort by RRF score. A map iteration order must never leak into retrieval
	// output: tied scores are common for short result lists and pagination needs
	// deterministic ordering.
	all := make([]rrfScoredResult, 0, len(scoreMap))
	for _, s := range scoreMap {
		all = append(all, *s)
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].score == all[j].score {
			return embeddingResultKey(all[i].result) < embeddingResultKey(all[j].result)
		}
		return all[i].score > all[j].score
	})

	results := make([]SearchResult, 0, limit)
	for i, s := range all {
		if i >= limit {
			break
		}
		// Use the higher of RRF-derived score and original score
		rrfScore := s.score * 100 // scale RRF to be comparable
		if rrfScore > s.result.Score {
			s.result.Score = rrfScore
		}
		results = append(results, s.result)
	}
	return results
}

func mergeExactEvidenceDuplicates(in map[string]*rrfScoredResult) map[string]*rrfScoredResult {
	if len(in) < 2 {
		return in
	}
	out := make(map[string]*rrfScoredResult, len(in))
	evidenceToKey := make(map[string]string, len(in))
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		candidate := in[key]
		evidence := exactSearchEvidenceKey(candidate.result)
		if evidence == "" {
			out[key] = candidate
			continue
		}
		if existingKey, ok := evidenceToKey[evidence]; ok {
			existing := out[existingKey]
			existing.score += candidate.score
			if candidate.result.Score > existing.result.Score {
				existing.result.Score = candidate.result.Score
			}
			continue
		}
		evidenceToKey[evidence] = key
		out[key] = candidate
	}
	return out
}

func exactSearchEvidenceKey(r SearchResult) string {
	text := strings.ToLower(strings.Join(strings.Fields(BestContentText(r)), " "))
	if len([]rune(text)) < 24 {
		return ""
	}
	source := strings.TrimSpace(r.Source.ContentHash)
	if source == "" {
		source = strings.TrimSpace(r.Source.ID)
	}
	if source == "" {
		return ""
	}
	location := fmt.Sprintf("page=%d\x00sheet=%s\x00row=%s\x00col=%s",
		r.Page,
		strings.ToLower(strings.TrimSpace(r.SheetName)),
		strings.ToLower(strings.TrimSpace(r.RowRange)),
		strings.ToLower(strings.TrimSpace(r.ColRange)),
	)
	return source + "\x00" + location + "\x00" + text
}

type skipQueryEmbeddingKey struct{}

// SkipQueryEmbedding marks ctx so vector search returns without embedding the
// query. Full-text results are unaffected. Interactive search uses this while
// a library rebuild is running.
func SkipQueryEmbedding(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, skipQueryEmbeddingKey{}, true)
}

func skipQueryEmbedding(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	skipped, _ := ctx.Value(skipQueryEmbeddingKey{}).(bool)
	return skipped
}

// skipQueryEmbeddingDuringRefresh reports that this search opted out of query
// embedding and a library rebuild currently owns the model.
func skipQueryEmbeddingDuringRefresh(ctx context.Context) bool {
	return skipQueryEmbedding(ctx) && LibraryEmbeddingRefreshActive()
}

// embeddingBackfillBatchSize is how many cards are embedded and persisted
// before the next cancellation check. Tests shrink it to prove a cancelled
// batch leaves earlier batches on disk.
var embeddingBackfillBatchSize = 64

// hasCurrentModelEmbeddings reports whether card or node search has any vector
// in this retrieval space. Table-row vectors use structured search instead.
func (s *SQLiteStore) hasCurrentModelEmbeddings(ctx context.Context, modelID string, dimension int) (bool, error) {
	if s == nil || s.db == nil || strings.TrimSpace(modelID) == "" || dimension <= 0 {
		return false, nil
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM knowledge_embedding_metadata
		WHERE model_id = ? AND dimension = ? AND entity_type IN (?, ?) LIMIT 1`,
		modelID, dimension, embeddingEntityCard, embeddingEntityNode).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return one == 1, nil
}

func (s *SQLiteStore) hasCurrentModelEmbeddingsFor(ctx context.Context, entityType, modelID string, dimension int) bool {
	if s == nil || s.db == nil || strings.TrimSpace(modelID) == "" || dimension <= 0 {
		return false
	}
	query := `SELECT 1 FROM knowledge_embedding_metadata WHERE model_id = ? AND dimension = ?`
	args := []interface{}{modelID, dimension}
	if entityType = strings.TrimSpace(entityType); entityType != "" {
		query += ` AND entity_type = ?`
		args = append(args, entityType)
	}
	query += ` LIMIT 1`
	var one int
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&one)
	return err == nil && one == 1
}

// backfillCardEmbeddings generates embeddings for cards that don't have one yet.
func (s *SQLiteStore) backfillCardEmbeddings(ctx context.Context) error {
	emb, generation := s.currentEmbedderSnapshot()
	return s.backfillCardEmbeddingsForGeneration(ctx, emb, generation)
}

func (s *SQLiteStore) backfillCardEmbeddingsForGeneration(ctx context.Context, emb embedding.Embedder, generation uint64) error {
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil
	}
	modelID := embeddingModelIdentifier(emb)
	batchSize := embeddingBackfillBatchSize
	if batchSize <= 0 {
		batchSize = 64
	}
	// Page by id so a library rebuild does not hold every card before the first
	// batch is persisted, and a cancel does not discard that work.
	after := ""
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		rows, err := s.db.QueryContext(ctx, `SELECT c.id, COALESCE(c.title, ''), COALESCE(c.claim, ''), COALESCE(c.summary, '') FROM knowledge_cards c
			WHERE c.id > ?
			AND (c.embedding IS NULL OR LENGTH(c.embedding) = 0
				OR NOT EXISTS (SELECT 1 FROM knowledge_embedding_metadata em
					WHERE em.entity_type = 'card' AND em.entity_id = c.id AND em.model_id = ? AND em.dimension = ?))
			ORDER BY c.id
			LIMIT ?`, after, modelID, emb.Dim(), batchSize)
		if err != nil {
			return err
		}
		type cardInfo struct {
			id, title, claim, summary string
		}
		batch := make([]cardInfo, 0, batchSize)
		for rows.Next() {
			var c cardInfo
			if err := rows.Scan(&c.id, &c.title, &c.claim, &c.summary); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, c)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		after = batch[len(batch)-1].id
		texts := make([]string, len(batch))
		for i, c := range batch {
			texts[i] = cardEmbeddingText(Card{Title: c.title, Claim: c.claim, Summary: c.summary})
		}
		vectors, err := embedding.EmbedBatchAs(emb, texts, embedding.RoleDocument)
		if err != nil {
			return err
		}
		// Drop this batch when the refresh was cancelled while the model ran.
		// Batches already persisted stay in the database.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		if err := validateEmbeddingBatchOutput("card", vectors, len(batch), emb.Dim()); err != nil {
			return err
		}
		modelID := embeddingModelIdentifier(emb)
		items := make([]embeddingPersistBatchItem, len(batch))
		for i, c := range batch {
			items[i] = embeddingPersistBatchItem{
				entityID:   c.id,
				vector:     vectors[i],
				updateArgs: []interface{}{float32SliceToBytes(vectors[i]), c.id, c.title, c.claim, c.summary},
			}
		}
		persisted, err := s.persistEmbeddingsBatchIfCurrent(ctx, embeddingEntityCard, modelID, generation, `UPDATE knowledge_cards SET embedding = ?
			WHERE id = ? AND COALESCE(title, '') = ? AND COALESCE(claim, '') = ? AND COALESCE(summary, '') = ?`, items)
		if err != nil {
			return err
		}
		if persisted > 0 {
			s.invalidateVectorANN()
		}
	}
}

// BackfillTableRowEmbeddings embeds normalized spreadsheet row text. Structured
// rows have a separate lifecycle from document nodes, so their metadata is
// recorded under table_row and never shares a card/node vector space.
func (s *SQLiteStore) BackfillTableRowEmbeddings(ctx context.Context) error {
	emb, generation := s.currentEmbedderSnapshot()
	return s.backfillTableRowEmbeddingsForGeneration(ctx, emb, generation)
}

func (s *SQLiteStore) backfillTableRowEmbeddingsForGeneration(ctx context.Context, emb embedding.Embedder, generation uint64) error {
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil
	}
	pageSize := embeddingBackfillBatchSize
	if pageSize <= 0 {
		pageSize = 64
	}
	modelID := embeddingModelIdentifier(emb)
	after := ""
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		rows, err := s.db.QueryContext(ctx, `SELECT r.id, COALESCE(r.primary_key_text, ''), COALESCE(r.row_text, '')
			FROM kb_rows r
			WHERE r.id > ?
			AND (r.embedding IS NULL OR LENGTH(r.embedding) = 0
				OR NOT EXISTS (SELECT 1 FROM knowledge_embedding_metadata em
					WHERE em.entity_type = 'table_row' AND em.entity_id = r.id AND em.model_id = ? AND em.dimension = ?))
			ORDER BY r.id
			LIMIT ?`, after, modelID, emb.Dim(), pageSize)
		if err != nil {
			return err
		}
		page := make([]tableRowEmbeddingRow, 0, pageSize)
		for rows.Next() {
			var row tableRowEmbeddingRow
			if err := rows.Scan(&row.id, &row.primaryKey, &row.text); err != nil {
				rows.Close()
				return err
			}
			page = append(page, row)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		after = page[len(page)-1].id
		pending := make([]tableRowEmbeddingRow, 0, len(page))
		for _, row := range page {
			if tableRowEmbeddingText(row.primaryKey, row.text) != "" {
				pending = append(pending, row)
			}
		}
		if len(pending) == 0 {
			continue
		}
		if err := s.embedAndStoreTableRowEmbeddings(ctx, pending, emb, generation); err != nil {
			return err
		}
	}
}

func (s *SQLiteStore) embedAndStoreTableRowEmbeddings(ctx context.Context, pending []tableRowEmbeddingRow, emb embedding.Embedder, generation uint64) error {
	if len(pending) == 0 {
		return nil
	}
	batchSize := embeddingBackfillBatchSize
	if batchSize <= 0 {
		batchSize = 64
	}
	for start := 0; start < len(pending); start += batchSize {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		end := start + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		texts := make([]string, end-start)
		for i, row := range pending[start:end] {
			texts[i] = tableRowEmbeddingText(row.primaryKey, row.text)
		}
		vectors, err := embedding.EmbedBatchAs(emb, texts, embedding.RoleDocument)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := validateEmbeddingBatchOutput("table-row", vectors, len(texts), emb.Dim()); err != nil {
			return err
		}
		modelID := embeddingModelIdentifier(emb)
		items := make([]embeddingPersistBatchItem, len(vectors))
		for i, vector := range vectors {
			row := pending[start+i]
			items[i] = embeddingPersistBatchItem{
				entityID:   row.id,
				vector:     vector,
				updateArgs: []interface{}{float32SliceToBytes(vector), row.id, row.primaryKey, row.text},
			}
		}
		if _, err := s.persistEmbeddingsBatchIfCurrent(ctx, embeddingEntityRow, modelID, generation, `UPDATE kb_rows SET embedding = ?
			WHERE id = ? AND COALESCE(primary_key_text, '') = ? AND COALESCE(row_text, '') = ?`, items); err != nil {
			return err
		}
	}
	s.invalidateVectorANN()
	return nil
}

func tableRowEmbeddingText(primaryKey, rowText string) string {
	primaryKey = strings.TrimSpace(primaryKey)
	rowText = strings.TrimSpace(rowText)
	if primaryKey == "" {
		return rowText
	}
	if rowText == "" {
		return primaryKey
	}
	return primaryKey + "\n" + rowText
}

// BackfillTableRowEmbeddingsForSources generates missing embeddings only for
// rows belonging to newly imported spreadsheet sources.
func (s *SQLiteStore) BackfillTableRowEmbeddingsForSources(ctx context.Context, sourceIDs []string) error {
	emb, generation := s.currentEmbedderSnapshot()
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil
	}
	ids := uniqueNonEmptyIDs(sourceIDs)
	if len(ids) == 0 {
		return nil
	}
	var pending []tableRowEmbeddingRow
	// Keep each IN list well below SQLite's variable limit. Large directory
	// imports otherwise fail before any of their spreadsheet rows are indexed.
	const sourceBatchSize = 400
	for start := 0; start < len(ids); start += sourceBatchSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		end := start + sourceBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(batch)), ",")
		args := make([]interface{}, 0, len(batch)+2)
		for _, id := range batch {
			args = append(args, id)
		}
		args = append(args, embeddingModelIdentifier(emb), emb.Dim())
		rows, err := s.db.QueryContext(ctx, `SELECT r.id, COALESCE(r.primary_key_text, ''), COALESCE(r.row_text, '')
			FROM kb_rows r
			WHERE r.source_id IN (`+placeholders+`)
			AND (r.embedding IS NULL OR LENGTH(r.embedding) = 0
				OR NOT EXISTS (SELECT 1 FROM knowledge_embedding_metadata em
					WHERE em.entity_type = 'table_row' AND em.entity_id = r.id AND em.model_id = ? AND em.dimension = ?))`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var row tableRowEmbeddingRow
			if err := rows.Scan(&row.id, &row.primaryKey, &row.text); err != nil {
				rows.Close()
				return err
			}
			if tableRowEmbeddingText(row.primaryKey, row.text) != "" {
				pending = append(pending, row)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return s.embedAndStoreTableRowEmbeddings(ctx, pending, emb, generation)
}

// ---------------------------------------------------------------------------
// Document Node Embedding: vector search over original document full text.
//
// Rationale: LLM distillation (cards/facts) necessarily loses information.
// A 1300-character page compressed into a 300-character card claim loses ~77%
// of content. Vector search over the ORIGINAL document text ensures that
// information not captured in cards/facts can still be found via semantic
// similarity. This is the root-cause fix for distillation loss.
// ---------------------------------------------------------------------------

// EnsureNodeEmbeddingColumn adds the embedding column to document_nodes if
// it doesn't already exist. Safe to call multiple times (idempotent).
func (s *SQLiteStore) EnsureNodeEmbeddingColumn() error {
	_, err := s.db.Exec(`ALTER TABLE document_nodes ADD COLUMN embedding BLOB`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil // already exists
	}
	return err
}

// BackfillNodeEmbeddings generates embeddings for document_nodes that don't
// have one yet. Uses the full node text for embedding, providing semantic
// coverage of the original document content.
func (s *SQLiteStore) BackfillNodeEmbeddings(ctx context.Context) error {
	emb, generation := s.currentEmbedderSnapshot()
	return s.backfillNodeEmbeddingsForGeneration(ctx, emb, generation)
}

func (s *SQLiteStore) backfillNodeEmbeddingsForGeneration(ctx context.Context, emb embedding.Embedder, generation uint64) error {
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil
	}
	// Ensure column exists first
	if err := s.EnsureNodeEmbeddingColumn(); err != nil {
		return err
	}

	// Page by id so a library rebuild does not hold every document body at once.
	pageSize := embeddingBackfillBatchSize
	if pageSize <= 0 {
		pageSize = 64
	}
	modelID := embeddingModelIdentifier(emb)
	after := ""
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		rows, err := s.db.QueryContext(ctx, `SELECT n.id, COALESCE(n.title, ''), substr(COALESCE(n.text, ''), 1, `+nodeEmbeddingReadCharsSQL+`), length(COALESCE(n.text, '')) FROM document_nodes n
			WHERE n.id > ?
			AND (n.embedding IS NULL OR LENGTH(n.embedding) = 0
				OR NOT EXISTS (SELECT 1 FROM knowledge_embedding_metadata em
					WHERE em.entity_type = 'node' AND em.entity_id = n.id AND em.model_id = ? AND em.dimension = ?))
			ORDER BY n.id
			LIMIT ?`, after, modelID, emb.Dim(), pageSize)
		if err != nil {
			// Column may not exist yet on older DBs — not fatal
			if strings.Contains(err.Error(), "no such column") {
				return nil
			}
			return err
		}
		page := make([]nodeEmbeddingRow, 0, pageSize)
		for rows.Next() {
			var n nodeEmbeddingRow
			if err := rows.Scan(&n.id, &n.title, &n.text, &n.textLen); err != nil {
				rows.Close()
				return err
			}
			page = append(page, n)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		after = page[len(page)-1].id
		if err := s.embedAndStoreNodeEmbeddingsForGeneration(ctx, page, emb, generation, nil); err != nil {
			return err
		}
	}
}

// BackfillNodeEmbeddingsForSources generates missing document node embeddings
// for newly saved/imported sources. It keeps vector recall current without
// waiting for a full index rebuild or startup backfill.
func (s *SQLiteStore) BackfillNodeEmbeddingsForSources(ctx context.Context, sourceIDs []string) error {
	emb, generation := s.currentEmbedderSnapshot()
	return s.backfillNodeEmbeddingsForSourcesWithGeneration(ctx, sourceIDs, emb, generation, nil)
}

func (s *SQLiteStore) backfillNodeEmbeddingsForSourcesWithGeneration(ctx context.Context, sourceIDs []string, emb embedding.Embedder, generation uint64, onProgress EmbeddingProgressFunc) error {
	if emb == nil || embedding.IsNoop(emb) || !s.isEmbedderGenerationCurrent(generation) {
		return nil
	}
	nodes, err := s.queryMissingNodeEmbeddingsForGeneration(ctx, sourceIDs, emb, generation)
	if err != nil || len(nodes) == 0 {
		return err
	}
	return s.embedAndStoreNodeEmbeddingsForGeneration(ctx, nodes, emb, generation, onProgress)
}

// BackfillNodeEmbeddingsForSourcesWithProgress is like BackfillNodeEmbeddingsForSources but reports progress.
func (s *SQLiteStore) BackfillNodeEmbeddingsForSourcesWithProgress(ctx context.Context, sourceIDs []string, onProgress EmbeddingProgressFunc) error {
	emb, generation := s.currentEmbedderSnapshot()
	return s.backfillNodeEmbeddingsForSourcesWithGeneration(ctx, sourceIDs, emb, generation, onProgress)
}

// queryMissingNodeEmbeddings loads document nodes that need embedding for the given source IDs.
// Returns nil, nil when embedder is unavailable or no nodes need embedding.
func (s *SQLiteStore) queryMissingNodeEmbeddings(ctx context.Context, sourceIDs []string) ([]nodeEmbeddingRow, error) {
	emb, generation := s.currentEmbedderSnapshot()
	return s.queryMissingNodeEmbeddingsForGeneration(ctx, sourceIDs, emb, generation)
}

func (s *SQLiteStore) queryMissingNodeEmbeddingsForGeneration(ctx context.Context, sourceIDs []string, emb embedding.Embedder, generation uint64) ([]nodeEmbeddingRow, error) {
	if emb == nil || embedding.IsNoop(emb) {
		return nil, nil
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil, nil
	}
	if len(sourceIDs) == 0 {
		return nil, nil
	}
	if err := s.EnsureNodeEmbeddingColumn(); err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(sourceIDs))
	ids := make([]string, 0, len(sourceIDs))
	for _, id := range sourceIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// Chunk IN lists: very large imports can exceed SQLite variable limits.
	const idBatch = 400
	var nodes []nodeEmbeddingRow
	for start := 0; start < len(ids); start += idBatch {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil, nil
		}
		end := start + idBatch
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]interface{}, 0, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		args = append(args, embeddingModelIdentifier(emb), emb.Dim())
		rows, err := s.db.QueryContext(ctx, `SELECT n.id, COALESCE(n.title, ''), substr(COALESCE(n.text, ''), 1, `+nodeEmbeddingReadCharsSQL+`), length(COALESCE(n.text, '')) FROM document_nodes n
			WHERE n.source_id IN (`+strings.Join(placeholders, ",")+`)
			AND (n.embedding IS NULL OR LENGTH(n.embedding) = 0
				OR NOT EXISTS (SELECT 1 FROM knowledge_embedding_metadata em
					WHERE em.entity_type = 'node' AND em.entity_id = n.id AND em.model_id = ? AND em.dimension = ?))`, args...)
		if err != nil {
			if strings.Contains(err.Error(), "no such column") {
				return nil, nil
			}
			return nil, err
		}
		for rows.Next() {
			var n nodeEmbeddingRow
			if err := rows.Scan(&n.id, &n.title, &n.text, &n.textLen); err != nil {
				rows.Close()
				return nil, err
			}
			nodes = append(nodes, n)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

func (s *SQLiteStore) embedAndStoreNodeEmbeddings(ctx context.Context, nodes []nodeEmbeddingRow) error {
	emb, generation := s.currentEmbedderSnapshot()
	return s.embedAndStoreNodeEmbeddingsForGeneration(ctx, nodes, emb, generation, nil)
}

// EmbeddingProgressFunc reports progress during embedding generation.
type EmbeddingProgressFunc func(processed, total int)

func (s *SQLiteStore) embedAndStoreNodeEmbeddingsWithProgress(ctx context.Context, nodes []nodeEmbeddingRow, onProgress EmbeddingProgressFunc) error {
	emb, generation := s.currentEmbedderSnapshot()
	return s.embedAndStoreNodeEmbeddingsForGeneration(ctx, nodes, emb, generation, onProgress)
}

func (s *SQLiteStore) embedAndStoreNodeEmbeddingsForGeneration(ctx context.Context, nodes []nodeEmbeddingRow, emb embedding.Embedder, generation uint64, onProgress EmbeddingProgressFunc) error {
	if len(nodes) == 0 {
		return nil
	}
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	if !s.isEmbedderGenerationCurrent(generation) {
		return nil
	}

	// Process in batches so document text is prepared for the batch in hand,
	// not copied for the whole library first.
	batchSize := embeddingBackfillBatchSize
	if batchSize <= 0 {
		batchSize = 64
	}
	totalNodes := len(nodes)
	for batchStart := 0; batchStart < totalNodes; batchStart += batchSize {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		batchEnd := batchStart + batchSize
		if batchEnd > totalNodes {
			batchEnd = totalNodes
		}
		texts := make([]string, batchEnd-batchStart)
		for i := batchStart; i < batchEnd; i++ {
			texts[i-batchStart] = nodeEmbeddingText(nodes[i].title, nodes[i].text)
		}
		vectors, embErr := embedding.EmbedBatchAs(emb, texts, embedding.RoleDocument)
		if embErr != nil {
			return embErr
		}
		// Drop this batch when the refresh was cancelled while the model ran.
		// Batches already persisted stay in the database.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := validateEmbeddingBatchOutput("node", vectors, batchEnd-batchStart, emb.Dim()); err != nil {
			return err
		}
		modelID := embeddingModelIdentifier(emb)
		items := make([]embeddingPersistBatchItem, len(vectors))
		for i, vec := range vectors {
			nodeIdx := batchStart + i
			if nodeIdx >= totalNodes {
				return fmt.Errorf("node embedding batch index %d exceeds %d nodes", nodeIdx, totalNodes)
			}
			// The read kept only a prefix. Match that prefix and the full character
			// length so a long page still persists, while an edit during the
			// model call does not keep a stale vector.
			items[i] = embeddingPersistBatchItem{
				entityID:   nodes[nodeIdx].id,
				vector:     vec,
				updateArgs: []interface{}{float32SliceToBytes(vec), nodes[nodeIdx].id, nodes[nodeIdx].title, nodes[nodeIdx].text, nodes[nodeIdx].textLen},
			}
		}
		persisted, err := s.persistEmbeddingsBatchIfCurrent(ctx, embeddingEntityNode, modelID, generation, `UPDATE document_nodes SET embedding = ?
			WHERE id = ? AND COALESCE(title, '') = ? AND substr(COALESCE(text, ''), 1, `+nodeEmbeddingReadCharsSQL+`) = ? AND length(COALESCE(text, '')) = ?`, items)
		if err != nil {
			return err
		}
		if persisted > 0 {
			s.invalidateVectorANN()
		} else if !s.isEmbedderGenerationCurrent(generation) {
			return nil
		}
		if onProgress != nil {
			onProgress(batchEnd, totalNodes)
		}
	}
	return nil
}

func nodeEmbeddingText(title, text string) string {
	t := text
	if title != "" && !strings.HasPrefix(t, title) {
		t = title + " " + t
	}
	const maxEmbedChars = 2000
	if len([]rune(t)) > maxEmbedChars {
		t = string([]rune(t)[:maxEmbedChars])
	}
	return t
}

// nodeEmbeddingReadCharsSQL is the document prefix, in characters, read while
// embedding. The model keeps 2000 runes, so a rebuild must not copy the rest
// of a long page into memory.
const nodeEmbeddingReadCharsSQL = "8000"

// extractQueryTermsForSnippet splits a query into meaningful terms for snippet extraction.
// Uses gse tokenization for CJK, keeping multi-char tokens. For non-CJK, splits on whitespace.
func extractQueryTermsForSnippet(query string) []string {
	if query == "" {
		return nil
	}
	if containsNoSpaceScriptRunes(query) {
		tokens := append(bm25.Tokenize(query), scriptNGrams(query, 2)...)
		var terms []string
		for _, t := range tokens {
			t = strings.TrimSpace(t)
			if t != "" && len([]rune(t)) >= 2 {
				terms = append(terms, t)
			}
		}
		if len(terms) > 0 {
			return terms
		}
	}
	// Fallback: split on whitespace
	var terms []string
	for _, w := range strings.Fields(query) {
		w = strings.TrimSpace(w)
		if len(w) >= 2 {
			terms = append(terms, w)
		}
	}
	return terms
}

// searchNodesByEmbedding performs vector similarity search on document_nodes.
// This is the root-cause fix for distillation loss: it searches the ORIGINAL
// document text embeddings, not the distilled card claims.
func (s *SQLiteStore) searchNodesByEmbedding(ctx context.Context, queryVec []float32, modelID string, generation uint64, opts SearchOptions, nodeTypes ...string) ([]SearchResult, error) {
	if !validEmbeddingVector(queryVec, 0) {
		return nil, nil
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = 5
	}

	where := []string{"n.embedding IS NOT NULL", "LENGTH(n.embedding) > 0"}
	args := make([]interface{}, 0)
	if len(nodeTypes) > 0 {
		normalized := normalizeSearchStrings(nodeTypes)
		if len(normalized) == 1 {
			where = append(where, "n.type = ?")
			args = append(args, normalized[0])
		} else if len(normalized) > 1 {
			placeholders := strings.TrimRight(strings.Repeat("?,", len(normalized)), ",")
			where = append(where, "n.type IN ("+placeholders+")")
			for _, nodeType := range normalized {
				args = append(args, nodeType)
			}
		}
	}
	where, args = appendSearchFilters(where, args, "s", opts)
	if modelID != "" {
		where = append(where, `EXISTS (SELECT 1 FROM knowledge_embedding_metadata em WHERE em.entity_type = 'node' AND em.entity_id = n.id AND em.model_id = ? AND em.dimension = ?)`)
		args = append(args, modelID, len(queryVec))
	}

	// Phase 1: load only (n.id, n.embedding) to score vectors without hydrating
	// 26 columns, parsing 4 timestamps, or copying document bodies for non-matching nodes.
	sqlQuery := `SELECT n.id, n.embedding
		FROM document_nodes n
		JOIN knowledge_sources s ON s.id = n.source_id
		WHERE ` + strings.Join(where, " AND ")

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		// Column may not exist yet
		if strings.Contains(err.Error(), "no such column") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()

	queryNorm, ok := embeddingVectorNorm(queryVec, 0)
	if !ok {
		return nil, nil
	}
	type scoredNodeStub struct {
		id     string
		vector []float32
		norm   float64
	}
	type matchedNode struct {
		id  string
		sim float64
	}
	useANN := s.approximateVectorSearchEnabled()
	var nodeStubs []scoredNodeStub
	var vectorCandidates []vectorANNVector
	var matched []matchedNode
	var scratchVec []float32
	if !useANN {
		scratchVec = make([]float32, len(queryVec))
	}

	for rows.Next() {
		var nodeID string
		var embBlob []byte
		if err := rows.Scan(&nodeID, &embBlob); err != nil {
			return nil, err
		}
		if !useANN {
			nodeNorm, ok := bytesToFloat32SliceIntoWithNorm(embBlob, scratchVec)
			if !ok {
				continue
			}
			sim := cosineSimilarityPrecomputed(queryVec, queryNorm, scratchVec, nodeNorm)
			if sim < 0.25 { // lower threshold for nodes (more content → noisier embedding)
				continue
			}
			matched = append(matched, matchedNode{id: nodeID, sim: sim})
			continue
		}
		nodeVec, nodeNorm, ok := bytesToFloat32SliceWithNorm(embBlob, len(queryVec))
		if !ok {
			continue
		}
		nodeStubs = append(nodeStubs, scoredNodeStub{id: nodeID, vector: nodeVec, norm: nodeNorm})
		vectorCandidates = append(vectorCandidates, vectorANNVector{key: "node:" + nodeID, vector: nodeVec, norm: nodeNorm})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if useANN && len(nodeStubs) > 0 {
		candidateIndexes := s.vectorANNCandidatesWithKey("node:"+modelID, generation, vectorCandidates, queryVec, queryNorm, limit*4, nil)
		matched = make([]matchedNode, 0, len(candidateIndexes))
		for _, index := range candidateIndexes {
			stub := nodeStubs[index]
			sim := cosineSimilarityPrecomputed(queryVec, queryNorm, stub.vector, stub.norm)
			if sim < 0.25 {
				continue
			}
			matched = append(matched, matchedNode{id: stub.id, sim: sim})
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}

	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].sim == matched[j].sim {
			return matched[i].id < matched[j].id
		}
		return matched[i].sim > matched[j].sim
	})
	results := make([]SearchResult, 0, limit)
	for offset := 0; offset < len(matched) && len(results) < limit; {
		need := limit - len(results)
		end := offset + need
		if end > len(matched) {
			end = len(matched)
		}
		batchIDs := make([]string, end-offset)
		for i := offset; i < end; i++ {
			batchIDs[i-offset] = matched[i].id
		}
		hydrated, err := s.hydrateNodeSearchResultsBatch(ctx, batchIDs)
		if err != nil {
			return nil, err
		}
		for i := offset; i < end && len(results) < limit; i++ {
			m := matched[i]
			res, ok := hydrated[m.id]
			if !ok {
				continue
			}
			res.Score = 1.0 + (m.sim-0.25)*4.0
			res.Citation = formatResultCitation(res)
			results = append(results, res)
		}
		offset = end
	}
	return results, nil
}

// hydrateNodeSearchResultsBatch loads metadata, source fields, and full text
// only for the final top-K node IDs chosen by cosine rank.
func (s *SQLiteStore) hydrateNodeSearchResultsBatch(ctx context.Context, ids []string) (map[string]SearchResult, error) {
	out := make(map[string]SearchResult, len(ids))
	if s == nil || s.db == nil || len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += knowledgeHydrateBatchSize {
		end := start + knowledgeHydrateBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(batch)), ",")
		args := make([]interface{}, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		sqlQuery := `SELECT n.id, COALESCE(n.title, ''), n.type, COALESCE(n.page, 0), COALESCE(n.text, ''),
			s.id, s.kind, s.uri, COALESCE(s.canonical_uri, ''), COALESCE(s.title, ''), COALESCE(s.author, ''), COALESCE(s.site_name, ''), COALESCE(s.published_at, ''), s.fetched_at, s.content_hash,
			COALESCE(s.owner_id, ''), COALESCE(s.tenant_id, ''), COALESCE(s.project_path, ''), COALESCE(s.topic_hint, ''), COALESCE(s.source_trust, 0.5), COALESCE(s.batch_id, ''), COALESCE(s.relative_path, ''), s.status, COALESCE(s.error_message, ''), s.created_at, s.updated_at
			FROM document_nodes n
			JOIN knowledge_sources s ON s.id = n.source_id
			WHERE n.id IN (` + placeholders + `)`
		rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var result SearchResult
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			if err := rows.Scan(&result.NodeID, &result.NodeTitle, &result.NodeType, &result.Page, &result.Snippet,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt); err != nil {
				_ = rows.Close()
				return nil, err
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "node"
			out[result.NodeID] = result
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
