package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/security"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type securityDirectory struct {
	users store.UserRepository
	sec   *security.SecurityService
}

func (d securityDirectory) Email(ctx context.Context, userID string) (string, error) {
	if d.users == nil {
		return "", nil
	}
	user, err := d.users.GetByID(ctx, userID)
	if err != nil || user == nil {
		return "", err
	}
	return user.Email, nil
}

func (d securityDirectory) GroupID(ctx context.Context, email string) (string, error) {
	if d.sec == nil {
		return "", nil
	}
	return d.sec.GetUserGroupID(ctx, email)
}

func (d securityDirectory) ParentID(ctx context.Context, groupID string) (string, error) {
	if d.sec == nil {
		return "", nil
	}
	group, err := d.sec.GetGroupByID(ctx, groupID)
	if err != nil || group == nil {
		return "", err
	}
	return group.ParentID, nil
}

// botDesktopControl lets a bot message open the user's cloud desktop.
type botDesktopControl struct {
	pool *desktoppool.Pool
}

func (c botDesktopControl) ContainerMemory(ctx context.Context, tenantID, userID string) (int64, int64, error) {
	if c.pool == nil {
		return 0, 0, desktoppool.ErrNotAssigned
	}
	return c.pool.ContainerMemory(ctx, tenantID, userID)
}

// EffectiveComputerNode resolves the node a bot's desktop calls pin: its
// own node only when it hosts this user's owned desktop service, otherwise
// the node the assignment table picks.
func (c botDesktopControl) EffectiveComputerNode(ctx context.Context, tenantID, userID, homeNodeID string) (string, error) {
	if c.pool == nil {
		return "", desktoppool.ErrNotAssigned
	}
	return c.pool.EffectiveComputerNode(ctx, tenantID, userID, homeNodeID)
}

// withPoolDesktopLabels copies botmgmt's context labels onto the desktop
// pool's own keys. botmgmt sets wake reason, device kind and rotation with
// its local setters and the pool reads its own, so every pool call from
// this adapter needs the translation or an Android bot would land on the
// owner's Linux screen.
func withPoolDesktopLabels(ctx context.Context) context.Context {
	if reason := botmgmtDesktopWakeReason(ctx); reason != "" {
		ctx = desktoppool.WithWakeReason(ctx, reason)
	}
	if kind := botmgmtDesktopKind(ctx); kind != "" {
		ctx = desktoppool.WithDesktopKind(ctx, kind)
	}
	if orient := botmgmtDesktopOrientation(ctx); orient != "" {
		ctx = desktoppool.WithDesktopOrientation(ctx, orient)
	}
	return ctx
}

func (c botDesktopControl) Open(ctx context.Context, tenantID, userID string) (string, error) {
	if c.pool == nil {
		return "", desktoppool.ErrNotAssigned
	}
	// botmgmt.WithDesktopWakeReason carries human-wake or bot-desktop.
	ctx = withPoolDesktopLabels(ctx)
	session, err := c.pool.OpenDesktop(ctx, tenantID, userID)
	if err != nil {
		return "", err
	}
	// A tablet or phone has no noVNC page. The adb serial is the proof the
	// isolated container is up; the Linux path still returns the page.
	if desktop.BotDesktopTypeIsAndroid(botmgmtDesktopKind(ctx)) {
		return session.Display, nil
	}
	return session.Novnc, nil
}

// UploadFile streams one material file into the owner's desktop container.
func (c botDesktopControl) UploadFile(ctx context.Context, tenantID, userID, filePath string, body io.Reader, size int64) (string, error) {
	if c.pool == nil {
		return "", desktoppool.ErrNotAssigned
	}
	return c.pool.UploadFile(withPoolDesktopLabels(ctx), tenantID, userID, filePath, body, size)
}

// WriteFile writes one small file into the owner's desktop container, used
// by remote-control attachments that are too big to stream.
func (c botDesktopControl) WriteFile(ctx context.Context, tenantID, userID, filePath, content string) (string, error) {
	if c.pool == nil {
		return "", desktoppool.ErrNotAssigned
	}
	return c.pool.WriteFile(withPoolDesktopLabels(ctx), tenantID, userID, filePath, content)
}

// ReadFile reads one small text file back out of the owner's desktop
// container, so a controller's attachment can be relayed to another machine.
func (c botDesktopControl) ReadFile(ctx context.Context, tenantID, userID, filePath string) (string, error) {
	if c.pool == nil {
		return "", desktoppool.ErrNotAssigned
	}
	return c.pool.ReadFile(withPoolDesktopLabels(ctx), tenantID, userID, filePath)
}

// RunCommand runs one short command in the owner's desktop container, for
// relayed remote-control attachments.
func (c botDesktopControl) RunCommand(ctx context.Context, tenantID, userID, command string) (string, error) {
	if c.pool == nil {
		return "", desktoppool.ErrNotAssigned
	}
	return c.pool.RunCommand(withPoolDesktopLabels(ctx), tenantID, userID, command)
}

// Ctl runs one supervisor control op on the desktop user's display (an
// isolated bot's takeover state).
func (c botDesktopControl) Ctl(ctx context.Context, tenantID, userID string, request map[string]any) (map[string]any, error) {
	if c.pool == nil {
		return nil, desktoppool.ErrNotAssigned
	}
	ctx = withPoolDesktopLabels(ctx)
	return c.pool.Ctl(ctx, tenantID, userID, "", request)
}

// BotDesktopUse is the last bot desktop-screen step for this desktop user
// and the noVNC page it returned (botmgmt.DesktopActivity).
func (c botDesktopControl) BotDesktopUse(tenantID, userID string) (time.Time, string) {
	if c.pool == nil {
		return time.Time{}, ""
	}
	return c.pool.BotGUIUse(tenantID, userID)
}

// DesktopViewState is the typed picture (botmgmt.DesktopViewState). It never
// starts or pins the desktop. A failed read stays an error, not "running".
func (c botDesktopControl) DesktopViewState(ctx context.Context, tenantID, userID string) (string, string, error) {
	if c.pool == nil {
		return "", "", desktoppool.ErrDesktopViewUnavailable
	}
	// A phone or tablet screen lives in a redroid container; without the
	// kind the pool's read would describe the owner's Linux container.
	return c.pool.DesktopViewState(withPoolDesktopLabels(ctx), tenantID, userID)
}

// PeekDesktopView is the already-running noVNC page for this desktop user
// (botmgmt.DesktopViewPeek). It never starts or pins the desktop.
func (c botDesktopControl) PeekDesktopView(ctx context.Context, tenantID, userID string) (string, error) {
	if c.pool == nil {
		return "", nil
	}
	return c.pool.PeekDesktopView(withPoolDesktopLabels(ctx), tenantID, userID)
}

// ReleaseBotDesktop and PruneBotDesktops implement botmgmt.DesktopBotReleaser.
func (c botDesktopControl) ReleaseBotDesktop(ctx context.Context, tenantID, ownerUserID, botID string) error {
	if c.pool == nil {
		return nil
	}
	return c.pool.ReleaseBotDesktop(ctx, tenantID, ownerUserID, botID)
}

func (c botDesktopControl) PruneBotDesktops(ctx context.Context, tenantID, ownerUserID string, keep []string) error {
	if c.pool == nil {
		return nil
	}
	return c.pool.PruneBotDesktops(ctx, tenantID, ownerUserID, keep)
}

func (c botDesktopControl) Stop(ctx context.Context, tenantID, userID string) error {
	if c.pool == nil {
		return nil
	}
	// StopDesktop forgets the screen-use record only after an owner desktop
	// actually stops. Forgetting here first paints sleep while the stop is
	// still in flight, and on a bot display that desktopd does not stop.
	_, err := c.pool.StopDesktop(ctx, tenantID, userID)
	return err
}

func desktopTenantID(r *http.Request) string {
	if t := AdminTenantID(r.Context()); t != "" {
		return t
	}
	return store.DefaultTenantID
}

func writeDesktopError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, desktoppool.ErrSettingsUnavailable):
		writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
	case errors.Is(err, desktoppool.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOCKER_SERVICE_NOT_FOUND", "docker service not found")
	case errors.Is(err, desktoppool.ErrNotAssigned):
		writeError(w, http.StatusConflict, "DOCKER_SERVICE_NOT_ASSIGNED", "no docker service is assigned to this user")
	case errors.Is(err, desktoppool.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", err.Error())
	case errors.Is(err, desktoppool.ErrNodeOffline) || (errors.Is(err, desktoppool.ErrService) && strings.Contains(err.Error(), "node is offline")):
		writeError(w, http.StatusBadGateway, "NODE_OFFLINE", botmgmt.ErrNodeOffline.Error())
	case errors.Is(err, desktoppool.ErrService):
		writeError(w, http.StatusBadGateway, "DOCKER_SERVICE_REQUEST_FAILED", desktoppool.ServiceFailureMessage(err))
	case desktoppool.IsDesktopWake(err):
		writeError(w, http.StatusServiceUnavailable, "DESKTOP_WAKING", err.Error())
	case desktopbot.IsDesktopAsleep(err):
		writeError(w, http.StatusConflict, "DESKTOP_ASLEEP", err.Error())
	default:
		writeError(w, http.StatusBadGateway, "DOCKER_SERVICE_REQUEST_FAILED", "docker service rejected the desktop request")
	}
}

func GetDesktopServicesAdminHandler(pool *desktoppool.Pool, users store.UserRepository, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		tenantID := desktopTenantID(r)
		// 开通范围 first, then the Docker assignment. A user the Bot entry
		// hides never reaches the department walk the assignment filter does.
		candidates := desktopCandidatesInBotScope(r.Context(), bots, tenantID, desktopUserCandidates(r.Context(), users, tenantID))
		view, err := pool.ViewAuthorized(r.Context(), tenantID, candidates)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// desktopCandidatesInBotScope keeps users 开通范围 covers. The Docker
// assignment filter still runs afterwards, so the check-desktop list is the
// intersection: enabled in 开通范围, and a desktop call would resolve.
// No grants means the feature is off, so a global Docker assignment does
// not put the whole tenant in the dropdown.
func desktopCandidatesInBotScope(ctx context.Context, bots *botmgmt.Service, tenantID string, candidates []desktoppool.AuthorizedUser) []desktoppool.AuthorizedUser {
	if len(candidates) == 0 {
		return nil
	}
	subjects := make([]botmgmt.GrantSubject, 0, len(candidates))
	byID := make(map[string]desktoppool.AuthorizedUser, len(candidates))
	for _, user := range candidates {
		id := strings.TrimSpace(user.ID)
		if id == "" {
			continue
		}
		if _, ok := byID[id]; ok {
			continue
		}
		user.ID = id
		byID[id] = user
		subjects = append(subjects, botmgmt.GrantSubject{ID: id, Email: strings.TrimSpace(user.Email)})
	}
	granted := bots.FilterGranted(ctx, tenantID, subjects)
	if len(granted) == 0 {
		return nil
	}
	out := make([]desktoppool.AuthorizedUser, 0, len(granted))
	for _, id := range granted {
		user, ok := byID[id]
		if !ok {
			continue
		}
		out = append(out, user)
	}
	return out
}

// desktopUserCandidates turns the tenant's users into filter candidates for
// the pool: real users only, labeled by email when there is one. A repository
// failure yields no candidates, so the panel lists nobody rather than users
// whose desktop calls would fail.
func desktopUserCandidates(ctx context.Context, repo store.UserRepository, tenantID string) []desktoppool.AuthorizedUser {
	if repo == nil {
		return nil
	}
	items, err := repo.ListByTenant(ctx, tenantID)
	if err != nil {
		log.Printf("[admin/desktop-services] list users failed: %v", err)
		return nil
	}
	candidates := make([]desktoppool.AuthorizedUser, 0, len(items))
	for _, user := range items {
		if user == nil {
			continue
		}
		id := strings.TrimSpace(user.ID)
		email := strings.TrimSpace(user.Email)
		if id == "" || llmservice.IsSystemLLMUser(id, email) {
			continue
		}
		label := email
		if label == "" {
			label = id
		}
		candidates = append(candidates, desktoppool.AuthorizedUser{ID: id, Label: label, Email: email})
	}
	return candidates
}

func PostDesktopServiceAdminHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		var in desktoppool.Server
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		view, err := pool.CreateServer(r.Context(), desktopTenantID(r), in)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, view)
	}
}

func PatchDesktopServiceAdminHandler(pool *desktoppool.Pool, reg *edgenode.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		var in struct {
			Name        string  `json:"name"`
			BaseURL     string  `json:"base_url"`
			AccessToken *string `json:"access_token"`
			Image       string  `json:"image"`
			Memory      string  `json:"memory"`
			CPUs        string  `json:"cpus"`
			ShmSize     string  `json:"shm_size"`
			// NodeID binds this service to a node, or takes it off one.
			// A missing field leaves the binding as it is.
			NodeID *string `json:"node_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		if strings.TrimSpace(in.Memory) == "" || strings.TrimSpace(in.CPUs) == "" || strings.TrimSpace(in.ShmSize) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "memory, cpus, and shm_size are required")
			return
		}
		token := ""
		if in.AccessToken != nil {
			token = *in.AccessToken
		}
		tenantID := desktopTenantID(r)
		nodeID := ""
		if in.NodeID != nil {
			nodeID = strings.TrimSpace(*in.NodeID)
			if nodeID != "" {
				// A bound service is reached through the node tunnel, so
				// the node has to exist in this tenant.
				if reg == nil {
					writeError(w, http.StatusServiceUnavailable, "EDGE_DISABLED", "bot nodes are not available")
					return
				}
				node, lookupErr := reg.Lookup(r.Context(), nodeID)
				if lookupErr != nil || edgeTenantMismatch(node.TenantID, tenantID) {
					writeError(w, http.StatusNotFound, "EDGE_NOT_FOUND", "that bot node was not found")
					return
				}
			} else if !desktoppool.ServiceAddressIsDirect(in.BaseURL) || !desktoppool.ServiceAddressIsDialable(in.BaseURL) {
				// Leaving a node needs a real address: the virtual host
				// belongs to the node, and a loopback address is the Hub
				// itself, so neither can be reached. Checked before the
				// update, so a refused unbind leaves the record exactly
				// as it was instead of half applied.
				writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "unbinding a node needs a real service address")
				return
			}
		}
		view, err := pool.UpdateServer(r.Context(), tenantID, r.PathValue("id"), desktoppool.Server{
			Name: in.Name, BaseURL: in.BaseURL, AccessToken: token,
			Image: in.Image, Memory: in.Memory, CPUs: in.CPUs, ShmSize: in.ShmSize,
		}, in.AccessToken != nil)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		if in.NodeID != nil {
			view, err = pool.BindServerNode(r.Context(), tenantID, r.PathValue("id"), nodeID)
			if err != nil {
				writeDesktopError(w, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PostDesktopServiceProbeAdminHandler POST /api/admin/desktop-services/{id}/probe
// asks one desktop service how it is doing. The answer says whether the
// picture can be fetched and, when it cannot, which address stands in the
// way - the thing an operator otherwise learns from a log line.
func PostDesktopServiceProbeAdminHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		health, err := pool.ProbeServer(r.Context(), desktopTenantID(r), r.PathValue("id"))
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, health)
	}
}

func DeleteDesktopServiceAdminHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if err := pool.DeleteServer(r.Context(), desktopTenantID(r), r.PathValue("id")); err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}
}

func assignedServerNode(ctx context.Context, pool *desktoppool.Pool, tenantID, serverID string) string {
	if pool == nil || strings.TrimSpace(serverID) == "" {
		return ""
	}
	view, err := pool.View(ctx, tenantID)
	if err != nil {
		return ""
	}
	for _, server := range view.Servers {
		if server.ID == serverID {
			return strings.TrimSpace(server.NodeID)
		}
	}
	return ""
}

func PostDesktopAssignmentAdminHandler(pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		var in desktoppool.Assignment
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		item, err := pool.CreateAssignment(r.Context(), desktopTenantID(r), in)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		if bots != nil && item.Scope == desktoppool.ScopeUser {
			if nodeID := assignedServerNode(r.Context(), pool, desktopTenantID(r), item.ServerID); nodeID != "" {
				// A node with srv is where this user's new bots run. If that
				// pin is not stored, drop the assignment instead of leaving
				// the desktop and the bots on different machines. A desktop
				// without srv stays assigned; bots keep their current srv.
				if err := bots.PinOwnerNode(r.Context(), desktopTenantID(r), item.TargetID, nodeID); err != nil && !errors.Is(err, botmgmt.ErrSrv) {
					_ = pool.DeleteAssignment(r.Context(), desktopTenantID(r), item.ID)
					writeError(w, http.StatusBadGateway, "NODE_PIN", "the user was not pinned to this node's srv")
					return
				}
			}
		}
		writeJSON(w, http.StatusCreated, item)
	}
}

func DeleteDesktopAssignmentAdminHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if err := pool.DeleteAssignment(r.Context(), desktopTenantID(r), r.PathValue("id")); err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}
}

func PostDesktopCreateAdminHandler(pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return desktopUserAction(pool, bots, true)
}

func PostDesktopStopAdminHandler(pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return desktopUserAction(pool, bots, false)
}

func desktopUserAction(pool *desktoppool.Pool, bots *botmgmt.Service, create bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		var in struct {
			UserID string `json:"user_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		var (
			desktop desktoppool.Desktop
			err     error
		)
		tenantID := desktopTenantID(r)
		if create {
			desktop, err = pool.CreateDesktop(r.Context(), tenantID, in.UserID)
		} else {
			desktop, err = pool.StopDesktop(r.Context(), tenantID, in.UserID)
		}
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		// The desktop is gone, so the noVNC picture an admin may have opened
		// is gone too. Leaving it behind would hand the chat a dead page.
		// "idle" is an isolated bot display that was left running.
		if bots != nil && !create && desktop.Status != "idle" {
			bots.ForgetDesktopView(tenantID, in.UserID)
		}
		writeJSON(w, http.StatusOK, desktop)
	}
}

// PostDesktopViewAdminHandler opens (or reuses) the user's desktop and
// returns the Hub noVNC page so an admin can watch that desktop. botmgmt is
// required: it gates the page, and without it the reply would carry the
// Docker host's address and its VNC token straight to the browser.
func PostDesktopViewAdminHandler(pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil || bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		var in struct {
			UserID string `json:"user_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		tenantID := desktopTenantID(r)
		session, err := pool.OpenDesktop(r.Context(), tenantID, in.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		novnc := strings.TrimSpace(session.Novnc)
		if novnc == "" {
			writeError(w, http.StatusBadGateway, "DESKTOP_NOVNC_UNAVAILABLE", "docker service returned no vnc address")
			return
		}
		bots.NoteDesktopView(tenantID, in.UserID, novnc)
		// The admin is watching this desktop now. A bot command that finishes
		// mid-check must not pull it out from under the open noVNC page.
		bots.NoteDesktopAdminView(tenantID, in.UserID)
		gated := bots.DesktopViewURL(tenantID, in.UserID)
		if gated == "" {
			// Never fall back to the raw address: it points at the Docker
			// host's published port and carries the VNC token as userinfo.
			writeError(w, http.StatusBadGateway, "DESKTOP_NOVNC_UNAVAILABLE", "hub could not publish a vnc address")
			return
		}
		body := map[string]string{"novnc_url": gated}
		if direct := edgeDirectURL(tenantID, in.UserID, novnc, true); direct != "" {
			body["direct_url"] = direct
		}
		writeJSON(w, http.StatusOK, body)
	}
}

func desktopAPIToken() string {
	return strings.TrimSpace(os.Getenv("MACLAW_DESKTOP_API_TOKEN"))
}

func authorizeDesktopAPI(w http.ResponseWriter, r *http.Request) bool {
	token := desktopAPIToken()
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	// The global token is compared exactly as before. A node token is a
	// second branch and never replaces this one.
	if token != "" && len(got) == len(token) && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1 {
		return true
	}
	if edgeRegistry != nil && got != "" {
		if tenant := edgeRegistry.TenantForHubToken(got); tenant != "" {
			if !edgeBodyTenantAllowed(w, r, tenant) {
				return false
			}
			return true
		}
	}
	writeError(w, http.StatusUnauthorized, "DESKTOP_API_UNAUTHORIZED", "desktop api token is required")
	return false
}

// edgeBodyTenantAllowed rejects a node token whose tenant_id names another
// tenant. The query is checked too, because uploads put tenant_id there.
// A JSON body larger than 1MB is read up to the notify limit and every
// tenant field in it must name this node. The handler still receives the
// whole body.
func edgeBodyTenantAllowed(w http.ResponseWriter, r *http.Request, tenant string) bool {
	queryTenant := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if queryTenant != "" && edgeTenantMismatch(queryTenant, tenant) {
		writeError(w, http.StatusForbidden, "EDGE_TENANT", "this node cannot act for that tenant")
		return false
	}
	if r.Body == nil || r.ContentLength == 0 {
		if queryTenant == "" {
			writeError(w, http.StatusForbidden, "EDGE_TENANT", "this node cannot act for that tenant")
			return false
		}
		return true
	}
	const max = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
		return false
	}
	if len(raw) > max {
		// Notify carries a few files and is the largest JSON a node posts.
		const ceiling = 36 << 20
		rest, readErr := io.ReadAll(io.LimitReader(r.Body, int64(ceiling-max)+1))
		closer := r.Body
		if readErr != nil {
			_ = closer.Close()
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return false
		}
		if len(raw)+len(rest) > ceiling {
			_ = closer.Close()
			writeError(w, http.StatusRequestEntityTooLarge, "EDGE_TENANT", "this node cannot act for that tenant")
			return false
		}
		_ = closer.Close()
		full := make([]byte, 0, len(raw)+len(rest))
		full = append(full, raw...)
		full = append(full, rest...)
		r.Body = io.NopCloser(bytes.NewReader(full))
		r.ContentLength = int64(len(full))
		if !edgeLargeBodyTenantOK(r, full, queryTenant, tenant) {
			writeError(w, http.StatusForbidden, "EDGE_TENANT", "this node cannot act for that tenant")
			return false
		}
		return true
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if edgeBodyIsJSON(r, raw) {
		named, ok := edgeJSONTenant(raw)
		if !ok || named == "" || edgeTenantMismatch(named, tenant) {
			writeError(w, http.StatusForbidden, "EDGE_TENANT", "this node cannot act for that tenant")
			return false
		}
		return true
	}
	if queryTenant == "" {
		writeError(w, http.StatusForbidden, "EDGE_TENANT", "this node cannot act for that tenant")
		return false
	}
	return true
}

// edgeLargeBodyTenantOK checks a body that was too big to unmarshal. Every
// tenant_id and tenant value must name this node. A file sitting in front
// of the tenant is still checked. A non-JSON upload keeps using the query.
func edgeLargeBodyTenantOK(r *http.Request, raw []byte, queryTenant, tenant string) bool {
	if !edgeBodyIsJSON(r, raw) {
		return queryTenant != ""
	}
	found := false
	for _, id := range append(jsonStringFields(raw, "tenant_id"), jsonStringFields(raw, "tenant")...) {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		found = true
		if edgeTenantMismatch(id, tenant) {
			return false
		}
	}
	return found
}

// edgeJSONTenant reads the tenant a desktop call names. Session and file
// bodies use tenant_id. A machine tool call uses tenant. Both must name
// this node, and they must not name two different tenants.
func edgeJSONTenant(raw []byte) (string, bool) {
	var probe struct {
		TenantID string `json:"tenant_id"`
		Tenant   string `json:"tenant"`
	}
	if json.Unmarshal(raw, &probe) == nil {
		id := strings.TrimSpace(probe.TenantID)
		alias := strings.TrimSpace(probe.Tenant)
		if id != "" && alias != "" && edgeTenantMismatch(id, alias) {
			return "", false
		}
		if id == "" {
			id = alias
		}
		return id, true
	}
	id := strings.TrimSpace(jsonStringField(raw, "tenant_id"))
	alias := strings.TrimSpace(jsonStringField(raw, "tenant"))
	if id != "" && alias != "" && edgeTenantMismatch(id, alias) {
		return "", false
	}
	if id == "" {
		id = alias
	}
	return id, true
}

func edgeBodyIsJSON(r *http.Request, raw []byte) bool {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "json") {
		return true
	}
	if strings.Contains(ct, "octet-stream") {
		return false
	}
	return bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{"))
}

func edgeTenantMismatch(got, want string) bool {
	got = strings.TrimSpace(got)
	if got == "" {
		return false
	}
	return store.NormalizeTenantID(got) != store.NormalizeTenantID(want)
}

func jsonStringField(raw []byte, key string) string {
	fields := jsonStringFields(raw, key)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func jsonStringFields(raw []byte, key string) []string {
	needle := []byte(`"` + key + `"`)
	var out []string
	for len(raw) > 0 {
		i := bytes.Index(raw, needle)
		if i < 0 {
			return out
		}
		rest := raw[i+len(needle):]
		trimmed := bytes.TrimLeft(rest, " \t\r\n")
		if len(trimmed) == 0 || trimmed[0] != ':' {
			raw = rest
			continue
		}
		trimmed = bytes.TrimLeft(trimmed[1:], " \t\r\n")
		if len(trimmed) == 0 || trimmed[0] != '"' {
			raw = rest
			continue
		}
		trimmed = trimmed[1:]
		end := bytes.IndexByte(trimmed, '"')
		if end < 0 {
			return out
		}
		out = append(out, string(trimmed[:end]))
		raw = trimmed[end+1:]
	}
	return out
}

// botComputerContext pins the call to that bot's computer. An empty node is
// the cloud computer. A bot that is not this user's leaves the context alone.
func botComputerContext(ctx context.Context, bots *botmgmt.Service, tenantID, userID, botID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if bots == nil || strings.TrimSpace(botID) == "" {
		return ctx
	}
	owner, _ := desktop.SplitDesktopUser(userID)
	nodeID, ok := bots.DesktopComputerNode(ctx, tenantID, owner, botID)
	if !ok {
		return ctx
	}
	return desktoppool.WithComputer(ctx, nodeID)
}

// PostDesktopSessionHandler is called by MaClawSrv. It resolves the user's
// Docker service and returns a CDP URL on that machine.
func PostDesktopSessionHandler(pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			// BotID names an isolated bot (or its instance id). A bot that
			// is not isolated, or not this user's, opens the user's desktop.
			BotID string `json:"bot_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		if strings.TrimSpace(in.BotID) != "" && bots != nil {
			if bots.BotHasNoDesktop(r.Context(), in.TenantID, in.UserID, in.BotID) {
				writeError(w, http.StatusConflict, "NO_DESKTOP", botmgmt.ErrNoDesktop.Error())
				return
			}
			in.UserID = bots.IsolatedDesktopUser(r.Context(), in.TenantID, in.UserID, in.BotID)
			r = r.WithContext(botComputerContext(r.Context(), bots, in.TenantID, in.UserID, in.BotID))
		}
		// A tablet or phone bot drives its own redroid container. The kind
		// is on the bot record, so the session opens the right device
		// without the caller naming it.
		deviceCtx, kind := desktopDeviceContext(r.Context(), []*botmgmt.Service{bots}, in.TenantID, in.UserID)
		session, err := pool.OpenDesktop(deviceCtx, in.TenantID, in.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		if bots != nil {
			bots.NoteDesktopView(in.TenantID, in.UserID, session.Novnc)
		}
		// This is a bot step's wake (MaClawSrv opens a session only for a
		// screen step). Its browser work then goes straight over CDP, so this
		// is the step the 电脑 tab learns the run is on the screen from.
		pool.NoteBotGUIUse(in.TenantID, in.UserID, session.Novnc)
		ctx := withEdgeCaller(withEdgeOrigin(deviceCtx, r), r)
		cdp := ""
		if !desktopSessionIsAndroid(session) {
			// A phone or tablet has no browser: its session is valid with
			// the adb serial alone.
			relayed, cdpErr := cdpURLForSession(ctx, in.TenantID, in.UserID, session)
			if cdpErr != nil {
				writeError(w, http.StatusBadGateway, "DESKTOP_CDP_UNAVAILABLE", "desktop cdp relay is unavailable")
				return
			}
			cdp = relayed
		}
		writeJSON(w, http.StatusOK, map[string]string{"cdp_url": cdp, "display": session.Display, "desktop_type": kind})
	}
}

// PostDesktopMemoryHandler reads the container's memory from desktopd.
// It does not start or wake the desktop.
func PostDesktopMemoryHandler(pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			BotID    string `json:"bot_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		if strings.TrimSpace(in.BotID) != "" && bots != nil {
			if bots.BotHasNoDesktop(r.Context(), in.TenantID, in.UserID, in.BotID) {
				writeError(w, http.StatusConflict, "NO_DESKTOP", botmgmt.ErrNoDesktop.Error())
				return
			}
			in.UserID = bots.IsolatedDesktopUser(r.Context(), in.TenantID, in.UserID, in.BotID)
			r = r.WithContext(botComputerContext(r.Context(), bots, in.TenantID, in.UserID, in.BotID))
		}
		used, limit, err := pool.ContainerMemory(r.Context(), in.TenantID, in.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int64{"used_bytes": used, "limit_bytes": limit})
	}
}

// PostDesktopStopHandler stops one user's desktop after MaClawSrv finishes the last run.
func PostDesktopStopHandler(pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID   string `json:"tenant_id"`
			UserID     string `json:"user_id"`
			InstanceID string `json:"instance_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		if bots != nil {
			stopped, err := bots.StopDesktopIfIdle(r.Context(), in.TenantID, in.UserID, in.InstanceID)
			if err != nil {
				writeDesktopError(w, err)
				return
			}
			if !stopped {
				writeJSON(w, http.StatusOK, map[string]string{"status": "kept"})
				return
			}
			// An isolated bot display stays up. "idle" is that screen;
			// "stopped" is an owner desktop that actually exited.
			// "kept" is a login still in progress.
			status := "stopped"
			if _, bot := desktop.SplitDesktopUser(in.UserID); bot != "" {
				status = "idle"
			}
			writeJSON(w, http.StatusOK, map[string]string{"status": status})
			return
		}
		desktop, err := pool.StopDesktop(r.Context(), in.TenantID, in.UserID)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": desktop.Status, "container": desktop.Container})
	}
}

// PostDesktopHoldHandler records that this instance handed the desktop to the
// person. MaClawSrv calls it before the message reply returns.
func PostDesktopHoldHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID        string `json:"tenant_id"`
			UserID          string `json:"user_id"`
			InstanceID      string `json:"instance_id"`
			AttentionReason string `json:"attention_reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		if err := bots.HoldDesktop(r.Context(), in.TenantID, in.UserID, in.InstanceID, in.AttentionReason); err != nil {
			switch {
			case errors.Is(err, botmgmt.ErrInvalidInput):
				writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "instance is required")
			case errors.Is(err, botmgmt.ErrNotFound):
				writeError(w, http.StatusNotFound, "BOT_NOT_FOUND", "bot not found")
			default:
				writeError(w, http.StatusBadGateway, "DOCKER_SERVICE_REQUEST_FAILED", "desktop hold failed")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// PostDesktopNotifyHandler POST /api/v1/desktop-services/notify: a desktop
// run on MaClawSrv reports to the account's main bot (or a peer bot). The
// bot is the one bound to instance_id; Hub dedupes and rate-limits.
func PostDesktopNotifyHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID   string   `json:"tenant_id"`
			UserID     string   `json:"user_id"`
			InstanceID string   `json:"instance_id"`
			RunID      string   `json:"run_id"`
			Target     string   `json:"target"`
			Kind       string   `json:"kind"`
			Text       string   `json:"text"`
			Artifacts  []string `json:"artifacts"`
			ReplyTo    string   `json:"reply_to"`
			Key        string   `json:"key"`
			// Assignment protocol (S3): state, expects_reply, answer_to.
			State        string `json:"state"`
			ExpectsReply bool   `json:"expects_reply"`
			AnswerTo     string `json:"answer_to"`
			// DeliverIfDirect: a file report for the main bot from a run the
			// person started in the sender's own chat is not posted; Hub
			// answers {"direct":true} and MaClawSrv attaches the file there.
			DeliverIfDirect bool `json:"deliver_if_direct"`
			// Files are the bytes of shared paths, base64; at most 3 x 8 MB.
			Files []struct {
				Name string `json:"name"`
				MIME string `json:"mime"`
				Data string `json:"data"`
				// Ref: a file already in the bot file store (large files);
				// it must belong to this user.
				Ref string `json:"ref"`
			} `json:"files"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 36<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid notify request")
			return
		}
		if in.DeliverIfDirect {
			if direct, err := bots.ReportRunIsDirect(r.Context(), in.TenantID, in.UserID, in.InstanceID, in.RunID, in.Target); err == nil && direct {
				writeJSON(w, http.StatusOK, map[string]any{"direct": true})
				return
			}
		}
		var files []botmgmt.BotMailFile
		for _, f := range in.Files {
			if len(files) >= 3 {
				break
			}
			if ref := strings.TrimSpace(f.Ref); ref != "" {
				if botFiles == nil {
					continue
				}
				tenant, owner := botFileOwner(in.TenantID, in.UserID)
				m, err := botFiles.Get(tenant, owner, ref)
				if err != nil {
					writeError(w, http.StatusBadRequest, "BOT_FILE_NOT_FOUND", "the stored file "+ref+" is not available: "+err.Error())
					return
				}
				name := strings.TrimSpace(f.Name)
				if name == "" {
					name = m.Name
				}
				files = append(files, botmgmt.BotMailFile{Name: name, MIME: m.MIME, Size: int(m.Size), SHA: m.SHA256, Ref: m.ID})
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				continue
			}
			// Stored before the message, so a receiver woken by it can fetch at once.
			if stored, err := bots.StoreBotMailFile(in.TenantID, f.Name, f.MIME, raw); err == nil {
				files = append(files, stored)
			}
		}
		note, err := bots.PostBotReportFromInstance(r.Context(), in.TenantID, in.UserID, in.InstanceID, botmgmt.BotCrossNote{
			Target: in.Target, Topic: in.Kind, Text: in.Text, Artifacts: in.Artifacts, RunID: in.RunID, ReplyTo: in.ReplyTo, Key: in.Key, Files: files,
			State: in.State, ExpectsReply: in.ExpectsReply, AnswerTo: in.AnswerTo,
		})
		if err != nil {
			switch {
			case errors.Is(err, botmgmt.ErrInvalidInput):
				writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "instance, user and text are required")
			case botNameErrorStatus(err) != 0:
				writeError(w, botNameErrorStatus(err), botNameErrorCode(err), err.Error())
			case errors.Is(err, botmgmt.ErrNotFound), errors.Is(err, botmgmt.ErrNoSuchBot):
				writeError(w, http.StatusNotFound, "BOT_NOT_FOUND", "no such bot")
			case errors.Is(err, botmgmt.ErrRateLimited):
				writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", err.Error())
			case errors.Is(err, botmgmt.ErrHopLimit):
				writeError(w, http.StatusConflict, "HOP_LIMIT", err.Error())
			default:
				writeError(w, http.StatusBadGateway, "DOCKER_SERVICE_REQUEST_FAILED", "notify failed")
			}
			return
		}
		writeJSON(w, http.StatusOK, note)
	}
}

// PostDesktopInboxHandler lets a MaClawSrv run read its bot's Hub mailbox:
// {tenant_id,user_id,instance_id,ack:[ids]} acks ids and returns the rest.
func PostDesktopInboxHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID   string   `json:"tenant_id"`
			UserID     string   `json:"user_id"`
			InstanceID string   `json:"instance_id"`
			Ack        []string `json:"ack"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid inbox request")
			return
		}
		items, err := bots.BotMailboxForInstance(r.Context(), in.TenantID, in.UserID, in.InstanceID, in.Ack)
		if err != nil {
			switch {
			case errors.Is(err, botmgmt.ErrInvalidInput):
				writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "instance and user are required")
			case botNameErrorStatus(err) != 0:
				writeError(w, botNameErrorStatus(err), botNameErrorCode(err), err.Error())
			case errors.Is(err, botmgmt.ErrNotFound), errors.Is(err, botmgmt.ErrNoSuchBot):
				writeError(w, http.StatusNotFound, "BOT_NOT_FOUND", "no such bot")
			default:
				writeError(w, http.StatusBadGateway, "DOCKER_SERVICE_REQUEST_FAILED", "inbox failed")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// PostDesktopAppHandler forwards an app command from MaClawSrv to the user's Docker service.
func PostDesktopAppHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID string   `json:"tenant_id"`
			UserID   string   `json:"user_id"`
			Display  string   `json:"display"`
			Args     []string `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		output, err := pool.RunApp(r.Context(), in.TenantID, in.UserID, in.Display, in.Args)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		noteDesktopScreenUse(r.Context(), pool, in.TenantID, in.UserID)
		writeJSON(w, http.StatusOK, map[string]string{"output": output})
	}
}

// PostDesktopOpenHandler forwards a request to start one GUI program.
// The program is argv, not a shell line.
func PostDesktopOpenHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID string   `json:"tenant_id"`
			UserID   string   `json:"user_id"`
			Display  string   `json:"display"`
			Program  string   `json:"program"`
			Args     []string `json:"args"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		output, err := pool.RunOpen(r.Context(), in.TenantID, in.UserID, in.Display, in.Program, in.Args)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		noteDesktopScreenUse(r.Context(), pool, in.TenantID, in.UserID)
		writeJSON(w, http.StatusOK, map[string]string{"output": output})
	}
}

// PostDesktopInstallHandler forwards a package install from MaClawSrv to the
// user's Docker service. The package list is apt-get argv, not a shell line.
func PostDesktopInstallHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID string   `json:"tenant_id"`
			UserID   string   `json:"user_id"`
			Packages []string `json:"packages"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		output, err := pool.RunInstall(r.Context(), in.TenantID, in.UserID, in.Packages)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": output})
	}
}

// PostDesktopFileHandler forwards a container file read, write, edit, list, or bytes fetch.
func PostDesktopFileHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		ctx := withEdgeCaller(withEdgeOrigin(r.Context(), r), r)
		var in struct {
			TenantID  string `json:"tenant_id"`
			UserID    string `json:"user_id"`
			Action    string `json:"action"`
			Path      string `json:"path"`
			Content   string `json:"content"`
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		direct, directErr := issueLocalDataURL(ctx, pool, in.TenantID, in.UserID, "file")
		if directErr != nil {
			writeDesktopError(w, directErr)
			return
		}
		if direct != "" {
			writeJSON(w, http.StatusOK, map[string]string{"direct_url": direct})
			return
		}
		if localProbe(r) {
			writeError(w, http.StatusConflict, "LOCAL_UNAVAILABLE", "local desktop path is not available")
			return
		}
		output, err := pool.RunFile(r.Context(), in.TenantID, in.UserID, in.Action, in.Path, in.Content, in.OldString, in.NewString)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": output})
	}
}

// PostDesktopBashHandler runs one command in the user's desktop container.
func PostDesktopBashHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID    string `json:"tenant_id"`
			UserID      string `json:"user_id"`
			Command     string `json:"command"`
			NeedsScreen bool   `json:"needs_screen"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		output, err := pool.RunBashScreen(r.Context(), in.TenantID, in.UserID, in.Command, in.NeedsScreen)
		var required *desktopbot.ScreenRequiredError
		if errors.As(err, &required) {
			writeJSON(w, http.StatusOK, map[string]any{"output": required.Output, "code": desktopbot.CodeScreenRequired})
			return
		}
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": output})
	}
}

// PostDesktopHTTPHandler fetches one URL through the desktop container's network.
func PostDesktopHTTPHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			URL      string `json:"url"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		body, status, kind, err := pool.RunHTTP(r.Context(), in.TenantID, in.UserID, in.URL)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"body": body, "status": status, "content_type": kind})
	}
}

// PostDesktopScreenshotHandler returns a PNG of the user's cloud desktop for
// MaClawSrv's desktop tool. It uses the same desktop API token as /app, and
// the image travels base64-encoded in JSON like the other desktop replies.
func PostDesktopScreenshotHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		ctx := withEdgeCaller(withEdgeOrigin(r.Context(), r), r)
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			Display  string `json:"display"`
			Name     string `json:"name"`
			desktop.ShotOptions
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop service settings")
			return
		}
		if direct, directErr := issueLocalDataURL(ctx, pool, in.TenantID, in.UserID, "screenshot"); directErr != nil || direct != "" {
			if directErr != nil {
				writeDesktopError(w, directErr)
				return
			}
			noteDesktopScreenUse(ctx, pool, in.TenantID, in.UserID)
			writeJSON(w, http.StatusOK, map[string]any{"direct_url": direct})
			return
		}
		shot, saved, err := pool.ScreenshotWith(r.Context(), in.TenantID, in.UserID, in.Display, in.Name, in.ShotOptions)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		noteDesktopScreenUse(r.Context(), pool, in.TenantID, in.UserID)
		body := map[string]any{
			"mime":          shot.MIME,
			"image_base64":  base64.StdEncoding.EncodeToString(shot.Data),
			"bytes":         len(shot.Data),
			"screen_width":  shot.ScreenWidth,
			"screen_height": shot.ScreenHeight,
			"image_width":   shot.ImageWidth,
			"image_height":  shot.ImageHeight,
			"scale":         shot.Scale,
			"region":        shot.Region,
		}
		if shot.HasCursor {
			body["cursor"] = []int{shot.CursorX, shot.CursorY}
		}
		if saved != "" {
			body["saved_path"] = saved
		}
		writeJSON(w, http.StatusOK, body)
	}
}

// PostDesktopCtlHandler runs one desktop control request (clipboard,
// windows, screen info, wait, status, accessibility tree) for MaClawSrv's
// desktop tool and the desktop MCP server. Same desktop API token as /app.
func PostDesktopCtlHandler(pool *desktoppool.Pool, bots ...*botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID string         `json:"tenant_id"`
			UserID   string         `json:"user_id"`
			Display  string         `json:"display"`
			Request  map[string]any `json:"request"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil || in.Request == nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid desktop control request")
			return
		}
		ctx := r.Context()
		op, _ := in.Request["op"].(string)
		if strings.TrimSpace(op) == desktop.CtlScreen && in.Request["orientation"] == nil {
			// A tablet or phone answers with its own device, not the
			// owner's Linux screen.
			ctx, _ = desktopDeviceContext(ctx, bots, in.TenantID, in.UserID)
		}
		out, err := pool.Ctl(ctx, in.TenantID, in.UserID, in.Display, in.Request)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		noteDesktopScreenUse(r.Context(), pool, in.TenantID, in.UserID)
		// A failed rotation returns above and is not stored. The bot's next
		// read still sees the direction the device was already in.
		for _, b := range bots {
			b.NoteDesktopCtl(in.TenantID, in.UserID, in.Request)
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// PostDesktopDelegateHandler lets the server-side main bot (a MaClawSrv run
// of the account primary) hand work to a teammate:
// {tenant_id,user_id,instance_id,target,text,key}. Hub stores the delegate
// note and starts it itself. A missing target answers with the team.
func PostDesktopDelegateHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID   string `json:"tenant_id"`
			UserID     string `json:"user_id"`
			InstanceID string `json:"instance_id"`
			Target     string `json:"target"`
			Text       string `json:"text"`
			Brief      string `json:"brief"`
			Order      string `json:"order"`
			Key        string `json:"key"`
			ParentID   string `json:"parent_id"`
			Reviewer   string `json:"reviewer"`
			// Artifacts are the sender-side desktop paths, in the same order
			// as Files. Hub rewrites them to the receiver-local copies.
			Artifacts []string `json:"artifacts"`
			// Files are the bytes of shared paths, base64; at most 3 x 8 MB.
			Files []struct {
				Name string `json:"name"`
				MIME string `json:"mime"`
				Data string `json:"data"`
				// Ref: a file already in the bot file store (large files);
				// it must belong to this user.
				Ref string `json:"ref"`
			} `json:"files"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 36<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid delegate request")
			return
		}
		var files []botmgmt.BotMailFile
		usedArtifacts := []string{}
		artifactAt := func(i int) string {
			if i >= 0 && i < len(in.Artifacts) {
				return strings.TrimSpace(in.Artifacts[i])
			}
			return ""
		}
		for i, f := range in.Files {
			if len(files) >= 3 {
				break
			}
			if ref := strings.TrimSpace(f.Ref); ref != "" {
				if botFiles == nil {
					continue
				}
				tenant, owner := botFileOwner(in.TenantID, in.UserID)
				m, err := botFiles.Get(tenant, owner, ref)
				if err != nil {
					writeError(w, http.StatusBadRequest, "BOT_FILE_NOT_FOUND", "the stored file "+ref+" is not available: "+err.Error())
					return
				}
				name := strings.TrimSpace(f.Name)
				if name == "" {
					name = m.Name
				}
				files = append(files, botmgmt.BotMailFile{Name: name, MIME: m.MIME, Size: int(m.Size), SHA: m.SHA256, Ref: m.ID})
				usedArtifacts = append(usedArtifacts, artifactAt(i))
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				continue
			}
			// Stored before the order, so Hub can copy it onto the receiver's
			// desktop before that bot starts.
			if stored, err := bots.StoreBotMailFile(in.TenantID, f.Name, f.MIME, raw); err == nil {
				files = append(files, stored)
				usedArtifacts = append(usedArtifacts, artifactAt(i))
			}
		}
		note, err := bots.PostBotDelegateFromInstance(r.Context(), in.TenantID, in.UserID, in.InstanceID, botmgmt.BotCrossNote{Target: in.Target, Text: firstNonEmptyString(in.Brief, in.Text), Order: firstNonEmptyString(in.Order, in.Text), Key: in.Key, ParentID: in.ParentID, Reviewer: in.Reviewer, Artifacts: usedArtifacts, Files: files})
		if err != nil {
			team, _ := bots.BotTeam(r.Context(), in.TenantID, in.UserID)
			names := []string{}
			for _, b := range team {
				names = append(names, fmt.Sprintf("%v (%v)", b["name"], b["id"]))
			}
			teamText := "; bots: " + strings.Join(names, ", ")
			switch {
			case errors.Is(err, botmgmt.ErrNotPrimary):
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "only the main bot can delegate" + teamText, "team": team})
			case botNameErrorStatus(err) != 0:
				writeJSON(w, botNameErrorStatus(err), map[string]any{"error": err.Error(), "code": botNameErrorCode(err), "team": team})
			case errors.Is(err, botmgmt.ErrNoSuchBot), errors.Is(err, botmgmt.ErrNotFound):
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such bot" + teamText, "team": team})
			case errors.Is(err, botmgmt.ErrInvalidInput):
				writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "instance, user, target and text are required")
			default:
				writeError(w, http.StatusBadGateway, "DOCKER_SERVICE_REQUEST_FAILED", "delegate failed")
			}
			return
		}
		writeJSON(w, http.StatusOK, note)
	}
}

// PostDesktopAssignmentsHandler POST /api/v1/desktop-services/assignments:
// a MaClawSrv run lists the assignments its bot gave or got.
func PostDesktopAssignmentsHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID   string `json:"tenant_id"`
			UserID     string `json:"user_id"`
			InstanceID string `json:"instance_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid assignments request")
			return
		}
		items, err := bots.ListAssignmentsForInstance(r.Context(), in.TenantID, in.UserID, in.InstanceID)
		if err != nil {
			writeAssignmentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// PostDesktopAssignmentReviewHandler POST /api/v1/desktop-services/assignment-review:
// the main bot (or the named reviewer) accepts or returns a result.
func PostDesktopAssignmentReviewHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID     string `json:"tenant_id"`
			UserID       string `json:"user_id"`
			InstanceID   string `json:"instance_id"`
			AssignmentID string `json:"assignment_id"`
			Verdict      string `json:"verdict"`
			Note         string `json:"note"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid review request")
			return
		}
		a, err := bots.ReviewAssignmentFromInstance(r.Context(), in.TenantID, in.UserID, in.InstanceID, in.AssignmentID, in.Verdict, in.Note)
		if err != nil {
			writeAssignmentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, a)
	}
}

func writeAssignmentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, botmgmt.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", err.Error())
	case botNameErrorStatus(err) != 0:
		writeError(w, botNameErrorStatus(err), botNameErrorCode(err), err.Error())
	case errors.Is(err, botmgmt.ErrNotFound), errors.Is(err, botmgmt.ErrNoSuchBot):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "no such bot or assignment")
	case errors.Is(err, botmgmt.ErrNotPrimary):
		writeError(w, http.StatusForbidden, "NOT_PRIMARY", err.Error())
	case errors.Is(err, botmgmt.ErrHopLimit):
		writeError(w, http.StatusConflict, "HOP_LIMIT", err.Error())
	default:
		writeError(w, http.StatusBadGateway, "DOCKER_SERVICE_REQUEST_FAILED", "assignment request failed")
	}
}

// PostDesktopSayHandler POST /api/v1/desktop-services/say: a bot (main or
// sub) speaks to the person directly, or into a room. 409 ALREADY_SAID
// when another bot already said the same there.
func PostDesktopSayHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID    string `json:"tenant_id"`
			UserID      string `json:"user_id"`
			InstanceID  string `json:"instance_id"`
			Room        string `json:"room"`
			Text        string `json:"text"`
			Key         string `json:"key"`
			MessageKind string `json:"message_kind"`
			// Files: a server-started turn's deliverables, base64; at most
			// 3 x 8 MB like a notify. Stored before the note is written.
			Files []struct {
				Name string `json:"name"`
				MIME string `json:"mime"`
				Data string `json:"data"`
				// Ref: a file already in the bot file store (large files);
				// it must belong to this user.
				Ref string `json:"ref"`
			} `json:"files"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 36<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid say request")
			return
		}
		var files []botmgmt.BotMailFile
		for _, f := range in.Files {
			if len(files) >= 3 {
				break
			}
			if ref := strings.TrimSpace(f.Ref); ref != "" {
				if botFiles == nil {
					continue
				}
				tenant, owner := botFileOwner(in.TenantID, in.UserID)
				m, err := botFiles.Get(tenant, owner, ref)
				if err != nil {
					writeError(w, http.StatusBadRequest, "BOT_FILE_NOT_FOUND", "the stored file "+ref+" is not available: "+err.Error())
					return
				}
				name := strings.TrimSpace(f.Name)
				if name == "" {
					name = m.Name
				}
				files = append(files, botmgmt.BotMailFile{Name: name, MIME: m.MIME, Size: int(m.Size), SHA: m.SHA256, Ref: m.ID})
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				continue
			}
			if stored, err := bots.StoreBotMailFile(in.TenantID, f.Name, f.MIME, raw); err == nil {
				files = append(files, stored)
			}
		}
		note, err := bots.SayFilesKindFromInstance(r.Context(), in.TenantID, in.UserID, in.InstanceID, in.Room, in.Text, in.Key, files, in.MessageKind)
		var said *botmgmt.AlreadySaidError
		var worker *botmgmt.WorkerSayError
		switch {
		case errors.As(err, &worker):
			writeJSON(w, http.StatusForbidden, map[string]any{"code": "WORKER_SAY", "message": worker.Error(), "assignment_id": worker.AssignmentID, "router": worker.Router})
		case errors.As(err, &said):
			writeJSON(w, http.StatusConflict, map[string]any{"code": "ALREADY_SAID", "message": "ALREADY_SAID by " + said.By, "by": said.By, "id": said.NoteID})
		case errors.Is(err, botmgmt.ErrRateLimited):
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", err.Error())
		case err != nil:
			writeAssignmentError(w, err)
		default:
			writeJSON(w, http.StatusOK, note)
		}
	}
}

// botNameErrorStatus: a bot name that fits none or several bots, said in a
// sentence the calling bot can pass on (0: not such an error).
func botNameErrorStatus(err error) int {
	var ne *botmgmt.BotNameError
	if !errors.As(err, &ne) {
		return 0
	}
	if errors.Is(err, botmgmt.ErrNoSuchBot) {
		return http.StatusNotFound
	}
	return http.StatusConflict
}

func botNameErrorCode(err error) string {
	switch {
	case errors.Is(err, botmgmt.ErrAmbiguousBot):
		return "BOT_AMBIGUOUS"
	case errors.Is(err, botmgmt.ErrNameTaken):
		return "BOT_NAME_TAKEN"
	}
	return "BOT_NOT_FOUND"
}
