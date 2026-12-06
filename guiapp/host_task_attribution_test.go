package guiapp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// A turn the backend opened for the GUI (a deploy, an ops run) carries the
// host-task mark into the loop context, so the stored row says the turn is
// the host's own task instead of a request the person typed.
func TestHostTaskReachesTheLoopContext(t *testing.T) {
	h := &IMMessageHandler{}
	ctx := h.prepareIMLoopContext(nil, IMUserMessage{
		UserID:   desktopUserID,
		Platform: desktopPlatform,
		Text:     "在 root@host 上部署 MaClawSrv",
		HostTask: true,
	}, nil, false, false)
	if !ctx.HostTask {
		t.Fatal("host task mark did not reach the loop context")
	}
	// A reused loop must not keep the mark: the next turn may be a person
	// request again, and it must not end the request in progress.
	plain := h.prepareIMLoopContext(ctx, IMUserMessage{
		UserID:   desktopUserID,
		Platform: desktopPlatform,
		Text:     "继续",
	}, nil, false, false)
	if plain.HostTask {
		t.Fatal("a reused loop kept the host task mark for a person request")
	}
}

// A tab snapshot keeps the host marks. The panel stores them with the row,
// so the decoder must hand them back: a host row that loses its marks reads
// as a person request again and becomes the goal of the round that follows.
func TestTabSnapshotDecodeKeepsTheHostMarks(t *testing.T) {
	items := projectConversationHistoryFromTabSession([]interface{}{
		map[string]interface{}{
			"role":          "user",
			"content":       "〔MCP · base〕帮我查一下设备状态",
			"hostInitiated": true,
		},
		map[string]interface{}{
			"role":             "user",
			"content":          "开始一个新任务",
			"hostAuthored":     true,
			"hostOpensOwnTask": true,
		},
	})
	if len(items) != 2 {
		t.Fatalf("decoded %d rows, want 2", len(items))
	}
	if !items[0].HostInitiated {
		t.Fatal("the mirror row lost its host mark")
	}
	if !items[1].HostAuthored || !items[1].HostOpensOwnTask {
		t.Fatalf("the new-task row lost its marks: %+v", items[1])
	}
	// The remote wire spells the marks in snake_case; both decode.
	snake := projectConversationHistoryFromTabSession([]interface{}{
		map[string]interface{}{
			"role":                "user",
			"content":             "〔运维〕重启服务",
			"host_initiated":      true,
			"host_authored":       true,
			"host_opens_own_task": true,
		},
	})
	if len(snake) != 1 {
		t.Fatalf("decoded %d rows, want 1", len(snake))
	}
	if !snake[0].HostInitiated || !snake[0].HostAuthored || !snake[0].HostOpensOwnTask {
		t.Fatalf("the snake_case spelling did not decode: %+v", snake[0])
	}
	// The camelCase spelling of the same three marks decodes too.
	camel := projectConversationHistoryFromTabSession([]interface{}{
		map[string]interface{}{
			"role":             "user",
			"content":          "开始一个新任务",
			"hostInitiated":    true,
			"hostAuthored":     true,
			"hostOpensOwnTask": true,
		},
	})
	if len(camel) != 1 {
		t.Fatalf("decoded %d rows, want 1", len(camel))
	}
	if !camel[0].HostInitiated || !camel[0].HostAuthored || !camel[0].HostOpensOwnTask {
		t.Fatalf("the camelCase spelling did not decode: %+v", camel[0])
	}
}

// The mark reaches the stored row: the user entry the loop persists carries
// it, so a mirrored transcript can tell a host task from a request.
func TestHostTaskReachesTheStoredUserRow(t *testing.T) {
	h := &IMMessageHandler{app: &App{testHomeDir: t.TempDir()}}
	started := h.buildAgentLoopConversationStart(
		"chat", desktopUserID, "在 root@host 上部署 MaClawSrv", "system", desktopPlatform,
		nil, corelib.MaclawLLMConfig{}, nil, 0, nil, nil, nil, true, nil, false,
		&LoopContext{HostTask: true},
	)
	if len(started.History) == 0 {
		t.Fatal("no stored history")
	}
	last := started.History[len(started.History)-1]
	if last.Role != "user" || !last.HostTask {
		t.Fatalf("stored user row = %+v", last)
	}
	// A person request stores no mark.
	plain := h.buildAgentLoopConversationStart(
		"chat", desktopUserID, "继续", "system", desktopPlatform,
		nil, corelib.MaclawLLMConfig{}, nil, 0, nil, nil, nil, true, nil, false,
		&LoopContext{},
	)
	if len(plain.History) == 0 {
		t.Fatal("no stored history for the person request")
	}
	lastPlain := plain.History[len(plain.History)-1]
	if lastPlain.HostTask {
		t.Fatalf("a person request was stored as a host task: %+v", lastPlain)
	}
}

// The live project memory keeps the host-task mark on the way out to the
// wire, so the controlling desktop ends the request in progress.
func TestLoadProjectConversationHistoryKeepsHostTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Host task history")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	owner := projectSessionOwnerID(saved.ProjectPath)
	app.ensureConversationMemory().Save(owner, []agent.ConversationEntry{
		{Role: "user", Content: "原来的请求"},
		{Role: "user", Content: "〔一键部署〕在 root@host 上部署 MaClawSrv", HostTask: true},
		{Role: "assistant", Content: "部署完成。"},
	})
	history := app.LoadProjectConversationHistory(saved.ProjectPath)
	marked := false
	for _, item := range history {
		if item.Role != "user" {
			continue
		}
		if item.Content == "原来的请求" && item.HostTask {
			t.Fatalf("a person row was marked as a host task: %+v", item)
		}
		if item.HostTask {
			marked = true
		}
	}
	if !marked {
		t.Fatalf("the host task row lost its mark: %+v", history)
	}
}

// The mirrored transcript keeps the host-task mark, so the controlling
// desktop ends the request in progress instead of showing the host task row
// as the request the round answers.
func TestProjectConversationHistoryKeepsHostTask(t *testing.T) {
	items := projectConversationHistoryFromTabSession([]interface{}{
		map[string]interface{}{"role": "user", "content": "原来的请求"},
		map[string]interface{}{
			"role":      "user",
			"content":   "〔一键部署〕在 root@host 上部署 MaClawSrv",
			"host_task": true,
		},
	})
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2: %+v", len(items), items)
	}
	if items[0].HostTask {
		t.Fatal("a person row was marked as a host task")
	}
	if !items[1].HostTask {
		t.Fatal("the host task row lost its mark")
	}
}

// The wire spells the three marks in snake_case. The frontend reads those
// keys, so the spelling is part of the contract: a rename would silently
// drop the marks on the remote wire.
func TestProjectConversationHistoryMarshalsTheHostMarks(t *testing.T) {
	data, err := json.Marshal(ProjectConversationHistoryItem{
		Role:             "user",
		Content:          "开始一个新任务",
		HostInitiated:    true,
		HostAuthored:     true,
		HostOpensOwnTask: true,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(data)
	for _, key := range []string{
		"\"host_initiated\":true",
		"\"host_authored\":true",
		"\"host_opens_own_task\":true",
	} {
		if !strings.Contains(text, key) {
			t.Fatalf("the wire is missing %s: %s", key, text)
		}
	}
}

// The live project memory is the path that wins in production, so it has to
// carry the marks too: a host row that comes back unmarked becomes the goal
// of the round that follows.
func TestLoadProjectConversationHistoryKeepsTheHostAuthoredMarks(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Host authored history")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	owner := projectSessionOwnerID(saved.ProjectPath)
	app.ensureConversationMemory().Save(owner, []agent.ConversationEntry{
		{Role: "user", Content: "原来的请求"},
		{Role: "user", Content: "确认并开始", HostAuthored: true},
		{Role: "user", Content: "开始一个新任务", HostAuthored: true, HostOpensOwnTask: true},
		{Role: "assistant", Content: "好的。"},
	})
	history := app.LoadProjectConversationHistory(saved.ProjectPath)
	var sawAuthored, sawOwnTask bool
	for _, item := range history {
		if item.Role != "user" {
			continue
		}
		if item.Content == "原来的请求" && (item.HostAuthored || item.HostOpensOwnTask) {
			t.Fatalf("a person row was marked as host-written: %+v", item)
		}
		if item.Content == "确认并开始" {
			if !item.HostAuthored {
				t.Fatalf("the host-written row lost its mark: %+v", item)
			}
			sawAuthored = true
		}
		if item.Content == "开始一个新任务" {
			if !item.HostAuthored || !item.HostOpensOwnTask {
				t.Fatalf("the new-task row lost its marks: %+v", item)
			}
			sawOwnTask = true
		}
	}
	if !sawAuthored || !sawOwnTask {
		t.Fatalf("the stored rows lost their marks: %+v", history)
	}
}

// The tab snapshot is imported into the conversation memory, so the marks the
// panel stored with the row have to survive that import as well.
func TestTabSnapshotImportKeepsTheHostMarks(t *testing.T) {
	entries := conversationEntriesFromTabSnapshot([]interface{}{
		map[string]interface{}{
			"role":             "user",
			"content":          "开始一个新任务",
			"hostAuthored":     true,
			"hostOpensOwnTask": true,
		},
		map[string]interface{}{
			"role":                "user",
			"content":             "〔运维〕重启服务",
			"host_initiated":      true,
			"host_authored":       true,
			"host_opens_own_task": true,
		},
	})
	if len(entries) != 2 {
		t.Fatalf("imported %d rows, want 2", len(entries))
	}
	if !entries[0].HostAuthored || !entries[0].HostOpensOwnTask {
		t.Fatalf("the camelCase row lost its marks: %+v", entries[0])
	}
	if !entries[1].HostInitiated || !entries[1].HostAuthored || !entries[1].HostOpensOwnTask {
		t.Fatalf("the snake_case row lost its marks: %+v", entries[1])
	}
}

// The marks reach the stored row through the loop context, and a reused loop
// does not keep them: the next turn may be a person request again.
func TestHostAuthoredReachesTheStoredUserRow(t *testing.T) {
	h := &IMMessageHandler{}
	ctx := h.prepareIMLoopContext(nil, IMUserMessage{
		UserID:           desktopUserID,
		Platform:         desktopPlatform,
		Text:             "确认并开始",
		HostAuthored:     true,
		HostOpensOwnTask: true,
	}, nil, false, false)
	if !ctx.HostAuthored || !ctx.HostOpensOwnTask {
		t.Fatalf("the marks did not reach the loop context: %+v", ctx.HostAuthored)
	}
	plain := h.prepareIMLoopContext(ctx, IMUserMessage{
		UserID:   desktopUserID,
		Platform: desktopPlatform,
		Text:     "继续",
	}, nil, false, false)
	if plain.HostAuthored || plain.HostOpensOwnTask {
		t.Fatal("a reused loop kept the host marks for a person request")
	}
	app := &App{testHomeDir: t.TempDir()}
	h.app = app
	started := h.buildAgentLoopConversationStart(
		"chat", desktopUserID, "确认并开始", "system", desktopPlatform,
		nil, corelib.MaclawLLMConfig{}, nil, 0, nil, nil, nil, true, nil, false,
		&LoopContext{HostAuthored: true, HostOpensOwnTask: true},
	)
	if len(started.History) == 0 {
		t.Fatal("no stored history")
	}
	last := started.History[len(started.History)-1]
	if last.Role != "user" || !last.HostAuthored || !last.HostOpensOwnTask {
		t.Fatalf("stored user row = %+v", last)
	}
}

// The MCP host turn is the host's own task: its caller is a machine, not the
// person in front of this chat. The stored row must say so, or a mirrored
// transcript reads the wrapped request as something the person typed, and it
// becomes the goal of the round that follows. ACP Mode B is the opposite
// case — the person is speaking from the editor — so that turn keeps no mark.
func TestMCPHostTurnIsMarkedAsAHostTask(t *testing.T) {
	if !hostTurnIsHostTask(assistantHostMCP) {
		t.Fatal("an MCP turn is not a host task")
	}
	if hostTurnIsHostTask(assistantHostACP) {
		t.Fatal("an editor turn was marked as a host task")
	}
	h := &IMMessageHandler{}
	mcp := h.prepareIMLoopContext(nil, IMUserMessage{
		UserID:   desktopUserID,
		Platform: desktopPlatform,
		Text:     "[MCP task]\nworkspace: D:/work\n\nUser request:\nrun a lookup",
		HostTask: hostTurnIsHostTask(assistantHostMCP),
	}, nil, false, false)
	if !mcp.HostTask {
		t.Fatal("the MCP host task mark did not reach the loop context")
	}
	acp := h.prepareIMLoopContext(nil, IMUserMessage{
		UserID:   desktopUserID,
		Platform: desktopPlatform,
		Text:     "run the tests",
		HostTask: hostTurnIsHostTask(assistantHostACP),
	}, nil, false, false)
	if acp.HostTask {
		t.Fatal("an editor turn was marked as a host task")
	}
}
