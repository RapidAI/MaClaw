package browser

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ShopSubmitResult reports the deterministic order-submit transition. The
// click itself only happens after the checkout gate has minted the one-shot
// execution permit for this browser session; without it the action fails
// closed before anything is activated.
type ShopSubmitResult struct {
	PageURL     string   `json:"page_url,omitempty"`
	PageTitle   string   `json:"page_title,omitempty"`
	State       string   `json:"state,omitempty"`
	Clicked     string   `json:"clicked,omitempty"`
	LandedURL   string   `json:"landed_url,omitempty"`
	LandedTitle string   `json:"landed_title,omitempty"`
	Note        string   `json:"note,omitempty"`
	Found       []string `json:"found,omitempty"`
}

// shopSubmitScanJS finds the final order-submit/pay control on the review or
// cashier page. Unlike shopCheckoutScanJS it never touches navigation-class
// controls; its only purpose is the guarded commit. doClick activates the
// best candidate — the Go side calls it only after the execution permit was
// consumed, so a raw DOM click here is the action the person approved.
const shopSubmitScanJS = `(() => {
  const doClick = %s;
  const norm = s => String(s || '').replace(/\s+/g, ' ').trim();
  const visible = el => {
    if (!el || !el.getBoundingClientRect) return false;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) return false;
    const st = getComputedStyle(el);
    return !(st && (st.display === 'none' || st.visibility === 'hidden'));
  };
  const textOf = el => norm(el.innerText || el.textContent || el.value || el.getAttribute('aria-label') || el.title || '');
  const finalRe = /^(提交订单|确认订单并支付|立即支付|立即付款|去支付|去付款|确认支付|确认付款|提交并支付|pay now|place (your )?order|submit order)(\s*[:：]?\s*[¥￥$]?\s*[\d.,]+){0,2}$/i;
  const looseRe = /提交订单|确认订单并支付|立即支付|立即付款|去支付|去付款|确认支付|确认付款|pay now|place (your )?order|submit order/i;
  const navRe = /去结算|领券结算|proceed to checkout|加入购物车|立即购买|add to cart|buy now/i;
  const disabledOf = el => !!(el.disabled || el.getAttribute('aria-disabled') === 'true' || /\b(disabled|grey)\b/i.test(el.className || ''));
  const found = [];
  let best = null, bestLabel = '', bestScore = 0, disabled = false;
  const consider = el => {
    if (!visible(el)) return;
    const t = textOf(el);
    if (!t || t.length > 40) return;
    if (navRe.test(t) && !looseRe.test(t)) return;
    if (!(finalRe.test(t) || (t.length <= 20 && looseRe.test(t)))) return;
    if (found.length < 8 && found.indexOf(t) < 0) found.push(t);
    if (disabledOf(el)) { disabled = true; return; }
    const r = el.getBoundingClientRect();
    let score = r.width * r.height;
    if (finalRe.test(t)) score *= 3;
    if (/[¥￥$]\s*\d/.test(t)) score *= 1.5;
    if (/^(提交订单|place (your )?order)/i.test(t)) score *= 2;
    if (score > bestScore) { best = el; bestLabel = t; bestScore = score; }
  };
  const collectDocs = (rootDoc) => {
    const docs = [];
    const visit = (d) => {
      if (!d || docs.indexOf(d) >= 0) return;
      docs.push(d);
      try {
        d.querySelectorAll('iframe, frame').forEach(f => {
          try { if (f.contentDocument) visit(f.contentDocument); } catch (e) {}
        });
      } catch (e) {}
    };
    visit(rootDoc);
    return docs;
  };
  const docs = collectDocs(document);
  docs.forEach(d => {
    try {
      d.querySelectorAll('a, button, [role="button"], input[type="button"], input[type="submit"], .btn, .submit-btn, .checkout-btn, [class*="pay"], [class*="submit"]').forEach(consider);
    } catch (e) {}
  });
  if (!best) {
    docs.forEach(d => {
      try {
        d.querySelectorAll('div, span').forEach(el => {
          const t = textOf(el);
          if (finalRe.test(t)) consider(el);
        });
      } catch (e) {}
    });
  }
  if (best && doClick) {
    // The runtime commit guard (installed by the page-script harness) would
    // refuse this click like any other. This element is the one sanctioned
    // exception: ShopSubmit only reaches it after the person's one-shot
    // permit was consumed and amount-verified against this page.
    try { best.scrollIntoView({block: 'center', inline: 'center'}); } catch (e) {}
    try { window.__maclawCommitAllow = best; } catch (e) {}
    try { if (best.ownerDocument && best.ownerDocument.defaultView) best.ownerDocument.defaultView.__maclawCommitAllow = best; } catch (e) {}
    best.click();
  }
  return JSON.stringify({url: location.href, title: document.title, clicked: best && doClick ? bestLabel : '', found: found, disabled: disabled, has: !!best});
})()`

func (s *BrowserAgentSession) scanShopSubmit(doClick bool) (ShopSubmitResult, error) {
	flag := "false"
	if doClick {
		flag = "true"
	}
	expr := fmt.Sprintf(shopSubmitScanJS, flag)
	parseScan := func(raw string) (struct {
		URL      string   `json:"url"`
		Title    string   `json:"title"`
		Clicked  string   `json:"clicked"`
		Found    []string `json:"found"`
		Disabled bool     `json:"disabled"`
		Has      bool     `json:"has"`
	}, error) {
		var scan struct {
			URL      string   `json:"url"`
			Title    string   `json:"title"`
			Clicked  string   `json:"clicked"`
			Found    []string `json:"found"`
			Disabled bool     `json:"disabled"`
			Has      bool     `json:"has"`
		}
		err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &scan)
		return scan, err
	}
	raw, err := s.session.EvalTimeout(expr, 5*time.Second)
	if err != nil {
		return ShopSubmitResult{}, err
	}
	scan, err := parseScan(raw)
	if err != nil {
		return ShopSubmitResult{}, err
	}
	// If the submit/pay button is inside a cross-origin iframe (such as JD's
	// embedded 确认订单/京东支付 modal on item.jd.com), scan attached CDP iframe
	// sessions so ShopSubmit can find and click it deterministically.
	if !scan.Has {
		frameSIDs := s.session.attachedFrameSessionIDs()
		deadline := time.Now().Add(3 * time.Second)
		for _, sid := range frameSIDs {
			rem := time.Until(deadline)
			if rem <= 0 {
				break
			}
			per := time.Second
			if rem < per {
				per = rem
			}
			fraw, ferr := s.session.EvalOnSessionTimeout(sid, expr, per)
			if ferr != nil || strings.TrimSpace(fraw) == "" {
				continue
			}
			fscan, perr := parseScan(fraw)
			if perr != nil {
				continue
			}
			for _, f := range fscan.Found {
				if len(scan.Found) < 8 {
					scan.Found = append(scan.Found, f)
				}
			}
			if fscan.Disabled {
				scan.Disabled = true
			}
			if fscan.Has || fscan.Clicked != "" {
				scan.Has = fscan.Has
				scan.Clicked = fscan.Clicked
				break
			}
		}
	}
	res := ShopSubmitResult{PageURL: scan.URL, PageTitle: scan.Title, Clicked: scan.Clicked, Found: scan.Found}
	if scan.Disabled && scan.Clicked == "" {
		res.Note = "the submit control is disabled; the page may still be loading or a required choice (address, invoice, agreement) is missing"
	}
	return res, nil
}

// ShopSubmit clicks the final order-submit/pay control once, deterministically.
// It exists because letting the model rediscover the control with probes,
// screenshots and stale refs cost minutes per order on JD. The irreversible
// click stays inside the same one-shot permit mechanism as a manual click:
// without the desktop gate's session permit the action fails closed, so a
// script or direct call cannot skip the person's confirmation.
func (s *BrowserAgentSession) ShopSubmit() (*BrowserActionResult, ShopSubmitResult, error) {
	defer s.beginBrowserOperation()()
	if s == nil || s.session == nil {
		return nil, ShopSubmitResult{}, fmt.Errorf("browser session not connected")
	}
	if err := s.blockIfUserHolds(); err != nil {
		return nil, ShopSubmitResult{}, err
	}
	if ask := s.personAskIfNeeded("shop_submit"); ask != nil {
		return ask, ShopSubmitResult{}, nil
	}
	if !s.IsTargetAlive() {
		return nil, ShopSubmitResult{}, fmt.Errorf("browser target is gone (destroyed or detached); retry the operation — session will auto-recover")
	}
	s.adoptShoppingWorkspace()
	scan, err := s.scanShopSubmit(false)
	if err != nil {
		return nil, scan, fmt.Errorf("read order submit controls: %w", err)
	}
	if len(scan.Found) == 0 {
		return nil, scan, fmt.Errorf("no order submit/pay control found on this page; call shop_submit only on the order-review or cashier page after verifying item, quantity, address and total")
	}
	// The permit spends the person's typed confirmation: its amount must match
	// this page's payable text, it is single-use, and any page mutation since
	// the approval has already invalidated it. Without it this stops here.
	if err := s.stopForCheckout(s.consumeCheckoutForExecution(s.checkoutPageText())); err != nil {
		return nil, scan, err
	}
	clicked, err := s.scanShopSubmit(true)
	if err != nil {
		return nil, clicked, fmt.Errorf("click order submit control: %w", err)
	}
	res := clicked
	res.State = "submitted"
	if clicked.Clicked == "" {
		return nil, res, fmt.Errorf("submit controls found (%s) but none could be clicked", strings.Join(clicked.Found, ", "))
	}
	time.Sleep(2500 * time.Millisecond)
	s.adoptShoppingWorkspace()
	if after, readErr := s.scanShopSubmit(false); readErr == nil {
		res.LandedURL = after.PageURL
		res.LandedTitle = after.PageTitle
	}
	if res.LandedURL == "" {
		res.LandedURL = clicked.PageURL
		res.LandedTitle = clicked.PageTitle
	}
	return nil, res, nil
}
