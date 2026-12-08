package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The Hub identity of this MaClawSrv: the Hub it belongs to and the desktop
// API token that Hub issued. A srv registered as an edge node learns both
// from the Hub at registration time; without them the desktop tools report
// "the connection is not configured" even though the network is fine.
//
// Both values live in the service's environment file. The running process
// picks them up on the next call: desktopHubClientFromEnv reads the
// environment on every use, so nothing is cached at startup. A write
// therefore takes effect at once and no restart is needed for the pairing
// to work. A restart is still offered for the operator who wants the
// service to reload its whole environment file.

const (
	// serviceEnvFileEnv names the environment file this srv was started
	// from. The deployment writes it so the service can find its own file.
	// The Hub address and the desktop token are read from desktop_remote.go,
	// which owns desktopHubURLEnv and desktopHubTokenEnv.
	serviceEnvFileEnv = "MACLAW_ENV_FILE"
	// serviceSystemdUnitEnv names the systemd unit this srv runs as.
	// Empty means the standard candidates are probed.
	serviceSystemdUnitEnv = "MACLAW_SYSTEMD_UNIT"
)

// serviceEnvFileFallbacks are the environment files a srv was deployed to
// when the deployment did not record MACLAW_ENV_FILE. They are probed in
// order and the first one that exists wins.
var serviceEnvFileFallbacks = []string{
	"/etc/maclaw/maclawsrv.env",
	"/data/soft/maclaw_srv/.env",
}

// serviceSystemdUnitCandidates are the unit names a MaClawSrv was installed
// under. A restart is only offered when one of them exists on disk: an
// explicit "systemctl restart" of an installed unit starts it again even
// when the unit carries no Restart= policy, so this stays safe.
var serviceSystemdUnitCandidates = []string{
	"maclawsrv.service",
	"maclaw-srv.service",
	"maclaw_srv.service",
}

// desktopHubIdentityRequest is what the Hub sends when it tells this srv
// which Hub it belongs to. An empty desktop_api_token keeps the stored one:
// a blank token would break a working pairing.
type desktopHubIdentityRequest struct {
	HubURL          string `json:"hub_url"`
	DesktopAPIToken string `json:"desktop_api_token"`
	Restart         bool   `json:"restart,omitempty"`
}

// desktopHubIdentityView reports the identity this srv is running with. The
// token is never echoed; only whether one is present.
type desktopHubIdentityView struct {
	HubURL             string `json:"hub_url"`
	DesktopAPITokenSet bool   `json:"desktop_api_token_set"`
	EnvFile            string `json:"env_file,omitempty"`
	Applied            bool   `json:"applied"`
	RestartScheduled   bool   `json:"restart_scheduled"`
	UpdatedAt          string `json:"updated_at,omitempty"`
}

// desktopHubIdentityEnvFile is the file the running process was configured
// from. The Hub has to name it: a srv cannot guess which file its systemd
// unit reads, so the deployment records it in MACLAW_ENV_FILE. The standard
// locations are probed as a fallback for a srv installed before that
// variable existed.
func desktopHubIdentityEnvFile() string {
	if path := strings.TrimSpace(os.Getenv(serviceEnvFileEnv)); path != "" {
		return path
	}
	for _, path := range serviceEnvFileFallbacks {
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// currentDesktopHubIdentity reports the identity in the running environment.
func currentDesktopHubIdentity() desktopHubIdentityView {
	hubURL := strings.TrimRight(strings.TrimSpace(os.Getenv(desktopHubURLEnv)), "/")
	tokenSet := strings.TrimSpace(os.Getenv(desktopHubTokenEnv)) != ""
	view := desktopHubIdentityView{
		HubURL:             hubURL,
		DesktopAPITokenSet: tokenSet,
		EnvFile:            desktopHubIdentityEnvFile(),
		// The pairing is in effect when the running process has a Hub
		// address to call AND the token to call it with. A half-set
		// pairing is exactly the state that leaves the desktop tools
		// reporting an unconfigured connection, so it is not "applied".
		Applied: hubURL != "" && tokenSet,
	}
	if path := view.EnvFile; path != "" {
		if updated, ok := desktopHubIdentityUpdatedAt(path); ok {
			view.UpdatedAt = updated
		}
	}
	return view
}

// desktopHubIdentityUpdatedAt reads the modification time of the environment
// file so the admin can see when the identity was last written.
func desktopHubIdentityUpdatedAt(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	return info.ModTime().UTC().Format(time.RFC3339), true
}

// desktopHubIdentitySafeValue reports whether a value survives a round trip
// through a systemd EnvironmentFile. systemd re-reads that file with
// shell-like rules, so a value with a quote, a dollar sign, a hash or a
// backslash would not come back the way it was written. The Hub issues a
// hexadecimal token and an ordinary URL, so this accepts them all.
func desktopHubIdentitySafeValue(value string) bool {
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-_.:/@+,=~", r):
		default:
			return false
		}
	}
	return true
}

// validateDesktopHubIdentity checks the two values before they are written.
func validateDesktopHubIdentity(in desktopHubIdentityRequest) (string, string, error) {
	hubURL := strings.TrimRight(strings.TrimSpace(in.HubURL), "/")
	if hubURL == "" {
		return "", "", fmt.Errorf("hub_url is required")
	}
	if !strings.HasPrefix(hubURL, "http://") && !strings.HasPrefix(hubURL, "https://") {
		return "", "", fmt.Errorf("hub_url must be an http or https URL")
	}
	if !desktopHubIdentitySafeValue(hubURL) {
		return "", "", fmt.Errorf("hub_url has characters the service environment file cannot carry")
	}
	token := strings.TrimSpace(in.DesktopAPIToken)
	if token != "" {
		if len(token) > 4096 {
			return "", "", fmt.Errorf("desktop_api_token is too long")
		}
		if !desktopHubIdentitySafeValue(token) {
			return "", "", fmt.Errorf("desktop_api_token has characters the service environment file cannot carry")
		}
	}
	return hubURL, token, nil
}

// desktopHubIdentityStoredToken reads the token the environment file holds.
// It is what an empty request keeps.
func desktopHubIdentityStoredToken(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	prefix := desktopHubTokenEnv + "="
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, prefix))
		return strings.Trim(value, "\"")
	}
	return ""
}

// writeDesktopHubIdentity rewrites the two lines in the environment file.
// The file keeps its other lines: the secrets the deployment generated stay
// where they are.
//
// An empty token means "keep the stored one". The token line is then left
// exactly as it is, and no empty token line is ever written: a blank
// MACLAW_DESKTOP_API_TOKEN is exactly the state that leaves the desktop
// tools reporting an unconfigured connection.
func writeDesktopHubIdentity(path, hubURL, token string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read environment file: %w", err)
	}
	lines := strings.Split(string(raw), "\n")
	seenURL := false
	seenToken := false
	out := make([]string, 0, len(lines)+2)
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, desktopHubURLEnv+"="):
			out = append(out, desktopHubURLEnv+"="+hubURL)
			seenURL = true
		case strings.HasPrefix(line, desktopHubTokenEnv+"="):
			if token != "" {
				out = append(out, desktopHubTokenEnv+"="+token)
			} else {
				out = append(out, line)
			}
			seenToken = true
		default:
			out = append(out, line)
		}
	}
	if !seenURL {
		out = append(out, desktopHubURLEnv+"="+hubURL)
	}
	if !seenToken && token != "" {
		out = append(out, desktopHubTokenEnv+"="+token)
	}
	body := strings.Join(out, "\n")
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	// Write through a temporary file in the same directory so a crash
	// cannot leave a half-written environment behind.
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".maclaw-env-*.tmp")
	if err != nil {
		return fmt.Errorf("create environment file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		return fmt.Errorf("write environment file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close environment file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return fmt.Errorf("chmod environment file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace environment file: %w", err)
	}
	return nil
}

// desktopHubIdentitySystemdUnit is the unit this srv runs as, when one is
// installed. An empty name means there is no unit to restart.
func desktopHubIdentitySystemdUnit() string {
	if unit := strings.TrimSpace(os.Getenv(serviceSystemdUnitEnv)); unit != "" {
		return unit
	}
	dirs := []string{"/etc/systemd/system", "/lib/systemd/system", "/usr/lib/systemd/system"}
	for _, name := range serviceSystemdUnitCandidates {
		for _, dir := range dirs {
			info, err := os.Stat(filepath.Join(dir, name))
			if err == nil && !info.IsDir() {
				return name
			}
		}
	}
	return ""
}

// handleGetDesktopHubIdentity GET /api/v1/admin/service-config/hub-identity
// reports which Hub this srv is configured for. It is how an administrator
// checks the pairing without reading files on the host.
func (s *HTTPServer) handleGetDesktopHubIdentity(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, currentDesktopHubIdentity())
}

// handlePutDesktopHubIdentity PUT /api/v1/admin/service-config/hub-identity
// writes the Hub identity into the environment file. The Hub calls this when
// this srv registers with it, so the pairing is set by the registration and
// not by a human editing a file.
//
// The values also go into the running process, because the environment is
// read on every desktop call. The pairing therefore works right away; a
// restart is optional and only reloads the rest of the environment file.
func (s *HTTPServer) handlePutDesktopHubIdentity(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	var in desktopHubIdentityRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	hubURL, token, err := validateDesktopHubIdentity(in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	path := desktopHubIdentityEnvFile()
	if path == "" {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": serviceEnvFileEnv + " is not set and no known service environment file was found",
		})
		return
	}
	if token == "" {
		token = desktopHubIdentityStoredToken(path)
	}
	if err := writeDesktopHubIdentity(path, hubURL, token); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// The running process reads the environment on every call, so the new
	// pairing works without waiting for a restart.
	_ = os.Setenv(desktopHubURLEnv, hubURL)
	if token != "" {
		_ = os.Setenv(desktopHubTokenEnv, token)
	}
	_ = s.recordAdminAudit(r.Context(), "admin.service_config_hub_identity_updated", "service_config", "hub_identity", map[string]string{
		"hub_url":               hubURL,
		"desktop_api_token_set": boolText(token != ""),
		"remote_ip":             requestClientIP(r),
	})
	view := currentDesktopHubIdentity()
	view.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if in.Restart {
		view.RestartScheduled = desktopHubIdentityScheduleRestart(desktopHubIdentitySystemdUnit())
	}
	writeJSON(w, http.StatusOK, view)
}

// boolText keeps the audit record free of an empty field.
func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
