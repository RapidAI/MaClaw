package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/RapidAI/CodeClaw/desktopd"
)

var (
	serviceVersion = "dev"
	serviceCommit  = ""
	serviceBuiltAt = ""
)

func main() {
	desktopd.SetBuildInfo(serviceVersion, serviceCommit, serviceBuiltAt)
	info := desktopd.BuildInfo()
	log.Printf("[desktopd] version=%s commit=%s built_at=%s protocol=%d", info.Version, info.Commit, info.BuiltAt, info.ProtocolVersion)
	// Open the rotating log before anything else so a bad env value is recorded
	// in the file as well as on stderr. systemd 237 cannot do this for us.
	if err := desktopd.ConfigureProcessLog(); err != nil {
		log.Fatalf("[desktopd] log file: %v", err)
	}
	if len(os.Args) > 1 {
		switch strings.TrimSpace(os.Args[1]) {
		case "-isolation-boot", "--isolation-boot":
			if err := desktopd.RunIsolationBootCommand(context.Background(), os.Stdout); err != nil {
				log.Fatalf("[desktopd] %v", err)
			}
			return
		case "-isolation-preflight", "--isolation-preflight":
			if err := desktopd.RunIsolationPreflightCommand(context.Background(), os.Stdout); err != nil {
				log.Printf("[desktopd] %v", err)
				os.Exit(1)
			}
			return
		}
	}
	addr := strings.TrimSpace(os.Getenv("DESKTOPD_ADDR"))
	if addr == "" {
		// Loopback by default: the admin panel and /v1 API must not be
		// exposed on every interface unless the operator asks for it with
		// an explicit DESKTOPD_ADDR such as :18081 or 0.0.0.0:18081.
		addr = "127.0.0.1:18081"
	}
	token := strings.TrimSpace(os.Getenv("DESKTOPD_TOKEN"))
	if token == "" {
		log.Fatal("DESKTOPD_TOKEN is unset. Write DESKTOPD_TOKEN=<token> in the deploy directory .env, then systemctl restart maclaw-desktopd.")
	}
	svc := &desktopd.Service{
		AdvertiseHost:            strings.TrimSpace(os.Getenv("DESKTOPD_ADVERTISE_HOST")),
		ComputerDir:              desktopd.ComputerDirFromEnv(os.Getenv("DESKTOPD_COMPUTER_DIR")),
		IsolationManageHostFiles: true,
		MacOSRoot:                strings.TrimSpace(os.Getenv("DESKTOPD_MACOS_ROOT")),
	}
	// DESKTOPD_FRAME_GAP_MS: the rest between two captures of a screen
	// that is changing. Empty is the fastest cadence; a positive value
	// keeps a rest, which trades the frame rate for the device's CPU.
	svc.RedroidFrameGap = desktopd.RedroidFrameGapFromEnv(os.Getenv("DESKTOPD_FRAME_GAP_MS"))
	if svc.RedroidFrameGap > 0 {
		log.Printf("[desktopd] redroid frame gap %s between captures of a changing screen", svc.RedroidFrameGap)
	}
	// Installed from the desktop bot settings: this machine is an intranet
	// desktop. A leftover advertise host must not make it look public.
	if desktopd.IntranetEnv(os.Getenv("DESKTOPD_INTRANET")) {
		svc.Intranet = true
		svc.AdvertiseHost = ""
		log.Printf("[desktopd] intranet desktop: advertise host and public URL are ignored")
	}
	publishBind, err := desktopd.ParsePublishBind(os.Getenv("DESKTOPD_PUBLISH_BIND"))
	if err != nil {
		log.Fatalf("[desktopd] %v", err)
	}
	svc.PublishBind = publishBind
	if raw := strings.TrimSpace(os.Getenv("DESKTOPD_PUBLIC_URL")); raw != "" && !svc.Intranet {
		canonical, err := desktopd.ParsePublicURL(raw)
		if err != nil {
			log.Fatalf("[desktopd] %v", err)
		}
		svc.PublicURL = canonical
	} else if raw != "" {
		log.Printf("[desktopd] intranet desktop ignores DESKTOPD_PUBLIC_URL")
	}
	// DESKTOPD_IMAGE_SOURCE: where a missing maclaw-gui:2 comes from. Empty
	// also inventories maclaw-redroid:12 from its public source. A deploy
	// that pinned DESKTOPD_REDROID_IMAGE_SOURCE writes that pin into this
	// same list. "off" disables pulls (the image is built on the host by
	// remote_deploy.sh). A present local image is never pulled over.
	sources, err := desktopd.ParseImageSources(os.Getenv("DESKTOPD_IMAGE_SOURCE"))
	if err != nil {
		log.Fatalf("DESKTOPD_IMAGE_SOURCE is invalid: %v", err)
	}
	svc.ImageSources = sources
	if raw := strings.TrimSpace(os.Getenv("DESKTOPD_IMAGE_PULL_TIMEOUT")); raw != "" {
		timeout, err := time.ParseDuration(raw)
		if err != nil || timeout <= 0 {
			log.Fatalf("DESKTOPD_IMAGE_PULL_TIMEOUT=%q is not a duration. Set it to 10m in .env and restart desktopd.", raw)
		}
		svc.ImagePullTimeout = timeout
	}
	// The admin panel keeps its account and extra API keys here. Defaults to
	// ./data, which resolves to the deploy directory under the systemd unit.
	// DESKTOPD_STATE_DIR=off disables the panel entirely.
	stateDir := strings.TrimSpace(os.Getenv("DESKTOPD_STATE_DIR"))
	adminDisabled := strings.EqualFold(stateDir, "off")
	if stateDir == "" {
		stateDir = "data"
	}
	if !adminDisabled {
		svc.FDroidCacheDir = stateDir
		svc.ADBKeyboardCacheDir = stateDir
		if err := os.MkdirAll(stateDir, 0o700); err == nil {
			mrdpDB := filepath.Join(stateDir, "mrdp.db")
			if store, err := desktopd.OpenMRDPStore(mrdpDB); err != nil {
				log.Printf("[desktopd] mrdp sqlite unavailable (%s): %v", mrdpDB, err)
			} else {
				defer store.Close()
				svc.MRDPLeases = desktopd.NewMRDPLeaseCoordinator(store)
				log.Printf("[desktopd] mrdp lease store initialized at %s", mrdpDB)
			}
		}
	}
	if rawPort := strings.TrimSpace(os.Getenv("DESKTOPD_MRDP_WEBRTC_PORT")); rawPort != "" {
		port, err := strconv.Atoi(rawPort)
		if err != nil || port <= 0 || port > 65535 {
			log.Fatalf("DESKTOPD_MRDP_WEBRTC_PORT=%q is invalid (expected 1..65535)", rawPort)
		}
		gw, err := desktopd.NewMRDPWebRTCGateway(os.Getenv("DESKTOPD_MRDP_WEBRTC_IP"), port)
		if err != nil {
			log.Fatalf("[desktopd] mrdp webrtc gateway: %v", err)
		}
		defer gw.Close()
		svc.MRDPWebRTC = gw
		log.Printf("[desktopd] mrdp webrtc single-port gateway listening on udp/%d", gw.Port())
	}
	// Restart always would undo an explicit docker stop. Refuse it at start.
	if err := desktopd.RejectRestartAlways(desktopd.RestartPolicy()); err != nil {
		log.Fatalf("[desktopd] %v", err)
	}
	// DESKTOPD_SLEEP is stage 2. Empty or off keeps containers running.
	// On: after about five minutes, flush, sync the four volumes, docker stop.
	// It replaces DESKTOPD_MAX_IDLE for that process so a failed sync is not
	// followed by the historical stop.
	stage2, err := desktopd.ParseStage2Sleep(os.Getenv("DESKTOPD_SLEEP"))
	if err != nil {
		log.Fatalf("[desktopd] %v", err)
	}
	svc.Stage2Sleep = stage2
	svc.ToolWorkspace = !strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_TOOL_WORKSPACE")), "off")
	svc.EnforceWakeReason = true
	svc.UserIsolation = desktopd.IsolationEnabled(os.Getenv("DESKTOPD_USER_ISOLATION"))
	svc.RedroidUsernsHost = desktopd.IsolationEnabled(os.Getenv("DESKTOPD_REDROID_USERNS_HOST"))
	workspaceIdle, err := desktopd.ParseWorkspaceMaxIdle(os.Getenv("DESKTOPD_WORKSPACE_MAX_IDLE"))
	if err != nil {
		log.Fatalf("[desktopd] %v", err)
	}
	svc.WorkspaceMaxIdle = workspaceIdle
	// Usage stamps (电脑使用时长) that survived a process or host crash span
	// unknown downtime. Drop them before the first read can charge through it.
	svc.ClearRunningUsageStamps()
	if svc.Stage2Sleep {
		if strings.TrimSpace(os.Getenv("DESKTOPD_MAX_IDLE")) != "" {
			log.Printf("[desktopd] DESKTOPD_SLEEP is on; DESKTOPD_MAX_IDLE is not used")
		}
		interval := desktopd.ReaperInterval(desktopd.Stage2Idle)
		svc.StartReaper(context.Background(), interval, desktopd.Stage2Idle)
		log.Printf("[desktopd] stage2 sleep enabled idle=%s workspace_idle=%s interval=%s restart=%s", desktopd.Stage2Idle, workspaceIdle, interval, desktopd.RestartPolicy())
	} else if raw := strings.TrimSpace(os.Getenv("DESKTOPD_MAX_IDLE")); raw != "" {
		// DESKTOPD_MAX_IDLE stops desktops idle longer than this, catching
		// containers Hub can no longer name (moved assignments, crashed callers).
		// Empty keeps the historical behaviour of never reaping. Prefer 20m
		// (DesktopIdleDefault) for "sleep after use"; 24h is not that UX.
		maxIdle, err := desktopd.ParseMaxIdle(raw)
		if err != nil {
			log.Fatalf("[desktopd] %v", err)
		}
		if maxIdle > 0 {
			interval := desktopd.ReaperInterval(maxIdle)
			svc.StartReaper(context.Background(), interval, maxIdle)
			log.Printf("[desktopd] idle reaper enabled max_idle=%s workspace_idle=%s interval=%s", maxIdle, workspaceIdle, interval)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The forward-proxy key resolves from the panel's file when a state
	// directory exists (DESKTOPD_PROXY_TOKEN / DESKTOPD_TOKEN are the
	// bootstrap fallback); the panel can replace it without a restart.
	proxyFallback := strings.TrimSpace(os.Getenv("DESKTOPD_PROXY_TOKEN"))
	if proxyFallback == "" {
		proxyFallback = token
	}
	keyStateDir := stateDir
	if adminDisabled {
		keyStateDir = ""
	}
	proxyKeys := desktopd.NewProxyKeySource(keyStateDir, proxyFallback)
	// DESKTOPD_DESKTOP_PROXY_URL points desktop containers at the forward
	// proxy so the browser inside egresses through it. The URL's host must be
	// a private IP (the docker bridge gateway, e.g. http://172.17.0.1:18083);
	// its unauthenticated listener is only bound there. When
	// DESKTOPD_UPSTREAM_PROXY is also set, the listener chains to that
	// (overseas) proxy instead of dialing targets directly. The panel's
	// egress config (egress_proxy.json) can repoint the chain and the
	// desktop env live; the env values are the bootstrap fallback.
	desktopCanonical := ""
	desktopBind := ""
	if raw := strings.TrimSpace(os.Getenv("DESKTOPD_DESKTOP_PROXY_URL")); raw != "" {
		bind, canonical, err := desktopd.DesktopProxyBind(raw)
		if err != nil {
			// A broken configuration must be fixed before desktops depend on
			// this proxy; fail loudly like the other required env values.
			log.Fatalf("DESKTOPD_DESKTOP_PROXY_URL is invalid: %v", err)
		}
		desktopBind = bind
		desktopCanonical = canonical
	}
	egress := desktopd.NewEgressSource(keyStateDir, desktopd.EgressConfig{
		Upstream:        strings.TrimSpace(os.Getenv("DESKTOPD_UPSTREAM_PROXY")),
		DesktopProxyURL: desktopCanonical,
	})
	svc.Egress = egress
	directSuffixes, err := desktopd.ParseDirectSuffixes(os.Getenv("DESKTOPD_PROXY_DIRECT"))
	if err != nil {
		log.Fatalf("[desktopd] %v", err)
	}
	if len(directSuffixes) > 0 {
		log.Printf("[desktopd] proxy direct suffixes: %s", strings.Join(directSuffixes, ","))
	}
	desktopd.StartProxyErrorSummary(ctx)
	if svc.UserIsolation {
		// Flag on: one proxy, the legacy bind plus both bridge gateways.
		// A required listen failure stops the process. An unset proxy URL
		// builds the bridges and the firewall and binds nothing.
		if desktopBind != "" {
			svc.ProxyModes = desktopd.NewProxyModeStore(keyStateDir, svc.DesktopContainerIPs)
		}
		if err := svc.EnableUserIsolation(ctx, desktopd.IsolationProxyStart{
			LegacyBind:     desktopBind,
			CanonicalURL:   desktopCanonical,
			Token:          token,
			Upstreams:      egress,
			DirectSuffixes: directSuffixes,
			ProxyURLSet:    desktopBind != "",
		}); err != nil {
			log.Fatalf("[desktopd] user isolation: %v", err)
		}
	} else if desktopBind != "" {
		// Per-user egress modes (proxy/direct/smart) live next to the other
		// panel state; the bridge listener maps source IPs to desktops.
		svc.ProxyModes = desktopd.NewProxyModeStore(keyStateDir, svc.DesktopContainerIPs)
		desktopProxy := desktopd.NewForwardProxy(desktopd.ProxyConfig{
			Addr:           desktopBind,
			Token:          token,
			Anonymous:      true,
			Upstreams:      egress,
			DirectSuffixes: directSuffixes,
			Modes:          svc.ProxyModes,
		})
		// A taken port is environmental, not a configuration error: keep the
		// desktop API up and let desktops egress directly, with the failure
		// loud in the log. New desktops simply go unproxied.
		if err := desktopProxy.Start(ctx); err != nil {
			log.Printf("[desktopd] desktop egress proxy disabled: %v", err)
		} else {
			svc.NoteLegacyListener(true)
			svc.SetEgressProxy(desktopProxy)
		}
		svc.SweepIsolationRollback(ctx)
	} else {
		svc.SweepIsolationRollback(ctx)
	}
	// DESKTOPD_PROXY=1 runs the outbound forward proxy on its own port so
	// other MaClaw hosts (typically in mainland China) can egress through
	// this one: their dockerd points at http(s)://docker:<key>@<here>:18082.
	// The key defaults to DESKTOPD_TOKEN; DESKTOPD_PROXY_TOKEN overrides.
	if strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_PROXY")), "1") {
		proxyAddr := strings.TrimSpace(os.Getenv("DESKTOPD_PROXY_ADDR"))
		if proxyAddr == "" {
			proxyAddr = desktopd.DefaultForwardProxyAddr
		}
		proxy := desktopd.NewForwardProxy(desktopd.ProxyConfig{
			Addr:           proxyAddr,
			Token:          proxyFallback,
			Keys:           proxyKeys,
			Upstreams:      egress,
			DirectSuffixes: directSuffixes,
			TLSCert:        strings.TrimSpace(os.Getenv("DESKTOPD_PROXY_TLS_CERT")),
			TLSKey:         strings.TrimSpace(os.Getenv("DESKTOPD_PROXY_TLS_KEY")),
		})
		// A taken port or missing token must not take the desktop API down:
		// log loudly and keep serving.
		if err := proxy.Start(ctx); err != nil {
			log.Printf("[desktopd-proxy] forward proxy disabled: %v", err)
		}
	}
	panelDir := stateDir
	if adminDisabled {
		panelDir = ""
	}
	// The Hub link lets a desktopd with no public address serve Hub through a
	// tunnel it dials itself. It stays idle until the GUI posts an enrollment
	// code, or DESKTOPD_HUB_URL and DESKTOPD_HUB_ENROLL_CODE are both set.
	// DESKTOPD_HUB_LINK=off removes the routes.
	if !adminDisabled && !strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_HUB_LINK")), "off") {
		svc.HubLink = &desktopd.HubLink{
			StatePath: filepath.Join(stateDir, "hub_link.json"),
			Self:      desktopd.SelfAddr(addr),
			Key:       token,
		}
		if err := svc.HubLink.Start(ctx); err != nil {
			log.Printf("[desktopd] hub link state unreadable: %v", err)
		}
	}
	handler := desktopd.Handler(svc, token, panelDir, proxyKeys, egress)
	if svc.HubLink != nil {
		svc.HubLink.EnrollFromEnv(ctx)
		go svc.HubLink.SyncDesktopSize(context.Background())
		// The Hub shows what this machine can do, so it is told now
		// and every few minutes after that.
		go svc.ReportCapabilitiesLoop(ctx)
	}
	if svc.Intranet {
		if svc.HubLink != nil {
			log.Printf("[desktopd] intranet desktop: session URLs use the hub link after enrollment")
		} else {
			log.Printf("[desktopd] intranet desktop: session URLs use http://%s", desktopd.SelfAddr(addr))
		}
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	displayAddr := addr
	if strings.HasPrefix(displayAddr, ":") {
		displayAddr = "127.0.0.1" + displayAddr
	}
	if len(sources) == 0 {
		log.Printf("[desktopd] image source pulls disabled (DESKTOPD_IMAGE_SOURCE=off)")
	} else {
		// Background only: /v1/health and the admin panel answer while it runs.
		go svc.PrefetchImages(ctx)
	}
	// PocketNT checks stay off the create path. A create waits at most five
	// seconds and otherwise keeps the local current tree.
	svc.StartPocketNTUpdater(ctx, desktopd.PocketNTCheckInterval)
	if strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_BOOT_WATCH")), "off") {
		log.Printf("[desktopd] boot watch disabled (DESKTOPD_BOOT_WATCH=off)")
	} else {
		// A desktop container that (re)started gets its screens back.
		svc.StartBootWatcher(ctx, 20*time.Second)
	}
	log.Printf("[desktopd] browser and screen ports bind %s", svc.PublishBind)
	log.Printf("desktopd listening on %s", addr)
	if adminDisabled {
		log.Printf("[desktopd] admin panel disabled (DESKTOPD_STATE_DIR=off)")
	} else {
		log.Printf("[desktopd] admin panel at http://%s/admin (state dir: %s)", displayAddr, stateDir)
	}
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		if addrInUse(err) {
			log.Fatalf("Address %s is already in use. Run systemctl stop maclaw-desktopd, or set DESKTOPD_ADDR in .env, then start again.", addr)
		}
		log.Fatal(err)
	}
}

func addrInUse(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "address already in use") || strings.Contains(text, "only one usage of each socket address")
}
