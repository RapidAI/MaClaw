package googleaiultra

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// AuthEndpointURL and TokenEndpointURL are package-level seams for tests.
var (
	AuthEndpointURL  = AuthEndpoint
	TokenEndpointURL = TokenEndpoint
)

const tokenErrorBodyLimit = 64 << 10

// ErrSignInAgain is returned when Google says the saved grant can no longer be
// refreshed (expired/revoked refresh token, or the client is no longer allowed
// for it). The caller must run the browser login again.
var ErrSignInAgain = errors.New("Google AI Ultra 计划登录已失效，请重新登录 Gemini Ultra")

// errSignInAgainNoGrant is the refresh result when the stored grant is missing
// its DPoP key: the refresh token is bound to that key, so it cannot be used.
var errSignInAgainNoGrant = errors.New("Google AI Ultra 计划登录缺少 DPoP 密钥，请重新登录 Gemini Ultra")

// CallbackData holds the authorization code captured from the loopback redirect.
type CallbackData struct {
	Code        string
	RedirectURI string
}

// TokenResult holds the issued OAuth tokens and the DPoP key bound to them.
type TokenResult struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int
	TokenType    string
	Scope        string
	DPoPKeyPEM   string
	// DPoPNonce is the latest DPoP-Nonce Google issued for the token endpoint;
	// reusing it saves a use_dpop_nonce round trip on the next refresh.
	DPoPNonce    string
	ClientID     string
	ClientSecret string
}

// Login owns one in-flight loopback OAuth + PKCE + DPoP session.
type Login struct {
	AuthURL      string
	RedirectURI  string
	CodeVerifier string
	State        string
	Nonce        string
	ClientID     string
	ClientSecret string
	DPoPKeyPEM   string

	listener net.Listener
	server   *http.Server
	resultCh chan callbackOutcome
	done     chan struct{}
	once     sync.Once
}

type callbackOutcome struct {
	data CallbackData
	err  error
}

// StartLogin prepares a PKCE verifier, state, OpenID nonce and DPoP P-256
// keypair, binds an ephemeral 127.0.0.1 callback server, and returns the
// ready-to-open Google authorization URL.
func StartLogin(configClientID, configClientSecret string) (*Login, error) {
	clientID, clientSecret, err := ResolveClientCredentials(configClientID, configClientSecret)
	if err != nil {
		return nil, err
	}
	verifier, err := randomURLToken(32)
	if err != nil {
		return nil, fmt.Errorf("googleaiultra: generate PKCE verifier: %w", err)
	}
	state, err := randomURLToken(32)
	if err != nil {
		return nil, fmt.Errorf("googleaiultra: generate state: %w", err)
	}
	nonce, err := randomURLToken(32)
	if err != nil {
		return nil, fmt.Errorf("googleaiultra: generate nonce: %w", err)
	}
	dpopKeyPEM, err := GenerateDPoPKey()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("googleaiultra: listen loopback callback: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", port, CallbackPath)

	authURL, err := buildAuthURL(AuthEndpointURL, clientID, redirectURI, verifier, state, nonce)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}

	login := &Login{
		AuthURL:      authURL,
		RedirectURI:  redirectURI,
		CodeVerifier: verifier,
		State:        state,
		Nonce:        nonce,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		DPoPKeyPEM:   dpopKeyPEM,
		listener:     listener,
		resultCh:     make(chan callbackOutcome, 1),
		done:         make(chan struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc(CallbackPath, login.handleCallback)
	login.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		_ = login.server.Serve(listener)
	}()
	return login, nil
}

func buildAuthURL(endpoint, clientID, redirectURI, verifier, state, nonce string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("googleaiultra: invalid auth endpoint: %w", err)
	}
	challengeSum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])

	q := u.Query()
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", Scope)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	q.Set("nonce", nonce)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (l *Login) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// Verify state first: a stray callback (even with an error parameter) must
	// not be able to cancel or finish a sign-in that did not start it.
	if strings.TrimSpace(q.Get("state")) != l.State {
		writeCallbackHTML(w, http.StatusBadRequest, "授权失败", "state 校验失败，请返回重试。")
		return
	}
	if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
		if strings.EqualFold(errParam, "access_denied") {
			writeCallbackHTML(w, http.StatusOK, "已取消授权", "你已取消 Gemini Ultra 授权，可以关闭此页面并返回 MaClaw。")
			l.deliver(callbackOutcome{err: context.Canceled})
			return
		}
		desc := strings.TrimSpace(q.Get("error_description"))
		msg := errParam
		if desc != "" {
			msg += ": " + desc
		}
		writeCallbackHTML(w, http.StatusBadRequest, "授权失败", msg)
		l.deliver(callbackOutcome{err: fmt.Errorf("google oauth error: %s", msg)})
		return
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		writeCallbackHTML(w, http.StatusBadRequest, "授权失败", "回调缺少 authorization code。")
		l.deliver(callbackOutcome{err: errors.New("google oauth callback missing code")})
		return
	}
	writeCallbackHTML(w, http.StatusOK, "Gemini Ultra 登录成功", "授权已完成，可以关闭此页面并返回 MaClaw。")
	l.deliver(callbackOutcome{
		data: CallbackData{
			Code:        code,
			RedirectURI: l.RedirectURI,
		},
	})
}

func (l *Login) deliver(outcome callbackOutcome) {
	select {
	case l.resultCh <- outcome:
	default:
	}
}

// Wait blocks until the loopback callback arrives, ctx ends, or Cancel is called.
func (l *Login) Wait(ctx context.Context) (CallbackData, error) {
	defer l.Cancel()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case outcome := <-l.resultCh:
		return outcome.data, outcome.err
	case <-ctx.Done():
		return CallbackData{}, ctx.Err()
	case <-l.done:
		return CallbackData{}, context.Canceled
	}
}

// Cancel stops the loopback listener and unblocks Wait with context.Canceled.
func (l *Login) Cancel() {
	l.once.Do(func() {
		close(l.done)
		if l.server != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = l.server.Shutdown(shutdownCtx)
			cancel()
		}
		if l.listener != nil {
			_ = l.listener.Close()
		}
	})
}

// codeExchangeJTI is the DPoP jti for an authorization code exchange: the
// base64url SHA-256 of the code. Google rejects a random jti here and burns the
// single-use code.
func codeExchangeJTI(code string) string {
	sum := sha256.Sum256([]byte(code))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Exchange exchanges an authorization code for DPoP-bound OAuth tokens. It
// verifies the granted scope includes the per-user-quota scope and validates
// the returned ID token (issuer, audience, nonce, expiry).
func Exchange(ctx context.Context, login *Login, cb CallbackData) (*TokenResult, error) {
	if login == nil {
		return nil, errors.New("googleaiultra: login session is nil")
	}
	code := strings.TrimSpace(cb.Code)
	if code == "" {
		return nil, errors.New("googleaiultra: authorization code is empty")
	}
	redirectURI := strings.TrimSpace(cb.RedirectURI)
	if redirectURI == "" {
		redirectURI = login.RedirectURI
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", login.ClientID)
	if strings.TrimSpace(login.ClientSecret) != "" {
		form.Set("client_secret", login.ClientSecret)
	}
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", login.CodeVerifier)

	result, err := postTokenWithCode(ctx, form, login.DPoPKeyPEM, codeExchangeJTI(code))
	if err != nil {
		return nil, err
	}
	if result.status < 200 || result.status >= 300 || strings.TrimSpace(result.body.Error) != "" {
		return nil, tokenRequestError("Google 登录失败", result)
	}
	if strings.TrimSpace(result.body.AccessToken) == "" || strings.TrimSpace(result.body.RefreshToken) == "" {
		return nil, fmt.Errorf("Google 登录失败: 令牌响应缺少 access_token 或 refresh_token（HTTP %d）", result.status)
	}
	if !scopeContainsQuota(result.body.Scope) {
		return nil, errors.New("Google 未授予 Gemini Ultra 所需的 generative-language.peruserquota 权限，请重新登录")
	}
	if err := ValidateIDToken(result.body.IDToken, login.Nonce, login.ClientID); err != nil {
		return nil, err
	}
	return &TokenResult{
		AccessToken:  strings.TrimSpace(result.body.AccessToken),
		RefreshToken: strings.TrimSpace(result.body.RefreshToken),
		ExpiresIn:    normalizeExpiresIn(result.body.ExpiresIn),
		TokenType:    strings.TrimSpace(result.body.TokenType),
		Scope:        strings.TrimSpace(result.body.Scope),
		DPoPKeyPEM:   login.DPoPKeyPEM,
		// The exchange also returns a DPoP-Nonce, but refreshes use a separate
		// nonce, so it is not kept (matches pi).
		DPoPNonce:    "",
		ClientID:     login.ClientID,
		ClientSecret: login.ClientSecret,
	}, nil
}

// ValidateIDToken checks the ID token's issuer, audience, expiry and nonce as
// Google's docs require. The token comes straight from Google's token endpoint
// over TLS, so the signature is not verified (OpenID Connect Core 3.1.3.7).
func ValidateIDToken(idToken, nonce, clientID string) error {
	token := strings.TrimSpace(idToken)
	if token == "" {
		return errors.New("Google 登录未返回 ID token")
	}
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return errors.New("Google 登录返回的 ID token 格式无效")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return fmt.Errorf("Google 登录返回的 ID token 无法解析: %w", err)
	}
	var claims struct {
		Iss   string          `json:"iss"`
		Aud   json.RawMessage `json:"aud"`
		Exp   int64           `json:"exp"`
		Nonce string          `json:"nonce"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return fmt.Errorf("Google 登录返回的 ID token 声明无效: %w", err)
	}
	issuerOK := claims.Iss == "https://accounts.google.com" || claims.Iss == "accounts.google.com"
	notExpired := claims.Exp*1000 > time.Now().UnixMilli()-60_000
	if !issuerOK || !idTokenAudienceMatches(claims.Aud, clientID) || claims.Nonce != nonce || !notExpired {
		return errors.New("Google 登录返回的 ID token 校验失败")
	}
	return nil
}

func idTokenAudienceMatches(raw json.RawMessage, clientID string) bool {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || len(raw) == 0 {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == clientID
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		for _, value := range list {
			if value == clientID {
				return true
			}
		}
	}
	return false
}

func scopeContainsQuota(scope string) bool {
	for _, field := range strings.Fields(scope) {
		if field == QuotaScope {
			return true
		}
	}
	return false
}

func normalizeExpiresIn(seconds int) int {
	if seconds <= 0 {
		return 3599
	}
	return seconds
}

// Refresh exchanges a DPoP-bound refresh token for a fresh access token. The
// DPoP key saved at login must be supplied; dpopNonce is the latest nonce the
// token endpoint issued (empty after a fresh login).
func Refresh(ctx context.Context, clientID, clientSecret, refreshToken, dpopKeyPEM, dpopNonce string) (*TokenResult, error) {
	resolvedID, resolvedSecret, err := ResolveClientCredentials(clientID, clientSecret)
	if err != nil {
		return nil, err
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, errSignInAgainNoGrant
	}
	if strings.TrimSpace(dpopKeyPEM) == "" {
		return nil, errSignInAgainNoGrant
	}
	if _, err := ParseDPoPKeyPEM(dpopKeyPEM); err != nil {
		return nil, errSignInAgainNoGrant
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", resolvedID)
	if resolvedSecret != "" {
		form.Set("client_secret", resolvedSecret)
	}

	result, usedNonce, err := postRefreshToken(ctx, form, dpopKeyPEM, strings.TrimSpace(dpopNonce))
	if err != nil {
		return nil, err
	}
	if result.status < 200 || result.status >= 300 || strings.TrimSpace(result.body.AccessToken) == "" {
		switch strings.ToLower(strings.TrimSpace(result.body.Error)) {
		case "invalid_grant", "unauthorized_client":
			return nil, ErrSignInAgain
		}
		return nil, tokenRequestError("Google token refresh failed", result)
	}
	nextRefresh := strings.TrimSpace(result.body.RefreshToken)
	if nextRefresh == "" {
		nextRefresh = refreshToken
	}
	nextNonce := result.nonce
	if nextNonce == "" {
		nextNonce = usedNonce
	}
	return &TokenResult{
		AccessToken:  strings.TrimSpace(result.body.AccessToken),
		RefreshToken: nextRefresh,
		ExpiresIn:    normalizeExpiresIn(result.body.ExpiresIn),
		TokenType:    strings.TrimSpace(result.body.TokenType),
		Scope:        strings.TrimSpace(result.body.Scope),
		DPoPKeyPEM:   dpopKeyPEM,
		DPoPNonce:    nextNonce,
		ClientID:     resolvedID,
		ClientSecret: resolvedSecret,
	}, nil
}

type tokenResponseBody struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int    `json:"expires_in"`
	TokenType        string `json:"token_type"`
	Scope            string `json:"scope"`
	IDToken          string `json:"id_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

type tokenPostResult struct {
	status     int
	body       tokenResponseBody
	raw        string
	nonce      string
	serverTime int64
}

type dpopProofState struct {
	nonce string
	iat   int64
}

// postTokenAttempt performs one token endpoint POST with a DPoP proof signed by
// key. An empty jti asks for a fresh random proof id.
func postTokenAttempt(ctx context.Context, key *ecdsa.PrivateKey, form url.Values, jti string, state dpopProofState) (*tokenPostResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	proof, err := BuildDPoPProofWithClaims(key, http.MethodPost, TokenEndpointURL, DPoPProofClaims{
		JTI:   jti,
		IAT:   state.iat,
		Nonce: state.nonce,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TokenEndpointURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("DPoP", proof)

	// Token requests must not replay a single-use code or refresh token to
	// another host through a redirect.
	resp, err := oauth.DoNoFollow(req)
	if err != nil {
		return nil, fmt.Errorf("googleaiultra: token request failed: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, tokenErrorBodyLimit))
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("googleaiultra: read token response: %w", readErr)
	}
	out := &tokenPostResult{
		status: resp.StatusCode,
		raw:    string(body),
		nonce:  strings.TrimSpace(resp.Header.Get("DPoP-Nonce")),
	}
	_ = json.Unmarshal(body, &out.body)
	if parsed, parseErr := http.ParseTime(strings.TrimSpace(resp.Header.Get("Date"))); parseErr == nil {
		out.serverTime = parsed.Unix()
	}
	return out, nil
}

// postTokenWithCode posts the authorization_code grant. A use_dpop_nonce or
// invalid_dpop_proof rejection is retried once each, in either order, keeping
// the same code-hash jti so the single-use code is not burned.
func postTokenWithCode(ctx context.Context, form url.Values, dpopKeyPEM, jti string) (*tokenPostResult, error) {
	key, err := ParseDPoPKeyPEM(dpopKeyPEM)
	if err != nil {
		return nil, err
	}
	state := dpopProofState{}
	var result *tokenPostResult
	for attempt := 0; attempt <= 2; attempt++ {
		res, err := postTokenAttempt(ctx, key, form, jti, state)
		if err != nil {
			return nil, err
		}
		result = res
		if !retryDPoPRejection(res, &state) {
			break
		}
	}
	return result, nil
}

// postRefreshToken posts the refresh_token grant. Each attempt uses a fresh
// random jti (pi's postRefresh does the same). It returns the request result
// and the nonce that the successful request carried.
func postRefreshToken(ctx context.Context, form url.Values, dpopKeyPEM, dpopNonce string) (*tokenPostResult, string, error) {
	key, err := ParseDPoPKeyPEM(dpopKeyPEM)
	if err != nil {
		return nil, "", err
	}
	state := dpopProofState{nonce: strings.TrimSpace(dpopNonce)}
	var result *tokenPostResult
	for attempt := 0; attempt <= 2; attempt++ {
		res, err := postTokenAttempt(ctx, key, form, "", state)
		if err != nil {
			return nil, "", err
		}
		result = res
		if !retryDPoPRejection(res, &state) {
			break
		}
	}
	return result, state.nonce, nil
}

// retryDPoPRejection applies pi's two retry rules: a stale/missing nonce gets
// the server's fresh DPoP-Nonce, and a clock more than 10 s ahead of Google's
// gets invalid_dpop_proof, retried with the proof time taken from the response
// Date header.
func retryDPoPRejection(result *tokenPostResult, state *dpopProofState) bool {
	if result == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(result.body.Error)) {
	case "use_dpop_nonce":
		if result.nonce != "" && state.nonce != result.nonce {
			state.nonce = result.nonce
			return true
		}
	case "invalid_dpop_proof":
		if state.iat == 0 && result.serverTime != 0 {
			state.iat = result.serverTime
			return true
		}
	}
	return false
}

func tokenRequestError(prefix string, result *tokenPostResult) error {
	if result == nil {
		return errors.New(prefix + ": empty token response")
	}
	parts := []string{}
	if code := strings.TrimSpace(result.body.Error); code != "" {
		parts = append(parts, code)
	}
	if desc := strings.TrimSpace(result.body.ErrorDescription); desc != "" {
		parts = append(parts, desc)
	}
	if len(parts) == 0 && strings.TrimSpace(result.raw) != "" {
		parts = append(parts, strings.TrimSpace(result.raw))
	}
	detail := strings.Join(parts, " ")
	if detail == "" {
		return fmt.Errorf("%s: HTTP %d", prefix, result.status)
	}
	return fmt.Errorf("%s: %d %s", prefix, result.status, detail)
}

// IsAuthURL reports whether rawURL points at Google's OAuth authorization endpoint.
func IsAuthURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Host, "accounts.google.com")
}

func randomURLToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func writeCallbackHTML(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>%s</title></head><body style="font-family:system-ui,sans-serif;max-width:480px;margin:64px auto;padding:0 20px;"><h2>%s</h2><p>%s</p></body></html>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(detail))
}
