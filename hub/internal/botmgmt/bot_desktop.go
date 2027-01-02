package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// desktopBotMetadataKey on a MaClawSrv instance names the bot whose own
// display this instance drives (desktop_mode=isolated). Absent means the
// owner's desktop.
const desktopBotMetadataKey = "hub_desktop_bot"

// desktopMaterialsMetadataKey names the bot's folder under ~/素材 on the
// desktop (desktop.MaterialsFolder), for MaClawSrv's run trajectories.
const desktopMaterialsMetadataKey = "hub_materials_folder"

// desktopBotTeamMetadataKey is the account bot roster and desktop topology
// MaClawSrv shows before one bot hands work to another.
const desktopBotTeamMetadataKey = "hub_bot_team"

func botIsolated(bot Bot) bool {
	return strings.TrimSpace(bot.DesktopMode) == desktop.BotDesktopModeIsolated
}

func botNone(bot Bot) bool {
	return strings.TrimSpace(bot.DesktopMode) == desktop.BotDesktopModeNone
}

// botDesktopIsAndroid reports whether this bot's screen is a redroid
// container. A phone or tablet never shows the owner's Linux display.
func botDesktopIsAndroid(bot Bot) bool {
	return desktop.BotDesktopTypeIsAndroid(bot.DesktopType)
}

// withBotDesktopKind labels a desktop call with the bot's bound device class
// and last rotation. A tablet, phone, or PocketNT Windows bot must reach its
// own container; without the kind the pool would ensure and open the owner's
// Linux screen.
func withBotDesktopKind(ctx context.Context, bot Bot) context.Context {
	if !botDesktopIsAndroid(bot) && !desktop.BotDesktopTypeIsWindows(bot.DesktopType) {
		return ctx
	}
	ctx = withDesktopKind(ctx, bot.DesktopType)
	if botDesktopIsAndroid(bot) {
		if orient := strings.TrimSpace(bot.Orientation); orient != "" {
			ctx = withDesktopOrientation(ctx, orient)
		}
	}
	return ctx
}

// desktopUserForBot is the desktop user whose state this bot's commands use:
// the owner for a shared bot, owner+bot for an isolated one.
func desktopUserForBot(userID string, bot Bot) string {
	owner, _ := desktop.SplitDesktopUser(userID)
	if botIsolated(bot) {
		return desktop.BotDesktopUser(owner, bot.ID)
	}
	return owner
}

// desktopPictureNode reads a noVNC address Hub rewrote onto a node tunnel.
// virtual is false for a cloud desktopd address, which keeps its own host.
func desktopPictureNode(raw string) (nodeID string, virtual bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return "", false
	}
	host := strings.Trim(strings.ToLower(parsed.Hostname()), ".")
	const suffix = ".node.invalid"
	if host == "node.invalid" || !strings.HasSuffix(host, suffix) {
		return "", false
	}
	name := strings.TrimSuffix(host, suffix)
	const prefix = "desktopd."
	if !strings.HasPrefix(name, prefix) {
		return "", true
	}
	return strings.TrimPrefix(name, prefix), true
}

// desktopPictureMatchesComputer reports whether a remembered noVNC address
// belongs to this bot's computer. A node tunnel names that node. Any other
// address is a cloud desktop and matches only a cloud bot.
func desktopPictureMatchesComputer(raw, nodeID string) bool {
	pictured, virtual := desktopPictureNode(raw)
	if !virtual {
		return strings.TrimSpace(nodeID) == ""
	}
	return pictured != "" && pictured == strings.TrimSpace(nodeID)
}

// botSkipsDesktop is a bot that has no computer. Its replies must not pin,
// clear, or restore the owner's keyboard, picture, or desktop hold.
func (s *Service) botSkipsDesktop(tenantID, botID string) bool {
	if s == nil {
		return false
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false
	}
	rec, err := s.load(context.Background(), tenantID)
	if err != nil {
		return false
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		return false
	}
	return botNone(rec.Bots[index])
}

// desktopUserOf is desktopUserForBot when only the bot id is at hand.
// An unknown bot is not the owner's desktop.
func (s *Service) desktopUserOf(tenantID, userID, botID string) (string, error) {
	if s == nil {
		return userID, nil
	}
	if strings.TrimSpace(botID) == "" {
		return "", ErrNotFound
	}
	rec, err := s.load(context.Background(), tenantID)
	if err != nil {
		if errors.Is(err, ErrSettingsUnavailable) {
			return userID, nil
		}
		return "", err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		return "", ErrNotFound
	}
	return desktopUserForBot(userID, rec.Bots[index]), nil
}

// DesktopUserForScan is the isolated Android desktop user a QR frame is sent
// to. A shared Linux desktop is refused so a scan cannot land on :20/:6081.
func (s *Service) DesktopUserForScan(ctx context.Context, tenantID, userID, botID string) (string, error) {
	if s == nil {
		return "", ErrSettingsUnavailable
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return "", err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		return "", ErrNotFound
	}
	bot := rec.Bots[index]
	// The scan writes this bot's virtual camera and reads its screen: the
	// caller must own the bot, not merely share the tenant with its owner.
	if bot.OwnerUserID != userID {
		return "", ErrNotFound
	}
	if !desktop.BotDesktopTypeIsAndroid(bot.DesktopType) {
		return "", fmt.Errorf("%w: qr scan is only for an android tablet or phone", ErrInvalidInput)
	}
	if strings.TrimSpace(bot.DesktopMode) != desktop.BotDesktopModeIsolated {
		return "", fmt.Errorf("%w: qr scan requires an isolated android desktop", ErrInvalidInput)
	}
	return desktopUserForBot(userID, bot), nil
}

// DesktopUserForScreenView is the 电脑-tab frame reader of a tablet or phone:
// the same ownership and android-only checks as DesktopUserForScan, plus the
// bound kind and last rotation for the pool context.
func (s *Service) DesktopUserForScreenView(ctx context.Context, tenantID, userID, botID string) (desktopUser, kind, orientation string, err error) {
	if s == nil {
		return "", "", "", ErrSettingsUnavailable
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return "", "", "", err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		return "", "", "", ErrNotFound
	}
	bot := rec.Bots[index]
	if bot.OwnerUserID != userID {
		return "", "", "", ErrNotFound
	}
	if !desktop.BotDesktopTypeIsAndroid(bot.DesktopType) {
		return "", "", "", fmt.Errorf("%w: screen frames are only for an android tablet or phone", ErrInvalidInput)
	}
	if strings.TrimSpace(bot.DesktopMode) != desktop.BotDesktopModeIsolated {
		return "", "", "", fmt.Errorf("%w: screen frames require an isolated android desktop", ErrInvalidInput)
	}
	return desktopUserForBot(userID, bot), bot.DesktopType, strings.TrimSpace(bot.Orientation), nil
}

// DesktopBotTypeFor is the bound device class of one owned bot: empty for
// the Linux remote desktop, android_tablet/android_phone for a redroid
// container. The watch body carries it so the GUI picks the right viewer.
func (s *Service) DesktopBotTypeFor(ctx context.Context, tenantID, userID, botID string) string {
	if s == nil {
		return ""
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return ""
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		return ""
	}
	bot := rec.Bots[index]
	if bot.OwnerUserID != userID || !desktop.BotDesktopTypeIsAndroid(bot.DesktopType) {
		return ""
	}
	return bot.DesktopType
}

// NormalizeDesktopMode accepts "", "shared", "isolated", and "none".
// "shared" and "" are stored empty. "none" is a bot with no cloud desktop.
func NormalizeDesktopMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", desktop.BotDesktopModeShared:
		return "", nil
	case desktop.BotDesktopModeIsolated:
		return desktop.BotDesktopModeIsolated, nil
	case desktop.BotDesktopModeNone:
		return desktop.BotDesktopModeNone, nil
	}
	return "", fmt.Errorf("%w: desktop_mode must be shared, isolated, or none", ErrInvalidInput)
}

// SetBotDesktopMode switches one bot between the owner's desktop (shared)
// and its own display (isolated). The instance learns it on its next
// command, when Hub rewrites the instance's desktop identity.
func (s *Service) SetBotDesktopMode(ctx context.Context, tenantID, botID, mode string) (Bot, error) {
	return s.setBotDesktopMode(ctx, tenantID, botID, mode, false)
}

// setBotDesktopMode stores the mode. enforceQuota rejects a none→desktop
// change that would pass the owner's desktop-bot limit. Admin calls pass
// false and may exceed the limit.
func (s *Service) setBotDesktopMode(ctx context.Context, tenantID, botID, mode string, enforceQuota bool) (Bot, error) {
	mode, err := NormalizeDesktopMode(mode)
	if err != nil {
		return Bot{}, err
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		return Bot{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		s.mu.Unlock()
		return Bot{}, ErrNotFound
	}
	if enforceQuota && mode != desktop.BotDesktopModeNone && botNone(rec.Bots[index]) {
		owner := rec.Bots[index].OwnerUserID
		s.mu.Unlock()
		departments := s.departmentChain(directoryContext(ctx, tenantID), owner)
		s.mu.Lock()
		rec, err = s.load(ctx, tenantID)
		if err != nil {
			s.mu.Unlock()
			return Bot{}, err
		}
		index = indexOf(rec.Bots, botID)
		if index < 0 {
			s.mu.Unlock()
			return Bot{}, ErrNotFound
		}
		if mode != desktop.BotDesktopModeNone && botNone(rec.Bots[index]) {
			if err := desktopQuotaAllows(rec, rec.Bots[index].OwnerUserID, departments); err != nil {
				s.mu.Unlock()
				return Bot{}, err
			}
			// Giving a no-desktop bot a cloud computer needs an assigned
			// desktop; a LAN-node bot carries its own service.
			if strings.TrimSpace(rec.Bots[index].NodeID) == "" && s.CloudDesktopAssigned != nil {
				if err := s.CloudDesktopAssigned(ctx, tenantID, rec.Bots[index].OwnerUserID, departments); err != nil {
					s.mu.Unlock()
					return Bot{}, err
				}
			}
		}
	}
	rec.Bots[index].DesktopMode = mode
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return Bot{}, err
	}
	bot := rec.Bots[index]
	s.mu.Unlock()
	if !botIsolated(bot) {
		s.ClearCollabDesktopGrantsForBot(ctx, tenantID, bot.ID, "desktop_mode_changed")
	}
	// The instance metadata is what a scheduled turn reads. Push it after
	// the lock so a slow MaClawSrv does not stall every other bot.
	if err := s.syncBotDesktopMetadata(ctx, tenantID, bot.ID); err != nil {
		return Bot{}, err
	}
	// The desktop mode is a line of the roster every instance carries, so
	// the whole team learns that this bot moved.
	s.refreshBotTeamMetadataNow(tenantID, bot.OwnerUserID)
	return bot, nil
}

// syncBotDesktopMetadata writes hub_bot_desktop onto the MaClawSrv instance.
// A timer posts straight to that instance, so a mode change that stays only
// in Hub leaves the next run with the previous desktop. The bot is reloaded
// under desktopMetaMu so an older change cannot overwrite a newer one.
func (s *Service) syncBotDesktopMetadata(ctx context.Context, tenantID, botID string) error {
	if s == nil || strings.TrimSpace(botID) == "" {
		return nil
	}
	s.desktopMetaMu.Lock()
	defer s.desktopMetaMu.Unlock()
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || strings.TrimSpace(rec.Bots[index].InstanceID) == "" {
		return nil
	}
	bot := rec.Bots[index]
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, bot.OwnerUserID, bot.NodeID)
	if err != nil {
		return err
	}
	instancePath := "/api/v1/instances/" + url.PathEscape(bot.InstanceID)
	metadata, write, err := s.desktopIdentityMetadata(ctx, &fresh, &token, instancePath, bot.OwnerUserID, tenantID, bot)
	if err != nil {
		return err
	}
	if !write {
		return nil
	}
	return s.authAsOwner(ctx, tenantID, bot.OwnerUserID, &fresh, &token, http.MethodPatch, instancePath, map[string]any{
		"metadata": metadata,
	}, nil)
}

// BotDesktopMode reports a bot's desktop mode ("shared" or "isolated").
func (s *Service) BotDesktopMode(ctx context.Context, tenantID, userID, botID string) (string, error) {
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return "", err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != strings.TrimSpace(userID) {
		return "", ErrNotFound
	}
	switch {
	case botIsolated(rec.Bots[index]):
		return desktop.BotDesktopModeIsolated, nil
	case botNone(rec.Bots[index]):
		return desktop.BotDesktopModeNone, nil
	default:
		return desktop.BotDesktopModeShared, nil
	}
}

// IsolatedDesktopUser is the desktop user for (owner, bot) when that bot is
// isolated and belongs to the owner, else the owner. Hub's desktop-service
// API uses it for an explicit bot_id.
func (s *Service) IsolatedDesktopUser(ctx context.Context, tenantID, userID, botID string) string {
	owner, _ := desktop.SplitDesktopUser(userID)
	bot, ok := s.findOwnedBot(ctx, tenantID, owner, botID)
	if !ok {
		return owner
	}
	return desktopUserForBot(owner, bot)
}

// BotHasNoDesktop reports a bot that must not open a container. Unknown ids
// are false, matching IsolatedDesktopUser's fall-through to the owner.
func (s *Service) BotHasNoDesktop(ctx context.Context, tenantID, userID, botID string) bool {
	owner, _ := desktop.SplitDesktopUser(userID)
	bot, ok := s.findOwnedBot(ctx, tenantID, owner, botID)
	return ok && botNone(bot)
}

// DesktopScreenIdentity is the stored device class and last rotation of the
// bot named by a desktop user. ok is false for the owner's own desktop or an
// unknown bot. A screen read uses this when the container has no live display.
func (s *Service) DesktopScreenIdentity(tenantID, desktopUser string) (string, string, bool) {
	return s.desktopScreenIdentity(tenantID, desktopUser)
}

func (s *Service) findOwnedBot(ctx context.Context, tenantID, owner, botID string) (Bot, bool) {
	if s == nil {
		return Bot{}, false
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return Bot{}, false
	}
	return ownedBot(rec, owner, botID)
}

// DesktopComputerNode is the computer this bot drives.
// ok is false when the bot is not this owner's.
// An empty nodeID with ok true is the cloud computer.
func (s *Service) DesktopComputerNode(ctx context.Context, tenantID, ownerID, botID string) (string, bool) {
	bot, ok := s.findOwnedBot(ctx, tenantID, ownerID, botID)
	if !ok {
		return "", false
	}
	return s.desktopComputerFor(ctx, tenantID, ownerID, bot), true
}

// DesktopCtl is the optional control channel of DesktopControl (Hub's
// desktop pool): one supervisor control op on a desktop user's display.
type DesktopCtl interface {
	Ctl(ctx context.Context, tenantID, userID string, request map[string]any) (map[string]any, error)
}

// endDesktopTakeover releases the supervisor-side human takeover of an
// isolated bot display. Hub's keyboard pin and desktopd's takeover are two
// halves of the same handoff: releasing only the pin leaves an interactive
// viewer holding the screen, so the bot pauses again within seconds.
func (s *Service) endDesktopTakeover(ctx context.Context, tenantID, desktopUser string, bot Bot) error {
	if !botIsolated(bot) {
		return nil
	}
	ctl, ok := s.Desktop.(DesktopCtl)
	if !ok || ctl == nil {
		return nil
	}
	if _, err := ctl.Ctl(ctx, tenantID, desktopUser, map[string]any{"op": desktop.CtlTakeoverEnd}); err != nil {
		return explainDesktopErr(err)
	}
	return nil
}

// DesktopHandoffTurn is the client turn that opened this bot's current
// desktop handoff. The chat uses it to resolve exactly that pending row when
// the person hands the desktop back; an empty answer means an older pin did
// not record its turn.
func (s *Service) DesktopHandoffTurn(ctx context.Context, tenantID, userID, botID string) string {
	if s == nil {
		return ""
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return ""
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != strings.TrimSpace(userID) {
		return ""
	}
	dUser := desktopUserForBot(userID, rec.Bots[index])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, dUser)
	if turn := strings.TrimSpace(s.desktopHoldTurn[key]); turn != "" {
		return turn
	}
	return strings.TrimSpace(s.desktopKeyboardTurn[key])
}

// HandBackDesktop ends a person's takeover of an isolated bot's display: the
// bot may drive it again. The keyboard pin of a login handoff is released the
// same way the next command releases it. Shared bots have no takeover state
// on the display; for them this only clears the pin.
func (s *Service) HandBackDesktop(ctx context.Context, tenantID, userID, botID string) error {
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != strings.TrimSpace(userID) {
		return ErrNotFound
	}
	bot := rec.Bots[index]
	dUser := desktopUserForBot(userID, bot)
	if err := s.endDesktopTakeover(ctx, tenantID, dUser, bot); err != nil {
		if !desktopbot.IsBotScreenClosed(err) {
			return err
		}
		// The bot's own screen is already closed, so there is no takeover
		// left to end on the supervisor side. Returning that error kept
		// Hub's keyboard pin on a bot whose desktop was gone: every
		// hand-back answered 502 and the watch kept saying "the person has
		// the keyboard" for good. The person must be able to give the
		// desktop back either way (2026-12-05, Bot 3).
	}
	s.releaseDesktopKeyboard(tenantID, dUser, bot.ID)
	s.releaseDesktopControlScreen(tenantID, dUser)
	// The person gave the desktop back, so the reason that asked for a human
	// on this computer is over. Keeping it made every watch keep reporting
	// the old ask, and the panel kept offering the takeover the person had
	// just handed back - until the continuation's own settle, four minutes
	// later on a JD payment (2026-12-05). A continuation that asks again
	// notes its own reason.
	s.forgetDesktopAttention(tenantID, userID, bot.ID)
	s.drainDesktopQueue(tenantID, userID, bot.ID)
	return nil
}

// withDesktopModeView spells out the default for API responses: a stored
// empty mode is "shared".
func withDesktopModeView(bot Bot) Bot {
	switch {
	case botIsolated(bot):
		bot.DesktopMode = desktop.BotDesktopModeIsolated
	case botNone(bot):
		bot.DesktopMode = desktop.BotDesktopModeNone
	default:
		bot.DesktopMode = desktop.BotDesktopModeShared
	}
	return bot
}

// SetBotDesktopModeForUser is SetBotDesktopMode for the bot's own owner.
// Another user's bot is not found.
func (s *Service) SetBotDesktopModeForUser(ctx context.Context, tenantID, userID, botID, mode string) (Bot, error) {
	if _, err := NormalizeDesktopMode(mode); err != nil {
		return Bot{}, err
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return Bot{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != strings.TrimSpace(userID) || strings.TrimSpace(userID) == "" {
		return Bot{}, ErrNotFound
	}
	bot, err := s.setBotDesktopMode(ctx, tenantID, botID, mode, true)
	if err != nil {
		return bot, err
	}
	return withDesktopModeView(bot), nil
}

// ownerDefaultDesktopMode is the mode a new bot of ownerUserID starts with.
// No stored choice is isolated, so each bot opens its own screen. A stored
// shared (empty after normalize) or none is that owner's explicit choice.
func ownerDefaultDesktopMode(rec record, ownerUserID string) string {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return desktop.BotDesktopModeIsolated
	}
	raw, ok := rec.OwnerDesktopModeDefaults[ownerUserID]
	if !ok {
		return desktop.BotDesktopModeIsolated
	}
	mode, err := NormalizeDesktopMode(raw)
	if err != nil {
		return desktop.BotDesktopModeIsolated
	}
	return mode
}

// DesktopUserForBot is the desktop this bot's picture belongs to: the owner,
// or the owner plus the bot when that bot has its own screen.
func (s *Service) DesktopUserForBot(tenantID, userID, botID string) string {
	resolved, err := s.desktopUserOf(tenantID, userID, botID)
	if err != nil || resolved == "" {
		return userID
	}
	return resolved
}

// botFullControl reports whether work delegated inside this owner's team
// skips the person's approve-first gate. The switch is team-wide — one
// toggle in the MBot settings, not per bot (2026-12-05, user-decided).
// The botID argument stays in the signature of the call sites because the
// gate guards what happens inside the target bot's desktop; the decision
// itself is the owner's.
func botFullControl(rec record, ownerUserID, _ string) bool {
	return strings.EqualFold(strings.TrimSpace(rec.OwnerControlMode[strings.TrimSpace(ownerUserID)]), "full")
}

// OwnerControlMode reads the team-wide 完全控制/询问 switch for the GUI.
func (s *Service) OwnerControlMode(ctx context.Context, tenantID, ownerUserID string) (string, error) {
	if s == nil {
		return "", ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	if err != nil {
		return "", err
	}
	mode := strings.ToLower(strings.TrimSpace(rec.OwnerControlMode[strings.TrimSpace(ownerUserID)]))
	if mode != "full" {
		mode = "ask"
	}
	return mode, nil
}

// SetOwnerControlMode flips the team-wide 完全控制/询问 switch from the
// MBot settings. mode is "full" or "ask" (empty is ask).
func (s *Service) SetOwnerControlMode(ctx context.Context, tenantID, ownerUserID, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "ask"
	}
	if mode != "full" && mode != "ask" {
		return fmt.Errorf("%w: control mode must be full or ask", ErrInvalidInput)
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	if rec.OwnerControlMode == nil {
		rec.OwnerControlMode = map[string]string{}
	}
	rec.OwnerControlMode[ownerUserID] = mode
	if err := s.save(ctx, tenantID, rec); err != nil {
		return err
	}
	// A held backlog releases itself on the next dispatch pass now that the
	// gate is off; kicking makes that happen now instead of on the next note.
	if mode == "full" {
		s.kickDispatch(tenantID, ownerUserID)
	}
	return nil
}

// MaterialUploadMaxMB reads the team-wide largest material file (in MB) the
// GUI and Hub accept for one bot message. A missing value is the 1 GB
// default; a stored value outside the supported range is clamped.
func (s *Service) MaterialUploadMaxMB(ctx context.Context, tenantID, ownerUserID string) (int64, error) {
	if s == nil {
		return 0, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	if err != nil {
		return 0, err
	}
	return materialUploadMaxMBFor(rec, strings.TrimSpace(ownerUserID)), nil
}

// SetMaterialUploadMaxMB writes the team-wide material upload limit from the
// MBot settings. The value must be inside the supported range; it is not
// silently clamped here so the caller sees a bad input.
func (s *Service) SetMaterialUploadMaxMB(ctx context.Context, tenantID, ownerUserID string, mb int64) error {
	if mb < desktop.UploadMinMB || mb > desktop.UploadDefaultMB {
		return fmt.Errorf("%w: upload limit must be %d to %d MB", ErrInvalidInput, desktop.UploadMinMB, desktop.UploadDefaultMB)
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	if rec.OwnerMaterialUploadMaxMB == nil {
		rec.OwnerMaterialUploadMaxMB = map[string]int64{}
	}
	rec.OwnerMaterialUploadMaxMB[ownerUserID] = mb
	return s.save(ctx, tenantID, rec)
}

// materialUploadMaxMBFor is the effective limit of one owner's bots. It is
// also used by UploadMaterialChunk before staging a material file.
func materialUploadMaxMBFor(rec record, ownerUserID string) int64 {
	mb := rec.OwnerMaterialUploadMaxMB[strings.TrimSpace(ownerUserID)]
	if mb <= 0 {
		return desktop.UploadDefaultMB
	}
	return desktop.ClampUploadMB(mb)
}

// SetOwnerDesktopModeDefault sets the desktop_mode new bots of one owner
// start with. "shared" is stored so it stays distinct from a missing key.
// Existing bots keep theirs.
func (s *Service) SetOwnerDesktopModeDefault(ctx context.Context, tenantID, ownerUserID, mode string) error {
	mode, err := NormalizeDesktopMode(mode)
	if err != nil {
		return err
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	if rec.OwnerDesktopModeDefaults == nil {
		rec.OwnerDesktopModeDefaults = map[string]string{}
	}
	// Keep the word "shared". An empty value is what a stored bot uses for
	// that mode, and a missing key means isolated.
	if mode == "" {
		mode = desktop.BotDesktopModeShared
	}
	rec.OwnerDesktopModeDefaults[ownerUserID] = mode
	return s.save(ctx, tenantID, rec)
}
