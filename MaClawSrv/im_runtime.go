package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/audioconv"
	"github.com/RapidAI/CodeClaw/corelib/lansenger"
	"github.com/RapidAI/CodeClaw/corelib/qqbot"
	"github.com/RapidAI/CodeClaw/corelib/slack"
	"github.com/RapidAI/CodeClaw/corelib/telegram"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
)

const srvIMSessionAgent = "default"

const srvRuntimeIdentitySyncInterval = 5 * time.Second

type srvIMGateway interface {
	Start(context.Context) error
	Stop() error
	SetStatusCallback(func(string))
}

type srvIMRuntimeStatus struct {
	Status    string    `json:"status"`
	LastError string    `json:"last_error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type srvIMRuntime struct {
	principal          agentservice.Principal
	platform           string
	configKey          string
	gateway            srvIMGateway
	status             srvIMRuntimeStatus
	instanceID         string
	lastIdentitySyncAt time.Time
}

type srvIMGatewayManager struct {
	svc       *agentservice.Service
	aiModels  *srvAIModelManager
	factories map[string]srvIMGatewayFactory

	mu       sync.Mutex
	runtimes map[string]*srvIMRuntime
}

type srvIMGatewayFactory struct {
	ConfigKey func(corelib.AppConfig) (string, bool)
	New       func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway
}

type srvIMIncomingMessage struct {
	Platform      string
	ContactID     string
	Title         string
	Text          string
	ClientEventID string
	MediaType     string
	MediaName     string
	MimeType      string
	MediaData     []byte
	MediaBytes    int
	Extra         map[string]string
	Reply         func(context.Context, string) error
	ReplyMedia    func(context.Context, []byte, string, string, string) error
}

type srvTelegramGateway struct{ *telegram.Gateway }
type srvQQBotGateway struct{ *qqbot.Gateway }
type srvLansengerGateway struct{ *lansenger.Gateway }
type srvSlackGateway struct{ *slack.Gateway }

func (g srvTelegramGateway) SetStatusCallback(cb func(string)) { g.Gateway.SetStatusCallback(cb) }
func (g srvQQBotGateway) SetStatusCallback(cb func(string))    { g.Gateway.SetStatusCallback(cb) }
func (g srvLansengerGateway) SetStatusCallback(cb func(string)) {
	g.Gateway.SetStatusCallback(cb)
}
func (g srvSlackGateway) SetStatusCallback(cb func(string)) { g.Gateway.SetStatusCallback(cb) }

func newSrvIMGatewayManager(svc *agentservice.Service, aiModels ...*srvAIModelManager) *srvIMGatewayManager {
	var mgr *srvAIModelManager
	if len(aiModels) > 0 {
		mgr = aiModels[0]
	}
	m := &srvIMGatewayManager{svc: svc, aiModels: mgr, runtimes: map[string]*srvIMRuntime{}}
	m.factories = map[string]srvIMGatewayFactory{
		"telegram":  {ConfigKey: srvTelegramRuntimeConfigKey, New: newSrvTelegramRuntimeGateway},
		"qq":        {ConfigKey: srvQQRuntimeConfigKey, New: newSrvQQRuntimeGateway},
		"lansenger": {ConfigKey: srvLansengerRuntimeConfigKey, New: newSrvLansengerRuntimeGateway},
		"slack":     {ConfigKey: srvSlackRuntimeConfigKey, New: newSrvSlackRuntimeGateway},
	}
	return m
}

func srvTelegramRuntimeConfigKey(cfg corelib.AppConfig) (string, bool) {
	token := strings.TrimSpace(cfg.TelegramBotToken)
	if !cfg.TelegramBotEnabled || token == "" {
		return "", false
	}
	return token, true
}

func newSrvTelegramRuntimeGateway(cfg corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
	token := strings.TrimSpace(cfg.TelegramBotToken)
	var gw *telegram.Gateway
	gw = telegram.NewGateway(telegram.Config{BotToken: token}, func(msg telegram.IncomingMessage) {
		contactID := strconv.FormatInt(msg.ChatID, 10)
		handler(srvIMIncomingMessage{
			Platform:      "telegram",
			ContactID:     contactID,
			Title:         "Telegram " + contactID,
			Text:          msg.Text,
			ClientEventID: srvIMMessageID("telegram", contactID, msg.Timestamp, msg.Text, msg.MediaType, msg.MediaName, len(msg.MediaData)),
			MediaType:     msg.MediaType,
			MediaName:     msg.MediaName,
			MimeType:      msg.MimeType,
			MediaData:     msg.MediaData,
			MediaBytes:    len(msg.MediaData),
			Extra: map[string]string{
				"username":      msg.Username,
				"language_code": msg.LanguageCode,
			},
			Reply: func(ctx context.Context, text string) error {
				return gw.SendText(ctx, telegram.OutgoingText{ChatID: msg.ChatID, Text: text})
			},
			ReplyMedia: func(ctx context.Context, data []byte, fileName, mediaType, mimeType string) error {
				fileType := "document"
				if normalizeSrvIMMediaType(mediaType) == "voice" {
					fileType = "audio"
				}
				return gw.SendMedia(ctx, telegram.OutgoingMedia{ChatID: msg.ChatID, FileType: fileType, FileData: base64.StdEncoding.EncodeToString(data), FileName: fileName, MimeType: mimeType})
			},
		})
	})
	return srvTelegramGateway{gw}
}

func srvSlackRuntimeConfigKey(cfg corelib.AppConfig) (string, bool) {
	token := strings.TrimSpace(cfg.SlackBotToken)
	if !cfg.SlackEnabled || token == "" {
		return "", false
	}
	// The socket is the bot token. Start asks auth.test and replaces the
	// in-memory bot user id before the first poll, so the stored id is not
	// connection state. Including it here restarts the poller and drops
	// the in-memory cursor on a write that only touches the id.
	return token, true
}

func srvSlackIncoming(msg slack.IncomingMessage, send func(context.Context, string, string, string) error) srvIMIncomingMessage {
	channelID := strings.TrimSpace(msg.ChannelID)
	threadTS := strings.TrimSpace(msg.ThreadTS)
	// Slack's ts is the message. The poll cursor overlaps two seconds so a
	// message at the clock boundary is not lost, and a restart replays that
	// window. The event id has to be that ts: client_message_id then finds
	// the turn that already exists instead of starting another one. A clock
	// reading would be a different id on every delivery.
	return srvIMIncomingMessage{
		Platform:      "slack",
		ContactID:     channelID,
		Title:         "Slack " + channelID,
		Text:          msg.Text,
		ClientEventID: srvSlackEventID(channelID, threadTS, msg.TS, msg.Text),
		Extra: map[string]string{
			"user_id":   strings.TrimSpace(msg.UserID),
			"thread_ts": threadTS,
		},
		Reply: func(ctx context.Context, text string) error {
			if send == nil {
				return fmt.Errorf("slack gateway unavailable")
			}
			return send(ctx, channelID, threadTS, text)
		},
	}
}

func newSrvSlackRuntimeGateway(cfg corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
	token := strings.TrimSpace(cfg.SlackBotToken)
	var gw *slack.Gateway
	gw = slack.NewGateway(token, strings.TrimSpace(cfg.SlackBotUserID), func(msg slack.IncomingMessage) {
		handler(srvSlackIncoming(msg, func(ctx context.Context, channelID, threadTS, text string) error {
			return gw.SendThreadText(ctx, channelID, threadTS, text)
		}))
	})
	return srvSlackGateway{gw}
}

func srvSlackEventID(channelID, threadTS, ts, text string) string {
	channelID = strings.TrimSpace(channelID)
	threadTS = strings.TrimSpace(threadTS)
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return srvIMMessageID("slack", channelID, time.Time{}, text, "", "", 0)
	}
	// A top-level message and a reply can share one ts across conversations.
	// The thread is part of the id only when it names a different parent.
	id := "slack:" + channelID + ":" + ts
	if threadTS != "" && threadTS != ts {
		id += ":" + threadTS
	}
	return id
}

func srvQQRuntimeConfigKey(cfg corelib.AppConfig) (string, bool) {
	appID := strings.TrimSpace(cfg.QQBotAppID)
	secret := strings.TrimSpace(cfg.QQBotAppSecret)
	if !cfg.QQBotEnabled || appID == "" || secret == "" {
		return "", false
	}
	return appID + "\x00" + secret, true
}

func newSrvQQRuntimeGateway(cfg corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
	var gw *qqbot.Gateway
	appID := strings.TrimSpace(cfg.QQBotAppID)
	secret := strings.TrimSpace(cfg.QQBotAppSecret)
	gw = qqbot.NewGateway(qqbot.Config{AppID: appID, AppSecret: secret}, func(msg qqbot.IncomingMessage) {
		handler(srvIMIncomingMessage{
			Platform:      "qq",
			ContactID:     msg.OpenID,
			Title:         "QQ " + msg.OpenID,
			Text:          msg.Text,
			ClientEventID: srvIMMessageID("qq", msg.OpenID, msg.Timestamp, msg.Text, msg.MediaType, msg.MediaName, len(msg.MediaData)),
			MediaType:     msg.MediaType,
			MediaName:     msg.MediaName,
			MimeType:      msg.MimeType,
			MediaData:     msg.MediaData,
			MediaBytes:    len(msg.MediaData),
			Reply: func(ctx context.Context, text string) error {
				return gw.SendText(ctx, qqbot.OutgoingText{OpenID: msg.OpenID, Text: text})
			},
			ReplyMedia: func(ctx context.Context, data []byte, fileName, mediaType, mimeType string) error {
				fileType := 4
				if normalizeSrvIMMediaType(mediaType) == "voice" {
					fileType = 3
				}
				return gw.SendMedia(ctx, qqbot.OutgoingMedia{OpenID: msg.OpenID, FileType: fileType, FileData: base64.StdEncoding.EncodeToString(data), FileName: fileName, MimeType: mimeType})
			},
		})
	})
	return srvQQBotGateway{gw}
}

func srvLansengerRuntimeConfigKey(cfg corelib.AppConfig) (string, bool) {
	appID := strings.TrimSpace(cfg.LansengerAppID)
	secret := strings.TrimSpace(cfg.LansengerAppSecret)
	baseURL := strings.TrimSpace(cfg.LansengerApiGatewayURL())
	wssURL := strings.TrimSpace(cfg.LansengerWebSocketGatewayURL())
	if !cfg.LansengerEnabled || appID == "" || secret == "" || baseURL == "" {
		return "", false
	}
	// Include ignore list so SyncPrincipal rebuilds the gateway when the
	// operator toggles "do not respond" for a group (cfg is captured at New).
	ignored := make([]string, 0, len(cfg.LansengerIgnoredGroupIDs))
	for _, id := range cfg.LansengerIgnoredGroupIDs {
		if id = strings.TrimSpace(id); id != "" {
			ignored = append(ignored, id)
		}
	}
	sort.Strings(ignored)
	allowed := make([]string, 0, len(cfg.LansengerAllowedGroupIDs))
	for _, id := range cfg.LansengerAllowedGroupIDs {
		if id = strings.TrimSpace(id); id != "" {
			allowed = append(allowed, id)
		}
	}
	sort.Strings(allowed)
	requireMention := "1"
	if !cfg.IsLansengerRequireMention() {
		requireMention = "0"
	}
	policyBits := []string{
		cfg.EffectiveLansengerGroupPolicy(),
		requireMention,
		fmt.Sprintf("%v", cfg.LansengerRespondToAtAll),
		fmt.Sprintf("%v", cfg.LansengerAutoMentionReply),
		fmt.Sprintf("%v", cfg.LansengerAutoQuoteReply),
		strings.Join(allowed, ","),
	}
	return strings.Join([]string{appID, secret, baseURL, wssURL, strings.Join(ignored, ","), strings.Join(policyBits, "|")}, "\x00"), true
}

func newSrvLansengerRuntimeGateway(cfg corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
	appID := strings.TrimSpace(cfg.LansengerAppID)
	secret := strings.TrimSpace(cfg.LansengerAppSecret)
	baseURL := strings.TrimSpace(cfg.LansengerApiGatewayURL())
	wssURL := strings.TrimSpace(cfg.LansengerWebSocketGatewayURL())
	var gw *lansenger.Gateway
	groupOpts := lansenger.GroupChatOptions{
		Policy:           cfg.EffectiveLansengerGroupPolicy(),
		RequireMention:   cfg.IsLansengerRequireMention(),
		RespondToAtAll:   cfg.LansengerRespondToAtAll,
		AutoMentionReply: cfg.LansengerAutoMentionReply,
		AutoQuoteReply:   cfg.LansengerAutoQuoteReply,
		AllowedGroupIDs:  append([]string(nil), cfg.LansengerAllowedGroupIDs...),
		IgnoredGroupIDs:  append([]string(nil), cfg.LansengerIgnoredGroupIDs...),
		AppID:            appID,
	}
	// Per-gateway group info cache (rebuilt when the runtime restarts).
	// Avoids a GetGroupInfo REST call on every inbound group message.
	type giCacheEnt struct {
		info *lansenger.GroupInfo
		err  bool
		at   time.Time
	}
	const (
		giCacheTTL    = 5 * time.Minute
		giCacheNegTTL = 30 * time.Second
	)
	var (
		giMu    sync.Mutex
		giCache = make(map[string]giCacheEnt)
	)
	lookupGroupInfo := func(gid string) *lansenger.GroupInfo {
		gid = strings.TrimSpace(gid)
		if gid == "" || gw == nil {
			return nil
		}
		now := time.Now()
		giMu.Lock()
		if ent, ok := giCache[gid]; ok {
			ttl := giCacheTTL
			if ent.err {
				ttl = giCacheNegTTL
			}
			if now.Sub(ent.at) < ttl {
				info := ent.info
				giMu.Unlock()
				return info
			}
		}
		giMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		fetched, err := gw.GetGroupInfo(ctx, gid)
		cancel()
		giMu.Lock()
		defer giMu.Unlock()
		if err != nil {
			log.Printf("[im-runtime/lansenger] GetGroupInfo %s: %v", gid, err)
			giCache[gid] = giCacheEnt{err: true, at: now}
			return nil
		}
		if len(giCache) >= 256 {
			for k := range giCache {
				delete(giCache, k)
				break
			}
		}
		giCache[gid] = giCacheEnt{info: fetched, at: now}
		return fetched
	}
	gw = lansenger.NewGateway(lansenger.Config{AppID: appID, AppSecret: secret, ApiGatewayURL: baseURL, WebSocketBaseURL: wssURL}, func(msg lansenger.IncomingMessage) {
		isGroup := lansenger.IsGroupChat(msg.ChatType)
		if isGroup {
			if ok, reason := lansenger.GroupMessageAllowed(msg, groupOpts); !ok {
				log.Printf("[im-runtime/lansenger] ignoring group message: group=%s user=%s reason=%s", msg.GroupID, msg.FromUserID, reason)
				return
			}
		}
		// Contact routing must match IsGroupChat (case-insensitive). A strict
		// == "group" check would leave contactID as the sender and deliver
		// group answers via the private-message API.
		contactID := msg.FromUserID
		if isGroup && strings.TrimSpace(msg.GroupID) != "" {
			contactID = msg.GroupID
		}
		// Strip leading @Bot tokens for agent input and text quotes — same as gui.
		// Keep msg.Text raw for event IDs / platform payload diagnostics.
		cleanText := lansenger.StripBotMentions(msg)
		agentText := cleanText
		if isGroup {
			info := lookupGroupInfo(msg.GroupID)
			agentText = lansenger.WithAgentGroupContext(cleanText, msg, info)
		}
		// Prefer cleaned question for "xx问：" prefixes; fall back to raw text.
		quoteQuestion := cleanText
		if strings.TrimSpace(quoteQuestion) == "" {
			quoteQuestion = msg.Text
		}
		handler(srvIMIncomingMessage{
			Platform:      "lansenger",
			ContactID:     contactID,
			Title:         "Lansenger " + contactID,
			Text:          agentText,
			ClientEventID: firstNonEmptyString(msg.MessageID, srvIMMessageID("lansenger", contactID, time.Now(), msg.Text, msg.MediaType, msg.MediaName, len(msg.MediaData))),
			MediaType:     firstNonEmptyString(msg.MediaType, msg.MessageType),
			MediaName:     msg.MediaName,
			MediaData:     msg.MediaData,
			MediaBytes:    len(msg.MediaData),
			Extra: map[string]string{
				"chat_type":   msg.ChatType,
				"group_id":    msg.GroupID,
				"sender_name": msg.SenderName,
				"group_name":  msg.GroupName,
				"reference":   msg.ReferenceText,
			},
			Reply: func() func(context.Context, string) error {
				// Decorate only the first Reply() for this inbound message so multi-chunk
				// agent output does not re-@ / re-quote every fragment.
				var decorated atomic.Bool
				return func(ctx context.Context, text string) error {
					var reminder *lansenger.OutgoingReminder
					var refMsgID string
					if !decorated.Swap(true) {
						reminder, refMsgID = lansenger.BuildReplyDecorations(msg, groupOpts)
						if isGroup && !lansenger.PreferNativeGroupQuote(groupOpts, refMsgID) {
							d := lansenger.DecideGroupReplySender(msg)
							if d.Source != lansenger.GroupReplySenderSourceDisplayName {
								log.Printf("[im-runtime/lansenger] text-quote fallback: group=%s from=%s rawName=%q label=%q source=%s reason=%s",
									msg.GroupID, msg.FromUserID, msg.SenderName, d.Label, d.Source, d.Reason)
							}
							text = lansenger.MaybeFormatGroupReplyWithQuoteFromMessage(true, msg, quoteQuestion, text)
						}
					}
					return gw.SendText(ctx, lansenger.OutgoingText{
						ToUserID: contactID,
						Text:     text,
						IsGroup:  isGroup,
						Reminder: reminder,
						RefMsgID: refMsgID,
					})
				}
			}(),
			ReplyMedia: func(ctx context.Context, data []byte, fileName, mediaType, mimeType string) error {
				return gw.SendMedia(ctx, lansenger.OutgoingMedia{ToUserID: contactID, FileData: data, FileName: fileName, MediaType: normalizeSrvIMMediaType(mediaType), IsGroup: isGroup})
			},
		})
	})
	return srvLansengerGateway{gw}
}

func (m *srvIMGatewayManager) SyncPrincipal(ctx context.Context, p agentservice.Principal, cfg corelib.AppConfig) {
	if m == nil {
		return
	}
	for platform, factory := range m.factories {
		if factory.ConfigKey == nil {
			m.replacePrincipalPlatformError(p, platform, "", "gateway config resolver is not available")
			continue
		}
		configKey, enabled := factory.ConfigKey(cfg)
		if !enabled {
			m.stopPrincipalPlatform(p, platform)
			continue
		}
		key := srvIMRuntimeKey(p, platform)
		m.mu.Lock()
		current := m.runtimes[key]
		if current != nil && current.configKey == configKey {
			if current.status.Status == srvWeixinStatusError && factory.New != nil {
				old := current
				delete(m.runtimes, key)
				m.mu.Unlock()
				stopSrvIMGateway(old.gateway)
			} else {
				m.mu.Unlock()
				continue
			}
			m.mu.Lock()
			current = m.runtimes[key]
			if current != nil && current.configKey == configKey {
				m.mu.Unlock()
				continue
			}
		}
		if factory.New == nil {
			old := current
			runtime := &srvIMRuntime{principal: p, platform: platform, configKey: configKey, status: srvIMRuntimeStatus{Status: srvWeixinStatusError, LastError: "gateway factory is not available", UpdatedAt: time.Now().UTC()}}
			m.runtimes[key] = runtime
			m.mu.Unlock()
			if old != nil {
				stopSrvIMGateway(old.gateway)
			}
			continue
		}
		old := current
		runtime := &srvIMRuntime{principal: p, platform: platform, configKey: configKey, status: srvIMRuntimeStatus{Status: srvWeixinStatusConnecting, UpdatedAt: time.Now().UTC()}}
		m.runtimes[key] = runtime
		m.mu.Unlock()
		if old != nil {
			stopSrvIMGateway(old.gateway)
		}
		gateway := factory.New(cfg, func(msg srvIMIncomingMessage) {
			m.handleIncomingMessage(ctx, p, runtime, msg)
		})
		if gateway == nil {
			m.mu.Lock()
			if m.runtimes[key] == runtime {
				runtime.status.Status = srvWeixinStatusError
				runtime.status.LastError = "gateway factory returned nil"
				runtime.status.UpdatedAt = time.Now().UTC()
				m.runtimes[key] = runtime
			}
			m.mu.Unlock()
			continue
		}
		gateway.SetStatusCallback(func(status string) {
			m.setStatus(p, platform, runtime, normalizeSrvWeixinStatus(status), "")
		})
		m.mu.Lock()
		stale := m.runtimes[key] != runtime
		if !stale {
			runtime.gateway = gateway
		}
		m.mu.Unlock()
		if stale {
			stopSrvIMGateway(gateway)
			continue
		}
		if err := gateway.Start(context.Background()); err != nil {
			stopSrvIMGateway(gateway)
			m.setStatus(p, platform, runtime, srvWeixinStatusError, err.Error())
			continue
		}
		if !m.isCurrentRuntime(p, platform, runtime) {
			stopSrvIMGateway(gateway)
			continue
		}
		m.markConnectedIfConnecting(p, platform, runtime)
	}
}

func (m *srvIMGatewayManager) replacePrincipalPlatformError(p agentservice.Principal, platform, configKey, lastError string) {
	key := srvIMRuntimeKey(p, platform)
	m.mu.Lock()
	old := m.runtimes[key]
	m.runtimes[key] = &srvIMRuntime{
		principal: p,
		platform:  platform,
		configKey: configKey,
		status:    srvIMRuntimeStatus{Status: srvWeixinStatusError, LastError: strings.TrimSpace(lastError), UpdatedAt: time.Now().UTC()},
	}
	m.mu.Unlock()
	if old != nil {
		stopSrvIMGateway(old.gateway)
	}
}

func (m *srvIMGatewayManager) Status(p agentservice.Principal, platform string) srvIMRuntimeStatus {
	if m == nil {
		return srvIMRuntimeStatus{Status: srvWeixinStatusDisabled}
	}
	platform = normalizeSrvIMPlatform(platform)
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[srvIMRuntimeKey(p, platform)]
	if runtime == nil {
		return srvIMRuntimeStatus{Status: srvWeixinStatusDisabled}
	}
	return runtime.status
}

func (m *srvIMGatewayManager) Statuses(p agentservice.Principal) map[string]srvIMRuntimeStatus {
	out := map[string]srvIMRuntimeStatus{}
	if m == nil {
		return out
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for platform := range m.factories {
		runtime := m.runtimes[srvIMRuntimeKey(p, platform)]
		if runtime == nil {
			out[platform] = srvIMRuntimeStatus{Status: srvWeixinStatusDisabled}
			continue
		}
		out[platform] = runtime.status
	}
	return out
}

func (m *srvIMGatewayManager) StopPrincipal(p agentservice.Principal) {
	if m == nil {
		return
	}
	for platform := range m.factories {
		m.stopPrincipalPlatform(p, platform)
	}
}

func (m *srvIMGatewayManager) StopAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	runtimes := make([]*srvIMRuntime, 0, len(m.runtimes))
	for _, runtime := range m.runtimes {
		runtimes = append(runtimes, runtime)
	}
	m.runtimes = map[string]*srvIMRuntime{}
	m.mu.Unlock()
	for _, runtime := range runtimes {
		stopSrvIMGateway(runtime.gateway)
	}
}

func (m *srvIMGatewayManager) stopPrincipalPlatform(p agentservice.Principal, platform string) {
	platform = normalizeSrvIMPlatform(platform)
	key := srvIMRuntimeKey(p, platform)
	m.mu.Lock()
	runtime := m.runtimes[key]
	if runtime != nil {
		delete(m.runtimes, key)
	}
	m.mu.Unlock()
	if runtime != nil {
		stopSrvIMGateway(runtime.gateway)
	}
}

func stopSrvIMGateway(gateway srvIMGateway) {
	if gateway == nil {
		return
	}
	gateway.SetStatusCallback(func(string) {})
	_ = gateway.Stop()
}

func (m *srvIMGatewayManager) setStatus(p agentservice.Principal, platform string, expected *srvIMRuntime, status, lastError string) {
	platform = normalizeSrvIMPlatform(platform)
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[srvIMRuntimeKey(p, platform)]
	if runtime == nil || runtime != expected {
		return
	}
	runtime.status.Status = status
	runtime.status.LastError = strings.TrimSpace(lastError)
	runtime.status.UpdatedAt = time.Now().UTC()
}

func (m *srvIMGatewayManager) markConnectedIfConnecting(p agentservice.Principal, platform string, expected *srvIMRuntime) {
	platform = normalizeSrvIMPlatform(platform)
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[srvIMRuntimeKey(p, platform)]
	if runtime == nil || runtime != expected || runtime.status.Status != srvWeixinStatusConnecting {
		return
	}
	runtime.status.Status = srvWeixinStatusConnected
	runtime.status.LastError = ""
	runtime.status.UpdatedAt = time.Now().UTC()
}

func (m *srvIMGatewayManager) handleIncomingMessage(parent context.Context, p agentservice.Principal, expected *srvIMRuntime, msg srvIMIncomingMessage) {
	platform := normalizeSrvIMPlatform(msg.Platform)
	contactID := strings.TrimSpace(msg.ContactID)
	if !m.isCurrentRuntime(p, platform, expected) {
		return
	}
	cfg, _ := m.svc.GetUserConfig(context.Background(), p)
	text := strings.TrimSpace(msg.Text)
	asrTranscript, asrOK := m.transcribeIncomingVoice(context.Background(), cfg, msg)
	if text == "" && asrOK {
		text = asrTranscript
	}
	if text == "" && msg.MediaType != "" {
		text = fmt.Sprintf("[received %s]", msg.MediaType)
	}
	if text == "" {
		return
	}
	if contactID == "" {
		m.setStatus(p, platform, expected, srvWeixinStatusError, "incoming message contact id is empty")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	// The account's bot team answers this channel. The bot that answers is
	// the account's primary bot until the person picks another one with
	// /bot <name>; /bots lists the team.
	clientMessageID := strings.TrimSpace(msg.ClientEventID)
	if clientMessageID == "" {
		clientMessageID = srvIMMessageID(platform, contactID, time.Now(), text, msg.MediaType, msg.MediaName, msg.MediaBytes)
	}
	// The media the person sent is built before the bridge: the bot has
	// to get the file itself, not only the words.
	var attachments []agent.MessageAttachment
	if att, ok := srvIMTrustedIncomingAttachment(platform, msg); ok {
		attachments = []agent.MessageAttachment{att}
	}
	if reply, handled, err := srvIMDeliverToBot(ctx, m.svc, p, platform, contactID, text, clientMessageID, attachments...); handled {
		if err != nil {
			m.reply(ctx, p, expected, msg, "消息没有送达 bot："+err.Error())
			return
		}
		if strings.TrimSpace(reply) != "" {
			m.reply(ctx, p, expected, msg, reply)
		}
		return
	}
	instanceID, err := m.ensureInstance(ctx, p, platform)
	if err != nil {
		m.reply(ctx, p, expected, msg, fmt.Sprintf("%s channel is not ready: %s", platform, err.Error()))
		return
	}
	extra := map[string]string{"runtime": "maclawsrv"}
	for k, v := range msg.Extra {
		if strings.TrimSpace(v) != "" {
			extra[k] = v
		}
	}
	if msg.MediaType != "" {
		extra["media_type"] = msg.MediaType
	}
	if msg.MediaName != "" {
		extra["media_name"] = msg.MediaName
	}
	if msg.MimeType != "" {
		extra["mime_type"] = msg.MimeType
	}
	if msg.MediaBytes > 0 {
		extra["media_bytes"] = strconv.Itoa(msg.MediaBytes)
	}
	if asrOK {
		extra["asr_transcript"] = asrTranscript
		extra["asr_source"] = "maclawsrv"
	}
	if dest := agentservice.TrustedChannelDestinationID(extra, map[string]string{"contact_id": contactID}); dest != "" {
		extra["destination_id"] = dest
	}
	metadata := agentservice.IMMessageMetadata(agentservice.IMMessageMetadataInput{Platform: platform, ContactID: contactID, Extra: extra})
	sendInput := agentservice.SendMessageInput{
		AgentID:          srvIMSessionAgent,
		Title:            msg.Title,
		Content:          text,
		InputType:        "text/plain",
		Metadata:         metadata,
		SessionMetadata:  metadata,
		ClientSessionKey: platform + ":" + contactID,
		ClientMessageID:  clientMessageID,
	}
	if len(attachments) > 0 {
		sendInput.Attachments = attachments
	}
	_, _, assistant, err := m.svc.SendMessage(ctx, p, instanceID, sendInput)
	if errors.Is(err, agentservice.ErrInstanceNotFound) {
		m.clearCachedInstanceID(p, platform)
		instanceID, retryErr := m.ensureInstance(ctx, p, platform)
		if retryErr != nil {
			err = retryErr
		} else {
			_, _, assistant, err = m.svc.SendMessage(ctx, p, instanceID, sendInput)
		}
	}
	if err != nil {
		m.reply(ctx, p, expected, msg, fmt.Sprintf("%s message failed: %s", platform, err.Error()))
		return
	}
	if assistant != nil {
		text := textutil.SanitizeVisibleChatText(assistant.Content)
		if strings.TrimSpace(text) != "" {
			m.reply(ctx, p, expected, msg, text)
			m.replyVoiceIfEnabled(ctx, p, expected, msg, text, cfg, normalizeSrvIMMediaType(msg.MediaType) == "voice")
		}
	}
	_ = parent
}

func (m *srvIMGatewayManager) transcribeIncomingVoice(ctx context.Context, cfg *agentservice.UserConfig, msg srvIMIncomingMessage) (string, bool) {
	if m == nil || m.aiModels == nil || cfg == nil || normalizeSrvIMMediaType(msg.MediaType) != "voice" || len(msg.MediaData) == 0 {
		return "", false
	}
	wav, err := audioconv.ToWAV(msg.MediaData, srvIMAudioFormatHint(msg))
	if err != nil {
		return "", false
	}
	text, err := m.aiModels.transcribeWAV(ctx, cfg.AppConfig, wav)
	if err != nil {
		_ = m.aiModels.startDownload(srvAIModelASR, cfg.AppConfig, false)
		return "", false
	}
	text = strings.TrimSpace(text)
	return text, text != ""
}

func (m *srvIMGatewayManager) replyVoiceIfEnabled(ctx context.Context, p agentservice.Principal, expected *srvIMRuntime, msg srvIMIncomingMessage, text string, cfg *agentservice.UserConfig, voiceReply bool) {
	if m == nil || m.aiModels == nil || cfg == nil || (!voiceReply && !cfg.AppConfig.TTSAutoVoiceSummary) || msg.ReplyMedia == nil {
		return
	}
	mp3, _, err := m.aiModels.synthesizeTextMP3(ctx, cfg.AppConfig, text)
	if err != nil {
		_ = m.aiModels.startDownload(srvAIModelTTS, cfg.AppConfig, false)
		return
	}
	m.replyMedia(ctx, p, expected, msg, mp3, "assistant.mp3", "file", "audio/mpeg")
}

func (m *srvIMGatewayManager) isCurrentRuntime(p agentservice.Principal, platform string, expected *srvIMRuntime) bool {
	platform = normalizeSrvIMPlatform(platform)
	m.mu.Lock()
	defer m.mu.Unlock()
	return expected != nil && m.runtimes[srvIMRuntimeKey(p, platform)] == expected
}

func (m *srvIMGatewayManager) ensureInstance(ctx context.Context, p agentservice.Principal, platform string) (string, error) {
	platform = normalizeSrvIMPlatform(platform)
	runtimeKey := "maclawsrv:im:" + platform
	if instanceID, ok := m.cachedInstanceID(p, platform); ok {
		return instanceID, nil
	}
	instances, err := m.svc.ListInstances(ctx, p)
	if err != nil {
		return "", err
	}
	for _, inst := range instances {
		if inst.Metadata != nil && inst.Metadata["im_runtime_key"] == runtimeKey {
			inst, err = srvSyncRuntimeIdentityInstance(ctx, m.svc, p, inst, instances, runtimeKey, platform, srvIMPlatformTitle(platform)+" Assistant", "MaClawSrv "+platform+" runtime")
			if err != nil {
				return "", err
			}
			if inst.Status == agentservice.InstanceStatusStopped {
				resumed, err := m.svc.ResumeInstance(ctx, p, inst.ID)
				if err != nil {
					return "", err
				}
				m.cacheInstanceID(p, platform, resumed.ID)
				return resumed.ID, nil
			}
			m.cacheInstanceID(p, platform, inst.ID)
			return inst.ID, nil
		}
	}
	inst, err := srvCreateRuntimeIdentityInstance(ctx, m.svc, p, instances, runtimeKey, platform, srvIMPlatformTitle(platform)+" Assistant", "MaClawSrv "+platform+" runtime")
	if err != nil {
		return "", err
	}
	m.cacheInstanceID(p, platform, inst.ID)
	return inst.ID, nil
}

func (m *srvIMGatewayManager) reply(ctx context.Context, p agentservice.Principal, expected *srvIMRuntime, msg srvIMIncomingMessage, text string) {
	platform := normalizeSrvIMPlatform(msg.Platform)
	if strings.TrimSpace(text) == "" || msg.Reply == nil || !m.isCurrentRuntime(p, platform, expected) {
		return
	}
	if err := msg.Reply(ctx, text); err != nil {
		m.setStatus(p, platform, expected, srvWeixinStatusError, err.Error())
	}
}

func (m *srvIMGatewayManager) replyMedia(ctx context.Context, p agentservice.Principal, expected *srvIMRuntime, msg srvIMIncomingMessage, data []byte, fileName, mediaType, mimeType string) {
	platform := normalizeSrvIMPlatform(msg.Platform)
	if len(data) == 0 || msg.ReplyMedia == nil || !m.isCurrentRuntime(p, platform, expected) {
		return
	}
	if err := msg.ReplyMedia(ctx, data, fileName, mediaType, mimeType); err != nil {
		m.setStatus(p, platform, expected, srvWeixinStatusError, err.Error())
	}
}

func srvIMRuntimeKey(p agentservice.Principal, platform string) string {
	return p.TenantID + "\x00" + p.UserID + "\x00" + normalizeSrvIMPlatform(platform)
}

func normalizeSrvIMPlatform(platform string) string {
	return strings.ToLower(strings.TrimSpace(platform))
}

func normalizeSrvIMMediaType(mediaType string) string {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	switch mediaType {
	case "audio", "audio/ogg", "audio/opus", "audio/wav", "audio/mpeg", "audio/mp3", "audio/mp4", "audio/m4a", "audio/x-m4a", "audio/aac", "ptt":
		return "voice"
	default:
		return mediaType
	}
}

func srvIMAudioFormatHint(msg srvIMIncomingMessage) string {
	for _, value := range []string{msg.MimeType, msg.MediaName, msg.MediaType} {
		value = strings.ToLower(strings.TrimSpace(value))
		switch {
		case strings.Contains(value, "silk"), strings.HasSuffix(value, ".silk"):
			return audioconv.FormatSilk
		case strings.Contains(value, "ogg"), strings.Contains(value, "opus"), strings.HasSuffix(value, ".ogg"), strings.HasSuffix(value, ".opus"), strings.HasSuffix(value, ".oga"):
			return audioconv.FormatOGG
		case strings.Contains(value, "wav"), strings.Contains(value, "wave"), strings.HasSuffix(value, ".wav"):
			return audioconv.FormatWAV
		case strings.Contains(value, "mpeg"), strings.Contains(value, "mp3"), strings.HasSuffix(value, ".mp3"):
			return audioconv.FormatMP3
		case strings.Contains(value, "m4a"), strings.Contains(value, "mp4"), strings.HasSuffix(value, ".m4a"):
			return audioconv.FormatM4A
		case strings.Contains(value, "aac"), strings.HasSuffix(value, ".aac"):
			return audioconv.FormatAAC
		}
	}
	return ""
}

func (m *srvIMGatewayManager) cachedInstanceID(p agentservice.Principal, platform string) (string, bool) {
	if m == nil {
		return "", false
	}
	platform = normalizeSrvIMPlatform(platform)
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[srvIMRuntimeKey(p, platform)]
	if runtime == nil || strings.TrimSpace(runtime.instanceID) == "" || runtime.lastIdentitySyncAt.IsZero() {
		return "", false
	}
	if time.Since(runtime.lastIdentitySyncAt) > srvRuntimeIdentitySyncInterval {
		return "", false
	}
	return runtime.instanceID, true
}

func (m *srvIMGatewayManager) cacheInstanceID(p agentservice.Principal, platform, instanceID string) {
	if m == nil {
		return
	}
	platform = normalizeSrvIMPlatform(platform)
	instanceID = strings.TrimSpace(instanceID)
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[srvIMRuntimeKey(p, platform)]
	if runtime == nil {
		return
	}
	runtime.instanceID = instanceID
	runtime.lastIdentitySyncAt = time.Now().UTC()
}

func (m *srvIMGatewayManager) clearCachedInstanceID(p agentservice.Principal, platform string) {
	if m == nil {
		return
	}
	platform = normalizeSrvIMPlatform(platform)
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[srvIMRuntimeKey(p, platform)]
	if runtime == nil {
		return
	}
	runtime.instanceID = ""
	runtime.lastIdentitySyncAt = time.Time{}
}

func srvIMMessageID(platform, contactID string, ts time.Time, text, mediaType, mediaName string, mediaBytes int) string {
	n := ts.UnixNano()
	if n == 0 {
		n = time.Now().UnixNano()
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{platform, contactID, text, mediaType, mediaName, strconv.Itoa(mediaBytes)}, "\x00")))
	return fmt.Sprintf("%s:%s:%d:%s", platform, contactID, n, hex.EncodeToString(sum[:8]))
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func srvIMPlatformTitle(platform string) string {
	switch strings.TrimSpace(strings.ToLower(platform)) {
	case "qq":
		return "QQ"
	case "telegram":
		return "Telegram"
	case "lansenger":
		return "Lansenger"
	default:
		platform = strings.TrimSpace(platform)
		if platform == "" {
			return "IM"
		}
		return strings.ToUpper(platform[:1]) + platform[1:]
	}
}

func srvCreateRuntimeIdentityInstance(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, instances []agentservice.Instance, runtimeKey, platform, fallbackName, fallbackDescription string) (*agentservice.Instance, error) {
	name, description, metadata := srvRuntimeIdentityProfile(instances, nil, runtimeKey, platform, fallbackName, fallbackDescription)
	return svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:               name,
		Description:        description,
		AllowInvalidConfig: false,
		Metadata:           metadata,
	})
}

func srvSyncRuntimeIdentityInstance(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, runtime agentservice.Instance, instances []agentservice.Instance, runtimeKey, platform, fallbackName, fallbackDescription string) (agentservice.Instance, error) {
	name, description, metadata := srvRuntimeIdentityProfile(instances, runtime.Metadata, runtimeKey, platform, fallbackName, fallbackDescription)
	update := agentservice.UpdateInstanceInput{}
	if strings.TrimSpace(runtime.Name) != name {
		update.Name = &name
	}
	if strings.TrimSpace(runtime.Description) != description {
		update.Description = &description
	}
	if !srvStringMapEqual(runtime.Metadata, metadata) {
		update.Metadata = metadata
	}
	if update.Name == nil && update.Description == nil && update.Metadata == nil {
		return runtime, nil
	}
	updated, err := svc.UpdateInstance(ctx, p, runtime.ID, update)
	if err != nil {
		return runtime, err
	}
	return *updated, nil
}

func srvRuntimeIdentityProfile(instances []agentservice.Instance, existingRuntimeMetadata map[string]string, runtimeKey, platform, fallbackName, fallbackDescription string) (string, string, map[string]string) {
	name := strings.TrimSpace(fallbackName)
	description := strings.TrimSpace(fallbackDescription)
	template := srvRuntimeIdentityTemplate(instances)
	if template != nil {
		if v := strings.TrimSpace(template.Name); v != "" {
			name = v
		}
		if v := strings.TrimSpace(template.Description); v != "" {
			description = v
		}
	}
	metadata := srvRuntimeIdentityMetadata(existingRuntimeMetadata, template, runtimeKey, platform)
	return name, description, metadata
}

func srvRuntimeIdentityMetadata(existingRuntimeMetadata map[string]string, template *agentservice.Instance, runtimeKey, platform string) map[string]string {
	metadata := map[string]string{}
	for key, value := range existingRuntimeMetadata {
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" || value == "" || strings.HasPrefix(key, "ve_") {
			continue
		}
		metadata[key] = value
	}
	metadata["im_runtime_key"] = strings.TrimSpace(runtimeKey)
	metadata["im_platform"] = strings.TrimSpace(platform)
	if template != nil {
		for key, value := range template.Metadata {
			if !strings.HasPrefix(key, "ve_") {
				continue
			}
			value = strings.TrimSpace(value)
			if value != "" {
				metadata[key] = value
			}
		}
	}
	return metadata
}

func srvRuntimeIdentityTemplate(instances []agentservice.Instance) *agentservice.Instance {
	candidates := make([]*agentservice.Instance, 0, len(instances))
	for i := range instances {
		inst := &instances[i]
		if inst.Metadata != nil && strings.TrimSpace(inst.Metadata["im_runtime_key"]) != "" {
			continue
		}
		if srvHasVirtualEmployeeIdentity(inst.Metadata) {
			candidates = append(candidates, inst)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].UpdatedAt.Equal(candidates[j].UpdatedAt) {
			if candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
				return candidates[i].ID > candidates[j].ID
			}
			return candidates[i].CreatedAt.After(candidates[j].CreatedAt)
		}
		return candidates[i].UpdatedAt.After(candidates[j].UpdatedAt)
	})
	return candidates[0]
}

func srvHasVirtualEmployeeIdentity(metadata map[string]string) bool {
	for key, value := range metadata {
		if strings.HasPrefix(key, "ve_") && strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func srvStringMapEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, av := range a {
		if b[key] != av {
			return false
		}
	}
	return true
}
