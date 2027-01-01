package botmgmt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

const desktopCrossNoteCap = 50

// BotListItem is one bot on GET /api/v1/bots. Primary and the resolved LLM
// provider are computed for the response. They are not fields of Bot, so save
// cannot write them back onto the row.
type BotListItem struct {
	Bot
	Primary             bool   `json:"primary,omitempty"`
	LLMProvider         string `json:"llm_provider,omitempty"`
	LLMProviderOfficial bool   `json:"llm_provider_official,omitempty"`
}

// BotCrossNote is one message between bots of the same account. It is not a run.
// cleanCrossArtifacts bounds sender-side path metadata carried by a note.
func cleanCrossArtifacts(in []string) []string {
	out := make([]string, 0, len(in))
	for _, a := range in {
		if a = strings.TrimSpace(a); a != "" && len(out) < 10 {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type BotCrossNote struct {
	ID     string `json:"id"`
	Owner  string `json:"owner"`
	From   string `json:"from"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
	// MessageKind is why this say exists: process, needs_user, or outcome.
	// Empty is an older say and stays a normal chat bubble. process is a
	// collapsed row. The value is one of those three constants; it is not
	// read out of the message text.
	MessageKind string `json:"message_kind,omitempty"`
	Text        string `json:"text"`
	Order       string `json:"order,omitempty"`
	// CollabID names the 友好用户 collaboration this note belongs to. A guest
	// bot shared for collaboration may only receive and send notes carrying
	// the collaboration it was shared under; see collab.go.
	CollabID string `json:"collab_id,omitempty"`
	// ClientID is the sending client's message id for a collaboration message
	// composed in the MBot web UI. It lets the thread echo carry the same id
	// the UI already painted, so a poll merges the bubble instead of duplicating
	// it; an empty value is a note without a client echo.
	ClientID string `json:"client_id,omitempty"`
	// CollabSeq is this note's position in its collaboration thread. It is
	// allocated from a monotonic per-thread counter (record.CollabSeqs), so
	// trimming older notes from the mailbox never renumbers the thread and
	// makes an incremental reader's after cursor skip new messages.
	CollabSeq int `json:"collab_seq,omitempty"`
	// FromUser and FromName remember which person (and how they are labelled)
	// sent a cross-person collaboration note, so the receiver's mailbox can
	// show "原bot名#对方id" without a second lookup.
	FromUser  string `json:"from_user,omitempty"`
	FromName  string `json:"from_name,omitempty"`
	CreatedAt string `json:"created_at"`
	// StartedAt is the single claim that a client may admit this note.
	// Empty means no client has started it. RunID is filled after 202.
	StartedAt string `json:"started_at,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	// ReplyTo is the delegate note a result answers. One delegate is answered once.
	ReplyTo string `json:"reply_to,omitempty"`
	// NoteID is the request alias for ReplyTo. It is not stored on the note.
	NoteID string `json:"note_id,omitempty"`
	// Topic is a report's reason: done, blocked, progress, question,
	// artifact, info or reply. Artifacts are desktop paths or artifact ids.
	Topic     string   `json:"topic,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
	// Duplicate is set on a response when an identical report was already
	// stored inside the dedupe window; it is not stored.
	Duplicate bool `json:"duplicate,omitempty"`
	// AckedAt is set once the receiving bot (its GUI, or its MaClawSrv run)
	// has taken the message from its Hub mailbox. Unacked messages are
	// replayed on every inbox read, so a closed GUI loses nothing.
	AckedAt string `json:"acked_at,omitempty"`
	// Key is the sender's idempotency key: a second note from the same bot
	// with the same key is answered with the stored one (retries, restarts).
	Key string `json:"key,omitempty"`
	// WokenAt is when Hub started a server-side turn of the target bot for
	// this message (bot_dispatch.go), so one message wakes it once.
	WokenAt string `json:"woken_at,omitempty"`
	// StartedBy is "hub" when Hub's dispatcher started this delegate, and
	// HeldAt is set when Hub left it for the person to confirm.
	StartedBy string `json:"started_by,omitempty"`
	HeldAt    string `json:"held_at,omitempty"`
	// ApprovedAt is set when the person explicitly allowed a held delegate
	// (the GUI's 允许 button); a held note may be claimed only after it.
	// RejectedAt is the person's 拒绝: the delegate never runs, and Hub
	// tells the sender once.
	ApprovedAt string `json:"approved_at,omitempty"`
	RejectedAt string `json:"rejected_at,omitempty"`
	// Files are bytes a bot shared with this message mid-run (bot_mail_files.go);
	// the receiver fetches them right away instead of waiting for the run end.
	Files []BotMailFile `json:"files,omitempty"`
	// WakeRunID is the server-side turn Hub started to hand this message to
	// its target bot (bot_dispatch.go), so the GUI can show that run.
	WakeRunID string `json:"wake_run_id,omitempty"`
	// ShownAt is when the person's GUI displayed this message. It is apart
	// from AckedAt (the bot's agent took it): a server-side wake acks a
	// message, but the GUI still shows it when it opens (bot_feed.go).
	ShownAt string `json:"shown_at,omitempty"`
	// Confirm is the server's decision for a delegate: "install", "confirm",
	// or "none". The GUI renders it. Empty means an older Hub left the
	// choice to the client.
	Confirm string `json:"confirm,omitempty"`
	// Assignment protocol (assignments.go; MACLAW_ASSIGNMENTS=off ignores it).
	// State is a report's structured state; ExpectsReply marks a question
	// that ends the sender's turn; AnswerTo is the question a message answers.
	State        string `json:"state,omitempty"`
	ExpectsReply bool   `json:"expects_reply,omitempty"`
	AnswerTo     string `json:"answer_to,omitempty"`
	// Causation: RootID is the first note of the chain, ParentID the note
	// this one follows from, Hop how many bot messages deep it is.
	RootID   string `json:"root_id,omitempty"`
	ParentID string `json:"parent_id,omitempty"`
	Hop      int    `json:"hop,omitempty"`
	// Review is the main bot's verdict on a result: accepted or returned.
	Review     string `json:"review,omitempty"`
	ReviewNote string `json:"review_note,omitempty"`
	// Reviewer is the peer bot that must check this delegate's result
	// before the main bot reports it (S4 peer review).
	Reviewer string `json:"reviewer,omitempty"`
	// AnsweredBy is set only on a room say's response: the bots that had
	// already spoken since the person last wrote. Never stored.
	AnsweredBy []string `json:"answered_by,omitempty"`
	// Capability-matched delegation metadata (collab_match.go).
	Requirements      *CollabRequirements `json:"requirements,omitempty"`
	ParentRunID       string              `json:"parent_run_id,omitempty"`
	TargetName        string              `json:"target_name,omitempty"`
	MatchLevel        string              `json:"match_level,omitempty"`
	Substitution      string              `json:"substitution,omitempty"`
	MatchAlternatives []MatchedCandidate  `json:"match_alternatives,omitempty"`
}

// keyedNote is the stored note this sender already filed under key.
func keyedNote(notes []BotCrossNote, userID, from, key string) *BotCrossNote {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	for i := range notes {
		if notes[i].Owner == userID && notes[i].From == from && notes[i].Key == key {
			return &notes[i]
		}
	}
	return nil
}

// ListBotsForUser returns this user's bots. Exactly one of them is primary
// when the user has any bot: the stored id when it still exists, otherwise
// the earliest parseable CreatedAt, then bot id ascending.
func (s *Service) ListBotsForUser(ctx context.Context, tenantID, userID string) ([]BotListItem, error) {
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	bots := botsOwnedBy(rec.Bots, userID)
	primary := primaryBotID(rec, userID)
	providerName, providerOfficial := resolvedBotLLMProvider(rec, userID)
	out := make([]BotListItem, 0, len(bots))
	for _, bot := range bots {
		out = append(out, BotListItem{
			Bot:                 withDesktopModeView(bot),
			Primary:             primary != "" && bot.ID == primary,
			LLMProvider:         providerName,
			LLMProviderOfficial: providerOfficial,
		})
	}
	return out, nil
}

// SetPrimaryBot stores this bot as the account's only primary. The previous
// id is replaced in the same write. Creating a bot does not call this.
func (s *Service) SetPrimaryBot(ctx context.Context, tenantID, userID, botID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if !botOwned(rec.Bots, userID, botID) {
		s.mu.Unlock()
		return ErrNotFound
	}
	if rec.PrimaryBot == nil {
		rec.PrimaryBot = map[string]string{}
	}
	rec.PrimaryBot[userID] = botID
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	// Every instance carries a roster that marks the primary bot. Push it
	// before the person talks to the account through IM, so the channel
	// answers with the bot that is primary now.
	s.refreshBotTeamMetadataNow(tenantID, userID)
	return nil
}

func botsOwnedBy(bots []Bot, userID string) []Bot {
	userID = strings.TrimSpace(userID)
	out := make([]Bot, 0)
	for _, bot := range bots {
		if strings.TrimSpace(bot.OwnerUserID) == userID {
			out = append(out, bot)
		}
	}
	return out
}

func botOwned(bots []Bot, userID, botID string) bool {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false
	}
	for _, bot := range botsOwnedBy(bots, userID) {
		if bot.ID == botID {
			return true
		}
	}
	return false
}

func primaryBotID(rec record, userID string) string {
	userID = strings.TrimSpace(userID)
	owned := botsOwnedBy(rec.Bots, userID)
	if len(owned) == 0 {
		return ""
	}
	if rec.PrimaryBot != nil {
		marked := strings.TrimSpace(rec.PrimaryBot[userID])
		if marked != "" && botOwned(owned, userID, marked) {
			return marked
		}
	}
	return earliestBotID(owned)
}

func earliestBotID(bots []Bot) string {
	if len(bots) == 0 {
		return ""
	}
	best := 0
	for i := 1; i < len(bots); i++ {
		if botCreatedBefore(bots[i], bots[best]) {
			best = i
		}
	}
	return bots[best].ID
}

func botCreatedBefore(a, b Bot) bool {
	ta, aErr := time.Parse(time.RFC3339, strings.TrimSpace(a.CreatedAt))
	tb, bErr := time.Parse(time.RFC3339, strings.TrimSpace(b.CreatedAt))
	aOK, bOK := aErr == nil, bErr == nil
	if aOK != bOK {
		return aOK
	}
	if aOK && !ta.Equal(tb) {
		return ta.Before(tb)
	}
	return a.ID < b.ID
}

// PostBotCrossTalk appends one note. notify and delegate require the caller
// to be the primary bot and do not admit a run. result is accepted from the
// delegate note's stored sender, including after that bot is no longer primary
// or has been deleted.
func (s *Service) PostBotCrossTalk(ctx context.Context, tenantID, userID, fromBotID string, in BotCrossNote) (BotCrossNote, error) {
	if s == nil {
		return BotCrossNote{}, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	fromBotID = strings.TrimSpace(fromBotID)
	kind := strings.TrimSpace(in.Kind)
	s.mu.Lock()
	held := true
	defer func() {
		if held {
			s.mu.Unlock()
		}
	}()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return BotCrossNote{}, err
	}
	rec.CrossNotes = pruneCrossNotes(rec.CrossNotes, s.now())
	switch kind {
	case "notify", "delegate":
		// Friendly-user collaboration notes (a shared guest bot answering inside
		// its collaboration, or an inviter's bot messaging a shared guest bot)
		// are built here under the collaboration boundary; anything outside it
		// is refused before a note exists.
		if note, changed, wake, handled, herr := collabCrossTalkLocked(&rec, s.now(), userID, fromBotID, in, kind, false, true); handled {
			if herr != nil {
				return BotCrossNote{}, herr
			}
			if !changed {
				if strings.TrimSpace(in.Key) != "" {
					note.Duplicate = true
				}
				held = false
				s.mu.Unlock()
				return note, nil
			}
			if err := s.save(ctx, tenantID, rec); err != nil {
				return BotCrossNote{}, err
			}
			held = false
			s.mu.Unlock()
			if wake != "" {
				s.kickDispatch(tenantID, wake)
			}
			return note, nil
		}
		if !botOwned(rec.Bots, userID, fromBotID) {
			return BotCrossNote{}, ErrNotFound
		}
		// Any of the owner's bots may hand work to a teammate or message it;
		// the main bot organizes and reviews but is no longer a relay. The
		// target is validated as a bot of the same owner below, and the
		// assignment hop limit keeps delegation chains from looping.
		target, rerr := resolveParticipantErr(rec, userID, in.Target)
		if rerr != nil {
			return BotCrossNote{}, rerr
		}
		if target != "" && target != fromBotID && localOwned(rec, userID, target) {
			// A local (GUI-hosted) bot: Hub cannot start its run, so the
			// order goes to its mailbox and its GUI wakes it.
			topic := "info"
			if kind == "delegate" {
				topic = "task"
			}
			note, changed, err := s.reportLocked(&rec, userID, fromBotID, BotCrossNote{Target: target, Topic: topic, Text: firstNonEmptyString(strings.TrimSpace(in.Order), strings.TrimSpace(in.Text)), Key: in.Key, Artifacts: in.Artifacts, Files: in.Files})
			if err != nil || !changed {
				return note, err
			}
			if err := s.save(ctx, tenantID, rec); err != nil {
				return BotCrossNote{}, err
			}
			held = false
			s.mu.Unlock()
			note = s.afterMailFileDeliver(tenantID, userID, note)
			return note, nil
		}
		if target == "" || target == fromBotID || !botOwned(rec.Bots, userID, target) {
			return BotCrossNote{}, ErrNoSuchBot
		}
		if prior := keyedNote(rec.CrossNotes, userID, fromBotID, in.Key); prior != nil {
			out := *prior
			out.Duplicate = true
			return out, nil
		}
		if kind == "delegate" && delegateCreatesCycle(rec.CrossNotes, userID, fromBotID, target, s.now()) {
			return BotCrossNote{}, ErrDelegateCycle
		}
		parentID := strings.TrimSpace(in.ParentID)
		replyTo := strings.TrimSpace(in.ReplyTo)
		if kind == "delegate" && parentID == "" && replyTo == "" {
			if active := openWorkerAssignment(rec.CrossNotes, userID, fromBotID, s.now()); active != nil {
				parentID = active.ID
			}
		}
		note := BotCrossNote{
			Key:       strings.TrimSpace(in.Key),
			ID:        newCrossNoteID(),
			Owner:     userID,
			From:      fromBotID,
			Target:    target,
			Kind:      kind,
			Text:      strings.TrimSpace(in.Text),
			Order:     strings.TrimSpace(in.Order),
			Artifacts: cleanCrossArtifacts(in.Artifacts),
			Files:     cleanMailFiles(in.Files),
			CreatedAt: s.now().UTC().Format(time.RFC3339),
		}
		proto, err := assignmentProtocol(rec.CrossNotes, BotCrossNote{ParentID: parentID, ReplyTo: replyTo})
		if err != nil {
			return BotCrossNote{}, err
		}
		proto.apply(&note)
		if kind == "delegate" {
			if botFullControl(rec, userID, target) {
				note.Confirm = "none"
			} else {
				note.Confirm = noteConfirm(firstNonEmptyString(note.Order, note.Text))
			}
			note.Reviewer = assignmentReviewer(rec, userID, fromBotID, target, firstNonEmptyString(note.Order, note.Text), in.Reviewer)
		}
		rec.CrossNotes = append(rec.CrossNotes, note)
		rec.CrossNotes = capCrossNotes(rec.CrossNotes, rec, userID)
		if err := s.save(ctx, tenantID, rec); err != nil {
			return BotCrossNote{}, err
		}
		held = false
		s.mu.Unlock()
		// Copy PreferStore attachments before admit/wake so a busy retry
		// (and the worker brief) already sees ~/素材 paths.
		note = s.afterMailFileDeliver(tenantID, userID, note)
		if kind == "delegate" {
			s.kickDispatch(tenantID, userID)
		}
		return note, nil
	case "result":
		parentID := strings.TrimSpace(in.ReplyTo)
		if parentID == "" {
			parentID = strings.TrimSpace(in.NoteID)
		}
		if parentID == "" {
			parentID = strings.TrimSpace(in.ID)
		}
		parent := findCrossNote(rec.CrossNotes, parentID)
		if parent == nil || parent.Kind != "delegate" || parent.Owner != userID || parent.Target != fromBotID {
			return BotCrossNote{}, ErrNotFound
		}
		if existing := resultFor(rec.CrossNotes, parent.ID); existing != nil {
			return *existing, nil
		}
		note := BotCrossNote{
			ID:        newCrossNoteID(),
			Owner:     userID,
			From:      parent.From,
			Target:    parent.Target,
			Kind:      "result",
			Text:      strings.TrimSpace(in.Text),
			CreatedAt: s.now().UTC().Format(time.RFC3339),
			ReplyTo:   parent.ID,
		}
		rec.CrossNotes = append(rec.CrossNotes, note)
		rec.CrossNotes = capCrossNotes(rec.CrossNotes, rec, userID)
		if err := s.save(ctx, tenantID, rec); err != nil {
			return BotCrossNote{}, err
		}
		return note, nil
	case "report":
		if note, changed, wake, handled, herr := collabCrossTalkLocked(&rec, s.now(), userID, fromBotID, in, "report", true, false); handled {
			if herr != nil {
				return BotCrossNote{}, herr
			}
			if !changed {
				if strings.TrimSpace(in.Key) != "" {
					note.Duplicate = true
				}
				held = false
				s.mu.Unlock()
				return note, nil
			}
			if err := s.save(ctx, tenantID, rec); err != nil {
				return BotCrossNote{}, err
			}
			held = false
			s.mu.Unlock()
			if wake != "" {
				s.kickDispatch(tenantID, wake)
			}
			return note, nil
		}
		note, changed, err := s.reportLocked(&rec, userID, fromBotID, in)
		if err != nil || !changed {
			return note, err
		}
		if err := s.save(ctx, tenantID, rec); err != nil {
			return BotCrossNote{}, err
		}
		held = false
		s.mu.Unlock()
		note = s.afterMailFileDeliver(tenantID, userID, note)
		s.kickDispatch(tenantID, userID)
		return note, nil
	default:
		return BotCrossNote{}, ErrInvalidInput
	}
}

// afterMailFileDeliver copies PreferStore attachments onto the receiver and
// refreshes Artifacts/Order/Text from the store so the HTTP response matches
// what kickDispatch and GUI claim will see (rememberReportLocalArtifacts
// rewrites the brief for delegates).
func (s *Service) afterMailFileDeliver(tenantID, userID string, note BotCrossNote) BotCrossNote {
	if len(note.Files) == 0 {
		return note
	}
	local := s.deliverReportMailFiles(tenantID, userID, note)
	if len(local) == 0 {
		return note
	}
	note.Artifacts = local
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return note
	}
	stored := findCrossNote(rec.CrossNotes, note.ID)
	if stored == nil {
		return note
	}
	// Only adopt store Artifacts/Order when remember already landed the
	// rewrite. Blindly copying store over `local` undoes a successful put
	// when remember lagged or deliver short-circuited on an in-memory local
	// note while the durable row still named sender paths.
	if noteLocalMaterialFiles(*stored) != nil {
		note.Artifacts = append([]string(nil), stored.Artifacts...)
		note.Order = stored.Order
		note.Text = stored.Text
	}
	return note
}

// Report limits: one bot may send at most reportPerHour reports, and an
// identical report (same from, target, topic, text) inside reportDedupe is
// answered with the stored one instead of a second note.
const (
	reportPerHour = 15
	reportDedupe  = 10 * time.Minute
	reportTextMax = 2000
)

// "task" is a work order for a local bot (Hub cannot start a run for it).
var reportTopics = map[string]bool{"task": true, "done": true, "blocked": true, "progress": true, "question": true, "artifact": true, "info": true, "reply": true, "rejected": true}

// reportLocked appends a bot-originated report. Any bot of the account may
// report to the primary or to a peer. A report that belongs to a delegate
// defaults to that delegate's sender — the worker reports to the bot that
// routed the work, while the main bot organizes/reviews instead of relaying.
// It is a message, not control: it never admits a run.
func (s *Service) reportLocked(rec *record, userID, fromBotID string, in BotCrossNote) (BotCrossNote, bool, error) {
	return s.reportLockedRouting(rec, userID, fromBotID, in, false)
}

// reportLockedPreservingTarget is for Hub-generated control mail whose target
// is deliberate (notably peer review); worker-assignment routing must not
// rewrite it as a legacy report-to-main.
func (s *Service) reportLockedPreservingTarget(rec *record, userID, fromBotID string, in BotCrossNote) (BotCrossNote, bool, error) {
	return s.reportLockedRouting(rec, userID, fromBotID, in, true)
}

func (s *Service) reportLockedRouting(rec *record, userID, fromBotID string, in BotCrossNote, preserveTarget bool) (BotCrossNote, bool, error) {
	if !participantOwned(*rec, userID, fromBotID) {
		return BotCrossNote{}, false, ErrNotFound
	}
	topic := strings.ToLower(strings.TrimSpace(in.Topic))
	if !reportTopics[topic] {
		if stateTopic, ok := reportStates[strings.ToLower(strings.TrimSpace(in.State))]; assignmentsEnabled() && ok {
			topic = stateTopic
		} else {
			topic = "info"
		}
	}
	if topic != "reply" && topic != "info" && strings.TrimSpace(in.ReplyTo) == "" && strings.TrimSpace(in.ParentID) == "" && strings.TrimSpace(in.AnswerTo) == "" {
		// A teammate that reports during a delegated run but forgets
		// reply_to still reports on that assignment; otherwise its question
		// never reaches the assignment and the run-end "done" closes it.
		in.ReplyTo = delegateForRun(rec.CrossNotes, userID, fromBotID, in.RunID)
	}
	target := strings.TrimSpace(in.Target)
	switch strings.ToLower(target) {
	case "", "main", "primary":
		// "main" is the legacy/default spelling. Start from the primary, then
		// let the assignment router below claim reports that belong to a peer
		// delegate.
		target = primaryBotID(*rec, userID)
	default:
		id, rerr := resolveParticipantErr(*rec, userID, target)
		if rerr != nil {
			return BotCrossNote{}, false, rerr
		}
		target = id
	}
	// A worker that belongs to a peer delegate reports to the bot that sent
	// that delegate, even when older client-side wording made it spell the
	// primary explicitly ("main", "primary", or the primary bot's own name).
	// Explicit peer targets are still respected, and Hub control mail can opt
	// out through preserveTarget.
	if router := assignmentReportRouter(*rec, userID, fromBotID, in); router != "" && !preserveTarget && target == primaryBotID(*rec, userID) {
		target = router
	}
	if target == "" || target == fromBotID || !participantOwned(*rec, userID, target) {
		return BotCrossNote{}, false, ErrNoSuchBot
	}
	text := strings.TrimSpace(in.Text)
	if r := []rune(text); len(r) > reportTextMax {
		text = string(r[:reportTextMax])
	}
	artifacts := make([]string, 0, len(in.Artifacts))
	for _, a := range in.Artifacts {
		if a = strings.TrimSpace(a); a != "" && len(artifacts) < 10 {
			artifacts = append(artifacts, a)
		}
	}
	if text == "" && len(artifacts) == 0 {
		return BotCrossNote{}, false, ErrInvalidInput
	}
	if prior := keyedNote(rec.CrossNotes, userID, fromBotID, in.Key); prior != nil {
		out := *prior
		out.Duplicate = true
		return out, false, nil
	}
	proto, err := assignmentProtocol(rec.CrossNotes, in)
	if err != nil {
		return BotCrossNote{}, false, err
	}
	now := s.now()
	recent := 0
	inFiles := cleanMailFiles(in.Files)
	inFileFP := mailFilesFingerprint(inFiles)
	for i := len(rec.CrossNotes) - 1; i >= 0; i-- {
		n := rec.CrossNotes[i]
		if n.Kind != "report" || n.Owner != userID || n.From != fromBotID {
			continue
		}
		stamp, err := time.Parse(time.RFC3339, n.CreatedAt)
		if err != nil {
			continue
		}
		age := now.Sub(stamp)
		// Artifacts may already be ~/素材 paths after deliverReportMailFiles;
		// a keyless retry still names the sender paths, so also match Files.
		sameArts := strings.Join(n.Artifacts, ",") == strings.Join(artifacts, ",")
		sameFiles := inFileFP != "" && inFileFP == mailFilesFingerprint(n.Files)
		if age <= reportDedupe && n.Target == target && n.Topic == topic && n.Text == text && (sameArts || sameFiles) {
			n.Duplicate = true
			return n, false, nil
		}
		if age <= time.Hour {
			recent++
		}
	}
	if recent >= reportPerHour {
		return BotCrossNote{}, false, ErrRateLimited
	}
	note := BotCrossNote{
		ID:        newCrossNoteID(),
		Owner:     userID,
		From:      fromBotID,
		Target:    target,
		Kind:      "report",
		Key:       strings.TrimSpace(in.Key),
		Topic:     topic,
		Text:      text,
		Artifacts: artifacts,
		Files:     inFiles,
		RunID:     strings.TrimSpace(in.RunID),
		ReplyTo:   strings.TrimSpace(in.ReplyTo),
		CreatedAt: now.UTC().Format(time.RFC3339),
	}
	proto.apply(&note)
	rec.CrossNotes = append(rec.CrossNotes, note)
	rec.CrossNotes = capReportNotes(rec.CrossNotes, userID)
	rec.CrossNotes = capCrossNotes(rec.CrossNotes, *rec, userID)
	s.requestPeerReviewLocked(rec, userID, note)
	return note, true, nil
}

// mailFilesFingerprint identifies Hub-stored attachments by ref or sha so a
// report retry still dedupes after Artifacts were rewritten to ~/素材 paths.
func mailFilesFingerprint(files []BotMailFile) string {
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range files {
		name := mailFileName(f.Name)
		if ref := strings.TrimSpace(f.Ref); ref != "" {
			fmt.Fprintf(&b, "ref:%s/%s;", ref, name)
			continue
		}
		if sha := strings.TrimSpace(f.SHA); len(sha) == 64 {
			fmt.Fprintf(&b, "sha:%s/%s;", sha, name)
		}
	}
	return b.String()
}

// assignmentReportRouter names the bot that owns the delegate this report
// belongs to. It is empty for ordinary account-level mail or when that owner
// no longer exists; the caller then falls back to the primary bot.
func assignmentReportRouter(rec record, userID, fromBotID string, in BotCrossNote) string {
	d := owningDelegate(rec.CrossNotes, in)
	if d == nil || d.Target != fromBotID {
		return ""
	}
	router := strings.TrimSpace(d.From)
	if router == "" || router == fromBotID || !participantOwned(rec, userID, router) {
		return ""
	}
	return router
}

// PostBotReportFromInstance is the MaClawSrv side of a report: a desktop
// run (identified by its instance) tells the account's main bot, or a peer,
// that it finished, is blocked, has a question or has a file.
func (s *Service) PostBotReportFromInstance(ctx context.Context, tenantID, userID, instanceID string, in BotCrossNote) (BotCrossNote, error) {
	if s == nil {
		return BotCrossNote{}, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	instanceID = strings.TrimSpace(instanceID)
	if userID == "" || instanceID == "" {
		return BotCrossNote{}, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, err
	}
	rec.CrossNotes = pruneCrossNotes(rec.CrossNotes, s.now())
	from := ""
	for _, bot := range botsOwnedBy(rec.Bots, userID) {
		if strings.TrimSpace(bot.InstanceID) == instanceID {
			from = bot.ID
			break
		}
	}
	if from == "" {
		s.mu.Unlock()
		return BotCrossNote{}, ErrNotFound
	}
	// Friendly-user collaboration: a shared guest bot answering inside its
	// collaboration (notify_main kind=reply with reply_to) or an inviter's bot
	// messaging a shared guest bot. The rule of record is the collaboration id,
	// not the account boundary, so these notes skip reportLocked.
	if note, changed, wake, handled, herr := collabCrossTalkLocked(&rec, s.now(), userID, from, in, "report", true, false); handled {
		if herr != nil {
			s.mu.Unlock()
			return BotCrossNote{}, herr
		}
		if !changed {
			if strings.TrimSpace(in.Key) != "" {
				note.Duplicate = true
			}
			s.mu.Unlock()
			return note, nil
		}
		if err := s.save(ctx, tenantID, rec); err != nil {
			s.mu.Unlock()
			return BotCrossNote{}, err
		}
		s.mu.Unlock()
		if wake != "" {
			s.kickDispatch(tenantID, wake)
		}
		return note, nil
	}
	// A target given by name resolves to that bot's id (Hub or local bot).
	in.Target = resolveParticipant(rec, userID, in.Target) // reportLocked says why a name fits no bot
	note, changed, err := s.reportLocked(&rec, userID, from, in)
	if err != nil || !changed {
		s.mu.Unlock()
		return note, err
	}
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, err
	}
	s.mu.Unlock()
	// Copy before kickDispatch so the wake/inbox already sees ~/素材 paths
	// (and GUI-owned wakes that skip xwake- still get the bytes).
	note = s.afterMailFileDeliver(tenantID, userID, note)
	s.kickDispatch(tenantID, userID)
	return note, nil
}

// ListBotCrossNotes returns this user's notes that are still inside the
// seven-day window. It does not consume them. The store read and the grant
// walk run without the service lock, like Enabled: this poll path must not
// queue behind another tenant's writes.
func (s *Service) ListBotCrossNotes(ctx context.Context, tenantID, userID string) ([]BotCrossNote, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	notes := pruneCrossNotes(rec.CrossNotes, s.now())
	out := make([]BotCrossNote, 0)
	userID = strings.TrimSpace(userID)
	for _, note := range notes {
		if note.Owner == userID {
			out = append(out, note)
		}
	}
	return out, nil
}

// ClaimBotCrossStart lets one client start a delegate. A second claim while
// the first is still fresh, or after a run id is stored, does not win.
// An empty claim older than 30 seconds can be taken again.
func (s *Service) ClaimBotCrossStart(ctx context.Context, tenantID, userID, botID, noteID string) (BotCrossNote, bool, error) {
	if s == nil {
		return BotCrossNote{}, false, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	noteID = strings.TrimSpace(noteID)
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, false, err
	}
	note := findCrossNote(rec.CrossNotes, noteID)
	if note == nil || note.Owner != userID || note.Kind != "delegate" || note.Target != botID {
		s.mu.Unlock()
		return BotCrossNote{}, false, ErrNotFound
	}
	// A person-gated order is claimable only after the person's explicit
	// approve. The gate is meaningless otherwise: the GUI's auto-continue
	// used to claim held delegates with nobody ever confirming anything
	// (2026-12-05, SciCalc: two held delegates ran anyway while the feed
	// kept asking the person to confirm).
	if note.RejectedAt != "" || (note.HeldAt != "" && note.ApprovedAt == "") {
		out := *note
		s.mu.Unlock()
		return out, false, nil
	}
	now := s.now()
	// Hub's dispatcher started it (bot_dispatch.go): the client only views.
	if strings.TrimSpace(note.RunID) != "" || note.StartedBy == "hub" || crossClaimFresh(note.StartedAt, now) {
		out := *note
		s.mu.Unlock()
		return out, false, nil
	}
	stamp := now.UTC().Format(time.RFC3339)
	note.StartedAt = stamp
	note.RunID = ""
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, false, err
	}
	claimed := *note
	bots := append([]Bot(nil), rec.Bots...)
	s.mu.Unlock()

	// A person-confirmed delegate does not pass through Hub's dispatcher, so
	// this claim is the last point that can still make the receiver's files
	// local. Copy them before the GUI admits the order; otherwise an Android
	// or isolated bot would try to open a path from the sender's desktop.
	// PostBotCrossTalk may already have delivered PreferStore attachments —
	// reuse those ~/素材 Artifacts instead of uploading again.
	if len(claimed.Files) > 0 {
		var target Bot
		for _, bot := range bots {
			if bot.ID == claimed.Target && bot.OwnerUserID == userID {
				target = bot
				break
			}
		}
		if target.ID == "" {
			s.clearBotCrossClaim(tenantID, userID, botID, noteID, stamp)
			return claimed, false, ErrNotFound
		}
		files := noteLocalMaterialFiles(claimed)
		if len(files) == 0 {
			// GUI claim requests carry a short HTTP deadline; PreferStore
			// copies must not inherit it (same budget as deliverReportMailFiles).
			fctx, fcancel := context.WithTimeout(context.WithoutCancel(ctx), mailDeliverBudget(claimed.Files))
			var prepErr error
			files, prepErr = s.prepareDelegateFiles(fctx, tenantID, userID, target, claimed)
			fcancel()
			if prepErr != nil {
				s.clearBotCrossClaim(tenantID, userID, botID, noteID, stamp)
				return claimed, false, fmt.Errorf("delegated files were not copied to the receiver desktop: %w", prepErr)
			}
		}
		body := delegateSharedDesktopCleanup(strings.TrimSpace(firstNonEmptyString(claimed.Order, claimed.Text)))
		rewritten := delegateFilesBrief(body, files, claimed.Artifacts)
		if strings.TrimSpace(claimed.Order) != "" {
			claimed.Order = rewritten
		} else {
			claimed.Text = rewritten
		}
		arts := make([]string, 0, len(files))
		for _, f := range files {
			if p := strings.TrimSpace(f.Path); p != "" {
				arts = append(arts, p)
			}
		}
		if len(arts) > 0 {
			claimed.Artifacts = arts
		}
		// Persist Order/Artifacts even if the claim HTTP ctx already expired
		// during a long PreferStore copy.
		saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		s.mu.Lock()
		if rec, err := s.loadForUser(saveCtx, tenantID, userID); err == nil {
			if stored := findCrossNote(rec.CrossNotes, noteID); stored != nil && stored.Target == botID && stored.StartedAt == stamp && strings.TrimSpace(stored.RunID) == "" {
				if strings.TrimSpace(stored.Order) != "" {
					stored.Order = rewritten
				} else {
					stored.Text = rewritten
				}
				if len(arts) > 0 {
					stored.Artifacts = arts
				}
				_ = s.save(saveCtx, tenantID, rec)
			}
		}
		s.mu.Unlock()
		saveCancel()
	}
	return claimed, true, nil
}

// decideBotCrossNote is the person's explicit answer to a held delegate.
// approve lets it run — Hub's dispatcher picks it up itself, so the work
// does not depend on the confirming GUI staying open; reject shelves it for
// good and tells the sender once. Both are no-ops on a note that is not
// actually waiting for the person.
func (s *Service) decideBotCrossNote(ctx context.Context, tenantID, userID, botID, noteID string, approve bool) (BotCrossNote, error) {
	if s == nil {
		return BotCrossNote{}, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	noteID = strings.TrimSpace(noteID)
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, err
	}
	note := findCrossNote(rec.CrossNotes, noteID)
	if note == nil || note.Owner != userID || note.Kind != "delegate" || note.Target != botID {
		s.mu.Unlock()
		return BotCrossNote{}, ErrNotFound
	}
	stamp := s.now().UTC().Format(time.RFC3339)
	if approve {
		if note.ApprovedAt == "" {
			note.ApprovedAt = stamp
		}
	} else if note.RejectedAt == "" && strings.TrimSpace(note.RunID) == "" {
		note.RejectedAt = stamp
		body := strings.TrimSpace(firstNonEmptyString(note.Order, note.Text))
		// The sender reads this on its next natural wake. It is born woken
		// for the same reason the held report is: waking the sender with it
		// only makes the bot meta-work the rejection into a fresh delegate.
		// topic=rejected maps to the terminal failed state in
		// assignmentReportState, so the read model and the dispatcher's
		// resultFor both treat the delegate as finished — not just shelved.
		reply, _, _ := s.reportLocked(&rec, userID, note.Target, BotCrossNote{Target: note.From, Topic: "rejected", Text: "主人拒绝了这件委派，不用再跟进，也不要换个说法重新派：" + body, ReplyTo: note.ID, Key: "rejected-" + note.ID})
		if stored := findCrossNote(rec.CrossNotes, reply.ID); stored != nil && stored.WokenAt == "" {
			stored.WokenAt = stamp
		}
	}
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, err
	}
	out := *note
	s.mu.Unlock()
	if approve {
		s.kickDispatch(tenantID, userID)
	}
	return out, nil
}

// ApproveBotCrossNote is the person's 允许 on a held delegate.
func (s *Service) ApproveBotCrossNote(ctx context.Context, tenantID, userID, botID, noteID string) (BotCrossNote, error) {
	return s.decideBotCrossNote(ctx, tenantID, userID, botID, noteID, true)
}

// RejectBotCrossNote is the person's 拒绝 on a held delegate.
func (s *Service) RejectBotCrossNote(ctx context.Context, tenantID, userID, botID, noteID string) (BotCrossNote, error) {
	return s.decideBotCrossNote(ctx, tenantID, userID, botID, noteID, false)
}

// clearBotCrossClaim releases a GUI claim when file preparation failed before
// any run started. Without this the freshness window would make the person
// wait minutes before retrying a fixed transfer.
func (s *Service) clearBotCrossClaim(tenantID, userID, botID, noteID, stamp string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return
	}
	if note := findCrossNote(rec.CrossNotes, noteID); note != nil && note.Target == botID && note.StartedAt == stamp && strings.TrimSpace(note.RunID) == "" {
		note.StartedAt = ""
		_ = s.save(ctx, tenantID, rec)
	}
}

// NoteBotCrossRun stores the admitted run on a claim this target already won.
func (s *Service) NoteBotCrossRun(ctx context.Context, tenantID, userID, botID, noteID, runID string) (BotCrossNote, error) {
	if s == nil {
		return BotCrossNote{}, ErrSettingsUnavailable
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return BotCrossNote{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return BotCrossNote{}, err
	}
	note := findCrossNote(rec.CrossNotes, strings.TrimSpace(noteID))
	if note == nil || note.Owner != strings.TrimSpace(userID) || note.Target != strings.TrimSpace(botID) || note.Kind != "delegate" {
		return BotCrossNote{}, ErrNotFound
	}
	if strings.TrimSpace(note.StartedAt) == "" {
		return BotCrossNote{}, ErrInvalidInput
	}
	if existing := strings.TrimSpace(note.RunID); existing != "" && existing != runID {
		return *note, nil
	}
	note.RunID = runID
	if err := s.save(ctx, tenantID, rec); err != nil {
		return BotCrossNote{}, err
	}
	return *note, nil
}

func crossClaimFresh(started string, now time.Time) bool {
	started = strings.TrimSpace(started)
	if started == "" {
		return false
	}
	stamp, err := time.Parse(time.RFC3339, started)
	if err != nil {
		return true
	}
	return now.Sub(stamp) <= desktopAdmitAbandonAfter
}

func findCrossNote(notes []BotCrossNote, id string) *BotCrossNote {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	for i := range notes {
		if notes[i].ID == id {
			return &notes[i]
		}
	}
	return nil
}

func resultFor(notes []BotCrossNote, delegateID string) *BotCrossNote {
	for i := range notes {
		n := &notes[i]
		if n.ReplyTo != delegateID && n.ParentID != delegateID {
			continue
		}
		if n.Kind == "result" {
			return n
		}
		if n.Kind != "report" {
			continue
		}
		// Modern workers close an assignment with a terminal report rather
		// than the legacy kind=result note. Treating only kind=result as final
		// left completed workers trapped in worker mode: every later say was
		// still refused as if the assignment were open.
		switch assignmentReportState(*n) {
		case "completed", "failed":
			return n
		}
	}
	return nil
}

func pruneCrossNotes(notes []BotCrossNote, now time.Time) []BotCrossNote {
	if len(notes) == 0 {
		return notes
	}
	out := make([]BotCrossNote, 0, len(notes))
	for _, note := range notes {
		stamp, err := time.Parse(time.RFC3339, strings.TrimSpace(note.CreatedAt))
		if err == nil && now.Sub(stamp) > desktopTaskUndeliveredKeep {
			continue
		}
		out = append(out, note)
	}
	return out
}

func capCrossNotes(notes []BotCrossNote, rec record, userID string) []BotCrossNote {
	notes = dropOrphanSays(notes, rec, userID)
	userID = strings.TrimSpace(userID)
	owned := 0
	for _, note := range notes {
		if note.Owner == userID && note.Kind != "report" {
			owned++
		}
	}
	if owned <= desktopCrossNoteCap {
		return notes
	}
	drop := owned - desktopCrossNoteCap
	out := make([]BotCrossNote, 0, len(notes)-drop)
	for _, note := range notes {
		if drop > 0 && note.Owner == userID && note.Kind != "report" {
			drop--
			continue
		}
		out = append(out, note)
	}
	return out
}

// reportNoteCap bounds each account's mailbox. Reports are kept apart from
// the delegate-note cap. Past the cap acked reports go first, oldest first;
// unacked ones are dropped only when the mailbox is all unacked.
const reportNoteCap = 60

func capReportNotes(notes []BotCrossNote, userID string) []BotCrossNote {
	count := 0
	for _, n := range notes {
		if n.Owner == userID && n.Kind == "report" {
			count++
		}
	}
	drop := count - reportNoteCap
	if drop <= 0 {
		return notes
	}
	gone := map[int]bool{}
	for pass := 0; pass < 2 && drop > 0; pass++ {
		for i, n := range notes {
			if drop == 0 {
				break
			}
			if gone[i] || n.Owner != userID || n.Kind != "report" {
				continue
			}
			if pass == 0 && n.AckedAt == "" {
				continue
			}
			gone[i] = true
			drop--
		}
	}
	out := make([]BotCrossNote, 0, len(notes)-len(gone))
	for i, n := range notes {
		if !gone[i] {
			out = append(out, n)
		}
	}
	return out
}

// mailboxKinds are the notes that land in a bot's Hub mailbox.
var mailboxKinds = map[string]bool{"report": true}

func resolveMailboxBot(rec record, userID, botID string) (string, error) {
	botID = strings.TrimSpace(botID)
	switch strings.ToLower(botID) {
	case "", "main", "primary":
		botID = primaryBotID(rec, userID)
	}
	if botID == "" || !participantOwned(rec, userID, botID) {
		return "", ErrNoSuchBot
	}
	return botID, nil
}

// BotMailbox returns the messages addressed to botID ("main" = the
// account primary), oldest first. Unacked only unless all is set. ack ids
// are marked taken first, in the same write, so a reader can ack the last
// batch and pull the next one in one call.
func (s *Service) BotMailbox(ctx context.Context, tenantID, userID, botID string, ack []string, all bool) ([]BotCrossNote, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	if id, err := resolveMailboxBot(rec, userID, botID); err == nil {
		// A user-side reader (the GUI) is polling this bot's mail, so Hub
		// leaves the wake to it instead of starting a server-side turn.
		s.noteGUIReader(tenantID, userID, id)
	}
	return s.mailboxLocked(ctx, tenantID, &rec, userID, botID, ack, all)
}

func (s *Service) mailboxLocked(ctx context.Context, tenantID string, rec *record, userID, botID string, ack []string, all bool) ([]BotCrossNote, error) {
	id, err := resolveMailboxBot(*rec, userID, botID)
	if err != nil {
		return nil, err
	}
	rec.CrossNotes = pruneCrossNotes(rec.CrossNotes, s.now())
	if len(ack) > 0 {
		want := map[string]bool{}
		for _, a := range ack {
			want[strings.TrimSpace(a)] = true
		}
		stamp := s.now().UTC().Format(time.RFC3339)
		changed := false
		for i := range rec.CrossNotes {
			n := &rec.CrossNotes[i]
			if want[n.ID] && n.Owner == userID && n.Target == id && n.AckedAt == "" {
				n.AckedAt = stamp
				changed = true
			}
		}
		if changed {
			if err := s.save(ctx, tenantID, *rec); err != nil {
				return nil, err
			}
		}
	}
	out := []BotCrossNote{}
	for _, n := range rec.CrossNotes {
		if n.Owner == userID && n.Target == id && mailboxKinds[n.Kind] && (all || n.AckedAt == "") && collabNoteDeliverable(*rec, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// BotMailboxForInstance is BotMailbox for the bot that owns a MaClawSrv
// instance (the remote bot reading its own mail).
func (s *Service) BotMailboxForInstance(ctx context.Context, tenantID, userID, instanceID string, ack []string) ([]BotCrossNote, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	instanceID = strings.TrimSpace(instanceID)
	if userID == "" || instanceID == "" {
		return nil, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	for _, bot := range botsOwnedBy(rec.Bots, userID) {
		if strings.TrimSpace(bot.InstanceID) == instanceID {
			return s.mailboxLocked(ctx, tenantID, &rec, userID, bot.ID, ack, false)
		}
	}
	return nil, ErrNotFound
}

func newCrossNoteID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "note_" + hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return "note_" + hex.EncodeToString(buf[:])
}

// ReportDelegateRunEnd is the watcher entry a finished delegated run uses.
func (s *Service) ReportDelegateRunEnd(tenantID, userID, botID, runID, status string, reply Reply, runErr error) {
	s.reportDelegateRunEnd(tenantID, userID, botID, runID, status, reply, runErr)
}

// reportDelegateRunEnd is Hub's own "teammate finished" message: when a run
// started for a delegate note ends, Hub puts a done/blocked report in the
// delegating bot's mailbox. It runs on Hub's run watcher, so it does not need
// any GUI to be open.
func (s *Service) reportDelegateRunEnd(tenantID, userID, botID, runID, status string, reply Reply, runErr error) {
	if s == nil || strings.TrimSpace(runID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	locked := true
	s.mu.Lock()
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return
	}
	userID = strings.TrimSpace(userID)
	delegate := ""
	for _, n := range rec.CrossNotes {
		if n.Owner == userID && n.Kind == "delegate" && n.Target == botID && n.RunID == runID {
			delegate = n.ID
		}
	}
	if delegate == "" {
		locked = false
		s.mu.Unlock()
		s.reportCollabWakeRunEnd(tenantID, userID, botID, runID, status, reply, runErr)
		return
	}
	if runErr == nil && desktopTaskOutcome(reply.TaskOutcome) == "running" {
		// The interactive run only handed the job off; the watcher still owns it.
		return
	}
	if runErr == nil && status != "failed" && status != "error" && runFiledOpenState(rec.CrossNotes, userID, botID, delegate, runID) {
		// The bot already reported waiting_human or needs_login for this run.
		// A generic "done" after it would flip the assignment to completed and
		// drop the open question, so the person is never asked.
		return
	}
	if runFiledTerminalReport(rec.CrossNotes, userID, botID, delegate, runID) {
		// The worker already filed a terminal report (completed / failed /
		// blocked) via notify_main. Posting another run-end note double-wakes
		// the router and, when the watchdog later flips outcome to partial —
		// or settle fails after a completed report — turns a finished task
		// into a false 求助 / 失败 (hub3 2026-12-13). The worker's report is
		// the collaboration channel of record.
		return
	}
	topic, text := "done", strings.TrimSpace(reply.Text)
	if runErr == nil && status != "failed" && status != "error" && desktopTaskOutcome(reply.TaskOutcome) == "" {
		reply.TaskOutcome = "unverified"
	}
	switch {
	case runErr != nil || status == "failed" || status == "error":
		if isDesktopInfraUnreadableFailure(text, runErr) {
			// Transient Hub<->MaClawSrv poll outages (e.g. service restart) are
			// infrastructure glitches, not a worker bot asking its teammate for
			// help. The delegating bot cannot fix a service restart, and the
			// worker run often still finishes and reports normally.
			return
		}
		topic = "blocked"
		text = "失败 / failed: " + firstNonEmptyString(text, fmt.Sprint(runErr))
	case desktopOutcomeNotDone(reply.TaskOutcome):
		// The run finished but its task did not (measured by MaClawSrv): a
		// confident reply is not a "done". Do not stack the status line when
		// settle already put it (or MaClawSrv's not-done lead) on the text —
		// hub3 showed "只做完了一部分… 只做完了一部分…\n这件还没完全做成…".
		topic = "blocked"
		text = firstNonEmptyString(desktopOutcomePrefix(reply.TaskOutcome, text), "需要人处理 / needs the person")
	case reply.Handoff || strings.TrimSpace(reply.AttentionReason) != "" || strings.TrimSpace(reply.AskUserQuestion) != "":
		topic = "blocked"
		text = firstNonEmptyString(strings.TrimSpace(reply.AskUserQuestion), strings.TrimSpace(reply.AttentionReason), text, "需要人处理 / needs the person")
	}
	if text == "" {
		text = "任务完成 / run finished"
	}
	arts := []string{}
	for _, f := range reply.Files {
		if name := strings.TrimSpace(f.Name); name != "" && len(arts) < 10 {
			arts = append(arts, name)
		}
	}
	note, changed, err := s.reportLocked(&rec, userID, botID, BotCrossNote{Topic: topic, Text: text, Artifacts: arts, RunID: runID, ReplyTo: delegate})
	if err != nil || !changed || note.ID == "" {
		return
	}
	if s.save(ctx, tenantID, rec) == nil {
		s.kickDispatch(tenantID, userID)
	}
}

func firstNonEmptyString(v ...string) string {
	for _, x := range v {
		if strings.TrimSpace(x) != "" && x != "<nil>" {
			return x
		}
	}
	return ""
}

// runFiledOpenState reports whether this run already filed a report that
// leaves its assignment open (a question for the person or a login wall).
func runFiledOpenState(notes []BotCrossNote, userID, botID, delegateID, runID string) bool {
	for _, n := range notes {
		if n.Owner != userID || n.From != botID || n.Kind != "report" || n.RunID != runID {
			continue
		}
		if n.ReplyTo != delegateID && n.ParentID != delegateID {
			continue
		}
		if n.State == "waiting_human" || n.State == "needs_login" || n.Topic == "question" {
			return true
		}
	}
	return false
}

// runFiledTerminalReport reports whether this run already filed a terminal
// report for the delegate (completed / failed / blocked). Hub must not post
// a second run-end note on top of it.
func runFiledTerminalReport(notes []BotCrossNote, userID, botID, delegateID, runID string) bool {
	for _, n := range notes {
		if n.Owner != userID || n.From != botID || n.Kind != "report" || n.RunID != runID {
			continue
		}
		if n.ReplyTo != delegateID && n.ParentID != delegateID {
			continue
		}
		switch assignmentReportState(n) {
		case "completed", "failed", "blocked":
			return true
		}
	}
	return false
}

// delegateForRun returns the delegate order that the bot's run is executing.
func delegateForRun(notes []BotCrossNote, userID, botID, runID string) string {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ""
	}
	for i := len(notes) - 1; i >= 0; i-- {
		n := notes[i]
		if n.Owner == userID && n.Kind == "delegate" && n.Target == botID && n.RunID == runID {
			return n.ID
		}
	}
	return ""
}
