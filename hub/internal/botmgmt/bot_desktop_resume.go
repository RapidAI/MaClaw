package botmgmt

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A bot that asks for a takeover ends its turn and waits for 交还. When the
// supervisor hands the display back by itself (the page shows signed in, or
// nobody touched it for the idle limit) nothing used to restart the run.
// Hub sees every takeover_begin (it relays MaClawSrv's desktop control), so
// it watches that display until the takeover closes: an automatic hand back
// leaves a one-shot resume in the supervisor, and Hub admits the same
// continuation the 交还 button does, once per takeover, no reload.

var (
	desktopResumeEvery   = 3 * time.Second
	desktopResumeMaxWait = 2 * time.Hour
	desktopResumeAdmit   = func(s *Service, ctx context.Context, tenantID, userID, botID, content, phase, key string) error {
		_, err := s.AdmitDesktopMessage(ctx, tenantID, userID, botID, content, phase, key)
		return err
	}
)

type desktopResumeWatch struct {
	mu      sync.Mutex
	running map[string]bool
	resumed map[string]time.Time // tenant/desktop user/since -> admitted
}

var desktopResumeWatches = desktopResumeWatch{running: map[string]bool{}, resumed: map[string]time.Time{}}

// NoteDesktopCtl is told about each desktop control request Hub relayed
// successfully; a takeover_begin on a bot display starts its watcher.
func (s *Service) NoteDesktopCtl(tenantID, desktopUser string, request map[string]any) {
	if s == nil {
		return
	}
	op, _ := request["op"].(string)
	op = strings.TrimSpace(op)
	if op == desktop.CtlScreen {
		s.rememberDesktopOrientation(tenantID, desktopUser, request)
	}
	if op != desktop.CtlTakeoverBegin {
		return
	}
	_, bot := desktop.SplitDesktopUser(desktopUser)
	if bot == "" {
		return
	}
	s.openDesktopTakeover(tenantID, desktopUser, bot)
	s.WatchDesktopTakeover(tenantID, desktopUser)
}

// desktopScreenIdentity is the device class and last rotation stored for this
// desktop user. A screen read uses them when the container has not remembered
// a live display yet. The owner's own desktop has no bot record.
func (s *Service) desktopScreenIdentity(tenantID, desktopUser string) (kind, orientation string, ok bool) {
	if s == nil {
		return "", "", false
	}
	owner, botID := desktop.SplitDesktopUser(desktopUser)
	if botID == "" {
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bot, found := s.findOwnedBot(ctx, tenantID, owner, botID)
	if !found {
		return "", "", false
	}
	return strings.TrimSpace(bot.DesktopType), strings.TrimSpace(bot.Orientation), true
}

// rememberDesktopOrientation stores a rotation the bot just asked for, so the
// next screen read and a later container open see the new orientation. A
// screen_info with no orientation is a read and stores nothing.
func (s *Service) rememberDesktopOrientation(tenantID, desktopUser string, request map[string]any) {
	raw, _ := request["orientation"].(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	owner, botID := desktop.SplitDesktopUser(desktopUser)
	if botID == "" {
		return
	}
	go s.storeDesktopOrientation(tenantID, owner, botID, raw)
}

// WatchDesktopTakeover polls the bot display's takeover state (read-only
// bot_state watch) until it closes, resuming the run after an automatic
// hand back. One watcher per display.
func (s *Service) WatchDesktopTakeover(tenantID, desktopUser string) {
	ctl, ok := s.Desktop.(DesktopCtl)
	if !ok || ctl == nil {
		return
	}
	key := strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(desktopUser)
	w := &desktopResumeWatches
	w.mu.Lock()
	if w.running[key] {
		w.mu.Unlock()
		return
	}
	w.running[key] = true
	w.mu.Unlock()
	go func() {
		defer func() {
			w.mu.Lock()
			delete(w.running, key)
			w.mu.Unlock()
		}()
		s.watchDesktopTakeover(ctl, tenantID, desktopUser, key)
	}()
}

func (s *Service) watchDesktopTakeover(ctl DesktopCtl, tenantID, desktopUser, key string) {
	deadline := time.Now().Add(desktopResumeMaxWait)
	failures := 0
	for time.Now().Before(deadline) {
		time.Sleep(desktopResumeEvery)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		out, err := ctl.Ctl(ctx, tenantID, desktopUser, map[string]any{"op": desktop.CtlBotState, "watch": true})
		cancel()
		if err != nil {
			if failures++; failures >= 10 {
				log.Printf("[bot-desktop] takeover watch %s stopped: %v", desktopUser, err)
				return
			}
			continue
		}
		failures = 0
		if resume, _ := out["resume"].(map[string]any); resume != nil {
			s.resumeAfterHandBack(tenantID, desktopUser, key, resume)
			return
		}
		if open, _ := out["takeover"].(bool); !open {
			return // handed back by the person (button or chat): that path resumes
		}
	}
}

func (s *Service) resumeAfterHandBack(tenantID, desktopUser, key string, resume map[string]any) {
	owner, botID := desktop.SplitDesktopUser(desktopUser)
	since := fmt.Sprint(resume["since"])
	var sinceAt time.Time
	if f, ok := resume["since"].(float64); ok {
		since = fmt.Sprintf("%d", int64(f))
		sinceAt = time.Unix(int64(f), 0).UTC()
	}
	once := key + "\x00" + since
	w := &desktopResumeWatches
	w.mu.Lock()
	for k, at := range w.resumed {
		if time.Since(at) > 24*time.Hour {
			delete(w.resumed, k)
		}
	}
	if _, done := w.resumed[once]; done {
		w.mu.Unlock()
		return
	}
	w.resumed[once] = time.Now()
	w.mu.Unlock()
	trigger, _ := resume["trigger"].(string)
	message := "桌面已自动交还给你（对方一段时间没再操作）。先看清当前页面：如果对方已经替你完成了（比如已发布、已提交、已登录），不要重做，直接确认结果；否则接着做刚才的任务，不要重新打开或刷新页面。最后一定用你自己的话给用户一句结果：做成了什么（有链接带上链接），或者卡在哪。"
	if trigger == "published" {
		message = "页面显示已经发布成功了，桌面已自动交还给你。去笔记管理里找到这篇的链接，用你自己的话简短告诉用户发好了（带上链接）；不要再点发布、不要重新填写，也不要刷新页面。"
	}
	if trigger == "signed_in" {
		message = "页面已显示登录成功，桌面已自动交还给你，请沿用这个登录状态继续刚才的任务；不要重新打开或刷新页面。做完后用你自己的话给用户一句结果。"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// A memory park of this resume has no chat poll. The give-up has to be
	// listed as something the person still needs to do.
	ctx = WithDesktopContinuation(withQueueSurface(ctx, desktopQueueSurfaceNeedsUser))
	// The resume continues the work the takeover was waiting for. A note
	// with nothing to continue is not admitted at all: read as free text
	// it starts a new task, and the bot opens the same page again — the
	// loop that kept a task the person had stopped coming back.
	commitmentID, taskTitle, known := s.desktopResumeCommitment(ctx, tenantID, owner, botID, sinceAt)
	if known && commitmentID == "" {
		log.Printf("[bot-desktop] auto hand back (%s): bot %s has no open commitment, nothing to resume", trigger, botID)
		return
	}
	if commitmentID != "" {
		ctx = withDesktopCommitmentID(ctx, commitmentID)
	}
	// The resume continues the work the takeover was waiting for, so that
	// work's name is the name of this task. The instruction sentence is not.
	if title := strings.TrimSpace(taskTitle); title != "" {
		ctx = withDesktopTaskLabel(ctx, title)
	}
	err := desktopResumeAdmit(s, ctx, tenantID, owner, botID, message, "execute", "handback-"+botID+"-"+since)
	log.Printf("[bot-desktop] auto hand back (%s) resumed bot %s commitment=%s: err=%v", trigger, botID, commitmentID, err)
}

// desktopResumeCommitment names the commitment the takeover was waiting for.
//
// The turn that asked for the takeover created its commitment before the
// takeover began, so the newest open commitment created at or before the
// takeover's start is the work the person was asked to unblock.
//
// known is false when the commitments could not be read: the caller then
// admits the resume unbound rather than dropping a continuation it could
// not judge.
func (s *Service) desktopResumeCommitment(ctx context.Context, tenantID, userID, botID string, since time.Time) (string, string, bool) {
	if s == nil {
		return "", "", false
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		log.Printf("[bot-desktop] auto hand back: load bot %s: %v", botID, err)
		return "", "", false
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return "", "", true
	}
	botID = rec.Bots[index].ID
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	rows, err := s.srvOpenCommitments(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		log.Printf("[bot-desktop] auto hand back: open commitments for %s: %v", botID, err)
		return "", "", false
	}
	best, bestAt, bestTitle := "", time.Time{}, ""
	for _, row := range rows {
		if !commitmentOwnedByBot(row, botID, instanceID) {
			continue
		}
		if commitmentProjectionTerminal(row.Status) {
			continue
		}
		created := row.CreatedAt
		if created.IsZero() {
			continue
		}
		if !since.IsZero() && created.After(since) {
			// Opened after the takeover began: a later turn's work, not
			// the one that asked for the takeover.
			continue
		}
		if best == "" || created.After(bestAt) {
			best, bestAt, bestTitle = row.ID, created, row.Title
		}
	}
	return best, bestTitle, true
}

// storeDesktopOrientation writes the rotated orientation onto the bot and its
// MaClawSrv instance. The next screen read and a later redroid open both see
// it. A failed write is logged; the container already rotated.
func (s *Service) storeDesktopOrientation(tenantID, owner, botID, raw string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	bot, ok := s.findOwnedBot(ctx, tenantID, owner, botID)
	if !ok {
		return
	}
	orient := strings.ToLower(strings.TrimSpace(raw))
	if bot.DesktopType == "" {
		if orient != "portrait" && orient != "landscape" {
			return
		}
	} else if normalized, err := desktop.NormalizeRedroidOrientation(desktop.RedroidDeviceKindForStored(bot.DesktopType), orient); err != nil {
		return
	} else {
		orient = string(normalized)
	}
	if strings.TrimSpace(bot.Orientation) == orient {
		return
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		log.Printf("[bot-desktop] orientation %s %s: %v", botID, orient, err)
		return
	}
	index := indexOf(rec.Bots, bot.ID)
	if index < 0 {
		s.mu.Unlock()
		return
	}
	rec.Bots[index].Orientation = orient
	err = s.save(ctx, tenantID, rec)
	s.mu.Unlock()
	if err != nil {
		log.Printf("[bot-desktop] orientation %s %s: %v", botID, orient, err)
		return
	}
	if err := s.syncBotDesktopMetadata(ctx, tenantID, bot.ID); err != nil {
		log.Printf("[bot-desktop] orientation metadata %s %s: %v", botID, orient, err)
	}
}
