package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// The phone mirrors the desktop's panel, so the panel's own transcript is
// what the remote shows. That is the only source that holds the host's
// mirror rounds (〔MCP〕 / 〔ACP〕) as the person read them: the model-side
// memory keeps the wrapped prompt instead, and never the display row.
func TestRemoteControlTaskHistoryShowsThePanelMirrorRound(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Remote mirror round")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	owner := projectSessionOwnerID(saved.ProjectPath)
	// The model-side memory knows the turn, but only as the wrapped prompt.
	app.ensureConversationMemory().Save(owner, []agent.ConversationEntry{
		{Role: "user", Content: "[MCP task]\nworkspace: D:/work\n\nUser request:\n帮我查一下设备状态", HostTask: true},
		{Role: "assistant", Content: "设备正常。"},
	})
	// The panel shows the display row the host wrote.
	app.SaveProjectTabConversation("proj-remote-mirror", []interface{}{
		map[string]interface{}{
			"role":          "user",
			"content":       "〔MCP · base〕帮我查一下设备状态",
			"sessionKey":    owner,
			"hostInitiated": true,
			"timestamp":     2,
		},
		map[string]interface{}{
			"role":       "assistant",
			"content":    "设备正常。",
			"sessionKey": owner,
			"timestamp":  3,
		},
	})
	history := app.remoteControlTaskHistory(saved.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("history = %d rows, want 2: %+v", len(history), history)
	}
	if history[0].Role != "user" || history[0].Content != "〔MCP · base〕帮我查一下设备状态" {
		t.Fatalf("the mirror row did not reach the remote transcript: %+v", history[0])
	}
	if !history[0].HostInitiated {
		t.Fatalf("the mirror row lost its host mark: %+v", history[0])
	}
	if history[1].Role != "assistant" || history[1].Content != "设备正常。" {
		t.Fatalf("the reply did not reach the remote transcript: %+v", history[1])
	}
}

// Without a panel transcript the remote falls back to the model-side memory:
// that is what survives a restart, and it holds the rows the panel never
// stored.
func TestRemoteControlTaskHistoryFallsBackToTheModelMemory(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Remote memory fallback")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	owner := projectSessionOwnerID(saved.ProjectPath)
	app.ensureConversationMemory().Save(owner, []agent.ConversationEntry{
		{Role: "user", Content: "原来的请求"},
		{Role: "assistant", Content: "答复"},
	})
	history := app.remoteControlTaskHistory(saved.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("history = %d rows, want 2: %+v", len(history), history)
	}
	if history[0].Content != "原来的请求" || history[1].Content != "答复" {
		t.Fatalf("the memory rows did not reach the remote transcript: %+v", history)
	}
}

// The panel keeps a few host rows when it persists its transcript (a guide
// injection, a goal checklist, a /btw side query). The kind has to ride
// along: without it the remote reads those rows as requests the person typed.
func TestRemoteControlTaskHistoryCarriesTheRowKind(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Remote row kind")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	owner := projectSessionOwnerID(saved.ProjectPath)
	app.SaveProjectTabConversation("proj-remote-kind", []interface{}{
		map[string]interface{}{
			"role":       "user",
			"content":    "目标清单\n正在继续当前步骤",
			"kind":       "goalChecklist",
			"sessionKey": owner,
		},
		map[string]interface{}{
			"role":       "user",
			"content":    "帮我查一下设备状态",
			"sessionKey": owner,
		},
		map[string]interface{}{
			"role":       "assistant",
			"content":    "设备正常。",
			"sessionKey": owner,
		},
	})
	history := app.remoteControlTaskHistory(saved.ProjectPath)
	if len(history) != 3 {
		t.Fatalf("history = %d rows, want 3: %+v", len(history), history)
	}
	if history[0].Kind != "goalChecklist" {
		t.Fatalf("the host row lost its kind: %+v", history[0])
	}
	if history[1].Kind != "" {
		t.Fatalf("a person row picked up a kind: %+v", history[1])
	}
}

// Two tabs of one project share the agent session, so the memory holds both
// conversations. The remote shows one: the panel's latest tab. The other
// tab's rows are the person's other window, not this task's transcript.
func TestRemoteControlTaskHistoryShowsTheLatestPanelTab(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Remote two tabs")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	owner := projectSessionOwnerID(saved.ProjectPath)
	app.ensureConversationMemory().Save(owner, []agent.ConversationEntry{
		{Role: "user", Content: "记忆里的请求"},
		{Role: "assistant", Content: "记忆里的答复"},
	})
	app.SaveProjectTabConversation("proj-remote-old", []interface{}{
		map[string]interface{}{"role": "user", "content": "旧标签页的请求", "sessionKey": owner},
		map[string]interface{}{"role": "assistant", "content": "旧标签页的答复", "sessionKey": owner},
	})
	app.SaveProjectTabConversation("proj-remote-new", []interface{}{
		map[string]interface{}{"role": "user", "content": "新标签页的请求", "sessionKey": owner},
		map[string]interface{}{"role": "assistant", "content": "新标签页的答复", "sessionKey": owner},
	})
	history := app.remoteControlTaskHistory(saved.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("history = %d rows, want 2: %+v", len(history), history)
	}
	if history[0].Content != "新标签页的请求" || history[1].Content != "新标签页的答复" {
		t.Fatalf("the remote did not show the latest panel tab: %+v", history)
	}
}
