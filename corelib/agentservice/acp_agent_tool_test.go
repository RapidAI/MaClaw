package agentservice

import (
	"testing"
	"time"
)

func TestACPAgentTimeoutDefaultsAndBounds(t *testing.T) {
	cases := []struct {
		name string
		args map[string]interface{}
		want time.Duration
	}{
		{name: "no argument uses default", args: nil, want: 1800 * time.Second},
		{name: "number argument", args: map[string]interface{}{"timeout": float64(300)}, want: 300 * time.Second},
		{name: "string argument", args: map[string]interface{}{"timeout": "300"}, want: 300 * time.Second},
		{name: "above ceiling is clamped", args: map[string]interface{}{"timeout": float64(99999)}, want: 3600 * time.Second},
		{name: "below floor is clamped", args: map[string]interface{}{"timeout": float64(1)}, want: 60 * time.Second},
		{name: "zero keeps default", args: map[string]interface{}{"timeout": float64(0)}, want: 1800 * time.Second},
		{name: "invalid string keeps default", args: map[string]interface{}{"timeout": "soon"}, want: 1800 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := acpAgentTimeout(tc.args); got != tc.want {
				t.Fatalf("acpAgentTimeout(%v) = %s, want %s", tc.args, got, tc.want)
			}
		})
	}
}

func TestACPAgentContextBoundsTheTurnAndToleratesNilParent(t *testing.T) {
	ctx, cancel := acpAgentContext(nil, map[string]interface{}{"timeout": float64(90)})
	defer cancel()
	if ctx == nil {
		t.Fatal("acpAgentContext returned a nil context")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("the delegated turn has no deadline")
	}
	remaining := time.Until(deadline)
	if remaining <= 0 || remaining > 90*time.Second {
		t.Fatalf("deadline in %s, want within 90s", remaining)
	}
}
