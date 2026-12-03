package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// PutBotDesktopModeAdminHandler PUT /api/admin/bots/{id}/desktop-mode
// {"desktop_mode":"isolated"|"shared"}. Isolated gives the bot its own
// virtual display in its owner's desktop container; shared (the default) is
// the owner's desktop.
func PutBotDesktopModeAdminHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			return
		}
		var in struct {
			DesktopMode string `json:"desktop_mode"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		bot, err := svc.SetBotDesktopMode(r.Context(), botTenantID(r), r.PathValue("id"), in.DesktopMode)
		if err != nil {
			writeBotError(w, err)
			return
		}
		mode := bot.DesktopMode
		if mode == "" {
			mode = "shared"
		}
		body := map[string]any{"id": bot.ID, "desktop_mode": mode}
		if warning := svc.DesktopOverWarning(r.Context(), botTenantID(r), bot.OwnerUserID, mode); warning != "" {
			body["warning"] = warning
		}
		writeJSON(w, http.StatusOK, body)
	}
}

// PostBotDesktopControlHandler POST /api/v1/bots/{id}/desktop/control
// {"hold":true} claims this machine's keyboard on the bot's screen.
// {"hold":false} releases it. A second machine is refused while the first
// hold is still fresh.
func PostBotDesktopControlHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		in := struct {
			Hold *bool `json:"hold"`
		}{}
		if r.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4096))
			if err != nil || (len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &in) != nil) {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
				return
			}
		}
		hold := true
		if in.Hold != nil {
			hold = *in.Hold
		}
		botID := r.PathValue("id")
		if !hold {
			if err := svc.ReleaseDesktopControl(r.Context(), principal.TenantID, principal.UserID, botID, principal.MachineID); err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"input_granted": false})
			return
		}
		granted, err := svc.ClaimDesktopControl(r.Context(), principal.TenantID, principal.UserID, botID, principal.MachineID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"input_granted": granted})
	}
}

// PostBotDesktopHandBackHandler POST /api/v1/bots/{id}/desktop/handback
// The person finished on an isolated bot's display (login, 2FA, captcha):
// the bot may drive it again, and a continuation message resumes the task.
// Body (optional): {"message":"...","phase":"execute"}; "resume":false only
// hands the display back.
func PostBotDesktopHandBackHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		in := struct {
			Message string `json:"message"`
			Phase   string `json:"phase"`
			Resume  *bool  `json:"resume"`
		}{}
		if r.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(r.Body, botMessageBodyLimit))
			if err != nil || (len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &in) != nil) {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
				return
			}
		}
		botID := r.PathValue("id")
		if err := svc.HandBackDesktop(r.Context(), principal.TenantID, principal.UserID, botID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if in.Resume != nil && !*in.Resume {
			writeJSON(w, http.StatusOK, map[string]any{"handed_back": true})
			return
		}
		message := strings.TrimSpace(in.Message)
		if message == "" {
			message = "我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务。"
		}
		// A hand-back continues a task already under way: without a phase
		// MaClawSrv treated the turn as plan (look only) and the task stopped.
		phase := strings.TrimSpace(in.Phase)
		if phase == "" {
			phase = "execute"
		}
		admission, err := svc.AdmitDesktopMessage(botmgmt.WithDesktopContinuation(r.Context()), principal.TenantID, principal.UserID, botID, message, phase, "")
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if admission.Joined {
			// Another post already continues this handoff and owns its
			// bubble; this press only hands back.
			reply := admission.Reply
			if strings.TrimSpace(reply.Text) == "" {
				reply.Text = botmgmt.DesktopContinueJoinedLine
				reply.SendToUser = reply.Text
			}
			writeJSON(w, http.StatusOK, map[string]any{"handed_back": true, "joined": true, "reply": reply})
			return
		}
		if admission.Accepted && !admission.Settled {
			writeJSON(w, http.StatusAccepted, map[string]any{
				"handed_back":       true,
				"accepted":          true,
				"run_id":            admission.RunID,
				"status":            "running",
				"client_message_id": admission.ClientMessageID,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"handed_back": true, "reply": admission.Reply})
	}
}

// PutBotDesktopModeUserHandler PUT /api/v1/bots/{id}/desktop-mode
// {"desktop_mode":"isolated"|"shared"}: the owner switches their own bot.
// No admin token is needed; another user's bot answers 404.
func PutBotDesktopModeUserHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			DesktopMode string `json:"desktop_mode"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		bot, err := svc.SetBotDesktopModeForUser(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), in.DesktopMode)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": bot.ID, "desktop_mode": bot.DesktopMode})
	}
}

// PostBotDesktopMaterialHandler POST /api/v1/bots/{id}/desktop/files
// The bot's owner uploads one material file in chunks:
// {"upload_id":"...","name":"封面.png","offset":0,"total":12345,"data":"<base64>"}.
// Each answer says how much arrived; the last one carries "path" (~/素材/<bot>/<name>).
// The folder comes from the bot, never from the request.
func PostBotDesktopMaterialHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			UploadID string `json:"upload_id"`
			Name     string `json:"name"`
			Offset   int64  `json:"offset"`
			Total    int64  `json:"total"`
			Data     []byte `json:"data"`
		}
		limit := int64(desktop.UploadChunkMax)*4/3 + 64<<10
		if err := json.NewDecoder(io.LimitReader(r.Body, limit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_UPLOAD", "invalid upload chunk")
			return
		}
		up, err := svc.UploadMaterialChunk(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), botmgmt.MaterialChunk{
			UploadID: in.UploadID, Name: in.Name, Offset: in.Offset, Total: in.Total, Data: in.Data,
		})
		if err != nil {
			if up != nil && errors.Is(err, botmgmt.ErrInvalidInput) {
				writeErrorWithFields(w, http.StatusConflict, "MATERIAL_OFFSET", fmt.Sprintf("expected offset %d", up.Received), map[string]any{
					"received":  up.Received,
					"upload_id": up.UploadID,
					"name":      up.Name,
					"total":     up.Total,
				})
				return
			}
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, up)
	}
}

// PostBotDesktopQRScanHandler POST /api/v1/bots/{id}/desktop/qr-scan
// direction=to_android writes frame_jpeg into the Android virtual camera.
// direction=to_gui returns one bot-screen PNG for another device to scan.
// Linux desktops are rejected here; they keep the noVNC takeover path.
func PostBotDesktopQRScanHandler(pool *desktoppool.Pool, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || pool == nil || bots == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			}
			return
		}
		var in struct {
			Direction string `json:"direction"`
			FrameJPEG string `json:"frame_jpeg"`
			Ack       bool   `json:"ack"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, (2<<20)+64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid qr scan request")
			return
		}
		// ack with no frame is the GUI closing the popup. It clears the
		// pending request and does not write the Android camera.
		if in.Ack && strings.TrimSpace(in.Direction) == "" && strings.TrimSpace(in.FrameJPEG) == "" {
			bots.AckDesktopBotScan(principal.TenantID, principal.UserID, r.PathValue("id"))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "acked": true})
			return
		}
		desktopUser, err := bots.DesktopUserForScan(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		direction := strings.TrimSpace(in.Direction)
		out, err := pool.Ctl(r.Context(), principal.TenantID, desktopUser, "", map[string]any{
			"op":         desktop.CtlQRScan,
			"direction":  direction,
			"frame_jpeg": in.FrameJPEG,
		})
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		// The GUI has taken the scan. Drop the pending popup so the next
		// watch does not open it again. Android only received the frame.
		if direction == "to_android" || direction == "to_gui" {
			bots.AckDesktopBotScan(principal.TenantID, principal.UserID, r.PathValue("id"))
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// PostBotDesktopFrameHandler POST /api/v1/bots/{id}/desktop/frame
// One screencap of a tablet or phone bot's redroid screen for the 电脑-tab
// viewer, which has no browser page to stream. It never starts the
// container: an asleep screen answers its typed state so the page can offer
// 唤醒. Linux desktops keep the noVNC/h264 stage and are rejected here.
func PostBotDesktopFrameHandler(pool *desktoppool.Pool, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || pool == nil || bots == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := r.PathValue("id")
		desktopUser, kind, orientation, err := bots.DesktopUserForScreenView(r.Context(), principal.TenantID, principal.UserID, botID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		ctx := r.Context()
		if kind != "" {
			ctx = desktoppool.WithDesktopKind(ctx, kind)
		}
		if orientation != "" {
			ctx = desktoppool.WithDesktopOrientation(ctx, orientation)
		}
		state, _, err := pool.DesktopViewState(ctx, principal.TenantID, desktopUser)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		body := map[string]any{"desktop_state": state, "desktop_type": kind}
		// asleep is a stopped container: do not start it. adb_not_ready is a
		// container that is already up. Fast-wake and this frame must retry
		// OpenSession instead of treating that as a picture to skip.
		if state == botmgmt.DesktopStateADBNotReady {
			// The frame poll is 30s. Its cancel must not abort adb connect.
			// The open keeps the same budget as a wake, then the next poll
			// takes the session that already came up.
			openCtx, openCancel := context.WithTimeout(context.WithoutCancel(ctx), desktop.RedroidOpenBudget)
			defer openCancel()
			if _, _, err := pool.OpenSession(openCtx, principal.TenantID, desktopUser); err != nil {
				if desktopbot.IsDesktopAsleep(err) || desktoppool.IsDesktopWake(err) {
					body["desktop_state"] = botmgmt.DesktopStateAsleep
					writeJSON(w, http.StatusOK, body)
					return
				}
				writeDesktopError(w, err)
				return
			}
			state = botmgmt.DesktopStateRunning
			body["desktop_state"] = state
		}
		if state != botmgmt.DesktopStateRunning {
			writeJSON(w, http.StatusOK, body)
			return
		}
		out, err := pool.Ctl(ctx, principal.TenantID, desktopUser, "", map[string]any{
			"op":      desktop.CtlScreen,
			"capture": true,
		})
		if err != nil {
			// The container was up but the frame read failed. A typed
			// asleep beats a 5xx: the screen may have just gone down, and
			// the viewer keeps its last frame either way.
			if desktopbot.IsDesktopAsleep(err) {
				body["desktop_state"] = botmgmt.DesktopStateAsleep
				writeJSON(w, http.StatusOK, body)
				return
			}
			writeDesktopError(w, err)
			return
		}
		for key, value := range out {
			if _, exists := body[key]; !exists {
				body[key] = value
			}
		}
		body["desktop_state"] = botmgmt.DesktopStateRunning
		writeJSON(w, http.StatusOK, body)
	}
}

// desktopInputRequest keeps only the keys the named action carries. The
// route passes the map straight to the desktop service, and stray keys a
// client smuggles in (`orientation`, `capture`, …) must never reach it —
// desktopd ignores them today, but the whitelist keeps that true even if
// the service grows new request fields.
func desktopInputRequest(in map[string]any) map[string]any {
	action, _ := in["action"].(string)
	var keep []string
	switch action {
	case "tap":
		keep = []string{"x", "y"}
	case "swipe":
		keep = []string{"x1", "y1", "x2", "y2", "duration_ms"}
	case "text":
		keep = []string{"text"}
	case "key":
		keep = []string{"code"}
	default:
		// Unknown action: forward untouched so the desktop service answers
		// its own typed refusal.
		return in
	}
	out := make(map[string]any, len(keep)+1)
	out["action"] = action
	for _, key := range keep {
		if value, exists := in[key]; exists {
			out[key] = value
		}
	}
	return out
}

// PostBotDesktopInputHandler POST /api/v1/bots/{id}/desktop/input
// One human touch (tap/swipe/text/key) on a tablet or phone bot's screen,
// injected over adb. Linux desktops are rejected here: they keep the
// noVNC/h264 input lane and its keyboard-claim machinery. The viewer sends
// device coordinates read from the frame answer, so none are rescaled.
func PostBotDesktopInputHandler(pool *desktoppool.Pool, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || pool == nil || bots == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil || in == nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid android input request")
			return
		}
		botID := r.PathValue("id")
		desktopUser, kind, orientation, err := bots.DesktopUserForScreenView(r.Context(), principal.TenantID, principal.UserID, botID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		ctx := r.Context()
		if kind != "" {
			ctx = desktoppool.WithDesktopKind(ctx, kind)
		}
		if orientation != "" {
			ctx = desktoppool.WithDesktopOrientation(ctx, orientation)
		}
		in = desktopInputRequest(in)
		in["op"] = desktop.CtlAndroidInput
		out, err := pool.Ctl(ctx, principal.TenantID, desktopUser, "", in)
		if err != nil {
			// A screen that just went down reports typed asleep; everything
			// else keeps the route's own message shape.
			if desktopbot.IsDesktopAsleep(err) {
				writeJSON(w, http.StatusOK, map[string]any{"ok": false, "desktop_state": botmgmt.DesktopStateAsleep})
				return
			}
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
