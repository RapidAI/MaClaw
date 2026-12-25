package agentservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

// mailboxStepJournal adapts the service step table to one mailbox send.
// The draft id is the idempotency key. Finish records the send; it does not
// send again.
type mailboxStepJournal struct {
	steps DesktopStepper
	runID string
}

func (j mailboxStepJournal) Finished(key string) (string, bool, error) {
	if j.steps == nil {
		return "", false, nil
	}
	return j.steps.FinishedDesktopStep(key)
}

func (j mailboxStepJournal) Finish(key, tool, result string) error {
	if j.steps == nil || strings.TrimSpace(key) == "" {
		return nil
	}
	runID := strings.TrimSpace(j.runID)
	if runID == "" {
		runID = strings.TrimSpace(key)
	}
	_, _, err := j.steps.RunDesktopStep(desktopbot.Step{
		RunID: runID,
		Tool:  tool,
		Key:   key,
	}, "", func() (string, error) {
		return result, nil
	})
	return err
}

func mailboxToolContext(c *coreAgentCallbacks) context.Context {
	if c == nil || c.ctx == nil {
		return context.Background()
	}
	return c.ctx
}

func (e *CoreAgentExecutor) mailboxDraftStore() *mailbox.DraftStore {
	if e == nil {
		return mailbox.NewDraftStore()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mailboxDrafts == nil {
		e.mailboxDrafts = mailbox.NewDraftStore()
	}
	return e.mailboxDrafts
}

func (e *CoreAgentExecutor) mailboxSecrets(principal Principal) mailbox.SecretResolver {
	if e != nil && e.MailboxSecretResolver != nil {
		return e.MailboxSecretResolver
	}
	dir := ""
	allowRelay := false
	if e != nil {
		dir = e.MailboxSecretDir
		allowRelay = e.MailboxRelayFallback != nil
	}
	return mailboxFileResolver(dir, principal.TenantID, principal.UserID, allowRelay)
}

func (e *CoreAgentExecutor) liveMailboxConfig(principal Principal, fallbackAccounts []mailbox.Account, fallbackSignatures []mailbox.Signature) ([]mailbox.Account, []mailbox.Signature) {
	if e != nil {
		if svc := e.getService(); svc != nil {
			if current, err := svc.getOrLoadRawUserConfig(principal.TenantID, principal.UserID); err == nil {
				return current.AppConfig.MailboxAccounts, current.AppConfig.MailboxSignatures
			}
		}
	}
	return fallbackAccounts, fallbackSignatures
}

func (e *CoreAgentExecutor) mailboxHost(ctx context.Context, req ExecuteRequest, budget *mailbox.TurnBudget) *mailbox.Host {
	if ctx == nil {
		ctx = context.Background()
	}
	_ = ctx
	reader, sender := mailboxPeersFor(e, req.Principal, req.Instance)
	attachMailboxRefresh(e, req.Principal, reader)
	principal := memoryOwnerIDForPrincipal(req.Principal)
	session := strings.TrimSpace(req.Session.ID)
	accounts, signatures := e.liveMailboxConfig(req.Principal, req.Config.MailboxAccounts, req.Config.MailboxSignatures)
	return &mailbox.Host{
		Accounts:   accounts,
		Signatures: signatures,
		Secrets:    e.mailboxSecrets(req.Principal),
		Reader:     reader,
		Sender:     sender,
		Deleter:    mailbox.DeleterFromReader(reader),
		WorkingDir: strings.TrimSpace(req.Instance.Workspace),
		Budget:     budget,
		Drafts:     e.mailboxDraftStore(),
		Principal:  principal,
		Session:    session,
		OnUncertain: func(draft mailbox.Draft) {
			e.noteMailboxReview(principal, session, draft)
		},
	}
}

func mailboxPeersFor(e *CoreAgentExecutor, principal Principal, instance Instance) (mailbox.MailReader, mailbox.MailSender) {
	var reader mailbox.MailReader
	var sender mailbox.MailSender
	if e != nil {
		reader = e.MailboxToolReader
		sender = e.MailboxToolSender
	}
	// A test that injects either peer must not dial the other side. Production
	// leaves both nil and uses one network dialer for IMAP and SMTP.
	if reader == nil && sender == nil {
		dialer := mailbox.NewNetDialer()
		if e != nil && e.MailboxRelayFallback != nil {
			peer := &relayFallbackMailboxPeer{
				direct:    dialer,
				relay:     e.MailboxRelayFallback,
				principal: principal,
				instance:  instance,
			}
			return peer, peer
		}
		return dialer, dialer
	}
	return reader, sender
}

// attachMailboxRefresh refreshes a rejected Gmail or Hotmail token on the
// access that failed. A login saved since the token was read is used instead,
// because refreshing the rejected token would revoke that login.
func attachMailboxRefresh(e *CoreAgentExecutor, principal Principal, reader mailbox.MailReader) {
	var dialer *mailbox.NetDialer
	switch r := reader.(type) {
	case *mailbox.NetDialer:
		dialer = r
	case *relayFallbackMailboxPeer:
		dialer = r.direct
	}
	if dialer == nil || e == nil {
		return
	}
	dialer.ReplaceSecret = func(ctx context.Context, account mailbox.Account, rejected string) (string, error) {
		return e.replaceRejectedMailboxOAuth(ctx, principal, account, rejected)
	}
}

func (e *CoreAgentExecutor) replaceRejectedMailboxOAuth(ctx context.Context, principal Principal, account mailbox.Account, rejected string) (string, error) {
	if e == nil {
		return "", errors.New(mailbox.MsgOAuthReauth)
	}
	return mailbox.AdoptRejectedOAuth(ctx, rejected, time.Now(),
		func(side string) (string, error) {
			return e.readMailboxSecret(principal, account.ID, side), nil
		},
		func(updated string) error {
			if strings.TrimSpace(e.MailboxSecretDir) == "" {
				return errors.New(mailbox.MsgKeyring)
			}
			return persistRefreshedMailboxSecret(e.MailboxSecretDir, principal.TenantID, principal.UserID, mailbox.SecretRef(account.ID, mailbox.SideInbound), updated)
		},
	)
}

func (e *CoreAgentExecutor) readMailboxSecret(principal Principal, id, side string) string {
	if e == nil {
		return ""
	}
	path, err := mailboxSecretPath(e.MailboxSecretDir, principal.TenantID, principal.UserID, mailbox.SecretRef(id, side))
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (c *coreAgentCallbacks) mailboxRuntime() *mailbox.Host {
	if c == nil {
		return &mailbox.Host{Budget: mailbox.NewTurnBudget(), Drafts: mailbox.NewDraftStore()}
	}
	accounts, signatures := c.appCfg.MailboxAccounts, c.appCfg.MailboxSignatures
	if c.executor != nil {
		accounts, signatures = c.executor.liveMailboxConfig(c.principal, accounts, signatures)
		c.appCfg.MailboxAccounts = accounts
		c.appCfg.MailboxSignatures = signatures
	}
	if c.mailboxHost != nil {
		c.mailboxHost.Accounts = accounts
		c.mailboxHost.Signatures = signatures
		return c.mailboxHost
	}
	reader, sender := mailboxPeersFor(c.executor, c.principal, c.instance)
	if c.executor != nil {
		attachMailboxRefresh(c.executor, c.principal, reader)
	}
	drafts := mailbox.NewDraftStore()
	var secrets mailbox.SecretResolver
	if c.executor != nil {
		drafts = c.executor.mailboxDraftStore()
		secrets = c.executor.mailboxSecrets(c.principal)
	}
	c.mailboxHost = &mailbox.Host{
		Accounts:   accounts,
		Signatures: signatures,
		Secrets:    secrets,
		Reader:     reader,
		Sender:     sender,
		Deleter:    mailbox.DeleterFromReader(reader),
		WorkingDir: c.workspace,
		Budget:     mailbox.NewTurnBudget(),
		Drafts:     drafts,
		Principal:  memoryOwnerIDForPrincipal(c.principal),
		Session:    strings.TrimSpace(c.session.ID),
	}
	return c.mailboxHost
}

// consumeMailboxConfirmation sends, deletes, or cancels a frozen draft before
// the model runs. Any other text leaves the draft in place and does not dial.
func (e *CoreAgentExecutor) consumeMailboxConfirmation(ctx context.Context, req ExecuteRequest) (string, bool) {
	if e == nil {
		return "", false
	}
	// The turn text may be a composed prompt (a pending ask_user hint, a
	// durable commitment spec), so the rail reads the person's own words.
	text := userAnswerText(req)
	principal := memoryOwnerIDForPrincipal(req.Principal)
	session := strings.TrimSpace(req.Session.ID)
	if rev, latched := e.mailboxReview(principal, session); latched {
		if mailboxReviewDismiss(text) {
			e.clearMailboxReview(principal, session)
			if draft, ok := e.mailboxDraftStore().Pending(principal, session); ok {
				e.mailboxDraftStore().Drop(draft.ID)
			}
			return "", false
		}
		if rev.LastToolName == "mailbox_delete" {
			return mailbox.MsgDeleteExternalReview, true
		}
		return mailbox.MsgExternalReview, true
	}
	draft, ok := e.mailboxDraftStore().Pending(principal, session)
	if !ok {
		return "", false
	}
	if mailbox.IsApproveText(text) {
		host := e.mailboxHost(ctx, req, mailbox.NewTurnBudget())
		if steps := e.desktopSteps(); steps != nil && strings.TrimSpace(draft.ID) != "" {
			host.Steps = mailboxStepJournal{steps: steps, runID: strings.TrimSpace(req.RunID)}
			host.StepKey = desktopbot.StepKey(req.RunID, draft.ID, 0)
		}
		result, class := host.Approve(ctx, draft.ID)
		if class == "approved" {
			if draft.Kind == mailbox.DraftKindDelete {
				result += "\n这些邮件已经按确认删除。不要再次删除。"
			} else {
				result += "\n这封邮件已经按确认发送。不要再次调用 mailbox_send。"
			}
		}
		review := mailbox.MsgExternalReview
		if draft.Kind == mailbox.DraftKindDelete {
			review = mailbox.MsgDeleteExternalReview
		}
		if class == "uncertain" && !strings.Contains(result, review) {
			result += "\n" + review
		}
		return result, true
	}
	if mailbox.IsCancelText(text) {
		result, _ := e.mailboxHost(ctx, req, mailbox.NewTurnBudget()).Cancel(draft.ID)
		return result, true
	}
	return "", false
}

// mailboxExternalReview is the desktop-bot form of the GUI unfinished-slot
// review. A later confirmation or mailbox_send must not dial SMTP again.
type mailboxExternalReview struct {
	SlotID          string
	SideEffectState string
	RecoveryMode    string
	LastToolName    string
}

func mailboxReviewKey(principal, session string) string {
	return principal + "\x00" + session
}

func (e *CoreAgentExecutor) noteMailboxReview(principal, session string, draft mailbox.Draft) {
	if e == nil {
		return
	}
	toolName := "mailbox_send"
	fallback := "mailbox-send-uncertain"
	if draft.Kind == mailbox.DraftKindDelete {
		toolName = "mailbox_delete"
		fallback = "mailbox-delete-uncertain"
	}
	slotID := "mailbox-" + strings.TrimSpace(draft.ID)
	if strings.TrimSpace(draft.ID) == "" {
		slotID = fallback
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mailboxReviews == nil {
		e.mailboxReviews = map[string]mailboxExternalReview{}
	}
	e.mailboxReviews[mailboxReviewKey(principal, session)] = mailboxExternalReview{
		SlotID:          slotID,
		SideEffectState: "external_uncertain",
		RecoveryMode:    "requires_review",
		LastToolName:    toolName,
	}
}

func (e *CoreAgentExecutor) mailboxReview(principal, session string) (mailboxExternalReview, bool) {
	if e == nil {
		return mailboxExternalReview{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	rev, ok := e.mailboxReviews[mailboxReviewKey(principal, session)]
	return rev, ok
}

func (e *CoreAgentExecutor) clearMailboxReview(principal, session string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.mailboxReviews, mailboxReviewKey(principal, session))
}

func mailboxReviewDismiss(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "__start_new_task__" || trimmed == "开始新任务" {
		return true
	}
	return strings.HasPrefix(trimmed, "__dismiss_unfinished__")
}

func (c *coreAgentCallbacks) mailboxReviewLatched() bool {
	if c == nil || c.executor == nil {
		return false
	}
	_, ok := c.executor.mailboxReview(memoryOwnerIDForPrincipal(c.principal), strings.TrimSpace(c.session.ID))
	return ok
}

// mailboxReviewMessage is the reply a mailbox mutation must return while the
// previous attempt is still uncertain. The tool must not dial again.
func (c *coreAgentCallbacks) mailboxReviewMessage() (string, bool) {
	if c == nil || c.executor == nil {
		return "", false
	}
	rev, ok := c.executor.mailboxReview(memoryOwnerIDForPrincipal(c.principal), strings.TrimSpace(c.session.ID))
	if !ok {
		return "", false
	}
	if rev.LastToolName == "mailbox_delete" {
		return mailbox.MsgDeleteExternalReview, true
	}
	return mailbox.MsgExternalReview, true
}

// configureMailbox saves one account from the details the user told the agent.
// The password goes to the local secret file, not into the result or Hub.
func (c *coreAgentCallbacks) configureMailbox(args map[string]interface{}) string {
	if c == nil {
		return mailbox.MsgNotConfigured
	}
	next, saved, secrets, msg, err := mailbox.ApplyConfigure(c.appCfg.MailboxAccounts, args, time.Now())
	if err != nil {
		return configureMailboxErr(err, stringArg(args, "password"))
	}
	var svc *Service
	if c.executor != nil {
		svc = c.executor.getService()
	}
	if svc != nil {
		if _, err := svc.ReplaceMailboxAccounts(mailboxToolContext(c), c.principal, next, c.appCfg.MailboxSignatures); err != nil {
			return "邮箱没有保存"
		}
	}
	secretErr := ""
	if len(secrets) > 0 {
		dir := ""
		if c.executor != nil {
			dir = strings.TrimSpace(c.executor.MailboxSecretDir)
		}
		if dir == "" {
			secretErr = mailbox.MsgKeyring
		} else {
			for _, sec := range secrets {
				if err := WriteMailboxSecret(dir, c.principal.TenantID, c.principal.UserID, sec.ID, sec.Side, sec.Secret); err != nil {
					secretErr = mailbox.MsgKeyring
					break
				}
			}
		}
	}
	// A missing password must not hide an account that was already stored.
	// Later tools in this turn read c.appCfg, not the disk copy.
	if svc != nil || c.executor == nil || secretErr == "" {
		c.appCfg.MailboxAccounts = next
		if c.mailboxHost != nil {
			c.mailboxHost.Accounts = next
		}
	}
	if secretErr != "" {
		return fmt.Sprintf("邮箱「%s」已保存，但%s", saved.Name, secretErr)
	}
	return msg
}

func configureMailboxErr(err error, secret string) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if secret != "" && strings.Contains(text, secret) {
		return mailbox.MsgKeyring
	}
	return text
}

func mailboxFileResolver(dir, tenant, user string, allowRelayFallback bool) mailbox.SecretResolver {
	return func(ctx context.Context, ref string) (string, error) {
		path, err := mailboxSecretPath(dir, tenant, user, ref)
		if err != nil {
			return "", err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		secret := string(raw)
		if strings.TrimSpace(secret) == "" {
			return "", errors.New("mailbox secret is empty")
		}
		readLatest := func() (string, error) {
			next, rerr := os.ReadFile(path)
			if rerr != nil {
				return "", rerr
			}
			return string(next), nil
		}
		now := time.Now()
		oauthProvider := oauthSecretProvider(secret)
		if allowRelayFallback && oauthProvider != "" && mailboxOAuthInRelayCooldown(oauthProvider, now) {
			return mailboxRelayPendingSecret, nil
		}
		current, updated, err := mailboxRefreshSecret(ctx, secret, readLatest, now)
		if err != nil {
			if allowRelayFallback && isMailboxConnectErr(err) {
				if oauthProvider != "" {
					noteMailboxOAuthConnectFailure(oauthProvider, now)
				}
				return mailboxRelayPendingSecret, nil
			}
			return "", err
		}
		if oauthProvider != "" {
			clearMailboxOAuthConnectFailure(oauthProvider)
		}
		current, updated = mailbox.ClaimOAuthUpdate(ctx, secret, current, updated, readLatest, time.Now())
		if updated != "" {
			if err := persistRefreshedMailboxSecret(dir, tenant, user, ref, updated); err != nil {
				_ = persistRefreshedMailboxSecret(dir, tenant, user, ref, updated)
			}
		}
		return current, nil
	}
}

// writeMailboxSecretFile is replaced in tests that fail one side of a pair.
var writeMailboxSecretFile = os.WriteFile

// mailboxRefreshSecret renews one browser login. Tests replace it so the
// store walk can be checked without asking a provider for a token.
var mailboxRefreshSecret = mailbox.MaterializeForAccess

// RefreshExpiredMailboxSecrets renews every browser login in the mailbox
// secret store whose access token has run out, and writes the replacement
// back to both sides of the account. A team-wide mailbox grant is a
// snapshot of the person's login, so without this the team's mail access
// stops when the access token expires. It reports how many secrets were
// renewed.
func RefreshExpiredMailboxSecrets(ctx context.Context, dir string, now time.Time) (int, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0, nil
	}
	tenants, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	renewed := 0
	// One login that cannot be renewed must not stop the others: a revoked
	// account would otherwise keep every other mailbox from being renewed.
	var failures []error
	for _, tenant := range tenants {
		if !tenant.IsDir() {
			continue
		}
		users, err := os.ReadDir(filepath.Join(dir, tenant.Name()))
		if err != nil {
			continue
		}
		for _, user := range users {
			if !user.IsDir() {
				continue
			}
			accounts, err := os.ReadDir(filepath.Join(dir, tenant.Name(), user.Name()))
			if err != nil {
				continue
			}
			for _, account := range accounts {
				if !account.IsDir() {
					continue
				}
				for _, side := range []string{mailbox.SideInbound, mailbox.SideOutbound} {
					ok, err := refreshMailboxSecretFile(ctx, dir, tenant.Name(), user.Name(), account.Name(), side, now)
					if err != nil {
						failures = append(failures, err)
						continue
					}
					if ok {
						renewed++
					}
				}
			}
		}
	}
	return renewed, errors.Join(failures...)
}

// refreshMailboxSecretFile renews one stored browser login and writes the
// replacement back to both sides of the account. A login that is still
// valid is left alone, and a password login is not a browser login at all.
func refreshMailboxSecretFile(ctx context.Context, dir, tenant, user, id, side string, now time.Time) (bool, error) {
	ref := mailbox.SecretRef(id, side)
	path, err := mailboxSecretPath(dir, tenant, user, ref)
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	secret := string(raw)
	if !mailbox.OAuthSecretExpired(secret, now) {
		return false, nil
	}
	readLatest := func() (string, error) {
		next, rerr := os.ReadFile(path)
		if rerr != nil {
			return "", rerr
		}
		return string(next), nil
	}
	current, updated, err := mailboxRefreshSecret(ctx, secret, readLatest, now)
	if err != nil {
		return false, fmt.Errorf("mailbox %s/%s: %w", id, side, err)
	}
	// A login saved while this renewal was in flight keeps its own token:
	// writing the older renewal over it would lock the account out.
	current, updated = mailbox.ClaimOAuthUpdate(ctx, secret, current, updated, readLatest, now)
	if strings.TrimSpace(updated) == "" {
		return false, nil
	}
	if err := persistRenewedMailboxSide(dir, tenant, user, id, side, secret, updated); err != nil {
		return false, fmt.Errorf("mailbox %s/%s: %w", id, side, err)
	}
	return true, nil
}

// persistRefreshedMailboxSecret writes the rotated token to both sides.
// A Microsoft refresh token used twice invalidates the newer one, so a
// failure restores every side already replaced.
func persistRefreshedMailboxSecret(dir, tenant, user, ref, updated string) error {
	path, err := mailboxSecretPath(dir, tenant, user, ref)
	if err != nil {
		return err
	}
	paths := []string{path}
	if item, perr := mailbox.ParseSecretRef(ref); perr == nil {
		id, side, ok := strings.Cut(strings.TrimPrefix(item, "mailbox/"), "/")
		if ok {
			other := mailbox.SideOutbound
			if side == mailbox.SideOutbound {
				other = mailbox.SideInbound
			}
			if otherPath, oerr := mailboxSecretPath(dir, tenant, user, mailbox.SecretRef(id, other)); oerr == nil && otherPath != path {
				paths = append(paths, otherPath)
			}
		}
	}
	return writeMailboxSecretFiles(paths, updated)
}

// persistRenewedMailboxSide writes a renewed login back to the side it was
// read from. The other side is only updated when it holds the same login: a
// receive-only account must not grow a second credential, and an account
// whose other side holds a different secret must not lose it.
func persistRenewedMailboxSide(dir, tenant, user, id, side, previous, updated string) error {
	path, err := mailboxSecretPath(dir, tenant, user, mailbox.SecretRef(id, side))
	if err != nil {
		return err
	}
	paths := []string{path}
	other := mailbox.SideOutbound
	if side == mailbox.SideOutbound {
		other = mailbox.SideInbound
	}
	if otherPath, oerr := mailboxSecretPath(dir, tenant, user, mailbox.SecretRef(id, other)); oerr == nil && otherPath != path {
		raw, rerr := os.ReadFile(otherPath)
		if rerr == nil && strings.TrimSpace(string(raw)) == strings.TrimSpace(previous) {
			paths = append(paths, otherPath)
		}
	}
	return writeMailboxSecretFiles(paths, updated)
}

// writeMailboxSecretFiles writes one secret to several files and restores
// the ones already replaced when a write fails.
func writeMailboxSecretFiles(paths []string, updated string) error {
	type prior struct {
		path    string
		data    []byte
		existed bool
	}
	prev := make([]prior, 0, len(paths))
	for _, item := range paths {
		data, err := os.ReadFile(item)
		if err == nil {
			prev = append(prev, prior{path: item, data: data, existed: true})
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		prev = append(prev, prior{path: item})
	}
	for i, entry := range prev {
		if err := writeMailboxSecretFile(entry.path, []byte(updated), 0o600); err != nil {
			for _, undone := range prev[:i] {
				if undone.existed {
					_ = writeMailboxSecretFile(undone.path, undone.data, 0o600)
					continue
				}
				_ = os.Remove(undone.path)
			}
			return err
		}
	}
	return nil
}

// WriteMailboxSecret stores one mailbox password as a 0600 file. The secret
// is not included in the returned error.
func WriteMailboxSecret(dir, tenant, user, id, side, secret string) error {
	if strings.TrimSpace(secret) == "" {
		return errors.New("mailbox secret is empty")
	}
	ref := mailbox.SecretRef(id, side)
	path, err := mailboxSecretPath(dir, tenant, user, ref)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(secret), 0o600)
}

// DeleteMailboxSecret removes one mailbox password file. A missing file is
// already revoked, so it is not an error; invalid ids and real filesystem
// failures still are.
func DeleteMailboxSecret(dir, tenant, user, id, side string) error {
	ref := mailbox.SecretRef(id, side)
	path, err := mailboxSecretPath(dir, tenant, user, ref)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func mailboxSecretPath(dir, tenant, user, ref string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("mailbox secret directory is not configured")
	}
	item, err := mailbox.ParseSecretRef(ref)
	if err != nil {
		return "", errors.New("invalid mailbox secret ref")
	}
	rest := strings.TrimPrefix(item, "mailbox/")
	id, side, ok := strings.Cut(rest, "/")
	if !ok || !mailbox.ValidID(id) || (side != mailbox.SideInbound && side != mailbox.SideOutbound) {
		return "", errors.New("invalid mailbox secret ref")
	}
	if !safeMailboxPathSegment(tenant) || !safeMailboxPathSegment(user) {
		return "", errors.New("invalid mailbox principal")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, tenant, user, id, side)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("invalid mailbox secret path")
	}
	return path, nil
}

func safeMailboxPathSegment(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || value == "." || value == ".." {
		return false
	}
	if strings.Contains(value, "..") || strings.ContainsAny(value, `/\`) || strings.Contains(value, ":") {
		return false
	}
	return true
}
