package httpapi

import (
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// GetBotWorkspaceTreeHandler GET /api/v1/bots/{bot_id}/workspace/tree?run_id=&path=
// Lists deliverable files inside the bot's persistent workspace without waking
// a stopped GUI desktop container (backed by desktopd Volume-Direct FS).
func GetBotWorkspaceTreeHandler(identity botAuthenticator, pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "code": "DESKTOP_POOL_UNAVAILABLE", "error": "desktop pool is unavailable"})
			return
		}
		botID := strings.TrimSpace(r.PathValue("bot_id"))
		runID := strings.TrimSpace(r.URL.Query().Get("run_id"))
		if strings.ContainsAny(botID, "/\\") || botID == ".." || strings.ContainsAny(runID, "/\\") || runID == ".." {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "WORKSPACE_PATH_INVALID", "error": "invalid bot_id or run_id"})
			return
		}
		target := strings.TrimSpace(r.URL.Query().Get("path"))
		if target == "" {
			if botID != "" || runID != "" {
				target = desktop.RunWorkDir(botID, runID)
			} else {
				target = path.Join(desktop.ContainerHome, "work")
			}
		}
		resolved, err := desktop.DeliverableContainerPath(target)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "WORKSPACE_PATH_INVALID", "error": err.Error()})
			return
		}
		entries, err := pool.ListDirEntries(r.Context(), principal.TenantID, principal.UserID, resolved)
		if err != nil && isMissingDirErr(err) {
			// Shared bots write under /home/desktop/work/main[/<run[:12]>].
			// When the caller omitted an explicit path and /work/<botID> does not
			// exist yet, fall back to the shared main folder so shared bots can
			// browse their workspace files seamlessly.
			if strings.TrimSpace(r.URL.Query().Get("path")) == "" && botID != "" && botID != "main" {
				sharedTarget := desktop.RunWorkDir("main", runID)
				if sharedResolved, rerr := desktop.DeliverableContainerPath(sharedTarget); rerr == nil {
					sharedEntries, serr := pool.ListDirEntries(r.Context(), principal.TenantID, principal.UserID, sharedResolved)
					if serr == nil {
						if sharedEntries == nil {
							sharedEntries = []desktoppool.DirEntry{}
						}
						writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": sharedResolved, "entries": sharedEntries})
						return
					}
					if !isMissingDirErr(serr) {
						writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "code": "WORKSPACE_LIST_FAILED", "error": serr.Error()})
						return
					}
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": resolved, "entries": []desktoppool.DirEntry{}})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "code": "WORKSPACE_LIST_FAILED", "error": err.Error()})
			return
		}
		if entries == nil {
			entries = []desktoppool.DirEntry{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": resolved, "entries": entries})
	}
}

// GetBotWorkspaceFileHandler GET /api/v1/bots/{bot_id}/workspace/file?path=
// Downloads one deliverable file from the bot's persistent workspace without
// waking a stopped GUI desktop container.
func GetBotWorkspaceFileHandler(identity botAuthenticator, pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "code": "DESKTOP_POOL_UNAVAILABLE", "error": "desktop pool is unavailable"})
			return
		}
		target := strings.TrimSpace(r.URL.Query().Get("path"))
		resolved, err := desktop.DeliverableContainerPath(target)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "WORKSPACE_PATH_INVALID", "error": err.Error()})
			return
		}
		filename := path.Base(resolved)
		disp := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
		if disp == "" {
			disp = "attachment"
		}
		// Prefer direct streaming (no 512 KiB base64 cap, zero container wake).
		if rc, size, serr := pool.StreamWorkspaceFile(r.Context(), principal.TenantID, principal.UserID, resolved); serr == nil {
			defer rc.Close()
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Disposition", disp)
			if size >= 0 {
				w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.Copy(w, rc)
			return
		} else if !errors.Is(serr, desktoppool.ErrStreamUnavailable) {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "code": "WORKSPACE_READ_FAILED", "error": serr.Error()})
			return
		}
		b64, err := pool.RunFile(r.Context(), principal.TenantID, principal.UserID, "link", resolved, "", "", "")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "code": "WORKSPACE_READ_FAILED", "error": err.Error()})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "code": "WORKSPACE_DECODE_FAILED", "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", disp)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}
}

func isMissingDirErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such file or directory")
}
