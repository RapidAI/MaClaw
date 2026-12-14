package knowledge

import (
	"fmt"
	"math"
	"testing"
)

func TestCosineSimilarityPrecomputedMatchesScalar(t *testing.T) {
	a := make([]float32, 768)
	b := make([]float32, 768)
	for i := range a {
		a[i] = float32(math.Sin(float64(i+1) * 0.13))
		b[i] = float32(math.Cos(float64(i+1) * 0.07))
	}
	var dot, na, nb float64
	for i := range a {
		ai, bi := float64(a[i]), float64(b[i])
		dot += ai * bi
		na += ai * ai
		nb += bi * bi
	}
	want := dot / (math.Sqrt(na) * math.Sqrt(nb))
	got := cosineSimilarity(a, b)
	if math.Abs(got-want) > 1e-5 {
		t.Fatalf("cosineSimilarity = %.8f, want %.8f", got, want)
	}
}

func BenchmarkExactVectorCandidateIndexes_2000x768(b *testing.B) {
	query := make([]float32, 768)
	for i := range query {
		query[i] = float32(math.Sin(float64(i+1) * 0.05))
	}
	qNorm, _ := embeddingVectorNorm(query, 0)
	values := make([]vectorANNVector, 2000)
	for i := range values {
		vec := make([]float32, 768)
		for j := range vec {
			vec[j] = float32(math.Cos(float64((i+1)*(j+1)) * 0.001))
		}
		n, _ := embeddingVectorNorm(vec, 768)
		values[i] = vectorANNVector{key: fmt.Sprintf("node:%04d", i), vector: vec, norm: n}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := exactVectorCandidateIndexesWithNorm(values, query, qNorm, 20)
		if len(res) != 20 {
			b.Fatalf("len=%d", len(res))
		}
	}
}
