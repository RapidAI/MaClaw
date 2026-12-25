package googleaiultra

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveClientCredentials(t *testing.T) {
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")

	id, secret, err := ResolveClientCredentials("", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != DefaultClientID || secret != DefaultClientSecret {
		t.Fatalf("expected built-in pi client, got %q / %q", id, secret)
	}

	id, secret, err = ResolveClientCredentials("  my-client-id.apps.googleusercontent.com ", " sec ")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != "my-client-id.apps.googleusercontent.com" || secret != "sec" {
		t.Fatalf("unexpected creds: %q / %q", id, secret)
	}

	// A custom client ID never borrows the built-in client's secret.
	id, secret, err = ResolveClientCredentials("custom.apps.googleusercontent.com", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != "custom.apps.googleusercontent.com" || secret != "" {
		t.Fatalf("custom client must not borrow built-in secret: %q / %q", id, secret)
	}

	t.Setenv(EnvClientID, "env-client-id")
	t.Setenv(EnvClientSecret, "env-secret")
	id, secret, err = ResolveClientCredentials("", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != "env-client-id" || secret != "env-secret" {
		t.Fatalf("unexpected env creds: %q / %q", id, secret)
	}

	id, secret, err = ResolveClientCredentials("cfg-client-id", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != "cfg-client-id" || secret != "" {
		t.Fatalf("a different env client's secret must not pair with the config id: %q / %q", id, secret)
	}

	// The env secret may complete the same client when the config omits it.
	t.Setenv(EnvClientID, "cfg-client-id")
	t.Setenv(EnvClientSecret, "cfg-env-secret")
	id, secret, err = ResolveClientCredentials("cfg-client-id", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != "cfg-client-id" || secret != "cfg-env-secret" {
		t.Fatalf("same-client env secret should fill in: %q / %q", id, secret)
	}

	// Secrets without their client ID are ignored, not paired with the
	// built-in desktop client.
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")
	id, secret, err = ResolveClientCredentials("", "orphan-secret")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != DefaultClientID || secret != DefaultClientSecret {
		t.Fatalf("orphan config secret must be ignored: %q / %q", id, secret)
	}
	t.Setenv(EnvClientSecret, "orphan-env-secret")
	id, secret, err = ResolveClientCredentials("", "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id != DefaultClientID || secret != DefaultClientSecret {
		t.Fatalf("orphan env secret must be ignored: %q / %q", id, secret)
	}
}

func TestDPoPKeyAndProofVerification(t *testing.T) {
	keyPEM, err := GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	key, err := ParseDPoPKeyPEM(keyPEM)
	if err != nil {
		t.Fatalf("ParseDPoPKeyPEM: %v", err)
	}
	jkt, err := JWKThumbprint(key)
	if err != nil || jkt == "" {
		t.Fatalf("JWKThumbprint: %q, %v", jkt, err)
	}

	proof, err := BuildDPoPProof(key, "post", "https://oauth2.googleapis.com/token?foo=bar#frag", "tok123", "nonce-1")
	if err != nil {
		t.Fatalf("BuildDPoPProof: %v", err)
	}
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT parts, got %d", len(parts))
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var header map[string]any
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if header["typ"] != "dpop+jwt" || header["alg"] != "ES256" {
		t.Fatalf("unexpected header: %#v", header)
	}
	jwk, _ := header["jwk"].(map[string]any)
	if len(jwk) != 4 || jwk["kty"] != "EC" || jwk["crv"] != "P-256" {
		t.Fatalf("unexpected public JWK: %#v", jwk)
	}
	if _, hasD := jwk["d"]; hasD {
		t.Fatalf("public JWK must not carry the private d: %#v", jwk)
	}

	claimBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(claimBytes, &claims); err != nil {
		t.Fatalf("unmarshal claims: %v", err)
	}
	if claims["htm"] != "POST" || claims["htu"] != "https://oauth2.googleapis.com/token" || claims["nonce"] != "nonce-1" {
		t.Fatalf("unexpected claims: %#v", claims)
	}
	wantATH := sha256.Sum256([]byte("tok123"))
	if claims["ath"] != base64.RawURLEncoding.EncodeToString(wantATH[:]) {
		t.Fatalf("ath mismatch: got %v", claims["ath"])
	}
	if jti, _ := claims["jti"].(string); jti == "" {
		t.Fatalf("expected random jti, got %#v", claims["jti"])
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		t.Fatalf("invalid sig: len=%d err=%v", len(sigBytes), err)
	}
	r := new(big.Int).SetBytes(sigBytes[:32])
	s := new(big.Int).SetBytes(sigBytes[32:])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&key.PublicKey, digest[:], r, s) {
		t.Fatalf("DPoP proof signature failed verification")
	}

	fixed, err := BuildDPoPProofWithClaims(key, http.MethodPost, "https://oauth2.googleapis.com/token", DPoPProofClaims{
		JTI:   "fixed-jti",
		IAT:   1700000000,
		Nonce: "n-fixed",
	})
	if err != nil {
		t.Fatalf("BuildDPoPProofWithClaims: %v", err)
	}
	fixedClaims := decodeProofClaims(t, fixed)
	if fixedClaims["jti"] != "fixed-jti" || fixedClaims["iat"] != float64(1700000000) || fixedClaims["nonce"] != "n-fixed" {
		t.Fatalf("override claims not applied: %#v", fixedClaims)
	}
}

func decodeProofClaims(t *testing.T, proof string) map[string]interface{} {
	t.Helper()
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT parts, got %d", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode proof claims: %v", err)
	}
	var claims map[string]interface{}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("unmarshal proof claims: %v", err)
	}
	return claims
}

func fakeIDToken(t *testing.T, nonce, clientID string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]interface{}{
		"iss":   "https://accounts.google.com",
		"aud":   clientID,
		"exp":   time.Now().Add(time.Hour).Unix(),
		"nonce": nonce,
	})
	if err != nil {
		t.Fatalf("marshal id token claims: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(claims) + ".sig"
}

func TestLoopbackLoginAndNonceRetryExchange(t *testing.T) {
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")

	login, err := StartLogin("  ", "  ")
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if login.ClientID != DefaultClientID || login.ClientSecret != DefaultClientSecret {
		t.Fatalf("expected built-in client, got %q / %q", login.ClientID, login.ClientSecret)
	}
	parsedAuth, err := url.Parse(login.AuthURL)
	if err != nil {
		t.Fatalf("parse AuthURL: %v", err)
	}
	query := parsedAuth.Query()
	if query.Get("client_id") != DefaultClientID {
		t.Fatalf("auth URL missing built-in client_id: %s", query.Get("client_id"))
	}
	if query.Get("scope") != Scope {
		t.Fatalf("unexpected scope: %s", query.Get("scope"))
	}
	if query.Get("nonce") != login.Nonce || login.Nonce == "" {
		t.Fatalf("auth URL nonce missing or mismatched: %q vs %q", query.Get("nonce"), login.Nonce)
	}
	if query.Get("response_type") != "code" || query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" {
		t.Fatalf("unexpected PKCE/auth params: %v", query)
	}
	if query.Get("access_type") != "" || query.Get("prompt") != "" {
		t.Fatalf("must not send optional Google params pi does not send: %v", query)
	}
	if login.State == "" || login.CodeVerifier == "" || login.DPoPKeyPEM == "" {
		t.Fatalf("login session missing generated material: %#v", login)
	}

	// A second login with explicitly supplied credentials uses them.
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")
	customLogin, err := StartLogin("test-client", "test-secret")
	if err != nil {
		t.Fatalf("StartLogin custom: %v", err)
	}
	customLogin.Cancel()
	if customLogin.ClientID != "test-client" || customLogin.ClientSecret != "test-secret" {
		t.Fatalf("unexpected custom login creds: %q / %q", customLogin.ClientID, customLogin.ClientSecret)
	}
	login.Cancel()

	const code = "abc123"
	wantJTI := base64.RawURLEncoding.EncodeToString(func() []byte {
		sum := sha256.Sum256([]byte(code))
		return sum[:]
	}())
	const serverDateUnix = int64(1445412480)
	serverDate := time.Unix(serverDateUnix, 0).UTC().Format(http.TimeFormat)

	exchangeLogin, err := StartLogin("test-client", "test-secret")
	if err != nil {
		t.Fatalf("StartLogin exchange: %v", err)
	}
	defer exchangeLogin.Cancel()

	var (
		codeAttempts    int32
		refreshAttempts int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DPoP") == "" {
			t.Errorf("missing DPoP header")
		}
		_ = r.ParseForm()
		claims := decodeProofClaims(t, r.Header.Get("DPoP"))
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if r.Form.Get("code") != code || r.Form.Get("client_id") != "test-client" || r.Form.Get("client_secret") != "test-secret" {
				t.Errorf("unexpected form: %v", r.Form)
			}
			if claims["jti"] != wantJTI {
				t.Errorf("authorization code exchange must use base64url(SHA256(code)) jti, got %v", claims["jti"])
			}
			switch atomic.AddInt32(&codeAttempts, 1) {
			case 1:
				w.Header().Set("DPoP-Nonce", "server-nonce-42")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"use_dpop_nonce","error_description":"nonce required"}`))
				return
			case 2:
				if claims["nonce"] != "server-nonce-42" {
					t.Errorf("nonce retry must echo server nonce, got %v", claims["nonce"])
				}
				w.Header().Set("Date", serverDate)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_dpop_proof"}`))
				return
			default:
				if claims["nonce"] != "server-nonce-42" {
					t.Errorf("expected server nonce on final attempt, got %v", claims["nonce"])
				}
				if claims["iat"] != float64(serverDateUnix) {
					t.Errorf("invalid_dpop_proof retry must use Date header time, got %v", claims["iat"])
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("DPoP-Nonce", "exchange-nonce-ignored")
				body, _ := json.Marshal(map[string]interface{}{
					"access_token":  "at-1",
					"refresh_token": "rt-1",
					"expires_in":    3600,
					"token_type":    "DPoP",
					"scope":         Scope,
					"id_token":      fakeIDToken(t, exchangeLogin.Nonce, "test-client"),
				})
				_, _ = w.Write(body)
			}
		case "refresh_token":
			if r.Form.Get("refresh_token") != "rt-1" || r.Form.Get("client_id") != "test-client" || r.Form.Get("client_secret") != "test-secret" {
				t.Errorf("unexpected refresh form: %v", r.Form)
			}
			if claims["jti"] == wantJTI {
				t.Errorf("refresh must use a fresh random jti, not the code hash")
			}
			nonce, _ := claims["nonce"].(string)
			switch atomic.AddInt32(&refreshAttempts, 1) {
			case 1:
				if nonce != "" {
					t.Errorf("first refresh has no saved nonce yet, got %q", nonce)
				}
				w.Header().Set("DPoP-Nonce", "refresh-nonce-1")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"use_dpop_nonce"}`))
				return
			case 2:
				if nonce != "refresh-nonce-1" {
					t.Errorf("refresh retry must echo refresh-nonce-1, got %q", nonce)
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("DPoP-Nonce", "refresh-nonce-2")
				_, _ = w.Write([]byte(`{"access_token":"at-2","expires_in":3600,"token_type":"DPoP","scope":"openid email profile https://www.googleapis.com/auth/generative-language.peruserquota"}`))
				return
			default:
				if nonce != "refresh-nonce-2" {
					t.Errorf("refresh must reuse the saved nonce, got %q", nonce)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"at-3","expires_in":3600,"token_type":"DPoP"}`))
				return
			}
		default:
			t.Errorf("unexpected grant_type: %q", r.Form.Get("grant_type"))
		}
	}))
	defer srv.Close()

	prevToken := TokenEndpointURL
	TokenEndpointURL = srv.URL
	defer func() { TokenEndpointURL = prevToken }()

	// Simulate bad state first (should not complete login).
	badResp, err := http.Get(exchangeLogin.RedirectURI + "?code=bad&state=wrong")
	if err != nil {
		t.Fatalf("bad callback GET: %v", err)
	}
	_ = badResp.Body.Close()

	cbErrCh := make(chan error, 1)
	go func() {
		resp, getErr := http.Get(exchangeLogin.RedirectURI + "?code=" + code + "&state=" + url.QueryEscape(exchangeLogin.State))
		if getErr == nil {
			_ = resp.Body.Close()
		}
		cbErrCh <- getErr
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cb, err := exchangeLogin.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if err := <-cbErrCh; err != nil {
		t.Fatalf("callback GET: %v", err)
	}
	if cb.Code != code {
		t.Fatalf("expected code %q, got %q", code, cb.Code)
	}

	res, err := Exchange(ctx, exchangeLogin, cb)
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if res.AccessToken != "at-1" || res.RefreshToken != "rt-1" || res.DPoPKeyPEM == "" {
		t.Fatalf("unexpected token result: %#v", res)
	}
	if res.DPoPNonce != "" {
		t.Fatalf("exchange must not keep its DPoP-Nonce, got %q", res.DPoPNonce)
	}
	if atomic.LoadInt32(&codeAttempts) != 3 {
		t.Fatalf("expected 3 code attempts (nonce + clock retries), got %d", codeAttempts)
	}

	refreshed, err := Refresh(ctx, "test-client", "test-secret", res.RefreshToken, res.DPoPKeyPEM, res.DPoPNonce)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if refreshed.AccessToken != "at-2" || refreshed.RefreshToken != "rt-1" || refreshed.ExpiresIn != 3600 {
		t.Fatalf("unexpected refreshed token: %#v", refreshed)
	}
	if refreshed.DPoPNonce != "refresh-nonce-2" {
		t.Fatalf("expected persisted refresh nonce, got %q", refreshed.DPoPNonce)
	}
	if refreshed.DPoPKeyPEM != res.DPoPKeyPEM {
		t.Fatalf("refresh must keep the DPoP key")
	}

	// Second refresh reuses the saved nonce and succeeds on the first request.
	refreshed2, err := Refresh(ctx, "test-client", "test-secret", refreshed.RefreshToken, refreshed.DPoPKeyPEM, refreshed.DPoPNonce)
	if err != nil {
		t.Fatalf("Refresh 2: %v", err)
	}
	if refreshed2.AccessToken != "at-3" || refreshed2.DPoPNonce != "refresh-nonce-2" {
		t.Fatalf("unexpected second refresh result: %#v", refreshed2)
	}
	if atomic.LoadInt32(&refreshAttempts) != 3 {
		t.Fatalf("expected 3 refresh requests total, got %d", refreshAttempts)
	}
}

func TestExchangeRejectsBadTokenResponses(t *testing.T) {
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")
	keyPEM, err := GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}

	var responseBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(responseBody))
	}))
	defer srv.Close()
	prevToken := TokenEndpointURL
	TokenEndpointURL = srv.URL
	defer func() { TokenEndpointURL = prevToken }()

	newLogin := func() *Login {
		return &Login{
			CodeVerifier: "verifier",
			State:        "state",
			Nonce:        "expected-nonce",
			ClientID:     "test-client",
			DPoPKeyPEM:   keyPEM,
		}
	}
	cb := CallbackData{Code: "code-1", RedirectURI: "http://127.0.0.1:9999/oauth2callback"}
	ctx := context.Background()

	t.Run("missing quota scope", func(t *testing.T) {
		responseBody = `{"access_token":"at","refresh_token":"rt","expires_in":3600,"token_type":"DPoP","scope":"openid email"}`
		_, err := Exchange(ctx, newLogin(), cb)
		if err == nil || !strings.Contains(err.Error(), "peruserquota") {
			t.Fatalf("expected missing quota scope error, got %v", err)
		}
	})

	t.Run("bad id token nonce", func(t *testing.T) {
		body, _ := json.Marshal(map[string]interface{}{
			"access_token":  "at",
			"refresh_token": "rt",
			"expires_in":    3600,
			"scope":         Scope,
			"id_token":      fakeIDToken(t, "wrong-nonce", "test-client"),
		})
		responseBody = string(body)
		_, err := Exchange(ctx, newLogin(), cb)
		if err == nil || !strings.Contains(err.Error(), "ID token") {
			t.Fatalf("expected ID token error, got %v", err)
		}
	})

	t.Run("missing refresh token", func(t *testing.T) {
		body, _ := json.Marshal(map[string]interface{}{
			"access_token": "at",
			"expires_in":   3600,
			"scope":        Scope,
			"id_token":     fakeIDToken(t, "expected-nonce", "test-client"),
		})
		responseBody = string(body)
		_, err := Exchange(ctx, newLogin(), cb)
		if err == nil || !strings.Contains(err.Error(), "refresh_token") {
			t.Fatalf("expected missing refresh_token error, got %v", err)
		}
	})
}

func TestValidateIDTokenAudienceAndExpiry(t *testing.T) {
	makeToken := func(claims map[string]interface{}) string {
		header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
		raw, _ := json.Marshal(claims)
		return header + "." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
	}
	if err := ValidateIDToken(makeToken(map[string]interface{}{
		"iss": "accounts.google.com", "aud": []string{"other", "cid"}, "exp": time.Now().Add(time.Minute).Unix(), "nonce": "n",
	}), "n", "cid"); err != nil {
		t.Fatalf("array audience / accounts.google.com issuer should be accepted: %v", err)
	}
	if err := ValidateIDToken(makeToken(map[string]interface{}{
		"iss": "https://accounts.google.com", "aud": "cid", "exp": time.Now().Add(-2 * time.Minute).Unix(), "nonce": "n",
	}), "n", "cid"); err == nil {
		t.Fatalf("expired ID token must be rejected")
	}
	if err := ValidateIDToken(makeToken(map[string]interface{}{
		"iss": "https://accounts.google.com", "aud": "other", "exp": time.Now().Add(time.Minute).Unix(), "nonce": "n",
	}), "n", "cid"); err == nil {
		t.Fatalf("wrong audience must be rejected")
	}
}

func TestRefreshSignInAgainAndMissingGrant(t *testing.T) {
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")
	keyPEM, err := GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
	}))
	defer srv.Close()
	prevToken := TokenEndpointURL
	TokenEndpointURL = srv.URL
	defer func() { TokenEndpointURL = prevToken }()

	if _, err := Refresh(ctx, "", "", "", keyPEM, ""); !errors.Is(err, errSignInAgainNoGrant) {
		t.Fatalf("expected errSignInAgainNoGrant for empty refresh token, got %v", err)
	}
	if _, err := Refresh(ctx, "", "", "rt", "", ""); !errors.Is(err, errSignInAgainNoGrant) {
		t.Fatalf("expected errSignInAgainNoGrant for missing DPoP key, got %v", err)
	}
	if _, err := Refresh(ctx, "cid", "", "rt", keyPEM, ""); !errors.Is(err, ErrSignInAgain) {
		t.Fatalf("expected ErrSignInAgain for invalid_grant, got %v", err)
	}
}

func TestTokenRequestDoesNotFollowRedirect(t *testing.T) {
	t.Setenv(EnvClientID, "")
	t.Setenv(EnvClientSecret, "")
	keyPEM, err := GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	var targetHits int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&targetHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"access_token\":\"leaked\",\"expires_in\":3600}"))
	}))
	defer target.Close()
	var tokenHits int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tokenHits, 1)
		w.Header().Set("Location", target.URL+"/token")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer tokenSrv.Close()
	prevToken := TokenEndpointURL
	TokenEndpointURL = tokenSrv.URL
	defer func() { TokenEndpointURL = prevToken }()

	_, err = Refresh(context.Background(), "cid", "", "rt", keyPEM, "")
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("expected 307 error, got %v", err)
	}
	if atomic.LoadInt32(&targetHits) != 0 {
		t.Fatalf("token endpoint redirect must not be followed, target hits=%d", targetHits)
	}
	if atomic.LoadInt32(&tokenHits) != 1 {
		t.Fatalf("expected one token request, got %d", tokenHits)
	}
}

func TestCallbackAccessDeniedReportsCancel(t *testing.T) {
	login, err := StartLogin("test-client", "test-secret")
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	defer login.Cancel()
	resp, err := http.Get(login.RedirectURI + "?error=access_denied&state=" + url.QueryEscape(login.State))
	if err != nil {
		t.Fatalf("callback GET: %v", err)
	}
	_ = resp.Body.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := login.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for access_denied, got %v", err)
	}
}

func TestCallbackStateCheckedBeforeError(t *testing.T) {
	login, err := StartLogin("test-client", "test-secret")
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	defer login.Cancel()
	bad, err := http.Get(login.RedirectURI + "?error=access_denied")
	if err != nil {
		t.Fatalf("stray callback GET: %v", err)
	}
	_ = bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("stray callback without state must be rejected, got HTTP %d", bad.StatusCode)
	}
	go func() {
		resp, getErr := http.Get(login.RedirectURI + "?code=late-code&state=" + url.QueryEscape(login.State))
		if getErr == nil {
			_ = resp.Body.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cb, err := login.Wait(ctx)
	if err != nil || cb.Code != "late-code" {
		t.Fatalf("stray error callback must not cancel the login: cb=%#v err=%v", cb, err)
	}
}
