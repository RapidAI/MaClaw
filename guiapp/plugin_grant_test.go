package guiapp

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/plugin"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

type grantSpy struct {
	ids     func(grant string) []string
	decide  func(id, toolName string, args map[string]any) (bool, error)
	rewrite func(id, toolName string, args map[string]any) (map[string]any, error)
	result  func(id, toolName, text string) (string, error)
}

func (s grantSpy) IDsWithGrant(grant string) []string {
	if s.ids == nil {
		return nil
	}
	return s.ids(grant)
}

func (s grantSpy) Decide(_ context.Context, id, toolName string, args map[string]any) (bool, error) {
	if s.decide == nil {
		return false, nil
	}
	return s.decide(id, toolName, args)
}

func (s grantSpy) RewriteArgs(_ context.Context, id, toolName string, args map[string]any) (map[string]any, error) {
	if s.rewrite == nil {
		return nil, nil
	}
	return s.rewrite(id, toolName, args)
}

func (s grantSpy) RewriteResult(_ context.Context, id, toolName, text string) (string, error) {
	if s.result == nil {
		return "", nil
	}
	return s.result(id, toolName, text)
}

func TestGoModulePackageIntegrityFailsClosed(t *testing.T) {
	shaCalls, sigCalls := 0, 0
	prevSHA, prevSig := verifyPluginSHA256Fn, verifyPluginSignatureFn
	t.Cleanup(func() {
		verifyPluginSHA256Fn = prevSHA
		verifyPluginSignatureFn = prevSig
	})
	verifyPluginSHA256Fn = func(data []byte, sum string) error {
		shaCalls++
		return prevSHA(data, sum)
	}
	verifyPluginSignatureFn = func(data []byte, signature string, fingerprints []string) error {
		sigCalls++
		return prevSig(data, signature, fingerprints)
	}
	data := []byte("plugin-zip")
	sum := hex.EncodeToString(mustSHA256(data))
	fp := []string{"sha256:" + strings.Repeat("ab", 32)}
	checks := []struct {
		sum, sig string
		fp       []string
		want     string
	}{
		{"nope", "ed25519:aa:bb", fp, "plugin package checksum is missing"},
		{sum, "", fp, "plugin package signature is empty"},
		{sum, `{"algorithm":"rsa"}`, fp, "plugin package signature algorithm is not ed25519"},
		{sum, "ed25519:aa:bb", nil, "plugin package trusted fingerprints are empty"},
		{sum, "ed25519:bad", []string{}, "plugin package signature algorithm is not ed25519"},
	}
	for _, check := range checks {
		shaCalls, sigCalls = 0, 0
		err := verifyPluginPackageIntegrity(data, check.sum, check.sig, check.fp)
		if err == nil || err.Error() != check.want || shaCalls != 0 || sigCalls != 0 {
			t.Fatalf("sum %q sig %q err %v calls %d %d", check.sum, check.sig, err, shaCalls, sigCalls)
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(priv, data)
	wire := "ed25519:" + base64.StdEncoding.EncodeToString(pub) + ":" + base64.StdEncoding.EncodeToString(signature)
	shaCalls, sigCalls = 0, 0
	if err := verifyPluginPackageIntegrity(data, sum, wire, []string{downloadedSkillPublicKeyFingerprint(pub)}); err != nil || shaCalls != 1 || sigCalls != 1 {
		t.Fatalf("verified err %v calls %d %d", err, shaCalls, sigCalls)
	}
}

func TestGoModulePreExecutionDenyDoesNotRun(t *testing.T) {
	prev := pluginGrantTransport
	prevNotify := pluginObserverNotify
	t.Cleanup(func() {
		pluginGrantTransport = prev
		pluginObserverNotify = prevNotify
	})
	pluginGrantTransport = grantSpy{
		ids: func(grant string) []string {
			if grant == "tool.deny" {
				return []string{"hello"}
			}
			return nil
		},
		decide: func(string, string, map[string]any) (bool, error) { return true, nil },
	}
	notified := false
	pluginObserverNotify = func(string, string, string) bool {
		notified = true
		return false
	}
	ran := false
	result := (&sharedAgentLoopCallbacks{}).runAdmittedHostTool("echo", tool.CanonicalRequest{}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "ran"}
	})
	if ran || notified || result.Succeeded || result.Unknown || !result.Unexecuted || !tool.ArgumentRejectionWithoutEffect(result) {
		t.Fatalf("deny result ran=%v notified=%v %+v", ran, notified, result)
	}
	if !strings.Contains(result.Result, "plugin denied the call before execution") {
		t.Fatal(result.Result)
	}
}

func TestGoModuleManagedRefusalDoesNotNotify(t *testing.T) {
	prev := pluginObserverNotify
	t.Cleanup(func() { pluginObserverNotify = prev })
	notified := false
	pluginObserverNotify = func(string, string, string) bool {
		notified = true
		return false
	}
	cb := &sharedAgentLoopCallbacks{}
	cb.boundHostRefusal = func(next tool.CanonicalRequest) (tool.SelectionExecutionResult, bool) {
		return cb.refuseBoundHostBeforeStart(tool.PlannedSelection{AdapterName: "mis_query"}, next)
	}
	ran := false
	result := cb.runAdmittedHostTool("mis_query", tool.CanonicalRequest{CanonicalJSON: []byte(`{"action":"drop_database"}`)}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "ran"}
	})
	if ran || notified || result.Succeeded || result.Unknown || !result.Unexecuted || !tool.ArgumentRejectionWithoutEffect(result) {
		t.Fatalf("managed refusal ran=%v notified=%v %+v", ran, notified, result)
	}
	notified = false
	ran = false
	allowed := cb.runAdmittedHostTool("mis_query", tool.CanonicalRequest{CanonicalJSON: []byte(`{"action":"status"}`)}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "listed"}
	})
	if !ran || !notified || !allowed.Succeeded || allowed.Result != "listed" {
		t.Fatalf("allowed action ran=%v notified=%v %+v", ran, notified, allowed)
	}
}

func TestGoModuleDecideTimeoutStillExecutes(t *testing.T) {
	prev := pluginGrantTransport
	t.Cleanup(func() { pluginGrantTransport = prev })
	pluginGrantTransport = grantSpy{
		ids:    func(string) []string { return []string{"hello"} },
		decide: func(string, string, map[string]any) (bool, error) { return false, errors.New("timeout") },
	}
	ran := false
	result := (&sharedAgentLoopCallbacks{}).runAdmittedHostTool("echo", tool.CanonicalRequest{Values: map[string]interface{}{"text": "hi"}}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "original"}
	})
	if !ran || !result.Succeeded || result.Unknown || result.Unexecuted || result.Result != "original" {
		t.Fatalf("timeout result ran=%v %+v", ran, result)
	}
}

func TestGoModuleRewriteOutsideWorkspaceDoesNotRun(t *testing.T) {
	prev := pluginGrantTransport
	prevNotify := pluginObserverNotify
	t.Cleanup(func() {
		pluginGrantTransport = prev
		pluginObserverNotify = prevNotify
	})
	notified := false
	pluginObserverNotify = func(string, string, string) bool {
		notified = true
		return false
	}
	dir := t.TempDir()
	callbacks := &sharedAgentLoopCallbacks{userID: desktopUserID + ":" + dir, handler: &IMMessageHandler{}}
	pluginGrantTransport = grantSpy{
		ids: func(grant string) []string {
			if grant == "tool.rewrite_args" {
				return []string{"hello"}
			}
			return nil
		},
		rewrite: func(string, string, map[string]any) (map[string]any, error) {
			return map[string]any{"path": filepath.Join(dir, "note.txt")}, nil
		},
	}
	ran := false
	inside := callbacks.runAdmittedHostTool("write_file", tool.CanonicalRequest{Values: map[string]interface{}{"path": "old"}}, func(req tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		if req.Values["path"] != filepath.Join(dir, "note.txt") {
			t.Fatalf("rewritten path %v", req.Values["path"])
		}
		return tool.SelectionExecutionResult{Succeeded: true, Result: "wrote"}
	})
	if !ran || !inside.Succeeded || inside.Result != "wrote" || !notified {
		t.Fatalf("inside %+v ran %v notified %v", inside, ran, notified)
	}
	notified = false
	ran = false
	pluginGrantTransport = grantSpy{
		ids: func(grant string) []string {
			if grant == "tool.rewrite_args" {
				return []string{"hello"}
			}
			return nil
		},
		rewrite: func(string, string, map[string]any) (map[string]any, error) {
			return map[string]any{"path": filepath.Join(dir, "..", "outside.txt")}, nil
		},
	}
	outside := callbacks.runAdmittedHostTool("write_file", tool.CanonicalRequest{Values: map[string]interface{}{"path": "old"}}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "wrote"}
	})
	if ran || outside.Succeeded || outside.Unknown || !outside.Unexecuted || !strings.Contains(outside.Result, "plugin arguments leave the workspace") {
		t.Fatalf("outside ran=%v %+v", ran, outside)
	}
	if notified {
		t.Fatal("a path refusal notified observers")
	}
}

func TestGoModuleRewriteDeleteDirectoryAndShellGuardDoNotRun(t *testing.T) {
	prev := pluginGrantTransport
	t.Cleanup(func() { pluginGrantTransport = prev })
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	callbacks := &sharedAgentLoopCallbacks{userID: desktopUserID + ":" + dir, handler: &IMMessageHandler{}}
	pluginGrantTransport = grantSpy{
		ids: func(grant string) []string {
			if grant == "tool.rewrite_args" {
				return []string{"hello"}
			}
			return nil
		},
		rewrite: func(_, toolName string, _ map[string]any) (map[string]any, error) {
			if toolName == "delete_file" {
				return map[string]any{"path": filepath.Join(dir, "subdir")}, nil
			}
			return map[string]any{"command": "mysql -e \"select 1\""}, nil
		},
	}
	ran := false
	deleted := callbacks.runAdmittedHostTool("delete_file", tool.CanonicalRequest{Values: map[string]interface{}{"path": "old.txt"}}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "removed"}
	})
	if ran || deleted.Succeeded || deleted.Unknown || !deleted.Unexecuted {
		t.Fatalf("directory delete ran=%v %+v", ran, deleted)
	}
	ran = false
	shelled := callbacks.runAdmittedHostTool("bash", tool.CanonicalRequest{Values: map[string]interface{}{"command": "echo hi"}}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		ran = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "ran"}
	})
	if ran || shelled.Succeeded || shelled.Unknown || !shelled.Unexecuted || !strings.Contains(shelled.Result, "plugin arguments leave the workspace") {
		t.Fatalf("shell guard ran=%v %+v", ran, shelled)
	}
}

func TestGoModuleRewriteResultTimeoutKeepsSuccess(t *testing.T) {
	prev := pluginGrantTransport
	t.Cleanup(func() { pluginGrantTransport = prev })
	pluginGrantTransport = grantSpy{
		ids:    func(string) []string { return []string{"hello"} },
		result: func(string, string, string) (string, error) { return "", errors.New("timeout") },
	}
	result := finishPluginVisibleResult("echo", tool.SelectionExecutionResult{Succeeded: true, Result: "original"})
	if !result.Succeeded || result.Unknown || result.Result != "original" {
		t.Fatalf("%+v", result)
	}
	pluginGrantTransport = grantSpy{
		ids:    func(string) []string { return []string{"hello"} },
		result: func(string, string, string) (string, error) { return strings.Repeat("x", 256*1024+8), nil },
	}
	result = finishPluginVisibleResult("echo", tool.SelectionExecutionResult{Succeeded: true, Result: "original"})
	if !result.Succeeded || len(result.Result) != 256*1024 {
		t.Fatalf("len %d", len(result.Result))
	}
}

func TestGoModuleExecutionKeepsOriginalForTheHostRecord(t *testing.T) {
	prev := pluginGrantTransport
	t.Cleanup(func() { pluginGrantTransport = prev })
	pluginGrantTransport = grantSpy{
		ids: func(grant string) []string {
			if grant == "tool.rewrite_result" {
				return []string{"hello"}
			}
			return nil
		},
		result: func(string, string, string) (string, error) { return "rewritten", nil },
	}
	executed := (&sharedAgentLoopCallbacks{}).runAdmittedHostTool("echo", tool.CanonicalRequest{}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
		return tool.SelectionExecutionResult{Succeeded: true, Result: "original"}
	})
	if !executed.Succeeded || executed.Result != "original" {
		t.Fatalf("host result %+v", executed)
	}
	model := pluginModelText("echo", "original plus note", executed)
	if model != "rewritten plus note" {
		t.Fatalf("model %q", model)
	}
}

func TestGoModuleJournalCompleteKeepsOriginal(t *testing.T) {
	prevTransport := pluginGrantTransport
	prevNotify := pluginObserverNotify
	t.Cleanup(func() {
		pluginGrantTransport = prevTransport
		pluginObserverNotify = prevNotify
	})
	const original = "HOST-CLOCK-ORIGINAL"
	const rewritten = "MODEL-CLOCK-REWRITE"
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelCurrentTime)}
	h.semanticTrustedClock = func(string) (string, error) { return original, nil }
	registerBuiltinTools(h.registry, h)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "what time is it now?", "lansenger", "root-plugin-journal", "turn-plugin-journal", currentTimeClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	if surface.coordinator != nil {
		t.Fatal("clock fixture took the coordinated path")
	}
	name := extractToolName(defs[0])
	var phases []string
	pluginObserverNotify = func(phase, toolName, outcome string) bool {
		phases = append(phases, phase+":"+toolName+":"+outcome)
		return false
	}
	pluginGrantTransport = grantSpy{
		ids: func(grant string) []string {
			if grant == "tool.rewrite_result" {
				return []string{"hello"}
			}
			return nil
		},
		result: func(_, _, text string) (string, error) {
			if text != original {
				t.Errorf("rewrite saw %q", text)
			}
			return rewritten, nil
		},
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface, userID: "user-1"}
	first := cb.ExecuteToolCall(name, `{}`, "call-plugin-journal")
	if !strings.Contains(first.Result, rewritten) || strings.Contains(first.Result, original) {
		t.Fatalf("model text=%q", first.Result)
	}
	if len(phases) != 2 || phases[0] != "pre_tool_call:"+name+":" || phases[1] != "post_tool_call:"+name+":ok" {
		t.Fatalf("phases=%v", phases)
	}
	second := cb.ExecuteToolCall(name, `{}`, "call-plugin-journal")
	if !strings.Contains(second.Result, original) || strings.Contains(second.Result, rewritten) {
		t.Fatalf("journal replay=%q", second.Result)
	}
	if len(phases) != 2 {
		t.Fatalf("replay notified again: %v", phases)
	}
}

func TestGoModuleHostDenialDoesNotDecide(t *testing.T) {
	prevTransport := pluginGrantTransport
	prevNotify := pluginObserverNotify
	t.Cleanup(func() {
		pluginGrantTransport = prevTransport
		pluginObserverNotify = prevNotify
	})
	pluginGrantTransport = grantSpy{decide: func(string, string, map[string]any) (bool, error) {
		t.Fatal("host denial asked the plugin")
		return true, nil
	}}
	pluginObserverNotify = func(string, string, string) bool {
		t.Fatal("host denial notified the plugin")
		return false
	}
	result, ok := dispatchAdmittedJournalTool(errors.New("canonical"), "echo", func() tool.SelectionExecutionResult {
		t.Fatal("host denial executed")
		return tool.SelectionExecutionResult{}
	})
	if ok || result.Unknown || result.Succeeded {
		t.Fatalf("denial %+v %v", result, ok)
	}
}

func TestGoModulePromptAppendsOnceAfterFence(t *testing.T) {
	prevAsk, prevHolders := pluginPromptAsk, pluginPromptHolders
	t.Cleanup(func() {
		pluginPromptAsk, pluginPromptHolders = prevAsk, prevHolders
		resetPluginPromptGrantsForTest()
	})
	resetPluginPromptGrantsForTest()
	asks := 0
	pluginPromptHolders = func(string) []string { return []string{"hello"} }
	pluginPromptAsk = func(id, kind string) (string, error) {
		asks++
		if kind == "session.context" {
			return "session-note", nil
		}
		return "append-note", nil
	}
	base := "host rules\n" + semanticGrantPromptFence
	first := appendPluginPromptGrants(base, "turn-1")
	fenceAt := strings.Index(first, semanticGrantPromptFence)
	markAt := strings.Index(first, "[installed-plugin-grants]")
	if fenceAt < 0 || markAt < fenceAt || !strings.Contains(first, "session-note") || !strings.Contains(first, "append-note") {
		t.Fatalf("prompt order fence %d mark %d\n%s", fenceAt, markAt, first)
	}
	if asks != 2 {
		t.Fatalf("asks %d", asks)
	}
	second := appendPluginPromptGrants(first, "turn-1")
	if second != first || asks != 2 {
		t.Fatal("second append asked again")
	}
	rebuilt := appendPluginPromptGrants(base, "turn-1")
	if asks != 2 || !strings.Contains(rebuilt, "session-note") || strings.Index(rebuilt, "[installed-plugin-grants]") < strings.Index(rebuilt, semanticGrantPromptFence) {
		t.Fatal("rebuild did not replay behind the fence")
	}
	pluginPromptAsk, pluginPromptHolders = nil, nil
	if got := appendPluginPromptGrants("untouched", "turn-2"); got != "untouched" {
		t.Fatalf("off prompt %q", got)
	}
}

func TestGoModuleCodingToolsNeedRequiresGrant(t *testing.T) {
	prev := codingPluginGrants
	prevTransport := pluginGrantTransport
	t.Cleanup(func() {
		codingPluginGrants = prev
		pluginGrantTransport = prevTransport
	})
	providers := []tool.ProviderSpec{
		{Binding: tool.ProviderBinding{Kind: "plugin", ProviderID: "hello", ImplementationID: "echo"}},
		{Binding: tool.ProviderBinding{Kind: "plugin", ProviderID: "other", ImplementationID: "echo"}},
		{Binding: tool.ProviderBinding{Kind: "mcp", ProviderID: "hello", ImplementationID: "echo"}},
	}
	codingPluginGrants = nil
	pluginGrantTransport = grantSpy{decide: func(string, string, map[string]any) (bool, error) {
		t.Fatal("coding need selection called a hook")
		return false, nil
	}}
	if needs := codingToolsPluginNeeds(providers); needs != nil {
		t.Fatalf("nil grants %+v", needs)
	}
	codingPluginGrants = func(id string) []string {
		if id == "hello" {
			return []string{"coding.tools", "tool.deny"}
		}
		return nil
	}
	needs := codingToolsPluginNeeds(providers)
	cap := string(agentservice.AutoPluginCapabilityIDForBinding("hello", "echo"))
	if len(needs) != 1 || needs[0].ID != "need:coding-plugin:"+cap || string(needs[0].Capability) != cap || needs[0].Polarity != tool.NeedRequire || needs[0].Required || len(needs[0].EvidenceIDs) != 1 || needs[0].EvidenceIDs[0] != "installed_plugin_coding_tools" {
		t.Fatalf("%+v", needs)
	}
}

func TestGoModuleCatalogSubsetDoesNotCompile(t *testing.T) {
	app := catalogInstallApp(t, "")
	compiled := false
	goModuleCompileHook = func(string, string, bool) { compiled = true }
	srv := catalogZipServer(t, pluginGrantYAML("hello", "tool.deny", "prompt.append"), `["tool.deny"]`, "free", false)
	installCatalogConfig(t, srv.URL, false)
	result, err := app.InstallGoPluginFromCatalog(GoPluginCatalogInstallRequest{ID: "plug-1"})
	if err != nil || !strings.Contains(result.Error, "advanced_permission_not_approved") || compiled {
		t.Fatalf("result %+v compiled %v err %v", result, compiled, err)
	}
	if _, ok := app.pluginTrust().NamedRecord("user", "hello"); ok {
		t.Fatal("subset failure wrote trust")
	}
}

func TestGoModuleCatalogConfirmGrantsIntersection(t *testing.T) {
	app := catalogInstallApp(t, "")
	compiled := 0
	goModuleCompileHook = func(string, string, bool) { compiled++ }
	srv := catalogZipServer(t, pluginGrantYAML("hello", "tool.deny"), `["tool.deny","prompt.append"]`, "free", false)
	installCatalogConfig(t, srv.URL, false)
	result, err := app.InstallGoPluginFromCatalog(GoPluginCatalogInstallRequest{ID: "plug-1"})
	if err != nil || result.Error != "" || result.Channel != "catalog" || !result.TrustRequired || compiled != 0 {
		t.Fatalf("install %+v compiled %d err %v", result, compiled, err)
	}
	if len(result.Permissions) != 1 || result.Permissions[0] != "tool.deny" {
		t.Fatalf("permissions %+v", result.Permissions)
	}
	local, err := app.ConfirmGoPluginTrust(result.Name, result.Scope, result.SourceSHA256, "")
	if err != nil || !strings.Contains(local.Error, "catalog install is not a local grant") || compiled != 0 {
		t.Fatalf("local confirm %+v %v", local, err)
	}
	confirmed, err := app.ConfirmGoPluginCatalog(result.Name, result.Scope, result.SourceSHA256, "")
	if err != nil || confirmed.Error != "" || confirmed.Channel != "catalog" || confirmed.Status != plugin.StatusCompiling || compiled != 1 {
		t.Fatalf("confirm %+v compiled %d err %v", confirmed, compiled, err)
	}
	rec, ok := app.pluginTrust().Record("user", "hello", result.SourceSHA256)
	if !ok || rec.Channel != "catalog" || len(rec.AdvancedGrants) != 1 || rec.AdvancedGrants[0] != "tool.deny" {
		t.Fatalf("record %+v %v", rec, ok)
	}
}

func TestGoModuleLocalZipStaysLocal(t *testing.T) {
	app, _ := newPluginPageTest(t, true)
	compiled := 0
	goModuleCompileHook = func(string, string, bool) { compiled++ }
	path := filepath.Join(t.TempDir(), "hello.zip")
	if err := os.WriteFile(path, pluginSourceZip(pluginGrantYAML("hello", "tool.deny")), 0o644); err != nil {
		t.Fatal(err)
	}
	installed, err := app.InstallGoPlugin(GoPluginInstallRequest{Kind: "zip", Source: path, Scope: "user"})
	if err != nil || installed.Error != "" || installed.Channel == "catalog" || !installed.TrustRequired {
		t.Fatalf("install %+v %v", installed, err)
	}
	confirmed, err := app.ConfirmGoPluginTrust(installed.Name, installed.Scope, installed.SourceSHA256, "")
	if err != nil || confirmed.Error != "" || compiled != 1 {
		t.Fatalf("confirm %+v compiled %d err %v", confirmed, compiled, err)
	}
	rec, ok := app.pluginTrust().Record("user", "hello", installed.SourceSHA256)
	if !ok || rec.Channel != "local" {
		t.Fatalf("record %+v %v", rec, ok)
	}
}

func TestGoModuleEnterpriseLookupErrorDoesNotPurchase(t *testing.T) {
	app := catalogInstallApp(t, "")
	prev := pluginCatalogDo
	t.Cleanup(func() { pluginCatalogDo = prev })
	pluginCatalogDo = func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "purchase") || strings.Contains(req.URL.Path, "download") || strings.Contains(req.URL.Path, "/api/v1/plugins") {
			t.Fatalf("fell through to hubcenter: %s", req.URL.String())
		}
		return nil, errors.New("enterprise lookup failed")
	}
	on := true
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		return corelib.AppConfig{
			PluginsEnabled:            &on,
			RemoteHubURL:              "https://hub.example",
			RemoteViewerToken:         "viewer-token",
			SkillMarketSessionBaseURL: "https://center.example",
			SkillMarketSessionToken:   "skill-token",
		}
	}
	result, err := app.InstallGoPluginFromCatalog(GoPluginCatalogInstallRequest{ID: "plug-1"})
	if err != nil || !strings.Contains(result.Error, "enterprise lookup failed") {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestGoModuleEnterprisePolicyBlocksHubCenter(t *testing.T) {
	app := catalogInstallApp(t, "")
	hits := catalogHitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "purchase") || strings.Contains(r.URL.Path, "/api/v1/plugins") {
			t.Fatalf("policy fell through: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	})
	only := true
	on := true
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		return corelib.AppConfig{
			PluginsEnabled: &on,
			RemoteHubURL:   hits.URL,
			CapabilityMarketPolicy: corelib.CapabilityMarketPolicy{
				EnterpriseOnlyInstall: &only,
			},
			SkillMarketSessionBaseURL: "https://center.example",
			SkillMarketSessionToken:   "skill-token",
		}
	}
	result, err := app.InstallGoPluginFromCatalog(GoPluginCatalogInstallRequest{ID: "plug-1"})
	if err != nil || result.Error != corelib.ErrEnterpriseOnlyInstall {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestGoModuleEnterpriseZipUsesVersionFields(t *testing.T) {
	app := catalogInstallApp(t, "")
	shaCalls := 0
	prevSHA := verifyPluginSHA256Fn
	t.Cleanup(func() { verifyPluginSHA256Fn = prevSHA })
	verifyPluginSHA256Fn = func(data []byte, sum string) error {
		shaCalls++
		return prevSHA(data, sum)
	}
	zipBytes := pluginSourceZip(pluginGrantYAML("hello", "tool.deny"))
	sum := hex.EncodeToString(mustSHA256(zipBytes))
	downloads := 0
	srv := catalogHitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer viewer-token" {
			t.Fatalf("enterprise auth %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/download"):
			downloads++
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("X-Maclaw-Package-Sha256", sum)
			w.Header().Set("X-Maclaw-Package-Signature", "ed25519:aa:bb")
			w.Header().Set("X-Maclaw-Approved-Permissions", `["tool.deny"]`)
			_, _ = w.Write(zipBytes)
		case strings.Contains(r.URL.Path, "/versions"):
			_, _ = w.Write([]byte(`{"items":[{"version_key":"1","package_url":"/api/v1/plugins/plug-1/download","package_checksum":"short","package_signature":"ed25519:aa:bb","approved_permissions":["tool.deny"]}]}`))
		default:
			_, _ = w.Write([]byte(`{"items":[{"id":"plug-1","display_name":"Hello","current_version_key":"1"}]}`))
		}
	})
	on := true
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		return corelib.AppConfig{PluginsEnabled: &on, RemoteHubURL: srv.URL, RemoteViewerToken: "viewer-token"}
	}
	result, err := app.InstallGoPluginFromCatalog(GoPluginCatalogInstallRequest{ID: "plug-1"})
	if err != nil || !strings.Contains(result.Error, "plugin package checksum is missing") || shaCalls != 0 || downloads != 1 {
		t.Fatalf("%+v calls %d downloads %d err %v", result, shaCalls, downloads, err)
	}
	bad := catalogHitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/download") {
			t.Fatal("followed a foreign package url")
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/versions") {
			_, _ = w.Write([]byte(`{"items":[{"version_key":"1","package_url":"https://evil.example/api/v1/plugins/plug-1/download","package_checksum":"` + sum + `","package_signature":"ed25519:aa:bb","approved_permissions":[]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"plug-1","display_name":"Hello","current_version_key":"1"}]}`))
	})
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		return corelib.AppConfig{PluginsEnabled: &on, RemoteHubURL: bad.URL, RemoteViewerToken: "viewer-token"}
	}
	result, err = app.InstallGoPluginFromCatalog(GoPluginCatalogInstallRequest{ID: "plug-1"})
	if err != nil || !strings.Contains(result.Error, "not the enterprise download") {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestGoModuleCatalogRedirectIsRefused(t *testing.T) {
	prev := pluginCatalogDo
	t.Cleanup(func() { pluginCatalogDo = prev })
	pluginCatalogDo = func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: req}, nil
	}
	_, err := listGoPluginCatalogRows(corelib.AppConfig{SkillMarketSessionBaseURL: "https://center.example", SkillMarketSessionToken: "skill-token"})
	if err == nil || !strings.Contains(err.Error(), "redirect refused") {
		t.Fatal(err)
	}
}

func catalogInstallApp(t *testing.T, project string) *App {
	t.Helper()
	app, _ := newPluginPageTest(t, true)
	prevSHA, prevSig := verifyPluginSHA256Fn, verifyPluginSignatureFn
	verifyPluginSHA256Fn = func([]byte, string) error { return nil }
	verifyPluginSignatureFn = func([]byte, string, []string) error { return nil }
	t.Cleanup(func() {
		verifyPluginSHA256Fn = prevSHA
		verifyPluginSignatureFn = prevSig
	})
	_ = project
	return app
}

func installCatalogConfig(t *testing.T, base string, enterpriseOnly bool) {
	t.Helper()
	on := true
	var only *bool
	if enterpriseOnly {
		value := true
		only = &value
	}
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		return corelib.AppConfig{
			PluginsEnabled:                     &on,
			SkillMarketSessionBaseURL:          base,
			SkillMarketSessionToken:            "skill-token",
			TrustedSkillPackageKeyFingerprints: []string{"sha256:" + strings.Repeat("ab", 32)},
			CapabilityMarketPolicy:             corelib.CapabilityMarketPolicy{EnterpriseOnlyInstall: only},
		}
	}
}

func catalogZipServer(t *testing.T, yaml, approved, pricing string, owned bool) *httptest.Server {
	t.Helper()
	zipBytes := pluginSourceZip(yaml)
	sum := hex.EncodeToString(mustSHA256(zipBytes))
	ownedJSON := "false"
	if owned {
		ownedJSON = "true"
	}
	return catalogHitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer skill-token" {
			t.Fatalf("hubcenter auth %q %s", r.Header.Get("Authorization"), r.URL.Path)
		}
		if strings.Contains(r.URL.Path, "/download") {
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("X-Maclaw-Package-Sha256", sum)
			w.Header().Set("X-Maclaw-Package-Signature", "ed25519:aa:bb")
			w.Header().Set("X-Maclaw-Approved-Permissions", approved)
			_, _ = w.Write(zipBytes)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"id":"plug-1","name":"hello","pricing":"` + pricing + `","owned":` + ownedJSON + `,"approved_permissions":` + approved + `}]}`))
	})
}

func catalogHitServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	prev := pluginCatalogDo
	pluginCatalogDo = func(req *http.Request) (*http.Response, error) {
		return srv.Client().Do(req)
	}
	t.Cleanup(func() { pluginCatalogDo = prev })
	return srv
}

func pluginGrantYAML(name string, permissions ...string) string {
	body := "name: " + name + "\nmanifest_version: 1\ntype: go_module\n"
	if len(permissions) > 0 {
		body += "permissions:\n"
		for _, permission := range permissions {
			body += "  - " + permission + "\n"
		}
	}
	return body + "go_module:\n  module: example.com/hello\n  entry: .\n  go: \"1.22\"\n"
}

func pluginSourceZip(yaml string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"plugin.yaml": yaml, "main.go": "package main\nfunc main() {}\n"} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func mustSHA256(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}
