package spec

import (
	"strings"
	"testing"
)

func TestMarkdownIsTheAuthoringSpec(t *testing.T) {
	body := string(Markdown)
	if !strings.HasPrefix(body, "# ") {
		t.Fatal("spec must start with a markdown heading")
	}
	for _, phrase := range []string{
		"plugin.yaml",
		"list_tools",
		"call_tool",
		"hook_event",
		"prompt.append",
		"tool.deny",
		"tool.rewrite_args",
		"tool.rewrite_result",
		"session.context",
		"coding.tools",
		"plugintest -dir <working_dir>",
		"{HubURL}/docs/maclaw_plugin",
		"开发期间禁止把插件安装或启用进正在运行的 MaClaw",
	} {
		if !strings.Contains(body, phrase) {
			t.Fatalf("spec missing %q", phrase)
		}
	}
	if strings.Contains(body, "go run ./corelib/plugin/sandbox/cmd/plugintest") {
		t.Fatal("spec must not tell the author to go run a repo path")
	}
	for _, secret := range []string{"API_KEY", "BEGIN PRIVATE", "password="} {
		if strings.Contains(body, secret) {
			t.Fatalf("spec contains %q", secret)
		}
	}
}
