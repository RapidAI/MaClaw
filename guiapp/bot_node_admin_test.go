package guiapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBotNodeAdminAccount(t *testing.T) {
	user, err := botNodeAdminAccount("  Admin ", "desktop-pass", "desktop-pass", false)
	if err != nil || user != "admin" {
		t.Fatalf("user=%s err=%v", user, err)
	}
	if _, err := botNodeAdminAccount("admin", "short-ok", "short-ok", true); err == nil || !strings.Contains(err.Error(), "至少 10 位") {
		t.Fatal(err)
	}
	if _, err := botNodeAdminAccount("admin", "short", "short", false); err == nil || !strings.Contains(err.Error(), "至少 8 位") {
		t.Fatal(err)
	}
	if _, err := botNodeAdminAccount("admin", "desktop-pass", "other-pass1", false); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatal(err)
	}
	if _, err := botNodeAdminAccount("admin", "desktop-pass", "", false); err == nil || !strings.Contains(err.Error(), "再输入一次") {
		t.Fatal(err)
	}
	if _, err := botNodeAdminAccount("管理员", "desktop-pass", "desktop-pass", false); err == nil || !strings.Contains(err.Error(), "用户名") {
		t.Fatal(err)
	}
	tooLong := strings.Repeat("a", 73)
	if _, err := botNodeAdminAccount("admin", tooLong, tooLong, false); err == nil || !strings.Contains(err.Error(), "72") {
		t.Fatal(err)
	}
	exact := strings.Repeat("a", 72)
	if _, err := botNodeAdminAccount("admin", exact, exact, true); err != nil {
		t.Fatal(err)
	}
	if user, pass, err := botNodeOptionalAdmin("", "", "", true); err != nil || user != "" || pass != "" {
		t.Fatalf("optional user=%s pass=%s err=%v", user, pass, err)
	}
}

type botNodeAdminCall struct {
	path string
	body string
}

type botNodeAdminTransport struct {
	mu     sync.Mutex
	hits   map[string]int
	status map[string][]int
	fail   map[string]bool
	calls  []botNodeAdminCall
}

func (t *botNodeAdminTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(req.Body)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hits == nil {
		t.hits = map[string]int{}
	}
	path := req.URL.Path
	n := t.hits[path]
	t.hits[path] = n + 1
	t.calls = append(t.calls, botNodeAdminCall{path: path, body: string(raw)})
	if t.fail[path] {
		return nil, io.EOF
	}
	code := http.StatusOK
	if seq := t.status[path]; n < len(seq) {
		code = seq[n]
	}
	return &http.Response{
		StatusCode: code,
		Body:       io.NopCloser(strings.NewReader(`{"token":"session-secret"}`)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func (t *botNodeAdminTransport) hitCount(path string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.hits[path]
}

func (t *botNodeAdminTransport) callsCopy() []botNodeAdminCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]botNodeAdminCall, len(t.calls))
	copy(out, t.calls)
	return out
}

func TestBotNodeAdminApplyPostsLoopbackAndKeepsTheTokenOffLogin(t *testing.T) {
	prev := botNodeAdminRetryGap
	botNodeAdminRetryGap = 0
	t.Cleanup(func() { botNodeAdminRetryGap = prev })
	const password = `p@ss'word"<>&ten`
	trip := &botNodeAdminTransport{status: map[string][]int{
		"/admin/api/setup":                   {http.StatusServiceUnavailable, http.StatusConflict},
		"/admin/api/login":                   {http.StatusOK},
		"/api/v1/admin/bootstrap/initialize": {http.StatusCreated},
	}}
	client := &http.Client{Transport: trip}
	err := botNodeAdminApply(context.Background(), client, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "setup-token", true, true)
	if err != nil {
		t.Fatal(err)
	}
	var sawSetup, sawLogin, sawInit bool
	for _, call := range trip.callsCopy() {
		switch call.path {
		case "/admin/api/setup":
			sawSetup = true
			var got botNodeAdminCreds
			if err := json.Unmarshal([]byte(call.body), &got); err != nil || got.Password != password || got.Username != "admin" {
				t.Fatalf("setup body %s", call.body)
			}
		case "/admin/api/login":
			sawLogin = true
			if strings.Contains(call.body, "setup_token") || strings.Contains(call.body, "setup-token") {
				t.Fatalf("login body %s", call.body)
			}
		case "/api/v1/admin/bootstrap/initialize":
			sawInit = true
			if !strings.Contains(call.body, `"setup_token":"setup-token"`) {
				t.Fatalf("initialize body %s", call.body)
			}
		case "/api/v1/admin/auth/login":
			t.Fatal("login ran without a conflict")
		}
	}
	if !sawSetup || !sawLogin || !sawInit {
		t.Fatalf("calls = %+v", trip.callsCopy())
	}
	if trip.hitCount("/admin/api/setup") != 2 {
		t.Fatalf("setup was not retried: %d", trip.hitCount("/admin/api/setup"))
	}

	desktop := &botNodeAdminTransport{}
	if err := botNodeAdminApply(context.Background(), &http.Client{Transport: desktop}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "", true, false); err != nil {
		t.Fatal(err)
	}
	for _, call := range desktop.callsCopy() {
		if strings.Contains(call.path, "bootstrap") || strings.Contains(call.path, "auth/login") {
			t.Fatalf("desktop-only called MaClawSrv: %s", call.path)
		}
	}
}

func TestBotNodeAdminApplyReportsConflictsAndAMissingService(t *testing.T) {
	prev := botNodeAdminRetryGap
	botNodeAdminRetryGap = 0
	t.Cleanup(func() { botNodeAdminRetryGap = prev })
	const password = "desktop-pass"
	mismatch := &botNodeAdminTransport{status: map[string][]int{
		"/admin/api/setup": {http.StatusConflict},
		"/admin/api/login": {http.StatusUnauthorized},
	}}
	err := botNodeAdminApply(context.Background(), &http.Client{Transport: mismatch}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "", true, false)
	if err == nil || !strings.Contains(err.Error(), "密码对不上") || strings.Contains(err.Error(), password) || strings.Contains(err.Error(), "session-secret") {
		t.Fatal(err)
	}

	down := &botNodeAdminTransport{fail: map[string]bool{"/api/v1/admin/bootstrap/initialize": true}}
	err = botNodeAdminApply(context.Background(), &http.Client{Transport: down}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "", true, true)
	if err == nil || !strings.Contains(err.Error(), "MaClawSrv") || !strings.Contains(err.Error(), "还没有起来") {
		t.Fatal(err)
	}

	rejected := &botNodeAdminTransport{status: map[string][]int{
		"/api/v1/admin/bootstrap/initialize": {http.StatusUnauthorized},
	}}
	err = botNodeAdminApply(context.Background(), &http.Client{Transport: rejected}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "", false, true)
	if err == nil || !strings.Contains(err.Error(), "没有读到") {
		t.Fatal(err)
	}
	token, ok := botNodeAdminToken("noise before\n" + botNodeAdminTokenBegin + "\n\"setup-token\"\n" + botNodeAdminTokenEnd + "\nsudo lecture")
	if !ok || token != "setup-token" {
		t.Fatalf("token=%q ok=%v", token, ok)
	}
	if _, ok := botNodeAdminToken("setup-token"); ok {
		t.Fatal("a banner without markers was accepted as the token")
	}
	empty, ok := botNodeAdminToken(botNodeAdminTokenBegin + "\n\n" + botNodeAdminTokenEnd)
	if !ok || empty != "" {
		t.Fatalf("empty token=%q ok=%v", empty, ok)
	}
	cmd := botNodeAdminTokenCommand()
	if !strings.Contains(cmd, "[ -r \"$f\" ]") || !strings.Contains(cmd, botNodeAdminTokenBegin) || !strings.Contains(cmd, botNodeAdminTokenEnd) || strings.Contains(cmd, password) {
		t.Fatalf("token command %s", cmd)
	}
	both := &botNodeAdminTransport{status: map[string][]int{
		"/admin/api/setup":                   {http.StatusConflict},
		"/admin/api/login":                   {http.StatusOK},
		"/api/v1/admin/bootstrap/initialize": {http.StatusConflict},
		"/api/v1/admin/auth/login":           {http.StatusOK},
	}}
	if err := botNodeAdminApply(context.Background(), &http.Client{Transport: both}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "setup-token", true, true); err != nil {
		t.Fatal(err)
	}
	for _, call := range both.callsCopy() {
		if call.path == "/api/v1/admin/auth/login" && strings.Contains(call.body, "setup_token") {
			t.Fatalf("login carried the setup token: %s", call.body)
		}
	}

	limited := &botNodeAdminTransport{status: map[string][]int{
		"/admin/api/setup": {http.StatusConflict},
		"/admin/api/login": {http.StatusTooManyRequests},
	}}
	err = botNodeAdminApply(context.Background(), &http.Client{Transport: limited}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "", true, false)
	if err == nil || !strings.Contains(err.Error(), "太频繁") || strings.Contains(err.Error(), "密码对不上") || strings.Contains(err.Error(), password) {
		t.Fatal(err)
	}

	stubborn := &botNodeAdminTransport{fail: map[string]bool{"/admin/api/setup": true}}
	err = botNodeAdminApply(context.Background(), &http.Client{Transport: stubborn}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "", true, false)
	if err == nil || !strings.Contains(err.Error(), "还没有起来") || stubborn.hitCount("/admin/api/setup") != botNodeAdminMaxAttempts {
		t.Fatalf("hits=%d err=%v", stubborn.hitCount("/admin/api/setup"), err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stopped := &botNodeAdminTransport{}
	err = botNodeAdminApply(ctx, &http.Client{Transport: stopped}, botNodeDesktopAdminBase, botNodeSrvAdminBase, "admin", password, "", true, false)
	if err == nil || !strings.Contains(err.Error(), "没有在限时内") || strings.Contains(err.Error(), "正在") || stopped.hitCount("/admin/api/setup") != 0 {
		t.Fatalf("hits=%d err=%v", stopped.hitCount("/admin/api/setup"), err)
	}
}

type botNodeAdminRoundTrip func(*http.Request) (*http.Response, error)

func (f botNodeAdminRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type botNodeAdminClientTimeout struct{}

func (botNodeAdminClientTimeout) Error() string   { return "timeout awaiting headers" }
func (botNodeAdminClientTimeout) Timeout() bool   { return true }
func (botNodeAdminClientTimeout) Temporary() bool { return true }

func TestBotNodeAdminPostKeepsTheCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	want, ok := ctx.Deadline()
	if !ok {
		t.Fatal("caller deadline missing")
	}
	var got time.Time
	var has bool
	client := &http.Client{Timeout: 20 * time.Second, Transport: botNodeAdminRoundTrip(func(req *http.Request) (*http.Response, error) {
		got, has = req.Context().Deadline()
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Header:     make(http.Header),
			Request:    req,
		}, nil
	})}
	code, err := botNodeAdminPost(ctx, client, botNodeDesktopAdminBase+"/admin/api/setup", botNodeAdminCreds{Username: "admin", Password: "desktop-pass"})
	if err != nil || code != http.StatusOK {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if client.Timeout != 20*time.Second {
		t.Fatalf("caller timeout changed: %s", client.Timeout)
	}
	if !has {
		t.Fatal("request had no deadline")
	}
	if skew := got.Sub(want); skew < -time.Second || skew > time.Second {
		t.Fatalf("request deadline skew %s", skew)
	}
}

func TestBotNodeAdminPostDoesNotRepeatATimedOutRequest(t *testing.T) {
	prev := botNodeAdminRetryGap
	botNodeAdminRetryGap = 0
	t.Cleanup(func() { botNodeAdminRetryGap = prev })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	hits := 0
	_, err := botNodeAdminPost(ctx, &http.Client{Timeout: 60 * time.Second, Transport: botNodeAdminRoundTrip(func(req *http.Request) (*http.Response, error) {
		hits++
		return nil, botNodeAdminClientTimeout{}
	})}, botNodeDesktopAdminBase+"/admin/api/setup", botNodeAdminCreds{Username: "admin", Password: "desktop-pass"})
	if hits != 1 || botNodeAdminCode(0, err) != "timeout" {
		t.Fatalf("hits=%d err=%v", hits, err)
	}
	msg := botNodeAdminCodeError("desktopd", map[string]string{"desktopd": "timeout"}, "desktopd 管理面板")
	if msg == nil || !strings.Contains(msg.Error(), "没有在限时内") || strings.Contains(msg.Error(), "正在") || strings.Contains(msg.Error(), "desktop-pass") {
		t.Fatal(msg)
	}
}

func TestBotNodeDeployRejectsTheAdminPasswordBeforeSSH(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	_, err := a.DeployBotNode(BotNodeDeployRequest{
		Host: "203.0.113.20", User: "root", Password: "pw",
		EnrollCode: "AABBCCDDEEFF0011", HubURL: "https://hub.example.test",
		AdminPassword: "short-ok", AdminPasswordConfirm: "short-ok", WithSrv: true,
	})
	if err == nil || !strings.Contains(err.Error(), "至少 10 位") {
		t.Fatal(err)
	}
	_, err = a.DeployBotNode(BotNodeDeployRequest{
		Host: "203.0.113.20", User: "root", Password: "pw",
		EnrollCode: "AABBCCDDEEFF0011", HubURL: "https://hub.example.test",
		AdminPassword: "desktop-pass", AdminPasswordConfirm: "other-pass1",
	})
	if err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatal(err)
	}
}
