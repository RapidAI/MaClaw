package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

const captchaAskQuestion = "页面出现人机验证（滑块/reCAPTCHA）。请在右侧预览窗点「接管」完成验证后继续。继续之后必须先 probe，再 click/type。"

// cashierPageDetectJS mirrors IsCashierURL inside the page. A cashier host
// alone is still not enough: the pending-payment text has to be there too,
// so an order center or a payment-settings page does not become a handoff.
const cashierPageDetectJS = `
  function __maclawCashierPageURL() {
    let host = '', path = '';
    try {
      host = String(location.hostname || '').toLowerCase();
      path = String(location.pathname || '').toLowerCase();
    } catch (e) { return false; }
    if (!host) return false;
    if (host === 'alipay.com' || host.endsWith('.alipay.com')) {
      return host.indexOf('cashier') === 0 || host.indexOf('mclient') === 0 || host.indexOf('excashier') === 0 || path.indexOf('cashier') >= 0 || path.indexOf('standard/') >= 0;
    }
    if (host === 'wx.tenpay.com' || host === 'pay.weixin.qq.com') return true;
    if ((host.indexOf('pay.') === 0 || host.indexOf('cashier.') === 0 || host.indexOf('payc.') === 0 || host.indexOf('pcashier.') === 0) && (host.endsWith('.jd.com') || host.endsWith('.taobao.com') || host.endsWith('.tmall.com'))) return true;
    if (host.indexOf('amazon.') >= 0) return path.indexOf('/gp/buy/') === 0 || path.indexOf('/checkout/') === 0 || path.indexOf('/spc/') >= 0;
    if (host === 'paypal.com' || host.endsWith('.paypal.com')) return path.indexOf('/checkoutnow') === 0 || path.indexOf('/webapps/hermes') === 0 || path.indexOf('/pay') === 0;
    return false;
  }
`

// browserPageFlagsCollectJS assumes pageText/anyIframeSrc/anySelector exist.
const browserPageFlagsCollectJS = cashierPageDetectJS + `
  const fullText = pageText();
  const excerptLimit = 1200;
  const lower = fullText.toLowerCase();
  // A captcha counts only with visible, interactive challenge evidence: a
  // sized challenge frame, a slider prompt, or a visible captcha box holding
  // something to act on. A class name alone is not one: Bilibili puts
  // "risk-captcha-adapt" on <body> of every creator page.
  function __capVisible(el, minW, minH) {
    try {
      const r = el.getBoundingClientRect();
      if (r.width < minW || r.height < minH) return false;
      for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
        let st = null;
        try { st = getComputedStyle(n); } catch (e) { return false; }
        if (!st || st.display === 'none' || st.visibility === 'hidden' || Number(st.opacity || 1) < 0.05) return false;
      }
      return true;
    } catch (e) { return false; }
  }
  function __capFrame(re) {
    function scan(d) {
      for (const f of queryIframes(d)) {
        try {
          const src = String(f.src || '').toLowerCase();
          if (re.test(src) && !/size=invisible/.test(src) && __capVisible(f, 60, 40)) return true;
          if (f.contentDocument && scan(f.contentDocument)) return true;
        } catch (e) {}
      }
      return false;
    }
    return scan(document);
  }
  function __capBox() {
    function scan(d) {
      let els = [];
      try { els = queryAllDeep(d, '[class*="captcha" i], [id*="captcha" i]'); } catch (e) {}
      for (const el of els) {
        const tag = String(el.tagName || '').toLowerCase();
        if (tag === 'html' || tag === 'body') continue;
        if (!__capVisible(el, 100, 40)) continue;
        let act = null;
        try { act = el.matches('iframe,canvas') ? el : el.querySelector('iframe,canvas,img,input:not([type=hidden]),[role=slider],[draggable=true]'); } catch (e) {}
        if (act && __capVisible(act, 20, 16)) return true;
      }
      for (const f of queryIframes(d)) {
        try { if (f.contentDocument && scan(f.contentDocument)) return true; } catch (e) {}
      }
      return false;
    }
    return scan(document);
  }
  const widgetIframe = __capFrame(/recaptcha|hcaptcha|funcaptcha/);
  const slider = /拖动滑块/.test(fullText);
  const classCaptcha = __capBox();
  const genericCaptchaIframe = __capFrame(/captcha/);
  const captchaWidget = widgetIframe || slider || classCaptcha;
  // Order-center filter tabs (待付款/待发货/…) are chrome, not the status of
  // one order: strip clusters of them before reading payment evidence.
  const orderText = fullText.replace(/(?:全部订单|待付款|待发货|待收货|待评价|退款\/售后|售后|已取消)(?:[\s\d]{1,8}(?:全部订单|待付款|待发货|待收货|待评价|退款\/售后|售后|已取消))+/g, ' ');
  const orderIdClaims = (orderText.match(/(?:订单号|order(?:\s*(?:id|number))?)\s*[:：#]?\s*[A-Za-z0-9]{8,32}/gi) || []).map(function(m){ const t = m.match(/[A-Za-z0-9]{8,32}\s*$/); return t ? t[0] : m; });
  const multiOrder = new Set(orderIdClaims).size >= 2;
  // Row-level statuses (待发货, order placed, 订单已取消) prove nothing on a
  // multi-order list: they may belong to another order. Page-level phrases
  // (支付成功/支付失败) never appear as row statuses and stay unconditional evidence.
  const paymentPendingText = /待付款|等待付款|去支付|去付款|立即付款|立即支付|扫码付款|扫码支付|微信支付|支付宝支付|请支付|剩余支付时间|收银台|awaiting payment|complete (your )?payment|pay now/i.test(orderText);
  // The order-submit page is the start of the same payment step, even before
  // a cashier host appears. Require both a visible final-commit control and
  // order/address evidence, so an order list's row-level 去支付 button does
  // not become a fresh payment handoff.
  function __maclawCommitControlScan(d) {
    let els = [];
    try { els = queryAllDeep(d, 'button,a,input[type=submit],input[type=button],[role="button"]'); } catch (e) {}
    for (const el of els) {
      if (!__capVisible(el, 20, 10)) continue;
      let label = '';
      try {
        label = String(el.innerText || el.textContent || el.value || (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('value'))) || '');
      } catch (e) {}
      label = label.replace(/\s+/g, ' ').trim();
      if (!label || label.length > 120) continue;
      if (/提交\s*订单|确认\s*订单\s*并\s*支付|提交\s*并\s*支付|确认\s*支付(?!方式)|确认\s*付款(?!方式)|立即\s*支付(?!方式)|立即\s*付款(?!方式)|去\s*支付(?!方式)|去\s*付款(?!方式)|马上\s*付款(?!方式)|place\s*(your\s*)?order|submit\s*order|confirm\s*and\s*pay|complete\s*(purchase|order)|pay\s*now|confirm\s*purchase|proceed\s*to\s*pay/i.test(label)) return true;
    }
    for (const f of queryIframes(d)) {
      try { if (f.contentDocument && __maclawCommitControlScan(f.contentDocument)) return true; } catch (e) {}
    }
    return false;
  }
  const checkoutOrderContext = /收货地址|收货人|配送方式|shipping address|delivery address/i.test(orderText) || (!multiOrder && /应付|实付|订单金额|订单总额|order total|order summary/i.test(orderText));
  const checkoutCommitControl = checkoutOrderContext && __maclawCommitControlScan(document);
  const orderSuccess = /支付成功|付款成功|payment successful|payment succeeded/i.test(orderText) || (!multiOrder && (/等待发货|待发货|order placed|order confirmed/i.test(orderText) || (/下单成功|订单提交成功/.test(orderText) && !paymentPendingText))) || /paySuccess|orderSuccess|order-success/i.test(String(location.href || ''));
  const paymentFailed = !orderSuccess && (/支付失败|付款失败|payment failed/i.test(orderText) || (!multiOrder && /订单已取消|交易已取消|交易关闭/i.test(orderText)));
  const qrLogin = /扫码登录|扫描二维码|扫一扫登录|请用.{0,8}扫码|scan (the )?qr code|qr code to (log in|sign in)/i.test(fullText);
  const signedInChrome = /退出登录|已登录/.test(fullText) || orderSuccess;
  const phoneEntry = anySelector('input[type=tel], input[autocomplete="tel"], input[name*="phone" i], input[name*="mobile" i], input[id*="phone" i], input[id*="mobile" i]');
  // The first screen of a sign-in is often only an email or mobile field
  // (Amazon "Sign in or create account"). A password field is not required.
  // A homepage that merely links to sign-in is not this page.
  const accountEntry = anySelector('input[type="email"], input[autocomplete="username"], input[autocomplete="email"], input[name*="email" i], input[id*="email" i]');
  const signInPage = /sign in or create|sign in to|log in to|enter mobile number or email|手机号或邮箱|请登录|登录或注册|密码登录|账号登录/.test(lower);
  const loginURL = /\/signin\b|\/signup\b|\/login\b|passport\./i.test(String(location.href || ''));
  const typeableLogin = (anySelector('input[type=password]') && /login|sign in|登录|密码/.test(lower)) || (phoneEntry && /登录|login|sign in|手机/.test(lower)) || (accountEntry && signInPage) || (loginURL && /sign in|log in|登录|create account|邮箱|email|手机号/.test(lower));
  let blockingNotice = '';
  try { blockingNotice = ` + blockingNoticeFnJS + `().join(' | '); } catch (e) {}
  let frequencyNotice = '';
  try { frequencyNotice = ` + frequencyNoticeFnJS + `().join(' | '); } catch (e) {}
  const pageFlags = {
    blocking_notice: blockingNotice,
    frequency_notice: frequencyNotice,
    captcha_widget: captchaWidget,
    captcha: /captcha|verify you are human|unusual traffic|安全验证|人机验证/.test(lower) || genericCaptchaIframe || classCaptcha,
    login_wall: !signedInChrome && typeableLogin,
    login_qr: !signedInChrome && qrLogin && !typeableLogin,
    mfa: !orderSuccess && /verification code|2fa|one-time|otp|authenticator|验证码/.test(lower),
    canvas: anySelector('canvas'),
    payment_confirm: !orderSuccess && (anySelector('input[autocomplete="cc-number"], input[name*="cardnumber" i], input[id*="cardnumber" i], input[autocomplete="cc-exp"]') || anyIframeSrc('checkout', true) || anyIframeSrc('js.stripe.com', true) || anyIframeSrc('paypal.com', true) || checkoutCommitControl || (__maclawCashierPageURL() && paymentPendingText)),
    payment_failed: paymentFailed,
    order_success: orderSuccess,
    consent_dialog: anySelector('[role="dialog"], [aria-modal="true"]') && /consent|隐私政策|privacy policy|同意并继续/.test(fullText) && !(anySelector('[class*="cookie"], [id*="cookie"]') && /accept cookies|接受.*cookie|同意.*cookie/.test(lower))
  };
`

// browserPageFlagsScript is a flags-only peek: no SoM, no refs, no screenshots.
const browserPageFlagsScript = `(function () {
  function pageText() {
    const parts = [];
    function collect(root) {
      if (!root) return;
      try {
        if (root.body) parts.push(String(root.body.innerText || root.body.textContent || ''));
        else parts.push(String(root.innerText || root.textContent || ''));
      } catch (e) {}
      let all = [];
      try { all = root.querySelectorAll('*'); } catch (e) { return; }
      for (const el of all) {
        if (el.shadowRoot) collect(el.shadowRoot);
      }
    }
    function walk(d) {
      if (!d) return;
      collect(d);
      for (const f of queryIframes(d)) {
        try { if (f.contentDocument) walk(f.contentDocument); } catch (e) {}
      }
    }
    walk(document);
    return String(parts.join(' ')).replace(/\s+/g, ' ').trim();
  }
  function queryAllDeep(root, selector) {
    const out = [];
    function walk(node) {
      if (!node || !node.querySelectorAll) return;
      try { out.push.apply(out, node.querySelectorAll(selector)); } catch (e) {}
      let all = [];
      try { all = node.querySelectorAll('*'); } catch (e) { return; }
      for (const el of all) {
        if (el.shadowRoot) walk(el.shadowRoot);
      }
    }
    walk(root);
    return out;
  }
  function queryIframes(root) {
    const out = [];
    function walk(node) {
      if (!node) return;
      let children = [];
      try { children = node.children ? Array.from(node.children) : []; } catch (e) { return; }
      for (const el of children) {
        const tag = String(el.tagName || '').toLowerCase();
        if (tag === 'iframe' || tag === 'frame') out.push(el);
        if (el.shadowRoot) walk(el.shadowRoot);
        walk(el);
      }
    }
    walk(root.documentElement || root);
    if (root.shadowRoot) walk(root.shadowRoot);
    return out;
  }
  function anySelector(sel) {
    function scan(d) {
      try { if (queryAllDeep(d, sel).length) return true; } catch (e) {}
      for (const f of queryIframes(d)) {
        try { if (f.contentDocument && scan(f.contentDocument)) return true; } catch (e) {}
      }
      return false;
    }
    return scan(document);
  }
  function anyIframeSrc(needle, pay) {
    const n = String(needle || '').toLowerCase();
    function scan(d) {
      for (const f of queryIframes(d)) {
        try {
          const src = String(f.src || '').toLowerCase();
          // Stripe.js loads hidden fraud/metrics frames on every page that
          // includes it (huggingface.co); they are not a checkout.
          if (pay && (/js\.stripe\.com\/v3\/(m-outer|m-inner|controller|metrics)/.test(src) || (f.offsetWidth < 3 && f.offsetHeight < 3))) continue;
          if (src.includes(n)) return true;
          if (f.contentDocument && scan(f.contentDocument)) return true;
        } catch (e) {}
      }
      return false;
    }
    return scan(document);
  }
` + browserPageFlagsCollectJS + `
  return JSON.stringify({ page_flags: pageFlags });
})()`

func isCaptchaMutatingAction(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "click", "type", "press", "select", "set_files", "dialog", "script":
		return true
	default:
		return false
	}
}

func captchaAskUserRequest(ctx string) *agent.AskUserRequest {
	ctx = strings.TrimSpace(ctx)
	if ctx == "" {
		ctx = "browser captcha_widget"
	}
	return &agent.AskUserRequest{
		Question:  captchaAskQuestion,
		Options:   []string{"继续"},
		Context:   ctx,
		InputType: "confirm",
	}
}

// captchaWidgetFromSignals mirrors the page script. iframeSrcs are visible,
// sized frames only; visibleChallenge is a visible captcha box with something
// to act on (a class or id substring alone never sets it).
func captchaWidgetFromSignals(iframeSrcs []string, pageText string, visibleChallenge bool) bool {
	slider := strings.Contains(pageText, "拖动滑块")
	widgetIframe := false
	genericCaptchaIframe := false
	for _, src := range iframeSrcs {
		lower := strings.ToLower(src)
		if strings.Contains(lower, "recaptcha") || strings.Contains(lower, "hcaptcha") || strings.Contains(lower, "funcaptcha") {
			widgetIframe = true
		}
		if strings.Contains(lower, "captcha") {
			genericCaptchaIframe = true
		}
	}
	_ = genericCaptchaIframe // a bare captcha frame is the soft "captcha" flag only
	return widgetIframe || slider || visibleChallenge
}

// paymentConfirmFromSignals is true only for a card field or an external
// checkout frame. A pay button, a price, or the word 支付 is not enough.
func paymentConfirmFromSignals(hasCard, checkoutIframe bool) bool {
	return hasCard || checkoutIframe
}

// consentDialogFromSignals ignores a cookie accept. A separate consent
// dialog still counts.
func consentDialogFromSignals(cookieAccept, consentDialog bool) bool {
	if cookieAccept {
		return false
	}
	return consentDialog
}

func (s *BrowserAgentSession) lastSnapshotFlags() (BrowserPageFlags, bool) {
	if s == nil {
		return BrowserPageFlags{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastSnapshotID == "" || s.snapshots == nil {
		return BrowserPageFlags{}, false
	}
	snap := s.snapshots[s.lastSnapshotID]
	if snap == nil {
		return BrowserPageFlags{}, false
	}
	return snap.PageFlags, true
}

// PeekPageFlags is the exported read-only page-flag peek used by speculative
// login/captcha/payment prechecks. It never clicks or types.
func (s *BrowserAgentSession) PeekPageFlags() (BrowserPageFlags, error) {
	return s.peekPageFlags()
}

func (s *BrowserAgentSession) peekPageFlags() (BrowserPageFlags, error) {
	if s != nil && s.peekFlags != nil {
		return s.peekFlags()
	}
	if s == nil || s.session == nil {
		return BrowserPageFlags{}, fmt.Errorf("browser session not connected")
	}
	raw, err := s.session.evalIsolated(browserPageFlagsScript, false, DefaultCmdTimeout)
	if err != nil {
		return BrowserPageFlags{}, err
	}
	var payload observePayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return BrowserPageFlags{}, fmt.Errorf("parse page flags: %w", err)
	}
	return payload.PageFlags, nil
}

func shouldAskCaptchaWidget(hasSnapshot, snapshotWidget, didPeek bool, peekedWidget bool, peekErr error) bool {
	if hasSnapshot && !snapshotWidget {
		return false
	}
	if didPeek {
		if peekErr != nil {
			return true
		}
		return peekedWidget
	}
	return hasSnapshot && snapshotWidget
}

func (s *BrowserAgentSession) personAskIfNeeded(action string) *BrowserActionResult {
	if held := s.challengeMutationResult(action); held != nil {
		return held
	}
	if ask := s.captchaAskIfNeeded(action); ask != nil {
		return ask
	}
	return s.qrAskIfNeeded(action)
}

func (s *BrowserAgentSession) captchaAskIfNeeded(action string) *BrowserActionResult {
	if !isCaptchaMutatingAction(action) {
		return nil
	}
	flags, hasSnapshot := s.lastSnapshotFlags()
	if hasSnapshot && !flags.CaptchaWidget {
		return nil
	}
	didPeek := false
	var peeked BrowserPageFlags
	var peekErr error
	if s != nil && s.session != nil && (!hasSnapshot || flags.CaptchaWidget) {
		didPeek = true
		peeked, peekErr = s.peekPageFlags()
	}
	if !shouldAskCaptchaWidget(hasSnapshot, flags.CaptchaWidget, didPeek, peeked.CaptchaWidget, peekErr) {
		return nil
	}
	return s.captchaAskResult(action)
}

func (s *BrowserAgentSession) captchaAskResult(action string) *BrowserActionResult {
	url := ""
	title := ""
	sessionID := ""
	if s != nil {
		s.mu.RLock()
		sessionID = s.ID
		if s.snapshots != nil && s.lastSnapshotID != "" {
			if snap := s.snapshots[s.lastSnapshotID]; snap != nil {
				url = snap.URL
				title = snap.Title
			}
		}
		s.mu.RUnlock()
	}
	ctx := strings.TrimSpace(strings.Join([]string{title, url}, " "))
	if err := s.handPageToUser("captcha_widget", url, title); err != nil && previewHandoffEnabled() {
		display := "用户已在预览中处理验证。先 probe，再继续。不要在对话里索要验证码。"
		if !errors.Is(err, errUserReleased) {
			display = err.Error()
		}
		return &BrowserActionResult{
			SessionID: sessionID,
			Action:    "browser_" + strings.TrimPrefix(action, "browser_"),
			Status:    "blocked",
			Display:   display,
			Detail:    "captcha_widget",
			Data: map[string]interface{}{
				"reason":     "captcha_widget",
				"page_flags": BrowserPageFlags{CaptchaWidget: true},
				"url":        url,
				"title":      title,
			},
		}
	}
	return &BrowserActionResult{
		SessionID: sessionID,
		Action:    "browser_" + strings.TrimPrefix(action, "browser_"),
		Status:    "ask",
		Display:   "page has a captcha challenge; the person solves it in the MaClaw preview (接管), then probe before clicking",
		Detail:    "captcha_widget",
		AskUser:   captchaAskUserRequest(ctx),
		Data: map[string]interface{}{
			"reason":     "captcha_widget",
			"page_flags": BrowserPageFlags{CaptchaWidget: true},
			"url":        url,
			"title":      title,
		},
	}
}

func (s *BrowserAgentSession) qrAskIfNeeded(action string) *BrowserActionResult {
	if !isCaptchaMutatingAction(action) {
		return nil
	}
	flags, ok := s.lastSnapshotFlags()
	if !ok || !flags.LoginQR {
		return nil
	}
	url, title := "", ""
	sessionID := ""
	if s != nil {
		s.mu.RLock()
		sessionID = s.ID
		if s.snapshots != nil && s.lastSnapshotID != "" {
			if snap := s.snapshots[s.lastSnapshotID]; snap != nil {
				url = snap.URL
				title = snap.Title
			}
		}
		s.mu.RUnlock()
	}
	if err := s.handPageToUser("qr", url, title); err != nil && previewHandoffEnabled() {
		display := "用户已在预览中完成扫码。先 probe，再继续。不要在对话里索要密码或验证码。"
		if !errors.Is(err, errUserReleased) {
			display = err.Error()
		}
		return &BrowserActionResult{
			SessionID: sessionID,
			Action:    "browser_" + strings.TrimPrefix(action, "browser_"),
			Status:    "blocked",
			Display:   display,
			Detail:    "login_qr",
		}
	}
	return &BrowserActionResult{
		SessionID: sessionID,
		Action:    "browser_" + strings.TrimPrefix(action, "browser_"),
		Status:    "ask",
		Display:   "page has a QR sign-in; the person scans it in the MaClaw preview (接管), then probe before clicking",
		Detail:    "login_qr",
	}
}

func (s *BrowserAgentSession) rememberSubmitClickIfOK(key string, result *BrowserActionResult) {
	if s == nil || result == nil || key == "" {
		return
	}
	// "unchanged" still means the click was sent. Remember it so a fast batch
	// stop does not turn into an immediate second submit.
	if result.Status != "ok" && result.Status != "unchanged" {
		return
	}
	s.rememberSubmitClick(key)
}
