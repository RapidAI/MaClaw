// Package cursorcode is the Cursor account login used by the MaClaw provider
// list. The desktop opens Cursor's public deep-link page and polls until the
// browser approval releases a token pair. There is no client secret: the PKCE
// verifier is the poll secret.
package cursorcode

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

const (
	// Name is the built-in provider row. Logos and the OAuth button key on it.
	Name = "Cursor"
	// StoreID is the credential-store slot for this login.
	StoreID = "cursor"
	// APIBase is Cursor's auth host. Chat does not speak OpenAI on this host.
	APIBase = "https://api2.cursor.sh"
	// Protocol is the saved row's protocol. It is not an OpenAI chat wire.
	Protocol = "cursor"
	// DefaultModel is the account's own model choice. Cursor names that "default".
	DefaultModel = "default"
	// ContextLength is the window shown until a live catalog says otherwise.
	ContextLength = 200000

	loginHost = "cursor.com"
	loginPath = "/loginDeepControl"
)

// LoginLifetime is how long a browser approval may take.
func LoginLifetime() time.Duration { return 8 * time.Minute }

var (
	apiBase         = APIBase
	pollBaseDelay   = time.Second
	pollMaxDelay    = 10 * time.Second
	pollMaxAttempts = 150
)

// Login is one PKCE deep-link attempt. Verifier stays on this machine.
type Login struct {
	Verifier  string
	Challenge string
	UUID      string
	AuthURL   string
}

// Token is the pair Cursor returns. ExpiresAt is the JWT exp in unix seconds,
// or one hour from now when the access token has no exp.
type Token struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    int64
}

// IsProviderName reports the built-in Cursor row.
func IsProviderName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), Name)
}

// IsAPIBase reports Cursor's auth host, with or without a scheme.
func IsAPIBase(raw string) bool {
	host := endpointHost(raw)
	return host == "api2.cursor.sh"
}

// Matches reports a Cursor provider row or a request aimed at its auth host.
func Matches(name, rawURL string) bool {
	return IsProviderName(name) || IsAPIBase(rawURL)
}

// Models is the fallback roster. "default" is the account's own pick.
func Models() []string {
	return []string{DefaultModel}
}

// StartLogin builds a PKCE login. It does not touch the network.
func StartLogin() (*Login, error) {
	verifier, err := newVerifier()
	if err != nil {
		return nil, err
	}
	id, err := newUUID()
	if err != nil {
		return nil, err
	}
	challenge := s256(verifier)
	q := url.Values{}
	q.Set("challenge", challenge)
	q.Set("uuid", id)
	q.Set("mode", "login")
	q.Set("redirectTarget", "cli")
	login := &Login{
		Verifier:  verifier,
		Challenge: challenge,
		UUID:      id,
		AuthURL:   "https://" + loginHost + loginPath + "?" + q.Encode(),
	}
	if !IsApprovalURL(login.AuthURL) {
		return nil, fmt.Errorf("cursor login url is invalid")
	}
	return login, nil
}

// IsApprovalURL accepts only Cursor's own deep-link page.
func IsApprovalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), loginHost) {
		return false
	}
	if u.Path != loginPath || u.User != nil || u.Fragment != "" {
		return false
	}
	q := u.Query()
	if q.Get("challenge") == "" || q.Get("uuid") == "" {
		return false
	}
	return q.Get("mode") == "login" && q.Get("redirectTarget") == "cli"
}

// Poll waits until the browser approval releases a token pair.
// 404 means the user has not approved yet. 400, 401, 403, and 410 stop.
func Poll(ctx context.Context, login *Login) (Token, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if login == nil || strings.TrimSpace(login.UUID) == "" || strings.TrimSpace(login.Verifier) == "" {
		return Token{}, fmt.Errorf("cursor login is incomplete")
	}
	delay := pollBaseDelay
	consecutive := 0
	for attempt := 0; attempt < pollMaxAttempts; attempt++ {
		if err := sleepCtx(ctx, delay); err != nil {
			return Token{}, err
		}
		token, status, err := pollOnce(ctx, login)
		if err != nil {
			if ctx.Err() != nil {
				return Token{}, ctx.Err()
			}
			consecutive++
			if consecutive >= 3 {
				return Token{}, fmt.Errorf("cursor login poll failed")
			}
			delay = nextDelay(delay)
			continue
		}
		switch status {
		case http.StatusNotFound, http.StatusTooManyRequests:
			consecutive = 0
			delay = nextDelay(delay)
			continue
		case http.StatusOK:
			if token.AccessToken == "" {
				return Token{}, fmt.Errorf("cursor login returned no access token")
			}
			if token.ExpiresAt == 0 {
				token.ExpiresAt = time.Now().Add(time.Hour).Unix()
			}
			return token, nil
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusGone:
			return Token{}, fmt.Errorf("cursor login was rejected (%d)", status)
		default:
			if status >= 500 {
				consecutive++
				if consecutive >= 3 {
					return Token{}, fmt.Errorf("cursor login poll failed (%d)", status)
				}
				delay = nextDelay(delay)
				continue
			}
			return Token{}, fmt.Errorf("cursor login poll failed (%d)", status)
		}
	}
	return Token{}, fmt.Errorf("cursor login timed out")
}

// Refresh exchanges a refresh token for a new access token.
// An omitted refresh token keeps the one the caller still holds.
func Refresh(ctx context.Context, refreshToken string) (Token, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return Token{}, fmt.Errorf("cursor refresh token is empty")
	}
	if strings.ContainsAny(refreshToken, "\r\n") {
		return Token{}, fmt.Errorf("cursor refresh token is invalid")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(apiBase, "/")+"/auth/exchange_user_api_key", strings.NewReader("{}"))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Authorization", "Bearer "+refreshToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	body, status, err := doJSON(req)
	if err != nil {
		return Token{}, fmt.Errorf("cursor token refresh failed")
	}
	if status < 200 || status >= 300 {
		return Token{}, fmt.Errorf("cursor token refresh failed (%d)", status)
	}
	token := decodeToken(body)
	if token.AccessToken == "" {
		return Token{}, fmt.Errorf("cursor token refresh returned no access token")
	}
	if token.RefreshToken == "" {
		token.RefreshToken = refreshToken
	}
	if token.ExpiresAt == 0 {
		token.ExpiresAt = time.Now().Add(time.Hour).Unix()
	}
	return token, nil
}

func pollOnce(ctx context.Context, login *Login) (Token, int, error) {
	q := url.Values{}
	q.Set("uuid", login.UUID)
	q.Set("verifier", login.Verifier)
	endpoint := strings.TrimRight(apiBase, "/") + "/auth/poll?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Token{}, 0, err
	}
	req.Header.Set("Accept", "application/json")
	body, status, err := doJSON(req)
	if err != nil {
		return Token{}, 0, err
	}
	if status != http.StatusOK {
		return Token{}, status, nil
	}
	return decodeToken(body), status, nil
}

func doJSON(req *http.Request) ([]byte, int, error) {
	resp, err := oauth.DoNoFollow(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func decodeToken(body []byte) Token {
	var raw struct {
		AccessToken       string `json:"accessToken"`
		RefreshToken      string `json:"refreshToken"`
		AccessTokenSnake  string `json:"access_token"`
		RefreshTokenSnake string `json:"refresh_token"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return Token{}
	}
	access := firstNonEmpty(raw.AccessToken, raw.AccessTokenSnake)
	refresh := firstNonEmpty(raw.RefreshToken, raw.RefreshTokenSnake)
	return Token{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresAt:    jwtExpiry(access),
	}
}

func jwtExpiry(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return 0
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return 0
	}
	return claims.Exp
}

func newVerifier() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func newUUID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func nextDelay(current time.Duration) time.Duration {
	next := current * 6 / 5
	if next < pollBaseDelay {
		next = pollBaseDelay
	}
	if next > pollMaxDelay {
		return pollMaxDelay
	}
	return next
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func endpointHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
