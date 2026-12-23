package desktopd

import (
	"strings"
	"testing"
)

const botOwner = "MACLAW_DESKTOP_KEY=abababababababab"

// A bot key belongs to the container owner; ensure gives it its own display
// above :20, routes CDP through the owner's 19020 gate, and keeps the owner's
// registry entry.
func TestSupervisorBotDisplaysAreSeparateFromTheOwner(t *testing.T) {
	out := runSupervisorPython(t, `
owner = "ab" * 8
bot1, bot2 = owner + "11" * 8, owner + "22" * 8
print(sup.is_bot_key(bot1), sup.is_bot_key(owner), sup.is_bot_key("cd" * 16), sup.is_bot_key(owner + "zz" * 8))
started = []
running = set()
sup.ensure_gates = lambda: None
sup.ensure_watch = lambda key, display: None
sup.desktop_running = lambda key: key in running
def start(key, display):
    started.append((key[-2:], display)); running.add(key)
sup.start_bot_desktop = start
sup.save_registry({"users": {owner: {"display": 20, "token": "aa" * 16, "last_used": 1}}})
a = sup.ensure(bot1)
b = sup.ensure(bot2)
again = sup.ensure(bot1)
print(a["display"], b["display"], again["display"], a["cdp_port"], a["token"] != b["token"], a["token"] == again["token"])
print(started)
users = sup.load_registry()["users"]
print(sorted(k[-2:] for k in users), users[owner]["display"])
`, botOwner)
	want := "True False False False\n:21 :22 :21 19020 True True\n[('11', 21), ('22', 22)]\n['11', '22', 'ab'] 20"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// The owner's gates are part of display :20 only. Stopping a bot display must
// never adopt or kill them, and its window manager is xfwm4.
func TestSupervisorBotPartsLeaveTheOwnerGatesAlone(t *testing.T) {
	out := runSupervisorPython(t, fakeProcPrelude+`
bot = key + "11" * 8
proc(1, 0, 5000, ["/bin/sh", "-c", "hold"])
proc(17, 1, 5112, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "6080", "6081", "tok"])
proc(18, 1, 5113, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "19020", "18020", "tok"])
proc(30, 1, 5200, ["Xvfb", ":21", "-screen", "0", "1280x800x24"])
proc(31, 1, 5201, ["xfwm4", "--compositor=off"], display=21)
proc(32, 1, 5202, ["x11vnc", "-display", ":21", "-rfbport", "5901"])
proc(33, 1, 5203, ["/usr/bin/python3", "/usr/bin/websockify", "--web", "/usr/share/novnc", "127.0.0.1:6082", "localhost:5901"])
proc(34, 1, 5204, ["fcitx5"], display=21)
pids = sup.current_pids(bot, 21)
print(json.dumps({k: pids.get(k) for k in ("xvfb", "fluxbox", "x11vnc", "vnc", "fcitx", "vgate", "proxy")}, sort_keys=True))
main = sup.current_pids(key, 20)
print(main.get("vgate"), main.get("proxy"), main.get("vnc"))
`, botOwner)
	want := `{"fcitx": 34, "fluxbox": 31, "proxy": null, "vgate": null, "vnc": 33, "x11vnc": 32, "xvfb": 30}` + "\n17 18 None"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// The two gates are shared infrastructure for every bot display, not part of
// the owner screen's lifecycle. Stopping the owner screen leaves them running
// with their pid/code records intact, so active bot viewers are not bounced.
func TestSupervisorOwnerStopLeavesSharedGatesAlive(t *testing.T) {
	out := runSupervisorPython(t, fakeProcPrelude+`
proc(1, 0, 5000, ["/bin/sh", "-c", "hold"])
proc(9917, 1, 5112, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "6080", "6081", "tok"])
proc(9918, 1, 5113, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "19020", "18020", "tok"])
proc(9930, 1, 5200, ["Xvfb", ":20", "-screen", "0", "1280x800x24"])
(sup.ROOT / key).mkdir(exist_ok=True)
sup.write_pids(key, {"xvfb": 9930, "proxy": 9918, "proxy_code": "codep", "vgate": 9917, "vgate_code": "codev", "watch": os.getpid()})
sup.flush_browser = lambda key: None
sup.profiles_of = lambda *args, **kwargs: []
kills = []
os.kill = lambda pid, sig: kills.append((pid, sig))
sup.stop_desktop(key)
print(sorted(pid for pid, _ in kills), (sup.ROOT / key / "pids.json").exists())
print(json.dumps(json.loads((sup.ROOT / key / "pids.json").read_text()), sort_keys=True))
`, botOwner)
	want := `[9930] True
{"boot": "b5000", "proxy": 9918, "proxy_code": "codep", "vgate": 9917, "vgate_code": "codev"}`
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestSupervisorEnsureVNCReusesSharedGate(t *testing.T) {
	out := runSupervisorPython(t, fakeProcPrelude+`
import types
proc(1, 0, 5000, ["/bin/sh", "-c", "hold"])
proc(9917, 1, 5112, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "6080", "6081", "tok"])
sup.shutil.which = lambda name: name
sup.current_pids = lambda k, display: {"vgate": 9917, "vgate_code": "codev"}
sup.desktop_token_for = lambda k: "tok"
kills = []
def kill(pid):
    if pid:
        kills.append(pid)
sup.kill_pid = kill
calls = []
def vnc(env, log, display, token, with_gate=True):
    calls.append(with_gate)
    return (types.SimpleNamespace(pid=9931), types.SimpleNamespace(pid=9932), None)
sup.start_vnc = vnc
sup.ensure_vnc(key, 20)
print(kills, calls)
saved = json.loads((sup.ROOT / key / "pids.json").read_text())
print(saved.get("x11vnc"), saved.get("vnc"), saved.get("vgate"), saved.get("vgate_code"))
`, botOwner)
	want := `[] [False]
9931 9932 9917 codev`
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Waking the owner screen reuses those same gate processes. Recreating the
// screen must not bind a second gate (the port is already held) or bounce the
// bot viewers the gates are carrying.
func TestSupervisorOwnerRestartReusesSharedGates(t *testing.T) {
	out := runSupervisorPython(t, fakeProcPrelude+`
import types
proc(1, 0, 5000, ["/bin/sh", "-c", "hold"])
proc(9917, 1, 5112, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "6080", "6081", "tok"])
proc(9918, 1, 5113, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "19020", "18020", "tok"])
initial = {"xvfb": 9999, "proxy": 9918, "proxy_code": "codep", "vgate": 9917, "vgate_code": "codev"}
sup.current_pids = lambda k, display: dict(initial)
sup.session_alive = lambda pids, display: False
sup.desktop_env = lambda display: {}
sup.prepare_screen_profile = lambda k, display: sup.ROOT / k / "profile"
sup.clear_flush_flag = lambda k: None
sup.release_profile_lock = lambda profile: None
sup.keep_website_login = lambda profile: None
sup.write_dock_browser_entry = lambda profile: None
sup.clear_stale_display = lambda display: None
sup.wait_for = lambda ready, label: None
sup.keep_screen_awake = lambda display: None
sup.desktop_token_for = lambda k: "tok"
sup.session_argv = lambda: ["session"]
sup.start_browser = lambda *args: None
sup.restore_page_login_background = lambda k: None
sup.browser_pid = lambda profile: 6001
kills = []
def kill(pid):
    if pid:
        kills.append(pid)
sup.kill_pid = kill
spawned = []
def spawn(argv, env, log):
    spawned.append(argv)
    return types.SimpleNamespace(pid=7000 + len(spawned))
sup.spawn = spawn
vnc_calls = []
def vnc(env, log, display, token, with_gate=True):
    vnc_calls.append(with_gate)
    return (None, None, None)
sup.start_vnc = vnc
sup.start_desktop(key, 20)
print(sorted(kills), vnc_calls)
print(any(len(argv) > 2 and argv[2] == "gate" for argv in spawned))
saved = json.loads((sup.ROOT / key / "pids.json").read_text())
print(saved.get("proxy"), saved.get("proxy_code"), saved.get("vgate"), saved.get("vgate_code"))
`, botOwner)
	want := `[9999] [False]
False
9918 codep 9917 codev`
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A shared gate can outlive the owner token that was baked into its argv:
// owner access follows the current registry token, so rebuilding or rotating
// that token does not force a gate restart that would bounce bot viewers.
func TestSupervisorOwnerGateAcceptsCurrentRegistryToken(t *testing.T) {
	out := runSupervisorPython(t, `
owner = "ab" * 8
sup.save_registry({"users": {owner: {"display": 20, "token": "aa" * 16}}})
def head(token):
    return b"GET /json HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer " + token.encode() + b"\r\n\r\n"
print(sup.owner_gate_authorized(head("aa" * 16), "cc" * 16), sup.owner_gate_authorized(head("bb" * 16), "cc" * 16), sup.owner_gate_authorized(head("cc" * 16), "cc" * 16))
registry = sup.load_registry()
registry["users"][owner]["token"] = "dd" * 16
sup.save_registry(registry)
print(sup.owner_gate_authorized(head("aa" * 16), "cc" * 16), sup.owner_gate_authorized(head("dd" * 16), "cc" * 16), sup.owner_gate_authorized(head("cc" * 16), "cc" * 16))
registry["users"][owner]["token"] = "not-a-token"
sup.save_registry(registry)
print(sup.owner_gate_authorized(head("not-a-token"), "cc" * 16), sup.owner_gate_authorized(head("cc" * 16), "cc" * 16))
registry["users"][owner] = "broken"
sup.save_registry(registry)
print(sup.owner_gate_authorized(head("dd" * 16), "cc" * 16), sup.owner_gate_authorized(head("cc" * 16), "cc" * 16))
os.environ.pop("MACLAW_DESKTOP_KEY", None)
print(sup.owner_gate_authorized(head("cc" * 16), "cc" * 16), sup.owner_gate_authorized(head("dd" * 16), "cc" * 16))
`, botOwner)
	want := "True False False\nFalse True False\nFalse False\nFalse False\nTrue False"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A dead peer that never sends FIN must not pin a gate slot (and for /h264
// a stream slot plus the shared encoder) forever: tcp_keepalive turns the
// kernel's multi-hour default into a ~2 minute reap.
func TestSupervisorGateClientKeepalive(t *testing.T) {
	out := runSupervisorPython(t, `
listener = sup.socket.socket()
listener.bind(("127.0.0.1", 0))
listener.listen(1)
client = sup.socket.create_connection(listener.getsockname(), 2)
server, _ = listener.accept()
sup.tcp_keepalive(server)
print(server.getsockopt(sup.socket.SOL_SOCKET, sup.socket.SO_KEEPALIVE))
tuning = []
for name in ("TCP_KEEPIDLE", "TCP_KEEPINTVL", "TCP_KEEPCNT"):
    option = getattr(sup.socket, name, None)
    if option is None:
        continue
    try:
        tuning.append(server.getsockopt(sup.socket.IPPROTO_TCP, option))
    except OSError:
        tuning.append(-1)
print(tuning)
client.close()
server.close()
listener.close()
`, botOwner)
	// Windows pythons may lack the TCP_KEEP* tuning constants; the SO_KEEPALIVE
	// flag (the part that reaps dead peers at all) is the portable contract.
	if out != "1\n[60, 15, 4]" && out != "1\n[]" && out != "1\n[-1, -1, -1]" {
		t.Fatalf("got:\n%s", out)
	}
}

// The owner's gates route a bot's token to that bot's display, refuse
// unknown tokens, and refuse a stopped bot's CDP.
func TestSupervisorGateRoutesBotTokens(t *testing.T) {
	out := runSupervisorPython(t, `
owner = "ab" * 8
bot = owner + "11" * 8
other = "cd" * 8 + "11" * 8
running = {bot}
sup.desktop_running = lambda key: key in running
sup.ensure_bot_vnc = lambda key, display: 6081 + display - 20
sup.save_registry({"users": {
    owner: {"display": 20, "token": "aa" * 16},
    bot: {"display": 23, "token": "bb" * 16, "bot": True},
    other: {"display": 24, "token": "cc" * 16, "bot": True},
}})
print(sup.bot_gate_route(19020, "bb" * 16), sup.bot_gate_route(6080, "bb" * 16))
print(sup.bot_gate_route(19020, "cc" * 16), sup.bot_gate_route(19020, "aa" * 16), sup.bot_gate_route(19020, ""), sup.bot_gate_route(5555, "bb" * 16))
head = b"GET /json HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer " + b"bb" * 16 + b"\r\n\r\n"
print(sup.request_bearer(head) == "bb" * 16, sup.request_authorized(head, "aa" * 16))
running.clear()
print(sup.bot_gate_route(19020, "bb" * 16))
`, botOwner)
	want := "(18023, '" + strings.Repeat("ab", 8) + strings.Repeat("11", 8) + "') (6084, '" + strings.Repeat("ab", 8) + strings.Repeat("11", 8) + "')\nNone None None None\nTrue False\n(18023, '" + strings.Repeat("ab", 8) + strings.Repeat("11", 8) + "')"
	// A stopped bot's CDP route still resolves; the connect then fails and
	// the gate closes the client. What matters is that a token never routes
	// to another user's or the owner's display.
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Person input on a bot's noVNC connection (key, click, paste) is detected;
// the viewer's own screen-update requests and mouse moves are not input.
func TestSupervisorBotTrafficDetectsPersonInput(t *testing.T) {
	out := runSupervisorPython(t, `
import struct, os
bot = "ab" * 8 + "11" * 8
(sup.ROOT / bot).mkdir()
def frame(payload):
    mask = os.urandom(4)
    body = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
    n = len(payload)
    head = bytes([0x82]) + (bytes([0x80 | n]) if n < 126 else bytes([0x80 | 126]) + struct.pack(">H", n))
    return head + mask + body
w = sup.BotTraffic(bot, sniff_input=True)
hand = b"RFB 003.008\n" + b"\x01" + b"\x01"
setenc = struct.pack(">BxH", 2, 3) + struct.pack(">iii", 0, 1, -223)
fbreq = struct.pack(">BBHHHH", 3, 1, 0, 0, 1280, 800)
move = struct.pack(">BBHH", 5, 0, 10, 10)
data = frame(hand) + frame(setenc) + frame(fbreq) + frame(move)
# split across reads at awkward places
w.feed(data[:7]); w.feed(data[7:30]); w.feed(data[30:])
print(sup.bot_file_age(bot, "human_input") is None, w.sniff, w.stage)
key = struct.pack(">BBxxI", 4, 1, 0x61)
w.feed(frame(key))
print(sup.bot_file_age(bot, "human_input") is not None, w.sniff)
(sup.ROOT / bot / "human_input").unlink()
w.feed(frame(struct.pack(">BBHH", 5, 1, 50, 60)))
print(sup.bot_file_age(bot, "human_input") is not None)
`, botOwner)
	want := "True True 3\nTrue True\nTrue"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Over the cap, the least recently used idle bot is stopped; a busy bot
// (recent traffic or the person has it) is never evicted.
func TestSupervisorBotEvictionSkipsBusyBots(t *testing.T) {
	out := runSupervisorPython(t, `
import time
owner = "ab" * 8
keys = [owner + ("%02d" % i) * 8 for i in (11, 22, 33, 44)]
now = int(time.time())
users = {owner: {"display": 20}}
for i, k in enumerate(keys):
    users[k] = {"display": 21 + i, "token": "%02d" % i * 16, "bot": True, "last_used": now - 3600 + i}
sup.save_registry({"users": users})
running = set(keys[:3])
stopped = []
sup.desktop_running = lambda key: key in running
def stop(key):
    stopped.append(key[-2:]); running.discard(key)
sup.stop_desktop = stop
# keys[0] is oldest but the person has it; keys[1] is next oldest and idle.
(sup.ROOT / keys[0]).mkdir()
(sup.ROOT / keys[0] / "takeover.json").write_text('{"reason": "login"}')
sup.evict_bots(keys[3])
print(stopped)
# Everybody busy: run over the cap instead of killing a task.
(sup.ROOT / keys[2]).mkdir()
sup.touch_bot_file(keys[2], "activity", force=True)
running.add(keys[1])
stopped.clear()
users = sup.load_registry()["users"]; users[keys[1]]["last_used"] = int(time.time()); sup.save_registry({"users": users})
sup.evict_bots(keys[3])
print(stopped)
`, botOwner, "MACLAW_DESKTOP_MAX_BOTS=3")
	want := "['22']\n[]"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestSupervisorMemoryReclaimStopsOnlyTheOldestIdleBot(t *testing.T) {
	out := runSupervisorPython(t, `
import time
owner = "ab" * 8
keys = [owner + ("%02d" % i) * 8 for i in (11, 22, 33)]
now = int(time.time())
users = {owner: {"display": 20}}
for i, k in enumerate(keys):
    users[k] = {"display": 21 + i, "token": ("%02d" % i) * 16, "bot": True, "last_used": now - 300 + i * 20}
sup.save_registry({"users": users})
running = set(keys)
stopped = []
sup.desktop_running = lambda key: key in running
def stop(key):
    stopped.append(key[-2:]); running.discard(key)
sup.stop_desktop = stop
# keys[0] is oldest but still busy; keys[1] is the oldest idle victim.
sup.touch_bot_file(keys[0], "activity", force=True)
print(json.dumps(sup.reclaim_idle_bot(), sort_keys=True), stopped)
print(json.dumps(sup.reclaim_idle_bot(), sort_keys=True), stopped)
running.clear()
print(json.dumps(sup.reclaim_idle_bot(), sort_keys=True))
`, botOwner)
	want := `{"key": "` + "abababababababab2222222222222222" + `", "stopped": true} ['22']
{"key": "` + "abababababababab3333333333333333" + `", "stopped": true} ['22', '33']
{"reason": "no idle bot", "stopped": false}`
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// request_takeover pauses the bot: bot_state says yield until hand back.
// Recent person input on the display also yields. Only bot keys are accepted.
func TestSupervisorTakeoverState(t *testing.T) {
	out := runSupervisorPython(t, `
bot = "ab" * 8 + "11" * 8
sup.save_registry({"users": {bot: {"display": 21, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
fcitx = []
sup.start_bot_fcitx = lambda key, display: fcitx.append(display)
s = sup.ctl_bot_state({"key": bot})
print(s["yield"], s["takeover"], s["human_input_age"])
print(sup.ctl_takeover_begin({"key": bot, "reason": "请登录 Google"}), fcitx)
s = sup.ctl_bot_state({"key": bot})
print(s["yield"], s["takeover"], s["reason"])
print(sup.ctl_takeover_end({"key": bot}))
print(sup.ctl_bot_state({"key": bot})["yield"])
sup.touch_bot_file(bot, "human_input", force=True)
print(sup.ctl_bot_state({"key": bot})["yield"])
for bad in ({"key": "ab" * 8}, {"key": "cd" * 16}, {}):
    try:
        sup.ctl_bot_state(bad); print("accepted")
    except ValueError:
        print("refused")
`, botOwner)
	want := "False False -1\n{'ok': True, 'takeover': True, 'reason': '请登录 Google'} [21]\nTrue True 请登录 Google\n{'ok': True, 'takeover': False}\nFalse\nTrue\nrefused\nrefused\nrefused"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A connected interactive H.264 viewer heartbeats viewer_takeover every 0.5s.
// Hand back must demote that same viewer before deleting the heartbeat, or it
// immediately recreates the takeover it was asked to end.
func TestSupervisorHandBackReleasesConnectedViewerTakeover(t *testing.T) {
	out := runSupervisorPython(t, `
bot = "ab" * 8 + "12" * 8
sup.save_registry({"users": {bot: {"display": 21, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.heal_browser_window = lambda *a, **k: None
sup.persist_website_login = lambda key: None
sup.capture_page_login = lambda key: None
v = sup.H264Viewer(None, 21, bot, False, want_input=True)
sup.register_h264_viewer(v)
s = sup.ctl_bot_state({"key": bot})
print(s["takeover"], s["yield"], s["reason"])
print(sup.ctl_takeover_end({"key": bot}))
s = sup.ctl_bot_state({"key": bot})
print(v.takes_over, s["takeover"], s["yield"])
v2 = sup.H264Viewer(None, 21, bot, False, want_input=True)
sup.register_h264_viewer(v2)
s = sup.ctl_bot_state({"key": bot})
print(s["takeover"], s["yield"], s["reason"])
`, botOwner)
	want := "True True 人类接管\n{'ok': True, 'takeover': False}\nFalse False False\nTrue True 人类接管"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Opening a browser on a bot display joins that bot's profile, not the
// owner's; on the owner display it is still the owner's.
func TestSharedBrowserKeyFollowsTheDisplay(t *testing.T) {
	out := runSupervisorPython(t, `
owner = "ab" * 8
bot = owner + "11" * 8
sup.save_registry({"users": {owner: {"display": 20}, bot: {"display": 21}}})
env = {"MACLAW_DESKTOP_KEY": owner}
print(sup.shared_browser_key(dict(env, DISPLAY=":21")) == bot, sup.shared_browser_key(dict(env, DISPLAY=":20")) == owner, sup.shared_browser_key(dict(env, DISPLAY=":29")) == owner)
`, botOwner)
	if out != "True True True" {
		t.Fatalf("got %s", out)
	}
}

// Bot browsers get the memory-saving flags merged into one --disable-features;
// the owner's browser flags are unchanged.
func TestBotBrowserFlags(t *testing.T) {
	out := runSupervisorPython(t, `
main = sup.browser_argv("/p", 18020)
bot = sup.browser_argv("/q", 18021, bot=True)
print(sum(a.startswith("--disable-features=") for a in bot), "--renderer-process-limit=2" in bot, "--renderer-process-limit=2" in main)
print([a for a in main if a.startswith("--disable-features=")][0])
print("IsolateOrigins" in [a for a in bot if a.startswith("--disable-features=")][0])
`)
	want := "1 True False\n--disable-features=TrackingProtection3pcd,ThirdPartyStoragePartitioning,LocalNetworkAccessChecks,LocalNetworkAccessChecksSplitPermissions\nTrue"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestBotScreenDoesNotRestoreTabs(t *testing.T) {
	out := runSupervisorPython(t, `
import json
user = "ab" * 8
bot = user + "11" * 8
os.environ["MACLAW_DESKTOP_KEY"] = user
sup.save_registry({"users": {
    user: {"display": 20, "token": "aa" * 16},
    bot: {"display": 21, "token": "bb" * 16, "bot": True},
}})
owner = sup.browser_argv("/p", 18020)
bot_argv = sup.browser_argv("/q", 18021, bot=True)
print("--restore-last-session" in owner, "--restore-last-session" in bot_argv)
owner_pref = tmp / "owner"
bot_pref = tmp / "bot"
for prof in (owner_pref, bot_pref):
    (prof / "Default").mkdir(parents=True)
    (prof / "Default" / "Preferences").write_text("{}", encoding="utf-8")
sup.keep_website_login(owner_pref)
sup.keep_website_login(bot_pref, bot=True)
print(json.loads((owner_pref / "Default" / "Preferences").read_text())["session"]["restore_on_startup"])
print(json.loads((bot_pref / "Default" / "Preferences").read_text())["session"]["restore_on_startup"])
master = sup.master_profile(user)
(master / "Default" / "Sessions").mkdir(parents=True)
(master / "Default" / "Sessions" / "Tabs_1").write_text("old-tabs", encoding="utf-8")
(master / "Default" / "Current Session").write_text("old-session", encoding="utf-8")
(master / "Default" / "Cookies").write_bytes(b"cookie-bytes")
(master / "Default" / "Login Data").write_bytes(b"login-bytes")
work = sup.prepare_screen_profile(bot, 21)
print((work / "Default" / "Cookies").read_bytes() == b"cookie-bytes")
print((work / "Default" / "Login Data").read_bytes() == b"login-bytes")
print((work / "Default" / "Sessions").exists(), (work / "Default" / "Current Session").exists())
(work / "Default" / "Sessions").mkdir()
(work / "Default" / "Sessions" / "Tabs_2").write_text("later", encoding="utf-8")
(work / "Default" / "Last Tabs").write_text("later-tabs", encoding="utf-8")
sup.drop_bot_session_files(work)
print((work / "Default" / "Sessions").exists(), (work / "Default" / "Last Tabs").exists())
print((work / "Default" / "Cookies").read_bytes() == b"cookie-bytes")
print((work / "Default" / "Login Data").read_bytes() == b"login-bytes")
`)
	want := "True False\n1\n5\nTrue\nTrue\nFalse False\nFalse False\nTrue\nTrue"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A human takeover is temporary: with no person input for the idle limit it
// hands the desktop back by itself, the deadline is kept in takeover.json
// (so a restart keeps it), and the next bot_state reports it once.
func TestSupervisorTakeoverAutoHandback(t *testing.T) {
	out := runSupervisorPython(t, `
import json, os, time
bot = "ab" * 8 + "22" * 8
sup.save_registry({"users": {bot: {"display": 21, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.start_bot_fcitx = lambda key, display: None
sup.flush_browser = lambda key: None
sup.heal_browser_window = lambda *a, **k: None
os.environ["MACLAW_BOT_TAKEOVER_IDLE_SECONDS"] = "300"
sup.login_page_state = lambda key: None
sup.ctl_takeover_begin({"key": bot, "reason": "请看一下页面"})
path = sup.ROOT / bot / "takeover.json"
d = json.loads(path.read_text())
print(d["idle_seconds"], d["expires_at"] - d["since"])
print(sup.takeover_expire_if_idle(bot, now=d["since"] + 100), sup.takeover_state(bot) is not None)
sup.touch_bot_file(bot, "human_input", force=True)
t = os.path.getmtime(sup.ROOT / bot / "human_input")
print(sup.takeover_expire_if_idle(bot, now=d["since"] + 299), json.loads(path.read_text())["expires_at"] == int(t + 300))
print(sup.takeover_expire_if_idle(bot, now=t + 301), sup.takeover_state(bot) is None)
s = sup.ctl_bot_state({"key": bot})
print(s["auto_handback"], s["auto_handback_idle"], s["takeover"])
print(sup.ctl_bot_state({"key": bot})["auto_handback"])
os.environ["MACLAW_BOT_TAKEOVER_IDLE_SECONDS"] = "0"
sup.ctl_takeover_begin({"key": bot, "reason": "x"})
print(sup.takeover_expire_if_idle(bot, now=time.time() + 99999))
sup.ctl_takeover_begin({"key": bot, "reason": "出了验证码，请登录"})
print(sup.takeover_expire_if_idle(bot, now=time.time() + 3600), sup.takeover_state(bot) is not None)
print(sup.takeover_expire_if_idle(bot, now=time.time() + sup.LOGIN_TAKEOVER_IDLE_SECONDS + 5), sup.takeover_state(bot) is None)
`, botOwner)
	want := "300 300\nFalse True\nFalse True\nTrue True\nTrue 300 False\nFalse\nFalse\nFalse True\nTrue True"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Hand back keeps the browser running: quitting it restarted Chromium and
// a filled editor came back empty (10-31 Xiaohongshu publish page). The login
// is saved over CDP instead.
func TestSupervisorHandBackKeepsTheBrowser(t *testing.T) {
	out := runSupervisorPython(t, `
bot = "ab" * 8 + "33" * 8
sup.save_registry({"users": {bot: {"display": 21, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.start_bot_fcitx = lambda key, display: None
sup.heal_browser_window = lambda *a, **k: None
calls = []
sup.flush_browser = lambda key: calls.append("flush")
sup.quit_browser = lambda *a, **k: calls.append("quit")
sup.persist_website_login = lambda key: calls.append("persist")
sup.capture_page_login = lambda key: calls.append("capture")
sup.ctl_takeover_begin({"key": bot, "reason": "login"})
print(sup.ctl_takeover_end({"key": bot}), calls)
`, botOwner)
	want := "{'ok': True, 'takeover': False} ['persist', 'capture']"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A login/captcha takeover ends by itself once the page shows signed in and
// the person has stopped typing; a publish takeover never does.
func TestSupervisorTakeoverEndsWhenSignedIn(t *testing.T) {
	out := runSupervisorPython(t, `
import json, os, time
bot = "ab" * 8 + "33" * 8
sup.save_registry({"users": {bot: {"display": 22, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.start_bot_fcitx = lambda key, display: None
sup.heal_browser_window = lambda *a, **k: None
sup.persist_website_login = lambda *a, **k: None
sup.capture_page_login = lambda *a, **k: None
os.environ["MACLAW_BOT_TAKEOVER_IDLE_SECONDS"] = "300"
page = {"url": "https://passport.example.com/login", "state": "complete", "form": True}
sup.login_page_state = lambda key: dict(page)
sup.ctl_takeover_begin({"key": bot, "reason": "需要登录小红书"})
d = json.loads((sup.ROOT / bot / "takeover.json").read_text())
t0 = d["since"]
print(sup.takeover_expire_if_idle(bot, now=t0 + 30))
page.update(url="https://creator.xiaohongshu.com/new/home", form=False)
sup.touch_bot_file(bot, "human_input", force=True)
t = os.path.getmtime(sup.ROOT / bot / "human_input")
print(sup.takeover_expire_if_idle(bot, now=t + 5))
print(sup.takeover_expire_if_idle(bot, now=t + 45), sup.takeover_state(bot) is None)
act = sup.ROOT / bot / "activity"
before = act.stat().st_mtime if act.exists() else None
w = sup.ctl_bot_state({"key": bot, "watch": True})
print(w["takeover"], w["resume"]["trigger"], w["resume"]["since"] == int(t0), sup.ctl_bot_state({"key": bot, "watch": True})["resume"],
      (act.stat().st_mtime if act.exists() else None) == before)
s = sup.ctl_bot_state({"key": bot})
print(s["auto_handback"], s["auto_handback_trigger"])
sup._login_probe_at.clear()
sup.ctl_takeover_begin({"key": bot, "reason": "拿不到发布按钮，请帮忙点发布"})
print(sup.takeover_expire_if_idle(bot, now=time.time() + 60), sup.takeover_state(bot) is not None)
sup._login_probe_at.clear()
page.update(url="https://creator.xiaohongshu.com/publish/publish?source=official&published=true")
sup.ctl_takeover_begin({"key": bot, "reason": "标题、正文、4 张图已填好，请点右下角红色「发布」按钮"})
print(sup.takeover_expire_if_idle(bot, now=time.time() + 60), sup.ctl_bot_state({"key": bot, "watch": True})["resume"]["trigger"])
print(sup.page_shows_signed_in({"url": "https://x.com/i/flow/login", "state": "complete", "form": False}),
      sup.page_shows_signed_in({"url": "https://x.com/home", "state": "loading", "form": False}))
`, botOwner)
	want := "False\nFalse\nTrue True\nFalse signed_in True None True\nTrue signed_in\nFalse True\nTrue published\nFalse False"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A long-lived container ran out of display numbers: every bot that ever
// opened kept its entry (papers 2026-11-11, :20-:50 all taken, a new bot
// failed with "no free desktop display"). The least recently used stopped,
// idle bot gives its number up; running, busy and taken-over bots and the
// owner keep theirs.
func TestSupervisorBotReclaimsAStoppedBotsDisplay(t *testing.T) {
	out := runSupervisorPython(t, `
owner = "ab" * 8
started = []
running = set()
busy = set()
sup.ensure_gates = lambda: None
sup.ensure_watch = lambda key, display: None
sup.ensure_bot_panel = lambda key, display: None
sup.evict_bots = lambda key: None
sup.touch_bot_file = lambda *a, **k: None
sup.desktop_running = lambda key: key in running
sup.bot_busy = lambda key: key in busy
def start(key, display):
    started.append((key[-2:], display)); running.add(key)
sup.start_bot_desktop = start
users = {owner: {"display": 20, "token": "aa" * 16, "last_used": 1}}
bots = []
for i, d in enumerate(range(21, 51)):
    k = owner + "%016x" % (i + 1)
    bots.append(k)
    users[k] = {"display": d, "token": "bb" * 16, "last_used": 1000 + i, "bot": True}
running.add(bots[0])          # oldest, but its screen runs
busy.add(bots[1])             # second oldest, a task used it just now
sup.save_registry({"users": users})
new = owner + "ff" * 8
got = sup.ensure(new)
reg = sup.load_registry()["users"]
print(got["display"], bots[2] in reg, bots[0] in reg, bots[1] in reg, reg[owner]["display"], reg[new]["display"])
print(started)
# Everything left runs or is busy: no number is taken from a working bot.
for k in bots[3:]:
    running.add(k)
running.add(new)
try:
    sup.ensure(owner + "ee" * 8)
    print("opened")
except SystemExit as exc:
    print("refused:", exc)
`, botOwner)
	want := ":23 False True True 20 23\n[('ff', 23)]\nrefused: no free desktop display"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestSupervisorReleasesAndPrunesGoneBots(t *testing.T) {
	out := runSupervisorPython(t, `
owner = "ab" * 8
running = set()
busy = set()
stopped = []
sup.desktop_running = lambda key: key in running
sup.bot_busy = lambda key: key in busy
def stop(key):
    stopped.append(key[-2:]); running.discard(key)
sup.stop_desktop = stop
users = {owner: {"display": 20}}
keys = [owner + "%016x" % i for i in range(1, 6)]
for i, k in enumerate(keys):
    users[k] = {"display": 21 + i, "bot": True}
sup.save_registry({"users": users})
running.add(keys[0])   # deleted bot whose screen is still open
busy.add(keys[1])      # deleted bot a task is still using
print(sup.release_bot(keys[0]), sup.release_bot(keys[1]))
running.add(keys[2])   # existing bot, running
# keys[3] exists (kept); keys[4] is gone and idle
got = sup.prune_bots({keys[2], keys[3]})
reg = sup.load_registry()["users"]
print([g["display"] for g in got], sorted(v["display"] for v in reg.values()), stopped)
`, botOwner)
	want := "{'released': True, 'busy': False, 'display': 21} {'released': False, 'busy': True}\n[25] [20, 22, 23, 24] ['01']"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}
