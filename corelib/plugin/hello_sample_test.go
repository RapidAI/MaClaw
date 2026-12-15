package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelloSampleIsInstallTimeSidecarNotAHostImport(t *testing.T) {
	root := filepath.Join("..", "..")
	dir := filepath.Join(root, "examples", "plugins", "hello")
	manifest, err := ParseManifestFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Type != PluginTypeGoModule || manifest.Name != "hello" || manifest.GoModule == nil {
		t.Fatalf("manifest %+v", manifest)
	}
	if manifest.GoModule.Module != "example.com/hello" || manifest.GoModule.Entry != "." {
		t.Fatalf("module spec %+v", manifest.GoModule)
	}
	if len(manifest.Permissions) != 0 {
		t.Fatalf("hello declares advanced permissions: %v", manifest.Permissions)
	}
	if manifest.UI != nil && manifest.UI.Enabled {
		t.Fatal("hello must not declare a preview page")
	}
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	// A tool that regenerates the sample on Windows writes CRLF; the
	// assertions below match LF, so normalize first instead of going red on
	// line endings that git itself normalizes away.
	modText := strings.ReplaceAll(string(mod), "\r\n", "\n")
	if !strings.Contains(modText, "module example.com/hello\n") || !strings.Contains(modText, "github.com/RapidAI/maclaw-plugin-sdk") {
		t.Fatalf("go.mod %s", modText)
	}
	if strings.Contains(modText, "replace ") {
		t.Fatalf("plugin go.mod must not replace the SDK: %s", modText)
	}
	mainSrc, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	mainText := strings.ReplaceAll(string(mainSrc), "\r\n", "\n")
	if !strings.Contains(mainText, "github.com/RapidAI/maclaw-plugin-sdk/plugin") || !strings.Contains(mainText, `"echo"`) {
		t.Fatal("hello main must serve the echo tool through the SDK")
	}
	if strings.Contains(mainText, "github.com/RapidAI/CodeClaw") || strings.Contains(mainText, `import "C"`) {
		t.Fatal("hello must not import the host module or cgo")
	}
	hostMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(hostMod), "example.com/hello") {
		t.Fatal("the host module must not require the hello sample")
	}
	doc, err := os.ReadFile(filepath.Join(root, "docs", "maclaw-plugin-system-zh.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	for _, phrase := range []string{
		"EntryPointProvider",
		"go_module",
		"examples/plugins/hello",
		"plugin__hello__echo",
		"x:plugin:hello:echo",
		"coding.tools",
		"plugin.Open",
	} {
		if !strings.Contains(text, phrase) {
			t.Fatalf("system doc missing %q", phrase)
		}
	}
}
