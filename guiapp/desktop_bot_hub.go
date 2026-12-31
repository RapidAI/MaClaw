package guiapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

const desktopBotDisabledMessage = "服务器没有开通MBot功能"

// desktopBotHTTP is the Hub client for bot desktop calls. http.DefaultClient
// times out at 2 minutes, which cancels a first open while adb connect is
// still inside redroidBootWait. The per-call context remains the tighter bound
// for polls and releases.
var desktopBotHTTP = serverHTTPClient(desktop.RedroidOpenBudget)

// desktopBotUploadHTTP carries a material upload. Its last chunk waits for the
// whole file to reach the bot's desktop, which legitimately outlives the
// four-minute desktop-open timeout above (desktop.UploadBudget scales with the
// file). The per-call request context is the only deadline that fits it; the
// shared client keeps its open budget for every ordinary bot call.
var desktopBotUploadHTTP = serverHTTPClient(0)

// desktopMaterialUploadRequest reports whether req is the one Hub call whose
// lifetime is sized by a material file rather than by a desktop open.
func desktopMaterialUploadRequest(req *http.Request) bool {
	return req != nil && req.URL != nil && strings.HasSuffix(req.URL.Path, "/desktop/files")
}

// desktopBotRelayResult is one Hub reply for a bot message.
// A desktop address is not a handoff unless the person has the keyboard
// or Hub named an attention reason.
// DesktopBotImage is one cloud-desktop screenshot for the bot bubble.
// Data is standard base64 with no data: prefix.
type DesktopBotImage struct {
	MIME         string `json:"mime"`
	Data         string `json:"data"`
	AttachmentID string `json:"attachment_id,omitempty"`
}

// DesktopBotFile is one document attached to the bot reply.
// Data is standard base64 with no data: prefix.
type DesktopBotFile struct {
	Name         string `json:"name"`
	MIME         string `json:"mime"`
	Data         string `json:"data"`
	AttachmentID string `json:"attachment_id,omitempty"`
}

type desktopBotRelayResult struct {
	Text            string
	SendToUser      string
	NovncURL        string
	UserControl     bool
	AttentionReason string
	// WaitingForUser means the run reached its terminal state because the worker
	// asked this person something, rather than because the work finished.
	WaitingForUser     bool
	AskUserInputType   string
	AskUserSecretName  string
	AskUserQuestion    string
	AskUserOptionsJSON string
	// AskUserTakeover is Hub's structured bit: this turn needs a human on
	// the desktop. The client trusts it instead of reading the reply text.
	AskUserTakeover bool
	Images          []DesktopBotImage
	Files           []DesktopBotFile
	// RunError is a finished run's own failure. It is not a transport error:
	// the read succeeded, and the bubble is this text when the run never
	// called send_to_user. A filler stays empty so the turn ends quietly.
	RunError string
	// TaskOutcome is MaClawSrv's measured task outcome relayed by Hub
	// ("done", "partial", "blocked", "not_submitted", "unconfirmed",
	// "unverified", "awaiting_user", "running"). Empty from an older Hub
	// or MaClawSrv is not done. "running" is a handed-off job the watcher
	// still owns.
	TaskOutcome string
	// Session is the srv conversation Hub admitted this turn into.
	Session string
	// DeliveryID is the ack key for a terminal outcome that never became a
	// desktop run, such as a queued intent that expired before dispatch. Hub's
	// queue outcome is keyed by the client message id, while real runs use
	// their run id and leave this empty.
	DeliveryID string
	// RoutedVia/RoutedTitle are the server's routing decision when the page
	// named no conversation ("sticky" or "content", and the task's title).
	// The page only shows them.
	RoutedVia   string
	RoutedTitle string
}

// desktopBotRoutedSink is set by tests to observe the routing notice.
var desktopBotRoutedSink func(payload map[string]any)

// emitDesktopBotRouted tells the page, right after Hub admitted the turn,
// which earlier task the server sent it to, so the line shows while the
// run works rather than when it ends.
func (a *App) emitDesktopBotRouted(botID, requestID, session, via, title string) {
	if strings.TrimSpace(via) == "" {
		return
	}
	payload := map[string]any{"bot_id": botID, "request_id": requestID, "session": session, "via": via, "title": title}
	if desktopBotRoutedSink != nil {
		desktopBotRoutedSink(payload)
	}
	a.emitEvent("desktop-bot-routed", payload)
}

// desktopBotRelayOverride is set by tests. Production posts to Hub.
var desktopBotRelayOverride func(ctx context.Context, botID, text, phase string) (desktopBotRelayResult, error)

// desktopBotExchangeOverride is set by tests of the admit-and-poll loop.
// Production talks to Hub.
var desktopBotExchangeOverride func(ctx context.Context, method, path string, body any, dest any, timeout time.Duration, headers map[string]string) (int, error)

// desktopBotWatchOverride is set by tests that drive a timeout without Hub.
var desktopBotWatchOverride func(ctx context.Context, botID string) (novncURL string, userControl bool, attentionReason string, attentionID string, err error)

// desktopContinueByRequest is the srv conversation a send should continue,
// keyed by the per-turn request id. SendDesktopBotTaskTo records it; the
// Hub post reads it. An empty value is not stored.
var desktopContinueByRequest sync.Map

// desktopActionByRequest is an explicit control for one send, such as
// "start". A chat sentence is not an action.
var desktopActionByRequest sync.Map

// desktopAskRunByRequest is the plan-phase ask this send answers, keyed by
// the per-turn request id. An empty value is not stored.
var desktopAskRunByRequest sync.Map

const desktopRequestRouteMapMaxEntries = 256

// rememberDesktopRequestRoute stores one per-turn request route and keeps the
// process-wide map bounded. A stale route is only ever read with its own
// request id, so dropping an old entry cannot affect a new send.
func rememberDesktopRequestRoute(m *sync.Map, key string, value any) {
	m.Store(key, value)
	live := 0
	m.Range(func(_, _ any) bool {
		live++
		return true
	})
	for live > desktopRequestRouteMapMaxEntries {
		removed := false
		m.Range(func(k, _ any) bool {
			if k == key {
				return true
			}
			m.Delete(k)
			removed = true
			live--
			return false
		})
		if !removed {
			return
		}
	}
}

func setDesktopAskRun(requestID, runID string) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		desktopAskRunByRequest.Delete(requestID)
		return
	}
	rememberDesktopRequestRoute(&desktopAskRunByRequest, requestID, runID)
}

func takeDesktopAskRun(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return ""
	}
	value, ok := desktopAskRunByRequest.LoadAndDelete(requestID)
	if !ok {
		return ""
	}
	runID, _ := value.(string)
	return strings.TrimSpace(runID)
}

func setDesktopBotAction(requestID, action string) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	action = strings.TrimSpace(action)
	if action == "" {
		desktopActionByRequest.Delete(requestID)
		return
	}
	rememberDesktopRequestRoute(&desktopActionByRequest, requestID, action)
}

func takeDesktopBotAction(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return ""
	}
	val, ok := desktopActionByRequest.LoadAndDelete(requestID)
	if !ok {
		return ""
	}
	action, _ := val.(string)
	return strings.TrimSpace(action)
}

func setDesktopContinueSession(requestID, session string) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	session = strings.TrimSpace(session)
	if session == "" {
		desktopContinueByRequest.Delete(requestID)
		return
	}
	rememberDesktopRequestRoute(&desktopContinueByRequest, requestID, session)
}

func takeDesktopContinueSession(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return ""
	}
	val, ok := desktopContinueByRequest.Load(requestID)
	if !ok {
		return ""
	}
	session, _ := val.(string)
	return strings.TrimSpace(session)
}

func clearDesktopContinueSession(requestID string) {
	requestID = strings.TrimSpace(requestID)
	if requestID != "" {
		desktopContinueByRequest.Delete(requestID)
	}
}

// desktopBotViewSink and desktopBotResultSink record what the relay would
// show. Production leaves them nil; emitEvent still runs.
var desktopBotViewSink func(payload string)
var desktopBotResultSink func(*IMAgentResponse)

// desktopBotQueuedSink records the one quiet line a refused send shows while
// it waits. Production leaves it nil; the desktop-bot-queued event still runs.
var desktopBotQueuedSink func(payload string)

// desktopBotBusyMessage is Hub's refusal while this user's cloud desktop still
// has a non-terminal admit. The same job is sent once the desktop is free.
const desktopBotBusyMessage = "这台云桌面还有一件在做。"

// desktopBotBusyPoll is how often a refused send reads the task list.
// Tests set a few milliseconds. The default is one second.
var desktopBotBusyPoll = time.Second

// DesktopBotAccess is the gate for the left-hand bot entry.
type DesktopBotAccess struct {
	Enabled bool   `json:"enabled"`
	Message string `json:"message,omitempty"`
}

// DesktopBotInfo is one bot owned by the logged-in user.
// CreatedAt is the Hub bot's created_at (RFC3339), not the time the list was loaded.
type DesktopBotInfo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	InstanceID  string `json:"instance_id"`
	CreatedAt   string `json:"created_at"`
	// Primary is copied from the list item. The client does not recompute it.
	Primary bool `json:"primary,omitempty"`
	// Color/Shape are the badge look stored on Hub. Empty when the Hub is
	// older or the bot has no saved look; the GUI then falls back locally.
	Color string `json:"color,omitempty"`
	Shape string `json:"shape,omitempty"`
	// DesktopMode is shared, isolated, or none. Empty from an older Hub
	// means shared.
	DesktopMode string `json:"desktop_mode,omitempty"`
	// NodeID is the local computer this bot uses. Empty is the cloud computer.
	NodeID string `json:"node_id,omitempty"`
	// ComputerNodeID is the computer this bot drives when the person picked
	// one of their own machines. It is separate from NodeID, which is the
	// srv the agent runs on. Empty means the pin or the cloud computer.
	ComputerNodeID string `json:"computer_node_id,omitempty"`
	// DesktopType is the bound desktop kind: empty/linux for the remote Linux
	// desktop, or android_tablet/android_phone. Fixed at create time.
	DesktopType string `json:"desktop_type,omitempty"`
}

// DesktopBotWatch is one watch poll result: the live noVNC page for this
// user's desktop and whether a bot handed that keyboard to the person.
// DesktopState is running, asleep, display_stopped, or unavailable.
// DesktopType is the bound device class: android_tablet or android_phone
// for a redroid screen, which answers running with no URL at all — the GUI
// then polls DesktopBotDesktopFrame for pictures. Code is a typed Hub error
// code such as DESKTOP_ASLEEP; the message text is not a signal.
// BotCollabDesktopViewer is one collaborator currently viewing or taking over
// this bot's desktop, surfaced in DesktopBotWatch for the owner's live banner.
type BotCollabDesktopViewer struct {
	ViewerContact string `json:"viewer_contact"`
	ViewerUserID  string `json:"viewer_user_id"`
	Mode          string `json:"mode"` // "takeover" | "view"
	CollabID      string `json:"collab_id"`
	Since         string `json:"since"`
}

type DesktopBotWatch struct {
	NovncURL        string `json:"novnc_url"`
	DirectURL       string `json:"direct_url,omitempty"`
	UserControl     bool   `json:"user_control"`
	InputGranted    bool   `json:"input_granted"`
	AttentionReason string `json:"attention_reason,omitempty"`
	// AttentionID names the pending attention request the holder has to
	// answer. The watch endpoint already returns it; the struct just lost
	// the field in a merge, so the literal below stopped compiling.
	AttentionID          string                   `json:"attention_id,omitempty"`
	ScanReason           string                   `json:"scan_reason,omitempty"`
	ScanDirection        string                   `json:"scan_direction,omitempty"`
	DesktopMode          string                   `json:"desktop_mode,omitempty"`
	DesktopState         string                   `json:"desktop_state,omitempty"`
	DesktopType          string                   `json:"desktop_type,omitempty"`
	Code                 string                   `json:"code,omitempty"`
	ActiveCollabDesktops []BotCollabDesktopViewer `json:"active_collab_desktops,omitempty"`
}

// desktopCodedError is a Hub failure that carried a code field. Callers
// branch on Code. They do not read it out of Message.
type desktopCodedError struct {
	Status  int
	Code    string
	Message string
}

func (e *desktopCodedError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return e.Code
}

// DesktopBotScreen is one GET /api/v1/bots/{id}/desktop result. Shared bots
// all return the owner's display; an isolated bot returns its own.
type DesktopBotScreen struct {
	NovncURL        string `json:"novnc_url"`
	DirectURL       string `json:"direct_url,omitempty"`
	UserControl     bool   `json:"user_control"`
	InputGranted    bool   `json:"input_granted"`
	AttentionReason string `json:"attention_reason,omitempty"`
	AttentionID     string `json:"attention_id,omitempty"`
	DesktopMode     string `json:"desktop_mode"`
}

// DesktopBotHandBack is the reply from POST /api/v1/bots/{id}/desktop/handback.
// A running continuation is 202; a settled reply is 200; resume=false is not
// requested here, so the bot continues the task.
type DesktopBotHandBack struct {
	HandedBack      bool   `json:"handed_back"`
	Accepted        bool   `json:"accepted,omitempty"`
	RunID           string `json:"run_id,omitempty"`
	Status          string `json:"status,omitempty"`
	ClientMessageID string `json:"client_message_id,omitempty"`
	// HandoffClientMessageID names the paused turn whose desktop handoff this
	// press ended, when Hub still had that pin. The page uses it to resolve
	// exactly that transcript row even while the row is still pending.
	HandoffClientMessageID string `json:"handoff_client_message_id,omitempty"`
	// Joined: another post already continues this handoff and owns its
	// reply; Reply is Hub's one line for this press.
	Joined bool `json:"joined,omitempty"`
	Reply  *struct {
		Text       string `json:"text"`
		SendToUser string `json:"send_to_user,omitempty"`
	} `json:"reply,omitempty"`
}

// WatchDesktopBot polls the live desktop for the Bot page. The GUI calls it
// every few seconds while a desktop panel is open; each call refreshes the
// Hub-side view hold, so the desktop stays up while a human is watching or
// taking over instead of going black the moment the last command finishes.
// AndroidQRScanRequest is the popup payload. Direction to_android asks for a
// screenshot box or this computer's camera. Direction to_gui shows the bot
// screen so another device can scan it.
type AndroidQRScanRequest struct {
	ID        string `json:"id"`
	BotID     string `json:"bot_id"`
	Reason    string `json:"reason"`
	Direction string `json:"direction"`
}

// AndroidQRScanResult is what the popup returns. Cancelled means the person
// closed it. FrameJPEG is the chosen camera or region frame. ImageBase64 is
// the bot screen when direction is to_gui.
type AndroidQRScanResult struct {
	Cancelled   bool   `json:"cancelled"`
	Source      string `json:"source,omitempty"`
	FrameJPEG   string `json:"frame_jpeg,omitempty"`
	ImageBase64 string `json:"image_base64,omitempty"`
	MIME        string `json:"mime,omitempty"`
}

func (a *App) askAndroidQRScan(botID, reason, direction string) (AndroidQRScanResult, error) {
	if a == nil || !a.hasWailsEventsContext() {
		return AndroidQRScanResult{}, fmt.Errorf("scan popup is unavailable")
	}
	frontendConfirmMu.Lock()
	frontendConfirmSeq++
	id := fmt.Sprintf("android_qr_%d", frontendConfirmSeq)
	ch := make(chan AndroidQRScanResult, 1)
	androidQRWaiters[id] = ch
	frontendConfirmMu.Unlock()
	defer func() {
		frontendConfirmMu.Lock()
		delete(androidQRWaiters, id)
		frontendConfirmMu.Unlock()
	}()
	a.emitEvent(EventAndroidQRScan, AndroidQRScanRequest{
		ID: id, BotID: strings.TrimSpace(botID), Reason: strings.TrimSpace(reason), Direction: direction,
	})
	select {
	case got := <-ch:
		return got, nil
	case <-time.After(frontendConfirmTimeout):
		return AndroidQRScanResult{Cancelled: true}, fmt.Errorf("scan popup timed out")
	}
}

// ResolveAndroidQRScan delivers the popup answer. The frame itself is pushed
// by SubmitAndroidQRFrame; this only records the choice or a cancel.
func (a *App) ResolveAndroidQRScan(id, source string, cancelled bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("scan id is required")
	}
	frontendConfirmMu.Lock()
	ch, ok := androidQRWaiters[id]
	frontendConfirmMu.Unlock()
	if !ok {
		return fmt.Errorf("scan expired or already handled")
	}
	select {
	case ch <- AndroidQRScanResult{Cancelled: cancelled, Source: strings.TrimSpace(source)}:
	default:
	}
	return nil
}

// AckAndroidQRScan tells Hub the person closed the popup, so the next watch
// does not open it again. Closing does not send a camera frame.
func (a *App) AckAndroidQRScan(botID string) error {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return fmt.Errorf("bot id is required")
	}
	return a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop/qr-scan", map[string]any{
		"ack": true,
	}, nil, 15*time.Second)
}

// SubmitAndroidQRFrame sends one JPEG from the screenshot box or this
// computer's camera to the Android virtual camera. It does not open a Linux
// desktop and does not touch :20 or :6081.
func (a *App) SubmitAndroidQRFrame(botID, frameJPEG string) error {
	botID = strings.TrimSpace(botID)
	frameJPEG = strings.TrimSpace(frameJPEG)
	if botID == "" || frameJPEG == "" {
		return fmt.Errorf("bot id and frame are required")
	}
	return a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop/qr-scan", map[string]any{
		"direction":  "to_android",
		"frame_jpeg": frameJPEG,
		"ack":        true,
	}, nil, 30*time.Second)
}

// FetchAndroidQRScreen returns one bot-screen PNG so another device can scan
// the QR the Android app is showing.
func (a *App) FetchAndroidQRScreen(botID string) (*AndroidQRScanResult, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out AndroidQRScanResult
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop/qr-scan", map[string]any{
		"direction": "to_gui",
		"ack":       true,
	}, &out, 30*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *App) WatchDesktopBot(botID string, epoch int) (*DesktopBotWatch, error) {
	return a.watchOrWakeDesktopBot(botID, epoch, false)
}

// WakeDesktopBot is the human 唤醒 control. It starts a stopped desktop.
// WatchDesktopBot only attaches when the desktop is already up for a bot step.
func (a *App) WakeDesktopBot(botID string, epoch int) (*DesktopBotWatch, error) {
	return a.watchOrWakeDesktopBot(botID, epoch, true)
}

func (a *App) watchOrWakeDesktopBot(botID string, epoch int, wake bool) (*DesktopBotWatch, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out struct {
		NovncURL        string `json:"novnc_url"`
		DirectURL       string `json:"direct_url"`
		UserControl     bool   `json:"user_control"`
		InputGranted    bool   `json:"input_granted"`
		AttentionReason string `json:"attention_reason"`
		AttentionID     string `json:"attention_id"`
		DesktopMode     string `json:"desktop_mode"`
		DesktopState    string `json:"desktop_state"`
		DesktopType     string `json:"desktop_type"`
		Code            string `json:"code"`
	}
	body := map[string]any{}
	if epoch > 0 {
		body["epoch"] = int64(epoch)
	}
	if wake {
		body["wake"] = true
	}
	var payload any
	if len(body) > 0 {
		payload = body
	}
	// Matches Hub desktopViewOpenTimeout: one redroid first boot plus slack.
	// A shorter poll cancels adb connect and the next poll starts again.
	err := a.desktopBotCallRetryingGateway(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop", payload, &out, desktop.RedroidOpenBudget)
	if err != nil {
		var coded *desktopCodedError
		if errors.As(err, &coded) && coded.Code == desktopbot.CodeDesktopAsleep {
			return &DesktopBotWatch{DesktopState: "asleep", Code: coded.Code}, nil
		}
		return nil, err
	}
	state := strings.TrimSpace(out.DesktopState)
	code := strings.TrimSpace(out.Code)
	if code == desktopbot.CodeDesktopAsleep {
		state = "asleep"
	}
	return &DesktopBotWatch{
		NovncURL:        a.absoluteHubPath(out.NovncURL),
		DirectURL:       absoluteDirect(a, out.DirectURL),
		UserControl:     out.UserControl,
		InputGranted:    out.InputGranted,
		AttentionReason: strings.TrimSpace(out.AttentionReason),
		AttentionID:     strings.TrimSpace(out.AttentionID),
		DesktopMode:     desktopModeLabel(out.DesktopMode),
		DesktopState:    state,
		DesktopType:     strings.TrimSpace(out.DesktopType),
		Code:            code,
	}, nil
}

// DesktopBotDesktopFrame is one screencap of a phone or tablet bot's
// redroid screen for the 电脑-tab viewer, which has no browser page to
// stream. It never starts the container: an asleep screen answers its typed
// state, and the GUI offers 唤醒 instead of a picture.
type DesktopBotDesktopFrame struct {
	State           string `json:"desktop_state,omitempty"`
	DesktopType     string `json:"desktop_type,omitempty"`
	DeviceName      string `json:"device_name,omitempty"`
	OrientationName string `json:"orientation_name,omitempty"`
	Width           int    `json:"width,omitempty"`
	Height          int    `json:"height,omitempty"`
	ImageBase64     string `json:"image_base64,omitempty"`
	MIME            string `json:"mime,omitempty"`
	// FrameState is the device's own word about the picture: live, stale,
	// or unavailable. An empty value is an older Hub that does not say.
	FrameState string `json:"frame_state,omitempty"`
	// FrameToken identifies the picture the viewer holds. The next poll
	// sends it back, and a screen that did not change is not sent again.
	FrameToken string `json:"frame_token,omitempty"`
	// AgeMS is how old the picture is. A picture that is old because the
	// screen never changes is not a failed refresh.
	AgeMS int64 `json:"age_ms,omitempty"`
	// Unchanged is true when the device answered without the picture
	// because the viewer already holds it.
	Unchanged bool `json:"unchanged,omitempty"`
}

// DesktopBotAndroidInput injects one human touch (tap/swipe/text/key) into a
// phone or tablet bot's redroid screen. input carries the action and its
// coordinates in device pixels, exactly as the frame answer reported them.
// A Linux bot is refused by the route; its takeover stays on the noVNC lane.
func (a *App) DesktopBotAndroidInput(botID string, input map[string]any) (map[string]any, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" || input == nil {
		return nil, fmt.Errorf("bot id and input are required")
	}
	var out map[string]any
	err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop/input", input, &out, 15*time.Second)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DesktopBotIOSSimulatorFrame is one simctl screenshot of the booted iOS
// Simulator on this Mac. The computer tab shows it the same way as an
// Android tablet frame. It does not start a device and does not capture a
// physical iPhone. A missing tool, runtime, or booted device is a reason.
func (a *App) DesktopBotIOSSimulatorFrame(botID string) (*DesktopBotDesktopFrame, error) {
	return a.desktopBotIOSSimulatorFrame(botID, "")
}

// DesktopBotIOSSimulatorFrameFor is the same screenshot for one chosen UDID.
// An empty udid keeps the single-device automatic choice.
func (a *App) DesktopBotIOSSimulatorFrameFor(botID, udid string) (*DesktopBotDesktopFrame, error) {
	return a.desktopBotIOSSimulatorFrame(botID, udid)
}

func (a *App) desktopBotIOSSimulatorFrame(botID, udid string) (*DesktopBotDesktopFrame, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	svc := a.desktopEnv()
	if svc == nil {
		return &DesktopBotDesktopFrame{State: "unavailable"}, fmt.Errorf("desktop environment is unavailable")
	}
	sim := svc.simCheckFor(udid)
	out := &DesktopBotDesktopFrame{
		State:       "unavailable",
		DesktopType: iosSimTargetKind,
		DeviceName:  sim.Name,
	}
	if !sim.Available {
		out.State = "not_ready"
		if sim.Reason != "" {
			return out, fmt.Errorf("%s", sim.Reason)
		}
		return out, fmt.Errorf("iOS Simulator is not ready")
	}
	account := svc.account()
	if _, granted, err := svc.holdSimulator(account, botID, sim.UDID); err != nil {
		return out, err
	} else if !granted {
		holder, _ := svc.lock.Holder(account, iosSimSessionUser, iosSimSessionID(sim.UDID))
		out.State = "occupied"
		return out, fmt.Errorf("iOS Simulator is already held by %s", holder.BotID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	raw, w, h, err := captureIOSSimulator(ctx, svc.simRunner(), sim.UDID)
	if err != nil {
		out.State = "capture_failed"
		return out, err
	}
	out.State = "running"
	out.Width = w
	out.Height = h
	out.ImageBase64 = base64.StdEncoding.EncodeToString(raw)
	out.MIME = "image/png"
	if out.DeviceName == "" {
		out.DeviceName = "iOS Simulator"
	}
	return out, nil
}

func (a *App) DesktopBotIOSSimulatorInput(botID string, input map[string]any) (map[string]any, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" || input == nil {
		return nil, fmt.Errorf("bot id and input are required")
	}
	svc := a.desktopEnv()
	if svc == nil {
		return nil, fmt.Errorf("desktop environment is unavailable")
	}
	sim := svc.simCheckFor(simUDIDOf(input))
	if !sim.Available {
		if sim.Reason != "" {
			return nil, fmt.Errorf("%s", sim.Reason)
		}
		return nil, fmt.Errorf("iOS Simulator is not ready")
	}
	if !sim.Gesture {
		return nil, fmt.Errorf("%s", simulatorNote(sim))
	}
	account := svc.account()
	holder, held, err := svc.holdSimulator(account, botID, sim.UDID)
	if err != nil {
		return nil, err
	}
	if !held {
		return nil, fmt.Errorf("iOS Simulator is already held by %s", holder.BotID)
	}
	action, _ := input["action"].(string)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "swipe":
		err := swipeIOSSimulator(ctx, svc.simRunner(), sim.UDID, simNumber(input["x1"]), simNumber(input["y1"]), simNumber(input["x2"]), simNumber(input["y2"]))
		if err != nil {
			return nil, err
		}
	case "tap", "click", "":
		err := tapIOSSimulator(ctx, svc.simRunner(), sim.UDID, simNumber(input["x"]), simNumber(input["y"]))
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported ios simulator input %q", strings.TrimSpace(action))
	}
	return map[string]any{"ok": true, "udid": sim.UDID}, nil
}

// DesktopBotIOSSimulatorRelease drops this bot's simulator hold when the
// computer tab leaves that target. A host-desktop hold is not released here.
func (a *App) DesktopBotIOSSimulatorRelease(botID string) (bool, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false, fmt.Errorf("bot id is required")
	}
	svc := a.desktopEnv()
	if svc == nil {
		return false, fmt.Errorf("desktop environment is unavailable")
	}
	_, released := svc.releaseSimulator(botID)
	return released, nil
}

func simUDIDOf(input map[string]any) string {
	if input == nil {
		return ""
	}
	raw, _ := input["udid"].(string)
	return strings.TrimSpace(raw)
}

func simNumber(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(n))
		return i
	default:
		return 0
	}
}

func (a *App) DesktopBotDesktopFrame(botID string, frameToken string) (*DesktopBotDesktopFrame, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out DesktopBotDesktopFrame
	// The token is the picture the viewer holds. A screen that did not
	// change is answered without the bytes, so a still phone costs a few
	// hundred bytes per poll instead of a whole picture.
	body := map[string]any{}
	if token := strings.TrimSpace(frameToken); token != "" {
		body["frame_token"] = token
	}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop/frame", body, &out, 30*time.Second); err != nil {
		return nil, err
	}
	if out.State == "" && out.ImageBase64 == "" {
		// An older Hub has no frame route; the call fails above. A Hub that
		// answers without a state still carries a device read, so only a
		// fully empty body means the screen state is unknown.
		out.State = "unavailable"
	}
	return &out, nil
}

func absoluteDirect(a *App, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, "://") {
		return raw
	}
	return a.absoluteHubPath(raw)
}

// GetDesktopBotScreen reads GET /api/v1/bots/{id}/desktop. The picture is that
// bot's display when desktop_mode is isolated, and the owner's display when
// it is shared.
func (a *App) GetDesktopBotScreen(botID string) (*DesktopBotScreen, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out struct {
		NovncURL        string `json:"novnc_url"`
		DirectURL       string `json:"direct_url"`
		UserControl     bool   `json:"user_control"`
		InputGranted    bool   `json:"input_granted"`
		AttentionReason string `json:"attention_reason"`
		AttentionID     string `json:"attention_id"`
		DesktopMode     string `json:"desktop_mode"`
	}
	err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop", nil, &out, 20*time.Second)
	if err != nil {
		return nil, err
	}
	return &DesktopBotScreen{
		NovncURL:        a.absoluteHubPath(out.NovncURL),
		DirectURL:       absoluteDirect(a, out.DirectURL),
		UserControl:     out.UserControl,
		InputGranted:    out.InputGranted,
		AttentionReason: strings.TrimSpace(out.AttentionReason),
		AttentionID:     strings.TrimSpace(out.AttentionID),
		DesktopMode:     desktopModeLabel(out.DesktopMode),
	}, nil
}

// DesktopBotControl is the reply from POST /api/v1/bots/{id}/desktop/control.
type DesktopBotControl struct {
	InputGranted bool `json:"input_granted"`
}

// SetDesktopBotControl claims or releases this machine's keyboard on the bot's
// screen. Another machine that already holds that screen is refused.
func (a *App) SetDesktopBotControl(botID string, hold bool) (*DesktopBotControl, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out DesktopBotControl
	err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop/control", map[string]any{"hold": hold}, &out, 20*time.Second)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// HandBackDesktopBot ends the person's takeover of this bot's display and
// asks the bot to continue. The body is omitted: Hub resumes with its own
// continuation message.
func (a *App) HandBackDesktopBot(botID string) (*DesktopBotHandBack, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("bot id is required")
	}
	var out DesktopBotHandBack
	err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop/handback", nil, &out, 60*time.Second)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetDesktopBotDesktopMode switches one bot between the owner's desktop and
// its own display. The owner calls this; another account's bot is not found.
func (a *App) SetDesktopBotDesktopMode(botID, mode string) (string, error) {
	botID = strings.TrimSpace(botID)
	mode = strings.ToLower(strings.TrimSpace(mode))
	if botID == "" {
		return "", fmt.Errorf("bot id is required")
	}
	if mode != "isolated" && mode != "shared" {
		return "", fmt.Errorf("desktop_mode must be shared or isolated")
	}
	var out struct {
		ID   string `json:"id"`
		Mode string `json:"desktop_mode"`
	}
	err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop-mode", map[string]string{
		"desktop_mode": mode,
	}, &out, 20*time.Second)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Mode) == "" {
		return mode, nil
	}
	return desktopModeLabel(out.Mode), nil
}

// DesktopBotDesktopAdmin reports whether the signed-in Hub credential can
// call the tenant-admin desktop-mode route. A machine token is not an admin
// token, and that refusal hides the switch.
func (a *App) DesktopBotDesktopAdmin() (bool, error) {
	if a == nil {
		return false, nil
	}
	status, err := a.desktopBotExchange(context.Background(), http.MethodGet, "/api/admin/bots/settings", nil, nil, 15*time.Second, nil)
	if status == http.StatusOK {
		return true, nil
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden || err != nil {
		return false, nil
	}
	return false, nil
}

func desktopModeLabel(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "isolated":
		return "isolated"
	case "none":
		return "none"
	default:
		return "shared"
	}
}

// ReleaseDesktopBotWatch drops the watch hold for the Bot page that just hid.
func (a *App) ReleaseDesktopBotWatch(botID string, epoch int) error {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return fmt.Errorf("bot id is required")
	}
	payload := map[string]any{"release": true}
	if epoch > 0 {
		payload["epoch"] = epoch
	}
	return a.desktopBotCallRetryingGateway(context.Background(), http.MethodPost, "/api/v1/bots/"+url.PathEscape(botID)+"/desktop", payload, nil, 15*time.Second)
}

type hubBot struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	InstanceID  string `json:"instance_id"`
	CreatedAt   string `json:"created_at"`
	Primary     bool   `json:"primary,omitempty"`
	Color       string `json:"color,omitempty"`
	Shape       string `json:"shape,omitempty"`
	DesktopMode string `json:"desktop_mode,omitempty"`
	// NodeID is the local computer this bot uses. Empty is the cloud computer.
	NodeID string `json:"node_id,omitempty"`
	// ComputerNodeID is the computer this bot drives when the person picked
	// one of their own machines. Empty is the pinned node or the cloud
	// computer.
	ComputerNodeID string `json:"computer_node_id,omitempty"`
	// DesktopType is empty/linux for the remote Linux desktop, or
	// android_tablet/android_phone for a redroid container.
	DesktopType string `json:"desktop_type,omitempty"`
}

func (a *App) DesktopBotAccess() (*DesktopBotAccess, error) {
	var out struct {
		Enabled bool   `json:"enabled"`
		Message string `json:"message"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/access", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	access := &DesktopBotAccess{Enabled: out.Enabled, Message: out.Message}
	if !access.Enabled && access.Message == "" {
		access.Message = desktopBotDisabledMessageFor(a.GetCurrentLanguage())
	}
	return access, nil
}

// BotRuntimeNode is one intranet host behind this account's bots: where
// the agent's maclawsrv runs, and whether the same host also carries the
// desktopd that shows the screen.
type BotRuntimeNode struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Kind            string `json:"kind,omitempty"`
	HostKind        string `json:"host_kind,omitempty"`
	DeviceKind      string `json:"device_kind,omitempty"`
	Platform        string `json:"platform,omitempty"`
	DirectBase      string `json:"direct_base,omitempty"`
	AdvertiseURL    string `json:"advertise_url,omitempty"`
	Version         string `json:"version,omitempty"`
	DesktopdVersion string `json:"desktopd_version,omitempty"`
	SrvVersion      string `json:"srv_version,omitempty"`
	LastSeen        string `json:"last_seen,omitempty"`
	HasSrv          bool   `json:"has_srv"`
	HasDesktopd     bool   `json:"has_desktopd"`
	Online          bool   `json:"online"`
}

// ListBotRuntimeNodes reads the hosts this account's bots run on, so the
// detail panel can name them instead of showing a bare node id.
func (a *App) ListBotRuntimeNodes() ([]BotRuntimeNode, error) {
	var out struct {
		Nodes []BotRuntimeNode `json:"nodes"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/runtime-nodes", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return out.Nodes, nil
}

func (a *App) ListDesktopBots() ([]DesktopBotInfo, error) {
	var out struct {
		Items []hubBot `json:"items"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	items := make([]DesktopBotInfo, 0, len(out.Items))
	for _, bot := range out.Items {
		items = append(items, desktopBotInfo(bot))
	}
	return items, nil
}

// DesktopBotQuota is the owner's desktop-bot grant. A nil Limit is unlimited.
// CloudDesktop reports whether the account has an assigned cloud computer;
// nil means an older hub that does not send the field, treated as available.
type DesktopBotQuota struct {
	Limit           *int   `json:"limit"`
	Used            int    `json:"used"`
	CloudDesktop    *bool  `json:"cloud_desktop"`
	DefaultNodeID   string `json:"default_node_id,omitempty"`
	DefaultNodeName string `json:"default_node_name,omitempty"`
}

// GetDesktopBotQuota reads the same list the bots come from, and returns only
// the quota the create dialog shows as 已用 x / y.
func (a *App) GetDesktopBotQuota() (*DesktopBotQuota, error) {
	var out struct {
		Quota DesktopBotQuota `json:"desktop_quota"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return &out.Quota, nil
}

// desktopBotSettingsBody carries name/description plus the badge look when set.
// An older Hub ignores the extra fields.
func desktopBotSettingsBody(name, description, color, shape string) map[string]string {
	body := map[string]string{"name": name, "description": description}
	if c := strings.TrimSpace(color); c != "" {
		body["color"] = c
	}
	if sh := strings.TrimSpace(shape); sh != "" {
		body["shape"] = sh
	}
	return body
}

func (a *App) CreateDesktopBot(name, description, color, shape string) (*DesktopBotInfo, error) {
	return a.createDesktopBot(name, description, color, shape, true, "", false, "")
}

// desktopBotCreateBody is the create payload. desktop is a bool, so it cannot
// ride in the string map used for rename. nodeID is sent only when this bot
// needs a computer and the dialog picked a server; empty then means the
// cloud computer. A bot without a computer does not pick a server.
func desktopBotCreateBody(name, description, color, shape string, needsComputer bool, nodeID string, chooseNode bool, desktopType string) map[string]any {
	body := map[string]any{"name": name, "description": description, "desktop": needsComputer}
	if c := strings.TrimSpace(color); c != "" {
		body["color"] = c
	}
	if sh := strings.TrimSpace(shape); sh != "" {
		body["shape"] = sh
	}
	if chooseNode && needsComputer {
		body["node_id"] = strings.TrimSpace(nodeID)
	}
	// The desktop kind only makes sense on a computer bot; Hub stores it and
	// stamps it on the instance metadata for MaClawSrv/desktopd.
	if needsComputer {
		if dt := strings.TrimSpace(desktopType); dt != "" {
			body["desktop_type"] = dt
		}
	}
	return body
}

func (a *App) createDesktopBot(name, description, color, shape string, needsComputer bool, nodeID string, chooseNode bool, desktopType string) (*DesktopBotInfo, error) {
	var bot hubBot
	err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots", desktopBotCreateBody(name, description, color, shape, needsComputer, nodeID, chooseNode, desktopType), &bot, 30*time.Second)
	if err != nil {
		return nil, err
	}
	info := desktopBotInfo(bot)
	return &info, nil
}

// CreateDesktopBotWithComputer creates a bot that uses a computer when
// needsComputer is true, and a no-computer bot when it is false. nodeID
// picks one of the caller's local servers. Empty is the cloud computer.
func (a *App) CreateDesktopBotWithComputer(name, description, color, shape string, needsComputer bool, nodeID string) (*DesktopBotInfo, error) {
	return a.createDesktopBot(name, description, color, shape, needsComputer, nodeID, true, "")
}

// CreateDesktopBotWithKind is CreateDesktopBotWithComputer plus the bound
// desktop kind: empty/linux for the remote Linux desktop, or
// android_tablet/android_phone for a redroid container.
func (a *App) CreateDesktopBotWithKind(name, description, color, shape string, needsComputer bool, nodeID, desktopType string) (*DesktopBotInfo, error) {
	return a.createDesktopBot(name, description, color, shape, needsComputer, nodeID, true, desktopType)
}

// CreateDesktopBotWithComputerChoice is CreateDesktopBotWithKind plus the
// computer this bot drives: computerNodeID names one of the caller's own
// machines, including a GUI desktop environment that has no srv. The agent
// still runs on the srv of nodeID (empty is the cloud srv); only the screen,
// the clicks and the typing land on computerNodeID. An empty
// computerNodeID keeps the old behaviour — the pinned node or the cloud
// computer decides.
func (a *App) CreateDesktopBotWithComputerChoice(name, description, color, shape string, needsComputer bool, nodeID, computerNodeID, desktopType string) (*DesktopBotInfo, error) {
	return a.createDesktopBotWithComputer(name, description, color, shape, needsComputer, nodeID, computerNodeID, true, desktopType)
}

// desktopBotCreateBodyWithComputer is desktopBotCreateBody plus the computer
// this bot drives. Hub reads computer_node_id and refuses a machine that is
// not the caller's own.
func desktopBotCreateBodyWithComputer(name, description, color, shape string, needsComputer bool, nodeID, computerNodeID string, chooseNode bool, desktopType string) map[string]any {
	body := desktopBotCreateBody(name, description, color, shape, needsComputer, nodeID, chooseNode, desktopType)
	if needsComputer {
		if c := strings.TrimSpace(computerNodeID); c != "" {
			body["computer_node_id"] = c
		}
	}
	return body
}

func (a *App) createDesktopBotWithComputer(name, description, color, shape string, needsComputer bool, nodeID, computerNodeID string, chooseNode bool, desktopType string) (*DesktopBotInfo, error) {
	var bot hubBot
	err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots", desktopBotCreateBodyWithComputer(name, description, color, shape, needsComputer, nodeID, computerNodeID, chooseNode, desktopType), &bot, 30*time.Second)
	if err != nil {
		return nil, err
	}
	info := desktopBotInfo(bot)
	return &info, nil
}

// RenameDesktopBot updates name/description and, when given, the badge look.
// It returns the bot as Hub echoes it so the GUI can tell whether the Hub
// stored the look (an older Hub omits color/shape).
func (a *App) RenameDesktopBot(botID, name, description, color, shape string) (*DesktopBotInfo, error) {
	var bot hubBot
	err := a.desktopBotCall(context.Background(), http.MethodPatch, "/api/v1/bots/"+url.PathEscape(strings.TrimSpace(botID)), desktopBotSettingsBody(name, description, color, shape), &bot, 30*time.Second)
	if err != nil {
		return nil, err
	}
	info := desktopBotInfo(bot)
	return &info, nil
}

// SetDesktopBotAppearance stores only the badge look (PUT .../appearance).
// Used for the one-time move of looks kept in local storage.
func (a *App) SetDesktopBotAppearance(botID, color, shape string) (*DesktopBotInfo, error) {
	var bot hubBot
	err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/"+url.PathEscape(strings.TrimSpace(botID))+"/appearance", map[string]string{
		"color": strings.TrimSpace(color),
		"shape": strings.TrimSpace(shape),
	}, &bot, 30*time.Second)
	if err != nil {
		return nil, err
	}
	info := desktopBotInfo(bot)
	return &info, nil
}

func (a *App) DeleteDesktopBot(botID string) error {
	err := a.desktopBotCall(context.Background(), http.MethodDelete, "/api/v1/bots/"+url.PathEscape(strings.TrimSpace(botID)), nil, nil, 30*time.Second)
	if err != nil {
		return err
	}
	if forgetErr := a.ForgetDesktopBotFiles(botID); forgetErr != nil {
		log.Printf("[desktop-bot] delete files bot=%s: %v", botID, forgetErr)
	}
	return nil
}

// DesktopBotLLM is the model setting every bot of this user runs on. Mode is
// "custom" when they picked a provider, and "default" when their bots follow
// whatever the service resolves: the Hub route billed to this user, or the
// provider an administrator selected.
//
// The provider key stays on the server. This struct carries enough to describe
// the selection to the person who made it, and nothing that would put a
// credential into the frontend bundle or the chat transcript.
//
// Name, URL and Model mirror the foreground role so older code that still
// reads one provider keeps working. Roles is the cloud choice when Mode is
// custom; it is absent in default mode. LocalRoles is the four-stage model a
// locally installed desktop runs, and it stays set in either mode.
type DesktopBotLLM struct {
	Mode          string              `json:"mode"`
	Name          string              `json:"name,omitempty"`
	URL           string              `json:"url,omitempty"`
	Model         string              `json:"model,omitempty"`
	KeySet        bool                `json:"key_set"`
	Roles         *DesktopBotLLMRoles `json:"roles,omitempty"`
	LocalRoles    *DesktopBotLLMRoles `json:"local_roles,omitempty"`
	Stored        bool                `json:"stored"`
	Choice        string              `json:"choice,omitempty"`
	Effective     *DesktopBotLLMRoles `json:"effective,omitempty"`
	NeedsRoleSave bool                `json:"needs_role_save,omitempty"`
	Warning       string              `json:"warning,omitempty"`
}

// DesktopBotLLMRole is one role as the settings UI reads it back.
type DesktopBotLLMRole struct {
	Unused   bool   `json:"unused,omitempty"`
	Official bool   `json:"official,omitempty"`
	Inherit  bool   `json:"inherit,omitempty"`
	Name     string `json:"name,omitempty"`
	URL      string `json:"url,omitempty"`
	Model    string `json:"model,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	WireAPI  string `json:"wire_api,omitempty"`
	KeySet   bool   `json:"key_set,omitempty"`
}

// DesktopBotLLMRoles is the four roles of a custom choice.
type DesktopBotLLMRoles struct {
	Foreground  DesktopBotLLMRole `json:"foreground"`
	Background  DesktopBotLLMRole `json:"background"`
	ComputerUse DesktopBotLLMRole `json:"computer_use"`
	Grounder    DesktopBotLLMRole `json:"grounder"`
	// Decision is the model that decides what a message means. Unset
	// means the decision follows the foreground role.
	Decision DesktopBotLLMRole `json:"decision"`
}

// DesktopBotLLMInput is one save of that setting. Mode "default" returns
// every role to the service. Mode "custom" with Roles sets each role. Mode
// "custom" without Roles is the older single-provider body. A blank Key keeps
// the key already stored for that role's provider when the name is unchanged.
type DesktopBotLLMInput struct {
	Mode     string `json:"mode"`
	Name     string `json:"name,omitempty"`
	URL      string `json:"url,omitempty"`
	Key      string `json:"key,omitempty"`
	Model    string `json:"model,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	WireAPI  string `json:"wire_api,omitempty"`
	// OAuth grant fields for the legacy single-provider body, hydrated the
	// same way as the role fields.
	AuthType       string                   `json:"auth_type,omitempty"`
	RefreshToken   string                   `json:"refresh_token,omitempty"`
	TokenExpiresAt int64                    `json:"token_expires_at,omitempty"`
	Roles          *DesktopBotLLMRolesInput `json:"roles,omitempty"`
	LocalRoles     *DesktopBotLLMRolesInput `json:"local_roles,omitempty"`
}

// DesktopBotLLMRoleInput is one role in a custom save.
// AuthType carries "oauth" for managed logins; RefreshToken and TokenExpiresAt
// ride only for those rows so the remote bot can refresh the grant itself near
// expiry instead of failing at token rotation. The desktop fills them from its
// credential store before the save goes out; the frontend never sees them.
type DesktopBotLLMRoleInput struct {
	Unused         bool   `json:"unused,omitempty"`
	Official       bool   `json:"official,omitempty"`
	Inherit        bool   `json:"inherit,omitempty"`
	Name           string `json:"name,omitempty"`
	URL            string `json:"url,omitempty"`
	Key            string `json:"key,omitempty"`
	Model          string `json:"model,omitempty"`
	Protocol       string `json:"protocol,omitempty"`
	WireAPI        string `json:"wire_api,omitempty"`
	AuthType       string `json:"auth_type,omitempty"`
	RefreshToken   string `json:"refresh_token,omitempty"`
	TokenExpiresAt int64  `json:"token_expires_at,omitempty"`
}

// DesktopBotLLMRolesInput is the four roles sent with a custom save.
type DesktopBotLLMRolesInput struct {
	Foreground  DesktopBotLLMRoleInput `json:"foreground"`
	Background  DesktopBotLLMRoleInput `json:"background"`
	ComputerUse DesktopBotLLMRoleInput `json:"computer_use"`
	Grounder    DesktopBotLLMRoleInput `json:"grounder"`
	// Decision is the model that decides what a message means.
	Decision DesktopBotLLMRoleInput `json:"decision"`
}

// DesktopBotCredits is the system-free allowance configured for this owner's
// bots. Limit 0 with Unlimited means that allowance is not capped. Applies is
// false when these bots are not currently on the system-free route.
type DesktopBotCredits struct {
	Applies   bool    `json:"applies"`
	Unlimited bool    `json:"unlimited"`
	Limit     float64 `json:"limit"`
	Used      float64 `json:"used"`
	Remaining float64 `json:"remaining"`
}

// GetDesktopBotCredits reads that allowance. The new-user period window is a
// separate balance and is not included here.
func (a *App) GetDesktopBotCredits() (*DesktopBotCredits, error) {
	var out DesktopBotCredits
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/credits", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetDesktopBotLLM reads the model setting this user's bots run on and
// refreshes the local cache. It does not migrate local pins; that runs from
// SyncDesktopBotLLM so a credits poll cannot upload them.
func (a *App) GetDesktopBotLLM() (*DesktopBotLLM, error) {
	view, err := a.fetchDesktopBotLLM()
	if err != nil {
		if cached, ok := a.desktopBotLLMChoice(a.configuredRemoteUserID()); ok {
			return &cached, nil
		}
		return nil, err
	}
	a.rememberDesktopBotLLM(a.configuredRemoteUserID(), view)
	return &view, nil
}

func (a *App) fetchDesktopBotLLM() (DesktopBotLLM, error) {
	var out DesktopBotLLM
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/llm", nil, &out, 20*time.Second); err != nil {
		return DesktopBotLLM{}, err
	}
	if strings.TrimSpace(out.Choice) == "" {
		out.Choice = out.Mode
	}
	if strings.TrimSpace(out.Mode) == "" {
		out.Mode = "default"
	}
	if strings.TrimSpace(out.Choice) == "" {
		out.Choice = out.Mode
	}
	return out, nil
}

// SaveDesktopBotLLM applies a provider to every bot of this user and returns
// the setting as stored. A non-empty Warning means the choice was kept but not
// written to all of them yet; the bots pick it up on their next run.
func (a *App) SaveDesktopBotLLM(in DesktopBotLLMInput) (*DesktopBotLLM, error) {
	out, err := a.putDesktopBotLLM(in)
	if err != nil {
		return nil, err
	}
	a.finishUserBotLLMSave(out)
	return &out, nil
}

// finishUserBotLLMSave records a dialog save. That choice replaces any local
// pins still waiting to be copied, including ones that needed a key.
func (a *App) finishUserBotLLMSave(view DesktopBotLLM) {
	if a == nil {
		return
	}
	owner := a.configuredRemoteUserID()
	cfg, err := a.LoadConfig()
	clear := []string(nil)
	if err == nil {
		clear = pinnedRoleNames(cfg.MaclawLLMProfiles)
	}
	if err := a.patchDesktopBotLLMAccount(owner, true, clear, nil, view); err != nil {
		log.Printf("[bot-llm] could not record the saved bot model: %s", err.Error())
	}
	a.rememberDesktopBotLLM(owner, view)
}

func (a *App) putDesktopBotLLM(in DesktopBotLLMInput) (DesktopBotLLM, error) {
	in = a.hydrateDesktopBotLLMOAuth(in)
	var out DesktopBotLLM
	if err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/llm", in, &out, 30*time.Second); err != nil {
		return DesktopBotLLM{}, err
	}
	if strings.TrimSpace(out.Choice) == "" {
		out.Choice = out.Mode
	}
	if strings.TrimSpace(out.Mode) == "" {
		out.Mode = "default"
	}
	if strings.TrimSpace(out.Choice) == "" {
		out.Choice = out.Mode
	}
	return out, nil
}

// hydrateDesktopBotLLMOAuth fills the OAuth grant fields of a custom save from
// this computer's provider rows and credential store, so the remote bot can
// refresh the grant itself near expiry instead of failing at token rotation.
// Only managed-login rows (AuthType oauth) are touched; a rotated access token
// also replaces the role's key so this save propagates it. The frontend never
// carries the refresh token: the store is authoritative here.
func (a *App) hydrateDesktopBotLLMOAuth(in DesktopBotLLMInput) DesktopBotLLMInput {
	apply := func(role *DesktopBotLLMRoleInput) {
		if role == nil || role.Official || role.Unused || role.Inherit || strings.TrimSpace(role.Name) == "" {
			return
		}
		provider, ok := a.oauthProviderForBotRole(role.Name)
		if !ok {
			return
		}
		role.AuthType = "oauth"
		if strings.TrimSpace(provider.Key) != "" {
			role.Key = provider.Key
		}
		role.RefreshToken = strings.TrimSpace(provider.RefreshToken)
		role.TokenExpiresAt = provider.TokenExpiresAt
	}
	if in.Roles != nil {
		apply(&in.Roles.Foreground)
		apply(&in.Roles.Background)
		apply(&in.Roles.ComputerUse)
		apply(&in.Roles.Grounder)
		// The decision role is a role like the others: it names a provider
		// and needs that provider's current grant, or the Hub sees a
		// cross-role mismatch and refuses the save.
		apply(&in.Roles.Decision)
	} else if strings.TrimSpace(in.Name) != "" {
		// The legacy single-provider body mirrors the foreground role.
		role := DesktopBotLLMRoleInput{
			Name:     in.Name,
			URL:      in.URL,
			Key:      in.Key,
			Model:    in.Model,
			Protocol: in.Protocol,
			WireAPI:  in.WireAPI,
		}
		apply(&role)
		if role.AuthType != "" {
			in.AuthType = role.AuthType
			in.Key = role.Key
			in.RefreshToken = role.RefreshToken
			in.TokenExpiresAt = role.TokenExpiresAt
		}
	}
	if in.LocalRoles != nil {
		apply(&in.LocalRoles.Foreground)
		apply(&in.LocalRoles.Background)
		apply(&in.LocalRoles.ComputerUse)
		apply(&in.LocalRoles.Grounder)
		apply(&in.LocalRoles.Decision)
	}
	return in
}

// oauthProviderForBotRole resolves one role's provider row on this computer
// and materializes its current grant from the credential store. Only an OAuth
// managed login returns ok; plain API-key rows stay untouched.
func (a *App) oauthProviderForBotRole(name string) (corelib.MaclawLLMProvider, bool) {
	for _, provider := range a.GetMaclawLLMProviders().Providers {
		if !corelib.MaclawLLMProviderNameEqual(provider.Name, name) {
			continue
		}
		if !normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() {
			return corelib.MaclawLLMProvider{}, false
		}
		return a.applyStoredOAuthCredential(provider), true
	}
	return corelib.MaclawLLMProvider{}, false
}

// DesktopProxyMode is the network route of this user's cloud desktop:
// "direct" (everything from the desktop host), "smart" (mainland sites
// direct, the rest proxied), "proxy" (everything through the overseas
// proxy), "custom" (everything through the proxy server in ProxyURL) and
// "relay" (everything out through the person's MaClaw machine). Locked
// means the tenant administrator fixed it and the user cannot change it.
type DesktopProxyMode struct {
	// Mode is the legacy mode string Hub still reports.
	Mode string `json:"mode"`
	// Route is the route in effect for the account.
	Route string `json:"route"`
	// UserRoute is the account's own choice. Empty or "default" means the
	// account follows the tenant default.
	UserRoute string `json:"user_route"`
	// UserMode is the legacy spelling of UserRoute.
	UserMode string `json:"user_mode"`
	// TenantDefault is the route the tenant fixed as the default.
	TenantDefault string `json:"tenant_default"`
	// EffectiveRoute is the route in effect right now. It differs from
	// Route while the person's machine is not running: the desktop falls
	// back to the configuration below the relay route.
	EffectiveRoute string `json:"effective_route"`
	// ProxyURL is the proxy server the account configured for the custom
	// route. It stays visible while another route is in effect.
	ProxyURL string `json:"proxy_url"`
	// EffectiveProxyURL is the proxy server in effect right now.
	EffectiveProxyURL string `json:"effective_proxy_url"`
	Locked            bool   `json:"locked"`
	Applied           bool   `json:"applied"`
	Warning           string `json:"warning,omitempty"`
	// Intranet means the desktop is one the user installed. Its traffic
	// leaves from that machine, so it picks its route here as well.
	Intranet bool `json:"intranet,omitempty"`
}

// GetDesktopProxyMode reads this user's desktop network mode from Hub.
func (a *App) GetDesktopProxyMode() (*DesktopProxyMode, error) {
	var out DesktopProxyMode
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/desktop-proxy-mode", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.Mode) == "" {
		out.Mode = "smart"
	}
	// A Hub that only reports the legacy mode still tells the GUI which
	// route is in effect.
	if strings.TrimSpace(out.Route) == "" {
		out.Route = strings.TrimSpace(out.Mode)
	}
	// The route in effect right now. An older Hub does not report it, and
	// the route it chose is the one in effect then.
	if strings.TrimSpace(out.EffectiveRoute) == "" {
		out.EffectiveRoute = strings.TrimSpace(out.Route)
	}
	return &out, nil
}

// SaveDesktopProxyMode switches this user's desktop network route. It applies
// to the running desktop without a restart. The proxy server belongs to the
// custom route only; the other routes carry no URL.
func (a *App) SaveDesktopProxyMode(route string, proxyURL string) (*DesktopProxyMode, error) {
	var out DesktopProxyMode
	if err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/desktop-proxy-mode", map[string]string{
		"route":     strings.TrimSpace(route),
		"proxy_url": strings.TrimSpace(proxyURL),
	}, &out, 30*time.Second); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.Mode) == "" {
		out.Mode = "smart"
	}
	if strings.TrimSpace(out.Route) == "" {
		out.Route = strings.TrimSpace(out.Mode)
	}
	if strings.TrimSpace(out.EffectiveRoute) == "" {
		out.EffectiveRoute = strings.TrimSpace(out.Route)
	}
	return &out, nil
}

// BotNetwork is one MBot's network route: the route it picked for itself,
// the route in effect for it right now and the account route it falls back
// to. An empty Route or "default" means the bot follows the account.
type BotNetwork struct {
	// BotID is the bot this route belongs to.
	BotID string `json:"bot_id"`
	// Route is this bot's own choice.
	Route string `json:"route"`
	// ProxyURL is the proxy server of the custom route.
	ProxyURL string `json:"proxy_url"`
	// EffectiveRoute is the route in effect for this bot right now.
	EffectiveRoute string `json:"effective_route"`
	// EffectiveProxyURL is the proxy server in effect for this bot.
	EffectiveProxyURL string `json:"effective_proxy_url"`
	// SharedDesktop means this bot drives the account's one desktop, so
	// its traffic leaves with that desktop's. Such a bot cannot have a
	// route of its own.
	SharedDesktop bool `json:"shared_desktop,omitempty"`
	// Reason names why this bot's own route is not in effect, for the
	// GUI to say in the person's language.
	Reason string `json:"reason,omitempty"`
	// AccountRoute is the route the account uses.
	AccountRoute string `json:"account_route"`
	// TenantDefault is the route the tenant fixed as the default.
	TenantDefault string `json:"tenant_default"`
	Locked        bool   `json:"locked"`
	Applied       bool   `json:"applied"`
	Warning       string `json:"warning,omitempty"`
	// Intranet means the bot runs on a desktop the user installed.
	Intranet bool `json:"intranet,omitempty"`
}

// GetBotNetwork reads one MBot's network route from Hub.
func (a *App) GetBotNetwork(botID string) (*BotNetwork, error) {
	var out BotNetwork
	if err := a.desktopBotCall(context.Background(), http.MethodGet, botNetworkPath(botID), nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

// SaveBotNetwork switches one MBot's network route. It applies to the running
// desktop without a restart. The proxy server belongs to the custom route
// only; the other routes carry no URL.
func (a *App) SaveBotNetwork(botID string, route string, proxyURL string) (*BotNetwork, error) {
	var out BotNetwork
	body := map[string]string{
		"route":     strings.TrimSpace(route),
		"proxy_url": strings.TrimSpace(proxyURL),
	}
	if err := a.desktopBotCall(context.Background(), http.MethodPut, botNetworkPath(botID), body, &out, 30*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

// botNetworkPath is the Hub endpoint of one bot's own network route.
func botNetworkPath(botID string) string {
	return "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/network"
}

// DesktopComputerInfo drives the Settings dialog's "电脑" tab.
// ActiveRuns counts bot turns this client has in flight on the computer
// that restart and reset will touch. A cloud bot's task does not count
// while the tab is the local machine, and the other way around.
// Waiting-for-answer runs are over and are not counted.
type DesktopComputerInfo struct {
	RestartAllowed bool `json:"restart_allowed"`
	ResetAllowed   bool `json:"reset_allowed"`
	ActiveRuns     int  `json:"active_runs"`
	// Intranet is true when this desktop is a desktopd the user installed
	// from these settings. It is their machine, not the cloud computer.
	Intranet bool `json:"intranet"`
}

// DesktopComputerResult is one restart or reset. Busy means the server
// refused because a bot is still working; the UI may retry with force.
type DesktopComputerResult struct {
	OK      bool   `json:"ok"`
	Busy    bool   `json:"busy"`
	Action  string `json:"action,omitempty"`
	Status  string `json:"status,omitempty"`
	Backup  string `json:"backup,omitempty"`
	Message string `json:"message,omitempty"`
}

func countActiveDesktopRuns() int {
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	n := 0
	for _, run := range activeDesktopRuns {
		if run != nil && !run.WaitingForUser {
			n++
		}
	}
	return n
}

// desktopComputerNode is the computer the settings tab will restart.
// An empty id is the cloud computer. known is false when the local
// machine cannot be named, so the caller counts every in-flight run
// instead of warning about the wrong bots.
func (a *App) desktopComputerNode(intranet bool) (string, bool) {
	if !intranet {
		return "", true
	}
	if a == nil {
		return "", false
	}
	view, err := a.ListDesktopNodes()
	if err != nil || view == nil {
		return "", false
	}
	for _, node := range view.Nodes {
		if !node.Active {
			continue
		}
		if id := strings.TrimSpace(node.NodeID); id != "" {
			return id, true
		}
	}
	return "", false
}

// desktopRunsOnThisComputer counts live turns whose bot uses computerNode.
// An empty computerNode is the cloud computer. A bot missing from botNode
// is left out: its computer is not known, so it is not this restart.
func desktopRunsOnThisComputer(runs map[string]*ActiveDesktopRun, botNode map[string]string, computerNode string) int {
	computerNode = strings.TrimSpace(computerNode)
	n := 0
	for _, run := range runs {
		if run == nil || run.WaitingForUser {
			continue
		}
		node, ok := botNode[strings.TrimSpace(run.BotID)]
		if !ok || strings.TrimSpace(node) != computerNode {
			continue
		}
		n++
	}
	return n
}

// countRunsOnThisComputer is the restart warning for the computer the
// settings tab is showing. When that computer or the bot list cannot be
// read, every in-flight run is counted so a busy computer is not shown as idle.
func (a *App) countRunsOnThisComputer(intranet bool) int {
	computerNode, known := a.desktopComputerNode(intranet)
	if !known {
		return countActiveDesktopRuns()
	}
	bots, err := a.ListDesktopBots()
	if err != nil {
		return countActiveDesktopRuns()
	}
	nodes := make(map[string]string, len(bots))
	for _, bot := range bots {
		nodes[strings.TrimSpace(bot.ID)] = strings.TrimSpace(bot.NodeID)
	}
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	return desktopRunsOnThisComputer(activeDesktopRuns, nodes, computerNode)
}

// GetDesktopComputer reads what this user may do with the computer their
// settings tab restarts: the installed machine when one is active, otherwise
// the cloud computer.
func (a *App) GetDesktopComputer() (*DesktopComputerInfo, error) {
	var out DesktopComputerInfo
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/desktop-computer", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	out.ActiveRuns = a.countRunsOnThisComputer(out.Intranet)
	return &out, nil
}

// RestartDesktopComputer restarts this user's cloud computer (the container
// shared by the owner and all of their bots). Logins are written back first.
func (a *App) RestartDesktopComputer(force bool) (*DesktopComputerResult, error) {
	return a.desktopComputerOp("restart", force, "")
}

// ResetDesktopComputer recreates this user's cloud computer from the current
// system image. kind selects how much is kept: "software" (default) keeps
// website logins/browser data and the home folder and only drops
// self-installed software and system settings; "system" also restores the
// package mounts (/usr, /etc, dpkg, apt) to the image; "factory" also removes
// the website logins and the home folder. An empty kind is software.
func (a *App) ResetDesktopComputer(force bool, kind string) (*DesktopComputerResult, error) {
	return a.desktopComputerOp("reset", force, kind)
}

func (a *App) desktopComputerOp(action string, force bool, kind string) (*DesktopComputerResult, error) {
	var out DesktopComputerResult
	body := map[string]any{"force": force}
	if action == "reset" {
		body["kind"] = kind
	}
	status, err := a.desktopBotExchange(context.Background(), http.MethodPost, "/api/v1/bots/desktop-computer/"+action, body, &out, 11*time.Minute, nil)
	if status == http.StatusConflict {
		return &DesktopComputerResult{Busy: true, Action: action}, nil
	}
	if err != nil {
		return nil, err
	}
	out.OK = true
	out.Action = action
	return &out, nil
}

// ActiveDesktopRun is one cloud-desktop turn this client has in flight.
//
// Identity reaches the run, not the bot. A bot can have several runs live at
// once: neither the service ingress nor this client serialises turns, so a
// table keyed only by bot id would let a later registration overwrite an
// earlier one and let that earlier turn's unregister clear the wrong entry.
// Every lookup and every removal therefore names bot and run together.
type ActiveDesktopRun struct {
	BotID      string    `json:"bot_id"`
	RunID      string    `json:"run_id"`
	RequestID  string    `json:"request_id"`
	SessionKey string    `json:"session_key"`
	TaskText   string    `json:"task_text"`
	Phase      string    `json:"phase"`
	StartedAt  time.Time `json:"started_at"`
	// WaitingForUser means the run reached its terminal state because the
	// worker asked this person something. Outwardly it looks like a paused
	// task, but the run is over: the answer arrives as the next turn and is
	// rebuilt from session state. Input aimed at it must not be treated as a
	// supplement to something still running.
	WaitingForUser bool `json:"waiting_for_user"`
}

// desktopRunSeparator joins bot and run into one map key. It cannot occur in
// either identifier, so the parts stay recoverable and no run can impersonate
// another by containing the delimiter.
const desktopRunSeparator = "\x00"

var (
	activeDesktopRunsMu sync.Mutex
	activeDesktopRuns   = make(map[string]*ActiveDesktopRun)
	// shownDesktopRuns is a delivery currently inside the frontend-confirm
	// window. It is not an ack: only the frontend may ack after writing the
	// result into the transcript. If that confirmation never arrives the mark
	// ages out and a later pull offers the result again.
	shownDesktopRuns = map[string]time.Time{}
	ackedDesktopRuns = map[string]struct{}{}
	// shownDesktopDeliveryPayloads is the exact event payload prepared for an
	// unacked delivery. Re-emission must reuse it: the first preparation may
	// already have written attachment bytes to disk, and preparing copies on
	// every retry would fill the bot-files folder while the frontend is still
	// unable to confirm persistence.
	shownDesktopDeliveryPayloads = map[string]shownDesktopDeliveryPayload{}
)

func desktopRunKey(botID, runID string) string {
	return strings.TrimSpace(botID) + desktopRunSeparator + strings.TrimSpace(runID)
}

type shownDesktopDeliveryPayload struct {
	Fingerprint string
	Payload     string
}

// desktopDeliveryFingerprint separates two different terminal payloads that
// happen to share a run id in tests or in a rebuilt Hub. The owner is part of
// it because the session key in the prepared event is owner-specific.
func desktopDeliveryFingerprint(owner string, item desktopBotDelivery) string {
	raw, err := json.Marshal(item)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(strings.TrimSpace(owner)+desktopRunSeparator), raw...))
	return hex.EncodeToString(sum[:])
}

// registerActiveDesktopRun records a turn that has been sent and accepted.
func (a *App) registerActiveDesktopRun(botID, requestID, sessionKey, text, phase string) *ActiveDesktopRun {
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	// Before Hub answers with a run id the request id is the only handle we
	// have, so it stands in until setActiveDesktopRunID replaces it. It is
	// unique per send, which keeps concurrent turns apart in the meantime.
	run := &ActiveDesktopRun{
		BotID:      botID,
		RunID:      "",
		RequestID:  requestID,
		SessionKey: sessionKey,
		TaskText:   text,
		Phase:      phase,
		StartedAt:  time.Now(),
	}
	activeDesktopRuns[desktopRunKey(botID, requestID)] = run
	return run
}

// A stop belongs to the requests that were already in flight, not to the bot.
// The chat admit and a schedule can overlap. One of them returning without a
// run id must not forget a stop that still belongs to the other.
//
// live counts beginAdmitRequest calls still open for that request.
// relayDesktopBotWhenFree and the relay inside it share the count, so a busy
// refusal does not drop the stop before the same request is sent again.
// want is a stop for one request id that was already underway. A stop said
// while nothing is underway is not kept for whatever starts later.
// sent is a cancel already posted for that run, so naming the run and
// arming the stop do not both call Hub.
var (
	desktopAdmitCancelMu   sync.Mutex
	desktopAdmitLive       = map[string]map[string]int{}
	desktopAdmitWant       = map[string]map[string]struct{}{}
	desktopAdmitPause      = map[string]map[string]string{}
	desktopAdmitCancelSent = map[string]struct{}{}
)

func beginAdmitRequest(botID, requestID string) {
	botID = strings.TrimSpace(botID)
	requestID = strings.TrimSpace(requestID)
	if botID == "" {
		return
	}
	desktopAdmitCancelMu.Lock()
	defer desktopAdmitCancelMu.Unlock()
	byBot := desktopAdmitLive[botID]
	if byBot == nil {
		byBot = map[string]int{}
		desktopAdmitLive[botID] = byBot
	}
	byBot[requestID]++
}

func endAdmitRequest(botID, requestID string) {
	botID = strings.TrimSpace(botID)
	requestID = strings.TrimSpace(requestID)
	if botID == "" {
		return
	}
	desktopAdmitCancelMu.Lock()
	defer desktopAdmitCancelMu.Unlock()
	byBot := desktopAdmitLive[botID]
	if byBot == nil {
		return
	}
	depth := byBot[requestID]
	if depth > 1 {
		byBot[requestID] = depth - 1
		return
	}
	delete(byBot, requestID)
	if len(byBot) == 0 {
		delete(desktopAdmitLive, botID)
	}
	if want := desktopAdmitWant[botID]; want != nil {
		delete(want, requestID)
		if len(want) == 0 {
			delete(desktopAdmitWant, botID)
		}
	}
}

func noteAdmitWantLocked(botID, requestID string) {
	want := desktopAdmitWant[botID]
	if want == nil {
		want = map[string]struct{}{}
		desktopAdmitWant[botID] = want
	}
	want[requestID] = struct{}{}
}

func takeAdmitCancel(botID, requestID string) bool {
	botID = strings.TrimSpace(botID)
	requestID = strings.TrimSpace(requestID)
	desktopAdmitCancelMu.Lock()
	defer desktopAdmitCancelMu.Unlock()
	want := desktopAdmitWant[botID]
	if want == nil {
		return false
	}
	if _, ok := want[requestID]; !ok {
		return false
	}
	delete(want, requestID)
	if len(want) == 0 {
		delete(desktopAdmitWant, botID)
	}
	return true
}

func resetDesktopAdmitCancel() {
	desktopAdmitCancelMu.Lock()
	desktopAdmitLive = map[string]map[string]int{}
	desktopAdmitWant = map[string]map[string]struct{}{}
	desktopAdmitPause = map[string]map[string]string{}
	desktopAdmitCancelSent = map[string]struct{}{}
	desktopAdmitCancelMu.Unlock()
}

// desktopAdmitPlaceholderIDs lists request ids already registered for this
// bot, including a turn Hub has not named. The schedule does not register, so
// its empty request id is not a placeholder here.
func desktopAdmitPlaceholderIDs(botID string) []string {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil
	}
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	prefix := botID + desktopRunSeparator
	seen := map[string]struct{}{}
	var ids []string
	for key, run := range activeDesktopRuns {
		if !strings.HasPrefix(key, prefix) || run == nil {
			continue
		}
		id := strings.TrimSpace(run.RequestID)
		// A named run is cancelled from the active list. Remembering its
		// request as well would stick a stop to a turn that has already
		// been named, including one that has already finished.
		if id == "" || strings.TrimSpace(run.RunID) != "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// ArmDesktopBotAdmitCancel remembers that the admits already underway for
// this bot should stop as soon as Hub names them. A run that already has an
// id is cancelled now. The page does not poll for the id: the admit call
// itself can take the whole 45-minute budget, and the page may be gone
// before that returns.
func (a *App) ArmDesktopBotAdmitCancel(botID string) error {
	if a == nil {
		return fmt.Errorf("AI assistant backend is unavailable")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return fmt.Errorf("bot id is required")
	}
	// Placeholders use the run lock. Naming a run takes that lock and then
	// the admit lock, so this side must not hold the admit lock across the
	// placeholder read.
	placeholders := desktopAdmitPlaceholderIDs(botID)
	desktopAdmitCancelMu.Lock()
	for id, depth := range desktopAdmitLive[botID] {
		if depth > 0 {
			noteAdmitWantLocked(botID, id)
		}
	}
	for _, id := range placeholders {
		noteAdmitWantLocked(botID, id)
	}
	desktopAdmitCancelMu.Unlock()

	runs := a.GetActiveDesktopRuns(botID)
	if len(runs) == 0 {
		return nil
	}
	// Named runs are cancelled here. A request that is still waiting for its
	// id keeps its mark. This stop does not move on to whatever starts next.
	var first error
	for _, run := range runs {
		if run == nil {
			continue
		}
		if err := a.cancelAdmittedRunOnce(botID, run.RunID); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// cancelAdmittedRunOnce posts Hub's cancel for this run a single time.
// A failed post forgets that it was sent, so a later stop can try again.
func (a *App) cancelAdmittedRunOnce(botID, runID string) error {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	if botID == "" || runID == "" {
		return nil
	}
	key := desktopRunKey(botID, runID)
	desktopAdmitCancelMu.Lock()
	if _, ok := desktopAdmitCancelSent[key]; ok {
		desktopAdmitCancelMu.Unlock()
		return nil
	}
	desktopAdmitCancelSent[key] = struct{}{}
	desktopAdmitCancelMu.Unlock()
	if err := a.CancelDesktopBotRun(botID, runID); err != nil {
		desktopAdmitCancelMu.Lock()
		delete(desktopAdmitCancelSent, key)
		desktopAdmitCancelMu.Unlock()
		botlog.Write(botID, "gui.admit_cancel", err, "run", runID)
		return err
	}
	// A schedule never registers a local run, so nothing else will drop this
	// mark. A chat run stays marked until it is unregistered, which is what
	// keeps a second stop from posting again while that turn is still open.
	if !desktopRunStillTracked(botID, runID) {
		forgetAdmitCancelSent(key)
	}
	return nil
}

func desktopRunStillTracked(botID, runID string) bool {
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	_, ok := activeDesktopRuns[desktopRunKey(botID, runID)]
	return ok
}

func forgetAdmitCancelSent(keys ...string) {
	if len(keys) == 0 {
		return
	}
	desktopAdmitCancelMu.Lock()
	defer desktopAdmitCancelMu.Unlock()
	for _, key := range keys {
		delete(desktopAdmitCancelSent, key)
	}
}

// nameAdmittedDesktopRun records the run id and, when this request was
// already stopped, cancels that run before the page waits on it.
func (a *App) nameAdmittedDesktopRun(botID, requestID, runID string) error {
	// Mark the outbox admitted before re-keying the active-run entry.
	// setActiveDesktopRunID drops the requestID placeholder; if MarkAdmitted
	// ran after that, a concurrent Relaunch could briefly see "not in flight"
	// and "still queued" and start a second finish on the same turn.
	a.desktopBotOutboxMarkAdmitted(botID, requestID)
	a.setActiveDesktopRunID(botID, requestID, runID)
	if !takeAdmitCancel(botID, requestID) {
		return nil
	}
	return a.cancelAdmittedRunOnce(botID, runID)
}

func takeAdmitPause(botID, requestID string) (string, bool) {
	botID = strings.TrimSpace(botID)
	requestID = strings.TrimSpace(requestID)
	desktopAdmitCancelMu.Lock()
	defer desktopAdmitCancelMu.Unlock()
	byBot := desktopAdmitPause[botID]
	if byBot == nil {
		return "", false
	}
	reason, ok := byBot[requestID]
	if !ok {
		return "", false
	}
	delete(byBot, requestID)
	if len(byBot) == 0 {
		delete(desktopAdmitPause, botID)
	}
	if strings.TrimSpace(reason) == "" {
		reason = "pause"
	}
	return reason, true
}

// ArmDesktopBotAdmitPause queues a pause for an admit that has not named
// its run yet. The pause is applied when the run id arrives.
func (a *App) ArmDesktopBotAdmitPause(botID, reason string) error {
	if a == nil {
		return fmt.Errorf("AI assistant backend is unavailable")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return fmt.Errorf("bot id is required")
	}
	if strings.TrimSpace(reason) == "" {
		reason = "pause"
	}
	placeholders := desktopAdmitPlaceholderIDs(botID)
	desktopAdmitCancelMu.Lock()
	defer desktopAdmitCancelMu.Unlock()
	byBot := desktopAdmitPause[botID]
	if byBot == nil {
		byBot = map[string]string{}
		desktopAdmitPause[botID] = byBot
	}
	for id, depth := range desktopAdmitLive[botID] {
		if depth > 0 {
			byBot[id] = reason
		}
	}
	for _, id := range placeholders {
		byBot[id] = reason
	}
	return nil
}

// setActiveDesktopRunID swaps the request-id placeholder for the real run id
// once the admit response names it. Until then the entry stays reachable by
// request id and invisible to run-keyed lookups.
func (a *App) setActiveDesktopRunID(botID, requestID, runID string) {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	if botID == "" || runID == "" {
		return
	}
	activeDesktopRunsMu.Lock()
	placeholder := desktopRunKey(botID, requestID)
	run, exists := activeDesktopRuns[placeholder]
	if !exists || run == nil {
		activeDesktopRunsMu.Unlock()
		return
	}
	delete(activeDesktopRuns, placeholder)
	run.RunID = runID
	activeDesktopRuns[desktopRunKey(botID, runID)] = run
	activeDesktopRunsMu.Unlock()
	requestID = strings.TrimSpace(requestID)
	if a != nil && requestID != "" {
		a.publishDesktopRunState(botID, requestID, runID, "running")
	}
}

func unregisterActiveDesktopRun(botID, requestID, runID string) {
	keys := []string{desktopRunKey(botID, runID)}
	if strings.TrimSpace(requestID) != "" {
		keys = append(keys, desktopRunKey(botID, requestID))
	}
	activeDesktopRunsMu.Lock()
	for _, key := range keys {
		if key == desktopRunSeparator {
			continue
		}
		delete(activeDesktopRuns, key)
	}
	activeDesktopRunsMu.Unlock()
	// The run is gone. A later admit may reuse nothing, but the sent-cancel
	// mark must not keep a recycled id from being cancelled.
	forgetAdmitCancelSent(keys...)
}

// GetActiveDesktopRuns lists every cloud-desktop turn still believed to be
// running, newest first.
//
// Entries whose run id has not arrived yet are left out: they carry no
// delivery address, and offering one as a supplement target would either fail
// opaquely server-side or invite guessing, both of which the fail-safe rule
// (§3.1f 保守) forbids. They become visible the moment setActiveDesktopRunID
// re-keys them.
//
// More than one is normal. Callers that cannot tell which run a message is
// about must ask the person rather than pick one: routing their words into the
// wrong run cannot be undone once they are part of that run's context.
func (a *App) GetActiveDesktopRuns(botID string) []*ActiveDesktopRun {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil
	}
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	out := make([]*ActiveDesktopRun, 0, len(activeDesktopRuns))
	for key, run := range activeDesktopRuns {
		prefix := botID + desktopRunSeparator
		if !strings.HasPrefix(key, prefix) || run == nil {
			continue
		}
		if strings.TrimSpace(run.RunID) == "" {
			continue
		}
		copied := *run
		out = append(out, &copied)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// DesktopBotSupplementReceipt tells the caller what became of one message it
// offered as supplementary input. Stage never claims more than happened: until
// the loop reports consumption we say queued, and when no run could take it we
// say so plainly.
type DesktopBotSupplementReceipt struct {
	Accepted     bool     `json:"accepted"`
	RunID        string   `json:"run_id,omitempty"`
	Stage        string   `json:"stage"` // queued | no_active_run | waiting_for_user | ambiguous
	Message      string   `json:"message"`
	SupplementID string   `json:"supplement_id,omitempty"`
	Candidates   []string `json:"candidates,omitempty"`
}

const (
	desktopBotSupplementQueued         = "queued"
	desktopBotSupplementNoActiveRun    = "no_active_run"
	desktopBotSupplementWaitingForUser = "waiting_for_user"
	desktopBotSupplementAmbiguous      = "ambiguous"
)

// AppendDesktopBotSupplement offers one message to a cloud-desktop turn that is
// still running, naming the run explicitly.
//
// Routing is never guessed from the bot alone. When the message names no run
// and more than one is live, the caller gets candidates back and must ask the
// person which turn they meant: delivering words into the wrong run is not
// recoverable once they are in its context.
func (a *App) AppendDesktopBotSupplement(botID, runID, supplement string) (*DesktopBotSupplementReceipt, error) {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	supplement = strings.TrimSpace(supplement)
	if botID == "" || supplement == "" {
		return nil, fmt.Errorf("bot id and supplement are required")
	}
	lang := a.GetCurrentLanguage()
	// Defense in depth for the §3.1f kill switch: the classifier already
	// short-circuits, so a direct call here means someone bypassed it. Saying
	// the channel is closed keeps the caller from learning a run id from this
	// path while the feature is off.
	if desktopSupplementDisabled() {
		botlog.Write(botID, "gui.supplement_classified", nil, "stage", desktopBotSupplementNoActiveRun, "disabled", "true")
		return &DesktopBotSupplementReceipt{Stage: desktopBotSupplementNoActiveRun, Message: desktopSupplementClosedMessage(lang)}, nil
	}
	runs := a.GetActiveDesktopRuns(botID)
	if len(runs) == 0 {
		botlog.Write(botID, "gui.supplement_classified", nil, "stage", desktopBotSupplementNoActiveRun)
		return &DesktopBotSupplementReceipt{Stage: desktopBotSupplementNoActiveRun, Message: desktopSupplementNoRunMessage(lang)}, nil
	}
	var target *ActiveDesktopRun
	if runID != "" {
		for _, run := range runs {
			if run.RunID == runID {
				target = run
				break
			}
		}
	} else if len(runs) == 1 {
		target = runs[0]
	} else {
		candidates := make([]string, 0, len(runs))
		for _, run := range runs {
			candidates = append(candidates, run.RunID)
		}
		botlog.Write(botID, "gui.supplement_classified", nil, "stage", desktopBotSupplementAmbiguous, "candidates", strconv.Itoa(len(candidates)))
		return &DesktopBotSupplementReceipt{Stage: desktopBotSupplementAmbiguous, Candidates: candidates, Message: desktopSupplementAmbiguousMessage(lang)}, nil
	}
	if target == nil {
		return &DesktopBotSupplementReceipt{Stage: desktopBotSupplementNoActiveRun, Message: desktopSupplementFinishedMessage(lang)}, nil
	}
	// A run that stopped to ask a question is finished, not paused. Its answer
	// must travel as the next ordinary turn, which already knows how to rebuild
	// the question from session state; routing it here would drop it.
	if target.WaitingForUser {
		botlog.Write(botID, "gui.supplement_classified", nil, "stage", desktopBotSupplementWaitingForUser, "run", target.RunID)
		return &DesktopBotSupplementReceipt{Stage: desktopBotSupplementWaitingForUser, RunID: target.RunID, Message: desktopSupplementWaitingMessage(lang)}, nil
	}
	sent, err := a.postDesktopBotSupplement(botID, target.RunID, supplement)
	if err != nil {
		return nil, err
	}
	botlog.Write(botID, "gui.supplement_dispatched", nil, "run", target.RunID, "supplement", sent.SupplementID)
	// No stock sentence: the GUI writes the bot's own line for a steer with
	// WriteDesktopBotAck (kind supplement: the running job and how this
	// changes it), and shows a neutral word only if every model attempt
	// failed. A canned acknowledgement here read as a template reply.
	message := ""
	return &DesktopBotSupplementReceipt{Accepted: true, Stage: desktopBotSupplementQueued, RunID: target.RunID, SupplementID: sent.SupplementID, Message: message}, nil
}

// PersistDesktopBotPreference writes a preference to the user's instance on the
// server.
//
// The copy matters: desktop work is carried out over there, so that is where a
// preference has to live for later tasks to honour it. The local store still
// holds preferences too, because the foreground reading of a message reads
// them here, but it cannot reach the worker.
//
// A single hyphen withdraws. Withdrawal has to travel to the server as well:
// clearing only the local copy would leave the worker honouring a preference
// the person has just taken back, with nothing on screen to explain why.
func (a *App) PersistDesktopBotPreference(botID, content string) error {
	botID = strings.TrimSpace(botID)
	content = strings.TrimSpace(content)
	if botID == "" || content == "" {
		return fmt.Errorf("bot id and preference are required")
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/preference"
	method := http.MethodPost
	if content == "-" {
		method = http.MethodDelete
	}
	if err := a.desktopBotCall(context.Background(), method, path, map[string]string{"content": content}, nil, 20*time.Second); err != nil {
		botlog.Write(botID, "gui.preference_failed", err, "stage", "withdraw", "text_len", strconv.Itoa(len(content)))
		return err
	}
	botlog.Write(botID, "gui.preference_saved", nil, "text_len", strconv.Itoa(len(content)))
	return nil
}

// markDesktopRunWaitingForUser records that the run finished because the worker
// asked a question. The entry stays listed until the turn returns so the UI can
// still describe it, but it no longer accepts supplementary input.
func (a *App) markDesktopRunWaitingForUser(botID, requestID string) {
	botID = strings.TrimSpace(botID)
	requestID = strings.TrimSpace(requestID)
	if botID == "" {
		return
	}
	activeDesktopRunsMu.Lock()
	for key, run := range activeDesktopRuns {
		if run == nil {
			continue
		}
		if strings.HasPrefix(key, botID+desktopRunSeparator) && run.RequestID == requestID {
			run.WaitingForUser = true
			break
		}
	}
	activeDesktopRunsMu.Unlock()
	a.publishDesktopRunDriving(botID)
}

// SubmitDesktopBotInteraction forwards one card decision. The body is the
// card the person saw. This process does not decide that the task is done.
func (a *App) SubmitDesktopBotInteraction(botID, runID, requestID, body string) (string, error) {
	var payload map[string]any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return "", err
	}
	for _, key := range []string{"user_id", "tenant_id", "authenticated", "actor", "done", "granted", "resume"} {
		delete(payload, key)
	}
	var out map[string]any
	path := "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/runs/" + url.PathEscape(strings.TrimSpace(runID)) + "/interactions/" + url.PathEscape(strings.TrimSpace(requestID)) + "/decision"
	if err := a.desktopBotCall(context.Background(), http.MethodPost, path, payload, &out, 20*time.Second); err != nil {
		return "", err
	}
	out["done"] = false
	raw, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// OpenDesktopBotInteraction attaches the existing remote desktop for this
// card's bot. It watches that bot and does not wake a different computer.
// The PR gate does not compile or click this native GUI path.
func (a *App) OpenDesktopBotInteraction(botID, runID, requestID, leaseID, capturedAt string) (*DesktopBotWatch, error) {
	botID = strings.TrimSpace(botID)
	var out struct {
		BotID string `json:"bot_id"`
		Wake  bool   `json:"wake"`
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/runs/" + url.PathEscape(strings.TrimSpace(runID)) + "/interactions/" + url.PathEscape(strings.TrimSpace(requestID)) + "/desktop"
	body := map[string]string{"bot_id": botID, "lease_id": strings.TrimSpace(leaseID), "captured_at": strings.TrimSpace(capturedAt)}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, path, body, &out, 20*time.Second); err != nil {
		return nil, err
	}
	if out.Wake || strings.TrimSpace(out.BotID) != botID {
		return nil, fmt.Errorf("this screenshot belongs to a different computer")
	}
	watch, err := a.WatchDesktopBot(botID, 0)
	if err != nil {
		return nil, err
	}
	if _, err := a.SetDesktopBotControl(botID, true); err != nil {
		return nil, err
	}
	return watch, nil
}

// GetChatCardShot reads the captured screenshot for one card.
func (a *App) GetChatCardShot(botID, runID, requestID string) (*DesktopBotImage, error) {
	var out DesktopBotImage
	path := "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/runs/" + url.PathEscape(strings.TrimSpace(runID)) + "/interactions/" + url.PathEscape(strings.TrimSpace(requestID)) + "/shot"
	if err := a.desktopBotCall(context.Background(), http.MethodGet, path, nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.Data) == "" {
		return nil, fmt.Errorf("screenshot is not on this task")
	}
	return &out, nil
}

// postDesktopBotSupplement forwards one supplement to Hub for the named run.
func (a *App) postDesktopBotSupplement(botID, runID, supplement string) (*desktopRunSupplementAck, error) {
	var out desktopRunSupplementAck
	path := "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/runs/" + url.PathEscape(strings.TrimSpace(runID)) + "/supplement"
	if err := a.desktopBotCall(context.Background(), http.MethodPost, path, map[string]string{"content": supplement}, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

type desktopRunSupplementAck struct {
	SupplementID string `json:"supplement_id"`
	Accepted     bool   `json:"accepted"`
	State        string `json:"state"`
	Detail       string `json:"detail"`
}

// DesktopSupplementState is one supplement's terminal state as the server
// recorded it. Content carries the original words only so the UI can offer
// them again when the run ended before they were used; it must never reach a
// log or a durable store from here.
type DesktopSupplementState struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Content string `json:"content,omitempty"`
}

// GetDesktopBotSupplements reports the final state of the supplements recorded
// for one run. This is the pull half of invariant I4: the push arrives on the
// run's terminal event, but a UI that loads afterwards has no event to catch,
// so it asks instead. A run whose supplements never existed answers an empty
// list, not an error.
func (a *App) GetDesktopBotSupplements(botID, runID string) ([]DesktopSupplementState, error) {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	if botID == "" || runID == "" {
		return nil, fmt.Errorf("bot id and run id are required")
	}
	var out struct {
		Items []DesktopSupplementState `json:"items"`
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/runs/" + url.PathEscape(runID) + "/supplements"
	if err := a.desktopBotCall(context.Background(), http.MethodGet, path, nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// reportDesktopSupplementState pushes one finished run's supplement outcomes
// to the UI. Best effort: if the report fails the receipts stay at their last
// known state rather than inventing one, and the pull binding can still be
// asked later. Only items with a final state are sent — a queued item in a
// finished run is already impossible server-side.
func (a *App) reportDesktopSupplementState(botID, sessionKey, runID string) {
	items, err := a.GetDesktopBotSupplements(botID, runID)
	if err != nil {
		botlog.Write(botID, "gui.supplement_state_failed", err, "run", runID)
		return
	}
	final := make([]DesktopSupplementState, 0, len(items))
	for _, item := range items {
		if item.State != "queued" {
			final = append(final, item)
		}
	}
	if len(final) == 0 {
		return
	}
	a.emitEvent("desktop-bot-supplement-state", map[string]any{
		"bot_id":      botID,
		"session_key": sessionKey,
		"run_id":      runID,
		"items":       final,
	})
}

// desktopBotSyncSettleShouldAdmit reports whether a sync settle (no Hub
// RunID) carried a real delivery the page should treat as admitted. An
// empty or filler body is deleted as invisible — admitting it would leave
// the person with no bubble and no retry.
func desktopBotSyncSettleShouldAdmit(resp *IMAgentResponse, result desktopBotRelayResult) bool {
	if resp == nil {
		return false
	}
	if strings.TrimSpace(result.DeliveryID) != "" {
		return true
	}
	if strings.TrimSpace(resp.Error) != "" {
		// A RunError that reached the bubble: the turn ran; "尚未确认送达，
		// 任务还没有执行" would be the wrong sentence.
		return true
	}
	if desktopPersonStillAsked(resp.AskUserQuestion, resp.AskUserSecretName, resp.AskUserOptionsJSON) {
		return true
	}
	if resp.DesktopUserControl || strings.TrimSpace(resp.DesktopAttentionReason) != "" {
		return true
	}
	if len(resp.DesktopFiles) > 0 || len(resp.DesktopShotPaths) > 0 || len(resp.LocalFilePaths) > 0 || len(resp.DesktopAttachmentIDs) > 0 {
		return true
	}
	if spoken := strings.TrimSpace(resp.SendToUser); spoken != "" {
		return true
	}
	if prose := strings.TrimSpace(resp.Text); prose != "" && !desktopbot.Filler(prose) {
		return true
	}
	return false
}

func (a *App) finishDesktopBotTask(requestID, sessionKey, botID, text, phase string) {
	run := a.registerActiveDesktopRun(botID, requestID, sessionKey, text, phase)
	a.publishDesktopRunDriving(botID)
	// Running is published only once Hub names a run. An empty id here is the
	// placeholder, and writing it as running/done makes a settled chat look
	// like work that started and finished.
	// The run id has to be read inside the closure. A bare defer would freeze
	// the value it had when armed, which is the empty placeholder, because Hub
	// only names the run later; the entry would then be re-keyed under the real
	// id and never removed, and every finished run would go on being offered as
	// a supplement target.
	defer func() {
		runID := strings.TrimSpace(run.RunID)
		unregisterActiveDesktopRun(botID, requestID, runID)
		a.publishDesktopRunDriving(botID)
		if runID != "" {
			a.publishDesktopRunState(botID, requestID, runID, "done")
		}
		clearDesktopContinueSession(requestID)
	}()
	started := time.Now()
	ctx, cancel := context.WithCancel(desktopSurfaceContext())
	defer cancel()
	botlog.Write(botID, "gui.relay_begin", nil, "request_id", requestID, "phase", phase, "text_len", strconv.Itoa(len(text)))
	if desktopBotRelayOverride == nil {
		go a.publishDesktopBotView(ctx, requestID, sessionKey, botID)
	}
	result, err := a.relayDesktopBotWhenFree(ctx, botID, text, phase, requestID, func() {
		a.noteDesktopBotQueued(botID, sessionKey)
	})
	if errors.Is(err, context.Canceled) {
		// The window closed. This surface stops waiting. The server run
		// is not cancelled, and the outbound message stays for the next open.
		botlog.Write(botID, "gui.surface_left", err, "request_id", requestID, "phase", phase)
		return
	}
	resp := &IMAgentResponse{RequestID: requestID, SessionKey: sessionKey, EventScopeID: sessionKey}
	waiting := false
	if err != nil {
		resp.Error = err.Error()
		// The turn never reached an admitted run (run.RunID is still the
		// placeholder): the send failed before Hub could confirm it. Keep it
		// in the outbox as a visible, retryable failure instead of letting the
		// local bubble look like it executed.
		if strings.TrimSpace(run.RunID) == "" {
			a.desktopBotOutboxMarkFailed(requestID, err.Error(), isDesktopBotRetryableErr(err))
		}
		if novnc, ok := a.desktopTimeoutHandoff(botID, err); ok {
			resp.DesktopHandoffURL = novnc
			resp.DesktopUserControl = true
			resp.Error = ""
		} else if novnc, ok := a.desktopFailureKeepsLogin(botID, err); ok {
			resp.DesktopHandoffURL = novnc
			resp.DesktopUserControl = true
		} else {
			a.emitDesktopBotCleared(requestID, sessionKey)
		}
	} else {
		resp.Text = result.Text
		visible := desktopbot.Visible(desktopbot.Turn{Prose: result.Text, SendToUser: result.SendToUser})
		if visible.Bubble && !visible.Failed {
			resp.SendToUser = visible.Sentence
		}
		// Pictures and documents are saved on this machine. The bubble shows
		// those local paths. A file that could not be saved stays an id.
		shots, local, ids := landDesktopBotMedia(botID, result.Images, result.Files)
		// The delivered files themselves used to live only here, as local
		// paths on this computer. A phone watching the same conversation got
		// the text that says a file is attached and no file — it cannot open a
		// path on this disk. They travel as DesktopFiles (same fields as the
		// delivery event), so every client can show the file it holds.
		resp.DesktopFiles = cleanDesktopBotFiles(result.Files)
		saved := append(append([]string{}, shots...), local...)
		resp.Text = localizeDesktopPaths(resp.Text, saved)
		resp.SendToUser = localizeDesktopPaths(resp.SendToUser, saved)
		resp.DesktopShotPaths = shots
		resp.LocalFilePaths = local
		resp.DesktopAttachmentIDs = ids
		resp.DesktopUserControl = result.UserControl
		resp.DesktopAttentionReason = strings.TrimSpace(result.AttentionReason)
		resp.DesktopAskUserTakeover = result.AskUserTakeover
		resp.AskUserInputType = strings.TrimSpace(result.AskUserInputType)
		resp.AskUserSecretName = strings.TrimSpace(result.AskUserSecretName)
		resp.AskUserQuestion = strings.TrimSpace(result.AskUserQuestion)
		resp.AskUserOptionsJSON = strings.TrimSpace(result.AskUserOptionsJSON)
		resp.TaskOutcome = desktopTaskOutcomeOf(result.TaskOutcome)
		if desktopPersonStillAsked(resp.AskUserQuestion, resp.AskUserSecretName, resp.AskUserOptionsJSON) {
			// The run ended to ask this person something. Mark it so a reply is
			// routed back as the next turn instead of being offered to a run
			// that can no longer consume it. A placeholder question is not that ask.
			a.markDesktopRunWaitingForUser(botID, requestID)
			waiting = true
		}
		if result.UserControl || resp.DesktopAttentionReason != "" {
			resp.DesktopHandoffURL = result.NovncURL
		}
		// The run finished. A real error is the failed bubble. A sentence
		// already spoken stays that sentence, and a filler ends with neither.
		if resp.SendToUser == "" {
			runErr := strings.TrimSpace(result.RunError)
			if runErr != "" && !desktopbot.Filler(runErr) {
				resp.Error = runErr
				if !resp.DesktopUserControl && strings.TrimSpace(resp.DesktopAttentionReason) == "" && !desktopPersonStillAsked(resp.AskUserQuestion, resp.AskUserSecretName, resp.AskUserOptionsJSON) {
					if novnc, ok := a.desktopFailureKeepsLogin(botID, fmt.Errorf("%s", runErr)); ok {
						resp.DesktopHandoffURL = novnc
						resp.DesktopUserControl = true
					} else {
						a.emitDesktopBotCleared(requestID, sessionKey)
					}
				}
			}
		}
	}
	if desktopBotResultSink != nil {
		desktopBotResultSink(resp)
	}
	// Show the reply, but do not ack here. EventsEmit is only a one-way handoff
	// to the page; Hub's delivered mark is reserved for the frontend callback
	// after the transcript write. If the listener is absent or the page is
	// reloading, the run stays pending and a later pull offers it again.
	resp.trayTaskName = trayTaskLabelFromCommand(text)
	// The page keeps the run id on the settled bubble, so another client's
	// copy of the same result (delivery or sync) is recognised as this one.
	deliveryID := strings.TrimSpace(run.RunID)
	if deliveryID == "" {
		deliveryID = strings.TrimSpace(result.DeliveryID)
	}
	resp.RunID = deliveryID
	resp.Conversation = strings.TrimSpace(result.Session)
	resp.RoutedVia, resp.RoutedTitle = result.RoutedVia, result.RoutedTitle
	emitted := a.emitAIAssistantResponse(requestID, resp)
	if err == nil && emitted && deliveryID != "" {
		noteDesktopRunShown(botID, deliveryID)
	}
	if err == nil {
		// Async turns already marked admitted in nameAdmittedDesktopRun.
		// Sync settles (no named run) only mark after the reply was handed
		// to the page AND the settle is something the person can see —
		// admitting an empty/filler body first would hide the banner and
		// refuse retry while the bubble is deleted as invisible.
		if strings.TrimSpace(run.RunID) != "" {
			a.desktopBotOutboxMarkAdmitted(botID, requestID) // idempotent
		} else if desktopBotSyncSettleShouldAdmit(resp, result) {
			// EventsEmit handed the reply to the page, or the test sink
			// stood in for that handoff (App.ctx is nil under go test).
			if emitted || desktopBotResultSink != nil {
				a.desktopBotOutboxMarkAdmitted(botID, requestID)
			}
		}
	}
	// The run is terminal now, so the server has already reaped its supplements
	// and their states are final. A turn that ended to ask a question is not:
	// its answer travels as the next ordinary turn, and the queued items may
	// still be consumed by it. Everything else reports here so a receipt the
	// person saw as queued can still turn into applied or missed (invariant
	// I4) without anyone polling.
	if run.RunID != "" && !waiting {
		a.reportDesktopSupplementState(botID, sessionKey, run.RunID)
	}
	botlog.Write(botID, "gui.relay_end", err,
		"request_id", requestID,
		"phase", phase,
		"text_len", strconv.Itoa(len(resp.Text)),
		"images", strconv.Itoa(len(resp.DesktopImages)),
		"shots", strconv.Itoa(len(resp.DesktopShotPaths)),
		"files", strconv.Itoa(len(resp.DesktopFiles)),
		"local_files", strconv.Itoa(len(resp.LocalFilePaths)),
		"handoff", strconv.FormatBool(resp.DesktopHandoffURL != ""),
		"user_control", strconv.FormatBool(resp.DesktopUserControl),
		"attention", resp.DesktopAttentionReason,
		"ask", strconv.FormatBool(resp.AskUserQuestion != "" || resp.AskUserSecretName != ""),
		"dur_ms", strconv.FormatInt(time.Since(started).Milliseconds(), 10),
	)
}

func desktopBotIsBusy(err error) bool {
	return err != nil && strings.Contains(err.Error(), desktopBotBusyMessage)
}

// noteDesktopBotQueued tells the open chat that this job waits for the desktop
// already in use. It does not settle the pending bubble: the later result still
// belongs to that bubble.
func (a *App) noteDesktopBotQueued(botID, sessionKey string) {
	raw, err := json.Marshal(map[string]any{
		"bot_id":      strings.TrimSpace(botID),
		"session_key": sessionKey,
		"waiting":     true,
	})
	if err != nil {
		return
	}
	if desktopBotQueuedSink != nil {
		desktopBotQueuedSink(string(raw))
	}
	if a != nil {
		a.emitEvent("desktop-bot-queued", string(raw))
	}
}

// relayDesktopBotWhenFree sends this job once. A busy refusal waits until this
// bot's task list has no non-terminal admit, then sends the same request
// again. onBusy runs once, the first time the desktop refuses. The wait is not
// inside relayDesktopBot: a caller that never sees the busy sentence must not
// read the task list.
func (a *App) relayDesktopBotWhenFree(ctx context.Context, botID, text, phase, requestID string, onBusy func()) (desktopBotRelayResult, error) {
	// The busy wait stays inside this loop, so the stop has to stay too.
	// The inner relay counts as well: tests call it directly, and a nested
	// return must not be the moment the stop is forgotten. A stubbed relay
	// never names a run and must not touch the mark.
	if desktopBotRelayOverride == nil {
		beginAdmitRequest(botID, requestID)
		defer endAdmitRequest(botID, requestID)
	}
	noted := false
	for {
		result, err := a.relayDesktopBot(ctx, botID, text, phase, requestID)
		if !desktopBotIsBusy(err) {
			return result, err
		}
		if !noted {
			noted = true
			if onBusy != nil {
				onBusy()
			}
		}
		if waitErr := a.waitUntilDesktopFree(ctx, botID); waitErr != nil {
			return desktopBotRelayResult{}, waitErr
		}
	}
}

// waitUntilDesktopFree returns when this bot has room for one more run: Hub
// refused at its per-bot cap, so the job may go as soon as the bot has fewer
// live runs than when it was refused (one of them ended), or none. Hub has
// already refused, so a list that does not show the work yet still waits one
// poll: sending again in the same instant spins. A task-list error is not
// "free". The context ending during the wait must surface as ctx.Err()
// (Canceled / DeadlineExceeded): wrapping it used to mark a window-close as
// a permanent non-retryable failure instead of the surface-left queued path.
func (a *App) waitUntilDesktopFree(ctx context.Context, botID string) error {
	sawPause := false
	refusedAt := -1
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		live, unknown := a.desktopLiveRuns(ctx, botID)
		if !unknown && refusedAt < 0 {
			refusedAt = live
		}
		if sawPause && !unknown && (live == 0 || (refusedAt > 0 && live < refusedAt)) {
			return nil
		}
		if !unknown && live > refusedAt {
			refusedAt = live // another job took the room first: wait for that one too
		}
		sawPause = true
		timer := time.NewTimer(desktopBotBusyPoll)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// desktopUserBusy reads this bot's task list. Each bot has its own desktop, so
// another bot's run does not keep this one waiting. A task-list failure is
// unknown: the caller keeps waiting instead of sending into a desktop that
// may still be busy.
func (a *App) desktopUserBusy(ctx context.Context, botID string) (busy bool, unknown bool) {
	if ctx.Err() != nil {
		return false, true
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false, true
	}
	live, unknown := a.desktopLiveRuns(ctx, botID)
	return live > 0, unknown
}

// desktopLiveRuns counts this bot's non-terminal desktop admits. A task-list
// failure is unknown.
func (a *App) desktopLiveRuns(ctx context.Context, botID string) (live int, unknown bool) {
	if ctx.Err() != nil {
		return 0, true
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return 0, true
	}
	items, err := a.listDesktopBotTasks(ctx, botID)
	if err != nil {
		return 0, true
	}
	for _, item := range items {
		if !desktopTaskTerminal(item.Status) {
			live++
		}
	}
	return live, false
}

func desktopTaskTerminal(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	// paused is MaClawSrv's terminal status for a run that stopped to wait
	// for the person (BR-20261120-8A708E128485). The desktop is free: the
	// answer arrives as the next turn. Leaving it out kept the busy wait
	// spinning until the occurrence was skipped.
	case "succeeded", "paused", "failed", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

// desktopBotWireSchedule is the timer the server decided. This process
// owns the clock, so the relay arms it and does not choose it.
type desktopBotWireSchedule struct {
	Name            string `json:"name"`
	Mode            string `json:"mode"`
	IntervalMinutes int    `json:"interval_minutes"`
	Hour            *int   `json:"hour"`
	Minute          *int   `json:"minute"`
	DayOfWeek       *int   `json:"day_of_week"`
}

type desktopBotDiscuss struct {
	State   string `json:"state"`
	Session string `json:"session"`
	Plan    struct {
		Goal        string   `json:"goal"`
		Constraints []string `json:"constraints"`
		Success     []string `json:"success"`
		Open        []string `json:"open_questions"`
	} `json:"plan"`
}

func (a *App) emitDesktopBotIntake(botID, requestID, kind, ack string, queued, held bool, runID string, discuss *desktopBotDiscuss) {
	if a == nil {
		return
	}
	payload := map[string]any{
		"bot_id":     strings.TrimSpace(botID),
		"request_id": strings.TrimSpace(requestID),
		"kind":       strings.TrimSpace(kind),
		"ack":        strings.TrimSpace(ack),
		"queued":     queued,
		"held":       held,
		"run_id":     strings.TrimSpace(runID),
	}
	if discuss != nil {
		payload["discuss_state"] = strings.TrimSpace(discuss.State)
		payload["discuss_session"] = strings.TrimSpace(discuss.Session)
		payload["plan_goal"] = strings.TrimSpace(discuss.Plan.Goal)
		payload["plan_constraints"] = discuss.Plan.Constraints
		payload["plan_success"] = discuss.Plan.Success
		payload["plan_open"] = discuss.Plan.Open
	}
	a.emitEvent("desktop-bot-intake", payload)
}

// pollDesktopBotQueue waits until Hub has started a parked message or
// dropped it. The run id is empty when the message was answered without
// a desktop run.
func (a *App) pollDesktopBotQueue(ctx context.Context, botID, clientMessageID string) (string, string, error) {
	path := "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/queue/" + url.PathEscape(strings.TrimSpace(clientMessageID))
	for {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		var view struct {
			State   string `json:"state"`
			RunID   string `json:"run_id"`
			Outcome string `json:"outcome"`
		}
		_, err := a.desktopBotExchange(ctx, http.MethodGet, path, nil, &view, 15*time.Second, nil)
		if err == nil {
			switch strings.TrimSpace(view.State) {
			case "running":
				if strings.TrimSpace(view.RunID) != "" {
					return strings.TrimSpace(view.RunID), "", nil
				}
			case "gave_up":
				return "", strings.TrimSpace(view.Outcome), nil
			case "done":
				// Hub's queue-item "done" never carries a RunID (settled
				// control/chat/fold). A RunID here is only from the admit
				// ledger after a queued admit already finished — fetch that
				// result once via waitDesktopBotRun, do not keep polling.
				return strings.TrimSpace(view.RunID), "", nil
			case "missing":
				return "", "", nil
			}
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", "", ctx.Err()
		case <-timer.C:
		}
	}
}

// desktopQueueOutcomeResult turns a queued intent's give-up into the same
// kind of visible terminal turn a run would have produced. The outcome must
// be send_to_user, not prose: prose-only text is intentionally invisible and
// would consume the person's message without telling them it did not run.
func (a *App) desktopQueueOutcomeResult(outcome, requestID string) (desktopBotRelayResult, error) {
	result, err := a.desktopRelayFromWire("", outcome, "", "", "", "", "", "", false, nil, nil, "", false, "awaiting_user")
	result.DeliveryID = strings.TrimSpace(requestID)
	return result, err
}

func (a *App) relayDesktopBot(ctx context.Context, botID, text, phase, requestID string) (desktopBotRelayResult, error) {
	if desktopBotRelayOverride != nil {
		return desktopBotRelayOverride(ctx, botID, text, phase)
	}
	beginAdmitRequest(botID, requestID)
	defer endAdmitRequest(botID, requestID)
	var out struct {
		Text               string            `json:"text"`
		SendToUser         string            `json:"send_to_user"`
		NovncURL           string            `json:"novnc_url"`
		Handoff            bool              `json:"handoff"`
		AttentionReason    string            `json:"attention_reason"`
		AskUserInputType   string            `json:"ask_user_input_type"`
		AskUserSecretName  string            `json:"ask_user_secret_name"`
		AskUserQuestion    string            `json:"ask_user_question"`
		AskUserOptionsJSON string            `json:"ask_user_options_json"`
		AskUserTakeover    bool              `json:"ask_user_takeover"`
		Images             []DesktopBotImage `json:"images"`
		Files              []DesktopBotFile  `json:"files"`
		Error              string            `json:"error"`
		TaskOutcome        string            `json:"task_outcome"`
		Accepted           bool              `json:"accepted"`
		RunID              string            `json:"run_id"`
		Status             string            `json:"status"`
		// ClientMessageID is Hub's echo of the per-turn key. It arrives on
		// success and on failure; either one proves this Hub forwards the
		// key, which is the only condition under which a lost admission
		// answer may be sent again.
		ClientMessageID string                  `json:"client_message_id"`
		Session         string                  `json:"session"`
		RoutedVia       string                  `json:"routed_via"`
		RoutedTitle     string                  `json:"routed_title"`
		Kind            string                  `json:"kind"`
		Ack             string                  `json:"ack"`
		Pace            string                  `json:"pace"`
		Phase           string                  `json:"phase"`
		Spec            bool                    `json:"spec"`
		Undecided       bool                    `json:"undecided"`
		Queued          bool                    `json:"queued"`
		Held            bool                    `json:"held"`
		Position        int                     `json:"position"`
		Instruction     string                  `json:"instruction"`
		Joined          bool                    `json:"joined"`
		Schedule        *desktopBotWireSchedule `json:"schedule"`
		Discuss         *desktopBotDiscuss      `json:"discuss"`
	}
	body := map[string]any{"content": text, "client_message_id": requestID}
	// The operator's interface tag steers every canned host line and the
	// srv intake (「这件我没做完…」-class receipts included). An older Hub
	// ignores the extra field, which keeps the old script-detection
	// behavior.
	if lang := strings.TrimSpace(a.GetCurrentLanguage()); lang != "" {
		body["lang"] = lang
	}
	action := takeDesktopBotAction(requestID)
	if action != "" {
		body["action"] = action
	}
	if name, value := takeStagedBotSecret(botID); name != "" && value != "" {
		body["secret_name"] = name
		body["secret_value"] = value
	}
	if text == desktopBotReturnTask {
		// The login-done sentence is the button the GUI itself sends.
		body["action"] = "return"
		action = "return"
	}
	if phase = strings.TrimSpace(phase); phase != "" {
		body["phase"] = phase
	}
	askRun := takeDesktopAskRun(requestID)
	if askRun != "" {
		body["ask_run"] = askRun
	}
	continueSession := takeDesktopContinueSession(requestID)
	if continueSession != "" {
		body["continue_session"] = continueSession
	}
	// Shadow-only snapshot of the state the local intake head would see.
	// Nil when shadow is off/unavailable or this turn skips intake; it never
	// changes the request or its result.
	shadowSnap := a.guiIntakeShadowCapture(botID, requestID, text, phase, action, continueSession, askRun)
	path := "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/messages"
	// Prefer returns as soon as the run exists. An older Hub ignores it and
	// still writes the reply on this same call, so the wait stays 30 minutes
	// for that case only. A 202 is not the result.
	//
	// admitBudget caps every attempt together. Each attempt may itself wait
	// 30 minutes — the long allowance exists because an older Hub holds the
	// request for the whole run — so without a ceiling three tries could keep
	// this bot busy for an hour and a half with nothing to show. Losing the
	// whole budget is answered with the last failure.
	admitCtx, cancelAdmit := context.WithTimeout(ctx, desktopBotAdmitBudget)
	defer cancelAdmit()
	var status int
	var err error
	var outageSince time.Time
	outageTries := 0
	reconnecting := false
	defer func() {
		if reconnecting {
			a.publishDesktopBotStatus(botID, "", "")
		}
	}()
	for attempt := 1; attempt <= desktopBotAdmitAttempts; attempt++ {
		out.ClientMessageID = ""
		status, err = a.desktopBotExchange(admitCtx, http.MethodPost, path, body, &out, 30*time.Minute, map[string]string{"Prefer": "respond-async"})
		if err != nil && desktopBotNotReached(err) {
			// Hub was not there (a redeploy): nothing was admitted, so the
			// same turn is sent again until Hub is back or the window ends.
			if outageSince.IsZero() {
				outageSince = time.Now()
			}
			if time.Since(outageSince) < desktopBotAdmitOutageWindow {
				// Say what the wait is: not 「安排中」 but the server being
				// reconnected (a Hub redeploy takes ~20 s).
				if !reconnecting {
					reconnecting = true
					a.publishDesktopBotStatus(botID, "", desktopBotReconnectingLineFor(a.GetCurrentLanguage()))
				}
				botlog.Write(botID, "gui.admit_wait_hub", err,
					"http", strconv.Itoa(status),
					"tries", strconv.Itoa(outageTries+1),
					"waited_s", strconv.Itoa(int(time.Since(outageSince).Seconds())),
				)
				wait := time.NewTimer(desktopBotOutageWait(outageTries))
				outageTries++
				select {
				case <-admitCtx.Done():
					wait.Stop()
					if ctx.Err() != nil {
						return desktopBotRelayResult{}, ctx.Err()
					}
					return desktopBotRelayResult{}, err
				case <-wait.C:
				}
				attempt--
				continue
			}
		}
		// Whether this answer proved the key round-tripped. It belongs to
		// this attempt only, never to the session: the Hub answering now is
		// the one whose behavior matters, and a later Hub can be an older
		// build that drops the key. Remembering "some Hub once echoed" would
		// license a resend against a Hub that replays nothing, which is how
		// a retry becomes a second run.
		//
		// An empty reply can never prove anything. A caller with no key of
		// its own — a scheduled occurrence — must not be treated as echoed:
		// Hub mints a fresh one per call, so every resend would be a new
		// run rather than a replay of the first.
		echoed := strings.TrimSpace(requestID) != "" &&
			strings.TrimSpace(out.ClientMessageID) == strings.TrimSpace(requestID)
		if err == nil {
			break
		}
		if attempt == desktopBotAdmitAttempts || !echoed || !desktopBotAdmitAgain(status, err) {
			return desktopBotRelayResult{}, err
		}
		botlog.Write(botID, "gui.admit_retry", err,
			"http", strconv.Itoa(status),
			"attempt", strconv.Itoa(attempt),
		)
		wait := time.NewTimer(desktopBotAdmitRetryWait(attempt))
		select {
		case <-ctx.Done():
			wait.Stop()
			return desktopBotRelayResult{}, ctx.Err()
		case <-wait.C:
		}
	}
	if err != nil {
		return desktopBotRelayResult{}, err
	}
	if !out.Joined {
		a.guiIntakeShadowComplete(shadowSnap, guiIntakeShadowOutcome{
			at:        time.Now(),
			kind:      out.Kind,
			runID:     out.RunID,
			pace:      out.Pace,
			phase:     out.Phase,
			spec:      out.Spec,
			undecided: out.Undecided,
			status:    out.Status,
			accepted:  out.Accepted,
			queued:    out.Queued,
			held:      out.Held,
		})
	}
	// Only emit a separate intake ack event when the turn is actually deferred
	// (an admitted async run, queued, or held for keyboard). When Hub already
	// settled the turn inline (chat reply, status, ask, schedule, stop, pause,
	// supplement), finishDesktopBotTask emits the authoritative final reply via
	// ai-assistant-response immediately — emitting a separate intake ack too
	// would render two identical bubbles back-to-back.
	deferredTurn := out.Queued || out.Held ||
		(status == http.StatusAccepted && out.Accepted && strings.TrimSpace(out.RunID) != "" && strings.TrimSpace(out.Text) == "" && strings.TrimSpace(out.SendToUser) == "")
	if deferredTurn {
		a.emitDesktopBotIntake(botID, requestID, out.Kind, out.Ack, out.Queued, out.Held, strings.TrimSpace(out.RunID), out.Discuss)
	} else if out.Discuss != nil {
		a.emitDesktopBotIntake(botID, requestID, out.Kind, "", false, false, strings.TrimSpace(out.RunID), out.Discuss)
	}
	// The server clock already stored this timer. Copying it into the local
	// scheduled-task list is what showed weather_report under 计划任务 and
	// kept counting runs on this computer. A cancel still clears a copy
	// that an older build left behind.
	if strings.EqualFold(out.Kind, "schedule") && out.Schedule != nil && strings.EqualFold(strings.TrimSpace(out.Schedule.Mode), "cancel") {
		if _, armErr := a.ArmDesktopBotSchedule(botID, out.Schedule.Name, "cancel", "", 0, 0, 0, -1); armErr != nil && !strings.Contains(armErr.Error(), "no desktop bot schedule matched") {
			botlog.Write(botID, "gui.schedule", armErr)
		}
	}
	// A settled reply (whether RunID is empty or names the steered run, such as
	// supplement/stop/pause/continue) carries the authoritative sentence on
	// text/ack even if an older Hub omitted send_to_user. Copy it onto
	// send_to_user so desktopbot.Visible renders the bubble instead of silence.
	settledWire := strings.EqualFold(strings.TrimSpace(out.Status), "settled") ||
		(status == http.StatusOK && !out.Queued && !out.Held && (strings.TrimSpace(out.RunID) == "" || !out.Accepted))
	if strings.TrimSpace(out.SendToUser) == "" && settledWire {
		if spoken := firstNonEmpty(out.Text, out.Ack); spoken != "" {
			out.SendToUser = spoken
			if strings.TrimSpace(out.Text) == "" {
				out.Text = spoken
			}
		}
	}
	if out.Queued && strings.TrimSpace(out.RunID) == "" {
		a.noteDesktopBotQueued(botID, "")
		runID, outcome, pollErr := a.pollDesktopBotQueue(ctx, botID, requestID)
		if pollErr != nil {
			return desktopBotRelayResult{}, pollErr
		}
		if outcome != "" {
			result, wireErr := a.desktopQueueOutcomeResult(outcome, requestID)
			return result, wireErr
		}
		if runID == "" {
			result, wireErr := a.desktopRelayFromWire(firstNonEmpty(out.Ack, out.Text), "", "", "", "", "", "", "", false, nil, nil, "", false, "")
			return result, wireErr
		}
		out.RunID = runID
		out.Text = ""
		out.SendToUser = ""
		out.Accepted = true
		status = http.StatusAccepted
	}
	// 202 with a run and no sentence is a run to wait on. accepted=false, or a
	// sentence already spoken, is not a start. Waiting on it would drop the
	// request and then publish an empty done.
	if status == http.StatusAccepted && out.Accepted && strings.TrimSpace(out.RunID) != "" && strings.TrimSpace(out.Text) == "" && strings.TrimSpace(out.SendToUser) == "" {
		botlog.Write(botID, "gui.admit", nil,
			"run", strings.TrimSpace(out.RunID),
			"http", strconv.Itoa(status),
			"phase", phase,
		)
		// The turn only becomes addressable once Hub names its run. Before this
		// line nothing can route supplementary input to it. A stop said while
		// the id was still missing cancels here, before the wait.
		runID := strings.TrimSpace(out.RunID)
		if err := a.nameAdmittedDesktopRun(botID, requestID, runID); err != nil {
			a.noteArmedDesktopBotCross(botID, runID)
			return desktopBotRelayResult{}, err
		}
		a.noteArmedDesktopBotCross(botID, runID)
		a.emitDesktopBotRouted(botID, requestID, strings.TrimSpace(out.Session), strings.TrimSpace(out.RoutedVia), strings.TrimSpace(out.RoutedTitle))
		result, waitErr := a.waitDesktopBotRun(ctx, botID, runID)
		result.Session = strings.TrimSpace(out.Session)
		result.RoutedVia, result.RoutedTitle = strings.TrimSpace(out.RoutedVia), strings.TrimSpace(out.RoutedTitle)
		return result, waitErr
	}
	botlog.Write(botID, "gui.admit", nil,
		"mode", "sync",
		"http", strconv.Itoa(status),
		"phase", phase,
		"text_len", strconv.Itoa(len(strings.TrimSpace(out.Text))),
	)
	result, wireErr := a.desktopRelayFromWire(out.Text, out.SendToUser, out.NovncURL, out.AttentionReason, out.AskUserInputType, out.AskUserSecretName, out.AskUserQuestion, out.AskUserOptionsJSON, out.Handoff, out.Images, out.Files, out.Error, out.AskUserTakeover, out.TaskOutcome)
	result.Session = strings.TrimSpace(out.Session)
	return result, wireErr
}

// desktopBotReconnectingLine is the status while Hub cannot be reached and
// the same turn waits to be sent again.
const desktopBotReconnectingLine = "服务器暂时连不上，正在重新连接；连上后这条会自动发出"

// The operator-facing wordings of the GUI edge lines. The plain consts stay
// the zh-Hans copy so existing sentinels and tests keep matching; the For
// forms follow the interface language.
func desktopBotDisabledMessageFor(lang string) string {
	return pickUI(lang, "MBot is not enabled on this Hub", desktopBotDisabledMessage, "伺服器沒有開通 MBot 功能")
}

func desktopBotReconnectingLineFor(lang string) string {
	return pickUI(lang,
		"The server is unreachable — reconnecting; this message sends automatically once it is back.",
		desktopBotReconnectingLine,
		"伺服器暫時連不上，正在重新連線；連上後這條會自動發出")
}

func desktopSupplementClosedMessage(lang string) string {
	return pickUI(lang,
		"The supplement channel is closed — this message will go out as a new task.",
		"补充通道已关闭，这条会作为新任务发送。",
		"補充通道已關閉，這條會作為新任務發送。")
}

func desktopSupplementNoRunMessage(lang string) string {
	return pickUI(lang,
		"Nothing is running right now — this message will go out as a new task.",
		"当前没有正在执行的任务，这条会作为新任务发送。",
		"當前沒有正在執行的任務，這條會作為新任務發送。")
}

func desktopSupplementAmbiguousMessage(lang string) string {
	return pickUI(lang,
		"Several tasks are running — which one is this message for?",
		"我手上有好几件在做，这句是说哪一件的？",
		"我手上有好幾件在做，這句是說哪一件的？")
}

func desktopSupplementFinishedMessage(lang string) string {
	return pickUI(lang,
		"That task already finished — I'll take this message as a new one.",
		"那件已经做完了，这句我当新的事来做。",
		"那件已經做完了，這句我當新的事來做。")
}

func desktopSupplementWaitingMessage(lang string) string {
	return pickUI(lang,
		"Got it — continuing with your line.",
		"好，我按你这句接着做。",
		"好，我按你這句接著做。")
}

// desktopBotAdmitAttempts is how many times one admission is tried. The
// first answer that is lost — a 502 from the proxy in front of Hub, a
// deadline — costs one more send of the same key, never a second run.
const desktopBotAdmitAttempts = 3

// desktopBotAdmitBudget bounds all admission attempts together. One attempt
// carries a 30 minute read because an older Hub may answer only when the run
// ends, so the attempts are not simply additive and still need a ceiling.
const desktopBotAdmitBudget = 45 * time.Minute

// desktopHubNotReachedError: the call never reached Hub. The connection was
// refused or failed before a request was sent, or the proxy in front of Hub
// answered a gateway error with its own page — what a Hub redeploy looks like
// for its ~20 seconds.
type desktopHubNotReachedError struct{}

func (desktopHubNotReachedError) Error() string { return "Hub 服务暂时不可达" }

func desktopBotNotReached(err error) bool {
	var e desktopHubNotReachedError
	return errors.As(err, &e)
}

func desktopGatewayStatus(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

// desktopHubMissingRouteError is Hub's own router answering for a path this
// binary does not serve. The body is the plain "404 page not found" text, not
// a JSON error from an API that exists.
type desktopHubMissingRouteError struct{}

func (desktopHubMissingRouteError) Error() string { return "Hub 没有这个接口" }

func desktopHubStatusError(status int, payload []byte) error {
	var failure struct {
		Message string `json:"message"`
	}
	jsonErr := json.Unmarshal(payload, &failure)
	if msg := strings.TrimSpace(failure.Message); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	if jsonErr != nil && desktopGatewayStatus(status) {
		// A proxy in front of Hub answered for it (a restarting Hub):
		// Hub never wrote this body.
		return desktopHubNotReachedError{}
	}
	if status == http.StatusNotFound {
		return desktopHubMissingRouteError{}
	}
	return fmt.Errorf("MaClawSrv 不可达")
}

// desktopDialFailed: the connection itself failed (refused, no route, name
// not resolved), so no byte of the request reached the server.
func desktopDialFailed(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH)
}

// desktopBotAdmitOutageWindow is how long a turn that never reached Hub is
// sent again (same key, so it can never become a second run) before the
// person is told it did not go through. A Hub or MaClawSrv redeploy is not a
// task failure.
var desktopBotAdmitOutageWindow = 10 * time.Minute

// desktopBotOutageWait is the backoff between those sends: 2 s doubling to 30 s.
var desktopBotOutageWait = func(n int) time.Duration {
	d := 2 * time.Second
	for i := 0; i < n && d < 30*time.Second; i++ {
		d *= 2
	}
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

// desktopBotAdmitRetryWait is the gap before the next admission try. The
// person is waiting on a bubble, so the first wait is short; the second is
// long enough for a restarting Hub to come back.
func desktopBotAdmitRetryWait(attempt int) time.Duration {
	if attempt <= 1 {
		return time.Second
	}
	return 3 * time.Second
}

// desktopBotAdmitAgain reports whether a failed admission is worth another
// send of the same key. The same rule as a run read: nothing the server
// decided ends the turn, and a proxy that never answered leaves the turn
// unstarted. A 4xx is an answer — bad input, a disabled bot — and resending
// it would only repeat the rejection.
func desktopBotAdmitAgain(status int, err error) bool {
	if err == nil {
		return false
	}
	switch status {
	case 0, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// desktopBotPollInterval is the gap between short reads of an admitted run.
// One slow read is tried again. The run itself is not limited by this gap.
var desktopBotPollInterval = time.Second

// desktopBotActivityText keeps a working-row phrase. The closed set lives in
// desktopbot.ActivityPhrase. 正在处理 is the spoken-status word. 正在一点点推进
// is the row's own fallback. 正在询问 is composed locally with the other bot's name.
func desktopBotActivityText(raw string) string {
	return desktopbot.ActivityPhrase(raw)
}

// desktopBotActivitySink is set by tests. Production also emits the event.
// The run id is part of the event so a finished run clears only its own step.
var desktopBotActivitySink func(botID, runID, activity string)

func (a *App) publishDesktopBotActivity(botID, runID, activity string) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	runID = strings.TrimSpace(runID)
	activity = strings.TrimSpace(activity)
	if desktopBotActivitySink != nil {
		desktopBotActivitySink(botID, runID, activity)
	}
	raw, err := json.Marshal(map[string]string{"bot_id": botID, "run_id": runID, "activity": activity})
	if err != nil {
		return
	}
	a.emitEvent("desktop-bot-activity", string(raw))
	a.publishDesktopActivityRemote(botID, runID, activity)
}

// publishDesktopBotStatus sends a run's live status line (run id, step,
// latest progress, background job, next check) to the bot's status area. It
// is never a chat message (Daniel 11-11 21:10).
func (a *App) publishDesktopBotProcess(botID, runID string, lines []string) {
	botID = strings.TrimSpace(botID)
	if botID == "" || len(lines) == 0 {
		return
	}
	raw, err := json.Marshal(map[string]any{"bot_id": botID, "run_id": strings.TrimSpace(runID), "process": lines})
	if err != nil {
		return
	}
	a.emitEvent("desktop-bot-process", string(raw))
}

func (a *App) publishDesktopBotStatus(botID, runID, line string) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	raw, err := json.Marshal(map[string]string{"bot_id": botID, "run_id": strings.TrimSpace(runID), "status_line": strings.TrimSpace(line)})
	if err != nil {
		return
	}
	a.emitEvent("desktop-bot-status", string(raw))
}

// desktopPersonStillAsked is a question, a secret, or a choice the person can
// answer. A placeholder such as 无变化 is not one, and neither is the input
// type that every ask carries. Those must not keep a failed desktop up.
func desktopPersonStillAsked(question, secret, optionsJSON string) bool {
	if strings.TrimSpace(secret) != "" {
		return true
	}
	if desktopAskHasOptions(optionsJSON) {
		return true
	}
	question = strings.TrimSpace(question)
	return question != "" && !desktopbot.Filler(question)
}

func desktopAskHasOptions(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	var items []string
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return false
	}
	for _, item := range items {
		if desktopbot.RealChoice(item) {
			return true
		}
	}
	return false
}

func (a *App) desktopRelayFromWire(text, sendToUser, novnc, attention, askType, askName, askQuestion, askOptions string, handoff bool, images []DesktopBotImage, files []DesktopBotFile, runError string, askUserTakeover bool, taskOutcome ...string) (desktopBotRelayResult, error) {
	// An empty body is a quiet finish, not 「没有返回结果」. The person sees
	// send_to_user when the run called it, and nothing when it did not.
	// A filler error is the same silence. A real error is the failed bubble.
	runError = strings.TrimSpace(runError)
	if desktopbot.Filler(runError) {
		runError = ""
	}
	return desktopBotRelayResult{
		Text:               text,
		SendToUser:         strings.TrimSpace(sendToUser),
		NovncURL:           a.absoluteHubPath(novnc),
		UserControl:        handoff,
		AttentionReason:    strings.TrimSpace(attention),
		AskUserInputType:   strings.TrimSpace(askType),
		AskUserSecretName:  strings.TrimSpace(askName),
		AskUserQuestion:    strings.TrimSpace(askQuestion),
		AskUserOptionsJSON: strings.TrimSpace(askOptions),
		AskUserTakeover:    askUserTakeover,
		Images:             cleanDesktopBotImages(images),
		Files:              cleanDesktopBotFiles(files),
		RunError:           runError,
		TaskOutcome:        desktopTaskOutcomeOf(taskOutcome...),
	}, nil
}

// waitDesktopBotRun reads the admitted run until it finishes. Each read is
// short. A read that never got an answer — a dropped connection, a deadline,
// or a 5xx from the proxy in front of Hub — is tried again and does not
// cancel the run. Only an answer the server actually made ends this turn.
func (a *App) waitDesktopBotRun(ctx context.Context, botID, runID string) (desktopBotRelayResult, error) {
	path := "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/runs/" + url.PathEscape(strings.TrimSpace(runID))
	polls := 0
	// WriteOnce keys only the stage and the error text. A later state would
	// stay hidden for the repeat window, so a changed state is written now.
	lastState := ""
	lastActivity := ""
	lastStatus := ""
	// A second job of this bot can already be reporting its own step.
	// Clearing without the run id would wipe that step when this wait ends.
	defer func() {
		if lastStatus != "" {
			lastStatus = ""
			a.publishDesktopBotStatus(botID, runID, "")
		}
		if lastActivity == "" {
			return
		}
		lastActivity = ""
		a.publishDesktopBotActivity(botID, runID, "")
	}()
	writePoll := func(state string, err error, kv ...string) {
		if state != lastState {
			botlog.Write(botID, "gui.run_poll", err, kv...)
			lastState = state
			return
		}
		botlog.WriteOnce(botID, "gui.run_poll", err, kv...)
	}
	// readsFailed counts reads that never got an answer. The gap stretches
	// with it and resets on any answered read, so a Hub outage costs a
	// bounded read rate instead of a turn.
	readsFailed := 0
	for {
		if err := ctx.Err(); err != nil {
			botlog.Write(botID, "gui.run_poll", err, "run", runID, "polls", strconv.Itoa(polls))
			return desktopBotRelayResult{}, err
		}
		var out struct {
			Text               string            `json:"text"`
			SendToUser         string            `json:"send_to_user"`
			NovncURL           string            `json:"novnc_url"`
			Handoff            bool              `json:"handoff"`
			AttentionReason    string            `json:"attention_reason"`
			AskUserInputType   string            `json:"ask_user_input_type"`
			AskUserSecretName  string            `json:"ask_user_secret_name"`
			AskUserQuestion    string            `json:"ask_user_question"`
			AskUserOptionsJSON string            `json:"ask_user_options_json"`
			AskUserTakeover    bool              `json:"ask_user_takeover"`
			Images             []DesktopBotImage `json:"images"`
			Files              []DesktopBotFile  `json:"files"`
			Error              string            `json:"error"`
			TaskOutcome        string            `json:"task_outcome"`
			Accepted           bool              `json:"accepted"`
			Status             string            `json:"status"`
			Activity           string            `json:"activity"`
			StatusLine         string            `json:"status_line"`
			Process            []string          `json:"process"`
		}
		// Derived from ctx, not Background: this read must be interruptible
		// when the turn is abandoned. A Background parent leaves each poll
		// holding a full 20s that no cancel can cut short, so abandoning a
		// bot that is talking to a slow Hub keeps reading it anyway.
		callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		status, err := a.desktopBotExchange(callCtx, http.MethodGet, path, nil, &out, 20*time.Second, nil)
		cancel()
		polls++
		if err != nil {
			if desktopBotPollAgain(status, err) {
				writePoll("retry", err,
					"run", runID,
					"http", strconv.Itoa(status),
					"retry", "yes",
					"polls", strconv.Itoa(polls),
				)
				if sleepErr := sleepDesktopBotPoll(ctx, desktopBotPollStretch(readsFailed)); sleepErr != nil {
					botlog.Write(botID, "gui.run_poll", sleepErr, "run", runID, "polls", strconv.Itoa(polls))
					return desktopBotRelayResult{}, sleepErr
				}
				readsFailed++
				continue
			}
			botlog.Write(botID, "gui.run_poll", err,
				"run", runID,
				"http", strconv.Itoa(status),
				"retry", "no",
				"polls", strconv.Itoa(polls),
			)
			return desktopBotRelayResult{}, err
		}
		readsFailed = 0
		// A real error on a 200 is the run's outcome, not a reason to read
		// again. A filler is absent here, so an empty finished body ends too.
		finishedError := strings.TrimSpace(out.Error) != "" && !desktopbot.Filler(out.Error)
		if !finishedError && (status == http.StatusAccepted || out.Status == "running" || (out.Accepted && strings.TrimSpace(out.Text) == "" && strings.TrimSpace(out.SendToUser) == "")) {
			state := strings.TrimSpace(out.Status)
			if state == "" {
				state = "accepted"
			}
			writePoll("open:"+state, nil,
				"run", runID,
				"http", strconv.Itoa(status),
				"status", out.Status,
				"polls", strconv.Itoa(polls),
			)
			activity := desktopBotActivityText(out.Activity)
			if activity != lastActivity {
				lastActivity = activity
				a.publishDesktopBotActivity(botID, runID, activity)
			}
			if line := strings.TrimSpace(out.StatusLine); line != lastStatus {
				lastStatus = line
				a.publishDesktopBotStatus(botID, runID, line)
			}
			if len(out.Process) > 0 {
				a.publishDesktopBotProcess(botID, runID, out.Process)
			}
			if sleepErr := sleepDesktopBotPoll(ctx, desktopBotPollInterval); sleepErr != nil {
				botlog.Write(botID, "gui.run_poll", sleepErr, "run", runID, "polls", strconv.Itoa(polls))
				return desktopBotRelayResult{}, sleepErr
			}
			continue
		}
		botlog.Write(botID, "gui.run_poll", nil,
			"run", runID,
			"http", strconv.Itoa(status),
			"status", out.Status,
			"text_len", strconv.Itoa(len(strings.TrimSpace(out.Text))),
			"images", strconv.Itoa(len(out.Images)),
			"files", strconv.Itoa(len(out.Files)),
			"handoff", strconv.FormatBool(out.Handoff),
			"attention", strings.TrimSpace(out.AttentionReason),
			"polls", strconv.Itoa(polls),
		)
		return a.desktopRelayFromWire(out.Text, out.SendToUser, out.NovncURL, out.AttentionReason, out.AskUserInputType, out.AskUserSecretName, out.AskUserQuestion, out.AskUserOptionsJSON, out.Handoff, out.Images, out.Files, out.Error, out.AskUserTakeover, out.TaskOutcome)
	}
}

// desktopBotPollAgain reports whether a failed read of an admitted run is
// worth another try. The run itself lives on MaClawSrv and a read that never
// got an answer cannot have changed it, so only a rejection the server
// actually made ends the turn:
//
//   - status 0 is a dropped connection or a deadline: nothing was decided.
//   - 502/503/504 are the proxy in front of Hub, or Hub itself, failing to
//     answer. The run keeps driving the desktop either way. A single nginx
//     hiccup used to end a turn that had already been running for forty
//     minutes, which is how a run read 2347 times and still lost its reply.
//   - anything else — a 4xx, or a 2xx carrying a finished run — is an
//     answer, and answering ends the turn.
func desktopBotPollAgain(status int, err error) bool {
	if err == nil {
		return false
	}
	switch status {
	case 0:
		// No status at all: the read never reached a server that could
		// reject it. DeadlineExceeded counts because the attempt spent its
		// own allowance, not the run's.
		if errors.Is(err, context.DeadlineExceeded) {
			return true
		}
		text := err.Error()
		return strings.Contains(text, "不可达") || strings.Contains(text, "没有在时限内")
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// desktopBotPollStretchMax caps how long one failing read waits before the
// next one. A Hub outage must not be answered with one read per second
// forever, and the cap matches the hub-side watcher's ceiling so the two
// pollers of the same run stay in the same register.
const desktopBotPollStretchMax = 8 * time.Second

// desktopBotPollStretch doubles the gap after each failed read, from the
// base interval up to the cap. A read that succeeds resets the count, so a
// run that is merely slow to finish never pays for it.
func desktopBotPollStretch(failures int) time.Duration {
	wait := desktopBotPollInterval
	if wait <= 0 {
		wait = time.Second
	}
	for i := 0; i < failures && wait < desktopBotPollStretchMax; i++ {
		wait *= 2
	}
	if wait > desktopBotPollStretchMax {
		wait = desktopBotPollStretchMax
	}
	return wait
}

func sleepDesktopBotPoll(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		wait = time.Second
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// cleanDesktopBotImages keeps one PNG or JPEG screenshot. The bytes never
// go into a log line; callers only record how many survived.
func desktopBotImageData(data string) bool {
	const maxShot = 1_200_000
	if data == "" || len(data) > maxShot || len(data)%4 != 0 {
		return false
	}
	for i := 0; i < len(data); i++ {
		c := data[i]
		if c == '=' {
			if i < len(data)-2 {
				return false
			}
			continue
		}
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/') {
			return false
		}
	}
	return true
}

func cleanDesktopBotFiles(files []DesktopBotFile) []DesktopBotFile {
	maxFile := desktop.FileDeliverBase64Max
	var kept []DesktopBotFile
	for i := len(files) - 1; i >= 0; i-- {
		name := strings.TrimSpace(files[i].Name)
		if !desktopBotDeliverName(name) {
			continue
		}
		mime := desktopBotDeliverMIME(files[i].MIME)
		if mime == "" {
			continue
		}
		data := strings.TrimSpace(files[i].Data)
		if data == "" || len(data) > maxFile || !desktopBotImageDataSized(data, maxFile) {
			continue
		}
		kept = append(kept, DesktopBotFile{Name: name, MIME: mime, Data: data, AttachmentID: strings.TrimSpace(files[i].AttachmentID)})
		if len(kept) == 8 {
			break
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept
}

func desktopBotDeliverName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.HasPrefix(name, ".") || len([]rune(name)) > 80 {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// desktopMailFileNameMax matches Hub mailFileName. A stored mail file can be
// 120 runes. The 80-rune chat-delivery check would refuse to write it.
const desktopMailFileNameMax = 120

func desktopDeliverNameWithin(name string, maxRunes int) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.HasPrefix(name, ".") || len([]rune(name)) > maxRunes {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func desktopBotDeliverMIME(raw string) string {
	mime := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	if mime == "" {
		return "application/octet-stream"
	}
	parts := strings.Split(mime, "/")
	if len(parts) != 2 {
		return ""
	}
	for _, part := range parts {
		if part == "" || len(part) > 127 {
			return ""
		}
		for j := 0; j < len(part); j++ {
			c := part[j]
			letter := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
			if j == 0 {
				if !letter {
					return ""
				}
				continue
			}
			if !letter && c != '.' && c != '+' && c != '_' && c != '-' {
				return ""
			}
		}
	}
	return mime
}

// desktopAttachmentTTL is how long a fetched picture stays in this process.
// The event never carries the bytes, and they are not written to disk.
const desktopAttachmentTTL = 30 * time.Minute

type cachedDesktopPicture struct {
	mime string
	data string
	at   time.Time
}

var desktopAttachmentCache sync.Map // botID + "\x00" + id -> cachedDesktopPicture

const desktopAttachmentCacheMaxEntries = 32

// pruneDesktopAttachmentCache drops pictures past their TTL and keeps the
// process-wide cache bounded. Expired entries used to be removed only when the
// same attachment was fetched again, so untouched screenshots stayed in memory.
func pruneDesktopAttachmentCache(now time.Time) {
	stale := make([]any, 0)
	live := 0
	desktopAttachmentCache.Range(func(key, value any) bool {
		pic, ok := value.(cachedDesktopPicture)
		if !ok || pic.at.IsZero() || now.Sub(pic.at) > desktopAttachmentTTL {
			stale = append(stale, key)
			return true
		}
		live++
		return true
	})
	for _, key := range stale {
		desktopAttachmentCache.Delete(key)
	}
	for live >= desktopAttachmentCacheMaxEntries {
		removed := false
		desktopAttachmentCache.Range(func(key, _ any) bool {
			desktopAttachmentCache.Delete(key)
			removed = true
			live--
			return false
		})
		if !removed {
			break
		}
	}
}

func desktopPictureMIME(raw string) string {
	mime := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	if mime == "image/jpg" {
		mime = "image/jpeg"
	}
	if mime == "image/png" || mime == "image/jpeg" {
		return mime
	}
	return ""
}

func desktopPictureID(id, data string) string {
	id = strings.TrimSpace(id)
	if id != "" {
		return id
	}
	sum := sha256.Sum256([]byte(data))
	return "img-" + hex.EncodeToString(sum[:8])
}

// landDesktopBotMedia saves pictures and documents under this machine's
// bot-files directory. The chat shows those paths. Anything that could not
// be written stays an in-memory id.
func landDesktopBotMedia(botID string, images []DesktopBotImage, files []DesktopBotFile) (shots, local, ids []string) {
	images = cleanDesktopBotImages(images)
	files = cleanDesktopBotFiles(files)
	seenPic := map[string]bool{}
	for _, image := range images {
		seenPic[image.Data] = true
	}
	docs := make([]DesktopBotFile, 0, len(files))
	for _, file := range files {
		mime := desktopPictureMIME(file.MIME)
		if mime != "" && desktopBotImageData(file.Data) {
			if !seenPic[file.Data] {
				seenPic[file.Data] = true
				images = append(images, DesktopBotImage{MIME: mime, Data: file.Data})
			}
			continue
		}
		docs = append(docs, file)
	}
	files = docs
	pictureFiles := make([]DesktopBotFile, 0, len(images))
	for i, image := range images {
		ext := ".png"
		if strings.Contains(strings.ToLower(image.MIME), "jpeg") {
			ext = ".jpg"
		}
		name := "screenshot" + ext
		if i > 0 {
			name = fmt.Sprintf("screenshot-%d%s", i+1, ext)
		}
		pictureFiles = append(pictureFiles, DesktopBotFile{Name: name, MIME: image.MIME, Data: image.Data})
	}
	shots, leftPics := storeDesktopBotFiles(botID, pictureFiles)
	local, leftFiles := storeDesktopBotFiles(botID, files)
	if len(leftPics) == 0 && len(leftFiles) == 0 {
		return shots, local, nil
	}
	leftImages := make([]DesktopBotImage, 0, len(leftPics))
	for _, file := range leftPics {
		leftImages = append(leftImages, DesktopBotImage{MIME: file.MIME, Data: file.Data})
	}
	return shots, local, stageDesktopPictures(botID, leftImages, leftFiles)
}

// cloudDesktopPath matches a path on the bot's computer. The bubble rewrites
// it to the file saved on this machine.
var cloudDesktopPath = regexp.MustCompile(`(?:~/|/(?:Users|home|tmp|var|opt|data|workspace|Volumes|private|mnt|srv)/)[^\s` + "`" + `"'<>，。；、）】]+`)

func localizeDesktopPaths(text string, local []string) string {
	if strings.TrimSpace(text) == "" || len(local) == 0 {
		return text
	}
	byBase := map[string]string{}
	for _, item := range local {
		base := filepath.Base(item)
		if base == "" || base == "." || base == string(filepath.Separator) {
			continue
		}
		byBase[base] = item
	}
	if len(byBase) == 0 {
		return text
	}
	return cloudDesktopPath.ReplaceAllStringFunc(text, func(match string) string {
		trimmed := strings.TrimRight(match, ".,;:)]}")
		if saved, ok := byBase[path.Base(trimmed)]; ok {
			return saved + match[len(trimmed):]
		}
		return match
	})
}

// stageDesktopPictures keeps each PNG or JPEG in memory under its attachment
// id and returns those ids. The chat fetches them. Bytes are not written
// to disk and are not put on the event. A non-picture file id is included
// so the person can still be told the file exists.
func stageDesktopPictures(botID string, images []DesktopBotImage, files []DesktopBotFile) []string {
	botID = strings.TrimSpace(botID)
	var ids []string
	seen := map[string]bool{}
	keep := func(mime, data, id string) {
		mime = desktopPictureMIME(mime)
		data = strings.TrimSpace(data)
		if mime == "" || !desktopBotImageData(data) {
			if id = strings.TrimSpace(id); id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
			return
		}
		id = desktopPictureID(id, data)
		if seen[id] {
			return
		}
		seen[id] = true
		pruneDesktopAttachmentCache(time.Now())
		desktopAttachmentCache.Store(botID+"\x00"+id, cachedDesktopPicture{mime: mime, data: data, at: time.Now()})
		ids = append(ids, id)
	}
	for _, image := range images {
		keep(image.MIME, image.Data, image.AttachmentID)
	}
	for _, file := range files {
		keep(file.MIME, file.Data, file.AttachmentID)
	}
	return ids
}

const (
	desktopBotFileTTL = 14 * 24 * time.Hour
	desktopBotFileCap = 32 << 20
)

// desktopBotDataDir is the configured data directory. Tests point it at a
// temporary base with SetMaclawBaseDir; it is read at write time.
func desktopBotDataDir() string {
	return corelib.MaclawDataDir()
}

func desktopBotFilesDir(botID string) string {
	id := safeDesktopBotDir(botID)
	if id == "" {
		return ""
	}
	return filepath.Join(desktopBotDataDir(), "bot-files", id)
}

func stagedShotDir(botID string) string {
	dir := desktopBotFilesDir(botID)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "shots")
}

func stagedShotName(id, mime string) string {
	ext := ".png"
	if mime == "image/jpeg" {
		ext = ".jpg"
	}
	return safeShotID(id) + ext
}

func safeShotID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 80 {
		return ""
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' && r != '.' {
			return ""
		}
	}
	if strings.Contains(id, "..") {
		return ""
	}
	return id
}

func writeStagedDesktopShot(botID, id, mime, data string) (string, error) {
	dir := stagedShotDir(botID)
	name := stagedShotName(id, mime)
	if dir == "" || name == "" {
		return "", fmt.Errorf("screenshot is not on this machine")
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("screenshot is not on this machine")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, name)
	if err := os.WriteFile(dest, raw, 0o644); err != nil {
		log.Printf("[desktop-bot] shot write %s: %v", dest, err)
		return "", err
	}
	return filepath.Abs(dest)
}

// ForgetDesktopBotFiles removes pictures and files this GUI saved for one bot.
// Deleting the bot and clearing its chat both drop them.
func (a *App) ForgetDesktopBotFiles(botID string) error {
	dir := desktopBotFilesDir(botID)
	if dir == "" {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		log.Printf("[desktop-bot] delete files bot=%s: %v", botID, err)
		return err
	}
	if a != nil {
		path := "/api/v1/bots/" + url.PathEscape(strings.TrimSpace(botID)) + "/desktop-media"
		if err := a.desktopBotCall(context.Background(), http.MethodDelete, path, nil, nil, 15*time.Second); err != nil {
			log.Printf("[desktop-bot] clear run media bot=%s: %v", botID, err)
		}
	}
	return nil
}

func pruneDesktopBotFiles(botID string) {
	dir := desktopBotFilesDir(botID)
	if dir == "" {
		return
	}
	var files []struct {
		path    string
		size    int64
		modTime time.Time
	}
	var total int64
	now := time.Now()
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if now.Sub(info.ModTime()) > desktopBotFileTTL {
			_ = os.Remove(path)
			return nil
		}
		files = append(files, struct {
			path    string
			size    int64
			modTime time.Time
		}{path, info.Size(), info.ModTime()})
		total += info.Size()
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.Before(files[j].modTime) })
	for len(files) > 0 && total > desktopBotFileCap {
		_ = os.Remove(files[0].path)
		total -= files[0].size
		files = files[1:]
	}
}

func readStagedDesktopShot(botID, id string) (mime, data string, ok bool) {
	dir := stagedShotDir(botID)
	if dir == "" || safeShotID(id) == "" {
		return "", "", false
	}
	for _, item := range []struct{ ext, mime string }{{".png", "image/png"}, {".jpg", "image/jpeg"}} {
		raw, err := os.ReadFile(filepath.Join(dir, safeShotID(id)+item.ext))
		if err != nil || len(raw) == 0 || len(raw) > 1_000_000 {
			continue
		}
		return item.mime, base64.StdEncoding.EncodeToString(raw), true
	}
	return "", "", false
}

// FetchDesktopBotAttachment returns one picture this process staged for the
// bot. A picture for another bot, or one past its TTL, is not returned.
func (a *App) FetchDesktopBotAttachment(botID, id string) (*DesktopBotImage, error) {
	botID = strings.TrimSpace(botID)
	id = strings.TrimSpace(id)
	if botID == "" || id == "" {
		return nil, fmt.Errorf("screenshot is not on this machine")
	}
	key := botID + "\x00" + id
	if v, ok := desktopAttachmentCache.Load(key); ok {
		pic := v.(cachedDesktopPicture)
		if time.Since(pic.at) <= desktopAttachmentTTL && pic.data != "" {
			return &DesktopBotImage{MIME: pic.mime, Data: pic.data, AttachmentID: id}, nil
		}
		desktopAttachmentCache.Delete(key)
	}
	mime, data, ok := readStagedDesktopShot(botID, id)
	if !ok {
		return nil, fmt.Errorf("screenshot is not on this machine")
	}
	pruneDesktopAttachmentCache(time.Now())
	desktopAttachmentCache.Store(key, cachedDesktopPicture{mime: mime, data: data, at: time.Now()})
	return &DesktopBotImage{MIME: mime, Data: data, AttachmentID: id}, nil
}

// RefetchDesktopBotRunImage asks Hub for the pictures stored with this run
// and writes the one with this id back under the maclaw data directory.
func (a *App) RefetchDesktopBotRunImage(botID, runID, id string) (*DesktopBotImage, error) {
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	id = strings.TrimSpace(id)
	if a == nil || botID == "" || runID == "" || id == "" {
		return nil, fmt.Errorf("screenshot is not on this machine")
	}
	var out struct {
		Items []DesktopBotImage `json:"items"`
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/runs/" + url.PathEscape(runID) + "/images"
	if err := a.desktopBotCall(context.Background(), http.MethodGet, path, nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	for _, image := range out.Items {
		image.AttachmentID = desktopPictureID(image.AttachmentID, image.Data)
		if image.AttachmentID != id {
			continue
		}
		stageDesktopPictures(botID, []DesktopBotImage{image}, nil)
		return a.FetchDesktopBotAttachment(botID, id)
	}
	return nil, fmt.Errorf("screenshot is not on this machine")
}

// FetchDesktopBotContainerFile reads one file from the bot's desktop through
// Hub and saves it under the maclaw data directory. The returned path is on
// this machine. A path that is not on that desktop is refused.
func (a *App) FetchDesktopBotContainerFile(botID, filePath string) (string, error) {
	botID = strings.TrimSpace(botID)
	filePath = strings.TrimSpace(filePath)
	if a == nil || botID == "" || filePath == "" {
		return "", fmt.Errorf("file is not on this desktop")
	}
	var out struct {
		Name string `json:"name"`
		MIME string `json:"mime"`
		Data string `json:"data"`
	}
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/desktop-file"
	if err := a.desktopBotCall(context.Background(), http.MethodPost, path, map[string]string{"path": filePath}, &out, 30*time.Second); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Data) == "" {
		return "", fmt.Errorf("file is not on this desktop")
	}
	name := strings.TrimSpace(out.Name)
	if name == "" {
		name = "file"
	}
	paths, left := storeDesktopBotFiles(botID, []DesktopBotFile{{Name: name, MIME: out.MIME, Data: out.Data}})
	if len(paths) != 1 || len(left) != 0 {
		return "", fmt.Errorf("file is not on this desktop")
	}
	return paths[0], nil
}

// desktopAttachmentIDs are the server or volume ids on this result.
// The GUI does not write those bytes first. It fetches them when the chat paints.
func desktopAttachmentIDs(images []DesktopBotImage, files []DesktopBotFile) []string {
	var ids []string
	for _, image := range images {
		if id := strings.TrimSpace(image.AttachmentID); id != "" {
			ids = append(ids, id)
		}
	}
	for _, file := range files {
		if id := strings.TrimSpace(file.AttachmentID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

var (
	desktopSurfaceMu     sync.Mutex
	desktopSurfaceCtx    context.Context
	desktopSurfaceCancel context.CancelFunc
)

// desktopSurfaceContext is this window's wait. Closing the window cancels it.
// That cancel does not post /runs/{id}/cancel.
func desktopSurfaceContext() context.Context {
	desktopSurfaceMu.Lock()
	defer desktopSurfaceMu.Unlock()
	if desktopSurfaceCtx == nil {
		desktopSurfaceCtx, desktopSurfaceCancel = context.WithCancel(context.Background())
	}
	return desktopSurfaceCtx
}

// abandonDesktopSurface stops this surface's wait. The server run keeps going.
func abandonDesktopSurface() {
	desktopSurfaceMu.Lock()
	cancel := desktopSurfaceCancel
	desktopSurfaceCtx = nil
	desktopSurfaceCancel = nil
	desktopSurfaceMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// desktopSaidPictureMax is the largest picture the chat still shows inline.
// A mail file is at most 8 MB; anything larger stays a chip.
const desktopSaidPictureMax = 8 << 20

// ReadDesktopBotShot returns one screenshot saved for a bot bubble.
// The path is either a shot this app stored under bot-files, or a file
// it downloaded from the shared store into the bot's folder.
func (a *App) ReadDesktopBotShot(path string) (*DesktopBotImage, error) {
	abs, err := filepath.Abs(filepath.Clean(strings.TrimSpace(path)))
	if err != nil || !desktopShotPathAllowed(abs) {
		return nil, fmt.Errorf("screenshot is not on this machine")
	}
	mime := ""
	switch strings.ToLower(filepath.Ext(abs)) {
	case ".png":
		mime = "image/png"
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".gif":
		mime = "image/gif"
	case ".webp":
		mime = "image/webp"
	default:
		return nil, fmt.Errorf("screenshot is not on this machine")
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > desktopSaidPictureMax {
		return nil, fmt.Errorf("screenshot is not on this machine")
	}
	raw, err := os.ReadFile(abs)
	if err != nil || len(raw) == 0 {
		return nil, fmt.Errorf("screenshot is not on this machine")
	}
	return &DesktopBotImage{MIME: mime, Data: base64.StdEncoding.EncodeToString(raw)}, nil
}

// desktopShotPathAllowed is a picture this app itself saved. A shot from
// the run lives under bot-files. A file said to the person is downloaded
// from the shared store and recorded in the delivery index; that recorded
// path is the copy this machine shows.
func desktopShotPathAllowed(abs string) bool {
	root, err := filepath.Abs(filepath.Join(corelib.MaclawDataDir(), "bot-files"))
	if err == nil && desktopBotPathInside(root, abs) {
		return true
	}
	return deliveredPathRecorded(abs)
}

func deliveredPathRecorded(abs string) bool {
	botFilesMu.Lock()
	defer botFilesMu.Unlock()
	for _, p := range botFilesIndex() {
		got, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if strings.EqualFold(got, abs) {
			return true
		}
	}
	return false
}

func desktopBotPathInside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// storeDesktopBotFiles writes each document under the maclaw data directory.
// A file that cannot be written stays in the returned slice so the bubble can
// still offer those bytes. Saved paths are absolute and contain no file bytes.
func storeDesktopBotFiles(botID string, files []DesktopBotFile) (paths []string, left []DesktopBotFile) {
	id := safeDesktopBotDir(botID)
	if id == "" || len(files) == 0 {
		return nil, files
	}
	dir := filepath.Join(desktopBotDataDir(), "bot-files", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("[desktop-bot] file dir bot=%s: %v", botID, err)
		return nil, files
	}
	for _, file := range files {
		raw, err := base64.StdEncoding.DecodeString(file.Data)
		if err != nil || len(raw) == 0 {
			left = append(left, file)
			continue
		}
		dest := uniqueBotFile(dir, file.Name)
		if err := os.WriteFile(dest, raw, 0o644); err != nil {
			log.Printf("[desktop-bot] file write bot=%s name=%s: %v", botID, file.Name, err)
			left = append(left, file)
			continue
		}
		abs, err := filepath.Abs(dest)
		if err != nil {
			abs = dest
		}
		paths = append(paths, abs)
	}
	if len(paths) > 0 {
		pruneDesktopBotFiles(botID)
	}
	return paths, left
}

// SaveDesktopBotDeliveredFile writes a document the chat is holding (a small
// Hub file, or one that could not be saved when the reply arrived) into this
// bot's folder and returns that path. The same bytes are written once: a
// second click opens the copy already on disk instead of leaving another
// file beside it.
func (a *App) SaveDesktopBotDeliveredFile(botID, name, mime, data string) (string, error) {
	name = strings.TrimSpace(name)
	if !desktopBotDeliverName(name) {
		return "", fmt.Errorf("文件名无效")
	}
	data = strings.TrimSpace(data)
	if !desktopBotImageDataSized(data, desktop.FileDeliverBase64Max) {
		return "", fmt.Errorf("文件内容无效")
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("文件内容无效")
	}
	sum := sha256.Sum256(raw)
	ref := "inline:" + strings.TrimSpace(botID) + ":" + name + ":" + hex.EncodeToString(sum[:])
	if p := botFileSavedPath(ref); p != "" {
		rememberDeliveryName(botID, name, p)
		return p, nil
	}
	// The index can be missing while the file is still at its own name.
	// Reuse those bytes instead of writing name-150405.pdf beside them.
	if id := safeDesktopBotDir(botID); id != "" {
		dest := filepath.Join(corelib.MaclawDataDir(), "bot-files", id, name)
		// A different-sized file cannot be the same bytes. Skip the read so a
		// large file already sitting at this name is not loaded just to compare.
		info, statErr := os.Stat(dest)
		if statErr == nil && info.Mode().IsRegular() && info.Size() == int64(len(raw)) {
			if existing, readErr := os.ReadFile(dest); readErr == nil && bytes.Equal(existing, raw) {
				if abs, absErr := filepath.Abs(dest); absErr == nil {
					dest = abs
				}
				botFilesRemember(ref, dest)
				// These bytes were already delivered. Do not steal the name
				// from a newer, different file.
				rememberDeliveryName(botID, name, dest)
				return dest, nil
			}
		}
	}
	paths, _ := storeDesktopBotFiles(botID, []DesktopBotFile{{Name: name, MIME: mime, Data: data}})
	if len(paths) == 0 {
		return "", fmt.Errorf("文件没有写入本机")
	}
	botFilesRemember(ref, paths[0])
	rememberNewDelivery(botID, name, paths[0])
	return paths[0], nil
}

// saveInlineMailFile writes bytes Hub already stored on a mail note.
// SaveDesktopBotDeliveredFile re-applies the chat-attachment cap
// (FileDeliverBase64Max, 700_000 base64 characters). A mail file is allowed
// up to desktopMailFileMax, so that cap rejects it after a successful fetch
// and the preview never gets a path. The bytes stay in this process and are
// written once, under the note id, which is a safe directory name.
func saveInlineMailFile(noteID, name string, raw []byte) (string, error) {
	name = strings.TrimSpace(name)
	if !desktopDeliverNameWithin(name, desktopMailFileNameMax) {
		return "", fmt.Errorf("文件名无效")
	}
	if len(raw) == 0 || len(raw) > desktopMailFileMax {
		return "", fmt.Errorf("文件内容无效")
	}
	id := safeDesktopBotDir(noteID)
	if id == "" {
		return "", fmt.Errorf("文件没有写入本机")
	}
	dir := filepath.Join(corelib.MaclawDataDir(), "bot-files", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("文件没有写入本机")
	}
	dest := filepath.Join(dir, name)
	if info, statErr := os.Stat(dest); statErr == nil && info.Mode().IsRegular() && info.Size() == int64(len(raw)) {
		if existing, readErr := os.ReadFile(dest); readErr == nil && bytes.Equal(existing, raw) {
			if abs, absErr := filepath.Abs(dest); absErr == nil {
				return abs, nil
			}
			return dest, nil
		}
	}
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return "", fmt.Errorf("文件没有写入本机")
	}
	if err := os.Rename(tmp, dest); err != nil {
		// Windows refuses to rename onto a file that is already there.
		_ = os.Remove(dest)
		if err2 := os.Rename(tmp, dest); err2 != nil {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("文件没有写入本机")
		}
	}
	if abs, absErr := filepath.Abs(dest); absErr == nil {
		return abs, nil
	}
	return dest, nil
}

// DesktopBotArtifactSizes is the byte size of each path. 0 means the path was
// checked and is missing or not a regular file. -1 means it was past the stat
// cap and was not checked, so the 产出物 table can ask again later.
func (a *App) DesktopBotArtifactSizes(paths []string) []int64 {
	// One result per path, in the same order. A shorter slice would make the
	// table assign a later file's size to an earlier row.
	out := make([]int64, len(paths))
	n := len(paths)
	if n > 500 {
		n = 500
	}
	for i := n; i < len(out); i++ {
		out[i] = -1
	}
	for i := 0; i < n; i++ {
		raw := paths[i]
		p := strings.TrimSpace(raw)
		if p == "" || len(p) > 1024 || strings.ContainsRune(p, 0) {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
			continue
		}
		out[i] = info.Size()
	}
	return out
}

func safeDesktopBotDir(botID string) string {
	id := strings.TrimSpace(botID)
	if id == "" || len(id) > 80 || strings.Contains(id, "..") {
		return ""
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return ""
		}
	}
	return id
}

func uniqueBotFile(dir, name string) string {
	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); err != nil {
		return dest
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	stamp := time.Now().Format("150405")
	for n := 0; n < 100; n++ {
		suffix := stamp
		if n > 0 {
			suffix = fmt.Sprintf("%s-%d", stamp, n)
		}
		candidate := filepath.Join(dir, base+"-"+suffix+ext)
		if _, err := os.Stat(candidate); err != nil {
			return candidate
		}
	}
	return dest
}

func desktopBotImageDataSized(data string, max int) bool {
	if data == "" || len(data) > max || len(data)%4 != 0 {
		return false
	}
	for i := 0; i < len(data); i++ {
		c := data[i]
		if c == '=' {
			if i < len(data)-2 {
				return false
			}
			continue
		}
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/') {
			return false
		}
	}
	return true
}

func cleanDesktopBotImages(images []DesktopBotImage) []DesktopBotImage {
	for i := len(images) - 1; i >= 0; i-- {
		mime := strings.ToLower(strings.TrimSpace(images[i].MIME))
		if mime != "image/png" && mime != "image/jpeg" {
			continue
		}
		data := strings.TrimSpace(images[i].Data)
		if !desktopBotImageData(data) {
			continue
		}
		return []DesktopBotImage{{MIME: mime, Data: data}}
	}
	return nil
}

func (a *App) absoluteHubPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "/") {
		if hubURL, _, err := a.getHubCredentials(); err == nil && strings.TrimSpace(hubURL) != "" {
			return strings.TrimRight(strings.TrimSpace(hubURL), "/") + raw
		}
	}
	return raw
}

// desktopViewSnap is one poll of the live desktop.
type desktopViewSnap struct {
	url     string
	control bool
	reason  string
	attnID  string
}

func normalizeDesktopView(snap desktopViewSnap) desktopViewSnap {
	snap.url = strings.TrimSpace(snap.url)
	snap.reason = strings.TrimSpace(snap.reason)
	snap.attnID = strings.TrimSpace(snap.attnID)
	return snap
}

func desktopViewHasAttention(snap desktopViewSnap) bool {
	return snap.control || snap.reason != ""
}

// desktopViewShouldEmit reports whether this poll is a screen announcement.
// A rising handoff is. A falling keyboard handoff on a URL we already
// announced is, so the viewer can release it. The first look at a turn can
// already find the keyboard back: that has to be announced too, or a handoff
// the person collapsed stays latched and the next login never opens. A later
// quiet address change is not a handoff and stays silent.
func desktopViewShouldEmit(prev, next desktopViewSnap) bool {
	prev = normalizeDesktopView(prev)
	next = normalizeDesktopView(next)
	if prev == next {
		return false
	}
	if desktopViewHasAttention(prev) || desktopViewHasAttention(next) {
		return true
	}
	var unseen desktopViewSnap
	return prev == unseen && next.url != ""
}

// desktopViewWatchEvent is one shared poll of a bot's live desktop: the
// snapshot every subscriber of this poll sees, plus the error that poll
// returned, so each in-flight turn can keep logging a failure under its own
// request id the way its private ticker used to.
type desktopViewWatchEvent struct {
	snap desktopViewSnap
	err  error
}

// desktopViewWatcher is the single 400ms poll loop that every concurrent
// turn of one bot shares. Each turn used to run its own ticker against the
// same /desktop address, so ten in-flight turns meant ten requests per tick;
// the first turn now starts this loop and the rest subscribe to its
// snapshots. The loop stops itself the moment the last subscriber lets go,
// so a bot with nothing in flight leaves no ticker behind.
type desktopViewWatcher struct {
	mu      sync.Mutex
	update  chan struct{} // closed and replaced on every publish: broadcast
	event   desktopViewWatchEvent
	seq     uint64
	subs    int
	stopCh  chan struct{} // closed by the release that drops subs to zero
	stopped bool
}

func newDesktopViewWatcher() *desktopViewWatcher {
	return &desktopViewWatcher{
		update: make(chan struct{}),
		stopCh: make(chan struct{}),
	}
}

// publish stores the latest poll and wakes every waiting subscriber.
func (w *desktopViewWatcher) publish(ev desktopViewWatchEvent) {
	w.mu.Lock()
	w.event = ev
	w.seq++
	close(w.update)
	w.update = make(chan struct{})
	w.mu.Unlock()
}

// wait blocks until a poll newer than seen arrives, or ctx ends. ok is false
// when ctx ended first.
func (w *desktopViewWatcher) wait(ctx context.Context, seen uint64) (desktopViewWatchEvent, uint64, bool) {
	w.mu.Lock()
	for {
		if w.seq != seen {
			ev, seq := w.event, w.seq
			w.mu.Unlock()
			return ev, seq, true
		}
		ch := w.update
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return desktopViewWatchEvent{}, seen, false
		case <-ch:
		}
		w.mu.Lock()
	}
}

var (
	desktopViewWatchMu  sync.Mutex
	desktopViewWatchers = map[string]*desktopViewWatcher{}
)

// acquireDesktopViewWatcher returns the shared poll loop for this bot and
// subscribes this turn to it, starting the loop on first use. The map and
// the subscriber count are adjusted together under desktopViewWatchMu, so a
// release that brings the count to zero cannot stop the loop between this
// lookup and the increment.
func (a *App) acquireDesktopViewWatcher(botID string) *desktopViewWatcher {
	desktopViewWatchMu.Lock()
	defer desktopViewWatchMu.Unlock()
	w := desktopViewWatchers[botID]
	if w == nil {
		w = newDesktopViewWatcher()
		desktopViewWatchers[botID] = w
		go a.runDesktopViewWatcher(botID, w)
	}
	w.mu.Lock()
	w.subs++
	w.mu.Unlock()
	return w
}

// releaseDesktopViewWatcher unsubscribes this turn. The last subscriber out
// closes stopCh and removes the loop from the map; the goroutine sees the
// close at its next tick and returns, and an acquire that raced it simply
// builds a fresh loop.
func (a *App) releaseDesktopViewWatcher(botID string, w *desktopViewWatcher) {
	desktopViewWatchMu.Lock()
	defer desktopViewWatchMu.Unlock()
	w.mu.Lock()
	if w.subs > 0 {
		w.subs--
	}
	if w.subs != 0 || w.stopped {
		w.mu.Unlock()
		return
	}
	w.stopped = true
	close(w.stopCh)
	w.mu.Unlock()
	delete(desktopViewWatchers, botID)
}

// runDesktopViewWatcher polls the bot's desktop on the shared 400ms tick and
// publishes every result. The first publish lands before the ticker starts,
// so a turn that just subscribed reads the live state at once instead of
// waiting a tick for the loop to spin up. Each poll carries its own timeout;
// one already in flight when the loop stops still publishes, but nobody
// waits on it.
func (a *App) runDesktopViewWatcher(botID string, w *desktopViewWatcher) {
	poll := func() {
		callCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		novnc, control, reason, attnID, err := a.watchDesktopBot(callCtx, botID)
		cancel()
		if err != nil {
			w.publish(desktopViewWatchEvent{err: err})
			return
		}
		w.publish(desktopViewWatchEvent{snap: desktopViewSnap{url: novnc, control: control, reason: reason, attnID: attnID}})
	}
	poll()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			poll()
		}
	}
}

// publishDesktopBotView announces this turn's desktop handoffs while the turn
// is in flight, subscribing to the bot's shared watcher instead of running a
// private 400ms ticker. The turn still diffs the stream against its own
// previous snapshot, so a handoff is announced exactly when a private loop
// would have announced it; only the polling is shared. The subscription ends
// with this turn's context, and the loop itself stops once no turn
// references it.
func (a *App) publishDesktopBotView(ctx context.Context, requestID, sessionKey, botID string) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	w := a.acquireDesktopViewWatcher(botID)
	defer a.releaseDesktopViewWatcher(botID, w)
	var last desktopViewSnap
	var seen uint64
	for {
		ev, seq, ok := w.wait(ctx, seen)
		if !ok {
			return
		}
		seen = seq
		if ev.err != nil {
			if ctx.Err() == nil {
				botlog.WriteOnce(botID, "gui.desktop_poll", ev.err, "request_id", requestID)
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		prev := last
		last = a.announceDesktopView(requestID, sessionKey, last, ev.snap)
		if desktopViewShouldEmit(prev, last) {
			botlog.Write(botID, "gui.desktop_view", nil,
				"request_id", requestID,
				"url_set", strconv.FormatBool(last.url != ""),
				"user_control", strconv.FormatBool(last.control),
				"attention", last.reason,
			)
		}
	}
}

// announceDesktopView stores the latest poll even when it stays quiet.
func (a *App) announceDesktopView(requestID, sessionKey string, prev, next desktopViewSnap) desktopViewSnap {
	next = normalizeDesktopView(next)
	if !desktopViewShouldEmit(prev, next) {
		return next
	}
	raw, err := json.Marshal(map[string]any{
		"request_id":       requestID,
		"session_key":      sessionKey,
		"novnc_url":        next.url,
		"user_control":     next.control,
		"attention_reason": next.reason,
		"attention_id":     next.attnID,
	})
	if err != nil {
		return next
	}
	a.emitDesktopBotView(string(raw))
	return next
}

func (a *App) emitDesktopBotView(payload string) {
	if desktopBotViewSink != nil {
		desktopBotViewSink(payload)
	}
	a.emitEvent("desktop-bot-view", payload)
}

func (a *App) emitDesktopBotCleared(requestID, sessionKey string) {
	raw, err := json.Marshal(map[string]any{
		"request_id":  requestID,
		"session_key": sessionKey,
		"cleared":     true,
	})
	if err != nil {
		return
	}
	a.emitDesktopBotView(string(raw))
}

func (a *App) desktopTimeoutHandoff(botID string, err error) (string, bool) {
	novnc, userControl, ok := a.desktopAfterTimeout(botID, err)
	if !ok || !desktopTimeoutHandsOff(err, novnc, userControl) {
		return "", false
	}
	return novnc, true
}

// desktopAfterTimeout keeps the open browser on screen when the reply never
// arrives. The keyboard stays with the person only if this bot already handed
// the desktop over for login.
func (a *App) desktopAfterTimeout(botID string, err error) (string, bool, bool) {
	if !desktopCommandTimedOut(err) {
		return "", false, false
	}
	// A test that replaced the relay and did not stub the watch must not dial Hub.
	if desktopBotWatchOverride == nil && desktopBotRelayOverride != nil {
		return "", false, false
	}
	novnc, userControl, _, _, watchErr := a.watchDesktopBot(context.Background(), botID)
	if watchErr != nil || strings.TrimSpace(novnc) == "" {
		return "", false, false
	}
	return novnc, userControl, true
}

func (a *App) desktopFailureKeepsLogin(botID string, err error) (string, bool) {
	if !keepLoginDesktopAfterFailure(err, "pending", true) {
		return "", false
	}
	if desktopBotWatchOverride == nil && desktopBotRelayOverride != nil {
		return "", false
	}
	novnc, userControl, _, _, watchErr := a.watchDesktopBot(context.Background(), botID)
	if watchErr != nil || !keepLoginDesktopAfterFailure(err, novnc, userControl) {
		return "", false
	}
	return novnc, true
}

// keepLoginDesktopAfterFailure leaves the logged-in browser on screen when
// the continuation never started. An unreachable service stays a failure.
func keepLoginDesktopAfterFailure(err error, novnc string, userControl bool) bool {
	if err == nil || desktopCommandTimedOut(err) || strings.Contains(err.Error(), "不可达") {
		return false
	}
	return strings.TrimSpace(novnc) != "" && userControl
}

// desktopTimeoutHandsOff is a login handoff only when this bot already gave
// the desktop to the person. A slow task that is still driving the browser
// keeps the keyboard, so it cannot wipe the page the person is logging into.
func desktopTimeoutHandsOff(err error, novnc string, userControl bool) bool {
	return desktopCommandTimedOut(err) && strings.TrimSpace(novnc) != "" && userControl
}

func desktopCommandTimedOut(err error) bool {
	return err != nil && strings.Contains(err.Error(), "没有在时限内")
}

func (a *App) watchDesktopBot(ctx context.Context, botID string) (string, bool, string, string, error) {
	if desktopBotWatchOverride != nil {
		return desktopBotWatchOverride(ctx, botID)
	}
	var out struct {
		NovncURL        string `json:"novnc_url"`
		UserControl     bool   `json:"user_control"`
		AttentionReason string `json:"attention_reason"`
		AttentionID     string `json:"attention_id"`
	}
	err := a.desktopBotCall(ctx, http.MethodGet, "/api/v1/bots/"+url.PathEscape(strings.TrimSpace(botID))+"/desktop", nil, &out, 5*time.Second)
	if err != nil {
		return "", false, "", "", err
	}
	return a.absoluteHubPath(out.NovncURL), out.UserControl, strings.TrimSpace(out.AttentionReason), strings.TrimSpace(out.AttentionID), nil
}

// desktopMailFileMax is Hub's raw mail-file cap (botmgmt.mailFileMax).
const desktopMailFileMax = 8 << 20

// desktopMailFileResponseLimit fits one inlined Hub mail file.
// The reply is JSON with those bytes base64-encoded (4/3 of the raw size)
// plus a small envelope. The shared 1 MiB cap cuts that JSON, so the file
// never opens.
const desktopMailFileResponseLimit = 12 << 20

// desktopBotResponseLimit matches Hub. A message reply carries one desktop
// screenshot of at most 1_200_000 base64 characters, plus the text. A shorter
// read cuts the JSON in half and the bubble loses both.
func desktopBotResponseLimit(path string) int64 {
	if strings.Contains(path, "/inbox/") && strings.Contains(path, "/files/") {
		return desktopMailFileResponseLimit
	}
	// An admitted run is read from /runs and can carry the same screenshot.
	if strings.Contains(path, "/messages") || strings.Contains(path, "/runs/") || strings.Contains(path, "/pending") {
		// One screenshot plus several delivered files. A shorter read cuts
		// the JSON and the bubble loses both.
		return 1<<20 + 1_200_000 + int64(desktop.FileDeliverBase64Max)*4
	}
	// /desktop/frame carries the same screenshot a /messages reply does:
	// at most 1_200_000 base64 characters, plus the state envelope. A shorter
	// read cuts the JSON and the tablet viewer loses the picture.
	if strings.Contains(path, "/desktop/frame") {
		return 1<<20 + 1_200_000
	}
	return 1 << 20
}

// desktopBotGatewayRetryWaits are the pauses before each retry of a call
// that Hub answered 502/503/504 or could not reach MaClawSrv for: a
// MaClawSrv restart (2026-10-22 20:08:58) takes a few seconds.
var desktopBotGatewayRetryWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

func desktopBotGatewayRetryable(status int, err error) bool {
	if err == nil {
		return false
	}
	if status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
		return true
	}
	return status == 0 && strings.Contains(err.Error(), "不可达")
}

// desktopBotCallRetryingGateway is desktopBotCall for an idempotent desktop
// open/release: a gateway failure is tried again a few times before it is
// reported.
func (a *App) desktopBotCallRetryingGateway(ctx context.Context, method, path string, body any, dest any, timeout time.Duration) error {
	status, err := a.desktopBotExchange(ctx, method, path, body, dest, timeout, nil)
	for i := 0; i < len(desktopBotGatewayRetryWaits) && desktopBotGatewayRetryable(status, err); i++ {
		timer := time.NewTimer(desktopBotGatewayRetryWaits[i])
		select {
		case <-ctx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
		log.Printf("[desktop-bot] %s %s retry %d after status=%d err=%v", method, path, i+1, status, err)
		status, err = a.desktopBotExchange(ctx, method, path, body, dest, timeout, nil)
	}
	return err
}

func (a *App) desktopBotCall(ctx context.Context, method, path string, body any, dest any, timeout time.Duration) error {
	_, err := a.desktopBotExchange(ctx, method, path, body, dest, timeout, nil)
	return err
}

func (a *App) desktopBotExchange(ctx context.Context, method, path string, body any, dest any, timeout time.Duration, headers map[string]string) (int, error) {
	if desktopBotExchangeOverride != nil {
		return desktopBotExchangeOverride(ctx, method, path, body, dest, timeout, headers)
	}
	if a == nil {
		return 0, fmt.Errorf("AI assistant backend is unavailable")
	}
	started := time.Now()
	botID := botIDFromHubPath(path)
	hubURL, token, err := a.getHubCredentials()
	if err != nil {
		a.logDesktopBotCall(botID, method, path, "", 0, time.Since(started), err)
		return 0, fmt.Errorf("MaClawSrv 不可达")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			a.logDesktopBotCall(botID, method, path, botlog.Host(hubURL), 0, time.Since(started), err)
			return 0, err
		}
		reader = bytes.NewReader(raw)
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, method, hubURL+path, reader)
	if err != nil {
		a.logDesktopBotCall(botID, method, path, botlog.Host(hubURL), 0, time.Since(started), err)
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		if strings.TrimSpace(key) == "" {
			continue
		}
		req.Header.Set(key, value)
	}
	if cfg, loadErr := a.LoadConfig(); loadErr == nil {
		if machineID := strings.TrimSpace(groupDiscussionAgentID(cfg)); machineID != "" {
			req.Header.Set("X-Machine-ID", machineID)
		}
	}
	resp, err := desktopBotDo(callCtx, req)
	if err != nil {
		a.logDesktopBotCall(botID, method, path, botlog.Host(hubURL), 0, time.Since(started), err)
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "没有在时限内") {
			return 0, fmt.Errorf("MaClawSrv 没有在时限内返回结果")
		}
		if desktopDialFailed(err) {
			return 0, desktopHubNotReachedError{}
		}
		return 0, fmt.Errorf("MaClawSrv 不可达")
	}
	defer resp.Body.Close()
	payload, readErr := readDesktopBotBody(callCtx, resp.Body, desktopBotResponseLimit(path))
	if readErr != nil && strings.Contains(readErr.Error(), "没有在时限内") {
		a.logDesktopBotCall(botID, method, path, botlog.Host(hubURL), 0, time.Since(started), readErr)
		return 0, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		callErr := desktopHubStatusError(resp.StatusCode, payload)
		var failure struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(payload, &failure)
		if code := strings.TrimSpace(failure.Code); code != "" {
			callErr = &desktopCodedError{Status: resp.StatusCode, Code: code, Message: callErr.Error()}
		}
		// The failure body is still decoded into dest when it carries the
		// per-turn key echo. Hub names the key it received even on a 502,
		// and that echo is the only proof this Hub forwards the key to
		// MaClawSrv — the one condition under which the caller may send the
		// same turn again. Decoding an error body into a read destination is
		// harmless: the fields do not overlap.
		if dest != nil {
			_ = json.Unmarshal(payload, dest)
		}
		a.logDesktopBotCall(botID, method, path, botlog.Host(hubURL), resp.StatusCode, time.Since(started), fmt.Errorf("%w body=%s", callErr, string(payload)))
		return resp.StatusCode, callErr
	}
	a.logDesktopBotCall(botID, method, path, botlog.Host(hubURL), resp.StatusCode, time.Since(started), nil)
	if dest == nil || len(bytes.TrimSpace(payload)) == 0 {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(payload, dest); err != nil {
		a.logDesktopBotCall(botID, method, path, botlog.Host(hubURL), resp.StatusCode, time.Since(started), err)
		return resp.StatusCode, fmt.Errorf("MaClawSrv 没有返回结果")
	}
	return resp.StatusCode, nil
}

// desktopBotDo runs the request and returns when the context ends, even if
// the transport is still waiting on the connection. A stalled poll must not
// hold the turn, because that turn is what carries the screenshot and files.
func desktopBotDo(ctx context.Context, req *http.Request) (*http.Response, error) {
	done := make(chan struct{})
	var resp *http.Response
	var err error
	go func() {
		// DefaultClient is 2 minutes. A first redroid boot may take
		// RedroidFirstBootWait, and the request context already carries
		// RedroidOpenBudget. The client timeout must not fire first.
		client := desktopBotHTTP
		if desktopMaterialUploadRequest(req) {
			client = desktopBotUploadHTTP
		}
		resp, err = client.Do(req)
		close(done)
	}()
	select {
	case <-ctx.Done():
		go func() {
			<-done
			if resp != nil {
				resp.Body.Close()
			}
		}()
		return nil, fmt.Errorf("MaClawSrv 没有在时限内返回结果")
	case <-done:
		if err == nil && resp != nil {
			return resp, nil
		}
		if ctx.Err() != nil {
			if resp != nil {
				resp.Body.Close()
			}
			return nil, fmt.Errorf("MaClawSrv 没有在时限内返回结果")
		}
		return resp, err
	}
}

// readDesktopBotBody reads the reply and stops when the context ends. Closing
// the body unblocks a read that the request context itself did not.
func readDesktopBotBody(ctx context.Context, body io.ReadCloser, limit int64) ([]byte, error) {
	done := make(chan struct{})
	var payload []byte
	var err error
	go func() {
		// One byte past the cap tells a cut from a reply that filled it.
		payload, err = io.ReadAll(io.LimitReader(body, limit+1))
		close(done)
	}()
	select {
	case <-ctx.Done():
		_ = body.Close()
		return nil, fmt.Errorf("MaClawSrv 没有在时限内返回结果")
	case <-done:
		if err == nil && int64(len(payload)) > limit {
			return nil, fmt.Errorf("MaClawSrv 的回复超出了可读取的大小")
		}
		if err == nil && len(payload) > 0 {
			return payload, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("MaClawSrv 没有在时限内返回结果")
		}
		return payload, err
	}
}

// logDesktopBotCall records the Hub call the chat would otherwise collapse
// into "不可达". Desktop polls stay quiet unless they fail.
func (a *App) logDesktopBotCall(botID, method, path, hub string, status int, dur time.Duration, err error) {
	if botID == "" {
		return
	}
	// Run polls have their own gui.run_poll lines. A successful read every
	// second would hide the admit and the finished reply.
	if strings.Contains(path, "/runs/") {
		return
	}
	// Delivery pull and the team mailbox are timers, not a bot. A successful
	// read was opening a log named "pending", or appending to "main" every
	// 10s. Failures stay visible. A mail-file fetch does not end in /inbox,
	// so that download is still recorded.
	if err == nil && (strings.HasSuffix(path, "/desktop") || desktopBotPendingList(path) || desktopBotMailboxPoll(path)) {
		return
	}
	quiet := strings.HasSuffix(path, "/desktop")
	fields := []string{
		"method", method,
		"path", path,
		"hub", hub,
		"status", strconv.Itoa(status),
		"dur_ms", strconv.FormatInt(dur.Milliseconds(), 10),
	}
	if quiet {
		botlog.WriteOnce(botID, "gui.hub", err, fields...)
		return
	}
	botlog.Write(botID, "gui.hub", err, fields...)
}

func desktopBotPendingList(path string) bool {
	path = strings.TrimSuffix(strings.TrimSpace(path), "/")
	return strings.HasSuffix(path, "/pending")
}

func desktopBotMailboxPoll(path string) bool {
	path = strings.TrimSuffix(strings.TrimSpace(path), "/")
	return strings.HasSuffix(path, "/inbox")
}

func botIDFromHubPath(path string) string {
	const prefix = "/api/v1/bots/"
	if !strings.HasPrefix(path, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(path, prefix)
	id, _, _ := strings.Cut(rest, "/")
	id, err := url.PathUnescape(strings.TrimSpace(id))
	if err != nil {
		return ""
	}
	if id == "" || id == "access" {
		return ""
	}
	return id
}

func desktopBotInfo(bot hubBot) DesktopBotInfo {
	return DesktopBotInfo{
		ID:          bot.ID,
		Title:       bot.Name,
		Description: bot.Description,
		InstanceID:  bot.InstanceID,
		CreatedAt:   strings.TrimSpace(bot.CreatedAt),
		Primary:     bot.Primary,
		Color:       strings.TrimSpace(bot.Color),
		Shape:       strings.TrimSpace(bot.Shape),
		DesktopMode: strings.TrimSpace(bot.DesktopMode),
		NodeID:      strings.TrimSpace(bot.NodeID),
		// ComputerNodeID is the machine the person picked for this bot.
		ComputerNodeID: strings.TrimSpace(bot.ComputerNodeID),
		DesktopType:    strings.TrimSpace(bot.DesktopType),
	}
}

// DesktopBotFollowUpRoute is Hub's answer to a follow-up: routed means the
// message already reached the teammate run that owns the task it refines.
type DesktopBotFollowUpRoute struct {
	Routed bool   `json:"routed"`
	Reason string `json:"reason"`
	BotID  string `json:"bot_id,omitempty"`
	RunID  string `json:"run_id,omitempty"`
}
