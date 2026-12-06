//go:build windows || linux || darwin

package browser

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The login_form wall must come from a password field that is actually on
// screen. bot_a6fdb830497769d3 (2026-12-04) paused a run for a login nobody
// needed: a logged-in CSDN article page embeds the whole login markup in
// the DOM hidden, visible text mentions 登录, and the probe only asked
// whether a password input exists.
func evalPageReady(t *testing.T, addr, url string) PageReadyState {
	t.Helper()
	d := fixtureTab(t, addr, url)
	// fixtureTab's readyState poll can return on the initial about:blank
	// (trivially complete) before the navigation even starts.
	for i := 0; i < 50; i++ {
		raw, _ := d.c.Send("Runtime.evaluate", map[string]interface{}{"expression": "location.href", "returnByValue": true}, 5*time.Second)
		if strings.Contains(string(raw), url) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	raw, err := d.c.Send("Runtime.evaluate", map[string]interface{}{"expression": pageReadyExpr, "returnByValue": true}, 10*time.Second)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Result.Value == "" {
		t.Fatalf("probe result missing: %s", clipRunes(string(raw), 200))
	}
	var st PageReadyState
	if err := json.Unmarshal([]byte(out.Result.Value), &st); err != nil {
		t.Fatalf("parse: %v", err)
	}
	return st
}

func wallFixtureServer(t *testing.T, pages map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for path, html := range pages {
		h := html
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(h))
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

const wallArticleBody = `<h1>一篇正常的文章标题</h1>
<p>正文内容，作者写了很多段。</p>
<a href="/x">相关阅读</a> <button>点赞</button> <input type="text" placeholder="评论">
<div>侧栏：登录后查看更多推荐内容，注册新账号有福利。</div>`

func TestHiddenEmbeddedLoginMarkupIsNotAWall(t *testing.T) {
	addr := startFixtureChrome(t)
	srv := wallFixtureServer(t, map[string]string{
		"/article": `<html><head><title>一篇文章</title></head><body>` + wallArticleBody + `
<div style="display:none">
  <form class="passport-login"><input type="text" name="u"><input type="password" name="p"></form>
</div></body></html>`,
		"/article-vishidden": `<html><head><title>一篇文章</title></head><body>` + wallArticleBody + `
<div style="visibility:hidden">
  <form><input type="text" name="u"><input type="password" name="p"></form>
</div></body></html>`,
		"/login": `<html><head><title>登录</title></head><body>
<div>登录你的账号，还没有账号请注册</div>
<form><input type="text" name="u" style="width:200px;height:30px"><input type="password" name="p" style="width:200px;height:30px"><button>登录</button></form>
</body></html>`,
	})
	for _, path := range []string{"/article", "/article-vishidden"} {
		st := evalPageReady(t, addr, srv.URL+path)
		if st.Wall == "login_form" {
			t.Fatalf("%s: hidden embedded login markup classed as wall: %+v", path, st)
		}
	}
	st := evalPageReady(t, addr, srv.URL+"/login")
	if st.Wall != "login_form" {
		t.Fatalf("visible login form not detected: %+v", st)
	}
	if !strings.Contains(st.Title, "登录") {
		t.Fatalf("title probe broken: %+v", st)
	}
}

// The observe-time flags feed desktopAttentionReason before anything else:
// the same hidden embedded login markup must not raise login_wall there
// either, and a QR-code login screen (no password field at all) must still
// raise login_qr.
func evalPageFlags(t *testing.T, addr, url string) BrowserPageFlags {
	t.Helper()
	d := fixtureTab(t, addr, url)
	for i := 0; i < 50; i++ {
		raw, _ := d.c.Send("Runtime.evaluate", map[string]interface{}{"expression": "location.href", "returnByValue": true}, 5*time.Second)
		if strings.Contains(string(raw), url) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	raw, err := d.c.Send("Runtime.evaluate", map[string]interface{}{"expression": browserPageFlagsScript, "returnByValue": true}, 10*time.Second)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Result.Value == "" {
		t.Fatalf("flags result missing: %s", clipRunes(string(raw), 200))
	}
	var payload struct {
		Flags BrowserPageFlags `json:"page_flags"`
	}
	if err := json.Unmarshal([]byte(out.Result.Value), &payload); err != nil {
		t.Fatalf("parse: %v", err)
	}
	return payload.Flags
}

func TestHiddenEmbeddedLoginMarkupRaisesNoObserveFlag(t *testing.T) {
	addr := startFixtureChrome(t)
	srv := wallFixtureServer(t, map[string]string{
		"/article": `<html><head><title>一篇文章</title></head><body>` + wallArticleBody + `
<div style="display:none">
  <form class="passport-login"><input type="text" name="u"><input type="password" name="p"><input type="tel" name="phone"></form>
</div></body></html>`,
		"/scan": `<html><head><title>登录</title></head><body>
<div style="width:300px;height:200px">扫码登录<br>请用手机扫描二维码登录</div>
</body></html>`,
		"/signin": `<html><head><title>登录</title></head><body>
<div>登录你的账号，还没有账号请注册</div>
<form><input type="text" name="u" style="width:200px;height:30px"><input type="password" name="p" style="width:200px;height:30px"><button>登录</button></form>
</body></html>`,
	})
	if f := evalPageFlags(t, addr, srv.URL+"/article"); f.LoginWall || f.LoginQR {
		t.Fatalf("hidden embedded markup raised a login flag: %+v", f)
	}
	if f := evalPageFlags(t, addr, srv.URL+"/scan"); !f.LoginQR {
		t.Fatalf("visible qr-login screen not detected: %+v", f)
	}
	if f := evalPageFlags(t, addr, srv.URL+"/signin"); !f.LoginWall {
		t.Fatalf("visible login form not detected: %+v", f)
	}
}
