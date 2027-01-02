package desktopd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/httpgzip"
)

// Handler is the Docker service API Hub calls, plus the /admin operator
// panel when a state directory is configured. stateDir may be empty to keep
// the API-only behaviour of older deployments. proxyKeys and egress may be
// nil; when set, the panel's proxy-token and egress-proxy APIs resolve from
// the same file-backed sources the forward proxy and the desktop service use.
func Handler(svc *Service, token, stateDir string, proxyKeys *ProxyKeySource, egress *EgressSource) http.Handler {
	token = strings.TrimSpace(token)
	if svc != nil && token != "" {
		// The H.264 stream derives its per display credential from this
		// key. It never leaves the process.
		svc.h264Key = token
	}
	LoadPanelResources(stateDir)
	admin := newAdminServer(svc, token, stateDir, adminPage, proxyKeys, egress)
	// /v1/* accepts the primary DESKTOPD_TOKEN and every key issued through
	// the admin panel.
	authOK := func(r *http.Request) bool {
		return admin.tokenAccepted(bearerToken(r))
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpHandler(svc))
	registerMRDPLeaseRoutes(mux, svc, authOK)
	mux.Handle("GET /admin", admin)
	mux.Handle("/admin/", admin)
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		info := BuildInfo()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"proxy":            SnapshotProxyMetrics(),
			"component":        info.Component,
			"version":          info.Version,
			"protocol_version": info.ProtocolVersion,
			"commit":           info.Commit,
			"built_at":         info.BuiltAt,
			"version_info":     info,
			"isolation":        svc.IsolationStatus(),
			"mrdp":             MRDPCapabilitiesSummary(),
			// publish tells the Hub admin which address this desktop
			// hands out for a picture, and whether the Hub can dial it.
			"publish": svc.PublishStatus(),
		})
	})
	// GET /v1/capabilities reports what this service can do right now:
	// the device kinds a bot can have here, the images it needs, and the
	// host prerequisites (adb, binderfs) that are missing. The Hub admin
	// reads it to show an operator, and this process's own panel uses it
	// to offer the repairs.
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		writeJSON(w, http.StatusOK, svc.Capabilities(r.Context()))
	})
	// POST /v1/repair starts one maintenance action on this service:
	// rebuild a desktop image that is missing, or mount the host
	// binderfs the Android containers need. It is the same action the
	// admin panel offers, on the API the Hub already authenticates with,
	// so the Hub admin can repair a service without a login here.
	mux.HandleFunc("POST /v1/repair", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			Target string `json:"target"`
			Image  string `json:"image"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		out, err := svc.Repair(r.Context(), in.Target, in.Image)
		if err != nil {
			if errors.Is(err, ErrInvalid) {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	if svc != nil && svc.HubLink != nil {
		svc.HubLink.Keys = admin
		svc.HubLink.CapabilitySnapshot = svc.Capabilities
		registerHubLinkRoutes(mux, svc.HubLink, authOK)
	}
	registerWindowsViewRoutes(mux, svc, authOK)
	registerMacOSViewRoutes(mux, svc, authOK)
	mux.HandleFunc("POST /v1/desktops/memory", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		rep, err := svc.Memory(r.Context(), in.TenantID, in.UserID)
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rep)
	})
	mux.HandleFunc("GET /v1/windows/pocketnt", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		status, err := svc.PocketNTCheck(r.Context())
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("POST /v1/windows/pocketnt/update", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		status, err := svc.PocketNTUpdate(r.Context())
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("POST /v1/desktops", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			Image    string `json:"image"`
			Memory   string `json:"memory"`
			CPUs     string `json:"cpus"`
			ShmSize  string `json:"shm_size"`
			// ProxyMode is the Hub's effective mode for this user; it
			// restores the mode after a host restart lost or never had it.
			ProxyMode string `json:"proxy_mode"`
			// The egress route of this desktop. The legacy proxy_mode maps
			// onto the same routes.
			Route      string `json:"route"`
			ProxyURL   string `json:"proxy_url"`
			RelayURL   string `json:"relay_url"`
			RelayToken string `json:"relay_token"`
			// FallbackRoutes are the routes below the chosen one, in
			// order: the account route, the tenant default, the built-in
			// default. The desktop tries them one by one.
			FallbackRoutes []NetworkRoute `json:"fallback_routes"`
			WakeReason     string         `json:"wake_reason"`
			DesktopType    string         `json:"desktop_type"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if !applyProxyMode(w, r, svc, in.TenantID, in.UserID, desktopRouteFields{
			ProxyMode: in.ProxyMode, Route: in.Route, ProxyURL: in.ProxyURL,
			RelayURL: in.RelayURL, RelayToken: in.RelayToken,
			FallbackRoutes: in.FallbackRoutes, DesktopType: in.DesktopType,
		}) {
			return
		}
		desktop, err := svc.Create(r.Context(), Spec{
			TenantID: in.TenantID, UserID: in.UserID, Image: in.Image,
			Memory: in.Memory, CPUs: in.CPUs, ShmSize: in.ShmSize,
			WakeReason: in.WakeReason,
		})
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, desktop)
	})
	mux.HandleFunc("POST /v1/desktops/session", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			Image    string `json:"image"`
			Memory   string `json:"memory"`
			CPUs     string `json:"cpus"`
			ShmSize  string `json:"shm_size"`
			// ProxyMode is the Hub's effective mode for this user; it
			// restores the mode after a host restart lost or never had it.
			ProxyMode string `json:"proxy_mode"`
			// The egress route of this desktop. The legacy proxy_mode maps
			// onto the same routes.
			Route      string `json:"route"`
			ProxyURL   string `json:"proxy_url"`
			RelayURL   string `json:"relay_url"`
			RelayToken string `json:"relay_token"`
			// FallbackRoutes are the routes below the chosen one, in
			// order: the account route, the tenant default, the built-in
			// default. The desktop tries them one by one.
			FallbackRoutes []NetworkRoute `json:"fallback_routes"`
			WakeReason     string         `json:"wake_reason"`
			DesktopType    string         `json:"desktop_type"`
			Orientation    string         `json:"orientation"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if !applyProxyMode(w, r, svc, in.TenantID, in.UserID, desktopRouteFields{
			ProxyMode: in.ProxyMode, Route: in.Route, ProxyURL: in.ProxyURL,
			RelayURL: in.RelayURL, RelayToken: in.RelayToken,
			FallbackRoutes: in.FallbackRoutes, DesktopType: in.DesktopType,
		}) {
			return
		}
		session, err := svc.OpenSession(r.Context(), Spec{
			TenantID: in.TenantID, UserID: in.UserID, Image: in.Image,
			Memory: in.Memory, CPUs: in.CPUs, ShmSize: in.ShmSize,
			WakeReason: in.WakeReason, DesktopType: in.DesktopType,
			Orientation: in.Orientation,
		})
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, session)
	})
	// POST /v1/desktops/view returns the typed picture of a screen that is
	// already running. It never starts, restores, or refreshes last_activity.
	// desktop_state is running, asleep, display_stopped, or unavailable.
	// unavailable is a failed read and still answers 200: an empty novnc_url
	// alone is a stopped screen, and the two must not be confused. A redroid
	// screen answers running with device fields and no novnc_url.
	mux.HandleFunc("POST /v1/desktops/view", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			// DesktopType is the caller's knowledge of the device class. It
			// re-seeds the redroid record after a desktopd restart lost it,
			// so a phone or tablet viewer never lands on the Linux branch.
			DesktopType string `json:"desktop_type"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		session, err := svc.ViewState(r.Context(), Spec{TenantID: in.TenantID, UserID: in.UserID, DesktopType: in.DesktopType})
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, session)
	})
	// POST /v1/desktops/nudge turns a running screen's picture back on.
	// It does not start a stopped screen. A stopped screen stays a /view
	// miss so the caller can offer 唤醒.
	mux.HandleFunc("POST /v1/desktops/nudge", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if err := svc.NudgeSession(r.Context(), Spec{TenantID: in.TenantID, UserID: in.UserID}); err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	// POST /v1/desktops/proxy-mode switches one user's desktop egress
	// route. It takes the new route fields (route, proxy_url, relay_url,
	// relay_token) and the legacy mode field of an older Hub. It takes
	// effect on the next connection; open tunnels of that desktop are
	// dropped so the browser reconnects on the new route. The
	// fallback_routes array carries the routes below the chosen one, in
	// order: the desktop tries them one by one when a route cannot be
	// served.
	mux.HandleFunc("POST /v1/desktops/proxy-mode", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			// Mode is the legacy route field of an older Hub. It maps onto
			// the same routes as route.
			Mode       string `json:"mode"`
			Route      string `json:"route"`
			ProxyURL   string `json:"proxy_url"`
			RelayURL   string `json:"relay_url"`
			RelayToken string `json:"relay_token"`
			// FallbackRoutes are the routes below the chosen one, in
			// order: the account route, the tenant default, the built-in
			// default. The desktop tries them one by one.
			FallbackRoutes []NetworkRoute `json:"fallback_routes"`
			// DesktopType is the kind of the desktop the route belongs
			// to. It tells the host how a bot of its own leaves the
			// machine: a phone has an address of its own, a Linux bot
			// gets a proxy entry of its own.
			DesktopType string `json:"desktop_type"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if svc.ProxyModes == nil {
			writeErr(w, http.StatusConflict, "proxy modes are not enabled on this host")
			return
		}
		if separable, reason := svc.ProxyModes.RouteSeparable(in.TenantID, in.UserID); !separable {
			// This desktop leaves the machine with another desktop, so a
			// route of its own cannot be used. It is not stored: an entry
			// no container reads would only look like it works.
			writeJSON(w, http.StatusOK, map[string]any{"applied": false, "reason": reason})
			return
		}
		fields := desktopRouteFields{
			Route:          in.Route,
			ProxyURL:       in.ProxyURL,
			RelayURL:       in.RelayURL,
			RelayToken:     in.RelayToken,
			ProxyMode:      in.Mode,
			FallbackRoutes: in.FallbackRoutes,
		}
		route, fallbacks, ok, err := fields.networkChain()
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if !ok {
			// A request without any route leaves the desktop without one
			// of its own, like the legacy endpoint did. The routes below
			// it, when the request carries any, are kept: they name the
			// tenant default and the built-in one.
			route = NetworkRoute{Route: desktop.RouteDefault}
		}
		chain := append([]NetworkRoute{route}, fallbacks...)
		changed, err := svc.ProxyModes.SetRouteChain(r.Context(), in.TenantID, in.UserID, chain)
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		// A bot leaves the machine by its own way out: a phone has an
		// address of its own, a Linux bot gets a proxy entry of its own.
		// The host says whether that entry could be opened, so the Hub
		// never reports a route as in effect when it is not.
		if _, botID := desktop.SplitDesktopUser(in.UserID); botID != "" {
			applied, reason, proxyURL := svc.applyBotNetwork(r.Context(), in.TenantID, in.UserID, in.DesktopType)
			writeJSON(w, http.StatusOK, map[string]any{
				"mode":      svc.ProxyModes.Mode(in.TenantID, in.UserID),
				"changed":   changed,
				"applied":   applied,
				"reason":    reason,
				"proxy_url": proxyURL,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"mode": svc.ProxyModes.Mode(in.TenantID, in.UserID), "changed": changed, "applied": true})
	})

	mux.HandleFunc("POST /v1/desktops/ensure", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID    string `json:"tenant_id"`
			UserID      string `json:"user_id"`
			Image       string `json:"image"`
			Memory      string `json:"memory"`
			CPUs        string `json:"cpus"`
			ShmSize     string `json:"shm_size"`
			WakeReason  string `json:"wake_reason"`
			DesktopType string `json:"desktop_type"`
			Orientation string `json:"orientation"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		err := svc.Ensure(r.Context(), Spec{
			TenantID: in.TenantID, UserID: in.UserID, Image: in.Image,
			Memory: in.Memory, CPUs: in.CPUs, ShmSize: in.ShmSize,
			WakeReason: in.WakeReason, DesktopType: in.DesktopType,
			Orientation: in.Orientation,
		})
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "running"})
	})
	mux.HandleFunc("POST /v1/desktops/app", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string   `json:"tenant_id"`
			UserID   string   `json:"user_id"`
			Display  string   `json:"display"`
			Args     []string `json:"args"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		text, err := svc.App(r.Context(), in.TenantID, in.UserID, in.Display, in.Args)
		if err != nil {
			if errors.Is(err, ErrInvalid) {
				writeServiceErr(w, err)
				return
			}
			message := desktop.AppFailureText(text, err)
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": message, "message": message})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": text})
	})
	mux.HandleFunc("POST /v1/desktops/open", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string   `json:"tenant_id"`
			UserID   string   `json:"user_id"`
			Display  string   `json:"display"`
			Program  string   `json:"program"`
			Args     []string `json:"args"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		text, err := svc.Open(r.Context(), in.TenantID, in.UserID, in.Display, in.Program, in.Args)
		if err != nil {
			if errors.Is(err, ErrInvalid) {
				writeServiceErr(w, err)
				return
			}
			message := desktop.OpenFailureText(in.Program, text, err)
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": message, "message": message})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": text})
	})
	mux.HandleFunc("POST /v1/desktops/file", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID  string `json:"tenant_id"`
			UserID    string `json:"user_id"`
			Action    string `json:"action"`
			Path      string `json:"path"`
			Content   string `json:"content"`
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		}
		if !decodeLimited(w, r, 1<<20, &in) {
			return
		}
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "read", "bytes", "link", "write", "edit", "list":
		default:
			writeOp(w, "", fmt.Errorf("%w: file action is invalid", ErrInvalid))
			return
		}
		if err := svc.EnsureTools(r.Context(), Spec{TenantID: in.TenantID, UserID: in.UserID}); err != nil {
			writeServiceErr(w, err)
			return
		}
		var text string
		var err error
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "read":
			text, err = svc.ReadFile(r.Context(), in.TenantID, in.UserID, in.Path)
		case "bytes":
			text, err = svc.ReadBytes(r.Context(), in.TenantID, in.UserID, in.Path)
		case "link":
			text, err = svc.ReadDesktopLink(r.Context(), in.TenantID, in.UserID, in.Path)
		case "write":
			text, err = svc.WriteFile(r.Context(), in.TenantID, in.UserID, in.Path, in.Content)
		case "edit":
			text, err = svc.EditFile(r.Context(), in.TenantID, in.UserID, in.Path, in.OldString, in.NewString)
		case "list":
			text, err = svc.ListFile(r.Context(), in.TenantID, in.UserID, in.Path)
		default:
			err = fmt.Errorf("%w: file action is invalid", ErrInvalid)
		}
		writeOp(w, text, err)
	})
	mux.HandleFunc("POST /v1/desktops/file-tree", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			Path     string `json:"path"`
		}
		if !decodeLimited(w, r, 64<<10, &in) {
			return
		}
		if err := svc.EnsureTools(r.Context(), Spec{TenantID: in.TenantID, UserID: in.UserID}); err != nil {
			writeServiceErr(w, err)
			return
		}
		entries, err := svc.ListDirEntries(r.Context(), in.TenantID, in.UserID, in.Path)
		if err != nil {
			writeOp(w, "", err)
			return
		}
		if entries == nil {
			entries = []DirEntry{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": in.Path, "entries": entries})
	})
	mux.HandleFunc("POST /v1/desktops/file-stream", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			Path     string `json:"path"`
		}
		if !decodeLimited(w, r, 64<<10, &in) {
			return
		}
		if err := svc.EnsureTools(r.Context(), Spec{TenantID: in.TenantID, UserID: in.UserID}); err != nil {
			writeServiceErr(w, err)
			return
		}
		rc, size, err := svc.OpenDeliverableStream(r.Context(), in.TenantID, in.UserID, in.Path)
		if err != nil {
			if errors.Is(err, ErrNoDirectStream) {
				writeJSON(w, http.StatusNotImplemented, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeOp(w, "", err)
			return
		}
		defer rc.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, rc)
	})
	// Binary upload of one material file. Identity and path ride in the
	// query; the body is the raw bytes (Content-Length required). The server's
	// five-minute read/write deadlines are too short for a large video, so the
	// handler extends them for this request by the size-based budget.
	mux.HandleFunc("POST /v1/desktops/upload", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		q := r.URL.Query()
		tenantID, userID := q.Get("tenant_id"), q.Get("user_id")
		if r.ContentLength < 0 || r.ContentLength > desktop.UploadHardMax {
			writeOp(w, "", fmt.Errorf("%w: file size is missing or too large", ErrInvalid))
			return
		}
		deadline := time.Now().Add(desktop.UploadBudget(r.ContentLength))
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline)
		if err := svc.EnsureTools(r.Context(), Spec{TenantID: tenantID, UserID: userID}); err != nil {
			writeServiceErr(w, err)
			return
		}
		body := http.MaxBytesReader(w, r.Body, desktop.UploadHardMax)
		text, err := svc.UploadFile(r.Context(), tenantID, userID, q.Get("path"), body, r.ContentLength)
		writeOp(w, text, err)
	})
	mux.HandleFunc("POST /v1/desktops/bash", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		deadline := time.Now().Add(desktop.BashBudget + time.Minute)
		controller := http.NewResponseController(w)
		_ = controller.SetWriteDeadline(deadline)
		_ = controller.SetReadDeadline(deadline)
		var in struct {
			TenantID    string `json:"tenant_id"`
			UserID      string `json:"user_id"`
			Command     string `json:"command"`
			NeedsScreen bool   `json:"needs_screen"`
			DesktopType string `json:"desktop_type"`
		}
		if !decodeLimited(w, r, 64<<10, &in) {
			return
		}
		if desktop.BotDesktopTypeIsMacOS(in.DesktopType) {
			text, err := svc.MacOSBash(r.Context(), in.TenantID, in.UserID, in.Command)
			if err != nil {
				if errors.Is(err, ErrInvalid) {
					writeServiceErr(w, err)
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"output": text, "error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"output": text})
			return
		}
		if desktop.BotDesktopTypeIsWindows(in.DesktopType) {
			text, err := svc.WindowsBash(r.Context(), in.TenantID, in.UserID, in.Command)
			if err != nil {
				if errors.Is(err, ErrInvalid) {
					writeServiceErr(w, err)
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"output": text, "error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"output": text})
			return
		}
		if err := svc.EnsureTools(r.Context(), Spec{TenantID: in.TenantID, UserID: in.UserID}); err != nil {
			writeServiceErr(w, err)
			return
		}
		text, err := svc.bash(r.Context(), in.TenantID, in.UserID, in.Command, in.NeedsScreen)
		var required *desktopbot.ScreenRequiredError
		if errors.As(err, &required) {
			writeJSON(w, http.StatusOK, map[string]any{"output": required.Output, "code": desktopbot.CodeScreenRequired})
			return
		}
		writeOp(w, text, err)
	})
	mux.HandleFunc("POST /v1/desktops/http", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			URL      string `json:"url"`
		}
		if !decodeLimited(w, r, 64<<10, &in) {
			return
		}
		body, status, kind, err := svc.HTTPGet(r.Context(), in.TenantID, in.UserID, in.URL)
		if errors.Is(err, ErrDesktopAsleep) || errors.Is(err, ErrWakeDenied) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"ok": false, "code": "DESKTOP_ASLEEP", "error": ErrDesktopAsleep.Error(), "message": err.Error(),
			})
			return
		}
		var waking WarmStartError
		if errors.As(err, &waking) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok": false, "retryable": true, "code": "DESKTOP_WAKING",
				"error": waking.Error(), "message": waking.Error(),
			})
			return
		}
		if err != nil {
			writeOp(w, "", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"body":         body,
			"status":       status,
			"content_type": kind,
		})
	})
	mux.HandleFunc("POST /v1/desktops/install", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		// apt-get stops at InstallBudget. This deadline is one minute longer
		// so the budget sentence can be written after apt stops.
		deadline := time.Now().Add(desktop.InstallClientTimeout)
		controller := http.NewResponseController(w)
		_ = controller.SetWriteDeadline(deadline)
		_ = controller.SetReadDeadline(deadline)
		var in struct {
			TenantID    string   `json:"tenant_id"`
			UserID      string   `json:"user_id"`
			Packages    []string `json:"packages"`
			DesktopType string   `json:"desktop_type"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if desktop.BotDesktopTypeIsMacOS(in.DesktopType) {
			text, err := svc.MacOSInstall(r.Context(), in.TenantID, in.UserID, in.Packages)
			if err != nil {
				if errors.Is(err, ErrInvalid) {
					writeServiceErr(w, err)
					return
				}
				writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "message": text})
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"output": text})
			return
		}
		if desktop.BotDesktopTypeIsWindows(in.DesktopType) {
			text, err := svc.WindowsInstall(r.Context(), in.TenantID, in.UserID, in.Packages)
			if err != nil {
				if errors.Is(err, ErrInvalid) {
					writeServiceErr(w, err)
					return
				}
				writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "message": text})
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"output": text})
			return
		}
		text, err := svc.Install(r.Context(), in.TenantID, in.UserID, in.Packages)
		if err != nil {
			if errors.Is(err, ErrInvalid) {
				writeServiceErr(w, err)
				return
			}
			message := desktop.AptFailureText(text, err)
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": message, "message": message})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": text})
	})
	// screenshot returns the user's display as an image. GET takes query
	// parameters, POST the same JSON fields as /v1/desktops/app, plus the
	// optional desktop.ShotOptions fields (max_width, max_height, region,
	// format, quality, cursor, marks). X-Desktop-* headers carry the screen
	// size, image size, region, scale and pointer.
	screenshot := func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			Display  string `json:"display"`
			Name     string `json:"name"`
			desktop.ShotOptions
		}
		if r.Method == http.MethodGet {
			query := r.URL.Query()
			in.TenantID, in.UserID, in.Display = query.Get("tenant_id"), query.Get("user_id"), query.Get("display")
			opts, err := shotOptionsFromQuery(query)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			in.ShotOptions = opts
		} else if !decodeBody(w, r, &in) {
			return
		}
		shot, saved, err := svc.CaptureShot(r.Context(), in.TenantID, in.UserID, in.Display, in.Name, in.ShotOptions)
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		w.Header().Set("Content-Type", shot.MIME)
		w.Header().Set("Content-Length", strconv.Itoa(len(shot.Data)))
		w.Header().Set("Cache-Control", "no-store")
		for key, value := range desktop.ShotHeaderValues(shot) {
			w.Header().Set(key, value)
		}
		if saved != "" {
			w.Header().Set("X-Desktop-Saved-Path", saved)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(shot.Data)
	}
	// ctl runs one control request: {"tenant_id","user_id","display",
	// "request":{"op":...}}. The answer is the supervisor's JSON object;
	// "ok":false is a 200 with the reason, a bad request is a 400.
	mux.HandleFunc("POST /v1/desktops/ctl", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID string         `json:"tenant_id"`
			UserID   string         `json:"user_id"`
			Display  string         `json:"display"`
			Request  map[string]any `json:"request"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if in.Request == nil {
			writeErr(w, http.StatusBadRequest, "request is required")
			return
		}
		result, err := svc.Ctl(r.Context(), in.TenantID, in.UserID, in.Display, in.Request)
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("GET /v1/desktops/screenshot", screenshot)
	mux.HandleFunc("POST /v1/desktops/screenshot", screenshot)
	computerOp := func(action string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !authOK(r) {
				writeErr(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			var in struct {
				TenantID string `json:"tenant_id"`
				UserID   string `json:"user_id"`
				Image    string `json:"image"`
				Memory   string `json:"memory"`
				CPUs     string `json:"cpus"`
				ShmSize  string `json:"shm_size"`
				Force    bool   `json:"force"`
				// Kind is the reset kind: software (default), system or
				// factory. An unknown kind is a 400. Restart ignores it.
				Kind string `json:"kind"`
				// DesktopType keeps a Windows request off the owner's Linux
				// container. Restart and reset of a PocketNT desktop are not
				// this Linux path.
				DesktopType string `json:"desktop_type"`
			}
			if !decodeBody(w, r, &in) {
				return
			}
			spec := Spec{TenantID: in.TenantID, UserID: in.UserID, Image: in.Image,
				Memory: in.Memory, CPUs: in.CPUs, ShmSize: in.ShmSize, DesktopType: in.DesktopType}
			if desktop.BotDesktopTypeIsWindows(in.DesktopType) || desktop.BotDesktopTypeIsMacOS(in.DesktopType) {
				writeErr(w, http.StatusBadRequest, "this desktop restart and reset are not a linux container operation")
				return
			}
			var (
				out ComputerResult
				err error
			)
			if action == "reset" {
				out, err = svc.ResetMode(r.Context(), spec, in.Force, in.Kind)
			} else {
				out, err = svc.Restart(r.Context(), spec, in.Force)
			}
			if err != nil {
				writeServiceErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, out)
		}
	}
	mux.HandleFunc("POST /v1/desktops/restart", computerOp("restart"))
	mux.HandleFunc("POST /v1/desktops/reset", computerOp("reset"))
	registerBotRelease(mux, svc, authOK)
	mux.HandleFunc("POST /v1/desktops/stop", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var in struct {
			TenantID    string `json:"tenant_id"`
			UserID      string `json:"user_id"`
			DesktopType string `json:"desktop_type"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		desktop, err := svc.StopKind(r.Context(), in.TenantID, in.UserID, in.DesktopType)
		if err != nil {
			writeServiceErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, desktop)
	})
	// CDP and noVNC arrive here without the desktopd API token. The container
	// gate checks the bearer. This path is on the API nginx already proxies.
	// Dispatch before the mux: ServeMux redirects a ".." path to its cleaned
	// form, which would turn a climb into some other user's tunnel.
	tunnel := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL != nil && strings.HasPrefix(r.URL.Path, viewerPrefix) {
			svc.serveViewer(w, r)
			return
		}
		if r.URL != nil && strings.HasPrefix(r.URL.Path, localPrefix) {
			svc.serveLocal(w, r)
			return
		}
		if r.URL != nil && strings.HasPrefix(r.URL.Path, tunnelPrefix) {
			svc.serveTunnel(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
	opts := httpgzip.DefaultOptions()
	opts.SkipFunc = func(r *http.Request) bool {
		if r.URL == nil {
			return false
		}
		p := r.URL.Path
		return strings.HasPrefix(p, viewerPrefix) || strings.HasPrefix(p, localPrefix) || strings.HasPrefix(p, tunnelPrefix)
	}
	return httpgzip.MiddlewareWithOptions(opts, authorizeDesktopBody(authOK, withBotID(guardDesktopTenant(svc, tunnel))))
}

func authorizeDesktopBody(authOK func(*http.Request) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protected := r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/desktops") &&
			!strings.HasPrefix(r.URL.Path, tunnelPrefix) && !strings.HasPrefix(r.URL.Path, viewerPrefix) && !strings.HasPrefix(r.URL.Path, localPrefix)
		if protected && !authOK(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// guardDesktopTenant is the local check from the node design: once this
// desktop has enrolled, a /v1 request that names a different tenant is
// refused. A request that does not name a tenant, and a desktop that has
// not enrolled, keep the previous behaviour.
func guardDesktopTenant(svc *Service, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bound := ""
		if svc != nil && svc.HubLink != nil {
			bound = svc.HubLink.BoundTenant()
		}
		if bound == "" || r.URL == nil || !strings.HasPrefix(r.URL.Path, "/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		query, body := requestTenantIDs(r)
		if (query != "" && query != bound) || (body != "" && body != bound) {
			log.Printf("[desktopd] rejected foreign tenant path=%s bound=%s query=%s body_tenant=%s", r.URL.Path, bound, query, body)
			writeErr(w, http.StatusForbidden, "this desktop is registered to another tenant")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requestTenantIDs(r *http.Request) (query, body string) {
	if r == nil || r.URL == nil {
		return "", ""
	}
	query = strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if r.URL.Path == "/v1/desktops/upload" {
		return query, ""
	}
	if r.Body == nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return query, ""
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if r.Body != nil {
		_ = r.Body.Close()
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || len(raw) == 0 {
		return query, ""
	}
	var peek struct {
		TenantID string `json:"tenant_id"`
	}
	if json.Unmarshal(raw, &peek) != nil {
		return query, ""
	}
	return query, strings.TrimSpace(peek.TenantID)
}

// decodeBody caps request bodies: the desktop API only ever carries small
// JSON specs, so an oversized body is a client bug or an attack.
// desktopRouteFields are the egress route fields of a desktop request. The
// legacy proxy_mode is still accepted so an older Hub keeps working: it maps
// onto the same routes.
type desktopRouteFields struct {
	ProxyMode  string
	Route      string
	ProxyURL   string
	RelayURL   string
	RelayToken string
	// FallbackRoutes are the routes below the chosen one, in order: the
	// account route, the tenant default, the built-in default.
	FallbackRoutes []NetworkRoute
	// DesktopType is the kind of the desktop the route belongs to. It
	// tells the host how a bot of its own leaves the machine: a phone
	// has an address of its own, a Linux bot gets a proxy entry of its
	// own.
	DesktopType string
}

// networkChain turns the route fields of a request into a stored route
// chain: the route the request chose, then the routes below it. It reports
// whether the request carried a route at all: a request without one leaves
// the stored route alone.
func (f desktopRouteFields) networkChain() (NetworkRoute, []NetworkRoute, bool, error) {
	route := strings.TrimSpace(f.Route)
	legacy := strings.TrimSpace(f.ProxyMode)
	if route == "" && legacy == "" {
		return NetworkRoute{}, nil, false, nil
	}
	if route == "" {
		// The legacy field carries the same routes.
		normalized, err := desktop.NormalizeNetworkRoute(legacy)
		if err != nil {
			return NetworkRoute{}, nil, false, err
		}
		route = normalized
	}
	normalized, err := NetworkRoute{
		Route:      route,
		ProxyURL:   f.ProxyURL,
		RelayURL:   f.RelayURL,
		RelayToken: f.RelayToken,
	}.Normalized()
	if err != nil {
		return NetworkRoute{}, nil, false, err
	}
	fallbacks := make([]NetworkRoute, 0, len(f.FallbackRoutes))
	for _, entry := range f.FallbackRoutes {
		fallback, err := entry.Normalized()
		if err != nil {
			return NetworkRoute{}, nil, false, err
		}
		fallbacks = append(fallbacks, fallback)
	}
	return normalized, fallbacks, true, nil
}

// applyProxyMode stores the route carried on a create/session request. A
// request without a route leaves the stored one alone; hosts without a mode
// store ignore it.
func applyProxyMode(w http.ResponseWriter, r *http.Request, svc *Service, tenantID, userID string, fields desktopRouteFields) bool {
	if svc == nil || svc.ProxyModes == nil {
		return true
	}
	route, fallbacks, ok, err := fields.networkChain()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	if !ok {
		return true
	}
	// A bot that leaves the machine with the account cannot have a route of
	// its own: the route is not stored, so the desktop keeps the
	// account's route and the store holds no entry nothing reads.
	if separable, _ := svc.ProxyModes.RouteSeparable(tenantID, userID); !separable {
		return true
	}
	chain := append([]NetworkRoute{route}, fallbacks...)
	if _, err := svc.ProxyModes.SetRouteChain(r.Context(), tenantID, userID, chain); err != nil {
		writeServiceErr(w, err)
		return false
	}
	// A bot of its own needs a way out of its own. The route is stored
	// under the bot's key, and the host gives the bot a proxy entry of
	// its own: a phone needs none, because it has an address of its own.
	if _, botID := desktop.SplitDesktopUser(userID); botID != "" {
		svc.applyBotNetwork(r.Context(), tenantID, userID, fields.DesktopType)
	}
	return true
}

func decodeBody(w http.ResponseWriter, r *http.Request, dest any) bool {
	return decodeMessage(w, r, "invalid desktop request", dest)
}

// decodeLimited is decodeBody with a caller-chosen cap. File writes carry
// the file itself, so they need more room than a package list.
func decodeLimited(w http.ResponseWriter, r *http.Request, limit int64, dest any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(dest); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid desktop request")
		return false
	}
	return true
}

func writeOp(w http.ResponseWriter, output string, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, map[string]string{"output": output})
		return
	}
	status := http.StatusBadGateway
	if errors.Is(err, ErrInvalid) {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{"ok": false, "error": err.Error(), "message": err.Error()})
}

// decodeMessage is decodeBody with a caller-specific error message.
func decodeMessage(w http.ResponseWriter, r *http.Request, message string, dest any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(dest); err != nil {
		writeErr(w, http.StatusBadRequest, message)
		return false
	}
	return true
}

// bearerToken strips the Authorization header down to the bare credential.
func bearerToken(r *http.Request) string {
	return strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
}

func writeServiceErr(w http.ResponseWriter, err error) {
	var wake WarmStartError
	if errors.As(err, &wake) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok": false, "retryable": true, "message": wake.Error(), "error": wake.Error(),
		})
		return
	}
	if errors.Is(err, ErrInvalid) {
		body := map[string]any{"ok": false, "message": err.Error(), "error": err.Error()}
		if desktopbot.IsBotScreenClosed(err) {
			body["code"] = desktopbot.CodeBotScreenClosed
		}
		writeJSON(w, http.StatusBadRequest, body)
		return
	}
	if errors.Is(err, ErrNoDesktop) {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, ErrDesktopBusy) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if errors.Is(err, ErrWakeDenied) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok": false, "code": "DESKTOP_ASLEEP", "message": err.Error(), "error": err.Error(),
		})
		return
	}
	writeErr(w, http.StatusBadGateway, "docker request failed")
}

func writeErr(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// shotOptionsFromQuery reads screenshot options from GET parameters:
// max_width, max_height, format, quality, cursor, marks, window, and region=x,y,w,h.
func shotOptionsFromQuery(query url.Values) (desktop.ShotOptions, error) {
	var opts desktop.ShotOptions
	number := func(key string) (int, error) {
		raw := strings.TrimSpace(query.Get(key))
		if raw == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, fmt.Errorf("%s must be a number", key)
		}
		return n, nil
	}
	var err error
	if opts.MaxWidth, err = number("max_width"); err != nil {
		return opts, err
	}
	if opts.MaxHeight, err = number("max_height"); err != nil {
		return opts, err
	}
	if opts.Quality, err = number("quality"); err != nil {
		return opts, err
	}
	opts.Format = query.Get("format")
	opts.Window = query.Get("window")
	opts.Cursor = query.Get("cursor") == "1" || query.Get("cursor") == "true"
	opts.Marks = query.Get("marks") == "1" || query.Get("marks") == "true"
	if raw := strings.TrimSpace(query.Get("region")); raw != "" {
		r := &opts.Region
		if _, err := fmt.Sscanf(raw, "%d,%d,%d,%d", &r.X, &r.Y, &r.Width, &r.Height); err != nil {
			return opts, fmt.Errorf("region must be x,y,width,height")
		}
	}
	return opts, nil
}
