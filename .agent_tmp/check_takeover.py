import importlib.util, json, os, sys
from pathlib import Path
try:
    import fcntl
except ImportError:
    import types
    fcntl = types.ModuleType("fcntl")
    fcntl.LOCK_EX = 2
    fcntl.LOCK_UN = 8
    fcntl.LOCK_NB = 4
    fcntl.flock = lambda *_args, **_kwargs: None
    sys.modules["fcntl"] = fcntl
spec = importlib.util.spec_from_file_location("sup", sys.argv[1])
sup = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sup)
tmp = Path(sys.argv[2])
sup.ROOT = tmp / "desktops"
sup.ROOT.mkdir(parents=True)
os.environ["MACLAW_DESKTOP_KEY"] = "abababababababab"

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
