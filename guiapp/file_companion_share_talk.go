package guiapp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// fileCompanionTalkNotice is one room whose published counter moved.
// HubOrigin is empty when the room lives on the hub this desktop is logged into.
type fileCompanionTalkNotice struct {
	Token     string `json:"token"`
	HubOrigin string `json:"hub_origin,omitempty"`
	Revision  int    `json:"revision"`
}

// fileCompanionTalkBroadcast remembers the highest talk revision this process
// has already announced. A stale remote snapshot must not walk it backwards.
// Tokens missing from a real changes body are dropped. A round with no share
// rows (signed out, offline, old hub) does not touch the map.
var fileCompanionTalkBroadcast struct {
	mu   sync.Mutex
	seen map[string]int
}

// fileCompanionTalkUnsupported remembers a hub origin whose talk route 404s
// without the share-missing message. One origin is remembered once.
var fileCompanionTalkUnsupported struct {
	mu   sync.Mutex
	hubs map[string]bool
}

func fileCompanionTalkKey(origin, token string) string {
	return fileCompanionHubOrigin(origin) + "\n" + strings.TrimSpace(token)
}

func resetFileCompanionTalkBroadcast() {
	fileCompanionTalkBroadcast.mu.Lock()
	fileCompanionTalkBroadcast.seen = map[string]int{}
	fileCompanionTalkBroadcast.mu.Unlock()
	fileCompanionTalkUnsupported.mu.Lock()
	fileCompanionTalkUnsupported.hubs = map[string]bool{}
	fileCompanionTalkUnsupported.mu.Unlock()
}

func fileCompanionTalkOriginUnsupported(origin string) bool {
	fileCompanionTalkUnsupported.mu.Lock()
	defer fileCompanionTalkUnsupported.mu.Unlock()
	return fileCompanionTalkUnsupported.hubs[fileCompanionHubOrigin(origin)]
}

func fileCompanionTalkRememberUnsupported(origin string) {
	origin = fileCompanionHubOrigin(origin)
	if origin == "" {
		return
	}
	fileCompanionTalkUnsupported.mu.Lock()
	if fileCompanionTalkUnsupported.hubs == nil {
		fileCompanionTalkUnsupported.hubs = map[string]bool{}
	}
	fileCompanionTalkUnsupported.hubs[origin] = true
	fileCompanionTalkUnsupported.mu.Unlock()
}

// noteFileCompanionShareTalk publishes rooms whose talk counter increased.
// It does not download the share list, write the library, or change quiet.
func (a *App) noteFileCompanionShareTalk(changes fileCompanionShareChanges) {
	if a == nil || (!changes.HasShares && !changes.HasRemoteShares) {
		return
	}
	present := map[string]fileCompanionTalkNotice{}
	if changes.HasShares {
		for _, row := range changes.Shares {
			token := strings.TrimSpace(row.Token)
			if !fileCompanionShareTokenMatch.MatchString(token) {
				continue
			}
			present[fileCompanionTalkKey("", token)] = fileCompanionTalkNotice{Token: token, Revision: row.TalkRevision}
		}
	}
	if changes.HasRemoteShares {
		for _, row := range changes.RemoteShares {
			token := strings.TrimSpace(row.Token)
			origin := fileCompanionHubOrigin(row.HubOrigin)
			if !fileCompanionShareTokenMatch.MatchString(token) || origin == "" {
				continue
			}
			present[fileCompanionTalkKey(origin, token)] = fileCompanionTalkNotice{Token: token, HubOrigin: origin, Revision: row.TalkRevision}
		}
	}
	fileCompanionTalkBroadcast.mu.Lock()
	if fileCompanionTalkBroadcast.seen == nil {
		fileCompanionTalkBroadcast.seen = map[string]int{}
	}
	moved := make([]fileCompanionTalkNotice, 0)
	for key, notice := range present {
		prev, seen := fileCompanionTalkBroadcast.seen[key]
		if !seen {
			fileCompanionTalkBroadcast.seen[key] = notice.Revision
			if notice.Revision > 0 {
				moved = append(moved, notice)
			}
			continue
		}
		if notice.Revision > prev {
			fileCompanionTalkBroadcast.seen[key] = notice.Revision
			moved = append(moved, notice)
		}
	}
	for key := range fileCompanionTalkBroadcast.seen {
		origin, _, _ := strings.Cut(key, "\n")
		if origin == "" && !changes.HasShares {
			continue
		}
		if origin != "" && !changes.HasRemoteShares {
			continue
		}
		if _, ok := present[key]; !ok {
			delete(fileCompanionTalkBroadcast.seen, key)
		}
	}
	fileCompanionTalkBroadcast.mu.Unlock()
	if len(moved) == 0 {
		return
	}
	a.emitEvent("file-companion:talk", moved)
}

// noteFileCompanionShareTalkPosted raises the local cursor after a send so
// the same revision coming back on the next poll does not fetch again.
func noteFileCompanionShareTalkPosted(origin, token string, revision int) {
	if revision <= 0 || !fileCompanionShareTokenMatch.MatchString(strings.TrimSpace(token)) {
		return
	}
	key := fileCompanionTalkKey(origin, token)
	fileCompanionTalkBroadcast.mu.Lock()
	defer fileCompanionTalkBroadcast.mu.Unlock()
	if fileCompanionTalkBroadcast.seen == nil {
		fileCompanionTalkBroadcast.seen = map[string]int{}
	}
	if revision > fileCompanionTalkBroadcast.seen[key] {
		fileCompanionTalkBroadcast.seen[key] = revision
	}
}

// FileCompanionShareTalkMessage is one line in a share room.
type FileCompanionShareTalkMessage struct {
	ID     string                        `json:"id"`
	Seq    int                           `json:"seq"`
	Author string                        `json:"author"`
	Text   string                        `json:"text"`
	At     string                        `json:"at"`
	Anchor *FileCompanionShareTalkAnchor `json:"anchor,omitempty"`
}

// FileCompanionShareTalkAnchor is an optional quote. Page is 0 when the
// document is not paged.
type FileCompanionShareTalkAnchor struct {
	Quote string `json:"quote,omitempty"`
	Page  int    `json:"page,omitempty"`
}

// FileCompanionShareTalkResult is a talk GET or POST. Unsupported is set when
// this origin has no talk route; that is not a deleted share.
type FileCompanionShareTalkResult struct {
	Unsupported  bool                            `json:"unsupported"`
	TalkRevision int                             `json:"talk_revision"`
	OldestSeq    int                             `json:"oldest_seq"`
	Reset        bool                            `json:"reset"`
	Messages     []FileCompanionShareTalkMessage `json:"messages"`
}

func fileCompanionTalkIsOldHub(err error) bool {
	var status *fileCompanionShareStatus
	if !errors.As(err, &status) || status == nil {
		return false
	}
	return status.status == http.StatusNotFound && !strings.Contains(status.message, "分享链接不存在")
}

func (a *App) fileCompanionTalkCall(token string) (target, viewer, grant, origin string, foreign bool, err error) {
	token = strings.TrimSpace(token)
	if !fileCompanionShareTokenMatch.MatchString(token) {
		return "", "", "", "", false, errors.New("分享链接不存在")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return "", "", "", "", false, err
	}
	item, _ := a.fileCompanionCloudByToken(token)
	item.Token = token
	target, viewer, grant, foreign = a.fileCompanionShareCall(hub, viewer, item)
	if foreign && grant == "" {
		return "", "", "", "", false, errors.New("请重新导入分享链接")
	}
	origin = target
	if !foreign {
		origin = fileCompanionHubOrigin(hub)
	}
	return target, viewer, grant, origin, foreign, nil
}

func decodeFileCompanionShareTalk(body []byte) (FileCompanionShareTalkResult, error) {
	var payload struct {
		TalkRevision int                             `json:"talk_revision"`
		OldestSeq    int                             `json:"oldest_seq"`
		Reset        bool                            `json:"reset"`
		Messages     []FileCompanionShareTalkMessage `json:"messages"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Messages == nil {
		return FileCompanionShareTalkResult{}, errors.New("交流无法读取")
	}
	return FileCompanionShareTalkResult{
		TalkRevision: payload.TalkRevision,
		OldestSeq:    payload.OldestSeq,
		Reset:        payload.Reset,
		Messages:     payload.Messages,
	}, nil
}

// FetchFileCompanionShareTalk reads the room for one share token.
// after is the newest sequence this window already has.
func (a *App) FetchFileCompanionShareTalk(token string, after int) (FileCompanionShareTalkResult, error) {
	var empty FileCompanionShareTalkResult
	if a == nil {
		return empty, errors.New("app unavailable")
	}
	target, viewer, grant, origin, foreign, err := a.fileCompanionTalkCall(token)
	if err != nil {
		return empty, err
	}
	if fileCompanionTalkOriginUnsupported(origin) {
		empty.Unsupported = true
		return empty, nil
	}
	endpoint := target + "/api/mobile/documents/shares/" + url.PathEscape(token) + "/talk?after=" + itoaNonNeg(after)
	body, err := a.fileCompanionHubJSONAs(http.MethodGet, endpoint, viewer, grant, nil, foreign)
	if err != nil {
		if fileCompanionTalkIsOldHub(err) {
			fileCompanionTalkRememberUnsupported(origin)
			empty.Unsupported = true
			return empty, nil
		}
		return empty, err
	}
	return decodeFileCompanionShareTalk(body)
}

// PostFileCompanionShareTalk sends one line to the room named by token.
// The author is the logged-in person on that hub; this call does not send one.
func (a *App) PostFileCompanionShareTalk(token, id, text string, after, page int, quote string) (FileCompanionShareTalkResult, error) {
	var empty FileCompanionShareTalkResult
	if a == nil {
		return empty, errors.New("app unavailable")
	}
	token = strings.TrimSpace(token)
	id = strings.TrimSpace(id)
	text = strings.TrimSpace(text)
	if id == "" || text == "" {
		return empty, errors.New("请填写内容")
	}
	target, viewer, grant, origin, foreign, err := a.fileCompanionTalkCall(token)
	if err != nil {
		return empty, err
	}
	if fileCompanionTalkOriginUnsupported(origin) {
		empty.Unsupported = true
		return empty, nil
	}
	payload := map[string]any{"id": id, "text": text, "after": after}
	quote = strings.TrimSpace(quote)
	if quote != "" {
		anchor := map[string]any{"quote": quote}
		if page >= 1 {
			anchor["page"] = page
		}
		payload["anchor"] = anchor
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return empty, errors.New("无法发送")
	}
	endpoint := target + "/api/mobile/documents/shares/" + url.PathEscape(token) + "/talk"
	body, err := a.fileCompanionHubJSONAs(http.MethodPost, endpoint, viewer, grant, raw, foreign)
	if err != nil {
		if fileCompanionTalkIsOldHub(err) {
			fileCompanionTalkRememberUnsupported(origin)
			empty.Unsupported = true
			return empty, nil
		}
		return empty, err
	}
	result, err := decodeFileCompanionShareTalk(body)
	if err != nil {
		return empty, err
	}
	// Home rooms are announced with an empty origin. A cursor stored under the
	// hub URL would miss that key, and the next quiet poll would fetch again.
	cursorOrigin := origin
	if !foreign {
		cursorOrigin = ""
	}
	noteFileCompanionShareTalkPosted(cursorOrigin, token, result.TalkRevision)
	return result, nil
}

func itoaNonNeg(n int) string {
	if n < 0 {
		n = 0
	}
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
