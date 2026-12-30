package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// ErrVersionConflict reports that a concurrent writer updated the tenant's
// bot_management state between load and save.
var ErrVersionConflict = store.ErrBotManagementVersionConflict

// SrvConnectionDoc is the subset of a tenant's bot_management state that
// cloudagent needs to dial maclawsrv (public connection, registered srv links,
// edge node links, and per-owner cloud node pins).
type SrvConnectionDoc struct {
	Version        int64             `json:"-"`
	BaseURL        string            `json:"base_url"`
	AdminSecret    string            `json:"admin_secret"`
	DialNode       string            `json:"dial_node"`
	OwnerCloudNode map[string]string `json:"owner_cloud_node"`
	NodeLinks      []SrvNodeLink     `json:"node_links"`
	SrvLinks       []SrvDirectLink   `json:"srv_links"`
}

// SrvNodeLink is one edge-node maclawsrv connection record.
type SrvNodeLink struct {
	NodeID      string `json:"node_id"`
	BaseURL     string `json:"base_url"`
	AdminSecret string `json:"admin_secret"`
}

// SrvDirectLink is one admin-registered direct maclawsrv connection record.
type SrvDirectLink struct {
	ID          string `json:"id"`
	BaseURL     string `json:"base_url"`
	AdminSecret string `json:"admin_secret"`
}

// LoadSrvConnectionDoc loads a tenant's maclawsrv connection fields from the
// domain-split bot_management repository. Returns (nil, false, nil) when the
// tenant has no row in bot_management_meta yet.
func LoadSrvConnectionDoc(ctx context.Context, repo store.BotManagementRepository, tenantID string) (*SrvConnectionDoc, bool, error) {
	if repo == nil {
		return nil, false, nil
	}
	if loader, ok := repo.(store.BotManagementSrvLoader); ok {
		st, found, err := loader.LoadSrvState(ctx, tenantID)
		if err != nil || !found || st == nil {
			return nil, found, err
		}
		doc, err := decodeSrvConnectionDoc(st.Version, st.BaseURL, st.ExtraJSON, st.Secrets)
		if err != nil {
			return nil, false, err
		}
		return doc, true, nil
	}
	st, found, err := repo.Load(ctx, tenantID)
	if err != nil || !found || st == nil {
		return nil, found, err
	}
	doc, err := decodeSrvConnectionDoc(st.Version, st.Meta.BaseURL, st.Meta.ExtraJSON, st.Secrets)
	if err != nil {
		return nil, false, err
	}
	return doc, true, nil
}

func decodeSrvConnectionDoc(version int64, baseURL, extraJSON string, secrets []store.BotManagementSecretRow) (*SrvConnectionDoc, error) {
	doc := &SrvConnectionDoc{}
	if trimmed := strings.TrimSpace(extraJSON); trimmed != "" && trimmed != "{}" {
		if err := json.Unmarshal([]byte(trimmed), doc); err != nil {
			return nil, fmt.Errorf("%w: extra_json: %v", ErrSettingsCorrupt, err)
		}
	}
	doc.Version = version
	doc.BaseURL = baseURL
	doc.AdminSecret = ""
	nodeSecByID := map[string]string{}
	srvSecByID := map[string]string{}
	for _, sec := range secrets {
		switch sec.SecretKind {
		case secretKindAdminSecret:
			doc.AdminSecret = sec.Plaintext
		case secretKindNodeLinkSecret:
			var payload struct {
				AdminSecret string `json:"admin_secret"`
			}
			if err := json.Unmarshal([]byte(sec.Plaintext), &payload); err == nil {
				nodeSecByID[sec.SecretKey] = payload.AdminSecret
			}
		case secretKindSrvLinkSecret:
			srvSecByID[sec.SecretKey] = sec.Plaintext
		}
	}
	for i := range doc.NodeLinks {
		doc.NodeLinks[i].AdminSecret = nodeSecByID[doc.NodeLinks[i].NodeID]
	}
	for i := range doc.SrvLinks {
		doc.SrvLinks[i].AdminSecret = srvSecByID[doc.SrvLinks[i].ID]
	}
	return doc, nil
}

const (
	secretKindAccessToken      = "access_token"
	secretKindAdminSecret      = store.BotSecretKindAdminSecret
	secretKindConnection       = "connection"
	secretKindPrincipal        = "principal"
	secretKindNodeLinkSecret   = store.BotSecretKindNodeLinkSecret
	secretKindSrvLinkSecret    = store.BotSecretKindSrvLinkSecret
	secretKindHubIdentityToken = "hub_identity_token"
	secretKindLLMProviderKey   = "llm_provider_key"
	secretKindLLMProviderAuth  = "llm_provider_auth"
	secretKindOwnerBotLLM      = "owner_bot_llm"
	secretKindOwnerLLMOverride = "owner_llm_override"
	secretKindOwnerWebSearch   = "owner_web_search"
)

type nodeLinkSecretPayload struct {
	AdminSecret string                `json:"admin_secret,omitempty"`
	Connection  *connectionCredential `json:"connection,omitempty"`
	Principals  []ownerPrincipal      `json:"principals,omitempty"`
}

func (s *Service) botMgmtRepo() store.BotManagementRepository {
	if s == nil || s.System == nil {
		return nil
	}
	if provider, ok := s.System.(store.BotManagementRepositoryProvider); ok {
		return provider.BotManagementRepository()
	}
	return nil
}

// recordToDomainState splits a monolithic in-memory record into the 5 domain
// tables: Meta, Bots, Grants, DesktopState, and isolated Secrets (encrypted by
// the SQLite repository). No secret, bot list, grant list, or desktop state is
// left inside Meta.ExtraJSON.
func recordToDomainState(tenantID string, rec record, includeDesktop bool) (*store.BotManagementState, error) {
	tenantID = store.NormalizeTenantID(tenantID)

	bots := make([]store.BotManagementBotRow, 0, len(rec.Bots))
	for i, b := range rec.Bots {
		var netJSON string
		if b.Network != nil {
			raw, err := json.Marshal(b.Network)
			if err != nil {
				return nil, fmt.Errorf("marshal bot network %s: %w", b.ID, err)
			}
			netJSON = string(raw)
		}
		bots = append(bots, store.BotManagementBotRow{
			TenantID:       tenantID,
			BotID:          b.ID,
			Position:       i,
			Name:           b.Name,
			Description:    b.Description,
			InstanceID:     b.InstanceID,
			OwnerUserID:    b.OwnerUserID,
			DesktopMode:    b.DesktopMode,
			NodeID:         b.NodeID,
			ComputerNodeID: b.ComputerNodeID,
			DesktopType:    b.DesktopType,
			Orientation:    b.Orientation,
			Color:          b.Color,
			Shape:          b.Shape,
			NetworkJSON:    netJSON,
			CreatedAt:      b.CreatedAt,
		})
	}

	grants := make([]store.BotManagementGrantRow, 0, len(rec.Grants))
	for i, g := range rec.Grants {
		var limitCopy *int
		if g.DesktopBotLimit != nil {
			v := *g.DesktopBotLimit
			limitCopy = &v
		}
		grants = append(grants, store.BotManagementGrantRow{
			TenantID:        tenantID,
			GrantID:         g.ID,
			Position:        i,
			Scope:           g.Scope,
			TargetID:        g.TargetID,
			DesktopBotLimit: limitCopy,
		})
	}

	secrets := make([]store.BotManagementSecretRow, 0, 8)
	addSecret := func(kind, key, plain string) {
		if plain == "" {
			return
		}
		secrets = append(secrets, store.BotManagementSecretRow{
			SecretKind: kind,
			SecretKey:  key,
			Plaintext:  plain,
		})
	}

	addSecret(secretKindAccessToken, "", rec.AccessToken)
	addSecret(secretKindAdminSecret, "", rec.AdminSecret)
	if rec.Connection != nil {
		raw, err := json.Marshal(rec.Connection)
		if err != nil {
			return nil, fmt.Errorf("marshal connection secret: %w", err)
		}
		addSecret(secretKindConnection, "", string(raw))
	}
	for i, p := range rec.Principals {
		key := strings.TrimSpace(p.HubUserID)
		if key == "" {
			key = fmt.Sprintf("idx:%d", i)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return nil, fmt.Errorf("marshal principal secret %s: %w", key, err)
		}
		addSecret(secretKindPrincipal, key, string(raw))
	}

	// Build a stripped copy for Meta.ExtraJSON (no Bots, Grants, Desktop, or Secrets).
	extra := rec
	extra.Version = 0
	extra.BaseURL = ""
	extra.MaClawTenantID = ""
	extra.DefaultDesktopBotLimit = nil
	extra.DesktopKeepaliveMinutes = nil
	extra.Bots = nil
	extra.Grants = nil
	extra.Desktop = nil
	extra.AccessToken = ""
	extra.AdminSecret = ""
	extra.Connection = nil
	extra.Principals = nil
	extra.DialNode = ""

	if len(rec.NodeLinks) > 0 {
		stripped := make([]nodeLink, len(rec.NodeLinks))
		for i, nl := range rec.NodeLinks {
			stripped[i] = nodeLink{
				NodeID:         nl.NodeID,
				BaseURL:        nl.BaseURL,
				MaClawTenantID: nl.MaClawTenantID,
			}
			if nl.AdminSecret != "" || nl.Connection != nil || len(nl.Principals) > 0 {
				raw, err := json.Marshal(nodeLinkSecretPayload{
					AdminSecret: nl.AdminSecret,
					Connection:  nl.Connection,
					Principals:  nl.Principals,
				})
				if err != nil {
					return nil, fmt.Errorf("marshal node_link secret %s: %w", nl.NodeID, err)
				}
				addSecret(secretKindNodeLinkSecret, nl.NodeID, string(raw))
			}
		}
		extra.NodeLinks = stripped
	}

	if len(rec.SrvLinks) > 0 {
		stripped := make([]srvLink, len(rec.SrvLinks))
		for i, sl := range rec.SrvLinks {
			stripped[i] = srvLink{
				ID:      sl.ID,
				Name:    sl.Name,
				BaseURL: sl.BaseURL,
			}
			if sl.AdminSecret != "" {
				addSecret(secretKindSrvLinkSecret, sl.ID, sl.AdminSecret)
			}
		}
		extra.SrvLinks = stripped
	}

	if len(rec.HubIdentities) > 0 {
		stripped := make(map[string]srvHubIdentity, len(rec.HubIdentities))
		for k, hi := range rec.HubIdentities {
			if hi.DesktopToken != "" {
				addSecret(secretKindHubIdentityToken, k, hi.DesktopToken)
			}
			hi.DesktopToken = ""
			stripped[k] = hi
		}
		extra.HubIdentities = stripped
	}

	if len(rec.LLM.Providers) > 0 {
		llmCopy := rec.LLM
		providers := make([]llmProvider, len(rec.LLM.Providers))
		for i, p := range rec.LLM.Providers {
			if p.Key != "" {
				addSecret(secretKindLLMProviderKey, p.ID, p.Key)
			}
			if p.Auth != nil {
				raw, err := json.Marshal(p.Auth)
				if err != nil {
					return nil, fmt.Errorf("marshal llm provider auth %s: %w", p.ID, err)
				}
				addSecret(secretKindLLMProviderAuth, p.ID, string(raw))
			}
			p.Key = ""
			p.Auth = nil
			providers[i] = p
		}
		llmCopy.Providers = providers
		extra.LLM = llmCopy
	}

	if len(rec.OwnerBotLLMs) > 0 {
		for uid, cfg := range rec.OwnerBotLLMs {
			if cfg == nil {
				continue
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				return nil, fmt.Errorf("marshal owner_bot_llm %s: %w", uid, err)
			}
			addSecret(secretKindOwnerBotLLM, uid, string(raw))
		}
		extra.OwnerBotLLMs = nil
	}

	if len(rec.OwnerLLMOverrides) > 0 {
		for uid, cfg := range rec.OwnerLLMOverrides {
			if cfg == nil {
				continue
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				return nil, fmt.Errorf("marshal owner_llm_override %s: %w", uid, err)
			}
			addSecret(secretKindOwnerLLMOverride, uid, string(raw))
		}
		extra.OwnerLLMOverrides = nil
	}

	if len(rec.OwnerWebSearchStrategy) > 0 {
		for uid, strat := range rec.OwnerWebSearchStrategy {
			raw, err := json.Marshal(strat)
			if err != nil {
				return nil, fmt.Errorf("marshal owner_web_search %s: %w", uid, err)
			}
			addSecret(secretKindOwnerWebSearch, uid, string(raw))
		}
		extra.OwnerWebSearchStrategy = nil
	}

	extraRaw, err := json.Marshal(extra)
	if err != nil {
		return nil, fmt.Errorf("marshal bot_management meta extra: %w", err)
	}

	var desktopRow *store.BotManagementDesktopStateRow
	if includeDesktop && rec.Desktop != nil {
		desktopRow, err = desktopRecordToRow(tenantID, rec.Desktop)
		if err != nil {
			return nil, err
		}
	}

	return &store.BotManagementState{
		Version: rec.Version,
		Meta: store.BotManagementMeta{
			TenantID:                tenantID,
			Version:                 rec.Version,
			BaseURL:                 rec.BaseURL,
			MaClawTenantID:          rec.MaClawTenantID,
			DefaultDesktopBotLimit:  rec.DefaultDesktopBotLimit,
			DesktopKeepaliveMinutes: rec.DesktopKeepaliveMinutes,
			ExtraJSON:               string(extraRaw),
		},
		Bots:                bots,
		Grants:              grants,
		DesktopState:        desktopRow,
		IncludeDesktopState: includeDesktop,
		Secrets:             secrets,
	}, nil
}

func domainStateToRecord(st *store.BotManagementState) (record, error) {
	out := record{Bots: []Bot{}, Grants: []Grant{}}
	if st == nil {
		return out, nil
	}
	if strings.TrimSpace(st.Meta.ExtraJSON) != "" && strings.TrimSpace(st.Meta.ExtraJSON) != "{}" {
		if err := json.Unmarshal([]byte(st.Meta.ExtraJSON), &out); err != nil {
			return record{Bots: []Bot{}}, fmt.Errorf("%w: extra_json: %v", ErrSettingsCorrupt, err)
		}
	}
	out.Version = st.Version
	out.BaseURL = st.Meta.BaseURL
	out.MaClawTenantID = st.Meta.MaClawTenantID
	out.DefaultDesktopBotLimit = st.Meta.DefaultDesktopBotLimit
	out.DesktopKeepaliveMinutes = st.Meta.DesktopKeepaliveMinutes

	out.Bots = make([]Bot, 0, len(st.Bots))
	for _, b := range st.Bots {
		bot := Bot{
			ID:             b.BotID,
			Name:           b.Name,
			Description:    b.Description,
			InstanceID:     b.InstanceID,
			OwnerUserID:    b.OwnerUserID,
			CreatedAt:      b.CreatedAt,
			DesktopMode:    b.DesktopMode,
			NodeID:         b.NodeID,
			ComputerNodeID: b.ComputerNodeID,
			DesktopType:    b.DesktopType,
			Orientation:    b.Orientation,
			Color:          b.Color,
			Shape:          b.Shape,
		}
		if strings.TrimSpace(b.NetworkJSON) != "" {
			var netCfg desktop.NetworkSetting
			if err := json.Unmarshal([]byte(b.NetworkJSON), &netCfg); err == nil {
				bot.Network = &netCfg
			}
		}
		out.Bots = append(out.Bots, bot)
	}

	out.Grants = make([]Grant, 0, len(st.Grants))
	for _, g := range st.Grants {
		var limitCopy *int
		if g.DesktopBotLimit != nil {
			v := *g.DesktopBotLimit
			limitCopy = &v
		}
		out.Grants = append(out.Grants, Grant{
			ID:              g.GrantID,
			Scope:           g.Scope,
			TargetID:        g.TargetID,
			DesktopBotLimit: limitCopy,
		})
	}

	if st.DesktopState != nil {
		ds, err := desktopRowToRecord(st.DesktopState)
		if err != nil {
			return record{Bots: []Bot{}}, err
		}
		out.Desktop = ds
	}

	// Rehydrate decrypted Secrets back into the in-memory record.
	nodeSecByID := map[string]nodeLinkSecretPayload{}
	srvSecByID := map[string]string{}
	llmKeyByID := map[string]string{}
	llmAuthByID := map[string]*providerauth.Credential{}
	for _, sec := range st.Secrets {
		switch sec.SecretKind {
		case secretKindAccessToken:
			out.AccessToken = sec.Plaintext
		case secretKindAdminSecret:
			out.AdminSecret = sec.Plaintext
		case secretKindConnection:
			var c connectionCredential
			if err := json.Unmarshal([]byte(sec.Plaintext), &c); err == nil {
				out.Connection = &c
			}
		case secretKindPrincipal:
			var p ownerPrincipal
			if err := json.Unmarshal([]byte(sec.Plaintext), &p); err == nil {
				out.Principals = append(out.Principals, p)
			}
		case secretKindNodeLinkSecret:
			var payload nodeLinkSecretPayload
			if err := json.Unmarshal([]byte(sec.Plaintext), &payload); err == nil {
				nodeSecByID[sec.SecretKey] = payload
			}
		case secretKindSrvLinkSecret:
			srvSecByID[sec.SecretKey] = sec.Plaintext
		case secretKindHubIdentityToken:
			if out.HubIdentities == nil {
				out.HubIdentities = map[string]srvHubIdentity{}
			}
			hi := out.HubIdentities[sec.SecretKey]
			hi.DesktopToken = sec.Plaintext
			out.HubIdentities[sec.SecretKey] = hi
		case secretKindLLMProviderKey:
			llmKeyByID[sec.SecretKey] = sec.Plaintext
		case secretKindLLMProviderAuth:
			var cred providerauth.Credential
			if err := json.Unmarshal([]byte(sec.Plaintext), &cred); err == nil {
				llmAuthByID[sec.SecretKey] = &cred
			}
		case secretKindOwnerBotLLM:
			var cfg ownerBotLLM
			if err := json.Unmarshal([]byte(sec.Plaintext), &cfg); err == nil {
				if out.OwnerBotLLMs == nil {
					out.OwnerBotLLMs = map[string]*ownerBotLLM{}
				}
				out.OwnerBotLLMs[sec.SecretKey] = &cfg
			}
		case secretKindOwnerLLMOverride:
			var cfg ownerLLMOverride
			if err := json.Unmarshal([]byte(sec.Plaintext), &cfg); err == nil {
				if out.OwnerLLMOverrides == nil {
					out.OwnerLLMOverrides = map[string]*ownerLLMOverride{}
				}
				out.OwnerLLMOverrides[sec.SecretKey] = &cfg
			}
		case secretKindOwnerWebSearch:
			var strat corelib.WebSearchStrategy
			if err := json.Unmarshal([]byte(sec.Plaintext), &strat); err == nil {
				if out.OwnerWebSearchStrategy == nil {
					out.OwnerWebSearchStrategy = map[string]corelib.WebSearchStrategy{}
				}
				out.OwnerWebSearchStrategy[sec.SecretKey] = strat
			}
		}
	}

	for i := range out.NodeLinks {
		if sec, ok := nodeSecByID[out.NodeLinks[i].NodeID]; ok {
			out.NodeLinks[i].AdminSecret = sec.AdminSecret
			out.NodeLinks[i].Connection = sec.Connection
			out.NodeLinks[i].Principals = sec.Principals
		}
	}
	for i := range out.SrvLinks {
		if sec, ok := srvSecByID[out.SrvLinks[i].ID]; ok {
			out.SrvLinks[i].AdminSecret = sec
		}
	}
	for i := range out.LLM.Providers {
		if key, ok := llmKeyByID[out.LLM.Providers[i].ID]; ok {
			out.LLM.Providers[i].Key = key
		}
		if authCred, ok := llmAuthByID[out.LLM.Providers[i].ID]; ok {
			out.LLM.Providers[i].Auth = authCred
			if out.LLM.Providers[i].Key == "" {
				out.LLM.Providers[i].Key = authCred.EffectiveAccessToken()
			}
		}
	}

	return out, nil
}

func desktopRecordToRow(tenantID string, st *desktopStateRecord) (*store.BotManagementDesktopStateRow, error) {
	if st == nil {
		return nil, nil
	}
	marshalMap := func(v any) (string, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return "{}", err
		}
		if string(raw) == "null" {
			return "{}", nil
		}
		return string(raw), nil
	}
	pins, err := marshalMap(st.Pins)
	if err != nil {
		return nil, err
	}
	views, err := marshalMap(st.Views)
	if err != nil {
		return nil, err
	}
	viewed, err := marshalMap(st.Viewed)
	if err != nil {
		return nil, err
	}
	userviewed, err := marshalMap(st.Userviewed)
	if err != nil {
		return nil, err
	}
	tasks, err := marshalMap(st.Tasks)
	if err != nil {
		return nil, err
	}
	queues, err := marshalMap(st.Queues)
	if err != nil {
		return nil, err
	}
	ask, err := marshalMap(st.Ask)
	if err != nil {
		return nil, err
	}
	claims, err := marshalMap(st.ServerRunClaims)
	if err != nil {
		return nil, err
	}
	return &store.BotManagementDesktopStateRow{
		TenantID:            store.NormalizeTenantID(tenantID),
		PinsJSON:            pins,
		ViewsJSON:           views,
		ViewedJSON:          viewed,
		UserviewedJSON:      userviewed,
		TasksJSON:           tasks,
		QueuesJSON:          queues,
		AskJSON:             ask,
		ServerRunClaimsJSON: claims,
	}, nil
}

func desktopRowToRecord(row *store.BotManagementDesktopStateRow) (*desktopStateRecord, error) {
	if row == nil {
		return nil, nil
	}
	out := &desktopStateRecord{}
	unmarshalIf := func(raw string, dst any) error {
		raw = strings.TrimSpace(raw)
		if raw == "" || raw == "{}" || raw == "null" {
			return nil
		}
		return json.Unmarshal([]byte(raw), dst)
	}
	if err := unmarshalIf(row.PinsJSON, &out.Pins); err != nil {
		return nil, fmt.Errorf("%w: desktop pins: %v", ErrSettingsCorrupt, err)
	}
	if err := unmarshalIf(row.ViewsJSON, &out.Views); err != nil {
		return nil, fmt.Errorf("%w: desktop views: %v", ErrSettingsCorrupt, err)
	}
	if err := unmarshalIf(row.ViewedJSON, &out.Viewed); err != nil {
		return nil, fmt.Errorf("%w: desktop viewed: %v", ErrSettingsCorrupt, err)
	}
	if err := unmarshalIf(row.UserviewedJSON, &out.Userviewed); err != nil {
		return nil, fmt.Errorf("%w: desktop userviewed: %v", ErrSettingsCorrupt, err)
	}
	if err := unmarshalIf(row.TasksJSON, &out.Tasks); err != nil {
		return nil, fmt.Errorf("%w: desktop tasks: %v", ErrSettingsCorrupt, err)
	}
	if err := unmarshalIf(row.QueuesJSON, &out.Queues); err != nil {
		return nil, fmt.Errorf("%w: desktop queues: %v", ErrSettingsCorrupt, err)
	}
	if err := unmarshalIf(row.AskJSON, &out.Ask); err != nil {
		return nil, fmt.Errorf("%w: desktop ask: %v", ErrSettingsCorrupt, err)
	}
	if err := unmarshalIf(row.ServerRunClaimsJSON, &out.ServerRunClaims); err != nil {
		return nil, fmt.Errorf("%w: desktop server_run_claims: %v", ErrSettingsCorrupt, err)
	}
	return out, nil
}

// mutateTenant executes a read-modify-write cycle under the tenant's sharded
// lock with automatic CAS retry on ErrVersionConflict.
func (s *Service) mutateTenant(ctx context.Context, tenantID string, mutate func(rec *record) error) (record, error) {
	const maxAttempts = 4
	s.lockTenant(tenantID)
	defer s.unlockTenant(tenantID)
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		rec, err := s.load(ctx, tenantID)
		if err != nil {
			return record{}, err
		}
		if err := mutate(&rec); err != nil {
			return record{}, err
		}
		nextVer, err := s.saveVersion(ctx, tenantID, rec)
		if err == nil {
			rec.Version = nextVer
			return rec, nil
		}
		if !errors.Is(err, ErrVersionConflict) {
			return record{}, err
		}
		lastErr = err
	}
	return record{}, lastErr
}
