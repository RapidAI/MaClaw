package botmgmt

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// Bot roles (d78). Every bot has three roles:
//
//   Router  - the bot's user-facing interface. It takes the person's
//             commands, sends a new task to a worker and a change to an old
//             task to the worker that owns it (RouteFollowUp), and it is the
//             ONLY layer that speaks to the person.
//   Worker  - the desktop run that does the work. It never talks to the
//             person and never blocks the router; its receipts go to the
//             router.
//   Watcher - patrols this bot's workers (desktop_task_patrol.go) and
//             reports findings to THIS bot's router, never to the person.
//
// So every notice flows worker/watcher -> router -> person, and the router
// alone decides whether and how to say it (short first-person Chinese).

// watchFinding is a watcher's fact about one worker run. It carries no
// person-facing text: wording is the router's job.
type watchFinding struct {
	TenantID, UserID, BotID, RunID string
	Reason                         string // stalled | no_receipt | attention | failed
	Detail                         string // e.g. the worker's own attention line
}

type routerInbox struct {
	mu   sync.Mutex
	seen map[string]time.Time // bot\x00run\x00reason -> handled
}

// routerTell is the single path a router uses to reach the person.
// Replaced in tests.
var routerTell = func(s *Service, tenantID, userID, botID, text, key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := s.Say(ctx, tenantID, userID, botID, "", text, key)
	return err
}

// watcherReport hands a finding to the owning bot's router.
func (s *Service) watcherReport(f watchFinding) {
	if s == nil || strings.TrimSpace(f.BotID) == "" || strings.TrimSpace(f.RunID) == "" {
		return
	}
	s.routerReceiveFinding(f)
}

// routerReceiveFinding: the router of f.BotID decides once per run+reason
// what to tell the person.
func (s *Service) routerReceiveFinding(f watchFinding) {
	s.routerOnce.Do(func() { s.router = &routerInbox{seen: map[string]time.Time{}} })
	k := f.BotID + "\x00" + f.RunID + "\x00" + f.Reason
	s.router.mu.Lock()
	if _, done := s.router.seen[k]; done {
		s.router.mu.Unlock()
		return
	}
	now := s.now()
	s.router.seen[k] = now
	for key, at := range s.router.seen {
		if now.Sub(at) > 24*time.Hour {
			delete(s.router.seen, key)
		}
	}
	s.router.mu.Unlock()
	text := routerWordFinding(f, s.botDesktopNone(context.Background(), f.TenantID, f.BotID))
	if text == "" {
		return // nothing worth the person's attention
	}
	key := "router-" + f.Reason + "-" + f.RunID
	// The in-memory map is lost on a Hub restart; the person's feed is not.
	// A keyed note from this router for this run+reason means it was told.
	if s.routerAlreadyTold(f, key) {
		return
	}
	if err := routerTell(s, f.TenantID, f.UserID, f.BotID, text, key); err != nil {
		s.routerFallbackFeed(f, text, key)
	}
}

// botDesktopNone reports whether this bot was created without a computer.
// A miss means "unknown", and unknown stays on the desktop wording that
// desktop bots still need.
func (s *Service) botDesktopNone(ctx context.Context, tenantID, botID string) bool {
	if s == nil {
		return false
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return false
	}
	i := indexOf(rec.Bots, strings.TrimSpace(botID))
	return i >= 0 && botNone(rec.Bots[i])
}

// attentionDetailHuman translates a machine attention class into the
// router's own sentence. machine=false means the detail is not a class and
// the caller uses it as-is.
func attentionDetailHuman(detail string, noDesktop bool) (string, bool) {
	desktopSuffix := "，我在桌面等你。"
	if noDesktop {
		desktopSuffix = "。"
	}
	switch strings.ToLower(strings.TrimSpace(detail)) {
	case "payment_confirm", "payment_authorization":
		return "这件到了支付一步，等你核对订单和金额并完成支付" + desktopSuffix, true
	case "payment_canceled":
		return "这笔支付已经取消。", true
	case "login_wall", "login", "login_qr":
		return "这件需要登录账号" + desktopSuffix, true
	case "captcha_widget":
		return "这件遇到人机验证，需要你动手完成" + desktopSuffix, true
	case "mfa":
		return "这件需要二次验证" + desktopSuffix, true
	case "consent_dialog":
		return "这件需要你确认一个弹窗" + desktopSuffix, true
	case "computer_takeover":
		return "这件需要你到桌面上操作一步" + desktopSuffix, true
	}
	return "", false
}

// routerWordFinding turns a watcher fact into the router's own line. A bot
// with no computer gets the same facts worded off a surface it never had.
func routerWordFinding(f watchFinding, noDesktop bool) string {
	switch f.Reason {
	case "stalled":
		// The watcher only sees that the run's status has not changed; it
		// does not stop the run, so it must not say it stopped.
		return "这件还在进行，但已经有一阵没看到新的进展。我没有停下它；如果确实卡住，会停下并告诉你卡在哪、还剩什么。"
	case "no_receipt":
		// The run ended with nothing delivered. That is not a success,
		// whether or not this bot has a computer.
		return "这件没做完：结束时没有交回可核对的结果，我没有把它算作完成。"
	case "attention":
		detail := strings.TrimSpace(f.Detail)
		// A machine attention class (payment_confirm, login_wall, …) is a
		// contract for the GUI's desktop panel, never words for the person.
		// Translate it here — the watcher carries it verbatim, and the raw
		// code leaking into the feed read as nonsense ("求助 payment_confirm",
		// 2026-12-03).
		if human, machine := attentionDetailHuman(detail, noDesktop); machine {
			return human
		}
		if noDesktop {
			return firstNonEmptyString(detail, "这件需要你看一眼。")
		}
		return firstNonEmptyString(detail, "这件需要你看一眼，我在桌面等你。")
	case "failed":
		if why := desktopbot.FailReceiptWhy(f.Detail); why != "" {
			if noDesktop {
				return "这件我没做成：" + why + "。你说一声我再试一次。"
			}
			return "这件我没做成：" + why + "。我停在当前页面，没有重复提交任何东西。你说一声我再试一次。"
		}
		if noDesktop {
			return "这件我没做成，中途出了问题。你说一声我再试一次。"
		}
		return "这件我没做成，中途出了问题，我停在当前页面，没有重复提交任何东西。你说一声我再试一次。"
	}
	return ""
}

// routerFallbackFeed: Say is off or failed; the router still leaves one
// line in the feed via the primary's mailbox (not a second person notice).
func (s *Service) routerFallbackFeed(f watchFinding, text, key string) {
	primary := s.primaryBotOf(f.TenantID, f.UserID)
	if primary == "" || primary == f.BotID {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, f.TenantID, f.UserID)
	if err != nil {
		return
	}
	_, _, _ = s.reportLocked(&rec, f.UserID, f.BotID, BotCrossNote{Target: primary, Topic: "question", Text: text, Key: key})
	_ = s.save(ctx, f.TenantID, rec)
}

// routerAlreadyTold reads the persisted cross notes (Say and the fallback
// both store the key), so a restart never re-notifies the same run+reason.
func (s *Service) routerAlreadyTold(f watchFinding, key string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, f.TenantID, f.UserID)
	if err != nil {
		return false
	}
	return keyedNote(rec.CrossNotes, f.UserID, f.BotID, key) != nil
}
