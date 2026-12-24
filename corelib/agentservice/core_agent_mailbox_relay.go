package agentservice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

// mailboxOAuthConnectFailedByProvider remembers, per OAuth provider (e.g.
// "gmail" vs "microsoft"), the last time cloud OAuth refresh hit a connectivity
// timeout. Within mailboxOAuthRelayCooldown, subsequent OAuth lookups for that
// provider with relay fallback enabled skip the doomed 20s timeout and route
// straight to the owner's online GUI, without affecting other reachable providers.
const mailboxOAuthRelayCooldown = 5 * time.Minute

var mailboxOAuthConnectFailedByProvider sync.Map // provider string -> int64 UnixNano

func oauthSecretProvider(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if !strings.HasPrefix(trimmed, "{") || !strings.Contains(trimmed, `"oauth"`) {
		return ""
	}
	var meta struct {
		Kind     string `json:"kind"`
		Provider string `json:"provider"`
	}
	if json.Unmarshal([]byte(trimmed), &meta) != nil || !strings.EqualFold(strings.TrimSpace(meta.Kind), mailbox.AuthOAuth) {
		return ""
	}
	p := strings.ToLower(strings.TrimSpace(meta.Provider))
	if p == "" {
		return "oauth"
	}
	return p
}

func noteMailboxOAuthConnectFailure(provider string, now time.Time) {
	if provider == "" {
		return
	}
	mailboxOAuthConnectFailedByProvider.Store(provider, now.UnixNano())
}

func clearMailboxOAuthConnectFailure(provider string) {
	if provider == "" {
		mailboxOAuthConnectFailedByProvider.Range(func(k, _ any) bool {
			mailboxOAuthConnectFailedByProvider.Delete(k)
			return true
		})
		return
	}
	mailboxOAuthConnectFailedByProvider.Delete(provider)
}

func mailboxOAuthInRelayCooldown(provider string, now time.Time) bool {
	if provider == "" {
		return false
	}
	raw, ok := mailboxOAuthConnectFailedByProvider.Load(provider)
	if !ok {
		return false
	}
	last, _ := raw.(int64)
	if last <= 0 {
		return false
	}
	elapsed := now.Sub(time.Unix(0, last))
	return elapsed >= 0 && elapsed < mailboxOAuthRelayCooldown
}

// mailboxRelayPendingSecret is returned by mailboxFileResolver when cloud
// OAuth token refresh fails with a connectivity error (e.g. oauth2.googleapis.com
// unreachable) and a local-relay fallback is configured. It allows mailbox.Host
// to reach the peer (or build the send confirmation card) without failing
// prematurely; the peer then routes the actual network operation through the
// owner's online MaClaw GUI.
const mailboxRelayPendingSecret = "__maclaw_mailbox_relay_pending__"

// MailboxRelayFunc executes one mailbox peer operation on the owner's online
// MaClaw GUI over local-relay.
type MailboxRelayFunc func(ctx context.Context, principal Principal, instance Instance, req botmailbox.RelayRequest) (botmailbox.RelayResponse, error)

func isMailboxConnectErr(err error) bool {
	if err == nil {
		return false
	}
	var ce *mailbox.ClassError
	if errors.As(err, &ce) && ce != nil {
		return ce.Class == "connect"
	}
	msg := err.Error()
	return strings.Contains(msg, mailbox.MsgConnect) || strings.Contains(msg, mailbox.MsgOAuthConnect)
}

func mailboxRelayResponseError(resp botmailbox.RelayResponse) error {
	msg := strings.TrimSpace(resp.ErrorMessage)
	if msg == "" {
		return nil
	}
	cls := strings.TrimSpace(resp.ErrorClass)
	if cls == "" {
		cls = "connect"
	}
	return &mailbox.ClassError{Class: cls, Message: msg}
}

// relayFallbackMailboxPeer wraps a direct NetDialer with an automatic
// local-relay fallback when the cloud server cannot reach OAuth/IMAP/SMTP.
type relayFallbackMailboxPeer struct {
	direct    *mailbox.NetDialer
	relay     MailboxRelayFunc
	principal Principal
	instance  Instance
}

func (p *relayFallbackMailboxPeer) callRelay(ctx context.Context, account mailbox.Account, req botmailbox.RelayRequest, directErr error) (botmailbox.RelayResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// If the caller explicitly canceled, do not start a fallback relay.
	if errors.Is(ctx.Err(), context.Canceled) {
		if directErr != nil {
			return botmailbox.RelayResponse{}, directErr
		}
		return botmailbox.RelayResponse{}, ctx.Err()
	}
	// Direct dial/OAuth timeouts can consume most of ctx's deadline before
	// fallback starts. Give the relay its own bounded budget while keeping
	// caller values intact.
	budget := 60 * time.Second
	if req.Op == "apply_delete" {
		budget = 2 * time.Minute
	}
	relayCtx := ctx
	var cancel context.CancelFunc
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) < 30*time.Second {
		relayCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), budget)
		defer cancel()
	}
	req.AccountID = account.ID
	req.AccountAddress = account.Address
	resp, err := p.relay(relayCtx, p.principal, p.instance, req)
	if err != nil {
		if directErr != nil {
			return botmailbox.RelayResponse{}, directErr
		}
		return botmailbox.RelayResponse{}, &mailbox.ClassError{Class: "connect", Message: mailbox.MsgOAuthConnect}
	}
	if rErr := mailboxRelayResponseError(resp); rErr != nil {
		return botmailbox.RelayResponse{}, rErr
	}
	return resp, nil
}

func (p *relayFallbackMailboxPeer) List(ctx context.Context, account mailbox.Account, secret, box string, limit int) ([]mailbox.MessageSummary, error) {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		items, err := p.direct.List(ctx, account, secret, box, limit)
		if err == nil || !isMailboxConnectErr(err) {
			return items, err
		}
		directErr = err
	}
	resp, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "list", Box: box, Limit: limit}, directErr)
	if err != nil {
		return nil, err
	}
	return resp.Summaries, nil
}

func (p *relayFallbackMailboxPeer) Read(ctx context.Context, account mailbox.Account, secret, box string, uid uint32, offset int) (mailbox.Body, error) {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		body, err := p.direct.Read(ctx, account, secret, box, uid, offset)
		if err == nil || !isMailboxConnectErr(err) {
			return body, err
		}
		directErr = err
	}
	resp, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "read", Box: box, UID: uid, Offset: offset}, directErr)
	if err != nil {
		return mailbox.Body{}, err
	}
	if resp.Body == nil {
		return mailbox.Body{}, &mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}
	}
	return *resp.Body, nil
}

func (p *relayFallbackMailboxPeer) Search(ctx context.Context, account mailbox.Account, secret, box, query string, limit int) ([]mailbox.MessageSummary, error) {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		items, err := p.direct.Search(ctx, account, secret, box, query, limit)
		if err == nil || !isMailboxConnectErr(err) {
			return items, err
		}
		directErr = err
	}
	resp, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "search", Box: box, Query: query, Limit: limit}, directErr)
	if err != nil {
		return nil, err
	}
	return resp.Summaries, nil
}

func (p *relayFallbackMailboxPeer) Attachment(ctx context.Context, account mailbox.Account, secret, box string, uid uint32, index int) (mailbox.Attachment, error) {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		att, err := p.direct.Attachment(ctx, account, secret, box, uid, index)
		if err == nil || !isMailboxConnectErr(err) {
			return att, err
		}
		directErr = err
	}
	resp, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "attachment", Box: box, UID: uid, Index: index}, directErr)
	if err != nil {
		return mailbox.Attachment{}, err
	}
	if resp.Attachment == nil {
		return mailbox.Attachment{}, &mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}
	}
	return *resp.Attachment, nil
}

func (p *relayFallbackMailboxPeer) Send(ctx context.Context, account mailbox.Account, secret string, msg mailbox.OutboundMessage) error {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		// NetDialer.Send only returns class "connect" before SMTP DATA begins
		// (OAuth refresh or TCP/TLS dial); any failure after DATA is classified
		// "uncertain" and will NOT trigger a duplicate relay send.
		err := p.direct.Send(ctx, account, secret, msg)
		if err == nil || !isMailboxConnectErr(err) {
			return err
		}
		directErr = err
	}
	msgCopy := msg
	_, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "send", Message: &msgCopy}, directErr)
	return err
}

func (p *relayFallbackMailboxPeer) Organize(ctx context.Context, account mailbox.Account, secret string, req mailbox.OrganizeRequest) (int, error) {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		n, err := p.direct.Organize(ctx, account, secret, req)
		if err == nil || !isMailboxConnectErr(err) {
			return n, err
		}
		directErr = err
	}
	reqCopy := req
	resp, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "organize", Organize: &reqCopy}, directErr)
	if err != nil {
		return 0, err
	}
	return resp.Count, nil
}

func (p *relayFallbackMailboxPeer) PreviewDelete(ctx context.Context, account mailbox.Account, secret string, req mailbox.DeleteRequest) (mailbox.DeletePreview, error) {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		prev, err := p.direct.PreviewDelete(ctx, account, secret, req)
		if err == nil || !isMailboxConnectErr(err) {
			return prev, err
		}
		directErr = err
	}
	reqCopy := req
	resp, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "preview_delete", DeleteRequest: &reqCopy}, directErr)
	if err != nil {
		return mailbox.DeletePreview{}, err
	}
	if resp.DeletePreview == nil {
		return mailbox.DeletePreview{}, &mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}
	}
	return *resp.DeletePreview, nil
}

func (p *relayFallbackMailboxPeer) ApplyDelete(ctx context.Context, account mailbox.Account, secret string, plan mailbox.DeletePlan) (mailbox.DeleteResult, error) {
	var directErr error
	if secret != mailboxRelayPendingSecret {
		res, err := p.direct.ApplyDelete(ctx, account, secret, plan)
		if err == nil || !isMailboxConnectErr(err) {
			return res, err
		}
		directErr = err
	}
	planCopy := plan
	resp, err := p.callRelay(ctx, account, botmailbox.RelayRequest{Op: "apply_delete", DeletePlan: &planCopy}, directErr)
	if err != nil {
		return mailbox.DeleteResult{}, err
	}
	if resp.DeleteResult == nil {
		return mailbox.DeleteResult{}, &mailbox.ClassError{Class: "connect", Message: mailbox.MsgConnect}
	}
	return *resp.DeleteResult, nil
}
