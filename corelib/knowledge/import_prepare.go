package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

// Minimum items before paying goroutine overhead for intra-document prep.
const parallelPrepMinItems = 4

// parallelFor runs fn(i) for i in [0,n). Uses multiple workers when n is large
// enough that CJK FTS / card work benefits from multi-core.
func parallelFor(n int, fn func(i int)) {
	if n <= 0 {
		return
	}
	if n < parallelPrepMinItems {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	workers := importParallelWorkers(n)
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var wg sync.WaitGroup
	chunk := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		start := w * chunk
		end := start + chunk
		if end > n {
			end = n
		}
		if start >= end {
			break
		}
		wg.Add(1)
		go func(from, to int) {
			defer wg.Done()
			for i := from; i < to; i++ {
				fn(i)
			}
		}(start, end)
	}
	wg.Wait()
}

// prepareNodesForInsert assigns IDs and pre-computes FTS tokens + metadata JSON
// in parallel. Safe for fresh inserts where FTS DELETE is unnecessary.
func prepareNodesForInsert(nodes []DocumentNode) []lightPreparedNode {
	if len(nodes) == 0 {
		return nil
	}
	// Preserve the caller's backing slice: downstream card generation depends
	// on these generated IDs. Annotation only edits fields in-place and never
	// expands this low-level insertion path.
	annotated := annotateMultilingualNodeMetadata(nodes)
	copy(nodes, annotated)
	bm25.PrewarmDict()
	out := make([]lightPreparedNode, len(nodes))
	parallelFor(len(nodes), func(i int) {
		node := nodes[i]
		if node.ID == "" {
			node.ID = NewID("kdn")
		}
		node = sanitizeSnapshotDocumentNode(node)
		meta, _ := json.Marshal(node.Metadata)
		out[i] = lightPreparedNode{
			node:     node,
			ftsTitle: segmentTextForFTS(node.Title),
			ftsText:  segmentTextForFTS(node.Text),
			metaJSON: string(meta),
		}
	})
	// Write IDs back so later card building sees stable node IDs.
	for i := range nodes {
		nodes[i].ID = out[i].node.ID
	}
	return out
}

// prepareCardsAndFacts builds distilled cards/facts and pre-computes FTS + JSON
// fields with multi-core workers. Cards may already include embeddings.
func prepareCardsAndFacts(source Source, cards []Card) (prepCards []lightPreparedCard, prepFacts []lightPreparedFact) {
	if len(cards) == 0 {
		return nil, nil
	}
	bm25.PrewarmDict()
	type cardBundle struct {
		card  lightPreparedCard
		facts []lightPreparedFact
	}
	bundles := make([]cardBundle, len(cards))
	parallelFor(len(cards), func(i int) {
		card := enrichCardStructure(source, cards[i])
		if card.ID == "" {
			card.ID = NewID("kcard")
		}
		now := time.Now().UTC()
		if card.CreatedAt.IsZero() {
			card.CreatedAt = now
		}
		if card.UpdatedAt.IsZero() {
			card.UpdatedAt = now
		}
		if card.Confidence <= 0 {
			card.Confidence = 0.5
		}
		if card.Importance <= 0 {
			card.Importance = 1
		}
		if card.SourceTrust <= 0 {
			card.SourceTrust = 0.5
		}
		entitiesJSON, _ := json.Marshal(card.Entities)
		topicsJSON, _ := json.Marshal(card.Topics)
		tagsJSON, _ := json.Marshal(card.Tags)
		ftsSummary := cardFTSSummary(card)
		pc := lightPreparedCard{
			card:         card,
			entitiesJSON: string(entitiesJSON),
			topicsJSON:   string(topicsJSON),
			tagsJSON:     string(tagsJSON),
			ftsTitle:     segmentTextForFTS(card.Title),
			ftsClaim:     segmentTextForFTS(card.Claim),
			ftsSummary:   segmentTextForFTS(ftsSummary),
		}
		rawFacts := BuildFactsForCard(source, card)
		facts := make([]lightPreparedFact, 0, len(rawFacts))
		for _, fact := range rawFacts {
			if fact.ID == "" {
				fact.ID = NewID("kfact")
			}
			if fact.Confidence <= 0 {
				fact.Confidence = 0.5
			}
			facts = append(facts, lightPreparedFact{
				fact:       fact,
				ftsSubject: segmentTextForFTS(fact.Subject),
				ftsPred:    segmentTextForFTS(fact.Predicate),
				ftsObject:  segmentTextForFTS(fact.Object),
			})
		}
		bundles[i] = cardBundle{card: pc, facts: facts}
	})
	prepCards = make([]lightPreparedCard, 0, len(cards))
	prepFacts = make([]lightPreparedFact, 0, len(cards)*2)
	for _, b := range bundles {
		prepCards = append(prepCards, b.card)
		prepFacts = append(prepFacts, b.facts...)
	}
	return prepCards, prepFacts
}

// buildCardsForNodesFast builds rule cards with optional multi-core fan-out for
// multi-section documents (common for single large markdown/PDF text extracts).
func buildCardsForNodesFast(source Source, nodes []DocumentNode) []Card {
	if len(nodes) < parallelPrepMinItems {
		return BuildCardsForNodes(source, nodes)
	}
	perNode := make([][]Card, len(nodes))
	now := time.Now().UTC()
	parallelFor(len(nodes), func(i int) {
		// Reuse the single-node path of BuildCardsForNodes via a one-element slice
		// to keep list-structure / entity logic identical.
		cards := BuildCardsForNodes(source, nodes[i:i+1])
		// BuildCardsForNodes stamps CreatedAt with its own now; normalize for stability.
		for j := range cards {
			if cards[j].CreatedAt.IsZero() {
				cards[j].CreatedAt = now
			}
			if cards[j].UpdatedAt.IsZero() {
				cards[j].UpdatedAt = now
			}
		}
		perNode[i] = cards
	})
	out := make([]Card, 0, len(nodes))
	for _, cards := range perNode {
		out = append(out, cards...)
	}
	return out
}

// insertDocumentNodesFast writes nodes with prepared statements and precomputed FTS.
func insertDocumentNodesFast(ctx context.Context, tx *sql.Tx, nodes []DocumentNode) error {
	if len(nodes) == 0 {
		return nil
	}
	prepared := prepareNodesForInsert(nodes)
	// Node-only prepared statements (avoid preparing unused card/fact SQL).
	nodeIns, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO document_nodes
		(id, source_id, parent_id, type, title, text, level, page, sheet_name, row_range, col_range, xpath, offset, metadata_json, token_count, image_asset_id, chunk_index, extractor, language, script)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer nodeIns.Close()
	nodeFTSIns, err := tx.PrepareContext(ctx, `INSERT INTO document_nodes_fts(node_id, title, text) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer nodeFTSIns.Close()
	for _, pn := range prepared {
		node := pn.node
		imageAssetID, chunkIndex, extractor, language, script := documentNodeIndexedFields(node.Metadata)
		if _, err := nodeIns.ExecContext(ctx,
			node.ID, node.SourceID, node.ParentID, node.Type, node.Title, node.Text, node.Level, node.Page, node.SheetName,
			node.RowRange, node.ColRange, node.XPath, node.Offset, pn.metaJSON, node.TokenCount, imageAssetID, chunkIndex, extractor, language, script,
		); err != nil {
			return err
		}
		if _, err := nodeFTSIns.ExecContext(ctx, node.ID, pn.ftsTitle, pn.ftsText); err != nil {
			return err
		}
	}
	return nil
}

// distillAndSaveCardsFast is the multi-core-aware path used by single-file and
// multi-node imports: parallel FTS/fact prep + prepared SQL inserts.
// distilledCardWrite is the card batch produced before any SQL. The model call
// and embedding run while the directory import is not holding a transaction.
type distilledCardWrite struct {
	cards            []Card
	embeddingModelID string
}

func (s *SQLiteStore) prepareDistilledCards(ctx context.Context, source Source, nodes []DocumentNode, mode string) (*distilledCardWrite, error) {
	return s.prepareDistilledCardsEmbed(ctx, source, nodes, mode, true)
}

// prepareDistilledCardsEmbed builds claims before any SQL write. embedCards is
// false when the caller is rebuilding body indexes: those vectors come from
// node text and row text, not from the claim.
func (s *SQLiteStore) prepareDistilledCardsEmbed(ctx context.Context, source Source, nodes []DocumentNode, mode string, embedCards bool) (*distilledCardWrite, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	// Ensure node IDs exist (insertDocumentNodesFast may have assigned them already).
	for i := range nodes {
		if nodes[i].ID == "" {
			nodes[i].ID = NewID("kdn")
		}
	}

	cards := buildCardsForNodesFast(source, nodes)
	if s != nil && s.distiller != nil && shouldUseLLMForMode(mode, source, nodes) {
		if llmCards, err := s.distiller.DistillCards(ctx, source, nodes); err == nil && len(llmCards) > 0 {
			cards = bindDistilledCardsToNodes(NormalizeDistilledCards(source, llmCards), nodes)
		}
	}
	if len(cards) == 0 {
		return nil, nil
	}

	embeddingModelID := ""
	if embedCards {
		if emb, _ := s.currentEmbedderSnapshot(); emb != nil && !embedding.IsNoop(emb) {
			embeddingModelID = embeddingModelIdentifier(emb)
			texts := make([]string, len(cards))
			for i, card := range cards {
				texts[i] = cardEmbeddingText(card)
			}
			if vectors, err := embedding.EmbedBatchAs(emb, texts, embedding.RoleDocument); err == nil && len(vectors) == len(cards) {
				for i := range cards {
					cards[i].Embedding = vectors[i]
				}
			}
		}
	}
	return &distilledCardWrite{cards: cards, embeddingModelID: embeddingModelID}, nil
}

func (s *SQLiteStore) writeDistilledCards(ctx context.Context, tx *sql.Tx, source Source, prepared *distilledCardWrite) (Source, error) {
	if prepared == nil || len(prepared.cards) == 0 {
		return source, nil
	}
	if tx == nil {
		return source, fmt.Errorf("knowledge import transaction is nil")
	}
	prepCards, prepFacts := prepareCardsAndFacts(source, prepared.cards)
	stmts, err := prepareLightImportStmts(ctx, tx)
	if err != nil {
		return source, err
	}
	defer stmts.Close()
	if err := insertPreparedCardsFacts(ctx, tx, stmts, prepCards, prepFacts, prepared.embeddingModelID); err != nil {
		return source, err
	}
	source.Status = StatusDistilled
	source.UpdatedAt = time.Now().UTC()
	// The caller owns the stamp. Import stamps before this write; rebuild keeps
	// the owner already stored on the source.
	return source, insertSource(ctx, tx, source)
}

func (s *SQLiteStore) distillAndSaveCardsFast(ctx context.Context, tx *sql.Tx, source Source, nodes []DocumentNode, mode string) (Source, error) {
	prepared, err := s.prepareDistilledCards(ctx, source, nodes, mode)
	if err != nil || prepared == nil {
		return source, err
	}
	return s.writeDistilledCards(ctx, tx, source, prepared)
}

// insertPreparedCardsFacts writes precomputed cards and facts (shared by multi-file
// and single-file fast paths).
func insertPreparedCardsFacts(ctx context.Context, tx *sql.Tx, stmts *lightImportStmts, cards []lightPreparedCard, facts []lightPreparedFact, modelID string) error {
	for _, pc := range cards {
		card := pc.card
		var embBlob interface{}
		if len(card.Embedding) > 0 {
			embBlob = float32SliceToBytes(card.Embedding)
		}
		if _, err := stmts.cardIns.ExecContext(ctx,
			card.ID, card.SourceID, nullableString(card.NodeID), card.Title, card.Claim, card.Summary,
			pc.entitiesJSON, pc.topicsJSON, pc.tagsJSON,
			card.ProjectPath, card.OwnerID, card.TenantID, formatTime(card.ValidAt), formatTime(card.InvalidAt),
			card.Confidence, card.Importance, card.SourceTrust, embBlob, formatTime(card.CreatedAt), formatTime(card.UpdatedAt),
		); err != nil {
			return err
		}
		if _, err := stmts.cardFTSIns.ExecContext(ctx, card.ID, pc.ftsTitle, pc.ftsClaim, pc.ftsSummary); err != nil {
			return err
		}
		if err := upsertEmbeddingMetadataTx(ctx, tx, embeddingEntityCard, card.ID, modelID, len(card.Embedding)); err != nil {
			return err
		}
	}
	for _, pf := range facts {
		fact := pf.fact
		if _, err := stmts.factIns.ExecContext(ctx,
			fact.ID, fact.CardID, fact.SourceID, fact.Subject, fact.Predicate, fact.Object, boolInt(fact.Negated),
			formatTime(fact.ValidAt), formatTime(fact.InvalidAt), fact.Confidence,
		); err != nil {
			return err
		}
		if _, err := stmts.factFTSIns.ExecContext(ctx, fact.ID, pf.ftsSubject, pf.ftsPred, pf.ftsObject); err != nil {
			return err
		}
	}
	return nil
}

// lookupContentHashes returns each hash that already belongs to this import's
// owner, with the source id a duplicate skip should keep. Used by small-batch
// ImportFiles to avoid loading every hash in the knowledge base.
func (s *SQLiteStore) lookupContentHashes(ctx context.Context, req DirectoryImportRequest, hashes []string) (map[string]string, error) {
	out := make(map[string]string)
	if len(hashes) == 0 {
		return out, nil
	}
	// Deduplicate inputs.
	uniq := make([]string, 0, len(hashes))
	seen := make(map[string]struct{}, len(hashes))
	for _, h := range hashes {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		uniq = append(uniq, h)
	}
	if len(uniq) == 0 {
		return out, nil
	}

	ownerID := s.ownerForExistingSourceLookup(req.OwnerID)
	wantedProject := ""
	if req.SaveScope == SaveScopeProject {
		wantedProject = strings.TrimSpace(req.ProjectPath)
	}
	type hashChoice struct {
		id, owner, updated, project string
		member                      bool
	}
	chosen := make(map[string]hashChoice, len(uniq))
	const batch = 80
	for start := 0; start < len(uniq); start += batch {
		end := start + batch
		if end > len(uniq) {
			end = len(uniq)
		}
		chunk := uniq[start:end]
		memberSQL := "0"
		args := make([]any, 0, len(chunk)+8)
		if wantedProject != "" {
			memberSQL = "CASE WHEN EXISTS (SELECT 1 FROM knowledge_memberships m WHERE m.source_id = knowledge_sources.id AND m.kind = ? AND m.scope_key = ?) THEN 1 ELSE 0 END"
			args = append(args, MembershipKindProject, wantedProject)
		}
		where := []string{"content_hash IN (" + placeholders(len(chunk)) + ")"}
		for _, h := range chunk {
			args = append(args, h)
		}
		if req.TenantID != "" {
			where = append(where, "tenant_id = ?")
			args = append(args, req.TenantID)
		}
		if clause, ownerArgs := contentHashOwnerFilter(ownerID); clause != "" {
			where = append(where, clause)
			args = append(args, ownerArgs...)
		}
		if clause, projectArgs := contentHashProjectFilter(ownerID, req.ProjectPath, req.SaveScope); clause != "" {
			where = append(where, clause)
			args = append(args, projectArgs...)
		}
		q := `SELECT content_hash, id, COALESCE(owner_id, ''), COALESCE(updated_at, ''), COALESCE(project_path, ''), ` + memberSQL + ` FROM knowledge_sources WHERE ` + joinAND(where)
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var hash, id, owner, updated, project string
			var member int
			if err := rows.Scan(&hash, &id, &owner, &updated, &project, &member); err != nil {
				rows.Close()
				return nil, err
			}
			if hash == "" || id == "" {
				continue
			}
			isMember := member == 1
			if prev, ok := chosen[hash]; ok && !preferContentHashSource(ownerID, owner, updated, project, isMember, prev.owner, prev.updated, prev.project, prev.member, wantedProject) {
				continue
			}
			chosen[hash] = hashChoice{id: id, owner: owner, updated: updated, project: project, member: isMember}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	for hash, choice := range chosen {
		out[hash] = choice.id
	}
	return out, nil
}

// preferContentHashSource reports whether the candidate should replace the
// current hash choice. The row stored in this project wins. A row this project
// already members comes next, ahead of a newer row in another project.
func preferContentHashSource(wanted, owner, updated, project string, member bool, currentOwner, currentUpdated, currentProject string, currentMember bool, wantedProject string) bool {
	if strings.TrimSpace(wanted) == "" {
		if wantedProject != "" {
			left := projectChoiceRank(project, member, wantedProject)
			right := projectChoiceRank(currentProject, currentMember, wantedProject)
			if left != right {
				return left < right
			}
		}
		return updated > currentUpdated
	}
	left := hashOwnerRank(owner, wanted)
	right := hashOwnerRank(currentOwner, wanted)
	if left != right {
		return left < right
	}
	if wantedProject != "" {
		leftProject := projectChoiceRank(project, member, wantedProject)
		rightProject := projectChoiceRank(currentProject, currentMember, wantedProject)
		if leftProject != rightProject {
			return leftProject < rightProject
		}
	}
	owner = strings.TrimSpace(owner)
	currentOwner = strings.TrimSpace(currentOwner)
	wanted = strings.TrimSpace(wanted)
	if (owner == wanted) != (currentOwner == wanted) {
		return owner == wanted
	}
	return updated > currentUpdated
}

func projectMatchRank(stored, wanted string) int {
	if strings.TrimSpace(stored) == strings.TrimSpace(wanted) {
		return 0
	}
	return 1
}

// projectChoiceRank prefers the row stored in this project, then a row this
// project already members, then any other row.
func projectChoiceRank(project string, member bool, wanted string) int {
	if strings.TrimSpace(wanted) == "" {
		return 0
	}
	if projectMatchRank(project, wanted) == 0 {
		return 0
	}
	if member {
		return 1
	}
	return 2
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	b := make([]byte, 0, n*2)
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b)
}

func joinAND(parts []string) string {
	if len(parts) == 0 {
		return "1=1"
	}
	out := parts[0]
	for i := 1; i < len(parts); i++ {
		out += " AND " + parts[i]
	}
	return out
}

// applyExistingHashSkips marks queued items whose content hash already exists.
// localUpdate wins over existing when this batch will replace a local source
// with that hash: the copy keeps the local id, and the local path stays queued.
func applyExistingHashSkips(result DirectoryImportResult, items []ImportItem, existing map[string]string, blocked map[string]struct{}, localUpdate map[string]string) (DirectoryImportResult, []ImportItem) {
	if len(existing) == 0 && len(localUpdate) == 0 {
		return result, items
	}
	for i := range items {
		item := &items[i]
		if item.FileHash == "" {
			continue
		}
		if _, skip := blocked[item.FilePath]; skip && item.Status == ItemStatusQueued {
			continue
		}
		sourceID := strings.TrimSpace(localUpdate[item.FileHash])
		if sourceID == "" {
			sourceID = strings.TrimSpace(existing[item.FileHash])
		}
		if sourceID == "" {
			continue
		}
		// A second copy in this scan was marked duplicate before the database
		// lookup. Keep its source id without counting the skip twice.
		if item.Status == ItemStatusSkippedDuplicate {
			if strings.TrimSpace(item.SourceID) == "" {
				item.SourceID = sourceID
			}
			continue
		}
		if item.Status != ItemStatusQueued {
			continue
		}
		item.Status = ItemStatusSkippedDuplicate
		item.SourceID = sourceID
		item.ErrorMessage = "duplicate content hash"
		item.UpdatedAt = time.Now().UTC()
		result.QueuedFiles--
		result.DuplicateFiles++
		result.SkippedFiles++
		if result.QueuedFiles < 0 {
			result.QueuedFiles = 0
		}
		// Queued items contributed to EstimatedBytes during scan; reverse that.
		if item.FileSize > 0 && result.EstimatedBytes >= item.FileSize {
			result.EstimatedBytes -= item.FileSize
		} else if item.FileSize > 0 {
			result.EstimatedBytes = 0
		}
	}
	result.Items = items
	return result, items
}

// requeueBlockedHashSkips puts a within-batch duplicate back in the import when
// this project already has that path with different bytes. The scan marked it
// duplicate before the database lookup, so the path update would otherwise be lost.
func requeueBlockedHashSkips(result DirectoryImportResult, items []ImportItem, blocked map[string]struct{}) (DirectoryImportResult, []ImportItem) {
	if len(blocked) == 0 {
		return result, items
	}
	for i := range items {
		item := &items[i]
		if _, ok := blocked[item.FilePath]; !ok || item.Status != ItemStatusSkippedDuplicate {
			continue
		}
		item.Status = ItemStatusQueued
		item.SourceID = ""
		item.ErrorMessage = ""
		item.UpdatedAt = time.Now().UTC()
		result.QueuedFiles++
		result.DuplicateFiles--
		result.SkippedFiles--
		if result.DuplicateFiles < 0 {
			result.DuplicateFiles = 0
		}
		if result.SkippedFiles < 0 {
			result.SkippedFiles = 0
		}
		if item.FileSize > 0 {
			result.EstimatedBytes += item.FileSize
		}
	}
	result.Items = items
	return result, items
}
