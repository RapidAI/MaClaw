package desktopd

// /mcp on desktopd: Streamable HTTP MCP for one screen, authenticated by that
// screen's gate token (the same token that already guards its CDP and noVNC
// tunnels). An agent that was handed a desktop session can drive exactly that
// screen with standard MCP tools: screenshot, click, type, key, scroll, bash,
// file read and write. The protocol and the tools are corelib's desktopmcp,
// the same server Hub mounts at its own /mcp; only the identity differs.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktop/desktopmcp"
)

// gateScreen is the screen one gate token opens.
type gateScreen struct {
	TenantID string
	UserID   string
	BotID    string
	Display  string
	// Token is the raw gate token. The screens are stored under its digest,
	// so the secret itself is only read back when the owner asks for it.
	Token string
	seen  time.Time
}

// gateScreens maps a gate token to its screen. OpenSession fills it; a
// desktopd restart empties it until the next session open, so a stale token
// is refused rather than guessed.
//
// The screens are keyed by the digest of the token, not by the token. A map
// lookup on the token itself leaks how the guess landed in the buckets, and
// the base compared every known token in constant time; hashing first keeps
// the lookup O(1) without putting the secret on the timing path.
type gateScreens struct {
	mu sync.Mutex
	m  map[string]gateScreen
}

// gateTokenDigest is the key one gate token is stored under.
func gateTokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (g *gateScreens) remember(token string, screen gateScreen) {
	token = strings.TrimSpace(token)
	if !desktop.ValidGateToken(token) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string]gateScreen{}
	}
	screen.Token = token
	screen.seen = time.Now()
	g.m[gateTokenDigest(token)] = screen
}

func (g *gateScreens) lookup(token string) (gateScreen, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return gateScreen{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	screen, ok := g.m[gateTokenDigest(token)]
	if !ok {
		return gateScreen{}, false
	}
	return screen, true
}

// tokenForDesktopUser is the gate token of one screen. desktopUser is the
// owner, or owner plus bot for that bot's own display. Another screen of
// the same account is a different token: the container tunnel is shared,
// and this token is what selects the display.
func (g *gateScreens) tokenForDesktopUser(tenantID, desktopUser string) (string, bool) {
	tenantID = strings.TrimSpace(tenantID)
	owner, bot := desktop.SplitDesktopUser(desktopUser)
	if owner == "" {
		return "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	var found string
	var seen time.Time
	for _, screen := range g.m {
		if screen.TenantID != tenantID || screen.UserID != owner || screen.BotID != bot {
			continue
		}
		if found == "" || screen.seen.After(seen) {
			found, seen = screen.Token, screen.seen
		}
	}
	return found, found != ""
}

func (g *gateScreens) forget(tenantID, userID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for token, screen := range g.m {
		if screen.TenantID == tenantID && screen.UserID == userID {
			delete(g.m, token)
		}
	}
}

var desktopGates gateScreens

// rememberGate records the token ensure returned for this spec's screen.
func (s *Service) rememberGate(spec Spec, token, display string) {
	desktopGates.remember(token, gateScreen{TenantID: spec.TenantID, UserID: spec.UserID, BotID: spec.BotID, Display: display})
}

const mcpIdentityPrefix = "gate:"

// mcpAuth turns a gate token into a control identity for its own screen.
// bash is allowed (the holder already drives this screen's browser over
// CDP); install is not.
func mcpAuth(r *http.Request) (desktopmcp.Identity, bool) {
	token := desktopmcp.BearerToken(r)
	screen, ok := desktopGates.lookup(token)
	if !ok {
		return desktopmcp.Identity{}, false
	}
	user := screen.UserID
	if screen.BotID != "" {
		user = desktop.BotDesktopUser(screen.UserID, screen.BotID)
	}
	return desktopmcp.Identity{
		Name:      mcpIdentityPrefix + screen.Display + "|" + screen.BotID,
		TenantID:  screen.TenantID,
		UserID:    user,
		Scope:     "control",
		AllowBash: true,
	}, true
}

// mcpScreen reads the display and bot back out of the identity name.
func mcpScreen(id desktopmcp.Identity) (display, botID string) {
	rest := strings.TrimPrefix(id.Name, mcpIdentityPrefix)
	display, botID, _ = strings.Cut(rest, "|")
	if !desktop.ValidDisplay(display) {
		display = ""
	}
	return display, botID
}

// mcpBackend forwards MCP tool calls to this desktopd's own Service.
type mcpBackend struct{ svc *Service }

func (b mcpBackend) Screenshot(ctx context.Context, id desktopmcp.Identity, opts desktop.ShotOptions) (desktop.Shot, error) {
	display, _ := mcpScreen(id)
	shot, _, err := b.svc.CaptureShot(ctx, id.TenantID, id.UserID, display, "", opts)
	return shot, err
}

func (b mcpBackend) App(ctx context.Context, id desktopmcp.Identity, argv []string) (string, error) {
	display, _ := mcpScreen(id)
	return b.svc.App(ctx, id.TenantID, id.UserID, display, argv)
}

func (b mcpBackend) Ctl(ctx context.Context, id desktopmcp.Identity, request map[string]any) (map[string]any, error) {
	if op, _ := request["op"].(string); desktop.IsCtlHubOnlyOp(strings.TrimSpace(op)) {
		return nil, fmt.Errorf("%w: %s is Hub-only", ErrInvalid, op)
	}
	display, _ := mcpScreen(id)
	return b.svc.Ctl(ctx, id.TenantID, id.UserID, display, request)
}

func (b mcpBackend) Open(ctx context.Context, id desktopmcp.Identity, program string, args []string) (string, error) {
	display, _ := mcpScreen(id)
	return b.svc.Open(ctx, id.TenantID, id.UserID, display, program, args)
}

func (b mcpBackend) File(ctx context.Context, id desktopmcp.Identity, action, filePath, content string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "read":
		return b.svc.ReadFile(ctx, id.TenantID, id.UserID, filePath)
	case "bytes":
		return b.svc.ReadBytes(ctx, id.TenantID, id.UserID, filePath)
	case "write":
		return b.svc.WriteFile(ctx, id.TenantID, id.UserID, filePath, content)
	case "list":
		return b.svc.ListFile(ctx, id.TenantID, id.UserID, filePath)
	}
	return "", ErrInvalid
}

func (b mcpBackend) Bash(ctx context.Context, id desktopmcp.Identity, command string) (string, error) {
	return b.svc.Bash(ctx, id.TenantID, id.UserID, command)
}

func (b mcpBackend) Install(ctx context.Context, id desktopmcp.Identity, packages []string) (string, error) {
	return b.svc.Install(ctx, id.TenantID, id.UserID, packages)
}

func (b mcpBackend) Session(ctx context.Context, id desktopmcp.Identity) (map[string]any, error) {
	display, botID := mcpScreen(id)
	_ = botID // UserID already names the bot's screen
	s, err := b.svc.OpenSession(ctx, Spec{TenantID: id.TenantID, UserID: id.UserID})
	if err != nil {
		return nil, err
	}
	if display == "" {
		display = s.Display
	}
	return map[string]any{"display": display, "cdp_url": s.CDP}, nil
}

// mcpHandler serves /mcp. DESKTOPD_MCP=off turns it off;
// DESKTOPD_MCP_TAKEOVER=off lets the agent act while a person watches in noVNC
// (default: refuse control then, like Hub's /mcp).
func mcpHandler(svc *Service) http.Handler {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_MCP")), "off") {
		return http.NotFoundHandler()
	}
	takeover := "viewer"
	if strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_MCP_TAKEOVER")), "off") {
		takeover = "off"
	}
	server := desktopmcp.New(mcpBackend{svc: svc}, desktopmcp.Options{Auth: mcpAuth, Takeover: takeover})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		server.ServeHTTP(w, r)
	})
}
