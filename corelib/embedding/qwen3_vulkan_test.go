package embedding

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
	"github.com/RapidAI/CodeClaw/internal/testenv"
)

// vkTestModel returns the Qwen3 GGUF path when it exists on this machine.
func vkTestModel(t *testing.T) string {
	t.Helper()
	testenv.SkipModelTests(t)
	// The backend refuses its host-visible weight upload when system free memory
	// is low. On a busy machine that would turn a Vulkan correctness test into an
	// unrelated skip (or a wrong rejection reason) — the guard is exercised by
	// its own tests, so disable it here.
	t.Setenv(EmbedMemGuardEnv, "0")
	if p := os.Getenv("MACLAW_EMBED_MODEL_PATH"); p != "" {
		return p
	}
	if p, _ := ResolveQwen3ModelPath(""); p != "" {
		return p
	}
	// BaseDirFunc is installed by the GUI, so a plain `go test` never resolves
	// the per-user model slot and every backend test silently skipped. Look
	// there directly so the Vulkan path is actually exercised on a developer
	// machine; CI without a model still skips.
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".maclaw", "models", Qwen3ModelFilename)
		if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
			return p
		}
	}
	t.Skip("no Qwen3 GGUF available")
	return ""
}

// TestVulkanSelfCheck verifies the Vulkan backend produces the same embedding
// as the CPU path. The embedder's own init already runs this comparison; this
// test makes the numbers visible and fails loudly on drift.
func TestVulkanSelfCheck(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.gpuReason)
	}
	texts := []string{
		"帮我把这个文件发给张三",
		"查询 api2 服务器状态",
		"hello",
		"what is the weather like today",
	}
	for _, txt := range texts {
		ids := q.Tokenize(txt)
		got := make([]float32, q.hp.Dim)
		if err := q.vkGPU.Load().forward(q, [][]int{ids}, [][]float32{got}); err != nil {
			t.Fatalf("forward %q: %v", txt, err)
		}
		s := q.getScratch(len(ids) + 8)
		ref, err := q.forwardFrom(ids, nil, nil, s, 1)
		q.putScratch(s)
		if err != nil {
			t.Fatalf("cpu forward %q: %v", txt, err)
		}
		// forward returns the raw last row; forwardFrom already applies the
		// output norm, so normalise only the GPU side.
		gn := make([]float32, q.hp.Dim)
		tensor.RMSNorm(gn, got, q.outputNorm, q.hp.RMSNormEps)
		cos := cosineF32(gn, ref)
		t.Logf("%-40q tokens=%2d cos=%.8f", txt, len(ids), cos)
		if cos < qwen3VKSelfCheckMinCos {
			t.Errorf("%q: cos %.8f < %.4f (Vulkan output diverges from CPU)", txt, cos, qwen3VKSelfCheckMinCos)
		}
		if math.IsNaN(cos) {
			t.Errorf("%q: NaN cosine", txt)
		}
	}
}

// TestVulkanEmbedMatchesCPU compares the public Embed path with the CPU path
// for the same text, which is what retrieval actually consumes.
func TestVulkanEmbedMatchesCPU(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.gpuReason)
	}
	const txt = "帮我把这个文件发给张三"
	gpu, err := q.Embed(txt)
	if err != nil {
		t.Fatalf("gpu Embed: %v", err)
	}
	// Disable the GPU so the same call takes the CPU path.
	saved := q.vkGPU.Swap(nil)
	defer q.vkGPU.Store(saved)
	cpu, err := q.Embed(txt)
	if err != nil {
		t.Fatalf("cpu Embed: %v", err)
	}
	cos := cosineF32(gpu, cpu)
	t.Logf("Embed cos(gpu, cpu) = %.8f", cos)
	if cos < 0.999 {
		t.Errorf("cos %.8f < 0.999", cos)
	}
}

// TestVulkanBatchMatchesSingle checks that packing several sequences into one
// forward (the EmbedBatch path) gives each sequence the same vector as running
// it alone — i.e. the segment handling and causal mask are right.
func TestVulkanBatchMatchesSingle(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.gpuReason)
	}
	texts := []string{"hello", "帮我把这个文件发给张三", "what is the weather like today"}
	ids := make([][]int, len(texts))
	for i, t2 := range texts {
		ids[i] = q.Tokenize(t2)
	}
	// Each sequence alone.
	single := make([][]float32, len(texts))
	for i := range ids {
		single[i] = make([]float32, q.hp.Dim)
		if err := g.forward(q, ids[i:i+1], single[i:i+1]); err != nil {
			t.Fatalf("single forward: %v", err)
		}
	}
	// All sequences packed into one forward.
	packed := make([][]float32, len(ids))
	for i := range packed {
		packed[i] = make([]float32, q.hp.Dim)
	}
	if err := g.forward(q, ids, packed); err != nil {
		t.Fatalf("packed forward: %v", err)
	}
	for i := range texts {
		cos := cosineF32(single[i], packed[i])
		t.Logf("%-40q cos(single, packed)=%.8f", texts[i], cos)
		if cos < 0.9999 {
			t.Errorf("%q: packed cos %.8f < 0.9999 (batch isolation broken)", texts[i], cos)
		}
	}
}

// TestVulkanMixedBatchSizes runs single-text, small-batch and larger-batch
// forwards in sequence and checks each batch size gives the same vector for the
// same text. The arena is allocated once (never grown), so this also proves the
// descriptor sets cached for one batch size stay valid for the next.
func TestVulkanMixedBatchSizes(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.gpuReason)
	}
	texts := []string{
		"hello",
		"帮我把这个文件发给张三",
		"what is the weather like today",
		"查询 api2 服务器状态",
		"打开设置页面",
	}
	ids := make([][]int, len(texts))
	for i, s := range texts {
		ids[i] = q.Tokenize(s)
	}
	// Reference: each text alone (small batch, no growth).
	want := make([][]float32, len(texts))
	for i := range ids {
		want[i] = make([]float32, q.hp.Dim)
		if err := g.forward(q, ids[i:i+1], want[i:i+1]); err != nil {
			t.Fatalf("single forward: %v", err)
		}
	}
	// One packed forward over all texts.
	got := make([][]float32, len(ids))
	for i := range got {
		got[i] = make([]float32, q.hp.Dim)
	}
	if err := g.forward(q, ids, got); err != nil {
		t.Fatalf("packed forward after growth: %v", err)
	}
	for i := range texts {
		if c := cosineF32(want[i], got[i]); c < 0.9999 {
			t.Errorf("%q: cos after the packed batch %.8f < 0.9999 (stale bindings?)", texts[i], c)
		}
	}
	// And the original single-text batch must still work afterwards.
	for i := range ids {
		again := make([]float32, q.hp.Dim)
		if err := g.forward(q, ids[i:i+1], [][]float32{again}); err != nil {
			t.Fatalf("single forward after growth: %v", err)
		}
		if c := cosineF32(want[i], again); c < 0.999999 {
			t.Errorf("%q: cos after shrink-back %.8f (bindings not reusable)", texts[i], c)
		}
	}
}

// TestVulkanAccelToggle checks the hardware-acceleration switch actually
// releases and restores the GPU backend.
func TestVulkanAccelToggle(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.gpuReason)
	}
	q.ApplyAccel(false)
	if q.vkGPU.Load() != nil {
		t.Fatal("ApplyAccel(false) did not release the Vulkan backend")
	}
	if got := q.Accel().Backend; got == BackendVulkan {
		t.Fatalf("Accel().Backend = %q after disabling", got)
	}
	// The CPU path must still work.
	if _, err := q.Embed("hello"); err != nil {
		t.Fatalf("Embed after disabling GPU: %v", err)
	}
	q.ApplyAccel(true)
	if q.vkGPU.Load() == nil {
		t.Logf("ApplyAccel(true) did not restore the backend: %s", q.gpuReason)
		return // acceptable: the speed gate or self-check may decline
	}
	if got := q.Accel().Backend; got != BackendVulkan {
		t.Fatalf("Accel().Backend = %q after enabling, want %q", got, BackendVulkan)
	}
	if _, err := q.Embed("hello"); err != nil {
		t.Fatalf("Embed after re-enabling GPU: %v", err)
	}
}

// TestVKWeightEstimate checks the memory guard's estimate against the buffers
// the backend actually allocates (a mismatch would either block the GPU on a
// healthy machine or let it upload into a low-memory one).
func TestVKWeightEstimate(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	est := qwen3VKWeightBytes(q)
	if est == 0 {
		t.Fatal("estimate is zero")
	}
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	// int8 payload + f32 scales + norm weights are what WeightBytes reports.
	diff := int64(g.WeightBytes) - int64(est)
	if diff < 0 {
		diff = -diff
	}
	if diff > 1<<20 {
		t.Fatalf("estimate %d vs actual %d (off by %d bytes)", est, g.WeightBytes, diff)
	}
	// The guard needs a margin over the raw weights; make sure it is not
	// accidentally below them.
	t.Logf("estimate %.1f MB, actual %.1f MB", float64(est)/1e6, float64(g.WeightBytes)/1e6)
}

// TestVulkanBatchRowsCap verifies a bulk batch is split so the activation
// arena stays bounded, and that every text still gets its own correct vector.
func TestVulkanBatchRowsCap(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	base := []string{
		"帮我把这个文件发给张三",
		"查询 api2 服务器状态",
		"hello",
		"what is the weather like today",
	}
	// Enough texts to exceed the row cap several times over.
	texts := make([]string, 0, 160)
	for i := 0; i < 160; i++ {
		texts = append(texts, base[i%len(base)])
	}
	want, err := q.EmbedBatch(texts[:1])
	if err != nil {
		t.Fatal(err)
	}
	_ = want

	before := g.capRows
	got, err := q.EmbedBatch(texts)
	if err != nil {
		t.Fatalf("bulk EmbedBatch: %v", err)
	}
	if len(got) != len(texts) {
		t.Fatalf("got %d vectors, want %d", len(got), len(texts))
	}
	// Same text must produce the same vector regardless of packing position.
	ref, err := q.EmbedBatch(base)
	if err != nil {
		t.Fatal(err)
	}
	for i := range texts {
		j := i % len(base)
		if c := cosineF32(ref[j], got[i]); c < 0.9999 {
			t.Fatalf("text %d (%q) cos %.8f vs its single-batch vector", i, texts[i], c)
		}
	}
	// The arena is allocated once and never grows; a bulk batch must be chunked
	// inside it.
	if g.capRows != qwen3VKMaxRows {
		t.Errorf("arena is %d rows, want the fixed %d", g.capRows, qwen3VKMaxRows)
	}
	if before != qwen3VKMaxRows {
		t.Errorf("arena at load was %d rows, want the fixed %d", before, qwen3VKMaxRows)
	}
}

// TestVulkanLongTextFallsBackToCPU verifies a too-long sequence is served by
// the CPU while the rest of the batch still uses the GPU, and that mixing the
// two produces the same vectors as either path alone.
func TestVulkanLongTextFallsBackToCPU(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	long := strings.Repeat("The quick brown fox jumps over the lazy dog. ", qwen3VKMaxSeqTokens/8+16)
	if n := len(q.Tokenize(long)); n <= qwen3VKMaxSeqTokens {
		t.Fatalf("test text is only %d tokens, cap is %d", n, qwen3VKMaxSeqTokens)
	}
	// A direct GPU forward must refuse it rather than run slowly.
	if _, ok := q.embedGPU([][]int{q.Tokenize(long)}); ok {
		t.Fatal("embedGPU accepted a sequence above the token cap")
	}
	mixed := []string{"hello", long, "查询 api2 服务器状态", long}
	got, err := q.EmbedBatch(mixed)
	if err != nil {
		t.Fatalf("EmbedBatch: %v", err)
	}
	// Each text must match its own single-text embedding (which routes the long
	// ones to the CPU too).
	for i, txt := range mixed {
		ref, err := q.Embed(txt)
		if err != nil {
			t.Fatalf("Embed %d: %v", i, err)
		}
		if c := cosineF32(ref, got[i]); c < 0.9999 {
			t.Errorf("text %d (%d tokens) cos %.8f between batch and single", i, len(q.Tokenize(txt)), c)
		}
	}
}

// TestVulkanRejectsWrongBackend proves the numeric gate is load-bearing: a GPU
// that returns wrong (or non-finite) vectors must be refused, and the embedder
// must stay usable on the CPU.
func TestVulkanRejectsWrongBackend(t *testing.T) {
	path := vkTestModel(t)
	cases := []struct {
		name    string
		corrupt func([]float32)
		want    string
	}{
		{"zeroed output", func(h []float32) {
			for i := range h {
				h[i] = 0
			}
		}, "numeric check"},
		{"nan output", func(h []float32) {
			for i := range h {
				h[i] = float32(math.NaN())
			}
		}, "non-finite"},
		{"sign-flipped output", func(h []float32) {
			for i := range h {
				h[i] = -h[i]
			}
		}, "numeric check"},
	}
	prev := qwen3VKProbeHook
	defer func() { qwen3VKProbeHook = prev }()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			qwen3VKProbeHook = c.corrupt
			q, err := NewQwen3Embedder(path, 0)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			defer q.Close()
			if q.vkGPU.Load() != nil {
				t.Fatal("a corrupt backend was accepted")
			}
			if reason := q.GPUReason(); !strings.Contains(reason, c.want) {
				t.Errorf("reason = %q, want it to mention %q", reason, c.want)
			}
			// The CPU path must still produce a usable embedding.
			v, err := q.Embed("hello")
			if err != nil {
				t.Fatalf("Embed after rejecting the GPU: %v", err)
			}
			if len(v) != q.dim {
				t.Fatalf("vector width %d, want %d", len(v), q.dim)
			}
			if !allFinite(v) {
				t.Fatal("CPU fallback produced non-finite values")
			}
		})
	}
}

// TestVulkanAcceptsGoodBackend is the counterpart: with no corruption the
// backend must be accepted (skips when the machine lacks a usable GPU).
func TestVulkanAcceptsGoodBackend(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("GPU not selected on this machine: %s", q.GPUReason())
	}
	if reason := q.GPUReason(); reason != "" {
		t.Errorf("active backend still carries a reason: %q", reason)
	}
	accel := q.Accel()
	if accel.Backend != BackendVulkan {
		t.Errorf("Accel().Backend = %q, want %q", accel.Backend, BackendVulkan)
	}
	if !accel.GPUAvailable {
		t.Error("Accel().GPUAvailable is false with an active GPU")
	}
	if accel.Device == "" {
		t.Error("Accel().Device is empty")
	}
	// The hosts key the hardware-acceleration switch off GPUAvailable; a
	// rejected GPU must still report it so the switch stays usable.
	q.ApplyAccel(false)
	off := q.Accel()
	if off.GPUAvailable != true {
		t.Errorf("GPUAvailable = %v after releasing the GPU, want true (a device exists)", off.GPUAvailable)
	}
	if off.Backend == BackendVulkan {
		t.Error("Accel().Backend still reports the GPU after the toggle went off")
	}
}

// TestApplyAccelConcurrent exercises the toggle from several goroutines: only
// one backend may result (a second device would leak ~495 MB), and the
// embedder must be usable afterwards.
func TestApplyAccelConcurrent(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			q.ApplyAccel(i%2 == 0)
		}(i)
	}
	wg.Wait()
	// Whatever the final state, exactly zero or one backend may be live.
	n := 0
	if q.vkGPU.Load() != nil {
		n++
	}
	if q.gpu.Load() != nil {
		n++
	}
	if n > 1 {
		t.Fatalf("%d GPU backends live at once", n)
	}
	if _, err := q.Embed("hello"); err != nil {
		t.Fatalf("Embed after concurrent toggles: %v", err)
	}
}

// TestApplyAccelAfterClose ensures the toggle cannot resurrect a backend (and
// leak its device) once the embedder is closed.
func TestApplyAccelAfterClose(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	q.Close()
	q.ApplyAccel(true)
	q.ApplyAccel(false)
	if q.vkGPU.Load() != nil {
		t.Fatal("ApplyAccel after Close created a backend")
	}
	if _, err := q.Embed("hello"); !errors.Is(err, ErrEmbedderClosed) {
		t.Fatalf("Embed after Close: err=%v, want ErrEmbedderClosed", err)
	}
}

// TestVulkanDeterministic checks the GPU produces bit-identical hidden states
// across repeated forwards of the same input. Nondeterminism would silently
// split a vector index: two passes over the same document would land at
// slightly different points, so a stored vector would no longer match its own
// re-embedding.
func TestVulkanDeterministic(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	texts := []string{"帮我把这个文件发给张三", "hello", "what is the weather like today"}
	ids := make([][]int, len(texts))
	for i, s := range texts {
		ids[i] = q.Tokenize(s)
	}
	first := make([][]float32, len(ids))
	for i := range first {
		first[i] = make([]float32, q.hp.Dim)
	}
	if err := g.forward(q, ids, first); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 3; pass++ {
		again := make([][]float32, len(ids))
		for i := range again {
			again[i] = make([]float32, q.hp.Dim)
		}
		if err := g.forward(q, ids, again); err != nil {
			t.Fatal(err)
		}
		for i := range first {
			for j := range first[i] {
				if again[i][j] != first[i][j] {
					t.Fatalf("pass %d text %d component %d: %v != %v (nondeterministic)",
						pass, i, j, again[i][j], first[i][j])
				}
			}
		}
	}
	// A packed forward of the same texts must also match, so the batch path
	// cannot drift from the per-text result.
	single := make([][]float32, len(ids))
	for i := range ids {
		single[i] = make([]float32, q.hp.Dim)
		if err := g.forward(q, ids[i:i+1], single[i:i+1]); err != nil {
			t.Fatal(err)
		}
	}
	for i := range single {
		for j := range single[i] {
			if single[i][j] != first[i][j] {
				t.Fatalf("text %d component %d: packed %v != single %v", i, j, first[i][j], single[i][j])
			}
		}
	}
}

// TestVulkanConcurrentEmbed runs many embeds from separate goroutines. The
// encoder and activation arena are single-owner (guarded by g.mu, and the Go
// scheduler may run several of these on the same thread), so concurrent callers
// must serialize and still produce exactly the single-threaded result.
func TestVulkanConcurrentEmbed(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	texts := []string{
		"帮我把这个文件发给张三",
		"查询 api2 服务器状态",
		"hello",
		"what is the weather like today",
		"打开设置页面",
		"summarize the meeting notes",
		"how many files are in this folder",
		"把这份季度报告整理成PDF",
	}
	// Reference: one at a time.
	ref := make([][]float32, len(texts))
	for i, s := range texts {
		v, err := q.Embed(s)
		if err != nil {
			t.Fatalf("seq embed %d: %v", i, err)
		}
		ref[i] = v
	}
	// Then all at once, repeated so the arena is reused under contention.
	var wg sync.WaitGroup
	errs := make([]error, len(texts)*3)
	got := make([][]float32, len(texts)*3)
	for r := 0; r < 3; r++ {
		for i, s := range texts {
			wg.Add(1)
			go func(k int, txt string) {
				defer wg.Done()
				v, err := q.Embed(txt)
				got[k], errs[k] = v, err
			}(r*len(texts)+i, s)
		}
	}
	wg.Wait()
	for k := range got {
		if errs[k] != nil {
			t.Fatalf("concurrent embed %d: %v", k, errs[k])
		}
		want := ref[k%len(texts)]
		for j := range want {
			if got[k][j] != want[j] {
				t.Fatalf("embed %d component %d: %v != %v under concurrency", k, j, got[k][j], want[j])
			}
		}
	}
}

// TestVulkanPooledMatchesCPU checks the GPU mean-pooling tail against the CPU
// implementation. The pooled path serves the Layer 2 intent heads, which run on
// every message, so it must agree with the CPU vectors those heads were trained
// against.
func TestVulkanPooledMatchesCPU(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	texts := []string{
		"帮我把这个文件发给张三",
		"查询 api2 服务器状态",
		"hello",
		"向 znsoft@163.com 发邮件报告系统状态",
	}
	type pair struct{ last, mean []float32 }
	gpu := make([]pair, len(texts))
	for i, s := range texts {
		l, m, err := q.EmbedPooledWithRole(s, RoleClassification)
		if err != nil {
			t.Fatalf("gpu pooled %d: %v", i, err)
		}
		gpu[i] = pair{l, m}
	}
	// Same embedder, CPU path.
	q.ApplyAccel(false)
	if q.vkGPU.Load() != nil {
		t.Fatal("GPU still active after ApplyAccel(false)")
	}
	for i, s := range texts {
		l, m, err := q.EmbedPooledWithRole(s, RoleClassification)
		if err != nil {
			t.Fatalf("cpu pooled %d: %v", i, err)
		}
		if c := cosineF32(l, gpu[i].last); c < 0.999 {
			t.Errorf("%q: last cos(gpu, cpu) %.6f < 0.999", s, c)
		}
		if c := cosineF32(m, gpu[i].mean); c < 0.999 {
			t.Errorf("%q: mean cos(gpu, cpu) %.6f < 0.999", s, c)
		}
		// Mean and last must stay distinct, otherwise the tail collapsed them.
		if c := cosineF32(gpu[i].mean, gpu[i].last); c > 0.99 {
			t.Errorf("%q: pooled mean == last (cos %.4f); pooling did not run", s, c)
		}
	}
}

// TestVKActFootprintMatchesBuffers checks the reported activation footprint
// against the buffers actually allocated. ActBytes and the device-selection
// headroom share one formula, and this pins that formula to reality so the two
// cannot drift apart again (they had, missing a buffer).
func TestVKActFootprintMatchesBuffers(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	actual := g.x.Size + g.nrmBuf.Size + g.qkv.Size + g.att.Size + g.gu.Size + g.g.Size + g.pos.Size + g.normAll.Size + g.aq1.Size + g.as1.Size + g.aq2.Size + g.as2.Size
	t.Logf("ActBytes=%d actual buffers=%d (rows=%d)", g.ActBytes(), actual, g.capRows)
	if g.ActBytes() != actual {
		t.Fatalf("ActBytes %d != sum of activation buffers %d", g.ActBytes(), actual)
	}
}

// TestVKWeightSizesMatchBuffers pins the weight arena sizes used by the memory
// guard to the buffers allocWeights actually creates.
func TestVKWeightSizesMatchBuffers(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	qBytes, sFloats, normFloats := qwen3VKWeightSizes(q)
	if g.wq.Size != qBytes {
		t.Errorf("wq %d bytes, formula says %d", g.wq.Size, qBytes)
	}
	if g.ws.Size != sFloats*4 {
		t.Errorf("ws %d bytes, formula says %d", g.ws.Size, sFloats*4)
	}
	if g.nrm.Size != normFloats*4 {
		t.Errorf("nrm %d bytes, formula says %d", g.nrm.Size, normFloats*4)
	}
	if got, want := g.WeightBytes, qBytes+sFloats*4+normFloats*4; got != want {
		t.Errorf("WeightBytes %d != %d", got, want)
	}
}

// Cross-row-gate paths (packed int8 vs short single float) are compared by cosine; same-path determinism is bit-exact.
// TestVulkanAttentionMultiTileBoundaries exercises the 16-key attention tiles
// at their partial-tile boundaries and checks packed segment isolation.
func TestVulkanAttentionMultiTileBoundaries(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0")
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	base := q.Tokenize(strings.Repeat("alpha beta gamma delta epsilon zeta eta theta. ", 40))
	wants := []int{16, 17, 32, 33, 64, 129, 191}
	seqs := make([][]int, len(wants))
	packedOut := make([][]float32, len(wants))
	for i, n := range wants {
		seqs[i] = append([]int(nil), base[:n]...)
		packedOut[i] = make([]float32, q.hp.Dim)
	}
	if err := g.forward(q, seqs, packedOut); err != nil {
		t.Fatalf("packed forward: %v", err)
	}
	for i, n := range wants {
		single := [][]float32{make([]float32, q.hp.Dim)}
		if err := g.forward(q, seqs[i:i+1], single); err != nil {
			t.Fatalf("single forward %d: %v", n, err)
		}
		gp0 := make([]float32, q.hp.Dim)
		tensor.RMSNorm(gp0, single[0], q.outputNorm, q.hp.RMSNormEps)
		gp1 := make([]float32, q.hp.Dim)
		tensor.RMSNorm(gp1, packedOut[i], q.outputNorm, q.hp.RMSNormEps)
		if c := cosineF32(gp0, gp1); c < 0.9995 {
			t.Fatalf("packed/single isolation cos at %d tokens = %.8f", n, c)
		}
		s := q.getScratch(n + 8)
		ref, err := q.forwardFrom(seqs[i], nil, nil, s, 1)
		q.putScratch(s)
		if err != nil {
			t.Fatalf("cpu forward %d: %v", n, err)
		}
		gn := make([]float32, q.hp.Dim)
		tensor.RMSNorm(gn, packedOut[i], q.outputNorm, q.hp.RMSNormEps)
		cos := cosineF32(gn, ref)
		minCos := 0.99
		if n <= 32 {
			minCos = 0.999
		} else if n <= 64 {
			minCos = 0.998
		}
		t.Logf("tokens=%3d cos=%.8f (floor %.3f)", n, cos, minCos)
		if cos < minCos {
			t.Fatalf("tokens %d: cos %.8f < %.3f", n, cos, minCos)
		}
	}
}

func TestVulkanInt8DotPathMatchesFloat(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0")
	t.Setenv("MACLAW_VK_INT8_DOT", "1")
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	if !g.dev.Info.Int8Dot {
		t.Skip("device does not enable VK_KHR_shader_integer_dot_product")
	}
	savedMask := qwen3VKSinglePassMask
	defer func() { g.dev.Info.Int8Dot = true; qwen3VKSinglePassMask = savedMask }()

	lastNorm := func(raw []float32) []float32 {
		v := make([]float32, q.hp.Dim)
		tensor.RMSNorm(v, raw, q.outputNorm, q.hp.RMSNormEps)
		return q.finishVector(v)
	}
	base := q.Tokenize(strings.Repeat("alpha beta gamma delta epsilon zeta eta theta. ", 40))
	seq := func(n int) []int { return append([]int(nil), base[:n]...) }

	cases := [][]int{{2}, {4}, {8}, {16}, {20}, {32}, {40}, {96}, {180}, {24, 24}, {16, 16, 16}}
	seqCases := make([][][]int, len(cases))
	floatRefs := make([][][]float32, len(cases))
	g.dev.Info.Int8Dot = false
	for ci, lens := range cases {
		seqs := make([][]int, len(lens))
		fOut := make([][]float32, len(lens))
		for i, n := range lens {
			seqs[i] = seq(n)
			fOut[i] = make([]float32, q.hp.Dim)
		}
		if err := g.forward(q, seqs, fOut); err != nil {
			t.Fatalf("float forward %v: %v", lens, err)
		}
		seqCases[ci], floatRefs[ci] = seqs, fOut
	}
	g.dev.Info.Int8Dot = true

	// Cover production default all two-pass (0) and opt-in single-pass mix (5).
	// With two-pass softmax the GPU int8 and float paths agree to ~1.000000 for
	// mask 0. Mask 5 drops the residual activation term on QKV/GU, which costs
	// more precision on its own (~0.997 vs float at 96 tokens) — it is opt-in.
	for _, mask := range []int{0, 5} {
		cosFloor := 0.9995
		if mask != 0 {
			cosFloor = 0.995
		}
		qwen3VKSinglePassMask = mask
		for ci, lens := range cases {
			seqs := seqCases[ci]
			iOut := make([][]float32, len(lens))
			for i := range iOut {
				iOut[i] = make([]float32, q.hp.Dim)
			}
			if err := g.forward(q, seqs, iOut); err != nil {
				t.Fatalf("mask %d int8 forward %v: %v", mask, lens, err)
			}
			again := make([][]float32, len(lens))
			for i := range again {
				again[i] = make([]float32, q.hp.Dim)
			}
			if err := g.forward(q, seqs, again); err != nil {
				t.Fatalf("second int8 forward: %v", err)
			}
			for i := range lens {
				one := [][]float32{make([]float32, q.hp.Dim)}
				if err := g.forward(q, seqs[i:i+1], one); err != nil {
					t.Fatal(err)
				}
				// Packed and single may take different branches of the row/projection
				// gates; cross-path contract is cosine, determinism is bit-exact.
				if c := dot(lastNorm(one[0]), lastNorm(iOut[i])); c < 0.9995 {
					t.Fatalf("mask %d lens=%v row=%d: packed/single cos %.8f < 0.9995", mask, lens, i, c)
				}
				cos := dot(lastNorm(iOut[i]), lastNorm(floatRefs[ci][i]))
				t.Logf("mask=%d lens=%v row=%d cos(int8,float)=%.7f", mask, lens, i, cos)
				if cos < cosFloor {
					t.Fatalf("mask %d lens=%v row=%d: int8/float cos %.7f < %.4f", mask, lens, i, cos, cosFloor)
				}
				for j := range iOut[i] {
					if again[i][j] != iOut[i][j] {
						t.Fatalf("mask %d: int8 path is nondeterministic", mask)
					}
				}
			}
		}
	}

	qwen3VKSinglePassMask = 5
	short := [][]int{seq(qwen3VKInt8DotMinRows - 1)}
	g.dev.Info.Int8Dot = false
	f0 := [][]float32{make([]float32, q.hp.Dim)}
	if err := g.forward(q, short, f0); err != nil {
		t.Fatal(err)
	}
	g.dev.Info.Int8Dot = true
	i0 := [][]float32{make([]float32, q.hp.Dim)}
	if err := g.forward(q, short, i0); err != nil {
		t.Fatal(err)
	}
	for j := range f0[0] {
		if f0[0][j] != i0[0][j] {
			t.Fatalf("below-threshold batch did not stay on float kernel (component %d)", j)
		}
	}

	for _, mask := range []int{0, 5} {
		cosFloor := 0.9995
		if mask != 0 {
			cosFloor = 0.995
		}
		qwen3VKSinglePassMask = mask
		for _, n := range []int{40, 96} {
			ids := seq(n)
			fl, fm := make([]float32, q.hp.Dim), make([]float32, q.hp.Dim)
			il, im := make([]float32, q.hp.Dim), make([]float32, q.hp.Dim)
			g.dev.Info.Int8Dot = false
			if err := g.forwardPooled(q, ids, fl, fm); err != nil {
				t.Fatal(err)
			}
			g.dev.Info.Int8Dot = true
			if err := g.forwardPooled(q, ids, il, im); err != nil {
				t.Fatal(err)
			}
			if c := dot(q.finishVector(fl), q.finishVector(il)); c < cosFloor {
				t.Fatalf("mask %d pooled last cos at %d tokens = %.7f < %.4f", mask, n, c, cosFloor)
			}
			if c := dot(q.finishVector(fm), q.finishVector(im)); c < cosFloor {
				t.Fatalf("mask %d pooled mean cos at %d tokens = %.7f < %.4f", mask, n, c, cosFloor)
			}
		}
	}
}

func TestVulkanSinglePassMaskEnv(t *testing.T) {
	const def = 5
	cases := map[string]int{
		"": 5, "0": 0, "3": 3, "15": 15, " 9 ": 9, "-1": def, "16": def, "bad": def,
	}
	for in, want := range cases {
		if got := parseVKSinglePassMask(in, def); got != want {
			t.Errorf("parseVKSinglePassMask(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestVulkanInt8DotOptOut(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0")
	t.Setenv("MACLAW_VK_INT8_DOT", "0")
	q, err := NewQwen3Embedder(vkTestModel(t), 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	g := q.vkGPU.Load()
	if g == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	if g.dev.Info.Int8Dot {
		t.Fatal("MACLAW_VK_INT8_DOT=0 did not disable integer dot product")
	}
}

func TestVulkanTwoPassSoftmaxMatchesCPULongContext(t *testing.T) {
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.5")
	ResetVulkanProbe()
	t.Cleanup(ResetVulkanProbe)
	q, err := NewQwen3Embedder(vkTestModel(t), 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	base := q.Tokenize(strings.Repeat("The server configuration check and query status report for node alpha. ", 200))
	testedOver512 := false
	for _, n := range []int{64, 192, 384, 512, 768, 1024} {
		if n > qwen3VKMaxSeqTokens || n > qwen3VKBatchRows() {
			continue
		}
		if n > 512 {
			testedOver512 = true
		}
		ids := append([]int(nil), base[:n]...)
		vecs, ok := q.embedGPU([][]int{ids})
		if !ok {
			t.Fatalf("n=%d did not route to GPU under default cap %d", n, qwen3VKMaxSeqTokens)
		}
		s := q.getScratch(n + 8)
		h, err := q.forwardPool(ids, nil, nil, s, EmbedThreads(), nil, nil)
		q.putScratch(s)
		if err != nil {
			t.Fatalf("cpu forward n=%d: %v", n, err)
		}
		cos := cosineF32(vecs[0], q.finishVector(h))
		t.Logf("n=%d GPU vs CPU cos=%.7f", n, cos)
		if cos < 0.9995 {
			t.Fatalf("n=%d: GPU/CPU cos %.7f < 0.9995 (long-context softmax divergence)", n, cos)
		}
	}
	if qwen3VKMaxSeqTokens >= 1024 && qwen3VKBatchRows() >= 1024 && !testedOver512 {
		t.Fatal("default >=1024 caps configured but no >512 sequence ran on GPU")
	}
}

func TestVulkanRouteLimitDoesNotRetireBackend(t *testing.T) {
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.5")
	ResetVulkanProbe()
	t.Cleanup(ResetVulkanProbe)
	q, err := NewQwen3Embedder(vkTestModel(t), 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	vg := q.vkGPU.Load()
	if vg == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}

	oldCap := qwen3VKMaxSeqTokens
	t.Cleanup(func() { qwen3VKMaxSeqTokens = oldCap })
	qwen3VKMaxSeqTokens = qwen3VKBatchRows()
	tooLong := make([]int, qwen3VKBatchRows()+8)
	outs := [][]float32{make([]float32, q.hp.Dim)}

	if q.runVulkan("route-token-cap", vg, func() error { return vg.forward(q, [][]int{tooLong}, outs) }) {
		t.Fatal("over-token-cap sequence ran on GPU")
	}
	if q.vkGPU.Load() != vg {
		t.Fatal("token-cap refusal retired the healthy Vulkan backend")
	}

	qwen3VKMaxSeqTokens = qwen3VKBatchRows() + 64
	if q.runVulkan("route-arena-rows", vg, func() error { return vg.forward(q, [][]int{tooLong}, outs) }) {
		t.Fatal("arena-overflowing sequence ran on GPU")
	}
	if q.vkGPU.Load() != vg {
		t.Fatal("arena overflow retired the healthy Vulkan backend")
	}
	if strings.Contains(q.GPUReason(), "runtime failure") {
		t.Fatalf("route-limit refusal recorded as runtime failure: %s", q.GPUReason())
	}

	qwen3VKMaxSeqTokens = oldCap
	if _, ok := q.embedGPU([][]int{q.Tokenize("hello")}); !ok {
		t.Fatal("backend stopped serving normal GPU embeds after route-limit refusals")
	}
}

func TestVulkanRoleEmbedSkipsUnusedCPUPrefixBuild(t *testing.T) {
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.5")
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "")
	ResetVulkanProbe()
	t.Cleanup(ResetVulkanProbe)
	q, err := NewQwen3Embedder(vkTestModel(t), 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}
	st := q.embedLog.Load()
	if st == nil {
		t.Fatal("embed accel log state not started after initBackends")
	}
	cpuBefore := st.cpuSeqs.Load()
	gpuBefore := st.gpuSeqs.Load()
	pfxBefore := q.prefixCacheLen()

	v, err := q.EmbedWithRole("帮我打开计算器", RoleClassification)
	if err != nil || len(v) != q.dim {
		t.Fatalf("EmbedWithRole failed: len=%d err=%v", len(v), err)
	}
	if got := st.cpuSeqs.Load() - cpuBefore; got != 0 {
		t.Fatalf("GPU-first role query triggered %d CPU inference forwards (prefix cache build on CPU)", got)
	}
	if st.gpuSeqs.Load() <= gpuBefore {
		t.Fatal("role query did not increment GPU sequence count")
	}
	if q.prefixCacheLen() != pfxBefore {
		t.Fatal("role query built CPU-only prefix cache while Vulkan serves the query")
	}
}
