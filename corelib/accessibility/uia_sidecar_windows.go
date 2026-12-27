//go:build windows

package accessibility

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// uiaSidecar is a long-lived UIA process (prefer C# binary, fallback PowerShell).
// JSON line protocol: request -> response.
type uiaSidecar struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	scanner *bufio.Scanner
	ready   bool
	idle    *time.Timer
	backend string // "csharp" | "powershell"
}

var globalUIASidecar uiaSidecar

const uiaIdleUnload = 5 * time.Minute

// Timeouts guarding the stdio protocol: the sidecar performs synchronous
// cross-process UIA (COM) calls that can block indefinitely when an app on
// the desktop is hung, so every pipe round-trip needs a deadline.
const (
	// uiaPingTimeout covers process spawn + first ping (PowerShell cold start
	// with Add-Type can take several seconds).
	uiaPingTimeout = 30 * time.Second
	// uiaCallTimeout bounds a single enum/find round-trip. Keep it below
	// skydiveObserveTimeout (15s) so slow-CPU UIA walks still complete while a
	// truly hung UIA target is killed and restarted cleanly inside the sidecar.
	uiaCallTimeout = 12 * time.Second
	// uiaActionTimeout bounds best-effort semantic click/type attempts
	// (invoke_at / set_value_at). Callers immediately fall back to pixel/key
	// input on failure, so a slow UIA tree (e.g. Office start screen) must
	// never stall a click for 24s.
	uiaActionTimeout = 2 * time.Second
)

// Embedded as EncodedCommand (UTF-16LE base64) at start time.
const uiaSidecarScript = `
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class MaclawDpi {
  [DllImport("user32.dll")] public static extern bool SetProcessDpiAwarenessContext(IntPtr value);
}
'@
[void][MaclawDpi]::SetProcessDpiAwarenessContext([IntPtr](-4))
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type -AssemblyName WindowsBase

function Get-UITree {
    param($el, $depth)
    if ($depth -le 0) { return $null }
    $rect = $el.Current.BoundingRectangle
    $node = @{
        role   = $el.Current.ControlType.ProgrammaticName -replace 'ControlType\.', ''
        name   = $el.Current.Name
        value  = ''
        x      = [int]$rect.X
        y      = [int]$rect.Y
        width  = [int]$rect.Width
        height = [int]$rect.Height
        automation_id = ''
        patterns = @()
    }
    try { $node.automation_id = [string]$el.Current.AutomationId } catch {}
    $isPassword = $false
    $passwordKnown = $false
    try { $isPassword = [bool]$el.Current.IsPassword; $passwordKnown = $true } catch {}
    if (-not $passwordKnown) { $isPassword = $true }
    try {
        $ip = $el.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
        if ($ip) { $node.patterns += 'invoke' }
    } catch {}
    try {
        $vp = $el.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
        if ($vp) { $node.patterns += 'value'; if (-not $isPassword) { $node.value = [string]$vp.Current.Value } }
    } catch {}
    try {
        $tp = $el.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern)
        if ($tp) { $node.patterns += 'toggle' }
    } catch {}
    try {
        $sp = $el.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern)
        if ($sp) { $node.patterns += 'select' }
    } catch {}
    try {
        $ep = $el.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern)
        if ($ep) { $node.patterns += 'expand' }
    } catch {}
    if ($depth -gt 1) {
        $kids = $el.FindAll([System.Windows.Automation.TreeScope]::Children,
            [System.Windows.Automation.Condition]::TrueCondition)
        if ($kids.Count -gt 0) {
            $node.children = @()
            foreach ($k in $kids) {
                $child = Get-UITree $k ($depth - 1)
                if ($child) { $node.children += $child }
            }
        }
    }
    if ($isPassword) { $node.password = $true; $node.Remove('value') }
    return $node
}

function Score-WindowTitle([string]$hint, [string]$title) {
    $h = Norm-WindowTitle $hint
    $t = Norm-WindowTitle $title
    if ([string]::IsNullOrEmpty($h) -or [string]::IsNullOrEmpty($t)) { return 0 }
    if ($h -eq $t) { return 1000 }
    if ($h.Length -lt 2) { return 0 }
    $suf = $t
    $pre = $t
    $split = $false
    foreach ($sep in @(' - ', ' — ', ' – ', ' | ')) {
        $i = $t.LastIndexOf($sep)
        if ($i -ge 0) {
            $pre = $t.Substring(0, $i).Trim()
            $suf = $t.Substring($i + $sep.Length).Trim()
            $split = $true
            break
        }
    }
    if ($h -eq $suf) { return 920 }
    if ($split -and $h -eq $pre) { return 880 }
    return 0
}

function Norm-WindowTitle([string]$s) {
    if ([string]::IsNullOrEmpty($s)) { return '' }
    $s = $s.Replace([char]0x200b, '').Replace([char]0x200c, '').Replace([char]0x200d, '').Replace([char]0xfeff, '')
    $s = $s.Trim().TrimStart('*').Trim().ToLower()
    return (($s -split '\s+') | Where-Object { $_ -ne '' }) -join ' '
}

function Select-BestWindow($wins, [string]$hint) {
    $best = $null
    $bestScore = 0
    foreach ($w in $wins) {
        $name = ''
        try { $name = $w.Current.Name } catch {}
        $score = Score-WindowTitle $hint $name
        if ($score -gt $bestScore) { $bestScore = $score; $best = $w }
    }
    return $best
}

function Enum-Windows {
    param($window, $depth)
    if ($depth -lt 1) { $depth = 1 }
    if ($depth -gt 8) { $depth = 8 }
    $root = [System.Windows.Automation.AutomationElement]::RootElement
    if ([string]::IsNullOrEmpty($window)) {
        $wins = $root.FindAll([System.Windows.Automation.TreeScope]::Children,
            [System.Windows.Automation.Condition]::TrueCondition)
        $list = @()
        foreach ($w in $wins) {
            $name = $w.Current.Name
            if ([string]::IsNullOrEmpty($name)) { continue }
            $rect = $w.Current.BoundingRectangle
            $list += @{
                role = 'Window'; name = $name; value = ''
                x = [int]$rect.X; y = [int]$rect.Y
                width = [int]$rect.Width; height = [int]$rect.Height
            }
        }
        return $list
    }
    $all = $root.FindAll([System.Windows.Automation.TreeScope]::Children,
        [System.Windows.Automation.Condition]::TrueCondition)
    $win = Select-BestWindow $all $window
    if (-not $win) { return @() }
    $tree = Get-UITree $win $depth
    if ($tree) { return @($tree) }
    return @()
}

function Find-El {
    param($window, $role, $name)
    $root = [System.Windows.Automation.AutomationElement]::RootElement
    $all = $root.FindAll([System.Windows.Automation.TreeScope]::Children,
        [System.Windows.Automation.Condition]::TrueCondition)
    $win = Select-BestWindow $all $window
    if (-not $win) { return $null }
    $ctMap = @{
        'button'=[System.Windows.Automation.ControlType]::Button
        'edit'=[System.Windows.Automation.ControlType]::Edit
        'textfield'=[System.Windows.Automation.ControlType]::Edit
        'text'=[System.Windows.Automation.ControlType]::Text
        'checkbox'=[System.Windows.Automation.ControlType]::CheckBox
        'combobox'=[System.Windows.Automation.ControlType]::ComboBox
        'list'=[System.Windows.Automation.ControlType]::List
        'listitem'=[System.Windows.Automation.ControlType]::ListItem
        'menu'=[System.Windows.Automation.ControlType]::Menu
        'menuitem'=[System.Windows.Automation.ControlType]::MenuItem
        'tab'=[System.Windows.Automation.ControlType]::Tab
        'tabitem'=[System.Windows.Automation.ControlType]::TabItem
        'window'=[System.Windows.Automation.ControlType]::Window
        'radiobutton'=[System.Windows.Automation.ControlType]::RadioButton
        'hyperlink'=[System.Windows.Automation.ControlType]::Hyperlink
    }
    $roleLower = $role.ToLower()
    $nameCond = New-Object System.Windows.Automation.PropertyCondition(
        [System.Windows.Automation.AutomationElement]::NameProperty, $name)
    $cond = $nameCond
    if ($ctMap.ContainsKey($roleLower)) {
        $typeCond = New-Object System.Windows.Automation.PropertyCondition(
            [System.Windows.Automation.AutomationElement]::ControlTypeProperty, $ctMap[$roleLower])
        $cond = New-Object System.Windows.Automation.AndCondition($typeCond, $nameCond)
    }
    $el = $win.FindFirst([System.Windows.Automation.TreeScope]::Descendants, $cond)
    if (-not $el) { return $null }
    $rect = $el.Current.BoundingRectangle
    $val = ''
    try {
        $vp = $el.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
        if ($vp) { $val = $vp.Current.Value }
    } catch {}
    return @{
        role = $el.Current.ControlType.ProgrammaticName -replace 'ControlType\.', ''
        name = $el.Current.Name; value = $val
        x = [int]$rect.X; y = [int]$rect.Y
        width = [int]$rect.Width; height = [int]$rect.Height
    }
}

function Invoke-At {
    param($x, $y)
    try {
        $pt = New-Object System.Windows.Point($x, $y)
        $el = [System.Windows.Automation.AutomationElement]::FromPoint($pt)
        if (-not $el) { return @{ invoked = $false; strategy = 'none' } }
        try {
            $ip = $el.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
            if ($ip) { $ip.Invoke(); return @{ invoked = $true; strategy = 'invoke' } }
        } catch {}
        try {
            $tp = $el.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern)
            if ($tp) { $tp.Toggle(); return @{ invoked = $true; strategy = 'toggle' } }
        } catch {}
        try {
            $sp = $el.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern)
            if ($sp) { $sp.Select(); return @{ invoked = $true; strategy = 'select' } }
        } catch {}
        try {
            $ep = $el.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern)
            if ($ep) {
                if ($ep.Current.ExpandCollapseState -eq [System.Windows.Automation.ExpandCollapseState]::Collapsed) {
                    $ep.Expand()
                } else {
                    $ep.Collapse()
                }
                return @{ invoked = $true; strategy = 'expand' }
            }
        } catch {}
        return @{ invoked = $false; strategy = 'none' }
    } catch {
        return @{ invoked = $false; strategy = 'none' }
    }
}

function Set-ValueAt {
    param($x, $y, $text)
    try {
        $pt = New-Object System.Windows.Point($x, $y)
        $el = [System.Windows.Automation.AutomationElement]::FromPoint($pt)
        if (-not $el) { return @{ set = $false; strategy = 'none' } }
        try {
            if ($el.Current.IsPassword) { return @{ set = $false; strategy = 'password' } }
        } catch {
            return @{ set = $false; strategy = 'password' }
        }
        $vp = $el.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
        if ($vp -and -not $vp.Current.IsReadOnly) {
            $vp.SetValue([string]$text)
            return @{ set = $true; strategy = 'set_value' }
        }
        return @{ set = $false; strategy = 'none' }
    } catch {
        return @{ set = $false; strategy = 'none' }
    }
}

function Pattern-At {
    param($x, $y, $kind)
    try {
        $pt = New-Object System.Windows.Point($x, $y)
        $el = [System.Windows.Automation.AutomationElement]::FromPoint($pt)
        if (-not $el) { return @{ invoked = $false; strategy = 'none' } }
        if ($kind -eq 'select') {
            $sp = $el.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern)
            if ($sp) { $sp.Select(); return @{ invoked = $true; strategy = 'select' } }
        }
        if ($kind -eq 'expand') {
            $ep = $el.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern)
            if ($ep) {
                if ($ep.Current.ExpandCollapseState -eq [System.Windows.Automation.ExpandCollapseState]::Collapsed) { $ep.Expand() } else { $ep.Collapse() }
                return @{ invoked = $true; strategy = 'expand' }
            }
        }
        if ($kind -eq 'scroll') {
            $sip = $el.GetCurrentPattern([System.Windows.Automation.ScrollItemPattern]::Pattern)
            if ($sip) { $sip.ScrollIntoView(); return @{ invoked = $true; strategy = 'scroll_into_view' } }
        }
        if ($kind -eq 'focus') {
            $el.SetFocus()
            return @{ invoked = $true; strategy = 'focus' }
        }
        return @{ invoked = $false; strategy = 'none' }
    } catch {
        return @{ invoked = $false; strategy = 'none' }
    }
}

while ($true) {
    $line = [Console]::In.ReadLine()
    if ($null -eq $line) { break }
    if ($line.Trim() -eq '') { continue }
    try {
        $req = $line | ConvertFrom-Json
        $op = [string]$req.op
        switch ($op) {
            'ping' {
                @{ ok = $true; pong = $true } | ConvertTo-Json -Compress
            }
            'enum' {
                $depth = 3
                if ($req.depth) { $depth = [int]$req.depth }
                if ($req.hwnd) {
                    $bits = [Convert]::ToUInt64([string]$req.hwnd, 16)
                    if ($bits -eq 0) { throw 'window handle is not a hex string' }
                    $raw = [BitConverter]::GetBytes([uint64]$bits)
                    $ptr = New-Object IntPtr ([BitConverter]::ToInt64($raw, 0))
                    $root = [System.Windows.Automation.AutomationElement]::FromHandle($ptr)
                    if (-not $root) { throw 'window handle has no element' }
                    $tree = Get-UITree $root $depth
                    $els = @()
                    if ($tree) { $els = @($tree) }
                    @{ ok = $true; elements = @($els) } | ConvertTo-Json -Depth 12 -Compress
                } else {
                    $els = Enum-Windows ([string]$req.window) $depth
                    @{ ok = $true; elements = @($els) } | ConvertTo-Json -Depth 12 -Compress
                }
            }
            'find' {
                $el = Find-El ([string]$req.window) ([string]$req.role) ([string]$req.name)
                if ($el) {
                    @{ ok = $true; element = $el } | ConvertTo-Json -Compress
                } else {
                    @{ ok = $true; element = $null } | ConvertTo-Json -Compress
                }
            }
            'invoke_at' {
                $r = Invoke-At ([int]$req.x) ([int]$req.y)
                @{ ok = $true; invoked = [bool]$r.invoked; strategy = [string]$r.strategy } | ConvertTo-Json -Compress
            }
            'set_value_at' {
                $r = Set-ValueAt ([int]$req.x) ([int]$req.y) ([string]$req.text)
                @{ ok = $true; set = [bool]$r.set; strategy = [string]$r.strategy } | ConvertTo-Json -Compress
            }
            'select_at' {
                $r = Pattern-At ([int]$req.x) ([int]$req.y) 'select'
                @{ ok = $true; invoked = [bool]$r.invoked; strategy = [string]$r.strategy } | ConvertTo-Json -Compress
            }
            'expand_at' {
                $r = Pattern-At ([int]$req.x) ([int]$req.y) 'expand'
                @{ ok = $true; invoked = [bool]$r.invoked; strategy = [string]$r.strategy } | ConvertTo-Json -Compress
            }
            'scroll_into_view_at' {
                $r = Pattern-At ([int]$req.x) ([int]$req.y) 'scroll'
                @{ ok = $true; invoked = [bool]$r.invoked; strategy = [string]$r.strategy } | ConvertTo-Json -Compress
            }
            'focus_at' {
                $r = Pattern-At ([int]$req.x) ([int]$req.y) 'focus'
                @{ ok = $true; invoked = [bool]$r.invoked; strategy = [string]$r.strategy } | ConvertTo-Json -Compress
            }
            'password_at' {
                $pt = New-Object System.Windows.Point([int]$req.x, [int]$req.y)
                $el = [System.Windows.Automation.AutomationElement]::FromPoint($pt)
                if (-not $el) { throw 'no control at the point' }
                @{ ok = $true; password = [bool]$el.Current.IsPassword } | ConvertTo-Json -Compress
            }
            'focus_info' {
                $pw = $false; $known = $false; $text = ''; $role = ''
                try {
                    $el = [System.Windows.Automation.AutomationElement]::FocusedElement
                    if ($el) {
                        try { $role = $el.Current.ControlType.ProgrammaticName -replace 'ControlType\.', '' } catch {}
                        try { $pw = [bool]$el.Current.IsPassword; $known = $true } catch {}
                        if (-not $known) { $pw = $true }
                        if (-not $pw) {
                            try {
                                $vp = $el.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
                                if ($vp) { $text = [string]$vp.Current.Value }
                            } catch {}
                        }
                    }
                } catch {}
                @{ ok = $true; password = $pw; text = $text; role = $role } | ConvertTo-Json -Compress
            }
            default {
                @{ ok = $false; error = ("unknown op: " + $op) } | ConvertTo-Json -Compress
            }
        }
    } catch {
        (@{ ok = $false; error = $_.Exception.Message } | ConvertTo-Json -Compress)
    }
}
`

type uiaResponse struct {
	OK       bool        `json:"ok"`
	Error    string      `json:"error"`
	Elements []psElement `json:"elements"`
	Element  *psElement  `json:"element"`
	Pong     bool        `json:"pong"`
	Invoked  bool        `json:"invoked"`
	Set      bool        `json:"set"`
	Strategy string      `json:"strategy"`
	Password bool        `json:"password"`
	Text     string      `json:"text"`
	Role     string      `json:"role"`
}

func encodePowerShellCommand(script string) string {
	// -EncodedCommand expects UTF-16LE base64 (including BOM-less little-endian).
	u16 := utf16.Encode([]rune(script))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(buf[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func (s *uiaSidecar) stop() {
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
		s.cmd = nil
	}
	s.scanner = nil
	s.ready = false
}

func (s *uiaSidecar) resetIdle() {
	if s.idle != nil {
		s.idle.Stop()
	}
	s.idle = time.AfterFunc(uiaIdleUnload, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ready {
			s.stop()
		}
	})
}

func (s *uiaSidecar) ensure() error {
	if s.ready {
		return nil
	}
	return s.start()
}

func (s *uiaSidecar) start() error {
	s.stop()
	// Prefer compiled C# helper when available (auto-built via Framework csc).
	if err := s.startProcess(uiaCSharpSidecarPath(), nil, "csharp"); err == nil {
		return nil
	}
	// Fallback: long-lived PowerShell with UIAutomation loaded once.
	psExe, err := coretool.ResolveWindowsPowerShell()
	if err != nil {
		return err
	}
	encoded := encodePowerShellCommand(uiaSidecarScript)
	return s.startProcess(psExe, []string{"-STA", "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded}, "powershell")
}

func (s *uiaSidecar) startProcess(exe string, args []string, backend string) error {
	if strings.TrimSpace(exe) == "" {
		return fmt.Errorf("empty exe")
	}
	var cmd *exec.Cmd
	if len(args) == 0 {
		cmd = coretool.Command(exe)
	} else {
		cmd = coretool.Command(exe, args...)
	}
	coretool.HideCommandWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return err
	}
	s.cmd = cmd
	s.stdin = stdin
	s.scanner = bufio.NewScanner(stdout)
	s.scanner.Buffer(make([]byte, 0, 1024*1024), 8*1024*1024)

	req, _ := json.Marshal(map[string]string{"op": "ping"})
	if _, err := fmt.Fprintf(stdin, "%s\n", req); err != nil {
		s.stop()
		return fmt.Errorf("uia sidecar write: %w", err)
	}
	// Ping with a deadline: a wedged sidecar must not hang startup forever.
	scanner := s.scanner
	pingDone := make(chan bool, 1)
	go func() { pingDone <- scanner.Scan() }()
	select {
	case ok := <-pingDone:
		if !ok {
			s.stop()
			return fmt.Errorf("uia sidecar no ping response (%s)", backend)
		}
	case <-time.After(uiaPingTimeout):
		s.stop() // kills process; pending Scan returns and the goroutine exits
		return fmt.Errorf("uia sidecar ping timed out after %s (%s)", uiaPingTimeout, backend)
	}
	var resp uiaResponse
	if err := json.Unmarshal(s.scanner.Bytes(), &resp); err != nil || !resp.OK {
		s.stop()
		return fmt.Errorf("uia sidecar bad ping (%s): %v %s", backend, err, strings.TrimSpace(string(s.scanner.Bytes())))
	}
	s.ready = true
	s.backend = backend
	s.resetIdle()
	return nil
}

func (s *uiaSidecar) call(req map[string]interface{}) (*uiaResponse, error) {
	return s.callWithTimeout(req, uiaCallTimeout)
}

func (s *uiaSidecar) callWithTimeout(req map[string]interface{}, timeout time.Duration) (*uiaResponse, error) {
	if timeout <= 0 {
		timeout = uiaCallTimeout
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensure(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	// Round-trip with a deadline: UIA queries can block indefinitely on a hung
	// app, so never wait on the pipe without a timeout. The goroutine only
	// touches captured locals; on timeout stop() closes the pipes, Scan
	// returns, and the goroutine exits into the buffered channel.
	stdin := s.stdin
	scanner := s.scanner
	type callResult struct {
		resp *uiaResponse
		err  error
	}
	done := make(chan callResult, 1)
	go func() {
		if _, err := fmt.Fprintf(stdin, "%s\n", body); err != nil {
			done <- callResult{err: err}
			return
		}
		if !scanner.Scan() {
			err := scanner.Err()
			if err == nil {
				err = fmt.Errorf("uia sidecar closed")
			}
			done <- callResult{err: err}
			return
		}
		var resp uiaResponse
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			done <- callResult{err: fmt.Errorf("uia sidecar decode: %w body=%q", err, scanner.Text())}
			return
		}
		done <- callResult{resp: &resp}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			s.stop()
			return nil, r.err
		}
		if !r.resp.OK {
			return r.resp, fmt.Errorf("uia sidecar: %s", r.resp.Error)
		}
		s.resetIdle()
		return r.resp, nil
	case <-time.After(timeout):
		s.stop()
		return nil, fmt.Errorf("uia sidecar op %q timed out after %s", req["op"], timeout)
	}
}

func (s *uiaSidecar) enum(window string, depth int) ([]Element, error) {
	resp, err := s.call(map[string]interface{}{
		"op":     "enum",
		"window": window,
		"depth":  depth,
	})
	if err != nil {
		// Restart once on transport failure, then surface error for fallback.
		s.mu.Lock()
		s.stop()
		s.mu.Unlock()
		resp, err = s.call(map[string]interface{}{
			"op":     "enum",
			"window": window,
			"depth":  depth,
		})
		if err != nil {
			return nil, err
		}
	}
	out := make([]Element, len(resp.Elements))
	for i, p := range resp.Elements {
		out[i] = p.toElement()
	}
	return out, nil
}

func (s *uiaSidecar) enumHandle(hwnd string, depth int) ([]Element, error) {
	req := map[string]interface{}{
		"op":    "enum",
		"hwnd":  hwnd,
		"depth": depth,
	}
	resp, err := s.call(req)
	if err != nil {
		s.mu.Lock()
		s.stop()
		s.mu.Unlock()
		resp, err = s.call(req)
		if err != nil {
			return nil, err
		}
	}
	out := make([]Element, len(resp.Elements))
	for i, p := range resp.Elements {
		out[i] = p.toElement()
	}
	return out, nil
}

func (s *uiaSidecar) passwordAt(x, y int) (bool, error) {
	resp, err := s.call(map[string]interface{}{"op": "password_at", "x": x, "y": y})
	if err != nil {
		return false, err
	}
	return resp.Password, nil
}

func (s *uiaSidecar) focusInfo() (password bool, text, role string, err error) {
	resp, err := s.call(map[string]interface{}{"op": "focus_info"})
	if err != nil {
		return false, "", "", err
	}
	text = resp.Text
	if resp.Password {
		text = ""
	}
	return resp.Password, text, resp.Role, nil
}

func (s *uiaSidecar) find(window, role, name string) (*Element, error) {
	resp, err := s.call(map[string]interface{}{
		"op":     "find",
		"window": window,
		"role":   role,
		"name":   name,
	})
	if err != nil {
		s.mu.Lock()
		s.stop()
		s.mu.Unlock()
		resp, err = s.call(map[string]interface{}{
			"op":     "find",
			"window": window,
			"role":   role,
			"name":   name,
		})
		if err != nil {
			return nil, err
		}
	}
	if resp.Element == nil {
		return nil, nil
	}
	el := resp.Element.toElement()
	return &el, nil
}

func (s *uiaSidecar) invokeAt(x, y int) (bool, string, error) {
	resp, err := s.callWithTimeout(map[string]interface{}{
		"op": "invoke_at",
		"x":  x,
		"y":  y,
	}, uiaActionTimeout)
	if err != nil {
		return false, "", err
	}
	return resp.Invoked, resp.Strategy, nil
}

func (s *uiaSidecar) setValueAt(x, y int, text string) (bool, error) {
	resp, err := s.callWithTimeout(map[string]interface{}{
		"op":   "set_value_at",
		"x":    x,
		"y":    y,
		"text": text,
	}, uiaActionTimeout)
	if err != nil {
		return false, err
	}
	if resp.Strategy == "password" {
		return false, ErrPasswordField
	}
	return resp.Set, nil
}

func (s *uiaSidecar) actAt(op string, x, y int) (bool, string, error) {
	resp, err := s.call(map[string]interface{}{
		"op": op,
		"x":  x,
		"y":  y,
	})
	if err != nil {
		s.mu.Lock()
		s.stop()
		s.mu.Unlock()
		resp, err = s.call(map[string]interface{}{
			"op": op,
			"x":  x,
			"y":  y,
		})
		if err != nil {
			return false, "", err
		}
	}
	return resp.Invoked || resp.Set, resp.Strategy, nil
}

// UIASidecarAlive reports whether the long-lived accessibility process is running.
// Used by diagnostics / GetComputerUseStatus.
func UIASidecarAlive() bool {
	globalUIASidecar.mu.Lock()
	defer globalUIASidecar.mu.Unlock()
	return globalUIASidecar.ready
}

// UIASidecarBackend returns "csharp", "powershell", or "" when not running.
func UIASidecarBackend() string {
	return UIABackend()
}
