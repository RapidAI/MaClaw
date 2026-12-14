package acpagent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Permission option kinds defined by ACP v1.
const (
	PermissionAllowOnce      = "allow_once"
	PermissionAllowAlways    = "allow_always"
	PermissionRejectOnce     = "reject_once"
	PermissionRejectAlways   = "reject_always"
	PermissionOutcomeChosen  = "selected"
	PermissionOutcomeRefused = "cancelled"
)

// PermissionOption is one selectable answer of a permission request.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// PermissionRequest is a decoded session/request_permission call.
type PermissionRequest struct {
	SessionID  string             `json:"sessionId"`
	ToolCallID string             `json:"toolCallId"`
	ToolName   string             `json:"toolName"`
	Options    []PermissionOption `json:"options"`
}

// PermissionDecision is the client answer to a permission request.
type PermissionDecision struct {
	// OptionID selects one of the offered options. Empty means "cancelled".
	OptionID string
	// Cancelled refuses the request without picking an option.
	Cancelled bool
}

// PermissionDecider decides whether an agent request is allowed.
type PermissionDecider func(ctx context.Context, req PermissionRequest) (PermissionDecision, error)

// FileSystem is the client-side filesystem an ACP agent may reach through the
// fs/* methods. The GUI substitutes its own audited file tools; the cloud
// runner uses LocalFileSystem.
type FileSystem interface {
	ReadTextFile(path string) (string, error)
	WriteTextFile(path string, content string) error
}

// LocalFileSystem serves fs/* from disk, confined to a root directory.
type LocalFileSystem struct {
	Root string
}

// ReadTextFile reads a UTF-8 text file inside the root.
func (f LocalFileSystem) ReadTextFile(path string) (string, error) {
	resolved, err := f.resolve(path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// WriteTextFile writes a UTF-8 text file inside the root.
func (f LocalFileSystem) WriteTextFile(path string, content string) error {
	resolved, err := f.resolve(path)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(resolved); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(resolved, []byte(content), 0o644)
}

// resolve maps a path to an absolute path inside the root, refusing escapes.
func (f LocalFileSystem) resolve(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("acpagent: empty path")
	}
	if filepath.IsAbs(trimmed) {
		if f.Root == "" {
			return filepath.Clean(trimmed), nil
		}
		return withinRoot(f.Root, trimmed)
	}
	if f.Root == "" {
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	return withinRoot(f.Root, filepath.Join(f.Root, trimmed))
}

// ResolveWithinRoot maps path into root and refuses anything that escapes
// it. Hosts use it to keep a caller supplied directory inside the workspace
// the caller actually owns.
func ResolveWithinRoot(root, path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("acpagent: empty path")
	}
	if filepath.IsAbs(trimmed) {
		return withinRoot(root, trimmed)
	}
	return withinRoot(root, filepath.Join(root, trimmed))
}

func withinRoot(root, candidate string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absCandidate)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("acpagent: path %q escapes workspace root", candidate)
	}
	return absCandidate, nil
}

// AutoApprovePermission allows every request once. It is the default for
// headless runners whose operator already granted full access.
//
// ACP requires the answer to name one of the option ids the agent offered,
// so the decision picks the first allow option (allow_once before
// allow_always). Inventing an id would be rejected by the agent.
func AutoApprovePermission(_ context.Context, req PermissionRequest) (PermissionDecision, error) {
	if optionID, ok := AllowOptionID(req); ok {
		return PermissionDecision{OptionID: optionID}, nil
	}
	if len(req.Options) == 0 {
		// No options were offered: the agent accepts a bare allow.
		return PermissionDecision{OptionID: "allow-once"}, nil
	}
	return PermissionDecision{Cancelled: true}, nil
}

// AllowOptionID returns the option id of the first offered allow option.
//
// allow_once wins over allow_always: a delegated turn must not silently turn
// into a standing grant.
func AllowOptionID(req PermissionRequest) (string, bool) {
	for _, kind := range []string{PermissionAllowOnce, PermissionAllowAlways} {
		for _, option := range req.Options {
			if strings.EqualFold(option.Kind, kind) && strings.TrimSpace(option.OptionID) != "" {
				return option.OptionID, true
			}
		}
	}
	return "", false
}

// DenyPermission refuses every request.
func DenyPermission(context.Context, PermissionRequest) (PermissionDecision, error) {
	return PermissionDecision{Cancelled: true}, nil
}

// DefaultReverseHandler serves the agent→client requests a client-side ACP
// runtime must answer: permission requests and fs reads/writes.
//
// Unknown methods answer with method-not-found so the agent can fall back.
func DefaultReverseHandler(fs FileSystem, decide PermissionDecider) ReverseRequestHandler {
	if decide == nil {
		decide = DenyPermission
	}
	return func(req Request) (any, *RPCError) {
		switch req.Method {
		case "session/request_permission":
			return handlePermissionRequest(req, decide)
		case "fs/read_text_file":
			return handleReadTextFile(req, fs)
		case "fs/write_text_file":
			return handleWriteTextFile(req, fs)
		default:
			return nil, newRPCError(CodeMethodNotFound, "method not found: "+req.Method)
		}
	}
}

func handlePermissionRequest(req Request, decide PermissionDecider) (any, *RPCError) {
	var params PermissionRequest
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, newRPCError(CodeInvalidParams, "decode permission request: "+err.Error())
		}
	}
	decision, err := decide(context.Background(), params)
	if err != nil {
		return nil, newRPCError(CodeInternalError, "permission decision failed: "+err.Error())
	}
	if decision.Cancelled || decision.OptionID == "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": PermissionOutcomeRefused},
		}, nil
	}
	return map[string]any{
		"outcome": map[string]any{
			"outcome":  PermissionOutcomeChosen,
			"optionId": decision.OptionID,
		},
	}, nil
}

func handleReadTextFile(req Request, fs FileSystem) (any, *RPCError) {
	if fs == nil {
		return nil, newRPCError(CodeMethodNotFound, "client does not expose fs/read_text_file")
	}
	var params struct {
		Path  string `json:"path"`
		Line  int    `json:"line"`
		Limit int    `json:"limit"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, newRPCError(CodeInvalidParams, "decode read request: "+err.Error())
		}
	}
	content, err := fs.ReadTextFile(params.Path)
	if err != nil {
		return nil, newRPCError(CodeInternalError, "read file: "+err.Error())
	}
	return map[string]any{"content": sliceTextLines(content, params.Line, params.Limit)}, nil
}

// sliceTextLines applies the ACP fs/read_text_file line/limit window.
//
// line is 1-based and limit is a maximum line count; both are optional. A
// request that names neither returns the file untouched, so the trailing
// newline of a whole-file read is preserved.
func sliceTextLines(content string, line, limit int) string {
	if line <= 1 && limit <= 0 {
		return content
	}
	lines := strings.Split(content, "\n")
	start := line
	if start < 1 {
		start = 1
	}
	if start > len(lines) {
		return ""
	}
	end := len(lines)
	if limit > 0 && start-1+limit < end {
		end = start - 1 + limit
	}
	return strings.Join(lines[start-1:end], "\n")
}

func handleWriteTextFile(req Request, fs FileSystem) (any, *RPCError) {
	if fs == nil {
		return nil, newRPCError(CodeMethodNotFound, "client does not expose fs/write_text_file")
	}
	var params struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, newRPCError(CodeInvalidParams, "decode write request: "+err.Error())
		}
	}
	if err := fs.WriteTextFile(params.Path, params.Content); err != nil {
		return nil, newRPCError(CodeInternalError, "write file: "+err.Error())
	}
	return map[string]any{}, nil
}
