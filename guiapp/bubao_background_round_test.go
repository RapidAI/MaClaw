package guiapp

import (
	"context"
	"encoding/json"
	"testing"
)

// 布宝在后台给任务起一轮：用户正在工作台里说话，这轮不该把用户拽到任务页。
// 来源标记沿 request context 走到 MCP 任务方法，再落到 mcp-host-message 和
// foreground-round-started 两个事件上。
func TestBubaoMCPOriginRidesTheContext(t *testing.T) {
	marked := mcpCallOptsFrom(mcpContextWithBubao(context.Background()))
	if !marked.FromBubao {
		t.Fatalf("bubao marker not set: %+v", marked)
	}
	// 已有的调用选项不能因为打标丢掉（例如 MCP 调用带的 dry_run）。
	carried := mcpCallOptsFrom(mcpContextWithBubao(mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true})))
	if !carried.FromBubao || !carried.DryRun {
		t.Fatalf("bubao marker lost the existing options: %+v", carried)
	}
	if mcpCallOptsFrom(context.Background()).FromBubao {
		t.Fatal("an unmarked context must not be a bubao round")
	}
}

// captureMCPMirrorEvents runs one MCP user mirror and returns the event
// payloads it emitted, keyed by event name.
func captureMCPMirrorEvents(t *testing.T, background bool) map[string]map[string]any {
	t.Helper()
	app := &App{ctx: context.Background()}
	events := map[string]map[string]any{}
	app.testEmit = func(name string, data ...interface{}) {
		if len(data) == 0 {
			return
		}
		raw, ok := data[0].(string)
		if !ok {
			return
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return
		}
		events[name] = payload
	}
	app.mirrorMCPUser(
		"查询北京天气，生成pdf",
		"mcp-background-origin",
		"desktop-user:C:/tasks/new",
		"C:/tasks/new",
		"天气",
		"chat",
		background,
	)
	return events
}

// 后台轮次的镜像事件必须带上 background：面板据此不打开/激活任务页，
// 聊天面板据此把这一轮留在屏幕外，等用户自己打开那个任务时再接管。
func TestBubaoRoundMirrorCarriesBackground(t *testing.T) {
	events := captureMCPMirrorEvents(t, true)
	if events["mcp-host-message"]["background"] != true {
		t.Fatalf("mcp-host-message must tell the panel not to open a tab: %+v", events["mcp-host-message"])
	}
	if events["ai-assistant-foreground-round-started"]["background"] != true {
		t.Fatalf("the round must stay off the visible transcript: %+v", events["ai-assistant-foreground-round-started"])
	}
}

// 外部 MCP 客户端起的轮次仍然要打开任务页：background 只属于布宝的后台轮次。
func TestExternalMCPRoundKeepsOpeningItsTab(t *testing.T) {
	events := captureMCPMirrorEvents(t, false)
	for _, name := range []string{"mcp-host-message", "ai-assistant-foreground-round-started"} {
		if _, marked := events[name]["background"]; marked {
			t.Fatalf("%s must not be marked background for an external round: %+v", name, events[name])
		}
	}
}
