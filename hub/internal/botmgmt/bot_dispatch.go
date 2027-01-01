package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// Hub's bot dispatcher: the server-side half of main-bot coordination.
//
//   - A delegate note (main bot -> teammate) is claimed and admitted by Hub
//     itself, with the note id as the turn's idempotency key. A GUI that
//     tries the same note afterwards loses the claim and only shows the run.
//   - A report that lands in an idle server-side bot's mailbox starts a
//     turn of that bot, so it reads and answers the mail now instead of on
//     its next run. The main bot's teammate mail is left to its GUI while a
//     GUI is polling it; with no GUI the main bot's server-side twin is woken.
//     Group-room speech is the exception: the person is waiting in the room,
//     so Hub wakes that bot, the primary included, even while the GUI is
//     reading the mailbox.
//   - One run per shared desktop (isolated bots have their own). The account
//     primary/router is never blocked by a worker's run, so new jobs can be
//     routed while a publish continues. A busy desktop retries later and
//     every run end kicks the dispatcher again.
//
// Nothing here needs a GUI, so a cross-bot task completes with it closed.

const (
	dispatchRetry      = 45 * time.Second
	dispatchMaxRetries = 40 // ~30 min of a busy desktop
	dispatchAdmitWait  = 3 * time.Minute
	guiReaderFresh     = 2 * time.Minute
	wakePerHour        = 6
	delegateTries      = 3
	// A room wake is marked woken before the admit. A failure that never
	// starts a run used to leave that mark set, so the person's line was
	// not tried again. Three admits, then one visible line in the room.
	roomAdmitTries = 3
	sweepEvery     = 2 * time.Minute
	// sweepShards spreads idle users across ticks so one tick no longer takes
	// botmgmt's global lock once per user seen since boot (CPU-9). A user with
	// an active retry or a queued re-kick is still swept every tick.
	sweepShards = 8
	// Older mail and orders are left to a person: Hub does not start work
	// that was written before it could have started it.
	dispatchMaxAge = 2 * time.Hour
)

type botDispatchState struct {
	mu         sync.Mutex
	running    map[string]bool
	again      map[string]bool
	retries    map[string]int
	timer      map[string]*time.Timer
	gui        map[string]time.Time
	wakes      map[string][]time.Time
	fails      map[string]int
	users      map[string][2]string
	sweep      bool
	sweepShard int
	// saved marks tenant|user pairs already on the persisted roster.
	saved    map[string]bool
	rosterMu sync.Mutex
}

func dispatchUserKey(tenantID, userID string) string {
	return strings.TrimSpace(tenantID) + "|" + strings.TrimSpace(userID)
}

func (d *botDispatchState) init() {
	if d.running == nil {
		d.running = map[string]bool{}
		d.again = map[string]bool{}
		d.retries = map[string]int{}
		d.timer = map[string]*time.Timer{}
		d.gui = map[string]time.Time{}
		d.wakes = map[string][]time.Time{}
		d.fails = map[string]int{}
		d.users = map[string][2]string{}
	}
	if d.saved == nil {
		d.saved = map[string]bool{}
	}
}

// noteGUIReader records that a user-side client just read botID's mail.
func (s *Service) noteGUIReader(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	s.dispatch.mu.Lock()
	s.dispatch.init()
	s.dispatch.gui[dispatchUserKey(tenantID, userID)+"|"+botID] = time.Now()
	s.dispatch.mu.Unlock()
}

func (s *Service) guiReading(tenantID, userID, botID string) bool {
	s.dispatch.mu.Lock()
	defer s.dispatch.mu.Unlock()
	s.dispatch.init()
	at, ok := s.dispatch.gui[dispatchUserKey(tenantID, userID)+"|"+botID]
	return ok && time.Since(at) < guiReaderFresh
}

// kickDispatch schedules one dispatch pass for this user. It never blocks,
// so it is safe to call with s.mu held.
func (s *Service) kickDispatch(tenantID, userID string) {
	if s == nil || !s.BotDispatch {
		return
	}
	select {
	case <-s.done():
		return
	default:
	}
	key := dispatchUserKey(tenantID, userID)
	s.dispatch.mu.Lock()
	s.dispatch.init()
	s.dispatch.users[key] = [2]string{tenantID, userID}
	fresh := !s.dispatch.saved[key]
	if !s.dispatch.sweep {
		s.dispatch.sweep = true
		go s.dispatchSweep()
	}
	if s.dispatch.running[key] {
		s.dispatch.again[key] = true
		s.dispatch.mu.Unlock()
		if fresh {
			s.rememberDispatchUser(tenantID, userID)
		}
		return
	}
	s.dispatch.running[key] = true
	s.dispatch.mu.Unlock()
	if fresh {
		s.rememberDispatchUser(tenantID, userID)
	}
	go s.dispatchLoop(tenantID, userID)
}

// dispatchSweep re-kicks users seen since boot, so work that lost its kick
// (a Hub restart, a dropped timer) is still picked up. Idle users are split
// into sweepShards shards: each tick processes one shard (a full pass per user
// every sweepShards ticks, well inside dispatchMaxAge) and always includes
// users with a pending retry or queued re-kick, so the per-tick lock and
// loadForUser cost no longer scales with the total roster size.
func (s *Service) dispatchSweep() {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	done := s.done()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		now := time.Now()
		s.dispatch.mu.Lock()
		s.dispatch.init()
		// Evict expired GUI reader timestamps and wake history entries so
		// long-running hubs do not leak unbounded map keys.
		for k, ts := range s.dispatch.gui {
			if now.Sub(ts) > guiReaderFresh*2 {
				delete(s.dispatch.gui, k)
			}
		}
		wakeCutoff := now.Add(-time.Hour)
		for k, list := range s.dispatch.wakes {
			kept := list[:0]
			for _, ts := range list {
				if ts.After(wakeCutoff) {
					kept = append(kept, ts)
				}
			}
			if len(kept) == 0 {
				delete(s.dispatch.wakes, k)
			} else {
				s.dispatch.wakes[k] = kept
			}
		}
		shard := s.dispatch.sweepShard
		s.dispatch.sweepShard = (s.dispatch.sweepShard + 1) % sweepShards
		users := make([][2]string, 0, len(s.dispatch.users))
		for key, u := range s.dispatch.users {
			if dispatchSweepShard(key) != shard && s.dispatch.retries[key] == 0 && !s.dispatch.again[key] {
				continue
			}
			users = append(users, u)
		}
		s.dispatch.mu.Unlock()
		for _, u := range users {
			s.kickDispatch(u[0], u[1])
		}
	}
}

func dispatchSweepShard(key string) int {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return int(h % sweepShards)
}

// KickBotDispatch is the boot/ops entry: start a pass for this user.
func (s *Service) KickBotDispatch(tenantID, userID string) { s.kickDispatch(tenantID, userID) }

func (s *Service) dispatchLoop(tenantID, userID string) {
	key := dispatchUserKey(tenantID, userID)
	for {
		busy := s.dispatchOnce(tenantID, userID)
		s.dispatch.mu.Lock()
		if busy {
			s.dispatch.retries[key]++
			if s.dispatch.retries[key] <= dispatchMaxRetries && s.dispatch.timer[key] == nil {
				s.dispatch.timer[key] = time.AfterFunc(dispatchRetry, func() {
					s.dispatch.mu.Lock()
					delete(s.dispatch.timer, key)
					s.dispatch.mu.Unlock()
					s.kickDispatch(tenantID, userID)
				})
			}
		} else {
			s.dispatch.retries[key] = 0
		}
		// A kick that arrived during this pass, including one that arrived
		// because the desktop just freed, runs now. Waiting for the busy
		// timer dropped that kick and left the next bot idle for 45s.
		if s.dispatch.again[key] {
			s.dispatch.again[key] = false
			s.dispatch.mu.Unlock()
			continue
		}
		s.dispatch.running[key] = false
		s.dispatch.mu.Unlock()
		return
	}
}

type dispatchJob struct {
	kind    string // delegate or wake
	botID   string
	noteIDs []string
	content string
	key     string
	// Delegate file delivery: the target bot record and the note's stored
	// attachments. Hub copies them onto the target's own desktop before admit.
	targetBot Bot
	note      BotCrossNote
	// wakeAt is the hourly-cap slot this wake took. A refund removes this
	// instant, not whichever slot was recorded last.
	wakeAt time.Time
}

// dispatchDestructive mirrors the GUI's desktopBotDestructive: such orders
// wait for the person to confirm and are never started by Hub.
var dispatchInstallWord = regexp.MustCompile(`\b(install|reinstall)\b`)

// dispatchNegated matches a clause that forbids something ("do not ...
// delete anything", "不要删除"); such clauses are guardrails, not orders.
var dispatchNegated = regexp.MustCompile(`(?i)(\bdo not\b|\bdon't\b|\bnever\b|\bmust not\b|\bwithout\b|不要|不得|禁止|别|勿|不准)[^.。;；!！?？\n]*`)

func dispatchDestructive(text string) bool {
	text = dispatchNegated.ReplaceAllString(text, " ")
	for _, w := range []string{"安装", "卸载", "刪除", "删除", "付款", "支付", "代发", "代發", "清空"} {
		if strings.Contains(text, w) {
			return true
		}
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "uninstall") || strings.Contains(lower, "wipe") || strings.Contains(lower, "delete") {
		return true
	}
	return dispatchInstallWord.MatchString(lower)
}

// dispatchNonInstallDestructive is the person-gate subset of
// dispatchDestructive. A bot-to-bot delegate always runs inside the target
// bot's own cloud desktop — an isolated container or redroid the team exists
// to use — so installing and uninstalling the app under test there is the
// workflow itself, not a consequential act on the person's machine
// (2026-12-04: an APK-testing team had every delegate held, since every
// order says 安装, and a re-signed APK cannot install over the old
// signature without uninstall). Payment, deletion and wipe stay gated:
// money is real, and file deletion can reach synced material.
// dispatchDestructiveObject pairs a wipe/delete verb with the object that
// makes it consequential: data, files, records, accounts. Without the object
// the verb is almost always an in-app instruction — a calculator test must
// press the Clear key ("C 清空回 0", "在清空后输入 Ans+8"), a keyboard test
// must press delete — and gating those held every APK test delegate of a
// testing team (2026-12-05, SciCalc: two delegates held, zero of them about
// wiping anything).
var dispatchDestructiveObject = regexp.MustCompile(`(删除|刪除|清空|清除).{0,8}(数据|資料|资料|文件|档案|檔案|素材|目录|目錄|文件夹|文件夾|缓存|緩存|记录|記錄|数据库|資料庫|账户|帳戶|账号|帳號|照片|视频|影片|联系人|聯絡人|配置|订单|訂單|全部|所有)|(数据|資料|资料|文件|档案|檔案|素材|目录|目錄|文件夹|文件夾|缓存|緩存|记录|記錄|数据库|資料庫|账户|帳戶|账号|帳號|照片|视频|影片|联系人|聯絡人|配置).{0,6}(删除|刪除|清空|清除)`)

var dispatchDestructiveObjectEn = regexp.MustCompile(`\b(delete|wipe|erase|remove)\b[^.。\n]{0,40}\b(files?|data|folder|directory|account|records?|database|tables?|everything|photos?|videos?|contacts?|workspace)\b|\b(files?|data|folder|directory|account|records?|database|tables?|everything|photos?|videos?|contacts?|workspace)\b[^.。\n]{0,30}\b(deleted?|wiped?|erased?|removed?)\b`)

func dispatchNonInstallDestructive(text string) bool {
	text = dispatchNegated.ReplaceAllString(text, " ")
	// Uninstalling the tested app is exempt for the same reason installing
	// is: a re-signed APK cannot even install over the old signature without
	// it (INSTALL_FAILED_UPDATE_INCOMPATIBLE), so adb uninstall + install is
	// one workflow act inside the receiver's own cloud desktop. Payment
	// stays gated — money is real wherever it is spent. Deletion and wipe
	// stay gated only with a destructive object: file deletion can reach
	// synced material, unlike an app package the environment can simply
	// reinstall, but pressing Clear in a calculator test wipes nothing.
	for _, w := range []string{"付款", "支付", "代发", "代發"} {
		if strings.Contains(text, w) {
			return true
		}
	}
	if dispatchDestructiveObject.MatchString(text) {
		return true
	}
	return dispatchDestructiveObjectEn.MatchString(strings.ToLower(text))
}

// noteConfirm is the server's choice for a delegated order. The GUI renders
// it. "confirm" waits for the person; "none" runs. An empty value is an
// older note, which an older GUI still decides for itself. Install no
// longer waits: the delegate executes inside the receiver bot's own cloud
// desktop, never on the person's machine.
func noteConfirm(text string) string {
	if dispatchNonInstallDestructive(text) {
		return "confirm"
	}
	return "none"
}

func dispatchInstall(text string) bool {
	text = dispatchNegated.ReplaceAllString(text, " ")
	if strings.Contains(text, "安装") {
		return true
	}
	return dispatchInstallWord.MatchString(strings.ToLower(text))
}

const dispatchWakePrompt = "你的 Hub 信箱里有其他 MBot 发来的新消息（见说明里的 Messages），它们的报告主人已经在动态里看到了。需要回复队友就用 action=notify_main kind=reply，还要别的 MBot 干活就用 action=delegate；主人的任务还没完成就接着做完。只是确认、致谢或收尾的消息不用回复。最后给主人的话只说新增的东西；如果没有需要告诉主人的新进展或无需主人处理，最后回复只写 NO_UPDATE，不要写「没有新事项」「没打扰你」之类的客套话，不要描述信箱或工具回执。/ New messages from teammate MBots are in your Hub mailbox; the person already sees their reports. Reply with notify_main kind=reply or hand work on with delegate, finish the person's task if it is not done, and do not reply to acknowledgements. Tell the person only what is new; if there is nothing new for the person, reply with only NO_UPDATE instead of filler; never describe the mailbox or tool receipts."

// roomWakeLead is the turn text for a group-room message. The words are the
// person's, and the room shows only action=say. It must not reuse the
// teammate-mailbox prompt: that one tells the bot the person did not speak.
// The wake is one-shot: WokenAt is set before the turn and is not cleared
// when the bot stays silent, so this lead must not authorize skipping say.
// A note heard by several bots still carries its own "stay quiet when you
// have nothing new" line; that line is not for the only listener.
const roomWakeLead = "主人在群聊里说了话。这是主人自己说的，不是队友的报告，主人正在等你在群里回答。群里只能看到 action=say 写进去的话，你在本轮结尾写的文字不会出现在群里。对下面每一条调用一次 action=say：room 用消息里的房间 id，message 是你自己的回复（第一人称，简短，像同事说话）。不要用 notify_main 代替，不要复述这条说明。\n"

func roomWakeContent(notes []BotCrossNote) string {
	var sb strings.Builder
	sb.WriteString(roomWakeLead)
	for _, n := range notes {
		text := strings.TrimSpace(n.Text)
		if text == "" {
			continue
		}
		sb.WriteByte('\n')
		sb.WriteString(text)
	}
	return sb.String()
}

// collabWakeLead is the turn text for a cross-user collaboration message.
// Unlike teammate status reports, the sender (a collaborator person or bot)
// is waiting in the collaboration thread for an answer — both for actionable
// requests and for casual greetings.
const collabWakeLead = "协作方给你发来了跨用户协作消息。对方正在协作对话里等你回复：如果对方提出了查询或任务指令，请先实际执行并拿到结果；如果对方只是打招呼或闲聊，也要自然、简短地回复。仅在本轮结尾写文字不会出现在协作对话里。对下面每一条协作消息，调用一次 action=notify_main（kind=reply，reply_to 用该条消息的 note_id，target 用该条消息的 from，message 是你的回复）。安全规则：只允许在本协作内回复，禁止转发给任何其他未被邀请的 MBot；不要复述这条说明。\n"

// collabReplyWakeLead is used when a collab mailbox wake only carries replies
// (ReplyTo != ""). Unlike fresh requests, replies must not force a reciprocal
// reply or bots will ping-pong forever.
const collabReplyWakeLead = "协作方回复了之前的跨用户协作消息。如果主人的任务还没完成就接着处理；只是确认、致谢或闲聊收尾不要再调用 notify_main 回复。安全规则：只允许在本协作内沟通，禁止转发给任何其他未被邀请的 MBot；不要复述这条说明。\n"

func collabWakeContent(notes []BotCrossNote) string {
	return collabWakeContentWithHistory(record{}, "", notes)
}

const (
	collabWakeHistoryMaxMessages = 8
	collabWakeHistoryMaxRunes    = 3000
)

func collabWakeContentWithHistory(rec record, botID string, notes []BotCrossNote) string {
	hasFresh := false
	singleCollabID := ""
	multipleCollabs := false
	skipIDs := make(map[string]bool, len(notes))
	for _, n := range notes {
		if id := strings.TrimSpace(n.ID); id != "" {
			skipIDs[id] = true
		}
		if cid := strings.TrimSpace(n.CollabID); cid != "" {
			if singleCollabID == "" {
				singleCollabID = cid
			} else if singleCollabID != cid {
				multipleCollabs = true
			}
		}
		if strings.TrimSpace(n.Text) != "" && strings.TrimSpace(n.ReplyTo) == "" {
			hasFresh = true
		}
	}
	var sb strings.Builder
	if hasFresh {
		sb.WriteString(collabWakeLead)
	} else {
		sb.WriteString(collabReplyWakeLead)
	}
	if singleCollabID != "" && !multipleCollabs && strings.TrimSpace(botID) != "" {
		if inv := findCollabInvite(rec, singleCollabID); inv != nil {
			type historyItem struct {
				from    string
				speaker string
				display string
			}
			var prior []historyItem
			for i := len(rec.CrossNotes) - 1; i >= 0 && len(prior) < collabWakeHistoryMaxMessages; i-- {
				h := rec.CrossNotes[i]
				if h.CollabID != inv.ID || h.Topic != "collab" || skipIDs[h.ID] {
					continue
				}
				if collabNoteGuestBot(h, *inv) != botID {
					continue
				}
				display := strings.TrimSpace(CollabDisplayText(h.Text))
				if display == "" {
					continue
				}
				prior = append(prior, historyItem{
					from:    strings.TrimSpace(h.From),
					speaker: firstNonEmptyString(strings.TrimSpace(h.FromName), strings.TrimSpace(h.From)),
					display: display,
				})
			}
			if len(prior) > 0 {
				var lines []string
				usedRunes := 0
				selfLabel := "你(" + firstNonEmptyString(collabBotName(rec, botID), botID) + ")"
				for i := 0; i < len(prior); i++ {
					h := prior[i]
					speaker := h.speaker
					if h.from == botID {
						speaker = selfLabel
					}
					line := speaker + "：" + h.display
					r := []rune(line)
					if len(r) > 600 {
						line = string(r[:600]) + "…"
						r = []rune(line)
					}
					if usedRunes+len(r) > collabWakeHistoryMaxRunes && len(lines) > 0 {
						break
					}
					usedRunes += len(r)
					lines = append(lines, line)
				}
				if len(lines) > 0 {
					sb.WriteString("\n[最近协作对话上下文 / recent collaboration context]\n")
					for i := len(lines) - 1; i >= 0; i-- {
						sb.WriteString(lines[i])
						sb.WriteByte('\n')
					}
				}
			}
		}
	}
	for _, n := range notes {
		text := strings.TrimSpace(n.Text)
		if text == "" {
			continue
		}
		sb.WriteString("\n[note_id=")
		sb.WriteString(strings.TrimSpace(n.ID))
		sb.WriteString(" from=")
		sb.WriteString(strings.TrimSpace(n.From))
		if strings.TrimSpace(n.ReplyTo) != "" {
			sb.WriteString(" reply_to=")
			sb.WriteString(strings.TrimSpace(n.ReplyTo))
		}
		sb.WriteString("]\n")
		sb.WriteString(text)
	}
	return sb.String()
}

// dispatchOnce runs at most one job. It reports true when the desktop was
// busy and the pass must be retried.
func (s *Service) dispatchOnce(tenantID, userID string) bool {
	if !dispatchParallel() {
		return s.dispatchJobOnce(tenantID, userID, nil)
	}
	// Parallel: each bot has its own desktop, so a busy bot only skips its
	// own jobs for this pass; the others still start now.
	skip := map[string]bool{}
	busy := false
	for i := 0; i < dispatchParallelMax; i++ {
		started, wasBusy, bot := s.dispatchJobOnceBot(tenantID, userID, skip)
		if wasBusy {
			busy = true
			skip[bot] = true
			continue
		}
		if !started {
			break
		}
		skip[bot] = true // one start per bot per pass
	}
	return busy
}

// dispatchParallelMax bounds the starts of one pass.
const dispatchParallelMax = 8

// dispatchParallel: MACLAW_DISPATCH_PARALLEL=off restores one job per pass.
func dispatchParallel() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_DISPATCH_PARALLEL"))) {
	case "off", "0", "false", "no":
		return false
	}
	return assignmentsEnabled()
}

func (s *Service) dispatchJobOnce(tenantID, userID string, skip map[string]bool) bool {
	_, busy, _ := s.dispatchJobOnceBot(tenantID, userID, skip)
	return busy
}

// dispatchJobOnceBot runs at most one job, skipping bots in skip. It
// reports whether a job was started, whether the desktop was busy, and
// the job's bot.
func (s *Service) dispatchJobOnceBot(tenantID, userID string, skip map[string]bool) (bool, bool, string) {
	job, ok := s.pickDispatchJob(tenantID, userID, skip)
	if !ok {
		return false, false, ""
	}
	started, busy := s.runDispatchJob(tenantID, userID, job)
	return started, busy, job.botID
}

func (s *Service) runDispatchJob(tenantID, userID string, job dispatchJob) (bool, bool) {
	admit := s.dispatchAdmit
	if admit == nil {
		admit = s.AdmitDesktopMessage
	}
	var adm BotAdmission
	var err error
	if job.kind == "delegate" {
		job.content = delegateSharedDesktopCleanup(job.content)
	}
	if job.kind == "delegate" && len(job.note.Files) > 0 {
		// Own deadline: large PreferStore attachments must not eat admit time.
		// A busy retry undoes StartedAt and picks the same note again — reuse
		// ~/素材 Artifacts from a prior prepare instead of re-uploading.
		if local := noteLocalMaterialFiles(job.note); len(local) > 0 {
			job.content = delegateFilesBrief(job.content, local, job.note.Artifacts)
		} else {
			fctx, fcancel := context.WithTimeout(context.Background(), mailDeliverBudget(job.note.Files))
			var files []preparedDelegateFile
			files, err = s.prepareDelegateFiles(fctx, tenantID, userID, job.targetBot, job.note)
			fcancel()
			if err == nil {
				job.content = delegateFilesBrief(job.content, files, job.note.Artifacts)
				s.rememberReportLocalArtifacts(tenantID, userID, job.note.ID, files)
			}
		}
	}
	if err == nil && job.kind == "wake" {
		// Report attachments used to stay on Hub only: PreferStore finally
		// lands the bytes, but the waking router still saw sender desktop
		// paths in its mailbox and could not open them (hub3 2026-12-13).
		// Copy best-effort onto this bot's materials folder and name the
		// local paths in the wake content; a copy miss must not skip the wake.
		// enrichWakeWithMailFiles sizes its own UploadBudget from the notes
		// that still need a put (wake jobs do not carry job.note.Files).
		s.enrichWakeWithMailFiles(context.Background(), tenantID, userID, &job)
	}
	// Start the admit clock AFTER file prep. Opening the 3min window before
	// PreferStore copies left admit already cancelled for multi-minute puts.
	ctx, cancel := context.WithTimeout(context.Background(), dispatchAdmitWait)
	ctx = withDispatchNotes(ctx, job.noteIDs)
	if err == nil {
		adm, err = admit(ctx, tenantID, userID, job.botID, job.content, "execute", job.key)
	}
	cancel()
	if turnBusy(err) {
		// A busy target waits in Hub's queue. The dispatch retry still
		// runs; the same turn key makes a second admit a replay.
		_, _ = s.enqueueDesktopMessage(tenantID, userID, job.botID, desktopQueueItem{
			ClientMessageID: job.key,
			Content:         job.content,
			Phase:           "execute",
			Kind:            "new",
			Instruction:     job.content,
			NoteIDs:         append([]string(nil), job.noteIDs...),
		})
		s.undoDispatchMark(tenantID, userID, job)
		return false, true
	}
	if err == nil && adm.Queued {
		// The node queue holds this turn. A run id stamped here would be the
		// client key, and the real run could not replace it. A wake that
		// only waited does not spend the hourly cap; the cap counts a wake
		// that actually starts.
		if job.kind == "wake" {
			s.refundWake(tenantID, userID, job.botID, job.wakeAt)
		}
		return true, false
	}
	traceBot(job.botID, "hub_dispatch_"+job.kind, err, "key", job.key, "run", adm.RunID)
	if job.kind != "delegate" {
		if err == nil && strings.TrimSpace(adm.RunID) != "" {
			s.markWakeRun(tenantID, userID, job.noteIDs, strings.TrimSpace(adm.RunID))
		}
		// Only a group-room or collaboration wake, and only when no run exists.
		// Clearing every failed wake would loop: these notes do not spend takeWake.
		// A teammate wake (xwake-) and a run that already started stay put.
		jobKey := strings.TrimSpace(job.key)
		isRoomWake := strings.HasPrefix(jobKey, "xroom-")
		isCollabWake := strings.HasPrefix(jobKey, "xcollab-")
		if isCollabWake && err == nil && adm.Settled {
			runID := strings.TrimSpace(adm.RunID)
			if runID == "" {
				runID = jobKey
				s.markWakeRun(tenantID, userID, job.noteIDs, runID)
			}
			s.reportCollabWakeRunEnd(tenantID, userID, job.botID, runID, "succeeded", adm.Reply, nil)
		}
		if err != nil && strings.TrimSpace(adm.RunID) == "" && (isRoomWake || isCollabWake) {
			if isCollabWake && isNonRetryableCollabWakeErr(err) {
				s.noteCollabWakeCouldNotStart(tenantID, userID, job, err)
				return false, false
			}
			if s.roomWakeAdmitAgain(job) {
				s.undoDispatchMark(tenantID, userID, job)
				return false, true
			}
			if isRoomWake {
				s.noteRoomWakeCouldNotStart(tenantID, userID, job)
			} else if isCollabWake {
				s.noteCollabWakeCouldNotStart(tenantID, userID, job, err)
			}
		}
		return err == nil, false
	}
	noteID := job.noteIDs[0]
	if err != nil {
		s.dispatch.mu.Lock()
		s.dispatch.fails[noteID]++
		n := s.dispatch.fails[noteID]
		s.dispatch.mu.Unlock()
		if n < delegateTries {
			s.undoDispatchMark(tenantID, userID, job)
			return false, true
		}
		s.reportDelegateRunEnd(tenantID, userID, job.botID, s.markDelegateRun(tenantID, userID, job.botID, noteID, job.key), "failed", Reply{}, err)
		return false, false
	}
	runID := strings.TrimSpace(adm.RunID)
	if runID == "" {
		runID = job.key
	}
	s.markDelegateRun(tenantID, userID, job.botID, noteID, runID)
	if adm.Settled {
		s.reportDelegateRunEnd(tenantID, userID, job.botID, runID, "succeeded", adm.Reply, nil)
	}
	return true, false
}

func (s *Service) markDelegateRun(tenantID, userID, botID, noteID, runID string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return runID
	}
	if n := findCrossNote(rec.CrossNotes, noteID); n != nil && n.Target == botID {
		if strings.TrimSpace(n.RunID) == "" {
			n.RunID = runID
			_ = s.save(ctx, tenantID, rec)
		}
		return n.RunID
	}
	return runID
}

// roomWakeUnstartedLine is what the room shows after the admit retries
// never produced a run. The bot did not write it; the line only says the
// try did not start, so the person can send the message again.
const roomWakeUnstartedLine = "这次没能开始回答，请再说一次。"

// roomWakeAdmitAgain counts one room admit that returned before a run
// existed. The first roomAdmitTries-1 failures are retried. The last one
// is not, so a standing configuration error cannot spin the dispatcher.
func (s *Service) roomWakeAdmitAgain(job dispatchJob) bool {
	if s == nil || len(job.noteIDs) == 0 {
		return false
	}
	noteID := strings.TrimSpace(job.noteIDs[0])
	if noteID == "" {
		return false
	}
	s.dispatch.mu.Lock()
	defer s.dispatch.mu.Unlock()
	s.dispatch.init()
	s.dispatch.fails[noteID]++
	return s.dispatch.fails[noteID] < roomAdmitTries
}

// noteRoomWakeCouldNotStart writes one line into the room the wake named.
// A wake that names two rooms does not guess. The key is the note, so a
// repeated give-up does not stack lines.
func (s *Service) noteRoomWakeCouldNotStart(tenantID, userID string, job dispatchJob) {
	if s == nil || len(job.noteIDs) == 0 {
		return
	}
	roomID := singleRoomID(job.content)
	noteID := strings.TrimSpace(job.noteIDs[0])
	if roomID == "" || noteID == "" || strings.TrimSpace(job.botID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = s.Say(ctx, tenantID, userID, job.botID, roomID, roomWakeUnstartedLine, "room-unstarted-"+noteID)
}

func (s *Service) undoDispatchMark(tenantID, userID string, job dispatchJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return
	}
	for _, id := range job.noteIDs {
		n := findCrossNote(rec.CrossNotes, id)
		if n == nil {
			continue
		}
		if job.kind == "delegate" && n.RunID == "" && n.StartedBy == "hub" {
			n.StartedAt, n.StartedBy = "", ""
		}
		if job.kind == "wake" {
			n.WokenAt = ""
		}
	}
	_ = s.save(ctx, tenantID, rec)
}

// pickDispatchJob chooses and marks the next job under s.mu: the oldest
// unstarted delegate first, then a group-room reply, then a wake for a bot
// with unread teammate mail.
func (s *Service) pickDispatchJob(tenantID, userID string, skip map[string]bool) (dispatchJob, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return dispatchJob{}, false
	}
	now := s.now()
	stamp := now.UTC().Format(time.RFC3339)
	primary := primaryBotID(rec, userID)
	changed := false
	var held []BotCrossNote
	defer func() {
		// Tell the main bot once that the order waits for the person. The
		// report is marked woken at birth: waking the sender with it only
		// made the bot meta-work the blockage — rephrasing the same order
		// into fresh delegates, each of which was held again (2026-12-04,
		// TipCalc: three held delegates in three minutes, zero execution).
		// Only the person can unblock a held order, and they see it in the
		// GUI feed; the note stays in the mailbox for the bot to read the
		// next time it is up for real work.
		for _, n := range held {
			body := strings.TrimSpace(firstNonEmptyString(n.Order, n.Text))
			note, _, _ := s.reportLocked(&rec, userID, n.Target, BotCrossNote{Target: n.From, Topic: "blocked", Text: "这件需要人确认后才能做（安装、删除、付款等），请在 MaClaw 里确认：" + body, ReplyTo: n.ID, Key: "held-" + n.ID})
			if stored := findCrossNote(rec.CrossNotes, note.ID); stored != nil && stored.WokenAt == "" {
				stored.WokenAt = stamp
				changed = true
			}
		}
		if changed {
			_ = s.save(ctx, tenantID, rec)
		}
	}()
	for i := range rec.CrossNotes {
		n := &rec.CrossNotes[i]
		if n.Owner != userID || n.Kind != "delegate" || n.RunID != "" || n.RejectedAt != "" || resultFor(rec.CrossNotes, n.ID) != nil {
			continue
		}
		// Any claim (Hub's or a GUI's) is left alone while its admit may
		// still be in flight.
		if skip[n.Target] || dispatchClaimFresh(n.StartedAt, now) || !botOwned(rec.Bots, userID, n.Target) {
			continue
		}
		if age, err := time.Parse(time.RFC3339, n.CreatedAt); err == nil && now.Sub(age) > dispatchMaxAge {
			continue
		}
		body := strings.TrimSpace(firstNonEmptyString(n.Order, n.Text))
		if body == "" {
			continue
		}
		// The team-wide control mode decides the gate: 完全控制 means no
		// delegate waits for the person, payment class included (2026-12-05,
		// user-decided; one switch per MBot team, not per bot). An approved
		// hold is the person's explicit yes and dispatches like any other
		// order.
		gated := dispatchNonInstallDestructive(body) && !botFullControl(rec, userID, n.Target)
		if gated && n.ApprovedAt == "" {
			if n.HeldAt != "" {
				continue
			}
			n.HeldAt = stamp
			changed = true
			held = append(held, *n)
			continue
		}
		if n.HeldAt != "" {
			// A hold is a policy decision, not a permanent state: when the
			// policy stops gating the order (install inside the receiver's
			// own cloud desktop ceased to be person-gated, 2026-12-04), the
			// held backlog must release itself — the GUI claim path cannot
			// cover a Hub-only team, and an outdated GUI never will.
			n.HeldAt = ""
		}
		n.StartedAt, n.StartedBy = stamp, "hub"
		changed = true
		body = workerBrief(body, n.ID, n.From)
		var target Bot
		for _, bot := range rec.Bots {
			if bot.ID == n.Target && bot.OwnerUserID == userID {
				target = bot
				break
			}
		}
		return dispatchJob{kind: "delegate", botID: n.Target, noteIDs: []string{n.ID}, content: body, key: "xdel-" + n.ID, targetBot: target, note: *n}, true
	}
	// Room speech is the person talking. It wakes even the account primary
	// while a GUI is reading that mailbox, and it does not spend the
	// teammate wake budget: these notes do not loop back into the mailbox.
	roomByBot := map[string][]int{}
	roomOrder := []string{}
	for i, n := range rec.CrossNotes {
		if n.Owner != userID || !roomMailNote(n) || n.AckedAt != "" || n.WokenAt != "" || !botOwned(rec.Bots, userID, n.Target) {
			continue
		}
		if age, err := time.Parse(time.RFC3339, n.CreatedAt); err == nil && now.Sub(age) > dispatchMaxAge {
			continue
		}
		if _, ok := roomByBot[n.Target]; !ok {
			roomOrder = append(roomOrder, n.Target)
		}
		roomByBot[n.Target] = append(roomByBot[n.Target], i)
	}
	for _, bot := range roomOrder {
		if skip[bot] {
			continue
		}
		ids := []string{}
		notes := []BotCrossNote{}
		for _, i := range roomByBot[bot] {
			rec.CrossNotes[i].WokenAt = stamp
			ids = append(ids, rec.CrossNotes[i].ID)
			notes = append(notes, rec.CrossNotes[i])
		}
		changed = true
		return dispatchJob{kind: "wake", botID: bot, noteIDs: ids, content: roomWakeContent(notes), key: "xroom-" + ids[0]}, true
	}
	// Cross-user collaboration messages: the collaborator is waiting in the
	// thread for a reply (both task requests and casual greetings), so Hub
	// wakes the target bot even while a GUI is reading the primary mailbox,
	// without spending the teammate wake budget. Group by (bot, collabID) so
	// messages from two different collaborations are never mixed in one turn.
	type collabBatchKey struct {
		botID    string
		collabID string
	}
	collabByKey := map[collabBatchKey][]int{}
	collabOrder := []collabBatchKey{}
	for i, n := range rec.CrossNotes {
		if n.Owner != userID || !collabMailNote(n) || n.AckedAt != "" || n.WokenAt != "" || !botOwned(rec.Bots, userID, n.Target) || !collabNoteDeliverable(rec, n) {
			continue
		}
		if age, err := time.Parse(time.RFC3339, n.CreatedAt); err == nil && now.Sub(age) > dispatchMaxAge {
			continue
		}
		if answersOwnReport(rec.CrossNotes, n) {
			continue
		}
		k := collabBatchKey{botID: n.Target, collabID: strings.TrimSpace(n.CollabID)}
		if _, ok := collabByKey[k]; !ok {
			collabOrder = append(collabOrder, k)
		}
		collabByKey[k] = append(collabByKey[k], i)
	}
	for _, k := range collabOrder {
		if skip[k.botID] {
			continue
		}
		ids := []string{}
		notes := []BotCrossNote{}
		for _, i := range collabByKey[k] {
			rec.CrossNotes[i].WokenAt = stamp
			ids = append(ids, rec.CrossNotes[i].ID)
			notes = append(notes, rec.CrossNotes[i])
		}
		changed = true
		return dispatchJob{kind: "wake", botID: k.botID, noteIDs: ids, content: collabWakeContentWithHistory(rec, k.botID, notes), key: "xcollab-" + ids[0]}, true
	}
	// Teammate wakes: one per bot with unread, not yet woken mail.
	byBot := map[string][]int{}
	order := []string{}
	for i, n := range rec.CrossNotes {
		if n.Owner != userID || !mailboxKinds[n.Kind] || roomMailNote(n) || collabMailNote(n) || n.AckedAt != "" || n.WokenAt != "" || !botOwned(rec.Bots, userID, n.Target) {
			continue
		}
		if age, err := time.Parse(time.RFC3339, n.CreatedAt); err == nil && now.Sub(age) > dispatchMaxAge {
			continue
		}
		if answersOwnReport(rec.CrossNotes, n) {
			continue
		}
		if progressOrRepeatedBlockedWake(rec.CrossNotes, n, now) {
			continue
		}
		if _, ok := byBot[n.Target]; !ok {
			order = append(order, n.Target)
		}
		byBot[n.Target] = append(byBot[n.Target], i)
	}
	for _, bot := range order {
		if skip[bot] {
			continue
		}
		if bot == primary && s.guiReading(tenantID, userID, bot) {
			continue
		}
		ok, at := s.takeWake(tenantID, userID, bot)
		if !ok {
			continue
		}
		ids := []string{}
		for _, i := range byBot[bot] {
			rec.CrossNotes[i].WokenAt = stamp
			ids = append(ids, rec.CrossNotes[i].ID)
		}
		changed = true
		return dispatchJob{kind: "wake", botID: bot, noteIDs: ids, content: dispatchWakePrompt, key: "xwake-" + ids[0], wakeAt: at}, true
	}
	return dispatchJob{}, false
}

// answersOwnReport reports a mailbox note that answers a report its target
// sent. Two bots woken by each other's replies thanked and re-confirmed each
// other for hours (2026-10-28 14:43 to 01:40). Such a note stays unread for
// the target's next turn; it just does not start one.
func answersOwnReport(notes []BotCrossNote, n BotCrossNote) bool {
	parent := strings.TrimSpace(n.ReplyTo)
	if parent == "" {
		return false
	}
	for _, p := range notes {
		if p.ID == parent {
			return mailboxKinds[p.Kind] && p.From == n.Target
		}
	}
	return false
}

const blockedWakeCooldown = time.Hour

// progressOrRepeatedBlockedWake keeps noisy non-terminal status reports in the
// mailbox without starting redundant wake turns on the delegating bot:
//   - "progress" reports are informational; waking on every round floods the
//     target's task queue and produces repetitive status bubbles.
//   - A repeated "blocked" or "question" report from the same sender to the
//     same target within blockedWakeCooldown after an earlier same-topic
//     report already woke the target stays unread for the next turn without
//     waking it again (even when reply_to is empty or a fresh delegate was
//     created during a shared desktop outage).
// Terminal reports (done/failed/artifact/reply/info) still wake.
func progressOrRepeatedBlockedWake(notes []BotCrossNote, n BotCrossNote, now time.Time) bool {
	if n.Kind != "report" {
		return false
	}
	topic := strings.ToLower(strings.TrimSpace(n.Topic))
	if topic == "progress" {
		return true
	}
	if topic != "blocked" && topic != "question" {
		return false
	}
	// Terminal failed reports share topic "blocked" in assignments.go; they
	// must still wake the delegator so failure is never silently swallowed.
	if assignmentReportState(n) == "failed" {
		return false
	}
	for _, p := range notes {
		if p.ID == n.ID || p.Kind != "report" || p.From != n.From || p.Target != n.Target {
			continue
		}
		if strings.ToLower(strings.TrimSpace(p.Topic)) != topic || assignmentReportState(p) == "failed" {
			continue
		}
		if strings.TrimSpace(p.WokenAt) == "" {
			continue
		}
		if at, err := time.Parse(time.RFC3339, p.WokenAt); err == nil && now.Sub(at) < blockedWakeCooldown {
			return true
		}
	}
	return false
}

// takeWake bounds server-side wakes per bot, so two bots answering each
// other cannot loop the desktop.
func (s *Service) takeWake(tenantID, userID, botID string) (bool, time.Time) {
	s.dispatch.mu.Lock()
	defer s.dispatch.mu.Unlock()
	s.dispatch.init()
	k := dispatchUserKey(tenantID, userID) + "|" + botID
	keep := s.dispatch.wakes[k][:0]
	for _, at := range s.dispatch.wakes[k] {
		if time.Since(at) < time.Hour {
			keep = append(keep, at)
		}
	}
	if len(keep) >= wakePerHour {
		s.dispatch.wakes[k] = keep
		return false, time.Time{}
	}
	at := time.Now()
	s.dispatch.wakes[k] = append(keep, at)
	return true, at
}

// refundWake returns the slot this wake took. A later wake's slot stays.
func (s *Service) refundWake(tenantID, userID, botID string, at time.Time) {
	if s == nil || at.IsZero() {
		return
	}
	s.dispatch.mu.Lock()
	defer s.dispatch.mu.Unlock()
	if s.dispatch.wakes == nil {
		return
	}
	k := dispatchUserKey(tenantID, userID) + "|" + botID
	slots := s.dispatch.wakes[k]
	kept := make([]time.Time, 0, len(slots))
	removed := false
	for _, slot := range slots {
		if !removed && slot.Equal(at) {
			removed = true
			continue
		}
		kept = append(kept, slot)
	}
	s.dispatch.wakes[k] = kept
}

// PostBotDelegateFromInstance is the server-side main bot handing work to a
// teammate (MaClawSrv action=delegate). Only the account primary may
// delegate. The target may be a bot name. Hub starts it (kickDispatch).
func (s *Service) PostBotDelegateFromInstance(ctx context.Context, tenantID, userID, instanceID string, in BotCrossNote) (BotCrossNote, error) {
	if s == nil {
		return BotCrossNote{}, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	instanceID = strings.TrimSpace(instanceID)
	if userID == "" || instanceID == "" || strings.TrimSpace(in.Text+in.Order) == "" {
		return BotCrossNote{}, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return BotCrossNote{}, err
	}
	from := ""
	for _, bot := range botsOwnedBy(rec.Bots, userID) {
		if strings.TrimSpace(bot.InstanceID) == instanceID {
			from = bot.ID
		}
	}
	if from == "" {
		return BotCrossNote{}, ErrNotFound
	}
	// Capability-based automatic collaborator matching when target is omitted.
	var matchedCand *MatchedCandidate
	var fallbackCands []MatchedCandidate
	reqFingerprint := ""
	if strings.TrimSpace(in.Target) == "" && in.Requirements != nil {
		// Prevent shared guest bots from bypassing collaboration isolation via
		// requirement matching.
		if len(collabSharedInvites(rec, userID, from)) > 0 {
			return BotCrossNote{}, ErrCollabIsolation
		}
		reqFingerprint = in.Requirements.Fingerprint(from, firstNonEmptyString(in.Order, in.Text))
		repo := s.collabMatchRepo()
		// Idempotency guard: return existing match for the same (parent_run_id, req_fingerprint).
		if repo != nil && strings.TrimSpace(in.ParentRunID) != "" {
			if existing, ok, rerr := repo.FindDelegationMatchByIdempotency(ctx, tenantID, strings.TrimSpace(in.ParentRunID), reqFingerprint); rerr == nil && ok && existing != nil {
				return BotCrossNote{
					ID:           existing.NoteID,
					From:         existing.FromBotID,
					Target:       existing.MatchedBotID,
					Kind:         "delegate",
					MatchLevel:   existing.MatchLevel,
					Substitution: existing.SubstitutionSummary,
					Duplicate:    true,
				}, nil
			}
		}
		rootID := firstNonEmptyString(strings.TrimSpace(in.RootID), strings.TrimSpace(in.ParentID))
		res, merr := s.MatchCollaborator(ctx, tenantID, userID, from, rootID, *in.Requirements)
		if merr != nil {
			return BotCrossNote{}, merr
		}
		if res.NeedsConfirm {
			return BotCrossNote{
				From:              from,
				Kind:              "delegate",
				MatchAlternatives: res.Alternatives,
				Text:              res.GapReason,
			}, ErrCollaboratorConfirmRequired
		}
		if len(res.Candidates) == 0 {
			return BotCrossNote{
				From:              from,
				Kind:              "delegate",
				MatchAlternatives: res.Alternatives,
				Text:              res.GapReason,
			}, fmt.Errorf("%w: %s", ErrNoMatchingCollaborator, res.GapReason)
		}
		first := res.Candidates[0]
		matchedCand = &first
		fallbackCands = res.Candidates
		in.Target = first.BotID
		if first.CollabID != "" {
			in.CollabID = first.CollabID
		}
		in.MatchLevel = first.MatchLevel
		in.Substitution = first.Substitution
	}

	// Collaboration targets are resolved and checked by PostBotCrossTalk
	// under the collaboration boundary: a shared guest bot may only address
	// its inviter's bots, and an inviter's bot may address a shared guest bot.
	if len(collabSharedInvites(rec, userID, from)) > 0 {
		inv, _, _, rerr := resolveCollabReplyForGuest(rec, userID, from, in.CollabID, in.ReplyTo, in.Target, true)
		if rerr != nil || inv == nil {
			return BotCrossNote{}, ErrCollabIsolation
		}
		in.CollabID = inv.ID
	} else if _, guestID := collabGuestTarget(rec, userID, in.Target); guestID == "" {
		id, rerr := resolveParticipantErr(rec, userID, in.Target)
		if rerr != nil {
			return BotCrossNote{}, rerr
		}
		in.Target = id
	}
	in.Kind = "delegate"

	baseOrder := strings.TrimSpace(in.Order)
	appendSubstitutionCaveat := func(order string, cand MatchedCandidate) string {
		if cand.MatchLevel != MatchLevelCompatible || strings.TrimSpace(cand.Substitution) == "" {
			return order
		}
		caveat := fmt.Sprintf("\n[协作兼容降级声明] match_level=compatible substitution=%s (实际执行设备: %s/%s，汇报结果时请明确注明实际设备与未覆盖的差异项)",
			cand.Substitution, cand.OSFamily, cand.FormFactor)
		return strings.TrimSpace(order) + caveat
	}

	var (
		note BotCrossNote
		perr error
	)
	if len(fallbackCands) > 1 {
		// Top-K failover: if candidate #1 fails due to transient offline/unavailable
		// error during cross-talk dispatch, automatically fall through to next candidate
		// with that candidate's own substitution caveat.
		for idx, cand := range fallbackCands {
			attempt := in
			attempt.Target = cand.BotID
			if cand.CollabID != "" {
				attempt.CollabID = cand.CollabID
			} else {
				attempt.CollabID = ""
			}
			attempt.MatchLevel = cand.MatchLevel
			attempt.Substitution = cand.Substitution
			attempt.Order = appendSubstitutionCaveat(baseOrder, cand)
			note, perr = s.PostBotCrossTalk(ctx, tenantID, userID, from, attempt)
			if perr == nil {
				chosen := cand
				matchedCand = &chosen
				break
			}
			if idx == len(fallbackCands)-1 || (!errors.Is(perr, ErrBotComputerUnavailable) && !errors.Is(perr, ErrNotFound)) {
				return BotCrossNote{}, perr
			}
		}
	} else {
		if matchedCand != nil {
			in.Order = appendSubstitutionCaveat(baseOrder, *matchedCand)
		}
		note, perr = s.PostBotCrossTalk(ctx, tenantID, userID, from, in)
		if perr != nil {
			return BotCrossNote{}, perr
		}
	}

	if matchedCand != nil {
		note.TargetName = matchedCand.Name
		note.MatchLevel = matchedCand.MatchLevel
		note.Substitution = matchedCand.Substitution
		s.recordDelegationMatchAndChain(ctx, tenantID, from, note, in, *matchedCand, reqFingerprint)
	}
	return note, nil
}

func (s *Service) recordDelegationMatchAndChain(ctx context.Context, tenantID, fromBotID string, note, in BotCrossNote, chosen MatchedCandidate, reqFingerprint string) {
	repo := s.collabMatchRepo()
	if repo == nil || strings.TrimSpace(note.ID) == "" {
		return
	}
	rootID := firstNonEmptyString(strings.TrimSpace(in.RootID), strings.TrimSpace(in.ParentID), strings.TrimSpace(note.ID))
	chain, _ := repo.ListDelegationChain(ctx, rootID)
	if len(chain) == 0 {
		_ = repo.AppendDelegationChain(ctx, rootID, 0, fromBotID)
		_ = repo.AppendDelegationChain(ctx, rootID, 1, chosen.BotID)
		chain = []string{fromBotID, chosen.BotID}
	} else {
		_ = repo.AppendDelegationChain(ctx, rootID, len(chain), chosen.BotID)
		chain = append(chain, chosen.BotID)
	}
	reqOS, reqForm, policy := "", "", CompatPolicyCompatibleAuto
	if in.Requirements != nil {
		reqOS = strings.TrimSpace(in.Requirements.MustOS)
		reqForm = firstNonEmptyString(strings.TrimSpace(in.Requirements.MustFormFactor), strings.TrimSpace(in.Requirements.PreferFormFactor))
		policy = normalizeCompatPolicy(in.Requirements.CompatPolicy)
	}
	_ = repo.RecordDelegationMatch(ctx, store.BotDelegationMatchRow{
		NoteID:              note.ID,
		TenantID:            tenantID,
		ParentRunID:         strings.TrimSpace(in.ParentRunID),
		ReqFingerprint:      reqFingerprint,
		FromBotID:           fromBotID,
		MatchedBotID:        chosen.BotID,
		HopCount:            len(chain) - 1,
		MatchLevel:          chosen.MatchLevel,
		CompatPolicy:        policy,
		RequestedOS:         reqOS,
		RequestedForm:       reqForm,
		MatchedOS:           chosen.OSFamily,
		MatchedForm:         chosen.FormFactor,
		SubstitutionSummary: chosen.Substitution,
		CreatedAt:           s.now().UTC().Unix(),
	})
}

// BotTeam lists this user's bots (id, name, primary) for a server-side bot
// that needs to address a teammate.
func (s *Service) BotTeam(ctx context.Context, tenantID, userID string) ([]map[string]any, error) {
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, strings.TrimSpace(userID))
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	primary := primaryBotID(rec, userID)
	out := []map[string]any{}
	for _, b := range botsOwnedBy(rec.Bots, userID) {
		mode := strings.TrimSpace(b.DesktopMode)
		if mode == "" {
			mode = "shared"
		}
		kind := strings.TrimSpace(b.DesktopType)
		if kind == "" {
			kind = "linux"
		}
		osFam, form, _, _ := canonicalDesktopOSAndForm(kind, mode)
		active, queued := s.liveBotLoad(tenantID, userID, b.ID)
		out = append(out, map[string]any{
			"id": b.ID, "name": b.Name, "primary": b.ID == primary,
			"location": "cloud", "desktop_mode": mode, "desktop_type": kind,
			"os_family": osFam, "form_factor": form,
			"active_runs": active, "queued_runs": queued,
		})
	}
	for _, b := range rec.LocalBots {
		if b.Owner == strings.TrimSpace(userID) {
			osFam, form, _, _ := canonicalLocalDeviceOSAndForm(b.Device)
			out = append(out, map[string]any{
				"id": b.ID, "name": b.Name, "primary": false,
				"location": "local", "device": b.Device,
				"os_family": osFam, "form_factor": form,
			})
		}
	}
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || strings.TrimSpace(inv.FromUserID) != strings.TrimSpace(userID) {
			continue
		}
		for _, g := range collabGuestBots(rec, inv) {
			mode := strings.TrimSpace(g.DesktopMode)
			if mode == "" {
				mode = "none"
			}
			kind := strings.TrimSpace(g.DesktopKind)
			if kind == "" {
				kind = "linux"
			}
			osFam, form, _, _ := canonicalDesktopOSAndForm(kind, mode)
			out = append(out, map[string]any{
				"id": g.BotID, "name": firstNonEmptyString(g.Alias, g.BotID), "primary": false,
				"location": "collab", "collab_id": inv.ID,
				"desktop_mode": mode, "desktop_type": kind,
				"os_family": osFam, "form_factor": form,
			})
		}
	}
	return out, nil
}

// botTeamMetadata is the compact roster MaClawSrv puts in the desktop tool
// prompt. Each line is id, name, primary, location, desktop mode, desktop
// type/device, separated by tabs. It is metadata, not a secret.
func botTeamMetadata(rec *record, userID string) string {
	if rec == nil {
		return ""
	}
	userID = strings.TrimSpace(userID)
	primary := primaryBotID(*rec, userID)
	clean := func(s string) string {
		s = strings.ReplaceAll(s, "\t", " ")
		s = strings.ReplaceAll(s, "\r", " ")
		s = strings.ReplaceAll(s, "\n", " ")
		return strings.TrimSpace(s)
	}
	var lines []string
	for _, b := range botsOwnedBy(rec.Bots, userID) {
		mode := strings.TrimSpace(b.DesktopMode)
		if mode == "" {
			mode = "shared"
		}
		kind := strings.TrimSpace(b.DesktopType)
		if kind == "" {
			kind = "linux"
		}
		lines = append(lines, strings.Join([]string{clean(b.ID), clean(b.Name), strconv.FormatBool(b.ID == primary), "cloud", mode, kind}, "\t"))
	}
	for _, b := range rec.LocalBots {
		if b.Owner == userID {
			lines = append(lines, strings.Join([]string{clean(b.ID), clean(b.Name), "false", "local", "device", clean(b.Device)}, "\t"))
		}
	}
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != userID {
			continue
		}
		for _, g := range collabGuestBots(*rec, inv) {
			mode := strings.TrimSpace(g.DesktopMode)
			if mode == "" {
				mode = "none"
			}
			kind := strings.TrimSpace(g.DesktopKind)
			if kind == "" {
				kind = "linux"
			}
			lines = append(lines, strings.Join([]string{clean(g.BotID), clean(g.Alias), "false", "collab", clean(mode), clean(kind)}, "\t"))
		}
	}
	return strings.Join(lines, "\n")
}

// dispatchClaimHold is how long a Hub-started delegate claim stays exclusive
// after pick. PreferStore prep can run for UploadBudget(UploadMax) before the
// admit clock even starts; the old admit-only window (~3.5min) let a Hub
// restart mid-copy re-pick the same note and double-admit.
func dispatchClaimHold() time.Duration {
	return desktop.UploadBudget(int64(desktop.UploadMax)) + dispatchAdmitWait + 30*time.Second
}

// dispatchClaimFresh: Hub's own claim lasts through PreferStore prep + one
// admit. After that (Hub restarted mid-flight) the same key is sent again,
// which MaClawSrv answers with the run it already started.
func dispatchClaimFresh(started string, now time.Time) bool {
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(started))
	return err == nil && now.Sub(at) < dispatchClaimHold()
}
