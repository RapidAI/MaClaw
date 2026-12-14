package cursorcode

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStartLoginBuildsTheDeepLink(t *testing.T) {
	login, err := StartLogin()
	if err != nil {
		t.Fatal(err)
	}
	if !IsApprovalURL(login.AuthURL) {
		t.Fatalf("auth url = %s", login.AuthURL)
	}
	sum := sha256.Sum256([]byte(login.Verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if login.Challenge != want {
		t.Fatalf("challenge = %s, want %s", login.Challenge, want)
	}
	if strings.Contains(login.AuthURL, login.Verifier) {
		t.Fatal("login url contains the verifier")
	}
	if IsApprovalURL("https://evil.example/loginDeepControl?challenge=a&uuid=b&mode=login&redirectTarget=cli") {
		t.Fatal("accepted a foreign host")
	}
}

func TestPollAcceptsCamelAndSnakeTokens(t *testing.T) {
	restore := pinPoll()
	defer restore()
	var sawVerifier string
	shape := "camel"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/poll" {
			http.NotFound(w, r)
			return
		}
		sawVerifier = r.URL.Query().Get("verifier")
		if r.URL.Query().Get("uuid") == "" {
			t.Error("missing uuid")
		}
		if shape == "snake" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"access_token":  testJWT(t, 1_800_000_000),
				"refresh_token": "refresh-2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"accessToken":  testJWT(t, time.Now().Add(2*time.Hour).Unix()),
			"refreshToken": "refresh-1",
		})
	}))
	defer server.Close()
	apiBase = server.URL

	token, err := Poll(context.Background(), &Login{UUID: "id-1", Verifier: "verifier-1"})
	if err != nil {
		t.Fatal(err)
	}
	if sawVerifier != "verifier-1" || token.RefreshToken != "refresh-1" || token.AccessToken == "" {
		t.Fatalf("token = %#v verifier %q", token, sawVerifier)
	}
	if token.ExpiresAt < time.Now().Add(time.Hour).Unix() {
		t.Fatalf("expiry = %d", token.ExpiresAt)
	}

	shape = "snake"
	snake, err := Poll(context.Background(), &Login{UUID: "id-1", Verifier: "verifier-1"})
	if err != nil {
		t.Fatal(err)
	}
	if snake.RefreshToken != "refresh-2" || snake.ExpiresAt != 1_800_000_000 {
		t.Fatalf("snake = %#v", snake)
	}
}

func TestPollKeepsWaitingOn404AndStopsOn401(t *testing.T) {
	restore := pinPoll()
	defer restore()
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits < 3 {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"accessToken":  testJWT(t, 1_800_000_000),
			"refreshToken": "ok",
		})
	}))
	defer server.Close()
	apiBase = server.URL
	token, err := Poll(context.Background(), &Login{UUID: "id", Verifier: "v"})
	if err != nil || token.RefreshToken != "ok" || hits != 3 {
		t.Fatalf("token=%#v err=%v hits=%d", token, err, hits)
	}

	rejected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer rejected.Close()
	apiBase = rejected.URL
	if _, err := Poll(context.Background(), &Login{UUID: "id", Verifier: "v"}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatal(err)
	}
}

func TestPollRejectsAnEmptyAccessToken(t *testing.T) {
	restore := pinPoll()
	defer restore()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"refreshToken":"only-refresh"}`))
	}))
	defer server.Close()
	apiBase = server.URL
	if _, err := Poll(context.Background(), &Login{UUID: "id", Verifier: "v"}); err == nil || !strings.Contains(err.Error(), "no access token") {
		t.Fatal(err)
	}
}

func TestPollStopsWhenTheAuthHostKeepsFailing(t *testing.T) {
	restore := pinPoll()
	defer restore()
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer server.Close()
	apiBase = server.URL
	_, err := Poll(context.Background(), &Login{UUID: "id", Verifier: "v"})
	if err == nil || !strings.Contains(err.Error(), "502") || hits != 3 {
		t.Fatalf("err=%v hits=%d", err, hits)
	}
}

func TestRefreshRejectsATokenThatBreaksTheHeader(t *testing.T) {
	if _, err := Refresh(context.Background(), "refresh\r\nX-Injected: 1"); err == nil {
		t.Fatal("accepted a refresh token with a newline")
	}
}

func TestRefreshKeepsTheOldRefreshTokenWhenOmitted(t *testing.T) {
	restore := pinPoll()
	defer restore()
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/exchange_user_api_key" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"accessToken": testJWT(t, 1_900_000_000),
		})
	}))
	defer server.Close()
	apiBase = server.URL

	token, err := Refresh(context.Background(), "refresh-old")
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer refresh-old" || token.RefreshToken != "refresh-old" || token.ExpiresAt != 1_900_000_000 {
		t.Fatalf("token=%#v auth=%s", token, auth)
	}
}

func pinPoll() func() {
	oldBase, oldDelay, oldMax, oldAttempts := apiBase, pollBaseDelay, pollMaxDelay, pollMaxAttempts
	pollBaseDelay = 0
	pollMaxDelay = 0
	pollMaxAttempts = 5
	return func() {
		apiBase, pollBaseDelay, pollMaxDelay, pollMaxAttempts = oldBase, oldDelay, oldMax, oldAttempts
	}
}

func testJWT(t *testing.T, exp int64) string {
	t.Helper()
	payload, err := json.Marshal(map[string]int64{"exp": exp})
	if err != nil {
		t.Fatal(err)
	}
	return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}
