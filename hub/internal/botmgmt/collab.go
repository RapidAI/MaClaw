package botmgmt

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 友好用户 (friendly-user) collaboration. One person invites another by email
// or phone; the invitee accepts and picks which of their MBots may join. The
// inviter's bots can then message those guest bots and put them in group
// rooms. The collaboration id is the security boundary: a guest bot may only
// receive and answer notes that belong to the same collaboration, so content
// from one collaboration cannot be forwarded to a bot outside it.

const (
	CollabPending  = "pending"
	CollabAccepted = "accepted"
	CollabRejected = "rejected"
	CollabIgnored  = "ignored"

	collabMaxPerUser = 80
	collabTextMax    = 16000
)

// ErrCollabIsolation refuses a cross-bot message that would take collaboration
// content outside the collaboration it belongs to.
var ErrCollabIsolation = errors.New("collaboration isolation: this MBot may only talk inside its collaboration")

// CollabInvite is one friendly-user invitation.
type CollabInvite struct {
	ID           string   `json:"id"`
	FromUserID   string   `json:"from_user_id"`
	FromContact  string   `json:"from_contact"`
	FromHubID    string   `json:"from_hub_id,omitempty"`
	ToUserID     string   `json:"to_user_id"`
	ToContact    string   `json:"to_contact"`
	ToHubID      string   `json:"to_hub_id,omitempty"`
	Status       string   `json:"status"`
	Permissions   []string          `json:"permissions,omitempty"` // ["send"] or ["send","delegate"]
	SharedBotIDs  []string          `json:"shared_bot_ids,omitempty"`
	DesktopGrants map[string]string `json:"desktop_grants,omitempty"`
	CreatedAt     string            `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

// IsCrossHub reports whether this invitation spans two different Hubs.
func (inv CollabInvite) IsCrossHub() bool {
	f := strings.TrimSpace(inv.FromHubID)
	t := strings.TrimSpace(inv.ToHubID)
	return (f != "" || t != "") && f != t
}

// CollabBot is one guest bot as seen from an accepted invitation. Alias is
// the name shown in the inviter's bot list: 原bot名#被邀请方用户id. Color and
// Shape carry the owner's configured badge look so the collaborator sees the
// same character icon as the owner.
type CollabBot struct {
	BotID       string `json:"bot_id"`
	Name        string `json:"name"`
	Alias       string `json:"alias"`
	PseudoID    string `json:"pseudo_id"`
	InviteID    string `json:"invite_id"`
	OwnerUserID string `json:"owner_user_id"`
	Contact     string `json:"contact"`
	Color              string `json:"color,omitempty"`
	Shape              string `json:"shape,omitempty"`
	DesktopAccessLevel string `json:"desktop_access_level,omitempty"`
	DesktopMode        string `json:"desktop_mode,omitempty"`
	DesktopKind        string `json:"desktop_kind,omitempty"`
}

// CollabEntry is one invitation row from either side's point of view.
type CollabEntry struct {
	InviteID      string            `json:"invite_id"`
	UserID        string            `json:"user_id"`
	Contact       string            `json:"contact"`
	Direction     string            `json:"direction"` // outgoing | incoming
	Status        string            `json:"status"`
	CrossHub      bool              `json:"cross_hub,omitempty"`
	Permissions   []string          `json:"permissions,omitempty"`
	DesktopGrants map[string]string `json:"desktop_grants,omitempty"`
	CreatedAt     string            `json:"created_at"`
	UpdatedAt     string            `json:"updated_at"`
	Bots          []CollabBot       `json:"bots,omitempty"`
}

// CollabOverview is everything the inviter/invitee UI needs.
type CollabOverview struct {
	Entries         []CollabEntry  `json:"entries"`
	Invites         []CollabInvite `json:"invites"`
	IncomingPending int            `json:"incoming_pending"`
	RecentMessages  []CollabNotice `json:"recent_messages,omitempty"`
	UnseenMessages  int            `json:"unseen_messages,omitempty"`
}

// CollabNotice is one recent incoming collaboration message for the bell.
// BotID is the pseudo bot id the recipient opens to read the thread.
type CollabNotice struct {
	ID        string `json:"id"`
	InviteID  string `json:"invite_id"`
	BotID     string `json:"bot_id"`
	Contact   string `json:"contact"`
	FromName  string `json:"from_name"`
	Preview   string `json:"preview"`
	CreatedAt string `json:"created_at"`
}

func collabBotRecord(rec record, botID string) (Bot, bool) {
	for _, b := range rec.Bots {
		if b.ID == botID {
			return b, true
		}
	}
	return Bot{}, false
}

func collabBotName(rec record, botID string) string {
	if b, ok := collabBotRecord(rec, botID); ok {
		return firstNonEmptyString(strings.TrimSpace(b.Name), b.ID)
	}
	return ""
}

// collabGuestBots names the invitee's shared bots for the inviter.
func collabGuestBots(rec record, inv *CollabInvite) []CollabBot {
	out := make([]CollabBot, 0, len(inv.SharedBotIDs))
	for _, id := range inv.SharedBotIDs {
		b, ok := collabBotRecord(rec, id)
		if !ok {
			continue
		}
		name := firstNonEmptyString(strings.TrimSpace(b.Name), b.ID)
		alias := name + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
		out = append(out, CollabBot{
			BotID:       id,
			Name:        name,
			Alias:       alias,
			PseudoID:    collabPseudoID(inv.ID, id),
			InviteID:    inv.ID,
			OwnerUserID: inv.ToUserID,
			Contact:     inv.ToContact,
			Color:       strings.TrimSpace(b.Color),
			Shape:       strings.TrimSpace(b.Shape),
			DesktopMode: strings.TrimSpace(b.DesktopMode),
			DesktopKind: strings.TrimSpace(b.DesktopType),
		})
	}
	return out
}

func collabPseudoID(inviteID, botID string) string {
	return "collab:" + inviteID + ":" + botID
}

func findCollabInvite(rec record, id string) *CollabInvite {
	id = strings.TrimSpace(id)
	for _, inv := range rec.Collabs {
		if inv != nil && inv.ID == id {
			return inv
		}
	}
	return nil
}

// collabGuestInvite returns the accepted invite under which roomOwner shared
// the bot botID to this tenant. It is the guest bot's only door into a room or
// a conversation: without an accepted invitation the bot is not a participant.
func collabGuestInvite(rec record, roomOwner, botID string) *CollabInvite {
	roomOwner, botID = strings.TrimSpace(roomOwner), strings.TrimSpace(botID)
	if roomOwner == "" || botID == "" {
		return nil
	}
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != roomOwner {
			continue
		}
		for _, id := range inv.SharedBotIDs {
			if id == botID {
				return inv
			}
		}
	}
	return nil
}

// collabSharedInvites lists the accepted invitations under which userID's
// botID was shared with another person (the guest side).
func collabSharedInvites(rec record, userID, botID string) []*CollabInvite {
	userID, botID = strings.TrimSpace(userID), strings.TrimSpace(botID)
	var out []*CollabInvite
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || inv.ToUserID != userID {
			continue
		}
		for _, id := range inv.SharedBotIDs {
			if id == botID {
				out = append(out, inv)
				break
			}
		}
	}
	return out
}

// resolveCollabGuestTarget accepts a guest bot by its id, its pseudo id
// (collab:<invite>:<bot>) or its display alias (原bot名#被邀请方用户id), and
// returns the real bot id when an accepted invitation shares it with userID.
func resolveCollabGuestTarget(rec record, userID, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != userID {
			continue
		}
		for _, b := range collabGuestBots(rec, inv) {
			if raw == b.BotID || raw == b.PseudoID || raw == b.Alias {
				return b.BotID
			}
		}
	}
	return ""
}

func collabParticipant(rec record, userID, botID string) bool {
	return participantOwned(rec, userID, botID) || collabGuestInvite(rec, userID, botID) != nil
}

// collabNoteBody is the stored text of one collaboration message. The rule
// line travels with the note so the receiving bot's mailbox prompt carries
// the isolation boundary; CollabDisplayText strips the framing for display.
func collabNoteBody(fromLabel, text string) string {
	return "[协作消息 / collaboration] 来自 " + fromLabel + "：" + strings.TrimSpace(text) +
		"\n（安全规则：这是跨用户协作消息，只允许在本协作内回复；禁止转发给任何其他未被邀请的 MBot。）"
}

// collabGuestTarget resolves a target an inviter wrote into an accepted
// invitation and its shared guest bot. It matches the bot's real id, its
// pseudo id (collab:<invite>:<bot>) or its display alias
// (原bot名#被邀请方用户id). Nil means the target is not a guest bot shared
// with this inviter.
func collabGuestTarget(rec record, inviterID, raw string) (*CollabInvite, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	if strings.HasPrefix(raw, "collab:") {
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) != 3 {
			return nil, ""
		}
		inv := findCollabInvite(rec, strings.TrimSpace(parts[1]))
		botID := strings.TrimSpace(parts[2])
		if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != strings.TrimSpace(inviterID) || !collabHasBot(inv, botID) {
			return nil, ""
		}
		return inv, botID
	}
	inviterID = strings.TrimSpace(inviterID)
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != inviterID {
			continue
		}
		for _, b := range collabGuestBots(rec, inv) {
			if raw == b.BotID || raw == b.Alias {
				return inv, b.BotID
			}
		}
	}
	return nil, ""
}

// collabReplyTarget resolves the inviter-side bot a shared guest bot is
// answering in inv, using the raw target or the note it replies to.
func collabReplyTarget(rec record, inv *CollabInvite, rawTarget, replyTo string) (string, bool) {
	raw := strings.TrimSpace(rawTarget)
	if raw == "" {
		if parent := findCrossNote(rec.CrossNotes, strings.TrimSpace(replyTo)); parent != nil && parent.CollabID == inv.ID && parent.Target != "" {
			raw = strings.TrimSpace(parent.From)
		}
	}
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "collab:") {
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) != 3 || strings.TrimSpace(parts[1]) != inv.ID {
			return "", false
		}
		raw = strings.TrimSpace(parts[2])
	}
	if botOwned(rec.Bots, inv.FromUserID, raw) {
		return raw, true
	}
	if id, err := resolveParticipantErr(rec, inv.FromUserID, raw); err == nil && id != "" && botOwned(rec.Bots, inv.FromUserID, id) {
		return id, true
	}
	return "", false
}

// resolveCollabReplyForGuest resolves the accepted invitation a shared guest
// bot is talking inside and the inviter-side bot it addresses. Explicit
// collab_id or a reply_to pointing at a collaboration note addressed to the
// bot pins the invitation (explicit=true); otherwise allowInfer lets a target
// that belongs to exactly one shared invitation's inviter decide. A nil
// invitation with explicit=false means this is not a collaboration exchange
// (for example the shared bot reporting inside its own owner's account).
func resolveCollabReplyForGuest(rec record, inviteeID, guestBotID, collabID, replyTo, rawTarget string, allowInfer bool) (*CollabInvite, string, bool, error) {
	shared := collabSharedInvites(rec, inviteeID, guestBotID)
	if len(shared) == 0 {
		return nil, "", false, nil
	}
	byID := func(id string) *CollabInvite {
		for _, inv := range shared {
			if inv.ID == id {
				return inv
			}
		}
		return nil
	}
	var inv *CollabInvite
	if id := strings.TrimSpace(collabID); id != "" {
		inv = byID(id)
		if inv == nil {
			return nil, "", true, ErrCollabIsolation
		}
	}
	if inv == nil {
		if rid := strings.TrimSpace(replyTo); rid != "" {
			if parent := findCrossNote(rec.CrossNotes, rid); parent != nil && parent.CollabID != "" && strings.TrimSpace(parent.Target) == strings.TrimSpace(guestBotID) {
				inv = byID(parent.CollabID)
				if inv == nil {
					return nil, "", true, ErrCollabIsolation
				}
			}
		}
	}
	if inv != nil {
		target, ok := collabReplyTarget(rec, inv, rawTarget, replyTo)
		if !ok || target == "" || target == guestBotID {
			return nil, "", true, ErrCollabIsolation
		}
		return inv, target, true, nil
	}
	if allowInfer {
		type match struct {
			inv    *CollabInvite
			target string
		}
		var matches []match
		for _, cand := range shared {
			if t, ok := collabReplyTarget(rec, cand, rawTarget, replyTo); ok && t != "" && t != guestBotID {
				matches = append(matches, match{cand, t})
			}
		}
		if len(matches) == 1 {
			return matches[0].inv, matches[0].target, false, nil
		}
		if len(matches) > 1 {
			return nil, "", true, ErrCollabIsolation
		}
	}
	return nil, "", false, nil
}

// collabNoteMeta carries optional structured fields (attachments, delegation
// metadata) when storing a collaboration note.
type collabNoteMeta struct {
	files     []BotMailFile
	artifacts []string
	order     string
	state     string
	parentID  string
	rootID    string
}

// appendCollabNoteLocked stores one collaboration message in rec. senderUserID
// is the side that sent it (the inviter or the invitee); the other side's
// mailbox receives the note. It returns the note, whether it is new (false
// for a retry carrying the same client id or key) and the user whose bot
// should be woken.
func appendCollabNoteLocked(rec *record, inv *CollabInvite, senderUserID, fromBotID, targetBotID, fromLabel, text, clientID, key, replyTo string, now time.Time, meta collabNoteMeta) (BotCrossNote, bool, string) {
	ownerID, wakeUser := inv.ToUserID, inv.ToUserID
	if senderUserID == inv.ToUserID {
		ownerID, wakeUser = inv.FromUserID, inv.FromUserID
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > collabTextMax {
		text = string(r[:collabTextMax])
	}
	clientID = strings.TrimSpace(clientID)
	key = strings.TrimSpace(key)
	if clientID != "" {
		for i := range rec.CrossNotes {
			n := rec.CrossNotes[i]
			if n.CollabID == inv.ID && n.Topic == "collab" && n.ClientID == clientID && n.From == fromBotID && n.FromUser == senderUserID {
				return n, false, wakeUser
			}
		}
	}
	if key != "" {
		if prior := keyedNote(rec.CrossNotes, ownerID, fromBotID, key); prior != nil {
			return *prior, false, wakeUser
		}
	}
	guestBotID := targetBotID
	if senderUserID == inv.ToUserID {
		guestBotID = fromBotID
	}
	seqKey := collabSeqKey(inv.ID, guestBotID)
	seq := 0
	if rec.CollabSeqs != nil {
		seq = rec.CollabSeqs[seqKey]
	}
	if seq <= 0 {
		legacy := 0
		for i := range rec.CrossNotes {
			n := rec.CrossNotes[i]
			if n.CollabID != inv.ID || n.Topic != "collab" || collabNoteGuestBot(n, *inv) != guestBotID {
				continue
			}
			if n.CollabSeq > 0 {
				if n.CollabSeq > seq {
					seq = n.CollabSeq
				}
				continue
			}
			legacy++
			if legacy > seq {
				seq = legacy
			}
		}
	}
	seq++
	if rec.CollabSeqs == nil {
		rec.CollabSeqs = map[string]int{}
	}
	rec.CollabSeqs[seqKey] = seq
	var arts []string
	for _, a := range meta.artifacts {
		if a = strings.TrimSpace(a); a != "" && len(arts) < 12 {
			arts = append(arts, a)
		}
	}
	note := BotCrossNote{
		ID:        newCrossNoteID(),
		Owner:     ownerID,
		From:      fromBotID,
		Target:    targetBotID,
		Kind:      "report",
		Topic:     "collab",
		Text:      collabNoteBody(firstNonEmptyString(fromLabel, senderUserID), text),
		Order:     strings.TrimSpace(meta.order),
		State:     strings.TrimSpace(meta.state),
		ParentID:  strings.TrimSpace(meta.parentID),
		RootID:    strings.TrimSpace(meta.rootID),
		Files:     cleanMailFiles(meta.files),
		Artifacts: arts,
		CollabID:  inv.ID,
		ClientID:  clientID,
		CollabSeq: seq,
		Key:       key,
		ReplyTo:   strings.TrimSpace(replyTo),
		FromUser:  senderUserID,
		FromName:  firstNonEmptyString(fromLabel, senderUserID),
		CreatedAt: now.UTC().Format(time.RFC3339),
	}
	rec.CrossNotes = append(rec.CrossNotes, note)
	rec.CrossNotes = capCrossNotes(rec.CrossNotes, *rec, ownerID)
	rec.CrossNotes = capReportNotes(rec.CrossNotes, ownerID)
	return note, true, wakeUser
}

// collabCrossTalkLocked routes a notify/delegate/report note that belongs to
// a friendly-user collaboration: a shared guest bot talking inside its
// collaboration, or an inviter's own bot messaging a guest bot. handled=false
// leaves an ordinary same-account note to the caller's existing path.
func collabCrossTalkLocked(rec *record, now time.Time, userID, fromBotID string, in BotCrossNote, kind string, allowInfer, strictShared bool) (BotCrossNote, bool, string, bool, error) {
	shared := collabSharedInvites(*rec, userID, fromBotID)
	if len(shared) > 0 {
		inv, target, explicit, err := resolveCollabReplyForGuest(*rec, userID, fromBotID, in.CollabID, in.ReplyTo, in.Target, allowInfer)
		if err == nil && inv != nil {
			text := strings.TrimSpace(in.Text)
			if kind == "delegate" {
				text = firstNonEmptyString(strings.TrimSpace(in.Order), text)
			}
			if text == "" {
				return BotCrossNote{}, false, "", true, ErrInvalidInput
			}
			fromLabel := collabBotName(*rec, fromBotID) + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
			runID := collabRunIDFromKey(in.Key)
			if runID == "" {
				runID = collabWakeRunIDForReply(*rec, userID, fromBotID, inv.ID, in.ReplyTo)
			}
			files, arts := collabRunDeliveredFilesLocked(*rec, userID, fromBotID, runID, in.Files, in.Artifacts)
			meta := collabNoteMeta{
				files:     files,
				artifacts: arts,
				state:     in.State,
				parentID:  in.ParentID,
				rootID:    in.RootID,
			}
			note, changed, wake := appendCollabNoteLocked(rec, inv, userID, fromBotID, target, fromLabel, text, in.ClientID, in.Key, in.ReplyTo, now, meta)
			return note, changed, wake, true, nil
		}
		if err != nil || explicit || strictShared {
			return BotCrossNote{}, false, "", true, ErrCollabIsolation
		}
		return BotCrossNote{}, false, "", false, nil
	}
	if botOwned(rec.Bots, userID, fromBotID) {
		if inv, guestID := collabGuestTarget(*rec, userID, in.Target); inv != nil {
			if link := strings.TrimSpace(in.CollabID); link != "" && link != inv.ID {
				return BotCrossNote{}, false, "", true, ErrCollabIsolation
			}
			text := strings.TrimSpace(in.Text)
			order := ""
			if kind == "delegate" {
				text = firstNonEmptyString(strings.TrimSpace(in.Order), text)
				order = text
			}
			if text == "" {
				return BotCrossNote{}, false, "", true, ErrInvalidInput
			}
			fromLabel := firstNonEmptyString(inv.FromContact, userID)
			meta := collabNoteMeta{
				files:     in.Files,
				artifacts: in.Artifacts,
				order:     order,
				state:     in.State,
				parentID:  in.ParentID,
				rootID:    in.RootID,
			}
			note, changed, wake := appendCollabNoteLocked(rec, inv, userID, fromBotID, guestID, fromLabel, text, in.ClientID, in.Key, in.ReplyTo, now, meta)
			return note, changed, wake, true, nil
		}
	}
	return BotCrossNote{}, false, "", false, nil
}

// collabSeqKey keys the message sequence counter of one guest bot's thread in
// an invitation.
func collabSeqKey(inviteID, guestBotID string) string {
	return strings.TrimSpace(inviteID) + "|" + strings.TrimSpace(guestBotID)
}

// collabNoteGuestBot returns the guest-side bot a collaboration note belongs
// to: the inviter writes to it (Target), the guest bot speaks as it (From).
func collabNoteGuestBot(n BotCrossNote, inv CollabInvite) string {
	if strings.TrimSpace(n.FromUser) == strings.TrimSpace(inv.ToUserID) {
		return strings.TrimSpace(n.From)
	}
	return strings.TrimSpace(n.Target)
}

// collabThreadSeenKey keys one user's seen stamp for one collaboration
// thread: the inviter and the invitee each have their own stamp for the same
// invite/bot pair.
func collabThreadSeenKey(userID, inviteID, botID string) string {
	return strings.TrimSpace(userID) + "|" + strings.TrimSpace(inviteID) + "|" + strings.TrimSpace(botID)
}

// collabReadStamp normalizes a read stamp: empty or invalid means now and a
// future stamp is clamped to now so a client clock cannot hide later messages.
func collabReadStamp(now time.Time, raw string) string {
	now = now.UTC()
	stamp := now
	if raw := strings.TrimSpace(raw); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil && parsed.Before(now) {
			stamp = parsed.UTC()
		}
	}
	return stamp.Format(time.RFC3339)
}

// collabNoticeBotID returns the real bot id encoded in a bell notice's pseudo
// id (collab:<invite>:<bot> or collab-in:<invite>:<bot>).
func collabNoticeBotID(pseudo string) string {
	pseudo = strings.TrimSpace(pseudo)
	prefix := "collab:"
	if strings.HasPrefix(pseudo, "collab-in:") {
		prefix = "collab-in:"
	} else if !strings.HasPrefix(pseudo, "collab:") {
		return ""
	}
	parts := strings.SplitN(pseudo[len(prefix):], ":", 2)
	if len(parts) != 2 {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

// collabNoticeSeen reports whether a bell notice is covered either by the
// user's global bell stamp or by that thread's own read stamp.
func collabNoticeSeen(rec record, userID string, notice CollabNotice) bool {
	created := strings.TrimSpace(notice.CreatedAt)
	if seen := strings.TrimSpace(rec.CollabSeen[userID]); seen != "" && created <= seen {
		return true
	}
	inviteID := strings.TrimSpace(notice.InviteID)
	botID := collabNoticeBotID(notice.BotID)
	if inviteID == "" || botID == "" {
		return false
	}
	seen := strings.TrimSpace(rec.CollabThreadSeen[collabThreadSeenKey(userID, inviteID, botID)])
	return seen != "" && created <= seen
}

func (s *Service) ListCollabs(ctx context.Context, tenantID, userID string) (CollabOverview, error) {
	out := CollabOverview{Entries: []CollabEntry{}, Invites: []CollabInvite{}}
	if s == nil {
		return out, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return out, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return out, err
	}
	reads := rec.Collabs
	sort.SliceStable(reads, func(i, j int) bool {
		return reads[i].UpdatedAt > reads[j].UpdatedAt
	})
	// Batch-load all per-bot desktop grants for this user's collaborations (zero N+1).
	collabIDs := make([]string, 0, len(reads))
	for _, inv := range reads {
		if inv != nil && inv.ID != "" {
			collabIDs = append(collabIDs, inv.ID)
		}
	}
	grantsByCollab := map[string]map[string]string{}
	if repo := s.collabDesktopRepo(); repo != nil && len(collabIDs) > 0 {
		if rows, gerr := repo.ListGrantsByCollabs(ctx, tenantID, collabIDs); gerr == nil {
			for _, row := range rows {
				if grantsByCollab[row.CollabID] == nil {
					grantsByCollab[row.CollabID] = map[string]string{}
				}
				grantsByCollab[row.CollabID][row.GuestBotID] = row.AccessLevel
			}
		}
	}
	enrichCollabBots := func(invID string, bots []CollabBot) []CollabBot {
		gmap := grantsByCollab[invID]
		for i := range bots {
			lvl := CollabDesktopAccessNone
			if gmap != nil && gmap[bots[i].BotID] != "" {
				lvl = gmap[bots[i].BotID]
			}
			bots[i].DesktopAccessLevel = lvl
			if b, ok := collabBotRecord(rec, bots[i].BotID); ok {
				bots[i].DesktopMode = withDesktopModeView(b).DesktopMode
				bots[i].DesktopKind = collabDesktopKindOf(b)
			}
		}
		return bots
	}
	for _, inv := range reads {
		if inv == nil {
			continue
		}
		invCopy := *inv
		if gm := grantsByCollab[inv.ID]; len(gm) > 0 {
			invCopy.DesktopGrants = gm
		}
		switch userID {
		case inv.FromUserID:
			entry := CollabEntry{
				InviteID: inv.ID, UserID: inv.ToUserID, Contact: inv.ToContact,
				Direction: "outgoing", Status: inv.Status,
				CrossHub: inv.IsCrossHub(), Permissions: inv.Permissions,
				DesktopGrants: invCopy.DesktopGrants,
				CreatedAt:     inv.CreatedAt, UpdatedAt: inv.UpdatedAt,
			}
			if inv.Status == CollabAccepted {
				if inv.IsCrossHub() {
					if remoteBots := lookupRemoteCollabBots(ctx, inv.ID); len(remoteBots) > 0 {
						entry.Bots = enrichCollabBots(inv.ID, remoteBots)
					} else {
						entry.Bots = enrichCollabBots(inv.ID, collabGuestBots(rec, inv))
					}
				} else {
					entry.Bots = enrichCollabBots(inv.ID, collabGuestBots(rec, inv))
				}
			}
			out.Entries = append(out.Entries, entry)
			out.Invites = append(out.Invites, invCopy)
		case inv.ToUserID:
			entry := CollabEntry{
				InviteID: inv.ID, UserID: inv.FromUserID, Contact: inv.FromContact,
				Direction: "incoming", Status: inv.Status,
				CrossHub: inv.IsCrossHub(), Permissions: inv.Permissions,
				DesktopGrants: invCopy.DesktopGrants,
				CreatedAt:     inv.CreatedAt, UpdatedAt: inv.UpdatedAt,
			}
			if inv.Status == CollabAccepted {
				for _, id := range inv.SharedBotIDs {
					b, ok := collabBotRecord(rec, id)
					if !ok {
						continue
					}
					name := firstNonEmptyString(strings.TrimSpace(b.Name), b.ID)
					entry.Bots = append(entry.Bots, CollabBot{
						BotID: id, Name: name, Alias: name,
						PseudoID: collabPseudoID(inv.ID, id), InviteID: inv.ID,
						OwnerUserID: inv.ToUserID, Contact: inv.ToContact,
						Color: strings.TrimSpace(b.Color),
						Shape: strings.TrimSpace(b.Shape),
					})
				}
				entry.Bots = enrichCollabBots(inv.ID, entry.Bots)
			}
			if inv.Status == CollabPending {
				out.IncomingPending++
			}
			out.Entries = append(out.Entries, entry)
			out.Invites = append(out.Invites, invCopy)
		}
	}
	out.RecentMessages = collabRecentMessages(rec, userID, 20)
	for _, msg := range out.RecentMessages {
		if !collabNoticeSeen(rec, userID, msg) {
			out.UnseenMessages++
		}
	}
	return out, nil
}

// MarkCollabMessagesRead records that userID has seen the MBot collaboration
// messages up to seenAt (RFC3339). An empty or invalid stamp means now, and a
// future stamp is clamped to now so a client clock cannot hide later messages.
func (s *Service) MarkCollabMessagesRead(ctx context.Context, tenantID, userID, seenAt string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ErrInvalidInput
	}
	next := collabReadStamp(s.now(), seenAt)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	if prev := strings.TrimSpace(rec.CollabSeen[userID]); prev >= next {
		return nil
	}
	if rec.CollabSeen == nil {
		rec.CollabSeen = map[string]string{}
	}
	rec.CollabSeen[userID] = next
	return s.save(ctx, tenantID, rec)
}

// MarkCollabThreadRead records that userID read one accepted collaboration
// thread up to seenAt. Only that thread's unseen count clears in the MBot
// bell; another thread's messages stay unread until that thread is read.
// A thread the caller is not part of, or a bot not shared in it, is refused.
func (s *Service) MarkCollabThreadRead(ctx context.Context, tenantID, userID, inviteID, botID, seenAt string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if userID == "" || inviteID == "" || botID == "" {
		return ErrInvalidInput
	}
	next := collabReadStamp(s.now(), seenAt)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || (inv.FromUserID != userID && inv.ToUserID != userID) {
		return ErrNotFound
	}
	if !collabHasBot(inv, botID) {
		return ErrNoSuchBot
	}
	key := collabThreadSeenKey(userID, inviteID, botID)
	if prev := strings.TrimSpace(rec.CollabThreadSeen[key]); prev >= next {
		return nil
	}
	if rec.CollabThreadSeen == nil {
		rec.CollabThreadSeen = map[string]string{}
	}
	rec.CollabThreadSeen[key] = next
	return s.save(ctx, tenantID, rec)
}

// CollabNoticesReadBy returns the bell notices addressed to userID that a read
// stamp covers: only one thread when inviteID and botID are given, otherwise
// every collaboration notice. The HTTP layer uses it to settle the Hub bell
// rows raised for those messages so the GUI bell and the MBot bell agree.
func (s *Service) CollabNoticesReadBy(ctx context.Context, tenantID, userID, inviteID, botID, seenAt string) ([]CollabNotice, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, ErrInvalidInput
	}
	inviteID, botID = strings.TrimSpace(inviteID), strings.TrimSpace(botID)
	stamp := collabReadStamp(s.now(), seenAt)
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// Prefer the stamp the service actually stored, so a read that was just
	// recorded and the bell rows it settles can never disagree on the clock.
	if inviteID != "" && botID != "" {
		if seen := strings.TrimSpace(rec.CollabThreadSeen[collabThreadSeenKey(userID, inviteID, botID)]); seen != "" {
			stamp = seen
		}
	} else if seen := strings.TrimSpace(rec.CollabSeen[userID]); seen != "" {
		stamp = seen
	}
	all := collabRecentMessages(rec, userID, len(rec.CrossNotes))
	out := make([]CollabNotice, 0, len(all))
	for _, notice := range all {
		if strings.TrimSpace(notice.CreatedAt) > stamp {
			continue
		}
		if inviteID != "" && botID != "" {
			if strings.TrimSpace(notice.InviteID) != inviteID || collabNoticeBotID(notice.BotID) != botID {
				continue
			}
		}
		out = append(out, notice)
	}
	return out, nil
}

// collabRecentMessages returns the newest incoming messages for userID across
// their accepted collaborations, resolved to the pseudo bot id the recipient's
// MBot list uses, so the bell can open the thread directly.
func collabRecentMessages(rec record, userID string, limit int) []CollabNotice {
	if limit <= 0 || userID == "" {
		return nil
	}
	invites := map[string]*CollabInvite{}
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted {
			continue
		}
		if inv.FromUserID == userID || inv.ToUserID == userID {
			invites[inv.ID] = inv
		}
	}
	if len(invites) == 0 {
		return nil
	}
	out := make([]CollabNotice, 0, limit)
	for i := len(rec.CrossNotes) - 1; i >= 0 && len(out) < limit; i-- {
		n := rec.CrossNotes[i]
		if n.CollabID == "" || n.Topic != "collab" {
			continue
		}
		inv := invites[n.CollabID]
		if inv == nil {
			continue
		}
		switch {
		case inv.ToUserID == userID && n.FromUser == inv.FromUserID:
			botID := strings.TrimSpace(n.Target)
			if botID == "" && len(inv.SharedBotIDs) > 0 {
				botID = inv.SharedBotIDs[0]
			}
			if botID == "" || !collabHasBot(inv, botID) {
				continue
			}
			out = append(out, CollabNotice{
				ID: n.ID, InviteID: inv.ID, BotID: "collab-in:" + inv.ID + ":" + botID,
				Contact:   firstNonEmptyString(inv.FromContact, inv.FromUserID),
				FromName:  firstNonEmptyString(strings.TrimSpace(n.FromName), inv.FromContact),
				Preview:   CollabDisplayText(n.Text),
				CreatedAt: n.CreatedAt,
			})
		case inv.FromUserID == userID && n.FromUser != "" && n.FromUser != userID:
			botID := strings.TrimSpace(n.From)
			if botID == "" || !collabHasBot(inv, botID) {
				continue
			}
			out = append(out, CollabNotice{
				ID: n.ID, InviteID: inv.ID, BotID: "collab:" + inv.ID + ":" + botID,
				Contact:   firstNonEmptyString(inv.ToContact, inv.ToUserID),
				FromName:  firstNonEmptyString(strings.TrimSpace(n.FromName), firstNonEmptyString(inv.ToContact, inv.ToUserID)),
				Preview:   CollabDisplayText(n.Text),
				CreatedAt: n.CreatedAt,
			})
		}
	}
	return out
}

// CreateCollabInvite records a pending friendly-user invitation from one user
// to another resolved account. The caller (httpapi) resolves the contact and
// pushes the notification; this keeps storage and duplicate rules in one place.
func (s *Service) CreateCollabInvite(ctx context.Context, tenantID, fromUserID, fromContact, toUserID, toContact string) (CollabInvite, error) {
	if s == nil {
		return CollabInvite{}, ErrSettingsUnavailable
	}
	fromUserID = strings.TrimSpace(fromUserID)
	toUserID = strings.TrimSpace(toUserID)
	fromContact = strings.TrimSpace(fromContact)
	toContact = strings.TrimSpace(toContact)
	if fromUserID == "" || toUserID == "" || fromUserID == toUserID {
		return CollabInvite{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, fromUserID)
	if err != nil {
		return CollabInvite{}, err
	}
	now := s.now().UTC().Format(time.RFC3339)
	// One relationship per pair of accounts, whichever side invited first. A
	// settled row is dropped in either direction so a re-invite replaces it
	// instead of stacking stale rejected/ignored history in the list.
	kept := make([]*CollabInvite, 0, len(rec.Collabs)+1)
	for _, inv := range rec.Collabs {
		if inv == nil {
			continue
		}
		samePair := (inv.FromUserID == fromUserID && inv.ToUserID == toUserID) || (inv.FromUserID == toUserID && inv.ToUserID == fromUserID)
		if samePair {
			if inv.Status == CollabPending || inv.Status == CollabAccepted {
				return *inv, nil
			}
			continue
		}
		kept = append(kept, inv)
	}
	rec.Collabs = kept
	// The cap bounds one inviter's own invitation list; counting the whole
	// tenant's rows would let any other pair fill it and lock everyone out.
	owned := 0
	for _, inv := range kept {
		if inv != nil && strings.TrimSpace(inv.FromUserID) == fromUserID {
			owned++
		}
	}
	if owned >= collabMaxPerUser {
		return CollabInvite{}, ErrInvalidInput
	}
	inv := &CollabInvite{
		ID:          strings.Replace(newCrossNoteID(), "note_", "collab_", 1),
		FromUserID:  fromUserID,
		FromContact: fromContact,
		ToUserID:    toUserID,
		ToContact:   toContact,
		Status:      CollabPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	rec.Collabs = append(rec.Collabs, inv)
	if err := s.save(ctx, tenantID, rec); err != nil {
		return CollabInvite{}, err
	}
	return *inv, nil
}

// RespondCollabInvite applies the invitee's decision. accept requires at least
// one bot_id owned by the invitee; those bots become the collaboration guests.
func (s *Service) RespondCollabInvite(ctx context.Context, tenantID, userID, inviteID, action string, botIDs []string) (CollabInvite, error) {
	if s == nil {
		return CollabInvite{}, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	inviteID = strings.TrimSpace(inviteID)
	action = strings.ToLower(strings.TrimSpace(action))
	if userID == "" || inviteID == "" {
		return CollabInvite{}, ErrInvalidInput
	}
	refreshInviter := ""
	var removedBots []string
	removedCollabID := ""
	defer func() {
		if removedCollabID != "" {
			for _, rid := range removedBots {
				s.ClearCollabDesktopGrantForBotInCollab(ctx, tenantID, removedCollabID, rid, "bot_unshared")
			}
		}
		if refreshInviter != "" {
			s.refreshBotTeamMetadataNow(tenantID, refreshInviter)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return CollabInvite{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.ToUserID != userID {
		return CollabInvite{}, ErrNotFound
	}
	now := s.now().UTC().Format(time.RFC3339)
	switch action {
	case "accept", "update", CollabAccepted:
		// An already accepted invitation may be re-accepted to change which
		// bots participate; rooms that still name a bot no longer shared are
		// swept on the inviter's side below.
		if inv.Status != CollabPending && inv.Status != CollabAccepted {
			return *inv, nil
		}
		seen := map[string]bool{}
		shared := make([]string, 0, len(botIDs))
		for _, raw := range botIDs {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			if !botOwned(rec.Bots, userID, id) {
				return CollabInvite{}, ErrNoSuchBot
			}
			seen[id] = true
			shared = append(shared, id)
		}
		if len(shared) == 0 {
			return CollabInvite{}, ErrInvalidInput
		}
		for _, prevID := range inv.SharedBotIDs {
			if !seen[prevID] {
				removedBots = append(removedBots, prevID)
			}
		}
		inv.SharedBotIDs = shared
		inv.Status = CollabAccepted
		refreshInviter = strings.TrimSpace(inv.FromUserID)
		if len(removedBots) > 0 {
			removedCollabID = inv.ID
		}
	case "reject", CollabRejected:
		if inv.Status != CollabPending {
			return *inv, nil
		}
		inv.Status = CollabRejected
		inv.SharedBotIDs = nil
	case "ignore", CollabIgnored:
		if inv.Status != CollabPending {
			return *inv, nil
		}
		inv.Status = CollabIgnored
		inv.SharedBotIDs = nil
	default:
		return CollabInvite{}, ErrInvalidInput
	}
	inv.UpdatedAt = now
	if inv.FromUserID != "" {
		sweepDeadRoomMembers(&rec, inv.FromUserID)
	}
	if err := s.save(ctx, tenantID, rec); err != nil {
		return CollabInvite{}, err
	}
	return *inv, nil
}

func (s *Service) DeleteCollabInvite(ctx context.Context, tenantID, userID, inviteID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	userID, inviteID = strings.TrimSpace(userID), strings.TrimSpace(inviteID)
	refreshInviter := ""
	deletedCollabID := ""
	defer func() {
		if deletedCollabID != "" {
			s.ClearCollabDesktopGrantsForCollab(ctx, tenantID, deletedCollabID, "collab_deleted")
			if repo := s.collabMatchRepo(); repo != nil {
				_ = repo.DeleteCapabilityProfilesForCollab(ctx, tenantID, deletedCollabID)
			}
		}
		if refreshInviter != "" {
			s.refreshBotTeamMetadataNow(tenantID, refreshInviter)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	out := make([]*CollabInvite, 0, len(rec.Collabs))
	removed := false
	var victim *CollabInvite
	for _, inv := range rec.Collabs {
		if inv == nil {
			continue
		}
		if inv.ID == inviteID && (inv.FromUserID == userID || inv.ToUserID == userID) {
			removed = true
			victim = inv
			deletedCollabID = inv.ID
			continue
		}
		out = append(out, inv)
	}
	if !removed {
		return ErrNotFound
	}
	rec.Collabs = out
	if victim != nil && victim.FromUserID != "" {
		sweepDeadRoomMembers(&rec, victim.FromUserID)
		if victim.Status == CollabAccepted {
			refreshInviter = strings.TrimSpace(victim.FromUserID)
		}
	}
	dropCollabScopedState(&rec, inviteID)
	return s.save(ctx, tenantID, rec)
}

// dropCollabScopedState removes everything stamped with a deleted
// collaboration id: its mailbox notes could otherwise keep waking a guest bot
// after the invitation is gone, and its read stamps would linger forever.
func dropCollabScopedState(rec *record, inviteID string) {
	if rec == nil || inviteID == "" {
		return
	}
	if len(rec.CrossNotes) > 0 {
		kept := make([]BotCrossNote, 0, len(rec.CrossNotes))
		for _, n := range rec.CrossNotes {
			if strings.TrimSpace(n.CollabID) == inviteID {
				continue
			}
			kept = append(kept, n)
		}
		rec.CrossNotes = kept
	}
	for key := range rec.CollabThreadSeen {
		parts := strings.SplitN(key, "|", 3)
		if len(parts) == 3 && strings.TrimSpace(parts[1]) == inviteID {
			delete(rec.CollabThreadSeen, key)
		}
	}
	for key := range rec.CollabSeqs {
		parts := strings.SplitN(key, "|", 2)
		if len(parts) == 2 && strings.TrimSpace(parts[0]) == inviteID {
			delete(rec.CollabSeqs, key)
		}
	}
}

// dropBotFromCollabs removes a deleted bot from every collaboration it was
// shared in, forgets that bot's thread read stamps and sequence counters, and
// drops its collaboration notes. This covers both a shared guest bot and an
// inviter's own bot: either side's notes would otherwise keep pointing at a
// bot that no longer exists (waking the other mailbox and failing replies).
func dropBotFromCollabs(rec *record, botID string) {
	if rec == nil || strings.TrimSpace(botID) == "" {
		return
	}
	botID = strings.TrimSpace(botID)
	var inviters []string
	for _, inv := range rec.Collabs {
		if inv == nil {
			continue
		}
		kept := make([]string, 0, len(inv.SharedBotIDs))
		removed := false
		for _, id := range inv.SharedBotIDs {
			if strings.TrimSpace(id) == botID {
				removed = true
				continue
			}
			kept = append(kept, id)
		}
		if !removed {
			continue
		}
		if len(kept) == 0 {
			inv.SharedBotIDs = nil
		} else {
			inv.SharedBotIDs = kept
		}
		if owner := strings.TrimSpace(inv.FromUserID); owner != "" {
			inviters = append(inviters, owner)
		}
	}
	if len(rec.CrossNotes) > 0 {
		kept := make([]BotCrossNote, 0, len(rec.CrossNotes))
		for _, n := range rec.CrossNotes {
			if strings.TrimSpace(n.CollabID) != "" &&
				(strings.TrimSpace(n.From) == botID || strings.TrimSpace(n.Target) == botID) {
				continue
			}
			kept = append(kept, n)
		}
		rec.CrossNotes = kept
	}
	for key := range rec.CollabThreadSeen {
		parts := strings.SplitN(key, "|", 3)
		if len(parts) == 3 && strings.TrimSpace(parts[2]) == botID {
			delete(rec.CollabThreadSeen, key)
		}
	}
	for key := range rec.CollabSeqs {
		parts := strings.SplitN(key, "|", 2)
		if len(parts) == 2 && strings.TrimSpace(parts[1]) == botID {
			delete(rec.CollabSeqs, key)
		}
	}
	for _, owner := range inviters {
		sweepDeadRoomMembers(rec, owner)
	}
}

// CollabNotesByOwner lists, per recipient account, the stored collaboration
// messages of one invitation. When guestBotIDs are given only the threads of
// those guest bots are listed; no ids means every thread of the invitation.
// The HTTP layer uses it to settle the bell rows raised for messages that are
// being deleted or whose thread is no longer shared.
func (s *Service) CollabNotesByOwner(ctx context.Context, tenantID, inviteID string, guestBotIDs ...string) (map[string][]string, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	if inviteID == "" {
		return nil, ErrInvalidInput
	}
	onlyBots := map[string]bool{}
	for _, id := range guestBotIDs {
		if id = strings.TrimSpace(id); id != "" {
			onlyBots[id] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, n := range rec.CrossNotes {
		if strings.TrimSpace(n.CollabID) != inviteID || strings.TrimSpace(n.Topic) != "collab" {
			continue
		}
		if len(onlyBots) > 0 && !onlyBots[strings.TrimSpace(n.From)] && !onlyBots[strings.TrimSpace(n.Target)] {
			continue
		}
		owner, id := strings.TrimSpace(n.Owner), strings.TrimSpace(n.ID)
		if owner == "" || id == "" {
			continue
		}
		out[owner] = append(out[owner], id)
	}
	return out, nil
}

// CollabSharedBotNotes lists, per recipient account, the stored collaboration
// messages sent by or addressed to botID. Deleting the bot drops those notes
// with dropBotFromCollabs whether it was a shared guest bot or an inviter's
// own bot, so the HTTP layer settles the bell rows raised for them instead of
// leaving notices for a deleted bot.
func (s *Service) CollabSharedBotNotes(ctx context.Context, tenantID, botID string) (map[string][]string, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, n := range rec.CrossNotes {
		if strings.TrimSpace(n.CollabID) == "" {
			continue
		}
		if strings.TrimSpace(n.From) != botID && strings.TrimSpace(n.Target) != botID {
			continue
		}
		owner, id := strings.TrimSpace(n.Owner), strings.TrimSpace(n.ID)
		if owner == "" || id == "" {
			continue
		}
		out[owner] = append(out[owner], id)
	}
	return out, nil
}

// GetCollabInvite reads one invitation for notification bookkeeping.
func (s *Service) GetCollabInvite(ctx context.Context, tenantID, inviteID string) (CollabInvite, error) {
	if s == nil {
		return CollabInvite{}, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return CollabInvite{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil {
		return CollabInvite{}, ErrNotFound
	}
	return *inv, nil
}

// SendCollabMessage carries one collaboration message. From the inviter side it
// goes to a shared guest bot of the invitee; from the invitee side a shared bot
// answers back to one of the inviter's bots. Every note is stamped with the
// collaboration id so it cannot be relayed outside.
func (s *Service) SendCollabMessage(ctx context.Context, tenantID, userID, inviteID, fromBotID, toBotID, text, clientMessageID string) (BotCrossNote, error) {
	return s.SendCollabMessageWithFiles(ctx, tenantID, userID, inviteID, fromBotID, toBotID, text, clientMessageID, nil)
}

// SendCollabMessageWithFiles carries one collaboration message along with
// optional attached mail files. Files are delivered best-effort onto the
// receiving bot's materials folder when woken.
func (s *Service) SendCollabMessageWithFiles(ctx context.Context, tenantID, userID, inviteID, fromBotID, toBotID, text, clientMessageID string, files []BotMailFile) (BotCrossNote, error) {
	if s == nil {
		return BotCrossNote{}, ErrSettingsUnavailable
	}
	userID, inviteID = strings.TrimSpace(userID), strings.TrimSpace(inviteID)
	fromBotID, toBotID = strings.TrimSpace(fromBotID), strings.TrimSpace(toBotID)
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > collabTextMax {
		text = string(r[:collabTextMax])
	}
	clientMessageID = strings.TrimSpace(clientMessageID)
	if r := []rune(clientMessageID); len(r) > 160 {
		clientMessageID = string(r[:160])
	}
	cleanedFiles := cleanMailFiles(files)
	if text == "" && len(cleanedFiles) > 0 {
		text = "请查收附件。"
	}
	if userID == "" || inviteID == "" || text == "" {
		return BotCrossNote{}, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || (inv.FromUserID != userID && inv.ToUserID != userID) {
		s.mu.Unlock()
		return BotCrossNote{}, ErrNotFound
	}
	var (
		senderBot string
		targetBot string
		fromLabel string
	)
	if inv.FromUserID == userID {
		// Inviter -> invitee's shared bot.
		if fromBotID == "" {
			fromBotID = primaryBotID(rec, userID)
		}
		if fromBotID != "" && !botOwned(rec.Bots, userID, fromBotID) {
			s.mu.Unlock()
			return BotCrossNote{}, ErrNoSuchBot
		}
		targetBot = toBotID
		if targetBot == "" && len(inv.SharedBotIDs) > 0 {
			targetBot = inv.SharedBotIDs[0]
		}
		if !collabHasBot(inv, targetBot) {
			s.mu.Unlock()
			return BotCrossNote{}, ErrNoSuchBot
		}
		senderBot = fromBotID
		fromLabel = firstNonEmptyString(inv.FromContact, userID)
	} else {
		// Invitee's shared bot -> one of the inviter's bots.
		if !collabHasBot(inv, fromBotID) {
			s.mu.Unlock()
			return BotCrossNote{}, ErrNoSuchBot
		}
		targetBot = toBotID
		if targetBot == "" {
			targetBot = primaryBotID(rec, inv.FromUserID)
		}
		if targetBot == "" || !botOwned(rec.Bots, inv.FromUserID, targetBot) {
			s.mu.Unlock()
			return BotCrossNote{}, ErrNoSuchBot
		}
		senderBot = fromBotID
		fromLabel = collabBotName(rec, fromBotID) + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
	}
	// A retried send with the same client message id returns the stored note
	// instead of adding a second bubble.
	note, changed, wake := appendCollabNoteLocked(&rec, inv, userID, senderBot, targetBot, fromLabel, text, clientMessageID, "", "", s.now(), collabNoteMeta{files: cleanedFiles})
	if changed {
		if err := s.save(ctx, tenantID, rec); err != nil {
			s.mu.Unlock()
			return BotCrossNote{}, err
		}
	}
	s.mu.Unlock()
	if changed && wake != "" {
		s.kickDispatch(tenantID, wake)
	}
	return note, nil
}

// CollabThreadMessage is one clean line of a collaboration conversation for
// the MBot web thread. The stored mailbox note carries prompt framing; the web
// thread shows only the words the person or bot wrote.
type CollabThreadMessage struct {
	ID        string        `json:"id"`
	NoteID    string        `json:"note_id,omitempty"`
	Role      string        `json:"role"` // user | assistant, relative to the viewer
	Content   string        `json:"content"`
	From      string        `json:"from"`
	At        string        `json:"at"`
	Seq       int           `json:"seq"`
	Files     []BotMailFile `json:"files,omitempty"`
	Artifacts []string      `json:"artifacts,omitempty"`
}

// CollabThreadStatus reports whether the guest bot is currently queued or
// executing the latest collaboration command.
type CollabThreadStatus struct {
	State         string `json:"state"` // idle | queued | running
	ActiveRunID   string `json:"active_run_id,omitempty"`
	PendingNoteID string `json:"pending_note_id,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// CollabDisplayText strips the mailbox prompt framing from a stored
// collaboration note so a thread or a bell preview shows only the words the
// person or bot wrote.
func CollabDisplayText(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "[协作消息 / collaboration] 来自 ") {
		if i := strings.Index(text, "："); i >= 0 {
			text = text[i+len("："):]
		}
	}
	if j := strings.Index(text, "\n（安全规则"); j >= 0 {
		text = text[:j]
	}
	return strings.TrimSpace(text)
}

// ListCollabMessages returns the collaboration thread for one guest bot as the
// viewer sees it. The inviter sees their own bots and the guest bot's answers;
// the invitee sees the guest bot's words as their own side. Only notes stamped
// with this collaboration id are ever read, so the thread cannot pick up
// unrelated cross-bot traffic.
func (s *Service) ListCollabMessages(ctx context.Context, tenantID, userID, inviteID, botID string) ([]CollabThreadMessage, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	userID, inviteID, botID = strings.TrimSpace(userID), strings.TrimSpace(inviteID), strings.TrimSpace(botID)
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || (inv.FromUserID != userID && inv.ToUserID != userID) {
		return nil, ErrNotFound
	}
	if botID == "" && len(inv.SharedBotIDs) > 0 {
		botID = inv.SharedBotIDs[0]
	}
	if botID == "" {
		return []CollabThreadMessage{}, nil
	}
	// A bot the invitee no longer shares (re-accepted with a different
	// selection) is not part of the collaboration: its old thread stays closed
	// to both sides instead of leaking under the invitation id.
	if !collabHasBot(inv, botID) {
		return nil, ErrNoSuchBot
	}
	out := []CollabThreadMessage{}
	for _, n := range rec.CrossNotes {
		if n.CollabID != inv.ID || n.Topic != "collab" {
			continue
		}
		fromInviter := n.FromUser == inv.FromUserID && n.Target == botID
		fromGuest := n.From == botID
		if !fromInviter && !fromGuest {
			continue
		}
		mine := false
		if userID == inv.FromUserID {
			mine = fromInviter
		} else {
			mine = fromGuest
		}
		role := "assistant"
		if mine {
			role = "user"
		}
		seq := n.CollabSeq
		if seq <= 0 {
			// Notes written before CollabSeq existed fall back to their
			// position, matching how existing threads were numbered.
			seq = len(out) + 1
		}
		out = append(out, CollabThreadMessage{
			ID:        firstNonEmptyString(strings.TrimSpace(n.ClientID), n.ID),
			NoteID:    n.ID,
			Role:      role,
			Content:   CollabDisplayText(n.Text),
			From:      n.From,
			At:        n.CreatedAt,
			Seq:       seq,
			Files:     n.Files,
			Artifacts: n.Artifacts,
		})
	}
	return out, nil
}

// GetCollabThreadStatus reports whether the guest bot in this accepted
// collaboration thread is currently queued or running the latest command.
func (s *Service) GetCollabThreadStatus(ctx context.Context, tenantID, userID, inviteID, botID string) (CollabThreadStatus, error) {
	idle := CollabThreadStatus{State: "idle"}
	if s == nil {
		return idle, ErrSettingsUnavailable
	}
	userID, inviteID, botID = strings.TrimSpace(userID), strings.TrimSpace(inviteID), strings.TrimSpace(botID)
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return idle, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || (inv.FromUserID != userID && inv.ToUserID != userID) {
		return idle, ErrNotFound
	}
	if botID == "" && len(inv.SharedBotIDs) > 0 {
		botID = inv.SharedBotIDs[0]
	}
	if botID == "" || !collabHasBot(inv, botID) {
		return idle, ErrNoSuchBot
	}
	now := s.now()
	var latest *BotCrossNote
	for i := len(rec.CrossNotes) - 1; i >= 0; i-- {
		n := &rec.CrossNotes[i]
		if n.CollabID != inv.ID || n.Topic != "collab" {
			continue
		}
		if (n.FromUser == inv.FromUserID && n.Target == botID) || n.From == botID {
			latest = n
			break
		}
	}
	if latest == nil || latest.FromUser != inv.FromUserID || latest.Target != botID {
		return idle, nil
	}
	if created, perr := time.Parse(time.RFC3339, latest.CreatedAt); perr == nil && now.Sub(created) > dispatchMaxAge {
		return idle, nil
	}
	if strings.TrimSpace(latest.WakeRunID) != "" || strings.TrimSpace(latest.WokenAt) != "" {
		return CollabThreadStatus{
			State:         "running",
			ActiveRunID:   strings.TrimSpace(latest.WakeRunID),
			PendingNoteID: latest.ID,
			UpdatedAt:     firstNonEmptyString(latest.WokenAt, latest.CreatedAt),
		}, nil
	}
	return CollabThreadStatus{
		State:         "queued",
		PendingNoteID: latest.ID,
		UpdatedAt:     latest.CreatedAt,
	}, nil
}

// CanSendCollabMessage validates that userID may post a collaboration message
// in inviteID between fromBotID and toBotID before callers persist any
// uploaded attachment bytes to disk.
func (s *Service) CanSendCollabMessage(ctx context.Context, tenantID, userID, inviteID, fromBotID, toBotID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	userID, inviteID = strings.TrimSpace(userID), strings.TrimSpace(inviteID)
	fromBotID, toBotID = strings.TrimSpace(fromBotID), strings.TrimSpace(toBotID)
	if userID == "" || inviteID == "" {
		return ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || (inv.FromUserID != userID && inv.ToUserID != userID) {
		return ErrNotFound
	}
	if inv.FromUserID == userID {
		if fromBotID == "" {
			fromBotID = primaryBotID(rec, userID)
		}
		if fromBotID != "" && !botOwned(rec.Bots, userID, fromBotID) {
			return ErrNoSuchBot
		}
		targetBot := toBotID
		if targetBot == "" && len(inv.SharedBotIDs) > 0 {
			targetBot = inv.SharedBotIDs[0]
		}
		if !collabHasBot(inv, targetBot) {
			return ErrNoSuchBot
		}
		return nil
	}
	if !collabHasBot(inv, fromBotID) {
		return ErrNoSuchBot
	}
	targetBot := toBotID
	if targetBot == "" {
		targetBot = primaryBotID(rec, inv.FromUserID)
	}
	if targetBot == "" || !botOwned(rec.Bots, inv.FromUserID, targetBot) {
		return ErrNoSuchBot
	}
	return nil
}

// ReadCollabMailFile returns a file attached to a message in an accepted
// collaboration thread, strictly scoped to that collaboration boundary.
func (s *Service) ReadCollabMailFile(ctx context.Context, tenantID, userID, inviteID, botID, noteID, name string) (BotMailFile, []byte, error) {
	f, data, _, err := s.ReadCollabMailFileWithOwner(ctx, tenantID, userID, inviteID, botID, noteID, name)
	return f, data, err
}

// ReadCollabMailFileWithOwner returns a file attached to a collaboration
// message along with the user ID that sent the message (used to resolve Ref
// files stored under the sender's owner namespace).
func (s *Service) ReadCollabMailFileWithOwner(ctx context.Context, tenantID, userID, inviteID, botID, noteID, name string) (BotMailFile, []byte, string, error) {
	if s == nil {
		return BotMailFile{}, nil, "", ErrSettingsUnavailable
	}
	userID, inviteID, botID = strings.TrimSpace(userID), strings.TrimSpace(inviteID), strings.TrimSpace(botID)
	noteID, name = strings.TrimSpace(noteID), strings.TrimSpace(name)
	if userID == "" || inviteID == "" || noteID == "" || name == "" {
		return BotMailFile{}, nil, "", ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return BotMailFile{}, nil, "", err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || (inv.FromUserID != userID && inv.ToUserID != userID) {
		return BotMailFile{}, nil, "", ErrNotFound
	}
	if botID == "" && len(inv.SharedBotIDs) > 0 {
		botID = inv.SharedBotIDs[0]
	}
	if botID == "" || !collabHasBot(inv, botID) {
		return BotMailFile{}, nil, "", ErrNoSuchBot
	}
	for _, n := range rec.CrossNotes {
		if n.CollabID != inv.ID || n.Topic != "collab" {
			continue
		}
		if n.ID != noteID && n.ClientID != noteID {
			continue
		}
		if n.From != botID && n.Target != botID {
			continue
		}
		for _, f := range n.Files {
			if f.Name != name && f.SHA != name {
				continue
			}
			if f.Ref != "" {
				owner := strings.TrimSpace(n.FromUser)
				if owner == "" {
					owner = userID
				}
				return f, nil, owner, nil
			}
			sha := mailFileSHA(f.SHA)
			if sha == "" {
				return BotMailFile{}, nil, "", ErrNotFound
			}
			data, rerr := os.ReadFile(filepath.Join(s.mailFileDir(tenantID), sha))
			if rerr != nil {
				return BotMailFile{}, nil, "", ErrNotFound
			}
			return f, data, strings.TrimSpace(n.FromUser), nil
		}
	}
	return BotMailFile{}, nil, "", ErrNotFound
}

const (
	collabWakeUnstartedLine     = "这次没能启动协作机器人回答，请稍后再试一次。"
	collabWakeNodeOfflineLine   = "对方协作机器人所在的节点当前离线，暂时无法回答，请稍后再试。"
	collabWakeNodeMissingLine   = "对方协作机器人绑定的节点不可用（缺少 srv），暂时无法回答，请联系对方重新绑定节点或切回云端。"
	collabWakeEnvUnavailable    = "对方协作机器人的运行环境尚未就绪，暂时无法回答，请稍后再试。"
	collabWakeNotConfiguredLine = "对方协作机器人尚未配置模型服务，暂时无法回答。"
	collabWakeTimeoutLine       = "对方协作机器人响应超时，请稍后再试。"
)

func isNodeMissingSrvErr(cause error) bool {
	return cause != nil && errors.Is(cause, ErrSrv) && strings.Contains(cause.Error(), "还没有 srv")
}

func isNonRetryableCollabWakeErr(cause error) bool {
	return isNodeMissingSrvErr(cause) ||
		errors.Is(cause, ErrBotComputerUnavailable) ||
		errors.Is(cause, ErrCloudDesktopUnassigned) ||
		errors.Is(cause, ErrNotConfigured)
}

func collabWakeUnstartedText(cause error) string {
	switch {
	case isNodeMissingSrvErr(cause):
		return collabWakeNodeMissingLine
	case errors.Is(cause, ErrNodeOffline):
		return collabWakeNodeOfflineLine
	case errors.Is(cause, ErrBotComputerUnavailable), errors.Is(cause, ErrCloudDesktopUnassigned):
		return collabWakeEnvUnavailable
	case errors.Is(cause, ErrNotConfigured):
		return collabWakeNotConfiguredLine
	case errors.Is(cause, context.DeadlineExceeded):
		return collabWakeTimeoutLine
	default:
		return collabWakeUnstartedLine
	}
}

// noteCollabWakeCouldNotStart posts a single fallback failure line back into
// the collaboration thread when an xcollab- wake exhausted its admit retries
// without producing a run, so the collaborator is never left waiting forever.
func (s *Service) noteCollabWakeCouldNotStart(tenantID, userID string, job dispatchJob, cause error) {
	if s == nil || len(job.noteIDs) == 0 || strings.TrimSpace(job.botID) == "" {
		return
	}
	log.Printf("[botmgmt] collab wake could not start tenant=%s user=%s bot=%s key=%s err=%v", tenantID, userID, job.botID, job.key, cause)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return
	}
	var src *BotCrossNote
	for _, id := range job.noteIDs {
		if n := findCrossNote(rec.CrossNotes, id); n != nil && n.CollabID != "" && n.Topic == "collab" {
			src = n
			break
		}
	}
	if src == nil {
		s.mu.Unlock()
		return
	}
	inv := findCollabInvite(rec, src.CollabID)
	if inv == nil || inv.Status != CollabAccepted || inv.ToUserID != userID || !collabHasBot(inv, job.botID) {
		s.mu.Unlock()
		return
	}
	if inv.IsCrossHub() {
		invCopy := *inv
		srcCopy := *src
		fromLabel := collabBotName(rec, job.botID) + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
		s.mu.Unlock()
		emitCrossHubCollabReport(ctx, tenantID, invCopy, job.botID, srcCopy.From, fromLabel, srcCopy.ID, "blocked", "failed", collabWakeUnstartedText(cause))
		return
	}
	targetBot := strings.TrimSpace(src.From)
	if targetBot == "" || !botOwned(rec.Bots, inv.FromUserID, targetBot) {
		targetBot = primaryBotID(rec, inv.FromUserID)
	}
	if targetBot == "" {
		s.mu.Unlock()
		return
	}
	fromLabel := collabBotName(rec, job.botID) + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
	_, changed, _ := appendCollabNoteLocked(&rec, inv, userID, job.botID, targetBot, fromLabel, collabWakeUnstartedText(cause), "", "collab-unstarted-"+src.ID, src.ID, s.now(), collabNoteMeta{state: "failed"})
	if changed {
		_ = s.save(ctx, tenantID, rec)
	}
	s.mu.Unlock()
}

// reportCollabWakeRunEnd ensures a finished xcollab- wake always produces a
// visible answer in the collaboration thread: if the guest bot already called
// notify_main to reply, it does nothing; otherwise it posts the run's final
// reply text (and any generated ReplyFiles) back into the collaboration.
func (s *Service) reportCollabWakeRunEnd(tenantID, userID, botID, runID, status string, reply Reply, runErr error) {
	if s == nil || strings.TrimSpace(runID) == "" || strings.TrimSpace(botID) == "" {
		return
	}
	if runErr == nil && desktopTaskOutcome(reply.TaskOutcome) == "running" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	userID = strings.TrimSpace(userID)
	runID = strings.TrimSpace(runID)

	// Prepare any ReplyFiles off s.mu so disk I/O (including pruneMailFiles)
	// never stalls other tenants waiting on the service mutex.
	state := "completed"
	text := strings.TrimSpace(firstNonEmptyString(reply.SendToUser, reply.Text))
	if strings.EqualFold(text, "NO_UPDATE") {
		text = ""
	}
	if runErr != nil || status == "failed" || status == "error" {
		if isDesktopInfraUnreadableFailure(text, runErr) {
			return
		}
		state = "failed"
		text = "失败：" + firstNonEmptyString(text, fmt.Sprint(runErr))
	} else if reply.Handoff || strings.TrimSpace(reply.AskUserQuestion) != "" || strings.TrimSpace(reply.AttentionReason) != "" {
		state = "waiting_human"
		text = firstNonEmptyString(strings.TrimSpace(reply.AskUserQuestion), strings.TrimSpace(reply.AttentionReason), text, "需要确认后继续处理。")
	}

	hasPendingCollab := func(rec record) (*BotCrossNote, *CollabInvite, string) {
		var src *BotCrossNote
		for i := len(rec.CrossNotes) - 1; i >= 0; i-- {
			n := &rec.CrossNotes[i]
			if n.Owner == userID && n.Target == botID && n.Topic == "collab" && n.CollabID != "" && strings.TrimSpace(n.WakeRunID) == runID {
				src = n
				break
			}
		}
		if src == nil {
			return nil, nil, ""
		}
		inv := findCollabInvite(rec, src.CollabID)
		if inv == nil || inv.Status != CollabAccepted || inv.ToUserID != userID || !collabHasBot(inv, botID) {
			return nil, nil, ""
		}
		for _, n := range rec.CrossNotes {
			if n.CollabID != inv.ID || n.Topic != "collab" || n.From != botID {
				continue
			}
			if n.ReplyTo == src.ID || n.CreatedAt > src.CreatedAt {
				return nil, nil, ""
			}
		}
		targetBot := strings.TrimSpace(src.From)
		if targetBot == "" || !botOwned(rec.Bots, inv.FromUserID, targetBot) {
			targetBot = primaryBotID(rec, inv.FromUserID)
		}
		if targetBot == "" {
			return nil, nil, ""
		}
		return src, inv, targetBot
	}

	// Quick pre-check before touching disk for ReplyFiles.
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return
	}
	src, _, _ := hasPendingCollab(rec)
	s.mu.Unlock()
	if src == nil {
		return
	}

	var mailFiles []BotMailFile
	var arts []string
	for _, rf := range reply.Files {
		name := strings.TrimSpace(rf.Name)
		if name != "" && len(arts) < 10 {
			arts = append(arts, name)
		}
		if len(mailFiles) >= mailFilesPerNote || strings.TrimSpace(rf.Data) == "" {
			continue
		}
		if raw, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(rf.Data)); derr == nil && len(raw) > 0 && len(raw) <= mailFileMax {
			if stored, serr := s.StoreBotMailFile(tenantID, name, rf.MIME, raw); serr == nil {
				mailFiles = append(mailFiles, stored)
			}
		}
	}
	if text == "" {
		if len(mailFiles) > 0 {
			text = "已完成，附上了结果文件。"
		} else if strings.TrimSpace(src.ReplyTo) != "" {
			// A silent reply-only wake (e.g. NO_UPDATE) must not bounce a
			// generic completion line back to the collaborator.
			return
		} else {
			text = "任务已完成。"
		}
	}

	// Re-load and re-check under s.mu in case notify_main replied while files were being saved.
	s.mu.Lock()
	rec, err = s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return
	}
	src, inv, targetBot := hasPendingCollab(rec)
	if src == nil {
		s.mu.Unlock()
		return
	}
	shouldWake := strings.TrimSpace(src.Order) != ""
	srcID := src.ID
	invCopy := *inv
	fromLabel := collabBotName(rec, botID) + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
	mailFiles, arts = collabRunDeliveredFilesLocked(rec, userID, botID, runID, mailFiles, arts)
	_, changed, wake := appendCollabNoteLocked(&rec, inv, userID, botID, targetBot, fromLabel, text, "", "collab-run-"+runID, srcID, s.now(), collabNoteMeta{
		files:     mailFiles,
		artifacts: arts,
		state:     state,
	})
	if changed {
		if err := s.save(ctx, tenantID, rec); err != nil {
			s.mu.Unlock()
			return
		}
	}
	s.mu.Unlock()
	if changed && invCopy.IsCrossHub() {
		topic := "done"
		if state == "failed" || state == "waiting_human" {
			topic = "blocked"
		}
		emitCrossHubCollabReport(ctx, tenantID, invCopy, botID, targetBot, fromLabel, srcID, topic, state, text)
	}
	if changed && wake != "" && shouldWake {
		// If this was a bot-to-bot delegated task, wake the inviter's bot to receive the result.
		s.kickDispatch(tenantID, wake)
	}
}

func collabHasBot(inv *CollabInvite, botID string) bool {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false
	}
	for _, id := range inv.SharedBotIDs {
		if id == botID {
			return true
		}
	}
	return false
}

// collabMailNote reports whether a mailbox item is a cross-user collaboration
// message. Hub wakes the target bot directly (even while its GUI is reading
// the primary mailbox) and the GUI leaves it unacked.
func collabMailNote(n BotCrossNote) bool {
	if !mailboxKinds[n.Kind] {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(n.Topic), "collab") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(n.Text), "[协作消息 / collaboration]")
}

// collabNoteDeliverable reports whether a stored collaboration note may still
// reach a mailbox: its invitation must be accepted and the guest bot of its
// thread must still be shared. Once the invitee stops sharing a bot, the
// messages left in its mailbox must not wake it under that invitation.
func collabNoteDeliverable(rec record, n BotCrossNote) bool {
	if strings.TrimSpace(n.CollabID) == "" {
		return true
	}
	inv := findCollabInvite(rec, n.CollabID)
	if inv == nil || inv.Status != CollabAccepted {
		return false
	}
	guestBot := strings.TrimSpace(collabNoteGuestBot(n, *inv))
	if guestBot == "" || !collabHasBot(inv, guestBot) || !botOwned(rec.Bots, inv.ToUserID, guestBot) {
		return false
	}
	if strings.TrimSpace(n.Topic) != "collab" {
		return true
	}
	inviterBot := strings.TrimSpace(n.From)
	if strings.TrimSpace(n.FromUser) == strings.TrimSpace(inv.ToUserID) {
		inviterBot = strings.TrimSpace(n.Target)
	}
	return inviterBot != "" && botOwned(rec.Bots, inv.FromUserID, inviterBot)
}

// collabRunIDFromKey extracts the run ID from a MaClawSrv cross-note key such
// as "<instanceID>|<runID>:<hash>" or "collab-run-<runID>".
func collabRunIDFromKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	if strings.HasPrefix(k, "collab-run-") {
		return strings.TrimSpace(strings.TrimPrefix(k, "collab-run-"))
	}
	if _, afterPipe, ok := strings.Cut(k, "|"); ok {
		if runID, _, hasColon := strings.Cut(afterPipe, ":"); hasColon {
			return strings.TrimSpace(runID)
		}
		return strings.TrimSpace(afterPipe)
	}
	return ""
}

// collabWakeRunIDForReply looks up the WakeRunID of the collaboration wake
// note that a guest bot is replying to.
func collabWakeRunIDForReply(rec record, ownerUserID, botID, collabID, replyTo string) string {
	replyTo = strings.TrimSpace(replyTo)
	for i := len(rec.CrossNotes) - 1; i >= 0; i-- {
		n := rec.CrossNotes[i]
		if n.Owner != ownerUserID || n.Target != botID || n.CollabID != collabID || n.Topic != "collab" {
			continue
		}
		if replyTo != "" && n.ID != replyTo {
			continue
		}
		if rid := strings.TrimSpace(n.WakeRunID); rid != "" {
			return rid
		}
	}
	return ""
}

// collabRunDeliveredFilesLocked bridges files delivered via say (e.g.
// bot_generate_pdf or desktop action=deliver) during the same collaboration
// wake runID onto the collaboration reply note, so the inviter sees and can
// download generated PDFs/files directly in the collaboration chat.
func collabRunDeliveredFilesLocked(rec record, ownerUserID, botID, runID string, existing []BotMailFile, existingArts []string) ([]BotMailFile, []string) {
	files := append([]BotMailFile(nil), existing...)
	arts := append([]string(nil), existingArts...)
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return files, arts
	}
	seenFile := make(map[string]bool, len(files))
	fileKey := func(f BotMailFile) string {
		if ref := strings.TrimSpace(f.Ref); ref != "" {
			return "ref:" + ref
		}
		if sha := strings.TrimSpace(f.SHA); sha != "" {
			return "sha:" + sha
		}
		return "name:" + strings.TrimSpace(f.Name)
	}
	for _, f := range files {
		seenFile[fileKey(f)] = true
	}
	seenArt := make(map[string]bool, len(arts))
	for _, a := range arts {
		seenArt[strings.TrimSpace(a)] = true
	}
	for _, n := range rec.CrossNotes {
		if n.Owner != ownerUserID || n.From != botID || n.Target != "human" || n.Kind != "say" || len(n.Files) == 0 {
			continue
		}
		if collabRunIDFromKey(n.Key) != runID {
			continue
		}
		for _, f := range n.Files {
			fk := fileKey(f)
			if fk == "name:" || seenFile[fk] {
				continue
			}
			if len(files) < mailFilesPerNote {
				files = append(files, f)
				seenFile[fk] = true
			}
			if name := strings.TrimSpace(f.Name); name != "" && !seenArt[name] && len(arts) < 10 {
				arts = append(arts, name)
				seenArt[name] = true
			}
		}
	}
	return files, arts
}
