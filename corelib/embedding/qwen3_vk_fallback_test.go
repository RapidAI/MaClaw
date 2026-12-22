package embedding

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func syncVKTeardown(t *testing.T) {
	t.Helper()
	prevRun, prevShutdown := vkTeardownRunFn, vkShutdownRunFn
	vkTeardownRunFn = func(f func()) { f() }
	t.Cleanup(func() { vkTeardownRunFn, vkShutdownRunFn = prevRun, prevShutdown })
}

func TestRunVulkanErrorReleasesAndExplainsFallback(t *testing.T) {
	syncVKTeardown(t)
	defer SetDetectOverrideForTest(CurrentAccelInfo())
	q := &Qwen3Embedder{}
	q.hp.Dim = 4
	vg := &qwen3VKGPU{capRows: 64, maxPos: 64}
	q.vkGPU.Store(vg)
	q.setGPUGate(GPUGate{Backend: BackendVulkan, Accepted: true, Ratio: 1.4})

	ok := q.runVulkan("Vulkan forward", vg, func() error {
		return &vkTestErr{msg: "VK_ERROR_DEVICE_LOST"}
	})
	if ok {
		t.Fatal("runVulkan must report failure")
	}
	if q.vkGPU.Load() != nil {
		t.Fatal("failed Vulkan backend must be detached")
	}
	if vg.capRows != 0 {
		t.Fatalf("backend buffers were not released (capRows = %d)", vg.capRows)
	}
	if !strings.Contains(q.GPUReason(), "VK_ERROR_DEVICE_LOST") {
		t.Fatalf("GPUReason = %q, want the failure cause", q.GPUReason())
	}
	gate := q.GPUGateInfo()
	if gate.Backend != BackendVulkan || !strings.Contains(gate.Reason, "VK_ERROR_DEVICE_LOST") {
		t.Fatalf("GPUGate = %+v, want Backend preserved and Reason set", gate)
	}
	info := q.Accel()
	if info.Backend != BackendCPUSIMD {
		t.Fatalf("Accel().Backend = %q, want %q", info.Backend, BackendCPUSIMD)
	}
	if !info.GPUAvailable {
		t.Fatal("GPUAvailable must stay true after a runtime failure so the toggle can retry")
	}
	if !strings.Contains(info.Reason, "VK_ERROR_DEVICE_LOST") {
		t.Fatalf("Accel().Reason = %q, want it to explain the GPU retirement", info.Reason)
	}

	// A concurrent caller that loaded vg before the CAS must fail cleanly on
	// ensureRows rather than touching released buffers or a nil device.
	lateErr := vg.forward(q, [][]int{{1, 2}}, [][]float32{make([]float32, 4)})
	if lateErr == nil || !strings.Contains(lateErr.Error(), "activation arena") {
		t.Fatalf("late forward on retired backend err = %v, want arena-cap refusal", lateErr)
	}
}

func TestRunVulkanConcurrentRetirementIsRaceFree(t *testing.T) {
	syncVKTeardown(t)
	q := &Qwen3Embedder{}
	q.hp.Dim = 4
	vg := &qwen3VKGPU{capRows: 64, maxPos: 64}
	q.vkGPU.Store(vg)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			q.runVulkan("Vulkan forward", vg, func() error {
				return &vkTestErr{msg: "concurrent device loss"}
			})
		}()
		go func() {
			defer wg.Done()
			_ = vg.forward(q, [][]int{{1, 2}}, [][]float32{make([]float32, 4)})
		}()
	}
	wg.Wait()
	if q.vkGPU.Load() != nil || vg.capRows != 0 {
		t.Fatalf("after concurrent failures vkGPU=%v capRows=%d, want retired and released", q.vkGPU.Load(), vg.capRows)
	}
}

type vkTestErr struct{ msg string }

func (e *vkTestErr) Error() string { return e.msg }

func TestRunVulkanCatchesPanics(t *testing.T) {
	syncVKTeardown(t)
	defer SetDetectOverrideForTest(CurrentAccelInfo())
	q := &Qwen3Embedder{}
	q.hp.Dim = 4
	vg := &qwen3VKGPU{capRows: 64, maxPos: 64}
	q.vkGPU.Store(vg)
	q.setGPUGate(GPUGate{Backend: BackendVulkan, Accepted: true})

	if ok := q.runVulkan("Vulkan forward", vg, func() error { panic("driver boom") }); ok {
		t.Fatal("runVulkan must report failure on panic")
	}
	if q.vkGPU.Load() != nil || vg.capRows != 0 {
		t.Fatal("panicking Vulkan backend must be detached and released")
	}
	if r := q.GPUReason(); !strings.Contains(r, "panic") || !strings.Contains(r, "driver boom") {
		t.Fatalf("GPUReason = %q, want panic cause", r)
	}
}

func TestEmbedGPUAndPooledGPURetireFailingBackend(t *testing.T) {
	syncVKTeardown(t)
	defer SetDetectOverrideForTest(CurrentAccelInfo())
	// vg.dev is nil: run() passes the length/row checks and fails at g.dev.Err()
	// ("device closed"), exercising the real embedGPU/pooledGPU error boundary.
	for _, mode := range []string{"embedGPU", "pooledGPU"} {
		t.Run(mode, func(t *testing.T) {
			q := &Qwen3Embedder{}
			q.hp.Dim = 4
			q.dim = 4
			q.outputNorm = []float32{1, 1, 1, 1}
			vg := &qwen3VKGPU{capRows: 16, maxPos: 16}
			q.vkGPU.Store(vg)
			q.setGPUGate(GPUGate{Backend: BackendVulkan, Accepted: true})

			if mode == "embedGPU" {
				if _, ok := q.embedGPU([][]int{{1, 2}}); ok {
					t.Fatal("embedGPU must return ok=false when Vulkan forward panics")
				}
			} else {
				if _, _, ok := q.pooledGPU(vg, []int{1, 2}); ok {
					t.Fatal("pooledGPU must return ok=false when Vulkan forward panics")
				}
			}
			if q.vkGPU.Load() != nil {
				t.Fatal("panicking Vulkan backend must be retired")
			}
			if vg.capRows != 0 {
				t.Fatalf("panicking backend leaked arena (capRows=%d)", vg.capRows)
			}
			if r := q.GPUReason(); !strings.Contains(r, "runtime failure") {
				t.Fatalf("GPUReason = %q, want runtime failure recorded", r)
			}
		})
	}
}

func TestEmbedBatchGPUMixedLongAndShortTexts(t *testing.T) {
	path := vkTestModel(t)
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "0")
	// This test exercises the runtime GPU batch path, not the speed gate; relax
	// the speed threshold so a slower-iGPU machine still adopts Vulkan here.
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.1")
	ResetVulkanProbe()
	t.Cleanup(ResetVulkanProbe)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("Vulkan backend not active: %s", q.GPUReason())
	}

	longUnit := strings.Repeat("我们需要仔细核对服务器上的配置和最近一周的日志记录。", 20)
	texts := []string{
		"北京天气",
		longUnit,
		"查询 api2 服务器状态",
		strings.Repeat("What is the current status of the payment gateway service today? ", 24),
		"hello world",
	}
	seqsLen := q.Tokenize(texts[1])
	if len(seqsLen) <= qwen3VKMaxSeqTokens {
		t.Fatalf("long fixture is %d tokens, want > %d", len(seqsLen), qwen3VKMaxSeqTokens)
	}

	got, ok := q.embedBatchGPU(texts)
	if !ok {
		t.Fatal("embedBatchGPU returned ok=false with active Vulkan")
	}
	if q.vkGPU.Load() == nil {
		t.Fatal("a normal mixed batch must not retire the Vulkan backend")
	}
	for i, text := range texts {
		saved := q.vkGPU.Swap(nil)
		ref, err := q.Embed(text)
		q.vkGPU.Store(saved)
		if err != nil {
			t.Fatalf("cpu ref %d: %v", i, err)
		}
		c := cosineF32(got[i], ref)
		want := 0.995
		if len(q.Tokenize(text)) > qwen3VKMaxSeqTokens {
			// Long items never touch the GPU: both sides run the same CPU forward.
			want = 0.9999
		}
		if c < want {
			t.Errorf("text %d cos(gpu-mixed, cpu) = %.6f, want >= %.4f", i, c, want)
		}
	}
}

func TestEmbedLongCPUTokensRejectsBadIDsWithoutPoisoning(t *testing.T) {
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()

	bad := make([]int, 220)
	base := q.Tokenize("a")[0]
	for i := range bad {
		bad[i] = base
	}
	bad[150] = q.hp.VocabSize + 50
	if _, err := q.embedLongCPUTokens(bad, 2); err == nil {
		t.Fatal("out-of-range token id must return an error")
	}
	good := append([]int(nil), bad...)
	good[150] = base
	if v, err := q.embedLongCPUTokens(good, 2); err != nil || len(v) != q.dim {
		t.Fatalf("scratch must stay usable after bad-id call: len=%d err=%v", len(v), err)
	}
}

func TestProbeVulkanHardwareCachesAndResets(t *testing.T) {
	calls := 0
	SetVulkanHardwareProbeForTest(func() (string, error) {
		calls++
		return "fake-vk-device", nil
	})
	t.Cleanup(func() { SetVulkanHardwareProbeForTest(nil) })

	for i := 0; i < 3; i++ {
		ok, name := ProbeVulkanHardware()
		if !ok || name != "fake-vk-device" {
			t.Fatalf("ProbeVulkanHardware = %v, %q", ok, name)
		}
	}
	if calls != 1 {
		t.Fatalf("hardware probe ran %d times, want 1 (cached)", calls)
	}

	ResetVulkanProbe()
	ProbeVulkanHardware()
	if calls != 2 {
		t.Fatalf("after ResetVulkanProbe hardware probe should re-run once, calls=%d", calls)
	}
}

func TestApplyAccelTrueIsIdempotentUntilOffOnTransition(t *testing.T) {
	prevPref := HWAccelPreferred()
	t.Cleanup(func() {
		ResetVulkanProbe()
		SetHWAccelPreferred(prevPref)
	})
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_VULKAN", "0") // declines without touching vkProbeCache
	SetHWAccelPreferred(true)
	ResetVulkanProbe()

	seedCache := func() {
		vkProbeMu.Lock()
		vkProbeCache["sentinel"] = vulkanVerdict{reason: "keep me"}
		vkProbeMu.Unlock()
	}
	hasSentinel := func() bool {
		vkProbeMu.Lock()
		defer vkProbeMu.Unlock()
		_, ok := vkProbeCache["sentinel"]
		return ok
	}

	seedCache()
	q := &Qwen3Embedder{}
	q.initBackends() // loader path: already applied HWAccelPreferred() == true
	if !hasSentinel() {
		t.Fatal("initBackends with MACLAW_QWEN3_VULKAN=0 must not touch probe cache")
	}

	q.ApplyAccel(true) // host Load closure applying the same preference again
	if !hasSentinel() {
		t.Fatal("redundant ApplyAccel(true) must not clear cached Vulkan verdicts")
	}
	q.ApplyAccel(true)
	if !hasSentinel() {
		t.Fatal("repeated ApplyAccel(true) must stay idempotent")
	}

	q.ApplyAccel(false)
	q.ApplyAccel(true) // real off→on transition: user retry must drop cache
	if hasSentinel() {
		t.Fatal("off→on ApplyAccel must clear cached Vulkan verdicts to allow a retry")
	}
}

func TestApplyAccelAfterLoadDoesNotDoubleProbe(t *testing.T) {
	prevPref := HWAccelPreferred()
	t.Cleanup(func() {
		ResetVulkanProbe()
		SetHWAccelPreferred(prevPref)
	})
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_VULKAN", "")
	t.Setenv(EmbedMemGuardEnv, "0")
	// Ratio 999 forces a deterministic speed-gate refusal on any GPU (and a
	// device-creation refusal on GPU-less machines is cached identically), so
	// refusal caching is what the test exercises, not hardware speed.
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "999")
	path := vkTestModel(t)
	SetHWAccelPreferred(true)
	ResetVulkanProbe()

	before := VulkanProbeAttempts()
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	afterLoad := VulkanProbeAttempts()
	if afterLoad != before+1 {
		t.Fatalf("cold load ran %d probes, want 1", afterLoad-before)
	}
	if q.GPUReason() == "" {
		t.Fatal("expected a cached refusal reason at MIN_RATIO=999")
	}

	q.ApplyAccel(true) // what guiapp's Load closure does right after load()
	if got := VulkanProbeAttempts(); got != afterLoad {
		t.Fatalf("ApplyAccel(true) right after load re-probed Vulkan (%d -> %d runs), want 0 new probes", afterLoad, got)
	}

	q.ApplyAccel(false)
	q.ApplyAccel(true)
	if got := VulkanProbeAttempts(); got != afterLoad+1 {
		t.Fatalf("off→on retry ran %d probes, want exactly 1", got-afterLoad)
	}
}

func TestCrossOSGPUPinRecordsRefusalReason(t *testing.T) {
	defer SetDetectOverrideForTest(CurrentAccelInfo())
	t.Setenv("MACLAW_QWEN3_VULKAN", "")
	q := &Qwen3Embedder{}

	if runtime.GOOS != "darwin" {
		q.setGPUReason("")
		if q.initGPU() {
			t.Fatal("Metal must not initialise off macOS")
		}
		if !strings.Contains(q.GPUReason(), "only supported") {
			t.Fatalf("non-macOS Metal refusal reason = %q, want an explicit platform reason", q.GPUReason())
		}
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		q.setGPUReason("")
		if q.initVulkan() {
			t.Fatal("Vulkan must not initialise on unsupported OS")
		}
		if !strings.Contains(q.GPUReason(), "only supported") {
			t.Fatalf("unsupported-OS Vulkan refusal reason = %q, want an explicit platform reason", q.GPUReason())
		}
	}
}

func TestRunVulkanFailureInvalidatesOnlyItsCachedAcceptance(t *testing.T) {
	syncVKTeardown(t)
	defer func() {
		ResetVulkanProbe()
	}()
	q := &Qwen3Embedder{}
	q.hp.Dim = 4
	other := &Qwen3Embedder{}
	other.hp.Dim = 8

	ResetVulkanProbe()
	key := vulkanModelKey(q)
	otherKey := vulkanModelKey(other)
	vkProbeMu.Lock()
	vkProbeCache[key] = vulkanVerdict{accepted: true, gate: GPUGate{Backend: BackendVulkan, Accepted: true}}
	vkProbeCache[otherKey] = vulkanVerdict{accepted: true, reason: "other model acceptance"}
	vkProbeMu.Unlock()

	vg := &qwen3VKGPU{capRows: 16, maxPos: 16}
	q.vkGPU.Store(vg)
	if ok := q.runVulkan("test", vg, func() error { return &vkTestErr{msg: "lost"} }); ok {
		t.Fatal("runVulkan must fail")
	}

	vkProbeMu.Lock()
	_, minePresent := vkProbeCache[key]
	otherEntry, otherPresent := vkProbeCache[otherKey]
	vkProbeMu.Unlock()
	if minePresent {
		t.Fatal("runtime failure must evict this model's cached acceptance")
	}
	if !otherPresent || !otherEntry.accepted {
		t.Fatal("runtime failure must not evict a different model's cached verdict")
	}
}

func TestQwen3PrefixCPURouteIsOptInOnly(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "")
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "")
	if r := qwen3VKMinSpeedRatio(); r != 0.5 {
		t.Fatalf("default Vulkan min speed ratio = %g, want 0.5 (GPU at least half CPU speed)", r)
	}

	pre := &qwen3PrefixKV{n: 15}
	newQ := func() *Qwen3Embedder {
		q := &Qwen3Embedder{q8p: true, gpuGate: GPUGate{Ratio: 0.8, Accepted: true}}
		q.vkGPU.Store(&qwen3VKGPU{})
		return q
	}
	// ratio 0.8 satisfies >=0.5 (GPU >= half CPU speed), and is also inside the
	// old prefix-CPU band: by default it must still prefer GPU.
	if newQ().preferCPUForPrefix(pre, 20, 8) {
		t.Fatal("short cached-prefix suffix must stay on GPU by default")
	}
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "1")
	if !newQ().preferCPUForPrefix(pre, 20, 8) {
		t.Fatal("explicit MACLAW_QWEN3_PREFIX_CPU_ROUTE=1 must enable the opt-in route")
	}
}

func TestVKSpeedProfileBucketSelection(t *testing.T) {
	prof := buildVKSpeedProfile(0.5, []vkRowBucket{
		{rows: 16, segLen: 16, ratio: 0.40, minCos: 0.9999},
		{rows: 64, segLen: 64, ratio: 0.85, minCos: 0.9999},
		{rows: 160, segLen: 160, ratio: 1.20, minCos: 0.995},
	})
	q := &Qwen3Embedder{}
	q.vkSpeedProf.Store(prof)
	// maxRows midpoints are (16+64)/2 = 40 and (64+160)/2 = 112.
	for _, tc := range []struct {
		n    int
		want bool
	}{{5, false}, {16, false}, {40, false}, {41, true}, {64, true}, {112, true}, {113, true}, {180, true}} {
		if got := q.vkSeqOnGPU(tc.n); got != tc.want {
			t.Errorf("vkSeqOnGPU(%d) = %v, want %v (buckets %+v)", tc.n, got, tc.want, prof.buckets)
		}
	}
	// cos floor check: bucket measured at segLen 40 (floor 0.998) with minCos
	// 0.9985 serves n <= 40 (floor 0.998 via max(segLen, n)), and also n > 40
	// where floor relaxes (n=41..64 floor 0.998). For tighter context bucket 1
	// use minCos below 0.999.
	shortCos := buildVKSpeedProfile(0.5, []vkRowBucket{{rows: 16, segLen: 16, ratio: 2.0, minCos: 0.9985}})
	sq := &Qwen3Embedder{}
	sq.vkSpeedProf.Store(shortCos)
	if sq.vkSeqOnGPU(16) {
		t.Fatal("cos 0.9985 must not serve a 16-token context whose floor is 0.999")
	}

	empty := &Qwen3Embedder{}
	if !empty.vkSeqOnGPU(10) {
		t.Fatal("nil speed profile must keep legacy allow behavior")
	}
}

// TestQwen3RoutingFollowsGPUSpeedProfile proves on a live Vulkan embedder that
// every inference size routes to GPU iff its bucket meets minRatio (>= 0.5x
// CPU speed) and numeric floor, and that below-floor sizes use CPU WITHOUT
// retiring the Vulkan backend.
func TestQwen3RoutingFollowsGPUSpeedProfile(t *testing.T) {
	path := vkTestModel(t)
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.5")
	t.Setenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE", "")
	ResetVulkanProbe()
	t.Cleanup(ResetVulkanProbe)

	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()
	if q.vkGPU.Load() == nil {
		t.Skipf("no bucket meets 0.5x CPU speed on this machine: %s", q.GPUReason())
	}
	prof := q.vkSpeedProf.Load()
	t.Logf("measured speed profile: %s", prof.describe())

	// Find text whose prompted token length sits in a specific bucket range.
	textForRows := func(low, high int) (string, []int) {
		for reps := 1; reps <= 80; reps++ {
			var b strings.Builder
			for i := 0; i < reps; i++ {
				b.WriteString("查询 api2 服务器状态并核对配置。")
			}
			ids := q.Tokenize(ApplyQwen3Prompt(b.String(), RoleClassification))
			if len(ids) >= low && len(ids) <= high && len(ids) <= qwen3VKMaxSeqTokens {
				return b.String(), ids
			}
		}
		return "", nil
	}

	testedGPU, testedCPU := false, false
	low := 1
	for _, b := range prof.buckets {
		high := b.maxRows
		if high == 0 || high > qwen3VKMaxSeqTokens {
			high = qwen3VKMaxSeqTokens
		}
		if low > high {
			continue
		}
		text, ids := textForRows(low, high)
		if text == "" {
			continue
		}
		bFor := prof.bucketForRows(len(ids))
		wantGPU := bFor.minCos >= vkCosFloorForSeqLen(max(bFor.segLen, len(ids))) && bFor.ratio >= 0.5
		if q.vkSeqOnGPU(len(ids)) != wantGPU {
			t.Fatalf("vkSeqOnGPU(%d) = %v, want %v (bucket %+v)", len(ids), q.vkSeqOnGPU(len(ids)), wantGPU, b)
		}
		if wantGPU {
			want, ok := q.embedGPU([][]int{ids})
			if !ok {
				t.Fatalf("embedGPU refused rows %d inside passing bucket", len(ids))
			}
			got, err := q.EmbedWithRole(text, RoleClassification)
			if err != nil {
				t.Fatalf("EmbedWithRole: %v", err)
			}
			for i := range want[0] {
				if got[i] != want[0][i] {
					t.Fatalf("GPU bucket (rows %d): EmbedWithRole did not return the GPU vector", len(ids))
				}
			}
			wantL, wantM, ok := q.pooledGPU(q.vkGPU.Load(), ids)
			if !ok {
				t.Fatalf("pooledGPU refused rows %d inside passing bucket", len(ids))
			}
			gotL, gotM, err := q.EmbedPooledWithRole(text, RoleClassification)
			if err != nil || gotL[0] != wantL[0] || gotM[0] != wantM[0] {
				t.Fatalf("GPU bucket (rows %d): EmbedPooledWithRole did not run on GPU (err=%v)", len(ids), err)
			}
			testedGPU = true
		} else {
			if _, ok := q.embedGPU([][]int{ids}); ok {
				t.Fatalf("embedGPU accepted rows %d below GPU speed floor (ratio %.2f)", len(ids), b.ratio)
			}
			if _, _, ok := q.pooledGPU(q.vkGPU.Load(), ids); ok {
				t.Fatalf("pooledGPU accepted rows %d below GPU speed floor", len(ids))
			}
			v, err := q.EmbedWithRole(text, RoleClassification)
			if err != nil || len(v) != q.dim || !allFinite(v) {
				t.Fatalf("CPU bucket fallback failed: len=%d err=%v", len(v), err)
			}
			testedCPU = true
		}
		low = high + 1
	}
	if q.vkGPU.Load() == nil {
		t.Fatal("below-floor routing retired the Vulkan backend instead of keeping it for other sizes")
	}
	t.Logf("verified routing for GPU-eligible bucket=%v, CPU-below-floor bucket=%v", testedGPU, testedCPU)

	// Same text alone vs inside a mixed batch (CPU-sized and GPU-sized neighbours)
	// must select the same backend per sequence and agree to high cosine.
	single, err := q.EmbedWithRole("帮我打开计算器", RoleClassification)
	if err != nil {
		t.Fatalf("single role embed: %v", err)
	}
	midText, _ := textForRows(60, 180)
	longText := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 40)
	batch, err := q.EmbedBatchWithRole([]string{"帮我打开计算器", midText, longText}, RoleClassification)
	if err != nil {
		t.Fatalf("mixed EmbedBatchWithRole: %v", err)
	}
	if c := cosineF32(single, batch[0]); c < 0.9999 {
		t.Fatalf("short text CPU-routed in both paths diverged: single vs batch cos=%.6f", c)
	}
	if midText != "" {
		ms, err := q.EmbedWithRole(midText, RoleClassification)
		if err != nil {
			t.Fatal(err)
		}
		if c := cosineF32(ms, batch[1]); c < 0.999 {
			t.Fatalf("mid text single vs batch diverged beyond 0.999: cos=%.6f", c)
		}
	}
	lSingle, err := q.EmbedWithRole(longText, RoleClassification)
	if err != nil {
		t.Fatal(err)
	}
	if c := cosineF32(lSingle, batch[2]); c < 0.9999 {
		t.Fatalf("long text single vs batch diverged: cos=%.6f", c)
	}
}

func TestPlanCPUBatchItemsPacksShortGroupsAndKeepsLongSingles(t *testing.T) {
	q := &Qwen3Embedder{q8p: true}
	// Synthetic token ids (planCPUBatchItems only reads lengths via matchPrefix).
	var ids [][]int
	wantSingles := 0
	// 40 short items of 8 computed rows -> packed groups of many segments.
	for i := 0; i < 40; i++ {
		ids = append(ids, make([]int, 8))
	}
	// 5 long items of 40 computed rows (> qwen3PackedMaxSeg=16) -> singles.
	for i := 0; i < 5; i++ {
		ids = append(ids, make([]int, 40))
		wantSingles++
	}
	// Coprime stride (gcd(11,45)=1) is an exact permutation of 0..44 that mixes
	// short and long items so the planner regroups non-adjacent indices.
	idxs := make([]int, len(ids))
	for i := range idxs {
		idxs[i] = (i * 11) % len(ids)
	}

	groups, singles := q.planCPUBatchItems(ids, idxs)
	if len(singles) != wantSingles {
		t.Fatalf("singles = %d, want %d", len(singles), wantSingles)
	}
	if len(groups) == 0 {
		t.Fatal("expected packed groups for short items")
	}
	seen := make(map[int]int)
	for gi, g := range groups {
		if len(g.segs) < 2 || len(g.idxs) != len(g.segs) {
			t.Fatalf("group %d has %d segments / %d idxs, want >=2 and equal", gi, len(g.segs), len(g.idxs))
		}
		if g.rows != sumSegRows(g.segs) || g.rows > qwen3PackedMaxRows || g.sumLen > 512 {
			t.Fatalf("group %d budget exceeded: rows=%d sumLen=%d", gi, g.rows, g.sumLen)
		}
		acc := 0
		for si, seg := range g.segs {
			if seg.row0 != acc {
				t.Fatalf("group %d seg %d row0=%d, want %d", gi, si, seg.row0, acc)
			}
			acc += seg.seq
			if seg.seq > qwen3PackedMaxSeg {
				t.Fatalf("packed segment seq=%d exceeds %d", seg.seq, qwen3PackedMaxSeg)
			}
		}
		for _, idx := range g.idxs {
			seen[idx]++
		}
	}
	for _, idx := range singles {
		seen[idx]++
		if len(ids[idx]) <= qwen3PackedMaxSeg {
			t.Fatalf("short item %d (%d tokens) landed in singles", idx, len(ids[idx]))
		}
	}
	if len(seen) != len(ids) {
		t.Fatalf("planned %d distinct items, want %d", len(seen), len(ids))
	}
	for idx, n := range seen {
		if n != 1 {
			t.Fatalf("item %d planned %d times", idx, n)
		}
	}

	qFloat := &Qwen3Embedder{q8p: false}
	fg, fs := qFloat.planCPUBatchItems(ids, []int{0, 1, 2, 42})
	if len(fg) != 0 || len(fs) != 4 {
		t.Fatalf("non-Q8P planner must route all to singles, got groups=%d singles=%d", len(fg), len(fs))
	}
}

func sumSegRows(segs []packedSegment) int {
	n := 0
	for _, s := range segs {
		n += s.seq
	}
	return n
}

func TestComputeCPUBatchItemsMatchesSingleEmbed(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN", "0") // CPU-only load, fast and GPU-independent
	path := vkTestModel(t)
	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()

	texts := []string{
		"北京天气", "查询服务器", "hello", "打开计算器", "发送邮件", "今天日程", "整理报告", "查一下航班",
		"设置提醒", "保存文件", "播放音乐", "关闭窗口", "截图保存", "搜索文档", "翻译这段", "汇总表格",
		strings.Repeat("请详细核对服务器最近一小时的运行状态与配置变更记录。", 6),
		strings.Repeat("Review the deployment pipeline configuration and verify the rollback plan. ", 5),
		"单独一条落在singles", // interleave more long items so both tracks get multiple items
		strings.Repeat("请把这份报告的关键数据整理成表格并核对总数是否一致。", 8),
	}
	ids := make([][]int, len(texts))
	for i, s := range texts {
		ids[i] = q.Tokenize(s)
	}
	idxs := []int{18, 0, 17, 1, 2, 16, 3, 19, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	groups, singles := q.planCPUBatchItems(ids, idxs)
	t.Logf("planned %d packed groups and %d singles", len(groups), len(singles))
	if len(groups) == 0 || len(singles) == 0 {
		t.Fatalf("test expects both packed groups and singles, got %d / %d", len(groups), len(singles))
	}

	res := make([][]float32, len(texts))
	errs := q.computeCPUBatchItems(ids, idxs, res)
	minCos := 1.0
	for _, idx := range idxs {
		if errs[idx] != nil {
			t.Fatalf("item %d err: %v", idx, errs[idx])
		}
		ref, err := q.Embed(texts[idx])
		if err != nil {
			t.Fatalf("ref %d: %v", idx, err)
		}
		c := cosineF32(res[idx], ref)
		if c < minCos {
			minCos = c
		}
		if c < 0.99999 {
			t.Errorf("item %d cos(packed/pooled CPU batch, single Embed) = %.7f, want >= 0.99999", idx, c)
		}
	}
	t.Logf("min cos across %d items = %.8f", len(idxs), minCos)
}

func TestRunVulkanTeardownIsAsyncAndNonBlocking(t *testing.T) {
	prevRun, prevShutdown := vkTeardownRunFn, vkShutdownRunFn
	var captured func()
	shutdownCalls := 0
	vkTeardownRunFn = func(f func()) { captured = f } // do not run yet
	vkShutdownRunFn = func(g *qwen3VKGPU) { shutdownCalls++ }
	t.Cleanup(func() { vkTeardownRunFn, vkShutdownRunFn = prevRun, prevShutdown })

	q := &Qwen3Embedder{}
	q.hp.Dim = 4
	vg := &qwen3VKGPU{capRows: 32, maxPos: 32}
	q.vkGPU.Store(vg)

	// Caller must return CPU fallback immediately without running shutdown.
	if ok := q.runVulkan("slow device", vg, func() error { return &vkTestErr{msg: "timeout"} }); ok {
		t.Fatal("runVulkan must return false on error")
	}
	if shutdownCalls != 0 || captured == nil {
		t.Fatalf("caller blocked on synchronous teardown or did not schedule async: calls=%d captured=%v", shutdownCalls, captured != nil)
	}
	if q.vkGPU.Load() != nil || !strings.Contains(q.GPUReason(), "timeout") {
		t.Fatal("backend must already be detached and reason recorded before async teardown runs")
	}

	// Teardown panic inside the scheduled closure must be recovered, never crash.
	vkShutdownRunFn = func(g *qwen3VKGPU) { panic("driver teardown crash") }
	captured() // returns normally if panic recovered
	calls := 0
	vkShutdownRunFn = func(g *qwen3VKGPU) { calls++ }
	captured()
	if calls != 1 {
		t.Fatalf("teardown body ran %d times after recovered panic, want 1", calls)
	}
}

func TestVulkanModelKeyIncludesKernelAndShapeConfig(t *testing.T) {
	q := &Qwen3Embedder{}
	q.hp.Dim, q.hp.HeadDim = 1024, 128
	base := vulkanModelKey(q)

	oldSeq := qwen3VKMaxSeqTokens
	qwen3VKMaxSeqTokens = oldSeq + 16
	t.Cleanup(func() { qwen3VKMaxSeqTokens = oldSeq })
	if got := vulkanModelKey(q); got == base {
		t.Fatal("changing qwen3VKMaxSeqTokens must change model key")
	}
	qwen3VKMaxSeqTokens = oldSeq

	oldMask := qwen3VKSinglePassMask
	qwen3VKSinglePassMask = oldMask ^ 1
	t.Cleanup(func() { qwen3VKSinglePassMask = oldMask })
	if got := vulkanModelKey(q); got == base {
		t.Fatal("changing qwen3VKSinglePassMask must change model key")
	}
	qwen3VKSinglePassMask = oldMask

	t.Setenv("MACLAW_VK_INT8_DOT", "0")
	kOff := vulkanModelKey(q)
	t.Setenv("MACLAW_VK_INT8_DOT", "1")
	if got := vulkanModelKey(q); got == kOff {
		t.Fatal("changing MACLAW_VK_INT8_DOT must change model key")
	}
}

func TestVKSpeedProfilePointFailurePinsBandToCPUInsteadOfRejectingGPU(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.5")
	prev := vkProbeLengthPointFn
	t.Cleanup(func() { vkProbeLengthPointFn = prev })
	vkProbeLengthPointFn = func(q *Qwen3Embedder, g *qwen3VKGPU, target int) (int, float64, float64, error) {
		switch target {
		case 16:
			return 16, 0.9, 0.9999, nil
		case 64:
			return 64, 1.2, 0.9998, nil
		default: // 160 point: simulate transient forward timeout
			return target, 0, 0, &vkTestErr{msg: "simulated submit timeout"}
		}
	}

	q := &Qwen3Embedder{}
	prof, _, err := q.buildVKSpeedProfile(nil, 16, 16, 0.3, 0.9999)
	if err != nil || prof == nil {
		t.Fatalf("handled extra-point failure must not error or drop profile: prof=%v err=%v", prof != nil, err)
	}
	if !prof.anyPassingBucket() {
		t.Fatal("16/64-token buckets passed; Vulkan must still be adopted")
	}
	if prof.buckets[len(prof.buckets)-1].ratio >= 0 {
		t.Fatalf("failed 160-token point must become a negative-ratio CPU sentinel, got %+v", prof.buckets[len(prof.buckets)-1])
	}
	if !prof.seqOK(16) || !prof.seqOK(64) {
		t.Fatal("healthy 16/64-token bands must still route to GPU")
	}
	if prof.seqOK(165) {
		t.Fatal("failed 160-token band must route to CPU")
	}
	if !strings.Contains(prof.describe(), "CPU fallback") {
		t.Fatalf("describe() should label sentinel band as CPU fallback, got %q", prof.describe())
	}

	// Even with MIN_RATIO=0 the negative-ratio sentinel must never pass.
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0")
	qZero := &Qwen3Embedder{}
	profZero, _, err := qZero.buildVKSpeedProfile(nil, 16, 16, 0.3, 0.9999)
	if err != nil {
		t.Fatal(err)
	}
	if profZero.seqOK(165) {
		t.Fatal("negative-ratio sentinel must block GPU even at MIN_RATIO=0")
	}
}

func TestVKSpeedProfileDedupesClampedTargetsAndHandlesTinyCap(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.5")
	prev := vkProbeLengthPointFn
	t.Cleanup(func() { vkProbeLengthPointFn = prev })
	calls := []int{}
	vkProbeLengthPointFn = func(q *Qwen3Embedder, g *qwen3VKGPU, target int) (int, float64, float64, error) {
		calls = append(calls, target)
		return target, 1.5, 0.9999, nil
	}

	oldSeq := qwen3VKMaxSeqTokens
	t.Cleanup(func() { qwen3VKMaxSeqTokens = oldSeq })

	// Cap 20 clamps targets to 16, 20, 20 -> deduped to exactly [16, 20].
	qwen3VKMaxSeqTokens = 20
	_, _, err := (&Qwen3Embedder{}).buildVKSpeedProfile(nil, 16, 16, 0.3, 0.9999)
	if err != nil || len(calls) != 2 || calls[0] != 16 || calls[1] != 20 {
		t.Fatalf("expected 2 deduped probes [16 20], got %v (err=%v)", calls, err)
	}

	// Tiny cap 2 skips every n>=4 target -> falls back to short probe point, 0 extra probes.
	qwen3VKMaxSeqTokens = 2
	calls = nil
	prof, _, err := (&Qwen3Embedder{}).buildVKSpeedProfile(nil, 10, 8, 0.4, 0.9999)
	if err != nil || len(calls) != 0 {
		t.Fatalf("tiny cap must not call extra points, calls=%v err=%v", calls, err)
	}
	if len(prof.buckets) != 1 || prof.buckets[0].ratio != 0.4 {
		t.Fatalf("tiny cap must fall back to the short-probe point, got %+v", prof.buckets)
	}
}

type lazyVKFake struct {
	mu      sync.Mutex
	info    AccelInfo
	applied []bool
	closed  atomic.Int32
}

func (f *lazyVKFake) Embed(text string) ([]float32, error)           { return []float32{1, 2}, nil }
func (f *lazyVKFake) EmbedBatch(texts []string) ([][]float32, error) { return [][]float32{{1, 2}}, nil }
func (f *lazyVKFake) Dim() int                                       { return 2 }
func (f *lazyVKFake) Close()                                         { f.closed.Add(1) }
func (f *lazyVKFake) Accel() AccelInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info
}
func (f *lazyVKFake) ApplyAccel(enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, enabled)
	if enabled {
		f.info.Backend = BackendVulkan
	} else {
		f.info.Backend = BackendCPUSIMD
	}
}

func TestLazyEmbedderAccelKeepsGPUAcrossIdleUnload(t *testing.T) {
	t.Setenv("MACLAW_EMBED_ACCEL", "")
	SetHWAccelPreferred(true)
	defer SetHWAccelPreferred(true)
	inner := &lazyVKFake{info: AccelInfo{
		Backend: BackendVulkan, Device: "fake-780m", GPUAvailable: true, Reason: "qwen3 runs on the Vulkan GPU",
	}}
	l := NewLazyEmbedder(LazyEmbedderConfig{
		Name: "test-lazy-vk",
		Load: func() (Embedder, error) {
			inner.ApplyAccel(HWAccelPreferred())
			return inner, nil
		},
		UnloadDelay: time.Hour,
	})
	defer l.Close()

	if _, err := l.Warm(); err != nil {
		t.Fatalf("Warm: %v", err)
	}
	l.Unload()
	waitForLazy(t, 2*time.Second, func() bool { return !l.Loaded() }, "lazy unload")

	offload := l.Accel()
	if offload.Backend != BackendVulkan || !offload.GPUAvailable {
		t.Fatalf("unloaded Accel() = %+v, want last-known Vulkan pin with GPUAvailable", offload)
	}

	l.ApplyAccel(false)
	off := l.Accel()
	if off.Backend != BackendCPUSIMD || !off.GPUAvailable {
		t.Fatalf("ApplyAccel(false) while unloaded gave %+v, want cpu-simd backend with GPUAvailable still true", off)
	}
}
