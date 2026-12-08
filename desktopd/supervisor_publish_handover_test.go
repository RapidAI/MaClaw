package desktopd

import "testing"

// A publish handoff ends by itself once the page says the post went
// through: the person was asked to click the button, the page reports it,
// and the bot takes its screen back instead of waiting out the idle timer.
// login_takeover() leaves the publish reasons out, so the probe has to be
// asked for them on their own (2026-12-08: the published check inside
// takeover_login_done was dead code, and the test that pins it had been
// failing).
func TestSupervisorPublishTakeoverEndsWhenThePageSaysPublished(t *testing.T) {
	out := runSupervisorPython(t, `
import json, os, time
bot = "ab" * 8 + "55" * 8
sup.save_registry({"users": {bot: {"display": 25, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.start_bot_fcitx = lambda key, display: None
sup.heal_browser_window = lambda *a, **k: None
sup.persist_website_login = lambda *a, **k: None
sup.capture_page_login = lambda *a, **k: None
page = {"url": "https://creator.example.com/publish/new", "state": "complete", "form": False}
sup.login_page_state = lambda key: dict(page)
reason = "标题正文图片都填好了，请点右下角红色的「发布」按钮"
# The person has not clicked it yet: the takeover stays.
sup.ctl_takeover_begin({"key": bot, "reason": reason})
d = json.loads((sup.ROOT / bot / "takeover.json").read_text())
sup._login_probe_at.clear()
print(sup.takeover_expire_if_idle(bot, now=d["since"] + 60), sup.takeover_state(bot) is not None)
# The page says it went through: the bot gets its screen back.
page.update(url="https://creator.example.com/publish/publish?published=true")
sup.ctl_takeover_begin({"key": bot, "reason": reason})
d = json.loads((sup.ROOT / bot / "takeover.json").read_text())
sup._login_probe_at.clear()
print(sup.takeover_expire_if_idle(bot, now=d["since"] + 60), sup.takeover_state(bot) is None)
print(sup.ctl_bot_state({"key": bot, "watch": True})["resume"]["trigger"])
`, botOwner)
	want := "False True\nTrue True\npublished"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// A payment handoff is never ended by the publish probe: the person is
// paying, and the page may already look "through" the moment the captcha
// is solved. Payment is decided before the probe for exactly that reason.
func TestSupervisorPaymentTakeoverSurvivesThePublishProbe(t *testing.T) {
	out := runSupervisorPython(t, `
import json, os, time
bot = "ab" * 8 + "66" * 8
sup.save_registry({"users": {bot: {"display": 26, "token": "bb" * 16, "bot": True}}})
sup.desktop_running = lambda key: True
sup.start_bot_fcitx = lambda key, display: None
sup.heal_browser_window = lambda *a, **k: None
sup.persist_website_login = lambda *a, **k: None
sup.capture_page_login = lambda *a, **k: None
page = {"url": "https://pay.example.com/checkout?published=true", "state": "complete", "form": False}
sup.login_page_state = lambda key: dict(page)
sup.ctl_takeover_begin({"key": bot, "reason": "请在收银台完成支付，支付需要输入验证码"})
d = json.loads((sup.ROOT / bot / "takeover.json").read_text())
sup._login_probe_at.clear()
print(sup.takeover_expire_if_idle(bot, now=d["since"] + 60), sup.takeover_state(bot) is not None)
`, botOwner)
	want := "False True"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}
