package knowledge

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"sort"
	"sync"
)

// vectorANNStore is an in-process, model-isolated approximate candidate index.
// It uses random-hyperplane locality-sensitive hashing (LSH): each signature
// bucket is searched first, then exact cosine ranking is applied to the union
// of candidates. It is deliberately opt-in; search always falls back to a full
// exact scan when disabled or when a bucket is sparse. This gives deployments a
// safe acceleration seam for a future persisted HNSW backend.
//
// The index deliberately contains no tenancy/ACL state. All access filtering
// remains in SQL before indexing and again before returning candidates.
type vectorANNStore struct {
	mu     sync.RWMutex
	spaces map[string]*vectorANNSpace
	clock  uint64
}

type vectorANNSpace struct {
	generation uint64
	buckets    map[uint64][]int
	lastUsed   uint64
}

type vectorANNVector struct {
	key    string
	vector []float32
	norm   float64 // optional precomputed Euclidean norm (> 0 means already validated)
}

const vectorANNSignatureBits = 16

func newVectorANNStore() *vectorANNStore {
	return &vectorANNStore{spaces: make(map[string]*vectorANNSpace)}
}

func (s *SQLiteStore) invalidateVectorANN() {
	if s == nil || s.vectorANN == nil {
		return
	}
	s.vectorANN.mu.Lock()
	s.vectorANN.spaces = make(map[string]*vectorANNSpace)
	s.vectorANN.mu.Unlock()
}

// VectorIndexStats reports the active vector retrieval mode. CandidateCount is
// intentionally omitted: it is query/filter-dependent and reporting a global
// count could accidentally reveal other tenants' corpus sizes.
type VectorIndexStats struct {
	Enabled  bool   `json:"enabled"`
	Backend  string `json:"backend"`
	Fallback string `json:"fallback"`
}

func (s *SQLiteStore) VectorIndexStats() VectorIndexStats {
	if s != nil && s.approximateVectorSearchEnabled() {
		return VectorIndexStats{Enabled: true, Backend: "lsh_candidate", Fallback: "exact_cosine"}
	}
	return VectorIndexStats{Enabled: false, Backend: "exact_cosine", Fallback: "exact_cosine"}
}

func (s *SQLiteStore) vectorANNCandidates(spaceKey string, generation uint64, values []vectorANNVector, query []float32, want int) []int {
	queryNorm, ok := embeddingVectorNorm(query, 0)
	if !ok {
		return nil
	}
	return s.vectorANNCandidatesWithKey(spaceKey, generation, values, query, queryNorm, want, nil)
}

func (s *SQLiteStore) vectorANNCandidatesWithKey(spaceKey string, generation uint64, values []vectorANNVector, query []float32, queryNorm float64, want int, cachedKey *string) []int {
	if len(values) == 0 || queryNorm <= 0 {
		return nil
	}
	if want <= 0 {
		want = 20
	}
	if s == nil || s.vectorANN == nil || !s.approximateVectorSearchEnabled() || len(values) < 256 {
		return exactVectorCandidateIndexesWithNorm(values, query, queryNorm, want)
	}
	// Candidate rows are already ACL-filtered. Reuse an LSH space only when the
	// complete ordered candidate identity matches; this preserves the strict
	// scope isolation of the exact path while avoiding repeated rebuilds for
	// identical queries. When called in a want*=2 retry loop, reuse cachedKey
	// instead of re-hashing every float in every vector per retry.
	var key string
	if cachedKey != nil && *cachedKey != "" {
		key = *cachedKey
	} else {
		key = vectorANNSpaceKey(spaceKey, generation, values)
		if cachedKey != nil {
			*cachedKey = key
		}
	}
	// An LRU policy keeps frequently used scopes warm. Unlike map iteration,
	// eviction is deterministic and does not randomly discard a hot tenant.
	s.vectorANN.mu.Lock()
	s.vectorANN.clock++
	space := s.vectorANN.spaces[key]
	if space == nil {
		if len(s.vectorANN.spaces) >= vectorANNMaxCachedSpaces {
			var oldestKey string
			var oldestUsed uint64
			for cachedKey, cachedSpace := range s.vectorANN.spaces {
				if oldestKey == "" || cachedSpace.lastUsed < oldestUsed || (cachedSpace.lastUsed == oldestUsed && cachedKey < oldestKey) {
					oldestKey, oldestUsed = cachedKey, cachedSpace.lastUsed
				}
			}
			delete(s.vectorANN.spaces, oldestKey)
		}
		space = buildVectorANNSpace(generation, values)
		s.vectorANN.spaces[key] = space
	}
	space.lastUsed = s.vectorANN.clock
	s.vectorANN.mu.Unlock()
	signature := vectorANNSignature(query)
	candidateSet := make(map[int]struct{}, want*3)
	for _, pos := range space.buckets[signature] {
		candidateSet[pos] = struct{}{}
	}
	// Probe signatures at Hamming distance one for stable recall near a plane.
	for bit := 0; bit < vectorANNSignatureBits && len(candidateSet) < want*4; bit++ {
		for _, pos := range space.buckets[signature^(1<<bit)] {
			candidateSet[pos] = struct{}{}
		}
	}
	// LSH is only an optimization. Build the actual scoreable set before deciding
	// whether the bucket is sufficiently populated: corrupt or stale vectors can
	// hash into a bucket, but exact ranking will reject them. Counting those rows
	// here could suppress the exact fallback and return fewer valid results.
	candidates := make([]vectorANNVector, 0, len(candidateSet))
	positions := make([]int, 0, len(candidateSet))
	for pos := range candidateSet {
		if pos < 0 || pos >= len(values) {
			continue
		}
		v := values[pos]
		if v.norm <= 0 {
			n, ok := embeddingVectorNorm(v.vector, len(query))
			if !ok {
				continue
			}
			v.norm = n
		} else if len(v.vector) != len(query) {
			continue
		}
		positions = append(positions, pos)
		candidates = append(candidates, v)
	}
	// LSH is only an optimization. Sparse scoreable candidate sets cannot prove
	// absence of relevant content, so use the exact path under the configured bar.
	if len(candidates) < want*2 {
		return exactVectorCandidateIndexesWithNorm(values, query, queryNorm, want)
	}
	order := exactVectorCandidateIndexesWithNorm(candidates, query, queryNorm, want)
	result := make([]int, 0, len(order))
	for _, candidate := range order {
		result = append(result, positions[candidate])
	}
	return result
}

const vectorANNMaxCachedSpaces = 16

func vectorANNSpaceKey(spaceKey string, generation uint64, values []vectorANNVector) string {
	// Hash length-prefixed scope, generation, ordered IDs, and sampled vector
	// fingerprints into a fixed-size digest so the cache key is always 67 bytes
	// instead of growing linearly with corpus size (multi-MB per query).
	h := sha256.New()
	var buf [8]byte
	writeHashField := func(s string) {
		binary.LittleEndian.PutUint64(buf[:], uint64(len(s)))
		_, _ = h.Write(buf[:])
		_, _ = h.Write([]byte(s))
	}
	writeHashField(spaceKey)
	binary.LittleEndian.PutUint64(buf[:], generation)
	_, _ = h.Write(buf[:])
	binary.LittleEndian.PutUint64(buf[:], uint64(len(values)))
	_, _ = h.Write(buf[:])
	for _, value := range values {
		writeHashField(value.key)
		binary.LittleEndian.PutUint64(buf[:], vectorFingerprint(value.vector))
		_, _ = h.Write(buf[:])
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return "v1:" + hex.EncodeToString(sum[:])
}

func vectorFingerprint(vector []float32) uint64 {
	var h uint64 = 1469598103934665603
	n := len(vector)
	h ^= uint64(n)
	h *= 1099511628211
	if n == 0 {
		return h
	}
	// Hash the exact LSH signature used by buildVectorANNSpace so any vector
	// mutation that changes its ANN bucket is guaranteed to invalidate the
	// cached space, while keeping fingerprinting O(1) per vector.
	h ^= vectorANNSignature(vector)
	h *= 1099511628211
	h ^= uint64(math.Float32bits(vector[0]))
	h *= 1099511628211
	h ^= uint64(math.Float32bits(vector[n/2]))
	h *= 1099511628211
	h ^= uint64(math.Float32bits(vector[n-1]))
	h *= 1099511628211
	return h
}

func buildVectorANNSpace(generation uint64, values []vectorANNVector) *vectorANNSpace {
	space := &vectorANNSpace{generation: generation, buckets: make(map[uint64][]int)}
	for i, value := range values {
		space.buckets[vectorANNSignature(value.vector)] = append(space.buckets[vectorANNSignature(value.vector)], i)
	}
	return space
}

func vectorANNSignature(vector []float32) uint64 {
	var signature uint64
	for bit := 0; bit < vectorANNSignatureBits; bit++ {
		var dot float64
		if len(vector) == 0 {
			continue
		}
		dimension := (bit*1103515245 + 12345) % len(vector)
		dot = float64(vector[dimension])
		if dot >= 0 {
			signature |= 1 << bit
		}
	}
	return signature
}

func exactVectorCandidateIndexes(values []vectorANNVector, query []float32, want int) []int {
	queryNorm, ok := embeddingVectorNorm(query, 0)
	if !ok {
		return nil
	}
	return exactVectorCandidateIndexesWithNorm(values, query, queryNorm, want)
}

func exactVectorCandidateIndexesWithNorm(values []vectorANNVector, query []float32, queryNorm float64, want int) []int {
	type scored struct {
		index int
		score float64
		key   string
	}
	scores := make([]scored, 0, len(values))
	qLen := len(query)
	for i, value := range values {
		vecNorm := value.norm
		if vecNorm <= 0 {
			n, ok := embeddingVectorNorm(value.vector, qLen)
			if !ok {
				continue
			}
			vecNorm = n
		} else if len(value.vector) != qLen {
			continue
		}
		scores = append(scores, scored{
			index: i,
			score: cosineSimilarityPrecomputed(query, queryNorm, value.vector, vecNorm),
			key:   value.key,
		})
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].score == scores[j].score {
			return scores[i].key < scores[j].key
		}
		return scores[i].score > scores[j].score
	})
	if want > len(scores) {
		want = len(scores)
	}
	result := make([]int, want)
	for i := range result {
		result[i] = scores[i].index
	}
	return result
}
