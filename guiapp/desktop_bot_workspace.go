package guiapp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// DesktopBotWorkspaceEntry mirrors desktoppool.DirEntry returned by Hub's
// zero-wake GET /api/v1/bots/{bot_id}/workspace/tree endpoint.
type DesktopBotWorkspaceEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir"`
	Size      int64  `json:"size"`
	MtimeUnix int64  `json:"mtime_unix"`
}

// DesktopBotWorkspaceTree is one directory listing of a bot's cloud workspace.
type DesktopBotWorkspaceTree struct {
	Path    string                     `json:"path"`
	Entries []DesktopBotWorkspaceEntry `json:"entries"`
}

// ListDesktopBotWorkspaceTree fetches a bot's persistent cloud workspace
// directory from Hub without waking the desktop container.
func (a *App) ListDesktopBotWorkspaceTree(botID, runID, remotePath string) (DesktopBotWorkspaceTree, error) {
	empty := DesktopBotWorkspaceTree{Entries: []DesktopBotWorkspaceEntry{}}
	if a == nil {
		return empty, fmt.Errorf("app unavailable")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return empty, fmt.Errorf("bot id is required")
	}
	if desktopBotExchangeOverride == nil {
		if _, _, err := a.getHubCredentials(); err != nil {
			return empty, err
		}
	}
	q := url.Values{}
	if r := strings.TrimSpace(runID); r != "" {
		q.Set("run_id", r)
	}
	if p := strings.TrimSpace(remotePath); p != "" {
		q.Set("path", p)
	}
	apiPath := "/api/v1/bots/" + url.PathEscape(botID) + "/workspace/tree"
	if enc := q.Encode(); enc != "" {
		apiPath += "?" + enc
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		OK      bool                       `json:"ok"`
		Path    string                     `json:"path"`
		Entries []DesktopBotWorkspaceEntry `json:"entries"`
	}
	if err := a.desktopBotCall(ctx, http.MethodGet, apiPath, nil, &out, 20*time.Second); err != nil {
		return empty, err
	}
	if out.Entries == nil {
		out.Entries = []DesktopBotWorkspaceEntry{}
	}
	return DesktopBotWorkspaceTree{
		Path:    out.Path,
		Entries: out.Entries,
	}, nil
}

// workspaceDownloadDir returns the local folder where cloud workspace files
// downloaded for preview are stored. Tests may override it.
var workspaceDownloadDirOverride string

func workspaceLocalDirForBot(botID string) (string, error) {
	safeBot := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, strings.TrimSpace(botID))
	if safeBot == "" || safeBot == "." || safeBot == ".." {
		safeBot = "main"
	}
	if workspaceDownloadDirOverride != "" {
		return filepath.Join(workspaceDownloadDirOverride, safeBot), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "MaClaw", safeBot, "workspace"), nil
}

// DownloadDesktopBotWorkspaceFile streams one deliverable file from Hub's
// zero-wake workspace endpoint into the bot's local workspace folder and
// returns the saved local path.
func (a *App) DownloadDesktopBotWorkspaceFile(botID, remotePath string) (string, error) {
	if a == nil {
		return "", fmt.Errorf("app unavailable")
	}
	botID = strings.TrimSpace(botID)
	remotePath = strings.TrimSpace(remotePath)
	if botID == "" || remotePath == "" {
		return "", fmt.Errorf("bot id and remote path are required")
	}
	hubURL, token, err := a.getHubCredentials()
	if err != nil {
		return "", err
	}
	machineID := ""
	if cfg, err := a.LoadConfig(); err == nil {
		machineID = strings.TrimSpace(groupDiscussionAgentID(cfg))
	}
	q := url.Values{}
	q.Set("path", remotePath)
	targetURL := strings.TrimRight(hubURL, "/") + "/api/v1/bots/" + url.PathEscape(botID) + "/workspace/file?" + q.Encode()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if machineID != "" {
		req.Header.Set("X-Machine-ID", machineID)
	}
	resp, err := botFileHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return "", fmt.Errorf("workspace download failed: %s", msg)
	}
	localDir, err := workspaceLocalDirForBot(botID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return "", err
	}
	name := path.Base(strings.ReplaceAll(remotePath, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return '_'
		}
		if r < 0x20 {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." || name == "/" {
		name = "file"
	}
	dest := filepath.Join(localDir, name)
	tmp, err := os.CreateTemp(localDir, ".ws-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		cleanup()
		return "", err
	}
	return dest, nil
}
