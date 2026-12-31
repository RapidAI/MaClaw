package guiapp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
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
	Color              string `json:"color,omitempty"`
	Shape              string `json:"shape,omitempty"`
	DesktopAccessLevel string `json:"desktop_access_level,omitempty"`
	DesktopMode        string `json:"desktop_mode,omitempty"`
	DesktopKind        string `json:"desktop_kind,omitempty"`
	LastMessage        string `json:"last_message,omitempty"`
	LastActivityAt     string `json:"last_activity_at,omitempty"`
}

// BotCollabFile is one file attachment on a collaboration message.
type BotCollabFile struct {
	Name   string `json:"name"`
	MIME   string `json:"mime,omitempty"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// BotCollabThreadStatus reports whether the guest bot is queued or executing
// the latest collaboration command.
type BotCollabThreadStatus struct {
	State         string `json:"state"` // idle | queued | running
	ActiveRunID   string `json:"active_run_id,omitempty"`
	PendingNoteID string `json:"pending_note_id,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// BotCollabMessage is one clean line of a collaboration thread. Role is
// relative to the signed-in viewer: user is their side, assistant the other
// person's side.
type BotCollabMessage struct {
	ID        string          `json:"id"`
	NoteID    string          `json:"note_id,omitempty"`
	Seq       int             `json:"seq"`
	Role      string          `json:"role"`
	Content   string          `json:"content"`
	At        string          `json:"at"`
	Files     []BotCollabFile `json:"files,omitempty"`
	Artifacts []string        `json:"artifacts,omitempty"`
}

// BotCollabThreadPage is one incremental read of a collaboration thread.
type BotCollabThreadPage struct {
	Entries []BotCollabMessage     `json:"entries"`
	Next    int                    `json:"next"`
	Status  *BotCollabThreadStatus `json:"status,omitempty"`
}

// BotCollabFriendBot is one shared MBot attached to a friendly-user entry.
type BotCollabFriendBot struct {
	BotID    string `json:"bot_id"`
	Name     string `json:"name"`
	Alias    string `json:"alias,omitempty"`
	PseudoID string `json:"pseudo_id,omitempty"`
	Color    string `json:"color,omitempty"`
	Shape    string `json:"shape,omitempty"`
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
// a collaboration invitation using default permissions ("send", "delegate").
func (a *App) RespondBotCollabInvite(inviteID, action string, botIDs []string) error {
	return a.RespondBotCollabInviteWithPermissions(inviteID, action, botIDs, []string{"send", "delegate"})
}

// RespondBotCollabInviteWithPermissions accepts, rejects or ignores a
// collaboration invitation with explicit permissions. "send" is mandatory;
// "delegate" is optional and enabled by default.
func (a *App) RespondBotCollabInviteWithPermissions(inviteID, action string, botIDs, permissions []string) error {
	inviteID = strings.TrimSpace(inviteID)
	if !botCollabInviteIDMatch.MatchString(inviteID) {
		return errors.New("没有找到协作邀请")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if action != "accept" && action != "reject" && action != "ignore" {
		return errors.New("无效的协作邀请操作")
	}
	normPerms := []string{"send"}
	hasDelegate := len(permissions) == 0
	for _, p := range permissions {
		if strings.EqualFold(strings.TrimSpace(p), "delegate") {
			hasDelegate = true
		}
	}
	if hasDelegate {
		normPerms = append(normPerms, "delegate")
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
	payload, _ := json.Marshal(map[string]any{"action": action, "bot_ids": botIDs, "permissions": normPerms})
	_, err = a.fileCompanionHubJSON(http.MethodPost, hub+"/api/v1/bot-collab/invites/"+url.PathEscape(inviteID)+"/respond", viewer, payload)
	if err != nil {
		return botCollabCallError(err)
	}
	return nil
}

// UpdateBotCollabPermissions updates collaboration permissions after acceptance.
// "send" is always enforced; "delegate" is optional.
func (a *App) UpdateBotCollabPermissions(inviteID string, permissions []string) error {
	inviteID = strings.TrimSpace(inviteID)
	if !botCollabInviteIDMatch.MatchString(inviteID) {
		return errors.New("没有找到协作邀请")
	}
	normPerms := []string{"send"}
	for _, p := range permissions {
		if strings.EqualFold(strings.TrimSpace(p), "delegate") {
			normPerms = append(normPerms, "delegate")
			break
		}
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"permissions": normPerms})
	_, err = a.fileCompanionHubJSON(http.MethodPost, hub+"/api/v1/bot-collab/invites/"+url.PathEscape(inviteID)+"/permissions", viewer, payload)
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
	return a.SendBotCollabMessageWithFiles(inviteID, botID, direction, text, clientMessageID, nil)
}

// BotCollabUploadFile is one base64-encoded file attachment sent from the
// frontend (file picker, drag-drop, or clipboard paste).
type BotCollabUploadFile struct {
	Name string `json:"name"`
	MIME string `json:"mime,omitempty"`
	Data string `json:"data"`
}

// SendBotCollabMessageWithAttachments posts one message with optional
// base64-encoded file attachments (up to 3 files, 8MB each) into a
// collaboration thread.
func (a *App) SendBotCollabMessageWithAttachments(inviteID, botID, direction, text, clientMessageID string, files []BotCollabUploadFile) error {
	wireFiles := make([]BotCollabUploadFile, 0, len(files))
	for _, f := range files {
		if len(wireFiles) >= 3 {
			break
		}
		name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(f.Name), "\\", "/"))
		data := strings.TrimSpace(f.Data)
		if name == "" || name == "." || name == ".." || data == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(raw) == 0 || len(raw) > (8<<20) {
			return fmt.Errorf("附件无效或超过 8MB 上限：%s", name)
		}
		mt := strings.TrimSpace(f.MIME)
		if mt == "" {
			mt = mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
		}
		if mt == "" {
			mt = http.DetectContentType(raw)
		}
		wireFiles = append(wireFiles, BotCollabUploadFile{Name: name, MIME: mt, Data: data})
	}
	return a.sendBotCollabMessage(inviteID, botID, direction, text, clientMessageID, wireFiles)
}

// SendBotCollabMessageWithFiles posts one message with optional local file
// attachments (up to 3 files, 8MB each) into a collaboration thread.
func (a *App) SendBotCollabMessageWithFiles(inviteID, botID, direction, text, clientMessageID string, filePaths []string) error {
	var wireFiles []BotCollabUploadFile
	for _, fp := range filePaths {
		if len(wireFiles) >= 3 {
			break
		}
		fp = strings.TrimSpace(fp)
		if fp == "" {
			continue
		}
		if blocked, reason := bubaoIsSensitiveArtifactPath(fp); blocked {
			return errors.New(reason)
		}
		info, serr := os.Stat(fp)
		if serr != nil || info.IsDir() {
			return fmt.Errorf("无法读取附件：%s", filepath.Base(fp))
		}
		if info.Size() == 0 || info.Size() > (8<<20) {
			return fmt.Errorf("附件大小需在 1B 到 8MB 之间：%s", filepath.Base(fp))
		}
		raw, rerr := os.ReadFile(fp)
		if rerr != nil {
			return fmt.Errorf("读取附件失败：%s", filepath.Base(fp))
		}
		mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(fp)))
		if mt == "" {
			mt = http.DetectContentType(raw)
		}
		wireFiles = append(wireFiles, BotCollabUploadFile{
			Name: filepath.Base(fp),
			MIME: mt,
			Data: base64.StdEncoding.EncodeToString(raw),
		})
	}
	return a.sendBotCollabMessage(inviteID, botID, direction, text, clientMessageID, wireFiles)
}

func (a *App) sendBotCollabMessage(inviteID, botID, direction, text, clientMessageID string, wireFiles []BotCollabUploadFile) error {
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
	if text == "" && len(wireFiles) == 0 {
		return errors.New("协作消息不能为空")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	fields := map[string]any{"text": text, "client_message_id": clientMessageID}
	if len(wireFiles) > 0 {
		fields["files"] = wireFiles
	}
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

// DownloadBotCollabFile downloads one file attachment from a collaboration
// message into the user's Downloads/MaClawCollab folder and returns the local
// file path.
func (a *App) DownloadBotCollabFile(inviteID, botID, noteID, fileName string) (string, error) {
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	noteID = strings.TrimSpace(noteID)
	fileName = strings.TrimSpace(fileName)
	if !botCollabInviteIDMatch.MatchString(inviteID) || !botCollabValidBotID(botID) || noteID == "" || fileName == "" {
		return "", errors.New("无效的协作文件请求")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return "", err
	}
	endpoint := hub + "/api/v1/bot-collab/invites/" + url.PathEscape(inviteID) +
		"/messages/" + url.PathEscape(noteID) + "/files/" + url.PathEscape(fileName) +
		"?bot_id=" + url.QueryEscape(botID)
	body, err := a.fileCompanionHubJSON(http.MethodGet, endpoint, viewer, nil)
	if err != nil {
		return "", botCollabCallError(err)
	}
	var resp struct {
		Name string `json:"name"`
		Data string `json:"data"`
		URL  string `json:"url"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return "", errors.New("下载协作文件失败")
	}
	var raw []byte
	if dataStr := strings.TrimSpace(resp.Data); dataStr != "" {
		raw, err = base64.StdEncoding.DecodeString(dataStr)
		if err != nil {
			return "", errors.New("解析协作文件失败")
		}
	} else if fileURL := strings.TrimSpace(resp.URL); fileURL != "" {
		target := fileURL
		if strings.HasPrefix(fileURL, "/") && !strings.HasPrefix(fileURL, "//") {
			target = strings.TrimRight(hub, "/") + fileURL
		}
		parsedTarget, perr := url.Parse(target)
		parsedHub, herr := url.Parse(hub)
		if perr != nil || herr != nil || (parsedTarget.Scheme != "http" && parsedTarget.Scheme != "https") || !strings.EqualFold(parsedTarget.Host, parsedHub.Host) {
			return "", errors.New("协作文件下载地址无效")
		}
		req, rerr := http.NewRequest(http.MethodGet, target, nil)
		if rerr != nil {
			return "", errors.New("下载协作文件失败")
		}
		client := &http.Client{Timeout: 60 * time.Second}
		hresp, derr := client.Do(req)
		if derr != nil || hresp == nil {
			return "", errors.New("下载协作文件失败")
		}
		defer hresp.Body.Close()
		if hresp.StatusCode < 200 || hresp.StatusCode >= 300 {
			return "", fmt.Errorf("下载协作文件失败（HTTP %d）", hresp.StatusCode)
		}
		const maxDownload = 64 << 20
		raw, err = io.ReadAll(io.LimitReader(hresp.Body, maxDownload+1))
		if err != nil || len(raw) == 0 || len(raw) > maxDownload {
			return "", errors.New("下载协作文件失败或文件过大")
		}
	} else {
		return "", errors.New("下载协作文件失败")
	}
	safeName := filepath.Base(strings.ReplaceAll(firstNonEmptyBotCollab(resp.Name, fileName), "\\", "/"))
	if safeName == "" || safeName == "." || safeName == ".." {
		safeName = "collab-file"
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Downloads", "MaClawCollab")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := uniqueCollabDownloadPath(dir, safeName)
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		return "", err
	}
	return dst, nil
}

func uniqueCollabDownloadPath(dir, name string) string {
	candidate := filepath.Join(dir, name)
	if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i <= 100; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(next); errors.Is(err, os.ErrNotExist) {
			return next
		}
	}
	return candidate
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
				Color              string `json:"color"`
				Shape              string `json:"shape"`
				DesktopAccessLevel string `json:"desktop_access_level"`
				DesktopMode        string `json:"desktop_mode"`
				DesktopKind        string `json:"desktop_kind"`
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
				Color:    strings.TrimSpace(b.Color),
				Shape:    strings.TrimSpace(b.Shape),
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
				Color              string `json:"color"`
				Shape              string `json:"shape"`
				DesktopAccessLevel string `json:"desktop_access_level"`
				DesktopMode        string `json:"desktop_mode"`
				DesktopKind        string `json:"desktop_kind"`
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
				Contact: contact, Title: title,
				Color:              strings.TrimSpace(bot.Color),
				Shape:              strings.TrimSpace(bot.Shape),
				DesktopAccessLevel: strings.TrimSpace(bot.DesktopAccessLevel),
				DesktopMode:        strings.TrimSpace(bot.DesktopMode),
				DesktopKind:        strings.TrimSpace(bot.DesktopKind),
				LastActivityAt:     entryActivity,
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
			ID         string          `json:"id"`
			NoteID     string          `json:"note_id"`
			At         string          `json:"at"`
			CreatedSeq int             `json:"created_seq"`
			Seq        int             `json:"seq"`
			Role       string          `json:"role"`
			Content    string          `json:"content"`
			Files      []BotCollabFile `json:"files"`
			Data       struct {
				Role      string          `json:"role"`
				Content   string          `json:"content"`
				Files     []BotCollabFile `json:"files"`
				Artifacts []string        `json:"artifacts"`
			} `json:"data"`
		} `json:"entries"`
		Next   int                    `json:"next"`
		Status *BotCollabThreadStatus `json:"status"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return BotCollabThreadPage{Entries: []BotCollabMessage{}}, errors.New("读取协作消息失败")
	}
	page := BotCollabThreadPage{
		Entries: make([]BotCollabMessage, 0, len(payload.Entries)),
		Next:    payload.Next,
		Status:  payload.Status,
	}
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
		files := entry.Data.Files
		if len(files) == 0 {
			files = entry.Files
		}
		page.Entries = append(page.Entries, BotCollabMessage{
			ID:        firstNonEmptyBotCollab(entry.ID, fmt.Sprintf("collab-msg-%d", seq)),
			NoteID:    strings.TrimSpace(entry.NoteID),
			Seq:       seq,
			Role:      role,
			Content:   content,
			At:        entry.At,
			Files:     files,
			Artifacts: entry.Data.Artifacts,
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
