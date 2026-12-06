package asr

import "testing"

func TestBackendLabelNamesThePath(t *testing.T) {
	cases := []struct {
		name string
		npu  bool
		gpu  bool
		isa  string
		want string
	}{
		{"npu wins over everything", true, true, "i8mm", "npu"},
		{"metal when there is no npu", false, true, "i8mm", "metal"},
		{"cpu i8mm", false, false, "i8mm", "cpu-i8mm"},
		{"cpu sdot", false, false, "sdot", "cpu-sdot"},
		{"cpu avx2", false, false, "avx2", "cpu-avx2"},
		{"cpu without an isa kernel", false, false, "off", "cpu"},
		{"cpu with an empty isa", false, false, "", "cpu"},
	}
	for _, c := range cases {
		if got := backendLabel(c.npu, c.gpu, c.isa); got != c.want {
			t.Fatalf("%s: backendLabel = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestManagerBackendLabelWithoutALoadedModel(t *testing.T) {
	// A manager that never ran: Peek must not load the model, so the
	// answer is empty rather than a guess.
	mgr := NewManager("does-not-exist.gguf")
	if got := mgr.BackendLabel(); got != "" {
		t.Fatalf("BackendLabel without a loaded model = %q, want empty", got)
	}
}
