package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// Member talk is a short append-only log beside the share index. A line does
// not touch companionDocShares.seq: the desktop treats an unexplained sequence
// bump as a reason to download the whole share list.

const (
	companionTalkMaxMessagesDefault = 200
	companionTalkMaxRunes           = 400
	companionTalkMaxNewlines        = 4
	companionTalkMaxBytes           = 2048
	companionTalkMaxQuote           = 60
	companionTalkMaxFileDefault     = 512 << 10
	companionTalkGap                = 2 * time.Second
	companionTalkWindow             = 10 * time.Minute
	companionTalkWindowMax          = 20
)

var companionTalkIDPattern = regexp.MustCompile(`^ct_[a-z0-9]{16,64}$`)

// companionTalkMaxFile is the on-disk cap. A room that would pass it drops the
// oldest lines and keeps the newest, so a full log can still take a new line.
var companionTalkMaxFile = companionTalkMaxFileDefault

// companionTalkMaxMessages is how many lines a room keeps. The cap is applied
// to the snapshot that is about to be renamed into place, not to memory
// before that rename: a failed write must not drop a line that is still on
// disk, or the next successful write would erase it.
var companionTalkMaxMessages = companionTalkMaxMessagesDefault

type companionTalkAnchor struct {
	Page  int    `json:"page,omitempty"`
	Quote string `json:"quote,omitempty"`
}

type companionTalkMessage struct {
	ID     string               `json:"id"`
	Seq    int                  `json:"seq"`
	Author string               `json:"author"`
	Text   string               `json:"text"`
	At     time.Time            `json:"at"`
	Anchor *companionTalkAnchor `json:"anchor,omitempty"`
}

type companionTalkDisk struct {
	Revision int                    `json:"revision"`
	Messages []companionTalkMessage `json:"messages"`
}

type companionTalkRoom struct {
	mu        sync.Mutex
	cond      *sync.Cond
	loaded    bool
	closed    bool
	writing   bool
	memoryRev int
	published int
	messages  []companionTalkMessage
	fail      error
}

var companionTalkState = struct {
	mu       sync.Mutex
	scanned  bool
	scanning bool
	scanGen  int
	scanWait *sync.Cond
	revs     map[string]int
	rooms    map[string]*companionTalkRoom
}{
	revs:  map[string]int{},
	rooms: map[string]*companionTalkRoom{},
}

var companionTalkRates = struct {
	mu sync.Mutex
	by map[string]companionTalkRate
}{by: map[string]companionTalkRate{}}

type companionTalkRate struct {
	last  time.Time
	start time.Time
	count int
}

// companionTalkNow is the clock the rate limit reads. Tests move it forward.
var companionTalkNow = func() time.Time { return time.Now().UTC() }

var companionTalkRenameHook = struct {
	mu sync.Mutex
	fn func() error
}{}

var errCompanionTalkClosed = errors.New("talk closed")
var errCompanionTalkWrite = errors.New("talk write failed")

func resetCompanionTalk() {
	companionTalkState.mu.Lock()
	companionTalkState.scanned = false
	companionTalkState.scanning = false
	companionTalkState.scanGen++
	companionTalkState.revs = map[string]int{}
	companionTalkState.rooms = map[string]*companionTalkRoom{}
	if companionTalkState.scanWait != nil {
		companionTalkState.scanWait.Broadcast()
	}
	companionTalkState.mu.Unlock()
	companionTalkRates.mu.Lock()
	companionTalkRates.by = map[string]companionTalkRate{}
	companionTalkRates.mu.Unlock()
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = nil
	companionTalkRenameHook.mu.Unlock()
	companionTalkNow = func() time.Time { return time.Now().UTC() }
	companionTalkMaxFile = companionTalkMaxFileDefault
	companionTalkMaxMessages = companionTalkMaxMessagesDefault
}

func companionTalkDir() string {
	index := companionDocShareStatePath()
	if index == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(index), "companion-doc-talk")
}

func companionTalkFilePath(token string) (string, bool) {
	if !companionShareTokenPattern.MatchString(token) {
		return "", false
	}
	dir := companionTalkDir()
	if dir == "" {
		return "", false
	}
	return filepath.Join(dir, token+".json"), true
}

func companionTalkRoomFor(token string) *companionTalkRoom {
	companionTalkState.mu.Lock()
	defer companionTalkState.mu.Unlock()
	room := companionTalkState.rooms[token]
	if room == nil {
		room = &companionTalkRoom{}
		room.cond = sync.NewCond(&room.mu)
		companionTalkState.rooms[token] = room
	}
	return room
}

func companionTalkSetPublished(token string, revision int) {
	companionTalkState.mu.Lock()
	defer companionTalkState.mu.Unlock()
	if revision <= 0 {
		delete(companionTalkState.revs, token)
		return
	}
	if companionTalkState.revs[token] < revision {
		companionTalkState.revs[token] = revision
	}
}

func companionTalkPublished(token string) int {
	companionTalkState.mu.Lock()
	defer companionTalkState.mu.Unlock()
	return companionTalkState.revs[token]
}

// companionTalkRevisionSnapshot copies the published counters. Changes builds
// its rows from this copy and does not take a talk lock while it holds the
// share index lock.
func companionTalkRevisionSnapshot() map[string]int {
	companionTalkEnsureScanned()
	companionTalkState.mu.Lock()
	defer companionTalkState.mu.Unlock()
	out := make(map[string]int, len(companionTalkState.revs))
	for token, revision := range companionTalkState.revs {
		out[token] = revision
	}
	return out
}

func companionTalkEnsureScanned() {
	companionTalkState.mu.Lock()
	if companionTalkState.scanWait == nil {
		companionTalkState.scanWait = sync.NewCond(&companionTalkState.mu)
	}
	for companionTalkState.scanning && !companionTalkState.scanned {
		companionTalkState.scanWait.Wait()
	}
	if companionTalkState.scanned {
		companionTalkState.mu.Unlock()
		return
	}
	companionTalkState.scanning = true
	generation := companionTalkState.scanGen
	companionTalkState.mu.Unlock()

	found := map[string]int{}
	if dir := companionTalkDir(); dir != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				name := entry.Name()
				if !strings.HasSuffix(name, ".json") {
					continue
				}
				token := strings.TrimSuffix(name, ".json")
				if !companionShareTokenPattern.MatchString(token) {
					continue
				}
				revision := companionTalkFileRevision(filepath.Join(dir, name))
				if revision > 0 {
					found[token] = revision
				}
			}
		}
	}

	companionTalkState.mu.Lock()
	if companionTalkState.scanGen != generation {
		companionTalkState.mu.Unlock()
		return
	}
	for token, revision := range found {
		if companionTalkState.revs[token] < revision {
			companionTalkState.revs[token] = revision
		}
	}
	companionTalkState.scanned = true
	companionTalkState.scanning = false
	companionTalkState.scanWait.Broadcast()
	companionTalkState.mu.Unlock()
}

func companionTalkFileRevision(path string) int {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 || info.Size() > int64(companionTalkMaxFile) {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > companionTalkMaxFile {
		return 0
	}
	var head struct {
		Revision int `json:"revision"`
	}
	if json.Unmarshal(raw, &head) != nil || head.Revision < 0 {
		return 0
	}
	return head.Revision
}

func companionTalkLoad(token string) (int, []companionTalkMessage) {
	path, ok := companionTalkFilePath(token)
	if !ok {
		return 0, nil
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 || info.Size() > int64(companionTalkMaxFile) {
		return 0, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > companionTalkMaxFile {
		return 0, nil
	}
	var disk companionTalkDisk
	if json.Unmarshal(raw, &disk) != nil || disk.Revision < 0 {
		return 0, nil
	}
	if disk.Messages == nil {
		disk.Messages = []companionTalkMessage{}
	}
	return disk.Revision, disk.Messages
}

// companionTalkFit drops the oldest lines until the file fits. The newest
// line stays. A single line that cannot fit is a failed write.
func companionTalkFit(revision int, messages []companionTalkMessage) ([]companionTalkMessage, []byte, error) {
	if messages == nil {
		messages = []companionTalkMessage{}
	}
	for {
		body, err := json.Marshal(companionTalkDisk{Revision: revision, Messages: messages})
		if err != nil {
			return nil, nil, err
		}
		if len(body) <= companionTalkMaxFile {
			return messages, body, nil
		}
		// The newest line has to fit by itself. Dropping it would publish an
		// empty file and still move the revision.
		if len(messages) <= 1 {
			return nil, nil, errCompanionTalkWrite
		}
		messages = append([]companionTalkMessage(nil), messages[1:]...)
	}
}

func writeCompanionTalkFile(token string, revision int, messages []companionTalkMessage) ([]companionTalkMessage, error) {
	path, ok := companionTalkFilePath(token)
	if !ok {
		return nil, errCompanionTalkWrite
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	fitted, body, err := companionTalkFit(revision, messages)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), token+".*.tmp")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	companionTalkRenameHook.mu.Lock()
	hook := companionTalkRenameHook.fn
	companionTalkRenameHook.mu.Unlock()
	if hook != nil {
		if err := hook(); err != nil {
			_ = os.Remove(tmpName)
			return nil, err
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	return fitted, nil
}

func (room *companionTalkRoom) applyLoaded(token string, revision int, messages []companionTalkMessage) {
	if room.loaded || room.closed {
		return
	}
	room.messages = messages
	if revision > room.memoryRev {
		room.memoryRev = revision
	}
	if revision > room.published {
		room.published = revision
	}
	room.loaded = true
	if room.published > 0 {
		companionTalkSetPublished(token, room.published)
	}
}

func (room *companionTalkRoom) ensureLoaded(token string) {
	if room.loaded || room.closed {
		return
	}
	revision, messages := companionTalkLoad(token)
	room.applyLoaded(token, revision, messages)
}

// prepare reads the file outside the room lock. The first GET or POST of a
// token is the only caller that hits disk; a second caller finds it loaded.
func (room *companionTalkRoom) prepare(token string) {
	room.mu.Lock()
	if room.loaded || room.closed {
		room.mu.Unlock()
		return
	}
	room.mu.Unlock()
	revision, messages := companionTalkLoad(token)
	room.mu.Lock()
	room.applyLoaded(token, revision, messages)
	room.mu.Unlock()
}

func (room *companionTalkRoom) publishedMessages() []companionTalkMessage {
	out := make([]companionTalkMessage, 0, len(room.messages))
	for _, message := range room.messages {
		if message.Seq <= room.published {
			out = append(out, message)
		}
	}
	return out
}

func companionTalkView(messages []companionTalkMessage, published, after int) (int, bool, []companionTalkMessage) {
	oldest := 0
	if len(messages) > 0 {
		oldest = messages[0].Seq
	}
	if after > published {
		return oldest, true, messages
	}
	out := make([]companionTalkMessage, 0)
	for _, message := range messages {
		if message.Seq > after {
			out = append(out, message)
		}
	}
	return oldest, false, out
}

func (room *companionTalkRoom) write(token string) {
	for {
		room.mu.Lock()
		if room.closed {
			room.writing = false
			room.messages = nil
			room.memoryRev = 0
			room.published = 0
			room.cond.Broadcast()
			room.mu.Unlock()
			if path, ok := companionTalkFilePath(token); ok {
				_ = os.Remove(path)
			}
			companionTalkSetPublished(token, 0)
			return
		}
		if room.memoryRev <= room.published {
			room.writing = false
			room.cond.Broadcast()
			room.mu.Unlock()
			return
		}
		snap := append([]companionTalkMessage(nil), room.messages...)
		revision := room.memoryRev
		room.mu.Unlock()
		limit := companionTalkMaxMessages
		if limit < 1 {
			limit = companionTalkMaxMessagesDefault
		}
		if extra := len(snap) - limit; extra > 0 {
			snap = append([]companionTalkMessage(nil), snap[extra:]...)
		}
		written, err := writeCompanionTalkFile(token, revision, snap)
		room.mu.Lock()
		if room.closed {
			room.writing = false
			room.messages = nil
			room.memoryRev = 0
			room.published = 0
			room.cond.Broadcast()
			room.mu.Unlock()
			if path, ok := companionTalkFilePath(token); ok {
				_ = os.Remove(path)
			}
			companionTalkSetPublished(token, 0)
			return
		}
		if err != nil {
			// Only the snapshot that failed to land is dropped. A line that
			// arrived while this write was in flight stays and is written next.
			kept := make([]companionTalkMessage, 0, len(room.messages))
			maxSeq := room.published
			for _, message := range room.messages {
				if message.Seq <= room.published || message.Seq > revision {
					kept = append(kept, message)
					if message.Seq > maxSeq {
						maxSeq = message.Seq
					}
				}
			}
			room.messages = kept
			room.memoryRev = maxSeq
			if room.memoryRev > room.published {
				room.cond.Broadcast()
				room.mu.Unlock()
				continue
			}
			room.fail = err
			room.writing = false
			room.cond.Broadcast()
			room.mu.Unlock()
			return
		}
		kept := make(map[int]struct{}, len(written))
		for _, message := range written {
			kept[message.Seq] = struct{}{}
		}
		next := make([]companionTalkMessage, 0, len(room.messages))
		for _, message := range room.messages {
			if message.Seq > revision {
				next = append(next, message)
				continue
			}
			if _, ok := kept[message.Seq]; ok {
				next = append(next, message)
			}
		}
		room.messages = next
		if revision > room.published {
			room.published = revision
		}
		room.fail = nil
		room.mu.Unlock()
		companionTalkSetPublished(token, revision)
		room.mu.Lock()
		room.cond.Broadcast()
		room.mu.Unlock()
	}
}

func (room *companionTalkRoom) hasSeq(seq int) bool {
	for _, message := range room.messages {
		if message.Seq == seq {
			return true
		}
	}
	return false
}

func (room *companionTalkRoom) waitPublished(seq int) error {
	room.mu.Lock()
	defer room.mu.Unlock()
	for {
		if room.closed {
			return errCompanionTalkClosed
		}
		// A later line can move published past a seq that this failed
		// snapshot already dropped. Presence is what the waiter owns.
		if !room.hasSeq(seq) {
			if room.fail != nil {
				return room.fail
			}
			return errCompanionTalkWrite
		}
		if room.published >= seq {
			return nil
		}
		if room.fail != nil {
			return room.fail
		}
		room.cond.Wait()
	}
}

// companionTalkClose drops one share's log. The share index lock is not held.
func companionTalkClose(token string) {
	if !companionShareTokenPattern.MatchString(token) {
		return
	}
	room := companionTalkRoomFor(token)
	room.mu.Lock()
	room.closed = true
	for room.writing {
		room.cond.Wait()
	}
	room.messages = nil
	room.memoryRev = 0
	room.published = 0
	room.loaded = true
	room.mu.Unlock()
	if path, ok := companionTalkFilePath(token); ok {
		_ = os.Remove(path)
	}
	companionTalkSetPublished(token, 0)
}

func cleanCompanionTalkText(text string) (string, string) {
	text = strings.TrimSpace(stripTalkControls(text))
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "请填写内容"
	}
	if utf8.RuneCountInString(text) > companionTalkMaxRunes || strings.Count(text, "\n") > companionTalkMaxNewlines || len(text) > companionTalkMaxBytes {
		return "", "内容过长"
	}
	return text, ""
}

func stripTalkControls(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 32 {
			return -1
		}
		switch r {
		case '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069':
			return -1
		default:
			return r
		}
	}, text)
}

func cleanCompanionTalkAnchor(page int, quote string) *companionTalkAnchor {
	quote = strings.TrimSpace(stripTalkControls(quote))
	if quote == "" {
		return nil
	}
	if utf8.RuneCountInString(quote) > companionTalkMaxQuote {
		return nil
	}
	anchor := &companionTalkAnchor{Quote: quote}
	if page >= 1 {
		anchor.Page = page
	}
	return anchor
}

func companionTalkAllow(caller, token string) (int, string, time.Time) {
	now := companionTalkNow()
	key := caller + "\n" + token
	companionTalkRates.mu.Lock()
	defer companionTalkRates.mu.Unlock()
	if len(companionTalkRates.by) > 128 {
		for id, item := range companionTalkRates.by {
			if id == key {
				continue
			}
			if item.start.IsZero() || now.Sub(item.start) >= companionTalkWindow {
				delete(companionTalkRates.by, id)
			}
		}
	}
	rate := companionTalkRates.by[key]
	if !rate.last.IsZero() && now.Sub(rate.last) < companionTalkGap {
		return http.StatusTooManyRequests, "说得太快了", time.Time{}
	}
	if rate.start.IsZero() || now.Sub(rate.start) >= companionTalkWindow {
		rate.start = now
		rate.count = 0
	}
	if rate.count >= companionTalkWindowMax {
		return http.StatusTooManyRequests, "说得太快了", time.Time{}
	}
	rate.last = now
	rate.count++
	companionTalkRates.by[key] = rate
	return 0, "", now
}

// companionTalkRefund gives back a charge when the line never became durable.
// A failed write must not make the next try wait out the gap, and must not
// count toward the 20-line window. The stamp is cleared only when this charge
// is still the latest one, so a line that landed afterwards keeps its own gap.
func companionTalkRefund(caller, token string, charged time.Time) {
	key := caller + "\n" + token
	companionTalkRates.mu.Lock()
	defer companionTalkRates.mu.Unlock()
	rate, ok := companionTalkRates.by[key]
	if !ok {
		return
	}
	if rate.count > 0 {
		rate.count--
	}
	if rate.count == 0 || (!charged.IsZero() && rate.last.Equal(charged)) {
		rate.last = time.Time{}
	}
	companionTalkRates.by[key] = rate
}

func companionTalkAuthor(share companionDocShare, principal *auth.ViewerPrincipal, ownerID, grant string, contacts, groups map[string]struct{}) (string, string, int, string, string) {
	if share.expired(time.Now().UTC()) {
		return "", "", http.StatusGone, "SHARE_EXPIRED", "分享链接已过期"
	}
	if ownerID != "" {
		if share.OwnerID == ownerID || companionShareReceived(share, ownerID, contacts, groups) {
			return ownerID, companionShareOwnerLabel(principal), 0, "", ""
		}
		return "", "", http.StatusForbidden, "SHARE_FORBIDDEN", "看不到这份分享"
	}
	label, hash, ok := companionShareForeignReader(share, grant)
	if !ok {
		return "", "", http.StatusUnauthorized, "UNAUTHORIZED", "请先登录 MaClaw Hub"
	}
	if strings.TrimSpace(label) == "" {
		label = "云端用户"
	}
	return "guest:" + hash, label, 0, "", ""
}

type companionTalkResult struct {
	TalkRevision int                    `json:"talk_revision"`
	OldestSeq    int                    `json:"oldest_seq"`
	Reset        bool                   `json:"reset"`
	Messages     []companionTalkMessage `json:"messages"`
}

func companionTalkResultFrom(room *companionTalkRoom, after int) companionTalkResult {
	messages := room.publishedMessages()
	oldest, reset, visible := companionTalkView(messages, room.published, after)
	if visible == nil {
		visible = []companionTalkMessage{}
	}
	return companionTalkResult{
		TalkRevision: room.published,
		OldestSeq:    oldest,
		Reset:        reset,
		Messages:     visible,
	}
}

func companionTalkReadRoom(token string, after int) (companionTalkResult, error) {
	room := companionTalkRoomFor(token)
	room.prepare(token)
	room.mu.Lock()
	defer room.mu.Unlock()
	if room.closed {
		return companionTalkResult{}, errCompanionTalkClosed
	}
	room.ensureLoaded(token)
	return companionTalkResultFrom(room, after), nil
}

func companionTalkPost(token, id, author, caller, text string, after, page int, quote string) (companionTalkResult, int, string, string) {
	room := companionTalkRoomFor(token)
	room.prepare(token)
	room.mu.Lock()
	if room.closed {
		room.mu.Unlock()
		return companionTalkResult{}, http.StatusNotFound, "SHARE_NOT_FOUND", "分享链接不存在"
	}
	room.ensureLoaded(token)
	replay := 0
	for _, message := range room.messages {
		if message.ID == id {
			replay = message.Seq
			break
		}
	}
	if replay > 0 {
		room.mu.Unlock()
		if err := room.waitPublished(replay); err != nil {
			if errors.Is(err, errCompanionTalkClosed) {
				return companionTalkResult{}, http.StatusNotFound, "SHARE_NOT_FOUND", "分享链接不存在"
			}
			return companionTalkResult{}, http.StatusInternalServerError, "SHARE_FAILED", "无法保存交流"
		}
		room.mu.Lock()
		if room.closed {
			room.mu.Unlock()
			return companionTalkResult{}, http.StatusNotFound, "SHARE_NOT_FOUND", "分享链接不存在"
		}
		result := companionTalkResultFrom(room, after)
		// The caller may already have a newer seq than this line. A normal
		// page would then omit it, and the retry would look like the line
		// was never saved.
		if !result.Reset && after >= replay {
			wider := companionTalkResultFrom(room, replay-1)
			result.Messages = wider.Messages
			result.OldestSeq = wider.OldestSeq
		}
		room.mu.Unlock()
		return result, 0, "", ""
	}
	status, message, charged := companionTalkAllow(caller, token)
	if status != 0 {
		room.mu.Unlock()
		return companionTalkResult{}, status, "TALK_LIMIT", message
	}
	room.fail = nil
	room.memoryRev++
	seq := room.memoryRev
	room.messages = append(room.messages, companionTalkMessage{
		ID:     id,
		Seq:    seq,
		Author: author,
		Text:   text,
		At:     companionTalkNow(),
		Anchor: cleanCompanionTalkAnchor(page, quote),
	})
	if !room.writing {
		room.writing = true
		go room.write(token)
	}
	room.mu.Unlock()
	if err := room.waitPublished(seq); err != nil {
		companionTalkRefund(caller, token, charged)
		if errors.Is(err, errCompanionTalkClosed) {
			return companionTalkResult{}, http.StatusNotFound, "SHARE_NOT_FOUND", "分享链接不存在"
		}
		return companionTalkResult{}, http.StatusInternalServerError, "SHARE_FAILED", "无法保存交流"
	}
	room.mu.Lock()
	result := companionTalkResultFrom(room, after)
	room.mu.Unlock()
	return result, 0, "", ""
}

// CompanionDocumentShareTalkHandler reads or appends the member log.
//
//	GET  /api/mobile/documents/shares/{token}/talk?after=<seq>
//	POST /api/mobile/documents/shares/{token}/talk
func CompanionDocumentShareTalkHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodPost:
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET or POST")
			return
		}
		principal, ownerID, ok := companionViewerIfPresent(w, r, identity)
		if !ok {
			return
		}
		grant := companionReaderGrantHeaderValue(r)
		token := strings.TrimSpace(r.PathValue("token"))
		if !companionShareTokenPattern.MatchString(token) {
			writeError(w, http.StatusNotFound, "SHARE_NOT_FOUND", "分享链接不存在")
			return
		}
		after := 0
		var postID, postText string
		var postPage int
		var postQuote string
		if r.Method == http.MethodGet {
			if raw := strings.TrimSpace(r.URL.Query().Get("after")); raw != "" {
				parsed, err := strconv.Atoi(raw)
				if err != nil || parsed < 0 {
					writeError(w, http.StatusBadRequest, "BAD_REQUEST", "请填写内容")
					return
				}
				after = parsed
			}
		} else {
			raw, err := io.ReadAll(io.LimitReader(r.Body, companionTalkMaxBytes+4096))
			if err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "请填写内容")
				return
			}
			var body struct {
				ID     string `json:"id"`
				Text   string `json:"text"`
				After  int    `json:"after"`
				Anchor struct {
					Page  int    `json:"page"`
					Quote string `json:"quote"`
				} `json:"anchor"`
			}
			if json.Unmarshal(raw, &body) != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "请填写内容")
				return
			}
			postID = strings.TrimSpace(body.ID)
			if !companionTalkIDPattern.MatchString(postID) {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "请填写内容")
				return
			}
			text, message := cleanCompanionTalkText(body.Text)
			if message != "" {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", message)
				return
			}
			postText = text
			if body.After > 0 {
				after = body.After
			}
			postPage = body.Anchor.Page
			postQuote = body.Anchor.Quote
		}
		var contacts map[string]struct{}
		var groups map[string]struct{}
		if ownerID != "" {
			contacts = companionViewerContactSet(identity, r.Context(), principal)
			groups = companionReadableGroupIDs(ownerID, contacts)
		}
		loadCompanionDocShares()
		companionDocShares.Lock()
		share, found := companionDocShares.items[token]
		companionDocShares.Unlock()
		if !found {
			writeError(w, http.StatusNotFound, "SHARE_NOT_FOUND", "分享链接不存在")
			return
		}
		caller, author, status, code, message := companionTalkAuthor(share, principal, ownerID, grant, contacts, groups)
		if status != 0 {
			writeError(w, status, code, message)
			return
		}
		if r.Method == http.MethodGet {
			result, err := companionTalkReadRoom(token, after)
			if errors.Is(err, errCompanionTalkClosed) {
				writeError(w, http.StatusNotFound, "SHARE_NOT_FOUND", "分享链接不存在")
				return
			}
			writeJSON(w, http.StatusOK, result)
			return
		}
		result, status, code, message := companionTalkPost(token, postID, author, caller, postText, after, postPage, postQuote)
		if status != 0 {
			writeError(w, status, code, message)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}
