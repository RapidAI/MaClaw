package embedding

// TEMPORARY PROBE (round 73): where the Vulkan startup probe spends its time.

import (
	"os"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/vk"
)

func TestZZR73VKBreakdown(t *testing.T) {
	model := os.Getenv("ZZ_BENCH_MODEL")
	if model == "" {
		t.Skip("ZZ_BENCH_MODEL not set")
	}
	q, err := NewQwen3Embedder(model, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	t.Logf("R73 first-embedder reason=%q", q.GPUReason())

	hp := q.hp
	need := qwen3VKWeightBytes(q) + qwen3VKActBytes(hp, 64)
	t0 := time.Now()
	dev, err := vk.NewDeviceWithMinHeap(need)
	if err != nil {
		t.Skipf("no vulkan device: %v", err)
	}
	tDev := time.Since(t0)
	g := &qwen3VKGPU{hp: hp, dev: dev, pipes: map[string]*vk.Pipeline{}}
	defer g.release()

	t1 := time.Now()
	for name, nb := range map[string]int{
		"matmul":       vkShaderBindings,
		"rmsnorm_rows": vkShaderBindings,
		"qk_norm_rope": vkShaderBindings,
		"attention":    vkShaderBindings,
		"silu_mul":     vkShaderBindings,
	} {
		spv, ok := vk.ShaderSPIRV(name)
		if !ok {
			t.Fatalf("missing shader %q", name)
		}
		p, cerr := dev.Compile(spv, nb, 64)
		if cerr != nil {
			t.Fatalf("compile %s: %v", name, cerr)
		}
		g.pipes[name] = p
	}
	tShader := time.Since(t1)

	// A throwaway buffer of the int8 weight size: the allocation and map
	// cost without the repacking loop, so the loop can be told apart.
	qBytes, sFloats, _ := qwen3VKWeightSizes(q)
	tA := time.Now()
	tmp, err := dev.NewBuffer(int(qBytes))
	if err != nil {
		t.Fatal(err)
	}
	tAlloc := time.Since(tA)
	tmp.Release()

	t2 := time.Now()
	if err := g.allocWeights(q); err != nil {
		t.Fatal(err)
	}
	tWeights := time.Since(t2)

	t3 := time.Now()
	if err := g.allocRows(qwen3VKMaxRows); err != nil {
		t.Fatal(err)
	}
	tRows := time.Since(t3)

	probeTexts := []string{
		"Vulkan self-check: send this file to zhangsan",
		"查询 api2 服务器状态",
	}
	t4 := time.Now()
	ratio, cpuDur, gpuDur, minCos, worst, err := q.vkProbe(g, probeTexts)
	if err != nil {
		t.Fatal(err)
	}
	tProbe := time.Since(t4)
	t.Logf("R73 device=%s", dev.Info.Name)
	t.Logf("R73 dev=%.1f shaders=%.1f weights=%.1f (alloc-only=%.1f) rows=%.1f probe=%.1f ms | ratio=%.2f cpu=%.1f gpu=%.1f cos=%.6f worst=%d | qBytes=%d sFloats=%d",
		ms(tDev), ms(tShader), ms(tWeights), ms(tAlloc), ms(tRows), ms(tProbe),
		ratio, ms(cpuDur), ms(gpuDur), minCos, worst, qBytes, sFloats)
}

func TestZZR73SecondEmbedder(t *testing.T) {
	model := os.Getenv("ZZ_BENCH_MODEL")
	if model == "" {
		t.Skip("ZZ_BENCH_MODEL not set")
	}
	t0 := time.Now()
	q, err := NewQwen3Embedder(model, 0)
	if err != nil {
		t.Fatal(err)
	}
	d := time.Since(t0)
	q.Close()
	t.Logf("R73 second-embedder total=%.1f ms reason=%q", ms(d), q.GPUReason())
}
