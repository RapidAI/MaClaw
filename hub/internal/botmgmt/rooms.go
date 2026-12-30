package botmgmt

import (
	"context"
	"os"
	"sort"
	"strings"
	"time"
)

// BotRoom is a group conversation between the person and some of their
// bots. Attention per member: "all" (wake on every message), "mentions"
// (only when @named; the default for sub-bots) or "off".
type BotRoom struct {
	ID        string            `json:"id"`
	Owner     string            `json:"owner"`
	Name      string            `json:"name"`
	Members   []string          `json:"members"`
	Attention map[string]string `json:"attention,omitempty"`
	// MemberLabels is a view-only map of member bot id to display name. Guest
	// bots from an accepted collaboration show as "原bot名#被邀请方用户id".
	MemberLabels map[string]string `json:"member_labels,omitempty"`
	CreatedAt    string            `json:"created_at"`
}

// dropBotFromRooms takes a deleted bot id out of this person's rooms.
// A room whose members are all gone is removed, so a later message does
// not address that id.
func dropBotFromRooms(rec *record, userID, _ string) {
	sweepDeadRoomMembers(rec, userID)
}

// sweepDeadRoomMembers drops member ids that are not this person's bots.
// A room with no bot left is removed. Other owners' rooms stay.
func sweepDeadRoomMembers(rec *record, userID string) bool {
	if rec == nil || len(rec.Rooms) == 0 {
		return false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	changed := false
	for id, room := range rec.Rooms {
		if room == nil || room.Owner != userID {
			continue
		}
		members := make([]string, 0, len(room.Members))
		roomChanged := false
		for _, member := range room.Members {
			if collabParticipant(*rec, userID, member) {
				members = append(members, member)
				continue
			}
			roomChanged = true
			if room.Attention != nil {
				delete(room.Attention, member)
			}
		}
		if !roomChanged {
			continue
		}
		changed = true
		if len(members) == 0 {
			delete(rec.Rooms, id)
			continue
		}
		room.Members = members
	}
	return changed
}

// roomVisible is the room the person sees: members that are still their bots.
func roomVisible(rec record, userID string, room *BotRoom) (BotRoom, bool) {
	if room == nil || room.Owner != userID {
		return BotRoom{}, false
	}
	members := make([]string, 0, len(room.Members))
	labels := map[string]string{}
	for _, member := range room.Members {
		if !collabParticipant(rec, userID, member) {
			continue
		}
		members = append(members, member)
		name := collabBotName(rec, member)
		if name == "" {
			name = member
		}
		if inv := collabGuestInvite(rec, userID, member); inv != nil {
			name = name + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
		}
		labels[member] = name
	}
	if len(members) == 0 {
		return BotRoom{}, false
	}
	out := *room
	out.Members = members
	out.MemberLabels = labels
	if room.Attention != nil {
		att := map[string]string{}
		for id, value := range room.Attention {
			if collabParticipant(rec, userID, id) {
				att[id] = value
			}
		}
		out.Attention = att
	}
	return out, true
}

func (r *BotRoom) hasMember(bot string) bool {
	for _, m := range r.Members {
		if m == bot {
			return true
		}
	}
	return false
}

func roomOf(rec record, userID, id string) *BotRoom {
	id = strings.TrimPrefix(strings.TrimSpace(id), "room:")
	if r := rec.Rooms[id]; r != nil && r.Owner == userID {
		return r
	}
	return nil
}

// Rooms (S5). The person writes in a room; Hub wakes the members whose
// attention lets them hear it ("all", or "mentions" when @named). Each
// woken bot gets the message with the recent room transcript and a list of
// who already answered, and replies with say room=<id>; Say refuses a
// repeat. MACLAW_BOT_ROOMS=off turns rooms off.

const (
	roomsMax          = 20
	roomMembersMax    = 8
	roomTranscriptMax = 8
)

func botRoomsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_BOT_ROOMS"))) {
	case "off", "0", "false", "no":
		return false
	}
	return botSayEnabled()
}

// RoomInput creates or changes a room; nil fields stay unchanged.
type RoomInput struct {
	Name      *string           `json:"name"`
	Members   []string          `json:"members"`
	Attention map[string]string `json:"attention"`
}

var roomAttention = map[string]bool{"all": true, "mentions": true, "off": true}

func (r *BotRoom) attention(bot, primary string) string {
	if a := r.Attention[bot]; roomAttention[a] {
		return a
	}
	if bot == primary {
		return "all"
	}
	return "mentions"
}

func (s *Service) ListRooms(ctx context.Context, tenantID, userID string) ([]BotRoom, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := []BotRoom{}
	for _, r := range rec.Rooms {
		visible, ok := roomVisible(rec, userID, r)
		if ok {
			out = append(out, visible)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

// SaveRoom creates a room (id empty) or updates one.
func (s *Service) SaveRoom(ctx context.Context, tenantID, userID, id string, in RoomInput) (BotRoom, error) {
	if s == nil {
		return BotRoom{}, ErrSettingsUnavailable
	}
	if !botRoomsEnabled() {
		return BotRoom{}, ErrInvalidInput
	}
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return BotRoom{}, err
	}
	var r *BotRoom
	if id = strings.TrimSpace(id); id != "" {
		if r = roomOf(rec, userID, id); r == nil {
			return BotRoom{}, ErrNotFound
		}
	} else {
		n := 0
		for _, x := range rec.Rooms {
			if x.Owner == userID {
				n++
			}
		}
		if n >= roomsMax {
			return BotRoom{}, ErrInvalidInput
		}
		r = &BotRoom{ID: strings.Replace(newCrossNoteID(), "note_", "room_", 1), Owner: userID, CreatedAt: s.now().UTC().Format(time.RFC3339)}
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if r := []rune(name); len(r) > 60 {
			name = string(r[:60])
		}
		r.Name = name
	}
	if in.Members != nil {
		seen := map[string]bool{}
		members := []string{}
		for _, m := range in.Members {
			raw := strings.TrimSpace(m)
			id, rerr := resolveParticipantErr(rec, userID, raw)
			if rerr != nil {
				if guestID := resolveCollabGuestTarget(rec, userID, raw); guestID != "" {
					id, rerr = guestID, nil
				} else {
					return BotRoom{}, rerr
				}
			}
			if id == "" || (!botOwned(rec.Bots, userID, id) && collabGuestInvite(rec, userID, id) == nil) {
				return BotRoom{}, ErrNoSuchBot
			}
			if !seen[id] {
				seen[id] = true
				members = append(members, id)
			}
		}
		if len(members) == 0 || len(members) > roomMembersMax {
			return BotRoom{}, ErrInvalidInput
		}
		r.Members = members
	}
	if len(r.Members) == 0 {
		return BotRoom{}, ErrInvalidInput
	}
	for k, v := range in.Attention {
		rawKey := strings.TrimSpace(k)
		id, rerr := resolveParticipantErr(rec, userID, rawKey)
		if rerr != nil {
			if guestID := resolveCollabGuestTarget(rec, userID, rawKey); guestID != "" {
				id, rerr = guestID, nil
			} else {
				return BotRoom{}, rerr
			}
		}
		v = strings.ToLower(strings.TrimSpace(v))
		if !r.hasMember(id) || !roomAttention[v] {
			return BotRoom{}, ErrInvalidInput
		}
		if r.Attention == nil {
			r.Attention = map[string]string{}
		}
		r.Attention[id] = v
	}
	if r.Name == "" {
		r.Name = "群聊"
	}
	if rec.Rooms == nil {
		rec.Rooms = map[string]*BotRoom{}
	}
	rec.Rooms[r.ID] = r
	if err := s.save(ctx, tenantID, rec); err != nil {
		return BotRoom{}, err
	}
	if visible, ok := roomVisible(rec, userID, r); ok {
		return visible, nil
	}
	return *r, nil
}

func (s *Service) DeleteRoom(ctx context.Context, tenantID, userID, id string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	r := roomOf(rec, userID, id)
	if r == nil {
		return ErrNotFound
	}
	delete(rec.Rooms, r.ID)
	return s.save(ctx, tenantID, rec)
}

func isASCIIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// roomMentionsAll reports whether lowercased text contains a standalone @all / ＠all mention.
// Non-ASCII characters (e.g. "@all明天关机", "你好@all") count as boundaries, while
// email-like tokens (e.g. "foo@all") and longer words (e.g. "@alloy", "@all-team") do not.
func roomMentionsAll(low string) bool {
	for _, prefix := range []string{"@all", "＠all"} {
		offset := 0
		for offset < len(low) {
			idx := strings.Index(low[offset:], prefix)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(prefix)
			beforeOK := start == 0 || (!isASCIIIdentByte(low[start-1]) && low[start-1] != '.')
			afterOK := end == len(low) || !isASCIIIdentByte(low[end])
			if beforeOK && afterOK {
				return true
			}
			offset = end
		}
	}
	return false
}

// roomMentions returns the members @named in text (by name or id), or all
// members when text contains @all / ＠all.
func roomMentions(rec record, userID string, r *BotRoom, text string) map[string]bool {
	out := map[string]bool{}
	low := strings.ToLower(text)
	if roomMentionsAll(low) {
		for _, member := range r.Members {
			out[member] = true
		}
		return out
	}
	for _, b := range botsOwnedBy(rec.Bots, userID) {
		if !r.hasMember(b.ID) {
			continue
		}
		for _, h := range []string{b.Name, b.ID} {
			if h = strings.TrimSpace(h); h != "" && (strings.Contains(low, "@"+strings.ToLower(h)) || strings.Contains(low, "＠"+strings.ToLower(h))) {
				out[b.ID] = true
			}
		}
	}
	// Guest bots answer to their alias and to their own name.
	for _, member := range r.Members {
		inv := collabGuestInvite(rec, userID, member)
		if inv == nil {
			continue
		}
		name := collabBotName(rec, member)
		alias := name + "#" + firstNonEmptyString(inv.ToContact, inv.ToUserID)
		for _, h := range []string{name, alias, member} {
			if h = strings.TrimSpace(h); h != "" && (strings.Contains(low, "@"+strings.ToLower(h)) || strings.Contains(low, "＠"+strings.ToLower(h))) {
				out[member] = true
			}
		}
	}
	return out
}

// roomMailNote is a mailbox item that carries the person's own words from a
// group room. Topic "room" is what PostRoomMessage writes now. Older notes
// kept topic "task" and are recognized by the room- key or the "[群聊" lead,
// so a GUI that already stored them is not the only reader that can tell.
func roomMailNote(n BotCrossNote) bool {
	if !mailboxKinds[n.Kind] {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(n.Topic), "room") {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(n.Key), "room-") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(n.Text), "[群聊")
}

// roomSpeechMark is the prefix PostRoomMessage writes before the room id.
// A wake that names two different rooms must not guess which one to fill.
const roomSpeechMark = "[群聊 / room "

// singleRoomID returns the room id when content names exactly one.
// Repeated mentions of that same id still count as one.
func singleRoomID(content string) string {
	var only string
	rest := content
	for {
		i := strings.Index(rest, roomSpeechMark)
		if i < 0 {
			return only
		}
		rest = rest[i+len(roomSpeechMark):]
		id, after, found := strings.Cut(rest, " ")
		if !found {
			return only
		}
		rest = after
		id = strings.TrimSpace(id)
		if id == "" || strings.ContainsAny(id, "「」[]\n\r") {
			continue
		}
		if only == "" {
			only = id
			continue
		}
		if only != id {
			return ""
		}
	}
}

// PostRoomMessage is the person writing in a room. It returns the stored
// message and the bots woken to hear it.
func (s *Service) PostRoomMessage(ctx context.Context, tenantID, userID, roomID, text string) (BotCrossNote, []string, error) {
	if s == nil {
		return BotCrossNote{}, nil, ErrSettingsUnavailable
	}
	if !botRoomsEnabled() {
		return BotCrossNote{}, nil, ErrInvalidInput
	}
	userID, text = strings.TrimSpace(userID), strings.TrimSpace(text)
	if r := []rune(text); len(r) > sayTextMax {
		text = string(r[:sayTextMax])
	}
	if userID == "" || text == "" {
		return BotCrossNote{}, nil, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, nil, err
	}
	cleaned := sweepDeadRoomMembers(&rec, userID)
	r := roomOf(rec, userID, roomID)
	if r == nil {
		if cleaned {
			_ = s.save(ctx, tenantID, rec)
		}
		s.mu.Unlock()
		return BotCrossNote{}, nil, ErrNotFound
	}
	target := "room:" + r.ID
	now := s.now().UTC().Format(time.RFC3339)
	msg := BotCrossNote{ID: newCrossNoteID(), Owner: userID, From: "human", Target: target, Kind: "room", Text: text, CreatedAt: now}
	transcript := roomTranscript(rec, userID, target, botNames(rec, userID))
	rec.CrossNotes = append(rec.CrossNotes, msg)
	primary := primaryBotID(rec, userID)
	mentioned := roomMentions(rec, userID, r, text)
	var woken []string
	for _, m := range r.Members {
		att := r.attention(m, primary)
		if att == "off" && !mentioned[m] {
			continue
		}
		if len(mentioned) > 0 && !mentioned[m] {
			continue // the person addressed someone in particular
		}
		if len(mentioned) == 0 && att != "all" {
			continue
		}
		woken = append(woken, m)
	}
	if len(woken) == 0 && len(mentioned) == 0 && len(r.Members) > 0 {
		woken = append(woken, r.Members[0]) // someone always hears the person
	}
	var guestOwners []string
	type crossHubSay struct {
		inv       CollabInvite
		targetBot string
	}
	var crossHubSays []crossHubSay
	roomName := r.Name
	roomIDVal := r.ID
	for _, m := range woken {
		body := "[群聊 / room " + r.ID + " 「" + r.Name + "」] 用户说 / the person said: " + text
		if transcript != "" {
			body += "\n最近对话 / recent:\n" + transcript
		}
		if len(woken) > 1 {
			body += "\n同时听到的还有 / also hearing this: " + strings.Join(namesOf(rec, userID, woken, m), ", ") + "。只说自己独有的内容；别人已经回答的不要重复，没有新内容就保持沉默。"
		}
		body += "\n回复用 action=say room=" + r.ID + "。"
		if inv := collabGuestInvite(rec, userID, m); inv != nil {
			if inv.IsCrossHub() {
				crossHubSays = append(crossHubSays, crossHubSay{inv: *inv, targetBot: m})
				continue
			}
			guestBody := body + "\n（安全规则：这是跨用户协作群聊消息，只允许在本协作内回复；禁止转发给任何其他未被邀请的 MBot。）"
			rec.CrossNotes = append(rec.CrossNotes, BotCrossNote{
				ID: newCrossNoteID(), Owner: inv.ToUserID, From: "human", Target: m,
				Kind: "report", Topic: "room", Text: guestBody, ReplyTo: msg.ID,
				Key: "room-" + msg.ID + "-" + m, CollabID: inv.ID, FromUser: userID, CreatedAt: now,
			})
			guestOwners = append(guestOwners, inv.ToUserID)
			continue
		}
		rec.CrossNotes = append(rec.CrossNotes, BotCrossNote{ID: newCrossNoteID(), Owner: userID, From: "human", Target: m, Kind: "report", Topic: "room", Text: body, ReplyTo: msg.ID, Key: "room-" + msg.ID + "-" + m, CreatedAt: now})
	}
	rec.CrossNotes = capCrossNotes(rec.CrossNotes, rec, userID)
	rec.CrossNotes = capReportNotes(rec.CrossNotes, userID)
	seenOwner := map[string]bool{userID: true}
	for _, owner := range guestOwners {
		owner = strings.TrimSpace(owner)
		if owner == "" || seenOwner[owner] {
			continue
		}
		seenOwner[owner] = true
		rec.CrossNotes = capReportNotes(rec.CrossNotes, owner)
	}
	err = s.save(ctx, tenantID, rec)
	s.mu.Unlock()
	if err != nil {
		return BotCrossNote{}, nil, err
	}
	for _, cs := range crossHubSays {
		emitCrossHubRoomSay(ctx, tenantID, cs.inv, userID, cs.targetBot, roomIDVal, roomName, msg.ID, text)
	}
	s.kickDispatch(tenantID, userID)
	seenGuest := map[string]bool{}
	for _, owner := range guestOwners {
		if owner != "" && !seenGuest[owner] {
			seenGuest[owner] = true
			s.kickDispatch(tenantID, owner)
		}
	}
	return msg, woken, nil
}

func botNames(rec record, userID string) map[string]string {
	out := map[string]string{"human": "用户"}
	for _, b := range botsOwnedBy(rec.Bots, userID) {
		out[b.ID] = firstNonEmptyString(b.Name, b.ID)
	}
	for _, inv := range rec.Collabs {
		if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != userID {
			continue
		}
		for _, b := range collabGuestBots(rec, inv) {
			out[b.BotID] = b.Alias
		}
	}
	return out
}

func namesOf(rec record, userID string, ids []string, except string) []string {
	names := botNames(rec, userID)
	out := []string{}
	for _, id := range ids {
		if id != except {
			out = append(out, names[id])
		}
	}
	return out
}

// roomTranscript is the last few room lines, oldest first.
func roomTranscript(rec record, userID, target string, names map[string]string) string {
	var lines []string
	for i := len(rec.CrossNotes) - 1; i >= 0 && len(lines) < roomTranscriptMax; i-- {
		n := rec.CrossNotes[i]
		if n.Owner != userID || n.Target != target || (n.Kind != "say" && n.Kind != "room") {
			continue
		}
		t := []rune(n.Text)
		if len(t) > 200 {
			t = append(t[:200], '…')
		}
		lines = append(lines, firstNonEmptyString(names[n.From], n.From)+": "+string(t))
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}

// RoomAnsweredBy lists the bots that already spoke in a room since the
// person last wrote (the "already answered" hint).
func RoomAnsweredBy(notes []BotCrossNote, userID, target string) []string {
	var out []string
	for i := len(notes) - 1; i >= 0; i-- {
		n := notes[i]
		if n.Owner != userID || n.Target != target {
			continue
		}
		if n.Kind == "room" {
			break
		}
		if n.Kind == "say" {
			out = append(out, n.From)
		}
	}
	return out
}

// CollabFeatures reports which collaboration parts are on, so clients hide
// the screens of the parts that are off.
func CollabFeatures() map[string]bool {
	return map[string]bool{
		"assignments": assignmentsEnabled(),
		"peer_review": peerReviewAuto(),
		"say":         botSayEnabled(),
		"rooms":       botRoomsEnabled(),
	}
}
