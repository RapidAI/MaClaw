package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// desktopEnvRegisterBody is one client-initiated registration. The client
// registers itself: it carries no registration code, and the Hub issues and
// spends the one-time code inside this call.
type desktopEnvRegisterBody struct {
	// Account is the account the computer belongs to. Empty means the
	// account of the caller. An account that is not the caller's own is
	// refused here: naming somebody else's account needs the verification
	// code flow, which proves the caller may name it.
	Account string `json:"account"`
	// Name is the machine name the owner reads as the computer name.
	Name string `json:"name"`
	// Device names what this computer drives: "macos" for the machine's own
	// screen, "ios_simulator" for a simulator on that machine. Empty is the
	// machine's own screen.
	Device string `json:"device"`
	// Platform is the host OS: windows, linux, or macos. It lets the admin
	// check list name a Windows computer and a Linux computer differently.
	Platform string `json:"platform"`
	// DesktopdKey is the key the client generated for its own desktopd.
	DesktopdKey string `json:"desktopd_key"`
	// Version and the host facts are what the edge enroll path records.
	Version      string `json:"version"`
	AdvertiseURL string `json:"advertise_url"`
	DirectBase   string `json:"direct_base"`
	HostRAMBytes uint64 `json:"host_ram_bytes"`
	HostCPUs     int    `json:"host_cpus"`
}

// PostDesktopEnvRegisterHandler POST /api/v1/bots/desktop-env/enroll
// registers one computer of the calling account. The client registers
// itself and carries no registration code: the Hub issues the one-time code
// and spends it inside this call, so the code never leaves the Hub and no
// administrator has to hand one out.
//
// A registration for another account is refused with DESKTOP_ENV_ACCOUNT:
// naming somebody else's account needs the verification code flow, which
// proves the caller may name that account.
func PostDesktopEnvRegisterHandler(identity desktopEnvAccounts, reg *edgenode.Registry, pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if reg == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		var in desktopEnvRegisterBody
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "invalid registration")
			return
		}
		if !desktop.ValidDeviceKind(in.Device) {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "unknown device kind")
			return
		}
		if strings.TrimSpace(in.DesktopdKey) == "" {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "desktopd key is required")
			return
		}
		account, err := desktopEnvRegisterAccount(r.Context(), identity, principal, in.Account)
		if err != nil {
			writeError(w, http.StatusForbidden, "DESKTOP_ENV_ACCOUNT", err.Error())
			return
		}
		issued, err := reg.IssueDesktopEnvCodeBy(r.Context(), principal.TenantID, account, desktopEnvNodeName(in.Name), account, desktopEnvDeviceKind(in.Device), desktopEnvPlatform(in.Platform))
		if err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", err.Error())
			return
		}
		// The one-time code is spent by the edge enroll path right here.
		forward := map[string]any{
			"code":           issued.Code,
			"account":        account,
			"tenant_id":      principal.TenantID,
			"desktopd_key":   strings.TrimSpace(in.DesktopdKey),
			"version":        strings.TrimSpace(in.Version),
			"has_desktopd":   true,
			"has_srv":        false,
			"advertise_url":  strings.TrimSpace(in.AdvertiseURL),
			"direct_base":    strings.TrimSpace(in.DirectBase),
			"host_ram_bytes": in.HostRAMBytes,
			"host_cpus":      in.HostCPUs,
		}
		body, err := json.Marshal(forward)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "DESKTOP_ENV_ENROLL", "registration could not be prepared")
			return
		}
		req := r.Clone(r.Context())
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		capture := &desktopEnvRegisterCapture{header: http.Header{}, status: http.StatusOK}
		PostEdgeEnrollHandler(reg, pool, bots).ServeHTTP(capture, req)
		if capture.status != http.StatusCreated {
			desktopEnvRegisterWriteFailure(w, capture)
			return
		}
		out := map[string]any{}
		if err := json.Unmarshal(capture.body.Bytes(), &out); err != nil {
			writeError(w, http.StatusBadGateway, "DESKTOP_ENV_ENROLL", "the enrollment answer could not be read")
			return
		}
		out["account"] = account
		writeJSON(w, http.StatusCreated, out)
	}
}

// desktopEnvRegisterAccount is the account one client-initiated
// registration belongs to. It is the caller's own account: a caller that
// names another account has to prove it may name that account, which the
// verification code flow does.
func desktopEnvRegisterAccount(ctx context.Context, identity desktopEnvAccounts, principal *auth.MachinePrincipal, typed string) (string, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" || typed == principal.UserID {
		return principal.UserID, nil
	}
	if identity == nil || identity.UsersRepo() == nil {
		return "", errors.New("account lookup is unavailable")
	}
	resolved, err := resolveDesktopEnvClaimAccount(ctx, identity, principal.TenantID, typed)
	if err != nil {
		return "", err
	}
	if resolved.UserID != principal.UserID {
		return "", errors.New("this account is not yours; a computer for another account needs a verification code")
	}
	return resolved.UserID, nil
}

// desktopEnvRegisterWriteFailure passes the answer of the edge enroll
// path to the client. A recording that failed asks for a new enrollment
// code, which is not what the client does: the client registers itself and
// the hub issues the code.
func desktopEnvRegisterWriteFailure(w http.ResponseWriter, capture *desktopEnvRegisterCapture) {
	body := capture.body.Bytes()
	var failure struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &failure) == nil && failure.Code == "EDGE_ENROLL" &&
		strings.Contains(failure.Message, "issue a new code") {
		failure.Message = "the hub could not record this computer; try again"
		body, _ = json.Marshal(map[string]any{
			"ok":      false,
			"code":    failure.Code,
			"message": failure.Message,
			"error": map[string]any{
				"message": failure.Message,
				"type":    "invalid_request_error",
				"code":    failure.Code,
			},
		})
	}
	for key, values := range capture.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(capture.status)
	_, _ = w.Write(body)
}

// desktopEnvRegisterCapture keeps the answer of the edge enroll path so the
// account can be added to it before it reaches the client.
type desktopEnvRegisterCapture struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *desktopEnvRegisterCapture) Header() http.Header {
	return c.header
}

func (c *desktopEnvRegisterCapture) Write(p []byte) (int, error) {
	return c.body.Write(p)
}

func (c *desktopEnvRegisterCapture) WriteHeader(status int) {
	c.status = status
}
