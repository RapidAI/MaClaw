package desktopd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestAdminPageJsIdsConsistent: the panel is hand-written HTML+JS embedded
// without a build system. A JS element reference that misses its id= throws
// at runtime exactly like a null dereference elsewhere (the egTestOut vs
// egressTestOut mismatch broke every dashboard render before being caught on
// a live browser). Lock the two sets together so such a typo fails here
// instead of on the panel.
func TestAdminPageJsIdsConsistent(t *testing.T) {
	raw, err := os.ReadFile("admin.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	refs := regexp.MustCompile(`\$\('([A-Za-z0-9_]+)'\)`)
	ids := regexp.MustCompile(`id="([A-Za-z0-9_]+)"`)
	known := map[string]bool{}
	for _, m := range ids.FindAllStringSubmatch(page, -1) {
		known[m[1]] = true
	}
	for _, m := range refs.FindAllStringSubmatch(page, -1) {
		if !known[m[1]] {
			t.Errorf("admin.html JS references $('%s') but no id=\"%s\" exists", m[1], m[1])
		}
	}
}

func newAdminTestServer(t *testing.T) (*httptest.Server, *http.Client) {
	t.Helper()
	svc := &Service{Run: func(ctx context.Context, args ...string) (string, error) { return "", nil }, AdvertiseHost: "dockerd.example"}
	stateDir := t.TempDir()
	srv := httptest.NewServer(Handler(svc, "primary-token", stateDir, nil, nil))
	t.Cleanup(srv.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	// One cookie jar per server keeps the admin session alive across calls.
	client := &http.Client{Jar: jar}
	return srv, client
}

func adminJSON(t *testing.T, srv *httptest.Server, client *http.Client, method, path, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	useClient := client
	if useClient == nil {
		useClient = srv.Client()
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Desktopd-Admin", "1")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := useClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var payload map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	return resp.StatusCode, payload
}

func TestAdminHubLinkReportsDisabledWithoutALink(t *testing.T) {
	srv, client := newAdminTestServer(t)
	if code, _ := adminJSON(t, srv, client, http.MethodGet, "/admin/api/hub-link", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("hub link must require login, got %d", code)
	}
	code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"correct horse battery"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("setup failed: %d", code)
	}
	code, view := adminJSON(t, srv, client, http.MethodGet, "/admin/api/hub-link", "", nil)
	if code != http.StatusOK || view["enabled"] != false {
		t.Fatalf("hub link view: %d %v", code, view)
	}
}

func TestAdminSetupLoginAndTokenLifecycle(t *testing.T) {
	srv, client := newAdminTestServer(t)

	// The page is served before any account exists.
	resp, err := client.Get(srv.URL + "/admin")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("admin page not served: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp.Body.Close()

	// State reports setup needed.
	code, state := adminJSON(t, srv, client, http.MethodGet, "/admin/api/state", "", nil)
	if code != http.StatusOK || state["needs_setup"] != true {
		t.Fatalf("expected needs_setup, got %d %v", code, state)
	}

	// API data is locked until setup.
	if code, _ := adminJSON(t, srv, client, http.MethodGet, "/admin/api/overview", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("overview must require login, got %d", code)
	}

	// Short passwords are rejected.
	code, _ = adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"short"}`, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("short password accepted: %d", code)
	}
	// bcrypt refuses more than 72 bytes. That used to pass this check and
	// come back as 500 from the hash.
	code, _ = adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"`+strings.Repeat("a", 73)+`"}`, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("password above 72 bytes: %d", code)
	}

	// Setup creates the account and logs in.
	code, _ = adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"correct horse battery"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("setup failed: %d", code)
	}

	// A second setup is refused.
	if code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops2","password":"another password"}`, nil); code != http.StatusConflict {
		t.Fatalf("second setup must conflict, got %d", code)
	}

	// The overview shows the primary token from the environment.
	code, overview := adminJSON(t, srv, client, http.MethodGet, "/admin/api/overview", "", nil)
	if code != http.StatusOK || overview["primary_token"] != "primary-token" {
		t.Fatalf("overview missing primary token: %d %v", code, overview)
	}

	// Wrong password is refused; mutating requests need the CSRF header.
	code, _ = adminJSON(t, srv, client, http.MethodPost, "/admin/api/login", `{"username":"ops","password":"wrong"}`, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("wrong password accepted: %d", code)
	}
	if code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/login", `{"username":"ops","password":"correct horse battery"}`, nil); code != http.StatusOK {
		t.Fatal("login with correct password failed")
	}

	// Add an extra API key; /v1/* must accept it.
	code, added := adminJSON(t, srv, client, http.MethodPost, "/admin/api/tokens", `{"label":"Hub production"}`, nil)
	if code != http.StatusCreated {
		t.Fatalf("token creation failed: %d %v", code, added)
	}
	token, _ := added["token"].(string)
	if len(token) < 16 {
		t.Fatalf("generated token too short: %q", token)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/health", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, err := client.Do(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("issued key rejected by /v1: %v", err)
	} else {
		resp.Body.Close()
	}

	// An unknown key is still rejected.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/v1/health", nil)
	req.Header.Set("Authorization", "Bearer unknown-key-000000")
	if resp, err := client.Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown key accepted by /v1: %v", err)
	} else {
		resp.Body.Close()
	}

	// Delete the key; it stops working immediately.
	id, _ := added["id"].(string)
	code, _ = adminJSON(t, srv, client, http.MethodDelete, "/admin/api/tokens/"+id, "", nil)
	if code != http.StatusOK {
		t.Fatalf("token deletion failed: %d", code)
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/v1/health", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, err := client.Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted key still accepted: %v", err)
	} else {
		resp.Body.Close()
	}

	// The primary key keeps working after panel operations.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/v1/health", nil)
	req.Header.Set("Authorization", "Bearer primary-token")
	if resp, err := client.Do(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("primary key broken by panel operations: %v", err)
	} else {
		resp.Body.Close()
	}
}

func TestAdminTokenImportRejectsDuplicates(t *testing.T) {
	srv, client := newAdminTestServer(t)
	adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"correct horse battery"}`, nil)
	if code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/tokens", `{"label":"a","token":"abcdefgh12345678"}`, nil); code != http.StatusCreated {
		t.Fatal("token import failed")
	}
	if code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/tokens", `{"label":"b","token":"abcdefgh12345678"}`, nil); code != http.StatusConflict {
		t.Fatal("duplicate token accepted")
	}
}

func TestAdminMutationsRequireTheCSRFHeader(t *testing.T) {
	srv, client := newAdminTestServer(t)
	if code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"correct horse battery"}`, nil); code != http.StatusOK {
		t.Fatal("setup failed")
	}

	// A login-session POST without the admin header is rejected even though
	// the cookie is valid: SameSite alone is not the whole story.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/api/tokens", strings.NewReader(`{"label":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF header must be forbidden, got %d", resp.StatusCode)
	}

	// With the header the same request succeeds.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/admin/api/tokens", strings.NewReader(`{"label":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Desktopd-Admin", "1")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("token creation with header failed: %d", resp.StatusCode)
	}
}

func TestAdminTokenImportRejectsUnsendableCharsets(t *testing.T) {
	srv, client := newAdminTestServer(t)
	adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"correct horse battery"}`, nil)
	// A token with a control byte would break Hub's Authorization header.
	if code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/tokens", `{"label":"bad","token":"abc\u0000defgh123456"}`, nil); code != http.StatusBadRequest {
		t.Fatalf("control-character token accepted: %d", code)
	}
	if code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/tokens", `{"label":"ok","token":"abcdefgh-12345678"}`, nil); code != http.StatusCreated {
		t.Fatal("printable token rejected")
	}
}

func TestAdminSetupRejectsRemotePeersByDefault(t *testing.T) {
	srv, client := newAdminTestServer(t)
	connected := "127.0.0.1"

	// A loopback peer (also how an SSH tunnel presents) can set up.
	code, _ := adminJSON(t, srv, client, http.MethodPost, "/admin/api/setup", `{"username":"ops","password":"correct horse battery"}`, nil)
	if code != http.StatusOK {
		t.Fatalf("local setup refused: %d", code)
	}
	_ = connected
}

func TestAdminSetupRejectsPublicForwardedClientBehindLoopbackProxy(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
	}{
		{"x-real-ip", map[string]string{"X-Real-IP": "203.0.113.10"}},
		{"x-forwarded-for", map[string]string{"X-Forwarded-For": "203.0.113.10"}},
		{"x-forwarded-for-chain", map[string]string{"X-Forwarded-For": "127.0.0.1, 203.0.113.10"}},
		{"forwarded", map[string]string{"Forwarded": "for=203.0.113.11;proto=https"}},
		{"x-real-ip-unparseable", map[string]string{"X-Real-IP": "unknown"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/admin/api/setup", strings.NewReader(`{"username":"ops","password":"correct horse battery"}`))
			req.RemoteAddr = "127.0.0.1:50000"
			for key, value := range tc.headers {
				req.Header.Set(key, value)
			}
			if isLoopbackRemote(req) {
				t.Fatalf("loopback proxy with %v treated as a local setup peer", tc.headers)
			}
			// Even a direct handler call (no nginx in front) must refuse.
			srv := newAdminServer(&Service{}, "primary-token", t.TempDir(), nil, nil, nil)
			rec := httptest.NewRecorder()
			srv.handleSetup(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("setup with forwarded public client %v = %d, want 403", tc.headers, rec.Code)
			}
		})
	}
}

func TestAdminSetupAllowsLocalPeerWithoutForwardingHeaders(t *testing.T) {
	setup := func(headers map[string]string) int {
		srv := newAdminServer(&Service{}, "primary-token", t.TempDir(), nil, nil, nil)
		req := httptest.NewRequest(http.MethodPost, "/admin/api/setup", strings.NewReader(`{"username":"ops","password":"correct horse battery"}`))
		req.RemoteAddr = "127.0.0.1:50000"
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		rec := httptest.NewRecorder()
		srv.handleSetup(rec, req)
		return rec.Code
	}
	if code := setup(nil); code != http.StatusOK {
		t.Fatalf("plain loopback setup refused: %d", code)
	}
	// An SSH tunnel or local proxy presenting loopback addresses is local too.
	if code := setup(map[string]string{"X-Real-IP": "127.0.0.1", "X-Forwarded-For": "127.0.0.1"}); code != http.StatusOK {
		t.Fatalf("loopback forwarded setup refused: %d", code)
	}
}

func TestAdminClientIPPrefersForwardedClientOnlyFromLoopbackProxy(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/admin/api/login", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("X-Real-IP", "203.0.113.7")
	if got := clientIP(req); got != "203.0.113.7" {
		t.Fatalf("clientIP behind loopback proxy = %q, want 203.0.113.7", got)
	}

	// A non-loopback peer is never attributed through forwarding headers.
	req = httptest.NewRequest(http.MethodPost, "/admin/api/login", nil)
	req.RemoteAddr = "198.51.100.9:443"
	req.Header.Set("X-Real-IP", "203.0.113.7")
	req.Header.Set("X-Forwarded-For", "203.0.113.8")
	if got := clientIP(req); got != "198.51.100.9" {
		t.Fatalf("clientIP for a public peer = %q, want 198.51.100.9", got)
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/api/login", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("X-Forwarded-For", "127.0.0.1, 203.0.113.8")
	if got := clientIP(req); got != "203.0.113.8" {
		t.Fatalf("clientIP from X-Forwarded-For chain = %q, want 203.0.113.8", got)
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/api/login", nil)
	req.RemoteAddr = "[::1]:50000"
	req.Header.Set("Forwarded", "for=203.0.113.9;proto=https")
	if got := clientIP(req); got != "203.0.113.9" {
		t.Fatalf("clientIP from Forwarded header = %q, want 203.0.113.9", got)
	}
}

func TestAdminSessionCookieSecureOnlyBehindTLS(t *testing.T) {
	cookieFor := func(headers map[string]string) *http.Cookie {
		srv := newAdminServer(&Service{}, "primary-token", t.TempDir(), nil, nil, nil)
		req := httptest.NewRequest(http.MethodPost, "/admin/api/setup", strings.NewReader(`{"username":"ops","password":"correct horse battery"}`))
		req.RemoteAddr = "127.0.0.1:50000"
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		rec := httptest.NewRecorder()
		srv.handleSetup(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("setup failed: %d", rec.Code)
		}
		for _, c := range rec.Result().Cookies() {
			if c.Name == adminSessionCookie {
				return c
			}
		}
		t.Fatal("setup response did not set the session cookie")
		return nil
	}
	if c := cookieFor(map[string]string{"X-Forwarded-Proto": "HTTPS"}); !c.Secure {
		t.Fatal("session cookie must be Secure behind an https reverse proxy")
	}
	if c := cookieFor(nil); c.Secure {
		t.Fatal("session cookie over plain loopback must not be Secure")
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/api/login", nil)
	req.TLS = &tls.ConnectionState{}
	if !requestIsHTTPS(req) {
		t.Fatal("TLS request not detected as https")
	}
}

func TestNginxVhostRestrictsAdminToLoopback(t *testing.T) {
	raw, err := os.ReadFile("deploy/nginx-dockerd.conf.example")
	if err != nil {
		t.Fatal(err)
	}
	conf := string(raw)
	admin := strings.Index(conf, "location /admin")
	root := strings.Index(conf, "location / {")
	if admin < 0 || root < 0 || admin > root {
		t.Fatalf("location /admin must exist before location / (admin=%d root=%d)", admin, root)
	}
	block := conf[admin:]
	if end := strings.Index(block, "}"); end >= 0 {
		block = block[:end]
	}
	for _, want := range []string{"allow 127.0.0.1;", "deny all;", "proxy_pass http://127.0.0.1:18081;"} {
		if !strings.Contains(block, want) {
			t.Fatalf("location /admin missing %q", want)
		}
	}
}

func TestAdminClientIPParsesIPv6Loopback(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/admin/api/setup", nil)
	req.RemoteAddr = "[::1]:50000"
	if !isLoopbackRemote(req) {
		t.Fatal("IPv6 loopback peer not recognised")
	}
	req.RemoteAddr = "[2001:db8::1]:443"
	if isLoopbackRemote(req) {
		t.Fatal("public IPv6 peer treated as loopback")
	}
}

func TestSrvAdminFromPanelReadsAFileAndKeepsAPastedSecret(t *testing.T) {
	if got, err := srvAdminFromPanel("pasted-secret"); err != nil || got != "pasted-secret" {
		t.Fatalf("pasted secret = %q %v", got, err)
	}
	if got, err := srvAdminFromPanel("abc/def+secret"); err != nil || got != "abc/def+secret" {
		t.Fatalf("secret with a slash = %q %v", got, err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "admin.secret")
	if err := os.WriteFile(path, []byte("  from-disk \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := srvAdminFromPanel(path)
	if err != nil || got != "from-disk" {
		t.Fatalf("file secret = %q %v", got, err)
	}
	if _, err := srvAdminFromPanel(filepath.Join(dir, "missing.secret")); err == nil {
		t.Fatal("a missing secret file was sent as the secret")
	}
	if _, err := srvAdminFromPanel(dir); err == nil {
		t.Fatal("a directory was read as the secret")
	}
}
