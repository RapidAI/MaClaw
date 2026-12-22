package embedding

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncLogBuf) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func captureEmbedLogs(t *testing.T) *syncLogBuf {
	t.Helper()
	b := &syncLogBuf{}
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(b)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })
	return b
}

func TestEmbedAccelLogNilBeforeInitAndModes(t *testing.T) {
	b := captureEmbedLogs(t)
	t.Setenv(EmbedAccelLogEnv, "")
	t.Setenv(EmbedAccelLogSecEnv, "0") // summaries off; first-inference line still on

	q := &Qwen3Embedder{} // embedLog nil (initBackends not finished)
	defer q.stopEmbedAccelLog()
	q.noteEmbedAccelGPU(1, "VULKAN-GPU")
	q.noteEmbedAccelCPUSingle(8)
	if got := b.String(); got != "" {
		t.Fatalf("nil state during initBackends must be silent, got %q", got)
	}

	q.embedLog.Store(newEmbedAccelLogState())
	q.noteEmbedAccelGPU(2, "VULKAN-GPU")
	if got := b.String(); !strings.Contains(got, "first inference on GPU backend=VULKAN-GPU") {
		t.Fatalf("first GPU inference log missing, got %q", got)
	}
	b.reset()
	q.noteEmbedAccelGPU(1, "VULKAN-GPU")
	if got := b.String(); got != "" {
		t.Fatalf("with summaries off and first already logged, calls must be silent, got %q", got)
	}

	t.Setenv(EmbedAccelLogEnv, "1") // verbose read at state creation
	q.embedLog.Store(newEmbedAccelLogState())
	b.reset()
	q.noteEmbedAccelGPU(1, "VULKAN-GPU")
	q.noteEmbedAccelCPUSingle(8)
	if got := b.String(); strings.Count(got, "call backend=") != 2 {
		t.Fatalf("verbose mode should log each of the 2 calls, got %q", got)
	}

	t.Setenv(EmbedAccelLogEnv, "0")
	q.embedLog.Store(newEmbedAccelLogState())
	b.reset()
	q.noteEmbedAccelGPU(1, "VULKAN-GPU")
	q.noteEmbedAccelCPUSingle(8)
	if got := b.String(); got != "" {
		t.Fatalf("off mode must be silent, got %q", got)
	}
}

func TestEmbedAccelLogHotPathZeroAllocAndNeverTouchesMutex(t *testing.T) {
	captureEmbedLogs(t)
	t.Setenv(EmbedAccelLogEnv, "")
	t.Setenv(EmbedAccelLogSecEnv, "30") // normal 30s window

	q := &Qwen3Embedder{}
	st := newEmbedAccelLogState()
	q.embedLog.Store(st)
	t.Cleanup(func() { st.stop() })
	q.noteEmbedAccelGPU(1, "VULKAN-GPU") // consume first log before measuring

	allocs := testing.AllocsPerRun(1000, func() {
		q.noteEmbedAccelGPU(1, "VULKAN-GPU")
		q.noteEmbedAccelCPUSingle(10)
	})
	if allocs != 0 {
		t.Fatalf("default hot path allocated %.2f objects per call, want 0", allocs)
	}

	// Hot path must not touch sumMu at all.
	st.sumMu.Lock()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			q.noteEmbedAccelGPU(1, "VULKAN-GPU")
			q.noteEmbedAccelCPUSingle(10)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		st.sumMu.Unlock()
		t.Fatal("hot path touched or blocked on summary mutex")
	}
	st.sumMu.Unlock()
}

func TestEmbedAccelLogTickerSummarizesLowTrafficAndStopsCleanly(t *testing.T) {
	b := captureEmbedLogs(t)
	t.Setenv(EmbedAccelLogEnv, "")
	t.Setenv(EmbedAccelLogSecEnv, "0.05") // 50ms ticker

	q := &Qwen3Embedder{}
	q.startEmbedAccelLog()
	st := q.embedLog.Load()
	if st == nil || st.doneCh == nil {
		t.Fatal("expected ticker started with doneCh")
	}

	// Only 2 forward calls total (well below any count threshold) — must still
	// be summarized once the 50ms window elapses.
	q.noteEmbedAccelGPU(1, "VULKAN-GPU")
	q.noteEmbedAccelCPUSingle(8)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got := b.String()
		if strings.Contains(got, "[qwen3-embed] window ") && strings.Contains(got, "GPU seqs=1") && strings.Contains(got, "CPU seqs=1") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := b.String(); !strings.Contains(got, "[qwen3-embed] window ") {
		t.Fatalf("low-traffic window summary not emitted: %q", got)
	}

	q.stopEmbedAccelLog() // must stop ticker goroutine and detach state
	select {
	case <-st.doneCh:
	case <-time.After(1 * time.Second):
		t.Fatal("ticker goroutine did not exit after stopEmbedAccelLog")
	}

	b.reset()
	q.noteEmbedAccelGPU(1, "VULKAN-GPU") // detached -> no log
	time.Sleep(80 * time.Millisecond)
	if got := b.String(); got != "" {
		t.Fatalf("after stop, calls or ticker must not log: %q", got)
	}
}

func TestEmbedAccelLogIdleWindowSkippedAndReinitStopsOldTicker(t *testing.T) {
	b := captureEmbedLogs(t)
	t.Setenv(EmbedAccelLogEnv, "")
	t.Setenv(EmbedAccelLogSecEnv, "0.04") // 40ms

	q := &Qwen3Embedder{}
	q.startEmbedAccelLog()
	old := q.embedLog.Load()
	// Emit one sequence in first window, then leave subsequent windows idle.
	q.noteEmbedAccelGPU(1, "VULKAN-GPU")

	time.Sleep(160 * time.Millisecond) // ~4 windows, only 1 has traffic
	beforeIdle := strings.Count(b.String(), "[qwen3-embed] window ")
	if beforeIdle != 1 {
		t.Fatalf("expected exactly 1 summary for 1 active window, got %d (logs=%q)", beforeIdle, b.String())
	}

	// Re-init (ApplyAccel path) must stop the old ticker and replace it with a new one.
	q.startEmbedAccelLog()
	if old == q.embedLog.Load() {
		t.Fatal("re-init must install a fresh log state")
	}
	select {
	case <-old.doneCh:
	case <-time.After(1 * time.Second):
		t.Fatal("old ticker goroutine still running after re-init")
	}
	q.stopEmbedAccelLog()
}

func TestEmbedAccelLogRealModelSkipsProbeLogsFirstInference(t *testing.T) {
	path := vkTestModel(t)
	b := captureEmbedLogs(t)
	t.Setenv(EmbedAccelLogEnv, "")
	t.Setenv(EmbedAccelLogSecEnv, "0")

	q, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q.Close()

	if got := b.String(); strings.Contains(got, "[qwen3-embed]") {
		t.Fatalf("startup probe/self-check must not emit [qwen3-embed] logs, got:\n%s", got)
	}

	b.reset()
	if _, err := q.Embed("查询 api2 服务器状态"); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	got := b.String()
	if !strings.Contains(got, "[qwen3-embed] first inference on ") {
		t.Fatalf("first real inference did not log its backend: %q", got)
	}
	t.Logf("first-inference log line: %s", strings.TrimSpace(got))
}

func TestEmbedAccelFirstCPUDetailMatchesReasonClass(t *testing.T) {
	b := captureEmbedLogs(t)
	t.Setenv(EmbedAccelLogEnv, "")
	t.Setenv(EmbedAccelLogSecEnv, "0")

	q := &Qwen3Embedder{}
	q.vkGPU.Store(&qwen3VKGPU{}) // non-nil: GPU backend present
	defer q.stopEmbedAccelLog()
	q.embedLog.Store(newEmbedAccelLogState())

	q.noteEmbedAccelCPUSingle(qwen3VKMaxSeqTokens + 10)
	got := b.String()
	if !strings.Contains(got, "reason=over-token-cap") || !strings.Contains(got, "over GPU token/arena cap") {
		t.Fatalf("over-cap CPU log should name the cap: %q", got)
	}
	if strings.Contains(got, "speed floor") || strings.Contains(got, "MIN_RATIO") {
		t.Fatalf("over-cap CPU detail must not blame speed floor: %q", got)
	}

	// GPU active + default vkSeqOnGPU (true) -> CPU chosen for host-side reason (cpuWhyOther).
	b.reset()
	q.embedLog.Store(newEmbedAccelLogState())
	q.noteEmbedAccelCPUSingle(10)
	got = b.String()
	if !strings.Contains(got, "reason=cpu-route") || !strings.Contains(got, "host CPU route selected") {
		t.Fatalf("host-routed CPU detail mismatch: %q", got)
	}
	if strings.Contains(got, "below measured GPU speed floor") {
		t.Fatalf("host-routed CPU detail must not blame speed floor: %q", got)
	}
}

func TestEmbedAccelFirstCPUDetailMetalActiveNotInactive(t *testing.T) {
	b := captureEmbedLogs(t)
	t.Setenv(EmbedAccelLogEnv, "")
	t.Setenv(EmbedAccelLogSecEnv, "0")

	q := &Qwen3Embedder{}
	q.gpu.Store(&qwen3GPU{}) // Metal accelerator active, Vulkan nil -> cpuWhyOther
	defer q.stopEmbedAccelLog()
	q.embedLog.Store(newEmbedAccelLogState())

	q.noteEmbedAccelCPUSingle(10)
	got := b.String()
	if !strings.Contains(got, "reason=cpu-route") || strings.Contains(got, "GPU backend inactive") {
		t.Fatalf("Metal-active CPU route detail should not claim accelerator inactive: %q", got)
	}
}
