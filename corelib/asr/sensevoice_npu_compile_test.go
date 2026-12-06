package asr

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/npu/nnapi"
)

// The accelerator compile, off the load path.
//
// The first compile of the SAN-M graph takes a minute on some phones. The
// person is waiting for the recognition to work, so the CPU path goes
// first and the accelerator takes over when its graph is ready.

// A fake accelerator: a machine without one still has to prove the
// bookkeeping — the state, the release, the close.
type fakeNPU struct {
	device   string
	released bool
}

func (f *fakeNPU) Run(ins []nnapi.ExecIn) ([]nnapi.ExecOut, error) {
	return nil, nil
}

func (f *fakeNPU) Release() { f.released = true }

func (f *fakeNPU) Device() string { return f.device }

// npuTestSeams points the accelerator seams at a fake and restores them
// when the test ends.
func npuTestSeams(
	t *testing.T,
	compile func(*nnapi.Builder, string, [32]byte) (npuSession, error),
) {
	t.Helper()
	oldPlatform, oldAvailable, oldReason := npuPlatformOK, npuAvailable, npuUnavailableReason
	oldCompile, oldCheck := npuCompileGraph, npuSelfCheck
	npuPlatformOK = func() bool { return true }
	npuAvailable = func() bool { return true }
	npuUnavailableReason = func() string { return "" }
	npuCompileGraph = compile
	npuSelfCheck = func(m *SenseVoiceModel, sess npuSession) error { return nil }
	t.Cleanup(func() {
		npuPlatformOK, npuAvailable, npuUnavailableReason = oldPlatform, oldAvailable, oldReason
		npuCompileGraph, npuSelfCheck = oldCompile, oldCheck
	})
}

// tinyNPUModel is a model small enough to build a graph from.
func tinyNPUModel() *SenseVoiceModel {
	const (
		hidden = 16
		heads  = 4
		ff     = 24
		kernel = 3
		feats  = 12
		vocab  = 8
	)
	m := &SenseVoiceModel{hp: SenseVoiceHParams{
		HiddenSize:  hidden,
		NumHeads:    heads,
		LinearUnits: ff,
		FSMNKernel:  kernel,
		FeatsDim:    feats,
		VocabSize:   vocab,
	}}
	var seed uint32 = 7
	m.w.encoder0 = tinySANM(&seed, feats, hidden, ff, kernel, true)
	m.w.encoders = []svLayerWeights{tinySANM(&seed, hidden, hidden, ff, kernel, true)}
	m.w.afterNormW, m.w.afterNormB = fillGamma(hidden, &seed), fillUnit(hidden, &seed, 0.05)
	m.w.tpNormW, m.w.tpNormB = fillGamma(hidden, &seed), fillUnit(hidden, &seed, 0.05)
	m.w.ctcW = linearWeight{f32: fillUnit(vocab*hidden, &seed, 0.15), rows: vocab}
	m.w.ctcB = fillUnit(vocab, &seed, 0.05)
	return m
}

// npuStateOf reads the state the way the outside world does: under the
// model lock.
func npuStateOf(m *SenseVoiceModel) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.NPUState()
}

func npuBackendOf(m *SenseVoiceModel) (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.NPUBackend()
}

// waitForNPUState waits for the compile to reach a state.
func waitForNPUState(t *testing.T, m *SenseVoiceModel, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if npuStateOf(m) == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("state %q want %q", npuStateOf(m), want)
}

func TestSenseVoiceNPUCompileDoesNotBlockTheLoad(t *testing.T) {
	m := tinyNPUModel()
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	npuTestSeams(t, func(b *nnapi.Builder, cacheDir string, token [32]byte) (npuSession, error) {
		once.Do(func() { close(started) })
		<-release
		return &fakeNPU{device: "htp"}, nil
	})

	m.initNPU()

	// The load is not waiting for the compile: the person can speak now.
	if state := npuStateOf(m); state != npuStateCompiling {
		t.Fatalf("state %q want %q", state, npuStateCompiling)
	}
	// And the CPU path is the one that runs meanwhile.
	if active, _ := npuBackendOf(m); active {
		t.Fatal("the accelerator is active before the compile finished")
	}

	<-started
	close(release)
	waitForNPUState(t, m, npuStateReady)

	active, device := npuBackendOf(m)
	if !active || device != "htp" {
		t.Fatalf("backend %v %q want an active htp", active, device)
	}
}

func TestSenseVoiceNPUFailedCompileKeepsTheCPUPath(t *testing.T) {
	m := tinyNPUModel()
	npuTestSeams(t, func(b *nnapi.Builder, cacheDir string, token [32]byte) (npuSession, error) {
		return nil, fmt.Errorf("compile rejected")
	})

	m.initNPU()
	waitForNPUState(t, m, npuStateFailed)

	active, reason := npuBackendOf(m)
	if active {
		t.Fatal("a failed compile still reports an accelerator")
	}
	if !strings.Contains(reason, "compile rejected") {
		t.Fatalf("reason %q does not name the failure", reason)
	}
}

func TestSenseVoiceNPUWithoutAcceleratorNeverCompiles(t *testing.T) {
	m := tinyNPUModel()
	compiled := false
	npuTestSeams(t, func(b *nnapi.Builder, cacheDir string, token [32]byte) (npuSession, error) {
		compiled = true
		return nil, nil
	})
	npuAvailable = func() bool { return false }
	npuUnavailableReason = func() string { return "no accelerator" }

	m.initNPU()

	if state := npuStateOf(m); state != npuStateFailed {
		t.Fatalf("state %q want %q", state, npuStateFailed)
	}
	if compiled {
		t.Fatal("a graph was compiled without an accelerator")
	}
}

func TestSenseVoiceNPUClosedDuringCompileReleasesTheGraph(t *testing.T) {
	m := tinyNPUModel()
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	var sess *fakeNPU
	npuTestSeams(t, func(b *nnapi.Builder, cacheDir string, token [32]byte) (npuSession, error) {
		once.Do(func() { close(started) })
		<-release
		sess = &fakeNPU{device: "htp"}
		return sess, nil
	})

	m.initNPU()
	<-started

	// Closing must not wait for the compile: the compile reads the
	// weights out of the mapped file, so the file stays mapped instead.
	closed := make(chan struct{})
	go func() {
		m.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close waited for the compile")
	}

	close(release)
	m.npuWG.Wait()

	if sess == nil || !sess.released {
		t.Fatal("the graph was not released after the model closed")
	}
	if active, _ := npuBackendOf(m); active {
		t.Fatal("a closed model installed the accelerator")
	}
}
