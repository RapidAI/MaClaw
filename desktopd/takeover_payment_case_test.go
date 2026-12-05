package desktopd

import "testing"

// A checkout page says both: "请登录京东并支付订单" and "支付需要输入验证码"
// both match a login pattern and a payment pattern. The payment ceiling is the
// long one (2 h), so the bot does not take the screen back while a person
// pays. AGENTS.md pins that ceiling as a shipped invariant.
func TestSupervisorPaymentTakeoverKeepsTheTwoHourCeiling(t *testing.T) {
	runSupervisorPython(t, `
import json, time
from pathlib import Path

def ceiling(reason):
    key = "ab" * 8
    root = Path(sup.ROOT) / key
    root.mkdir(parents=True, exist_ok=True)
    data = {"reason": reason, "since": time.time() - 100, "idle_seconds": 90}
    (root / "takeover.json").write_text(json.dumps(data), encoding="utf-8")
    assert not sup.takeover_expire_if_idle(key), reason
    stored = json.loads((root / "takeover.json").read_text(encoding="utf-8"))
    return stored.get("idle_seconds")

# Login and payment in one reason: the payment ceiling wins.
assert ceiling("请登录京东并支付订单") == sup.PAYMENT_TAKEOVER_IDLE_SECONDS
# A plain login keeps the login ceiling.
assert ceiling("请登录账号后继续") == sup.LOGIN_TAKEOVER_IDLE_SECONDS
# A plain payment keeps the payment ceiling.
assert ceiling("收银台付款需要确认") == sup.PAYMENT_TAKEOVER_IDLE_SECONDS
`)
}
