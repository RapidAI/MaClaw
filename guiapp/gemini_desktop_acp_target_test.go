package guiapp

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestDiscoverLocalACPProvidersFindsGeminiDesktopBridge(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
	t.Setenv("PATH", filepath.Join(tmp, "empty"))
	bridge := writeFakeExecutable(t, tmp, geminiDesktopACPBridgeBase)
	t.Setenv("MACLAW_GEMINI_DESKTOP_ACP", bridge)
	invalidateLocalACPDiscoveryCache()

	app := &App{}
	res := app.DiscoverLocalACPProviders()
	candidates, _ := res["candidates"].([]ACPProviderCandidate)
	var task, chat *ACPProviderCandidate
	for i := range candidates {
		switch candidates[i].ID {
		case geminiDesktopACPProviderID:
			task = &candidates[i]
		case geminiDesktopACPChatProviderID:
			chat = &candidates[i]
		}
	}
	if task == nil {
		t.Fatalf("window task-mode candidate missing: %#v", candidates)
	}
	if !strings.EqualFold(task.Command, bridge) {
		t.Fatalf("task command=%q, want %q", task.Command, bridge)
	}
	if task.URL != "acp://"+geminiDesktopACPProviderID {
		t.Fatalf("task url=%q", task.URL)
	}
	if len(task.Args) != 2 || task.Args[0] != "-mode" || task.Args[1] != "task" {
		t.Fatalf("task args=%v", task.Args)
	}
	if !task.Available {
		t.Fatalf("task candidate should be available: %#v", task)
	}
	if chat == nil {
		t.Fatalf("window chat-mode candidate missing: %#v", candidates)
	}
	if len(chat.Args) != 2 || chat.Args[0] != "-mode" || chat.Args[1] != "chat" {
		t.Fatalf("chat args=%v", chat.Args)
	}
	if chat.URL != "acp://"+geminiDesktopACPChatProviderID {
		t.Fatalf("chat url=%q", chat.URL)
	}

	// The task-mode entry is auto-registered as a local ACP target; the
	// chat-mode entry stays opt-in (selectable from provider discovery).
	target, ok := localACPTargetByID(geminiDesktopACPProviderID)
	if !ok {
		t.Fatalf("task target not auto-registered: %#v", loadLocalACPTargets())
	}
	if !strings.EqualFold(target.Command, bridge) || len(target.Args) != 2 || target.Args[1] != "task" {
		t.Fatalf("task target=%#v", target)
	}
	if _, ok := localACPTargetByID(geminiDesktopACPChatProviderID); ok {
		t.Fatalf("chat target must stay opt-in")
	}

	// acp://gemini-desktop resolves to the bridge command for the LLM runtime.
	command, args, _, err := resolveACPProviderSpec(corelib.MaclawLLMConfig{
		URL:      "acp://" + geminiDesktopACPProviderID,
		Protocol: "acp",
	})
	if err != nil {
		t.Fatalf("resolveACPProviderSpec: %v", err)
	}
	if !strings.EqualFold(command, bridge) {
		t.Fatalf("resolved command=%q, want %q", command, bridge)
	}
	if len(args) != 2 || args[0] != "-mode" || args[1] != "task" {
		t.Fatalf("resolved args=%v", args)
	}
}

func TestResolveGeminiDesktopBridgeMissing(t *testing.T) {
	// With no override and no installed binary, discovery still lists the
	// candidates as unavailable so the settings page can show what is missing.
	tmp := t.TempDir()
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
	t.Setenv("PATH", filepath.Join(tmp, "empty"))
	t.Setenv("MACLAW_GEMINI_DESKTOP_ACP", filepath.Join(tmp, "missing", "gemini-desktop-acp.exe"))
	invalidateLocalACPDiscoveryCache()

	entries := localACPTargetDiscoveryCandidates()
	for _, c := range entries {
		if c.ID != geminiDesktopACPProviderID && c.ID != geminiDesktopACPChatProviderID {
			continue
		}
		if c.Exists {
			t.Fatalf("candidate %s must not exist: %#v", c.ID, c)
		}
		if !strings.Contains(c.Detail, "gemini-desktop-acp") {
			t.Fatalf("candidate %s detail should name the binary: %q", c.ID, c.Detail)
		}
	}
}
