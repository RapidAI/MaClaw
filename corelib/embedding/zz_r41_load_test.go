package embedding
import ("fmt";"os";"testing";"time")
func TestZZR41LoadMedian(t *testing.T) {
	model := os.Getenv("ZZ_BENCH_MODEL"); if model == "" { t.Skip("no model") }
	for i := 0; i < 3; i++ { t0 := time.Now(); emb, err := NewEmbedderFromFile(model, DefaultEmbeddingDim); fmt.Printf("ZZR41 load[%d]=%v\n", i, time.Since(t0)); if err != nil { t.Fatal(err) }; emb.Close() }
}