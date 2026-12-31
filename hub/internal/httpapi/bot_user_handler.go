package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// botAuthenticator is the machine identity a bot request needs. A viewer
// token resolves to the same tenant and user, so the bot user surface accepts
// either credential. Only the machine path has ever proven a device, which is
// why the check below still rejects an empty owner for both.
type botAuthenticator interface {
	AuthenticateMachine(ctx context.Context, machineID, rawToken string) (*auth.MachinePrincipal, error)
	AuthenticateViewer(ctx context.Context, rawToken string) (*auth.ViewerPrincipal, error)
}

// Body caps for the JSON this surface accepts. They are generous next to what
// the downstream service clips to (a supplement is cut to 4000 runes inside
// MaClawSrv), so a legitimate message never trips them; they exist so one
// request cannot hand the decoder an unbounded stream.
const (
	botMessageBodyLimit    = 256 << 10
	botSupplementBodyLimit = 64 << 10
	botPreferenceBodyLimit = 64 << 10
)

func botMachine(w http.ResponseWriter, r *http.Request, identity botAuthenticator) (*auth.MachinePrincipal, bool) {
	principal, ok := botViewerPrincipal(w, r, identity)
	if !ok {
		return nil, false
	}
	if strings.TrimSpace(principal.UserID) == "" || strings.TrimSpace(principal.TenantID) == "" {
		writeError(w, http.StatusForbidden, "BOT_DISABLED", botmgmt.DisabledMessage)
		return nil, false
	}
	return principal, true
}

// botViewerPrincipal accepts a machine credential first and falls back to a
// viewer token. The mobile and web clients only ever hold a viewer token, so
// without this fallback they cannot reach their own bots. A viewer token names
// one user, so it stands in for a machine of that same user.
func botViewerPrincipal(w http.ResponseWriter, r *http.Request, identity botAuthenticator) (*auth.MachinePrincipal, bool) {
	if identity == nil {
		writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine authorization required")
		return nil, false
	}
	machineID := strings.TrimSpace(r.Header.Get("X-Machine-ID"))
	token := extractBearerToken(r)
	if token == "" {
		// A browser session is the cookie alone. It is a viewer token, so the
		// principal stays without a machine id: a typed machine header must
		// not turn this cookie into a machine credential. A Bearer token, when
		// present, is the only credential and the cookie is left unread.
		cookie, err := r.Cookie(mbotSessionCookie)
		if err != nil || cookie == nil || strings.TrimSpace(cookie.Value) == "" {
			writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine authorization required")
			return nil, false
		}
		if !checkMbotCookieCSRF(r) {
			writeError(w, http.StatusForbidden, "CSRF_REJECTED", "cross-site cookie write request rejected")
			return nil, false
		}
		viewer, err := identity.AuthenticateViewer(r.Context(), strings.TrimSpace(cookie.Value))
		if err != nil || viewer == nil {
			writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine authorization required")
			return nil, false
		}
		return &auth.MachinePrincipal{
			TenantID: viewer.TenantID,
			UserID:   viewer.UserID,
		}, true
	}
	if machineID != "" {
		principal, err := identity.AuthenticateMachine(r.Context(), machineID, token)
		if err == nil && principal != nil {
			return principal, true
		}
		// A stale machine ID on a valid viewer token must not lock the owner
		// out of their own bots, so fall through to the viewer check.
	}
	viewer, err := identity.AuthenticateViewer(r.Context(), token)
	if err != nil || viewer == nil {
		writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine authorization required")
		return nil, false
	}
	return &auth.MachinePrincipal{
		TenantID:  viewer.TenantID,
		UserID:    viewer.UserID,
		MachineID: strings.TrimSpace(r.Header.Get("X-Machine-ID")),
	}, true
}

// checkMbotCookieCSRF rejects cross-site browser mutations authenticated solely
// by the HttpOnly mbot_session cookie. Safe methods (GET/HEAD/OPTIONS) and
// non-browser clients without Origin/Referer/Sec-Fetch-Site headers pass.
func checkMbotCookieCSRF(r *http.Request) bool {
	if r == nil {
		return true
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, "":
		return true
	}
	if fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); fetchSite != "" {
		switch fetchSite {
		case "same-origin", "none":
		default:
			return false
		}
	}
	expectedHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if expectedHost != "" {
		if comma := strings.IndexByte(expectedHost, ','); comma >= 0 {
			expectedHost = strings.TrimSpace(expectedHost[:comma])
		}
	} else {
		expectedHost = strings.TrimSpace(r.Host)
	}
	reqSecure := mbotSessionSecure(r)
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			return false
		}
		u, err := url.Parse(origin)
		if err != nil || strings.TrimSpace(u.Host) == "" {
			return false
		}
		if reqSecure && !strings.EqualFold(u.Scheme, "https") {
			return false
		}
		uHost := normalizeOriginHost(u.Host, strings.EqualFold(u.Scheme, "https"))
		eHost := normalizeOriginHost(expectedHost, reqSecure || strings.EqualFold(u.Scheme, "https"))
		if eHost != "" && !strings.EqualFold(uHost, eHost) {
			return false
		}
		return true
	}
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		u, err := url.Parse(referer)
		if err != nil || strings.TrimSpace(u.Host) == "" {
			return false
		}
		if reqSecure && !strings.EqualFold(u.Scheme, "https") {
			return false
		}
		uHost := normalizeOriginHost(u.Host, strings.EqualFold(u.Scheme, "https"))
		eHost := normalizeOriginHost(expectedHost, reqSecure || strings.EqualFold(u.Scheme, "https"))
		if eHost != "" && !strings.EqualFold(uHost, eHost) {
			return false
		}
	}
	return true
}

func normalizeOriginHost(host string, isHTTPS bool) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	if (isHTTPS && port == "443") || (!isHTTPS && port == "80") {
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return host
}

// GetBotAccessHandler GET /api/v1/bots/access
func GetBotAccessHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		enabled := false
		if svc != nil {
			on, err := svc.Enabled(r.Context(), principal.TenantID, principal.UserID)
			if err == nil {
				enabled = on
			}
		}
		out := map[string]any{"enabled": enabled}
		if !enabled {
			out["message"] = botmgmt.DisabledMessage
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// ListBotsHandler GET /api/v1/bots
func ListBotsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		bots, err := svc.ListBotsForUser(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		quota, qerr := svc.DesktopQuotaForUser(r.Context(), principal.TenantID, principal.UserID)
		if qerr != nil {
			writeBotUserError(w, r, principal, qerr, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": bots, "desktop_quota": quota})
	}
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

// GetBotRuntimeNodesHandler GET /api/v1/bots/runtime-nodes
//
// The hosts this account's bots run on: the node the account is bound to
// and the nodes its bots name. The hub names them the way the admin does,
// so a person can tell which maclawsrv serves a bot without asking anyone.
// Only the hosts this account already touches are listed.
func GetBotRuntimeNodesHandler(svc *botmgmt.Service, reg *edgenode.Registry, broker *edgenode.Broker, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		bots, err := svc.ListBotsForUser(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		ids := map[string]bool{}
		if quota, qerr := svc.DesktopQuotaForUser(r.Context(), principal.TenantID, principal.UserID); qerr == nil {
			if id := strings.TrimSpace(quota.DefaultNodeID); id != "" {
				ids[id] = true
			}
		}
		for _, bot := range bots {
			if id := strings.TrimSpace(bot.NodeID); id != "" {
				ids[id] = true
			}
			if id := strings.TrimSpace(bot.ComputerNodeID); id != "" {
				ids[id] = true
			}
		}
		out := make([]BotRuntimeNode, 0, len(ids))
		for id := range ids {
			if reg == nil {
				break
			}
			node, err := reg.Lookup(r.Context(), id)
			if err != nil {
				continue
			}
			// A node of another tenant is none of this account's business,
			// even when a bot names it.
			if edgeTenantMismatch(node.TenantID, principal.TenantID) {
				continue
			}
			if broker != nil {
				broker.ApplyLive(&node)
			}
			item := BotRuntimeNode{
				ID:              node.ID,
				Name:            strings.TrimSpace(node.Name),
				Kind:            strings.TrimSpace(node.Kind),
				HostKind:        strings.TrimSpace(node.HostKind),
				DeviceKind:      strings.TrimSpace(node.DeviceKind),
				Platform:        strings.TrimSpace(node.Platform),
				DirectBase:      strings.TrimSpace(node.DirectBase),
				AdvertiseURL:    strings.TrimSpace(node.AdvertiseURL),
				Version:         strings.TrimSpace(node.Version),
				DesktopdVersion: strings.TrimSpace(node.DesktopdVersion),
				SrvVersion:      strings.TrimSpace(node.SrvVersion),
				HasSrv:          node.HasSrv,
				HasDesktopd:     node.HasDesktopd,
				Online:          node.Online,
			}
			if !node.LastSeen.IsZero() {
				item.LastSeen = node.LastSeen.UTC().Format(time.RFC3339)
			}
			out = append(out, item)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		writeJSON(w, http.StatusOK, map[string]any{"nodes": out})
	}
}

// PostBotUserHandler POST /api/v1/bots
func PostBotUserHandler(svc *botmgmt.Service, pool *desktoppool.Pool, reg *edgenode.Registry, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Color       *string `json:"color"`
			Shape       *string `json:"shape"`
			Desktop     *bool   `json:"desktop"`
			// NodeID chooses the server. A local id must be one of the
			// caller's own desktop servers that has MaClawSrv. Absent or
			// empty leaves the account's bound node to decide, so a client
			// that has no node to offer never overrides the binding.
			NodeID *string `json:"node_id"`
			// SrvChoice asks for a server by name when the account has a
			// bound node: "cloud" is the public maclawsrv. Absent leaves the
			// binding in charge.
			SrvChoice string `json:"srv_choice"`
			// DesktopType binds one desktop kind to this bot: linux (or absent)
			// for the remote Linux desktop, android_tablet or android_phone for
			// a redroid container. It applies only while a desktop is wanted.
			DesktopType string `json:"desktop_type"`
			// ComputerNodeID chooses the computer this bot drives. It is one
			// of the caller's own desktop machines, including a GUI desktop
			// environment that has no srv. Absent keeps the old behaviour:
			// the pinned node or the cloud computer decides.
			ComputerNodeID *string `json:"computer_node_id"`
		}

		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		if _, _, err := botmgmt.NormalizeBotAppearance(deref(in.Color), deref(in.Shape)); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		wantDesktop := true
		if in.Desktop != nil {
			wantDesktop = *in.Desktop
		}
		var bot botmgmt.Bot
		var err error
		// A bot without a computer does not choose a server or a desktop kind.
		// The pin, when there is one, still decides which srv creates the
		// instance.
		desktopType := ""
		if wantDesktop {
			desktopType = in.DesktopType
		}
		// The computer is the caller's own machine, checked apart from
		// node_id: a GUI desktop environment node has no srv, so it can be
		// a computer but never the server the agent runs on.
		computerNodeID := ""
		if wantDesktop && in.ComputerNodeID != nil {
			computerNodeID = strings.TrimSpace(*in.ComputerNodeID)
			if computerNodeID != "" {
				if err := userOwnsDesktopComputer(r.Context(), pool, reg, principal.TenantID, principal.UserID, computerNodeID); err != nil {
					writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
					return
				}
			}
		}
		// Which srv the agent runs on. A named node wins. "cloud" asks
		// for the public srv on purpose. Anything else — an absent field, or
		// the empty id an older client sends when it has no node to offer —
		// leaves the account's bound node to decide: a bot must not land on
		// the public srv while the account is bound to a node with a
		// maclawsrv.
		var nodeChoice *string
		picked := ""
		if in.NodeID != nil {
			picked = strings.TrimSpace(*in.NodeID)
		}
		switch {
		case picked != "":
			nodeChoice = &picked
		case strings.EqualFold(strings.TrimSpace(in.SrvChoice), "cloud"):
			empty := ""
			nodeChoice = &empty
		}
		if (nodeChoice != nil || desktopType != "" || computerNodeID != "") && wantDesktop {
			if nodeChoice != nil && *nodeChoice != "" {
				if err := userOwnsDesktopNode(r.Context(), pool, reg, principal.TenantID, principal.UserID, *nodeChoice); err != nil {
					writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", err.Error())
					return
				}
			}
			bot, err = svc.CreateBotForUserDesktopKindWithComputerChoice(r.Context(), principal.TenantID, principal.UserID, in.Name, in.Description, &wantDesktop, nodeChoice, desktopType, computerNodeID)
		} else {
			bot, err = svc.CreateBotForUserDesktop(r.Context(), principal.TenantID, principal.UserID, in.Name, in.Description, &wantDesktop)
		}
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if in.Color != nil || in.Shape != nil {
			if styled, err := svc.SetBotAppearanceForUser(r.Context(), principal.TenantID, principal.UserID, bot.ID, in.Color, in.Shape); err == nil {
				bot = styled
			}
		}
		writeJSON(w, http.StatusCreated, bot)
	}
}

// userOwnsDesktopNode reports whether this user may create a bot on nodeID.
// A personal desktop is theirs. A shared node is not, unless they registered
// that desktop themselves.
func userOwnsDesktopNode(ctx context.Context, pool *desktoppool.Pool, reg *edgenode.Registry, tenantID, userID, nodeID string) error {
	if pool == nil || reg == nil || !edgenode.Enabled() {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	node, err := reg.Lookup(ctx, nodeID)
	if err != nil || edgeTenantMismatch(node.TenantID, tenantID) || edgeTenantMismatch(tenantID, node.TenantID) {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	if node.OwnerUserID != "" && node.OwnerUserID != userID {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	if !node.HasSrv {
		return errors.New("这个节点还没有 srv")
	}
	if !node.HasDesktopd {
		return errors.New("这个节点还没有装好桌面服务，不能创建需要电脑的 Bot")
	}
	servers, _, err := pool.OwnedServers(ctx, tenantID, userID)
	if err != nil {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	for _, server := range servers {
		if server.NodeID == nodeID {
			return nil
		}
	}
	return errors.New("这个节点的桌面服务还没有登记，不能创建需要电脑的 Bot")
}

// userOwnsDesktopComputer reports whether this user may point a bot at
// nodeID as its computer. The computer is a separate choice from the server
// the agent runs on: a GUI desktop environment node has no srv, so only the
// desktop service is required here. The node must be one of the caller's own
// desktop machines.
func userOwnsDesktopComputer(ctx context.Context, pool *desktoppool.Pool, reg *edgenode.Registry, tenantID, userID, nodeID string) error {
	if pool == nil || reg == nil || !edgenode.Enabled() {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	node, err := reg.Lookup(ctx, nodeID)
	if err != nil || edgeTenantMismatch(node.TenantID, tenantID) || edgeTenantMismatch(tenantID, node.TenantID) {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	if node.OwnerUserID != "" && node.OwnerUserID != userID {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	if !node.HasDesktopd {
		return errors.New("这个节点还没有装好桌面服务，不能创建需要电脑的 Bot")
	}
	servers, _, err := pool.OwnedServers(ctx, tenantID, userID)
	if err != nil {
		return errors.New("这台服务器不能用来创建 Bot")
	}
	for _, server := range servers {
		if server.NodeID == nodeID {
			return nil
		}
	}
	return errors.New("这个节点的桌面服务还没有登记，不能创建需要电脑的 Bot")
}

// GetBotControlModeHandler GET /api/v1/bots/control-mode reads the team's
// 完全控制/询问 switch; PutBotControlModeHandler PUT same path writes it.
// The switch is team-wide — one toggle in the MBot settings, not per bot.
func GetBotControlModeHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		mode, err := svc.OwnerControlMode(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"control_mode": mode})
	}
}

// PutBotControlModeHandler PUT /api/v1/bots/control-mode {"control_mode":"full"|"ask"}
func PutBotControlModeHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			ControlMode string `json:"control_mode"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		if err := svc.SetOwnerControlMode(r.Context(), principal.TenantID, principal.UserID, in.ControlMode); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		mode, _ := svc.OwnerControlMode(r.Context(), principal.TenantID, principal.UserID)
		writeJSON(w, http.StatusOK, map[string]any{"control_mode": mode})
	}
}

// GetBotUploadLimitHandler GET /api/v1/bots/upload-limit reads the team-wide
// largest material file (MB) a person may attach to a bot message;
// PutBotUploadLimitHandler PUT same path writes it. Team-wide like the
// control-mode switch, not per bot: one value in the MBot settings.
func GetBotUploadLimitHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		mb, err := svc.MaterialUploadMaxMB(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeBotUploadLimit(w, mb)
	}
}

// PutBotUploadLimitHandler PUT /api/v1/bots/upload-limit {"max_mb":1024}
func PutBotUploadLimitHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			MaxMB int64 `json:"max_mb"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		if err := svc.SetMaterialUploadMaxMB(r.Context(), principal.TenantID, principal.UserID, in.MaxMB); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		mb, err := svc.MaterialUploadMaxMB(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeBotUploadLimit(w, mb)
	}
}

func writeBotUploadLimit(w http.ResponseWriter, mb int64) {
	writeJSON(w, http.StatusOK, map[string]any{
		"max_mb":         mb,
		"min_mb":         desktop.UploadMinMB,
		"setting_max_mb": desktop.UploadDefaultMB,
		"hard_max_mb":    desktop.UploadHardMax >> 20,
	})
}

// PatchBotUserHandler PATCH /api/v1/bots/{id}
func PatchBotUserHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Color       *string `json:"color"`
			Shape       *string `json:"shape"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		if _, _, err := botmgmt.NormalizeBotAppearance(deref(in.Color), deref(in.Shape)); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		bot, err := svc.UpdateBotForUser(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), in.Name, in.Description)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if in.Color != nil || in.Shape != nil {
			bot, err = svc.SetBotAppearanceForUser(r.Context(), principal.TenantID, principal.UserID, bot.ID, in.Color, in.Shape)
			if err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
		}
		writeJSON(w, http.StatusOK, bot)
	}
}

// DeleteBotUserHandler DELETE /api/v1/bots/{id}
func DeleteBotUserHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := strings.TrimSpace(r.PathValue("id"))
		var notesByOwner map[string][]string
		if n := botCollabNotifierFor(); n != nil && botID != "" {
			notesByOwner, _ = svc.CollabSharedBotNotes(r.Context(), principal.TenantID, botID)
		}
		if err := svc.DeleteBotForUser(r.Context(), principal.TenantID, principal.UserID, botID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if n := botCollabNotifierFor(); n != nil {
			// Deleting a bot closes every collaboration thread it took part
			// in and drops its notes; settle the bell rows that pointed at them.
			n.settleCollabMessages(r.Context(), notesByOwner)
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}
}

// PostBotMessageHandler POST /api/v1/bots/{id}/messages
func PostBotMessageHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Content          string `json:"content"`
			Phase            string `json:"phase"`
			ClientMessageID  string `json:"client_message_id"`
			ContinueSession  string `json:"continue_session"`
			ClientSessionKey string `json:"client_session_key"`
			Action           string `json:"action"`
			AskRun           string `json:"ask_run"`
			SecretName       string `json:"secret_name"`
			SecretValue      string `json:"secret_value"`
			// Lang is the sender's interface language tag ("en" /
			// "zh-Hans" / "zh-Hant" / "mn"). It steers every canned host
			// line and the srv intake; absent keeps the message-script
			// detection older clients rely on.
			Lang string `json:"lang,omitempty"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botMessageBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		// One key per turn. The header form wins when both are present and
		// disagree, matching MaClawSrv's own rule, so a client that carries
		// the key in either place gets the same turn.
		clientMessageID := strings.TrimSpace(in.ClientMessageID)
		if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key != "" {
			if clientMessageID != "" && clientMessageID != key {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "Idempotency-Key does not match client_message_id")
				return
			}
			clientMessageID = key
		}
		continueSession := strings.TrimSpace(in.ContinueSession)
		if continueSession == "" {
			continueSession = strings.TrimSpace(in.ClientSessionKey)
		}
		callCtx := r.Context()
		if ask := strings.TrimSpace(in.AskRun); ask != "" {
			callCtx = botmgmt.WithDesktopAskRun(callCtx, ask)
		}
		// The turn belongs to the computer the person typed it on. MaClawSrv
		// needs that machine id to reach the person's own knowledge base
		// through the relay instead of another computer of the same account.
		callCtx = botmgmt.WithDesktopSenderMachine(callCtx, principal.MachineID)
		callCtx = botmgmt.WithDesktopLang(callCtx, in.Lang)
		if name := strings.TrimSpace(in.SecretName); name != "" && strings.TrimSpace(in.SecretValue) != "" {
			callCtx = botmgmt.WithDesktopSecret(callCtx, name, in.SecretValue)
		}
		if wantsAsyncBotReply(r) {
			admission, err := svc.AdmitDesktopMessageAct(callCtx, principal.TenantID, principal.UserID, r.PathValue("id"), in.Content, in.Phase, clientMessageID, continueSession, in.Action)
			if err != nil {
				writeBotUserError(w, r, principal, err, clientMessageID)
				return
			}
			if admission.Joined {
				// This press did not start a turn. A run id here is the one
				// already running, and answering 202 with it makes the client
				// wait on that run as if this press had started it.
				reply := admission.Reply
				if strings.TrimSpace(reply.Text) == "" {
					reply.Text = botmgmt.DesktopContinueJoinedLine
					reply.SendToUser = reply.Text
				}
				writeJSON(w, http.StatusOK, struct {
					botmgmt.Reply
					Joined bool `json:"joined"`
				}{Reply: reply, Joined: true})
				return
			}
			if admission.Queued || (admission.Accepted && !admission.Settled) || (admission.Kind != "" && admission.Kind != "new") {
				status, body := botAdmissionWireResponse(admission)
				writeJSON(w, status, body)
				return
			}
			writeJSON(w, http.StatusOK, admission.Reply)
			return
		}
		reply, err := svc.PostMessagePhaseIn(callCtx, principal.TenantID, principal.UserID, r.PathValue("id"), in.Content, in.Phase, clientMessageID, continueSession)
		if err != nil {
			writeBotUserError(w, r, principal, err, clientMessageID)
			return
		}
		writeJSON(w, http.StatusOK, reply)
	}
}

// wantsAsyncBotReply is the desktop client's request to accept the command
// before the run finishes. The reply is read from the run afterwards.
func botAdmissionWireResponse(admission botmgmt.BotAdmission) (int, map[string]any) {
	status := http.StatusOK
	if admission.Queued || (admission.Accepted && !admission.Settled && strings.TrimSpace(admission.Reply.Text) == "") {
		status = http.StatusAccepted
	}
	state := "running"
	switch {
	case admission.Queued:
		state = "queued"
	case admission.Settled:
		state = "settled"
	}
	body := map[string]any{
		"accepted":          admission.Accepted,
		"run_id":            admission.RunID,
		"status":            state,
		"client_message_id": admission.ClientMessageID,
		"session":           admission.Session,
		"routed_via":        admission.RoutedVia,
		"routed_title":      admission.RoutedTitle,
		"kind":              admission.Kind,
		"ack":               admission.Ack,
		"pace":              admission.Pace,
		"phase":             admission.Phase,
		"spec":              admission.Spec,
		"undecided":         admission.Undecided,
		"queued":            admission.Queued,
		"held":              admission.Held,
		"position":          admission.Position,
		"text":              admission.Reply.Text,
		"instruction":       admission.Instruction,
		"schedule":          admission.Schedule,
	}
	sendToUser := strings.TrimSpace(admission.Reply.SendToUser)
	if sendToUser == "" && admission.Settled {
		sendToUser = strings.TrimSpace(admission.Reply.Text)
		if sendToUser == "" {
			sendToUser = strings.TrimSpace(admission.Ack)
		}
	}
	if sendToUser != "" {
		body["send_to_user"] = sendToUser
	}
	if q := strings.TrimSpace(admission.Reply.AskUserQuestion); q != "" {
		body["ask_user_question"] = q
	}
	if t := strings.TrimSpace(admission.Reply.AskUserInputType); t != "" {
		body["ask_user_input_type"] = t
	}
	if s := strings.TrimSpace(admission.Reply.AskUserSecretName); s != "" {
		body["ask_user_secret_name"] = s
	}
	if o := strings.TrimSpace(admission.Reply.AskUserOptionsJSON); o != "" {
		body["ask_user_options_json"] = o
	}
	return status, body
}

func wantsAsyncBotReply(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("async")), "true") {
		return true
	}
	for _, value := range r.Header.Values("Prefer") {
		for _, part := range strings.Split(value, ",") {
			token := strings.TrimSpace(part)
			if i := strings.IndexByte(token, ';'); i >= 0 {
				token = strings.TrimSpace(token[:i])
			}
			if strings.EqualFold(token, "respond-async") {
				return true
			}
		}
	}
	return false
}

// GetBotTasksHandler GET /api/v1/bots/{id}/tasks?q=&lang=
// Answers a status question about this bot's recent desktop runs.
func GetBotTasksHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		text, items, err := svc.DesktopTaskQuery(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.URL.Query().Get("q"), r.URL.Query().Get("lang"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if items == nil {
			items = []botmgmt.DesktopTaskStatus{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"text": text, "items": items})
	}
}

// GetBotPendingHandler GET /api/v1/bots/pending
// Finished runs whose result has not been shown on a GUI yet.
func GetBotPendingHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		items, err := svc.PendingDesktopDeliveries(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if items == nil {
			items = []botmgmt.DesktopTaskDelivery{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// PostBotRunAckHandler POST /api/v1/bots/{id}/runs/{runID}/ack
// The GUI has shown this run's result. Later pulls skip it.
func PostBotRunAckHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.AckDesktopTask(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("runID")); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "acked"})
	}
}

// GetBotRunHandler GET /api/v1/bots/{id}/runs/{runID}
// A running command answers 202. The finished reply is the same object as a
// synchronous message. One poll does not cancel the run.
func GetBotRunHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		reply, done, err := svc.DesktopRunResult(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("runID"))
		status, body, userErr := desktopRunPollBody(reply, done, err)
		if userErr != nil {
			writeBotUserError(w, r, principal, userErr, "")
			return
		}
		if status == http.StatusAccepted {
			running := map[string]any{
				"accepted": true,
				"status":   "running",
				"run_id":   r.PathValue("runID"),
			}
			activity := svc.DesktopRunActivity(principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("runID"))
			if activity != "" {
				running["activity"] = activity
			}
			if reason, direction := svc.DesktopRunScan(principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("runID")); reason != "" && direction != "" {
				running["scan_reason"] = reason
				running["scan_direction"] = direction
			}
			if line := svc.DesktopRunStatusLine(principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("runID")); line != "" {
				running["status_line"] = line
			}
			// While nothing has said a word yet the header still needs one:
			// a neutral line, not the raw run id.
			if activity == "" && running["status_line"] == nil {
				running["status_line"] = "正在处理…"
			}
			if process := svc.DesktopRunProcess(principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("runID")); len(process) > 0 {
				running["process"] = process
			}
			writeJSON(w, http.StatusAccepted, running)
			return
		}
		writeJSON(w, status, body)
	}
}

// desktopRunPollBody is one read of a desktop run. A finished run is 200,
// whether it failed, said a sentence, or said nothing. 502 stays for a read
// that never learned the outcome, so the GUI can tell "ask again" from
// "this run ended". A filler is silence. A real error is the failed bubble.
// Assistant prose is not copied into that error.
func desktopRunPollBody(reply botmgmt.Reply, done bool, err error) (status int, body any, userErr error) {
	if !done {
		if err != nil {
			return 0, nil, err
		}
		return http.StatusAccepted, nil, nil
	}
	out := struct {
		botmgmt.Reply
		Error string `json:"error,omitempty"`
	}{Reply: reply}
	if err != nil && strings.TrimSpace(reply.SendToUser) == "" && !desktopbot.Filler(err.Error()) {
		out.Error = err.Error()
	}
	return http.StatusOK, out, nil
}

// PostBotPreferenceHandler POST /api/v1/bots/{id}/preference
// Records a preference so later tasks start with it. The caller must already
// own the bot; the preference is stored against that bot's own instance.
func PostBotPreferenceHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botPreferenceBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		if err := svc.SaveBotPreference(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), in.Content); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
	}
}

// DeleteBotPreferenceHandler DELETE /api/v1/bots/{id}/preference
// Withdraws the preferences recorded on the server. The caller must already own
// the bot. Without this, a preference taken back in conversation would stay on
// the instance the worker reads, and later work would keep honouring it.
func DeleteBotPreferenceHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.WithdrawBotPreference(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id"))); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "withdrawn"})
	}
}

// GetBotMemoryHandler GET /api/v1/bots/{id}/memory
func GetBotMemoryHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		q := r.URL.Query()
		limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		offset, _ := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
		out, err := svc.ListBotMemories(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), q.Get("category"), q.Get("q"), limit, offset)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// PostBotMemoryHandler POST /api/v1/bots/{id}/memory
func PostBotMemoryHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Content  string `json:"content"`
			Category string `json:"category"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botPreferenceBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid memory payload")
			return
		}
		out, err := svc.CreateBotMemory(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), in.Content, in.Category)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusCreated, out)
	}
}

// PutBotMemoryHandler PUT /api/v1/bots/{id}/memory?memoryID=<id>
//
// The entry id comes from the query string: a path segment would cross the
// desktop-node routes and Go's ServeMux refuses to register both.
func PutBotMemoryHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		memoryID := strings.TrimSpace(r.URL.Query().Get("memoryID"))
		if memoryID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "memoryID is required")
			return
		}
		var in struct {
			Content  string `json:"content"`
			Category string `json:"category"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botPreferenceBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid memory payload")
			return
		}
		out, err := svc.UpdateBotMemory(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), memoryID, in.Content, in.Category)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// DeleteBotMemoryHandler DELETE /api/v1/bots/{id}/memory?memoryID=<id>
//
// The entry id comes from the query string: a path segment would cross the
// desktop-node routes and Go's ServeMux refuses to register both.
func DeleteBotMemoryHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		memoryID := strings.TrimSpace(r.URL.Query().Get("memoryID"))
		if memoryID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "memoryID is required")
			return
		}
		if err := svc.DeleteBotMemory(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), memoryID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}
}

// PostBotRunSupplementHandler POST /api/v1/bots/{id}/runs/{runID}/supplement
// Supplementary input for a command already accepted and still running. It is
// routed to the named run, never derived from the bot or the session.
func PostBotRunSupplementHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botSupplementBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		botID := strings.TrimSpace(r.PathValue("id"))
		runID := strings.TrimSpace(r.PathValue("runID"))
		result, err := svc.SupplementDesktopRun(r.Context(), principal.TenantID, principal.UserID, botID, runID, in.Content)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"supplement_id": result.SupplementID,
			"accepted":      result.Accepted,
			"state":         result.State,
			"detail":        result.Detail,
			"run_id":        runID,
		})
	}
}

// GetBotRunSupplementsHandler GET /api/v1/bots/{id}/runs/{runID}/supplements
// Reports the final state of the supplements recorded for one run, so the
// client can show applied or missed instead of leaving a queued receipt
// unverifiable.
func GetBotRunSupplementsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		items, err := svc.DesktopRunSupplements(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.PathValue("runID")))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// PostBotRunCancelHandler POST /api/v1/bots/{id}/runs/{runID}/cancel
// Stops work that is still running. Until this existed a person could start a
// desktop task and then only watch it: the service route existed but was never
// reachable from here.
func PostBotRunCancelHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := strings.TrimSpace(r.PathValue("id"))
		runID := strings.TrimSpace(r.PathValue("runID"))
		// The person said stop. The reason goes with it, so the run's own
		// record says why it stopped instead of a bare "run cancelled".
		if err := svc.CancelDesktopRunWithReason(r.Context(), principal.TenantID, principal.UserID, botID, runID, botmgmt.DesktopRunStopReason); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled", "run_id": runID})
	}
}

// PostBotCommitmentCancelHandler POST /api/v1/bots/{id}/commitments/{commitmentID}/cancel
// Cancels a durable commitment that may no longer have an active run. Hub only
// validates and forwards the command; MaClawSrv remains the commitment writer.
func PostBotCommitmentCancelHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := strings.TrimSpace(r.PathValue("id"))
		commitmentID := strings.TrimSpace(r.PathValue("commitmentID"))
		if err := svc.CancelDesktopCommitment(r.Context(), principal.TenantID, principal.UserID, botID, commitmentID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled", "commitment_id": commitmentID})
	}
}

// PostBotCommitmentCompleteHandler POST /api/v1/bots/{id}/commitments/{commitmentID}/complete
// Confirms a waiting/unverified durable commitment as completed by the user.
func PostBotCommitmentCompleteHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, botID, commitmentID, ok := commitmentCommandPrincipal(w, r, svc, identity)
		if !ok {
			return
		}
		if err := svc.CompleteDesktopCommitment(r.Context(), principal.TenantID, principal.UserID, botID, commitmentID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "completed", "commitment_id": commitmentID})
	}
}

func commitmentCommandPrincipal(w http.ResponseWriter, r *http.Request, svc *botmgmt.Service, identity botAuthenticator) (*auth.MachinePrincipal, string, string, bool) {
	principal, ok := botMachine(w, r, identity)
	if !ok || svc == nil {
		if ok {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
		}
		return nil, "", "", false
	}
	return principal, strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.PathValue("commitmentID")), true
}

// PostBotCommitmentPauseHandler POST /api/v1/bots/{id}/commitments/{commitmentID}/pause
func PostBotCommitmentPauseHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, botID, commitmentID, ok := commitmentCommandPrincipal(w, r, svc, identity)
		if !ok {
			return
		}
		if err := svc.PauseDesktopCommitment(r.Context(), principal.TenantID, principal.UserID, botID, commitmentID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "paused", "commitment_id": commitmentID})
	}
}

// PostBotCommitmentResumeHandler POST /api/v1/bots/{id}/commitments/{commitmentID}/resume
func PostBotCommitmentResumeHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, botID, commitmentID, ok := commitmentCommandPrincipal(w, r, svc, identity)
		if !ok {
			return
		}
		if err := svc.ResumeDesktopCommitment(r.Context(), principal.TenantID, principal.UserID, botID, commitmentID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "resumed", "commitment_id": commitmentID})
	}
}

// PostBotCommitmentReprioritizeHandler POST /api/v1/bots/{id}/commitments/{commitmentID}/reprioritize
func PostBotCommitmentReprioritizeHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, botID, commitmentID, ok := commitmentCommandPrincipal(w, r, svc, identity)
		if !ok {
			return
		}
		var in struct {
			Priority int `json:"priority"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botSupplementBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_COMMITMENT_COMMAND", "invalid commitment command")
			return
		}
		if err := svc.ReprioritizeDesktopCommitment(r.Context(), principal.TenantID, principal.UserID, botID, commitmentID, in.Priority); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "reprioritized", "commitment_id": commitmentID, "priority": in.Priority})
	}
}

// PostBotCommitmentAnswerHandler POST /api/v1/bots/{id}/commitments/{commitmentID}/answers
func PostBotCommitmentAnswerHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, botID, commitmentID, ok := commitmentCommandPrincipal(w, r, svc, identity)
		if !ok {
			return
		}
		var in struct {
			Answer    string `json:"answer"`
			MessageID string `json:"message_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botSupplementBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_COMMITMENT_COMMAND", "invalid commitment command")
			return
		}
		if err := svc.AnswerDesktopCommitment(r.Context(), principal.TenantID, principal.UserID, botID, commitmentID, in.Answer, in.MessageID); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "answered", "commitment_id": commitmentID})
	}
}

// GetBotDesktopHandler GET /api/v1/bots/{id}/desktop
// Returns the Hub noVNC path while this user's desktop is running.
func GetBotDesktopHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := r.PathValue("id")
		novnc, userControl, err := svc.DesktopWatch(r.Context(), principal.TenantID, principal.UserID, botID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, desktopWatchBody(r, svc, principal.TenantID, principal.UserID, botID, principal.MachineID, novnc, userControl))
	}
}

// PostBotDesktopWatchHandler POST /api/v1/bots/{id}/desktop
// Empty body attaches when the desktop is already up for a bot step or an
// explicit 唤醒 session; it never starts or pins idle-sleep. wake:true is
// the human 唤醒 control.
func PostBotDesktopWatchHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := r.PathValue("id")
		release, wake, epoch, ok := botWatchRelease(w, r)
		if !ok {
			return
		}
		ctx := botmgmt.WithDesktopWatchEpoch(r.Context(), epoch)
		if release {
			if err := svc.ReleaseUserDesktopView(ctx, principal.TenantID, principal.UserID, botID); err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"released": true})
			return
		}
		novnc, userControl, state, err := svc.DesktopPicture(ctx, principal.TenantID, principal.UserID, botID, wake)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		body := desktopWatchBody(r, svc, principal.TenantID, principal.UserID, botID, principal.MachineID, novnc, userControl)
		body["desktop_state"] = state
		writeJSON(w, http.StatusOK, body)
	}
}

func desktopWatchBody(r *http.Request, svc *botmgmt.Service, tenantID, userID, botID, machineID, novnc string, userControl bool) map[string]any {
	body := map[string]any{
		"novnc_url":        novnc,
		"user_control":     userControl,
		"input_granted":    svc.DesktopInputGranted(r.Context(), tenantID, userID, botID, machineID),
		"attention_reason": svc.DesktopAttention(tenantID, userID, botID),
		"desktop_mode":     botDesktopModeOf(r, svc, tenantID, userID, botID),
	}
	// A phone or tablet screen has no page at all: desktop_type tells the
	// GUI to read the typed state with its frame viewer instead of the
	// noVNC/h264 stage.
	if kind := svc.DesktopBotTypeFor(r.Context(), tenantID, userID, botID); kind != "" {
		body["desktop_type"] = kind
	}
	if reason, direction := svc.DesktopBotScan(tenantID, userID, botID); reason != "" && direction != "" {
		body["scan_reason"] = reason
		body["scan_direction"] = direction
	}
	if viewers := svc.ActiveCollabDesktopViewers(tenantID, botID); len(viewers) > 0 {
		body["active_collab_desktops"] = viewers
	}
	pictureUser := userID
	if desktopUser := svc.DesktopUserForBot(tenantID, userID, botID); desktopUser != "" {
		pictureUser = desktopUser
	}
	if direct := edgeDirectURL(tenantID, pictureUser, svc.DesktopViewRaw(tenantID, pictureUser), userControl); direct != "" {
		body["direct_url"] = direct
	}
	return body
}

// botWatchRelease reads optional {"release":true,"wake":true,"epoch":n}.
// Empty body is a hold that never starts a stopped desktop. wake:true is the
// human 唤醒 control. Epoch identifies one open of the page.
func botWatchRelease(w http.ResponseWriter, r *http.Request) (release, wake bool, epoch int64, ok bool) {
	if r.Body == nil {
		return false, false, 0, true
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
		return false, false, 0, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return false, false, 0, true
	}
	var in struct {
		Release bool  `json:"release"`
		Wake    bool  `json:"wake"`
		Epoch   int64 `json:"epoch"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
		return false, false, 0, false
	}
	if in.Epoch < 0 {
		in.Epoch = 0
	}
	return in.Release, in.Wake, in.Epoch, true
}

// GetDesktopHandoffHandler proxies noVNC through Hub. The token in the path
// is the credential; the iframe cannot send the machine bearer.
func GetDesktopHandoffHandler(svc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Frame-Options", "ALLOWALL")
		w.Header().Set("Content-Security-Policy", "frame-ancestors *")
		svc.ProxyDesktopHandoff(w, r, r.PathValue("token"), r.PathValue("rest"))
	}
}

// botDesktopModeOf tells the GUI whether this bot's picture is its own
// display ("isolated") or the owner's desktop ("shared").
func botDesktopModeOf(r *http.Request, svc *botmgmt.Service, tenantID, userID, botID string) string {
	mode, err := svc.BotDesktopMode(r.Context(), tenantID, userID, botID)
	if err != nil {
		return "shared"
	}
	return mode
}

// GetBotSchedulesHandler GET /api/v1/bots/{id}/schedules
// The bot's timers on the host clock, for every desktop and the phone.
func GetBotSchedulesHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		items, err := svc.ListBotSchedules(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if items == nil {
			items = []botmgmt.BotSchedule{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// DeleteBotScheduleHandler DELETE /api/v1/bots/{id}/schedules/{taskID}
func DeleteBotScheduleHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.DeleteBotSchedule(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("taskID")); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// GetBotActiveRunsHandler GET /api/v1/bots/{id}/runs/active
// The bot's ongoing runs for the GUI 任务 tab.
func GetBotActiveRunsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		report, err := svc.ActiveDesktopRunsWithMeta(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		items := report.Items
		if items == nil {
			items = []botmgmt.ActiveDesktopRun{}
		}
		payload := map[string]any{"items": items}
		if report.Degraded {
			payload["degraded"] = true
			payload["partial_errors"] = report.PartialErrors
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// GetBotQueueHandler GET /api/v1/bots/{id}/queue/{cmid}
// The relay polls this while a message is parked. state is queued, held,
// running, done, or missing.
func GetBotQueueHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		view := svc.DesktopQueueStatus(principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("cmid"))
		writeJSON(w, http.StatusOK, view)
	}
}

// DeleteBotQueueHandler DELETE /api/v1/bots/{id}/queue/{cmid}
// Cancels one parked message before it starts. A message already being
// admitted conflicts; its run cancel path takes over once the id exists.
func DeleteBotQueueHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.CancelDesktopQueueItem(principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("cmid")); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
	}
}

// PostBotFollowUpHandler POST /api/v1/bots/{id}/followup
// Subscription passthrough: a person's message to bot {id} goes straight to
// the teammate run that owns the task it refines (routed=true), or comes
// back routed=false with the reason, and the bot reads it as usual.
func PostBotFollowUpHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, botSupplementBodyLimit)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		route, err := svc.RouteFollowUp(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), in.Content)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, route)
	}
}
