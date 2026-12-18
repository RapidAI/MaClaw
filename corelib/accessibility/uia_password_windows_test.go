//go:build windows

package accessibility

import (
	"os"
	"strings"
	"testing"
)

func TestPasswordReadFailureIsNotAClearField(t *testing.T) {
	start := strings.Index(uiaSidecarScript, "'password_at'")
	end := strings.Index(uiaSidecarScript, "'focus_info'")
	if start < 0 || end < start {
		t.Fatal("password_at block missing")
	}
	block := uiaSidecarScript[start:end]
	if strings.Contains(block, "catch {}") {
		t.Fatal("password_at treats a failed read as a normal field")
	}
	if !strings.Contains(block, "no control at the point") {
		t.Fatal("a missing control must fail the password read")
	}
	setStart := strings.Index(uiaSidecarScript, "function Set-ValueAt")
	setEnd := strings.Index(uiaSidecarScript, "function Pattern-At")
	if setStart < 0 || setEnd < setStart {
		t.Fatal("Set-ValueAt missing")
	}
	setBody := uiaSidecarScript[setStart:setEnd]
	if strings.Count(setBody, "strategy = 'password'") < 2 {
		t.Fatal("a failed IsPassword read must not continue into SetValue")
	}

	raw, err := os.ReadFile("tools/MaclawUIASidecar/Program.cs")
	if err != nil {
		t.Fatal(err)
	}
	cs := string(raw)
	pw := cs[strings.Index(cs, "static Dictionary<string, object> PasswordAt"):strings.Index(cs, "static Dictionary<string, object> FocusInfo")]
	if strings.Contains(pw, "catch { }") || strings.Contains(pw, "catch {}") {
		t.Fatal("csharp PasswordAt swallows a failed read")
	}
	if !strings.Contains(pw, "no control at the point") {
		t.Fatal("csharp PasswordAt must fail when the point has no control")
	}
	set := cs[strings.Index(cs, "static Dictionary<string, object> SetValueAt"):strings.Index(cs, "static Dictionary<string, object> PatternAt")]
	if strings.Count(set, `"strategy", "password"`) < 2 {
		t.Fatal("csharp SetValueAt writes through a failed IsPassword read")
	}
	node := cs[strings.Index(cs, "static Dictionary<string, object> NodeFromElement"):strings.Index(cs, "static List<string> CollectPatterns")]
	if !strings.Contains(node, "if (!known)") || !strings.Contains(node, "password = true") {
		t.Fatal("csharp probe copies a value when IsPassword cannot be read")
	}
	tree := uiaSidecarScript[strings.Index(uiaSidecarScript, "function Get-UITree"):strings.Index(uiaSidecarScript, "function Score-WindowTitle")]
	if !strings.Contains(tree, "if (-not $passwordKnown) { $isPassword = $true }") {
		t.Fatal("powershell probe copies a value when IsPassword cannot be read")
	}
	if strings.Contains(tree, "Current.IsPassword") && strings.Count(tree, "Current.IsPassword") != 1 {
		t.Fatal("password state is read more than once while building a node")
	}
}
