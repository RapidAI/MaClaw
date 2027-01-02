package hubbus

import (
	"encoding/json"
	"fmt"
)

// Standard Kind constants matching docs/cross-hub-message-bus-design-zh.md.
const (
	// Collab
	KindCollabInvite        = "collab.invite"
	KindCollabInviteRespond = "collab.invite_respond"
	KindCollabRevoke        = "collab.revoke"
	KindCollabMessage       = "collab.message"
	KindCollabDelegate      = "collab.delegate"
	KindCollabReport        = "collab.report"
	KindCollabRoomSay       = "collab.room_say"
	KindCollabBotUpdated    = "collab.bot_updated"

	// DocGroup
	KindDocGroupInvite       = "doc_group.invite"
	KindDocGroupDecision     = "doc_group.decision"
	KindDocGroupRevoke       = "doc_group.revoke"
	KindDocGroupSharePublish = "doc_group.share_publish"
	KindDocGroupShareNotice  = "doc_group.share_notice"
	KindDocGroupListShares   = "doc_group.list_shares"

	// RemoteControl
	KindRCInvite       = "rc.invite"
	KindRCDecision     = "rc.decision"
	KindRCRevoke       = "rc.revoke"
	KindRCStatus       = "rc.status"
	KindRCStreamTicket = "rc.stream_ticket"
	KindRCRelayPlan    = "rc.relay_plan"

	// AgentShare
	KindAgentShareRequest     = "agent_share.request"
	KindAgentShareDecision    = "agent_share.decision"
	KindAgentShareTokenIssue  = "agent_share.token_issue"
	KindAgentShareTokenRevoke = "agent_share.token_revoke"
	KindAgentShareModelsSync  = "agent_share.models_sync"

	// AssetShare
	KindAssetShareGrant   = "asset.share_grant"
	KindAssetShareRevoke  = "asset.share_revoke"
	KindAssetShareUpdated = "asset.share_updated"

	// CenterControl
	KindCenterUserExists     = "center.user_exists"
	KindCenterSkillMarketAuth = "center.skillmarket_auth"
	KindCenterUserExport     = "center.user_export"
	KindCenterUserImport     = "center.user_import"
	KindCenterUserDelete     = "center.user_delete"

	// Authz & Feature & Notify
	KindAuthzGrant        = "authz.grant"
	KindAuthzRevoke       = "authz.revoke"
	KindAuthzCheck        = "authz.check"
	KindFeaturePolicySync = "feature.policy_sync"
	KindFeatureProbe      = "feature.probe"
	KindNotifyPush        = "notify.push"
	KindNotifyRead        = "notify.read"

	// File & Data Plane
	KindFileGrantCreate = "file.grant_create"
	KindFileGrantRevoke = "file.grant_revoke"
	KindDataStreamOpen  = "data.stream_open"

	// Directory & Bus System
	KindDirectoryResolve = "directory.resolve"
	KindDeliveryFailed   = "bus.delivery_failed"
)

// Payload is implemented by all strongly-typed event payloads.
// JSON is used solely for temporary network transport; SQLite persistence
// decomposes each payload into normalized strongly-typed columns.
type Payload interface {
	PayloadTopic() Topic
}

// CollabBotMeta describes one shared Bot entry in a multi-Bot collaboration payload.
type CollabBotMeta struct {
	BotID        string `json:"bot_id"`
	Name         string `json:"name,omitempty"`
	Color        string `json:"color,omitempty"`
	Shape        string `json:"shape,omitempty"`
	Capabilities string `json:"capabilities,omitempty"`
	Status       string `json:"status,omitempty"`
}

// CollabFileRef references a cross-Hub file grant carried by a collaboration message.
type CollabFileRef struct {
	GrantID   string `json:"grant_id"`
	FileName  string `json:"file_name,omitempty"`
	Mime      string `json:"mime,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// CollabMsgPayload carries Bot collaboration lifecycle and message fields.
type CollabMsgPayload struct {
	CollabAction string          `json:"collab_action,omitempty"`
	Text         string          `json:"text,omitempty"`
	OrderText    string          `json:"order_text,omitempty"`
	State        string          `json:"state,omitempty"`
	ParentID     string          `json:"parent_id,omitempty"`
	RootID       string          `json:"root_id,omitempty"`
	FromLabel    string          `json:"from_label,omitempty"`
	BotName      string          `json:"bot_name,omitempty"`
	BotColor     string          `json:"bot_color,omitempty"`
	BotShape     string          `json:"bot_shape,omitempty"`
	Decision     string          `json:"decision,omitempty"`
	SharedBotID  string          `json:"shared_bot_id,omitempty"`
	Permissions  string          `json:"permissions,omitempty"` // comma-separated: "send" or "send,delegate"
	Topic        string          `json:"topic,omitempty"`       // done | blocked | progress | question | artifact | info | reply
	ExpectsReply bool            `json:"expects_reply,omitempty"`
	Hop          int             `json:"hop,omitempty"`
	RoomID       string          `json:"room_id,omitempty"`
	RoomName     string          `json:"room_name,omitempty"`
	SharedBots   []CollabBotMeta `json:"shared_bots,omitempty"`
	Files        []CollabFileRef `json:"files,omitempty"`
}

// EffectiveSharedBots returns SharedBots if populated, falling back to the legacy
// single-bot fields for backward compatibility.
func (p CollabMsgPayload) EffectiveSharedBots() []CollabBotMeta {
	if len(p.SharedBots) > 0 {
		out := make([]CollabBotMeta, 0, len(p.SharedBots))
		for _, b := range p.SharedBots {
			if b.BotID != "" {
				out = append(out, b)
			}
		}
		return out
	}
	if p.SharedBotID != "" {
		return []CollabBotMeta{{
			BotID:  p.SharedBotID,
			Name:   p.BotName,
			Color:  p.BotColor,
			Shape:  p.BotShape,
			Status: p.State,
		}}
	}
	return nil
}

func (CollabMsgPayload) PayloadTopic() Topic { return TopicCollab }

// DocGroupEventPayload carries document group federation events.
type DocGroupEventPayload struct {
	GroupID      string `json:"group_id,omitempty"`
	GroupName    string `json:"group_name,omitempty"`
	DocToken     string `json:"doc_token,omitempty"`
	Action       string `json:"action,omitempty"`
	ActorContact string `json:"actor_contact,omitempty"`
	OriginURL    string `json:"origin_url,omitempty"`
	Secret       string `json:"secret,omitempty"`
	Muted        bool   `json:"muted,omitempty"`
}

func (DocGroupEventPayload) PayloadTopic() Topic { return TopicDocGroup }

// RemoteControlEventPayload carries remote-control control-plane events.
type RemoteControlEventPayload struct {
	GrantID           string `json:"grant_id,omitempty"`
	Permission        string `json:"permission,omitempty"` // view | control
	Action            string `json:"action,omitempty"`
	TargetMachineName string `json:"target_machine_name,omitempty"`
	ExpiresAt         string `json:"expires_at,omitempty"`
	StreamTicket      string `json:"stream_ticket,omitempty"`
	RelayURL          string `json:"relay_url,omitempty"`
	RoomID            string `json:"room_id,omitempty"`
	HostTicket        string `json:"host_ticket,omitempty"`
	TLSCertSHA256     string `json:"tls_cert_sha256,omitempty"`
	RelayName         string `json:"relay_name,omitempty"`
}

func (RemoteControlEventPayload) PayloadTopic() Topic { return TopicRemoteControl }

// AgentShareModel describes one exposed model in an Agent Share event.
type AgentShareModel struct {
	ModelID     string `json:"model_id"`
	DisplayName string `json:"display_name,omitempty"`
}

// AgentShareEventPayload carries Agent Share lifecycle and token/model events.
type AgentShareEventPayload struct {
	ShareID      string            `json:"share_id,omitempty"`
	EventType    string            `json:"event_type,omitempty"`
	ProviderName string            `json:"provider_name,omitempty"`
	TokenRef     string            `json:"token_ref,omitempty"`
	DirectURL    string            `json:"direct_url,omitempty"`
	Note         string            `json:"note,omitempty"`
	Models       []AgentShareModel `json:"models,omitempty"`
}

func (AgentShareEventPayload) PayloadTopic() Topic { return TopicAgentShare }

// AssetShareEventPayload carries knowledge/workspace/digital asset share events.
type AssetShareEventPayload struct {
	AssetKind       string `json:"asset_kind,omitempty"` // knowledge | workspace | digital_asset
	AssetID         string `json:"asset_id,omitempty"`
	Title           string `json:"title,omitempty"`
	VisibilityScope string `json:"visibility_scope,omitempty"`
	GrantID         string `json:"grant_id,omitempty"`
	ExpiresAt       string `json:"expires_at,omitempty"`
}

func (AssetShareEventPayload) PayloadTopic() Topic { return TopicAssetShare }

// AuthzEventPayload carries generic cross-Hub permission events.
type AuthzEventPayload struct {
	PermissionKey string `json:"permission_key,omitempty"`
	SubjectType   string `json:"subject_type,omitempty"`
	SubjectID     string `json:"subject_id,omitempty"`
	Effect        string `json:"effect,omitempty"` // allow | deny | revoke
	ExpiresAt     string `json:"expires_at,omitempty"`
}

func (AuthzEventPayload) PayloadTopic() Topic { return TopicAuthz }

// FeatureEventPayload carries cross-Hub feature flag sync/probe events.
type FeatureEventPayload struct {
	FeatureKey string `json:"feature_key,omitempty"`
	Enabled    bool   `json:"enabled,omitempty"`
	Version    int64  `json:"version,omitempty"`
}

func (FeatureEventPayload) PayloadTopic() Topic { return TopicFeature }

// NotifyEventPayload carries cross-Hub notification aggregation events.
type NotifyEventPayload struct {
	Category  string `json:"category,omitempty"`
	Title     string `json:"title,omitempty"`
	Body      string `json:"body,omitempty"`
	TargetRef string `json:"target_ref,omitempty"`
}

func (NotifyEventPayload) PayloadTopic() Topic { return TopicNotify }

// FileGrantPayload carries file/asset grant metadata and tickets.
type FileGrantPayload struct {
	GrantID     string   `json:"grant_id,omitempty"`
	TicketToken string   `json:"ticket_token,omitempty"`
	AssetKind   string   `json:"asset_kind,omitempty"`
	AssetID     string   `json:"asset_id,omitempty"`
	FileID      string   `json:"file_id,omitempty"`
	Name        string   `json:"name,omitempty"`
	MIME        string   `json:"mime,omitempty"`
	SHA256      string   `json:"sha256,omitempty"`
	SizeBytes   int64    `json:"size_bytes,omitempty"`
	ExpiresAt   string   `json:"expires_at,omitempty"`
	DirectURLs  []string `json:"direct_urls,omitempty"`
	RelayURL    string   `json:"relay_url,omitempty"`
}

func (FileGrantPayload) PayloadTopic() Topic { return TopicFile }

// DataStreamOpenPayload instructs a NAT source Hub to push a byte range to HubCenter.
type DataStreamOpenPayload struct {
	GrantID         string `json:"grant_id"`
	StreamSessionID string `json:"stream_session_id"`
	UploadToken     string `json:"upload_token"`
	Range           string `json:"range,omitempty"`
	UploadURL       string `json:"upload_url,omitempty"`
	AssetKind       string `json:"asset_kind,omitempty"`
	AssetID         string `json:"asset_id,omitempty"`
}

func (DataStreamOpenPayload) PayloadTopic() Topic { return TopicFile }

// DirectoryCandidate represents one Hub/user match for a contact lookup.
type DirectoryCandidate struct {
	Address     BusAddress `json:"address"`
	HubName     string     `json:"hub_name,omitempty"`
	DisplayName string     `json:"display_name,omitempty"`
}

// DirectoryResolvePayload carries lookup input or matching candidates.
type DirectoryResolvePayload struct {
	Contact     string               `json:"contact,omitempty"`
	ContactHash string               `json:"contact_hash,omitempty"`
	Candidates  []DirectoryCandidate `json:"candidates,omitempty"`
}

func (DirectoryResolvePayload) PayloadTopic() Topic { return TopicDirectory }

// CenterControlPayload carries HubCenter -> Hub management RPC payloads.
type CenterControlPayload struct {
	Action    string `json:"action,omitempty"`
	Email     string `json:"email,omitempty"`
	TenantID  string `json:"tenant_id,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Token     string `json:"token,omitempty"`
	Exists    bool   `json:"exists,omitempty"`
	OK        bool   `json:"ok,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

func (CenterControlPayload) PayloadTopic() Topic { return TopicCenterControl }

// DeliveryFailedPayload notifies the source Hub when an envelope expires or dead-letters.
type DeliveryFailedPayload struct {
	FailedEnvelopeID string `json:"failed_envelope_id"`
	FailedTopic      Topic  `json:"failed_topic"`
	FailedKind       string `json:"failed_kind"`
	State            string `json:"state"`
	ErrorCode        string `json:"error_code,omitempty"`
	ErrorMsg         string `json:"error_msg,omitempty"`
}

func (DeliveryFailedPayload) PayloadTopic() Topic { return TopicBusSystem }

// WireEnvelope is the temporary JSON network serialization format for HTTP transport.
type WireEnvelope struct {
	EnvelopeID    string          `json:"envelope_id"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	Topic         Topic           `json:"topic"`
	Kind          string          `json:"kind"`
	ScopeID       string          `json:"scope_id,omitempty"`
	OrderingKey   string          `json:"ordering_key,omitempty"`
	From          BusAddress      `json:"from"`
	To            BusAddress      `json:"to"`
	ReplyTo       string          `json:"reply_to,omitempty"`
	Seq           int64           `json:"seq,omitempty"`
	TTLSec        int             `json:"ttl_sec,omitempty"`
	Priority      int             `json:"priority,omitempty"`
	CreatedAt     string          `json:"created_at,omitempty"`
	SchemaVersion int             `json:"schema_version,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// MarshalWire converts a BusEnvelope into its HTTP wire representation and enforces the 64 KiB cap.
func MarshalWire(env BusEnvelope) (WireEnvelope, error) {
	w := WireEnvelope{
		EnvelopeID:    env.EnvelopeID,
		CorrelationID: env.CorrelationID,
		Topic:         env.Topic,
		Kind:          env.Kind,
		ScopeID:       env.ScopeID,
		OrderingKey:   env.OrderingKey,
		From:          env.From,
		To:            env.To,
		ReplyTo:       env.ReplyTo,
		Seq:           env.Seq,
		TTLSec:        env.TTLSec,
		Priority:      env.Priority,
		SchemaVersion: env.SchemaVersion,
	}
	if !env.CreatedAt.IsZero() {
		w.CreatedAt = env.CreatedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
	}
	if env.Payload != nil {
		raw, err := json.Marshal(env.Payload)
		if err != nil {
			return WireEnvelope{}, fmt.Errorf("marshal payload: %w", err)
		}
		if len(raw) > MaxEnvelopePayloadBytes {
			return WireEnvelope{}, NewBusError(ErrCodePayloadTooLarge, fmt.Sprintf("payload %d bytes exceeds %d limit", len(raw), MaxEnvelopePayloadBytes))
		}
		w.Payload = raw
	}
	return w, nil
}

// UnmarshalWire decodes a WireEnvelope into a strongly-typed BusEnvelope.
func UnmarshalWire(w WireEnvelope) (BusEnvelope, error) {
	if len(w.Payload) > MaxEnvelopePayloadBytes {
		return BusEnvelope{}, NewBusError(ErrCodePayloadTooLarge, fmt.Sprintf("payload %d bytes exceeds %d limit", len(w.Payload), MaxEnvelopePayloadBytes))
	}
	env := BusEnvelope{
		EnvelopeID:    w.EnvelopeID,
		CorrelationID: w.CorrelationID,
		Topic:         w.Topic,
		Kind:          w.Kind,
		ScopeID:       w.ScopeID,
		OrderingKey:   w.OrderingKey,
		From:          w.From,
		To:            w.To,
		ReplyTo:       w.ReplyTo,
		Seq:           w.Seq,
		TTLSec:        w.TTLSec,
		Priority:      w.Priority,
		SchemaVersion: w.SchemaVersion,
	}
	if w.CreatedAt != "" {
		if t, err := parseRFC3339(w.CreatedAt); err == nil {
			env.CreatedAt = t
		}
	}
	if len(w.Payload) > 0 && string(w.Payload) != "null" {
		p, err := DecodePayload(w.Topic, w.Kind, w.Payload)
		if err != nil {
			return BusEnvelope{}, err
		}
		env.Payload = p
	}
	return env, nil
}

// DecodePayload decodes raw JSON bytes into the strongly-typed Payload for topic/kind.
func DecodePayload(topic Topic, kind string, raw []byte) (Payload, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if kind == KindDataStreamOpen {
		var p DataStreamOpenPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	}
	switch topic {
	case TopicCollab:
		var p CollabMsgPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicDocGroup:
		var p DocGroupEventPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicRemoteControl:
		var p RemoteControlEventPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicAgentShare:
		var p AgentShareEventPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicAssetShare:
		var p AssetShareEventPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicAuthz:
		var p AuthzEventPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicFeature:
		var p FeatureEventPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicNotify:
		var p NotifyEventPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicFile:
		var p FileGrantPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicDirectory:
		var p DirectoryResolvePayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicCenterControl:
		var p CenterControlPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	case TopicBusSystem:
		var p DeliveryFailedPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return p, nil
	default:
		return nil, NewBusError(ErrCodeInvalidInput, fmt.Sprintf("unknown topic %q", topic))
	}
}
