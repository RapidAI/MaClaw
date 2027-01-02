package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/security"
)

type desktopAskRunKey struct{}

type desktopSecret struct {
	name  string
	value string
}

type desktopSecretKey struct{}

type desktopSecretBagKey struct{}

// withDesktopSecretBag carries every secret for one queued turn. The values
// stay on the in-memory queue item and are not part of the persisted record.
func withDesktopSecretBag(ctx context.Context, values map[string]string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(values) == 0 {
		return ctx
	}
	bag := map[string]string{}
	for name, value := range values {
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if desktopbot.ValidSecretName(name) && value != "" {
			bag[name] = value
		}
	}
	if len(bag) == 0 {
		return ctx
	}
	return context.WithValue(ctx, desktopSecretBagKey{}, bag)
}

func desktopSecretBag(ctx context.Context) map[string]string {
	if ctx == nil {
		return nil
	}
	bag, _ := ctx.Value(desktopSecretBagKey{}).(map[string]string)
	return bag
}

// WithDesktopSecret carries a secret the GUI saved locally. The value is
// copied into the MaClawSrv message metadata and removed there before the
// message is stored. It is not logged.
func WithDesktopSecret(ctx context.Context, name, value string) context.Context {
	name = strings.TrimSpace(name)
	value = strings.TrimSpace(value)
	if name == "" || value == "" {
		return ctx
	}
	return context.WithValue(ctx, desktopSecretKey{}, desktopSecret{name: name, value: value})
}

// desktopAskRunOf is the run id of the plan-phase question this post
// answers, when the client named one.
func desktopAskRunOf(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	run, _ := ctx.Value(desktopAskRunKey{}).(string)
	return strings.TrimSpace(run)
}

// WithDesktopAskRun marks this post as the answer to one plan-phase ask.
func WithDesktopAskRun(ctx context.Context, run string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, desktopAskRunKey{}, strings.TrimSpace(run))
}

// desktopSenderMachineKey carries the computer the person's turn came from.
type desktopSenderMachineKey struct{}

// WithDesktopSenderMachine records which of the person's computers sent the
// turn. The relay answers a request on the newest live computer of that
// person, and that is not always the one the person is talking from: the
// second computer answers with ITS knowledge base, so a bot asked for the
// person's notes reads another computer's notes instead. The sender's machine
// travels with the turn so MaClawSrv can ask that computer directly.
func WithDesktopSenderMachine(ctx context.Context, machine string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	machine = strings.TrimSpace(machine)
	if machine == "" {
		return ctx
	}
	return context.WithValue(ctx, desktopSenderMachineKey{}, machine)
}

// desktopSenderMachine reads the computer the turn came from.
func desktopSenderMachine(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	machine, _ := ctx.Value(desktopSenderMachineKey{}).(string)
	return strings.TrimSpace(machine)
}

const (
	ScopeGlobal     = "global"
	ScopeDepartment = "department"
	ScopeUser       = "user"

	// DisabledMessage is what the Maclaw GUI shows when the bot feature is off.
	DisabledMessage = "服务器没有开通MBot功能"
)

// Grant turns the bot feature on for everyone, one department, or one user.
// No grants means the feature is off.
type Grant struct {
	ID       string `json:"id"`
	Scope    string `json:"scope"`
	TargetID string `json:"target_id,omitempty"`
	// DesktopBotLimit is how many of this grant's users may own a bot that
	// has a cloud desktop. Limits cascade user, then department from
	// nearest to root, then global, then the tenant default: a nil limit
	// inherits the next level, and every level nil is unlimited. Zero
	// means only bots with no desktop.
	DesktopBotLimit *int `json:"desktop_bot_limit,omitempty"`
}

// Directory resolves a user's department chain. Nil skips department grants.
type Directory interface {
	Email(ctx context.Context, userID string) (string, error)
	GroupID(ctx context.Context, email string) (string, error)
	ParentID(ctx context.Context, groupID string) (string, error)
}

// DesktopControl starts and stops the cloud desktop for one user.
type DesktopControl interface {
	Open(ctx context.Context, tenantID, userID string) (novncURL string, err error)
	Stop(ctx context.Context, tenantID, userID string) error
}

// Reply is the text from one MaClawSrv instance, plus a desktop handoff URL
// when that instance paused for a login or captcha.
// ReplyImage is one desktop screenshot shown in the bot chat.
// Data is standard base64, without a data: URL prefix.
type ReplyImage struct {
	MIME string `json:"mime"`
	Data string `json:"data"`
	// ID is the attachment id the GUI uses to refetch this picture.
	ID string `json:"attachment_id,omitempty"`
}

type Reply struct {
	Text               string `json:"text"`
	SendToUser         string `json:"send_to_user,omitempty"`
	NovncURL           string `json:"novnc_url,omitempty"`
	Handoff            bool   `json:"handoff,omitempty"`
	AttentionReason    string `json:"attention_reason,omitempty"`
	AskUserInputType   string `json:"ask_user_input_type,omitempty"`
	AskUserSecretName  string `json:"ask_user_secret_name,omitempty"`
	AskUserQuestion    string `json:"ask_user_question,omitempty"`
	AskUserOptionsJSON string `json:"ask_user_options_json,omitempty"`
	// AskUserTakeover is true when this turn needs a human to take over the
	// desktop. It is MaClawSrv's own structured bit (message metadata
	// ask_user_takeover), not a guess made from the reply text.
	AskUserTakeover bool         `json:"ask_user_takeover,omitempty"`
	Images          []ReplyImage `json:"images,omitempty"`
	Files           []ReplyFile  `json:"files,omitempty"`
	// TaskOutcome is MaClawSrv's measured task outcome for the run (empty
	// from an older MaClawSrv): anything but "done" means not finished,
	// whatever the reply text or run status says.
	TaskOutcome string `json:"task_outcome,omitempty"`
}

// PersonFacing returns the reply the person reads: the sentence the run
// spoke, never the assistant prose.
//
// The prose is the model's own working text. The GUI reads send_to_user
// and ignores it, but a client that renders `text` as the message body —
// the phone app does — showed the person the model's own account of what
// happened ("本机桌面工具本轮被限制，无法再执行构建命令") while the host
// knew the real cause all along. One message body on the wire, and it is
// the host's sentence.
//
// A reply with no sentence keeps its text: the run still said something,
// and the record must not lose it.
//
// It is applied where a reply goes out to a client (the settles and the
// delivery), so the body on the wire is always the host's sentence.
func (r Reply) PersonFacing() Reply {
	out := r
	if s := strings.TrimSpace(r.SendToUser); s != "" {
		out.Text = s
	}
	return out
}

// ReplyFile is one document the bot produced for this chat.
// Data is standard base64, without a data: URL prefix.
type ReplyFile struct {
	Name string `json:"name"`
	MIME string `json:"mime"`
	Data string `json:"data"`
}

func (s *Service) Enabled(ctx context.Context, tenantID, userID string) (bool, error) {
	_, err := s.loadForUser(ctx, tenantID, userID)
	if errors.Is(err, ErrDisabled) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// loadForUser reads the settings once and reports whether that user may use
// bots. Callers that also need the record reuse it instead of reading the
// store a second time, and the department chain is resolved only once.
func (s *Service) loadForUser(ctx context.Context, tenantID, userID string) (record, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return record{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return record{}, err
	}
	// No configured grants means the feature is open to every member; the
	// first grant an admin adds narrows access to that scope.
	if len(rec.Grants) == 0 {
		return rec, nil
	}
	// A user or global grant does not need the department walk. That walk is
	// a directory round trip on every bot message.
	if grantMatches(rec.Grants, userID, nil) {
		return rec, nil
	}
	if !grantMatches(rec.Grants, userID, s.departmentChain(directoryContext(ctx, tenantID), userID)) {
		return record{}, ErrDisabled
	}
	return rec, nil
}

func (s *Service) CreateGrant(ctx context.Context, tenantID string, in Grant) (Grant, error) {
	var created Grant
	_, err := s.mutateTenant(ctx, tenantID, func(rec *record) error {
		item, err := normalizeGrant(in, rec.Grants)
		if err != nil {
			return err
		}
		item.ID = newBotID()
		rec.Grants = append(rec.Grants, item)
		created = item
		return nil
	})
	if err != nil {
		return Grant{}, err
	}
	return created, nil
}

func (s *Service) DeleteGrant(ctx context.Context, tenantID, grantID string) error {
	grantID = strings.TrimSpace(grantID)
	_, err := s.mutateTenant(ctx, tenantID, func(rec *record) error {
		next := rec.Grants[:0]
		found := false
		for _, item := range rec.Grants {
			if item.ID == grantID {
				found = true
				continue
			}
			next = append(next, item)
		}
		if !found {
			return ErrNotFound
		}
		if next == nil {
			next = []Grant{}
		}
		rec.Grants = next
		return nil
	})
	return err
}

func (s *Service) BotsForUser(ctx context.Context, tenantID, userID string) ([]Bot, error) {
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Bot, 0)
	for _, bot := range rec.Bots {
		if bot.OwnerUserID == userID {
			out = append(out, withDesktopModeView(bot))
		}
	}
	return out, nil
}

func (s *Service) CreateBotForUser(ctx context.Context, tenantID, userID, name, description string) (Bot, error) {
	want := true
	return s.CreateBotForUserDesktop(ctx, tenantID, userID, name, description, &want)
}

// CreateBotForUserDesktop creates a bot. wantDesktop nil or true asks for a
// cloud desktop (subject to the grant limit). False creates a bot with no
// desktop, which is always allowed.
func (s *Service) CreateBotForUserDesktop(ctx context.Context, tenantID, userID, name, description string, wantDesktop *bool) (Bot, error) {
	if _, err := s.loadForUser(ctx, tenantID, userID); err != nil {
		return Bot{}, err
	}
	bot, err := s.createBot(ctx, tenantID, userID, name, description, true, wantDesktop, nil, "", nil)
	if err != nil {
		return Bot{}, err
	}
	return withDesktopModeView(bot), nil
}

// CreateBotForUserOnNode creates a bot on one server. An empty nodeID is the
// cloud computer, including when this user is pinned to a local node.
func (s *Service) CreateBotForUserOnNode(ctx context.Context, tenantID, userID, name, description string, wantDesktop *bool, nodeID string) (Bot, error) {
	if _, err := s.loadForUser(ctx, tenantID, userID); err != nil {
		return Bot{}, err
	}
	nodeID = strings.TrimSpace(nodeID)
	bot, err := s.createBot(ctx, tenantID, userID, name, description, true, wantDesktop, &nodeID, "", nil)
	if err != nil {
		return Bot{}, err
	}
	return withDesktopModeView(bot), nil
}

// CreateBotForUserDesktopKind is CreateBotForUserOnNode plus the bound
// desktopType is normalized; an unknown kind is invalid input. An Android
// kind forces the isolated mode: a redroid container never shares the
// owner's Linux screen.
func (s *Service) CreateBotForUserDesktopKind(ctx context.Context, tenantID, userID, name, description string, wantDesktop *bool, nodeID, desktopType string) (Bot, error) {
	if _, err := s.loadForUser(ctx, tenantID, userID); err != nil {
		return Bot{}, err
	}
	desktopType, err := desktop.NormalizeDesktopType(desktopType)
	if err != nil {
		return Bot{}, err
	}
	nodeID = strings.TrimSpace(nodeID)
	bot, err := s.createBot(ctx, tenantID, userID, name, description, true, wantDesktop, &nodeID, desktopType, nil)
	if err != nil {
		return Bot{}, err
	}
	return withDesktopModeView(bot), nil
}

// CreateBotForUserDesktopKindWithComputer is CreateBotForUserDesktopKind
// plus the computer this bot drives. computerNodeID is one of the caller's
// own desktop machines — a GUI desktop environment node has no srv, so the
// agent still runs on the cloud srv or on the srv in nodeID while the screen
// lands on that machine. Empty keeps the old behaviour: the owner's pin or
// the cloud computer decides.
func (s *Service) CreateBotForUserDesktopKindWithComputer(ctx context.Context, tenantID, userID, name, description string, wantDesktop *bool, nodeID, desktopType, computerNodeID string) (Bot, error) {
	nodeID = strings.TrimSpace(nodeID)
	return s.CreateBotForUserDesktopKindWithComputerChoice(ctx, tenantID, userID, name, description, wantDesktop, &nodeID, desktopType, computerNodeID)
}

// CreateBotForUserDesktopKindWithComputerChoice is
// CreateBotForUserDesktopKindWithComputer with an explicit "no choice"
// state. A nil nodeChoice leaves the account's bound node to decide where
// the agent runs (the admin bound that node to the account, and it has a
// maclawsrv, so the new bot runs there); an empty string asks for the
// public srv on purpose. A client that has no node to offer sends no
// choice at all, so it never overrides the binding.
func (s *Service) CreateBotForUserDesktopKindWithComputerChoice(ctx context.Context, tenantID, userID, name, description string, wantDesktop *bool, nodeChoice *string, desktopType, computerNodeID string) (Bot, error) {
	if _, err := s.loadForUser(ctx, tenantID, userID); err != nil {
		return Bot{}, err
	}
	desktopType, err := desktop.NormalizeDesktopType(desktopType)
	if err != nil {
		return Bot{}, err
	}
	computerNodeID = strings.TrimSpace(computerNodeID)
	if nodeChoice != nil {
		picked := strings.TrimSpace(*nodeChoice)
		nodeChoice = &picked
	}
	bot, err := s.createBot(ctx, tenantID, userID, name, description, true, wantDesktop, nodeChoice, desktopType, &computerNodeID)
	if err != nil {
		return Bot{}, err
	}
	return withDesktopModeView(bot), nil
}

func (s *Service) UpdateBotForUser(ctx context.Context, tenantID, userID, botID, name, description string) (Bot, error) {
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return Bot{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return Bot{}, ErrNotFound
	}
	bot, err := s.UpdateBot(ctx, tenantID, botID, name, description)
	if err != nil {
		return bot, err
	}
	return withDesktopModeView(bot), nil
}

func (s *Service) DeleteBotForUser(ctx context.Context, tenantID, userID, botID string) error {
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return ErrNotFound
	}
	return s.DeleteBot(ctx, tenantID, botID)
}

type replyAttachment struct {
	Type     string `json:"type"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

// replyImages keeps the latest desktop screenshot. Anything that is not a
// PNG or JPEG, or that is too large to be one screenshot, stays off the reply.
func replyImageData(raw string) (string, bool) {
	const maxShot = 1_200_000
	data := strings.TrimSpace(raw)
	if data == "" || len(data) > maxShot || len(data)%4 != 0 {
		return "", false
	}
	for i := 0; i < len(data); i++ {
		c := data[i]
		if c == '=' {
			if i < len(data)-2 {
				return "", false
			}
			continue
		}
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/') {
			return "", false
		}
	}
	return data, true
}

// replyFiles keeps the latest file on this reply. The chat does not choose a
// type. A path-like name, or a payload that is not base64, stays off the
// reply. A screenshot stays on Images.
func replyImageMIME(raw string) bool {
	mime := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	return mime == "image/png" || mime == "image/jpeg" || mime == "image/jpg"
}

func replyFiles(attachments []replyAttachment) []ReplyFile {
	// The same cap MaClawSrv attaches files under (desktop.FileDeliverBase64Max).
	// 200 000 here dropped a 365 KB PDF that MaClawSrv had attached, while
	// the bot said it was attached (papers 2026-11-12 06:28, Bot 4).
	maxFile := desktop.FileDeliverBase64Max
	var kept []ReplyFile
	for i := len(attachments) - 1; i >= 0; i-- {
		item := attachments[i]
		if strings.TrimSpace(item.Type) != "file" {
			continue
		}
		// A delivered screenshot that fits an inline image is shown that way.
		// One that is too large stays a file the person can still save.
		if replyImageMIME(item.MimeType) {
			if _, ok := replyImageData(item.Data); ok {
				continue
			}
		}
		name := replyFileName(item.FileName)
		mime := replyFileMIME(item.MimeType)
		if name == "" || mime == "" {
			continue
		}
		data, ok := replyFileData(item.Data, maxFile)
		if !ok {
			continue
		}
		kept = append(kept, ReplyFile{Name: name, MIME: mime, Data: data})
		if len(kept) == 8 {
			break
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept
}

func replyFileName(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
		return ""
	}
	if len([]rune(name)) > 80 {
		return ""
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return name
}

func replyFileMIME(raw string) string {
	mime := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	if mime == "" {
		return "application/octet-stream"
	}
	parts := strings.Split(mime, "/")
	if len(parts) != 2 || !replyMIMEToken(parts[0]) || !replyMIMEToken(parts[1]) {
		return ""
	}
	return mime
}

func replyMIMEToken(part string) bool {
	if part == "" || len(part) > 127 {
		return false
	}
	for i := 0; i < len(part); i++ {
		c := part[i]
		letter := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if i == 0 {
			if !letter {
				return false
			}
			continue
		}
		if !letter && c != '.' && c != '+' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func replyFileData(raw string, max int) (string, bool) {
	data := strings.TrimSpace(raw)
	if data == "" || len(data) > max || len(data)%4 != 0 {
		return "", false
	}
	for i := 0; i < len(data); i++ {
		c := data[i]
		if c == '=' {
			if i < len(data)-2 {
				return "", false
			}
			continue
		}
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/') {
			return "", false
		}
	}
	return data, true
}

func replyImages(attachments []replyAttachment) []ReplyImage {
	for i := len(attachments) - 1; i >= 0; i-- {
		item := attachments[i]
		kind := strings.TrimSpace(item.Type)
		mime := strings.ToLower(strings.TrimSpace(item.MimeType))
		if i := strings.IndexByte(mime, ';'); i >= 0 {
			mime = strings.TrimSpace(mime[:i])
		}
		if mime == "image/jpg" {
			mime = "image/jpeg"
		}
		// action=screenshot uses type image. action=deliver of a png uses
		// type file. Both are the picture the person asked to see.
		if kind == "image" {
			if mime != "image/png" && mime != "image/jpeg" {
				continue
			}
		} else if kind == "file" && replyImageMIME(item.MimeType) {
			if mime != "image/png" && mime != "image/jpeg" {
				continue
			}
		} else {
			continue
		}
		data, ok := replyImageData(item.Data)
		if !ok {
			continue
		}
		return []ReplyImage{{MIME: mime, Data: data}}
	}
	return nil
}

// PostMessage sends one command to that user's MaClawSrv instance.
// It opens the user's cloud desktop first. MaClawSrv stops the desktop when
// this user has no run left. A transport failure here also stops it, because
// MaClawSrv never saw the command.
func (s *Service) PostMessage(ctx context.Context, tenantID, userID, botID, content string) (Reply, error) {
	return s.PostMessagePhase(ctx, tenantID, userID, botID, content, "", "")
}

type desktopCommitmentIDKey struct{}

func withDesktopCommitmentID(ctx context.Context, commitmentID string) context.Context {
	commitmentID = strings.TrimSpace(commitmentID)
	if ctx == nil {
		ctx = context.Background()
	}
	if commitmentID == "" {
		return ctx
	}
	return context.WithValue(ctx, desktopCommitmentIDKey{}, commitmentID)
}

func desktopCommitmentIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(desktopCommitmentIDKey{}).(string)
	return strings.TrimSpace(v)
}

type desktopTaskLabelKey struct{}

// withDesktopTaskLabel names the work a post continues. The task list shows
// the name of a duty, and the sentence a host posts ("桌面已自动交还给你…")
// is an instruction to the bot, not the name of the work.
func withDesktopTaskLabel(ctx context.Context, label string) context.Context {
	label = strings.TrimSpace(label)
	if ctx == nil {
		ctx = context.Background()
	}
	if label == "" {
		return ctx
	}
	return context.WithValue(ctx, desktopTaskLabelKey{}, label)
}

func desktopTaskLabelFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(desktopTaskLabelKey{}).(string)
	return strings.TrimSpace(v)
}

// BotAdmission is one desktop command MaClawSrv has accepted.
// Settled means the reply is already in Reply. Otherwise RunID keeps
// running after this call returns, and DesktopRunResult reports it later.
// ClientMessageID is the per-turn key this admission travelled under; the
// caller echoes it back so a retry of a lost answer stays idempotent.
type BotAdmission struct {
	Accepted        bool
	Settled         bool
	RunID           string
	CommitmentID    string
	Reply           Reply
	ClientMessageID string
	// Session is the srv conversation this post was admitted into (the bot
	// id, or a per-run thread). The GUI echoes it back as continue_session
	// when the person is following up in that conversation.
	Session string
	// RoutedVia says how the server chose Session when the client named
	// none: "sticky" or "content" (main otherwise); RoutedTitle names the
	// task it went to, for the client to show.
	RoutedVia   string
	RoutedTitle string
	// Kind is the server's decision for this message (new, supplement,
	// change, stop, pause, continue, reply, ask, schedule, status).
	// Ack is the first sentence, when one was ready inside the budget.
	// Queued means Hub is holding the message until a slot or the keyboard
	// is free. Held means the person still has the keyboard.
	Kind      string
	Ack       string
	Pace      string
	Phase     string
	Spec      bool
	Undecided bool
	Queued    bool
	Held      bool
	Position  int
	// Instruction is the work order Intake wrote. The GUI stores it on the
	// timer it shows, so a follow-up is not saved as the raw sentence alone.
	Instruction string
	Persona     string
	Schedule    *DesktopSchedule
	// Joined: a continuation of a handoff another post already continued.
	// It has no turn of its own; RunID, when set, is that other post's run.
	Joined bool
}

// PostMessagePhase is PostMessage with the bot turn phase. An empty phase
// leaves the body as content plus the session key, so an older client keeps
// working. plan and execute travel as message metadata bot_phase.
// clientMessageID is the caller's per-turn key; see deliverDesktopMessage.
func (s *Service) PostMessagePhase(ctx context.Context, tenantID, userID, botID, content, phase, clientMessageID string) (Reply, error) {
	return s.PostMessagePhaseIn(ctx, tenantID, userID, botID, content, phase, clientMessageID, "")
}

// PostMessagePhaseIn is PostMessagePhase with a continue_session: the srv
// conversation the caller is following up in, or the bot id for a new
// independent message.
func (s *Service) PostMessagePhaseIn(ctx context.Context, tenantID, userID, botID, content, phase, clientMessageID, continueSession string) (Reply, error) {
	admission, err := s.deliverDesktopMessage(ctx, tenantID, userID, botID, content, phase, clientMessageID, continueSession, false, "")
	return admission.Reply, err
}

// AdmitDesktopMessage accepts the command and returns as soon as MaClawSrv
// has a run. The desktop stays occupied until that run finishes. The reply
// is read later with DesktopRunResult. A server that still answers in this
// call returns Settled with the reply.
//
// clientMessageID names this one turn. MaClawSrv replays the run a key
// already started instead of starting a second one, so a caller whose
// admission answer was lost can send the same key again without doubling
// the work.
func (s *Service) AdmitDesktopMessage(ctx context.Context, tenantID, userID, botID, content, phase, clientMessageID string) (BotAdmission, error) {
	return s.AdmitDesktopMessageIn(ctx, tenantID, userID, botID, content, phase, clientMessageID, "")
}

// AdmitDesktopMessageIn is AdmitDesktopMessage with a continue_session.
func (s *Service) AdmitDesktopMessageIn(ctx context.Context, tenantID, userID, botID, content, phase, clientMessageID, continueSession string) (BotAdmission, error) {
	return s.AdmitDesktopMessageAct(ctx, tenantID, userID, botID, content, phase, clientMessageID, continueSession, "")
}

// AdmitDesktopMessageAct is AdmitDesktopMessageIn with an explicit keyboard
// action. "return" is the 交还 button: it gives the keyboard back. Any other
// post leaves the keyboard where it is.
func (s *Service) AdmitDesktopMessageAct(ctx context.Context, tenantID, userID, botID, content, phase, clientMessageID, continueSession, action string) (BotAdmission, error) {
	return s.deliverDesktopMessage(ctx, tenantID, userID, botID, content, phase, clientMessageID, continueSession, true, action)
}

// desktopAckContent is what an ack may echo: the person's own words. A
// continuation's content is the control instruction, not their words, so the
// ack falls back to its generic line instead of quoting it.
func desktopAckContent(content string, continuation bool) string {
	if continuation {
		return ""
	}
	return content
}

// desktopHeldAck is the truthful first line of a message parked behind a
// live desktop handoff: the keyboard is still the person's, so nothing can
// start until they finish or hand it back. Naming that state beats an ack
// that sounds like the task already started.
const desktopHeldAck = "这条先排着：桌面还在等你完成上一步（登录、验证或支付确认）。你在桌面上做完并点「交还给 bot」后，我马上开始做；如果那一步已经不做了，等它过期后我也会自动开始。"

const desktopHeldAckHant = "這條先排著：桌面還在等你完成上一步（登入、驗證或支付確認）。你在桌面上做完並點「交還給 bot」後，我馬上開始做；如果那一步已經不做了，等它過期後我也會自動開始。"

// desktopQueuedAck returns the first sentence a queued message shows when the
// intake LLM produced no ack of its own (timeout or fallback). It names the
// person's own command — clipped to a short lead — so the reply reads like
// an understanding of their task, not a canned line.
func desktopQueuedAck(lang, content string) string {
	trimmed := strings.TrimSpace(content)
	c := clipDesktopRunes(trimmed, 24)
	if !desktopbot.HostLangPrefersChinese(lang, trimmed) {
		if c == "" {
			return "Queued — I'll take it when the current work finishes."
		}
		if c != trimmed {
			c += "…"
		}
		return "Queued \"" + c + "\" — I'll take it when the current work finishes."
	}
	if desktopbot.NormalizeHostLang(lang) == "zh-Hant" {
		if c == "" {
			return "收到，這條先排著，忙完就接著做。"
		}
		if c != trimmed {
			c += "…"
		}
		return "收到「" + c + "」，先排著，忙完就接著做。"
	}
	if c == "" {
		return "收到，这条先排着，忙完就接着做。"
	}
	if c != trimmed {
		c += "…"
	}
	return "收到「" + c + "」，先排着，忙完就接着做。"
}

// desktopStartedAck is the immediate reply for a message this turn runs now.
// It never says 排着/忙完: the run has already started, so a queuing phrase
// would describe something the person's own message is not doing. When the
// turn then fails, the failure reply is the only other line and the two do
// not contradict each other.
func desktopStartedAck(content string) string {
	trimmed := strings.TrimSpace(content)
	c := clipDesktopRunes(trimmed, 24)
	if c == "" {
		return "收到，这就开始做。"
	}
	if c != trimmed {
		c += "…"
	}
	return "收到「" + c + "」，这就开始做。"
}

// desktopStartedAckWithContext produces a natural, context-grounded fallback
// acknowledgement when intake did not return an LLM-authored ack (for example,
// on a classifier timeout). When the message is a short follow-up on an
// existing thread with a known title (like "可以了，你再试一次"), it names the
// thread's task instead of robotically echoing the user's raw words.
func desktopStartedAckWithContext(lang, content string, continues bool, threadTitle string) string {
	trimmed := strings.TrimSpace(desktopAckContent(content, continues))
	title := clipDesktopRunes(strings.TrimSpace(threadTitle), 24)
	useTitle := title != "" && (continues || trimmed == "" || len([]rune(trimmed)) <= 16)
	target := trimmed
	if useTitle {
		target = title
	}
	c := clipDesktopRunes(target, 24)
	if c != target {
		c += "…"
	}
	if !desktopbot.HostLangPrefersChinese(lang, content) {
		if c == "" {
			return "Got it, I'm on it now."
		}
		if useTitle {
			return "Got it, continuing with \"" + c + "\" now."
		}
		return "Got it, working on \"" + c + "\" now."
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh-hant") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh-tw") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh-hk") {
		if c == "" {
			return "好的，我這就接著處理。"
		}
		if useTitle {
			return "好的，我這就接著處理「" + c + "」。"
		}
		return "好的，我這就去處理「" + c + "」。"
	}
	if c == "" {
		return "好的，我这就接着处理。"
	}
	if useTitle {
		return "好的，我这就接着处理「" + c + "」。"
	}
	return "好的，我这就去处理「" + c + "」。"
}

func (s *Service) deliverDesktopMessage(ctx context.Context, tenantID, userID, botID, content, phase, clientMessageID, continueSession string, admit bool, action string) (outAdmission BotAdmission, outErr error) {
	// A password typed into the message is taken out here, before routing,
	// intake (an LLM call that may write a schedule row), the turn queue, or
	// any log sees the text. The value rides only in the MaClawSrv metadata.
	content, inlineSecrets := desktopbot.CaptureInlineSecrets(strings.TrimSpace(content))
	content = strings.TrimSpace(content)
	if replayBag := desktopSecretBag(ctx); len(replayBag) > 0 {
		if inlineSecrets == nil {
			inlineSecrets = map[string]string{}
		}
		for name, value := range replayBag {
			if _, ok := inlineSecrets[name]; !ok {
				inlineSecrets[name] = value
			}
		}
	}
	secretBag := map[string]string{}
	for name, value := range inlineSecrets {
		secretBag[name] = value
	}
	if secret, ok := ctx.Value(desktopSecretKey{}).(desktopSecret); ok && desktopbot.ValidSecretName(secret.name) && secret.value != "" {
		secretBag[secret.name] = secret.value
	}
	ctx = withDesktopSecretBag(ctx, secretBag)
	phase = strings.TrimSpace(phase)
	if content == "" {
		return BotAdmission{}, fmt.Errorf("%w: message is required", ErrInvalidInput)
	}
	// One key per turn, whether the caller named it or not. The key is what
	// lets a lost admission answer be asked again: MaClawSrv answers a
	// repeated key with the run that key already started.
	if turnKey := strings.TrimSpace(clientMessageID); turnKey != "" {
		clientMessageID = turnKey
	} else {
		clientMessageID = fmt.Sprintf("bot-turn-%d", time.Now().UnixNano())
	}
	pipelineStarted := time.Now()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		traceBot(botID, "load_user", err, "tenant", tenantID, "user", userID)
		return BotAdmission{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		traceBot(botID, "load_bot", ErrNotFound, "tenant", tenantID, "user", userID)
		return BotAdmission{}, ErrNotFound
	}
	botID = rec.Bots[index].ID
	instanceID := rec.Bots[index].InstanceID
	for name, value := range secretBag {
		upper := strings.ToUpper(strings.TrimSpace(name))
		if (upper == "PAYMENT_PASSWORD" || strings.HasPrefix(upper, "PAYMENT_PASSWORD_")) && strings.TrimSpace(value) != "" {
			_, _ = s.FillBotSecret(ctx, tenantID, userID, botID, upper, value)
			delete(secretBag, name)
		}
	}
	// The desktop state of this command: the owner's desktop, or this bot's
	// own display when it is isolated.
	desktopUser := desktopUserForBot(userID, rec.Bots[index])
	isolated := botIsolated(rec.Bots[index])
	continues, explicit := desktopContinuation(ctx, action, content)
	// A hand-back press ends the takeover: the explicit return action or the
	// button label typed by the client. A context-marked post is the automatic
	// resume replaying that press — it must not yank the keyboard back when
	// the person grabbed the screen again, so it parks instead.
	_, autoResume := ctx.Value(desktopContinuationKey{}).(bool)
	handBackPress := continues && !autoResume
	paymentContinuationDuplicate := false
	paymentEpisodeClaimed := false
	paymentContinuationPosted := false
	if admit && !desktopReplay(ctx) && continues {
		joined, ok, release := s.joinDesktopContinue(tenantID, userID, desktopUser, botID, clientMessageID, explicit)
		if ok {
			if handBackPress {
				// Joining returns before the post, so the deferred drain
				// below never runs. The continuation this press joins may
				// be parked only because the person still had the keyboard;
				// releasing it without draining leaves that task waiting for
				// the 30s sweep. The pin stays owned by that continuation:
				// this press has no settle of its own, and writing its key
				// here would stop the real turn from clearing the pin or
				// giving the keyboard back if it fails.
				if err := s.endDesktopTakeover(ctx, tenantID, desktopUser, rec.Bots[index]); err != nil {
					return BotAdmission{}, err
				}
				s.releaseDesktopKeyboard(tenantID, desktopUser, botID, s.desktopContinueOwnerTurn(tenantID, userID, botID))
				s.drainDesktopQueue(tenantID, userID, botID)
			}
			traceBot(botID, "continue_joined", nil, "run", joined.RunID, "settled", traceYes(joined.Settled))
			return joined, nil
		}
		defer func() {
			if paymentContinuationDuplicate {
				release(BotAdmission{}, errDesktopPaymentContinuationDuplicate)
				return
			}
			release(outAdmission, outErr)
		}()
	}
	traceBot(botID, "post_begin", nil,
		"tenant", tenantID,
		"user", userID,
		"instance", instanceID,
		"phase", phase,
		"content_len", strconv.Itoa(len(content)),
		"srv", botlogHost(rec.BaseURL),
	)
	// A no-computer bot still lives on the srv that created its instance;
	// desktop mode does not migrate that instance. Even when the node has no
	// desktop, its srv remains the only srv that can serve this bot. Never
	// repost the instance to the cloud merely because the node link is stale:
	// the cloud does not have that instance, and the write would fail later or
	// hit the wrong state.
	noDesktop := botNone(rec.Bots[index])
	botNode := strings.TrimSpace(rec.Bots[index].NodeID)
	// A bot created before the node capability check may still point at a
	// srv-only node. A 1:1 desktop command can never open that computer, so
	// stop before token exchange and name the broken configuration.
	// A group-room wake is the exception. The room displays only action=say,
	// and say does not open the computer. Refusing here leaves the mailbox
	// note marked woken, and that note is not retried, so the person never
	// hears a reply. The turn stays a desktop turn: a later tool that needs
	// the computer still fails on its own. xwake- and xdel- stay refused.
	roomWake := strings.HasPrefix(strings.TrimSpace(clientMessageID), "xroom-")
	collabWake := strings.HasPrefix(strings.TrimSpace(clientMessageID), "xcollab-")
	if !noDesktop && botNode != "" && s.LanDesktopAvailable != nil && !s.LanDesktopAvailable(ctx, tenantID, botNode) && !roomWake && !collabWake {
		return BotAdmission{}, ErrBotComputerUnavailable
	}
	gate := rec
	if botNode != "" {
		if view, ok := nodeView(rec, botNode); ok {
			gate = view
		}
	}
	if err := configured(gate); err != nil {
		traceBot(botID, "configured", err, "dur_ms", traceMS(time.Since(pipelineStarted)))
		return BotAdmission{}, err
	}
	// Classify and steer BEFORE thread routing: chat replies, status queries,
	// schedules, and running-task controls never open a thread, so running
	// intake first avoids a wasted /bot-threads/route LLM round-trip for every
	// non-task message across all languages without any keyword shortcuts.
	var route desktopRoute
	var fresh record
	var token string
	haveToken := false
	action = strings.ToLower(strings.TrimSpace(action))
	var intakeAck, intakeKind, intakePace, intakePhase string
	var intakeSpec, intakeUndecided bool
	intakeCommitmentID := desktopCommitmentIDFrom(ctx)
	button := strings.TrimSpace(phase) == "execute"
	if !desktopReplay(ctx) {
		next, steered, handled, steerErr := s.steerDesktopMessage(ctx, desktopSteerRequest{
			TenantID: tenantID, UserID: userID, DesktopUser: desktopUser, BotID: botID,
			InstanceID: instanceID, Content: content, Phase: phase,
			ClientMessageID: clientMessageID, ContinueSession: continueSession,
			Action: action, Admit: admit, NoDesktop: noDesktop, NodeID: botNode,
			AskRun:   desktopAskRunOf(ctx),
			Rec:      &rec,
			TokenRec: &fresh, Token: &token, HaveToken: haveToken,
		})
		if strings.TrimSpace(token) != "" {
			haveToken = true
		}
		if steerErr != nil {
			return BotAdmission{}, steerErr
		}
		if handled {
			if steered.ClientMessageID == "" {
				steered.ClientMessageID = clientMessageID
			}
			if steered.Settled && strings.TrimSpace(steered.Reply.SendToUser) == "" {
				steered.Reply.SendToUser = firstNonEmptyString(steered.Reply.Text, steered.Ack)
			}
			if steered.Kind == "reply" {
				// The reply was written by the srv's own model, and the
				// srv needs this owner's model config to keep writing it.
				// The settled path does not prepare the instance, so the
				// config is ensured here.
				chatRec := rec
				if haveToken {
					chatRec = fresh
				}
				s.ensureOwnerLLMForChat(ctx, tenantID, chatRec, userID, noDesktop, botID)
			}
			return steered, nil
		}
		content = next
		intakeAck, intakeKind = steered.Ack, steered.Kind
		intakePace, intakePhase = steered.Pace, steered.Phase
		intakeSpec, intakeUndecided = steered.Spec, steered.Undecided
		if strings.TrimSpace(steered.CommitmentID) != "" {
			intakeCommitmentID = strings.TrimSpace(steered.CommitmentID)
		}
	}
	// Thread routing runs only for messages that actually open or continue a
	// task run. With no explicit continue_session, the sticky window and then
	// srv's content routing over the bot's persisted threads pick the session.
	if !hubStartedTurn(clientMessageID) && desktopCanonicalContinue(botID, continueSession) == "" {
		if sticky, replay := s.peekDesktopRouteState(tenantID, userID, botID, clientMessageID); !replay {
			step := time.Now()
			var routeErr error
			if !haveToken {
				if f, tk, err := s.ownerTokenOn(ctx, tenantID, userID, botNode); err == nil {
					fresh, token, haveToken = f, tk, true
				} else {
					routeErr = err
				}
			}
			if haveToken {
				route, routeErr = s.routeDesktopMessage(ctx, tenantID, userID, &fresh, &token, instanceID, botID, content, sticky, noDesktop)
			}
			if nodeLinkOffline(routeErr) {
				if admission, offlineErr, parked := s.nodeOfflineAdmission(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, continues, routeErr); parked || offlineErr != nil {
					traceBot(botID, "route_done", offlineErr, "via", route.Via, "dur_ms", traceMS(time.Since(step)))
					if parked {
						return admission, nil
					}
					return BotAdmission{}, offlineErr
				}
			}
			if !haveToken && sticky != "" {
				route = desktopRoute{Session: sticky, Via: "sticky"}
			}
			traceBot(botID, "route_done", nil, "via", route.Via, "dur_ms", traceMS(time.Since(step)))
			if route.Via == "content" && desktopSessionIsThread(botID, route.Session) {
				continueSession = route.Session
			}
		}
	}
	ctx = withDesktopCommitmentID(ctx, intakeCommitmentID)
	if !button {
		if intakePhase == "plan" {
			phase = "plan"
		} else {
			phase = "execute"
		}
	}
	// The container's memory is read from desktopd. Over the line, this run
	// waits in the same queue as a busy desktop and starts when a later
	// read is under the line.
	if admit && !noDesktop && !hubStartedTurn(clientMessageID) {
		pressed, memErr := s.desktopMemoryState(desktoppool.WithComputer(ctx, botNode), tenantID, userID)
		if errors.Is(memErr, desktoppool.ErrNotAssigned) {
			if botNode != "" {
				return BotAdmission{}, ErrBotComputerUnavailable
			}
			return BotAdmission{}, ErrCloudDesktopUnassigned
		}
		if nodeSessionMissing(memErr) {
			if admission, offlineErr, parked := s.nodeOfflineAdmission(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, continues, memErr); parked || offlineErr != nil {
				if parked {
					return admission, nil
				}
				return BotAdmission{}, offlineErr
			}
		}
		if pressed {
			// A replay is the queue itself. Returning the error puts the item
			// back instead of starting it or queueing a second copy.
			if desktopReplay(ctx) || desktopQueueSuppressed(ctx) {
				return BotAdmission{}, ErrDesktopMemory
			}
			pos, qerr := s.enqueueDesktopMessage(tenantID, userID, botID, desktopQueueItem{
				ClientMessageID: clientMessageID,
				Content:         content,
				Lang:            desktopLangOf(ctx),
				Phase:           phase,
				ContinueSession: continueSession,
				Kind:            "new",
				CommitmentID:    intakeCommitmentID,
				Instruction:     content,
				Ack:             desktopMemoryLine,
				WaitKind:        desktopQueueWaitMemory,
				Surface:         queueSurfaceFrom(ctx),
				Secrets:         desktopSecretBag(ctx),
				NoteIDs:         dispatchNotes(ctx),
				Continuation:    continues,
			})
			if qerr == nil {
				return BotAdmission{Accepted: true, Queued: true, Position: pos, Ack: desktopMemoryLine, Kind: "new", Pace: intakePace, Phase: intakePhase, Spec: intakeSpec, Undecided: intakeUndecided, ClientMessageID: clientMessageID}, nil
			}
		}
	}
	// One non-terminal admit per user. The reserve is visible to the next
	// scan before the lock drops. The long message post stays outside it.
	releaseTurn, claim, busyErr := s.claimDesktopTurnPref(tenantID, userID, botID, clientMessageID, content, phase, continueSession)
	if busyErr != nil {
		traceBot(botID, "desktop_busy", busyErr, "dur_ms", traceMS(time.Since(pipelineStarted)))
		if noDesktop && errors.Is(busyErr, ErrDesktopBusy) {
			return BotAdmission{}, ErrNoDesktopTurn
		}
		if admit && errors.Is(busyErr, ErrDesktopBusy) && !desktopQueueSuppressed(ctx) && !hubStartedTurn(clientMessageID) {
			// The task acknowledged by intake is not running yet: it is
			// waiting behind the live run. Lead with that fact instead of
			// showing only intake's "I am doing X now" sentence, which would
			// read as already under way while the old run keeps working (and
			// can still hand the desktop over for its own step).
			queuedAck := desktopQueuedAck(desktopLangOf(ctx), desktopAckContent(content, continues))
			taskAck := strings.TrimSpace(intakeAck)
			if taskAck != "" {
				queuedAck = queuedAck + "\n" + taskAck
			}
			// Queue replay already holds the durable row as "starting". Do
			// not enqueue a second copy (or wipe secrets on the first via
			// dispatch's finishQueued("running") path) — tell the drain to
			// re-park the same item.
			if desktopReplay(ctx) {
				return BotAdmission{Accepted: true, Queued: true, Ack: queuedAck, Kind: "new", Pace: intakePace, Phase: intakePhase, Spec: intakeSpec, Undecided: intakeUndecided, ClientMessageID: clientMessageID}, nil
			}
			pos, qerr := s.enqueueDesktopMessage(tenantID, userID, botID, desktopQueueItem{
				ClientMessageID: clientMessageID,
				Content:         content,
				Lang:            desktopLangOf(ctx),
				Phase:           phase,
				ContinueSession: continueSession,
				Kind:            "new",
				CommitmentID:    intakeCommitmentID,
				Instruction:     content,
				// Store the task ack only: the queue line is added by whoever
				// renders a parked reply (held re-park prepends its own), so
				// persisting the combined line would repeat "先排着" later.
				Ack:          taskAck,
				Secrets:      desktopSecretBag(ctx),
				NoteIDs:      dispatchNotes(ctx),
				Continuation: continues,
			})
			if qerr == nil {
				return BotAdmission{Accepted: true, Queued: true, Position: pos, Ack: queuedAck, Kind: "new", Pace: intakePace, Phase: intakePhase, Spec: intakeSpec, Undecided: intakeUndecided, ClientMessageID: clientMessageID}, nil
			}
		}
		return BotAdmission{}, busyErr
	}
	defer releaseTurn()
	// The keyboard stays with the person until they press 交还 (action
	// "return"). A post on its own does not take it back.
	step := time.Now()
	var novnc string
	var opened bool
	// Accepting a message starts the server worker. It does not open the
	// cloud desktop; the first tool that needs a machine does that. err stays
	// nil: this step no longer calls Desktop.Open.
	traceBot(botID, "open_desktop", err,
		"instance", instanceID,
		"opened", traceYes(opened),
		"novnc", traceYes(strings.TrimSpace(novnc) != ""),
		"dur_ms", traceMS(time.Since(step)),
	)
	if err != nil {
		// The desktop did not change hands. If this bot was already waiting
		// for a login, the person still needs the keyboard on that browser.
		s.restoreDesktopKeyboard(tenantID, desktopUser, botID, clientMessageID)
		return BotAdmission{}, err
	}
	var payload struct {
		Message struct {
			Content     string            `json:"content"`
			Metadata    map[string]string `json:"metadata"`
			Attachments []replyAttachment `json:"attachments"`
		} `json:"message"`
		DesktopHandoff  bool   `json:"desktop_handoff"`
		AttentionReason string `json:"attention_reason"`
		Error           string `json:"error"`
		Async           bool   `json:"async"`
		Run             struct {
			ID       string            `json:"id"`
			Status   string            `json:"status"`
			Metadata map[string]string `json:"metadata"`
		} `json:"run"`
	}
	// The token exchange is a remote call: keep it off s.mu, so one slow
	// MaClawSrv cannot stall every other user's command.
	step = time.Now()
	var tokenErr error
	if !haveToken {
		fresh, token, tokenErr = s.ownerTokenOn(ctx, tenantID, userID, botNode)
	}
	traceBot(botID, "owner_token", tokenErr, "dur_ms", traceMS(time.Since(step)))
	if admission, stopErr, stop := s.failAdmit(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, desktopUser, instanceID, opened, continues, tokenErr); stop {
		return admission, stopErr
	}
	instancePath := "/api/v1/instances/" + url.PathEscape(rec.Bots[index].InstanceID)
	// Keep the rest of this instance and rewrite only the desktop owner.
	// Replacing the whole metadata map would drop the settings this bot
	// already has, and the next command would not be the same instance.
	// If those settings cannot be read, skip the write. A partial map would
	// replace them and the next command would not be this same bot.
	step = time.Now()
	metadata, writeMetadata, metaErr := s.desktopIdentityMetadata(ctx, &fresh, &token, instancePath, userID, tenantID, rec.Bots[index])
	traceBot(botID, "read_instance", metaErr, "instance", instanceID, "dur_ms", traceMS(time.Since(step)))
	if admission, stopErr, stop := s.failAdmit(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, desktopUser, instanceID, opened, continues, metaErr); stop {
		return admission, stopErr
	}
	step = time.Now()
	// MaClawSrv treats any metadata body as a change: it rewrites the instance
	// and records an audit event. Skip that when the identity is already set.
	if !writeMetadata {
		traceBot(botID, "patch_instance", nil, "instance", instanceID, "skipped", "yes", "dur_ms", traceMS(time.Since(step)))
	} else if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPatch, instancePath, map[string]any{
		"metadata": metadata,
	}, nil); err != nil {
		traceBot(botID, "patch_instance", err, "instance", instanceID, "dur_ms", traceMS(time.Since(step)))
		if admission, stopErr, stop := s.failAdmit(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, desktopUser, instanceID, opened, continues, err); stop {
			return admission, stopErr
		}
	} else {
		traceBot(botID, "patch_instance", nil, "instance", instanceID, "dur_ms", traceMS(time.Since(step)))
	}
	step = time.Now()
	// A bot with no computer runs on the cloud srv, so its model config has to
	// land there. A node pin on the bot still routes the turn through that
	// node's srv, and pushing this owner's config at an offline node would
	// fail silently (or never run) and leave the cloud copy stale. The cloud
	// record is the one that carries the Bot-management pin in that case.
	llmRec := fresh
	if noDesktop {
		if public, loadErr := s.load(ctx, tenantID); loadErr == nil {
			llmRec = public
		}
	}
	llmErr := s.ensureBotOwnerLLM(ctx, tenantID, llmRec, userID)
	traceBot(botID, "owner_llm", llmErr,
		"group", botLLMServiceGroupID,
		"dur_ms", traceMS(time.Since(step)),
	)
	// The team search strategy rides the same route. A runtime that was
	// offline when the owner saved it in the MBot settings catches up here,
	// and a missed push is not fatal: the turn searches with the engines the
	// runtime already has.
	step = time.Now()
	searchErr := s.EnsureOwnerWebSearchStrategyForNode(ctx, tenantID, userID, botNode)
	traceBot(botID, "owner_search", searchErr, "dur_ms", traceMS(time.Since(step)))
	if admission, stopErr, stop := s.failAdmit(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, desktopUser, instanceID, opened, continues, llmErr); stop {
		return admission, stopErr
	}
	// MCP and skills are not required for the turn. A missed push is retried
	// on the next open; the tools read whatever MaClawSrv already has.
	step = time.Now()
	capErr := s.ensureBotCapabilities(ctx, tenantID, userID)
	traceBot(botID, "capabilities", capErr, "dur_ms", traceMS(time.Since(step)))
	if admit && continues {
		claim, claimErr := s.claimDesktopPaymentHandBack(ctx, tenantID, userID, &fresh, &token, instancePath, clientMessageID)
		switch {
		case claimErr == nil:
			if claim.Episode {
				// Only a verifying episode is a live duplicate. A terminal
				// episode never expires from the desktop ledger, and nodes
				// upgrade independently of Hub: treating one as a duplicate
				// would swallow every later non-payment hand-back on that
				// desktop (a login, a captcha) forever.
				if !claim.Claimed && claim.State == "verifying" {
					paymentContinuationDuplicate = true
					traceBot(botID, "payment_handback_duplicate", nil, "state", claim.State)
					return desktopContinueReply(clientMessageID, DesktopContinueJoinedLine), nil
				}
				paymentEpisodeClaimed = true
				defer func() {
					if !paymentContinuationPosted {
						releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
						defer cancel()
						s.releaseDesktopPaymentHandBackClaim(releaseCtx, tenantID, userID, &fresh, &token, instancePath, clientMessageID)
					}
				}()
				traceBot(botID, "payment_handback_claimed", nil, "state", claim.State)
			}
		case errors.Is(claimErr, ErrSrvNotFound):
			// A pre-fix node MaClawSrv does not have the endpoint. It cannot
			// have the new episode either, so the old continuation path remains
			// correct for that node until it is upgraded.
			traceBot(botID, "payment_handback_claim_unsupported", claimErr)
		default:
			if admission, stopErr, stop := s.failAdmit(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, desktopUser, instanceID, opened, continues, claimErr); stop {
				return admission, stopErr
			}
		}
	}
	if handBackPress {
		if err := s.endDesktopTakeover(ctx, tenantID, desktopUser, rec.Bots[index]); err != nil {
			return BotAdmission{}, err
		}
		s.releaseDesktopKeyboard(tenantID, desktopUser, botID, clientMessageID)
		defer s.drainDesktopQueue(tenantID, userID, botID)
	}
	path := instancePath + "/messages"
	messageMeta := map[string]string{"bot_id": rec.Bots[index].ID}
	// The operator's interface tag. MaClawSrv stamps it onto the run, and
	// every later host line — receipts, status rows, finish sentences — is
	// worded in it instead of fixed Chinese.
	if lang := desktopLangOf(ctx); lang != "" {
		messageMeta["bot_lang"] = lang
	}
	// The computer the person typed this on. MaClawSrv pins the relay to it,
	// so a bot that reads the person's knowledge reads the computer the
	// person is in front of, not whichever of their computers linked last.
	if machine := desktopSenderMachine(ctx); machine != "" {
		messageMeta["bot_sender_machine"] = machine
	}
	if paymentEpisodeClaimed {
		messageMeta["payment_handback_claim"] = strings.TrimSpace(clientMessageID)
	}
	if intakeCommitmentID != "" {
		messageMeta["commitment_id"] = intakeCommitmentID
	}
	// The task list names a duty by its label. A continuation carries the name
	// of the work it continues; one that carries no name says so in words
	// instead of letting the host's instruction become the title.
	if label := desktopTaskLabelFrom(ctx); label != "" {
		messageMeta["bot_task"] = label
	} else if continues {
		messageMeta["bot_task"] = desktopContinuationTaskLabel
	}
	if continues {
		messageMeta["desktop_continuation"] = "1"
	}
	if route.Via == "clarify" && route.Ambiguous {
		if payload := desktopRouteClarificationPayload(rec.Bots[index].ID, route.Candidates); payload != "" {
			messageMeta["bot_route_clarification"] = "1"
			messageMeta["bot_route_candidates_json"] = payload
		}
	}
	// The client's phase is ignored except an explicit execute, which is the
	// arrange/run button. Otherwise the intake phase is posted, and a missing
	// intake answer is execute. There is no keyword list.
	if button {
		phase = "execute"
		messageMeta["bot_phase_button"] = "1"
		messageMeta["computer_helper"] = "1"
	} else if phase != "plan" {
		phase = "execute"
	}
	messageMeta["bot_phase"] = phase
	messageMeta["bot_intake_phase"] = phase
	if noDesktop {
		messageMeta["bot_desktop"] = desktop.BotDesktopModeNone
		delete(messageMeta, "computer_helper")
	}
	if askRun, _ := ctx.Value(desktopAskRunKey{}).(string); strings.TrimSpace(askRun) != "" {
		messageMeta["bot_ask_run"] = strings.TrimSpace(askRun)
	}
	if secret, ok := ctx.Value(desktopSecretKey{}).(desktopSecret); ok && secret.name != "" && secret.value != "" {
		messageMeta["bot_secret_name"] = secret.name
		messageMeta["bot_secret_value"] = secret.value
	}
	for name, value := range desktopSecretBag(ctx) {
		messageMeta[desktopbot.SecretMetaPrefix+name] = value
	}
	if hubWakeKey(clientMessageID) {
		// MaClawSrv words a mailbox wake as a turn the person did not send
		// in the 1:1 chat. A group-room wake is still that kind of turn, and
		// bot_room tells the reply lead the person is waiting in the room.
		// A cross-user collaboration wake sets bot_collab so no-desktop bots
		// can still answer via notify_main.
		messageMeta["bot_wake"] = "1"
		if strings.HasPrefix(strings.TrimSpace(clientMessageID), "xroom-") {
			messageMeta["bot_room"] = "1"
			if id := singleRoomID(content); id != "" {
				messageMeta["bot_room_id"] = id
			}
		}
		if strings.HasPrefix(strings.TrimSpace(clientMessageID), "xcollab-") {
			messageMeta["bot_collab"] = "1"
		}
	}
	for k, v := range botStyleMeta(&rec, rec.Bots[index].ID) {
		messageMeta[k] = v
	}
	messageBody := map[string]any{
		"content":            content,
		"client_session_key": claim.session,
		"metadata":           messageMeta,
		// The per-turn key travels in the body, where MaClawSrv reads it as
		// client_message_id. A repeated key replays the run it already
		// started, so the admit retry in the caller — and the 401 re-send
		// below — cannot start the work twice.
		"client_message_id": clientMessageID,
	}
	step = time.Now()
	// MaClawSrv is always asked for the run id first and the answer later.
	// A synchronous post kept this turn's empty reserve in the ledger for
	// the whole run: the task list showed the reserve (「排队中」, no run id)
	// next to the run MaClawSrv was driving (「进行中」, with a run id) — one
	// piece of work, two cards — and the run died with the client's
	// connection instead of living as long as the work does.
	postCtx := preferAsync(ctx)
	callErr := s.authAsOwner(postCtx, tenantID, userID, &fresh, &token, http.MethodPost, path, messageBody, &payload)
	if callErr == nil {
		paymentContinuationPosted = true
	}
	// MaClaw checks readiness before it opens the desktop or starts the
	// agent, so this 400 did not run the command. A wiped model config is
	// the case the skip cannot see; push it once more and send the same
	// command again.
	if llmConfigIncomplete(callErr) {
		gate, repaired, repairErr := s.repairIncompleteOwnerLLM(ctx, tenantID, fresh, userID)
		traceBot(botID, "owner_llm_repair", repairErr, "instance", instanceID, "retried", traceYes(repaired))
		if repairErr != nil {
			callErr = repairErr
		} else if repaired {
			callErr = s.authAsOwner(postCtx, tenantID, userID, &fresh, &token, http.MethodPost, path, messageBody, &payload)
			if llmConfigIncomplete(callErr) {
				s.noteOwnerLLMRepairFailed(ctx, tenantID, userID, gate)
			}
		}
	}
	if callErr == nil {
		paymentContinuationPosted = true
		s.clearOwnerLLMRepairNote(ctx, tenantID, userID)
	}
	traceBot(botID, "post_message", callErr,
		"instance", instanceID,
		"phase", phase,
		"timeout", traceYes(desktopCallTimedOut(callErr)),
		"dur_ms", traceMS(time.Since(step)),
	)
	if callErr != nil {
		admission, offlineErr, parked := s.nodeOfflineAdmission(ctx, admit, tenantID, userID, botID, botNode, clientMessageID, content, phase, continueSession, continues, callErr)
		if parked {
			return admission, offlineErr
		}
		if offlineErr != nil {
			if desktopReplay(ctx) {
				return BotAdmission{}, offlineErr
			}
			callErr = offlineErr
		}
	}
	// A 202 is the run id, not a finished command and not a timeout.
	// The desktop stays with that run until the follow-up sees it end.
	if callErr == nil && payload.Async && strings.TrimSpace(payload.Run.ID) != "" &&
		strings.TrimSpace(payload.Message.Content) == "" && strings.TrimSpace(payload.Error) == "" && !payload.DesktopHandoff {
		s.followAdmittedDesktopRun(admittedDesktopFollow{
			TenantID:        tenantID,
			UserID:          userID,
			BotID:           botID,
			InstanceID:      instanceID,
			Novnc:           novnc,
			RunID:           payload.Run.ID,
			Phase:           phase,
			Task:            content,
			Opened:          opened,
			Isolated:        isolated,
			Started:         pipelineStarted,
			ClientMessageID: clientMessageID,
			Session:         claim.session,
			DesktopUser:     desktopUser,
			Continuation:    continues,
		})
		traceBot(botID, "admit", nil,
			"instance", instanceID,
			"run", payload.Run.ID,
			"phase", phase,
			"dur_ms", traceMS(time.Since(pipelineStarted)),
		)
		via, title := routedFor(route, botID, claim.session)
		// The intake's first sentence is the immediate reply. When the LLM
		// timed out (the common slow case), name the person's own command so
		// the admit still reads like an understanding of the task. This turn
		// is running, not waiting in a line, so the fallback says so.
		ack := intakeAck
		if strings.TrimSpace(ack) == "" {
			ack = desktopStartedAckWithContext(desktopLangOf(ctx), content, continues, title)
		}
		if admit {
			return BotAdmission{Accepted: true, RunID: payload.Run.ID, ClientMessageID: clientMessageID, Session: claim.session, RoutedVia: via, RoutedTitle: title, Kind: intakeKind, Ack: ack, Pace: intakePace, Phase: intakePhase, Spec: intakeSpec, Undecided: intakeUndecided}, nil
		}
		// This caller asked for the answer on this call, so it waits for the
		// run and answers with what it said. The run belongs to the watcher
		// now, not to this request: a caller that goes away leaves the work
		// running, and its answer still lands in the chat.
		reply, waitErr := s.waitAdmittedDesktopReply(ctx, tenantID, userID, botID, payload.Run.ID)
		if waitErr != nil {
			return BotAdmission{}, waitErr
		}
		return BotAdmission{Accepted: true, RunID: payload.Run.ID, ClientMessageID: clientMessageID, Session: claim.session, RoutedVia: via, RoutedTitle: title, Kind: intakeKind, Ack: ack, Pace: intakePace, Phase: intakePhase, Spec: intakeSpec, Undecided: intakeUndecided, Reply: reply}, nil
	}
	if !isolated && payload.DesktopHandoff && !opened && strings.TrimSpace(novnc) == "" {
		// The worker asked this person to look. That open is the handoff,
		// not the message admit. A failure here leaves the run's reply.
		if url, did, openErr := s.openDesktop(ctx, tenantID, userID, instanceID, botID); openErr == nil {
			novnc, opened = url, did
		}
	}
	reply, settleErr := s.settleDesktopCommand(tenantID, userID, botID, instanceID, novnc, opened, desktopCommandBody{
		CallErr:     callErr,
		Text:        payload.Message.Content,
		Error:       payload.Error,
		Handoff:     payload.DesktopHandoff,
		Attention:   payload.AttentionReason,
		Metadata:    desktopSettleMeta(payload.Message.Metadata, payload.Run.Metadata),
		Attachments: payload.Message.Attachments,
		Turn:        clientMessageID,
		Waiting:     strings.TrimSpace(clientMessageID) != "",
		DesktopUser: desktopUser,
	})
	if settleErr != nil {
		return BotAdmission{}, settleErr
	}
	traceBot(botID, "post_end", nil,
		"instance", instanceID,
		"phase", phase,
		"text_len", strconv.Itoa(len(reply.Text)),
		"images", strconv.Itoa(len(reply.Images)),
		"handoff", traceYes(reply.Handoff),
		"attention", reply.AttentionReason,
		"ask", traceYes(reply.AskUserQuestion != "" || reply.AskUserSecretName != ""),
		"dur_ms", traceMS(time.Since(pipelineStarted)),
	)
	via, title := routedFor(route, botID, claim.session)
	return BotAdmission{Settled: true, Reply: reply, ClientMessageID: clientMessageID, Session: claim.session, RoutedVia: via, RoutedTitle: title, Kind: intakeKind, Ack: intakeAck, Pace: intakePace, Phase: intakePhase, Spec: intakeSpec, Undecided: intakeUndecided}, nil
}

// SettleFinishedRun is the settle a finished MaClawSrv run goes through:
// the visible sentence, the measured outcome, and the desktop bookkeeping.
func (s *Service) SettleFinishedRun(tenantID, userID, botID, instanceID, text string, meta map[string]string) (Reply, error) {
	return s.settleDesktopCommand(tenantID, userID, botID, instanceID, "", false, desktopCommandBody{
		Text:     text,
		Metadata: meta,
	})
}

// desktopCommandBody is the MaClawSrv message result, whether it arrived on
// the admitting call or on a later read of the run.
type desktopCommandBody struct {
	CallErr     error
	Text        string
	Error       string
	Handoff     bool
	Attention   string
	Metadata    map[string]string
	Attachments []replyAttachment
	Waiting     bool
	// Turn owns this settle (desktopTurnOf). A sibling run's settle leaves
	// the hold and keyboard another turn owns.
	Turn string
	// DesktopUser is the desktop this run was admitted on. Finalize uses
	// this record. It does not read settings again.
	DesktopUser string
}

func (s *Service) settleDesktopCommand(tenantID, userID, botID, instanceID, novnc string, opened bool, body desktopCommandBody) (Reply, error) {
	// A bot with no computer never owns a keyboard, a picture, or a hold.
	// The sentence and any question still go back to the person.
	if s.botSkipsDesktop(tenantID, botID) {
		carried := strings.TrimSpace(body.DesktopUser)
		if carried == "" {
			if resolved, err := s.desktopUserOf(tenantID, userID, botID); err == nil && resolved != "" {
				carried = resolved
			} else {
				carried = userID
			}
		}
		s.dropDesktopHoldOwnedBy(tenantID, carried, botID)
		return noneDesktopSettle(body)
	}
	// The desktop user was resolved when the run was admitted. A settings
	// read that fails now, or a bot deleted while the run was going, does
	// not drop the answer or leave that desktop open.
	if carried := strings.TrimSpace(body.DesktopUser); carried != "" {
		userID = carried
	} else if resolved, err := s.desktopUserOf(tenantID, userID, botID); err == nil && resolved != "" {
		userID = resolved
	}
	if body.CallErr != nil {
		reason := strings.TrimSpace(body.Attention)
		if body.Handoff {
			// This run handed the desktop over and then failed. The person
			// still needs that browser, so this failure must not stop it.
			s.noteDesktopHeld(tenantID, userID, botID, body.Turn)
			if reason != "" {
				s.noteDesktopAttention(tenantID, userID, botID, reason)
			}
			s.finishDesktopOpen(tenantID, userID, instanceID, opened, false)
		} else if !desktopCallTimedOut(body.CallErr) {
			// The instance may already be waiting for a login. Stopping here
			// would close that browser before the person can use it. A failed
			// continuation did not take the keyboard, so the person keeps it.
			s.restoreDesktopKeyboard(tenantID, userID, botID, body.Turn)
			s.finishDesktopOpen(tenantID, userID, instanceID, opened, true)
		} else {
			// The browser is still open. Keep it so the website login stays
			// in this desktop. The keyboard comes back only when this bot
			// had already handed the page to the person. A slow task must
			// not be treated as a login.
			if s.desktopViewURL(tenantID, userID) != "" {
				if s.desktopHeldByPerson(tenantID, userID) {
					s.restoreDesktopKeyboard(tenantID, userID, botID, body.Turn)
				} else {
					s.keepDesktopWithoutKeyboard(tenantID, userID, botID, body.Turn)
				}
			}
			s.finishDesktopOpen(tenantID, userID, instanceID, opened, false)
		}
		// The run failed, and the error stays the error. A sentence the run
		// actually called still belongs on the reply. Prose does not. A
		// handoff on this same run still belongs on it, so the person can
		// open the desktop the failure was asking them to use.
		reply := desktopSentenceReply(body)
		if body.Handoff {
			reply.Handoff = true
			reply.AttentionReason = reason
			reply.NovncURL = s.novncOnThisComputer(tenantID, userID, botID, novnc)
		} else if reason != "" {
			s.noteDesktopAttention(tenantID, userID, botID, reason)
			reply.AttentionReason = reason
		}
		return reply, body.CallErr
	}
	text := strings.TrimSpace(body.Text)
	sendToUser := ""
	if body.Metadata != nil {
		sendToUser = strings.TrimSpace(body.Metadata["send_to_user"])
	}
	ask := false
	if body.Metadata != nil {
		// A blank question is not an ask. A real choice still is, so the
		// reply is kept and the person can pick one.
		ask = strings.TrimSpace(body.Metadata["ask_user_question"]) != "" ||
			strings.TrimSpace(body.Metadata["ask_user_secret_name"]) != "" ||
			strings.TrimSpace(body.Metadata["send_to_user_kind"]) == "ask" ||
			desktopTaskChoiceLine(body.Metadata["ask_user_options_json"]) != ""
	}
	// Prose is kept on Reply.Text for the run record; the person reads
	// send_to_user. PersonFacing() puts that sentence in the reply's text
	// below, so a client that renders `text` shows the host's words and
	// not the model's. An empty handoff keeps the desktop and does not
	// invent a sentence.
	// Nobody waiting on an empty body is a quiet success. A person who is waiting
	// on a body with nothing in it still gets the missed-reply error.
	// 「无变化」 stays on the record so a later read can attach send_to_user.
	quiet := desktopbot.SettleQuiet(desktopbot.SettleQuietInput{
		Waiting:    body.Waiting,
		Handoff:    body.Handoff,
		Ask:        ask,
		Failed:     strings.TrimSpace(body.Error) != "",
		Text:       text,
		SendToUser: sendToUser,
	})
	if quiet.Missed {
		emptyErr := fmt.Errorf("run ended without a result")
		traceBot(botID, "empty_result", emptyErr, "instance", instanceID, "handoff", traceYes(body.Handoff))
		s.restoreDesktopKeyboard(tenantID, userID, botID, body.Turn)
		s.finishDesktopOpen(tenantID, userID, instanceID, opened, true)
		return Reply{}, emptyErr
	}
	if quiet.Quiet {
		s.clearDesktopHeld(tenantID, userID, botID, body.Turn)
		s.finishDesktopOpen(tenantID, userID, instanceID, opened, false)
		return Reply{}, nil
	}
	if text == "" && strings.TrimSpace(body.Error) != "" {
		text = strings.TrimSpace(body.Error)
	}
	visible := desktopbot.Visible(desktopbot.Turn{Prose: text, SendToUser: sendToUser, Waiting: body.Waiting})
	reply := Reply{Text: text, SendToUser: visible.Sentence, Images: replyImages(body.Attachments), Files: replyFiles(body.Attachments)}
	reply.TaskOutcome = desktopSettleOutcome(body.Metadata)
	reply.SendToUser = desktopOutcomeSentence(reply.TaskOutcome, reply.SendToUser, body.Metadata)
	if meta := body.Metadata; meta != nil {
		reply.AskUserInputType = strings.TrimSpace(meta["ask_user_input_type"])
		reply.AskUserSecretName = strings.TrimSpace(meta["ask_user_secret_name"])
		reply.AskUserQuestion = strings.TrimSpace(meta["ask_user_question"])
		reply.AskUserOptionsJSON = strings.TrimSpace(meta["ask_user_options_json"])
		reply.AskUserTakeover = desktopAskUserTakeover(meta)
	}
	reason := strings.TrimSpace(body.Attention)
	if body.Handoff {
		// The login is already decided. This open may not have returned a
		// picture yet; a later session can still publish one. Clearing the
		// hold here would let the next failure close the browser before the
		// person can sign in, and the website login would be gone.
		s.noteDesktopHeld(tenantID, userID, botID, body.Turn)
		if reason != "" {
			s.noteDesktopAttention(tenantID, userID, botID, reason)
		}
		reply.Handoff = true
		reply.AttentionReason = reason
		reply.NovncURL = s.novncOnThisComputer(tenantID, userID, botID, novnc)
	} else {
		s.clearDesktopHeld(tenantID, userID, botID, body.Turn)
		if reason != "" {
			s.noteDesktopAttention(tenantID, userID, botID, reason)
			reply.AttentionReason = reason
		} else if !s.botHasLiveRun(tenantID, userID, botID) {
			// A finished reply ends the handoff reason. The keyboard itself
			// stays until the person presses 交还.
			s.forgetDesktopAttention(tenantID, userID, botID)
		}
	}
	s.finishDesktopOpen(tenantID, userID, instanceID, opened, false)
	return reply.PersonFacing(), nil
}

// noneDesktopSettle is the reply for a bot that has no computer. It keeps
// the sentence and any question, and leaves every desktop pin alone.
func noneDesktopSettle(body desktopCommandBody) (Reply, error) {
	if body.CallErr != nil {
		return desktopSentenceReply(body), body.CallErr
	}
	text := strings.TrimSpace(body.Text)
	sendToUser := ""
	if body.Metadata != nil {
		sendToUser = strings.TrimSpace(body.Metadata["send_to_user"])
	}
	ask := false
	if body.Metadata != nil {
		ask = strings.TrimSpace(body.Metadata["ask_user_question"]) != "" ||
			strings.TrimSpace(body.Metadata["ask_user_secret_name"]) != "" ||
			strings.TrimSpace(body.Metadata["send_to_user_kind"]) == "ask" ||
			desktopTaskChoiceLine(body.Metadata["ask_user_options_json"]) != ""
	}
	quiet := desktopbot.SettleQuiet(desktopbot.SettleQuietInput{
		Waiting:    body.Waiting,
		Ask:        ask,
		Failed:     strings.TrimSpace(body.Error) != "",
		Text:       text,
		SendToUser: sendToUser,
	})
	if quiet.Missed {
		return Reply{}, fmt.Errorf("run ended without a result")
	}
	if quiet.Quiet {
		return Reply{}, nil
	}
	if text == "" && strings.TrimSpace(body.Error) != "" {
		text = strings.TrimSpace(body.Error)
	}
	visible := desktopbot.Visible(desktopbot.Turn{Prose: text, SendToUser: sendToUser, Waiting: body.Waiting})
	reply := Reply{Text: text, SendToUser: visible.Sentence, Images: replyImages(body.Attachments), Files: replyFiles(body.Attachments)}
	reply.TaskOutcome = desktopSettleOutcome(body.Metadata)
	reply.SendToUser = desktopOutcomeSentence(reply.TaskOutcome, reply.SendToUser, body.Metadata)
	if meta := body.Metadata; meta != nil {
		reply.AskUserInputType = strings.TrimSpace(meta["ask_user_input_type"])
		reply.AskUserSecretName = strings.TrimSpace(meta["ask_user_secret_name"])
		reply.AskUserQuestion = strings.TrimSpace(meta["ask_user_question"])
		reply.AskUserOptionsJSON = strings.TrimSpace(meta["ask_user_options_json"])
		reply.AskUserTakeover = desktopAskUserTakeover(meta)
	}
	return reply.PersonFacing(), nil
}

// desktopSentenceReply is the send_to_user sentence, plus the files that
// belong with it, and the question the run asked. An empty or filler call
// leaves the sentence empty. Assistant prose stays off this reply. The
// question still belongs on it, so a failed run can show the secret prompt
// or the choices.
func desktopSentenceReply(body desktopCommandBody) Reply {
	sendToUser := ""
	if body.Metadata != nil {
		sendToUser = strings.TrimSpace(body.Metadata["send_to_user"])
	}
	visible := desktopbot.Visible(desktopbot.Turn{SendToUser: sendToUser})
	reply := Reply{TaskOutcome: desktopSettleOutcome(body.Metadata)}
	if visible.Bubble && !visible.Failed {
		reply.SendToUser = desktopOutcomeSentence(reply.TaskOutcome, visible.Sentence, body.Metadata)
		reply.Images = replyImages(body.Attachments)
		reply.Files = replyFiles(body.Attachments)
	}
	if meta := body.Metadata; meta != nil {
		reply.AskUserInputType = strings.TrimSpace(meta["ask_user_input_type"])
		reply.AskUserSecretName = strings.TrimSpace(meta["ask_user_secret_name"])
		reply.AskUserQuestion = strings.TrimSpace(meta["ask_user_question"])
		reply.AskUserOptionsJSON = strings.TrimSpace(meta["ask_user_options_json"])
		reply.AskUserTakeover = desktopAskUserTakeover(meta)
	}
	// A failed run with nothing on the sentence is not a quiet success: the
	// chat would draw an empty assistant bubble (「已完成，无文字回复」) right
	// after a failure line, which reads as a contradiction. A question or
	// choices on this same reply already tell the person what happened, so
	// only a failure with nothing else to show gets the line.
	if body.CallErr != nil && reply.SendToUser == "" &&
		reply.AskUserQuestion == "" && reply.AskUserSecretName == "" && reply.AskUserOptionsJSON == "" {
		errText := strings.TrimSpace(body.CallErr.Error())
		// A superseded or user-cancelled run must settle silently rather than
		// synthesizing a bogus "这条没做成…" failure bubble.
		if !desktopbot.IsCancellationText(errText) && !strings.Contains(errText, "ended as cancelled without a result") {
			reply.SendToUser = desktopFailureLine(body.CallErr)
		}
	}
	return reply.PersonFacing()
}

// desktopFailureLine is the one line a failed run shows when it produced no
// sentence of its own. It keeps the upstream reason, clipped so a long
// provider message does not fill the bubble.
//
// FailReceiptWhy runs first: an internal error string is not a sentence for a
// person. A run interrupted by a restart used to say "interrupted by restart"
// straight to the reader (2026-12-04) while the same cause already had a
// plain wording ("它中途被打断了（服务或电脑刚重启过）") in the router's
// failed receipt. Both paths now share one wording.
func desktopFailureLine(cause error) string {
	reason := ""
	if cause != nil {
		reason = clipDesktopRunes(strings.TrimSpace(cause.Error()), 120)
	}
	if why := desktopbot.FailReceiptWhy(reason); why != "" {
		reason = why
	}
	if reason == "" {
		return "这条没做成，中途出了点问题。你说一声我再试一次。"
	}
	return "这条没做成：" + reason + "。你说一声我再试一次。"
}

// desktopIdentityMetadata is this Hub user on the instance, plus any
// metadata the instance already had. The desktop key is the Hub user.
// Other fields stay so this bot remains the same instance.
func (s *Service) desktopIdentityMetadata(ctx context.Context, rec *record, token *string, instancePath, userID, tenantID string, bot Bot) (map[string]string, bool, error) {
	var existing struct {
		ID       string            `json:"id"`
		Metadata map[string]string `json:"metadata"`
	}
	if rec == nil {
		return nil, false, fmt.Errorf("%w: instance settings were not read", ErrSrv)
	}
	if err := s.authAsOwner(ctx, tenantID, userID, rec, token, http.MethodGet, instancePath, nil, &existing); err != nil {
		return nil, false, err
	}
	// An empty reply is not an instance with no settings. Writing over it
	// would drop the configuration this bot already has.
	if strings.TrimSpace(existing.ID) == "" {
		return nil, false, fmt.Errorf("%w: instance settings were not read", ErrSrv)
	}
	metadata := map[string]string{}
	for key, value := range existing.Metadata {
		metadata[key] = value
	}
	metadata["hub_bot"] = "1"
	metadata["hub_bot_id"] = bot.ID
	metadata["hub_user_id"] = userID
	metadata["hub_tenant_id"] = tenantID
	// The personality rides with the identity. The instance answers the IM
	// channel by itself and cannot ask Hub who it is speaking as, so a soul
	// written in the app has to reach the instance, not only the dispatcher.
	if style := botStyleInstanceMeta(rec, bot.ID); len(style) > 0 {
		for key, value := range style {
			metadata[key] = value
		}
	} else {
		delete(metadata, desktopBotStyleSoulKey)
		delete(metadata, desktopBotStyleMemoryKey)
		delete(metadata, desktopBotStylePartsKey)
	}
	if team := botTeamMetadata(rec, userID); team != "" {
		metadata[desktopBotTeamMetadataKey] = team
	} else {
		delete(metadata, desktopBotTeamMetadataKey)
	}
	// The bot's materials folder (~/素材/<folder>) is decided here, the same
	// way uploads pick it, so MaClawSrv files run trajectories next to them.
	var peers []desktop.MaterialPeer
	if rec != nil {
		for _, other := range rec.Bots {
			if other.ID != bot.ID && other.OwnerUserID == bot.OwnerUserID {
				peers = append(peers, desktop.MaterialPeer{ID: other.ID, Name: other.Name})
			}
		}
	}
	if folder := desktop.MaterialsFolder(bot.ID, bot.Name, peers); folder != "" {
		metadata[desktopMaterialsMetadataKey] = folder
	} else {
		delete(metadata, desktopMaterialsMetadataKey)
	}
	// MaClawSrv gives an isolated bot its own desktop user (and display).
	if botIsolated(bot) {
		metadata[desktopBotMetadataKey] = bot.ID
	} else {
		delete(metadata, desktopBotMetadataKey)
	}
	if botNone(bot) {
		metadata["hub_bot_desktop"] = desktop.BotDesktopModeNone
	} else {
		delete(metadata, "hub_bot_desktop")
	}
	// The device class and the last rotation ride with the instance so a bot
	// can read them, and a later container open keeps the right kind.
	if desktop.BotDesktopTypeIsAndroid(bot.DesktopType) || desktop.BotDesktopTypeIsWindows(bot.DesktopType) {
		metadata[desktop.BotDesktopTypeMetadataKey] = bot.DesktopType
	} else {
		delete(metadata, desktop.BotDesktopTypeMetadataKey)
	}
	if orient := strings.TrimSpace(bot.Orientation); orient != "" {
		metadata[desktop.BotDesktopOrientationMetadataKey] = orient
	} else {
		delete(metadata, desktop.BotDesktopOrientationMetadataKey)
	}
	// Bot turns bill the MaClaw official group. A group copied from an older
	// instance, including system-free, would skip that deduction channel.
	metadata["llm_service_group_id"] = botLLMServiceGroupID
	return metadata, !metadataEqual(existing.Metadata, metadata), nil
}

func metadataEqual(current, next map[string]string) bool {
	if len(current) != len(next) {
		return false
	}
	for key, value := range next {
		if current[key] != value {
			return false
		}
	}
	return true
}

func (s *Service) beginDesktopUse(tenantID, userID, instanceID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.desktopOpening == nil {
		s.desktopOpening = map[string]int{}
	}
	key := desktopViewKey(tenantID, userID)
	s.desktopOpening[key]++
	s.trackDesktopInstanceLocked(key, instanceID, 1)
}

func (s *Service) endDesktopUse(tenantID, userID, instanceID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.dropDesktopUseLocked(desktopViewKey(tenantID, userID), instanceID)
	s.mu.Unlock()
}

func (s *Service) dropDesktopUseLocked(key, instanceID string) int {
	s.trackDesktopInstanceLocked(key, instanceID, -1)
	left := 0
	if s.desktopOpening != nil {
		left = s.desktopOpening[key]
		if left > 0 {
			left--
			if left == 0 {
				delete(s.desktopOpening, key)
			} else {
				s.desktopOpening[key] = left
			}
		}
	}
	return left
}

func (s *Service) trackDesktopInstanceLocked(key, instanceID string, delta int) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" || delta == 0 {
		return
	}
	if s.desktopOpenInstance == nil {
		s.desktopOpenInstance = map[string]map[string]int{}
	}
	if s.desktopOpenInstance[key] == nil {
		s.desktopOpenInstance[key] = map[string]int{}
	}
	next := s.desktopOpenInstance[key][instanceID] + delta
	if next <= 0 {
		delete(s.desktopOpenInstance[key], instanceID)
		if len(s.desktopOpenInstance[key]) == 0 {
			delete(s.desktopOpenInstance, key)
		}
		return
	}
	s.desktopOpenInstance[key][instanceID] = next
}

func (s *Service) otherInstanceHasDesktop(tenantID, userID, instanceID string) bool {
	instanceID = strings.TrimSpace(instanceID)
	if s == nil || instanceID == "" {
		return false
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	defer s.mu.Unlock()
	open := s.desktopOpenInstance[desktopViewKey(tenantID, userID)]
	for id, count := range open {
		if count > 0 && id != instanceID {
			return true
		}
	}
	return false
}

func (s *Service) desktopUserGate(tenantID, userID string) *sync.Mutex {
	key := desktopViewKey(tenantID, userID)
	gate, _ := s.desktopGates.LoadOrStore(key, &sync.Mutex{})
	return gate.(*sync.Mutex)
}

func (s *Service) finishDesktopOpen(tenantID, userID, instanceID string, opened, stop bool) {
	if s == nil || !opened {
		return
	}
	s.mu.Lock()
	// The admin hold is persisted, so it has to be restored before it can keep
	// this desktop up. The counters above are in-memory only and need no load.
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, userID)
	left := s.dropDesktopUseLocked(key, instanceID)
	_, held := s.desktopHeld[key]
	adminView := s.adminDesktopViewActiveLocked(key)
	userView := s.userDesktopViewActiveLocked(key)
	s.mu.Unlock()
	if !stop || left > 0 || held || adminView || userView {
		return
	}
	if s.beforeDesktopStop != nil {
		s.beforeDesktopStop()
	}
	// Open raises the count before it returns and holds this gate until then.
	// Recheck under the gate so this stop cannot land on the desktop the next
	// command of the same user has already started.
	gate := s.desktopUserGate(tenantID, userID)
	gate.Lock()
	s.mu.Lock()
	if s.desktopOpening != nil {
		left = s.desktopOpening[key]
	} else {
		left = 0
	}
	_, held = s.desktopHeld[key]
	adminView = s.adminDesktopViewActiveLocked(key)
	userView = s.userDesktopViewActiveLocked(key)
	s.mu.Unlock()
	if left == 0 && !held && !adminView && !userView {
		_ = s.stopDesktop(context.Background(), tenantID, userID)
	}
	gate.Unlock()
}

func (s *Service) desktopHeldByPerson(tenantID, userID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	defer s.mu.Unlock()
	_, ok := s.desktopHeld[desktopViewKey(tenantID, userID)]
	return ok
}

func (s *Service) desktopKeyboardForBot(tenantID, userID, botID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	defer s.mu.Unlock()
	key := desktopViewKey(tenantID, userID)
	holder, ok := s.desktopHeld[key]
	return ok && holder == strings.TrimSpace(botID) && s.desktopAwaiting[key]
}

// HoldDesktop marks this user's desktop as waiting for a person as soon as
// MaClawSrv decides to hand it over. The message reply can still be on the
// way. Another bot's failure must not stop the browser before that reply
// arrives, or the website login is lost.
//
// The optional attention reason is the handoff class ("payment_confirm",
// "login_wall", ...). It rides along with the hold because the reply that
// carries it settles seconds later: a watch in between would answer
// "the person has the keyboard" with no reason at all, and the person read
// that blank as a fault (2026-12-05: a payment handoff said "stuck" for
// nine seconds).
func (s *Service) HoldDesktop(ctx context.Context, tenantID, userID, instanceID string, attentionReason ...string) error {
	userID = strings.TrimSpace(userID)
	instanceID = strings.TrimSpace(instanceID)
	if userID == "" || instanceID == "" {
		return fmt.Errorf("%w: instance is required", ErrInvalidInput)
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	// MaClawSrv names an isolated bot's desktop by its desktop user.
	owner, _ := desktop.SplitDesktopUser(userID)
	for _, bot := range rec.Bots {
		if bot.InstanceID == instanceID && bot.OwnerUserID == owner {
			s.noteDesktopHeld(tenantID, desktopUserForBot(owner, bot), bot.ID)
			if len(attentionReason) > 0 {
				if reason := strings.TrimSpace(attentionReason[0]); reason != "" {
					s.noteDesktopAttention(tenantID, owner, bot.ID, reason)
				}
			}
			return nil
		}
	}
	return ErrNotFound
}

// keepDesktopWithoutKeyboard stops a later failure from closing this
// user's browser. The person does not get the keyboard; that only happens
// for a login handoff.
func (s *Service) keepDesktopWithoutKeyboard(tenantID, userID, botID string, turn ...string) {
	if s == nil || s.botSkipsDesktop(tenantID, botID) {
		return
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		return
	}
	key := desktopViewKey(tenantID, userID)
	if holder, ok := s.desktopHeld[key]; ok && holder != "" && holder != botID {
		return // another bot owns this pin
	}
	if s.desktopHeld[key] == botID && !s.desktopAwaiting[key] {
		return // already pinned without the keyboard — skip the disk write
	}
	if s.desktopHeld == nil {
		s.desktopHeld = map[string]string{}
	}
	if s.desktopAwaiting == nil {
		s.desktopAwaiting = map[string]bool{}
	}
	s.desktopHeld[key] = botID
	s.desktopAwaiting[key] = false
	delete(s.desktopAwaitingSince, key)
	s.setDesktopTurnLocked(&s.desktopHoldTurn, key, turn)
	s.persistDesktopState(tenantID)
}

// AdminDesktopViewHold is how long an admin's desktop check keeps that
// desktop alive. A check ends with a stop decision the admin makes, but a bot
// command that happens to finish in the middle must not pull the desktop out
// from under the open noVNC page. It is a hold, not a lease: the admin never
// has to release it, and an explicit stop always wins.
const AdminDesktopViewHold = 30 * time.Minute

// NoteDesktopAdminView records that an admin opened this desktop just now, so
// the idle checks leave it alone while the check is still plausibly running.
func (s *Service) NoteDesktopAdminView(tenantID, userID string) {
	if s == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, userID)
	now := s.now()
	if s.desktopAdminView == nil {
		s.desktopAdminView = map[string]time.Time{}
	}
	if last, ok := s.desktopAdminView[key]; ok && now.Sub(last) < time.Minute {
		return // a check already in progress; skip the disk write
	}
	s.desktopAdminView[key] = now
	s.persistDesktopState(tenantID)
}

// adminDesktopViewActiveLocked reports whether an admin check of this desktop
// started inside the hold window. Callers must hold s.mu.
func (s *Service) adminDesktopViewActiveLocked(key string) bool {
	last, ok := s.desktopAdminView[key]
	if !ok {
		return false
	}
	age := s.now().Sub(last)
	if age < 0 || age >= AdminDesktopViewHold {
		delete(s.desktopAdminView, key)
		return false
	}
	return true
}

// ReleaseDesktopIfIdle drops a timeout pin so the desktop can stop.
// It returns false while the person still has the keyboard, while another
// command of this user already has the desktop open, while an admin check
// of that desktop is still inside its hold, or while this user's own Bot
// view is still inside its hold. The caller must leave that browser up so
// the website login stays there.
func (s *Service) ReleaseDesktopIfIdle(tenantID, userID string) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	defer s.mu.Unlock()
	key := desktopViewKey(tenantID, userID)
	if s.desktopAwaiting[key] {
		return false
	}
	if s.adminDesktopViewActiveLocked(key) {
		return false
	}
	if s.userDesktopViewActiveLocked(key) {
		return false
	}
	// The command that is stopping still counts as one open. A second open
	// means the next command is already on this browser.
	if s.desktopOpening != nil && s.desktopOpening[key] > 1 {
		return false
	}
	if _, held := s.desktopHeld[key]; held {
		delete(s.desktopHeld, key)
		delete(s.desktopAwaiting, key)
		delete(s.desktopKeyboardTaken, key)
		s.persistDesktopState(tenantID)
	}
	return true
}

// StopDesktopIfIdle stops this user's desktop after the last command.
// The stop holds the same gate as open, so it cannot land on a browser the
// next command of this user has just started. The website login stays in
// that browser.
func (s *Service) StopDesktopIfIdle(ctx context.Context, tenantID, userID, instanceID string) (bool, error) {
	if s == nil {
		return false, nil
	}
	gate := s.desktopUserGate(tenantID, userID)
	gate.Lock()
	defer gate.Unlock()
	// This stop belongs to one instance. Another instance still has the
	// desktop open, so the website login stays in that browser.
	if s.otherInstanceHasDesktop(tenantID, userID, instanceID) {
		return false, nil
	}
	if !s.ReleaseDesktopIfIdle(tenantID, userID) {
		return false, nil
	}
	if err := s.stopDesktop(ctx, tenantID, userID); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) noteDesktopHeld(tenantID, userID, botID string, turn ...string) {
	if s == nil || s.botSkipsDesktop(tenantID, botID) {
		return
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		return
	}
	if s.desktopHeld == nil {
		s.desktopHeld = map[string]string{}
	}
	if s.desktopAwaiting == nil {
		s.desktopAwaiting = map[string]bool{}
	}
	key := desktopViewKey(tenantID, userID)
	s.setDesktopTurnLocked(&s.desktopHoldTurn, key, turn)
	sameAsk := s.desktopHeld[key] == botID && s.desktopAwaiting[key]
	newAsk := !sameAsk
	if sameAsk && s.desktopKeyboardTaken[key] == "" {
		owner, _ := desktop.SplitDesktopUser(userID)
		botKey := desktopContinueBotKey(tenantID, owner, botID)
		mark, claimed := s.desktopContinues[botKey]
		seq := s.desktopHandoffSeq[desktopHandoffSeqKey(tenantID, userID, botID)]
		if !claimed || mark.seq != seq || s.desktopContinueLiveLocked(tenantID, owner, botID, mark, s.now()) {
			return // already pinned exactly like this — skip the disk write
		}
		// Its continuation already ended. This hold is a new ask even though
		// a typed confirmation left the old awaiting pin in place.
		newAsk = true
	}
	if newAsk {
		s.openDesktopHandoffLocked(tenantID, userID, botID)
	}
	s.desktopHeld[key] = botID
	if !s.desktopAwaiting[key] {
		if s.desktopAwaitingSince == nil {
			s.desktopAwaitingSince = map[string]time.Time{}
		}
		s.desktopAwaitingSince[key] = s.now()
	}
	s.desktopAwaiting[key] = true
	delete(s.desktopKeyboardTaken, key)
	delete(s.desktopKeyboardTurn, key)
	s.persistDesktopState(tenantID)
}

func (s *Service) releaseDesktopKeyboard(tenantID, userID, botID string, turn ...string) {
	if s == nil {
		return
	}
	if s.botSkipsDesktop(tenantID, botID) {
		s.dropDesktopHoldOwnedBy(tenantID, userID, botID)
		return
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		s.mu.Unlock()
		return
	}
	key := desktopViewKey(tenantID, userID)
	holder, ok := s.desktopHeld[key]
	botID = strings.TrimSpace(botID)
	if ok && holder == botID {
		// The posting turn now owns this bot's pin: its end clears it.
		s.setDesktopTurnLocked(&s.desktopHoldTurn, key, turn)
	}
	if !ok || holder != botID || !s.desktopAwaiting[key] {
		s.mu.Unlock()
		return
	}
	s.desktopAwaiting[key] = false
	delete(s.desktopAwaitingSince, key)
	s.setDesktopTurnLocked(&s.desktopKeyboardTurn, key, turn)
	if s.desktopKeyboardTaken == nil {
		s.desktopKeyboardTaken = map[string]string{}
	}
	s.desktopKeyboardTaken[key] = botID
	s.persistDesktopState(tenantID)
	s.mu.Unlock()
}

func (s *Service) restoreDesktopKeyboard(tenantID, userID, botID string, turn ...string) {
	if s == nil || s.botSkipsDesktop(tenantID, botID) {
		return
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		s.mu.Unlock()
		return
	}
	key := desktopViewKey(tenantID, userID)
	botID = strings.TrimSpace(botID)
	if !s.desktopTurnOwnsLocked(s.desktopKeyboardTurn, key, turn) {
		s.mu.Unlock()
		return // a sibling run's keyboard: only the turn that took it gives it back
	}
	delete(s.desktopKeyboardTurn, key)
	taken := s.desktopKeyboardTaken[key]
	delete(s.desktopKeyboardTaken, key)
	if taken != botID {
		// The delete above may have cleared a stale pin; keep disk in step.
		if taken != "" {
			s.persistDesktopState(tenantID)
		}
		s.mu.Unlock()
		return
	}
	holder, ok := s.desktopHeld[key]
	if !ok || holder != botID {
		if taken != "" {
			s.persistDesktopState(tenantID)
		}
		s.mu.Unlock()
		return
	}
	if s.desktopAwaiting == nil {
		s.desktopAwaiting = map[string]bool{}
	}
	if s.desktopAwaitingSince == nil {
		s.desktopAwaitingSince = map[string]time.Time{}
	}
	// The continuation tried and handed the keyboard back: this is a fresh
	// ask of the person, so the abandonment clock starts over here.
	s.desktopAwaitingSince[key] = s.now()
	s.desktopAwaiting[key] = true
	s.persistDesktopState(tenantID)
	s.mu.Unlock()
}

// dropDesktopHoldOwnedBy removes a keyboard pin this bot still holds.
// Another bot's pin on the same desktop is left in place. A bot with no
// computer uses this to clear a leftover pin without taking a new one.
func (s *Service) dropDesktopHoldOwnedBy(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, userID)
	if s.desktopHeld[key] != botID {
		return
	}
	delete(s.desktopHeld, key)
	delete(s.desktopAwaiting, key)
	delete(s.desktopAwaitingSince, key)
	delete(s.desktopKeyboardTaken, key)
	delete(s.desktopHoldTurn, key)
	delete(s.desktopKeyboardTurn, key)
	s.persistDesktopState(tenantID)
}

func (s *Service) clearDesktopHeld(tenantID, userID, botID string, turn ...string) {
	if s == nil || s.botSkipsDesktop(tenantID, botID) {
		return
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, userID)
	if !s.desktopTurnOwnsLocked(s.desktopHoldTurn, key, turn) {
		s.mu.Unlock()
		return // a sibling run settling leaves the hold its owner still needs
	}
	holder, hadHolder := s.desktopHeld[key]
	_, hadAwaiting := s.desktopAwaiting[key]
	_, hadKeyboard := s.desktopKeyboardTaken[key]
	if !hadHolder || holder == strings.TrimSpace(botID) {
		delete(s.desktopHeld, key)
		delete(s.desktopAwaiting, key)
		delete(s.desktopAwaitingSince, key)
		delete(s.desktopKeyboardTaken, key)
		delete(s.desktopHoldTurn, key)
		delete(s.desktopKeyboardTurn, key)
		if hadHolder || hadAwaiting || hadKeyboard {
			s.persistDesktopState(tenantID)
		}
	}
	s.forgetDesktopAttentionLocked(tenantID, userID, botID)
	s.mu.Unlock()
}

func (s *Service) createBot(ctx context.Context, tenantID, ownerUserID, name, description string, requireOwner bool, wantDesktop *bool, nodeChoice *string, desktopType string, computerChoice *string) (Bot, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	ownerUserID = strings.TrimSpace(ownerUserID)
	if name == "" || len([]rune(name)) > 80 {
		return Bot{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if len([]rune(description)) > 200 {
		return Bot{}, fmt.Errorf("%w: description is too long", ErrInvalidInput)
	}
	if requireOwner && !desktop.ValidUserID(ownerUserID) {
		return Bot{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	// Department membership is a directory call. Read it before the bot lock
	// so one slow lookup does not stall every other bot.
	var departments []string
	if ownerUserID != "" && (wantDesktop == nil || *wantDesktop) {
		departments = s.departmentChain(directoryContext(ctx, tenantID), ownerUserID)
	}
	// The roster the other instances carry has to learn about this bot. The
	// refresh runs after the lock is released, so it is registered first.
	teamChanged := false
	defer func() {
		if teamChanged {
			s.refreshBotTeamMetadataNow(tenantID, ownerUserID)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return Bot{}, err
	}
	mode := ownerDefaultDesktopMode(rec, ownerUserID)
	if wantDesktop != nil {
		if *wantDesktop {
			if mode == desktop.BotDesktopModeNone {
				mode = desktop.BotDesktopModeIsolated
			}
		} else {
			mode = desktop.BotDesktopModeNone
		}
	}
	// An Android desktop is a per-bot redroid container. It cannot share the
	// owner's Linux screen, so its mode is always isolated, and it still
	// counts as a desktop bot for the grant. A no-desktop bot carries no
	// desktop type.
	if mode == desktop.BotDesktopModeNone {
		desktopType = ""
	} else if desktop.BotDesktopTypeIsAndroid(desktopType) || desktop.BotDesktopTypeIsWindows(desktopType) {
		mode = desktop.BotDesktopModeIsolated
	}
	// Which srv the agent runs on. A named node wins. Without a name the
	// account's bound node decides: a bound node that has a maclawsrv hosts
	// the new bots, a bound node without one keeps the public srv. The
	// caller that names the public srv on purpose sends an empty choice.
	nodeID := ""
	nodePicked := false
	if nodeChoice != nil {
		if picked := strings.TrimSpace(*nodeChoice); picked != "" {
			nodeID = picked
			nodePicked = true
		}
	} else {
		nodeID = ownerSrvNode(rec, ownerUserID)
	}
	// The computer is a separate choice from the srv the agent runs on. A
	// person may point a bot at one of their own machines — a GUI desktop
	// environment has no srv at all — while the agent keeps running on the
	// cloud srv or on the private srv they picked. Empty keeps the old
	// behaviour: the owner's pin or the cloud computer decides.
	computerNodeID := ""
	if computerChoice != nil {
		computerNodeID = strings.TrimSpace(*computerChoice)
	}
	// A desktop bot's node is the srv that runs the agent, so it must be a
	// node with a desktop service of its own. A srv-only node (for example
	// one whose desktopd install was refused because the machine is too small)
	// must not accept one. When the node came from the owner's automatic pin,
	// fall back to the cloud computer instead of manufacturing a bot that can
	// never open a screen; an explicit node choice is refused so the person
	// can pick another node. The computer the bot drives is a separate choice
	// (computerNodeID) and is not checked here.
	if mode != desktop.BotDesktopModeNone && nodeID != "" {
		available := false
		if s.LanDesktopAvailable != nil {
			available = s.LanDesktopAvailable(ctx, tenantID, nodeID)
		}
		if !available {
			if nodePicked {
				// The person picked this node: it cannot host the bot, so
				// they pick another one.
				return Bot{}, ErrNodeDesktopUnavailable
			}
			// The account's bound node has a maclawsrv but no usable
			// desktop. The agent still runs there — that is where the
			// account's model and tools live — and a command that needs the
			// screen is refused by the computer gate later.
		}
	}
	callRec, err := callTarget(rec, nodeID)
	if err != nil {
		return Bot{}, err
	}
	if ownerUserID != "" {
		if err := botNameConflict(rec, ownerUserID, name, ""); err != nil {
			return Bot{}, err
		}
	}
	var token string
	if nodeID != "" {
		token, err = s.ensureNodeOwnerToken(ctx, tenantID, &rec, ownerUserID, nodeID)
	} else {
		// Empty nodeID is the cloud computer, even when the owner still has
		// a pin to a node that cannot be this bot's computer. The bearer must
		// come from the same srv that will create the instance.
		token, err = s.ensurePublicOwnerToken(ctx, tenantID, &rec, ownerUserID)
	}
	if err != nil {
		return Bot{}, err
	}
	if nodeID != "" {
		view, ok := nodeView(rec, nodeID)
		if !ok {
			return Bot{}, fmt.Errorf("%w: 这个节点还没有 srv", ErrSrv)
		}
		callRec = view
	}
	if mode != desktop.BotDesktopModeNone {
		if err := desktopQuotaAllows(rec, ownerUserID, departments); err != nil {
			return Bot{}, err
		}
		// A cloud bot needs an assigned computer; a bot pinned to a LAN node
		// carries its own desktop service. A bot that brings its own
		// computer needs no cloud assignment either.
		if nodeID == "" && computerNodeID == "" && s.CloudDesktopAssigned != nil {
			if err := s.CloudDesktopAssigned(ctx, tenantID, ownerUserID, departments); err != nil {
				return Bot{}, err
			}
		}
	}
	meta := map[string]string{
		"hub_bot":              "1",
		"llm_service_group_id": botLLMServiceGroupID,
	}
	if ownerUserID != "" {
		meta["hub_user_id"] = ownerUserID
		meta["hub_tenant_id"] = tenantID
	}
	// The id is chosen before the instance exists so an isolated bot's first
	// run already names its own screen. The materials folder is the same
	// choice a later sync would write, so a timer that fires first still
	// files next to this bot's uploads.
	botID := newBotID()
	// This instance is this bot. MaClawSrv reads "hub_bot_id" to know which
	// bot it runs, and "hub_bot_team" to know the whole account's team; the
	// IM channel routes a message to the primary bot it names. The new bot
	// is part of the team from the start, so the roster it gets already
	// lists itself.
	meta["hub_bot_id"] = botID
	teamRec := rec
	teamRec.Bots = append(append([]Bot(nil), rec.Bots...), Bot{
		ID:          botID,
		Name:        name,
		OwnerUserID: ownerUserID,
		DesktopMode: mode,
		DesktopType: desktopType,
	})
	if team := botTeamMetadata(&teamRec, ownerUserID); team != "" {
		meta[desktopBotTeamMetadataKey] = team
	}
	if mode == desktop.BotDesktopModeIsolated {
		meta[desktopBotMetadataKey] = botID
	}
	var peers []desktop.MaterialPeer
	for _, other := range rec.Bots {
		if ownerUserID != "" && other.OwnerUserID == ownerUserID {
			peers = append(peers, desktop.MaterialPeer{ID: other.ID, Name: other.Name})
		}
	}
	if folder := desktop.MaterialsFolder(botID, name, peers); folder != "" {
		meta[desktopMaterialsMetadataKey] = folder
	}
	if mode == desktop.BotDesktopModeNone {
		meta["hub_bot_desktop"] = desktop.BotDesktopModeNone
	}
	// The desktop kind rides on the instance so MaClawSrv and desktopd know
	// to bring up a redroid or PocketNT container instead of a Linux X desktop.
	if desktop.BotDesktopTypeIsAndroid(desktopType) || desktop.BotDesktopTypeIsWindows(desktopType) {
		meta[desktop.BotDesktopTypeMetadataKey] = desktopType
	}
	var created struct {
		ID string `json:"id"`
	}
	body := map[string]any{
		"name":                 name,
		"description":          description,
		"allow_invalid_config": true,
		"metadata":             meta,
	}
	if err := s.doAuth(ctx, callRec, token, http.MethodPost, "/api/v1/instances", body, &created); err != nil {
		return Bot{}, err
	}
	if strings.TrimSpace(created.ID) == "" {
		return Bot{}, fmt.Errorf("%w: instance id missing", ErrSrv)
	}
	bot := Bot{
		ID:          botID,
		Name:        name,
		Description: description,
		InstanceID:  strings.TrimSpace(created.ID),
		OwnerUserID: ownerUserID,
		CreatedAt:   s.now().UTC().Format(time.RFC3339),
		DesktopMode: mode,
		NodeID:      nodeID,
		// The computer the person picked for this bot. It is stored on the
		// bot so every later desktop call pins the same machine.
		ComputerNodeID: computerNodeID,
		DesktopType:    desktopType,
	}
	rec.Bots = append(rec.Bots, bot)
	if err := s.save(ctx, tenantID, rec); err != nil {
		return Bot{}, err
	}
	teamChanged = true
	// Removal closed this id's queue and advanced its epoch. Open the queue
	// for the new bot and leave the epoch where it is, so a drain that
	// still holds the previous item cannot write that item back.
	delete(s.desktopQueueClosed, desktopQueueKey(tenantID, ownerUserID, bot.ID))
	return bot, nil
}

func (s *Service) openDesktop(ctx context.Context, tenantID, userID, instanceID, botID string) (string, bool, error) {
	if s == nil || s.Desktop == nil || s.botSkipsDesktop(tenantID, botID) {
		return "", false, nil
	}
	if s.botRuntimeClosed(tenantID, userID, botID) {
		return "", false, nil
	}
	// Count this open before Open returns, and hold the user gate across the
	// call. A command that already decided to stop waits here, then sees the
	// count and leaves the logged-in browser up. The keyboard goes back to
	// the agent only after that count, or the stop sees nobody using the
	// desktop and closes the browser the person just signed into.
	gate := s.desktopUserGate(tenantID, userID)
	gate.Lock()
	s.beginDesktopUse(tenantID, userID, instanceID)
	s.releaseDesktopKeyboard(tenantID, userID, botID)
	ctx = WithDesktopWakeReason(ctx, DesktopWakeBot)
	if owner, _ := desktop.SplitDesktopUser(userID); strings.TrimSpace(botID) != "" {
		if bot, ok := s.findOwnedBot(ctx, tenantID, owner, botID); ok {
			ctx = desktoppool.WithComputer(ctx, s.desktopComputerFor(ctx, tenantID, owner, bot))
			ctx = withBotNetworkRoute(ctx, bot)
			if desktop.BotDesktopTypeIsAndroid(bot.DesktopType) || desktop.BotDesktopTypeIsWindows(bot.DesktopType) {
				ctx = withDesktopKind(ctx, bot.DesktopType)
			}
			if orient := strings.TrimSpace(bot.Orientation); orient != "" {
				ctx = withDesktopOrientation(ctx, orient)
			}
		}
	}
	novnc, err := s.Desktop.Open(ctx, tenantID, userID)
	if err != nil {
		s.endDesktopUse(tenantID, userID, instanceID)
		s.restoreDesktopKeyboard(tenantID, userID, botID)
		gate.Unlock()
		return "", false, explainDesktopErr(err)
	}
	if s.botRuntimeClosed(tenantID, userID, botID) {
		s.endDesktopUse(tenantID, userID, instanceID)
		// An isolated display belongs to this bot. A shared screen may still
		// be the sibling's, so only the isolated one is stopped again.
		if _, isoBot := desktop.SplitDesktopUser(userID); isoBot != "" {
			_ = s.stopDesktop(ctx, tenantID, userID)
		}
		gate.Unlock()
		return "", false, nil
	}
	novnc = strings.TrimSpace(novnc)
	// An Android open returns the adb serial, not a noVNC page. Storing that
	// serial as the chat picture would point the Linux viewer at adb.
	if novnc != "" && !desktop.BotDesktopTypeIsAndroid(DesktopKindFrom(ctx)) {
		s.rememberDesktopView(tenantID, userID, novnc)
	}
	gate.Unlock()
	return novnc, true, nil
}

func (s *Service) stopDesktop(ctx context.Context, tenantID, userID string) error {
	if s == nil {
		return nil
	}
	// An isolated bot display is not stopped at the end of a run. desktopd
	// leaves it up and idle-stops it itself. Dropping the picture here is
	// what makes the 电脑 tab draw sleep on a screen that is still on.
	if _, bot := desktop.SplitDesktopUser(userID); bot != "" {
		if s.Desktop == nil {
			return nil
		}
		return s.Desktop.Stop(ctx, tenantID, userID)
	}
	if s.Desktop == nil {
		s.ForgetDesktopView(tenantID, userID)
		return nil
	}
	if err := s.Desktop.Stop(ctx, tenantID, userID); err != nil {
		return err
	}
	s.ForgetDesktopView(tenantID, userID)
	return nil
}

// NoteDesktopView points the chat at the desktop MaClawSrv just opened.
// A later session can publish a different port; the picture has to follow it.
func (s *Service) NoteDesktopView(tenantID, userID, raw string) {
	s.rememberDesktopView(tenantID, userID, raw)
}

// ForgetDesktopView drops the chat picture after MaClawSrv stops the desktop.
// The stop call does not go through the bot message path, so the picture has
// to be cleared here or the next task shows a desktop that is already gone.
// An admin check hold ends with the desktop it was watching; a user view
// hold ends too, so the next view opens a fresh desktop.
func (s *Service) ForgetDesktopView(tenantID, userID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, userID)
	_, hadView := s.desktopView[key]
	_, hadAdminView := s.desktopAdminView[key]
	_, hadUserView := s.desktopUserView[key]
	if hadView {
		delete(s.desktopView, key)
	}
	if hadAdminView {
		delete(s.desktopAdminView, key)
	}
	if hadUserView {
		delete(s.desktopUserView, key)
	}
	if hadView || hadAdminView || hadUserView {
		s.persistDesktopState(tenantID)
	}
	s.mu.Unlock()
}

// DesktopWatch is the Hub noVNC path for this user's desktop while a bot is
// working. It is empty when that desktop is not running. The keyboard is
// returned only to the bot that handed the desktop over for login.
func (s *Service) DesktopWatch(ctx context.Context, tenantID, userID, botID string) (string, bool, error) {
	if ok, err := s.Enabled(ctx, tenantID, userID); err != nil || !ok {
		if err != nil {
			return "", false, err
		}
		return "", false, ErrDisabled
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return "", false, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return "", false, ErrNotFound
	}
	if botNone(rec.Bots[index]) {
		return "", false, ErrNoDesktop
	}
	userID = desktopUserForBot(userID, rec.Bots[index])
	s.dropPictureFromAnotherComputer(tenantID, userID, botID)
	novnc := s.desktopViewURL(tenantID, userID)
	return novnc, novnc != "" && s.desktopKeyboardForBot(tenantID, userID, botID), nil
}

func desktopViewKey(tenantID, userID string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(userID)
}

func (s *Service) rememberDesktopView(tenantID, userID, raw string) {
	if s == nil {
		return
	}
	raw = strings.TrimSpace(raw)
	key := desktopViewKey(tenantID, userID)
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	current := s.desktopView[key]
	liveGated := current.gated != "" && s.handoffTokenAliveLocked(tokenOfGatedPath(current.gated))
	s.mu.Unlock()
	// A restarted container keeps this desktop user but changes the gate
	// bearer. Retarget tokens already in the browser even when this raw
	// address was stored before those tokens existed.
	s.refreshDesktopHandoff(key, raw)
	// An unchanged raw keeps its gated page only while that page's token is
	// still issued. A token that aged out (or died with the process) is
	// dropped from s.handoff, and handing the dead path back out is the
	// permanent black frame this remint exists for.
	if current.raw == raw && liveGated {
		return
	}
	gated := s.gateDesktopHandoff(raw, key)
	if gated == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.desktopView == nil {
		s.desktopView = map[string]desktopWatch{}
	}
	// A racing writer with the same raw wins only when its page is still
	// issued; a dead token loses to the fresh mint like the first check.
	if existing := s.desktopView[key]; existing.raw == raw && existing.gated != "" &&
		s.handoffTokenAliveLocked(tokenOfGatedPath(existing.gated)) {
		return
	}
	s.desktopView[key] = desktopWatch{raw: raw, gated: gated}
	s.persistDesktopState(tenantID)
}

// DesktopViewURL is the Hub noVNC path recorded for this user's desktop,
// or "" when no view was published yet. Admin desktop checks use it to
// open the same gated picture the chat hands out.
func (s *Service) DesktopViewURL(tenantID, userID string) string {
	return s.desktopViewURL(tenantID, userID)
}

// DesktopViewRaw is the noVNC address desktopd published, before Hub hid it
// behind a handoff token. Empty when no picture is published.
func (s *Service) DesktopViewRaw(tenantID, userID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	defer s.mu.Unlock()
	return s.desktopView[desktopViewKey(tenantID, userID)].raw
}

// dropPictureFromAnotherComputer forgets a noVNC page that was opened on a
// different computer than this bot uses. A cloud bot that was viewed after
// a local computer was attached kept that local page, and a later look
// showed it again instead of the cloud desktop.
func (s *Service) dropPictureFromAnotherComputer(tenantID, desktopUser, botID string) {
	if s == nil || strings.TrimSpace(s.DesktopViewRaw(tenantID, desktopUser)) == "" {
		return
	}
	if s.desktopPictureForBot(tenantID, desktopUser, botID) {
		return
	}
	s.dropDesktopPicture(tenantID, desktopUser)
}

func (s *Service) desktopPictureForBot(tenantID, desktopUser, botID string) bool {
	raw := s.DesktopViewRaw(tenantID, desktopUser)
	if strings.TrimSpace(raw) == "" {
		return true
	}
	rec, err := s.load(context.Background(), tenantID)
	if err != nil {
		return true
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		return true
	}
	owner, _ := desktop.SplitDesktopUser(desktopUser)
	return desktopPictureMatchesComputer(raw, s.desktopComputerFor(context.Background(), tenantID, owner, rec.Bots[index]))
}

func (s *Service) dropDesktopPicture(tenantID, userID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, userID)
	if s.desktopView == nil {
		return
	}
	if _, ok := s.desktopView[key]; !ok {
		return
	}
	delete(s.desktopView, key)
	s.persistDesktopState(tenantID)
}

func (s *Service) novncOnThisComputer(tenantID, desktopUser, botID, openedRaw string) string {
	s.dropPictureFromAnotherComputer(tenantID, desktopUser, botID)
	if url := s.desktopViewURL(tenantID, desktopUser); url != "" {
		return url
	}
	openedRaw = strings.TrimSpace(openedRaw)
	if openedRaw == "" {
		return ""
	}
	rec, err := s.load(context.Background(), tenantID)
	if err == nil {
		owner, _ := desktop.SplitDesktopUser(desktopUser)
		if index := indexOf(rec.Bots, botID); index >= 0 && !desktopPictureMatchesComputer(openedRaw, s.desktopComputerFor(context.Background(), tenantID, owner, rec.Bots[index])) {
			return ""
		}
	}
	return s.gateDesktopHandoff(openedRaw, desktopViewKey(tenantID, desktopUser))
}

func (s *Service) desktopViewURL(tenantID, userID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	defer s.mu.Unlock()
	watch := s.desktopView[desktopViewKey(tenantID, userID)]
	// A gated page outlives its handoff token: the token drops out of
	// s.handoff on its two-hour expiry (or on a restart that could not
	// restore it) while the remembered path stays. Serving it back is a
	// dead 404 frame; reporting empty lets the caller re-look and remint.
	if watch.gated != "" && !s.handoffTokenAliveLocked(tokenOfGatedPath(watch.gated)) {
		return ""
	}
	return watch.gated
}

func (s *Service) departmentChain(ctx context.Context, userID string) []string {
	return s.departmentChainCached(ctx, userID, "", nil)
}

// directoryContext carries the settings tenant into department lookups.
// Group and parent rows are filtered by the security tenant on the context.
// A request that never set one would read the default tenant and miss every
// department grant stored for the real tenant.
func directoryContext(ctx context.Context, tenantID string) context.Context {
	return security.WithTenant(ctx, tenantID)
}

// parentMemo caches one request's parent lookups. The chain itself is not
// cached: a walk that stops on a cycle or the depth cap is not some other
// group's ancestor list. A failed lookup is not stored, so the next user
// retries it. A nil memo keeps the single-user path allocation-free.
type parentMemo struct {
	parent map[string]string
}

func (s *Service) departmentChainCached(ctx context.Context, userID, knownEmail string, memo *parentMemo) []string {
	if s == nil || s.Directory == nil {
		return nil
	}
	email := strings.TrimSpace(knownEmail)
	if email == "" {
		resolved, err := s.Directory.Email(ctx, userID)
		if err != nil || strings.TrimSpace(resolved) == "" {
			return nil
		}
		email = strings.TrimSpace(resolved)
	}
	groupID, err := s.Directory.GroupID(ctx, email)
	if err != nil {
		return nil
	}
	groupID = strings.TrimSpace(groupID)
	var chain []string
	seen := map[string]bool{}
	for groupID != "" && len(chain) < 32 && !seen[groupID] {
		seen[groupID] = true
		chain = append(chain, groupID)
		parent, err := memoParent(ctx, s, groupID, memo)
		if err != nil {
			break
		}
		groupID = parent
	}
	return chain
}

func memoParent(ctx context.Context, s *Service, groupID string, memo *parentMemo) (string, error) {
	if memo != nil {
		if parent, ok := memo.parent[groupID]; ok {
			return parent, nil
		}
	}
	parent, err := s.Directory.ParentID(ctx, groupID)
	if err != nil {
		return "", err
	}
	parent = strings.TrimSpace(parent)
	if memo != nil {
		if memo.parent == nil {
			memo.parent = map[string]string{}
		}
		memo.parent[groupID] = parent
	}
	return parent, nil
}

// GrantSubject is one user tested against 开通范围. Email, when already
// known, skips the directory read that would load it again.
type GrantSubject struct {
	ID    string
	Email string
}

// FilterGranted keeps the subjects 开通范围 covers, in the same order.
// A global grant keeps every id. With no grants the feature is open to
// everyone, so every subject id is kept. A nil service or a failed settings
// read also returns nil: the check-desktop list must not offer a user the
// Bot entry would hide. Blank ids are dropped, and a repeated id is kept once.
func (s *Service) FilterGranted(ctx context.Context, tenantID string, subjects []GrantSubject) []string {
	if s == nil || len(subjects) == 0 {
		return nil
	}
	ctx = directoryContext(ctx, tenantID)
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return nil
	}
	global, users, depts := indexGrants(rec.Grants)
	open := !global && len(users) == 0 && len(depts) == 0
	out := make([]string, 0, len(subjects))
	seen := map[string]bool{}
	var memo *parentMemo
	if !global && len(depts) > 0 {
		memo = &parentMemo{}
	}
	for _, subject := range subjects {
		if err := ctx.Err(); err != nil {
			return nil
		}
		id := strings.TrimSpace(subject.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if open || global || users[id] {
			out = append(out, id)
			continue
		}
		if len(depts) == 0 {
			continue
		}
		for _, groupID := range s.departmentChainCached(ctx, id, subject.Email, memo) {
			if depts[groupID] {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// FilterGrantedIDs is FilterGranted for callers that only have user ids.
func (s *Service) FilterGrantedIDs(ctx context.Context, tenantID string, userIDs []string) []string {
	if len(userIDs) == 0 {
		return nil
	}
	subjects := make([]GrantSubject, len(userIDs))
	for i, id := range userIDs {
		subjects[i] = GrantSubject{ID: id}
	}
	return s.FilterGranted(ctx, tenantID, subjects)
}

// indexGrants is grantMatches keyed for a whole user list. Targets are
// trimmed so a stored id matches the trimmed id the list compares with.
func indexGrants(grants []Grant) (global bool, users, depts map[string]bool) {
	for _, item := range grants {
		switch item.Scope {
		case ScopeGlobal:
			global = true
		case ScopeUser:
			if id := strings.TrimSpace(item.TargetID); id != "" {
				if users == nil {
					users = map[string]bool{}
				}
				users[id] = true
			}
		case ScopeDepartment:
			if id := strings.TrimSpace(item.TargetID); id != "" {
				if depts == nil {
					depts = map[string]bool{}
				}
				depts[id] = true
			}
		}
	}
	return global, users, depts
}

// grantMatches is the single-user form of indexGrants. It does not build
// maps: bot access checks run on every message, and a tenant has few grants.
func grantMatches(grants []Grant, userID string, departments []string) bool {
	userID = strings.TrimSpace(userID)
	if userID != "" {
		for _, item := range grants {
			if item.Scope == ScopeUser && strings.TrimSpace(item.TargetID) == userID {
				return true
			}
		}
	}
	for _, groupID := range departments {
		groupID = strings.TrimSpace(groupID)
		if groupID == "" {
			continue
		}
		for _, item := range grants {
			if item.Scope == ScopeDepartment && strings.TrimSpace(item.TargetID) == groupID {
				return true
			}
		}
	}
	for _, item := range grants {
		if item.Scope == ScopeGlobal {
			return true
		}
	}
	return false
}

func normalizeGrant(in Grant, existing []Grant) (Grant, error) {
	in.Scope = strings.TrimSpace(in.Scope)
	in.TargetID = strings.TrimSpace(in.TargetID)
	switch in.Scope {
	case ScopeGlobal:
		in.TargetID = ""
		for _, item := range existing {
			if item.Scope == ScopeGlobal {
				return Grant{}, fmt.Errorf("%w: global grant already exists", ErrInvalidInput)
			}
		}
	case ScopeDepartment, ScopeUser:
		if !desktop.ValidUserID(in.TargetID) {
			return Grant{}, fmt.Errorf("%w: target is required", ErrInvalidInput)
		}
		for _, item := range existing {
			if item.Scope == in.Scope && item.TargetID == in.TargetID {
				return Grant{}, fmt.Errorf("%w: grant already exists", ErrInvalidInput)
			}
		}
	default:
		return Grant{}, fmt.Errorf("%w: scope must be global, department, or user", ErrInvalidInput)
	}
	if in.DesktopBotLimit != nil && *in.DesktopBotLimit < 0 {
		return Grant{}, fmt.Errorf("%w: desktop MBot limit must be zero or more", ErrInvalidInput)
	}
	return in, nil
}

// desktopSessionKey is the bot's own conversation, except for a turn Hub
// starts itself (a delegate or a mailbox wake): that runs in a session of
// its own, so it never resumes an older or cancelled request left in the
// person's conversation with the bot.
func desktopSessionKey(botID, clientMessageID string) string {
	if hubStartedTurn(clientMessageID) {
		return botID + "#" + clientMessageID
	}
	return botID
}

// hubWakeKey is a mailbox wake Hub started: teammate mail (xwake-), the
// person speaking in a group room (xroom-), or a cross-user collaboration
// message (xcollab-).
func hubWakeKey(id string) bool {
	id = strings.TrimSpace(id)
	return strings.HasPrefix(id, "xwake-") || strings.HasPrefix(id, "xroom-") || strings.HasPrefix(id, "xcollab-")
}

// hubStartedTurn reports a turn Hub started itself (a delegate, a teammate
// mailbox wake, or a group-room reply) rather than one the person sent
// from the 1:1 chat.
func hubStartedTurn(clientMessageID string) bool {
	id := strings.TrimSpace(clientMessageID)
	return strings.HasPrefix(id, "xdel-") || hubWakeKey(id)
}

// setDesktopTurnLocked records the owning turn of a desktop's hold or taken
// keyboard. No turn (an older caller) records nothing. Callers hold s.mu.
func (s *Service) setDesktopTurnLocked(m *map[string]string, key string, turn []string) {
	if len(turn) == 0 || strings.TrimSpace(turn[0]) == "" {
		return
	}
	if *m == nil {
		*m = map[string]string{}
	}
	(*m)[key] = strings.TrimSpace(turn[0])
}

// desktopTurnOwnsLocked reports whether this turn may release what the map
// records: no recorded owner, no turn given (an older caller), or the same
// turn. Callers hold s.mu.
func (s *Service) desktopTurnOwnsLocked(m map[string]string, key string, turn []string) bool {
	owner := strings.TrimSpace(m[key])
	if owner == "" || len(turn) == 0 || strings.TrimSpace(turn[0]) == "" {
		return true
	}
	return owner == strings.TrimSpace(turn[0])
}
