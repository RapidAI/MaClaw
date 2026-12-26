package desktopd

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// fakeProcPrelude builds a /proc look-alike under tmp and points the
// supervisor at it. proc(pid, ppid, start, argv, display) adds one process.
const fakeProcPrelude = `
sup.PROC = tmp / "proc"
sup.PROC.mkdir()
def proc(pid, ppid, start, argv, display=None, state="S"):
    d = sup.PROC / str(pid)
    d.mkdir()
    fields = [state, str(ppid)] + ["0"] * 17 + [str(start)] + ["0"] * 10
    (d / "stat").write_text("%d (%s) %s\n" % (pid, argv[0].rsplit("/", 1)[-1][:15], " ".join(fields)))
    (d / "cmdline").write_bytes(b"\0".join(a.encode() for a in argv) + b"\0")
    env = ["PATH=/usr/bin"] + (["DISPLAY=:%d" % display] if display is not None else [])
    (d / "environ").write_bytes(b"\0".join(e.encode() for e in env) + b"\0")
key = "ab" * 8
`

func TestSupervisorAdoptsDesktopPartsNobodyRecorded(t *testing.T) {
	out := runSupervisorPython(t, fakeProcPrelude+`
proc(1, 0, 5000, ["/bin/sh", "-c", "hold"])
# What a cut-off first ensure leaves: X, session, VNC and gates, no pids.json.
proc(14, 1, 5100, ["Xvfb", ":20", "-screen", "0", "1440x900x24"])
proc(15, 1, 5110, ["x11vnc", "-display", ":20", "-rfbport", "5900"])
proc(16, 1, 5111, ["/usr/bin/python3", "/usr/bin/websockify", "--web", "/usr/share/novnc", "127.0.0.1:6081", "localhost:5900"])
proc(17, 1, 5112, ["/usr/bin/python3", "/desktop_supervisor.py", "gate", "6080", "6081", "tok"])
proc(18, 1, 5120, ["dbus-daemon", "--session", "--nofork", "--nopidfile", "--address=unix:path=/tmp/.maclaw-dbus-20"])
proc(19, 1, 5121, ["/bin/sh", "/usr/bin/startxfce4"], display=20)
proc(25, 19, 5122, ["xfce4-session"], display=20)
# A websockify child serving one connection, and a dead x11vnc.
proc(300, 16, 6000, ["/usr/bin/python3", "/usr/bin/websockify", "--web", "/usr/share/novnc", "127.0.0.1:6081", "localhost:5900"])
proc(301, 1, 6001, ["x11vnc", "-display", ":20", "-rfbport", "5900"], state="Z")
# Another display's X server is not this desktop.
proc(40, 1, 5200, ["Xvfb", ":21"])
# pids.json from the second start: its pids are dead or now other processes.
(sup.ROOT / key).mkdir()
(sup.ROOT / key / "pids.json").write_text(json.dumps({"xvfb": 443, "x11vnc": 301, "vnc": 17, "fluxbox": 25}))
pids = sup.current_pids(key, 20)
print(json.dumps({k: pids.get(k) for k in ("xvfb", "x11vnc", "vnc", "vgate", "dbus", "fluxbox", "proxy")}, sort_keys=True))
print(sup.vnc_pair_alive(pids))
saved = json.loads((sup.ROOT / key / "pids.json").read_text())
print(saved["boot"], saved["x11vnc"])
`)
	lines := strings.Split(out, "\n")
	want := `{"dbus": 18, "fluxbox": 25, "proxy": null, "vgate": 17, "vnc": 16, "x11vnc": 15, "xvfb": 14}`
	if len(lines) != 3 || lines[0] != want || lines[1] != "True" || lines[2] != "b5000 15" {
		t.Fatalf("adopted pids:\n%s\nwant first line %s", out, want)
	}
	menu := runSupervisorPython(t, `
rows = [("0x0000002a", "终端", False), ("0x0000002b", "Plank", False)]
print("xfce4-panel" in " ".join(sup.dock_window_menu(sup.dock_window_rows([
    {"id": "0x0000002a", "title": "终端", "class": "Xfce4-terminal", "minimized": False},
    {"id": "0x0000002b", "title": "dock", "class": "Plank", "minimized": False},
    {"id": "0x0000002c", "title": "picker", "class": "maclaw-windows", "minimized": False},
]))))
print(sup.dock_window_action("关闭"), sup.dock_window_action("最小化"), sup.dock_window_action(""))
print("margin_bottom" in open("image/theme/xfwm4.xml", encoding="utf-8").read())
`)
	if menu != "False\nclose minimize activate\nTrue" {
		t.Fatalf("window switcher: %q", menu)
	}
}

func TestSupervisorIgnoresPidsFromBeforeTheContainerRestarted(t *testing.T) {
	out := runSupervisorPython(t, fakeProcPrelude+`
proc(1, 0, 9000, ["/bin/sh", "-c", "hold"])
proc(14, 1, 9100, ["/usr/bin/some-other-process"])
(sup.ROOT / key).mkdir()
f = sup.ROOT / key / "pids.json"
f.write_text(json.dumps({"xvfb": 14, "boot": "b5000"}))
print(sup.read_pids(key))
f.write_text(json.dumps({"xvfb": 14}))
print(sup.read_pids(key))
sup.write_pids(key, {"xvfb": 14, "boot": "b1"})
print(sup.read_pids(key), json.loads(f.read_text())["boot"])
print(sup.current_pids(key, 20))
`)
	want := "{}\n{'xvfb': 14}\n{'xvfb': 14} b9000\n{}"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestBrowserProxyFlagsFollowTheContainerProxy(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The case shadowing (lowercase empty vars under an uppercase value)
		// that feeds the lookup does not exist: Windows folds env names.
		t.Skip("POSIX case-sensitive proxy env shadowing is asserted")
	}
	out := runSupervisorPython(t, `
print(sup.browser_proxy_flags())
`, "HTTPS_PROXY=http://user:pw@172.17.0.1:18083", "NO_PROXY=localhost,127.0.0.1", "https_proxy=", "http_proxy=", "HTTP_PROXY=", "no_proxy=")
	want := "['--proxy-server=http://172.17.0.1:18083', '--proxy-bypass-list=localhost;127.0.0.1;<local>']"
	if out != want {
		t.Fatalf("got %s want %s", out, want)
	}
	out = runSupervisorPython(t, `
print(sup.browser_proxy_flags())
`, "HTTPS_PROXY=", "HTTP_PROXY=", "https_proxy=", "http_proxy=")
	if out != "[]" {
		t.Fatalf("no proxy: got %s", out)
	}
}

func TestCDPVersionRequestCarriesThePort(t *testing.T) {
	// Chromium builds webSocketDebuggerUrl from the Host header. Without the
	// port every CDP call before a stop went to port 80 and failed.
	out := runSupervisorPython(t, `
import socket, threading
srv = socket.socket()
srv.bind(("127.0.0.1", 0))
srv.listen(1)
port = srv.getsockname()[1]
def serve():
    conn, _ = srv.accept()
    req = conn.recv(4096).decode()
    host = [l.split(": ", 1)[1] for l in req.split("\r\n") if l.lower().startswith("host:")][0]
    body = json.dumps({"webSocketDebuggerUrl": "ws://%s/devtools/browser/x" % host}).encode()
    conn.sendall(b"HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n" % len(body) + body)
    conn.close()
threading.Thread(target=serve, daemon=True).start()
url = sup.http_json("127.0.0.1", port, "/json/version")["webSocketDebuggerUrl"]
print(sup.local_cdp_ws(url) == "ws://127.0.0.1:%d/devtools/browser/x" % port)
`)
	if out != "True" {
		t.Fatalf("CDP websocket URL lost its port: %s", out)
	}
}

func TestGoogleSignInCountOnDiskOnlyCountsSignInCookies(t *testing.T) {
	out := runSupervisorPython(t, `
import sqlite3
key = "ab" * 8
d = sup.ROOT / key / "profile" / "Default"
d.mkdir(parents=True)
c = sqlite3.connect(str(d / "Cookies"))
c.execute("create table cookies (host_key text, name text, encrypted_value blob)")
rows = [(".google.com", "SID"), (".google.com", "__Secure-1PSIDTS"), (".google.com", "NID"), ("accounts.google.com", "LSID"), (".example.com", "SID")]
c.executemany("insert into cookies values (?, ?, x'763130')", rows)
c.commit(); c.close()
print(sup.google_signin_on_disk(key), sup.google_signin_on_disk("cd" * 8))
`)
	if out != "2 0" {
		t.Fatalf("got %q", out)
	}
}

func TestBrowserStartTurnsOffBrowserSignIn(t *testing.T) {
	out := runSupervisorPython(t, `
prof = tmp / "profile"
(prof / "Default").mkdir(parents=True)
(prof / "Default" / "Preferences").write_text(json.dumps({"signin": {"allowed": True}, "session": {"restore_on_startup": 4}}))
sup.keep_website_login(prof)
d = json.loads((prof / "Default" / "Preferences").read_text())
print(d["signin"]["allowed"], d["signin"]["allowed_on_next_startup"], d["session"]["restore_on_startup"])
`)
	if out != "False False 4" {
		t.Fatalf("got %q", out)
	}
}

func TestBrowserStartDoesNotLandOnGoogle(t *testing.T) {
	out := runSupervisorPython(t, `
prof = tmp / "profile"
(prof / "Default").mkdir(parents=True)
sup.keep_website_login(prof)
fresh = json.loads((prof / "Default" / "Preferences").read_text())["session"]
sup.keep_website_login(prof, bot=True)
bot = json.loads((prof / "Default" / "Preferences").read_text())["session"]
(prof / "Default" / "Preferences").write_text(json.dumps({"session": {"restore_on_startup": 4, "startup_urls": ["https://example.com/kept"]}}))
sup.keep_website_login(prof)
kept = json.loads((prof / "Default" / "Preferences").read_text())["session"]
print(fresh["restore_on_startup"], fresh["startup_urls"], bot["restore_on_startup"])
print(kept["startup_urls"], kept["restore_on_startup"])
policy = json.loads(sup.AGENT_BROWSER_POLICY)
print(policy["NewTabPageLocation"], policy["HomepageLocation"], "RestoreOnStartup" in policy, "google.com" in sup.AGENT_BROWSER_POLICY)
print(policy["LocalNetworkAccessRestrictionsEnabled"], policy["LocalNetworkAccessBlockedForUrls"], policy["LocalNetworkBlockedForUrls"], policy["LoopbackNetworkBlockedForUrls"])
`)
	if out != "1 ['about:blank'] 5\n['https://example.com/kept'] 4\nabout:blank about:blank False False\nTrue ['*'] ['*'] ['*']" {
		t.Fatalf("got %q", out)
	}
}

func TestCleanDockKeepsOnlyChromeIcons(t *testing.T) {
	out := runSupervisorPython(t, `
root = tmp / "rootfs"
home = root / "home/desktop"
(home / ".config/plank/dock1/launchers").mkdir(parents=True)
(home / ".config/plank/dock1/launchers/libreoffice-writer.dockitem").write_text("old\n")
(home / ".config/dconf").mkdir(parents=True)
(home / ".config/dconf/user").write_text("dock-items=['maclaw-browser.dockitem', 'libreoffice-writer.dockitem', 'my-app.dockitem']\n")
(root / "etc/dconf/db/local.d").mkdir(parents=True)
(root / "etc/dconf/db/local.d/10-maclaw-plank").write_text("[net/launchpad/plank/docks/dock1]\ndock-items=['old.dockitem']\n")
sup.install_clean_dock(root)
print((home / ".local/share/applications/maclaw-home.desktop").read_text().splitlines()[2])
print("windows" in (home / ".local/share/applications/maclaw-windows.desktop").read_text() and "xfce4-panel" not in (home / ".local/share/applications/maclaw-windows.desktop").read_text())
print((launchers_gone := not (home / ".config/plank/dock1/launchers/libreoffice-writer.dockitem").exists()))
print((home / ".config/dconf/user").read_text().strip())
print((root / "etc/dconf/db/local.d/10-maclaw-plank").read_text().strip().splitlines()[-1])
system = (root / "etc/dconf/db/local.d/10-maclaw-plank").read_text()
print("theme='MaClaw-Light'" in system, "alignment='center'" in system, "position='bottom'" in system, "hide-mode='none'" in system, "lock-items=true" in system)
print("google.com" in (home / ".local/share/applications/maclaw-home.desktop").read_text())
(root / "etc/xdg").mkdir(parents=True)
(root / "etc/xdg/picom.conf").write_text("corner-radius = 0;\n")
sup.install_browser_integration(root)
written = (root / "etc/xdg/picom.conf").read_text()
print("corner-radius = 16;" in written, "window_type = 'popup_menu'" in written, "_NET_WM_STATE_MAXIMIZED_VERT" in written)
`)
	want := "Name=主目录\nTrue\nTrue\ndock-items=['applications.dockitem', 'maclaw-browser.dockitem', 'xfce4-terminal.dockitem', 'thunar.dockitem', 'home.dockitem', 'windows.dockitem', 'my-app.dockitem']\nlock-items=true\nTrue True True True True\nFalse\nTrue True True"
	if out != want {
		t.Fatalf("got %q", out)
	}
	picom, err := os.ReadFile("image/theme/picom.conf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"corner-radius = 16;", "window_type = 'dock'", "_NET_WM_STATE_FULLSCREEN"} {
		if !strings.Contains(string(picom), want) {
			t.Errorf("picom.conf lacks %q", want)
		}
	}
}


func TestWatchKeepsTheCenteredDockAndDoesNotInstallATaskbar(t *testing.T) {
	out := runSupervisorPython(t, `
import os
os.environ["MACLAW_DESKTOP_KEY"] = "a" * 16
killed, spawned = [], []
sup.kill_pid = lambda pid: killed.append(pid)
sup.spawn = lambda argv, env, log: spawned.append(argv) or type("P", (), {"pid": 4242})()
sup.pid_alive = lambda pid: pid == 11
sup.proc_argv = lambda pid: ["xfce4-panel"] if pid == 11 else ["plank"]
sup.quit_display_panels = lambda display: killed.append(("panel", display))
sup.current_pids = lambda key, display: {"panel": 11, "panelbus": 12}
sup.write_pids = lambda key, pids: None
sup.set_bot_wallpaper = lambda display, log: None
sup.desktop_env = lambda display: {"DISPLAY": ":%d" % display}
(tmp / "X20").write_text("x")
real_exists = sup.Path.exists
sup.Path.exists = lambda self: True if self.name == "X20" else real_exists(self)
sup.ensure_bot_panel("a" * 16, sup.DISPLAY_MIN)
sup.ensure_bot_panel("a" * 16, sup.DISPLAY_MIN)
print(killed)
print(any("xfce4-panel" in " ".join(item) for item in spawned))
print("TopRoundness=18" in sup.BOT_DOCK_THEME, "FillStartColor=255;;255;;255;;150" in sup.BOT_DOCK_THEME)
print([item[0] for item in sup.BOT_DOCK_APPS])
`)
	if !strings.Contains(out, "[('panel', 20), ('panel', 20)]") || strings.Contains(out, "4242") {
		t.Fatalf("owner watch touched a dock or started a panel: %q", out)
	}
	if !strings.Contains(out, "False") || !strings.Contains(out, "True True") {
		t.Fatalf("dock shape: %q", out)
	}
	if !strings.Contains(out, "['applications', 'browser', 'terminal', 'files', 'home', 'windows']") {
		t.Fatalf("dock order: %q", out)
	}
}

func TestAppGridListsUsableAppsAndSkipsSettings(t *testing.T) {
	out := runSupervisorPython(t, `
apps = tmp / "applications"
apps.mkdir()
def write(name, body):
    (apps / name).write_text(body)
write("xfce4-terminal.desktop", "[Desktop Entry]\nType=Application\nName=终端\nIcon=org.xfce.terminal\nExec=xfce4-terminal\nCategories=System;TerminalEmulator;\n")
write("libreoffice-writer.desktop", "[Desktop Entry]\nType=Application\nName=Writer\nExec=libreoffice --writer %U\nCategories=Office;\n")
write("mousepad.desktop", "[Desktop Entry]\nType=Application\nName=Mousepad\nExec=mousepad %F\nCategories=Utility;TextEditor;\n")
write("ristretto.desktop", "[Desktop Entry]\nType=Application\nName=Ristretto\nExec=ristretto %F\nCategories=Graphics;Viewer;\n")
write("chromium.desktop", "[Desktop Entry]\nType=Application\nName=Chromium\nExec=chromium %U\nCategories=Network;WebBrowser;\n")
write("maclaw-browser.desktop", "[Desktop Entry]\nType=Application\nName=浏览器\nExec=/usr/bin/maclaw-browser\nCategories=Network;WebBrowser;\n")
write("xfce4-appearance-settings.desktop", "[Desktop Entry]\nType=Application\nName=外观\nExec=xfce4-appearance-settings\nCategories=XFCE;Settings;DesktopSettings;\n")
write("hidden.desktop", "[Desktop Entry]\nType=Application\nName=Hidden\nExec=true\nNoDisplay=true\n")
write("gone.desktop", "[Desktop Entry]\nType=Application\nName=Gone\nExec=true\nHidden=true\n")
write("kdeonly.desktop", "[Desktop Entry]\nType=Application\nName=KDE\nExec=true\nOnlyShowIn=KDE;\n")
write("service.desktop", "[Desktop Entry]\nType=Application\nName=服务\nDBusActivatable=true\n")
write("missing.desktop", "[Desktop Entry]\nType=Application\nName=缺失\nExec=/usr/bin/missing-tool\nTryExec=/usr/bin/missing-tool\n")
write("picom.desktop", "[Desktop Entry]\nType=Application\nName=picom\nExec=picom\nCategories=Utility;\n")
write("plank.desktop", "[Desktop Entry]\nType=Application\nName=Plank\nExec=plank\nCategories=Utility;\n")
write("x11vnc.desktop", "[Desktop Entry]\nType=Application\nName=X11VNC Server\nExec=x11vnc -forever\nCategories=Network;RemoteAccess;\n")
write("picture.desktop", "[Desktop Entry]\nType=Application\nName=Picture Composer\nExec=picture-composer %F\nCategories=Graphics;\n")
write("picom-bin.desktop", "[Desktop Entry]\nType=Application\nName=Compositor\nExec=/usr/bin/picom --experimental-backends\nCategories=Utility;\n")
rows = sup.app_menu_rows([apps])
names = [item[0] for item in rows]
ids = [item[2] for item in rows]
print("终端" in names, "Writer" in names, "Mousepad" in names, "Ristretto" in names, "浏览器" in names)
print("Chromium" in names, "外观" in names, "Hidden" in names, "Gone" in names, "KDE" in names, "服务" in names, "缺失" in names)
print(sup.CLEAN_DOCK_ITEMS[0], sup.BOT_DOCK_APPS[0][0])
menu = sup.app_menu_command(rows)
print("xfce4-panel" in " ".join(menu), "xfdesktop" in " ".join(menu), "--list" in menu)
view = sup.app_grid_page(rows, "writer")
print(view["total"] == 1, view["cells"][0][2] == "libreoffice-writer.desktop")
png, _font = sup.app_grid_png(sup.app_grid_page(rows))
print(png[:8] == bytes([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]), png[25] == 6)
print(sup.app_grid_choice(0, "1 Writer", "", view["cells"]) == ("launch", "libreoffice-writer.desktop"))
print(sup.app_grid_choice(0, "终端", "", []) == ("search", "终端"))
print(sup.app_grid_choice(1, "", "", []) == ("close", ""))
print(sup.app_grid_page(rows, "", 1)["page"] == 1)
print("\n" not in sup.app_grid_button_label(0, "a\nb"), len(sup.app_grid_button_label(0, "x" * 40)) <= 22)
print(sup.app_grid_uses_zenity_forms() is False)
menu = sup.app_menu_command(rows)
print("zenity" not in menu, "--forms" not in menu, "--list" not in menu, menu[-1] == "apps")
box = sup.app_grid_layout(40, 1440, 900)
narrow = sup.app_grid_layout(40, 800, 600)
print(box["width"] <= 1280, box["width"] <= 1440, box["x"] >= 0, narrow["width"] <= 800, narrow["width"] + narrow["x"] <= 800)
svg = tmp / "terminal.svg"
svg.write_text('<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><rect width="64" height="64" fill="#20262e"/></svg>')
png_path = sup.rasterize_icon(str(svg), 64, tmp / "terminal.png")
png_bytes = (tmp / "terminal.png").read_bytes() if png_path else b""
print(png_path.endswith("terminal.png"), png_bytes[:8] == b"\x89PNG\r\n\x1a\n")
print(sup.app_grid_filter(rows, "writer")[0][2] == "libreoffice-writer.desktop")
print(sup.app_grid_search(rows, "终端") == ["xfce4-terminal.desktop"])
print("/" not in "libreoffice-writer.desktop" and "libreoffice-writer.desktop" in [item[2] for item in rows])
script = sup.app_grid_menu_script()
print("zenity" not in script, "--forms" not in script, "PhotoImage" in script, "Escape" in script, "\\x1f" in script)
print(sup.desktop_exec_argv(next(item[3] for item in rows if item[2] == "libreoffice-writer.desktop"))[:2] == ["libreoffice", "--writer"])
print(sup.desktop_exec_argv("libreoffice --writer %U"))
print(all(sup.dock_icon_png(name)[:8] == bytes([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]) for name in ("apps", "browser", "terminal", "files", "home", "windows")))
print("maclaw-terminal.png" in sup.TERMINAL_LAUNCHER, "maclaw-files.png" in sup.FILES_LAUNCHER, "maclaw-home.png" in sup.HOME_LAUNCHER, "maclaw-windows.png" in sup.WINDOWS_LAUNCHER)
root = tmp / "rootfs"
(root / "home/desktop/.config/plank/dock1/launchers").mkdir(parents=True)
sup.install_clean_dock(root)
launcher = (root / "home/desktop/.local/share/applications/maclaw-apps.desktop").read_text()
print("desktop_supervisor.py apps" in launcher, "NoDisplay=true" in launcher, "xfce4-panel" not in launcher)
print(all((root / path.lstrip("/")).is_file() for path in sup.DOCK_ICON.values()))
print((root / "home/desktop/.config/plank/dock1/launchers/applications.dockitem").is_file())
office = [sup.app_grid_label(name) for name in ("LibreOffice Writer", "LibreOffice Calc", "LibreOffice Impress", "LibreOffice Draw", "LibreOffice Math")]
print(len(set(office)) == 5, all(name.split()[-1] in label and label.count("\n") <= 1 for name, label in zip(("LibreOffice Writer", "LibreOffice Calc", "LibreOffice Impress", "LibreOffice Draw", "LibreOffice Math"), office)), sup.app_grid_label("Writer") == "Writer", sup.app_grid_label("LibreOffice Writer Extra").split("\n")[-1] == "Extra")
longs = [sup.app_grid_label("LibreOfficeSharedPrefixName" + tail) for tail in ("Writer", "Calc")]
print(longs[0] != longs[1], "Writer" in longs[0], "Calc" in longs[1], longs[0].count("\n") <= 1)
card = sup.app_grid_layout(5, 1440, 900)
print(card["width"] < 900, card["height"] < 420, card["columns"] == 5, card["rows"] == 1, card["width"] + card["x"] <= 1440, card["height"] + card["y"] <= 900)
short = sup.app_grid_layout(40, 800, 480)
print(short["height"] + short["y"] <= 480, short["width"] + short["x"] <= 800, short["rows"] < 4)
print("overrideredirect(True)" in script, "root.title" not in script, "name[:11]" not in script, "Escape" in script, "Keep the columns" in script)
print("picom" not in names, "Plank" not in names, "X11VNC Server" not in names, "Picture Composer" in names, "Compositor" not in names)
groups = sup.app_menu_groups(rows)
labels = [item[0] for item in groups]
office = next(item[1] for item in groups if item[0] == "办公")
print("办公" in labels, "图形" in labels, "互联网" in labels, "附件" in labels, "系统" in labels)
print(next(item[4] for item in rows if item[2] == "xfce4-terminal.desktop") == "系统", next(item[4] for item in rows if item[2] == "mousepad.desktop") == "附件")
print(any(item[2] == "libreoffice-writer.desktop" for item in office), any(item[0] == "Picture Composer" for item in next(item[1] for item in groups if item[0] == "图形")))
print(sup.app_menu_search(rows, "libre")[0][2] == "libreoffice-writer.desktop", sup.app_menu_search(rows, "") == [])
light = tmp / "light-apps"
light.mkdir()
def light_write(name, body):
    (light / name).write_text(body)
light_write("xfce4-screenshooter.desktop", "[Desktop Entry]\nType=Application\nName=截图\nExec=xfce4-screenshooter\nCategories=Utility;\n")
light_write("flameshot.desktop", "[Desktop Entry]\nType=Application\nName=Flameshot\nExec=flameshot\nCategories=Graphics;\n")
light_write("drawing.desktop", "[Desktop Entry]\nType=Application\nName=Drawing\nExec=drawing %F\nCategories=Graphics;2DGraphics;\n")
light_write("pdfarranger.desktop", "[Desktop Entry]\nType=Application\nName=PDF Arranger\nExec=pdfarranger %f\nCategories=Office;\n")
light_rows = sup.app_menu_rows([light])
light_ids = [item[2] for item in sup.app_menu_frequent(light_rows)]
print(light_ids == ["xfce4-screenshooter.desktop", "flameshot.desktop", "drawing.desktop", "pdfarranger.desktop"])
print(all(name in {item[2] for item in light_rows} for name in light_ids))
renamed = tmp / "renamed-apps"
renamed.mkdir()
(renamed / "shot-renamed.desktop").write_text("[Desktop Entry]\nType=Application\nName=区域截图\nExec=/usr/bin/flameshot gui\nCategories=Graphics;\n")
(renamed / "draw-renamed.desktop").write_text("[Desktop Entry]\nType=Application\nName=画图\nExec=/usr/bin/env drawing\nCategories=Graphics;\n")
(renamed / "pdf-renamed.desktop").write_text("[Desktop Entry]\nType=Application\nName=PDF\nExec=/usr/bin/pdfarranger %U\nCategories=Office;\n")
renamed_rows = sup.app_menu_rows([renamed])
renamed_ids = [item[2] for item in sup.app_menu_frequent(renamed_rows)]
print(renamed_ids == ["shot-renamed.desktop", "draw-renamed.desktop", "pdf-renamed.desktop"])
print(all(item[2].endswith(".desktop") and "/" not in item[2] and item[2] in {row[2] for row in renamed_rows} for item in sup.app_menu_frequent(renamed_rows)))
print("org.flameshot.Flameshot.desktop" not in renamed_ids, "com.github.maoschanz.drawing.desktop" not in renamed_ids, "com.github.jeromerobert.pdfarranger.desktop" not in renamed_ids)
print(sup.app_menu_frequent(sup.app_menu_rows([tmp / "missing-apps"])) == [])
anchor = sup.app_menu_anchor(1440, 900)
panel = sup.app_menu_panel_box(6, 1440, 900, anchor[0], anchor[1])
child = sup.app_menu_child_box(dict(panel, row_y=panel["y"] + 36), 5, 1440, 900)
print(panel["width"] < 400, panel["height"] < 400, panel["y"] + panel["height"] <= anchor[1], panel["x"] >= 0)
print(child["x"] >= panel["x"] + panel["width"], child["x"] + child["width"] <= 1440, child["y"] + child["height"] <= 900 - sup.DOCK_RESERVE_PX)
edge = sup.app_menu_child_box({"x": 1200, "y": 700, "width": 280, "height": 200, "row_y": 760, "row_h": 36}, 8, 1440, 900)
print(edge["x"] + edge["width"] <= 1440, edge["x"] < 1200, edge["y"] + edge["height"] <= 900 - sup.DOCK_RESERVE_PX)
low = sup.app_menu_child_box({"x": 80, "y": 760, "width": 280, "height": 200, "row_y": 820, "row_h": 36}, 12, 1440, 900)
print(low["y"] + low["height"] <= 900 - sup.DOCK_RESERVE_PX)
script = sup.start_menu_script()
print("overrideredirect(True)" in script, "Toplevel" in script, "Escape" in script, "name[:11]" not in script, "photo_for" in script, "outside" in script, "not covering" in script, "yview_scroll" in script, "searching" in script, "grab_set_global" not in script, "rounded" in script, "搜索" in script, "0a84ff" in script, "transparentcolor" not in script, "MaclawMenu" in script, "bind_menu" in script, 'child["category"]' in script, "pill.canvas" in script, "stays above the blue chip" in script, "icons.get" in script)
print("app_grid_show" not in script, "zenity" not in script, "grid(" not in script)
print(sup.app_menu_command(rows)[-1] == "apps", sup.dock_app_grid.__name__ == "dock_app_grid")
print("start_menu_show" in sup.dock_start_menu.__code__.co_names, "app_grid_show" not in sup.dock_start_menu.__code__.co_names)
print("app_grid_show" not in sup.dock_app_grid.__code__.co_names)
icons = sup.menu_category_icon_text(tmp / "caticons")
print(all(label in icons for label in ("常用", "互联网", "图形", "办公", "影音", "开发", "系统", "附件", "其他")))
paths = [line.split("\x1f")[1] for line in icons.splitlines() if "\x1f" in line]
print(len(paths) == 9, all(os.path.isfile(path) and os.path.getsize(path) > 32 and open(path, "rb").read(8) == b"\x89PNG\r\n\x1a\n" for path in paths))
print(len({open(path, "rb").read() for path in paths}) == 9)
theme = tmp / "icons"
(theme / "ePapirus/48x48/apps").mkdir(parents=True)
(theme / "Papirus/48x48/apps").mkdir(parents=True)
(theme / "ePapirus/48x48/apps/applications-internet.svg").write_text("<svg xmlns='http://www.w3.org/2000/svg'/>")
(theme / "Papirus/48x48/apps/applications-internet.svg").write_text("<svg xmlns='http://www.w3.org/2000/svg'/>")
print("ePapirus" in sup.resolve_app_icon("applications-internet", [theme], sup.CATEGORY_ICON_THEMES))
print(sup.APP_MENU_CATEGORY_ICON["互联网"] == "applications-internet", sup.APP_MENU_CATEGORY_ICON["其他"] == "applications-other")
png = tmp / "app.png"
png.write_bytes(sup.apps_grid_png(24))
row = sup.start_menu_rows_text([("Writer", str(png), "writer.desktop", "libreoffice --writer", "办公")])
print(str(png) in row or row.split("\x1f")[1].endswith(".png"), "writer.desktop" in row)
blank = sup.start_menu_rows_text([("终端", "", "terminal.desktop", "xfce4-terminal", "系统")])
blank_icon = blank.split("\x1f")[1]
print(blank_icon.endswith(".png"), os.path.isfile(blank_icon), os.path.getsize(blank_icon) > 32)
office_png = theme / "ePapirus/48x48/apps/applications-office.png"
office_png.write_bytes(sup.apps_grid_png(48))
office = sup.menu_category_icon_file("办公", tmp / "office-icon", [theme])
print(office.endswith(".png"), open(office, "rb").read() != sup.category_glyph_png("办公", 22))
print("borderwidth=0" in script, "highlightthickness=0" in script)
(theme / "ePapirus/48x48/apps/applications-graphics.svg").write_text("<svg xmlns='http://www.w3.org/2000/svg'/>")
(theme / "ePapirus/24x24/apps").mkdir(parents=True)
(theme / "ePapirus/24x24/apps/applications-graphics.png").write_bytes(sup.apps_grid_png(24))
graphic = sup.menu_category_icon_file("图形", tmp / "graphic-icon", [theme])
print(open(graphic, "rb").read() != sup.category_glyph_png("图形", 22))
`)
	want := "True True True True True\nFalse False False False False False False\napplications.dockitem applications\nFalse False False\nTrue True\nTrue True\nTrue\nTrue\nTrue\nTrue\nTrue True\nTrue\nTrue True True True\nTrue True True True True\nTrue True\nTrue\nTrue\nTrue\nTrue True True True True\nTrue\n['libreoffice', '--writer']\nTrue\nTrue True True True\nTrue True True\nTrue\nTrue\nTrue True True True\nTrue True True True\nTrue True True True True True\nTrue True True\nTrue True True True True\nTrue True True True True\nTrue True True True True\nTrue True\nTrue True\nTrue True\nTrue\nTrue\nTrue\nTrue\nTrue True True\nTrue\nTrue True True True\nTrue True True\nTrue True True\nTrue\nTrue True True True True True True True True True True True True True True True True True True True\nTrue True True\nTrue True\nTrue True\nTrue\nTrue\nTrue True\nTrue\nTrue\nTrue True\nTrue True\nTrue True True\nTrue True\nTrue True\nTrue"
	if out != want {
		t.Fatalf("app grid: %q", out)
	}
}

func TestMaximizedWindowStopsAboveDock(t *testing.T) {
	out := runSupervisorPython(t, `
root = tmp / "rootfs"
xml = root / "etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfwm4.xml"
xml.parent.mkdir(parents=True)
xml.write_text('<channel name="xfwm4" version="1.0">\n  <property name="general" type="empty">\n    <property name="button_layout" type="string" value="|HMC"/>\n  </property>\n</channel>\n')
sup.install_dock_margin(root)
text = xml.read_text()
sup.install_dock_margin(root)
print(sup.DOCK_RESERVE_PX)
print(text.count("margin_bottom"), xml.read_text().count("margin_bottom"))
print('value="%d"' % sup.DOCK_RESERVE_PX in text, "|HMC" in text)
print(sup.dock_work_area([0, 0, 1280, 720], [1280, 720]))
print(sup.dock_work_area([0, 0, 1280, 720 - sup.DOCK_RESERVE_PX], [1280, 720]))
print("hide-mode='none'" in sup.BOT_DOCK_SETTINGS)
`)
	want := "56\n1 1\nTrue True\n[0, 0, 1280, 664]\n[0, 0, 1280, 664]\nTrue"
	if out != want {
		t.Fatalf("got %q", out)
	}
	for _, path := range []string{"image/theme/xfwm4.xml", "image/theme/maclaw-theme.sh"} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "56") || !strings.Contains(string(body), "margin_bottom") {
			t.Fatalf("%s does not reserve the dock", path)
		}
	}
	variant, err := os.ReadFile("image/theme/maclaw-theme-variant.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(variant), "margin_bottom") || !strings.Contains(string(variant), "-s 56") {
		t.Fatalf("theme switch drops the dock reserve")
	}
	src, err := os.ReadFile("image/desktop_supervisor.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{
		`["xdotool", "windowactivate", "--sync", str(wid)]`,
		`["xdotool", "windowminimize", str(wid)]`,
		`["wmctrl", "-i", "-c", hexid]`,
		`action + ",maximized_vert,maximized_horz"`,
		`info["class"].lower() in ("xfdesktop", "xfce4-panel", "wrapper-2.0", "plank")`,
		`"windows.dockitem"`,
		`"最小化": "minimize"`,
		`["wmctrl", "-i", "-c", wid]`,
	} {
		if !strings.Contains(string(src), needle) {
			t.Fatalf("window control path missing: %s", needle)
		}
	}
	menu := runSupervisorPython(t, `
rows = sup.dock_window_rows([
    {"id": "0x0000002a", "title": "终端", "class": "Xfce4-terminal", "minimized": False},
    {"id": "0x0000002b", "title": "dock", "class": "Plank", "minimized": False},
    {"id": "0x0000002c", "title": "picker", "class": "maclaw-windows", "minimized": False},
    {"id": "0x0000002d", "title": "zenity", "class": "Zenity", "minimized": False},
])
print("xfce4-panel" in " ".join(sup.dock_window_menu(rows)), [item[0] for item in rows])
print("--extra-button" in " ".join(sup.dock_window_menu(rows)))
print(sup.dock_window_action("关闭"), sup.dock_window_action("最小化"), sup.dock_window_action(""))
print(sup.dock_window_choice(0, ""), sup.dock_window_choice(1, "最小化\n"), sup.dock_window_choice(1, "", "关闭\n"), sup.dock_window_choice(1, ""))
`)
	if menu != "False ['0x0000002a']\nFalse\nclose minimize activate\nactivate minimize close" {
		t.Fatalf("window switcher: %q", menu)
	}
}


func TestDefaultWallpaperIsLightGrayBlueDiagonal(t *testing.T) {
	for _, path := range []string{"image/theme/gen_wallpapers.py", "image/Dockerfile.v2", "image/theme/maclaw-theme-variant.sh", "image/theme/xfce4-session.xml"} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		switch path {
		case "image/theme/gen_wallpapers.py":
			text := string(body)
			if !strings.Contains(text, "gray-gradient.png") || !strings.Contains(text, "(xx + yy)") || strings.Contains(text, "radial") {
				t.Fatalf("default wallpaper generator is not a diagonal gray-blue: %s", path)
			}
			if strings.Contains(text, "def gray()") && strings.Contains(strings.Split(text, "def gray()")[1], "LOGO") {
				t.Fatalf("default wallpaper must stay empty: %s", path)
			}
		case "image/Dockerfile.v2":
			text := string(body)
			if !strings.Contains(text, "write_gray_gradient.py") || !strings.Contains(text, "gray-gradient.png") || strings.Contains(text, "-rotate 45") || strings.Contains(text, "radial-gradient") {
				t.Fatalf("image default wallpaper is not the diagonal gray-blue: %s", path)
			}
			if !strings.Contains(text, "197,206,217") || strings.Contains(text, "-crop 1920x1200") || strings.Contains(text, "python3 -c 'import struct,zlib") {
				t.Fatalf("image wallpaper still rotates, crops, or embeds a multiline python string: %s", path)
			}
		case "image/theme/maclaw-theme-variant.sh":
			if !strings.Contains(string(body), "soft25) gtk=Arc; wm=MaClaw-Frost; icons=Papirus; wall=$W/maclaw-soft-25.jpg;") {
				t.Fatalf("default theme does not use the soft color wallpaper: %s", path)
			}
			if !strings.Contains(string(body), "wm=Arc-Dark") {
				t.Fatalf("dark variant lost Arc-Dark: %s", path)
			}
		case "image/theme/xfce4-session.xml":
			if strings.Contains(string(body), "xfdesktop") && !strings.Contains(string(body), "no xfdesktop") {
				t.Fatalf("desktop session would show icons: %s", path)
			}
			if strings.Contains(string(body), "<value type=\"string\" value=\"xfdesktop\"/>") {
				t.Fatalf("desktop session starts xfdesktop: %s", path)
			}
		}
	}
}

