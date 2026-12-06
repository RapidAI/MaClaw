// Command botnode keeps one intranet Bot node connected to Hub.
// It enrolls once, then accepts Hub-opened streams and forwards them only
// to the local desktopd and MaClawSrv addresses.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

type nodeConfig struct {
	HubURL      string
	EnrollCode  string
	StatePath   string
	Desktopd    string
	Srv         string
	DesktopdKey string
	// DesktopdEnv is the env file the linked desktopd actually runs with
	// (BOTNODE_DESKTOPD_ENV). Its DESKTOPD_TOKEN line is re-read before
	// every link attempt, so a redeploy that regenerated the token heals
	// without a new enrollment.
	DesktopdEnv string
	SrvAdmin    string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := configFromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(2)
	}
	if err := run(ctx, cfg, http.DefaultClient); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}

func configFromEnv() (nodeConfig, error) {
	cfg := nodeConfig{
		HubURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("BOTNODE_HUB_URL")), "/"),
		EnrollCode:  strings.TrimSpace(os.Getenv("BOTNODE_ENROLL_CODE")),
		StatePath:   strings.TrimSpace(os.Getenv("BOTNODE_STATE")),
		Desktopd:    strings.TrimSpace(os.Getenv("BOTNODE_DESKTOPD_ADDR")),
		Srv:         strings.TrimSpace(os.Getenv("BOTNODE_SRV_ADDR")),
		DesktopdKey: strings.TrimSpace(os.Getenv("BOTNODE_DESKTOPD_KEY")),
		DesktopdEnv: strings.TrimSpace(os.Getenv("BOTNODE_DESKTOPD_ENV")),
		SrvAdmin:    strings.TrimSpace(os.Getenv("BOTNODE_SRV_ADMIN")),
	}
	if cfg.StatePath == "" {
		cfg.StatePath = "/var/lib/maclaw/botnode.json"
	}
	if cfg.Desktopd == "" {
		cfg.Desktopd = "127.0.0.1:18081"
	}
	if cfg.Srv == "" {
		cfg.Srv = "127.0.0.1:18080"
	}
	if cfg.Desktopd == "off" || cfg.Desktopd == "-" {
		cfg.Desktopd = ""
	}
	if cfg.Srv == "off" || cfg.Srv == "-" {
		cfg.Srv = ""
	}
	if cfg.DesktopdKey == "" {
		cfg.DesktopdKey = strings.TrimSpace(os.Getenv("DESKTOPD_TOKEN"))
	}
	if cfg.SrvAdmin == "" {
		cfg.SrvAdmin = strings.TrimSpace(os.Getenv("MACLAW_ADMIN_SECRET"))
	}
	if cfg.HubURL == "" {
		return nodeConfig{}, errors.New("BOTNODE_HUB_URL is required")
	}
	if cfg.Desktopd == "" && cfg.Srv == "" {
		return nodeConfig{}, errors.New("set BOTNODE_DESKTOPD_ADDR or BOTNODE_SRV_ADDR")
	}
	if cfg.Desktopd != "" && cfg.liveDesktopdKey() == "" {
		return nodeConfig{}, errors.New("BOTNODE_DESKTOPD_KEY is required")
	}
	return cfg, nil
}

func run(ctx context.Context, cfg nodeConfig, client *http.Client) error {
	st, err := edgelink.LoadCredentials(cfg.StatePath)
	if err != nil {
		return err
	}
	hub, err := edgelink.NormalizeHubURL(cfg.HubURL)
	if err != nil {
		return errors.New("BOTNODE_HUB_URL must be an http:// or https:// address")
	}
	if st.NodeID == "" {
		if cfg.EnrollCode == "" {
			return errors.New("BOTNODE_ENROLL_CODE is required")
		}
		st, err = enroll(ctx, client, cfg)
		if err != nil {
			return err
		}
		if err := edgelink.SaveCredentials(cfg.StatePath, st); err != nil {
			return err
		}
	} else if err := savedHubAgrees(st.HubURL, hub); err != nil {
		return err
	}
	if st.HubURL == "" {
		st.HubURL = hub
	}
	return edgelink.RunLink(ctx, st, cfg.liveDesktopdKey, routes(cfg), func(up bool, err error) {
		if !up {
			fmt.Fprintln(os.Stderr, "bot node link closed; reconnecting")
		}
	})
}

// savedHubAgrees lets a restarted botnode keep its node when the configured
// Hub and the saved hub_url differ only by the default port or hostname
// case. A different host, scheme, non-default port, or path still refuses
// to reuse the saved secret.
func savedHubAgrees(saved, configured string) error {
	if strings.TrimSpace(saved) == "" {
		return nil
	}
	if !edgelink.SameHubURL(saved, configured) {
		return errors.New("BOTNODE_HUB_URL does not match the saved node")
	}
	return nil
}

// liveDesktopdKey is the key the linked desktopd accepts right now. The
// desktopd's own env file outranks the install-time BOTNODE_DESKTOPD_KEY
// copy: a redeploy that regenerates DESKTOPD_TOKEN would otherwise leave
// this process reporting the retired key forever.
func (cfg nodeConfig) liveDesktopdKey() string {
	if key := desktopdEnvToken(cfg.DesktopdEnv); key != "" {
		return key
	}
	return cfg.DesktopdKey
}

// desktopdEnvToken reads the token desktopd will accept. systemd
// EnvironmentFile applies assignments in order, so a later DESKTOPD_TOKEN
// replaces an earlier one. Returning the first line would enroll Hub with
// the retired key while the health check, which reads the last line, still
// passes.
func desktopdEnvToken(path string) string {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return ""
	}
	token := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		v, ok := strings.CutPrefix(line, "DESKTOPD_TOKEN=")
		if !ok {
			continue
		}
		token = strings.TrimSpace(strings.Trim(v, `"'`))
	}
	return token
}

func routes(cfg nodeConfig) map[string]string {
	out := map[string]string{}
	if cfg.Desktopd != "" {
		out[edgelink.TargetDesktopd] = cfg.Desktopd
	}
	if cfg.Srv != "" {
		out[edgelink.TargetSrv] = cfg.Srv
	}
	return out
}

func enroll(ctx context.Context, client *http.Client, cfg nodeConfig) (edgelink.Credentials, error) {
	return edgelink.Enroll(ctx, client, cfg.HubURL, edgelink.EnrollRequest{
		Code:        cfg.EnrollCode,
		DesktopdKey: cfg.liveDesktopdKey(),
		SrvAdmin:    cfg.SrvAdmin,
		Version:     "botnode",
		HasDesktopd: cfg.Desktopd != "",
		HasSrv:      cfg.Srv != "",
	})
}
