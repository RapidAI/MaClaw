package httpapi

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
)

const remoteControlStreamTicketTTL = 5 * time.Minute

var (
	streamTicketSecretOnce sync.Once
	streamTicketSecret     []byte
)

func remoteControlStreamSecret() []byte {
	streamTicketSecretOnce.Do(func() {
		if raw := strings.TrimSpace(os.Getenv("MACLAW_REMOTE_STREAM_SECRET")); raw != "" {
			streamTicketSecret = []byte(raw)
			return
		}
		buf := make([]byte, 32)
		_, _ = rand.Read(buf)
		streamTicketSecret = buf
	})
	return streamTicketSecret
}

func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	return scheme + "://" + host
}

// BuildRemoteControlStreamURL issues a short-lived (5m) MRDP/2 DataGrantTicket
// bound to the active grant's permission ("view" -> view_only=1, "operate" -> view_only=0).
func BuildRemoteControlStreamURL(secret []byte, origin string, grant remotecontrol.Grant, now time.Time) (map[string]any, error) {
	if strings.TrimSpace(grant.TargetMachineID) == "" {
		return nil, remotecontrol.ErrInvalid
	}
	viewOnly := grant.Permission != remotecontrol.PermOperate
	role := mrdp.RoleObserver
	viewFlag := "1"
	if !viewOnly {
		role = mrdp.RoleHuman
		viewFlag = "0"
	}
	exp := now.Add(remoteControlStreamTicketTTL).UnixMilli()
	ticket, err := mrdp.SignTicket(secret, mrdp.DataGrantTicket{
		TicketID:  grant.ID,
		TenantID:  grant.TenantID,
		UserID:    grant.TargetUserID,
		DisplayID: grant.TargetMachineID,
		Role:      role,
		ExpUnixMS: exp,
	})
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/desktop-handoff/%s/h264.html?proto=mrdp2&view_only=%s",
		strings.TrimRight(origin, "/"), ticket, viewFlag)
	return map[string]any{
		"grant_id":      grant.ID,
		"permission":    grant.Permission,
		"view_only":     viewOnly,
		"expires_at_ms": exp,
		"ticket":        ticket,
		"url":           url,
	}, nil
}

func (h remoteControlHandler) streamURL(w http.ResponseWriter, r *http.Request) {
	principal, machineID, ok := h.viewer(w, r)
	if !ok {
		return
	}
	grant, err := h.svc.ActiveGrantForController(r.Context(), principal.UserID, machineID, r.PathValue("id"))
	if err != nil {
		writeRemoteControlError(w, err)
		return
	}
	payload, err := BuildRemoteControlStreamURL(remoteControlStreamSecret(), requestOrigin(r), grant, time.Now().UTC())
	if err != nil {
		writeRemoteControlError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
