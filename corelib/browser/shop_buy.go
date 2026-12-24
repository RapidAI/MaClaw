package browser

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ShopSpecGroup is one variant group on a product page that has no selected
// option yet (颜色/尺寸/规格). Clicking the buy bar in this state only pops a
// "请选择" toast, so ShopBuy reports the groups instead of clicking.
type ShopSpecGroup struct {
	Name    string   `json:"name,omitempty"`
	Options []string `json:"options,omitempty"`
}

// ShopBuyResult reports what the product buy-bar click did.
type ShopBuyResult struct {
	PageURL    string          `json:"page_url,omitempty"`
	PageTitle  string          `json:"page_title,omitempty"`
	Product    string          `json:"product,omitempty"`
	Price      string          `json:"price,omitempty"`
	Clicked    string          `json:"clicked,omitempty"`
	LandedURL  string          `json:"landed_url,omitempty"`
	Note       string          `json:"note,omitempty"`
	Found      []string        `json:"found,omitempty"`
	SpecGroups []ShopSpecGroup `json:"spec_groups,omitempty"`
	NeedSpec   bool            `json:"need_spec,omitempty"`
	Disabled   bool            `json:"disabled,omitempty"`
}

// shopBuyScanJS reads the product header and the buy bar, then clicks the
// button matching the mode it is given. 立即购买/去结算-class controls only
// open a page that still needs the final submit click — the checkout guard
// owns that click — so clicking them here stays inside the same rule as
// shop_pick's navigate. It never touches 提交订单/支付 controls.
const shopBuyScanJS = `(() => {
  const mode = %s;
  const norm = s => String(s || '').replace(/\s+/g, ' ').trim();
  const visible = el => {
    if (!el || !el.getBoundingClientRect) return false;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) return false;
    const st = getComputedStyle(el);
    return !(st && (st.display === 'none' || st.visibility === 'hidden'));
  };
  const textOf = el => norm(el.innerText || el.textContent || el.value || el.getAttribute('aria-label') || '');
  const cleanTitle = s => {
    let t = norm(s).replace(/【[^】]*】$/, '').trim();
    // Strip trailing " - SiteName" / " | SiteName" / " _ SiteName" generically.
    t = t.replace(/\s*[-–—|_]\s*[^-–—|_]{1,24}$/, '').trim() || t;
    return t;
  };
  const looksLikeTitle = s => {
    const stripped = norm(s).replace(/\b(?:rmb|cny|usd|hkd|eur|gbp|jpy)\b/gi, '');
    const letters = stripped.match(/[\p{L}]/gu);
    return !!(letters && letters.length >= 2);
  };
  let product = '';
  // 1. Standard structured product metadata (JSON-LD, OpenGraph, microdata).
  for (const sc of Array.from(document.querySelectorAll('script[type="application/ld+json"]'))) {
    if (product) break;
    try {
      const data = JSON.parse(sc.textContent || '');
      const stack = Array.isArray(data) ? data.slice() : [data];
      while (stack.length && !product) {
        const node = stack.shift();
        if (!node || typeof node !== 'object') continue;
        if (Array.isArray(node['@graph'])) stack.push(...node['@graph']);
        const tp = node['@type'];
        const isProd = tp === 'Product' || (Array.isArray(tp) && tp.includes('Product'));
        if (isProd && typeof node.name === 'string') {
          const c = cleanTitle(node.name).slice(0, 200);
          if (looksLikeTitle(c)) product = c;
        }
      }
    } catch (_) {}
  }
  if (!product) {
    for (const sel of ['meta[property="og:title"]', 'meta[name="twitter:title"]']) {
      const m = document.querySelector(sel);
      if (m) {
        const c = cleanTitle(m.getAttribute('content')).slice(0, 200);
        if (looksLikeTitle(c)) { product = c; break; }
      }
    }
  }
  if (!product) {
    const micro = document.querySelector('[itemprop="name"]');
    if (micro && visible(micro)) {
      const c = cleanTitle(textOf(micro)).slice(0, 200);
      if (looksLikeTitle(c)) product = c;
    }
  }
  // 2. Site-agnostic visual prominence: rank visible headings and prominent
  // text blocks in the main content area by font size, tag weight, and top
  // placement instead of relying on site-specific CSS classes.
  if (!product) {
    const buyActionRe = /^(加入购物车|加入购物袋|添加至购物车|立即购买|马上抢|立即抢购|马上购买|去结算|提交订单|add to cart|buy now|checkout)$/i;
    const vw = window.innerWidth || 1280;
    const vh = window.innerHeight || 800;
    let best = '', bestScore = -1;
    const nodes = document.querySelectorAll('h1, h2, [class*="title"], [class*="name"], [class*="sku"], [data-testid*="title"]');
    for (const el of Array.from(nodes).slice(0, 120)) {
      if (!visible(el)) continue;
      if (el.closest('nav, header, footer, aside, button, [role="navigation"], [role="banner"]')) continue;
      const r = el.getBoundingClientRect();
      if (r.top < 0 || r.top > vh * 0.85 || r.width < 60 || r.height > 260) continue;
      const c = cleanTitle(textOf(el)).slice(0, 200);
      if (c.length < 4 || c.length > 200 || buyActionRe.test(c) || !looksLikeTitle(c)) continue;
      const fs = parseFloat(getComputedStyle(el).fontSize || '0') || 0;
      const tag = (el.tagName || '').toUpperCase();
      let score = fs * 2;
      if (tag === 'H1') score += 30;
      else if (tag === 'H2') score += 12;
      if (r.top < vh * 0.5) score += 10;
      if (r.left > vw * 0.1 && r.left < vw * 0.8) score += 6;
      if (c.length >= 8 && c.length <= 120) score += 8;
      if (score > bestScore) { bestScore = score; best = c; }
    }
    if (best) product = best;
  }
  // 3. Generic document.title fallback (still rejecting price-only titles).
  if (!product) {
    const c = cleanTitle(document.title).slice(0, 200);
    if (looksLikeTitle(c)) product = c;
  }
  let price = '';
  for (const sel of ['.summary-price .p-price .price', '.p-price .price', '.price.J-p-', '#jd-price', '.dd .p-price .price', '.summary-first .price', '.tm-price', '.price']) {
    const el = document.querySelector(sel);
    if (el && visible(el) && textOf(el)) { price = textOf(el).slice(0, 80); break; }
  }
  // Variant groups (颜色/尺寸/口味) with no selected option.
  const groups = [];
  const seenGroup = new Set();
  document.querySelectorAll('#choose-attrs .dd, .item-choose .dd, .sku-attrs [class*="item"], .J_TSaleProp .tb-prop').forEach(dd => {
    const opts = Array.from(dd.querySelectorAll('li, .item a, a.sku-attr-value, [class*="sku-item"], .tb-prop li')).filter(visible);
    if (!opts.length) return;
    const chosen = dd.querySelector('li.selected, li.check, .selected, .tb-selected, [class*="selected"]');
    if (chosen) return;
    const name = norm((dd.previousElementSibling && dd.previousElementSibling.innerText) || (dd.parentElement && dd.parentElement.querySelector('.dt, .sku-name-label') || {}).innerText || '');
    const key = name + '|' + opts.length;
    if (seenGroup.has(key)) return;
    seenGroup.add(key);
    groups.push({name, options: opts.slice(0, 8).map(o => textOf(o).slice(0, 40)).filter(Boolean)});
  });
  const want = mode === 'add_cart'
    ? [/加入购物车/, /加入购物袋/, /添加至购物车/, /add to cart/i]
    : [/立即购买/, /马上抢/, /立即抢购/, /马上购买/, /buy now/i];
  const buyRe = /购物车|购买|抢购|预定|预订|下单|cart|buy/i;
  const leafBuyRe = /^(加入购物车|加入购物袋|添加至购物车|立即购买|马上抢|立即抢购|马上购买|立即预定|立即预订)$/;
  const found = [];
  let picked = null, pickedLabel = '', pickedDisabled = false;
  const disabledOf = el => !!(el.disabled || el.getAttribute('aria-disabled') === 'true' || /\b(disabled|grey|no-buy|soldout|sold-out)\b/i.test(el.className || ''));
  const consider = els => {
    els.forEach(el => {
      if (!visible(el)) return;
      const t = textOf(el);
      if (!t || t.length > 20 || !buyRe.test(t)) return;
      if (found.length < 8 && found.indexOf(t) < 0) found.push(t);
      if (!want.some(re => re.test(t))) return;
      if (disabledOf(el)) { pickedDisabled = true; return; }
      const r = el.getBoundingClientRect();
      const area = r.width * r.height;
      const prevArea = picked ? (() => { const pr = picked.getBoundingClientRect(); return pr.width * pr.height; })() : 0;
      if (area > prevArea) { picked = el; pickedLabel = t; }
    });
  };
  consider(Array.from(document.querySelectorAll('a, button, [role="button"], .btn, .yui3-button, input[type="button"], input[type="submit"]')));
  // New-layout shops render the buy bar as plain divs (React click handlers)
  // that no interactive-element selector reaches: fall back to leaf nodes
  // whose whole text is exactly a buy phrase, largest box first.
  if (!picked) {
    consider(Array.from(document.querySelectorAll('div, span')).filter(el => leafBuyRe.test(textOf(el))));
  }
  // Any unchosen spec turns the click into a "请选择规格" toast: report the
  // groups and leave the page untouched, whichever mode was asked for.
  if (picked && groups.length === 0) {
    picked.click();
    return JSON.stringify({url: location.href, title: document.title, product: product, price: price, clicked: pickedLabel, found: found});
  }
  return JSON.stringify({url: location.href, title: document.title, product: product, price: price, clicked: '', found: found, spec_groups: groups, need_spec: groups.length > 0, disabled: pickedDisabled});
})()`

// shopBuyStateJS reads the page after the buy-bar click: cart badge, the
// success overlay, or a toast explaining why nothing happened.
const shopBuyStateJS = `(() => {
  const norm = s => String(s || '').replace(/\s+/g, ' ').trim();
  const visible = el => {
    if (!el || !el.getBoundingClientRect) return false;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) return false;
    const st = getComputedStyle(el);
    return !(st && (st.display === 'none' || st.visibility === 'hidden'));
  };
  const body = norm(document.body ? document.body.innerText : '');
  let overlay = '';
  document.querySelectorAll('[class*="succ"], [class*="add-cart"], [class*="toast"], [class*="modal"], [class*="dialog"], .content').forEach(el => {
    if (overlay || !visible(el)) return;
    const t = norm(el.innerText || el.textContent || '');
    if (/已成功?加入购物车|成功加入购物车|已加入购物车|added to cart/i.test(t)) overlay = t.slice(0, 160);
  });
  let toast = '';
  const m = body.match(/请选择[^。\n]{0,40}|该商品[^。\n]{0,40}|已售罄|无货|库存不足/);
  if (m) toast = m[0];
  let cart = '';
  for (const sel of ['#shopping-amount', '.shopping-amount', '.cart-num', '.cart-count', '#J_MiniCartNum', '.number']) {
    const el = document.querySelector(sel);
    if (el && visible(el) && norm(el.innerText || el.textContent)) { cart = norm(el.innerText || el.textContent).slice(0, 12); break; }
  }
  return JSON.stringify({url: location.href, title: document.title, overlay: overlay, cart: cart, toast: toast});
})()`

// ShopBuy clicks the product page's buy bar. mode "add_cart" prefers
// 加入购物车; anything else (default "buy_now") prefers 立即购买/马上抢,
// which lands on the order-confirm page — the submit click there is still
// the checkout guard's job. Spec groups the shop insists on get reported,
// not guessed.
func (s *BrowserAgentSession) ShopBuy(mode string) (*BrowserActionResult, ShopBuyResult, error) {
	defer s.beginBrowserOperation()()
	if s == nil || s.session == nil {
		return nil, ShopBuyResult{}, fmt.Errorf("browser session not connected")
	}
	if err := s.blockIfUserHolds(); err != nil {
		return nil, ShopBuyResult{}, err
	}
	if ask := s.personAskIfNeeded("shop_buy"); ask != nil {
		return ask, ShopBuyResult{}, nil
	}
	if !s.IsTargetAlive() {
		return nil, ShopBuyResult{}, fmt.Errorf("browser target is gone (destroyed or detached); retry the operation — session will auto-recover")
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "add_cart" {
		mode = "buy_now"
	}
	modeJSON, _ := json.Marshal(mode)
	raw, err := s.session.EvalTimeout(fmt.Sprintf(shopBuyScanJS, modeJSON), 5*time.Second)
	if err != nil {
		return nil, ShopBuyResult{}, fmt.Errorf("read product buy bar: %w", err)
	}
	var scan struct {
		URL        string          `json:"url"`
		Title      string          `json:"title"`
		Product    string          `json:"product"`
		Price      string          `json:"price"`
		Clicked    string          `json:"clicked"`
		Found      []string        `json:"found"`
		SpecGroups []ShopSpecGroup `json:"spec_groups"`
		NeedSpec   bool            `json:"need_spec"`
		Disabled   bool            `json:"disabled"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &scan); err != nil {
		return nil, ShopBuyResult{}, fmt.Errorf("parse product buy bar: %w", err)
	}
	res := ShopBuyResult{PageURL: scan.URL, PageTitle: scan.Title, Product: scan.Product, Price: scan.Price, Clicked: scan.Clicked, Found: scan.Found, SpecGroups: scan.SpecGroups, NeedSpec: scan.NeedSpec, Disabled: scan.Disabled}
	if scan.NeedSpec {
		return nil, res, nil
	}
	if scan.Clicked == "" {
		if len(scan.Found) == 0 {
			return nil, res, fmt.Errorf("no buy controls found on this page")
		}
		return nil, res, fmt.Errorf("buy controls found (%s) but none matched mode %s", strings.Join(scan.Found, ", "), mode)
	}
	time.Sleep(1800 * time.Millisecond)
	state, err := s.session.EvalTimeout(shopBuyStateJS, 5*time.Second)
	if err == nil {
		var st struct {
			URL     string `json:"url"`
			Overlay string `json:"overlay"`
			Cart    string `json:"cart"`
			Toast   string `json:"toast"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(state)), &st) == nil {
			res.LandedURL = st.URL
			var notes []string
			if st.Overlay != "" {
				notes = append(notes, st.Overlay)
			}
			if st.Cart != "" {
				notes = append(notes, "cart badge "+st.Cart)
			}
			if st.Toast != "" && st.Overlay == "" {
				notes = append(notes, st.Toast)
			}
			res.Note = strings.Join(notes, "; ")
		}
	}
	return nil, res, nil
}
