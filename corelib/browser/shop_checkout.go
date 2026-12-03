package browser

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ShopCheckoutResult reports the safe cart -> order-confirm transition.
// The final submit-order/pay control is deliberately not clicked here: the
// checkout guard owns that irreversible step and asks the person first.
type ShopCheckoutResult struct {
	PageURL     string   `json:"page_url,omitempty"`
	PageTitle   string   `json:"page_title,omitempty"`
	State       string   `json:"state,omitempty"`
	Clicked     string   `json:"clicked,omitempty"`
	LandedURL   string   `json:"landed_url,omitempty"`
	LandedTitle string   `json:"landed_title,omitempty"`
	Note        string         `json:"note,omitempty"`
	Found       []string       `json:"found,omitempty"`
	Cart        *ShopCartAudit `json:"cart,omitempty"`
}

// shopCheckoutScanJS finds the cart settlement control. It accepts only the
// navigation-class control (去结算/proceed to checkout). Final submission
// labels are reported as state=order and are never activated by this action.
const shopCheckoutScanJS = `(() => {
  const doClick = %s;
  const expectPhrase = %s;
  const doNormalize = %s;
  const norm = s => String(s || '').replace(/\s+/g, ' ').trim();
  // Cart row audit: rows owning a checkbox, their check state, text, quantity.
  // Zero rows means "not a readable cart" and callers fall back to pre-audit
  // behavior rather than blocking checkout. Guards the money-loss bug where
  // previously-checked rows ride into settlement (去结算 (2), JD 2026-12-03).
  const rowsOf = () => {
    const rows = [];
    const seen = new Set();
    const consider = (box) => {
      let row = box.closest('.item-item, .goods-item, .cart-item, [class*="item-form"], li, tr') || box.parentElement;
      for (let i = 0; row && i < 4 && !row.innerText; i++) row = row.parentElement;
      if (!row || seen.has(row)) return;
      seen.add(row);
      const text = norm(row.innerText || '').slice(0, 300);
      if (!text || text.length < 8) return;
      const qty = row.querySelector('input[type="text"], input[type="number"], input.quantity, .quantity input, [class*="num"] input, input[data-num]');
      rows.push({checked: !box.disabled && !!box.checked, disabled: !!box.disabled, text: text, qty: qty ? String(qty.value || '') : '', box: box});
    };
    document.querySelectorAll('input[type="checkbox"]').forEach(consider);
    return rows;
  };
  const matchRow = (row, phrase) => {
    if (!phrase) return false;
    // Cart rows often render a shortened title, so the whole product title is
    // too strict a needle. The first 12 chars of a CJK-ish title are specific
    // enough in practice; latin phrases also match on any whitespace word.
    const head = phrase.slice(0, 12);
    if (head.length >= 4 && row.text.includes(head)) return true;
    const words = phrase.split(/\s+/).filter(w => w.length >= 4);
    return words.some(w => row.text.includes(w));
  };
  let cartAudit = null;
  try {
    const rows = rowsOf();
    if (rows.length > 0) {
      const checked = rows.filter(r => r.checked);
      cartAudit = {
        rows: rows.length,
        checked: checked.length,
        titles: checked.slice(0, 5).map(r => r.text.slice(0, 60))
      };
      if (doNormalize && expectPhrase) {
        const matching = rows.filter(r => matchRow(r, expectPhrase));
        const others = rows.filter(r => !matchRow(r, expectPhrase));
        let changed = false;
        others.filter(r => r.checked).forEach(r => { r.box.click(); changed = true; });
        if (matching.length === 1 && !matching[0].checked) { matching[0].box.click(); changed = true; }
        if (changed) {
          const after = rowsOf();
          const stillBad = after.some(r => r.checked && !matchRow(r, expectPhrase));
          const goodOnes = after.filter(r => r.checked && matchRow(r, expectPhrase));
          cartAudit.normalized = !stillBad && goodOnes.length === 1;
          cartAudit.checked_after = after.filter(r => r.checked).length;
        } else {
          const goodOnes = rows.filter(r => r.checked && matchRow(r, expectPhrase));
          const badOnes = rows.filter(r => r.checked && !matchRow(r, expectPhrase));
          cartAudit.normalized = badOnes.length === 0 && goodOnes.length === 1;
        }
      }
    }
  } catch (e) {}

  const visible = el => {
    if (!el || !el.getBoundingClientRect) return false;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) return false;
    const st = getComputedStyle(el);
    return !(st && (st.display === 'none' || st.visibility === 'hidden'));
  };
  const textOf = el => norm(el.innerText || el.textContent || el.value || el.getAttribute('aria-label') || el.title || '');
  const finalRe = /提交订单|确认订单并支付|立即支付|立即付款|去支付|去付款|确认支付|pay now|place (your )?order/i;
  const safeRe = /^(去结算|领券结算|结算|去购物车结算|checkout|check out|proceed to checkout)(\s*\(\s*\d+\s*\))?$/i;
  const looseRe = /去结算|领券结算|proceed to checkout|checkout/i;
  const disabledOf = el => !!(el.disabled || el.getAttribute('aria-disabled') === 'true' || /\b(disabled|grey)\b/i.test(el.className || ''));
  const found = [], finalFound = [];
  let best = null, bestLabel = '', bestScore = 0, disabled = false;
  const consider = el => {
    if (!visible(el)) return;
    const t = textOf(el);
    if (!t || t.length > 30) return;
    if (finalRe.test(t)) {
      if (finalFound.length < 8 && finalFound.indexOf(t) < 0) finalFound.push(t);
      return;
    }
    if (!(safeRe.test(t) || (t.length <= 12 && looseRe.test(t)))) return;
    if (found.length < 8 && found.indexOf(t) < 0) found.push(t);
    if (disabledOf(el)) { disabled = true; return; }
    const r = el.getBoundingClientRect();
    let score = r.width * r.height;
    if (safeRe.test(t)) score *= 3;
    if (/^去结算/.test(t)) score *= 2;
    if (score > bestScore) { best = el; bestLabel = t; bestScore = score; }
  };
  document.querySelectorAll('a, button, [role="button"], input[type="button"], input[type="submit"], .btn, .submit-btn, .checkout-btn').forEach(consider);
  if (!best) {
    document.querySelectorAll('div, span').forEach(el => {
      const t = textOf(el);
      if (safeRe.test(t)) consider(el);
    });
  }
  const body = norm(document.body ? document.body.innerText : '').slice(0, 4000);
  const place = location.href + ' ' + document.title;
  // Every shop page can carry a header/cart icon containing 购物车. Only the
  // URL/title classify the cart; order words in the body classify the review
  // page because JD's confirm page often keeps cart navigation in the shell.
  const orderPage = /trade\.jd\.com\/shopping\/order|order-confirm|order_confirm|checkout|cashier|确认订单|订单确认|收银台/i.test(place);
  const cartPage = /cart\.jd\.com|\/cart|shopping-cart|shoppingcart|购物车/i.test(place);
  const orderish = orderPage || finalFound.length > 0 || /确认订单|订单确认|应付总额|实付款|收银台|order summary/i.test(body);
  let state = 'unknown';
  if (orderish) state = 'order';
  if (!orderish && cartPage) state = 'cart';
  if (best && doClick) {
    best.click();
    state = 'clicked';
  }
  return JSON.stringify({url: location.href, title: document.title, state: state, clicked: best && doClick ? bestLabel : '', found: found, final_found: finalFound, disabled: disabled, cart: cartAudit});
})()`

func shoppingPageKind(rawURL, title string) string {
	text := strings.ToLower(strings.TrimSpace(rawURL + " " + title))
	switch {
	case strings.Contains(text, "trade.jd.com/shopping/order"),
		strings.Contains(text, "confirm order"),
		strings.Contains(text, "order-confirm"),
		strings.Contains(text, "order_confirm"),
		strings.Contains(text, "checkout"),
		strings.Contains(text, "cashier"),
		strings.Contains(text, "确认订单"),
		strings.Contains(text, "订单确认"),
		strings.Contains(text, "收银台"):
		return "order"
	case strings.Contains(text, "cart.jd.com"),
		strings.Contains(text, "/cart"),
		strings.Contains(text, "shoppingcart"),
		strings.Contains(text, "shopping-cart"):
		return "cart"
	default:
		return ""
	}
}

func shoppingWorkspaceTarget(pages []TargetInfo, currentID string) string {
	currentKind := ""
	bestOrder, bestCart := "", ""
	for _, page := range pages {
		if page.Type != "page" || strings.TrimSpace(page.ID) == "" || page.WebSocketDebugURL == "" {
			continue
		}
		kind := shoppingPageKind(page.URL, page.Title)
		if page.ID == currentID {
			currentKind = kind
		}
		if kind == "order" && bestOrder == "" {
			bestOrder = page.ID
		}
		if kind == "cart" && bestCart == "" {
			bestCart = page.ID
		}
	}
	// Once an order-confirm document exists, never send the agent back to the
	// cart. Regression to the cart was the visible loop in the JD run.
	if bestOrder != "" {
		return bestOrder
	}
	if currentKind != "" {
		return currentID
	}
	if bestCart != "" {
		return bestCart
	}
	return currentID
}

func shoppingCartURLForPage(rawURL string) string {
	switch loggedInSiteRoot(hostFromURL(rawURL)) {
	case "jd.com":
		return "https://cart.jd.com/cart.action"
	case "taobao.com":
		return "https://cart.taobao.com/cart.htm"
	case "tmall.com":
		return "https://cart.tmall.com/cart.htm"
	default:
		return ""
	}
}

func (s *BrowserAgentSession) adoptBrowserTarget(targetID string) error {
	if s == nil || s.session == nil || strings.TrimSpace(targetID) == "" {
		return fmt.Errorf("browser session not connected")
	}
	if activeTargetID(s.session) == targetID {
		return nil
	}
	if err := s.session.SwitchPage(targetID); err != nil {
		return err
	}
	s.mu.Lock()
	s.TargetID = targetID
	s.snapshots = map[string]*BrowserSnapshot{}
	s.lastSnapshotID = ""
	s.resetTargetGone()
	s.mu.Unlock()
	s.startEventPump()
	return nil
}

func (s *BrowserAgentSession) adoptShoppingWorkspace() {
	if s == nil || s.session == nil {
		return
	}
	pages, err := s.session.ListPages()
	if err != nil || len(pages) == 0 {
		return
	}
	current := activeTargetID(s.session)
	if next := shoppingWorkspaceTarget(pages, current); next != "" && next != current {
		_ = s.adoptBrowserTarget(next)
	}
}

// ShopCartAudit is the deterministic read of the cart's checked rows, the
// guard against pre-checked rows riding into checkout (去结算 (2) when one
// item was ordered, JD 2026-12-03).
type ShopCartAudit struct {
	Rows         int      `json:"rows"`
	Checked      int      `json:"checked"`
	Titles       []string `json:"titles"`
	Normalized   bool     `json:"normalized"`
	CheckedAfter int      `json:"checked_after"`
}

func (s *BrowserAgentSession) scanShopCheckout(doClick bool, expect string, normalize bool) (ShopCheckoutResult, error) {
	flag := "false"
	if doClick {
		flag = "true"
	}
	expectJS, _ := json.Marshal(expect)
	normalizeJS := "false"
	if normalize {
		normalizeJS = "true"
	}
	raw, err := s.session.EvalTimeout(fmt.Sprintf(shopCheckoutScanJS, flag, string(expectJS), normalizeJS), 5*time.Second)
	if err != nil {
		return ShopCheckoutResult{}, err
	}
	var scan struct {
		URL        string   `json:"url"`
		Title      string   `json:"title"`
		State      string   `json:"state"`
		Clicked    string   `json:"clicked"`
		Found      []string `json:"found"`
		FinalFound []string `json:"final_found"`
		Disabled   bool           `json:"disabled"`
		Cart       *ShopCartAudit `json:"cart"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &scan); err != nil {
		return ShopCheckoutResult{}, err
	}
	res := ShopCheckoutResult{PageURL: scan.URL, PageTitle: scan.Title, State: scan.State, Clicked: scan.Clicked, Found: scan.Found, Cart: scan.Cart}
	if scan.Disabled && scan.Clicked == "" {
		res.Note = "settlement control is disabled; select exactly the intended cart items first"
	}
	if len(scan.FinalFound) > 0 {
		res.Note = strings.TrimSpace(res.Note + " final submit controls visible: " + strings.Join(scan.FinalFound, ", "))
	}
	return res, nil
}

// ShopCheckout moves from a shopping cart to the order-confirm page. It is
// deterministic because repeated model-written scripts/clicks were observed
// oscillating between product, cart and order pages on JD. It never activates
// the final submit-order/pay control.
// ShopCheckout moves from cart to the order-confirm page. expectProduct is
// the title-ish phrase of the item this run actually bought (captured at
// shop_buy time); when non-empty the cart audit unchecks every other checked
// row before settling, and refuses outright when the cart cannot be reduced
// to exactly that one item — the deterministic guard against paying for
// pre-checked leftover rows (去结算 (2), JD 2026-12-03).
func (s *BrowserAgentSession) ShopCheckout(expectProduct string) (*BrowserActionResult, ShopCheckoutResult, error) {
	defer s.beginBrowserOperation()()
	if s == nil || s.session == nil {
		return nil, ShopCheckoutResult{}, fmt.Errorf("browser session not connected")
	}
	if err := s.blockIfUserHolds(); err != nil {
		return nil, ShopCheckoutResult{}, err
	}
	if ask := s.personAskIfNeeded("shop_checkout"); ask != nil {
		return ask, ShopCheckoutResult{}, nil
	}
	if !s.IsTargetAlive() {
		return nil, ShopCheckoutResult{}, fmt.Errorf("browser target is gone (destroyed or detached); retry the operation — session will auto-recover")
	}
	s.adoptShoppingWorkspace()
	// add_cart often leaves the agent on the product page while the cart is
	// not open in any tab. Open the cart once instead of making the model
	// rediscover that navigation with scripts or coordinate clicks.
	if shoppingPageKind(s.CurrentURL(), "") == "" {
		if cartURL := shoppingCartURLForPage(s.CurrentURL()); cartURL != "" {
			_, _ = s.navigate(cartURL)
			s.adoptShoppingWorkspace()
		}
	}
	scan, err := s.scanShopCheckout(true, expectProduct, true)
	if err != nil {
		return nil, scan, fmt.Errorf("read cart checkout controls: %w", err)
	}
	res := scan
	if scan.State == "cart" && scan.Cart != nil && scan.Cart.Rows > 0 && strings.TrimSpace(expectProduct) != "" {
		audit := scan.Cart
		warn := ""
		refuse := false
		switch {
		case audit.Checked == 0:
			warn = fmt.Sprintf("cart rows are readable but nothing is checked; check exactly the purchased item (%s) first", expectProduct)
			refuse = true
		case !audit.Normalized:
			warn = fmt.Sprintf("cart has %d checked row(s) not reducing to the single purchased item (%s): [%s] — paying now would buy the wrong goods; uncheck everything else first", audit.Checked, expectProduct, strings.Join(audit.Titles, " | "))
			refuse = true
		}
		if refuse {
			if scan.Clicked != "" {
				// The settlement control fired in the same scan. Too late to
				// hold the transition — surface the mismatch loudly instead so
				// the model (and the person verifying) sees it on the order
				// page rather than inside a refused error.
				res.Note = strings.TrimSpace(res.Note + " WARNING: " + warn)
			} else {
				return nil, res, fmt.Errorf("%s", warn)
			}
		}
	}
	if scan.Clicked != "" {
		time.Sleep(1800 * time.Millisecond)
		s.adoptShoppingWorkspace()
		if after, readErr := s.scanShopCheckout(false, expectProduct, false); readErr == nil {
			res.LandedURL = after.PageURL
			res.LandedTitle = after.PageTitle
			if after.State != "" {
				res.State = after.State
			}
		}
		if res.LandedURL == "" {
			res.LandedURL = scan.PageURL
			res.LandedTitle = scan.PageTitle
		}
		return nil, res, nil
	}
	if scan.State == "order" {
		res.Note = strings.TrimSpace(res.Note + " already on the order/payment review page; do not go back to the cart. Verify item, quantity, address and total, then click the final submit/pay control once as its own single step so the person can confirm it.")
		return nil, res, nil
	}
	if len(scan.Found) == 0 {
		return nil, res, fmt.Errorf("no safe cart settlement control found on this page; call shop_checkout only after the cart is open")
	}
	return nil, res, fmt.Errorf("settlement controls found (%s) but none could be clicked", strings.Join(scan.Found, ", "))
}
