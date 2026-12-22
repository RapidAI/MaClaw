package embedding

import "testing"

func TestQwen3PreferCPUForPrefix(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "1")
	pre := &qwen3PrefixKV{n: 15}
	newQ := func() *Qwen3Embedder {
		q := &Qwen3Embedder{q8p: true, gpuGate: GPUGate{Ratio: 1}}
		q.vkGPU.Store(&qwen3VKGPU{})
		return q
	}
	cases := []struct {
		name    string
		q       *Qwen3Embedder
		pre     *qwen3PrefixKV
		total   int
		workers int
		want    bool
	}{
		{"short cached suffix", newQ(), pre, 20, 4, true},
		{"measured longest suffix", newQ(), pre, 49, 12, true},
		{"above suffix cap", newQ(), pre, 15 + qwen3PrefixCPUMaxSeq + 1, 12, false},
		{"at suffix cap", newQ(), pre, 15 + qwen3PrefixCPUMaxSeq, 12, true},
		{"narrow kernel", newQ(), pre, 20, 3, false},
		{"no prefix", newQ(), nil, 20, 12, false},
		{"zero prefix length", newQ(), &qwen3PrefixKV{}, 20, 12, false},
		{"empty suffix", newQ(), pre, 15, 12, false},
	}
	for _, tc := range cases {
		if got := tc.q.preferCPUForPrefix(tc.pre, tc.total, tc.workers); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	q := newQ()
	q.q8p = false
	if q.preferCPUForPrefix(pre, 20, 12) {
		t.Fatal("float CPU path must not take the Q8P prefix route")
	}
	q = newQ()
	q.vkGPU.Store(nil)
	if q.preferCPUForPrefix(pre, 20, 12) {
		t.Fatal("CPU-only instance must not consult the Vulkan route")
	}
	q = newQ()
	q.gpuGate.Ratio = qwen3PrefixCPUMaxGateRatio + 0.01
	if q.preferCPUForPrefix(pre, 20, 12) {
		t.Fatal("GPU with a strong startup ratio must stay on Vulkan")
	}
	q = newQ()
	q.gpuGate.Ratio = 0
	if q.preferCPUForPrefix(pre, 20, 12) {
		t.Fatal("unmeasured GPU gate must not enable the prefix route")
	}
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "0")
	if newQ().preferCPUForPrefix(pre, 20, 12) {
		t.Fatal("route escape hatch was ignored")
	}
}

func TestQwen3VulkanPrefixRouteMatchesFullForward(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0")
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "1")
	q, err := NewQwen3Embedder(qwen3TestModel(t), 0)
	if err != nil {
		t.Fatalf("NewQwen3Embedder: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil || !q.q8p {
		t.Skip("Vulkan and Q8P are both required for the route check")
	}

	const role = RoleClassification
	const text = "帮我把这个文件发给张三"
	prompt := ApplyQwen3Prompt(text, role)
	ids := q.Tokenize(prompt)
	q.ensurePrefix(role)
	pre := q.matchPrefix(ids)
	if !q.preferCPUForPrefix(pre, len(ids), EmbedThreads()) {
		t.Skip("short prompt did not select the prefix CPU route")
	}
	got, err := q.EmbedWithRole(text, role)
	if err != nil {
		t.Fatalf("EmbedWithRole: %v", err)
	}
	s := q.getScratch(len(ids))
	defer q.putScratch(s)
	h, err := q.forwardPool(ids, nil, nil, s, EmbedThreads(), nil, nil)
	if err != nil {
		t.Fatalf("full CPU forward: %v", err)
	}
	if c := dot(got, q.finishVector(h)); c < 0.99999 {
		t.Fatalf("routed last vector diverges from full forward: cos=%.8f", c)
	}

	last, mean, err := q.EmbedPooledWithRole(text, role)
	if err != nil {
		t.Fatalf("EmbedPooledWithRole: %v", err)
	}
	rowSum := make([]float32, q.hp.Dim)
	h2, err := q.forwardPool(ids, nil, nil, s, EmbedThreads(), rowSum, nil)
	if err != nil {
		t.Fatalf("full CPU pooled forward: %v", err)
	}
	inv := 1 / float32(len(ids))
	for i := range rowSum {
		rowSum[i] *= inv
	}
	if c := dot(last, q.finishVector(h2)); c < 0.99999 {
		t.Fatalf("routed pooled last diverges: cos=%.8f", c)
	}
	if c := dot(mean, q.finishVector(rowSum)); c < 0.99999 {
		t.Fatalf("routed pooled mean diverges: cos=%.8f", c)
	}

	texts := []string{"打开设置", "查一下北京天气", "把文件发给张三", "提醒我下午开会"}
	prompted := make([]string, len(texts))
	for i, item := range texts {
		prompted[i] = ApplyQwen3Prompt(item, role)
	}
	packed, taken, err := q.tryEmbedBatchPackedPrefix(prompted)
	if err != nil || !taken {
		t.Fatalf("cached-prefix packed batch: taken=%v err=%v", taken, err)
	}
	for i, item := range texts {
		single, err := q.EmbedWithRole(item, role)
		if err != nil {
			t.Fatal(err)
		}
		if c := dot(packed[i], single); c < 0.99999 {
			t.Fatalf("packed item %d diverges from single: cos=%.8f", i, c)
		}
	}

	const otherRole = RoleFactChecking
	otherPrompted := []string{ApplyQwen3Prompt("甲", otherRole), ApplyQwen3Prompt("乙", otherRole)}
	if q.matchPrefix(q.Tokenize(otherPrompted[0])) != nil {
		t.Skip("unexpected pre-existing second role prefix")
	}
	if _, taken, err := q.tryEmbedBatchPackedPrefix(otherPrompted); taken || err != nil {
		t.Fatalf("uncached prefix must stay on the batch fallback: taken=%v err=%v", taken, err)
	}
}

func BenchmarkQwen3EmbedPooledShort(b *testing.B) {
	e := loadQwen3(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = e.EmbedPooledWithRole("帮我把这个文件发给张三", RoleClassification)
	}
}

func BenchmarkQwen3EmbedBatchRoleShort(b *testing.B) {
	e := loadQwen3(b)
	texts := []string{"打开设置", "查一下北京天气", "把文件发给张三", "帮我整理这份报告", "今天有什么安排", "提醒我下午开会", "发给张三", "明天天气"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.EmbedBatchWithRole(texts, RoleClassification)
	}
}
