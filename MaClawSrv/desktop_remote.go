package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

const (
	desktopHubURLEnv   = "MACLAW_HUB_URL"
	desktopHubTokenEnv = "MACLAW_DESKTOP_API_TOKEN"
)

// desktopRemoteSession is set by tests. Production uses Hub.
var desktopRemoteSession func(ctx context.Context, tenantID, userID string) (desktopEndpoint, error)

// desktopRemoteApp is set by tests. Production sends the command through Hub
// to the Docker service, which may be on another machine.
var desktopRemoteApp func(ctx context.Context, tenantID, userID, display string, args []string) (string, error)

// desktopRemoteOpen is set by tests. Production asks Hub to start one GUI
// program on the user's display. The program is argv, not a shell command.
var desktopRemoteOpen func(ctx context.Context, tenantID, userID, display, program string, args []string) (string, error)

// desktopRemoteInstall is set by tests. Production asks Hub to apt-get install
// inside the user's desktop container.
var desktopRemoteInstall func(ctx context.Context, tenantID, userID string, packages []string) (string, error)

// desktopRemoteScreenshot is set by tests. Production asks Hub, which asks the
// Docker service that owns the user's desktop.
var desktopRemoteScreenshot func(ctx context.Context, tenantID, userID, display string) ([]byte, error)

// desktopRemoteSavedPath is set by tests that write a screenshot file.
// Production learns the path from Hub. A value other than DesktopShotPath is ignored.
var desktopRemoteSavedPath func(name string) string

type desktopHubClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func desktopHubConfigured() bool {
	return desktopHubClientFromEnv() != nil
}

func desktopHubClientFromEnv() *desktopHubClient {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv(desktopHubURLEnv)), "/")
	token := strings.TrimSpace(os.Getenv(desktopHubTokenEnv))
	if base == "" || token == "" {
		return nil
	}
	// Session is the bot screen open. A 2 minute client used to cancel that
	// call while adb connect was still inside redroidBootWait. Screenshot,
	// file, and app calls share this client; their own contexts stay shorter.
	return &desktopHubClient{baseURL: base, token: token, http: &http.Client{Timeout: desktop.RedroidOpenBudget}}
}

func (c *desktopHubClient) Session(ctx context.Context, tenantID, userID string) (desktopEndpoint, error) {
	var out struct {
		CDP          string                       `json:"cdp_url"`
		Display      string                       `json:"display"`
		Device       string                       `json:"desktop_type"`
		HostKind     string                       `json:"host_kind"`
		Capabilities *desktop.SessionCapabilities `json:"session_capabilities,omitempty"`
	}
	if err := c.post(ctx, "/api/v1/desktop-services/session", map[string]string{
		"tenant_id": tenantID,
		"user_id":   userID,
	}, &out); err != nil {
		return desktopEndpoint{}, err
	}
	// The computer's own screen is named by host_kind and display :gui.
	// The bot record may still say android_tablet. That kind stays in the
	// HTTP field and is not copied onto Device, or the round would refuse
	// action=computer as if this were a phone.
	if out.HostKind == "gui" && strings.TrimSpace(out.Display) == ":gui" {
		return desktopEndpoint{Display: ":gui", HostKind: "gui", Capabilities: out.Capabilities}, nil
	}
	// A phone or tablet has no browser. Its display is the adb serial of
	// the bot's own container, and the session is valid without a CDP URL.
	if desktop.BotDesktopTypeIsAndroid(out.Device) || desktop.ValidRedroidADBSerial(out.Display) {
		if !desktop.ValidRedroidADBSerial(out.Display) {
			return desktopEndpoint{}, desktopInvalidBodyError{}
		}
		return desktopEndpoint{Display: out.Display, Device: strings.TrimSpace(out.Device), Capabilities: out.Capabilities}, nil
	}
	if strings.TrimSpace(out.CDP) == "" || !desktop.ValidDisplay(out.Display) {
		return desktopEndpoint{}, desktopInvalidBodyError{}
	}
	return desktopEndpoint{CDP: out.CDP, Display: out.Display, Capabilities: out.Capabilities}, nil
}

// Memory reads the desktop container's used and limit bytes from Hub.
// Hub reads them from desktopd. This does not start the desktop.
// The memory gate prefers desktopd and uses this route only as a fallback.
func (c *desktopHubClient) Memory(ctx context.Context, tenantID, userID string) (int64, int64, error) {
	return c.memoryAt(ctx, "/api/v1/desktop-services/memory", tenantID, userID)
}

func (c *desktopHubClient) memoryAt(ctx context.Context, path, tenantID, userID string) (int64, int64, error) {
	var out struct {
		Used  int64 `json:"used_bytes"`
		Limit int64 `json:"limit_bytes"`
	}
	if err := c.post(ctx, path, map[string]string{
		"tenant_id": tenantID,
		"user_id":   userID,
	}, &out); err != nil {
		return 0, 0, err
	}
	return out.Used, out.Limit, nil
}

// errDesktopKept means Hub left the desktop running for a login that is
// still in progress. The handoff markers stay.
// errDesktopIdle means an isolated bot display was left running after the
// run finished. A finished login is cleared, and the logged-in page stays
// locked so the next command does not open a second browser.
var errDesktopKept = errors.New("desktop kept")
var errDesktopIdle = errors.New("desktop idle")

type desktopStopInstanceKey struct{}

func (c *desktopHubClient) Stop(ctx context.Context, tenantID, userID string) error {
	var out struct {
		Status string `json:"status"`
	}
	body := map[string]string{
		"tenant_id": tenantID,
		"user_id":   userID,
	}
	if instanceID, _ := ctx.Value(desktopStopInstanceKey{}).(string); strings.TrimSpace(instanceID) != "" {
		body["instance_id"] = strings.TrimSpace(instanceID)
	}
	if err := c.post(ctx, "/api/v1/desktop-services/stop", body, &out); err != nil {
		return err
	}
	switch strings.TrimSpace(out.Status) {
	case "stopped":
		return nil
	case "kept":
		return errDesktopKept
	case "idle":
		return errDesktopIdle
	default:
		return desktopInvalidBodyError{}
	}
}

func (c *desktopHubClient) Hold(ctx context.Context, tenantID, userID, instanceID, reason string) error {
	return c.post(ctx, "/api/v1/desktop-services/hold", map[string]string{
		"tenant_id":        tenantID,
		"user_id":          userID,
		"instance_id":      instanceID,
		"attention_reason": reason,
	}, nil)
}

func (c *desktopHubClient) App(ctx context.Context, tenantID, userID, display string, args []string) (string, error) {
	var out struct {
		Output string `json:"output"`
	}
	if err := c.post(ctx, "/api/v1/desktop-services/app", map[string]any{
		"tenant_id": tenantID,
		"user_id":   userID,
		"display":   display,
		"args":      args,
	}, &out); err != nil {
		return "", err
	}
	return out.Output, nil
}

func (c *desktopHubClient) Open(ctx context.Context, tenantID, userID, display, program string, args []string) (string, error) {
	var out struct {
		Output string `json:"output"`
	}
	if err := c.post(ctx, "/api/v1/desktop-services/open", map[string]any{
		"tenant_id": tenantID,
		"user_id":   userID,
		"display":   display,
		"program":   program,
		"args":      args,
	}, &out); err != nil {
		return "", err
	}
	return out.Output, nil
}

func (c *desktopHubClient) Install(ctx context.Context, tenantID, userID string, packages []string) (string, error) {
	raw, err := json.Marshal(map[string]any{
		"tenant_id": tenantID,
		"user_id":   userID,
		"packages":  packages,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/desktop-services/install", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: desktop.InstallClientTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("desktop service is unreachable: %s", err.Error())
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var parsed struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(payload, &parsed)
		message := strings.TrimSpace(parsed.Message)
		if message == "" {
			message = "desktop service rejected the install"
		}
		return "", fmt.Errorf("%s", message)
	}
	var out struct {
		Output string `json:"output"`
	}
	if len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, &out); err != nil {
			return "", fmt.Errorf("desktop service returned invalid status")
		}
	}
	return out.Output, nil
}

// localFileProbeBytes is how big a file write has to be before MaClawSrv
// asks Hub for a same-machine path without uploading the bytes. Smaller
// writes stay one request, which is what a public desktop already does.
const localFileProbeBytes = 32 << 10

func (c *desktopHubClient) File(ctx context.Context, tenantID, userID, action, filePath, content, oldString, newString string) (string, error) {
	var out struct {
		Output    string `json:"output"`
		DirectURL string `json:"direct_url"`
	}
	body := map[string]any{
		"tenant_id":  tenantID,
		"user_id":    userID,
		"action":     action,
		"path":       filePath,
		"content":    content,
		"old_string": oldString,
		"new_string": newString,
	}
	if len(content)+len(oldString)+len(newString) >= localFileProbeBytes {
		probe := map[string]any{
			"tenant_id": tenantID,
			"user_id":   userID,
			"action":    "read",
			"path":      filePath,
		}
		err := c.postLimitHeaders(ctx, "/api/v1/desktop-services/file", probe, &out, 1<<20, map[string]string{"X-Maclaw-Local-Probe": "1"})
		if err == nil && strings.TrimSpace(out.DirectURL) != "" {
			out.Output = ""
			if err := c.recoverDirect(ctx, "/api/v1/desktop-services/file", body, body, &out, 1<<20, out.DirectURL); err != nil {
				return "", err
			}
			return out.Output, nil
		}
		if err != nil && !localProbeContinue(err) {
			return "", err
		}
		out = struct {
			Output    string `json:"output"`
			DirectURL string `json:"direct_url"`
		}{}
		if err := c.postLimitHeaders(ctx, "/api/v1/desktop-services/file", body, &out, 1<<20, map[string]string{"X-Maclaw-Skip-Local": "1"}); err != nil {
			return "", err
		}
		return out.Output, nil
	}
	if err := c.postLimit(ctx, "/api/v1/desktop-services/file", body, &out, 1<<20); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.DirectURL) != "" {
		out.DirectURL = strings.TrimSpace(out.DirectURL)
		out.Output = ""
		if err := c.recoverDirect(ctx, "/api/v1/desktop-services/file", body, body, &out, 1<<20, out.DirectURL); err != nil {
			return "", err
		}
	}
	return out.Output, nil
}

type desktopNeedsScreenKey struct{}

// localProbeContinue is a probe that learned the bytes cannot stay local.
// A missing file on an older Hub is the same: the write itself still goes.
func localProbeContinue(err error) bool {
	var api *desktopAPIError
	if !errors.As(err, &api) {
		return false
	}
	if api.Code == "LOCAL_UNAVAILABLE" {
		return true
	}
	return api.Status == http.StatusNotFound
}

func (c *desktopHubClient) Bash(ctx context.Context, tenantID, userID, command string) (string, error) {
	needs, _ := ctx.Value(desktopNeedsScreenKey{}).(bool)
	var out struct {
		Output string `json:"output"`
		Code   string `json:"code"`
	}
	if err := c.post(ctx, "/api/v1/desktop-services/bash", map[string]any{
		"tenant_id":    tenantID,
		"user_id":      userID,
		"command":      command,
		"needs_screen": needs,
	}, &out); err != nil {
		return "", err
	}
	if out.Code == desktopbot.CodeScreenRequired {
		return "", &desktopbot.ScreenRequiredError{Output: out.Output}
	}
	return out.Output, nil
}

func (c *desktopHubClient) HTTP(ctx context.Context, tenantID, userID, rawURL string) (string, int, string, error) {
	var out struct {
		Body   string `json:"body"`
		Status int    `json:"status"`
		Kind   string `json:"content_type"`
	}
	if err := c.postLimit(ctx, "/api/v1/desktop-services/http", map[string]string{
		"tenant_id": tenantID,
		"user_id":   userID,
		"url":       rawURL,
	}, &out, 1<<20); err != nil {
		return "", 0, "", err
	}
	return out.Body, out.Status, out.Kind, nil
}

// DesktopProxyMode is the user's desktop egress setting as Hub reports it.
type DesktopProxyMode struct {
	Mode          string `json:"mode"`
	UserMode      string `json:"user_mode"`
	TenantDefault string `json:"tenant_default"`
	Locked        bool   `json:"locked"`
}

// ProxyMode reads the user's desktop proxy mode. Read-only: Hub offers no
// write on the service token, so a bot cannot switch it.
func (c *desktopHubClient) ProxyMode(ctx context.Context, tenantID, userID string) (DesktopProxyMode, error) {
	var out DesktopProxyMode
	err := c.postLimit(ctx, "/api/v1/desktop-services/proxy-mode", map[string]string{
		"tenant_id": tenantID,
		"user_id":   userID,
	}, &out, 1<<16)
	return out, err
}

// Screenshot returns a PNG of the user's desktop.
func (c *desktopHubClient) Screenshot(ctx context.Context, tenantID, userID, display string) ([]byte, error) {
	data, _, err := c.screenshot(ctx, tenantID, userID, display, "")
	return data, err
}

// screenshot returns the PNG and the desktop path when this capture wrote a file.
// An empty path means the image was captured and no file was written.
func (c *desktopHubClient) screenshot(ctx context.Context, tenantID, userID, display, name string) ([]byte, string, error) {
	var out struct {
		MIME      string `json:"mime"`
		Image     string `json:"image_base64"`
		Saved     string `json:"saved_path"`
		DirectURL string `json:"direct_url"`
	}
	body := map[string]string{
		"tenant_id": tenantID,
		"user_id":   userID,
		"display":   display,
	}
	if strings.TrimSpace(name) != "" {
		body["name"] = strings.TrimSpace(name)
	}
	if err := c.postLimit(ctx, "/api/v1/desktop-services/screenshot", body, &out, desktop.MaxScreenshotBytes*2); err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(out.DirectURL) != "" && strings.TrimSpace(out.Image) == "" {
		if err := c.recoverDirect(ctx, "/api/v1/desktop-services/screenshot", body, body, &out, desktop.MaxScreenshotBytes*2, out.DirectURL); err != nil {
			return nil, "", err
		}
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out.Image))
	if err != nil || !desktop.IsPNG(data) || len(data) > desktop.MaxScreenshotBytes {
		return nil, "", fmt.Errorf("desktop service returned an invalid screenshot")
	}
	saved := strings.TrimSpace(out.Saved)
	if strings.TrimSpace(name) == "" || saved != desktop.DesktopShotPath(name) {
		saved = ""
	}
	return data, saved, nil
}

func desktopStatusError(status int, payload []byte) error {
	var parsed struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(payload, &parsed)
	code := strings.TrimSpace(parsed.Code)
	if status == http.StatusServiceUnavailable && code == desktopbot.CodeDesktopWaking {
		return desktopbot.WakingError{}
	}
	if status == http.StatusConflict && code == desktopbot.CodeDesktopAsleep {
		return desktopbot.AsleepError{}
	}
	return &desktopAPIError{Status: status, Code: code, Msg: desktopRejectedMessage(payload)}
}

// desktopAPIError is a Hub rejection. Code and status are the contract.
// The message text is only for logs.
type desktopAPIError struct {
	Status int
	Code   string
	Msg    string
}

func (e *desktopAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Msg != "" {
		return e.Msg
	}
	return e.Code
}

// desktopUnreachableError is a transport failure. Callers classify it by
// type. The text stays the sentence older logs already print.
type desktopUnreachableError struct {
	cause error
}

func (e *desktopUnreachableError) Error() string {
	if e == nil || e.cause == nil {
		return "desktop service is unreachable"
	}
	return "desktop service is unreachable: " + e.cause.Error()
}

func (e *desktopUnreachableError) Unwrap() error { return e.cause }

// desktopInvalidBodyError is a 2xx body that is not the expected JSON.
type desktopInvalidBodyError struct {
	Status      int
	ContentType string
}

func (e desktopInvalidBodyError) Error() string {
	if e.Status > 0 || strings.TrimSpace(e.ContentType) != "" {
		return fmt.Sprintf("desktop service returned invalid status (http=%d content_type=%q)", e.Status, strings.TrimSpace(e.ContentType))
	}
	return "desktop service returned invalid status"
}

// desktopHubNotFound reports a Hub 404 whose code is NOT_FOUND. That status
// is not itself a missing resume target: a file or another resource uses
// the same code. The caller checks the instance it was resuming.
func desktopHubNotFound(err error) bool {
	var api *desktopAPIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound && api.Code == "NOT_FOUND"
}

func desktopRejectedMessage(payload []byte) string {
	var parsed struct {
		Message string `json:"message"`
		Error   any    `json:"error"`
	}
	if json.Unmarshal(payload, &parsed) == nil {
		if message := strings.TrimSpace(parsed.Message); message != "" {
			return message
		}
		switch errVal := parsed.Error.(type) {
		case string:
			if strings.TrimSpace(errVal) != "" {
				return strings.TrimSpace(errVal)
			}
		case map[string]any:
			if msg, ok := errVal["message"].(string); ok && strings.TrimSpace(msg) != "" {
				return strings.TrimSpace(msg)
			}
			if code, ok := errVal["code"].(string); ok && strings.TrimSpace(code) != "" {
				return strings.TrimSpace(code)
			}
		}
	}
	if raw := strings.TrimSpace(string(payload)); raw != "" && !strings.HasPrefix(raw, "<") {
		if len(raw) > 160 {
			raw = raw[:160]
		}
		return "desktop service rejected the request: " + raw
	}
	return "desktop service rejected the request"
}

func (c *desktopHubClient) post(ctx context.Context, path string, body any, dest any) error {
	return c.postLimit(ctx, path, body, dest, 1<<20)
}

// postDesktopTool sends one machine call. The body is run_id, tool_call_id,
// tenant, user, action, args, and display when a screen is needed.
func (c *desktopHubClient) postDesktopTool(ctx context.Context, call desktopToolCall) (desktopToolOutcome, error) {
	raw, err := desktopToolJSON(call)
	if err != nil {
		return desktopToolOutcome{}, err
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return desktopToolOutcome{}, err
	}
	var out struct {
		Output       string `json:"output"`
		AttachmentID string `json:"attachment_id"`
		Error        string `json:"error"`
		ExecutorID   string `json:"executor_id"`
		Volumes      string `json:"volumes"`
		Replaced     bool   `json:"replaced"`
		DirectURL    string `json:"direct_url"`
	}
	if fileArgsNeedProbe(payload) {
		err := c.postLimitHeaders(ctx, "/api/v1/desktop-services/tool", fileProbePayload(payload), &out, 1<<20, map[string]string{"X-Maclaw-Local-Probe": "1"})
		if err == nil && strings.TrimSpace(out.DirectURL) != "" {
			var local struct {
				Output string `json:"output"`
			}
			if err := c.recoverDirect(ctx, "/api/v1/desktop-services/tool", payload, desktopToolLocalFileBody(payload), &local, 1<<20, out.DirectURL); err != nil {
				return desktopToolOutcome{}, err
			}
			out.Output = local.Output
			return toolOutcome(out.Output, out.AttachmentID, out.Error, out.ExecutorID, out.Volumes, out.Replaced), nil
		}
		if err != nil && !localProbeContinue(err) {
			return desktopToolOutcome{}, err
		}
		out = struct {
			Output       string `json:"output"`
			AttachmentID string `json:"attachment_id"`
			Error        string `json:"error"`
			ExecutorID   string `json:"executor_id"`
			Volumes      string `json:"volumes"`
			Replaced     bool   `json:"replaced"`
			DirectURL    string `json:"direct_url"`
		}{}
		if err := c.postLimitHeaders(ctx, "/api/v1/desktop-services/tool", payload, &out, 1<<20, map[string]string{"X-Maclaw-Skip-Local": "1"}); err != nil {
			return desktopToolOutcome{}, err
		}
		return toolOutcome(out.Output, out.AttachmentID, out.Error, out.ExecutorID, out.Volumes, out.Replaced), nil
	}
	if err := c.post(ctx, "/api/v1/desktop-services/tool", payload, &out); err != nil {
		return desktopToolOutcome{}, err
	}
	action, _ := payload["action"].(string)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(action)), "file_") && strings.TrimSpace(out.DirectURL) != "" && strings.TrimSpace(out.Output) == "" {
		var local struct {
			Output string `json:"output"`
		}
		if err := c.recoverDirect(ctx, "/api/v1/desktop-services/tool", payload, desktopToolLocalFileBody(payload), &local, 1<<20, out.DirectURL); err != nil {
			return desktopToolOutcome{}, err
		}
		out.Output = local.Output
	}
	return toolOutcome(out.Output, out.AttachmentID, out.Error, out.ExecutorID, out.Volumes, out.Replaced), nil
}

func toolOutcome(output, attachment, errText, executor, volumes string, replaced bool) desktopToolOutcome {
	return desktopToolOutcome{
		Text:         output,
		AttachmentID: attachment,
		Err:          strings.TrimSpace(errText),
		ExecutorID:   strings.TrimSpace(executor),
		Volumes:      strings.TrimSpace(volumes),
		Replaced:     replaced,
	}
}

func fileArgsNeedProbe(payload map[string]any) bool {
	action, _ := payload["action"].(string)
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(action)), "file_") {
		return false
	}
	args, _ := payload["args"].(map[string]any)
	n := 0
	for _, key := range []string{"content", "old_string", "new_string"} {
		text, _ := args[key].(string)
		n += len(text)
	}
	return n >= localFileProbeBytes
}

// fileProbePayload asks whether the write can stay on the machine. It is a
// read, so an older Hub that ignores the probe header does not write an
// empty file.
func fileProbePayload(payload map[string]any) map[string]any {
	probe := map[string]any{}
	for key, value := range payload {
		if key != "args" {
			probe[key] = value
		}
	}
	probe["action"] = "file_read"
	args, _ := payload["args"].(map[string]any)
	path, _ := args["path"].(string)
	probe["args"] = map[string]any{"path": path}
	return probe
}

// desktopToolLocalFileBody is the file call desktopd accepts on the
// same-machine path. The tool name file_read becomes the action read.
func desktopToolLocalFileBody(payload map[string]any) map[string]any {
	action, _ := payload["action"].(string)
	wire := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(action)), "file_")
	body := map[string]any{
		"tenant_id": payload["tenant"],
		"user_id":   payload["user"],
		"action":    wire,
	}
	args, _ := payload["args"].(map[string]any)
	if args == nil {
		return body
	}
	for _, key := range []string{"path", "content", "old_string", "new_string"} {
		if value, ok := args[key]; ok {
			body[key] = value
		}
	}
	return body
}

func (c *desktopHubClient) postLimit(ctx context.Context, path string, body any, dest any, limit int64) error {
	return c.postLimitHeaders(ctx, path, body, dest, limit, nil)
}

// recoverDirect reads the same-machine desktopd. When that address does not
// answer, Hub carries the bytes on the tunnel instead of failing the call.
func (c *desktopHubClient) recoverDirect(ctx context.Context, path string, hubBody, localBody any, dest any, limit int64, direct string) error {
	err := c.postDirect(ctx, strings.TrimSpace(direct), localBody, dest, limit)
	if err == nil || ctx.Err() != nil || !directNeedsHub(err) {
		return err
	}
	return c.postLimitHeaders(ctx, path, hubBody, dest, limit, map[string]string{"X-Maclaw-Skip-Local": "1"})
}

// directNeedsHub is a shortcut that never ran: the address did not answer,
// or desktopd rejected the ticket. A container error already happened there
// and must not be run a second time through the tunnel.
func directNeedsHub(err error) bool {
	var api *desktopAPIError
	if errors.As(err, &api) {
		return api.Status == http.StatusNotFound
	}
	text := err.Error()
	return strings.Contains(text, "desktop service is unreachable") || strings.Contains(text, "desktop direct url is invalid")
}

func (c *desktopHubClient) postLimitHeaders(ctx context.Context, path string, body any, dest any, limit int64, headers map[string]string) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return &desktopUnreachableError{cause: err}
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, limit))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return desktopStatusError(resp.StatusCode, payload)
	}
	if dest != nil && len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, dest); err != nil {
			return desktopInvalidBodyError{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type")}
		}
	}
	return nil
}

// desktopDirectHTTP stays on the machine. The srv process proxy is how
// Hub is reached; a same-node screenshot or file must not follow it.
var desktopDirectHTTP = &http.Client{
	Timeout: 2 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		Proxy:           func(*http.Request) (*url.URL, error) { return nil, nil },
		DialContext:     (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		IdleConnTimeout: 30 * time.Second,
		MaxIdleConns:    4,
	},
}

// postDirect reads a screenshot or a file from the machine's own desktopd.
// The ticket in the URL is the authorization. The Hub bearer is not sent.
func (c *desktopHubClient) postDirect(ctx context.Context, rawURL string, body any, dest any, limit int64) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("desktop direct url is invalid")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := desktopDirectHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("desktop service is unreachable: %s", err.Error())
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, limit))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return desktopStatusError(resp.StatusCode, payload)
	}
	if dest != nil && len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, dest); err != nil {
			return desktopInvalidBodyError{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type")}
		}
	}
	return nil
}

// desktopRemoteStop is set by tests. Production asks Hub to stop the desktop.
var desktopRemoteStop func(ctx context.Context, tenantID, userID string) error

// desktopReleasePlan is the stop-or-keep choice of an owning run whose
// count could not hit zero because another occupy was still open.
type desktopReleasePlan struct {
	holdsAtStart int
	instanceID   string
	tenantID     string
	userID       string
	callerLeft   bool
}

// desktopRetiredLogin is a finished login set aside so the open that took
// the desktop can stop. The count and the person come back if that stop
// is not accepted.
type desktopRetiredLogin struct {
	holds      int
	prevSpent  int
	person     string
	personHeld bool
}

var (
	desktopRunsMu sync.Mutex
	desktopRuns   = map[string]int{}
	desktopHolds  = map[string]int{}
	// desktopSpentHolds is the part of desktopHolds that a finished
	// login already accounted for while a newer open still had the
	// desktop. That open's own handoff is the count above this.
	// An accepted stop clears these maps. A stop that does not land
	// puts the set-aside login back.
	desktopSpentHolds    = map[string]int{}
	desktopRetiredLogins = map[string]desktopRetiredLogin{}
	desktopReleasePlans  = map[string]desktopReleasePlan{}
	desktopHandoff       sync.Map
	desktopAttention     sync.Map
	desktopScan          sync.Map
	// desktopScanAcked remembers a popup the GUI already took, so a stored
	// turn result cannot put that scan_reason back on the next run read.
	desktopScanAcked sync.Map
	// desktopUserGates keep one user's stop and the next start apart.
	// Stopping writes the website login. Starting during that write would
	// open another browser and leave the login behind.
	desktopUserGates sync.Map
)

func desktopRunKey(tenantID, userID string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(userID)
}

// desktopAccount is the Hub account whose cloud desktop an instance drives.
// The MaClawSrv token's own tenant is not that account.
type desktopAccount struct {
	TenantID string
	UserID   string
}

// desktopUserByInstance maps an agent instance to the Hub account that owns
// its cloud desktop. hub_user_id and hub_tenant_id are that person. The
// MaClawSrv connection token may belong to a different service tenant.
var desktopUserByInstance sync.Map

// desktopDeviceByInstance and desktopOrientationByInstance remember the
// device class and last rotation Hub wrote on the instance, so screen_info
// can name them before desktopd has a live redroid display.
var (
	desktopDeviceByInstance      sync.Map
	desktopOrientationByInstance sync.Map
)

// desktopPrincipalByInstance maps an instance to the MaClawSrv principal
// that owns its runs (the caller's own account, not the desktop's Hub
// account). A background job's watcher starts its follow-up turn as that
// principal; without it no job of a Hub bot could resume (papers 11-11:
// 32 of 32 jobs had no principal, "resume not started").
var desktopPrincipalByInstance sync.Map

// desktopNoDesktopByInstance maps an instance to the hub_bot_desktop mark
// seen on its record. A bot created without a computer never joins the
// desktop lifecycle: its run holds no slot, records no handoff baseline,
// and its release can neither stop the owner's desktop nor drop a login
// in progress on it.
var desktopNoDesktopByInstance sync.Map

func desktopInstancePrincipal(instanceID string) (desktopAccount, bool) {
	value, ok := desktopPrincipalByInstance.Load(strings.TrimSpace(instanceID))
	if !ok {
		return desktopAccount{}, false
	}
	a, _ := value.(desktopAccount)
	return a, a.UserID != ""
}

func rememberDesktopOwner(instanceID string, metadata map[string]string, fallbackUser, fallbackTenant string) (string, string) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID != "" && strings.TrimSpace(fallbackUser) != "" {
		desktopPrincipalByInstance.Store(instanceID, desktopAccount{TenantID: strings.TrimSpace(fallbackTenant), UserID: strings.TrimSpace(fallbackUser)})
	}
	account := desktopAccount{
		TenantID: strings.TrimSpace(fallbackTenant),
		UserID:   strings.TrimSpace(fallbackUser),
	}
	bound := false
	if metadata != nil {
		if instanceID != "" {
			desktopNoDesktopByInstance.Store(instanceID, strings.TrimSpace(metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone)
			if kind := strings.TrimSpace(metadata[desktop.BotDesktopTypeMetadataKey]); desktop.BotDesktopTypeIsAndroid(kind) {
				desktopDeviceByInstance.Store(instanceID, kind)
			}
			if orient := strings.TrimSpace(metadata[desktop.BotDesktopOrientationMetadataKey]); orient != "" {
				desktopOrientationByInstance.Store(instanceID, orient)
			}
		}
		if user := strings.TrimSpace(metadata["hub_user_id"]); desktop.ValidUserID(user) {
			account.UserID = desktopBotUser(user, metadata)
			bound = true
		}
		if tenant := strings.TrimSpace(metadata["hub_tenant_id"]); validDesktopTenant(tenant) {
			account.TenantID = tenant
		}
	}
	// A missed read has no hub user. Keep the account already bound to this
	// instance. Storing the MaClaw service account instead would open a
	// different desktop and leave the website login behind.
	if !bound && instanceID != "" {
		if value, ok := desktopUserByInstance.Load(instanceID); ok {
			if cached, _ := value.(desktopAccount); cached.UserID != "" {
				return cached.UserID, cached.TenantID
			}
		}
		if metadata == nil {
			return account.UserID, account.TenantID
		}
		// This instance is a cloud-desktop bot and the person is not on it.
		// The MaClaw service account is a different desktop from the one noVNC opens.
		if strings.TrimSpace(metadata["hub_bot"]) == "1" {
			return "", ""
		}
	}
	if instanceID != "" && account.UserID != "" {
		desktopUserByInstance.Store(instanceID, account)
	}
	return account.UserID, account.TenantID
}

func validDesktopTenant(raw string) bool {
	raw = strings.TrimSpace(raw)
	return raw != "" && len(raw) <= 200 && !strings.ContainsAny(raw, "\r\n\x00")
}

func desktopOwner(scope agentruntime.Scope) agentruntime.Scope {
	value, ok := desktopUserByInstance.Load(strings.TrimSpace(scope.InstanceID))
	if !ok {
		return scope
	}
	account, _ := value.(desktopAccount)
	if account.UserID != "" {
		scope.UserID = account.UserID
	}
	if account.TenantID != "" {
		scope.TenantID = account.TenantID
	}
	return scope
}

func desktopHandoffKey(tenantID, userID, instanceID string) string {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return desktopRunKey(tenantID, userID)
	}
	return desktopRunKey(tenantID, userID) + "\x00" + instanceID
}

// desktopRemoteHold is set by tests. Production tells Hub immediately, before
// the message reply returns, so another bot cannot stop the login browser.
// The reason rides along: Hub learns the attention class from the reply
// seconds later, and without it the person's first "what is happening" poll
// comes back with nothing to say (2026-12-05: a payment handoff read as
// "stuck" for nine seconds).
var desktopRemoteHold func(ctx context.Context, tenantID, userID, instanceID, reason string) error

// desktopHandoffRun and desktopAttentionRun remember which run set the
// takeover flag. The flag belongs to that run: the reply that carries it has
// to be that run's reply, or a later turn answers for an ask it never made.
// An empty run id is a wildcard for callers that cannot name the run.
var desktopHandoffRun sync.Map
var desktopAttentionRun sync.Map

// desktopFlagRunID takes the first named run out of an optional argument.
func desktopFlagRunID(runID []string) string {
	for _, id := range runID {
		if id = strings.TrimSpace(id); id != "" {
			return id
		}
	}
	return ""
}

func noteDesktopAttention(tenantID, userID, instanceID, reason string, runID ...string) {
	// The channel takes a closed class or the host's own sentence, never
	// free text: the attention line is the host's voice.
	reason = desktopAttentionValue(reason)
	if reason == "" {
		return
	}
	key := desktopHandoffKey(tenantID, userID, instanceID)
	desktopAttention.Store(key, reason)
	desktopAttentionRun.Store(key, desktopFlagRunID(runID))
}

// desktopScanNotice is a pending GUI scan popup. Direction is to_android or
// to_gui. The bot stores it; the GUI opens the dialog and then clears it.
type desktopScanNotice struct {
	Reason    string
	Direction string
}

func noteDesktopScan(tenantID, userID, instanceID, reason, direction string) {
	reason = strings.TrimSpace(reason)
	direction = strings.TrimSpace(direction)
	if reason == "" || (direction != "to_android" && direction != "to_gui") {
		return
	}
	key := desktopHandoffKey(tenantID, userID, instanceID)
	// A new request is a new popup. The previous ack must not hide it.
	desktopScanAcked.Delete(key)
	clearStoredDesktopScan(tenantID, userID, instanceID)
	desktopScan.Store(key, desktopScanNotice{Reason: reason, Direction: direction})
}

func peekDesktopScan(tenantID, userID, instanceID string) (desktopScanNotice, bool) {
	value, ok := desktopScan.Load(desktopHandoffKey(tenantID, userID, instanceID))
	if !ok {
		return desktopScanNotice{}, false
	}
	notice, _ := value.(desktopScanNotice)
	if notice.Reason == "" {
		return desktopScanNotice{}, false
	}
	return notice, true
}

func takeDesktopScan(tenantID, userID, instanceID string) (desktopScanNotice, bool) {
	key := desktopHandoffKey(tenantID, userID, instanceID)
	value, ok := desktopScan.LoadAndDelete(key)
	// The ack itself is the fact. A second ack, or one that races a poll
	// which already consumed the notice, still has to block the stored copy.
	desktopScanAcked.Store(key, time.Now())
	if !ok {
		return desktopScanNotice{}, false
	}
	notice, _ := value.(desktopScanNotice)
	return notice, notice.Reason != ""
}

func scanAcked(tenantID, userID, instanceID string) bool {
	_, ok := desktopScanAcked.Load(desktopHandoffKey(tenantID, userID, instanceID))
	return ok
}

func takeDesktopTurn(tenantID, userID, instanceID string, runID ...string) (bool, string) {
	return takeDesktopHandoff(tenantID, userID, instanceID, runID...), takeDesktopAttention(tenantID, userID, instanceID, runID...)
}

// takeDesktopAttention hands the attention reason to the run that asked for
// it. A flag owned by another run stays where it is: that run is still the
// one whose reply has to carry it.
func takeDesktopAttention(tenantID, userID, instanceID string, runID ...string) string {
	key := desktopHandoffKey(tenantID, userID, instanceID)
	value, ok := desktopAttention.LoadAndDelete(key)
	owner, _ := desktopAttentionRun.LoadAndDelete(key)
	reason, _ := value.(string)
	if !ok {
		return ""
	}
	ownerID, _ := owner.(string)
	if want := desktopFlagRunID(runID); want != "" && ownerID != "" && ownerID != want {
		// Another run owns this flag. It stays where it is: that run's
		// reply is the one that has to carry it.
		desktopAttention.Store(key, reason)
		desktopAttentionRun.Store(key, ownerID)
		return ""
	}
	return strings.TrimSpace(reason)
}

// noteDesktopHold reserves the desktop for one business transaction without
// transferring its keyboard. A payment-approval question is such a hold: the
// person answers in chat while the bot retains control. A login, captcha, or
// manual payment is different; only those use noteDesktopHandoff.
func noteDesktopHold(tenantID, userID, instanceID string) {
	key := desktopRunKey(tenantID, userID)
	desktopRunsMu.Lock()
	desktopHolds[key]++
	// This open is reserving the desktop again. A finished login set aside
	// for it no longer needs to be put back.
	delete(desktopRetiredLogins, key)
	// Another bot of this user must not switch the page while this transaction
	// is waiting. desktopPersonInstance is an ownership pin, not evidence that
	// the person has keyboard control.
	if id := strings.TrimSpace(instanceID); id != "" && !desktopUnattended(id) {
		desktopPersonInstance.Store(key, id)
	}
	desktopRunsMu.Unlock()
}

// noteDesktopHandoff marks the takeover without naming why. Production
// handoff paths call noteDesktopHandoffReason: the reason decides the
// supervisor's takeover class (a payment handoff holds the screen for the
// payment ceiling), and only a reasoned handoff begins the supervisor
// takeover that protects the display.
func noteDesktopHandoff(tenantID, userID, instanceID string, runID ...string) {
	noteDesktopHandoffReason(tenantID, userID, instanceID, "", runID...)
}

func noteDesktopHandoffReason(tenantID, userID, instanceID, reason string, runID ...string) {
	// The reason rides to Hub as the attention_reason the client reads, so
	// it is a closed class and never free text.
	reason = desktopAttentionValue(reason)
	key := desktopHandoffKey(tenantID, userID, instanceID)
	desktopHandoff.Store(key, true)
	desktopHandoffRun.Store(key, desktopFlagRunID(runID))
	desktopHandoffAt.Store(key, time.Now())
	// The wait state is tracked apart from the reply flag: the flag is
	// consumed into the settling turn's reply seconds after the handoff is
	// raised, while the person may act on the desktop hours later. The
	// keepalive reads this map, not the flag (2026-12-04: iterating the
	// flag meant the loop ran over an empty map for the whole wait and the
	// display idle-stopped at the 10 minute line).
	// The first handoff of one wait starts the TTL clock; re-raising the
	// same wait does not stretch it.
	desktopHandoffWaiting.LoadOrStore(key, time.Now())
	desktopHandoffWaitReason.Store(key, strings.TrimSpace(reason))
	noteDesktopHold(tenantID, userID, instanceID)
	notifyDesktopHeld(tenantID, userID, instanceID, reason)
	beginDesktopHandoffTakeover(tenantID, userID, instanceID, reason)
}

// beginDesktopHandoffTakeover marks the bot's display taken over inside the
// desktop supervisor for every handoff, not only the request_takeover tool.
// The mark is the display's real protection while the person is away: the
// per-display watcher never idle-stops a taken-over screen and neither
// eviction path picks it. Without it the only protection was traffic, a
// paused run makes none, and the watcher stopped the payment page's display
// at the 10 minute idle line (2026-12-04: the person came back to a browser
// reloaded onto the shop homepage, the order page gone). The reason decides
// the supervisor's takeover class — a payment reason holds the screen for
// the payment ceiling, so the attention class is what must be passed, not a
// paraphrase. Best-effort: a failed ctl call must not eat the handoff; the
// keepalive is the second layer underneath.
func beginDesktopHandoffTakeover(tenantID, userID, instanceID, reason string) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		// The unreasoned compatibility path does not begin the supervisor
		// takeover: every production handoff names its reason, and a
		// reasonless one is a test wiring the flags directly.
		return
	}
	scope := agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID}
	if !desktopIsolatedBot(scope) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := desktopCtlCall(ctx, scope, "", map[string]any{"op": desktop.CtlTakeoverBegin, "reason": reason}); err != nil {
		log.Printf("[handoff] takeover begin failed user=%s instance=%s reason=%q: %v", userID, instanceID, reason, err)
		return
	}
	desktopHandoffTakeoverOK.Store(desktopHandoffKey(tenantID, userID, instanceID), true)
}

func notifyDesktopHeld(tenantID, userID, instanceID, reason string) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" || desktopUnattended(instanceID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if desktopRemoteHold != nil {
		_ = desktopRemoteHold(ctx, tenantID, userID, instanceID, reason)
		return
	}
	client := desktopHubClientFromEnv()
	if client == nil {
		return
	}
	_ = client.Hold(ctx, tenantID, userID, instanceID, reason)
}

// desktopResumeFocus remembers which bot handed the desktop to the person.
// Another bot of the same user must not switch the page while they are logging in.
var desktopResumeFocus sync.Map

// desktopLoginDocument stays set from the handoff until the continuation
// run ends. A reconnected browser must keep the same page. The one-shot
// resume flag only chooses that page the first time.
var desktopLoginDocument sync.Map

// desktopResumeUser is set until the handing-off bot attaches again.
// The handoff run ends before that, and must not drop the page lock.
var desktopResumeUser sync.Map

func noteDesktopResume(scope agentruntime.Scope) {
	desktopResumeFocus.Store(desktopResumeKey(scope), true)
	userKey := desktopRunKey(scope.TenantID, scope.UserID)
	desktopResumeUser.Store(userKey, true)
	desktopLoginDocument.Store(userKey, true)
}

func desktopLoginDocumentHeld(tenantID, userID string) bool {
	_, ok := desktopLoginDocument.Load(desktopRunKey(tenantID, userID))
	return ok
}

func desktopResumeKey(scope agentruntime.Scope) string {
	if id := strings.TrimSpace(scope.InstanceID); id != "" {
		return "instance\x00" + id
	}
	return desktopRunKey(scope.TenantID, scope.UserID)
}

func consumeDesktopResume(scope agentruntime.Scope) bool {
	_, ok := desktopResumeFocus.LoadAndDelete(desktopResumeKey(scope))
	if ok {
		desktopResumeUser.Delete(desktopRunKey(scope.TenantID, scope.UserID))
	}
	return ok
}

// desktopHandoffBelongsTo reports whether the takeover flag now stored for
// this desktop belongs to the named run. A flag left over from another run
// must not silence this turn's own handoff.
func desktopHandoffBelongsTo(tenantID, userID, instanceID string, runID ...string) bool {
	key := desktopHandoffKey(tenantID, userID, instanceID)
	if _, ok := desktopHandoff.Load(key); !ok {
		return false
	}
	owner, ok := desktopHandoffRun.Load(key)
	if !ok {
		return true
	}
	ownerID, _ := owner.(string)
	return ownerID == "" || ownerID == desktopFlagRunID(runID)
}

// takeDesktopHandoff hands the takeover flag to the run that asked for it.
// A flag owned by another run stays where it is, so one run's handoff never
// rides another run's reply.
func takeDesktopHandoff(tenantID, userID, instanceID string, runID ...string) bool {
	key := desktopHandoffKey(tenantID, userID, instanceID)
	value, ok := desktopHandoff.LoadAndDelete(key)
	owner, _ := desktopHandoffRun.LoadAndDelete(key)
	at, _ := desktopHandoffAt.Load(key)
	desktopHandoffAt.Delete(key)
	flag, _ := value.(bool)
	if !ok || !flag {
		return false
	}
	ownerID, _ := owner.(string)
	if want := desktopFlagRunID(runID); want != "" && ownerID != "" && ownerID != want {
		// Another run owns this flag. It stays where it is: that run's
		// reply is the one that has to carry it.
		desktopHandoff.Store(key, true)
		desktopHandoffRun.Store(key, ownerID)
		if at != nil {
			desktopHandoffAt.Store(key, at)
		}
		return false
	}
	// The reply carrying this handoff is what truly opens the person's
	// wait. Re-assert it here: a model that keeps driving the browser after
	// raising the handoff (against its instruction) attaches again and
	// clears the wait mid-turn, and without this the reply would ask the
	// person to act on a scene nothing protects. The first handoff's clock
	// stands when the entry survived; a cleared one restarts at the reply.
	desktopHandoffWaiting.LoadOrStore(key, time.Now())
	return true
}

// desktopPersonInstance is the bot whose user is logging in on the shared desktop.
// Other work for that user must not stop or drive the desktop until this bot continues.
var desktopPersonInstance sync.Map

// desktopUnattendedInstances are scheduled runs. Nobody is at the desktop,
// so a login wall must not hold the desktop or block the user's bots.
var desktopUnattendedInstances sync.Map

func markDesktopUnattended(instanceID string) func() {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return func() {}
	}
	desktopUnattendedInstances.Store(instanceID, true)
	return func() { desktopUnattendedInstances.Delete(instanceID) }
}

func desktopUnattended(instanceID string) bool {
	_, ok := desktopUnattendedInstances.Load(strings.TrimSpace(instanceID))
	return ok
}

// occupyUserDesktop starts this user's cloud desktop for one run and stops it
// when that user has no run left. A login or captcha handoff keeps the desktop
// up until the same bot finishes the follow-up. Another bot finishing in
// between must not shut the desktop down while the person is still logging in.
// A missing Hub configuration does not start or stop a desktop. The run
// still clears the logged-in document hold when it ends.
func occupyUserDesktop(ctx context.Context, tenantID, userID, instanceID string) func() {
	release, _ := occupyUserDesktopRun(ctx, tenantID, userID, instanceID)
	return release
}

// occupyUserDesktopRun is occupyUserDesktop with a flag the async finish
// sets. A repeated admission occupies before it knows the run already
// exists. That release only drops the extra count. When it is the release
// that reaches zero while the owner's choice is still stored, it applies
// that choice. After the owner has already finished, the same release
// still must not treat itself as the follow-up that clears the login.
func occupyUserDesktopRun(ctx context.Context, tenantID, userID, instanceID string) (func(), *bool) {
	userID = strings.TrimSpace(userID)
	instanceID = strings.TrimSpace(instanceID)
	if userID == "" {
		return func() {}, nil
	}
	if none, _ := desktopNoDesktopByInstance.Load(instanceID); none == true {
		// A computerless bot's run can never use this desktop, so it must
		// not count toward the owner's desktop holds: releasing it could
		// stop a desktop kept up for a real login, or clear the
		// still-logging-in marker another bot's continuation needs.
		return func() {}, nil
	}
	if desktopRemoteSession == nil && desktopRemoteStop == nil && !desktopHubConfigured() {
		return func() { releaseLoggedInDocument(tenantID, userID) }, nil
	}
	key := desktopRunKey(tenantID, userID)
	// A failed open still counts. Hub may already have started the desktop,
	// and this run can open it again while the command is executing. Stopping
	// here would leave that later desktop with no run to shut it down.
	// Count this run before opening, and hold the user gate across the open,
	// so a stop that is still writing the website login cannot clear it.
	gate := desktopUserGate(key)
	var holdsAtStart int
	owned := true
	func() {
		gate.Lock()
		defer gate.Unlock()
		desktopRunsMu.Lock()
		desktopRuns[key]++
		holdsAtStart = desktopHolds[key]
		desktopRunsMu.Unlock()
		// No open here: the desktop wakes on the first step that needs it
		// (ensureDesktopRound). Writing, research and API steps run with the
		// computer asleep.
	}()
	return func() {
		desktopRunsMu.Lock()
		desktopRuns[key]--
		left := desktopRuns[key]
		if left < 0 {
			desktopRuns[key] = 0
			left = 0
		}
		stop := false
		stopTenant, stopUser, stopInstance := tenantID, userID, instanceID
		callerLeft := ctx.Err() != nil && !desktopUnattended(instanceID)
		if left == 0 {
			plan, planned := desktopReleasePlans[key]
			delete(desktopReleasePlans, key)
			if !owned && planned {
				stop = decideDesktopRelease(key, plan.instanceID, plan.holdsAtStart)
				stopTenant, stopUser, stopInstance = plan.tenantID, plan.userID, plan.instanceID
				callerLeft = plan.callerLeft
			} else if !owned {
				stop = decideUnownedDesktopRelease(key)
			} else {
				stop = decideDesktopRelease(key, instanceID, holdsAtStart)
			}
		} else if owned {
			desktopReleasePlans[key] = desktopReleasePlan{
				holdsAtStart: holdsAtStart,
				instanceID:   instanceID,
				tenantID:     tenantID,
				userID:       userID,
				callerLeft:   callerLeft,
			}
		}
		// Snapshot the login this decision saw. A newer open can change
		// the count or the person before the stop runs, and that newer
		// handoff has to stay.
		var stopHolds int
		var stopPerson string
		var stopPersonHeld bool
		if stop {
			stopHolds = desktopHolds[key]
			if person, held := desktopPersonInstance.Load(key); held {
				stopPerson, _ = person.(string)
				stopPersonHeld = true
			}
		}
		desktopRunsMu.Unlock()
		// The caller went away before this run could answer. The person may
		// already be on this browser. Stopping, or clearing the page lock,
		// would drop the website login. A scheduled run has nobody waiting,
		// so it still stops.
		// A handoff leaves the desktop up. The page lock stays while the
		// person is still signing in, and drops only after that continuation
		// has finished and nobody is waiting.
		if left == 0 && !callerLeft && !stop {
			releaseLoggedInDocument(stopTenant, stopUser)
		}
		if !stop || callerLeft {
			// The continuation already set the finished login aside. This
			// open is disconnected before it can stop, so that login has
			// to come back. A handoff recorded above leaves it unset.
			if stop && callerLeft {
				desktopRunsMu.Lock()
				restoreRetiredDesktopLogin(key)
				desktopRunsMu.Unlock()
			}
			return
		}
		// A newer run may already be opening this same desktop. Stopping
		// anyway would discard the website login that run is about to use.
		// The page lock stays until this stop is accepted, so that run keeps
		// the same logged-in page.
		gate.Lock()
		defer gate.Unlock()
		desktopRunsMu.Lock()
		busy := desktopRuns[key] > 0
		if busy {
			// The continuation already chose to stop. Leaving the old
			// login markers would make this newer open look unfinished,
			// so its release would keep the desktop. Set that login
			// aside. A handoff this open already recorded changes the
			// count or the person and stays. If the stop is not
			// accepted, or this open's caller has disconnected, the
			// login is put back. The page lock stays with this open.
			retireFinishedDesktopLogin(key, stopHolds, stopPersonHeld, stopPerson)
		}
		desktopRunsMu.Unlock()
		if busy {
			return
		}
		err := releaseUserDesktop(context.Background(), stopTenant, stopUser, stopInstance)
		if err != nil && !errors.Is(err, errDesktopIdle) {
			// Hub kept the desktop for a login still in progress, or the
			// stop did not land. A login set aside for this open is still
			// the one a later release must not shut down.
			desktopRunsMu.Lock()
			restoreRetiredDesktopLogin(key)
			desktopRunsMu.Unlock()
			return
		}
		// Drop the handoff only after the stop is accepted. Hub can keep
		// the desktop, and a disconnect skips the stop. Those paths
		// put a set-aside login back, so the count and the person stay.
		// Clearing earlier lets the next repeated admission shut a
		// desktop that is still up. An isolated display stays up (idle):
		// the finished login is cleared, and the page lock is not. A login
		// that started while that stop was in flight changed the count or
		// the person, and stays.
		desktopRunsMu.Lock()
		if errors.Is(err, errDesktopIdle) {
			current, held := desktopPersonInstance.Load(key)
			currentID, _ := current.(string)
			if desktopHolds[key] != stopHolds || held != stopPersonHeld || currentID != stopPerson {
				desktopRunsMu.Unlock()
				return
			}
		}
		desktopHolds[key] = 0
		delete(desktopSpentHolds, key)
		delete(desktopRetiredLogins, key)
		desktopPersonInstance.Delete(key)
		desktopRunsMu.Unlock()
		if errors.Is(err, errDesktopIdle) {
			return
		}
		releaseLoggedInDocument(stopTenant, stopUser)
	}, &owned
}

// decideUnownedDesktopRelease is the last release of an occupy that did not
// admit the run, after the owning run already applied its own choice and
// dropped the saved plan. A live hold or a person still on the desktop
// means that choice was to keep it. A hold a finished login already
// accounted for does not count. An accepted stop clears the hold and the
// person together. When Hub keeps the desktop, both stay.
// This release must not clear the login itself. With neither signal, the
// extra open is the only thing left, so it stops.
func decideUnownedDesktopRelease(key string) bool {
	if desktopActiveHolds(key) > 0 {
		return false
	}
	if _, held := desktopPersonInstance.Load(key); held {
		return false
	}
	return true
}

// decideDesktopRelease reports whether the desktop stops once its run count
// hits zero. The hold baseline belongs to the run that owns the turn.
func decideDesktopRelease(key, instanceID string, holdsAtStart int) bool {
	handedOff := desktopActiveHolds(key) > desktopActiveBaseline(key, holdsAtStart)
	person, _ := desktopPersonInstance.Load(key)
	personID, _ := person.(string)
	switch {
	case handedOff:
		if instanceID != "" && !desktopUnattended(instanceID) {
			desktopPersonInstance.Store(key, instanceID)
		}
		return false
	case personID != "" && personID == instanceID && !desktopUnattended(instanceID):
		// Same bot finished the login. The count and the person stay until
		// the stop is accepted; see the release that calls this.
		return true
	case personID != "":
		return false
	default:
		return true
	}
}

// desktopActiveHolds is the handoff count that still means someone is
// logging in. desktopRunsMu is held. A finished login can leave its count
// in place while a newer open is using the desktop; that part does not
// keep the desktop.
func desktopActiveHolds(key string) int {
	n := desktopHolds[key] - desktopSpentHolds[key]
	if n < 0 {
		return 0
	}
	return n
}

func desktopActiveBaseline(key string, holdsAtStart int) int {
	n := holdsAtStart - desktopSpentHolds[key]
	if n < 0 {
		return 0
	}
	return n
}

// retireFinishedDesktopLogin drops a login the continuation already
// finished, when a newer open took the desktop before the stop could run.
// desktopRunsMu is held. A handoff recorded after this decision changes
// the count or the person and is left in place. The raw count stays so
// that newer handoff still sits above the baseline its open captured.
func retireFinishedDesktopLogin(key string, holds int, personHeld bool, personID string) {
	current, held := desktopPersonInstance.Load(key)
	currentID, _ := current.(string)
	if desktopHolds[key] != holds || held != personHeld || currentID != personID {
		return
	}
	// This login was already set aside. A later open can reach the same
	// decision while the person is gone. Replacing the saved login would
	// forget who was signing in, and a stop Hub does not accept could
	// not put that person back.
	if prev, ok := desktopRetiredLogins[key]; ok && prev.holds == holds && !personHeld {
		return
	}
	prevSpent := desktopSpentHolds[key]
	desktopRetiredLogins[key] = desktopRetiredLogin{
		holds:      holds,
		prevSpent:  prevSpent,
		person:     personID,
		personHeld: personHeld,
	}
	if holds > 0 {
		desktopSpentHolds[key] = holds
	} else {
		delete(desktopSpentHolds, key)
	}
	desktopPersonInstance.Delete(key)
}

// restoreRetiredDesktopLogin puts a set-aside login back. desktopRunsMu
// is held. A newer handoff changes the count or stores a person, and
// that login is left as it is.
func restoreRetiredDesktopLogin(key string) {
	retired, ok := desktopRetiredLogins[key]
	if !ok {
		return
	}
	_, held := desktopPersonInstance.Load(key)
	if held || desktopHolds[key] != retired.holds || desktopSpentHolds[key] != retired.holds {
		delete(desktopRetiredLogins, key)
		return
	}
	if retired.prevSpent > 0 {
		desktopSpentHolds[key] = retired.prevSpent
	} else {
		delete(desktopSpentHolds, key)
	}
	if retired.personHeld {
		desktopPersonInstance.Store(key, retired.person)
	}
	delete(desktopRetiredLogins, key)
}

func desktopUserGate(key string) *sync.Mutex {
	gate, _ := desktopUserGates.LoadOrStore(key, &sync.Mutex{})
	return gate.(*sync.Mutex)
}

func releaseLoggedInDocument(tenantID, userID string) {
	// The handoff run ends while the person is still logging in.
	// Clearing here would let the next connection open a new document.
	if _, waiting := desktopResumeUser.Load(desktopRunKey(tenantID, userID)); waiting {
		return
	}
	desktopLoginDocument.Delete(desktopRunKey(tenantID, userID))
	key, err := desktop.UserKey(tenantID, userID)
	if err != nil {
		return
	}
	binding := desktopBindingFor(key)
	binding.mu.Lock()
	session := binding.session
	binding.mu.Unlock()
	if session == nil {
		return
	}
	desktopKeepLoggedInDocument(session, false)
}

func releaseDesktopPerson(instanceID string) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	type idleDesktop struct {
		tenantID   string
		userID     string
		runKey     string
		instanceID string
	}
	var idle []idleDesktop
	var unlockPage []idleDesktop
	// Hold the run lock across both scans. A set-aside login is not in the
	// live map, and putting it back takes this same lock. Looking first and
	// deleting later lets that put-back land in between.
	desktopRunsMu.Lock()
	desktopPersonInstance.Range(func(key, value any) bool {
		id, _ := value.(string)
		if id != instanceID {
			return true
		}
		runKey, ok := key.(string)
		if !ok {
			desktopPersonInstance.Delete(key)
			return true
		}
		desktopPersonInstance.Delete(key)
		delete(desktopHolds, runKey)
		delete(desktopSpentHolds, runKey)
		delete(desktopRetiredLogins, runKey)
		tenantID, userID, _ := strings.Cut(runKey, "\x00")
		item := idleDesktop{tenantID: tenantID, userID: userID, runKey: runKey, instanceID: instanceID}
		unlockPage = append(unlockPage, item)
		// Another bot of this user may still be in the browser. Stopping
		// here would drop the website login that run is using.
		if desktopRuns[runKey] <= 0 {
			idle = append(idle, item)
		}
		return true
	})
	for runKey, retired := range desktopRetiredLogins {
		if !retired.personHeld || retired.person != instanceID {
			continue
		}
		current, held := desktopPersonInstance.Load(runKey)
		currentID, _ := current.(string)
		if held && currentID != instanceID {
			// A newer login is on this desktop. Drop only the token that
			// would put the deleted bot back over them.
			delete(desktopRetiredLogins, runKey)
			continue
		}
		delete(desktopRetiredLogins, runKey)
		desktopPersonInstance.Delete(runKey)
		if held {
			delete(desktopHolds, runKey)
			delete(desktopSpentHolds, runKey)
			tenantID, userID, _ := strings.Cut(runKey, "\x00")
			item := idleDesktop{tenantID: tenantID, userID: userID, runKey: runKey, instanceID: instanceID}
			unlockPage = append(unlockPage, item)
			if desktopRuns[runKey] <= 0 {
				idle = append(idle, item)
			}
			continue
		}
		// The hold count stays spent. The next release still decides to
		// stop. Clearing only that spent count would look like a live
		// handoff and leave the desktop up with nobody logged in.
		if desktopRuns[runKey] > 0 {
			continue
		}
		tenantID, userID, _ := strings.Cut(runKey, "\x00")
		item := idleDesktop{tenantID: tenantID, userID: userID, runKey: runKey, instanceID: instanceID}
		unlockPage = append(unlockPage, item)
		idle = append(idle, item)
	}
	desktopRunsMu.Unlock()
	desktopResumeFocus.Delete("instance\x00" + instanceID)
	for _, item := range unlockPage {
		desktopLoginDocument.Delete(item.runKey)
		desktopResumeUser.Delete(item.runKey)
		releaseLoggedInDocument(item.tenantID, item.userID)
	}
	for _, item := range idle {
		gate := desktopUserGate(item.runKey)
		gate.Lock()
		desktopRunsMu.Lock()
		busy := desktopRuns[item.runKey] > 0
		current, held := desktopPersonInstance.Load(item.runKey)
		currentID, _ := current.(string)
		someoneElse := held && currentID != "" && currentID != item.instanceID
		desktopRunsMu.Unlock()
		if !busy && !someoneElse {
			_ = releaseUserDesktop(context.Background(), item.tenantID, item.userID, item.instanceID)
		}
		gate.Unlock()
	}
}

func desktopPersonInstanceID(scope agentruntime.Scope) (string, bool) {
	value, ok := desktopPersonInstance.Load(desktopRunKey(scope.TenantID, scope.UserID))
	id, _ := value.(string)
	id = strings.TrimSpace(id)
	return id, ok && id != ""
}

func releaseUserDesktop(ctx context.Context, tenantID, userID, instanceID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, desktopStopInstanceKey{}, strings.TrimSpace(instanceID))
	if desktopRemoteStop != nil {
		return desktopRemoteStop(ctx, tenantID, userID)
	}
	client := desktopHubClientFromEnv()
	if client == nil {
		return nil
	}
	return client.Stop(ctx, tenantID, userID)
}
