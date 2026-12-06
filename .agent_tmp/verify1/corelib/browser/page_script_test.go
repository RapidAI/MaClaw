package browser

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPageScriptRejectsSecretsAndAllowsClicks(t *testing.T) {
	if !isCaptchaMutatingAction("script") {
		t.Fatal("a page script must stop on a captcha")
	}
	if err := ValidatePageScript("   "); err == nil {
		t.Fatal("empty script was accepted")
	}
	for _, script := range []string{
		`document.cookie`,
		`localStorage.getItem("token")`,
		`fetch("https://example.com")`,
		`type('input[type="password"]', 'secret')`,
		`location.href = "https://example.com"`,
		`location = "https://example.com"`,
		`location.reload()`,
		`window.location.reload()`,
		`history.back()`,
		`history.go(-1)`,
		`navigator.credentials.get()`,
		`HTMLInputElement.prototype.value`,
		`Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")`,
		`window.open("https://example.com")`,
		`return document["cookie"]`,
		`return [].constructor.constructor("return this")()`,
		`return globalThis.document.cookie`,
	} {
		if err := ValidatePageScript(script); err == nil {
			t.Fatalf("accepted %s", script)
		}
	}
	for _, script := range []string{
		`await click("Forgot password")`,
		`await click("API credentials")`,
		`if (location.href.includes("/done") || location.href === "https://docs.example.com/draft") await click("item.pdf")`,
		`await click("保存"); await type("#q", "weather"); await select("#state", "完成"); await press("Enter"); await scroll(400); await waitFor("下一步", 1000)`,
	} {
		if err := ValidatePageScript(script); err != nil {
			t.Fatalf("%s: %v", script, err)
		}
	}
	if _, err := (&BrowserAgentSession{}).RunPageScript(`await click("保存")`); err == nil {
		t.Fatal("a script ran without a browser")
	}
	flagged, err := parsePageScriptReport(`{"ok":true,"flags":{"login_wall":true}}`)
	if err != nil || !flagged.Flags.browserFlags().LoginWall {
		t.Fatalf("flags=%#v err=%v", flagged.Flags, err)
	}
	report, err := parsePageScriptReport(`{"ok":false,"error":"not found: 下一步","clicked":["保存"],"typed":["#q"]}`)
	if err != nil {
		t.Fatal(err)
	}
	progress := pageScriptProgress(report)
	if !strings.Contains(progress, "clicked 保存") || !strings.Contains(progress, "typed #q") {
		t.Fatalf("progress=%q", progress)
	}
	blocked, blockErr := pageScriptFailureResult(pageScriptReport{
		Error:   "not found: 下一步",
		Clicked: []string{"保存"},
		Flags:   pageScriptFlagSet{LoginWall: true},
	})
	if blockErr != nil || blocked == nil || !strings.Contains(blocked.Display, "page flags: login_wall") || !strings.Contains(blocked.Display, "clicked 保存") {
		t.Fatalf("failure handoff=%#v err=%v", blocked, blockErr)
	}
	failed, failErr := pageScriptFailureResult(report)
	if failErr == nil || failed != nil || !strings.Contains(failErr.Error(), "not found: 下一步") || !strings.Contains(failErr.Error(), "clicked 保存") {
		t.Fatalf("failure=%v err=%v", failed, failErr)
	}
	fresh := &BrowserAgentSession{
		snapshots: map[string]*BrowserSnapshot{
			"snap": {SnapshotID: "snap", CreatedAt: time.Now().UnixMilli(), PageFlags: BrowserPageFlags{LoginWall: true}},
		},
		lastSnapshotID: "snap",
	}
	if blocked := pageScriptPersonResult(mustRecentFlags(t, fresh)); blocked == nil || !strings.Contains(blocked.Display, "login_wall") {
		t.Fatalf("fresh snapshot was not reused: %#v", blocked)
	}
	stale := &BrowserAgentSession{
		snapshots: map[string]*BrowserSnapshot{
			"old": {SnapshotID: "old", CreatedAt: time.Now().Add(-time.Hour).UnixMilli(), PageFlags: BrowserPageFlags{LoginWall: true}},
		},
		lastSnapshotID: "old",
	}
	if _, ok := stale.recentSnapshotFlags(20 * time.Second); ok {
		t.Fatal("a stale snapshot was treated as the current page")
	}
	fresh.markProbeFlagsStale()
	if _, ok := fresh.recentSnapshotFlags(20 * time.Second); ok {
		t.Fatal("flags from before a script were reused")
	}
	fresh.addSnapshot(BrowserSnapshot{SnapshotID: "next", CreatedAt: time.Now().UnixMilli()})
	if _, ok := fresh.recentSnapshotFlags(20 * time.Second); !ok {
		t.Fatal("a new probe did not restore flag reuse")
	}
}

func mustRecentFlags(t *testing.T, s *BrowserAgentSession) BrowserPageFlags {
	t.Helper()
	flags, ok := s.recentSnapshotFlags(20 * time.Second)
	if !ok {
		t.Fatal("fresh snapshot flags were not read")
	}
	return flags
}

func TestPageScriptClicksTypesAndRefusesAPassword(t *testing.T) {
	jsdom, err := filepath.Abs(filepath.Join("..", "..", "guiapp", "frontend", "node_modules", "jsdom"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(jsdom); err != nil {
		t.Skipf("jsdom is not installed: %v", err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node is not installed: %v", err)
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "page.js")
	if err := os.WriteFile(scriptPath, []byte(wrapPageScript(`await click("保存"); await click("里面"); await click("item.pdf"); await type("#q", "weather"); await select("#state", "完成"); return "saved"`, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	passwordPath := filepath.Join(dir, "password.js")
	if err := os.WriteFile(passwordPath, []byte(wrapPageScript(`await type('input[name="secret"]', "nope")`, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	sameHostPath := filepath.Join(dir, "same-host.js")
	if err := os.WriteFile(sameHostPath, []byte(wrapPageScript(`await click("保存"); return "saved"`, "www.docs.example.com")), 0o644); err != nil {
		t.Fatal(err)
	}
	otherHostPath := filepath.Join(dir, "other-host.js")
	if err := os.WriteFile(otherHostPath, []byte(wrapPageScript(`await click("保存"); return "saved"`, "mail.example.com")), 0o644); err != nil {
		t.Fatal(err)
	}
	readPath := filepath.Join(dir, "read.js")
	if err := os.WriteFile(readPath, []byte(wrapPageScript(`return document.querySelector('input[name="secret"]').value`, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	ambiguousPath := filepath.Join(dir, "ambiguous.js")
	if err := os.WriteFile(ambiguousPath, []byte(wrapPageScript(`await click("存")`, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	loginPath := filepath.Join(dir, "login.js")
	if err := os.WriteFile(loginPath, []byte(wrapPageScript(`return "ok"`, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "run.js")
	if err := os.WriteFile(program, []byte(`
const fs = require('fs');
const {JSDOM} = require(process.argv[2]);
const expr = fs.readFileSync(process.argv[3], 'utf8');
const dom = new JSDOM('<!doctype html><title>Draft</title><body><div role="button"><button>保存</button></div><button>保存草稿</button><button style="display:none">隐藏</button><item class="pdf">no</item><button>item.pdf</button><div role="dialog" class="cookie" id="cookie">Accept cookies</div><button class="cookie">接受 Cookie</button><p>Privacy Policy</p><input id="q"><input name="secret" type="password" value="hunter2"><select id="state"><option>完成</option></select></body>', {url: 'https://docs.example.com/draft?token=1', pretendToBeVisual: true, runScripts: 'dangerously'});
const window = dom.window;
window.Element.prototype.getBoundingClientRect = function() { return {x:1,y:1,width:20,height:10,top:1,left:1,right:21,bottom:11}; };
window.Element.prototype.getClientRects = function() {
  const st = window.getComputedStyle(this);
  if (st && (st.display === 'none' || st.visibility === 'hidden')) return [];
  return [{}];
};
const iframe = window.document.createElement('iframe');
window.document.body.appendChild(iframe);
iframe.contentDocument.body.innerHTML = '<button>里面</button>';
if (iframe.contentWindow && iframe.contentWindow.Element) {
  iframe.contentWindow.Element.prototype.getBoundingClientRect = window.Element.prototype.getBoundingClientRect;
  iframe.contentWindow.Element.prototype.getClientRects = window.Element.prototype.getClientRects;
}
if (process.argv[4] === 'login-frame') {
  const login = window.document.createElement('iframe');
  window.document.body.appendChild(login);
  login.contentDocument.body.innerHTML = '<p>请登录</p><input type="password">';
  if (login.contentWindow && login.contentWindow.Element) login.contentWindow.Element.prototype.getBoundingClientRect = window.Element.prototype.getBoundingClientRect;
}
const script = window.document.createElement('script');
script.textContent = 'window.__done = ' + expr;
window.document.body.appendChild(script);
Promise.resolve(window.__done).then(result => {
  process.stdout.write(String(result));
}).catch(err => {
  console.error(err);
  process.exit(1);
});
`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, program, jsdom, scriptPath).CombinedOutput()
	if err != nil {
		t.Fatalf("script: %v\n%s", err, out)
	}
	var report pageScriptReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("report %s: %v", out, err)
	}
	if !report.OK || report.Value != "saved" || strings.Join(report.Clicked, ",") != "保存,里面,item.pdf" || strings.Join(report.Typed, ",") != "#q" || strings.Join(report.Selected, ",") != "完成" || report.Flags.LoginWall || report.Flags.ConsentDialog || !report.Cookie {
		t.Fatalf("report=%s", out)
	}
	if pageScriptURL(report.URL) != "https://docs.example.com/draft" || pageScriptURL(report.StartURL) != "https://docs.example.com/draft" {
		t.Fatalf("url=%s start=%s", report.URL, report.StartURL)
	}
	if strings.Contains(string(out), "weather") {
		t.Fatal("typed text was returned")
	}
	denied, err := exec.Command(node, program, jsdom, passwordPath).CombinedOutput()
	if err != nil {
		t.Fatalf("password script: %v\n%s", err, denied)
	}
	if err := json.Unmarshal(denied, &report); err != nil {
		t.Fatalf("password report %s: %v", denied, err)
	}
	if report.OK || !strings.Contains(report.Error, "password") {
		t.Fatalf("password report=%s", denied)
	}
	same, err := exec.Command(node, program, jsdom, sameHostPath).CombinedOutput()
	if err != nil {
		t.Fatalf("same host: %v\n%s", err, same)
	}
	if err := json.Unmarshal(same, &report); err != nil || !report.OK || strings.Join(report.Clicked, ",") != "保存" {
		t.Fatalf("www host report=%s err=%v", same, err)
	}
	other, err := exec.Command(node, program, jsdom, otherHostPath).CombinedOutput()
	if err != nil {
		t.Fatalf("other host: %v\n%s", err, other)
	}
	if err := json.Unmarshal(other, &report); err != nil || report.OK || len(report.Clicked) != 0 || !strings.Contains(report.Error, "mail.example.com") {
		t.Fatalf("other host report=%s err=%v", other, err)
	}
	read, err := exec.Command(node, program, jsdom, readPath).CombinedOutput()
	if err != nil {
		t.Fatalf("read secret: %v\n%s", err, read)
	}
	if err := json.Unmarshal(read, &report); err != nil || !report.OK || report.Value != "" || strings.Contains(string(read), "hunter2") {
		t.Fatalf("secret report=%s err=%v", read, err)
	}
	ambiguous, err := exec.Command(node, program, jsdom, ambiguousPath).CombinedOutput()
	if err != nil {
		t.Fatalf("ambiguous: %v\n%s", err, ambiguous)
	}
	if err := json.Unmarshal(ambiguous, &report); err != nil || report.OK || len(report.Clicked) != 0 || !strings.Contains(report.Error, "(2:") || !strings.Contains(report.Error, "保存草稿") {
		t.Fatalf("ambiguous report=%s err=%v", ambiguous, err)
	}
	login, err := exec.Command(node, program, jsdom, loginPath, "login-frame").CombinedOutput()
	if err != nil {
		t.Fatalf("login frame: %v\n%s", err, login)
	}
	if err := json.Unmarshal(login, &report); err != nil || !report.OK || !report.Flags.LoginWall {
		t.Fatalf("login frame report=%s err=%v", login, err)
	}
}

func runPageExpressionInJSDOM(t *testing.T, expr, body, url string) string {
	t.Helper()
	jsdom, err := filepath.Abs(filepath.Join("..", "..", "guiapp", "frontend", "node_modules", "jsdom"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(jsdom); err != nil {
		t.Skipf("jsdom is not installed: %v", err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node is not installed: %v", err)
	}
	dir := t.TempDir()
	exprPath := filepath.Join(dir, "expr.js")
	if err := os.WriteFile(exprPath, []byte(expr), 0o644); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "run.js")
	if err := os.WriteFile(program, []byte(`
const fs = require('fs');
const {JSDOM} = require(process.argv[2]);
const expr = fs.readFileSync(process.argv[3], 'utf8');
const body = Buffer.from(process.argv[4], 'base64').toString('utf8');
const url = process.argv[5];
const dom = new JSDOM('<!doctype html><html><body>' + body + '</body></html>', {url: url, pretendToBeVisual: true, runScripts: 'dangerously'});
const window = dom.window;
window.Element.prototype.getBoundingClientRect = function() {
  const st = window.getComputedStyle(this);
  if (st && (st.display === 'none' || st.visibility === 'hidden')) return {x:0,y:0,width:0,height:0,top:0,left:0,right:0,bottom:0};
  return {x:1,y:1,width:40,height:16,top:1,left:1,right:41,bottom:17};
};
window.Element.prototype.getClientRects = function() {
  const r = this.getBoundingClientRect();
  return r.width > 0 && r.height > 0 ? [{}] : [];
};
Promise.resolve(window.eval(expr)).then(result => {
  process.stdout.write(String(result));
}).catch(err => {
  console.error(err && err.stack || err);
  process.exit(1);
});
`), 0o644); err != nil {
		t.Fatal(err)
	}
	encoded := base64EncodeTestString(body)
	out, err := exec.Command(node, program, jsdom, exprPath, encoded, url).CombinedOutput()
	if err != nil {
		t.Fatalf("page expression: %v\n%s", err, out)
	}
	return string(out)
}

func base64EncodeTestString(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func TestVisibleOrderCommitControlDoesNotRaisePaymentConfirm(t *testing.T) {
	checkoutBody := `<div>收货地址 张三 北京市海淀区</div><div>应付 ¥26.46</div><button>提交订单</button>`
	hiddenBody := `<div>收货地址 张三 北京市海淀区</div><div>应付 ¥26.46</div><button style="display:none">提交订单</button>`
	listBody := `<div>全部订单 待付款 待发货 待收货 待评价</div><div>小锅 ¥45.80 待付款 订单号: 2222222222222</div><button>去支付</button>`
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"checkout", checkoutBody, false},
		{"hidden control", hiddenBody, false},
		{"order-list row", listBody, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := runPageExpressionInJSDOM(t, browserPageFlagsScript, tc.body, "https://trade.jd.com/shopping/order/getOrderInfo.action")
			var direct struct {
				PageFlags BrowserPageFlags `json:"page_flags"`
			}
			if err := json.Unmarshal([]byte(raw), &direct); err != nil {
				t.Fatalf("flags output %q: %v", raw, err)
			}
			if direct.PageFlags.PaymentConfirm != tc.want {
				t.Fatalf("peek payment_confirm=%v want %v (%s)", direct.PageFlags.PaymentConfirm, tc.want, raw)
			}

			raw = runPageExpressionInJSDOM(t, wrapPageScript(`return "ok"`, ""), tc.body, "https://trade.jd.com/shopping/order/getOrderInfo.action")
			var report pageScriptReport
			if err := json.Unmarshal([]byte(raw), &report); err != nil {
				t.Fatalf("script output %q: %v", raw, err)
			}
			if report.Flags.PaymentConfirm != tc.want {
				t.Fatalf("script payment_confirm=%v want %v (%s)", report.Flags.PaymentConfirm, tc.want, raw)
			}
		})
	}
}

// The runtime commit guard inside the script harness: ordinary form
// controls on the order-review page (invoice, delivery, address) must
// keep working — they are the model capability the static blanket ban
// used to sacrifice — while the order-submit control is refused at the
// activation point itself, however the script found it.
func TestPageScriptRuntimeCommitGuard(t *testing.T) {
	body := `<div>收货地址 张三</div><button id="inv">发票</button><button id="pay">提交订单</button>`
	url := "https://trade.jd.com/shopping/order/getOrderInfo.action"
	var report pageScriptReport

	out := runPageExpressionInJSDOM(t, wrapPageScript(`await click("发票"); return "done"`, ""), body, url)
	if err := json.Unmarshal([]byte(out), &report); err != nil || !report.OK || strings.Join(report.Clicked, ",") != "发票" {
		t.Fatalf("ordinary form control on order page must work: %s err=%v", out, err)
	}

	out = runPageExpressionInJSDOM(t, wrapPageScript(`await click("提交订单"); return "done"`, ""), body, url)
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("report %s: %v", out, err)
	}
	if report.OK || !strings.Contains(report.Error, "checkout commit blocked") || len(report.Clicked) != 0 {
		t.Fatalf("commit control must be refused at activation: %s", out)
	}

	// Aliased raw-DOM activation hits the same runtime guard.
	aliased := `const b=[...document.querySelectorAll('button')].find(x=>(x.textContent||'').includes('提交订单')); b.click(); return "done"`
	out = runPageExpressionInJSDOM(t, wrapPageScript(aliased, ""), body, url)
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("report %s: %v", out, err)
	}
	if report.OK || !strings.Contains(report.Error, "checkout commit blocked") {
		t.Fatalf("aliased commit activation must be refused: %s", out)
	}

	// The one sanctioned exception: the element ShopSubmit marked after the
	// permit was consumed clicks through the guard.
	out = runPageExpressionInJSDOM(t, wrapPageScript(`window.__maclawCommitAllow=document.querySelector('#pay'); document.querySelector('#pay').click(); return "done"`, ""), body, url)
	if err := json.Unmarshal([]byte(out), &report); err != nil || !report.OK {
		t.Fatalf("sanctioned commit element must pass: %s err=%v", out, err)
	}
}
