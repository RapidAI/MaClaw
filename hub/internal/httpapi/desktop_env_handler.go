package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// desktopEnvBooks is the account-bound code book for GUI desktop environments.
// It is process-local, like edge enrollment codes: a restart invalidates
// unused codes, which is the safe side of the one-time rule.
var (
	desktopEnvBookMu sync.Mutex
	desktopEnvBooks  = map[string]*desktopenv.CodeBook{}
)

func desktopEnvBook(tenantID string) *desktopenv.CodeBook {
	tenantID = desktopEnvBookKey(tenantID)
	desktopEnvBookMu.Lock()
	defer desktopEnvBookMu.Unlock()
	if desktopEnvBooks[tenantID] == nil {
		desktopEnvBooks[tenantID] = desktopenv.NewCodeBook()
	}
	return desktopEnvBooks[tenantID]
}

// desktopEnvBookIfExists is the code book of a tenant, or nil when that
// tenant never asked for a code. Callers that do not authenticate the
// request use it, so an anonymous caller cannot grow the book map.
func desktopEnvBookIfExists(tenantID string) *desktopenv.CodeBook {
	tenantID = desktopEnvBookKey(tenantID)
	desktopEnvBookMu.Lock()
	defer desktopEnvBookMu.Unlock()
	return desktopEnvBooks[tenantID]
}

func desktopEnvBookKey(tenantID string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	return tenantID
}

// findDesktopEnvBookByCode locates the existing CodeBook that holds code
// without ever creating a new book. It checks the caller-supplied tenant first
// and falls back to scanning existing tenant books so a cross-Hub GUI (which
// does not know the target Hub's tenant ID) can still spend a code issued on
// this Hub.
func findDesktopEnvBookByCode(tenantID, code string) (string, *desktopenv.CodeBook) {
	key := desktopEnvBookKey(tenantID)
	if book := desktopEnvBookIfExists(key); book != nil {
		if _, err := book.Peek(code); !errors.Is(err, desktopenv.ErrCodeInvalid) {
			return key, book
		}
	}
	desktopEnvBookMu.Lock()
	candidates := make([]struct {
		tenant string
		book   *desktopenv.CodeBook
	}, 0, len(desktopEnvBooks))
	for tid, b := range desktopEnvBooks {
		if tid == key || b == nil {
			continue
		}
		candidates = append(candidates, struct {
			tenant string
			book   *desktopenv.CodeBook
		}{tenant: tid, book: b})
	}
	desktopEnvBookMu.Unlock()
	for _, c := range candidates {
		if _, err := c.book.Peek(code); !errors.Is(err, desktopenv.ErrCodeInvalid) {
			return c.tenant, c.book
		}
	}
	return "", nil
}

// PostDesktopEnvCodeHandler POST /api/v1/bots/desktop-env/code
// issues a one-time code bound to the calling machine's user.
func PostDesktopEnvCodeHandler(identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		code, err := desktopEnvBook(principal.TenantID).Issue(principal.UserID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CODE", err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"code":    code.Code,
			"account": principal.UserID,
			"until":   code.Until,
		})
	}
}

type desktopEnvEnrollBody struct {
	Code         string `json:"code"`
	Account      string `json:"account"`
	TenantID     string `json:"tenant_id"`
	DesktopdKey  string `json:"desktopd_key"`
	Version      string `json:"version"`
	AdvertiseURL string `json:"advertise_url"`
	DirectBase   string `json:"direct_base"`
	HostRAMBytes uint64 `json:"host_ram_bytes"`
	HostCPUs     int    `json:"host_cpus"`
	// Name is the machine name. It is the name the owner sees as the
	// computer name, so it must be the name of the machine, not a label the
	// Hub invents.
	Name string `json:"name"`
	// Device names what this computer drives: "macos" for the machine's own
	// screen, "ios_simulator" for an iOS simulator on that machine.
	Device string `json:"device"`
	// Platform is the host OS: windows, linux, or macos. It lets the admin
	// check list name a Windows computer and a Linux computer differently.
	Platform string `json:"platform"`
}

// resolveDesktopEnvOwnerUserID maps an account string (email, phone, or user
// ID) to the target tenant's internal user ID so an admin-issued edge code
// enrolled cross-Hub attaches to that user's computer list.
func resolveDesktopEnvOwnerUserID(ctx context.Context, identity desktopEnvAccounts, tenantID, account string) string {
	account = strings.TrimSpace(account)
	if account == "" || identity == nil || identity.UsersRepo() == nil {
		return ""
	}
	tenantID = store.NormalizeTenantID(tenantID)
	ctx = auth.WithTenant(ctx, tenantID)
	kind, value := desktopEnvClaimIdentityKind(account)
	if value != "" {
		var (
			user *store.User
			err  error
		)
		if kind == "phone" {
			user, err = identity.UsersRepo().GetByTenantIdentity(ctx, tenantID, "phone", value)
		} else {
			user, err = identity.UsersRepo().GetByTenantEmail(ctx, tenantID, value)
		}
		if err == nil && user != nil && strings.TrimSpace(user.ID) != "" {
			return strings.TrimSpace(user.ID)
		}
	}
	if user, err := identity.UsersRepo().GetByID(ctx, account); err == nil && user != nil && strings.TrimSpace(user.ID) != "" {
		return strings.TrimSpace(user.ID)
	}
	return ""
}

// PostDesktopEnvEnrollHandler POST /api/v1/edge/desktop-env/enroll
// spends an account-bound code, then enrolls through the existing edge path
// so Hub treats the GUI node like any other desktopd. The code is spent
// before the edge write; a failed write does not restore it.
func PostDesktopEnvEnrollHandler(reg *edgenode.Registry, pool *desktoppool.Pool, bots *botmgmt.Service, identities ...desktopEnvAccounts) http.HandlerFunc {
	var identity desktopEnvAccounts
	if len(identities) > 0 {
		identity = identities[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if reg == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "invalid enrollment")
			return
		}
		var in desktopEnvEnrollBody
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "invalid enrollment")
			return
		}
		account := strings.TrimSpace(in.Account)
		if account == "" {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "account is required")
			return
		}
		if strings.TrimSpace(in.Code) == "" {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", desktopenv.ErrCodeRequired.Error())
			return
		}
		// The enroll endpoint is unauthenticated: the code is the credential.
		// It must not create a code book for an arbitrary tenant, or a caller
		// could grow this map with books nobody will ever use.
		bookTenant, book := findDesktopEnvBookByCode(in.TenantID, in.Code)
		if book == nil {
			// Validate forwarding prerequisites BEFORE adopting the registry
			// code so a rejected request never mutates HostKind on an unspent
			// admin edge code.
			if strings.TrimSpace(in.DesktopdKey) == "" {
				writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "desktopd key is required")
				return
			}
			if _, err := edgenode.ParseDirectBase(in.DirectBase); err != nil {
				writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", err.Error())
				return
			}
			// Cross-Hub registrations commonly paste an edge enrollment code
			// issued directly in the target Hub's admin panel (stored in
			// edgenode.Registry rather than desktopEnvBooks). Resolve the
			// target account (email/phone/user_id) to the Hub's internal
			// user ID so the hardware computer attaches to that user's
			// computer list in MBot creation.
			ownerUserID := ""
			if codeTenant, ok := reg.PeekCodeTenant(in.Code); ok && identity != nil && identity.UsersRepo() != nil {
				ownerUserID = resolveDesktopEnvOwnerUserID(r.Context(), identity, codeTenant, account)
				if ownerUserID == "" {
					writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "this account is not on this hub")
					return
				}
			}
			adopted, ok := reg.AdoptGUIEnrollment(in.Code, account, ownerUserID, desktopEnvDeviceKind(in.Device), desktopEnvPlatform(in.Platform))
			if !ok {
				writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "registration code is not valid")
				return
			}
			forward := map[string]any{
				"code":           adopted.Code,
				"desktopd_key":   in.DesktopdKey,
				"version":        in.Version,
				"has_desktopd":   true,
				"has_srv":        false,
				"advertise_url":  in.AdvertiseURL,
				"direct_base":    in.DirectBase,
				"host_ram_bytes": in.HostRAMBytes,
				"host_cpus":      in.HostCPUs,
			}
			body, err := json.Marshal(forward)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "DESKTOP_ENV_ENROLL", "enrollment could not be forwarded")
				return
			}
			req := r.Clone(r.Context())
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.ContentLength = int64(len(body))
			PostEdgeEnrollHandler(reg, pool, bots).ServeHTTP(w, req)
			return
		}
		// One code is one computer: a code issued for the iOS simulator
		// cannot register the Mac's own screen under that name. The code is
		// looked at before it is spent, so a mismatch does not burn it.
		peeked, peekErr := book.Peek(in.Code)
		if peekErr != nil {
			status := http.StatusBadRequest
			if errors.Is(peekErr, desktopenv.ErrCodeUsed) || errors.Is(peekErr, desktopenv.ErrCodeExpired) {
				status = http.StatusConflict
			}
			writeError(w, status, "DESKTOP_ENV_ENROLL", peekErr.Error())
			return
		}
		device := desktopEnvDeviceKind(in.Device)
		if device != peeked.DeviceKind {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "this registration code is for another computer")
			return
		}
		spent, err := book.Spend(in.Code, account)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, desktopenv.ErrCodeUsed) || errors.Is(err, desktopenv.ErrCodeExpired) || errors.Is(err, desktopenv.ErrCodeAccount) {
				status = http.StatusConflict
			}
			writeError(w, status, "DESKTOP_ENV_ENROLL", err.Error())
			return
		}
		// The code was issued to the account that will own the computer. The
		// requester is the machine that asked for it, which is another
		// account when somebody registers a computer for somebody else.
		issued, err := reg.IssueDesktopEnvCodeBy(r.Context(), bookTenant, account, desktopEnvNodeName(in.Name), spent.IssuedBy, device, desktopEnvPlatform(in.Platform))
		if err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", err.Error())
			return
		}
		forward := map[string]any{
			"code":           issued.Code,
			"account":        account,
			"tenant_id":      bookTenant,
			"desktopd_key":   in.DesktopdKey,
			"version":        in.Version,
			"has_desktopd":   true,
			"has_srv":        false,
			"advertise_url":  in.AdvertiseURL,
			"direct_base":    in.DirectBase,
			"host_ram_bytes": in.HostRAMBytes,
			"host_cpus":      in.HostCPUs,
		}
		body, err := json.Marshal(forward)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "DESKTOP_ENV_ENROLL", "enrollment could not be forwarded")
			return
		}
		req := r.Clone(r.Context())
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		PostEdgeEnrollHandler(reg, pool, bots).ServeHTTP(w, req)
	}
}

// desktopEnvOwnedBy is true only when this user bound or registered the node.
// An empty user matches nothing, including a node with blank ownership fields.
func desktopEnvOwnedBy(node edgenode.Node, userID string) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(node.BoundAccount), userID) {
		return true
	}
	if strings.TrimSpace(node.OwnerUserID) == userID {
		return true
	}
	// A machine that registered the computer for this account keeps the right
	// to remove it again, even when the account it was registered for is
	// somebody else's. Only a GUI node carries that trail: on an admin
	// issued node IssuedBy is the operator's name, not an account.
	if node.HostKind != "gui" {
		return false
	}
	return strings.TrimSpace(node.IssuedBy) == userID
}

// desktopEnvNodeName is the name the owner sees as the computer name. It is
// the machine name of the desktop that registered.
func desktopEnvNodeName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Desktop environment"
	}
	return name
}

// desktopEnvDeviceKind is what the computer drives. An empty kind is a node
// that drives the machine's own screen.
func desktopEnvDeviceKind(device string) string {
	return desktop.NormalizeDeviceKind(device)
}

// desktopEnvPlatform canonicalizes the host OS a desktop-environment
// computer reported. "darwin" is the macOS GOOS spelling, so it folds onto
// macos. An unknown or missing value stays empty: an older client still
// enrolls, and the admin list falls back to the generic computer label.
func desktopEnvPlatform(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	case "darwin", "macos", "mac":
		return "macos"
	}
	return ""
}

// DeleteDesktopEnvHandler DELETE /api/v1/self-desktop-env/{node_id}
// drops the GUI node and releases its occupancy. The caller must either
// authenticate as the owning user (machine bearer) OR authenticate as the
// node itself via X-Node-Id + Authorization: Bearer <node_secret> (used when
// a hardware computer registered cross-Hub unregisters itself without sending
// another Hub's machine token).
func DeleteDesktopEnvHandler(reg *edgenode.Registry, broker *edgenode.Broker, pool *desktoppool.Pool, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if reg == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		nodeID := strings.TrimSpace(r.PathValue("node_id"))
		var tenantID, ownerUserID string
		hdrNodeID := strings.TrimSpace(r.Header.Get("X-Node-Id"))
		if hdrNodeID != "" && hdrNodeID == nodeID {
			secret := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			node, err := reg.Authenticate(r.Context(), hdrNodeID, secret)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "EDGE_AUTH", "node secret is invalid")
				return
			}
			tenantID = node.TenantID
			ownerUserID = strings.TrimSpace(node.OwnerUserID)
		} else {
			principal, ok := botMachine(w, r, identity)
			if !ok {
				return
			}
			node, err := reg.Lookup(r.Context(), nodeID)
			if err != nil || !desktopEnvOwnedBy(node, principal.UserID) {
				writeError(w, http.StatusNotFound, "DESKTOP_ENV_GONE", "desktop environment is not registered")
				return
			}
			tenantID = principal.TenantID
			ownerUserID = principal.UserID
		}
		if pool != nil {
			view, viewErr := pool.View(r.Context(), tenantID)
			if viewErr == nil {
				for _, server := range view.Servers {
					if server.NodeID != nodeID {
						continue
					}
					owner := strings.TrimSpace(server.OwnerID)
					if owner == "" {
						owner = ownerUserID
					}
					if owner != "" {
						if _, err := pool.DetachOwnedServer(r.Context(), tenantID, owner, server.ID); err == nil {
							continue
						}
					}
					_ = pool.DeleteServer(r.Context(), tenantID, server.ID)
				}
			}
		}
		retireEdgeNodes(r.Context(), reg, broker, bots, tenantID, []string{nodeID})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "node_id": nodeID, "released": true})
	}
}
