package memory

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/bm25"
)

// bm25Index wraps the shared bm25.Index for memory entries.
type bm25Index struct {
	idx *bm25.Index
}

func newBM25Index() *bm25Index {
	return &bm25Index{idx: bm25.New()}
}

func (b *bm25Index) rebuild(entries []Entry) {
	b.idx.Rebuild(b.docsFor(entries))
}

// docsFor converts store entries into BM25 documents.
func (b *bm25Index) docsFor(entries []Entry) []bm25.Doc {
	docs := make([]bm25.Doc, 0, len(entries))
	for _, e := range entries {
		if !e.IsActive() {
			continue
		}
		docs = append(docs, entryToDoc(e))
	}
	return docs
}

// rebuildAsync builds the index in the background and returns a channel that
// is closed when the rebuild finished.
//
// The index lock is claimed before this returns, so a read that arrives while
// the rebuild runs waits for the complete index and a write that arrives in
// the meantime lands on top of it. That is the same guarantee the synchronous
// rebuild gives — only the blocking moved off the caller's goroutine.
func (b *bm25Index) rebuildAsync(entries []Entry) <-chan struct{} {
	return b.idx.RebuildAsync(b.docsFor(entries))
}

func (b *bm25Index) addEntry(e Entry) {
	if !e.IsActive() {
		b.removeEntry(e.ID)
		return
	}
	b.idx.Add(entryToDoc(e))
}

func (b *bm25Index) removeEntry(id string) {
	b.idx.Remove(id)
}

func (b *bm25Index) updateEntry(e Entry) {
	if !e.IsActive() {
		b.removeEntry(e.ID)
		return
	}
	b.idx.Update(entryToDoc(e))
}

func (b *bm25Index) score(query string) map[string]float64 {
	return b.idx.Score(query)
}

func (b *bm25Index) scoreSubset(query string, allowed map[string]struct{}) map[string]float64 {
	return b.idx.ScoreSubset(query, allowed)
}

func entryToDoc(e Entry) bm25.Doc {
	text := e.Content
	// Include CompactForm in the index; it may contain refined keywords
	// that the LLM compressor extracted from the original content.
	if e.CompactForm != "" && e.CompactForm != e.Content {
		text += " " + e.CompactForm
	}
	if len(e.Tags) > 0 {
		tagStr := strings.Join(e.Tags, " ")
		// Repeat tags to boost their BM25 term frequency weight.
		// Tags are curated labels with high signal-to-noise ratio; giving them
		// higher TF helps distinguish entries that share similar content but
		// differ in tags (e.g. "api-server" vs "gpu-server").
		text += " " + tagStr + " " + tagStr
	}
	// Include entity names in the index for entity-centric recall.
	// Entity tags (e.g. "entity:Alice", "relation:lives_in") are stripped
	// of their prefix and added to the searchable text.
	if len(e.Entities) > 0 {
		for _, ent := range e.Entities {
			if name, ok := semanticEntityTokenName(ent); ok {
				text += " " + name
			}
		}
	}
	return bm25.Doc{ID: e.ID, Text: text}
}
