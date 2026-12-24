package browser

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// CheckoutTarget is the control a click, an Enter, or an app step would
// activate. The decision uses its accessible name, its visible text, the
// form or page around it, and the page URL. It is not tied to one shop.
type CheckoutTarget struct {
	Name    string
	Text    string
	Context string
	URL     string
	Key     string
	Role    string
	// Submits is true for a click, a script that clicks, or a key that
	// sends Enter. Typing into a field without Enter is not a submit.
	Submits bool
}

// Commits reports that this target is an order-submit or payment commit.
func (t CheckoutTarget) Commits() bool {
	if !t.Submits {
		return false
	}
	script := t.Name + "\n" + t.Text
	if pageScriptNamesCheckout(script) && (strings.Contains(script, ".click") || strings.Contains(script, "submit") || strings.Contains(script, "Enter")) {
		return true
	}
	label := strings.TrimSpace(t.Name + " " + t.Text)
	if t.Key != "" && !checkoutKeySubmits(t.Key) {
		return false
	}
	if checkoutKeySubmits(t.Key) {
		if checkoutTextField(label) && !IsCheckoutControl(label, "") {
			return false
		}
		if IsCheckoutControl(label, "") {
			return true
		}
		if checkoutSafeLabel(label) {
			return false
		}
		if strings.TrimSpace(label) == "" && (checkoutOrderContext(t.Context) || checkoutCommitURL(t.URL)) {
			return true
		}
		return checkoutCommitVerb(label) && (checkoutOrderContext(t.Context) || checkoutCommitURL(t.URL))
	}
	if IsCheckoutControl(label, "") {
		return true
	}
	if checkoutSafeLabel(label) {
		return false
	}
	return checkoutCommitVerb(label) && (checkoutOrderContext(t.Context) || checkoutCommitURL(t.URL))
}

func checkoutKeySubmits(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	k = strings.ReplaceAll(k, "_", "")
	k = strings.ReplaceAll(k, " ", "")
	switch k {
	case "", "return", "enter", "kpenter", "\n", "\r":
		return k != ""
	}
	return strings.Contains(k, "enter") || strings.Contains(k, "return")
}

// pressActivatesFocusedControl reports Space, which activates a focused
// button. It is not Enter, so an empty focus on a cashier page does not count.
func pressActivatesFocusedControl(key string) bool {
	if strings.TrimSpace(key) == "" && strings.Contains(key, " ") {
		return true
	}
	k := strings.ToLower(strings.TrimSpace(key))
	k = strings.ReplaceAll(k, "_", "")
	k = strings.ReplaceAll(k, "-", "")
	return k == "space" || k == "spacebar"
}

// checkoutFocusLabel keeps a control name. A body dump is not a control.
func checkoutFocusLabel(focused string) string {
	focused = strings.TrimSpace(strings.Join(strings.Fields(focused), " "))
	if len([]rune(focused)) > 80 {
		return ""
	}
	return focused
}

func checkoutSearchField(label string) bool {
	n := normalizeCheckoutText(label)
	return strings.Contains(n, "搜索") || strings.Contains(n, "search")
}

// checkoutPressWouldCommit reports that a real key would submit an order.
// Enter in a single-line field on the order page counts. Enter in a note
// inserts a newline. Space counts only on the pay control itself.
func checkoutPressWouldCommit(key string, page CheckoutPage) bool {
	if pressActivatesFocusedControl(key) {
		label := checkoutFocusLabel(page.Focused)
		return label != "" && IsCheckoutControl(label, "")
	}
	if !checkoutKeySubmits(key) {
		return false
	}
	if focusedPageDump(page.Focused) && !checkoutTagIsSingleLine(page.Tag) {
		return false
	}
	if checkoutMultilineField(page.Focused) || checkoutTagIsMultiline(page.Tag) {
		return false
	}
	label := checkoutFocusLabel(page.Focused)
	if (CheckoutTarget{
		Name: label, Text: label, Context: page.Context, URL: page.URL,
		Key: key, Submits: true,
	}).Commits() {
		return true
	}
	if checkoutSearchField(label) || checkoutTagIsSearch(page.Tag) || checkoutSafeLabel(label) {
		return false
	}
	if !checkoutOrderContext(page.Context) && !checkoutCommitURL(page.URL) {
		return false
	}
	// A single-line field submits the form. An unlabeled input still does
	// when the page read recorded its tag.
	return checkoutTextField(label) || checkoutTagIsSingleLine(page.Tag)
}

// checkoutScriptPressWouldCommit reports a page-script press().
// press("Enter") calls form.requestSubmit, so a note or another button on
// the order form still submits. Search stays on its own form.
func checkoutScriptPressWouldCommit(key string, page CheckoutPage) bool {
	if pressActivatesFocusedControl(key) {
		return checkoutPressWouldCommit(key, page)
	}
	if !checkoutKeySubmits(key) {
		return false
	}
	label := checkoutFocusLabel(page.Focused)
	if (checkoutSearchField(label) || checkoutTagIsSearch(page.Tag)) && !IsCheckoutControl(label, "") {
		return false
	}
	if checkoutPressWouldCommit(key, page) {
		return true
	}
	if focusedPageDump(page.Focused) && !checkoutTagIsSingleLine(page.Tag) {
		return false
	}
	return checkoutOrderContext(page.Context) || checkoutCommitURL(page.URL)
}

func focusedPageDump(focused string) bool {
	focused = strings.TrimSpace(strings.Join(strings.Fields(focused), " "))
	return len([]rune(focused)) > 80
}

func checkoutMultilineField(label string) bool {
	n := normalizeCheckoutText(label)
	for _, m := range []string{"备注", "留言", "comment", "评价"} {
		if strings.Contains(n, m) {
			return true
		}
	}
	return false
}

func checkoutTagIsMultiline(tag string) bool {
	return strings.EqualFold(strings.TrimSpace(tag), "textarea")
}

func checkoutTagIsSearch(tag string) bool {
	return strings.EqualFold(strings.TrimSpace(tag), "search")
}

func checkoutTagIsSingleLine(tag string) bool {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "text", "input", "tel", "email", "password", "number", "url":
		return true
	default:
		return false
	}
}

func checkoutSafeLabel(label string) bool {
	l := normalizeCheckoutText(label)
	if l == "" {
		return false
	}
	for _, safe := range checkoutLabelSafe {
		if strings.Contains(l, safe) && !strings.Contains(l, "提交") && !strings.Contains(l, "立即") {
			return true
		}
	}
	return false
}

func checkoutTextField(label string) bool {
	n := normalizeCheckoutText(label)
	if n == "" {
		return false
	}
	for _, m := range []string{"搜索", "search", "备注", "留言", "comment", "邮箱", "email", "密码", "password", "手机", "phone", "地址", "address", "姓名"} {
		if strings.Contains(n, m) {
			return true
		}
	}
	return false
}

func checkoutCommitVerb(label string) bool {
	l := normalizeCheckoutText(label)
	if l == "" || checkoutSafeLabel(l) {
		return false
	}
	for _, m := range []string{"提交", "下单", "付款", "支付", "pay", "place order", "submit", "buy now", "confirm purchase"} {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}

func checkoutOrderContext(text string) bool {
	n := normalizeCheckoutText(text)
	if n == "" {
		return false
	}
	if strings.Contains(n, "登录") || strings.Contains(n, "sign in") || strings.Contains(n, "log in") {
		if !strings.Contains(n, "应付") && !strings.Contains(n, "提交订单") && !strings.Contains(n, "order total") {
			return false
		}
	}
	for _, m := range []string{"应付", "实付", "提交订单", "确认订单", "place your order", "order total", "order summary", "收货地址", "shipping address", "收银台"} {
		if strings.Contains(n, m) {
			return true
		}
	}
	return false
}

// checkoutCommitURL is a payment or order-commit address by its path, not by
// a shop's host name. Known cashier hosts still count.
func checkoutCommitURL(raw string) bool {
	if IsCashierURL(raw) {
		return true
	}
	blob, ok := parseCheckoutURL(raw)
	if !ok {
		return false
	}
	for _, m := range []string{"/checkout", "/cashier", "/payment", "/pay/", "submit-order", "submitorder", "place-order", "placeorder", "confirm-order", "order/confirm", "trade/confirm", "getorderinfo", "shopping-order", "order-submit", "ordersubmit"} {
		if strings.Contains(blob, m) {
			return true
		}
	}
	return false
}

// CheckoutCommitTarget reports a navigate whose destination is an
// order-submit or cashier endpoint — committing the order by URL instead of
// by clicking its button. The desktop gate holds it for confirmation exactly
// like a click on the submit control.
func CheckoutCommitTarget(raw string) (CheckoutTarget, bool) {
	if !checkoutCommitURL(raw) {
		return CheckoutTarget{}, false
	}
	return CheckoutTarget{Name: "提交订单", Text: raw, URL: raw, Submits: true}, true
}

func parseCheckoutURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.Contains(raw, "://") {
		return "", false
	}
	return strings.ToLower(raw), true
}

// CheckoutReady reports a live confirmation whose amount is on the page.
// It does not spend the confirmation.
func CheckoutReady(owner, pageText string) bool {
	owner = strings.TrimSpace(owner)
	checkoutMu.Lock()
	defer checkoutMu.Unlock()
	c, ok := checkoutStore[owner]
	if !ok || checkoutNow().After(c.expires) {
		return false
	}
	return pageAmounts(pageText)[c.amount]
}

func checkoutConfirmAmount(pageText string) string {
	amount := payableAmount(pageText)
	if amount == "" {
		if amounts := monetaryAmounts(pageText); len(amounts) == 1 {
			amount = amounts[0]
		}
	}
	return amount
}

// CheckoutConfirmOptions is the structured answer set for a checkout approval
// when the host can read one payable amount. The positive option is the exact
// user text the confirmation rail accepts; the negative option is an explicit
// cancellation, not merely silence.
func CheckoutConfirmOptions(pageText string) []string {
	amount := checkoutConfirmAmount(pageText)
	if amount == "" {
		return nil
	}
	return []string{"确认支付 " + amount, "取消支付"}
}

// CheckoutConfirmQuestion is the sentence the person sees before the click.
func CheckoutConfirmQuestion(control string, preselected []string) string {
	return CheckoutConfirmQuestionForPage(control, preselected, "")
}

// CheckoutConfirmQuestionForPage makes the approval an informed answer about
// this checkout, not a generic instruction to invent an amount. When the page
// exposes a payable total, the question quotes that host-read total and the
// exact reply that would authorize it. The click still re-reads the page and
// fails closed if the payable amount changed.
func CheckoutConfirmQuestionForPage(control string, preselected []string, pageText string) string {
	control = strings.TrimSpace(control)
	if control == "" {
		control = "提交订单或付款"
	}
	if runes := []rune(control); len(runes) > 40 {
		control = string(runes[:40])
	}
	q := "这一步会提交订单或付款（" + control + "）。"
	if len(preselected) > 0 {
		q += "购物车里有这次没有加入的商品：" + strings.Join(preselected, "、") + "。请确认是否一起下单。"
	}
	amount := checkoutConfirmAmount(pageText)
	if amount != "" {
		q += "当前页面识别到的应付金额是 " + amount + "。请核对商品、数量、收货地址和金额；确认无误就原样回复「确认支付 " + amount + "」，否则回复「取消」。"
	} else {
		q += "请核对商品、数量、收货地址和应付总额后，回复「确认支付」加页面实际应付金额。"
	}
	return q
}

// IsCartAdd reports a control that puts a product in the cart.
func IsCartAdd(name, text string) bool {
	l := normalizeCheckoutText(name + " " + text)
	for _, m := range []string{"加入购物车", "加购物车", "加入购物袋", "add to cart", "add to bag"} {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}

// CartItemFrom picks a short product name out of the page around an add click.
func CartItemFrom(context, fallback string) string {
	for _, line := range strings.Split(context, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || IsCartAdd(line, "") || IsCheckoutControl(line, "") {
			continue
		}
		runes := []rune(line)
		if len(runes) > 40 {
			line = string(runes[:40])
		}
		return line
	}
	return strings.TrimSpace(fallback)
}

var runCart = struct {
	mu   sync.Mutex
	adds map[string][]string
}{adds: map[string][]string{}}

func cartKey(item string) string {
	return normalizeCheckoutText(item)
}

// NoteRunCartAdd remembers a product this run put in the cart.
func NoteRunCartAdd(runID, item string) {
	runID, item = strings.TrimSpace(runID), strings.TrimSpace(item)
	if runID == "" || item == "" {
		return
	}
	key := cartKey(item)
	runCart.mu.Lock()
	defer runCart.mu.Unlock()
	for _, have := range runCart.adds[runID] {
		if cartKey(have) == key {
			return
		}
	}
	runCart.adds[runID] = append(runCart.adds[runID], item)
}

// ClearRunCart drops the products recorded for a finished run.
func ClearRunCart(runID string) {
	runCart.mu.Lock()
	delete(runCart.adds, strings.TrimSpace(runID))
	runCart.mu.Unlock()
}

var runCommit = struct {
	mu   sync.Mutex
	runs map[string]bool
}{runs: map[string]bool{}}

// NoteRunCheckoutCommit marks that this run itself committed an order submit
// or payment. Only then can an order-success page be this run's own evidence;
// one it meets without a commit of its own belongs to an earlier task or to
// the person's own shopping.
func NoteRunCheckoutCommit(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	runCommit.mu.Lock()
	runCommit.runs[runID] = true
	runCommit.mu.Unlock()
}

// RunHasCheckoutCommit reports whether this run committed a payment itself.
func RunHasCheckoutCommit(runID string) bool {
	runCommit.mu.Lock()
	defer runCommit.mu.Unlock()
	return runCommit.runs[strings.TrimSpace(runID)]
}

// ClearRunCheckoutCommit drops the mark of a finished run.
func ClearRunCheckoutCommit(runID string) {
	runCommit.mu.Lock()
	delete(runCommit.runs, strings.TrimSpace(runID))
	runCommit.mu.Unlock()
}

// PreselectedCartItems are selected cart rows this run did not add.
func PreselectedCartItems(runID string, selected []string) []string {
	runCart.mu.Lock()
	added := append([]string(nil), runCart.adds[strings.TrimSpace(runID)]...)
	runCart.mu.Unlock()
	have := map[string]bool{}
	for _, item := range added {
		if key := cartKey(item); key != "" {
			have[key] = true
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, item := range selected {
		item = strings.TrimSpace(item)
		key := cartKey(item)
		if item == "" || key == "" || have[key] || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

// CheckoutPage is what the desktop can see without naming a shop.
type CheckoutPage struct {
	URL      string   `json:"url"`
	Context  string   `json:"context"`
	Focused  string   `json:"focused"`
	Tag      string   `json:"tag"`
	Selected []string `json:"selected"`
}

// checkoutPageExpr reads the focused control, a slice of the page, and
// checked rows. The row lookup is generic: a checked box and the text of
// its row.
const checkoutPageExpr = `(function(){
  function text(n){ return ((n && (n.innerText || n.textContent)) || '').replace(/\s+/g,' ').trim(); }
  var el = document.activeElement;
  var focused = '';
  var tag = '';
  if (el) {
    focused = (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('title'))) || text(el) || (el.value || '');
    tag = String(el.tagName || '').toLowerCase();
    if (tag === 'input') tag = String((el.getAttribute && el.getAttribute('type')) || 'text').toLowerCase();
  }
  var body = text(document.body).slice(0, 4000);
  var selected = [];
  var nodes = document.querySelectorAll('[aria-checked="true"], input[type="checkbox"]:checked');
  for (var i = 0; i < nodes.length && selected.length < 20; i++) {
    var row = nodes[i].closest && nodes[i].closest('li, tr, [role="row"]');
    var line = text(row || nodes[i].parentElement || nodes[i]).slice(0, 80);
    if (line) selected.push(line);
  }
  return JSON.stringify({url: location.href, context: body, focused: focused.slice(0, 200), tag: tag, selected: selected});
})()`

// ParseCheckoutPage reads the JSON from checkoutPageExpr.
func ParseCheckoutPage(raw string) CheckoutPage {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return CheckoutPage{}
	}
	var page CheckoutPage
	if json.Unmarshal([]byte(raw), &page) != nil {
		return CheckoutPage{}
	}
	return page
}

// CheckoutElementExpr is the accessible name and text at a viewport point.
func CheckoutElementExpr(x, y float64) string {
	return `(function(){
    var el = document.elementFromPoint(` + trimFloat(x) + `,` + trimFloat(y) + `);
    if (!el) return JSON.stringify({name:'', text:''});
    function text(n){ return ((n && (n.innerText || n.textContent)) || '').replace(/\s+/g,' ').trim(); }
    var name = (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('alt'))) || '';
    var node = el;
    for (var i = 0; i < 4 && node; i++) {
      if (!name) name = (node.getAttribute && node.getAttribute('aria-label')) || '';
      if (text(node).length > 0 && text(node).length < 80) { el = node; break; }
      node = node.parentElement;
    }
    return JSON.stringify({name: String(name).slice(0, 200), text: text(el).slice(0, 200)});
  })()`
}

func trimFloat(n float64) string {
	s := strings.TrimRight(strings.TrimRight(sprintfFloat(n), "0"), ".")
	if s == "" || s == "-" {
		return "0"
	}
	return s
}

func sprintfFloat(n float64) string {
	return strings.TrimSpace(strings.ReplaceAll(jsonNumber(n), "\n", ""))
}

func jsonNumber(n float64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ParseCheckoutElement reads the JSON from CheckoutElementExpr.
func ParseCheckoutElement(raw string) (name, text string) {
	var out struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &out) != nil {
		return "", ""
	}
	return strings.TrimSpace(out.Name), strings.TrimSpace(out.Text)
}

// ReadCheckoutPage reads the open page. An unconnected session returns an
// empty page rather than an error, so a missing read is not a purchase.
func (s *BrowserAgentSession) ReadCheckoutPage() CheckoutPage {
	if s == nil || s.session == nil {
		return CheckoutPage{}
	}
	page := CheckoutPage{URL: s.CurrentURL()}
	raw, err := s.session.EvalTimeout(checkoutPageExpr, time.Second)
	if err != nil {
		return page
	}
	parsed := ParseCheckoutPage(raw)
	if parsed.URL == "" {
		parsed.URL = page.URL
	}
	// Embedded checkout/cashier modals (such as JD's item.jd.com quick-buy
	// overlay) live in cross-origin iframes attached via CDP. Merge their
	// visible text under a tight budget so ReadCheckoutPage and ShopReadback
	// see the real order/payment panel instead of only the product page behind.
	frameSIDs := s.session.attachedFrameSessionIDs()
	if len(frameSIDs) > 0 {
		deadline := time.Now().Add(1500 * time.Millisecond)
		for _, sid := range frameSIDs {
			rem := time.Until(deadline)
			if rem <= 0 {
				break
			}
			per := 500 * time.Millisecond
			if rem < per {
				per = rem
			}
			fraw, ferr := s.session.EvalOnSessionTimeout(sid, checkoutPageExpr, per)
			if ferr != nil || strings.TrimSpace(fraw) == "" {
				continue
			}
			child := ParseCheckoutPage(fraw)
			if ctx := strings.TrimSpace(child.Context); ctx != "" && !strings.Contains(parsed.Context, ctx) {
				if parsed.Context != "" {
					parsed.Context += "\n"
				}
				parsed.Context += ctx
			}
			if len(child.Selected) > 0 {
				parsed.Selected = append(parsed.Selected, child.Selected...)
			}
		}
	}
	return parsed
}

// ReadCheckoutElement reads the accessible name and text at a viewport point.
func (s *BrowserAgentSession) ReadCheckoutElement(x, y float64) (string, string) {
	if s == nil || s.session == nil {
		return "", ""
	}
	raw, err := s.session.EvalTimeout(CheckoutElementExpr(x, y), time.Second)
	if err != nil {
		return "", ""
	}
	return ParseCheckoutElement(raw)
}
