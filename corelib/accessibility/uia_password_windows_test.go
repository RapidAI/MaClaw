//go:build windows

package accessibility

import (
	"os"
	"strings"
	"testing"
)

func TestEnumHandleIsAHexStringNotGetInt(t *testing.T) {
	raw, err := os.ReadFile("tools/MaclawUIASidecar/Program.cs")
	if err != nil {
		t.Fatal(err)
	}
	cs := string(raw)
	if strings.Contains(cs, `GetInt(req, "hwnd"`) {
		t.Fatal("hwnd goes through GetInt")
	}
	if !strings.Contains(cs, `GetString(req, "hwnd")`) || !strings.Contains(cs, "AllowHexSpecifier") || !strings.Contains(cs, "EnumWindows(window, depth)") {
		t.Fatal("hwnd is not parsed as a hex string")
	}
	bridge, err := os.ReadFile("bridge_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	fn := string(bridge)
	startFn := strings.Index(fn, "func (b *windowsBridge) EnumElements")
	endFn := strings.Index(fn[startFn+1:], "\nfunc ")
	if startFn < 0 || endFn < 0 {
		t.Fatal("EnumElements missing")
	}
	body := fn[startFn : startFn+1+endFn]
	if strings.Contains(body, "enumHandle") || !strings.Contains(body, "globalUIASidecar.enum(windowTitle, depth)") || !strings.Contains(body, "depth = 1") {
		t.Fatal("title enum no longer stays on the window title")
	}
	start := strings.Index(uiaSidecarScript, "'enum'")
	end := strings.Index(uiaSidecarScript, "'find'")
	if start < 0 || end < start {
		t.Fatal("enum block missing")
	}
	block := uiaSidecarScript[start:end]
	if strings.Contains(block, "ToInt64([string]$req.hwnd") {
		t.Fatal("hwnd is parsed as a signed int64 and rejects handles above 2^63-1")
	}
	if !strings.Contains(block, "ToUInt64") || !strings.Contains(block, "ToInt64") || !strings.Contains(block, "FromHandle") || !strings.Contains(block, "Enum-Windows") {
		t.Fatal("powershell enum lost the handle path or the title path")
	}
	if !strings.Contains(cs, "ulong.TryParse(hwnd") || strings.Contains(strings.ReplaceAll(cs, "ulong.TryParse", ""), "long.TryParse(hwnd") {
		t.Fatal("csharp hwnd is parsed as a signed long")
	}
}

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
	node := cs[strings.Index(cs, "static Dictionary<string, object> NodeFromElement"):strings.Index(cs, "static List<object> CollectPatterns")]
	if !strings.Contains(node, "if (!known)") || !strings.Contains(node, "password = true") {
		t.Fatal("csharp probe copies a value when IsPassword cannot be read")
	}
	tree := uiaSidecarScript[strings.Index(uiaSidecarScript, "function Get-UITree"):strings.Index(uiaSidecarScript, "function Score-WindowTitle")]
	if !strings.Contains(tree, "if (-not $passwordKnown) { $isPassword = $true }") {
		t.Fatal("powershell probe copies a value when IsPassword cannot be read")
	}
	focus := cs[strings.Index(cs, "static Dictionary<string, object> FocusInfo"):strings.Index(cs, "static Dictionary<string, object> SetValueAt")]
	if !strings.Contains(focus, "if (!known)") || !strings.Contains(focus, "password = true") {
		t.Fatal("csharp focus info copies a value when IsPassword cannot be read")
	}
	info := uiaSidecarScript[strings.Index(uiaSidecarScript, "'focus_info'"):strings.Index(uiaSidecarScript, "default {")]
	if !strings.Contains(info, "if (-not $known) { $pw = $true }") {
		t.Fatal("powershell focus info copies a value when IsPassword cannot be read")
	}
	if strings.Contains(tree, "Current.IsPassword") && strings.Count(tree, "Current.IsPassword") != 1 {
		t.Fatal("password state is read more than once while building a node")
	}
}
