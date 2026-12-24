package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

const botMailboxSyncBodyLimit = 1 << 20

// handleAdminUpsertMailboxAccount is Hub's privileged execution-plane sync
// for one owner-approved mailbox. The body is the only place mailbox secrets
// cross the wire. They are written as 0600 files and are never echoed back.
func (s *HTTPServer) handleAdminUpsertMailboxAccount(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	var in botmailbox.SyncRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, botMailboxSyncBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mailbox sync body"})
		return
	}
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	if accountID == "" || strings.TrimSpace(in.Account.ID) != accountID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mailbox account id mismatch"})
		return
	}
	if len(in.Secrets) > 2 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "too many mailbox secrets"})
		return
	}
	seen := map[string]bool{}
	for _, sec := range in.Secrets {
		sec.Side = strings.TrimSpace(sec.Side)
		if !botmailbox.ValidSecretSide(sec.Side) || seen[sec.Side] || strings.TrimSpace(sec.Secret) == "" || len(sec.Secret) > 256<<10 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mailbox secret"})
			return
		}
		seen[sec.Side] = true
		if sec.Side == mailbox.SideInbound && in.Account.Inbound == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "inbound secret without inbound endpoint"})
			return
		}
		if sec.Side == mailbox.SideOutbound && in.Account.Outbound == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "outbound secret without outbound endpoint"})
			return
		}
	}

	p := s.adminUserPrincipal(r)
	current, err := s.svc.GetRawUserConfig(r.Context(), p)
	if err != nil && !errors.Is(err, agentservice.ErrUserConfigNotFound) {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	accounts := []mailbox.Account{}
	signatures := []mailbox.Signature{}
	if current != nil {
		accounts = current.AppConfig.MailboxAccounts
		signatures = current.AppConfig.MailboxSignatures
	}
	now := time.Now()
	for _, sig := range in.Signatures {
		makeDefault := sig.Default
		next, _, sigErr := mailbox.UpsertSignature(signatures, mailbox.SignatureSave{
			ID: sig.ID, Name: sig.Name, Body: sig.Body, MakeDefault: &makeDefault,
		}, now)
		if sigErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": sigErr.Error()})
			return
		}
		signatures = next
	}
	enabled := in.Account.Enabled
	makeDefault := in.Account.Default
	auth := in.Account.Auth
	provider := in.Account.Provider
	signatureID := in.Account.SignatureID
	// When the owner deletes and re-adds the same mailbox locally (same name
	// and same address, new account ID), replace the superseded cloud copy
	// instead of failing UpsertAccount with duplicate_name.
	inName := strings.TrimSpace(in.Account.Name)
	inAddr := strings.ToLower(strings.TrimSpace(in.Account.Address))
	var supersededIDs []string
	if inName != "" && inAddr != "" {
		filtered := make([]mailbox.Account, 0, len(accounts))
		for _, acc := range accounts {
			if acc.ID != in.Account.ID &&
				strings.TrimSpace(acc.Name) == inName &&
				strings.EqualFold(strings.TrimSpace(acc.Address), inAddr) {
				supersededIDs = append(supersededIDs, acc.ID)
				if acc.Default {
					makeDefault = true
				}
				continue
			}
			filtered = append(filtered, acc)
		}
		accounts = filtered
	}
	nextAccounts, saved, err := mailbox.UpsertAccount(accounts, mailbox.SaveRequest{
		ID: in.Account.ID, Name: in.Account.Name, Address: in.Account.Address,
		Enabled: &enabled, MakeDefault: &makeDefault,
		Inbound: in.Account.Inbound, Outbound: in.Account.Outbound,
		SignatureID: &signatureID, Auth: &auth, Provider: &provider,
	}, now)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if strings.TrimSpace(s.mailboxSecretDir) == "" && len(in.Secrets) > 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "mailbox secret store is not configured"})
		return
	}
	for _, sec := range in.Secrets {
		if err := agentservice.WriteMailboxSecret(s.mailboxSecretDir, p.TenantID, p.UserID, saved.ID, sec.Side, sec.Secret); err != nil {
			writeRedactedError(w, err, s.svc.DataRoot())
			return
		}
	}
	out, err := s.svc.ReplaceMailboxAccounts(r.Context(), p, nextAccounts, signatures)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	if strings.TrimSpace(s.mailboxSecretDir) != "" {
		for _, oldID := range supersededIDs {
			for _, side := range []string{mailbox.SideInbound, mailbox.SideOutbound} {
				_ = agentservice.DeleteMailboxSecret(s.mailboxSecretDir, p.TenantID, p.UserID, oldID, side)
			}
		}
	}
	_ = s.recordAdminAudit(r.Context(), "admin.bot_mailbox_upserted", "mailbox", saved.ID, map[string]string{"tenant_id": p.TenantID, "user_id": p.UserID, "remote_ip": requestClientIP(r)})
	writeJSON(w, http.StatusOK, map[string]any{"account": botmailbox.GrantOf(saved, out.UpdatedAt.UTC().Format(time.RFC3339))})
}

// handleAdminDeleteMailboxAccount revokes one owner-approved mailbox on the
// execution plane. Deletion is idempotent because a retried revoke must still
// remove any secret that survived an earlier partial failure.
func (s *HTTPServer) handleAdminDeleteMailboxAccount(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	p := s.adminUserPrincipal(r)
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	if !mailbox.ValidID(accountID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mailbox account id"})
		return
	}
	current, err := s.svc.GetRawUserConfig(r.Context(), p)
	if err != nil && !errors.Is(err, agentservice.ErrUserConfigNotFound) {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	if current != nil {
		if next, _, delErr := mailbox.DeleteAccount(current.AppConfig.MailboxAccounts, accountID); delErr == nil {
			if _, err := s.svc.ReplaceMailboxAccounts(r.Context(), p, next, current.AppConfig.MailboxSignatures); err != nil {
				writeRedactedError(w, err, s.svc.DataRoot())
				return
			}
		}
	}
	if strings.TrimSpace(s.mailboxSecretDir) != "" {
		for _, side := range []string{mailbox.SideInbound, mailbox.SideOutbound} {
			if err := agentservice.DeleteMailboxSecret(s.mailboxSecretDir, p.TenantID, p.UserID, accountID, side); err != nil {
				writeRedactedError(w, err, s.svc.DataRoot())
				return
			}
		}
	}
	_ = s.recordAdminAudit(r.Context(), "admin.bot_mailbox_revoked", "mailbox", accountID, map[string]string{"tenant_id": p.TenantID, "user_id": p.UserID, "remote_ip": requestClientIP(r)})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
