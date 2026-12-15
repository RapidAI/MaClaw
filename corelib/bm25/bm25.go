// Package bm25 provides a reusable in-memory BM25 index with gse-based
// Chinese/English tokenization.
package bm25

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"math"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-ego/gse"
)

// global gse segmenter (initialized once)
var (
	seg     gse.Segmenter
	segOnce sync.Once
	segDone chan struct{} // closed when dictionary loading finishes
	// segMu serializes Cut: gse's DAG/HMM paths use package-level Segmenter state
	// that is not safe for concurrent Cut from parallel import FTS prep.
	segMu sync.Mutex
)

func init() {
	segDone = make(chan struct{})
}

// PrewarmDict starts loading the gse dictionary in a background goroutine.
// Call this early at startup so the dictionary is ready by the time the first
// BM25 query arrives. Safe to call multiple times (sync.Once guarded).
func PrewarmDict() {
	go initSeg()
}

func initSeg() {
	segOnce.Do(func() {
		// Deliberately does not redirect the global logger.
		//
		// This used to be log.SetOutput(io.Discard) around LoadDict to hide
		// gse's verbose progress lines. LoadDict takes seconds, and log.SetOutput
		// is process-global: every log line from every goroutine was discarded
		// for that whole window, which is exactly the startup window. It also
		// raced with the app's own log.SetOutput (openLogSinks/closeLogSinks),
		// so the restore could clobber the file sink. That is what made startup
		// log lines disappear intermittently. A few verbose gse lines are a much
		// smaller price.
		start := time.Now()
		seg.LoadDict()
		log.Printf("[bm25] dictionary loaded err=none took=%v", time.Since(start).Round(time.Millisecond))
		close(segDone)
	})
}

// waitSeg blocks until the gse dictionary is loaded.
func waitSeg() {
	initSeg() // ensure started
	<-segDone
}

// Doc represents a document in the index.
type Doc struct {
	ID   string
	Text string // combined text to index
}

// Index is a thread-safe in-memory BM25 index.
type Index struct {
	mu       sync.RWMutex
	docs     []indexedDoc
	docIndex map[string]int
	df       map[string]int
	postings map[string][]int
	totalLen int
	avgDL    float64
	k1       float64
	b        float64
	docsHash string // hash of the last Rebuild input, used by RebuildIfChanged
}

type indexedDoc struct {
	id     string
	tf     map[string]int
	length int
}

// New creates an empty BM25 index with standard parameters.
//
// It deliberately does not wait for the gse dictionary. Constructing an index is
// pure allocation; blocking here made every startup pay for a dictionary that
// only the first real tokenization needs, and Waits stacked up in whichever
// constructor happened to run first. Segment (and therefore Tokenize and every
// Rebuild) already waits, so the load still happens exactly once.
func New() *Index {
	return &Index{k1: 1.2, b: 0.75}
}

type indexGeneration struct {
	docs     []indexedDoc
	docIndex map[string]int
	df       map[string]int
	postings map[string][]int
	totalLen int
	avgDL    float64
}

func buildIndexGeneration(docs []Doc) indexGeneration {
	// Build the new generation in locals before taking the write lock. A panic
	// while tokenizing (gse on malformed input) leaves the previous generation
	// intact, and concurrent readers keep querying without stalling on gse.
	built := make([]indexedDoc, len(docs))
	docIndex := make(map[string]int, len(docs))
	df := make(map[string]int)
	postings := make(map[string][]int)
	totalLen := 0
	for i, d := range docs {
		doc := tokenizeDoc(d)
		built[i] = doc
		docIndex[doc.id] = i
		totalLen += doc.length
		for term := range doc.tf {
			df[term]++
			postings[term] = append(postings[term], i)
		}
	}
	avgDL := 1.0
	if len(docs) > 0 {
		avgDL = float64(totalLen) / float64(len(docs))
	}
	return indexGeneration{
		docs:     built,
		docIndex: docIndex,
		df:       df,
		postings: postings,
		totalLen: totalLen,
		avgDL:    avgDL,
	}
}

func (idx *Index) applyGenerationLocked(gen indexGeneration) {
	idx.docs = gen.docs
	idx.docIndex = gen.docIndex
	idx.df = gen.df
	idx.postings = gen.postings
	idx.totalLen = gen.totalLen
	idx.avgDL = gen.avgDL
}

// Rebuild reconstructs the entire index from a slice of documents.
func (idx *Index) Rebuild(docs []Doc) {
	gen := buildIndexGeneration(docs)
	h := hashDocs(docs)
	idx.mu.Lock()
	idx.applyGenerationLocked(gen)
	idx.docsHash = h
	idx.mu.Unlock()
}

// RebuildAsync reconstructs the entire index from a slice of documents in the
// background and returns a channel that is closed when the rebuild finished.
//
// The rebuild claims the index lock before RebuildAsync returns, so a reader
// or a writer that arrives later waits for the complete index exactly like it
// would during a synchronous Rebuild. The index is never observed half-built,
// and a write can never be overwritten by the rebuild: the write can only take
// the lock after the rebuild released it.
//
// The caller owns the docs slice until the returned channel is closed.
func (idx *Index) RebuildAsync(docs []Doc) <-chan struct{} {
	claimed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		idx.mu.Lock()
		defer idx.mu.Unlock()
		// The lock is held from here on, so no reader or writer can slip in
		// between the snapshot the caller took and this rebuild.
		close(claimed)
		// A panic in a background goroutine takes the whole process down,
		// while the same panic in the synchronous Rebuild reaches the caller
		// (the store constructor, which reports it and falls back). Recover
		// here and keep the previous index generation: rebuildLocked swaps
		// the new generation in only after every document is tokenized.
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[bm25] background rebuild panic (recovered): %v\n%s", r, debug.Stack())
			}
		}()
		t0 := time.Now()
		idx.rebuildLocked(docs)
		idx.docsHash = hashDocs(docs)
		// Only report rebuilds that actually cost something. Empty stores are
		// rebuilt for every project scope (and for every store in the test
		// suite), and one log line per rebuild drowns the signal we want:
		// how long the startup rebuild of the real memory library took.
		if took := time.Since(t0); took >= 50*time.Millisecond {
			log.Printf("[bm25] background rebuild done err=none docs=%d took=%v", len(docs), took.Round(time.Millisecond))
		}
	}()
	<-claimed
	return done
}

// RebuildIfChanged rebuilds the index only if the docs have changed since the
// last Rebuild/RebuildIfChanged call. Returns true if a rebuild occurred.
func (idx *Index) RebuildIfChanged(docs []Doc) bool {
	h := hashDocs(docs)
	idx.mu.RLock()
	unchanged := h == idx.docsHash
	idx.mu.RUnlock()
	if unchanged {
		return false
	}
	gen := buildIndexGeneration(docs)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if h == idx.docsHash {
		return false
	}
	idx.applyGenerationLocked(gen)
	idx.docsHash = h
	return true
}

func (idx *Index) rebuildLocked(docs []Doc) {
	idx.applyGenerationLocked(buildIndexGeneration(docs))
}

// Add appends a single document to the index.
func (idx *Index) Add(d Doc) {
	doc := tokenizeDoc(d)

	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.ensureAuxIndexesLocked()
	pos := len(idx.docs)
	idx.docIndex[doc.id] = pos
	idx.docs = append(idx.docs, doc)
	idx.totalLen += doc.length
	idx.avgDL = float64(idx.totalLen) / float64(len(idx.docs))
	for term := range doc.tf {
		idx.df[term]++
		idx.postings[term] = append(idx.postings[term], pos)
	}
	idx.docsHash = "" // invalidate cache
}

// Remove removes a document by ID.
func (idx *Index) Remove(id string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if len(idx.docs) == 0 {
		return
	}
	idx.ensureAuxIndexesLocked()
	pos, ok := idx.docIndex[id]
	if !ok || pos < 0 || pos >= len(idx.docs) || idx.docs[pos].id != id {
		found := -1
		for i, d := range idx.docs {
			if d.id == id {
				found = i
				break
			}
		}
		if found < 0 {
			return
		}
		pos = found
	}

	removed := idx.docs[pos]
	idx.totalLen -= removed.length
	delete(idx.docIndex, id)
	for term := range removed.tf {
		if n := idx.df[term]; n <= 1 {
			delete(idx.df, term)
			delete(idx.postings, term)
		} else {
			idx.df[term] = n - 1
			idx.postings[term] = removePostingPos(idx.postings[term], pos)
		}
	}

	last := len(idx.docs) - 1
	if pos != last {
		moved := idx.docs[last]
		idx.docs[pos] = moved
		idx.docIndex[moved.id] = pos
		for term := range moved.tf {
			replacePostingPos(idx.postings[term], last, pos)
		}
	}
	idx.docs[last] = indexedDoc{}
	idx.docs = idx.docs[:last]
	if len(idx.docs) == 0 {
		idx.totalLen = 0
		idx.avgDL = 1
	} else {
		idx.avgDL = float64(idx.totalLen) / float64(len(idx.docs))
	}
	idx.docsHash = "" // invalidate cache
}

// Prepared is a batch of documents that have already been tokenized.
// Build it with Prepare before taking the caller's lock. ReplacePrepared
// then inserts that batch without tokenizing documents that stay.
type Prepared struct {
	docs []indexedDoc
}

// Prepare tokenizes add. Duplicate IDs keep the last document.
// An empty batch does not touch the segmenter.
func Prepare(add []Doc) Prepared {
	if len(add) == 0 {
		return Prepared{}
	}
	docs := make([]indexedDoc, 0, len(add))
	at := make(map[string]int, len(add))
	for _, d := range add {
		doc := tokenizeDoc(d)
		if i, ok := at[doc.id]; ok {
			docs[i] = doc
			continue
		}
		at[doc.id] = len(docs)
		docs = append(docs, doc)
	}
	return Prepared{docs: docs}
}

// Replace drops removeIDs and inserts add.
// Added documents are tokenized before the index lock is taken.
// Document frequency is adjusted from the removed and added term sets.
// Documents that stay are not retokenized.
func (idx *Index) Replace(removeIDs []string, add []Doc) {
	if idx == nil {
		return
	}
	idx.ReplacePrepared(removeIDs, Prepare(add))
}

// ReplacePrepared inserts a batch from Prepare.
// It does not tokenize. removeIDs and the prepared IDs are both dropped
// before the batch is appended, so an ID in the batch replaces the old document.
func (idx *Index) ReplacePrepared(removeIDs []string, prepared Prepared) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.replaceLocked(removeIDs, prepared.docs)
}

// Clone copies the index structure into a new Index.
// Term-frequency maps are shared. They are immutable after tokenization, and
// Replace mutates only the clone's document list and document frequencies.
// A search that already loaded the published pointer keeps scoring that
// generation while the clone is edited and then swapped in.
func (idx *Index) Clone() *Index {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	docs := make([]indexedDoc, len(idx.docs))
	copy(docs, idx.docs)
	df := make(map[string]int, len(idx.df))
	for term, n := range idx.df {
		df[term] = n
	}
	docIndex := make(map[string]int, len(idx.docIndex))
	for id, at := range idx.docIndex {
		docIndex[id] = at
	}
	postings := make(map[string][]int, len(idx.postings))
	for term, list := range idx.postings {
		// Full-slice cap ensures a subsequent append on either generation
		// allocates its own backing array instead of mutating shared memory.
		postings[term] = list[:len(list):len(list)]
	}
	return &Index{
		docs:     docs,
		docIndex: docIndex,
		df:       df,
		postings: postings,
		totalLen: idx.totalLen,
		avgDL:    idx.avgDL,
		k1:       idx.k1,
		b:        idx.b,
		docsHash: idx.docsHash,
	}
}

func (idx *Index) replaceLocked(removeIDs []string, added []indexedDoc) {
	if len(removeIDs) == 0 && len(added) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(removeIDs)+len(added))
	for _, id := range removeIDs {
		if id != "" {
			drop[id] = struct{}{}
		}
	}
	for _, doc := range added {
		if doc.id != "" {
			drop[doc.id] = struct{}{}
		}
	}
	if idx.df == nil {
		idx.df = map[string]int{}
	}
	kept := make([]indexedDoc, 0, len(idx.docs)+len(added))
	for _, doc := range idx.docs {
		if _, ok := drop[doc.id]; !ok {
			kept = append(kept, doc)
			continue
		}
		for term := range doc.tf {
			n := idx.df[term]
			if n <= 1 {
				delete(idx.df, term)
				continue
			}
			idx.df[term] = n - 1
		}
	}
	for _, doc := range added {
		if doc.id == "" {
			continue
		}
		kept = append(kept, doc)
		for term := range doc.tf {
			idx.df[term]++
		}
	}
	idx.docs = kept
	idx.rebuildAuxIndexesLocked()
	idx.docsHash = ""
}

// Update replaces a document in the index. If not found, appends it.
func (idx *Index) Update(d Doc) {
	doc := tokenizeDoc(d)

	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.ensureAuxIndexesLocked()
	if pos, ok := idx.docIndex[d.ID]; ok && pos >= 0 && pos < len(idx.docs) && idx.docs[pos].id == d.ID {
		existing := idx.docs[pos]
		idx.totalLen += doc.length - existing.length
		for term := range existing.tf {
			if _, still := doc.tf[term]; still {
				continue
			}
			if n := idx.df[term]; n <= 1 {
				delete(idx.df, term)
				delete(idx.postings, term)
			} else {
				idx.df[term] = n - 1
				idx.postings[term] = removePostingPos(idx.postings[term], pos)
			}
		}
		for term := range doc.tf {
			if _, had := existing.tf[term]; had {
				continue
			}
			idx.df[term]++
			idx.postings[term] = append(idx.postings[term], pos)
		}
		idx.docs[pos] = doc
		idx.avgDL = float64(idx.totalLen) / float64(len(idx.docs))
		idx.docsHash = "" // invalidate cache
		return
	}
	pos := len(idx.docs)
	idx.docIndex[doc.id] = pos
	idx.docs = append(idx.docs, doc)
	idx.totalLen += doc.length
	idx.avgDL = float64(idx.totalLen) / float64(len(idx.docs))
	for term := range doc.tf {
		idx.df[term]++
		idx.postings[term] = append(idx.postings[term], pos)
	}
	idx.docsHash = "" // invalidate cache
}

// Score computes BM25 scores for all documents against the query string.
// Returns a map of document ID → BM25 score (only positive scores included).
func (idx *Index) Score(query string) map[string]float64 {
	terms, requireAll := scoreQueryTerms(query)
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.docs) == 0 {
		return nil
	}
	return idx.scoreTermsLocked(terms, requireAll, nil)
}

// ScoreWithTokens is like Score but accepts pre-tokenized query tokens.
// This avoids re-tokenizing the same query when both Score and external code
// need the tokens (e.g. experience matching in Router).
func (idx *Index) ScoreWithTokens(queryTokens []string) map[string]float64 {
	if len(queryTokens) == 0 {
		return nil
	}
	// Deduplicate query tokens before taking the read lock.
	seen := make(map[string]struct{}, len(queryTokens))
	unique := make([]string, 0, len(queryTokens))
	for _, qt := range queryTokens {
		if _, ok := seen[qt]; !ok {
			seen[qt] = struct{}{}
			unique = append(unique, qt)
		}
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.docs) == 0 {
		return nil
	}
	return idx.scoreTermsLocked(unique, false, nil)
}

// ScoreSubset computes BM25 scores only for documents whose IDs are in allowed.
// Document frequency and average length still use the full index so scores stay
// comparable with Score(); only the final scoring loop is pruned.
func (idx *Index) ScoreSubset(query string, allowed map[string]struct{}) map[string]float64 {
	if len(allowed) == 0 {
		return nil
	}
	terms, requireAll := scoreQueryTerms(query)
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.docs) == 0 {
		return nil
	}
	return idx.scoreTermsLocked(terms, requireAll, allowed)
}

// scoreQueryLocked scores query against the index. allowed nil scores every
// document. A strict name is a conjunction of its real spans, so overlapping
// n-grams cannot rank a different person who only shares 中国人 or 奇安信.
func (idx *Index) scoreQueryLocked(query string, allowed map[string]struct{}) map[string]float64 {
	if len(idx.docs) == 0 {
		return nil
	}
	terms, requireAll := scoreQueryTerms(query)
	return idx.scoreTermsLocked(terms, requireAll, allowed)
}

// ScoreOverlaps scores ordinary words. It does not apply the short-name
// conjunction: a workflow request such as 帮我做个竞品分析 contains a template
// name and also the words around it, and those surrounding words are not
// required to appear in the template.
func (idx *Index) ScoreOverlaps(query string) map[string]float64 {
	terms := uniqueTerms(Tokenize(query))
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.docs) == 0 {
		return nil
	}
	return idx.scoreTermsLocked(terms, false, nil)
}

// ScoreDistinctiveOverlaps scores a capability lookup. A hit must contain a
// query term that is uncommon in this index. A term that appears in more than
// a quarter of the documents is generic; generic overlap alone is not a match.
// When every in-index overlap is generic, the result is empty: the rest of
// the query is a capability this catalog does not have.
func (idx *Index) ScoreDistinctiveOverlaps(query string) map[string]float64 {
	// Segment, not Tokenize. Overlapping character n-grams are recall hints for
	// ordinary search. They are not evidence that a tool implements a capability:
	// 文生图 and 正文 share no word, but a 2-gram can still overlap.
	raw := uniqueTerms(Segment(query))
	terms := make([]string, 0, len(raw))
	for _, term := range raw {
		if utf8.RuneCountInString(term) < 2 {
			continue
		}
		terms = append(terms, term)
	}
	if len(terms) == 0 {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.docs) == 0 {
		return nil
	}
	n := len(idx.docs)
	distinctive := make([]string, 0, len(terms))
	for _, term := range terms {
		df := idx.df[term]
		if df == 0 {
			continue
		}
		// A word that occurs in one document, or in at most a quarter of the
		// catalog, identifies a capability. A word shared by most documents
		// does not, even when the catalog itself is small.
		if df == 1 || df*4 <= n {
			distinctive = append(distinctive, term)
		}
	}
	if len(distinctive) == 0 {
		return map[string]float64{}
	}
	return idx.scoreTermsLocked(distinctive, false, nil)
}

func (idx *Index) scoreTermsLocked(terms []string, requireAll bool, allowed map[string]struct{}) map[string]float64 {
	if len(terms) == 0 {
		return nil
	}

	n := float64(len(idx.docs))
	idf := make(map[string]float64, len(terms))
	for _, term := range terms {
		freq := idx.df[term]
		if freq == 0 {
			if requireAll {
				return map[string]float64{}
			}
			continue
		}
		idf[term] = math.Log((n-float64(freq)+0.5)/(float64(freq)+0.5) + 1.0)
	}

	k1Plus1 := idx.k1 + 1
	oneMinusB := 1 - idx.b
	bOverAvgDL := idx.b / idx.avgDL

	scoreDoc := func(doc indexedDoc) float64 {
		if requireAll {
			for _, term := range terms {
				if doc.tf[term] == 0 {
					return 0
				}
			}
		}
		var s float64
		k1Norm := idx.k1 * (oneMinusB + bOverAvgDL*float64(doc.length))
		for _, term := range terms {
			tfVal := float64(doc.tf[term])
			if tfVal == 0 {
				continue
			}
			s += idf[term] * (tfVal * k1Plus1) / (tfVal + k1Norm)
		}
		return s
	}

	if allowed == nil {
		if idx.postings != nil {
			if requireAll {
				// Start from the term with the shortest posting list.
				var minList []int
				for i, term := range terms {
					list := idx.postings[term]
					if len(list) == 0 {
						return map[string]float64{}
					}
					if i == 0 || len(list) < len(minList) {
						minList = list
					}
				}
				scores := make(map[string]float64, len(minList))
				for _, docPos := range minList {
					doc := idx.docs[docPos]
					if s := scoreDoc(doc); s > 0 {
						scores[doc.id] = s
					}
				}
				return scores
			}

			// Fast path for single-term query: score directly from its postings list.
			activeTerms := make([]string, 0, len(terms))
			for _, term := range terms {
				if idf[term] != 0 && len(idx.postings[term]) > 0 {
					activeTerms = append(activeTerms, term)
				}
			}
			if len(activeTerms) == 0 {
				return map[string]float64{}
			}
			if len(activeTerms) == 1 {
				term := activeTerms[0]
				idfVal := idf[term]
				list := idx.postings[term]
				scores := make(map[string]float64, len(list))
				for _, docPos := range list {
					doc := idx.docs[docPos]
					tfVal := float64(doc.tf[term])
					if tfVal == 0 {
						continue
					}
					denom := tfVal + idx.k1*(oneMinusB+bOverAvgDL*float64(doc.length))
					if s := idfVal * tfVal * k1Plus1 / denom; s > 0 {
						scores[doc.id] = s
					}
				}
				return scores
			}
			docScores := make(map[int]float64)
			for _, term := range activeTerms {
				idfVal := idf[term]
				for _, docPos := range idx.postings[term] {
					doc := idx.docs[docPos]
					tfVal := float64(doc.tf[term])
					if tfVal == 0 {
						continue
					}
					denom := tfVal + idx.k1*(oneMinusB+bOverAvgDL*float64(doc.length))
					docScores[docPos] += idfVal * tfVal * k1Plus1 / denom
				}
			}
			scores := make(map[string]float64, len(docScores))
			for docPos, s := range docScores {
				if s > 0 {
					scores[idx.docs[docPos].id] = s
				}
			}
			return scores
		}
		scores := make(map[string]float64)
		for _, doc := range idx.docs {
			if s := scoreDoc(doc); s > 0 {
				scores[doc.id] = s
			}
		}
		return scores
	}

	scores := make(map[string]float64, len(allowed))
	docIndex := idx.docIndex
	if docIndex == nil {
		docIndex = make(map[string]int, len(idx.docs))
		for i, doc := range idx.docs {
			docIndex[doc.id] = i
		}
	}
	for id := range allowed {
		docPos, ok := docIndex[id]
		if !ok || docPos < 0 || docPos >= len(idx.docs) {
			continue
		}
		if s := scoreDoc(idx.docs[docPos]); s > 0 {
			scores[id] = s
		}
	}
	return scores
}

// scoreQueryTerms returns the terms to score. Strict names contribute only
// their content anchors and every anchor must hit. Other queries keep the
// overlapping n-gram recall used for ordinary words.
func scoreQueryTerms(query string) (terms []string, requireAll bool) {
	if anchors, strict := QueryAnchors(query); strict && len(anchors) > 0 {
		return uniqueTerms(anchors), true
	}
	return uniqueTerms(Tokenize(query)), false
}

func uniqueTerms(tokens []string) []string {
	seen := make(map[string]struct{}, len(tokens))
	unique := make([]string, 0, len(tokens))
	for _, token := range tokens {
		token = strings.ToLower(strings.TrimSpace(token))
		if token == "" {
			continue
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		unique = append(unique, token)
	}
	return unique
}

func (idx *Index) ensureAuxIndexesLocked() {
	if idx.docIndex != nil && idx.df != nil && idx.postings != nil {
		return
	}
	idx.rebuildAuxIndexesLocked()
}

func (idx *Index) rebuildAuxIndexesLocked() {
	idx.docIndex = make(map[string]int, len(idx.docs))
	idx.df = make(map[string]int)
	idx.postings = make(map[string][]int)
	total := 0
	for i, doc := range idx.docs {
		idx.docIndex[doc.id] = i
		total += doc.length
		for term := range doc.tf {
			idx.df[term]++
			idx.postings[term] = append(idx.postings[term], i)
		}
	}
	idx.totalLen = total
	if len(idx.docs) == 0 {
		idx.avgDL = 1
	} else {
		idx.avgDL = float64(total) / float64(len(idx.docs))
	}
}

func removePostingPos(list []int, pos int) []int {
	for i, v := range list {
		if v == pos {
			last := len(list) - 1
			list[i] = list[last]
			return list[:last]
		}
	}
	return list
}

func replacePostingPos(list []int, oldPos, newPos int) {
	for i, v := range list {
		if v == oldPos {
			list[i] = newPos
			return
		}
	}
}

func (idx *Index) rebuildDocIndexLocked() {
	idx.docIndex = make(map[string]int, len(idx.docs))
	for i, doc := range idx.docs {
		idx.docIndex[doc.id] = i
	}
}

func (idx *Index) recalcDocFreqLocked() {
	idx.df = make(map[string]int)
	for _, doc := range idx.docs {
		for term := range doc.tf {
			idx.df[term]++
		}
	}
}

func (idx *Index) recalcAvgDL() {
	if len(idx.docs) == 0 {
		idx.totalLen = 0
		idx.avgDL = 1
		return
	}
	total := 0
	for _, d := range idx.docs {
		total += d.length
	}
	idx.totalLen = total
	idx.avgDL = float64(total) / float64(len(idx.docs))
}

// ---------------------------------------------------------------------------
// Tokenization (exported for reuse)
// ---------------------------------------------------------------------------

// Tokenize splits text into lowercase tokens using gse for CJK and simple
// splitting for Latin scripts. Punctuation-only tokens are discarded.
// CJK runs also receive overlapping character n-grams so an index can recall
// words the dictionary missed. Those n-grams are not identity evidence; use
// ContentAnchors for that.
func Tokenize(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lower := strings.ToLower(text)
	tokens := segmentLower(lower)
	return addCJKFallbackNgrams(tokens, lower)
}

// Segment returns dictionary and HMM cuts only. It does not add overlapping
// character n-grams.
func Segment(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return segmentLower(strings.ToLower(text))
}

func segmentLower(lower string) []string {
	waitSeg()

	segMu.Lock()
	segments := seg.Cut(lower, true)
	segMu.Unlock()

	tokens := make([]string, 0, len(segments))
	for _, s := range segments {
		s = strings.TrimSpace(s)
		if s == "" || isAllPunct(s) {
			continue
		}
		tokens = append(tokens, s)
	}
	return tokens
}

// ShortEntityMention reports whether text is a short Han name or title rather
// than a question or a mixed sentence. Fragment overlap is not enough to
// identify this kind of query with a stored person.
func ShortEntityMention(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || strings.ContainsAny(text, "?？") {
		return false
	}
	han := 0
	other := 0
	for _, r := range text {
		switch {
		case isCJKUnified(r):
			han++
		case unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r):
		default:
			other++
		}
	}
	// Shape check first so English and long text never pay for segmentation.
	if han < 2 || han > 16 || other != 0 {
		return false
	}
	return !hasQuestionCue(text)
}

var questionCues = [...]string{"什么", "怎么", "如何", "哪些", "为什么", "为何", "是否", "有没有"}

// hasQuestionCue reports interrogative wording. Single-character cues count
// only as their own word or a final particle, so 几何 stays a noun while
// 马勇是谁 and 马勇有几本书 stay questions.
func hasQuestionCue(text string) bool {
	for _, cue := range questionCues {
		if strings.Contains(text, cue) {
			return true
		}
	}
	trimmed := strings.TrimSpace(text)
	if last, size := utf8.DecodeLastRuneInString(trimmed); size > 0 {
		switch last {
		case '吗', '呢', '吧', '啊':
			return true
		}
	}
	for _, seg := range Segment(text) {
		switch seg {
		case "吗", "呢", "谁", "哪", "几", "啥", "咋":
			return true
		}
		if countSegment(seg) {
			return true
		}
	}
	return false
}

// countSegment reports a how-many phrase such as 几本 or 几本书. 几何 is a
// noun and must not match.
func countSegment(seg string) bool {
	r0, size0 := utf8.DecodeRuneInString(seg)
	if size0 == 0 || r0 != '几' || len(seg) <= size0 {
		return false
	}
	r1, size1 := utf8.DecodeRuneInString(seg[size0:])
	if size1 == 0 {
		return false
	}
	switch r1 {
	case '个', '本', '种', '次', '条', '项', '位', '名', '岁', '点', '号', '张', '件':
		return true
	}
	return false
}

// ContentAnchors returns the non-overlapping spans a short entity query must
// actually contain. Dictionary words stay whole. Consecutive unknown Han
// characters are joined, so 奇强 remains one span instead of the separate
// characters 奇 and 强. Overlapping n-grams are intentionally absent: a
// document that contains 中国人 and 奇安信 does not contain 中国人奇强.
func ContentAnchors(text string) []string {
	anchors, _ := contentAnchors(text)
	return anchors
}

// QueryAnchors classifies a short Han query. strict is set when the query is a
// composite name or an out-of-vocabulary span. A single dictionary word such
// as 学历 is not strict: semantic recall may still relate it to a synonym.
// Callers must not fall back to overlapping character OR when strict is true.
func QueryAnchors(text string) (anchors []string, strict bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, false
	}
	if cached, ok := loadQueryAnchorCache(text); ok {
		return cached.anchors, cached.strict
	}
	anchors, strict = classifyQueryAnchors(text)
	storeQueryAnchorCache(text, queryAnchorEntry{anchors: anchors, strict: strict})
	return anchors, strict
}

func classifyQueryAnchors(text string) (anchors []string, strict bool) {
	if !ShortEntityMention(text) {
		return nil, false
	}
	anchors, mergedOOV := contentAnchors(text)
	if len(anchors) == 0 {
		for _, run := range cjkRuns(text) {
			if utf8.RuneCountInString(run) >= 2 {
				anchors = append(anchors, run)
			}
		}
		return anchors, len(anchors) > 0
	}
	if len(anchors) > 1 || mergedOOV {
		return anchors, true
	}
	// A single span of four or more characters is a name or title, not a
	// common word. Require that span itself instead of its character pieces.
	return anchors, utf8.RuneCountInString(anchors[0]) >= 4
}

type queryAnchorEntry struct {
	anchors []string
	strict  bool
}

var queryAnchorCache = struct {
	sync.Mutex
	items map[string]queryAnchorEntry
}{items: map[string]queryAnchorEntry{}}

func loadQueryAnchorCache(text string) (queryAnchorEntry, bool) {
	queryAnchorCache.Lock()
	defer queryAnchorCache.Unlock()
	entry, ok := queryAnchorCache.items[text]
	if !ok {
		return queryAnchorEntry{}, false
	}
	entry.anchors = append([]string(nil), entry.anchors...)
	return entry, true
}

func storeQueryAnchorCache(text string, entry queryAnchorEntry) {
	entry.anchors = append([]string(nil), entry.anchors...)
	queryAnchorCache.Lock()
	defer queryAnchorCache.Unlock()
	if len(queryAnchorCache.items) >= 128 {
		queryAnchorCache.items = map[string]queryAnchorEntry{}
	}
	queryAnchorCache.items[text] = entry
}

func contentAnchors(text string) ([]string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, false
	}
	var anchors []string
	mergedOOV := false
	seen := make(map[string]struct{})
	add := func(span string, merged bool) {
		span = strings.TrimSpace(span)
		if utf8.RuneCountInString(span) < 2 || hanSpanIsStop(span) {
			return
		}
		if _, ok := seen[span]; ok {
			return
		}
		seen[span] = struct{}{}
		anchors = append(anchors, span)
		if merged {
			mergedOOV = true
		}
	}
	for _, run := range cjkRuns(text) {
		segments := Segment(run)
		if len(segments) == 0 {
			add(run, true)
			continue
		}
		rest := run
		var pending []rune
		flush := func() {
			if len(pending) >= 2 {
				add(string(pending), true)
			}
			pending = nil
		}
		for _, seg := range segments {
			idx := strings.Index(rest, seg)
			if idx < 0 {
				flush()
				continue
			}
			for _, r := range rest[:idx] {
				if isCJKUnified(r) && !hanStop(r) {
					pending = append(pending, r)
					continue
				}
				flush()
			}
			rest = rest[idx+len(seg):]
			if utf8.RuneCountInString(seg) >= 2 {
				flush()
				add(seg, false)
				continue
			}
			for _, r := range seg {
				if !isCJKUnified(r) || hanStop(r) {
					flush()
					continue
				}
				pending = append(pending, r)
			}
		}
		for _, r := range rest {
			if isCJKUnified(r) && !hanStop(r) {
				pending = append(pending, r)
				continue
			}
			flush()
		}
		flush()
	}
	return anchors, mergedOOV
}

func hanStop(r rune) bool {
	switch r {
	case '的', '了', '是', '在', '有', '和', '与', '或', '不', '也',
		'都', '就', '而', '及', '等', '这', '那', '你', '我', '他',
		'她', '它', '们', '个', '为', '到', '把', '被', '让', '从',
		'对', '吗', '呢', '吧', '啊', '哦':
		return true
	}
	return false
}

func hanSpanIsStop(span string) bool {
	saw := false
	for _, r := range span {
		if !isCJKUnified(r) {
			return false
		}
		if !hanStop(r) {
			return false
		}
		saw = true
	}
	return saw
}

func addCJKFallbackNgrams(tokens []string, text string) []string {
	seen := make(map[string]struct{}, len(tokens)+8)
	out := make([]string, 0, len(tokens)+8)
	for _, token := range tokens {
		if token == "" || isAllPunct(token) {
			continue
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		out = append(out, token)
	}

	// Scan CJK runs directly into a reusable rune buffer to avoid intermediate
	// []string -> string -> []rune round-trip allocations.
	var runes []rune
	emitRun := func() {
		if len(runes) >= 3 && len(runes) <= 24 {
			for n := 2; n <= 3; n++ {
				for i := 0; i+n <= len(runes); i++ {
					gram := string(runes[i : i+n])
					if _, ok := seen[gram]; ok {
						continue
					}
					seen[gram] = struct{}{}
					out = append(out, gram)
				}
			}
		}
		runes = runes[:0]
	}
	for _, r := range text {
		if isCJKUnified(r) {
			runes = append(runes, r)
			continue
		}
		if len(runes) > 0 {
			emitRun()
		}
	}
	if len(runes) > 0 {
		emitRun()
	}
	return out
}

func cjkRuns(text string) []string {
	var runs []string
	var current []rune
	flush := func() {
		if len(current) > 0 {
			runs = append(runs, string(current))
			current = current[:0]
		}
	}
	for _, r := range text {
		if isCJKUnified(r) {
			current = append(current, r)
			continue
		}
		flush()
	}
	flush()
	return runs
}

func isCJKUnified(r rune) bool {
	return r >= 0x4e00 && r <= 0x9fff
}

func tokenizeDoc(d Doc) indexedDoc {
	tokens := Tokenize(d.Text)
	tf := make(map[string]int, len(tokens))
	for _, t := range tokens {
		tf[t]++
	}
	return indexedDoc{id: d.ID, tf: tf, length: len(tokens)}
}

func isAllPunct(s string) bool {
	for _, r := range s {
		if !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

var hashNullSep = [1]byte{0}

// hashDocs computes a deterministic hash over a slice of Docs.
// Docs are sorted by ID first to ensure order-independence.
func hashDocs(docs []Doc) string {
	if len(docs) == 0 {
		return ""
	}
	ordered := docs
	if len(docs) > 1 && !sort.SliceIsSorted(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID }) {
		ordered = make([]Doc, len(docs))
		copy(ordered, docs)
		sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	}

	h := sha256.New()
	for _, d := range ordered {
		_, _ = io.WriteString(h, d.ID)
		_, _ = h.Write(hashNullSep[:])
		_, _ = io.WriteString(h, d.Text)
		_, _ = h.Write(hashNullSep[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}
