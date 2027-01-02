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

// desktopToolCall is the worker's machine call. The body has no conversation.
type desktopToolCall struct {
	RunID      string         `json:"run_id"`
	ToolCallID string         `json:"tool_call_id"`
	Tenant     string         `json:"tenant"`
	User       string         `json:"user"`
	Action     string         `json:"action"`
	Args       map[string]any `json:"args"`
	Display    string         `json:"display,omitempty"`
}

// desktopToolRoutes are desktopd's existing POST /v1/desktops/* names.
// None of them is a model loop.
var desktopToolRoutes = map[string]string{
	"screenshot":    "screenshot",
	"file_read":     "file",
	"file_write":    "file",
	"file_edit":     "file",
	"file_list":     "file",
	"bash":          "bash",
	"http":          "http",
	"install":       "install",
	"app_open":      "open",
	"app_list":      "app",
	"app_run":       "app",
	"computer":      "app",
	"click":         "ctl",
	"type":          "ctl",
	"press":         "ctl",
	"probe":         "ctl",
	"app_probe":     "ctl",
	"navigate":      "ctl",
	"script":        "ctl",
	"skill_run":     "ctl",
	"task_run":      "ctl",
	"clipboard_get": "ctl",
	"clipboard_set": "ctl",
	"window_list":   "ctl",
	"window":        "ctl",
	"screen_info":   "ctl",
	"wait":          "ctl",
	"session":       "session",
	"stop":          "stop",
}

func desktopToolRoute(action string) (string, error) {
	route, ok := desktopToolRoutes[strings.ToLower(strings.TrimSpace(action))]
	if !ok || route == "" {
		return "", fmt.Errorf("unknown desktop action %s", strings.TrimSpace(action))
	}
	return route, nil
}

func parseDesktopToolCall(raw []byte) (desktopToolCall, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return desktopToolCall{}, fmt.Errorf("invalid desktop tool call")
	}
	for key := range fields {
		switch key {
		case "run_id", "tool_call_id", "tenant", "user", "action", "args", "display":
		default:
			return desktopToolCall{}, fmt.Errorf("desktop tool call rejected %s", key)
		}
	}
	var call desktopToolCall
	if err := json.Unmarshal(raw, &call); err != nil {
		return desktopToolCall{}, fmt.Errorf("invalid desktop tool call")
	}
	if args, ok := fields["args"]; ok {
		var argFields map[string]json.RawMessage
		if err := json.Unmarshal(args, &argFields); err != nil {
			return desktopToolCall{}, fmt.Errorf("invalid desktop tool args")
		}
		for key := range argFields {
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "messages", "memory", "send_to_user", "conversation", "history", "transcript":
				return desktopToolCall{}, fmt.Errorf("desktop tool call rejected %s", key)
			}
		}
	}
	call.RunID = strings.TrimSpace(call.RunID)
	call.ToolCallID = strings.TrimSpace(call.ToolCallID)
	call.Tenant = strings.TrimSpace(call.Tenant)
	call.User = strings.TrimSpace(call.User)
	call.Action = strings.ToLower(strings.TrimSpace(call.Action))
	call.Display = strings.TrimSpace(call.Display)
	if call.RunID == "" || call.ToolCallID == "" || call.Tenant == "" || call.User == "" || call.Action == "" {
		return desktopToolCall{}, fmt.Errorf("desktop tool call is incomplete")
	}
	if _, err := desktopToolRoute(call.Action); err != nil {
		return desktopToolCall{}, err
	}
	return call, nil
}

// PostDesktopToolHandler is the worker's one machine call. Hub forwards it
// to desktopd's existing route. The container does not run a model.
func PostDesktopToolHandler(pool *desktoppool.Pool, bots ...*botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop tool call")
			return
		}
		call, err := parseDesktopToolCall(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", err.Error())
			return
		}
		ctx := withEdgeCaller(withEdgeOrigin(r.Context(), r), r)
		if route, routeErr := desktopToolRoute(call.Action); routeErr == nil && route == "file" {
			direct, directErr := issueLocalDataURL(ctx, pool, call.Tenant, call.User, "file")
			if directErr != nil {
				writeDesktopError(w, directErr)
				return
			}
			if direct != "" {
				writeJSON(w, http.StatusOK, map[string]any{
					"direct_url":  direct,
					"output":      "",
					"executor_id": "assigned",
					"volumes":     "desktops,home,opt,usr-local",
					"replaced":    false,
				})
				return
			}
			if localProbe(r) {
				writeError(w, http.StatusConflict, "LOCAL_UNAVAILABLE", "local desktop path is not available")
				return
			}
		}
		text, attachmentID, err := dispatchDesktopTool(ctx, pool, call, bots...)
		noteDesktopToolUse(r.Context(), pool, call, err)
		if err == nil && call.Action == "screen_info" {
			// Store only a rotation that landed. A failed rotate must not
			// become the orientation the next screen read reports.
			rotated := toolArgString(call.Args, "orientation")
			if rotated == "" {
				rotated = toolArgString(call.Args, "rotate")
			}
			for _, b := range bots {
				b.NoteDesktopCtl(call.Tenant, call.User, map[string]any{
					"op": desktop.CtlScreen, "orientation": rotated,
				})
			}
		}
		var required *desktopbot.ScreenRequiredError
		if errors.As(err, &required) {
			writeJSON(w, http.StatusOK, map[string]any{
				"output":        required.Error(),
				"code":          desktopbot.CodeScreenRequired,
				"attachment_id": attachmentID,
				"executor_id":   "assigned",
				"volumes":       "desktops,home,opt,usr-local",
				"replaced":      false,
			})
			return
		}
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"output":        text,
			"attachment_id": attachmentID,
			"executor_id":   "assigned",
			"volumes":       "desktops,home,opt,usr-local",
			"replaced":      false,
		})
	}
}

// noteDesktopToolUse records a bot step that drove the desktop screen
// (screenshot, app, open, and the supervisor ops such as click, type and
// navigate), so the 电脑 tab can show the live picture while the bot is
// really using it. bash, file, http and install run headless and do not
// count. A stop drops the record. A failed step records nothing. The
// session route records itself with the page it returned.
func noteDesktopToolUse(ctx context.Context, pool *desktoppool.Pool, call desktopToolCall, err error) {
	if pool == nil || err != nil {
		return
	}
	route, routeErr := desktopToolRoute(call.Action)
	if routeErr != nil {
		return
	}
	switch route {
	case "screenshot", "app", "open", "ctl":
		noteDesktopScreenUse(ctx, pool, call.Tenant, call.User)
	case "stop":
		// An owner desktop's record is dropped by StopDesktop once the
		// screen has stopped. An isolated bot display stays up, so a stop
		// of that user must not clear the picture.
		if _, bot := desktop.SplitDesktopUser(call.User); bot == "" {
			pool.ForgetBotGUIUse(call.Tenant, call.User)
		}
	}
}

// noteDesktopScreenUse records a successful screen-touching step and, when
// the screen is already up, that desktop user's own noVNC page. It never
// starts or pins the desktop. Headless tools must not call it.
func noteDesktopScreenUse(ctx context.Context, pool *desktoppool.Pool, tenantID, userID string) {
	if pool == nil || strings.TrimSpace(userID) == "" {
		return
	}
	novnc, _ := pool.PeekDesktopView(ctx, tenantID, userID)
	pool.NoteBotGUIUse(tenantID, userID, novnc)
}

func dispatchDesktopTool(ctx context.Context, pool *desktoppool.Pool, call desktopToolCall, bots ...*botmgmt.Service) (string, string, error) {
	route, err := desktopToolRoute(call.Action)
	if err != nil {
		return "", "", err
	}
	switch route {
	case "screenshot":
		_, path, err := pool.Screenshot(ctx, call.Tenant, call.User, call.Display, toolArgString(call.Args, "name"))
		if err != nil {
			return "", "", err
		}
		if strings.TrimSpace(path) == "" {
			path = "screenshot:" + call.ToolCallID
		}
		return "", path, nil
	case "file":
		wire := strings.TrimPrefix(call.Action, "file_")
		text, err := pool.RunFile(ctx, call.Tenant, call.User, wire, toolArgString(call.Args, "path"), toolArgRaw(call.Args, "content"), toolArgRaw(call.Args, "old_string"), toolArgRaw(call.Args, "new_string"))
		return text, "", err
	case "bash":
		needs, _ := call.Args["needs_screen"].(bool)
		deviceCtx, _ := desktopDeviceContext(ctx, bots, call.Tenant, call.User)
		text, err := pool.RunBashScreen(deviceCtx, call.Tenant, call.User, toolArgString(call.Args, "command"), needs)
		return text, "", err
	case "http":
		body, status, kind, err := pool.RunHTTP(ctx, call.Tenant, call.User, toolArgString(call.Args, "url"))
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf("%d %s\n%s", status, kind, body), "", nil
	case "install":
		deviceCtx, _ := desktopDeviceContext(ctx, bots, call.Tenant, call.User)
		text, err := pool.RunInstall(deviceCtx, call.Tenant, call.User, toolArgStrings(call.Args, "packages"))
		return text, "", err
	case "open":
		text, err := pool.RunOpen(ctx, call.Tenant, call.User, call.Display, toolArgString(call.Args, "program"), toolArgStrings(call.Args, "args"))
		return text, "", err
	case "app":
		// A steps/actions batch is expanded by the worker (paste guard, one
		// xdotool call per step). RunApp only takes args, so a batch here
		// would run nothing and still report success.
		if desktopToolHasBatch(call.Args) {
			return "", "", fmt.Errorf("desktop %s steps run on the worker; send app args, not a steps batch", call.Action)
		}
		text, err := pool.RunApp(ctx, call.Tenant, call.User, call.Display, toolArgStrings(call.Args, "args"))
		return text, "", err
	case "session":
		// A tablet or phone bot drives its own redroid container. The kind
		// is on the bot record, so the session opens the right device
		// without the worker naming it.
		deviceCtx, kind := desktopDeviceContext(ctx, bots, call.Tenant, call.User)
		session, err := pool.OpenDesktop(deviceCtx, call.Tenant, call.User)
		if err != nil {
			return "", "", err
		}
		// The worker gets only display and cdp_url; the noVNC page stays in
		// Hub for the 电脑 tab of this bot step.
		pool.NoteBotGUIUse(call.Tenant, call.User, session.Novnc)
		cdp, cdpErr := desktopSessionBrowserCDP(deviceCtx, call.Tenant, call.User, session)
		if cdpErr != nil {
			return "", "", cdpErr
		}
		reply := map[string]string{"display": session.Display, "cdp_url": cdp, "desktop_type": kind}
		if desktopSessionIsHostScreen(session) {
			reply["host_kind"] = "gui"
		}
		raw, err := json.Marshal(reply)
		return string(raw), "", err
	case "stop":
		out, err := pool.StopDesktop(ctx, call.Tenant, call.User)
		if err != nil {
			return "", "", err
		}
		if status := strings.TrimSpace(out.Status); status != "" {
			return status, "", nil
		}
		return "stopped", "", nil
	case "ctl":
		request, ctx := desktopToolCtlRequest(ctx, call, bots)
		out, err := pool.Ctl(ctx, call.Tenant, call.User, call.Display, request)
		if err != nil {
			return "", "", err
		}
		raw, err := json.Marshal(out)
		return string(raw), "", err
	default:
		return "", "", fmt.Errorf("unknown desktop route %s", route)
	}
}

func toolArgString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	text, _ := args[key].(string)
	return strings.TrimSpace(text)
}

func toolArgRaw(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	text, _ := args[key].(string)
	return text
}

func toolArgStrings(args map[string]any, key string) []string {
	if args == nil {
		return nil
	}
	switch value := args[key].(type) {
	case []string:
		return value
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

// desktopToolCtlRequest turns a worker ctl action into the supervisor op.
// A screen read with no rotation carries the stored device and last
// orientation, so a tablet or phone is not answered as a Linux desktop.
func desktopToolCtlRequest(ctx context.Context, call desktopToolCall, bots []*botmgmt.Service) (map[string]any, context.Context) {
	request := map[string]any{"action": call.Action, "args": call.Args}
	if call.Action != "screen_info" {
		return request, ctx
	}
	orient := toolArgString(call.Args, "orientation")
	if orient == "" {
		orient = toolArgString(call.Args, "rotate")
	}
	if orient != "" {
		request["orientation"] = orient
		return request, ctx
	}
	// A tablet or phone answers with its own device, not the owner's
	// Linux screen.
	ctx, _ = desktopDeviceContext(ctx, bots, call.Tenant, call.User)
	return request, ctx
}

// desktopToolHasBatch reports a steps or actions list without plain args.
func desktopToolHasBatch(args map[string]any) bool {
	if len(toolArgStrings(args, "args")) > 0 {
		return false
	}
	for _, key := range []string{"steps", "actions"} {
		if list, ok := args[key].([]any); ok && len(list) > 0 {
			return true
		}
	}
	return false
}
