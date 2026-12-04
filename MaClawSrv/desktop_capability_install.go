package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
)

// desktop_capability_install.go lets a bot extend its own account capability
// set, the same way the main agent installs MCP servers and skills for
// itself. The write goes to Hub (the source of truth the GUI edits), which
// validates, stores, and pushes the document back into this owner's MaClawSrv
// config. A run-scoped overlay makes the freshly installed server usable in
// the SAME run: the turn's config snapshot is fixed, so cap_install records
// the applied document through one pointer every later desktop call of that
// run reads first. Search rows live on that same pointer.

type desktopCapabilityOverlayKey struct{}

// desktopCapabilitySearchRemember bounds the rows one run keeps so a later
// cap_install can resolve the same listing the search result named.
const desktopCapabilitySearchRemember = 40

// desktopCapabilityOverlay is the mutable capability state of one run.
// invokeDesktopTool binds the same pointer on every desktop call of that run,
// so a search and a later install, and a cap_list after cap_install, see it.
type desktopCapabilityOverlay struct {
	mu       sync.Mutex
	doc      *botcapability.Document
	followed map[string]bool
	skills   []agentservice.SkillSearchResult
	mcps     []agentservice.MCPCapabilitySummary
}

// desktopCapabilityOverlaySlot is one run's overlay plus the last time a
// desktop call used it. The map is process-wide because each tool call
// receives a new context; the run id is the only handle those calls share.
type desktopCapabilityOverlaySlot struct {
	mu   sync.Mutex
	ov   *desktopCapabilityOverlay
	seen time.Time
}

var desktopCapabilityOverlays sync.Map // desktopTrajRunKey -> *desktopCapabilityOverlaySlot

// desktopBindCapabilityOverlay returns ctx unchanged when a caller already
// attached an overlay (tests, and a nested call inside a batch). Otherwise
// it reuses the overlay for this run. A call with no run id gets a fresh
// overlay so unrelated calls cannot see each other.
func desktopBindCapabilityOverlay(ctx context.Context, scope agentruntime.Scope) context.Context {
	if desktopCapabilityOverlayFor(ctx) != nil {
		return ctx
	}
	key := desktopTrajRunKey(scope)
	if key == "" {
		return context.WithValue(ctx, desktopCapabilityOverlayKey{}, &desktopCapabilityOverlay{})
	}
	now := time.Now()
	if v, ok := desktopCapabilityOverlays.Load(key); ok {
		slot := v.(*desktopCapabilityOverlaySlot)
		slot.mu.Lock()
		slot.seen = now
		ov := slot.ov
		slot.mu.Unlock()
		return context.WithValue(ctx, desktopCapabilityOverlayKey{}, ov)
	}
	slot := &desktopCapabilityOverlaySlot{ov: &desktopCapabilityOverlay{}, seen: now}
	actual, loaded := desktopCapabilityOverlays.LoadOrStore(key, slot)
	if !loaded {
		desktopCapabilityOverlaysGC(now)
	}
	return context.WithValue(ctx, desktopCapabilityOverlayKey{}, actual.(*desktopCapabilityOverlaySlot).ov)
}

func desktopCapabilityOverlaysGC(now time.Time) {
	desktopCapabilityOverlays.Range(func(k, v any) bool {
		slot := v.(*desktopCapabilityOverlaySlot)
		slot.mu.Lock()
		stale := now.Sub(slot.seen) > desktopRunStateTTL
		slot.mu.Unlock()
		if stale {
			desktopCapabilityOverlays.Delete(k)
		}
		return true
	})
}

func desktopCapabilityOverlayFor(ctx context.Context) *desktopCapabilityOverlay {
	if ctx == nil {
		return nil
	}
	ov, _ := ctx.Value(desktopCapabilityOverlayKey{}).(*desktopCapabilityOverlay)
	return ov
}

func (ov *desktopCapabilityOverlay) get() (botcapability.Document, bool) {
	if ov == nil {
		return botcapability.Document{}, false
	}
	ov.mu.Lock()
	defer ov.mu.Unlock()
	if ov.doc == nil {
		return botcapability.Document{}, false
	}
	return *ov.doc, true
}

func (ov *desktopCapabilityOverlay) set(doc botcapability.Document) {
	if ov == nil {
		return
	}
	ov.mu.Lock()
	defer ov.mu.Unlock()
	copy := doc
	ov.doc = &copy
}

func (ov *desktopCapabilityOverlay) rememberSkills(rows []agentservice.SkillSearchResult) {
	if ov == nil || len(rows) == 0 {
		return
	}
	copied := append([]agentservice.SkillSearchResult(nil), rows...)
	ov.mu.Lock()
	defer ov.mu.Unlock()
	ov.skills = append(copied, ov.skills...)
	if len(ov.skills) > desktopCapabilitySearchRemember {
		ov.skills = ov.skills[:desktopCapabilitySearchRemember]
	}
}

func (ov *desktopCapabilityOverlay) rememberMCP(rows []agentservice.MCPCapabilitySummary) {
	if ov == nil || len(rows) == 0 {
		return
	}
	copied := append([]agentservice.MCPCapabilitySummary(nil), rows...)
	ov.mu.Lock()
	defer ov.mu.Unlock()
	ov.mcps = append(copied, ov.mcps...)
	if len(ov.mcps) > desktopCapabilitySearchRemember {
		ov.mcps = ov.mcps[:desktopCapabilitySearchRemember]
	}
}

func (ov *desktopCapabilityOverlay) findSkill(id string) (agentservice.SkillSearchResult, bool) {
	if ov == nil {
		return agentservice.SkillSearchResult{}, false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return agentservice.SkillSearchResult{}, false
	}
	ov.mu.Lock()
	defer ov.mu.Unlock()
	for _, row := range ov.skills {
		if skillRowMatches(row, id) {
			return row, true
		}
	}
	return agentservice.SkillSearchResult{}, false
}

func (ov *desktopCapabilityOverlay) findMCP(id string) (agentservice.MCPCapabilitySummary, bool) {
	if ov == nil {
		return agentservice.MCPCapabilitySummary{}, false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return agentservice.MCPCapabilitySummary{}, false
	}
	ov.mu.Lock()
	defer ov.mu.Unlock()
	for _, row := range ov.mcps {
		if mcpRowMatches(row, id) {
			return row, true
		}
	}
	return agentservice.MCPCapabilitySummary{}, false
}

// desktopHubIdentity is the Hub-side identity of this bot turn, taken from
// the instance metadata Hub itself provisioned.
type desktopHubIdentity struct {
	tenantID   string
	userID     string
	instanceID string
}

type desktopHubIdentityKey struct{}

func desktopHubIdentityFor(ctx context.Context) desktopHubIdentity {
	if ctx == nil {
		return desktopHubIdentity{}
	}
	id, _ := ctx.Value(desktopHubIdentityKey{}).(desktopHubIdentity)
	return id
}

// desktopCapabilityHubPost is the Hub write; tests replace it.
var desktopCapabilityHubPost = func(ctx context.Context, body map[string]any) error {
	client := desktopHubClientFromEnv()
	if client == nil {
		return fmt.Errorf("Hub is not configured on this server")
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out := map[string]any{}
	return client.post(cctx, "/api/v1/desktop-services/capabilities", body, &out)
}

// builtinHostRemovalError refuses cap_remove of the person's built-in MaClaw
// host. The answer is the same whether that host is on or off: it cannot be
// removed. A user server that only shares the display name "MaClaw" is still
// removed by its own id; EqualFold makes the bare name "MaClaw" this host.
func builtinHostRemovalError(action string, args map[string]any) error {
	if action != "cap_remove" {
		return nil
	}
	kind := strings.ToLower(strings.TrimSpace(desktopArg(args, "cap_kind")))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(desktopArg(args, "kind")))
	}
	if kind != "mcp" || !botcapability.IsBuiltinHostID(desktopArg(args, "name")) {
		return nil
	}
	return fmt.Errorf("MCP %s is built in and cannot be removed", botcapability.BuiltinHostID)
}

// desktopCapabilityApplyUpdate validates and applies one install or removal,
// writes it to Hub, and records the result in the turn overlay. The local
// Apply is the same normalization Hub runs, so the overlay document matches
// what the next turn's pushed config carries.
func desktopCapabilityApplyUpdate(ctx context.Context, action string, doc botcapability.Document, args map[string]any) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(desktopArg(args, "cap_kind")))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(desktopArg(args, "kind")))
	}
	if kind != "mcp" && kind != "skill" {
		return "", fmt.Errorf("%s requires kind=mcp or kind=skill", action)
	}
	up := botcapability.Update{}
	switch action {
	case "cap_install":
		server, skill, err := desktopCapabilitySpec(kind, args["spec"])
		if err != nil {
			return "", err
		}
		if kind == "mcp" {
			up.UpsertMCP = []botcapability.Server{server}
		} else {
			up.UpsertSkills = []botcapability.Skill{skill}
		}
	case "cap_remove":
		name := strings.TrimSpace(desktopArg(args, "name"))
		if name == "" {
			return "", fmt.Errorf("cap_remove requires name")
		}
		if kind == "mcp" {
			// The built-in host is not a stored server. LookupMCP answers a
			// call ("use local_task" or "turned off"), which would send a
			// removal down the wrong path and never reach Apply's refusal.
			if err := builtinHostRemovalError(action, args); err != nil {
				return "", err
			}
			// Removal is stored by id; the model names the server, so resolve
			// it against the same id-or-name matching cap_mcp uses.
			server, err := botcapability.LookupMCP(doc, name)
			if err != nil {
				return "", err
			}
			up.RemoveMCP = []string{server.ID}
		} else {
			up.RemoveSkills = []string{name}
		}
	default:
		return "", fmt.Errorf("unknown capability action %s", action)
	}
	next, err := botcapability.Apply(doc, up)
	if err != nil {
		return "", err
	}
	id := desktopHubIdentityFor(ctx)
	if id.userID == "" {
		return "", fmt.Errorf("this bot is not a Hub bot; only the person can change MCP and skill settings in the MaClaw app")
	}
	raw, err := json.Marshal(up)
	if err != nil {
		return "", err
	}
	body := map[string]any{
		"tenant_id":   id.tenantID,
		"user_id":     id.userID,
		"instance_id": id.instanceID,
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err == nil {
		for k, v := range fields {
			body[k] = v
		}
	}
	if err := desktopCapabilityHubPost(ctx, body); err != nil {
		return "", fmt.Errorf("the capability change could not be saved: %v", err)
	}
	desktopCapabilityOverlayFor(ctx).set(next)
	switch action {
	case "cap_install":
		name := ""
		if kind == "mcp" {
			name = up.UpsertMCP[0].Name
		} else {
			name = up.UpsertSkills[0].Name
		}
		return fmt.Sprintf("Installed %s %s for every bot of this account. It can be used right away in this turn. The account now has: %s", kind, name, botcapability.Catalog(next)), nil
	default:
		return fmt.Sprintf("Removed. The account now has: %s", botcapability.Catalog(next)), nil
	}
}

// desktopCapabilitySpec reads the spec object into one server or skill.
// JSON round-tripping keeps the accepted shape exactly the stored document
// shape, so a GUI-exported server JSON pastes straight in.
func desktopCapabilitySpec(kind string, spec any) (botcapability.Server, botcapability.Skill, error) {
	raw, err := json.Marshal(spec)
	if err != nil || spec == nil {
		return botcapability.Server{}, botcapability.Skill{}, fmt.Errorf("cap_install requires a spec object")
	}
	if kind == "mcp" {
		var server botcapability.Server
		if err := json.Unmarshal(raw, &server); err != nil {
			return botcapability.Server{}, botcapability.Skill{}, fmt.Errorf("spec is not an MCP server object: %v", err)
		}
		if strings.TrimSpace(server.Name) == "" {
			return botcapability.Server{}, botcapability.Skill{}, fmt.Errorf("spec.name is required")
		}
		if strings.TrimSpace(server.Transport) == "" {
			switch {
			case strings.TrimSpace(server.Command) != "":
				server.Transport = "stdio"
			case strings.TrimSpace(server.URL) != "":
				server.Transport = "http"
			}
		}
		return server, botcapability.Skill{}, nil
	}
	var skill botcapability.Skill
	if err := json.Unmarshal(raw, &skill); err != nil {
		return botcapability.Server{}, botcapability.Skill{}, fmt.Errorf("spec is not a skill object: %v", err)
	}
	if strings.TrimSpace(skill.Name) == "" || strings.TrimSpace(skill.Body) == "" {
		return botcapability.Server{}, botcapability.Skill{}, fmt.Errorf("spec.name and spec.body are required for a skill")
	}
	return botcapability.Server{}, skill, nil
}
