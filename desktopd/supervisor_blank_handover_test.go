package desktopd

import "testing"

// A sign-in takeover whose page is gone can never finish: the tab the
// person was asked to sign in on died with the browser (a restart or a
// crashed renderer leaves about:blank / chrome://newtab). The bot must get
// its desktop back instead of waiting out the six hour login ceiling
// (2026-12-08, Bot 5: the takeover froze the display for hours over a page
// that no longer existed).
func TestSupervisorLoginTakeoverHandsBackOnABlankScreen(t *testing.T) {
	out := runSupervisorPython(t, `
import json, os, time
bot = "ab" * 8 + "44" * 8
sup.save_registry({"users": {bot: {"display": 24, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.start_bot_fcitx = lambda key, display: None
sup.heal_browser_window = lambda *a, **k: None
sup.persist_website_login = lambda *a, **k: None
sup.capture_page_login = lambda *a, **k: None
# The frontmost target is a blank new tab: the site tab died with the browser.
sup.login_page_state = lambda key: {"url": "chrome://newtab/", "state": "complete", "form": False}
sup.bot_screen_has_site_page = lambda key: False
sup.ctl_takeover_begin({"key": bot, "reason": "这一步需要你在当前桌面的浏览器里完成登录或验证"})
d = json.loads((sup.ROOT / bot / "takeover.json").read_text())
t0 = d["since"]
print(sup.takeover_expire_if_idle(bot, now=t0 + 120), sup.takeover_state(bot) is None)
print(sup.ctl_bot_state({"key": bot, "watch": True})["resume"]["trigger"])
# A page that is really there keeps the takeover: the person can sign in.
sup.bot_screen_has_site_page = lambda key: True
sup.ctl_takeover_begin({"key": bot, "reason": "需要登录小红书"})
d = json.loads((sup.ROOT / bot / "takeover.json").read_text())
sup._login_probe_at.clear()
print(sup.takeover_expire_if_idle(bot, now=d["since"] + 3600), sup.takeover_state(bot) is not None)
`, botOwner)
	want := "True True\nblank_page\nFalse True"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}
