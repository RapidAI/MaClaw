// corelib/asr/backend.go — what the loaded ASR model actually runs on.
//
// The phone shows this next to "on-device recognition": the acceleration
// work is only worth doing if the answer changes between phones, and the
// answer lives in the model that ran, not in a guess made on the Dart side.
// The label is read from the loaded model, so it costs nothing when nothing
// is loaded — and nothing is loaded until the first transcription.
package asr

import "github.com/RapidAI/CodeClaw/corelib/embedding/tensor"

// BackendLabel reports the accelerator the loaded model uses.
//
// Empty when no model is in memory: the answer would be a guess, and a
// guess on a diagnostics screen is worse than no answer at all.
func (mgr *Manager) BackendLabel() string {
	if mgr == nil {
		return ""
	}
	model, ok := mgr.mm.Peek()
	if !ok {
		return ""
	}
	return modelBackendLabel(model)
}

// NPUState reports where the accelerator compile of the loaded model is:
// "compiling", "ready" or "failed".
//
// Empty when no model is in memory: the answer would be a guess, and a
// guess on a diagnostics screen is worse than no answer at all.
func (mgr *Manager) NPUState() string {
	if mgr == nil {
		return ""
	}
	model, ok := mgr.mm.Peek()
	if !ok {
		return ""
	}
	return modelNPUState(model)
}

// modelNPUState names the state of the accelerator compile of one model.
func modelNPUState(model ASRModel) string {
	sv, ok := model.(*SenseVoiceModel)
	if !ok {
		// Another architecture (Moonshine) runs on the CPU path.
		return ""
	}
	// The accelerator fields are guarded by the model mutex: the compile
	// installs the graph from another thread.
	sv.mu.Lock()
	defer sv.mu.Unlock()
	return sv.NPUState()
}

// modelBackendLabel names the path the model takes.
func modelBackendLabel(model ASRModel) string {
	sv, ok := model.(*SenseVoiceModel)
	if !ok {
		// Another architecture (Moonshine) runs on the CPU path.
		return backendLabel(false, false, tensor.Q8PISAName())
	}
	// The accelerator fields are guarded by the model mutex: a runtime
	// failure can drop the GPU encoder while a transcription reads it.
	sv.mu.Lock()
	npuActive, _ := sv.NPUBackend()
	gpuActive, _ := sv.GPUBackend()
	sv.mu.Unlock()
	return backendLabel(npuActive, gpuActive, tensor.Q8PISAName())
}

// backendLabel names the path: an accelerator wins over the CPU ISA.
func backendLabel(npuActive, gpuActive bool, isa string) string {
	switch {
	case npuActive:
		return "npu"
	case gpuActive:
		return "metal"
	case isa == "" || isa == "off":
		return "cpu"
	default:
		return "cpu-" + isa
	}
}
