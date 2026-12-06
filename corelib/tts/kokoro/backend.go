// corelib/tts/kokoro/backend.go — what the voice model actually runs on.
//
// The app shows this next to the engine name: the acceleration work is
// only worth doing if the answer changes between phones, and the answer
// lives in the model that ran.
package kokoro

import "runtime"

// BackendLabel names the path the model actually runs on.
//
// "npu" when the PL-BERT text encoder sits on an NNAPI accelerator,
// otherwise the CPU path: "neon" (arm64), "avx2" (amd64) or "scalar".
// The Metal path of the desktop is not covered yet — the mobile app has no
// Metal build.
func (m *Model) BackendLabel() string {
	if m == nil {
		return ""
	}
	if v, ok := m.backend.Load().(string); ok && v != "" {
		return v
	}
	return cpuBackendLabel(useKokoroSIMD(), runtime.GOARCH)
}

// cpuBackendLabel names the CPU path.
func cpuBackendLabel(simd bool, arch string) string {
	if !simd {
		return "scalar"
	}
	if arch == "arm64" {
		return "neon"
	}
	return "avx2"
}
