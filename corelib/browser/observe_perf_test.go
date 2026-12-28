package browser

import (
	"strings"
	"testing"
)

func TestObserveScriptCachesShadowRootsAndCapsHeavyPages(t *testing.T) {
	for name, script := range map[string]string{
		"observe": browserObserveScript,
		"probe":   browserProbeScript,
	} {
		for _, needle := range []string{
			"stripInvisible",
			"queryRootsOf",
			"__maclawRootsCache",
			"isGridRole",
			"isPrimaryControl",
			"heavyMaxRefs",
			"heavyMaxCells",
		} {
			if !strings.Contains(script, needle) {
				t.Fatalf("%s script missing %q", name, needle)
			}
		}
	}
}
