package browser

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ShopProductCandidate is one product card discovered on a shopping list page.
type ShopProductCandidate struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Price string `json:"price,omitempty"`
	Sales string `json:"sales,omitempty"`
	Text  string `json:"text,omitempty"`
	Index int    `json:"index"`
}

// ShopPickResult reports the product card chosen by ShopPick and the nearest
// alternatives shown to the model for audit.
type ShopPickResult struct {
	PageURL    string                 `json:"page_url,omitempty"`
	PageTitle  string                 `json:"page_title,omitempty"`
	Picked     ShopProductCandidate   `json:"picked"`
	Candidates []ShopProductCandidate `json:"candidates,omitempty"`
}

type shopProductExtraction struct {
	PageURL    string                 `json:"url"`
	PageTitle  string                 `json:"title"`
	Candidates []ShopProductCandidate `json:"candidates"`
}

const shopProductCandidatesJS = `(() => {
  const norm = s => String(s || '').replace(/\s+/g, ' ').trim();
  const visible = el => {
    if (!el || !el.getBoundingClientRect) return false;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) return false;
    const st = getComputedStyle(el);
    return !(st && (st.display === 'none' || st.visibility === 'hidden'));
  };
  const productURL = raw => {
    let host = '', path = '';
    try { const u = new URL(raw); host = u.hostname.toLowerCase(); path = u.pathname.toLowerCase(); } catch (e) { return false; }
    return /(^|\.)item\.jd\.com$/i.test(host) ||
      /(^|\.)item\.jd\.hk$/i.test(host) ||
      /(^|\.)item\.yiyaojd\.com$/i.test(host) ||
      /(^|\.)item\.taobao\.com$/i.test(host) ||
      /(^|\.)detail\.tmall\.com$/i.test(host) ||
      /(^|\.)detail\.taobao\.com$/i.test(host) ||
      /\/(?:dp|gp\/product)\/[A-Z0-9]{8,}/i.test(path);
  };
  const abs = raw => {
    try { return new URL(raw, location.href).href; } catch (e) { return ''; }
  };
  const firstLine = raw => {
    const lines = String(raw || '').split(/\n+/).map(norm).filter(Boolean);
    return lines.length ? lines[0] : '';
  };
  const out = [];
  const byURL = new Map();
  const anchors = Array.from(document.querySelectorAll('a[href]'));
  for (let i = 0; i < anchors.length; i++) {
    const a = anchors[i];
    if (!visible(a)) continue;
    const href = abs(a.getAttribute('href') || a.href || '');
    if (!productURL(href)) continue;
    let card = a;
    for (let p = a.parentElement; p && p !== document.body && p !== document.documentElement; p = p.parentElement) {
      const text = norm(p.innerText || p.textContent || '');
      if (!text || text.length > 1400) break;
      if (/[¥￥$]\s*\d|已售|评价|人买过|好评|sold|ratings?/i.test(text) || text.length >= 24) card = p;
    }
    const rawText = String((card && card.innerText) || a.innerText || a.textContent || '');
    const text = norm(rawText).slice(0, 1000);
    let title = norm(a.getAttribute('title') || a.getAttribute('aria-label') || a.innerText || a.textContent || '').slice(0, 240);
    if (!title) title = norm(firstLine(rawText)).slice(0, 240);
    const price = ((text.match(/[¥￥$]\s*\d[\d,]*(?:\.\d{1,2})?/) || [])[0] || '').replace(/\s+/g, '');
    const sales = ((text.match(/(?:已售|已卖|sold)\s*[^\s¥￥$]{0,24}|\d[\d.,]*\s*[万亿wWkK]?\+?\s*(?:条评价|人买过|人付款|reviews?|ratings?)/i) || [])[0] || '');
    const key = href.split('#')[0];
    const old = byURL.get(key);
    if (old) {
      if ((!old.title && title) || (title.length > old.title.length && title.length <= 240)) old.title = title;
      if (!old.price && price) old.price = price;
      if (!old.sales && sales) old.sales = sales;
      if (text.length > old.text.length) old.text = text;
      continue;
    }
    const item = {title, url: key, price, sales, text, index: out.length};
    byURL.set(key, item);
    out.push(item);
    if (out.length >= 100) break;
  }
  // The new JD search cards carry the sku on a wrapper attribute instead of
  // an item.jd.com anchor; the product URL is derived from data-sku.
  if (out.length === 0) {
    const seenSku = new Set();
    const cards = Array.from(document.querySelectorAll('[data-sku]'));
    for (let i = 0; i < cards.length; i++) {
      const card = cards[i];
      if (!visible(card)) continue;
      const sku = norm(card.getAttribute('data-sku') || '');
      if (!/^\d{5,}$/.test(sku) || seenSku.has(sku)) continue;
      seenSku.add(sku);
      const rawText = String(card.innerText || card.textContent || '');
      const text = norm(rawText).slice(0, 1000);
      if (!text) continue;
      let title = '';
      for (const line of String(rawText).split(/\n+/)) {
        const t = norm(line);
        if (t.length >= 8 && !/[¥￥$]\s*\d/.test(t) && !/^(广告|自营|新品|京东物流|旗舰店|北京预定)/.test(t)) { title = t.slice(0, 240); break; }
      }
      if (!title) title = norm(firstLine(rawText)).slice(0, 240);
      // A data-sku attribute also sits on non-product widgets (the collapse
      // control of the detail summary, recommendation chrome) whose first
      // line is a 2-4 character UI label like 收起. Real product cards carry
      // a real product title; anything shorter is not a product.
      if (title.length < 8) continue;
      const price = ((text.match(/[¥￥$]\s*\d[\d,]*(?:\.\d{1,2})?/) || [])[0] || '').replace(/\s+/g, '');
      const sales = ((text.match(/(?:已售|已卖|sold)\s*[^\s¥￥$]{0,24}|\d[\d.,]*\s*[万亿wWkK]?\+?\s*(?:条评价|人买过|人付款|reviews?|ratings?)/i) || [])[0] || '');
      const key = 'https://item.jd.com/' + sku + '.html';
      out.push({title, url: key, price, sales, text, index: out.length});
      if (out.length >= 100) break;
    }
  }
  return JSON.stringify({url: location.href, title: document.title || '', candidates: out});
})()`

// ShopPick chooses a product card on the current shopping search/list page and
// opens its product page. Selection itself is deterministic; Navigate still
// owns the person/page guards and tab handling.
func (s *BrowserAgentSession) ShopPick(query, prefer string, index int) (*BrowserActionResult, ShopPickResult, error) {
	defer s.beginBrowserOperation()()
	if s == nil || s.session == nil {
		return nil, ShopPickResult{}, fmt.Errorf("browser session not connected")
	}
	if err := s.blockIfUserHolds(); err != nil {
		return nil, ShopPickResult{}, err
	}
	if ask := s.personAskIfNeeded("shop_pick"); ask != nil {
		return ask, ShopPickResult{}, nil
	}
	if !s.IsTargetAlive() {
		return nil, ShopPickResult{}, fmt.Errorf("browser target is gone (destroyed or detached); retry the operation — session will auto-recover")
	}
	raw, err := s.session.EvalTimeout(shopProductCandidatesJS, 5*time.Second)
	if err != nil {
		return nil, ShopPickResult{}, fmt.Errorf("read shopping results: %w", err)
	}
	var page shopProductExtraction
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &page); err != nil {
		return nil, ShopPickResult{}, fmt.Errorf("parse shopping results: %w", err)
	}
	if len(page.Candidates) == 0 {
		page = s.shopPickOtherPage(page)
	}
	picked, ranked, err := PickShopProduct(page.Candidates, query, prefer, index)
	if err != nil {
		return nil, ShopPickResult{}, err
	}
	result := ShopPickResult{PageURL: page.PageURL, PageTitle: page.PageTitle, Picked: picked, Candidates: ranked}
	action, err := s.navigate(picked.URL)
	if err != nil {
		return nil, result, err
	}
	return action, result, nil
}

// shopPickOtherPage re-runs the card extraction on the other open tabs of the
// same site root. A pick that followed a dead product page (blocked listing,
// pruned tab) otherwise errors "no product links" while the search tab it
// came from is still open — the model then navigates back by hand, spawns
// another duplicate tab, and the repeat guard stops the whole run
// (bot_d02ef99d, run_f8d3f9bf). On a hit the found tab stays active; on a
// miss the original tab is restored and the caller reports the page as is.
func (s *BrowserAgentSession) shopPickOtherPage(page shopProductExtraction) shopProductExtraction {
	current := activeTargetID(s.session)
	root := loggedInSiteRoot(hostFromURL(page.PageURL))
	if root == "" || s.session == nil {
		return page
	}
	pages, err := s.session.ListPages()
	if err != nil {
		return page
	}
	tried := 0
	for _, p := range pages {
		if tried >= 4 {
			break
		}
		if p.Type != "page" || p.ID == "" || p.ID == current {
			continue
		}
		if loggedInSiteRoot(hostFromURL(p.URL)) != root {
			continue
		}
		tried++
		if err := s.session.SwitchPage(p.ID); err != nil {
			continue
		}
		raw, err := s.session.EvalTimeout(shopProductCandidatesJS, 5*time.Second)
		if err != nil {
			continue
		}
		var next shopProductExtraction
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &next); err == nil && len(next.Candidates) > 0 {
			return next
		}
	}
	if current != "" {
		_ = s.session.SwitchPage(current)
	}
	return page
}

// PickShopProduct ranks extracted product cards. Index is 1-based into the
// ranked list; 0 means the best candidate. prefer may be "sales",
// "cheapest", "single" or "first" (default).
func PickShopProduct(candidates []ShopProductCandidate, query, prefer string, index int) (ShopProductCandidate, []ShopProductCandidate, error) {
	ranked := RankShopProducts(candidates, query, prefer)
	if len(ranked) == 0 {
		return ShopProductCandidate{}, nil, fmt.Errorf("no product links found on this shopping page")
	}
	if index < 0 || index > len(ranked) {
		return ShopProductCandidate{}, nil, fmt.Errorf("shop_pick index must be between 1 and %d", len(ranked))
	}
	choice := 0
	if index > 0 {
		choice = index - 1
	}
	picked := ranked[choice]
	if len(ranked) > 5 {
		ranked = ranked[:5]
	}
	return picked, ranked, nil
}

// RankShopProducts is exported for tests and for callers that want to inspect
// the alternatives before navigating.
func RankShopProducts(candidates []ShopProductCandidate, query, prefer string) []ShopProductCandidate {
	terms := shopQueryTerms(query)
	prefer = strings.ToLower(strings.TrimSpace(prefer))
	single := prefer == "single" || shopSingleUnitQuery(query)
	scored := make([]ShopProductCandidate, 0, len(candidates))
	for _, c := range candidates {
		c.URL = normalizeShopProductURL(c.URL)
		c.Title = strings.TrimSpace(c.Title)
		c.Text = strings.TrimSpace(c.Text)
		c.Price = strings.TrimSpace(c.Price)
		c.Sales = strings.TrimSpace(c.Sales)
		if c.URL == "" || !looksLikeShopProductURL(c.URL) {
			continue
		}
		if c.Title == "" {
			c.Title = shopCandidateTitle(c.Text)
		}
		if c.Title == "" && c.Text == "" {
			continue
		}
		scored = append(scored, c)
	}
	sort.SliceStable(scored, func(i, j int) bool {
		si, sj := shopProductScore(scored[i], terms, prefer, single), shopProductScore(scored[j], terms, prefer, single)
		if si != sj {
			return si > sj
		}
		if prefer == "cheapest" {
			_, pi, iok := ParseMoney(scored[i].Price)
			_, pj, jok := ParseMoney(scored[j].Price)
			if iok != jok {
				return iok
			}
			if iok && pi != pj {
				return pi < pj
			}
		}
		return scored[i].Index < scored[j].Index
	})
	return scored
}

var shopTermRe = regexp.MustCompile(`[\p{L}\p{N}]+`)
var shopQuantityLeadRe = regexp.MustCompile(`^(?:一|两|1|2|壹|贰)?\s*(?:瓶|罐|件|个|包|盒|箱|只|支|台|部|桶|袋)`)

func shopQueryTerms(query string) []string {
	seen := map[string]bool{}
	var out []string
	for _, term := range shopTermRe.FindAllString(strings.ToLower(query), -1) {
		term = strings.TrimSpace(term)
		if stripped := strings.TrimSpace(shopQuantityLeadRe.ReplaceAllString(term, "")); stripped != "" {
			term = stripped
		}
		if term == "" || shopTermStopword(term) || seen[term] {
			continue
		}
		seen[term] = true
		out = append(out, term)
	}
	return out
}

func shopTermStopword(term string) bool {
	switch term {
	case "买", "购买", "下单", "商品", "京东", "淘宝", "天猫", "amazon", "销量", "最高", "最相关", "相关", "加入购物车", "购物车", "一瓶", "一罐", "一件", "一个", "单瓶", "单罐":
		return true
	default:
		return false
	}
}

func shopSingleUnitQuery(query string) bool {
	q := strings.ToLower(strings.ReplaceAll(query, " ", ""))
	return strings.Contains(q, "一瓶") || strings.Contains(q, "单瓶") || strings.Contains(q, "1瓶") || strings.Contains(q, "一罐") || strings.Contains(q, "单罐") || strings.Contains(q, "1罐")
}

var shopBulkRe = regexp.MustCompile(`(?i)(?:[x×*]\s*(?:[2-9]|\d{2,})\s*(?:瓶|罐|件|条|盒|包|袋)?|(?:[2-9]|\d{2,})\s*(?:瓶|罐|件|条|盒|包|袋)\s*(?:装|组合|礼盒)|整箱|箱装|量贩|批发|组合装|多件装|多瓶装|分享装|礼盒装)`)
var shopSingleRe = regexp.MustCompile(`(?i)(?:单瓶|一瓶|1\s*瓶|单罐|一罐|1\s*罐|330\s*ml|350\s*ml|400\s*ml|450\s*ml|500\s*ml|550\s*ml|600\s*ml)`)

func shopProductScore(c ShopProductCandidate, terms []string, prefer string, single bool) int {
	text := strings.ToLower(strings.TrimSpace(c.Title + " " + c.Text))
	score := 0
	if c.Title != "" {
		score += 12
	}
	if len(terms) == 0 {
		score += 20
	} else {
		matched := 0
		for _, term := range terms {
			if strings.Contains(text, term) {
				matched++
			}
		}
		score += matched * 35
		if matched == len(terms) {
			score += 35
		} else if matched == 0 {
			score -= 45
		}
	}
	if c.Price != "" {
		score += 8
	}
	if c.Sales != "" {
		score += 18
	}
	if strings.Contains(text, "广告") {
		score -= 6
	}
	if single {
		if shopBulkRe.MatchString(text) {
			score -= 120
		} else if shopSingleRe.MatchString(text) {
			score += 35
		}
	}
	if prefer == "sales" && c.Sales != "" {
		score += 30
	}
	if prefer == "cheapest" {
		if _, _, ok := ParseMoney(c.Price); ok {
			score += 20
		} else {
			score -= 20
		}
	}
	return score
}

func shopCandidateTitle(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if len([]rune(line)) >= 6 && !shopPriceRe.MatchString(line) {
			return truncateRunes(line, 120)
		}
	}
	return ""
}

func normalizeShopProductURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	u.Fragment = ""
	return u.String()
}

func looksLikeShopProductURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	p := strings.ToLower(u.EscapedPath())
	return strings.HasSuffix(h, "item.jd.com") ||
		strings.HasSuffix(h, "item.jd.hk") ||
		strings.HasSuffix(h, "item.yiyaojd.com") ||
		strings.HasSuffix(h, "item.taobao.com") ||
		strings.HasSuffix(h, "detail.tmall.com") ||
		strings.HasSuffix(h, "detail.taobao.com") ||
		strings.Contains(p, "/dp/") || strings.Contains(p, "/gp/product/")
}
