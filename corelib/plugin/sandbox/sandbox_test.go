package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/plugin"
)

func TestRunEchoDialogueDoesNotRegisterOrTouchSource(t *testing.T) {
	dir := filepath.Join("testdata", "echo")
	sup := plugin.NewGoModuleSupervisor(nil)
	res, err := Run(context.Background(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !res.CallOK || res.CallText != "ping" || res.Denied {
		t.Fatalf("result %+v", res)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "echo" {
		t.Fatalf("tools %+v", res.Tools)
	}
	if len(res.Commands) != 1 || res.Commands[0].Name != "ping" {
		t.Fatalf("commands %+v", res.Commands)
	}
	if len(res.ProgressEvents) == 0 || res.ProgressEvents[0] != "processing" {
		t.Fatalf("expected progress event 'processing', got %+v", res.ProgressEvents)
	}
	if res.Transcript != "list_tools ok echo\nlist_commands ok ping\nhook_event ok pre_tool_call\ncall_tool ok ping\nsupervisor unregistered\n" {
		t.Fatalf("transcript %q", res.Transcript)
	}
	if sup.Running("echo") || len(sup.LiveTools()) != 0 {
		t.Fatal("child registered with a live supervisor")
	}
	if _, err := os.Stat(filepath.Join(dir, "bin")); !os.IsNotExist(err) {
		t.Fatal("tester wrote a binary into the source directory")
	}
}

func TestRunDenyAndRewriteFollowGrants(t *testing.T) {
	dir := filepath.Join("testdata", "echo")
	denied, err := Run(context.Background(), Options{Dir: dir, Grants: []string{"tool.deny"}})
	if err != nil {
		t.Fatal(err)
	}
	if !denied.Denied || denied.CallOK {
		t.Fatalf("deny result %+v", denied)
	}
	asked, err := Run(context.Background(), Options{Dir: dir, Grants: []string{"tool.deny"}, Args: map[string]any{"text": "hi", "ask": true}})
	if err != nil {
		t.Fatal(err)
	}
	if !asked.Asked || asked.AskReason != "confirm risky echo" || asked.CallOK {
		t.Fatalf("ask result %+v", asked)
	}
	cmdRun, err := Run(context.Background(), Options{Dir: dir, Command: "ping", CommandArg: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if cmdRun.CommandText != "pong:hello" {
		t.Fatalf("command result %+v", cmdRun)
	}
	rewritten, err := Run(context.Background(), Options{Dir: dir, Grants: []string{"tool.rewrite_args"}})
	if err != nil {
		t.Fatal(err)
	}
	if rewritten.CallText != "rewritten" || rewritten.Denied {
		t.Fatalf("rewrite args %+v", rewritten)
	}
	result, err := Run(context.Background(), Options{Dir: dir, Grants: []string{"tool.rewrite_result"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.CallText != "rewritten-result" || result.AdditionalContext != "note: rewritten by echo" {
		t.Fatalf("rewrite result %+v", result)
	}
}

func TestRunTimeoutDoesNotDenyOrReplaceText(t *testing.T) {
	dir := filepath.Join("testdata", "echo")
	denied, err := Run(context.Background(), Options{Dir: dir, Grants: []string{"tool.deny"}, BlockHooks: true})
	if err != nil {
		t.Fatal(err)
	}
	if denied.Denied || !denied.CallOK || denied.CallText != "ping" {
		t.Fatalf("deny timeout %+v", denied)
	}
	rewritten, err := Run(context.Background(), Options{Dir: dir, Grants: []string{"tool.rewrite_result"}, BlockHooks: true})
	if err != nil {
		t.Fatal(err)
	}
	if rewritten.CallText != "ping" {
		t.Fatalf("rewrite timeout %q", rewritten.CallText)
	}
	if strings.Contains(rewritten.Transcript, "rewritten-result") {
		t.Fatal(rewritten.Transcript)
	}
}
