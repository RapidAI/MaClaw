//go:build windows

package browser

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// invokeScript clicks a link through UI Automation. A CDP click does not
// raise the external-protocol prompt: it does not give the page a user
// activation, so Chromium drops the launch before it asks.
const invokeScript = `
$ErrorActionPreference = 'Stop'
$hwnd = [IntPtr][int64]$args[0]
$name = [string]$args[1]
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
$el = [System.Windows.Automation.AutomationElement]::FromHandle($hwnd)
$all = $el.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
for ($i = 0; $i -lt $all.Count; $i++) {
  $x = $all.Item($i)
  if ($x.Current.Name -eq $name) {
    $ip = $x.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
    $ip.Invoke()
    exit 0
  }
}
exit 1
`

// TestLiveExternalProtocolPromptIsCancelled launches a real Chrome, makes it
// raise the external-protocol prompt, and waits for the guard to close it.
// It is not part of the default suite:
// MACLAW_EXTERNAL_PROMPT_LIVE=1 go test ./corelib/browser -run TestLiveExternalProtocolPromptIsCancelled
func TestLiveExternalProtocolPromptIsCancelled(t *testing.T) {
	if os.Getenv("MACLAW_EXTERNAL_PROMPT_LIVE") == "" {
		t.Skip("set MACLAW_EXTERNAL_PROMPT_LIVE=1 to launch Chrome")
	}
	bi := detectBrowser()
	if bi == nil {
		t.Fatal("chrome or edge not found")
	}
	psExe, err := exec.LookPath("powershell")
	if err != nil {
		t.Skip("powershell not found")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<!doctype html><html><body style="margin:0"><a id="deeplink" href="openapp.jdmobile://virtual?params=%7B%22a%22%3A1%7D">DEEPLINK</a></body></html>`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	dir := t.TempDir()
	port, err := findFreeLocalPort()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		fmt.Sprintf("--remote-allow-origins=http://127.0.0.1:%d,http://localhost:%d", port, port),
		"--user-data-dir=" + dir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-features=" + nativeOcclusionFeature,
		"--window-size=1280,800",
		"--window-position=-1400,0",
		srv.URL,
	}
	cmd := exec.Command(bi.path, args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pids, _ := profileProcessIDs(dir)
		for pid := range pids {
			if proc, err := os.FindProcess(int(pid)); err == nil {
				_ = proc.Kill()
			}
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})

	script := filepath.Join(t.TempDir(), "invoke.ps1")
	if err := os.WriteFile(script, []byte(invokeScript), 0o644); err != nil {
		t.Fatal(err)
	}

	var main uintptr
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		pids, _ := profileProcessIDs(dir)
		for _, w := range guardWindows() {
			if _, ok := pids[w.pid]; !ok {
				continue
			}
			if w.chromeWidget && w.visible && w.owner == 0 {
				main = w.hwnd
				break
			}
		}
		if main != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if main == 0 {
		t.Fatal("headed window did not appear")
	}

	// The guard watches the browsers this process started.
	externalGuardWatch(dir)

	// The prompt needs a rendered page: the link has to be in the
	// accessibility tree before it can be invoked.
	addr := fmt.Sprintf("http://127.0.0.1:%d", port)
	var client *CDPClient
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		targets, err := DiscoverTargets(addr)
		if err == nil {
			for _, target := range targets {
				if target.Type != "page" || target.WebSocketDebugURL == "" {
					continue
				}
				if c, err := ConnectCDP(target.WebSocketDebugURL); err == nil {
					client = c
					break
				}
			}
		}
		if client != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if client == nil {
		t.Fatal("cdp page did not appear")
	}
	defer client.Close()
	for {
		raw, err := client.Send("Runtime.evaluate", map[string]interface{}{
			"expression":    "document.readyState + '|' + (document.querySelector('#deeplink') ? 'link' : 'nolink')",
			"returnByValue": true,
		}, 5*time.Second)
		if err == nil {
			var evaluated struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &evaluated) == nil && evaluated.Result.Value == "complete|link" {
				break
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatal("the page never finished loading")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Raise the prompt. It only shows once per browser session, so this
	// has to be the first external protocol the page asks for.
	invoke := exec.Command(psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", script, fmt.Sprintf("%d", main), "DEEPLINK")
	out, invokeErr := invoke.CombinedOutput()
	if invokeErr != nil {
		t.Fatalf("the accessibility invoke failed: %v (%s)", invokeErr, strings.TrimSpace(string(out)))
	}

	prompt := uintptr(0)
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, w := range guardWindows() {
			if !w.chromeWidget || !w.visible || w.hasCaption {
				continue
			}
			if w.owner != main {
				continue
			}
			if externalPromptMatches(w.rect, guardWindowRect(main)) {
				prompt = w.hwnd
				break
			}
		}
		if prompt != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if prompt == 0 {
		t.Skip("the prompt did not appear; the browser may have refused the scheme")
	}

	// The guard has to close it without stealing the focus.
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		gone := true
		for _, w := range guardWindows() {
			if w.hwnd == prompt {
				gone = false
				break
			}
		}
		if gone {
			// The browser must still be there.
			pids, _ := profileProcessIDs(dir)
			if len(pids) == 0 {
				t.Fatal("the managed browser died with the prompt")
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the external protocol prompt was not cancelled")
}

// guardWindowRect returns the rectangle of a top-level window.
func guardWindowRect(hwnd uintptr) guardRect {
	for _, w := range guardWindows() {
		if w.hwnd == hwnd {
			return w.rect
		}
	}
	return guardRect{}
}
