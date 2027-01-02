package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// ErrMoveTarget is a move that cannot run: the srv the admin picked is not
// there, or the Hub cannot sign in to it.
var ErrMoveTarget = errors.New("目标 maclawsrv 不可用")

// ErrBotMoved is a move that lost the race: somebody else moved the bot
// while this move was creating its instance on the target srv.
var ErrBotMoved = errors.New("这个 MBot 已经被别人迁移了")

// SrvTarget is one MaClawSrv a bot can run on. The admin moves a bot
// between them from the bot list.
type SrvTarget struct {
	// ID is the node id whose srv this is. Empty is the tenant's public
	// MaClawSrv.
	ID string `json:"id"`
	// Name is what the admin recognizes the srv by.
	Name string `json:"name"`
	// Kind is "public" or "node".
	Kind string `json:"kind"`
	// Ready means the Hub can reach that srv with what it has on file: the
	// admin secret is known and, for a node, its link is up. A srv that is
	// not ready cannot take a bot, so the panel does not offer it.
	Ready bool `json:"ready"`
}

// MoveBotResult is what one move did.
type MoveBotResult struct {
	Bot Bot `json:"bot"`
	// FromNodeID and ToNodeID are the srv the bot ran on before and after.
	// Empty is the tenant's public srv.
	FromNodeID string `json:"from_node_id"`
	ToNodeID   string `json:"to_node_id"`
	// FromInstanceID and ToInstanceID are the agent instances. A move
	// creates a new one on the target srv, so these differ.
	FromInstanceID string `json:"from_instance_id"`
	ToInstanceID   string `json:"to_instance_id"`
	// SettingsCarried means the instance settings (the personality, the
	// network route, the desktop kind) came across.
	SettingsCarried bool `json:"settings_carried"`
	// HistoryStays means the conversation history is still on the old srv:
	// the srv cannot seed a session's messages without running the agent.
	HistoryStays bool `json:"history_stays"`
}

// MoveBotToSrv moves one bot to another MaClawSrv.
//
// The bot's agent is an instance on the srv the bot was created on, so a
// move creates that instance again on the target srv and points the bot
// record at it. Pointing the record at another srv without the instance
// would leave the bot without an agent there.
//
// The instance settings travel with the bot; the conversation history does
// not: the srv has no way to seed a session's messages without running the
// agent, so the history stays on the old srv until it is deleted there.
//
// An empty targetNodeID is the tenant's public MaClawSrv.
func (s *Service) MoveBotToSrv(ctx context.Context, tenantID, botID, targetNodeID string) (MoveBotResult, error) {
	tenantID = strings.TrimSpace(tenantID)
	botID = strings.TrimSpace(botID)
	targetNodeID = strings.TrimSpace(targetNodeID)
	if s == nil {
		return MoveBotResult{}, ErrSettingsUnavailable
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return MoveBotResult{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		return MoveBotResult{}, ErrNotFound
	}
	bot := rec.Bots[index]
	if bot.NodeID == targetNodeID {
		// It already runs there: the instance stays where it is.
		return MoveBotResult{
			Bot: bot, FromNodeID: bot.NodeID, ToNodeID: bot.NodeID,
			FromInstanceID: bot.InstanceID, ToInstanceID: bot.InstanceID,
		}, nil
	}
	// The settings of the old instance travel with the bot. A srv that
	// cannot be reached does not stop the move: the bot still has to leave
	// it, and the settings are then rebuilt from what the Hub knows.
	meta := map[string]string{}
	carried := false
	if oldRec, oldToken, tokenErr := s.ownerTokenOn(ctx, tenantID, bot.OwnerUserID, bot.NodeID); tokenErr == nil {
		if settings, readErr := s.readInstanceSettings(ctx, oldRec, oldToken, bot.InstanceID); readErr == nil {
			for key, value := range settings {
				meta[key] = value
			}
			carried = true
		}
	}
	// The target srv has to be reachable and the owner has to exist on it.
	targetRec, targetToken, err := s.ownerTokenOn(ctx, tenantID, bot.OwnerUserID, targetNodeID)
	if err != nil {
		return MoveBotResult{}, fmt.Errorf("%w: %s", ErrMoveTarget, err.Error())
	}
	// The bot keeps its identity on the new srv: the team roster, the
	// personality and the desktop kind are written again with the same
	// values, so the new instance runs the same bot.
	meta["hub_bot"] = "1"
	meta["hub_bot_id"] = bot.ID
	meta["llm_service_group_id"] = botLLMServiceGroupID
	meta["hub_user_id"] = bot.OwnerUserID
	meta["hub_tenant_id"] = tenantID
	// The metadata of the new instance has to match the Hub record, the way
	// the sync of an existing instance does (access.go:1780).
	// The personality comes from the Hub record, not from the old instance:
	// the owner may have rewritten it since that instance was created.
	if style := botStyleInstanceMeta(&rec, bot.ID); len(style) > 0 {
		for key, value := range style {
			meta[key] = value
		}
	} else {
		delete(meta, desktopBotStyleSoulKey)
		delete(meta, desktopBotStyleMemoryKey)
		delete(meta, desktopBotStylePartsKey)
	}
	// The bot is already in the record, so the roster names it once, the
	// same way the roster of a bot created here would.
	if team := botTeamMetadata(&rec, bot.OwnerUserID); team != "" {
		meta[desktopBotTeamMetadataKey] = team
	} else {
		delete(meta, desktopBotTeamMetadataKey)
	}
	// The materials folder is decided the same way it is on create, so the
	// files of this bot stay next to the ones of its owner's other bots.
	var peers []desktop.MaterialPeer
	for _, other := range rec.Bots {
		if other.ID != bot.ID && other.OwnerUserID == bot.OwnerUserID {
			peers = append(peers, desktop.MaterialPeer{ID: other.ID, Name: other.Name})
		}
	}
	if folder := desktop.MaterialsFolder(bot.ID, bot.Name, peers); folder != "" {
		meta[desktopMaterialsMetadataKey] = folder
	} else {
		delete(meta, desktopMaterialsMetadataKey)
	}
	// MaClawSrv gives an isolated bot its own desktop user (and display).
	if botIsolated(bot) {
		meta[desktopBotMetadataKey] = bot.ID
	} else {
		delete(meta, desktopBotMetadataKey)
	}
	if botNone(bot) {
		meta["hub_bot_desktop"] = desktop.BotDesktopModeNone
	} else {
		delete(meta, "hub_bot_desktop")
	}
	// The device class and the last rotation ride with the instance, so a
	// later container open keeps the right kind and rotation.
	if desktop.BotDesktopTypeIsAndroid(bot.DesktopType) || desktop.BotDesktopTypeIsWindows(bot.DesktopType) {
		meta[desktop.BotDesktopTypeMetadataKey] = bot.DesktopType
	} else {
		delete(meta, desktop.BotDesktopTypeMetadataKey)
	}
	if orient := strings.TrimSpace(bot.Orientation); orient != "" {
		meta[desktop.BotDesktopOrientationMetadataKey] = orient
	} else {
		delete(meta, desktop.BotDesktopOrientationMetadataKey)
	}
	body := map[string]any{
		"name":                 bot.Name,
		"description":          bot.Description,
		"allow_invalid_config": true,
		"metadata":             meta,
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := s.doAuth(ctx, targetRec, targetToken, http.MethodPost, "/api/v1/instances", body, &created); err != nil {
		return MoveBotResult{}, fmt.Errorf("%w: %s", ErrMoveTarget, err.Error())
	}
	newInstance := strings.TrimSpace(created.ID)
	if newInstance == "" {
		return MoveBotResult{}, fmt.Errorf("%w: instance id missing", ErrSrv)
	}
	// The record now points at the new srv and the new instance. The write
	// happens under the lock and re-reads the record, so a bot that changed
	// in the meantime is not overwritten.
	s.mu.Lock()
	fresh, err := s.load(ctx, tenantID)
	if err == nil {
		index = indexOf(fresh.Bots, botID)
		switch {
		case index < 0:
			err = ErrNotFound
		case fresh.Bots[index].InstanceID != bot.InstanceID || fresh.Bots[index].NodeID != bot.NodeID:
			// Another move took this bot while this one was creating its
			// instance. That move owns the record now, so this one leaves
			// nothing behind instead of overwriting it.
			err = ErrBotMoved
		default:
			fresh.Bots[index].NodeID = targetNodeID
			fresh.Bots[index].InstanceID = newInstance
			err = s.save(ctx, tenantID, fresh)
		}
	}
	moved := Bot{}
	if err == nil {
		moved = fresh.Bots[index]
	}
	s.mu.Unlock()
	if err != nil {
		// The bot record did not move, so the instance that was created
		// for it is an orphan: remove it instead of leaving it behind.
		s.deleteInstance(ctx, targetRec, targetToken, newInstance)
		return MoveBotResult{}, err
	}
	return MoveBotResult{
		Bot:             moved,
		FromNodeID:      bot.NodeID,
		ToNodeID:        targetNodeID,
		FromInstanceID:  bot.InstanceID,
		ToInstanceID:    newInstance,
		SettingsCarried: carried,
		HistoryStays:    strings.TrimSpace(bot.InstanceID) != "",
	}, nil
}

// readInstanceSettings reads the settings one instance keeps on its srv:
// the metadata map that names the bot, its personality and its desktop.
func (s *Service) readInstanceSettings(ctx context.Context, rec record, token, instanceID string) (map[string]string, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return nil, ErrNotFound
	}
	var out struct {
		ID       string            `json:"id"`
		Metadata map[string]string `json:"metadata"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID)
	if err := s.doAuth(ctx, rec, token, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Metadata == nil {
		out.Metadata = map[string]string{}
	}
	return out.Metadata, nil
}

// deleteInstance removes an instance the Hub created but cannot use. A
// failure is not worth stopping the move for: the instance is inert.
func (s *Service) deleteInstance(ctx context.Context, rec record, token, instanceID string) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID)
	_ = s.doAuth(ctx, rec, token, http.MethodDelete, path, nil, nil)
}
