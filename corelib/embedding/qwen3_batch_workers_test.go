package embedding

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// TestResolveQwen3BatchWorkers covers the CPU shapes the EmbedBatch policy
// answers for: a desktop with SMT, small CPUs, many-core caps, GOMAXPROCS
// ceilings, malformed env values and the explicit override.
func TestResolveQwen3BatchWorkers(t *testing.T) {
	cases := []struct {
		name             string
		env              string
		numCPU, maxprocs int
		want             int
	}{
		// 8C/16T desktop: every logical CPU runs one text forward.
		{"desktop 8c16t", "", 16, 16, 16},
		{"small 2c4t", "", 4, 4, 4},
		{"6c12t", "", 12, 12, 12},
		{"no smt 8c8t", "", 8, 8, 8},
		// Wide server: capped at the measured knee, not the core count.
		{"many cores capped", "", 64, 64, 16},
		// GOMAXPROCS (container / cgroup limit) is a hard ceiling.
		{"gomaxprocs ceiling", "", 16, 6, 6},
		{"gomaxprocs 1", "", 16, 1, 1},
		// Nothing known at all: never zero.
		{"zero cpu never zero", "", 0, 0, 1},
		// Explicit override wins over every derived value.
		{"override", "6", 16, 16, 6},
		{"trimmed override", " 5 ", 16, 16, 5},
		{"override wins over cap", "24", 16, 16, 24},
		{"override wins over gomaxprocs", "4", 16, 2, 4},
		// Malformed / zero override falls through to adaptive.
		{"bad override", "abc", 16, 16, 16},
		{"zero override", "0", 16, 16, 16},
		{"negative override", "-3", 16, 16, 16},
	}
	for _, c := range cases {
		got := resolveQwen3BatchWorkers(c.env, c.numCPU, c.maxprocs)
		if got != c.want {
			t.Errorf("%s: resolveQwen3BatchWorkers(env=%q numCPU=%d maxprocs=%d) = %d, want %d",
				c.name, c.env, c.numCPU, c.maxprocs, got, c.want)
		}
	}
}

// TestQwen3BatchWorkersSanity checks the live default is usable: at least one
// worker, never above the logical CPU count, GOMAXPROCS or the 16 cap.
func TestQwen3BatchWorkersSanity(t *testing.T) {
	if os.Getenv("MACLAW_QWEN3_BATCH_WORKERS") != "" {
		t.Skip("MACLAW_QWEN3_BATCH_WORKERS override is set")
	}
	n := qwen3BatchWorkers()
	if n < 1 {
		t.Fatalf("qwen3BatchWorkers() = %d, want >= 1", n)
	}
	if max := runtime.NumCPU(); n > max {
		t.Fatalf("qwen3BatchWorkers() = %d exceeds NumCPU %d", n, max)
	}
	if max := runtime.GOMAXPROCS(0); n > max {
		t.Fatalf("qwen3BatchWorkers() = %d exceeds GOMAXPROCS %d", n, max)
	}
	if n > qwen3BatchMaxWorkers {
		t.Fatalf("qwen3BatchWorkers() = %d exceeds cap %d", n, qwen3BatchMaxWorkers)
	}
	t.Logf("qwen3BatchWorkers()=%d NumCPU=%d GOMAXPROCS=%d",
		n, runtime.NumCPU(), runtime.GOMAXPROCS(0))
}

// TestQwen3BatchPlan pins how the worker budget is split: batches that fill
// the budget run one text per worker with qwen3QueuedWidth kernel threads
// each (one when the budget is a single worker), smaller batches share
// ceil(budget/texts) kernel threads per text, never fewer than
// qwen3SmallWidth.
func TestQwen3BatchPlan(t *testing.T) {
	cases := []struct {
		name                     string
		texts, budget            int
		wantWorkers, wantPerText int
	}{
		{"empty", 0, 16, 0, 1},
		{"single text", 1, 16, 1, 16},
		{"two of sixteen", 2, 16, 2, 8},
		{"three of sixteen", 3, 16, 3, 6},
		{"four of sixteen", 4, 16, 4, 4},
		{"five of sixteen", 5, 16, 5, 4},
		{"six of sixteen", 6, 16, 6, 3},
		{"eight of sixteen", 8, 16, 8, 3},
		{"nine of sixteen", 9, 16, 9, 3},
		{"fifteen of sixteen", 15, 16, 15, 3},
		{"at budget", 16, 16, 16, 3},
		{"above budget", 64, 16, 16, 3},
		{"four of eight", 4, 8, 4, 3},
		{"three of eight", 3, 8, 3, 3},
		{"one of two", 1, 2, 1, 2},
		{"two of two", 2, 2, 2, 3},
		{"two of four", 2, 4, 2, 3},
		{"zero budget clamps", 3, 0, 1, 1},
		{"single-worker budget", 3, 1, 1, 1},
	}
	for _, c := range cases {
		workers, perText := qwen3BatchPlan(c.texts, c.budget)
		if workers != c.wantWorkers || perText != c.wantPerText {
			t.Errorf("%s: qwen3BatchPlan(%d, %d) = (%d, %d), want (%d, %d)",
				c.name, c.texts, c.budget, workers, perText, c.wantWorkers, c.wantPerText)
		}
	}
	// A huge override must not overflow the ceiling division: (maxInt-1)/2 + 1.
	maxInt := int(^uint(0) >> 1)
	if workers, perText := qwen3BatchPlan(2, maxInt); workers != 2 || perText != maxInt/2+1 {
		t.Errorf("huge budget: qwen3BatchPlan(2, maxInt) = (%d, %d), want (2, %d)",
			workers, perText, maxInt/2+1)
	}
}

// TestQwen3QueuedPerText pins the queued-batch kernel width: a batch that
// fills the budget gives every text qwen3QueuedWidth threads, narrowed when
// the pool's job queue could not hold the outstanding jobs of such a batch,
// and never below two threads (the width that the one-thread schedule is
// measured against).
func TestQwen3QueuedPerText(t *testing.T) {
	capacity := tensor.PoolJobCapacity()
	cases := []struct {
		name   string
		budget int
		want   int
	}{
		{"zero budget", 0, 1},
		{"single worker", 1, 1},
		{"two texts", 2, qwen3QueuedWidth},
		{"half the queue", capacity / 2, 2},
		{"queue width", capacity / qwen3QueuedWidth, qwen3QueuedWidth},
		{"just over the queue width", capacity/qwen3QueuedWidth + 1, 2},
		{"twice the queue", 2 * capacity, 2},
	}
	for _, c := range cases {
		if got := qwen3QueuedPerText(c.budget); got != c.want {
			t.Errorf("%s: qwen3QueuedPerText(%d) = %d, want %d",
				c.name, c.budget, got, c.want)
		}
	}
}

// TestQwen3BatchThreads pins the weighted small-batch split: sanity cases
// return nil, equal lengths reproduce the equal split, skew gives the long
// text more threads (capped at maxPer), and the sum stays on budget.
func TestQwen3BatchThreads(t *testing.T) {
	if got := qwen3BatchThreads([]string{"a", "b"}, 1, 12); got != nil {
		t.Errorf("perText=1 threads = %v, want nil", got)
	}
	if got := qwen3BatchThreads([]string{"a"}, 8, 12); got != nil {
		t.Errorf("single text threads = %v, want nil", got)
	}
	eq := []string{strings.Repeat("a", 20), strings.Repeat("b", 20), strings.Repeat("c", 20), strings.Repeat("d", 20)}
	if got := qwen3BatchThreads(eq, 4, 12); len(got) != 4 || got[0] != 4 || got[1] != 4 || got[2] != 4 || got[3] != 4 {
		t.Errorf("equal threads = %v, want [4 4 4 4]", got)
	}
	skew2 := []string{strings.Repeat("a", 10), strings.Repeat("b", 120)}
	if got := qwen3BatchThreads(skew2, 8, 12); len(got) != 2 || got[0] != 4 || got[1] != 12 {
		t.Errorf("skew2 threads = %v, want [4 12]", got)
	}
	skew4 := []string{strings.Repeat("a", 10), strings.Repeat("b", 120), strings.Repeat("c", 10), strings.Repeat("d", 10)}
	if got := qwen3BatchThreads(skew4, 4, 12); len(got) != 4 || got[0] != 2 || got[1] != 12 || got[2] != 1 || got[3] != 1 {
		t.Errorf("skew4 threads = %v, want [2 12 1 1]", got)
	}
	if got := qwen3BatchThreads(skew4, 4, 1); len(got) != 4 || got[0] != 1 || got[1] != 1 || got[2] != 1 || got[3] != 1 {
		t.Errorf("maxPer=1 threads = %v, want [1 1 1 1]", got)
	}
	mixed := []string{
		strings.Repeat("a", 10), strings.Repeat("b", 120), strings.Repeat("c", 20),
		strings.Repeat("d", 180), strings.Repeat("e", 30), strings.Repeat("f", 10),
		strings.Repeat("g", 90), strings.Repeat("h", 40),
	}
	got := qwen3BatchThreads(mixed, 2, 12)
	if len(got) != len(mixed) {
		t.Fatalf("mixed threads len = %d, want %d", len(got), len(mixed))
	}
	sum := 0
	for i, p := range got {
		if p < 1 || p > 12 {
			t.Errorf("mixed threads[%d] = %d, want 1..12", i, p)
		}
		sum += p
	}
	if sum != len(mixed)*2 {
		t.Errorf("mixed threads sum = %d, want %d (%v)", sum, len(mixed)*2, got)
	}
}

// TestQwen3BatchOrder pins the queued-batch dispatch order: no ordering when
// the batch fits the budget, otherwise longest texts first with stable ties.
func TestQwen3BatchOrder(t *testing.T) {
	texts := []string{"a", "medium length", "longest text here!!", "bbb", "two words", "longest text here!!"}
	if got := qwen3BatchOrder(texts, len(texts)); got != nil {
		t.Errorf("at-budget order = %v, want nil", got)
	}
	if got := qwen3BatchOrder(texts[:1], 1); got != nil {
		t.Errorf("single-text order = %v, want nil", got)
	}
	got := qwen3BatchOrder(texts, 3)
	want := []int{2, 5, 1, 4, 3, 0}
	if len(got) != len(want) {
		t.Fatalf("order length = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

// TestQwen3BatchSmallMatchesSerial exercises the EmbedBatch schedules on the
// real CPU model: 3 texts below the budget (weighted per-text kernel threads),
// 8 texts at the budget and 10 texts above it (two threads per text) must
// reproduce the single-threaded serial vectors bit for bit.
func TestQwen3BatchSmallMatchesSerial(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN", "0")
	t.Setenv("MACLAW_QWEN3_METAL", "0")
	t.Setenv(EmbedDeviceEnv, DeviceCPU)
	t.Setenv("MACLAW_QWEN3_BATCH_WORKERS", "8")
	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil {
		t.Fatalf("NewQwen3Embedder: %v", err)
	}
	defer q.Close()

	budget := qwen3BatchWorkers()
	small := []string{
		"打开计算器吧",
		"launch the calculator app",
		"帮我把这个季度报告整理成PDF发给财务部王经理",
	}
	full := []string{
		"alpha beta gamma", "hello world", "query the status of api2",
		"今天北京的天气怎么样", "attention mechanism", "semantic similarity",
		"请把设置页面打开", "open the door now",
	}
	queued := append(append([]string{}, full...), "extra one", "extra two")
	// The queued width comes from the policy (qwen3QueuedPerText), so the
	// expectation follows it instead of a fixed number.
	queuedPerText := qwen3QueuedPerText(budget)
	cases := []struct {
		name           string
		texts          []string
		wantPerTextMin int
		wantPerTextMax int
	}{
		{"small", small, 2, 64},
		{"full", full, queuedPerText, queuedPerText},
		{"queued", queued, queuedPerText, queuedPerText},
	}
	for _, c := range cases {
		workers, perText := qwen3BatchPlan(len(c.texts), budget)
		if perText < c.wantPerTextMin || perText > c.wantPerTextMax {
			t.Fatalf("%s: plan(%d texts, budget %d) = workers %d perText %d, want perText in [%d,%d]",
				c.name, len(c.texts), budget, workers, perText, c.wantPerTextMin, c.wantPerTextMax)
		}
		got, err := q.EmbedBatch(c.texts)
		if err != nil {
			t.Fatalf("%s: EmbedBatch: %v", c.name, err)
		}
		if len(got) != len(c.texts) {
			t.Fatalf("%s: got %d vectors, want %d", c.name, len(got), len(c.texts))
		}
		for i, txt := range c.texts {
			want, err := q.EmbedConcurrent(txt)
			if err != nil {
				t.Fatalf("%s: EmbedConcurrent(%d): %v", c.name, i, err)
			}
			if len(got[i]) != len(want) {
				t.Fatalf("%s: text %d dim %d != %d", c.name, i, len(got[i]), len(want))
			}
			for j := range want {
				if got[i][j] != want[j] {
					t.Fatalf("%s: text %d (%q) dim %d: batch %v != serial %v (workers=%d perText=%d)",
						c.name, i, txt, j, got[i][j], want[j], workers, perText)
				}
			}
		}
	}
}
