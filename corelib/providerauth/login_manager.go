package providerauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/windsurf"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
	"github.com/RapidAI/CodeClaw/corelib/zhipu"
)

const (
	maxLoginSessions = 32
	loginSessionTTL  = 15 * time.Minute
	loginWaitTimeout = 10 * time.Minute
)

var (
	ErrLoginSessionNotFound  = errors.New("login session not found or expired")
	ErrLoginNotReady         = errors.New("login has not completed yet")
	ErrUnsupportedSubmitCode = errors.New("this login flow does not accept manual code submission")
)

// StartLoginRequest starts a server-side OAuth / account login flow.
type StartLoginRequest struct {
	AuthKind     string `json:"auth_kind"`
	Edition      string `json:"edition,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
}

// LoginSessionView is the JSON payload returned to admin frontends while a
// login flow is in progress or ready. It never includes raw tokens.
type LoginSessionView struct {
	SessionID          string   `json:"session_id"`
	AuthKind           string   `json:"auth_kind"`
	Edition            string   `json:"edition,omitempty"`
	Status             string   `json:"status"` // "pending" | "ready" | "error" | "cancelled"
	AuthURL            string   `json:"auth_url,omitempty"`
	VerificationURL    string   `json:"verification_url,omitempty"`
	UserCode           string   `json:"user_code,omitempty"`
	NeedsCallbackPaste bool     `json:"needs_callback_paste,omitempty"`
	Hint               string   `json:"hint,omitempty"`
	BaseURL            string   `json:"base_url,omitempty"`
	Protocol           string   `json:"protocol,omitempty"`
	WireAPI            string   `json:"wire_api,omitempty"`
	DefaultModel       string   `json:"default_model,omitempty"`
	Models             []string `json:"models,omitempty"`
	AccountLabel       string   `json:"account_label,omitempty"`
	ExpiresAt          int64    `json:"expires_at,omitempty"`
	Warning            string   `json:"warning,omitempty"`
	Error              string   `json:"error,omitempty"`
}

// CompletedLogin is returned when the admin saves a provider referencing a
// completed login session.
type CompletedLogin struct {
	Credential   Credential
	BaseURL      string
	Protocol     string
	WireAPI      string
	DefaultModel string
	Models       []string
}

type loginSession struct {
	id                 string
	authKind           string
	edition            string
	status             string
	authURL            string
	verificationURL    string
	userCode           string
	needsCallbackPaste bool
	hint               string
	baseURL            string
	protocol           string
	wireAPI            string
	defaultModel       string
	models             []string
	warning            string
	errMsg             string
	cred               *Credential
	createdAt          time.Time
	updatedAt          time.Time

	cancel   context.CancelFunc
	closeFn  func()
	submitFn func(ctx context.Context, input string) (*Credential, []string, string, error)
}

func (s *loginSession) view() LoginSessionView {
	v := LoginSessionView{
		SessionID:          s.id,
		AuthKind:           s.authKind,
		Edition:            s.edition,
		Status:             s.status,
		AuthURL:            s.authURL,
		VerificationURL:    s.verificationURL,
		UserCode:           s.userCode,
		NeedsCallbackPaste: s.needsCallbackPaste,
		Hint:               s.hint,
		BaseURL:            s.baseURL,
		Protocol:           s.protocol,
		WireAPI:            s.wireAPI,
		DefaultModel:       s.defaultModel,
		Models:             append([]string(nil), s.models...),
		Warning:            s.warning,
		Error:              s.errMsg,
	}
	if s.cred != nil {
		red := s.cred.Redacted()
		v.AccountLabel = red.AccountLabel
		v.ExpiresAt = red.ExpiresAt
	}
	return v
}

// LoginManager coordinates in-memory OAuth / account login sessions for Hub or HubCenter.
type LoginManager struct {
	mu       sync.Mutex
	sessions map[string]*loginSession
}

// NewLoginManager creates a new LoginManager.
func NewLoginManager() *LoginManager {
	return &LoginManager{
		sessions: map[string]*loginSession{},
	}
}

func newSessionID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "ls_" + hex.EncodeToString(b[:])
}

func (m *LoginManager) pruneLocked(now time.Time) {
	for id, s := range m.sessions {
		if now.Sub(s.updatedAt) > loginSessionTTL {
			if s.cancel != nil {
				s.cancel()
			}
			if s.closeFn != nil {
				s.closeFn()
			}
			delete(m.sessions, id)
		}
	}
	for len(m.sessions) >= maxLoginSessions {
		var oldestID string
		var oldestTime time.Time
		for id, s := range m.sessions {
			if oldestID == "" || s.updatedAt.Before(oldestTime) {
				oldestID = id
				oldestTime = s.updatedAt
			}
		}
		if oldestID == "" {
			break
		}
		if old := m.sessions[oldestID]; old != nil {
			if old.cancel != nil {
				old.cancel()
			}
			if old.closeFn != nil {
				old.closeFn()
			}
		}
		delete(m.sessions, oldestID)
	}
}

// Start initiates an OAuth/account-login session for req.AuthKind.
func (m *LoginManager) Start(ctx context.Context, req StartLoginRequest) (LoginSessionView, error) {
	kind := NormalizeAuthKind(req.AuthKind)
	if !IsOAuthKind(kind) {
		return LoginSessionView{}, fmt.Errorf("auth_kind %q does not support OAuth login", req.AuthKind)
	}
	preset, _ := FindPreset("", kind, req.Edition)
	edition := strings.TrimSpace(req.Edition)
	if edition == "" {
		edition = preset.Edition
	}
	baseURL := firstNonEmpty(req.BaseURL, preset.DefaultURL)
	protocol := firstNonEmpty(preset.Protocol, "openai")
	wireAPI := preset.WireAPI
	defaultModel := preset.DefaultModel

	now := time.Now()
	sessCtx, cancel := context.WithTimeout(context.Background(), loginWaitTimeout)
	sess := &loginSession{
		id:           newSessionID(),
		authKind:     kind,
		edition:      edition,
		status:       "pending",
		baseURL:      baseURL,
		protocol:     protocol,
		wireAPI:      wireAPI,
		defaultModel: defaultModel,
		createdAt:    now,
		updatedAt:    now,
		cancel:       cancel,
	}

	var err error
	switch kind {
	case AuthKindOpenAIOAuth:
		err = m.initOpenAIOAuth(sess)
	case AuthKindAnthropicOAuth:
		err = m.initAnthropicOAuth(sess)
	case AuthKindGitHubCopilot:
		err = m.initGitHubCopilot(sessCtx, sess)
	case AuthKindXAIGrok:
		err = m.initXAIGrok(ctx, sessCtx, sess)
	case AuthKindKimiCode:
		err = m.initKimiCode(ctx, sessCtx, sess)
	case AuthKindMiniMaxCode:
		err = m.initMiniMaxCode(ctx, sessCtx, sess)
	case AuthKindWorkBuddy:
		err = m.initWorkBuddy(ctx, sessCtx, sess)
	case AuthKindQoder:
		err = m.initQoder(sessCtx, sess)
	case AuthKindTrae:
		err = m.initTrae(sessCtx, sess)
	case AuthKindLobsterAI:
		err = m.initLobsterAI(sessCtx, sess)
	case AuthKindDevEcoCode:
		err = m.initDevEcoCode(sessCtx, sess)
	case AuthKindGeminiUltra:
		err = m.initGeminiUltra(sessCtx, sess, req.ClientID, req.ClientSecret)
	case AuthKindDevin:
		err = m.initDevin(sessCtx, sess)
	case AuthKindZhipu:
		err = m.initZhipu(ctx, sessCtx, sess)
	default:
		cancel()
		return LoginSessionView{}, fmt.Errorf("unsupported OAuth login kind %q", kind)
	}
	if err != nil {
		cancel()
		if sess.closeFn != nil {
			sess.closeFn()
		}
		return LoginSessionView{}, err
	}

	m.mu.Lock()
	m.pruneLocked(now)
	m.sessions[sess.id] = sess
	view := sess.view()
	m.mu.Unlock()
	return view, nil
}

// Status returns the current view of a login session.
func (m *LoginManager) Status(sessionID string) (LoginSessionView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	if !ok {
		return LoginSessionView{}, ErrLoginSessionNotFound
	}
	return sess.view(), nil
}

// SubmitCode submits a copy-pasted authorization code or localhost callback URL
// for interactive / remote-server OAuth flows.
func (m *LoginManager) SubmitCode(ctx context.Context, sessionID, rawInput string) (LoginSessionView, error) {
	rawInput = strings.TrimSpace(rawInput)
	if rawInput == "" {
		return LoginSessionView{}, fmt.Errorf("authorization code or callback URL is required")
	}
	m.mu.Lock()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	if !ok {
		m.mu.Unlock()
		return LoginSessionView{}, ErrLoginSessionNotFound
	}
	submitFn := sess.submitFn
	m.mu.Unlock()
	if submitFn == nil {
		return LoginSessionView{}, ErrUnsupportedSubmitCode
	}
	cred, models, warning, err := submitFn(ctx, rawInput)
	if err != nil {
		return LoginSessionView{}, err
	}
	m.completeSession(sess, cred, models, warning)
	m.mu.Lock()
	defer m.mu.Unlock()
	return sess.view(), nil
}

// Cancel aborts and removes a login session.
func (m *LoginManager) Cancel(sessionID string) {
	m.mu.Lock()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	if ok {
		sess.status = "cancelled"
		sess.updatedAt = time.Now()
		delete(m.sessions, sess.id)
	}
	m.mu.Unlock()
	if ok {
		if sess.cancel != nil {
			sess.cancel()
		}
		if sess.closeFn != nil {
			sess.closeFn()
		}
	}
}

// PeekCredential returns the completed credential without removing the session.
func (m *LoginManager) PeekCredential(sessionID string) (CompletedLogin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	if !ok {
		return CompletedLogin{}, ErrLoginSessionNotFound
	}
	if sess.status != "ready" || sess.cred == nil {
		if sess.errMsg != "" {
			return CompletedLogin{}, errors.New(sess.errMsg)
		}
		return CompletedLogin{}, ErrLoginNotReady
	}
	return CompletedLogin{
		Credential:   *sess.cred.Clone(),
		BaseURL:      sess.baseURL,
		Protocol:     sess.protocol,
		WireAPI:      sess.wireAPI,
		DefaultModel: sess.defaultModel,
		Models:       append([]string(nil), sess.models...),
	}, nil
}

// Forget removes a login session after its credential has been persisted.
func (m *LoginManager) Forget(sessionID string) {
	m.Cancel(sessionID)
}

func (m *LoginManager) completeSession(sess *loginSession, cred *Credential, models []string, warning string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess.status == "cancelled" || sess.status == "ready" {
		return
	}
	sess.cred = cred
	sess.models = models
	if sess.defaultModel == "" && len(models) > 0 {
		sess.defaultModel = models[0]
	}
	sess.warning = warning
	sess.errMsg = ""
	sess.status = "ready"
	sess.updatedAt = time.Now()
	if sess.cancel != nil {
		sess.cancel()
	}
	if sess.closeFn != nil {
		sess.closeFn()
	}
}

func (m *LoginManager) failSession(sess *loginSession, err error) {
	if err == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess.status == "cancelled" || sess.status == "ready" {
		return
	}
	sess.status = "error"
	sess.errMsg = err.Error()
	sess.updatedAt = time.Now()
}

// --- Per-vendor initializers ---

func (m *LoginManager) initOpenAIOAuth(sess *loginSession) error {
	cfg := oauth.DefaultConfig()
	params, err := oauth.PrepareHeadlessOAuth(cfg)
	if err != nil {
		return err
	}
	sess.authURL = params.AuthURL
	sess.needsCallbackPaste = true
	sess.hint = "在浏览器完成登录后，将跳转后的完整地址栏 URL（包含 ?code=...）粘贴到下方完成授权。"
	sess.submitFn = func(_ context.Context, raw string) (*Credential, []string, string, error) {
		res, err := oauth.CompleteHeadlessOAuth(cfg, params, raw)
		if err != nil {
			return nil, nil, "", err
		}
		cred := &Credential{AuthKind: AuthKindOpenAIOAuth}
		applyOAuthTokenResult(cred, res)
		return cred, nil, "", nil
	}
	return nil
}

func (m *LoginManager) initAnthropicOAuth(sess *loginSession) error {
	params, err := oauth.PrepareAnthropicOAuth()
	if err != nil {
		return err
	}
	sess.authURL = params.AuthURL
	sess.needsCallbackPaste = true
	sess.hint = "在浏览器完成 Claude 授权后，复制页面显示的授权码并粘贴到下方。"
	sess.submitFn = func(_ context.Context, raw string) (*Credential, []string, string, error) {
		code := strings.TrimSpace(raw)
		if idx := strings.Index(code, "#"); idx > 0 {
			code = code[:idx]
		}
		res, err := oauth.CompleteAnthropicOAuth(params, code)
		if err != nil {
			return nil, nil, "", err
		}
		cred := &Credential{AuthKind: AuthKindAnthropicOAuth}
		applyOAuthTokenResult(cred, res)
		return cred, nil, "", nil
	}
	return nil
}

func (m *LoginManager) initGitHubCopilot(sessCtx context.Context, sess *loginSession) error {
	dc, resultCh, err := oauth.GitHubCopilotLogin(sessCtx)
	if err != nil || dc == nil {
		if err == nil {
			err = fmt.Errorf("failed to start GitHub Copilot device flow")
		}
		return err
	}
	sess.authURL = dc.VerificationURI
	sess.verificationURL = dc.VerificationURI
	sess.userCode = dc.UserCode
	sess.hint = fmt.Sprintf("打开验证页面并输入设备码 %s，授权后将自动完成。", dc.UserCode)
	go func() {
		select {
		case <-sessCtx.Done():
			m.failSession(sess, sessCtx.Err())
			return
		case res := <-resultCh:
			if res.Error != nil {
				m.failSession(sess, res.Error)
				return
			}
			githubToken := ""
			if res.Token != nil {
				githubToken = strings.TrimSpace(res.Token.AccessToken)
			}
			copilotToken := strings.TrimSpace(res.CopilotToken)
			if copilotToken == "" {
				copilotToken = githubToken
			}
			cred := &Credential{
				AuthKind:       AuthKindGitHubCopilot,
				AccessToken:    githubToken,
				RefreshToken:   githubToken,
				RawAccessToken: copilotToken,
				ExpiresAt:      res.CopilotExpiresAt,
			}
			m.completeSession(sess, cred, nil, "")
		}
	}()
	return nil
}

func (m *LoginManager) initXAIGrok(reqCtx, sessCtx context.Context, sess *loginSession) error {
	dev, err := oauth.StartXAIDeviceFlowCtx(reqCtx)
	if err != nil {
		return err
	}
	sess.authURL = dev.AuthURL
	sess.verificationURL = dev.VerificationURI
	sess.userCode = dev.UserCode
	sess.hint = "在浏览器打开授权链接确认登录，完成后将自动生效。"
	go func() {
		res, pollErr := dev.Poll(sessCtx)
		if pollErr != nil {
			m.failSession(sess, pollErr)
			return
		}
		cred := &Credential{AuthKind: AuthKindXAIGrok}
		applyOAuthTokenResult(cred, res)
		m.completeSession(sess, cred, nil, "")
	}()
	return nil
}

func (m *LoginManager) initKimiCode(reqCtx, sessCtx context.Context, sess *loginSession) error {
	da, err := kimicode.RequestDeviceAuthorization(reqCtx)
	if err != nil {
		return err
	}
	sess.authURL = firstNonEmpty(da.VerificationURIComplete, da.VerificationURI)
	sess.verificationURL = da.VerificationURI
	sess.userCode = da.UserCode
	sess.hint = "在浏览器完成 Kimi Code 授权，完成后将自动获取凭据。"
	go func() {
		tok, pollErr := kimicode.PollUntilAuthorized(sessCtx, da.DeviceCode, da.Interval)
		if pollErr != nil {
			m.failSession(sess, pollErr)
			return
		}
		exp := int64(0)
		if tok.ExpiresIn > 0 {
			exp = time.Now().Unix() + int64(tok.ExpiresIn)
		}
		cred := &Credential{
			AuthKind:       AuthKindKimiCode,
			AccessToken:    strings.TrimSpace(tok.AccessToken),
			RawAccessToken: strings.TrimSpace(tok.AccessToken),
			RefreshToken:   strings.TrimSpace(tok.RefreshToken),
			ExpiresAt:      exp,
		}
		m.completeSession(sess, cred, []string{"kimi-for-coding"}, "")
	}()
	return nil
}

func (m *LoginManager) initMiniMaxCode(reqCtx, sessCtx context.Context, sess *loginSession) error {
	profile := minimaxProfileForEdition(sess.edition, sess.baseURL)
	editionID := "cn"
	if profile.StoreID == minimaxcode.StoreIDGlobal {
		editionID = "global"
	}
	sess.edition = editionID
	sess.baseURL = profile.APIBase
	da, err := minimaxcode.RequestDeviceAuthorization(reqCtx, profile)
	if err != nil {
		return err
	}
	sess.authURL = firstNonEmpty(da.VerificationURIComplete, da.VerificationURI)
	sess.verificationURL = da.VerificationURI
	sess.userCode = da.UserCode
	sess.hint = "在浏览器完成 MiniMax Code 授权，完成后将自动获取凭据与模型列表。"
	go func() {
		tok, pollErr := minimaxcode.PollUntilAuthorized(sessCtx, profile, da)
		if pollErr != nil {
			m.failSession(sess, pollErr)
			return
		}
		exp := int64(0)
		if tok.ExpiresIn > 0 {
			exp = time.Now().Unix() + int64(tok.ExpiresIn)
		}
		cred := &Credential{
			AuthKind:       AuthKindMiniMaxCode,
			Edition:        editionID,
			AccessToken:    strings.TrimSpace(tok.AccessToken),
			RawAccessToken: strings.TrimSpace(tok.AccessToken),
			RefreshToken:   strings.TrimSpace(tok.RefreshToken),
			ExpiresAt:      exp,
		}
		var models []string
		var warn string
		if list, err := minimaxcode.ListModels(sessCtx, profile.APIBase, cred.AccessToken, nil); err == nil {
			for _, item := range list {
				if id := strings.TrimSpace(item.ID); id != "" {
					models = append(models, id)
				}
			}
		} else {
			warn = err.Error()
		}
		m.completeSession(sess, cred, models, warn)
	}()
	return nil
}

func (m *LoginManager) initWorkBuddy(reqCtx, sessCtx context.Context, sess *loginSession) error {
	profile := workbuddyProfileForEdition(sess.edition, sess.baseURL)
	sess.edition = profile.ID
	sess.baseURL = profile.ChatURL
	sess.defaultModel = profile.DefaultModel
	wb, err := workbuddy.BeginLogin(reqCtx, profile, nil)
	if err != nil {
		return err
	}
	sess.authURL = wb.AuthURL()
	sess.closeFn = wb.Close
	sess.hint = "在浏览器完成 WorkBuddy 登录，成功后将自动同步账号与模型列表。"
	go func() {
		defer wb.Close()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-sessCtx.Done():
				m.failSession(sess, sessCtx.Err())
				return
			case <-ticker.C:
				acc, pending, pollErr := wb.Poll(sessCtx)
				if pollErr != nil {
					m.failSession(sess, pollErr)
					return
				}
				if acc == nil {
					if !pending {
						m.failSession(sess, fmt.Errorf("WorkBuddy login did not finish"))
						return
					}
					continue
				}
				cred := &Credential{
					AuthKind:       AuthKindWorkBuddy,
					Edition:        profile.ID,
					AccessToken:    strings.TrimSpace(acc.AccessToken),
					RawAccessToken: strings.TrimSpace(acc.AccessToken),
					RefreshToken:   strings.TrimSpace(acc.RefreshToken),
					ExpiresAt:      acc.ExpiresAt,
					UserID:         strings.TrimSpace(acc.UserID),
					EnterpriseID:   strings.TrimSpace(acc.EnterpriseID),
					Domain:         strings.TrimSpace(acc.Domain),
				}
				var models []string
				var warn string
				if list, err := workbuddy.FetchModels(sessCtx, profile, *acc, nil); err == nil {
					for _, item := range list {
						if id := strings.TrimSpace(item.ID); id != "" {
							models = append(models, id)
						}
					}
				} else {
					warn = err.Error()
				}
				if len(models) == 0 {
					for _, item := range workbuddy.Allowlist(profile.ID) {
						if id := strings.TrimSpace(item.ID); id != "" {
							models = append(models, id)
						}
					}
				}
				m.completeSession(sess, cred, models, warn)
				return
			}
		}
	}()
	return nil
}

func (m *LoginManager) initQoder(sessCtx context.Context, sess *loginSession) error {
	profile := qoderProfileForEdition(sess.edition, sess.baseURL)
	sess.edition = profile.ID
	sess.baseURL = profile.ChatURL
	machineID := qoder.MachineID()
	dl, err := qoder.StartLogin(machineID)
	if err != nil {
		return err
	}
	sess.authURL = dl.AuthURL(profile)
	sess.hint = "在浏览器完成 Qoder 授权，成功后将自动获取凭据。"
	go func() {
		tok, pollErr := qoder.PollUntilAuthorized(sessCtx, profile, dl)
		if pollErr != nil {
			m.failSession(sess, pollErr)
			return
		}
		cred := &Credential{
			AuthKind:       AuthKindQoder,
			Edition:        profile.ID,
			AccessToken:    strings.TrimSpace(tok.AccessToken),
			RawAccessToken: strings.TrimSpace(tok.AccessToken),
			RefreshToken:   strings.TrimSpace(tok.RefreshToken),
			ExpiresAt:      tok.ExpiresAt,
			UserID:         strings.TrimSpace(tok.UserID),
			MachineID:      machineID,
		}
		var models []string
		var warn string
		if list, _, err := qoder.ListModels(sessCtx, profile, cred.UserID, cred.AccessToken); err == nil {
			for _, item := range list {
				if id := strings.TrimSpace(item.Key); id != "" {
					models = append(models, id)
				}
			}
		} else {
			warn = err.Error()
		}
		m.completeSession(sess, cred, models, warn)
	}()
	return nil
}

func (m *LoginManager) initTrae(sessCtx context.Context, sess *loginSession) error {
	profile := traeProfileForEdition(sess.edition, sess.baseURL)
	sess.edition = profile.ID
	sess.baseURL = profile.ChatHost
	sess.defaultModel = profile.DefaultModel
	ls, authURL, err := trae.StartLogin(profile, 0)
	if err != nil {
		return err
	}
	sess.authURL = authURL
	sess.needsCallbackPaste = true
	sess.hint = "本机部署时登录成功后会自动回调；远程部署时可将浏览器跳转后的回调 URL 粘贴到下方。"
	resolveAndFinish := func(ctx context.Context, cb *trae.CallbackInfo) (*Credential, []string, string, error) {
		tok, err := ls.Resolve(ctx, profile, cb)
		if err != nil {
			return nil, nil, "", err
		}
		cred := &Credential{
			AuthKind:       AuthKindTrae,
			Edition:        profile.ID,
			AccessToken:    strings.TrimSpace(tok.AccessToken),
			RawAccessToken: strings.TrimSpace(tok.AccessToken),
			RefreshToken:   strings.TrimSpace(tok.RefreshToken),
			ExpiresAt:      tok.ExpiresAt,
			UserID:         strings.TrimSpace(tok.UserID),
			DisplayName:    strings.TrimSpace(tok.DisplayName),
			EnterpriseID:   strings.TrimSpace(tok.EnterpriseID),
			MachineID:      strings.TrimSpace(tok.MachineID),
			DeviceID:       strings.TrimSpace(tok.DeviceID),
		}
		var models []string
		var warn string
		if list, _, err := trae.ListModels(ctx, profile, cred.AccessToken, cred.MachineID, cred.DeviceID); err == nil {
			for _, item := range list {
				if id := strings.TrimSpace(item.ID); id != "" {
					models = append(models, id)
				}
			}
		} else {
			warn = err.Error()
		}
		return cred, models, warn, nil
	}
	sess.submitFn = func(ctx context.Context, raw string) (*Credential, []string, string, error) {
		cb, err := parseTraeCallbackURL(raw)
		if err != nil {
			return nil, nil, "", err
		}
		return resolveAndFinish(ctx, cb)
	}
	go func() {
		cb, waitErr := ls.Wait(sessCtx)
		if waitErr != nil {
			m.failSession(sess, waitErr)
			return
		}
		cred, models, warn, resErr := resolveAndFinish(sessCtx, cb)
		if resErr != nil {
			m.failSession(sess, resErr)
			return
		}
		m.completeSession(sess, cred, models, warn)
	}()
	return nil
}

func parseTraeCallbackURL(raw string) (*trae.CallbackInfo, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid callback URL: %w", err)
	}
	q := u.Query()
	authCode := firstNonEmpty(q.Get("AuthCode"), q.Get("auth_code"), q.Get("code"))
	jwtToken := firstNonEmpty(q.Get("UserJwtToken"), q.Get("Token"), q.Get("token"))
	if authCode == "" && jwtToken == "" {
		return nil, fmt.Errorf("callback URL missing AuthCode or Token parameter")
	}
	return &trae.CallbackInfo{
		AuthCode:     authCode,
		RefreshToken: firstNonEmpty(q.Get("RefreshToken"), q.Get("refresh_token")),
		UserJwtToken: jwtToken,
		Host:         firstNonEmpty(q.Get("Host"), q.Get("host")),
		UserRegion:   firstNonEmpty(q.Get("UserRegion"), q.Get("user_region")),
		UserID:       firstNonEmpty(q.Get("UserID"), q.Get("user_id")),
		EnterpriseID: firstNonEmpty(q.Get("EnterpriseID"), q.Get("enterprise_id")),
		DisplayName:  firstNonEmpty(q.Get("DisplayName"), q.Get("display_name")),
	}, nil
}

func (m *LoginManager) initLobsterAI(sessCtx context.Context, sess *loginSession) error {
	ls, err := lobsterai.StartLogin(0)
	if err != nil {
		return err
	}
	sess.authURL = ls.LoginURL
	sess.needsCallbackPaste = true
	sess.hint = "本机部署时登录成功后会自动回调；远程部署时可将浏览器跳转后的回调 URL 或 code 粘贴到下方。"
	resolveCode := func(ctx context.Context, code string) (*Credential, []string, string, error) {
		tok, err := ls.Resolve(ctx, code)
		if err != nil {
			return nil, nil, "", err
		}
		cred := &Credential{
			AuthKind:       AuthKindLobsterAI,
			AccessToken:    strings.TrimSpace(tok.AccessToken),
			RawAccessToken: strings.TrimSpace(tok.AccessToken),
			RefreshToken:   strings.TrimSpace(tok.RefreshToken),
			ExpiresAt:      tok.ExpiresAt,
			UserID:         strings.TrimSpace(tok.UserID),
			DisplayName:    strings.TrimSpace(tok.Nickname),
			SessionUUID:    strings.TrimSpace(tok.UUID),
			FirstKeyfrom:   strings.TrimSpace(tok.FirstKeyfrom),
		}
		var models []string
		var warn string
		if list, err := lobsterai.ListModels(ctx, cred.AccessToken); err == nil {
			for _, item := range list {
				if id := strings.TrimSpace(item.ID); id != "" {
					models = append(models, id)
				}
			}
		} else {
			warn = err.Error()
		}
		return cred, models, warn, nil
	}
	sess.submitFn = func(ctx context.Context, raw string) (*Credential, []string, string, error) {
		code := extractQueryOrRaw(raw, "code")
		if code == "" {
			return nil, nil, "", fmt.Errorf("missing code in pasted input")
		}
		return resolveCode(ctx, code)
	}
	go func() {
		code, waitErr := ls.Wait(sessCtx)
		if waitErr != nil {
			m.failSession(sess, waitErr)
			return
		}
		cred, models, warn, resErr := resolveCode(sessCtx, code)
		if resErr != nil {
			m.failSession(sess, resErr)
			return
		}
		m.completeSession(sess, cred, models, warn)
	}()
	return nil
}

func (m *LoginManager) initDevEcoCode(sessCtx context.Context, sess *loginSession) error {
	login, err := devecocode.StartLogin()
	if err != nil {
		return err
	}
	sess.authURL = login.AuthURL
	sess.closeFn = login.Cancel
	sess.needsCallbackPaste = true
	sess.hint = "本机部署时登录成功后会自动回调；远程部署时可将回调 URL 或 tempToken 粘贴到下方。"
	exchangeTemp := func(ctx context.Context, tempToken string) (*Credential, []string, string, error) {
		tok, err := devecocode.Exchange(ctx, tempToken)
		if err != nil {
			return nil, nil, "", err
		}
		cred := &Credential{
			AuthKind:       AuthKindDevEcoCode,
			AccessToken:    strings.TrimSpace(tok.AccessToken),
			RawAccessToken: strings.TrimSpace(tok.AccessToken),
			RefreshToken:   firstNonEmpty(tok.RefreshToken, tok.JWTToken),
			ExpiresAt:      tok.ExpiresAt,
			UserID:         strings.TrimSpace(tok.UserID),
			DisplayName:    strings.TrimSpace(tok.UserName),
		}
		var models []string
		var warn string
		if list, err := devecocode.ListModels(ctx, cred.AccessToken); err == nil {
			for _, item := range list {
				if id := strings.TrimSpace(item.ID); id != "" {
					models = append(models, id)
				}
			}
		} else {
			warn = err.Error()
		}
		return cred, models, warn, nil
	}
	sess.submitFn = func(ctx context.Context, raw string) (*Credential, []string, string, error) {
		tok := extractQueryOrRaw(raw, "tempToken")
		if tok == "" {
			tok = extractQueryOrRaw(raw, "token")
		}
		if tok == "" {
			return nil, nil, "", fmt.Errorf("missing tempToken in pasted input")
		}
		return exchangeTemp(ctx, tok)
	}
	go func() {
		defer login.Cancel()
		cb, waitErr := login.Wait(sessCtx)
		if waitErr != nil {
			m.failSession(sess, waitErr)
			return
		}
		cred, models, warn, exErr := exchangeTemp(sessCtx, cb.TempToken)
		if exErr != nil {
			m.failSession(sess, exErr)
			return
		}
		m.completeSession(sess, cred, models, warn)
	}()
	return nil
}

func (m *LoginManager) initGeminiUltra(sessCtx context.Context, sess *loginSession, clientID, clientSecret string) error {
	login, err := googleaiultra.StartLogin(clientID, clientSecret)
	if err != nil {
		return err
	}
	sess.authURL = login.AuthURL
	sess.closeFn = login.Cancel
	sess.needsCallbackPaste = true
	sess.hint = "本机部署时登录成功后会自动回调；远程部署时可将浏览器跳转后的回调 URL 粘贴到下方。"
	finishExchange := func(ctx context.Context, cb googleaiultra.CallbackData) (*Credential, []string, string, error) {
		res, err := googleaiultra.Exchange(ctx, login, cb)
		if err != nil {
			return nil, nil, "", err
		}
		exp := int64(0)
		if res.ExpiresIn > 0 {
			exp = time.Now().Unix() + int64(res.ExpiresIn)
		}
		cred := &Credential{
			AuthKind:       AuthKindGeminiUltra,
			AccessToken:    strings.TrimSpace(res.AccessToken),
			RawAccessToken: strings.TrimSpace(res.AccessToken),
			RefreshToken:   strings.TrimSpace(res.RefreshToken),
			ExpiresAt:      exp,
			DPoPPrivateKey: firstNonEmpty(res.DPoPKeyPEM, login.DPoPKeyPEM),
			DPoPNonce:      strings.TrimSpace(res.DPoPNonce),
			ClientID:       firstNonEmpty(res.ClientID, login.ClientID),
			ClientSecret:   firstNonEmpty(res.ClientSecret, login.ClientSecret),
		}
		return cred, googleaiultra.DefaultModels(), "", nil
	}
	sess.submitFn = func(ctx context.Context, raw string) (*Credential, []string, string, error) {
		code := extractQueryOrRaw(raw, "code")
		if code == "" {
			return nil, nil, "", fmt.Errorf("missing code in pasted callback URL")
		}
		return finishExchange(ctx, googleaiultra.CallbackData{
			Code:        code,
			RedirectURI: login.RedirectURI,
		})
	}
	go func() {
		defer login.Cancel()
		cb, waitErr := login.Wait(sessCtx)
		if waitErr != nil {
			m.failSession(sess, waitErr)
			return
		}
		cred, models, warn, exErr := finishExchange(sessCtx, cb)
		if exErr != nil {
			m.failSession(sess, exErr)
			return
		}
		m.completeSession(sess, cred, models, warn)
	}()
	return nil
}

func (m *LoginManager) initDevin(sessCtx context.Context, sess *loginSession) error {
	ln, err := windsurf.StartLogin()
	if err != nil {
		return err
	}
	sess.authURL = ln.AuthURL()
	sess.closeFn = ln.Close
	sess.needsCallbackPaste = true
	sess.hint = "本机部署时登录成功后会自动回调；远程部署时可将浏览器跳转后的回调 URL 或 token 粘贴到下方。"
	resolveDevin := func(ctx context.Context, raw string) (*Credential, []string, string, error) {
		tok, err := windsurf.TokenFromPaste(raw)
		if err != nil {
			tok = strings.TrimSpace(raw)
		}
		s, err := windsurf.ResolveToken(ctx, tok)
		if err != nil {
			return nil, nil, "", err
		}
		apiServer := firstNonEmpty(s.APIServerURL, windsurf.DefaultAPIServer)
		sess.baseURL = apiServer
		cred := &Credential{
			AuthKind:       AuthKindDevin,
			AccessToken:    strings.TrimSpace(s.APIKey),
			RawAccessToken: strings.TrimSpace(s.APIKey),
			DisplayName:    strings.TrimSpace(s.Name),
		}
		var models []string
		var warn string
		if list, err := windsurf.ListModels(ctx, apiServer, cred.AccessToken); err == nil {
			for _, item := range list {
				if id := strings.TrimSpace(item.ID); id != "" {
					models = append(models, id)
				}
			}
		} else {
			warn = err.Error()
		}
		return cred, models, warn, nil
	}
	sess.submitFn = resolveDevin
	go func() {
		defer ln.Close()
		token, waitErr := ln.Wait(sessCtx)
		if waitErr != nil {
			m.failSession(sess, waitErr)
			return
		}
		cred, models, warn, resErr := resolveDevin(sessCtx, token)
		if resErr != nil {
			m.failSession(sess, resErr)
			return
		}
		m.completeSession(sess, cred, models, warn)
	}()
	return nil
}

func (m *LoginManager) initZhipu(reqCtx, sessCtx context.Context, sess *loginSession) error {
	login, err := zhipu.StartLogin(reqCtx)
	if err != nil {
		return err
	}
	sess.authURL = login.AuthURL()
	sess.hint = "在浏览器完成智谱登录授权后，将自动签发智谱编程 API Key。"
	go func() {
		tok, pollErr := zhipu.PollUntilReady(sessCtx, login)
		if pollErr != nil {
			m.failSession(sess, pollErr)
			return
		}
		cred := &Credential{
			AuthKind:       AuthKindZhipu,
			AccessToken:    strings.TrimSpace(tok.AccessToken),
			RawAccessToken: strings.TrimSpace(tok.AccessToken),
			UserID:         strings.TrimSpace(tok.UserID),
			DisplayName:    strings.TrimSpace(tok.UserName),
			Email:          strings.TrimSpace(tok.Email),
		}
		m.completeSession(sess, cred, []string{sess.defaultModel}, "")
	}()
	return nil
}

func extractQueryOrRaw(raw, key string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && (u.Scheme != "" || strings.Contains(raw, "?")) {
		if v := strings.TrimSpace(u.Query().Get(key)); v != "" {
			return v
		}
	}
	if !strings.Contains(raw, " ") && !strings.Contains(raw, "://") {
		return raw
	}
	return ""
}
