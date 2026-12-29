package notification

import "time"

// Category represents the notification category.
type Category string

const (
	CategorySystemAnnouncement Category = "system_announcement"
	CategoryFeatureUpdate      Category = "feature_update"
	CategorySecurityAlert      Category = "security_alert"
	CategoryMaintenance        Category = "maintenance"
	CategoryCustom             Category = "custom"
)

// ValidCategory returns true if the category is one of the known values.
func ValidCategory(c Category) bool {
	switch c {
	case CategorySystemAnnouncement, CategoryFeatureUpdate, CategorySecurityAlert, CategoryMaintenance, CategoryCustom:
		return true
	}
	return false
}

// Priority represents the notification priority level.
type Priority string

const (
	PriorityNormal    Priority = "normal"
	PriorityImportant Priority = "important"
	PriorityUrgent    Priority = "urgent"
)

// ValidPriority returns true if the priority is one of the known values.
func ValidPriority(p Priority) bool {
	switch p {
	case PriorityNormal, PriorityImportant, PriorityUrgent:
		return true
	}
	return false
}

// AudienceType represents who should receive the notification.
type AudienceType string

const (
	AudienceAll        AudienceType = "all"
	AudienceTenant     AudienceType = "tenant"
	AudienceDepartment AudienceType = "department"
	AudienceUser       AudienceType = "user"
)

// ValidAudienceType returns true if the audience type is one of the known values.
func ValidAudienceType(a AudienceType) bool {
	switch a {
	case AudienceAll, AudienceTenant, AudienceDepartment, AudienceUser:
		return true
	}
	return false
}

// Status represents the notification lifecycle state.
type Status string

const (
	StatusDraft     Status = "draft"
	StatusPublished Status = "published"
	StatusExpired   Status = "expired"
	StatusRevoked   Status = "revoked"
)

// SourceCompanionGroupInvite marks the delivery notice for a reading-group
// invitation. It is raised by the companion module rather than by an admin, so
// the admin console excludes it.
const SourceCompanionGroupInvite = "companion_group_invite"

// SourceCompanionShare marks the delivery notice for a document shared with a
// person or a reading group. SourceID is the share token.
const SourceCompanionShare = "companion_share"

// SourceCompanionGroupDigest is the one merged notice a new reading-group
// member gets for the documents shared before they joined. SourceID is
// "<group id>:<user id>".
const SourceCompanionGroupDigest = "companion_group_digest"

// SourceCompanionHostTransfer is the actionable request to the nominated host.
// SourceCompanionHostTransferNotice is the informational copy for participants.
const SourceCompanionHostTransfer = "companion_host_transfer"
const SourceCompanionHostTransferNotice = "companion_host_transfer_notice"

// Remote-control notices are raised by the desktop task list, not by an admin.
// SourceRemoteControlInvite is the accept / reject / ignore request.
// SourceRemoteControlNotice tells the controlled machine that access is active.
// SourceRemoteControlResult tells the inviter about accept, reject, revoke, or expiry.
const SourceRemoteControlInvite = "remote_control_invite"
const SourceRemoteControlNotice = "remote_control_notice"
const SourceRemoteControlResult = "remote_control_result"

// SourceBotCollabInvite is the friendly-user collaboration invitation delivered
// to the invitee's bell; SourceBotCollabResult tells the inviter how the
// invitee answered (accept / reject / ignore).
const SourceBotCollabInvite = "bot_collab_invite"
const SourceBotCollabResult = "bot_collab_result"

// SourceBotCollabMessage tells a person that a message arrived in one of
// their collaboration threads. SourceID is "<note id>:<recipient user id>".
const SourceBotCollabMessage = "bot_collab_message"

// Agent Share notices are raised by the Agent Share module, not by an admin.
// SourceAgentShareRequest is the accept / reject / ignore request sent to the provider.
// SourceAgentShareResult tells the requester about accept or reject.
// SourceAgentShareRevoked tells the requester that the provider deleted/disabled the share.
const SourceAgentShareRequest = "agent_share_request"
const SourceAgentShareResult = "agent_share_result"
const SourceAgentShareRevoked = "agent_share_revoked"

// Notification is the core domain model for an admin notification.
type Notification struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Content      string       `json:"content"`
	Category     Category     `json:"category"`
	Priority     Priority     `json:"priority"`
	AudienceType AudienceType `json:"audience_type"`
	AudienceIDs  []string     `json:"audience_ids"`
	Status       Status       `json:"status"`
	IMPush       bool         `json:"im_push"`
	// Pinned marks a 置顶消息 that the GUI shows as a floating card above the
	// sidebar status row. PinnedForever marks the ONE permanent pin that stays
	// leftmost in that card; a pinned message is implied.
	Pinned        bool   `json:"pinned"`
	PinnedForever bool   `json:"pinned_forever"`
	LinkURL       string `json:"link_url"`
	ButtonText    string `json:"button_text"`
	// DisplayRepeat is once or many. DisplayCycle is empty, or day, week,
	// month, year. DisplayLimit is how many button presses retire the
	// banner on that computer. Once stores 1. Many stores the admin's
	// count; 0 stays up (永久显示, and a pin stored before the count
	// existed). A positive limit with an empty cycle does not return.
	// A cycle counts inside the current local period and starts over at
	// the next one. Only the floating pinned banner reads them. Default
	// for a new pin is once with no cycle.
	DisplayRepeat string `json:"display_repeat,omitempty"`
	DisplayCycle  string `json:"display_cycle,omitempty"`
	DisplayLimit  int    `json:"display_limit,omitempty"`
	// SourceLang is the language the admin wrote. Locales holds that text plus
	// each translated language. A cascade from HubCenter already carries both,
	// and Hub stores them without translating again.
	SourceLang string                `json:"source_lang,omitempty"`
	Locales    map[string]LocaleCopy `json:"locales,omitempty"`
	Source     string                `json:"source"`
	SourceID   string                `json:"source_id"`
	Actions    []NotificationAction  `json:"actions,omitempty"`
	ActionState *NotificationActionState `json:"action_state,omitempty"`
	CreatedBy  string                `json:"created_by"`
	PublishAt  *time.Time            `json:"publish_at,omitempty"`
	ExpireAt   *time.Time            `json:"expire_at,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
	UpdatedAt  time.Time             `json:"updated_at"`
}

// SubsystemSources lists every non-admin Hub subsystem notification source so
// admin consoles can exclude them uniformly without missing newly added modules.
var SubsystemSources = []string{
	SourceCompanionGroupInvite,
	SourceCompanionShare,
	SourceCompanionGroupDigest,
	SourceCompanionHostTransfer,
	SourceCompanionHostTransferNotice,
	SourceRemoteControlInvite,
	SourceRemoteControlNotice,
	SourceRemoteControlResult,
	SourceBotCollabInvite,
	SourceBotCollabResult,
	SourceBotCollabMessage,
	SourceAgentShareRequest,
	SourceAgentShareResult,
	SourceAgentShareRevoked,
}

// DefaultPinnedButtonText is the Simplified Chinese label used when an admin
// publishes a pinned message without naming its action button. Other source
// languages use DefaultPinnedButtonForLang.
const DefaultPinnedButtonText = "查看详情"

// CreateRequest is the input for creating a new notification.
type CreateRequest struct {
	Title        string       `json:"title"`
	Content      string       `json:"content"`
	Category     Category     `json:"category"`
	Priority     Priority     `json:"priority"`
	AudienceType AudienceType `json:"audience_type"`
	AudienceIDs  []string     `json:"audience_ids"`
	IMPush       bool         `json:"im_push"`
	// Pinned / PinnedForever / LinkURL / ButtonText carry the pinned-message
	// card fields. An empty ButtonText on a pin becomes the source language's
	// "View details" label.
	Pinned        bool   `json:"pinned"`
	PinnedForever bool   `json:"pinned_forever"`
	LinkURL       string `json:"link_url"`
	ButtonText    string `json:"button_text"`
	// DisplayRepeat / DisplayCycle / DisplayLimit are the floating-banner
	// schedule. Empty repeat on a pin becomes once. Once stores a limit
	// of 1. Many stores 1..999 clicks, or 0 to stay up (永久显示). An
	// omitted limit is 0. Empty cycle with a positive limit does not
	// return after those clicks. day/week/month/year recounts next period.
	DisplayRepeat string `json:"display_repeat,omitempty"`
	DisplayCycle  string `json:"display_cycle,omitempty"`
	DisplayLimit  int    `json:"display_limit,omitempty"`
	// SourceLang is the language of Title and Content. TargetLangs are the
	// languages to store; the default is all four desktop languages. Locales,
	// when already filled, is stored as-is and is not translated again.
	SourceLang  string                `json:"source_lang,omitempty"`
	TargetLangs []string              `json:"target_langs,omitempty"`
	Locales     map[string]LocaleCopy `json:"locales,omitempty"`
	// Actions declares cross-client interactive actions (confirm/accept/reject/open/etc.).
	Actions   []NotificationAction `json:"actions,omitempty"`
	CreatedBy string               `json:"created_by"`
	PublishAt *time.Time           `json:"publish_at,omitempty"`
	ExpireAt  *time.Time           `json:"expire_at,omitempty"`
	// Source and SourceID tag a notice raised by another Hub subsystem instead
	// of by an admin. They default to "hub" and "" for admin notices.
	Source   string `json:"source,omitempty"`
	SourceID string `json:"source_id,omitempty"`
}

// CascadeRequest is the input from HubCenter cascade push.
type CascadeRequest struct {
	Action         string        `json:"action,omitempty"`
	Notification   *Notification `json:"notification,omitempty"`
	NotificationID string        `json:"notification_id,omitempty"`
}

// ClientNotification is the view returned to GUI clients.
type ClientNotification struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Category  string `json:"category"`
	Priority  string `json:"priority"`
	IsRead    bool   `json:"is_read"`
	CreatedAt string `json:"created_at"`
	// Pinned-card fields. LinkURL/ButtonText drive the floating banner's
	// action button; a pinned row keeps them even when already read.
	Pinned        bool   `json:"pinned,omitempty"`
	PinnedForever bool   `json:"pinned_forever,omitempty"`
	LinkURL       string `json:"link_url,omitempty"`
	ButtonText    string `json:"button_text,omitempty"`
	// DisplayRepeat is once or many. DisplayCycle is empty or a period.
	// DisplayLimit is the click count that retires the banner. Once is 1.
	// Many is the stored count, or 0 when the banner stays up (永久显示,
	// including a pin stored before the count existed). Omitted on
	// notices that are not pinned. An upgraded hub sends many for a pin
	// stored before the columns existed.
	DisplayRepeat string                `json:"display_repeat,omitempty"`
	DisplayCycle  string                `json:"display_cycle,omitempty"`
	DisplayLimit  int                   `json:"display_limit,omitempty"`
	SourceLang    string                `json:"source_lang,omitempty"`
	Locales       map[string]LocaleCopy `json:"locales,omitempty"`
	// Source and SourceID let a client recognize a notice raised by a Hub
	// subsystem, such as a reading-group invitation, and act on it.
	Source      string                   `json:"source,omitempty"`
	SourceID    string                   `json:"source_id,omitempty"`
	Actions     []NotificationAction     `json:"actions,omitempty"`
	ActionState *NotificationActionState `json:"action_state,omitempty"`
}

// NotificationPushPayload is the payload for WebSocket notification.push envelope.
// Action values:
//   - "new":      a newly published notification (Notification populated, stripped of audience_ids)
//   - "revoke":   a notification was revoked (NotifID + optional Pinned flag)
//   - "update":   cross-client action outcome sync (NotifID + ActionState + IsRead)
//   - "read":     cross-client read receipt sync (NotifID)
//   - "read_all": cross-client mark-all-read sync
type NotificationPushPayload struct {
	Action       string                   `json:"action"`                    // "new" | "revoke" | "update" | "read" | "read_all"
	Notification *Notification            `json:"notification,omitempty"`    // action=new
	NotifID      string                   `json:"notification_id,omitempty"` // action=revoke|update|read
	Pinned       bool                     `json:"pinned,omitempty"`          // action=revoke: true only when a pinned notice was revoked
	ActionState  *NotificationActionState `json:"action_state,omitempty"`    // action=update
	IsRead       bool                     `json:"is_read,omitempty"`         // action=update|read
}

// ReadStats holds delivery/read statistics for a notification.
type ReadStats struct {
	TotalPush int     `json:"total_push"`
	ReadCount int     `json:"read_count"`
	ReadRate  float64 `json:"read_rate"`
}

// ListFilter defines the filtering criteria for listing notifications.
type ListFilter struct {
	Status   Status
	Category Category
	Offset   int
	Limit    int
	// ExcludeSources hides notices raised by a Hub subsystem. The admin console
	// lists admin-created notices only.
	ExcludeSources []string
}
