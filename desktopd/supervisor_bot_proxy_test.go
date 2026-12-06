package desktopd

import (
	"strings"
	"testing"
)

// A bot browser gets the proxy of its own. The container's proxy stays the
// owner's route, and a bot proxy that is not usable falls back to the
// container's instead of leaving the bot without any route at all.
func TestSupervisorBotBrowserUsesItsOwnProxy(t *testing.T) {
	out := runSupervisorPython(t, `
def server_flag(flags):
    for flag in flags:
        if flag.startswith("--proxy-server="):
            return flag.split("=", 1)[1]
    return ""
print(server_flag(sup.browser_proxy_flags("http://10.0.0.9:19201")))
print(server_flag(sup.browser_proxy_flags("http://user:pw@10.0.0.9:19201")))
print(server_flag(sup.browser_proxy_flags("socks5://10.0.0.9:1080")))
print(server_flag(sup.browser_proxy_flags("http://10.0.0.9")))
for name in ("https_proxy", "HTTPS_PROXY", "http_proxy", "HTTP_PROXY"):
    os.environ.pop(name, None)
print(repr(server_flag(sup.browser_proxy_flags(""))))
print(repr(server_flag(sup.browser_proxy_flags("http://10.0.0.9:19201"))))
`, "http_proxy=http://172.17.0.2:18082")
	want := strings.Join([]string{
		"http://10.0.0.9:19201",
		"http://10.0.0.9:19201",
		"http://172.17.0.2:18082",
		"http://172.17.0.2:18082",
		"''",
		"'http://10.0.0.9:19201'",
	}, "\n")
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// The bot's browser and the owner's browser are two Chromium processes: the
// bot's one goes through the bot's own entry, the owner's one keeps the
// container's route. The bot's traffic must not be told apart from the
// owner's by the exit proxy.
func TestSupervisorBotBrowserArgvDoesNotShareTheOwnerRoute(t *testing.T) {
	out := runSupervisorPython(t, `
def server_flag(argv):
    for flag in argv:
        if flag.startswith("--proxy-server="):
            return flag
    return ""
owner = sup.browser_argv("/owner", 18020)
bot = sup.browser_argv("/bot", 18021, bot=True, proxy="http://10.0.0.9:19201")
print(server_flag(owner))
print(server_flag(bot))
`, "http_proxy=http://172.17.0.2:18082")
	want := "--proxy-server=http://172.17.0.2:18082\n--proxy-server=http://10.0.0.9:19201"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Ensuring a bot stores the proxy it was given, and ensuring it again
// without a proxy clears it: a bot with no entry of its own shares the
// container's proxy with the owner's browser.
func TestSupervisorEnsureBotStoresItsOwnProxy(t *testing.T) {
	out := runSupervisorPython(t, `
bot = "ab" * 8 + "11" * 8
sup.in_tool_workspace = lambda: False
sup.ensure_gates = lambda: None
sup.ensure_watch = lambda key, display: None
sup.ensure_bot_panel = lambda key, display: None
sup.desktop_running = lambda key: True
sup.profile_for = lambda key, display: None
sup.touch_bot_file = lambda *a, **k: None
sup.ensure_bot(bot, "http://10.0.0.9:19201")
print(sup.stored_bot_proxy(bot))
print(sup.load_registry()["users"][bot]["proxy"])
sup.ensure_bot(bot)
print(repr(sup.stored_bot_proxy(bot)))
print("proxy" in sup.load_registry()["users"][bot])
`, botOwner)
	want := "http://10.0.0.9:19201\nhttp://10.0.0.9:19201\n''\nFalse"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Chromium reads --proxy-server only when it starts, so a changed route needs
// a new browser process. The running command line decides, not the registry:
// a bot that was started before it had a proxy of its own has to be restarted
// once, and a second set with the same route must not bounce it again.
func TestSupervisorSetBotProxyRestartsTheBrowserOnlyOnChange(t *testing.T) {
	out := runSupervisorPython(t, `
bot = "ab" * 8 + "11" * 8
sup.save_registry({"users": {bot: {"display": 21, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
current = {"proxy": "http://10.0.0.9:19201"}
sup.profile_for = lambda key, display: tmp / "profile"
sup.browser_pid = lambda profile: 6001
sup.browser_proxy_of = lambda profile: current["proxy"]
restarts = []
def restart(key, display, proxy):
    current["proxy"] = sup.proxy_flag_value(proxy)
    restarts.append(proxy)
sup.restart_bot_browser = restart
sup.set_bot_proxy(bot, "http://10.0.0.9:19202")
sup.set_bot_proxy(bot, "http://10.0.0.9:19202")
print(restarts)
print(sup.stored_bot_proxy(bot))
print(sup.bot_proxy_changed(bot, 21, "http://10.0.0.9:19202"))
print(sup.bot_proxy_changed(bot, 21, "http://10.0.0.9:19203"))
`, botOwner)
	want := "['http://10.0.0.9:19202']\nhttp://10.0.0.9:19202\nFalse\nTrue"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A container that restarts takes the bot screens back without the host
// handing the route over again: the bot keeps the proxy stored in the
// registry, so it does not fall back to the owner's route.
func TestSupervisorBootRestoreKeepsTheBotProxy(t *testing.T) {
	out := runSupervisorPython(t, `
owner = "ab" * 8
bot = owner + "11" * 8
sup.save_registry({"users": {
    owner: {"display": 20, "token": "aa" * 16},
    bot: {"display": 21, "token": "bb" * 16, "bot": True, "proxy": "http://10.0.0.9:19201"},
}})
sup.ensure = lambda key: {"display": ":20"}
calls = []
sup.ensure_bot = lambda key, proxy="": calls.append((key[-2:], proxy))
sup.bot_file_age = lambda key, name: 0
out = sup.boot_restore()
print(calls)
print(out["restored"])
`, botOwner)
	want := "[('11', 'http://10.0.0.9:19201')]\n['" + strings.Repeat("ab", 8) + "', '" + strings.Repeat("ab", 8) + strings.Repeat("11", 8) + "']"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// The host hands a bot its proxy with two commands: ensure opens the screen
// and carries the route, bot-proxy changes the route of a screen that is
// already open. Both refuse a key that is not a bot of this container.
func TestSupervisorBotProxyCLI(t *testing.T) {
	out := runSupervisorPython(t, `
import io, contextlib
owner = "ab" * 8
bot = owner + "11" * 8
sup.save_registry({"users": {bot: {"display": 21, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.profile_for = lambda key, display: tmp / "profile"
sup.browser_pid = lambda profile: None
buffer = io.StringIO()
with contextlib.redirect_stdout(buffer):
    code = sup.main(["desktop_supervisor.py", "bot-proxy", bot, "http://10.0.0.9:19201"])
print(code, sup.stored_bot_proxy(bot))
with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
    refused = sup.main(["desktop_supervisor.py", "bot-proxy", owner, "http://10.0.0.9:19201"])
    bad = sup.main(["desktop_supervisor.py", "bot-proxy", "zz", "http://10.0.0.9:19201"])
print(refused, bad)
`, botOwner)
	want := "0 http://10.0.0.9:19201\n2 2"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// The host opens a bot's screen with the proxy URL of the bot's own entry.
// The command carries the URL only when the bot has an entry; without one
// the screen follows the container's route.
func TestSupervisorEnsureCLICarriesTheProxy(t *testing.T) {
	out := runSupervisorPython(t, `
import io, contextlib
owner = "ab" * 8
bot = owner + "11" * 8
calls = []
sup.ensure = lambda key, proxy="": calls.append((key[-2:], proxy)) or {"display": ":21", "cdp_port": 19020, "token": "bb" * 16}
with contextlib.redirect_stdout(io.StringIO()):
    code = sup.main(["desktop_supervisor.py", "ensure", bot, "http://10.0.0.9:19201"])
    plain = sup.main(["desktop_supervisor.py", "ensure", bot])
print(code, plain)
print(calls)
`, botOwner)
	want := "0 0\n[('11', 'http://10.0.0.9:19201'), ('11', '')]"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}
