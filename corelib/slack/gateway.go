package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// channelListTTL keeps conversations.list off the per-poll path. That
	// method is a low-rate Slack API; calling it every few seconds gets the
	// bot throttled and then every channel goes quiet.
	channelListTTL = 8 * time.Second
	// historyBatch is how many conversations are read each poll. Reading
	// every DM every few seconds exceeds Slack's history limit once a
	// workspace has more than a couple of conversations.
	historyBatch = 3
	// initialLookback is only clock skew. The cursor is the moment polling
	// starts, so a message sent after connect is delivered and older history
	// is not replayed when the app restarts.
	initialLookback = 2 * time.Second
	// slackTextLimit is under Slack's 40k character cap so a long reply is
	// posted in order instead of being rejected whole.
	slackTextLimit = 35000
	// fatalAuthWait is how long to sit idle after Slack rejects the token.
	// Retrying every poll cannot fix a revoked token and only burns the limit.
	fatalAuthWait = 2 * time.Minute
	// threadScanEvery is how often a conversation is checked for replies
	// posted under an older message. Those do not appear in the normal
	// history window.
	threadScanEvery = 20 * time.Second
)

// IncomingMessage is one new Slack DM or group DM addressed to the bot.
type IncomingMessage struct {
	ChannelID string
	UserID    string
	Text      string
	TS        string
	// ThreadTS is the parent message when this arrived as a thread reply.
	// Replies stay in that thread.
	ThreadTS string
}

// MessageHandler receives a message. It may run longer than one poll.
type MessageHandler func(msg IncomingMessage)

// StatusCallback reports connecting, connected, reconnecting, or error.
type StatusCallback func(status string)

// Gateway polls Slack for new direct messages and posts replies.
// Socket Mode needs an extra app token that browser login does not return,
// so a connected workspace is read with the bot token from OAuth.
type Gateway struct {
	token           string
	botUserID       string
	handler         MessageHandler
	onStatus        StatusCallback
	client          *http.Client
	apiBase         string
	pollEvery       time.Duration
	threadScanEvery time.Duration

	mu      sync.Mutex
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	running bool

	userLocks   map[string]*sync.Mutex
	userLocksMu sync.Mutex
	handlerWg   sync.WaitGroup

	// cursors are the conversations.history watermark, per conversation.
	// One global cursor drops a message when a newer conversation advances
	// it past a channel whose read failed. threadCursors is that
	// conversation's reply floor, fixed when the conversation is first
	// polled: a reply under an older message has a ts behind a newer
	// top-level message, and sharing the history watermark drops that reply.
	// parentCursors moves per thread. One conversation-wide reply cursor
	// drops a reply the same way, when a newer thread advances it past a
	// thread whose read failed.
	// startedAt is fixed when polling begins. A channel discovered later
	// still uses it, so the DM that just arrived is not treated as history.
	startedAt     string
	cursors       map[string]string
	threadCursors map[string]string
	parentCursors map[string]string
	// replyCounts is the last sealed gauge. An equal count is not the same
	// set of replies: a delete and a new reply can land back on that number.
	// latest_reply on the parent is the ts that unseals that case.
	replyCounts  map[string]int
	threadScanAt map[string]time.Time
	// seenParents remembers a top-level message after it leaves the newest
	// history page. The page is only the latest 15; a later reply on an
	// older parent never comes back through that page. The inner value is
	// the last reply cursor observed for that parent, empty until one is.
	// parentScanAt is that parent's own probe interval, same key as the
	// reply gauge, so a quiet parent is not fetched on every scan.
	seenParents   map[string]map[string]string
	parentScanAt  map[string]time.Time
	channelIDs    []string
	channelsAt    time.Time
	channelCursor int
	// A conversations.list walk that stops after a few pages is not the
	// whole set. The cursor and the ids already read stay until the walk
	// finishes; the next refresh continues instead of starting over.
	channelWalkCursor string
	channelWalkIDs    []string
	// historyResumeCursor is the conversations.history page still unread.
	// historyHigh is the newest ts seen while that resume is open. The
	// watermark moves to it only when the resume is finished, so a full
	// page does not skip the older messages the cursor had not reached.
	historyResumeCursor map[string]string
	historyHigh         map[string]string
	lastErrByChan       map[string]string
	errText             string
}

// rateLimitError is Slack's 429 or {"error":"ratelimited"}.
type rateLimitError struct {
	wait time.Duration
}

func (e *rateLimitError) Error() string {
	if e == nil {
		return "ratelimited"
	}
	return "ratelimited"
}

// NewGateway creates a gateway. botUserID may be empty; auth.test fills it.
func NewGateway(token, botUserID string, handler MessageHandler) *Gateway {
	return &Gateway{
		token:           strings.TrimSpace(token),
		botUserID:       strings.TrimSpace(botUserID),
		handler:         handler,
		client:          &http.Client{Timeout: 25 * time.Second},
		apiBase:         "https://slack.com/api",
		pollEvery:       3 * time.Second,
		threadScanEvery: threadScanEvery,
		userLocks:       make(map[string]*sync.Mutex),
	}
}

// SetStatusCallback receives connection status changes.
func (g *Gateway) SetStatusCallback(cb StatusCallback) {
	if g == nil {
		return
	}
	g.onStatus = cb
}

// Start verifies the bot token and begins polling.
func (g *Gateway) Start(ctx context.Context) error {
	if g == nil || g.token == "" {
		return fmt.Errorf("slack: bot token is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	if g.running {
		g.mu.Unlock()
		return nil
	}
	if g.startedAt == "" {
		g.startedAt = slackTSNowOffset(-initialLookback)
	}
	userID, err := g.authTest(ctx)
	if err != nil {
		g.mu.Unlock()
		return err
	}
	if userID != "" {
		g.botUserID = userID
	}
	pollCtx, cancel := context.WithCancel(ctx)
	g.cancel = cancel
	g.running = true
	g.wg.Add(1)
	go g.pollLoop(pollCtx)
	g.mu.Unlock()
	g.emit("connecting")
	return nil
}

// Stop ends polling and waits for in-flight replies.
func (g *Gateway) Stop() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	if !g.running {
		g.mu.Unlock()
		return nil
	}
	if g.cancel != nil {
		g.cancel()
	}
	g.running = false
	g.cancel = nil
	g.mu.Unlock()
	g.wg.Wait()
	g.handlerWg.Wait()
	g.emit("disconnected")
	return nil
}

// SendText posts a message into a Slack conversation.
func (g *Gateway) SendText(ctx context.Context, channelID, text string) error {
	if g == nil || g.token == "" {
		return fmt.Errorf("slack gateway unavailable")
	}
	channelID = strings.TrimSpace(channelID)
	text = strings.TrimSpace(text)
	if channelID == "" || text == "" {
		return fmt.Errorf("slack message is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return g.SendThreadText(ctx, channelID, "", text)
}

// SendThreadText posts into a thread when threadTS is set, and into the
// conversation itself when it is empty.
func (g *Gateway) SendThreadText(ctx context.Context, channelID, threadTS, text string) error {
	if g == nil || g.token == "" {
		return fmt.Errorf("slack gateway unavailable")
	}
	channelID = strings.TrimSpace(channelID)
	threadTS = strings.TrimSpace(threadTS)
	text = strings.TrimSpace(text)
	if channelID == "" || text == "" {
		return fmt.Errorf("slack message is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, part := range splitSlackText(text) {
		if err := g.postMessage(ctx, channelID, threadTS, part); err != nil {
			return err
		}
	}
	return nil
}

func (g *Gateway) postMessage(ctx context.Context, channelID, threadTS, text string) error {
	var payload struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	body := map[string]any{
		"channel":      channelID,
		"text":         text,
		"mrkdwn":       false,
		"unfurl_links": false,
		"unfurl_media": false,
	}
	if threadTS != "" {
		body["thread_ts"] = threadTS
	}
	if err := g.post(ctx, "chat.postMessage", body, &payload); err != nil {
		return err
	}
	if !payload.OK {
		if payload.Error == "" {
			payload.Error = "unknown"
		}
		return fmt.Errorf("slack post failed: %s", payload.Error)
	}
	return nil
}

// LastError is the latest poll or auth failure, in a form safe to show.
func (g *Gateway) LastError() string {
	if g == nil {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.errText
}

func (g *Gateway) pollLoop(ctx context.Context) {
	defer g.wg.Done()
	g.setError(nil)
	g.emit("connected")
	var lastLogged string
	for {
		if ctx.Err() != nil {
			return
		}
		err := g.pollOnce(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if err.Error() != lastLogged {
				log.Printf("[slack/gw] poll: %v", err)
				lastLogged = err.Error()
			}
			g.setError(err)
			wait := g.pollEvery
			if isTerminalSlackError(err) {
				g.emit("error")
				wait = fatalAuthWait
			} else {
				g.emit("reconnecting")
				if isRateLimit(err) {
					wait = rateLimitWait(err)
				}
			}
			if !sleepCtx(ctx, wait) {
				return
			}
			continue
		}
		lastLogged = ""
		g.setError(nil)
		g.emit("connected")
		if !sleepCtx(ctx, g.pollEvery) {
			return
		}
	}
}

func (g *Gateway) pollOnce(ctx context.Context) error {
	if err := g.refreshChannels(ctx); err != nil {
		return err
	}
	for _, channelID := range g.nextChannels() {
		wm := g.cursorOf(channelID)
		// Read before the history watermark moves. The thread cursor is
		// seeded here, from the same start instant, not from a top-level ts.
		threadWM := g.threadCursorOf(channelID)
		messages, next, err := g.history(ctx, channelID, wm, g.historyResume(channelID))
		if err != nil {
			if isRateLimit(err) || isTerminalSlackError(err) {
				return err
			}
			g.logChannelError(channelID, err)
			continue
		}
		g.clearChannelError(channelID)
		newest := wm
		for _, msg := range messages {
			// Register the parent even when this row is dropped or already
			// past the watermark. A thread_broadcast is not itself a parent:
			// it names the parent in thread_ts, and that parent may already
			// have left this page. The channel copy is not a delivery.
			g.rememberHistoryParent(channelID, msg)
			if slackTSAfter(msg.TS, newest) {
				newest = msg.TS
			}
			if !g.acceptMessage(msg) || !slackTSAfter(msg.TS, wm) {
				continue
			}
			g.dispatch(incomingFrom(channelID, msg))
		}
		// History only moves for top-level timestamps. A thread reply's ts
		// must not become the oldest bound for a top-level message that
		// has not been returned yet. A page that still has a cursor has not
		// reached the older messages, so the watermark stays and the next
		// poll continues from that cursor.
		if next != "" {
			g.setHistoryResume(channelID, next, newest)
		} else if high := g.clearHistoryResume(channelID); slackTSAfter(newest, high) {
			if slackTSAfter(newest, wm) {
				g.setWatermark(channelID, newest)
			}
		} else if slackTSAfter(high, wm) {
			g.setWatermark(channelID, high)
		}
		// Replies under an older parent never show up in this history
		// window. Scan them on their own cursor even when this page has
		// new top-level messages; otherwise a busy channel never looks.
		if err := g.consumeThreadReplies(ctx, channelID, threadWM); err != nil {
			if isRateLimit(err) || isTerminalSlackError(err) {
				return err
			}
			g.logChannelError(channelID+":thread", err)
		}
	}
	return nil
}

func (g *Gateway) refreshChannels(ctx context.Context) error {
	g.mu.Lock()
	ttl := channelListTTL
	if len(g.channelIDs) == 0 {
		// No conversation yet. Keep looking; an 8s cache hides the first DM.
		ttl = 4 * time.Second
	}
	fresh := !g.channelsAt.IsZero() && time.Since(g.channelsAt) < ttl
	g.mu.Unlock()
	if fresh {
		return nil
	}
	ids, complete, err := g.listIMChannels(ctx)
	if err != nil {
		return err
	}
	g.mu.Lock()
	if complete || len(g.channelIDs) == 0 {
		g.channelIDs = ids
	} else {
		g.channelIDs = mergeChannelIDs(g.channelIDs, ids)
	}
	g.channelsAt = time.Now()
	g.mu.Unlock()
	return nil
}

func (g *Gateway) nextChannels() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := len(g.channelIDs)
	if n == 0 {
		return nil
	}
	if n <= historyBatch {
		out := make([]string, n)
		copy(out, g.channelIDs)
		return out
	}
	out := make([]string, 0, historyBatch)
	for i := 0; i < historyBatch; i++ {
		out = append(out, g.channelIDs[(g.channelCursor+i)%n])
	}
	g.channelCursor = (g.channelCursor + historyBatch) % n
	return out
}

func (g *Gateway) cursorOf(channelID string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cursors == nil {
		g.cursors = map[string]string{}
	}
	wm, ok := g.cursors[channelID]
	if !ok {
		wm = g.startWatermarkLocked()
		g.cursors[channelID] = wm
	}
	// Seed the thread cursor at the same instant. A later lazy seed would
	// copy the history watermark after a top-level message had already
	// moved it, and the reply in between would never be fetched.
	if g.threadCursors == nil {
		g.threadCursors = map[string]string{}
	}
	if _, has := g.threadCursors[channelID]; !has {
		seed := g.startWatermarkLocked()
		if !ok {
			seed = wm
		}
		g.threadCursors[channelID] = seed
	}
	return wm
}

func (g *Gateway) startWatermarkLocked() string {
	if g.startedAt != "" {
		return g.startedAt
	}
	return slackTSNowOffset(-initialLookback)
}

func (g *Gateway) threadCursorOf(channelID string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.threadCursors == nil {
		g.threadCursors = map[string]string{}
	}
	if wm, ok := g.threadCursors[channelID]; ok {
		return wm
	}
	wm := g.startWatermarkLocked()
	g.threadCursors[channelID] = wm
	return wm
}

func (g *Gateway) parentCursor(channelID, parentTS, floor string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.parentCursors == nil {
		g.parentCursors = map[string]string{}
	}
	key := channelID + "\x00" + parentTS
	if wm, ok := g.parentCursors[key]; ok && wm != "" {
		return wm
	}
	if floor == "" {
		floor = g.startWatermarkLocked()
	}
	g.parentCursors[key] = floor
	return floor
}

func (g *Gateway) advanceParentCursor(channelID, parentTS, ts string) {
	ts = strings.TrimSpace(ts)
	parentTS = strings.TrimSpace(parentTS)
	if ts == "" || parentTS == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.parentCursors == nil {
		g.parentCursors = map[string]string{}
	}
	key := channelID + "\x00" + parentTS
	if prev := g.parentCursors[key]; prev != "" && !slackTSAfter(ts, prev) {
		return
	}
	g.parentCursors[key] = ts
	g.rememberSeenCursorLocked(channelID, parentTS, ts)
}

// clearThreadScan gives back the slot dueForThreadScan already took.
// A failed read has to run again on the next poll.
func (g *Gateway) clearThreadScan(channelID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.threadScanAt, channelID)
}

func (g *Gateway) consumeThreadReplies(ctx context.Context, channelID, wm string) error {
	if !g.dueForThreadScan(channelID) {
		return nil
	}
	// The live page stays the newest 15. Next_cursor is not a substitute
	// for a parent that has already scrolled off this page.
	parents, _, err := g.historyPage(ctx, channelID, "", "", 15)
	if err != nil {
		g.clearThreadScan(channelID)
		return err
	}
	inWindow := map[string]struct{}{}
	for _, parent := range parents {
		// The newest page can be the only place a broadcast names a parent
		// the history walk has not reached yet.
		g.rememberHistoryParent(channelID, parent)
		parentTS := strings.TrimSpace(parent.TS)
		if parentTS == "" || threadParentTS(parent) != "" {
			continue
		}
		inWindow[parentTS] = struct{}{}
	}
	// Newest first. A newer thread that fails must not be reached after an
	// older thread's cursor has already moved.
	if err := g.consumeListedParents(ctx, channelID, wm, parents); err != nil {
		return err
	}
	for _, parentTS := range g.parentsOutside(channelID, wm, inWindow) {
		key := replyCountKey(channelID, parentTS)
		g.stampParentScan(key)
		parent, ok, err := g.threadParent(ctx, channelID, parentTS)
		if err != nil {
			g.clearThreadScan(channelID)
			g.clearParentScan(key)
			return err
		}
		if !ok {
			g.forgetSeenParent(channelID, parentTS)
			continue
		}
		if err := g.consumeOneParent(ctx, channelID, wm, parent); err != nil {
			return err
		}
	}
	return nil
}

func (g *Gateway) consumeListedParents(ctx context.Context, channelID, wm string, parents []slackMessage) error {
	for _, parent := range parents {
		if err := g.consumeOneParent(ctx, channelID, wm, parent); err != nil {
			return err
		}
	}
	return nil
}

func (g *Gateway) consumeOneParent(ctx context.Context, channelID, wm string, parent slackMessage) error {
	parentTS := strings.TrimSpace(parent.TS)
	if parent.ReplyCount <= 0 || parentTS == "" || threadParentTS(parent) != "" {
		return nil
	}
	key := replyCountKey(channelID, parentTS)
	if !g.parentHasNewReply(channelID, parentTS, wm, parent) {
		return nil
	}
	// This thread's own cursor. Another thread's newer reply must not
	// become the oldest bound for a thread whose read has not finished.
	oldest := g.parentCursor(channelID, parentTS, wm)
	replies, truncated, err := g.threadReplies(ctx, channelID, parentTS, oldest)
	if err != nil {
		g.clearThreadScan(channelID)
		g.clearParentScan(key)
		return err
	}
	observed := ""
	for _, msg := range replies {
		ts := strings.TrimSpace(msg.TS)
		if ts == "" || ts == parentTS {
			continue
		}
		if slackTSAfter(ts, observed) {
			observed = ts
		}
		if !g.acceptThreadReply(msg) || !slackTSAfter(ts, oldest) {
			continue
		}
		incoming := incomingFrom(channelID, msg)
		if incoming.ThreadTS == "" {
			incoming.ThreadTS = parentTS
		}
		g.dispatch(incoming)
	}
	if observed != "" {
		g.advanceParentCursor(channelID, parentTS, observed)
	}
	// A short page is not the whole thread. Sealing reply_count here
	// would skip the parent next time, and the replies past this page
	// would never be fetched.
	if !truncated {
		g.setReplyCount(key, parent.ReplyCount)
	}
	g.stampParentScan(key)
	return nil
}

func replyCountKey(channelID, parentTS string) string {
	return channelID + "\x00" + parentTS
}

// rememberHistoryParent records the channel parent a history row belongs to.
// A thread_broadcast names its parent in thread_ts and is not itself a parent.
// The broadcast row is not a delivery: the thread copy carries the same ts.
func (g *Gateway) rememberHistoryParent(channelID string, msg slackMessage) {
	if parentTS := threadParentTS(msg); parentTS != "" {
		g.noteSeenParent(channelID, parentTS)
		return
	}
	if parentTS := strings.TrimSpace(msg.TS); parentTS != "" {
		g.noteSeenParent(channelID, parentTS)
	}
}

// noteSeenParent records a top-level message. A thread reply is not a
// parent of channel history, and an empty ts is not a message. A cursor
// already stored for this parent is left as it is.
func (g *Gateway) noteSeenParent(channelID, parentTS string) {
	channelID = strings.TrimSpace(channelID)
	parentTS = strings.TrimSpace(parentTS)
	if channelID == "" || parentTS == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seenParents == nil {
		g.seenParents = map[string]map[string]string{}
	}
	row := g.seenParents[channelID]
	if row == nil {
		row = map[string]string{}
		g.seenParents[channelID] = row
	}
	if _, ok := row[parentTS]; ok {
		return
	}
	row[parentTS] = ""
}

func (g *Gateway) rememberSeenCursorLocked(channelID, parentTS, ts string) {
	if g.seenParents == nil {
		g.seenParents = map[string]map[string]string{}
	}
	row := g.seenParents[channelID]
	if row == nil {
		row = map[string]string{}
		g.seenParents[channelID] = row
	}
	if prev := row[parentTS]; prev != "" && !slackTSAfter(ts, prev) {
		return
	}
	row[parentTS] = ts
}

func (g *Gateway) seenParentCursor(channelID, parentTS string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seenParents == nil {
		return ""
	}
	row := g.seenParents[channelID]
	if row == nil {
		return ""
	}
	return row[parentTS]
}

func (g *Gateway) forgetSeenParent(channelID, parentTS string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seenParents != nil {
		if row := g.seenParents[channelID]; row != nil {
			delete(row, parentTS)
		}
	}
	delete(g.parentScanAt, replyCountKey(channelID, parentTS))
}

// parentsOutside lists registered parents that are not on the current page
// and are due for a probe, newest first.
func (g *Gateway) parentsOutside(channelID, floor string, inWindow map[string]struct{}) []string {
	g.mu.Lock()
	var ids []string
	if g.seenParents != nil {
		for parentTS := range g.seenParents[channelID] {
			if _, in := inWindow[parentTS]; in {
				continue
			}
			ids = append(ids, parentTS)
		}
	}
	g.mu.Unlock()
	due := make([]string, 0, len(ids))
	for _, parentTS := range ids {
		if g.parentsDue(channelID, parentTS, floor) {
			due = append(due, parentTS)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		return slackTSAfter(due[i], due[j])
	})
	return due
}

// parentsDue is true when this parent has never been opened, or its reply
// cursor is still not past the scan floor, or its own probe interval has
// elapsed. A stamp from a probe that already ran this interval holds the
// parent back, including one that still has no reply cursor.
func (g *Gateway) parentsDue(channelID, parentTS, floor string) bool {
	if g.parentScanFresh(replyCountKey(channelID, parentTS)) {
		return false
	}
	cursor := g.seenParentCursor(channelID, parentTS)
	floor = strings.TrimSpace(floor)
	// Both arms are due. The split is the rule: an unopened parent and a
	// parent whose cursor already moved are probed on the same interval,
	// and only the stamp above keeps either one quiet.
	if cursor == "" || !slackTSAfter(cursor, floor) {
		return true
	}
	return true
}

func (g *Gateway) parentScanFresh(key string) bool {
	every := g.threadScanEvery
	if every <= 0 {
		every = threadScanEvery
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.parentScanAt == nil {
		return false
	}
	stamped := g.parentScanAt[key]
	return !stamped.IsZero() && time.Since(stamped) < every
}

func (g *Gateway) stampParentScan(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.parentScanAt == nil {
		g.parentScanAt = map[string]time.Time{}
	}
	g.parentScanAt[key] = time.Now()
}

func (g *Gateway) clearParentScan(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.parentScanAt, key)
}

// threadParent reads one parent that is no longer on the newest page.
// oldest and latest are that parent's own ts, and inclusive keeps the
// boundary message. A deleted parent comes back as ok=false.
func (g *Gateway) threadParent(ctx context.Context, channelID, parentTS string) (slackMessage, bool, error) {
	q := url.Values{}
	q.Set("channel", channelID)
	q.Set("limit", "1")
	q.Set("oldest", parentTS)
	q.Set("latest", parentTS)
	q.Set("inclusive", "true")
	var payload struct {
		OK       bool           `json:"ok"`
		Error    string         `json:"error"`
		Messages []slackMessage `json:"messages"`
	}
	if err := g.get(ctx, "conversations.history", q, &payload); err != nil {
		return slackMessage{}, false, err
	}
	if !payload.OK {
		if payload.Error == "ratelimited" {
			return slackMessage{}, false, &rateLimitError{wait: 30 * time.Second}
		}
		if payload.Error == "" {
			payload.Error = "unknown"
		}
		return slackMessage{}, false, fmt.Errorf("%s", payload.Error)
	}
	for _, msg := range payload.Messages {
		if strings.TrimSpace(msg.TS) == parentTS {
			return msg, true, nil
		}
	}
	return slackMessage{}, false, nil
}

func incomingFrom(channelID string, msg slackMessage) IncomingMessage {
	return IncomingMessage{
		ChannelID: channelID,
		UserID:    msg.User,
		Text:      normalizeSlackText(msg.Text),
		TS:        msg.TS,
		ThreadTS:  threadParentTS(msg),
	}
}

func threadParentTS(msg slackMessage) string {
	threadTS := strings.TrimSpace(msg.ThreadTS)
	if threadTS == "" || threadTS == strings.TrimSpace(msg.TS) {
		return ""
	}
	return threadTS
}

func (g *Gateway) dueForThreadScan(channelID string) bool {
	every := g.threadScanEvery
	if every <= 0 {
		every = threadScanEvery
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.threadScanAt == nil {
		g.threadScanAt = map[string]time.Time{}
	}
	if !g.threadScanAt[channelID].IsZero() && time.Since(g.threadScanAt[channelID]) < every {
		return false
	}
	g.threadScanAt[channelID] = time.Now()
	return true
}

// parentHasNewReply reports a reply this scan has not consumed.
// A higher reply_count is enough. The same count still counts when
// latest_reply is ahead of this thread's cursor.
func (g *Gateway) parentHasNewReply(channelID, parentTS, floor string, parent slackMessage) bool {
	if parent.ReplyCount > g.replyCount(channelID+"\x00"+parentTS) {
		return true
	}
	latest := strings.TrimSpace(parent.LatestReply)
	if latest == "" {
		return false
	}
	cursor := g.peekParentCursor(channelID, parentTS)
	if cursor == "" {
		cursor = strings.TrimSpace(floor)
	}
	return slackTSAfter(latest, cursor)
}

func (g *Gateway) peekParentCursor(channelID, parentTS string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.parentCursors == nil {
		return ""
	}
	return g.parentCursors[channelID+"\x00"+parentTS]
}

func (g *Gateway) replyCount(key string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.replyCounts[key]
}

func (g *Gateway) setReplyCount(key string, n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.replyCounts == nil {
		g.replyCounts = map[string]int{}
	}
	g.replyCounts[key] = n
}

func (g *Gateway) threadReplies(ctx context.Context, channelID, parentTS, oldest string) ([]slackMessage, bool, error) {
	var collected []slackMessage
	cursor := ""
	for page := 0; page < 4; page++ {
		batch, next, hasMore, err := g.threadReplyPage(ctx, channelID, parentTS, oldest, cursor)
		if err != nil {
			return nil, false, err
		}
		collected = append(collected, batch...)
		next = strings.TrimSpace(next)
		if next == "" || page == 3 {
			truncated := replyPageTruncated(len(batch), next, hasMore)
			for i, j := 0, len(collected)-1; i < j; i, j = i+1, j-1 {
				collected[i], collected[j] = collected[j], collected[i]
			}
			return collected, truncated, nil
		}
		cursor = next
	}
	return collected, true, nil
}

// replyPageTruncated reports that this page is not the end of the thread.
// A missing has_more together with a full page is treated as truncated:
// Slack omits the flag often enough that sealing the parent would drop the rest.
// An explicit has_more=false is complete even when the page is full.
func replyPageTruncated(n int, next string, hasMore *bool) bool {
	if next != "" {
		return true
	}
	if hasMore != nil {
		return *hasMore
	}
	return n >= 50
}

func (g *Gateway) threadReplyPage(ctx context.Context, channelID, parentTS, oldest, cursor string) ([]slackMessage, string, *bool, error) {
	q := url.Values{}
	q.Set("channel", channelID)
	q.Set("ts", parentTS)
	q.Set("limit", "50")
	// Slack treats oldest as exclusive. The reply that lands on the cursor
	// would otherwise stay out of every later page.
	q.Set("inclusive", "true")
	if oldest != "" {
		q.Set("oldest", oldest)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var payload struct {
		OK               bool           `json:"ok"`
		Error            string         `json:"error"`
		HasMore          *bool          `json:"has_more"`
		Messages         []slackMessage `json:"messages"`
		ResponseMetadata struct {
			NextCursor string `json:"next_cursor"`
		} `json:"response_metadata"`
	}
	if err := g.get(ctx, "conversations.replies", q, &payload); err != nil {
		return nil, "", nil, err
	}
	if !payload.OK {
		if payload.Error == "ratelimited" {
			return nil, "", nil, &rateLimitError{wait: 30 * time.Second}
		}
		if payload.Error == "" {
			payload.Error = "unknown"
		}
		return nil, "", nil, fmt.Errorf("%s", payload.Error)
	}
	return payload.Messages, payload.ResponseMetadata.NextCursor, payload.HasMore, nil
}

func (g *Gateway) setWatermark(channelID, ts string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cursors == nil {
		g.cursors = map[string]string{}
	}
	g.cursors[channelID] = ts
}

func (g *Gateway) logChannelError(channelID string, err error) {
	msg := err.Error()
	g.mu.Lock()
	if g.lastErrByChan == nil {
		g.lastErrByChan = map[string]string{}
	}
	prev := g.lastErrByChan[channelID]
	g.lastErrByChan[channelID] = msg
	g.mu.Unlock()
	if prev == msg {
		return
	}
	log.Printf("[slack/gw] history %s: %v", channelID, err)
}

func (g *Gateway) clearChannelError(channelID string) {
	g.mu.Lock()
	delete(g.lastErrByChan, channelID)
	g.mu.Unlock()
}

func (g *Gateway) setError(err error) {
	text := explainSlackError(err)
	g.mu.Lock()
	g.errText = text
	g.mu.Unlock()
}

func (g *Gateway) acceptMessage(msg slackMessage) bool {
	if strings.TrimSpace(msg.Text) == "" || strings.TrimSpace(msg.TS) == "" {
		return false
	}
	if msg.BotID != "" || msg.Subtype != "" {
		return false
	}
	if g.botUserID != "" && msg.User == g.botUserID {
		return false
	}
	return true
}

// acceptThreadReply delivers the copy that lives in the thread. Slack keeps
// subtype thread_broadcast on that copy as well as on the channel copy.
// History still drops the channel copy, so the same ts is posted once.
func (g *Gateway) acceptThreadReply(msg slackMessage) bool {
	if msg.Subtype == "thread_broadcast" && threadParentTS(msg) != "" {
		msg.Subtype = ""
	}
	return g.acceptMessage(msg)
}

func (g *Gateway) dispatch(msg IncomingMessage) {
	if g.handler == nil {
		return
	}
	ul := g.userLock(msg.ChannelID)
	g.handlerWg.Add(1)
	go func() {
		defer g.handlerWg.Done()
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[slack/gw] handler panic: %v", rec)
			}
		}()
		ul.Lock()
		defer ul.Unlock()
		g.handler(msg)
	}()
}

func (g *Gateway) userLock(key string) *sync.Mutex {
	g.userLocksMu.Lock()
	defer g.userLocksMu.Unlock()
	ul, ok := g.userLocks[key]
	if !ok {
		ul = &sync.Mutex{}
		g.userLocks[key] = ul
	}
	return ul
}

func (g *Gateway) authTest(ctx context.Context) (string, error) {
	var payload struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		UserID string `json:"user_id"`
	}
	if err := g.post(ctx, "auth.test", map[string]string{}, &payload); err != nil {
		return "", err
	}
	if !payload.OK {
		if payload.Error == "" {
			payload.Error = "unknown"
		}
		return "", fmt.Errorf("slack auth failed: %s", payload.Error)
	}
	return payload.UserID, nil
}

func (g *Gateway) listIMChannels(ctx context.Context) ([]string, bool, error) {
	g.mu.Lock()
	cursor := g.channelWalkCursor
	walk := append([]string{}, g.channelWalkIDs...)
	g.mu.Unlock()
	seen := make(map[string]struct{}, len(walk))
	for _, id := range walk {
		seen[id] = struct{}{}
	}
	for page := 0; page < 5; page++ {
		q := url.Values{}
		q.Set("types", "im,mpim")
		q.Set("limit", "100")
		q.Set("exclude_archived", "true")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var payload struct {
			OK       bool   `json:"ok"`
			Error    string `json:"error"`
			Channels []struct {
				ID string `json:"id"`
			} `json:"channels"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := g.get(ctx, "conversations.list", q, &payload); err != nil {
			return nil, false, err
		}
		if !payload.OK {
			if payload.Error == "ratelimited" {
				return nil, false, &rateLimitError{wait: 30 * time.Second}
			}
			if payload.Error == "" {
				payload.Error = "unknown"
			}
			return nil, false, fmt.Errorf("slack list failed: %s", payload.Error)
		}
		for _, ch := range payload.Channels {
			id := strings.TrimSpace(ch.ID)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			walk = append(walk, id)
		}
		cursor = strings.TrimSpace(payload.ResponseMetadata.NextCursor)
		if cursor == "" {
			break
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if cursor == "" {
		g.channelWalkCursor = ""
		g.channelWalkIDs = nil
		return walk, true, nil
	}
	g.channelWalkCursor = cursor
	g.channelWalkIDs = append([]string{}, walk...)
	return walk, false, nil
}

func mergeChannelIDs(base, extra []string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, batch := range [][]string{base, extra} {
		for _, id := range batch {
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

type slackMessage struct {
	TS          string `json:"ts"`
	ThreadTS    string `json:"thread_ts"`
	User        string `json:"user"`
	Text        string `json:"text"`
	BotID       string `json:"bot_id"`
	Subtype     string `json:"subtype"`
	ReplyCount  int    `json:"reply_count"`
	LatestReply string `json:"latest_reply"`
}

func (g *Gateway) history(ctx context.Context, channelID, oldest, resume string) ([]slackMessage, string, error) {
	var collected []slackMessage
	cursor := resume
	next := ""
	for page := 0; page < 4; page++ {
		msgs, pageNext, err := g.historyPage(ctx, channelID, oldest, cursor, 20)
		if err != nil {
			return nil, "", err
		}
		collected = append(collected, msgs...)
		next = strings.TrimSpace(pageNext)
		// An empty page is not the end. Slack returns zero rows with a
		// cursor while more messages sit behind it. Clearing that cursor
		// lets the watermark move over the tail that was never read.
		// The same cursor on an empty page is not progress: keep it, and
		// leave the watermark where it is. A repeated cursor that still
		// carries rows is a later page, so the walk continues.
		if next == "" || (len(msgs) == 0 && next == cursor) {
			break
		}
		cursor = next
	}
	// Pages are newest-first. Deliver older messages first.
	for i, j := 0, len(collected)-1; i < j; i, j = i+1, j-1 {
		collected[i], collected[j] = collected[j], collected[i]
	}
	return collected, next, nil
}

func (g *Gateway) historyResume(channelID string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.historyResumeCursor[channelID]
}

func (g *Gateway) setHistoryResume(channelID, cursor, newest string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.historyResumeCursor == nil {
		g.historyResumeCursor = map[string]string{}
	}
	g.historyResumeCursor[channelID] = cursor
	if g.historyHigh == nil {
		g.historyHigh = map[string]string{}
	}
	if slackTSAfter(newest, g.historyHigh[channelID]) {
		g.historyHigh[channelID] = newest
	}
}

func (g *Gateway) clearHistoryResume(channelID string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.historyResumeCursor, channelID)
	high := g.historyHigh[channelID]
	delete(g.historyHigh, channelID)
	return high
}

func (g *Gateway) historyPage(ctx context.Context, channelID, oldest, cursor string, limit int) ([]slackMessage, string, error) {
	if limit <= 0 {
		limit = 20
	}
	q := url.Values{}
	q.Set("channel", channelID)
	q.Set("limit", strconv.Itoa(limit))
	if oldest != "" {
		q.Set("oldest", oldest)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var payload struct {
		OK               bool           `json:"ok"`
		Error            string         `json:"error"`
		Messages         []slackMessage `json:"messages"`
		ResponseMetadata struct {
			NextCursor string `json:"next_cursor"`
		} `json:"response_metadata"`
	}
	if err := g.get(ctx, "conversations.history", q, &payload); err != nil {
		return nil, "", err
	}
	if !payload.OK {
		if payload.Error == "ratelimited" {
			return nil, "", &rateLimitError{wait: 30 * time.Second}
		}
		if payload.Error == "" {
			payload.Error = "unknown"
		}
		return nil, "", fmt.Errorf("%s", payload.Error)
	}
	return payload.Messages, strings.TrimSpace(payload.ResponseMetadata.NextCursor), nil
}

func (g *Gateway) get(ctx context.Context, method string, query url.Values, out any) error {
	endpoint := g.apiBase + "/" + method
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	return g.do(req, out)
}

func (g *Gateway) post(ctx context.Context, method string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.apiBase+"/"+method, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	return g.do(req, out)
}

func (g *Gateway) do(req *http.Request, out any) error {
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := 30 * time.Second
		if sec, convErr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); convErr == nil && sec > 0 && sec <= 120 {
			wait = time.Duration(sec) * time.Second
		}
		return &rateLimitError{wait: wait}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("slack http %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (g *Gateway) emit(status string) {
	if g.onStatus != nil {
		g.onStatus(status)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func slackTSNow() string {
	return slackTSNowOffset(0)
}

func slackTSNowOffset(d time.Duration) string {
	now := time.Now().Add(d)
	return fmt.Sprintf("%d.%06d", now.Unix(), now.Nanosecond()/1000)
}

func normalizeSlackText(text string) string {
	return strings.TrimSpace(html.UnescapeString(text))
}

func splitSlackText(text string) []string {
	runes := []rune(text)
	if len(runes) <= slackTextLimit {
		return []string{text}
	}
	var parts []string
	for len(runes) > 0 {
		n := slackTextLimit
		if n > len(runes) {
			n = len(runes)
		} else {
			for i := n - 1; i > slackTextLimit/2; i-- {
				if runes[i] == '\n' {
					n = i + 1
					break
				}
			}
		}
		part := strings.TrimSpace(string(runes[:n]))
		runes = runes[n:]
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return []string{text}
	}
	return parts
}

func explainSlackError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "invalid_auth"), strings.Contains(msg, "token_revoked"), strings.Contains(msg, "token_expired"), strings.Contains(msg, "not_authed"), strings.Contains(msg, "account_inactive"):
		return "Slack 令牌已失效，请重新登录"
	case strings.Contains(msg, "missing_scope"):
		return "Slack 权限不足，请断开后重新登录"
	case strings.Contains(msg, "ratelimited"):
		return "Slack 限流，稍后会自动重试"
	default:
		return msg
	}
}

func isFatalAuth(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, code := range []string{"invalid_auth", "token_revoked", "token_expired", "not_authed", "account_inactive"} {
		if strings.Contains(msg, code) {
			return true
		}
	}
	return false
}

func isTerminalSlackError(err error) bool {
	return isFatalAuth(err) || (err != nil && strings.Contains(err.Error(), "missing_scope"))
}

func isRateLimit(err error) bool {
	var limited *rateLimitError
	return errors.As(err, &limited)
}

func rateLimitWait(err error) time.Duration {
	var limited *rateLimitError
	if errors.As(err, &limited) && limited.wait > 0 {
		return limited.wait
	}
	return 30 * time.Second
}

func slackTSAfter(a, b string) bool {
	as, am, aok := parseSlackTS(a)
	bs, bm, bok := parseSlackTS(b)
	if !aok || !bok {
		return a > b
	}
	if as != bs {
		return as > bs
	}
	return am > bm
}

func parseSlackTS(ts string) (sec, micro int64, ok bool) {
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return 0, 0, false
	}
	secPart, frac, _ := strings.Cut(ts, ".")
	var err error
	sec, err = strconv.ParseInt(secPart, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if frac == "" {
		return sec, 0, true
	}
	if len(frac) > 6 {
		frac = frac[:6]
	}
	for len(frac) < 6 {
		frac += "0"
	}
	micro, err = strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return sec, micro, true
}
