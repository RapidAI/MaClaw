package botmgmt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// desktopResultFetchWait is how long a finished run's result may wait for
// the GUI before Hub tells the person itself. Tests shorten it.
var desktopResultFetchWait = 2 * time.Minute

// sayUnfetchedResultLater: a run finished but no client took its result
// (the GUI was closed, or lost the wait), so the person would see the
// acknowledgement and then nothing (papers 2026-11-11, Bot 3). After
// desktopResultFetchWait, a result nobody acked is said to the person in
// the bot's own conversation. The say key is the run, so it is said once,
// however often this runs.
func (s *Service) sayUnfetchedResultLater(tenantID, userID, botID, runID string, reply Reply) {
	if s == nil || strings.TrimSpace(runID) == "" || strings.TrimSpace(botID) == "" {
		return
	}
	text := strings.TrimSpace(reply.SendToUser)
	note, hasFiles := unfetchedAttachmentNote(reply)
	if text == "" {
		// Nothing to say to the person, but if an admit entry is still sitting
		// unfetched (e.g. a server-started mailbox wake or a run that ended
		// without a result), settle it after the normal fetch window so it
		// does not stay leaked in tasks_json forever.
		if !hasFiles && s.desktopResultUnfetched(tenantID, userID, botID, runID) {
			wait := desktopResultFetchWait
			go func() {
				timer := time.NewTimer(wait)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-s.done():
					return
				}
				if !s.desktopResultUnfetched(tenantID, userID, botID, runID) {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = s.AckDesktopTask(ctx, tenantID, userID, botID, runID)
			}()
		}
		return // nothing for the person: a quiet finish stays quiet
	}
	// Belt-and-suspenders for the readmit path (no xdel- client key): a run
	// that belongs to a delegate is the router's business, not this bot's
	// human chat. Settle the admit quietly instead of arming the 2-minute say.
	if s.desktopRunBelongsToDelegate(tenantID, userID, botID, runID) {
		traceBot(botID, "result_skip", nil, "run", runID, "reason", "delegated")
		_ = s.AckDesktopTask(context.Background(), tenantID, userID, botID, runID)
		return
	}
	// A say carries text only. The result's pictures and files stay with
	// the run (papers 11-11 22:12: Bot 2's reply said 「两个文件都附在这条消息里」
	// but the said copy had no snake.html / screenshots, and the ack then
	// dropped them for good). The said text names what was not shown, and a
	// result with attachments is not acked, so the GUI's pending pull still
	// brings the files when it next runs.
	wait := desktopResultFetchWait
	// Arming the timer is part of the chain's evidence: post_end plus this
	// line, then exactly one of result_skip (fetched / already_in_transcript)
	// or result_said must follow about `wait` later. A missing outcome line
	// means the process died or the goroutine never ran — not a quiet finish.
	traceBot(botID, "result_watch", nil, "run", runID, "wait_ms", traceMS(wait))
	go func() {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-s.done():
			return
		}
		if !s.desktopResultUnfetched(tenantID, userID, botID, runID) {
			// The healthy path is worth one line too: an ack that arrives in
			// time is the proof the delivery chain works, and its absence
			// from the log next to a visible reply is how a broken ack chain
			// is recognised.
			traceBot(botID, "result_skip", nil, "run", runID, "reason", "fetched")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// The ack is only the transport receipt; the transcript row is what
		// the person actually sees. A client that already wrote this run's
		// result into the synced journal has shown it — whatever happened to
		// its ack afterwards (a lost event, a quota-failed cache, a closing
		// window) — so saying it here would repeat a bubble already on
		// screen (papers 2026-12-03: every bot's 进展 line appeared twice).
		// The visible row is the stronger delivery proof; settle the admit
		// instead of speaking.
		if s.desktopResultInJournal(ctx, tenantID, userID, botID, runID) {
			traceBot(botID, "result_skip", nil, "run", runID, "reason", "already_in_transcript")
			_ = s.AckDesktopTask(ctx, tenantID, userID, botID, runID)
			return
		}
		// The said note carries the files itself (as a server-started turn's
		// say does), so the person sees them now; only when they cannot all
		// be stored does the note name them and the result stay unacked.
		files, stored := s.storeReplyFiles(tenantID, reply)
		said := text
		if hasFiles && !stored {
			files = nil
			said += "\n\n" + note
		}
		_, err := s.sayWith(ctx, tenantID, userID, botID, "", said, "run-result:"+runID, files, "outcome")
		traceBot(botID, "result_said", err, "run", runID, "reason", "not_fetched", "files", fmt.Sprintf("%d", len(files)))
		if (err == nil && (!hasFiles || stored)) || errors.Is(err, ErrWorkerSay) {
			// Said once (or refused because this bot is currently an active
			// worker reporting to its router): settle the admit so a GUI that
			// opens later does not show it again and tasks_json does not leak.
			_ = s.AckDesktopTask(ctx, tenantID, userID, botID, runID)
		}
	}()
}

// desktopRunBelongsToDelegate reports that this run was started for a
// delegate note. Those runs report to the router; they must not be said
// into the worker's human conversation.
func (s *Service) desktopRunBelongsToDelegate(tenantID, userID, botID, runID string) bool {
	if s == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return false
	}
	return delegateForRun(rec.CrossNotes, userID, botID, runID) != ""
}

// desktopResultUnfetched: the run's admit is still here and not acked.
// AckDesktopTask removes the admit, so an acked result is never said again.
func (s *Service) desktopResultUnfetched(tenantID, userID, botID, runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.done && !state.delivered
}

// desktopResultInJournal reports whether the person's synced conversation
// journal already has a message carrying this run id: some client wrote the
// result into the visible transcript. The journal is authoritative for what
// the person can see — it survives a closed GUI and syncs to every client —
// while the ack is only the transport's receipt and is exactly the piece a
// crash, a lost frontend event or a quota-failed cache write drops.
func (s *Service) desktopResultInJournal(ctx context.Context, tenantID, userID, botID, runID string) bool {
	if s == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	h := s.conv()
	h.mu.Lock()
	defer h.mu.Unlock()
	lg, err := s.convLogLocked(ctx, h, tenantID, userID)
	if err != nil {
		return false
	}
	for _, e := range lg.entries {
		if e.BotID != botID || e.Kind != convKindMessage {
			continue
		}
		if convEntryCarriesRun(e.Data, runID) {
			return true
		}
	}
	return false
}

// convEntryCarriesRun reads the run id a client stamped on a transcript row.
// The GUI writes runId; run_id is accepted so another client spelling the
// same fact in snake case is recognised too.
func convEntryCarriesRun(data json.RawMessage, runID string) bool {
	if len(data) == 0 {
		return false
	}
	var row struct {
		RunID      string `json:"runId"`
		RunIDSnake string `json:"run_id"`
	}
	if err := json.Unmarshal(data, &row); err != nil {
		return false
	}
	return row.RunID == runID || row.RunIDSnake == runID
}

// unfetchedAttachmentNote names the result's pictures and files that a said
// copy cannot show.
func unfetchedAttachmentNote(reply Reply) (string, bool) {
	var names []string
	for _, f := range reply.Files {
		if n := strings.TrimSpace(f.Name); n != "" {
			names = append(names, n)
		} else {
			names = append(names, "文件")
		}
	}
	if len(reply.Images) > 0 {
		names = append(names, fmt.Sprintf("%d 张图片", len(reply.Images)))
	}
	if len(names) == 0 {
		return "", false
	}
	return "（这条结果带有附件：" + strings.Join(names, "、") + "。这里只能显示文字；附件会在这个 MBot 的对话重新取回结果时出现。）", true
}

// storeReplyFiles keeps a result's files and pictures as mail files for the
// said note: at most three, files first. stored is false when any of them
// could not be kept, so the caller falls back to naming them.
func (s *Service) storeReplyFiles(tenantID string, reply Reply) ([]BotMailFile, bool) {
	type item struct{ name, mime, data string }
	var items []item
	for _, f := range reply.Files {
		items = append(items, item{firstNonEmptyStr(strings.TrimSpace(f.Name), "文件"), f.MIME, f.Data})
	}
	for i, im := range reply.Images {
		ext := ".png"
		if strings.Contains(im.MIME, "jpeg") || strings.Contains(im.MIME, "jpg") {
			ext = ".jpg"
		}
		items = append(items, item{fmt.Sprintf("截图%d%s", i+1, ext), im.MIME, im.Data})
	}
	if len(items) == 0 {
		return nil, true
	}
	if len(items) > 3 {
		return nil, false
	}
	out := make([]BotMailFile, 0, len(items))
	for _, it := range items {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(it.data))
		if err != nil {
			return nil, false
		}
		f, err := s.StoreBotMailFile(tenantID, it.name, it.mime, raw)
		if err != nil {
			return nil, false
		}
		out = append(out, f)
	}
	return out, true
}

func firstNonEmptyStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
