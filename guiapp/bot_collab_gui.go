package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// BotCollabInvite is one pending 友好用户 collaboration invitation shown in
// the main window's notification bell. The Hub notification is only the
// delivery channel; this list is the source of truth, like reading-group
// invitations.
type BotCollabInvite struct {
	ID          string `json:"id"`
	FromContact string `json:"from_contact"`
	ToContact   string `json:"to_contact"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
}

// BotCollabBotOption is one of the person's own MBots offered when accepting
// a collaboration invitation.
type BotCollabBotOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// BotCollabThread is one accepted collaboration conversation as the signed-in
// user sees it. ID is the pseudo bot id the MBot side also uses:
// collab:<invite>:<bot> from the inviter's side (the invitee's shared bot,
// named 原bot名#被邀请方用户id) and collab-in:<invite>:<bot> from the
// invitee's side (their own shared bot). BotID is the real shared bot id the
// messages API reads.
type BotCollabThread struct {
	ID             string `json:"id"`
	InviteID       string `json:"invite_id"`
	BotID          string `json:"bot_id"`
	Direction      string `json:"direction"`
	Contact        string `json:"contact"`
	Title          string `json:"title"`
	LastMessage    string `json:"last_message,omitempty"`
	LastActivityAt string `json:"last_activity_at,omitempty"`
}

// BotCollabMessage is one clean line of a collaboration thread. Role is
// relative to the signed-in viewer: user is their side, assistant the other
// person's side.
type BotCollabMessage struct {
	ID      string `json:"id"`
	Seq     int    `json:"seq"`
	Role    string `json:"role"`
	Content string `json:"content"`
	At      string `json:"at"`
}

// BotCollabThreadPage is one incremental read of a collaboration thread.
type BotCollabThreadPage struct {
	Entries []BotCollabMessage `json:"entries"`
	Next    int                `json:"next"`
}

// BotCollabFriendBot is one shared MBot attached to a friendly-user entry.
type BotCollabFriendBot struct {
	BotID    string `json:"bot_id"`
	Name     string `json:"name"`
	Alias    string `json:"alias,omitempty"`
	PseudoID string `json:"pseudo_id,omitempty"`
}

// BotCollabFriendEntry is one friendly-user collaboration entry shown in
// the MBot Settings -> 友好用户 tab.
type BotCollabFriendEntry struct {
	InviteID     string               `json:"invite_id"`
	UserID       string               `json:"user_id,omitempty"`
	Contact      string               `json:"contact"`
	Direction    string               `json:"direction"`
	Status       string               `json:"status"`
	CreatedAt    string               `json:"created_at,omitempty"`
	UpdatedAt    string               `json:"updated_at,omitempty"`
	Bots         []BotCollabFriendBot `json:"bots"`
	SharedBotIDs []string             `json:"shared_bot_ids,omitempty"`
}

var botCollabInviteIDMatch = regexp.MustCompile(`^[A-Za-z0-9_:-]{4,120}$`)

// ListBotCollabInvites returns the pending collaboration invitations for the
// signed-in user. The Hub notification list endpoint already scopes these to
// the invitee and keeps only pending rows.
func (a *App) ListBotCollabInvites() ([]BotCollabInvite, error) {
	empty := []BotCollabInvite{}
	if a == nil {
		return empty, nil
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return empty, nil
	}
	body, err := a.fileCompanionHubJSON(http.MethodGet, hub+"/api/v1/bot-collab/notifications", viewer, nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Items []struct {
			Kind   string          `json:"kind"`
			Invite BotCollabInvite `json:"invite"`
		} `json:"items"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errors.New("协作邀请暂时无法读取")
	}
	out := make([]BotCollabInvite, 0, len(payload.Items))
	seen := map[string]bool{}
	for _, item := range payload.Items {
		inv := item.Invite
		inv.ID = strings.TrimSpace(inv.ID)
		if item.Kind != "invite" || inv.ID == "" || strings.TrimSpace(inv.Status) != "pending" || seen[inv.ID] {
			continue
		}
		seen[inv.ID] = true
		out = append(out, inv)
	}
	return out, nil
}

// ListBotCollabBots returns the user's own MBots so the bell can offer them
// when a collaboration invitation is accepted.
func (a *App) ListBotCollabBots() ([]BotCollabBotOption, error) {
	empty := []BotCollabBotOption{}
	if a == nil {
		return empty, nil
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return empty, nil
	}
	body, err := a.fileCompanionHubJSON(http.MethodGet, hub+"/api/v1/bots", viewer, nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Items []BotCollabBotOption `json:"items"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errors.New("读取我的 MBot 列表失败")
	}
	out := make([]BotCollabBotOption, 0, len(payload.Items))
	for _, bot := range payload.Items {
		if strings.TrimSpace(bot.ID) == "" {
			continue
		}
		if strings.TrimSpace(bot.Name) == "" {
			bot.Name = bot.ID
		}
		out = append(out, bot)
	}
	return out, nil
}

// RespondBotCollabInvite accepts (with the chosen bot ids), rejects or ignores
// a collaboration invitation.
func (a *App) RespondBotCollabInvite(inviteID, action string, botIDs []string) error {
	inviteID = strings.TrimSpace(inviteID)
	if !botCollabInviteIDMatch.MatchString(inviteID) {
		return errors.New("没有找到协作邀请")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if action != "accept" && action != "reject" && action != "ignore" {
		return errors.New("无效的协作邀请操作")
	}
	if action == "accept" {
		cleaned := make([]string, 0, len(botIDs))
		for _, id := range botIDs {
			if id = strings.TrimSpace(id); id != "" {
				cleaned = append(cleaned, id)
			}
		}
		if len(cleaned) == 0 {
			return errors.New("请至少选择一个参与协作的 MBot")
		}
		botIDs = cleaned
	} else {
		botIDs = []string{}
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"action": action, "bot_ids": botIDs})
	_, err = a.fileCompanionHubJSON(http.MethodPost, hub+"/api/v1/bot-collab/invites/"+url.PathEscape(inviteID)+"/respond", viewer, payload)
	if err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// ListBotCollabThreads returns the accepted collaboration conversations for the
// signed-in user, newest activity first. Pending invitations stay in the bell.
func (a *App) ListBotCollabThreads() ([]BotCollabThread, error) {
	empty := []BotCollabThread{}
	if a == nil {
		return empty, nil
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return empty, nil
	}
	body, err := a.fileCompanionHubJSON(http.MethodGet, hub+"/api/v1/bot-collab", viewer, nil)
	if err != nil {
		return nil, botCollabCallError(err)
	}
	threads, err := parseBotCollabThreads(body)
	if err != nil {
		return nil, err
	}
	return threads, nil
}

// ListBotCollabMessages reads one collaboration thread after the given seq.
func (a *App) ListBotCollabMessages(inviteID, botID string, after int) (BotCollabThreadPage, error) {
	empty := BotCollabThreadPage{Entries: []BotCollabMessage{}}
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return empty, errors.New("没有找到协作会话")
	}
	if after < 0 {
		after = 0
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return empty, err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) +
		"/messages?bot_id=" + url.QueryEscape(botID) + "&after=" + strconv.Itoa(after)
	body, err := a.fileCompanionHubJSON(http.MethodGet, endpoint, viewer, nil)
	if err != nil {
		return empty, botCollabCallError(err)
	}
	page, err := parseBotCollabMessages(body)
	if err != nil {
		return empty, err
	}
	return page, nil
}

// SendBotCollabMessage posts one message into a collaboration thread.
// direction is outgoing (I invited: the guest bot receives it) or incoming
// (I was invited: my shared bot answers back).
func (a *App) SendBotCollabMessage(inviteID, botID, direction, text, clientMessageID string) error {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	direction = strings.ToLower(strings.TrimSpace(direction))
	text = strings.TrimSpace(text)
	clientMessageID = strings.TrimSpace(clientMessageID)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return errors.New("没有找到协作会话")
	}
	if direction != "outgoing" && direction != "incoming" {
		return errors.New("无效的协作会话")
	}
	if text == "" {
		return errors.New("协作消息不能为空")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	fields := map[string]any{"text": text, "client_message_id": clientMessageID}
	if direction == "incoming" {
		fields["from_bot_id"] = botID
		fields["bot_id"] = ""
	} else {
		fields["bot_id"] = botID
		fields["from_bot_id"] = ""
	}
	payload, _ := json.Marshal(fields)
	_, err = a.fileCompanionHubJSON(http.MethodPost, hub+"/api/v1/bot-collab/invites/"+url.PathEscape(inviteID)+"/messages", viewer, payload)
	if err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// MarkBotCollabThreadRead tells the Hub the signed-in user has read one
// collaboration thread (inviteID + real bot id) up to seenAt. The MBot bell
// clears only that thread's unseen count and the matching Hub bell notices
// settle, so reading in the GUI does not leave unread badges behind.
func (a *App) MarkBotCollabThreadRead(inviteID, botID, seenAt string) error {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	seenAt = strings.TrimSpace(seenAt)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) {
		return errors.New("没有找到协作会话")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	fields := map[string]any{"invite_id": inviteID, "bot_id": botID}
	if seenAt != "" {
		fields["seen_at"] = seenAt
	}
	payload, _ := json.Marshal(fields)
	_, err = a.fileCompanionHubJSON(http.MethodPost, hub+"/api/v1/bot-collab/notifications/read", viewer, payload)
	if err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// ListBotCollabFriends returns all friendly-user collaboration entries
// (outgoing and incoming, pending/accepted/rejected/ignored) for the
// signed-in user.
func (a *App) ListBotCollabFriends() ([]BotCollabFriendEntry, error) {
	empty := []BotCollabFriendEntry{}
	if a == nil {
		return empty, nil
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return empty, err
	}
	body, err := a.fileCompanionHubJSON(http.MethodGet, hub+"/api/v1/bot-collab", viewer, nil)
	if err != nil {
		return empty, botCollabCallError(err)
	}
	entries, err := parseBotCollabFriends(body)
	if err != nil {
		return empty, err
	}
	return entries, nil
}

// InviteBotCollabFriend sends a friendly-user collaboration invitation to the
// given email address or phone number.
func (a *App) InviteBotCollabFriend(contact string) error {
	contact = strings.TrimSpace(contact)
	if contact == "" {
		return errors.New("请输入对方的邮箱或手机号")
	}
	if !botCollabValidBotID(contact) {
		return errors.New("请输入有效的邮箱或手机号")
	}
	if a == nil {
		return errors.New("请先登录 MaClaw Hub")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"contact": contact})
	_, err = a.fileCompanionHubJSON(http.MethodPost, hub+"/api/v1/bot-collab/invites", viewer, payload)
	if err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// RemoveBotCollabFriend cancels a pending outgoing invitation or removes an
// existing friendly-user collaboration entry.
func (a *App) RemoveBotCollabFriend(inviteID string) error {
	inviteID = strings.TrimSpace(inviteID)
	if !botCollabInviteIDMatch.MatchString(inviteID) {
		return errors.New("没有找到协作邀请")
	}
	if a == nil {
		return errors.New("请先登录 MaClaw Hub")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	_, err = a.fileCompanionHubJSON(http.MethodDelete, hub+"/api/v1/bot-collab/invites/"+url.PathEscape(inviteID), viewer, nil)
	if err != nil {
		return botCollabCallError(err)
	}
	return nil
}

func parseBotCollabFriends(body []byte) ([]BotCollabFriendEntry, error) {
	var payload struct {
		Entries []struct {
			InviteID  string `json:"invite_id"`
			UserID    string `json:"user_id"`
			Contact   string `json:"contact"`
			Direction string `json:"direction"`
			Status    string `json:"status"`
			CreatedAt string `json:"created_at"`
			UpdatedAt string `json:"updated_at"`
			Bots      []struct {
				BotID    string `json:"bot_id"`
				Name     string `json:"name"`
				Alias    string `json:"alias"`
				PseudoID string `json:"pseudo_id"`
			} `json:"bots"`
		} `json:"entries"`
		Invites []struct {
			ID           string   `json:"id"`
			SharedBotIDs []string `json:"shared_bot_ids"`
		} `json:"invites"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errors.New("读不到友好用户列表")
	}
	sharedByInvite := make(map[string][]string, len(payload.Invites))
	for _, inv := range payload.Invites {
		id := strings.TrimSpace(inv.ID)
		if id == "" {
			continue
		}
		cleaned := make([]string, 0, len(inv.SharedBotIDs))
		for _, bid := range inv.SharedBotIDs {
			if bid = strings.TrimSpace(bid); bid != "" {
				cleaned = append(cleaned, bid)
			}
		}
		sharedByInvite[id] = cleaned
	}
	out := make([]BotCollabFriendEntry, 0, len(payload.Entries))
	seen := make(map[string]bool, len(payload.Entries))
	for _, row := range payload.Entries {
		inviteID := strings.TrimSpace(row.InviteID)
		if inviteID == "" || seen[inviteID] {
			continue
		}
		seen[inviteID] = true
		direction := strings.ToLower(strings.TrimSpace(row.Direction))
		if direction != "incoming" {
			direction = "outgoing"
		}
		bots := make([]BotCollabFriendBot, 0, len(row.Bots))
		for _, b := range row.Bots {
			bid := strings.TrimSpace(b.BotID)
			if bid == "" {
				continue
			}
			bots = append(bots, BotCollabFriendBot{
				BotID:    bid,
				Name:     firstNonEmptyBotCollab(b.Name, bid),
				Alias:    strings.TrimSpace(b.Alias),
				PseudoID: strings.TrimSpace(b.PseudoID),
			})
		}
		shared := sharedByInvite[inviteID]
		if len(shared) == 0 && len(bots) > 0 {
			shared = make([]string, 0, len(bots))
			for _, b := range bots {
				shared = append(shared, b.BotID)
			}
		}
		out = append(out, BotCollabFriendEntry{
			InviteID:     inviteID,
			UserID:       strings.TrimSpace(row.UserID),
			Contact:      firstNonEmptyBotCollab(row.Contact, row.UserID),
			Direction:    direction,
			Status:       strings.ToLower(strings.TrimSpace(row.Status)),
			CreatedAt:    strings.TrimSpace(row.CreatedAt),
			UpdatedAt:    strings.TrimSpace(row.UpdatedAt),
			Bots:         bots,
			SharedBotIDs: shared,
		})
	}
	return out, nil
}

func botCollabValidBotID(id string) bool {
	if id == "" || len(id) > 200 {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func firstNonEmptyBotCollab(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func parseBotCollabThreads(body []byte) ([]BotCollabThread, error) {
	var payload struct {
		Entries []struct {
			InviteID  string `json:"invite_id"`
			Contact   string `json:"contact"`
			Direction string `json:"direction"`
			Status    string `json:"status"`
			UpdatedAt string `json:"updated_at"`
			CreatedAt string `json:"created_at"`
			Bots      []struct {
				BotID    string `json:"bot_id"`
				Name     string `json:"name"`
				Alias    string `json:"alias"`
				PseudoID string `json:"pseudo_id"`
				Contact  string `json:"contact"`
			} `json:"bots"`
		} `json:"entries"`
		RecentMessages []struct {
			InviteID  string `json:"invite_id"`
			BotID     string `json:"bot_id"`
			Preview   string `json:"preview"`
			CreatedAt string `json:"created_at"`
		} `json:"recent_messages"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errors.New("协作会话暂时无法读取")
	}
	latest := map[string]struct{ preview, at string }{}
	for _, msg := range payload.RecentMessages {
		pseudo := strings.TrimSpace(msg.BotID)
		at := strings.TrimSpace(msg.CreatedAt)
		if pseudo == "" || at == "" {
			continue
		}
		if prev, ok := latest[pseudo]; ok && prev.at >= at {
			continue
		}
		latest[pseudo] = struct{ preview, at string }{strings.TrimSpace(msg.Preview), at}
	}
	out := make([]BotCollabThread, 0)
	seen := map[string]bool{}
	for _, entry := range payload.Entries {
		if strings.TrimSpace(entry.Status) != "accepted" {
			continue
		}
		inviteID := strings.TrimSpace(entry.InviteID)
		direction := strings.ToLower(strings.TrimSpace(entry.Direction))
		if inviteID == "" || (direction != "outgoing" && direction != "incoming") {
			continue
		}
		entryContact := strings.TrimSpace(entry.Contact)
		entryActivity := firstNonEmptyBotCollab(entry.UpdatedAt, entry.CreatedAt)
		for _, bot := range entry.Bots {
			botID := strings.TrimSpace(bot.BotID)
			if botID == "" {
				continue
			}
			var id, title, contact string
			if direction == "outgoing" {
				id = firstNonEmptyBotCollab(bot.PseudoID, "collab:"+inviteID+":"+botID)
				title = firstNonEmptyBotCollab(bot.Alias, bot.Name, botID)
				contact = firstNonEmptyBotCollab(bot.Contact, entryContact)
			} else {
				id = "collab-in:" + inviteID + ":" + botID
				name := firstNonEmptyBotCollab(bot.Name, botID)
				who := firstNonEmptyBotCollab(entryContact, "友好用户")
				title = name + " · 与 " + who + " 协作"
				contact = who
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			thread := BotCollabThread{
				ID: id, InviteID: inviteID, BotID: botID, Direction: direction,
				Contact: contact, Title: title, LastActivityAt: entryActivity,
			}
			if msg, ok := latest[id]; ok {
				thread.LastMessage = msg.preview
				thread.LastActivityAt = msg.at
			}
			out = append(out, thread)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		left, right := out[i].LastActivityAt, out[j].LastActivityAt
		if left == right || left == "" {
			return false
		}
		if right == "" {
			return true
		}
		return left > right
	})
	return out, nil
}

func parseBotCollabMessages(body []byte) (BotCollabThreadPage, error) {
	var payload struct {
		Entries []struct {
			ID         string `json:"id"`
			At         string `json:"at"`
			CreatedSeq int    `json:"created_seq"`
			Seq        int    `json:"seq"`
			Role       string `json:"role"`
			Content    string `json:"content"`
			Data       struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"data"`
		} `json:"entries"`
		Next int `json:"next"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return BotCollabThreadPage{Entries: []BotCollabMessage{}}, errors.New("读取协作消息失败")
	}
	page := BotCollabThreadPage{Entries: make([]BotCollabMessage, 0, len(payload.Entries)), Next: payload.Next}
	for i, entry := range payload.Entries {
		seq := entry.CreatedSeq
		if seq <= 0 {
			seq = entry.Seq
		}
		if seq <= 0 {
			seq = page.Next + i + 1
		}
		role := firstNonEmptyBotCollab(entry.Data.Role, entry.Role)
		content := entry.Data.Content
		if content == "" {
			content = entry.Content
		}
		page.Entries = append(page.Entries, BotCollabMessage{
			ID:  firstNonEmptyBotCollab(entry.ID, fmt.Sprintf("collab-msg-%d", seq)),
			Seq: seq, Role: role, Content: content, At: entry.At,
		})
		if seq > page.Next {
			page.Next = seq
		}
	}
	return page, nil
}

func botCollabCallError(err error) error {
	var status *fileCompanionShareStatus
	if !errors.As(err, &status) || status == nil {
		return err
	}
	msg := strings.TrimSpace(status.message)
	if msg != "" {
		return errors.New(msg)
	}
	switch status.status {
	case http.StatusUnauthorized:
		return errors.New("请先登录 MaClaw Hub")
	case http.StatusNotFound:
		return errors.New("没有找到协作邀请")
	default:
		return fmt.Errorf("协作服务暂时不可用（HTTP %d）", status.status)
	}
}
