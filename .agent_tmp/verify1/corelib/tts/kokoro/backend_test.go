package kokoro

import "testing"

func TestCPUBackendLabel(t *testing.T) {
	cases := []struct {
		simd bool
		arch string
		want string
	}{
		{true, "arm64", "neon"},
		{true, "amd64", "avx2"},
		{false, "arm64", "scalar"},
		{false, "amd64", "scalar"},
	}
	for _, c := range cases {
		if got := cpuBackendLabel(c.simd, c.arch); got != c.want {
			t.Fatalf("cpuBackendLabel(simd=%v, %s) = %q, want %q", c.simd, c.arch, got, c.want)
		}
	}
}

func TestBackendLabelPrefersTheAccelerator(t *testing.T) {
	m := &Model{}
	// Nothing known yet: the CPU path answers.
	if got := m.BackendLabel(); got == "" {
		t.Fatalf("BackendLabel without an accelerator must still name the CPU path")
	}
	// The accelerator wins.
	m.backend.Store("npu")
	if got := m.BackendLabel(); got != "npu" {
		t.Fatalf("BackendLabel = %q, want npu", got)
	}
	// The accelerator went away: the label must not outlive it.
	m.backend.Store("")
	if got := m.BackendLabel(); got == "npu" {
		t.Fatalf("BackendLabel after the accelerator went away = %q, want the CPU path", got)
	}
}

func TestBackendLabelOfANilModel(t *testing.T) {
	var m *Model
	if got := m.BackendLabel(); got != "" {
		t.Fatalf("BackendLabel of a nil model = %q, want empty", got)
	}
}
