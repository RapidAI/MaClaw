package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// desktop_keepalive_config.go — operator-configurable handoff keepalive TTL.
//
// The handoff keepalive (desktop_handoff_keepalive.go) keeps the cloud
// desktop awake while the person was asked to take over and has not acted
// yet. How long that wait may hold the container is a resource-policy
// decision of the operator, so it is a setting in the MBot management page
// instead of a constant: hub writes it here through the admin API, this
// process keeps it in data/desktop_keepalive.json. minutes=0 disables the
// keepalive entirely; an absent entry falls back to the default, and an
// absent default is the compiled-in two hours.

const (
	desktopKeepaliveDefaultMinutes = 120
	desktopKeepaliveMinMinutes     = 10
	desktopKeepaliveMaxMinutes     = 7 * 24 * 60
)

type desktopKeepaliveConfig struct {
	DefaultMinutes *int           `json:"default_minutes,omitempty"`
	Tenants        map[string]int `json:"tenants,omitempty"`
}

var (
	desktopKeepaliveMu     sync.Mutex
	desktopKeepaliveCached *desktopKeepaliveConfig
	desktopKeepaliveLoaded bool
	// desktopKeepaliveFile is a var so tests point it at a temp dir.
	desktopKeepaliveFile = func() string {
		return filepath.Join(defaultDataRoot(), "desktop_keepalive.json")
	}
)

func loadDesktopKeepaliveConfig() desktopKeepaliveConfig {
	desktopKeepaliveMu.Lock()
	defer desktopKeepaliveMu.Unlock()
	if desktopKeepaliveLoaded && desktopKeepaliveCached != nil {
		return *desktopKeepaliveCached
	}
	cfg := desktopKeepaliveConfig{}
	if raw, err := os.ReadFile(desktopKeepaliveFile()); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	desktopKeepaliveCached = &cfg
	desktopKeepaliveLoaded = true
	return cfg
}

func storeDesktopKeepaliveConfig(cfg desktopKeepaliveConfig) error {
	desktopKeepaliveMu.Lock()
	defer desktopKeepaliveMu.Unlock()
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := desktopKeepaliveFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	copy := cfg
	desktopKeepaliveCached = &copy
	desktopKeepaliveLoaded = true
	return nil
}

// desktopKeepaliveTTLFor resolves the effective TTL: the tenant's own entry
// first, then the stored default, then the compiled-in two hours. Zero means
// the keepalive is disabled for that tenant.
func desktopKeepaliveTTLFor(tenantID string) time.Duration {
	cfg := loadDesktopKeepaliveConfig()
	minutes := desktopKeepaliveDefaultMinutes
	if cfg.DefaultMinutes != nil {
		minutes = *cfg.DefaultMinutes
	}
	if tenantID != "" && cfg.Tenants != nil {
		if value, ok := cfg.Tenants[tenantID]; ok {
			minutes = value
		}
	}
	if minutes <= 0 {
		return 0
	}
	return time.Duration(minutes) * time.Minute
}

func desktopKeepaliveMinutesValid(minutes int) bool {
	return minutes == 0 || (minutes >= desktopKeepaliveMinMinutes && minutes <= desktopKeepaliveMaxMinutes)
}

// handleAdminDesktopKeepalive serves GET/PUT /api/v1/admin/desktop/keepalive.
// GET reports the effective configuration; PUT updates the default or one
// tenant. The write is what the hub MBot settings page proxies.
func (s *HTTPServer) handleAdminDesktopKeepalive(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg := loadDesktopKeepaliveConfig()
		fallback := desktopKeepaliveDefaultMinutes
		if cfg.DefaultMinutes != nil {
			fallback = *cfg.DefaultMinutes
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"default_minutes": fallback,
			"tenants":         cfg.Tenants,
			"min_minutes":     desktopKeepaliveMinMinutes,
			"max_minutes":     desktopKeepaliveMaxMinutes,
			"disabled_with":   0,
		})
	case http.MethodPut:
		// Writing the keepalive changes how long a desktop session is held
		// open for a tenant, so it needs the owner role. The Hub proxies this
		// route with the root admin secret and stays unaffected.
		if !s.requireAdminOwner(w, r) {
			return
		}
		var body struct {
			Minutes int    `json:"minutes"`
			Tenant  string `json:"tenant"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		if !desktopKeepaliveMinutesValid(body.Minutes) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "minutes must be 0 (disabled) or " + strconv.Itoa(desktopKeepaliveMinMinutes) + ".." + strconv.Itoa(desktopKeepaliveMaxMinutes)})
			return
		}
		cfg := loadDesktopKeepaliveConfig()
		if tenant := strings.TrimSpace(body.Tenant); tenant != "" {
			if cfg.Tenants == nil {
				cfg.Tenants = map[string]int{}
			}
			cfg.Tenants[tenant] = body.Minutes
		} else {
			value := body.Minutes
			cfg.DefaultMinutes = &value
		}
		if err := storeDesktopKeepaliveConfig(cfg); err != nil {
			log.Printf("[keepalive-config] persist failed: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not persist the setting"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "minutes": body.Minutes, "tenant": strings.TrimSpace(body.Tenant)})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

var errKeepaliveDisabled = errors.New("desktop handoff keepalive disabled")
