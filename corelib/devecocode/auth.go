// Package devecocode implements the Huawei DevEco Code account login used by
// the MaClaw provider list. The desktop opens DevEco's browser approval page,
// receives the temporary token on a local callback listener, exchanges it for
// a JWT, and uses the JWT to mint/refresh the access token that the
// codeGenie chat endpoint accepts.
package devecocode

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

const (
	// Name is the built-in provider row shown in 服务商管理.
	Name = "DevEco Code"
	// StoreID is the credential-store slot for this login.
	StoreID = "deveco-code"
	// AuthBase is Huawei's DevEco auth/API host.
	AuthBase = "https://cn.devecostudio.huawei.com"
	// APIBase is the DevEco Code OpenAI-compatible chat base.
	APIBase = AuthBase + "/sse/codeGenie/maas/v2"
	// DefaultModel is the free DevEco Code model used before a catalog fetch.
	DefaultModel = "glm-5"
	// ContextLength is the context window shown before a live catalog says otherwise.
	ContextLength = 202752
	// AppID is the public DevEco IDE login application id.
	AppID = "1008"
	// PluginVersion mirrors the CLI channel marker the model config API expects.
	PluginVersion = "CLI.1.0.0"

	loginPath          = "/console/DevEcoIDE/apply"
	tempTokenCheckPath = "/authrouter/auth/api/temptoken/check"
	jwtCheckPath       = "/authrouter/auth/api/jwToken/check"
	modelConfigPath    = "/codeGenie/modelConfig"
	successRedirect    = "/console/DevEcoCode/loginSuccess"
	failedRedirect     = "/console/DevEcoCode/loginFailed"
	callbackPath       = "/callback"

	browserUA           = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	accessTokenLifetime = 30 * time.Minute
	loginLifetime       = 10 * time.Minute
)

var (
	// authBase is overridable in tests; production always talks to Huawei.
	authBase = AuthBase
	// callbackPorts mirrors the DevEco Code CLI listener order.
	callbackPorts = []int{10101, 34567, 34568, 34569, 34570}
)

// Token is one DevEco Code account grant. RefreshToken is kept for the
// provider row shape; JWTToken is the credential that actually refreshes the
// access token.
type Token struct {
	AccessToken  string
	RefreshToken string
	JWTToken     string
	UserID       string
	UserName     string
	ExpiresAt    int64
}

// JwtPayload carries the account identity embedded in the DevEco JWT.
type JwtPayload struct {
	UserID   string
	UserName string
	Exp      int64
	Iat      int64
}

// CallbackData is the browser approval result delivered to /callback.
type CallbackData struct {
	TempToken string
	SiteID    string
	Quit      string
}

// Login is one in-flight browser authorization attempt. The local listener is
// bound before StartLogin returns, so the browser can redirect immediately.
type Login struct {
	AuthURL string
	Port    int
	secret  string
	server  *http.Server
	events  chan callbackEvent
	once    sync.Once
}

type callbackEvent struct {
	data CallbackData
	err  error
}

type callbackError struct{ msg string }

func (e callbackError) Error() string { return e.msg }

// LoginLifetime is how long the browser approval may take.
func LoginLifetime() time.Duration { return loginLifetime }

// IsProviderName reports whether name is the built-in DevEco Code provider.
func IsProviderName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), Name)
}

// defaultBlacklistedModels mirrors the CLI's fallback task_default_model_map
// blacklist: Qwen2.5-VL-72B is reserved for DevEco's own UI-verification task
// and hidden from the selectable chat catalog.
var defaultBlacklistedModels = map[string]struct{}{
	"qwen2.5-vl-72b": {},
}

// DefaultModels are the selectable free models the DevEco Code plugin ships
// as fallback, after the default blacklist is applied.
func DefaultModels() []string {
	specs := FallbackModelSpecs()
	ids := make([]string, 0, len(specs))
	for _, spec := range specs {
		ids = append(ids, spec.ID)
	}
	return ids
}

// ModelSpecs is the built-in catalog with capability metadata before the
// default blacklist is applied.
func ModelSpecs() []ModelInfo {
	return []ModelInfo{
		{ID: DefaultModel, ContextLength: 202752, MaxOutputTokens: 131072, Reasoning: true, ToolCall: true},
		{ID: "Qwen2.5-VL-72B", ContextLength: 32768, MaxOutputTokens: 8192, SupportsVision: true, ToolCall: true},
	}
}

// FallbackModelSpecs is ModelSpecs minus the default blacklist, matching what
// the CLI exposes when the live modelConfig catalog is unavailable.
func FallbackModelSpecs() []ModelInfo {
	specs := ModelSpecs()
	out := make([]ModelInfo, 0, len(specs))
	for _, spec := range specs {
		if _, hidden := defaultBlacklistedModels[strings.ToLower(spec.ID)]; hidden {
			continue
		}
		out = append(out, spec)
	}
	return out
}

// StartLogin binds a loopback callback listener and builds the approval URL.
// The caller opens Login.AuthURL in the browser and then calls Wait.
func StartLogin() (*Login, error) {
	secret, err := randomHex(16)
	if err != nil {
		return nil, fmt.Errorf("deveco login secret: %w", err)
	}
	var listener net.Listener
	for _, port := range callbackPorts {
		addr := "127.0.0.1:" + strconv.Itoa(port)
		ln, listenErr := net.Listen("tcp", addr)
		if listenErr == nil {
			listener = ln
			break
		}
	}
	if listener == nil {
		return nil, fmt.Errorf("本地登录端口均被占用，请关闭其他 DevEco Code 实例后重试")
	}
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return nil, fmt.Errorf("无法确定本地登录端口")
	}
	activePort := tcpAddr.Port
	login := &Login{
		Port:    activePort,
		secret:  secret,
		AuthURL: buildApprovalURL(authBase, activePort, secret),
		events:  make(chan callbackEvent, 1),
	}
	login.server = &http.Server{Handler: http.HandlerFunc(login.handle)}
	go func() {
		_ = login.server.Serve(listener)
	}()
	return login, nil
}

// Wait blocks for the browser callback or the context ending.
func (l *Login) Wait(ctx context.Context) (CallbackData, error) {
	if l == nil {
		return CallbackData{}, fmt.Errorf("没有正在进行的 DevEco Code 登录")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case ev := <-l.events:
		return ev.data, ev.err
	case <-ctx.Done():
		return CallbackData{}, ctx.Err()
	}
}

// Cancel stops waiting: it unblocks a pending Wait with context.Canceled and
// closes the callback listener.
func (l *Login) Cancel() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.send(callbackEvent{err: context.Canceled})
		if l.server != nil {
			_ = l.server.Close()
		}
	})
}

// Close releases the local callback listener.
func (l *Login) Close() {
	l.Cancel()
}

func buildApprovalURL(base string, port int, secret string) string {
	q := url.Values{}
	q.Set("port", strconv.Itoa(port))
	q.Set("appid", AppID)
	q.Set("code", secret)
	return strings.TrimRight(base, "/") + loginPath + "?" + q.Encode()
}

// IsApprovalURL accepts only DevEco's own Huawei approval page.
func IsApprovalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "cn.devecostudio.huawei.com") {
		return false
	}
	if u.User != nil || u.Fragment != "" || u.Path != loginPath {
		return false
	}
	q := u.Query()
	if q.Get("code") == "" || q.Get("appid") != AppID {
		return false
	}
	port, err := strconv.Atoi(q.Get("port"))
	return err == nil && port > 0 && port <= 65535
}

func (l *Login) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != callbackPath {
		http.NotFound(w, r)
		return
	}
	params := r.URL.Query()
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024))
		if err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		if form, parseErr := url.ParseQuery(string(body)); parseErr == nil && len(form) > 0 {
			params = form
		}
	}
	redirect := func(path string) {
		w.Header().Set("Location", strings.TrimRight(authBase, "/")+path)
		w.WriteHeader(http.StatusFound)
	}
	// Huawei's cancel redirect may omit the shared code, so a valid-looking
	// quit is honoured before the code check; a wrong code is still rejected.
	quit := strings.TrimSpace(params.Get("quit"))
	if quit == "true" || quit == "access_denied" {
		if code := params.Get("code"); code != "" && code != l.secret {
			http.Error(w, "invalid login code", http.StatusForbidden)
			return
		}
		l.send(callbackEvent{err: callbackError{msg: "登录已取消"}})
		redirect(failedRedirect)
		return
	}
	code := params.Get("code")
	if code == "" || code != l.secret {
		// Ignore unrelated probes hitting the loopback port.
		http.Error(w, "invalid login code", http.StatusForbidden)
		return
	}
	tempToken := strings.TrimSpace(params.Get("tempToken"))
	siteID := strings.TrimSpace(params.Get("siteId"))
	if tempToken == "" || siteID == "" {
		l.send(callbackEvent{err: callbackError{msg: "登录回调缺少临时令牌"}})
		redirect(failedRedirect)
		return
	}
	if siteID != "1" {
		l.send(callbackEvent{err: callbackError{msg: "只有华为中国区账号支持 DevEco Code 登录"}})
		redirect(failedRedirect)
		return
	}
	l.send(callbackEvent{data: CallbackData{TempToken: tempToken, SiteID: siteID, Quit: quit}})
	redirect(successRedirect)
}

func (l *Login) send(ev callbackEvent) {
	select {
	case l.events <- ev:
	default:
	}
}

// Exchange trades a callback temporary token for the DevEco account token.
func Exchange(ctx context.Context, tempToken string) (Token, error) {
	jwtToken, err := tempTokenToJWT(ctx, tempToken)
	if err != nil {
		return Token{}, err
	}
	return checkJWT(ctx, jwtToken, false)
}

func tempTokenToJWT(ctx context.Context, tempToken string) (string, error) {
	token := strings.TrimSpace(tempToken)
	if idx := strings.Index(token, "&"); idx >= 0 {
		token = token[:idx]
	}
	if token == "" {
		return "", fmt.Errorf("登录未返回临时令牌")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	q := url.Values{}
	q.Set("tempToken", token)
	q.Set("site", "CN")
	q.Set("version", "1.0.0")
	q.Set("appid", AppID)
	endpoint := strings.TrimRight(authBase, "/") + tempTokenCheckPath + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("构造 DevEco 令牌请求失败: %w", err)
	}
	setAuthRequestHeaders(req.Header)
	// The OAuth shared client carries the MaClaw LLM-scope proxy setting.
	resp, err := oauth.DoNoFollow(req)
	if err != nil {
		return "", fmt.Errorf("DevEco 令牌请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if err != nil {
		return "", fmt.Errorf("读取 DevEco 令牌响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("DevEco 令牌请求失败 (HTTP %d)", resp.StatusCode)
	}
	jwtToken := strings.TrimSpace(string(body))
	if len(strings.Split(jwtToken, ".")) != 3 {
		return "", fmt.Errorf("DevEco 返回的 JWT 格式无效")
	}
	return jwtToken, nil
}

type tokenCheckResponse struct {
	Status   bool `json:"status"`
	UserInfo *struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		NationalCode string `json:"nationalCode"`
		RealName     string `json:"realName"`
	} `json:"userInfo"`
}

func checkJWT(ctx context.Context, jwtToken string, refresh bool) (Token, error) {
	jwtToken = strings.TrimSpace(jwtToken)
	if jwtToken == "" {
		return Token{}, fmt.Errorf("缺少 DevEco 登录凭证，请重新登录")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	payload, parseErr := ParseJWT(jwtToken)
	if parseErr != nil {
		return Token{}, fmt.Errorf("DevEco 登录凭证格式无效，请重新登录")
	}
	if payload.Exp > 0 && time.Now().Unix() >= payload.Exp {
		return Token{}, fmt.Errorf("DevEco 登录已过期，请重新登录")
	}
	endpoint := strings.TrimRight(authBase, "/") + jwtCheckPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Token{}, fmt.Errorf("构造 DevEco 登录校验请求失败: %w", err)
	}
	setAuthRequestHeaders(req.Header)
	req.Header.Set("refresh", strconv.FormatBool(refresh))
	req.Header.Set("jwtToken", jwtToken)
	resp, err := oauth.DoNoFollow(req)
	if err != nil {
		return Token{}, fmt.Errorf("DevEco 登录校验失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return Token{}, fmt.Errorf("读取 DevEco 登录校验响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Token{}, fmt.Errorf("DevEco 登录校验失败 (HTTP %d)", resp.StatusCode)
	}
	var parsed tokenCheckResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Token{}, fmt.Errorf("DevEco 登录校验响应无法解析: %w", err)
	}
	if !parsed.Status || parsed.UserInfo == nil || strings.TrimSpace(parsed.UserInfo.AccessToken) == "" {
		return Token{}, fmt.Errorf("DevEco 登录校验未返回访问令牌")
	}
	access := strings.TrimSpace(parsed.UserInfo.AccessToken)
	refreshToken := strings.TrimSpace(parsed.UserInfo.RefreshToken)
	if refresh {
		// The JWT stays the refresh credential; the server-issued refresh
		// token is informational for this CLI protocol.
		refreshToken = jwtToken
	}
	return Token{
		AccessToken:  access,
		RefreshToken: refreshToken,
		JWTToken:     jwtToken,
		UserID:       payload.UserID,
		UserName:     payload.UserName,
		ExpiresAt:    time.Now().Add(accessTokenLifetime).Unix(),
	}, nil
}

// Refresh mints a fresh access token from the saved JWT credential. The JWT
// itself is never replaced by a refresh, so the caller keeps storing it.
func Refresh(ctx context.Context, jwtToken string) (Token, error) {
	token, err := checkJWT(ctx, jwtToken, true)
	if err != nil {
		return Token{}, err
	}
	token.RefreshToken = strings.TrimSpace(jwtToken)
	return token, nil
}

// ParseJWT decodes the identity claims embedded in a DevEco JWT.
func ParseJWT(token string) (JwtPayload, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[1] == "" {
		return JwtPayload{}, fmt.Errorf("Invalid jwtToken format")
	}
	segment := parts[1]
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		padded := segment + strings.Repeat("=", (4-len(segment)%4)%4)
		raw, err = base64.URLEncoding.DecodeString(padded)
		if err != nil {
			return JwtPayload{}, fmt.Errorf("Invalid jwtToken format")
		}
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return JwtPayload{}, fmt.Errorf("Invalid jwtToken payload")
	}
	return JwtPayload{
		UserID:   firstClaimString(claims, "userId", "user_id", "sub"),
		UserName: firstClaimString(claims, "userName", "user_name", "preferred_username"),
		Exp:      claimInt64(claims["exp"]),
		Iat:      claimInt64(claims["iat"]),
	}, nil
}

func firstClaimString(claims map[string]any, keys ...string) string {
	for _, key := range keys {
		switch v := claims[key].(type) {
		case string:
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		case float64:
			return strconv.FormatInt(int64(v), 10)
		}
	}
	return ""
}

func claimInt64(value any) int64 {
	switch v := value.(type) {
	case float64:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	default:
		return 0
	}
}

func setAuthRequestHeaders(h http.Header) {
	h.Set("User-Agent", browserUA)
	h.Set("accept-language", "zh-CN")
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
