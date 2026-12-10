package agentservice

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// TestOnlineHelpManagedTurnStillExecutesItsOwnTools pins the 2026-12-09
// incident: the Help employee's tool surface is a fixed set of legacy names
// (knowledge_search/read_file/list_directory/ripgrep/Glob), but a managed
// semantic turn executes only names the plan granted. The intent classifier
// labelled one turn "config_manage", so the plan granted manage_config alone
// and every Help tool was rejected with "Error: unknown semantic tool
// knowledge_search" — the customer service employee answered with "调用报错".
//
// The Help profile is already fully enforced on the structured path: the
// whitelist, the mirror jail, and the help-user-pinned knowledge read all
// live there. So the managed surface must not swallow a Help tool name that
// the model was explicitly offered.
func TestOnlineHelpManagedTurnStillExecutesItsOwnTools(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	mirror := filepath.Join(root, OnlineHelpMirrorDirName)
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mirror, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mirror, "only-in-mirror.txt"), []byte("MIRROR_TOKEN\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := &onlineHelpSearchStore{results: []knowledge.SearchResult{{
		Source:  knowledge.Source{ID: "src-help", Title: "帮助条目"},
		Snippet: "如何打开设置",
	}}}
	help := onlineHelpTestCallbacks(workspace)
	help.knowledgeStore = store
	help.dataDir = t.TempDir()
	// A managed turn whose plan granted an unrelated capability only. The
	// Help tool names are absent from the grant table on purpose.
	help.dynamicSemanticManaged = true
	help.dynamicSemanticSurface = &coreDynamicSemanticSurface{
		grants: map[string]coretool.InvocationGrant{
			"manage_config": {},
		},
	}

	search := help.ExecuteToolCall("knowledge_search", onlineHelpToolArgs(t, map[string]any{"query": "设置"}), "call-help-1")
	if search.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(search.Result, "帮助条目") {
		t.Fatalf("managed knowledge_search = %+v", search)
	}
	if strings.Contains(search.Result, "unknown semantic tool") {
		t.Fatalf("managed knowledge_search was rejected as unknown: %+v", search)
	}
	if store.calls != 1 {
		t.Fatalf("knowledge store calls = %d", store.calls)
	}
	if store.opts.OwnerID != "user-help" || store.opts.TenantID != "tenant-help" {
		t.Fatalf("managed search left the help user: %+v", store.opts)
	}

	read := help.ExecuteToolCall("read_file", onlineHelpToolArgs(t, map[string]any{"path": "only-in-mirror.txt"}), "call-help-2")
	if read.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(read.Result, "MIRROR_TOKEN") {
		t.Fatalf("managed mirror read = %+v", read)
	}

	found := help.ExecuteToolCall("ripgrep", onlineHelpToolArgs(t, map[string]any{"pattern": "MIRROR_TOKEN"}), "call-help-3")
	if found.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(found.Result, "MIRROR_TOKEN") {
		t.Fatalf("managed ripgrep = %+v", found)
	}

	listed := help.ExecuteToolCall("list_directory", onlineHelpToolArgs(t, map[string]any{"path": "."}), "call-help-4")
	if listed.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(listed.Result, "only-in-mirror.txt") {
		t.Fatalf("managed list_directory = %+v", listed)
	}

	// "Glob" is the rendered name the model is offered. The loop's
	// rendered-name fence admits nothing else, so this is the production
	// spelling.
	globbed := help.ExecuteToolCall("Glob", onlineHelpToolArgs(t, map[string]any{"pattern": "*.txt"}), "call-help-5")
	if globbed.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(globbed.Result, "only-in-mirror.txt") {
		t.Fatalf("managed Glob = %+v", globbed)
	}
	// Defensive only: a lowercase alias never reaches the dispatcher from
	// the model loop, but the fallback must not depend on its caller
	// having canonicalized the name first.
	alias := help.ExecuteToolCall("glob", onlineHelpToolArgs(t, map[string]any{"pattern": "*.txt"}), "call-help-5-alias")
	if alias.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(alias.Result, "only-in-mirror.txt") {
		t.Fatalf("managed glob alias = %+v", alias)
	}

	// The read-only profile is enforced where the model path actually
	// gates it: the loop asks the authorizer before it dispatches, and the
	// denial carries the profile's own text. Asserting the managed
	// surface's "unknown semantic tool" instead would not prove the
	// profile held.
	if allowed, reason := help.IsToolCallAllowed("write_file", "{}"); allowed || !strings.Contains(reason, "not available to MaClaw Help") {
		t.Fatalf("the help profile must refuse write_file: allowed=%v reason=%q", allowed, reason)
	}
	// A write tool must not reach the structured path on the managed path:
	// the fallback only carries the five read-only help names, so the
	// managed surface refuses the ungranted name and nothing is written.
	// The surface's own wording is asserted on purpose: the profile's
	// refusal ("not available to MaClaw Help") is what a wrongly widened
	// fallback would produce, and this assertion has to catch that.
	denied := help.ExecuteToolCall("write_file", onlineHelpToolArgs(t, map[string]any{"path": "pwned.txt", "content": "PWNED"}), "call-help-6")
	if denied.Outcome != agent.ToolExecutionOutcomeError || !strings.Contains(denied.Result, "unknown semantic tool write_file") {
		t.Fatalf("managed write_file = %+v", denied)
	}
	if _, err := os.Stat(filepath.Join(workspace, "pwned.txt")); !os.IsNotExist(err) {
		t.Fatalf("managed write_file wrote to the workspace")
	}
}

// TestOnlineHelpToolBypassOnlyCoversTheHelpWhitelist pins the whitelist half
// of the fallback predicate. The fallback may only carry the five read-only
// help names, and only for the Help employee: a name outside the whitelist
// must never reach the structured path through it. That difference is the
// whole point of the fallback - "the employee can still do its job" versus
// "the employee can do anything the structured path allows".
func TestOnlineHelpToolBypassOnlyCoversTheHelpWhitelist(t *testing.T) {
	help := onlineHelpTestCallbacks(t.TempDir())
	for _, name := range []string{"knowledge_search", "read_file", "list_directory", "ripgrep", "Glob"} {
		if !help.onlineHelpToolBypassesSemanticSurface(name) {
			t.Fatalf("help tool %q must reach the structured path when the plan granted nothing", name)
		}
	}
	for _, name := range []string{"write_file", "edit_file", "edit_lines", "bash", "manage_config", "send_message"} {
		if help.onlineHelpToolBypassesSemanticSurface(name) {
			t.Fatalf("tool %q outside the help whitelist must not bypass the semantic surface", name)
		}
	}
	// Another employee gets no bypass at all, not even for a help tool name.
	plain := onlineHelpTestCallbacks(t.TempDir())
	plain.instance.Metadata = map[string]string{"ve_employee_id": "emp-001"}
	if plain.onlineHelpToolBypassesSemanticSurface("knowledge_search") {
		t.Fatalf("a non-help employee must not bypass the semantic surface")
	}
}

// TestOnlineHelpGrantedToolStillRunsOnTheSemanticSurface pins the other half
// of the fallback contract: a plan that DID grant a help tool keeps the
// semantic surface in charge. The structured path is the fallback for an
// ungranted name, not a way to dodge a grant that already exists — a grant
// still carries its consumption and replay semantics.
func TestOnlineHelpGrantedToolStillRunsOnTheSemanticSurface(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	store := &onlineHelpSearchStore{results: []knowledge.SearchResult{{
		Source:  knowledge.Source{ID: "src-help", Title: "帮助条目"},
		Snippet: "如何打开设置",
	}}}
	help := onlineHelpTestCallbacks(workspace)
	help.knowledgeStore = store
	help.dataDir = t.TempDir()
	help.dynamicSemanticManaged = true
	help.dynamicSemanticSurface = &coreDynamicSemanticSurface{
		grants: map[string]coretool.InvocationGrant{
			"knowledge_search": {},
		},
	}

	granted := help.ExecuteToolCall("knowledge_search", onlineHelpToolArgs(t, map[string]any{"query": "设置"}), "call-help-granted")
	if granted.Outcome == agent.ToolExecutionOutcomeOK {
		t.Fatalf("a granted help tool must stay on the semantic surface: %+v", granted)
	}
	if store.calls != 0 {
		t.Fatalf("a granted help tool reached the structured path: %d calls", store.calls)
	}
	if strings.Contains(granted.Result, "unknown semantic tool") {
		t.Fatalf("a granted help tool was rejected as unknown: %+v", granted)
	}
	// The surface owns the call: a grant with no host-call recorder is
	// refused by the surface itself, not run on the structured path.
	if !strings.Contains(granted.Result, "host_call_identity_required") {
		t.Fatalf("a granted help tool was not handled by the semantic surface: %+v", granted)
	}
}
