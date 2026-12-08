package desktopd

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Chromium rewrites its own command line into one space-joined string (the
// process title). The route has to be read out of that line: a browser that
// looks like it has no route makes every check see a changed route, and the
// bot's browser is then killed and started again on every step.
func TestSupervisorBrowserProxyOfReadsChromiumProcessTitle(t *testing.T) {
	out := runSupervisorPython(t, `
proc = tmp / "proc"
(proc / "4242").mkdir(parents=True)
(proc / "4242" / "cmdline").write_bytes(
    b"/usr/lib/chromium/chromium --no-sandbox --user-data-dir=/bot/profile "
    b"--proxy-server=http://10.0.0.9:19201 --proxy-bypass-list=localhost")
(proc / "4243").mkdir(parents=True)
(proc / "4243" / "cmdline").write_bytes(
    b"/usr/lib/chromium/chromium\0--proxy-server=http://10.0.0.9:19202\0")
sup.PROC = proc
pids = {"collapsed": 4242, "separate": 4243}
sup.browser_pid = lambda profile: pids.get(profile, 0)
print(sup.browser_proxy_of("collapsed"))
print(sup.browser_proxy_of("separate"))
`, botOwner)
	want := "http://10.0.0.9:19201\nhttp://10.0.0.9:19202"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// The bubble that offers to restore the pages of a session that did not end
// cleanly covers the top right of the browser and eats the bot's clicks.
// Chromium 150 and newer hide it with --hide-crash-restore-bubble.
func TestSupervisorBrowserArgvHidesTheCrashRestoreBubble(t *testing.T) {
	out := runSupervisorPython(t, `
argv = sup.browser_argv("/bot", 18021, bot=True)
print("--hide-crash-restore-bubble" in argv)
`, botOwner)
	if out != "True" {
		t.Fatalf("the crash restore bubble is not hidden: %s", out)
	}
}

// A bot's screen is opened with the route of the bot's own entry. Without it
// the supervisor drops the bot's route and the browser leaves the machine by
// the owner's route, and every check sees a changed route and restarts the
// browser.
func TestBotEnsureArgsCarryTheBotProxy(t *testing.T) {
	svc := &Service{botProxies: map[string]*botProxyEntry{}}
	botUser := desktop.BotDesktopUser("alice", "bot1")
	svc.botProxies[botUser] = &botProxyEntry{Port: "19201", Addr: "172.17.0.1:19201", URL: "http://172.17.0.1:19201"}
	spec := Spec{TenantID: "t1", UserID: "alice", BotID: "bot1"}
	joined := strings.Join(svc.botEnsureArgs("maclaw-desktop-t1-alice", "key", spec), " ")
	if !strings.Contains(joined, "ensure key http://172.17.0.1:19201") {
		t.Fatalf("the bot's screen was opened without its own route: %s", joined)
	}
	owner := strings.Join(svc.botEnsureArgs("maclaw-desktop-t1-alice", "key", Spec{TenantID: "t1", UserID: "alice"}), " ")
	if strings.Contains(owner, "19201") {
		t.Fatalf("the owner's screen took the bot's route: %s", owner)
	}
}
