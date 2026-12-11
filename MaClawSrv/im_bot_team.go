package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime/promptparts"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
)

// The IM channel talks to the account's bot team, not to a private
// assistant of its own.
//
// Hub writes the roster into every bot instance it provisions
// ("hub_bot_team") and names the bot each instance is ("hub_bot_id"),
// so the runtime that receives the IM message already knows the team and
// can find the bot that should answer without asking Hub again.
//
// The bot that answers is the account's primary bot until the person
// picks another one with /bot <name>.

// srvIMBot is one bot of the account as the IM channel sees it.
type srvIMBot struct {
	ID       string
	Name     string
	Primary  bool
	Location string // "cloud" or "local"
	// Instance is the runtime instance that runs this bot here. It is
	// empty for a bot that runs on another machine: the channel can name
	// it, but cannot reach it.
	Instance string
	// Style is the bot's personality in the keys a dispatched turn reads
	// (style_soul, style_memory, style_parts). It comes from the instance
	// metadata Hub wrote, so an IM line is answered by the same character
	// the web front-end shows.
	Style map[string]string
}

// srvIMBotStyle reads one bot's personality from the instance metadata.
//
// The keys are the ones a dispatched turn carries, so the IM turn speaks as
// the bot the owner described in the app.
func srvIMBotStyle(meta map[string]string) map[string]string {
	if meta == nil {
		return nil
	}
	out := map[string]string{}
	for key, source := range map[string]string{
		promptparts.MetaSoul:   "hub_bot_style_soul",
		promptparts.MetaMemory: "hub_bot_style_memory",
		promptparts.MetaParts:  "hub_bot_style_parts",
	} {
		if value := strings.TrimSpace(meta[source]); value != "" {
			out[key] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// srvIMTeamLine is one bot of the roster Hub writes into the
// instances: id, name, primary flag, location, desktop mode, device type.
type srvIMTeamLine struct {
	ID       string
	Name     string
	Primary  bool
	Location string
}

// srvIMParseTeam reads that roster. It is tab separated, one bot per line.
func srvIMParseTeam(raw string) []srvIMTeamLine {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []srvIMTeamLine
	for _, line := range strings.Split(raw, "\n") {
		parts := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(parts) < 3 {
			continue
		}
		id := strings.TrimSpace(parts[0])
		if id == "" {
			continue
		}
		entry := srvIMTeamLine{ID: id, Primary: strings.EqualFold(strings.TrimSpace(parts[2]), "true")}
		if name := strings.TrimSpace(parts[1]); name != "" {
			entry.Name = name
		}
		if len(parts) > 3 {
			entry.Location = strings.TrimSpace(parts[3])
		}
		out = append(out, entry)
	}
	return out
}

// srvIMTeamPrimaryRunsHere reports whether the roster's primary bot is one
// of the bots this runtime hosts. A roster that points at a bot that does
// not run here is a roster from before that bot moved.
func srvIMTeamPrimaryRunsHere(roster []srvIMTeamLine, byID map[string]*srvIMBot) bool {
	for _, line := range roster {
		if !line.Primary {
			continue
		}
		bot, ok := byID[line.ID]
		return ok && bot.Instance != ""
	}
	return false
}

// srvIMBotRoster reads the account's bot team from the runtime instances.
//
// The roster Hub writes is the whole account: cloud bots and GUI-hosted
// bots alike. Only the bots hosted by this runtime can answer here, so
// the instance is filled in for those and left empty for the rest.
func srvIMBotRoster(ctx context.Context, svc *agentservice.Service, p agentservice.Principal) []srvIMBot {
	if svc == nil {
		return nil
	}
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		return nil
	}
	byID := map[string]*srvIMBot{}
	var order []string
	add := func(id string) *srvIMBot {
		bot, ok := byID[id]
		if !ok {
			bot = &srvIMBot{ID: id, Name: id}
			byID[id] = bot
			order = append(order, id)
		}
		return bot
	}
	for _, inst := range instances {
		botID := strings.TrimSpace(inst.Metadata["hub_bot_id"])
		if botID == "" {
			continue
		}
		bot := add(botID)
		bot.Instance = inst.ID
		if style := srvIMBotStyle(inst.Metadata); len(style) > 0 {
			bot.Style = style
		}
	}
	// Every instance carries the roster Hub wrote. They normally say the
	// same thing, but one of them can still be a version behind. The roster
	// whose primary bot runs here wins, and among those the most complete
	// one; the rest only fill in a name that is missing.
	rosters := make([][]srvIMTeamLine, 0, len(instances))
	for _, inst := range instances {
		if lines := srvIMParseTeam(inst.Metadata["hub_bot_team"]); len(lines) > 0 {
			rosters = append(rosters, lines)
		}
	}
	sort.SliceStable(rosters, func(i, j int) bool {
		hostedI := srvIMTeamPrimaryRunsHere(rosters[i], byID)
		hostedJ := srvIMTeamPrimaryRunsHere(rosters[j], byID)
		if hostedI != hostedJ {
			return hostedI
		}
		return len(rosters[i]) > len(rosters[j])
	})
	named := map[string]bool{}
	for _, roster := range rosters {
		for _, line := range roster {
			bot := add(line.ID)
			if line.Name != "" && !named[line.ID] {
				bot.Name = line.Name
				named[line.ID] = true
			}
			if line.Location != "" && bot.Location == "" {
				bot.Location = line.Location
			}
		}
	}
	// The primary flag comes from the roster that won. A stale roster must
	// not send the channel back to the bot it used to point at.
	if len(rosters) > 0 {
		for _, line := range rosters[0] {
			if line.Primary {
				add(line.ID).Primary = true
			}
		}
	}
	out := make([]srvIMBot, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Primary != out[j].Primary {
			return out[i].Primary
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// srvIMBotPrimary is the bot an IM channel talks to when the person did
// not pick one. It is the account's primary bot; a roster that marks none
// falls back to its first bot.
func srvIMBotPrimary(roster []srvIMBot) srvIMBot {
	for _, bot := range roster {
		if bot.Primary {
			return bot
		}
	}
	if len(roster) > 0 {
		return roster[0]
	}
	return srvIMBot{}
}

// srvIMBotResolve finds the bot the person named: its id, its name, or
// the one name both match.
func srvIMBotResolve(roster []srvIMBot, target string) (srvIMBot, bool) {
	target = strings.TrimSpace(target)
	if target == "" {
		return srvIMBot{}, false
	}
	lower := strings.ToLower(target)
	switch lower {
	case "main", "primary", "主bot", "主 bot", "主", "self", "自己":
		return srvIMBotPrimary(roster), true
	}
	for _, bot := range roster {
		if bot.ID == target {
			return bot, true
		}
	}
	var match []srvIMBot
	for _, bot := range roster {
		if strings.EqualFold(bot.Name, target) {
			match = append(match, bot)
		}
	}
	if len(match) == 1 {
		return match[0], true
	}
	if len(match) > 1 {
		return srvIMBot{}, false
	}
	for _, bot := range roster {
		if strings.HasPrefix(strings.ToLower(bot.ID), lower) || strings.HasPrefix(strings.ToLower(bot.Name), lower) {
			match = append(match, bot)
		}
	}
	if len(match) == 1 {
		return match[0], true
	}
	return srvIMBot{}, false
}

// srvIMBotSelectionLimit bounds the per-peer table. The table lives in
// memory for the life of the process and a channel can see many peers, so
// an entry is dropped rather than growing without end. The person who lost
// their choice falls back to the primary bot, which is what a restart does
// anyway.
const srvIMBotSelectionLimit = 4096

// srvIMBotSelection remembers which bot one IM peer is talking to. It is
// per peer, because two people in the same channel may talk to different
// bots, and it is in memory only: a restart goes back to the primary bot.
type srvIMBotSelection struct {
	mu     sync.Mutex
	byPeer map[string]string
}

// srvIMBotSelectionStore is the process-wide selection store.
var srvIMBotSelectionStore = &srvIMBotSelection{byPeer: map[string]string{}}

func (s *srvIMBotSelection) get(peer string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byPeer[peer]
}

func (s *srvIMBotSelection) set(peer, botID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byPeer == nil {
		s.byPeer = map[string]string{}
	}
	if len(s.byPeer) >= srvIMBotSelectionLimit {
		for key := range s.byPeer {
			delete(s.byPeer, key)
			break
		}
	}
	s.byPeer[peer] = botID
}

func (s *srvIMBotSelection) clear(peer string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byPeer, peer)
}

// srvIMBotCurrent is the bot this peer is talking to: the one it picked,
// or the account's primary bot.
func srvIMBotCurrent(roster []srvIMBot, peer string) srvIMBot {
	picked := strings.TrimSpace(srvIMBotSelectionStore.get(peer))
	if picked != "" {
		for _, bot := range roster {
			if bot.ID == picked {
				return bot
			}
		}
		// The bot is gone. Do not keep pointing at a name that is not
		// there; the primary bot is the account's front door.
		srvIMBotSelectionStore.clear(peer)
	}
	return srvIMBotPrimary(roster)
}

// srvIMBotCommand parses one IM line as a bot-team command.
//
// These commands are the only thing the IM channel answers by itself:
// /bots lists the team, /bot names the current bot, /bot <name> picks
// another one. Every other line is the person's message to that bot.
func srvIMBotCommand(roster []srvIMBot, peer, text string) (bool, string) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return false, ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false, ""
	}
	cmd := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
	switch cmd {
	case "bots":
		return true, srvIMBotListText(roster, srvIMBotCurrent(roster, peer))
	case "bot", "use", "switch":
	default:
		return false, ""
	}
	if rest == "" {
		current := srvIMBotCurrent(roster, peer)
		return true, fmt.Sprintf("现在对话的是「%s」（%s）。\n用 /bot <名字> 换一个，用 /bots 看全部，用 /bot 主bot 回到主 bot。",
			current.Name, srvIMBotLabel(current))
	}
	if strings.EqualFold(rest, "reset") || strings.EqualFold(rest, "main") || strings.EqualFold(rest, "primary") ||
		strings.EqualFold(rest, "主bot") || strings.EqualFold(rest, "主") || strings.EqualFold(rest, "默认") {
		srvIMBotSelectionStore.clear(peer)
		primary := srvIMBotPrimary(roster)
		return true, fmt.Sprintf("回到主 bot「%s」。", primary.Name)
	}
	bot, ok := srvIMBotResolve(roster, rest)
	if !ok {
		return true, fmt.Sprintf("没有找到叫「%s」的 bot。\n%s", rest, srvIMBotNamesText(roster))
	}
	srvIMBotSelectionStore.set(peer, bot.ID)
	return true, fmt.Sprintf("好，接下来对话的是「%s」（%s）。", bot.Name, srvIMBotLabel(bot))
}

// srvIMBotLabel says where a bot runs, so a person who picked a bot that
// cannot answer here knows why.
func srvIMBotLabel(bot srvIMBot) string {
	switch {
	case bot.Instance == "" && bot.Location == "local":
		// It lives on the person's own machine, but this runtime cannot
		// reach that machine: "on your computer" alone would sound
		// reachable, and the bot itself may well be running.
		return "在你的电脑上，这里联系不上"
	case bot.Instance == "":
		return "不在这个运行环境里"
	case bot.Location == "local":
		return "在你的电脑上"
	default:
		return "云端"
	}
}

// srvIMBotNamesText lists the team for an error message.
func srvIMBotNamesText(roster []srvIMBot) string {
	if len(roster) == 0 {
		return "这个账号还没有 bot。"
	}
	names := make([]string, 0, len(roster))
	for _, bot := range roster {
		names = append(names, bot.Name)
	}
	return "现在有：" + strings.Join(names, "、")
}

// srvIMBotListText is what /bots answers with.
func srvIMBotListText(roster []srvIMBot, current srvIMBot) string {
	if len(roster) == 0 {
		return "这个账号还没有 bot。"
	}
	var b strings.Builder
	b.WriteString("这个账号的 bot：")
	for _, bot := range roster {
		b.WriteString("\n")
		// The current bot is marked even when it is the primary one: a
		// list that only says which bot is primary does not tell the
		// person who is answering them right now.
		marker := "    "
		switch {
		case bot.Primary && bot.ID == current.ID:
			marker = "★→  "
		case bot.Primary:
			marker = "★   "
		case bot.ID == current.ID:
			marker = " →  "
		}
		b.WriteString(marker)
		b.WriteString(bot.Name)
		if bot.Primary {
			b.WriteString("（主 bot）")
		}
		b.WriteString(" · " + srvIMBotLabel(bot))
	}
	b.WriteString("\n★ 是主 bot，→ 是现在对话的那个。")
	b.WriteString("\n用 /bot <名字> 换一个；不带参数时“现在对话的是…”会说明当前是哪一个。")
	return b.String()
}

// srvIMDeliverToBot sends one IM line to the account's current bot and
// returns the bot's answer.
//
// handled=false means the account has no bot team in this runtime: the
// caller keeps its own assistant for that message. A team that exists
// but cannot answer (the bot runs elsewhere, the instance is not ready)
// is handled: the person gets the reason instead of a second answer
// from a different personality.
func srvIMDeliverToBot(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, platform, contactID, text, clientMessageID string, attachments ...agent.MessageAttachment) (string, bool, error) {
	roster := srvIMBotRoster(ctx, svc, p)
	if len(roster) == 0 {
		return "", false, nil
	}
	peer := platform + ":" + contactID
	if handled, reply := srvIMBotCommand(roster, peer, text); handled {
		return reply, true, nil
	}
	target := srvIMBotCurrent(roster, peer)
	if target.ID == "" {
		return "", false, nil
	}
	if strings.TrimSpace(target.Instance) == "" {
		reason := fmt.Sprintf("「%s」%s，这个通道现在联系不上它。", target.Name, srvIMBotLabel(target))
		// Only point back to the primary when the person picked another
		// bot: telling them to go back to the primary while the primary
		// is the one that cannot answer is noise.
		if primary := srvIMBotPrimary(roster); primary.ID != "" && primary.ID != target.ID {
			reason += fmt.Sprintf("可以用 /bot 主bot 回到「%s」。", primary.Name)
		}
		return reason, true, nil
	}
	// The bot's identity and personality ride with the turn.
	//
	// Without the id the run has no bot, so the memory of this bot would be
	// the account's memory and the account's other bots would answer with
	// each other's facts. Without the soul the IM channel is answered by a
	// stranger while the web front-end knows this character.
	extra := map[string]string{
		"runtime":     "maclawsrv",
		"im_bot_id":   target.ID,
		"im_bot_name": target.Name,
		"bot_id":      target.ID,
		"destination_id": agentservice.TrustedChannelDestinationID(map[string]string{
			"contact_id": strings.TrimSpace(contactID),
		}),
	}
	for key, value := range target.Style {
		extra[key] = value
	}
	metadata := agentservice.IMMessageMetadata(agentservice.IMMessageMetadataInput{
		Platform:  platform,
		ContactID: contactID,
		Extra:     extra,
	})
	sendInput := agentservice.SendMessageInput{
		Title:            platform + " " + contactID,
		Content:          text,
		InputType:        "text/plain",
		Metadata:         metadata,
		SessionMetadata:  metadata,
		ClientSessionKey: "im:" + platform + ":" + contactID + ":" + target.ID,
		ClientMessageID:  clientMessageID,
	}
	if len(attachments) > 0 {
		// The person sent a picture, a voice clip or a file. The bot has
		// to get the file itself, not only the words.
		sendInput.Attachments = attachments
	}
	_, _, assistant, err := svc.SendMessage(ctx, p, target.Instance, sendInput)
	if err != nil {
		return "", true, err
	}
	reply := ""
	if assistant != nil {
		reply = textutil.SanitizeVisibleChatText(assistant.Content)
	}
	if strings.TrimSpace(reply) == "" {
		// The bot took the message and said nothing. Silence leaves the
		// person staring at an unanswered chat, and the local assistant must
		// not step in: that would be a second personality answering the same
		// question.
		return fmt.Sprintf("「%s」这次没有回话。", target.Name), true, nil
	}
	return reply, true, nil
}
