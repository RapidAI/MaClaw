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

	wrapped := wrapPageScript("return document.title;", "")
	if strings.Contains(wrapped, "cloneNode(true)") {
		t.Fatal("wrapPageScript must not deep-clone document.body on heavy SPA pages")
	}
	for _, needle := range []string{"createTreeWalker", "scriptRoots", "invalidateScriptRoots", "stripInvisible", "\\u200B-\\u200F"} {
		if !strings.Contains(wrapped, needle) {
			t.Fatalf("wrapPageScript missing %q", needle)
		}
	}
}
