package notification

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/guinav"
)

// ActionStyle controls the visual emphasis of a notification action button across clients.
type ActionStyle string

const (
	ActionStylePrimary   ActionStyle = "primary"
	ActionStyleSecondary ActionStyle = "secondary"
	ActionStyleDanger    ActionStyle = "danger"
	ActionStyleGhost     ActionStyle = "ghost"
)

// ValidActionStyle returns true if s is a recognized button style.
func ValidActionStyle(s ActionStyle) bool {
	switch s {
	case ActionStylePrimary, ActionStyleSecondary, ActionStyleDanger, ActionStyleGhost:
		return true
	}
	return false
}

// ActionKind defines how clients execute a notification action.
type ActionKind string

const (
	// ActionKindCallback invokes POST /api/v1/notifications/{id}/actions/{action_id} on the Hub.
	ActionKindCallback ActionKind = "callback"
	// ActionKindOpenURL opens Target in the client's browser (http/https only).
	ActionKindOpenURL ActionKind = "open_url"
	// ActionKindNav navigates inside the client app using a canonical maclaw://nav link.
	ActionKindNav ActionKind = "nav"
	// ActionKindClientEvent dispatches a named client capability/event identified by Target.
	ActionKindClientEvent ActionKind = "client_event"
)

// ValidActionKind returns true if k is a recognized execution kind.
func ValidActionKind(k ActionKind) bool {
	switch k {
	case ActionKindCallback, ActionKindOpenURL, ActionKindNav, ActionKindClientEvent:
		return true
	}
	return false
}

// NotificationAction describes a single declarative, cross-client interactive action
// attached to a notification. Stored in the normalized admin_notification_actions table.
type NotificationAction struct {
	ID          string      `json:"id"`
	Label       string      `json:"label"`
	Style       ActionStyle `json:"style,omitempty"`
	Kind        ActionKind  `json:"kind,omitempty"`
	Target      string      `json:"target,omitempty"`
	ConfirmText string      `json:"confirm_text,omitempty"`
	SortOrder   int         `json:"sort_order,omitempty"`
}

// NotificationActionState records the resolved outcome of an interactive notification
// so every connected client (desktop, companion, mobile, web) renders consistent state.
type NotificationActionState struct {
	ActionID      string `json:"action_id"`
	Status        string `json:"status"` // "completed" | "failed"
	ResultMessage string `json:"result_message,omitempty"`
	ActedBy       string `json:"acted_by,omitempty"`
	ActedAt       string `json:"acted_at,omitempty"`
}

// ActionExecutionRequest carries normalized input for a server-side notification action callback.
type ActionExecutionRequest struct {
	Notification *Notification
	Action       NotificationAction
	MachineID    string
	UserID       string
	Params       map[string]any
}

// ActionOutcome is returned by a registered ActionHandler after executing an action.
type ActionOutcome struct {
	// Status defaults to "completed" when empty.
	Status string `json:"status,omitempty"`
	// ResultMessage is a human-readable confirmation displayed across clients.
	ResultMessage string `json:"result_message,omitempty"`
	// Revoke, when true, revokes the notification after recording the outcome.
	Revoke bool `json:"revoke,omitempty"`
	// MarkRead defaults to true when unset (handled by Service.ExecuteAction).
	KeepUnread bool `json:"keep_unread,omitempty"`
	// FollowupTarget optionally instructs the invoking client to navigate or open a target.
	FollowupTarget string `json:"followup_target,omitempty"`
}

// ActionHandler executes a server-side callback action for a notification source.
type ActionHandler func(ctx context.Context, req ActionExecutionRequest) (ActionOutcome, error)

const maxNotificationActions = 8

// NormalizeActions validates and normalizes a slice of declarative notification actions.
func NormalizeActions(actions []NotificationAction) ([]NotificationAction, error) {
	if len(actions) == 0 {
		return nil, nil
	}
	if len(actions) > maxNotificationActions {
		return nil, fmt.Errorf("actions exceeds maximum of %d items", maxNotificationActions)
	}
	seen := make(map[string]struct{}, len(actions))
	out := make([]NotificationAction, 0, len(actions))
	for i, a := range actions {
		id := strings.TrimSpace(a.ID)
		if id == "" {
			return nil, fmt.Errorf("action[%d].id is required", i)
		}
		if utf8.RuneCountInString(id) > 64 {
			return nil, fmt.Errorf("action[%d].id exceeds 64 characters", i)
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("duplicate action id %q", id)
		}
		seen[id] = struct{}{}

		label := strings.TrimSpace(a.Label)
		if label == "" {
			return nil, fmt.Errorf("action %q label is required", id)
		}
		if utf8.RuneCountInString(label) > 40 {
			return nil, fmt.Errorf("action %q label exceeds 40 characters", id)
		}

		style := ActionStyle(strings.TrimSpace(string(a.Style)))
		if style == "" {
			style = ActionStyleSecondary
		}
		if !ValidActionStyle(style) {
			return nil, fmt.Errorf("action %q invalid style %q", id, style)
		}

		kind := ActionKind(strings.TrimSpace(string(a.Kind)))
		if kind == "" {
			kind = ActionKindCallback
		}
		if !ValidActionKind(kind) {
			return nil, fmt.Errorf("action %q invalid kind %q", id, kind)
		}

		target := strings.TrimSpace(a.Target)
		if utf8.RuneCountInString(target) > 500 {
			return nil, fmt.Errorf("action %q target exceeds 500 characters", id)
		}
		switch kind {
		case ActionKindOpenURL:
			if target == "" {
				return nil, fmt.Errorf("action %q target is required for open_url", id)
			}
			canonical, ok := guinav.Canonical(target)
			if !ok || !(strings.HasPrefix(strings.ToLower(canonical), "http://") || strings.HasPrefix(strings.ToLower(canonical), "https://")) {
				return nil, fmt.Errorf("action %q target must be an http(s) URL", id)
			}
			target = canonical
		case ActionKindNav:
			if target == "" {
				return nil, fmt.Errorf("action %q target is required for nav", id)
			}
			canonical, ok := guinav.Canonical(target)
			if !ok || !strings.HasPrefix(strings.ToLower(canonical), "maclaw://nav") {
				return nil, fmt.Errorf("action %q target must be a maclaw://nav link", id)
			}
			target = canonical
		case ActionKindClientEvent:
			if target == "" {
				return nil, fmt.Errorf("action %q target is required for client_event", id)
			}
		}

		confirmText := strings.TrimSpace(a.ConfirmText)
		if utf8.RuneCountInString(confirmText) > 200 {
			return nil, fmt.Errorf("action %q confirm_text exceeds 200 characters", id)
		}

		sortOrder := a.SortOrder
		if sortOrder == 0 {
			sortOrder = i + 1
		}

		out = append(out, NotificationAction{
			ID:          id,
			Label:       label,
			Style:       style,
			Kind:        kind,
			Target:      target,
			ConfirmText: confirmText,
			SortOrder:   sortOrder,
		})
	}
	return out, nil
}

// DefaultActionsForSource returns canonical declarative actions for built-in interactive
// Hub notification sources when explicit actions were not stored on the row.
// This ensures all clients (desktop, companion, mobile, web) share one uniform action model.
func DefaultActionsForSource(source, sourceID string) []NotificationAction {
	switch strings.TrimSpace(source) {
	case SourceCompanionGroupInvite:
		return []NotificationAction{
			{ID: "accept", Label: "接受", Style: ActionStylePrimary, Kind: ActionKindCallback, SortOrder: 1},
			{ID: "decline", Label: "拒绝", Style: ActionStyleSecondary, Kind: ActionKindCallback, SortOrder: 2},
			{ID: "ignore", Label: "忽略", Style: ActionStyleGhost, Kind: ActionKindCallback, SortOrder: 3},
		}
	case SourceCompanionShare:
		if strings.TrimSpace(sourceID) == "" {
			return nil
		}
		return []NotificationAction{
			{ID: "open", Label: "打开", Style: ActionStylePrimary, Kind: ActionKindClientEvent, Target: "companion:open_share", SortOrder: 1},
		}
	case SourceCompanionGroupDigest:
		return []NotificationAction{
			{ID: "open_library", Label: "确认", Style: ActionStylePrimary, Kind: ActionKindClientEvent, Target: "companion:open_library", SortOrder: 1},
		}
	case SourceCompanionHostTransfer:
		return []NotificationAction{
			{ID: "accept", Label: "接受", Style: ActionStylePrimary, Kind: ActionKindCallback, SortOrder: 1},
			{ID: "decline", Label: "拒绝", Style: ActionStyleSecondary, Kind: ActionKindCallback, SortOrder: 2},
		}
	case SourceRemoteControlInvite:
		return []NotificationAction{
			{ID: "accept", Label: "接受", Style: ActionStylePrimary, Kind: ActionKindCallback, SortOrder: 1},
			{ID: "decline", Label: "拒绝", Style: ActionStyleSecondary, Kind: ActionKindCallback, SortOrder: 2},
			{ID: "ignore", Label: "忽略", Style: ActionStyleGhost, Kind: ActionKindCallback, SortOrder: 3},
		}
	case SourceRemoteControlNotice:
		return []NotificationAction{
			{ID: "end", Label: "结束远控", Style: ActionStyleDanger, Kind: ActionKindCallback, ConfirmText: "确定立即结束当前远控会话？", SortOrder: 1},
		}
	case SourceBotCollabInvite:
		return []NotificationAction{
			{ID: "accept", Label: "接受", Style: ActionStylePrimary, Kind: ActionKindCallback, SortOrder: 1},
			{ID: "reject", Label: "拒绝", Style: ActionStyleSecondary, Kind: ActionKindCallback, SortOrder: 2},
			{ID: "ignore", Label: "忽略", Style: ActionStyleGhost, Kind: ActionKindCallback, SortOrder: 3},
		}
	case SourceBotCollabMessage:
		return []NotificationAction{
			{ID: "open_chat", Label: "打开协作会话", Style: ActionStylePrimary, Kind: ActionKindClientEvent, Target: "bot_collab:open_chat", SortOrder: 1},
		}
	case SourceAgentShareRequest:
		return []NotificationAction{
			{ID: "accept", Label: "接受", Style: ActionStylePrimary, Kind: ActionKindCallback, SortOrder: 1},
			{ID: "reject", Label: "拒绝", Style: ActionStyleSecondary, Kind: ActionKindCallback, SortOrder: 2},
			{ID: "ignore", Label: "忽略", Style: ActionStyleGhost, Kind: ActionKindCallback, SortOrder: 3},
		}
	default:
		return nil
	}
}

func cloneNotificationActions(in []NotificationAction) []NotificationAction {
	if len(in) == 0 {
		return nil
	}
	out := make([]NotificationAction, len(in))
	copy(out, in)
	return out
}

func cloneActionState(in *NotificationActionState) *NotificationActionState {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}
