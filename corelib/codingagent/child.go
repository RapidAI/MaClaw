package codingagent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// The nested read-only child contract shared by the desktop coding agent,
// the service core agent and the cloud coding instance.
//
// Each host keeps its own tools, workspace and durable store. What must not
// drift lives here: the spawn tool's name and argument shape, the role
// vocabulary, the capability classes a role may use, the child brief, and
// the bounded summary a child may hand back.

const (
	// ChildSpawnToolName is the tool every surface uses to delegate to a
	// nested child.
	ChildSpawnToolName = "spawn_coding_agent"
	// ChildMaxFanout bounds how many children one admission may carry.
	ChildMaxFanout = 3
	// ChildResultHeader is the first line a fresh parent turn reads when a
	// read-only child finished.
	ChildResultHeader = "## Runtime child-result review"
	// ChildSummaryLimit bounds what a child hands back to its parent.
	ChildSummaryLimit = 4096
)

// ToolCategory names a capability class instead of a host tool name. A host
// declares the tools it has for a class; a class the host does not implement
// contributes nothing, so a host stays honest about its own surface.
type ToolCategory string

const (
	// CategoryRead reads files and lists directories.
	CategoryRead ToolCategory = "read"
	// CategorySearch searches the workspace.
	CategorySearch ToolCategory = "search"
	// CategoryWeb reaches the network.
	CategoryWeb ToolCategory = "web"
	// CategoryShell runs commands. For a read-only role only the read-only
	// validation vocabulary passes (see reviewerShellInvocationAllowed).
	CategoryShell ToolCategory = "shell"
)

// ChildSpec is one delegated child.
type ChildSpec struct {
	Role    Role
	Task    string
	Context string
}

// ParseChildSpawnArgs parses the shared spawn arguments. It accepts either a
// single child (role/task/context) or an agents[] batch, and refuses a role
// that may write: a read-only delegation is the contract every host shares.
func ParseChildSpawnArgs(argsJSON string) ([]ChildSpec, error) {
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(argsJSON)), &raw); err != nil {
		return nil, fmt.Errorf("invalid read-only child arguments: %v", err)
	}
	if raw == nil {
		return nil, fmt.Errorf("read-only child arguments are required")
	}
	if agents, hasAgents := raw["agents"]; hasAgents && agents != nil {
		values, ok := agents.([]interface{})
		if !ok || len(values) == 0 || len(values) > ChildMaxFanout {
			return nil, fmt.Errorf("agents must contain 1-%d read-only children", ChildMaxFanout)
		}
		out := make([]ChildSpec, 0, len(values))
		for index, value := range values {
			item, ok := value.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("agents[%d] must be an object", index)
			}
			spec, err := parseChildSpec(item)
			if err != nil {
				return nil, fmt.Errorf("agents[%d]: %w", index, err)
			}
			out = append(out, spec)
		}
		return out, nil
	}
	spec, err := parseChildSpec(raw)
	if err != nil {
		return nil, err
	}
	return []ChildSpec{spec}, nil
}

func parseChildSpec(raw map[string]interface{}) (ChildSpec, error) {
	role, _ := raw["role"].(string)
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		role = string(RoleExplorer)
	}
	parsed, err := ParseRole(role)
	if err != nil || !parsed.ReadOnly() {
		return ChildSpec{}, fmt.Errorf("role must be explorer or reviewer")
	}
	task, _ := raw["task"].(string)
	task = strings.TrimSpace(task)
	if task == "" {
		return ChildSpec{}, fmt.Errorf("task is required")
	}
	context, _ := raw["context"].(string)
	return ChildSpec{Role: parsed, Task: task, Context: strings.TrimSpace(context)}, nil
}

// ChildRoleCategories is the capability set of a read-only role. A host maps
// the classes it implements onto its own tool names, so the desktop, the
// service and the cloud share the same semantics with different vocabularies.
func ChildRoleCategories(role Role) []ToolCategory {
	switch role {
	case RoleExplorer:
		return []ToolCategory{CategoryRead, CategorySearch, CategoryWeb}
	case RoleReviewer:
		return []ToolCategory{CategoryRead, CategorySearch, CategoryWeb, CategoryShell}
	default:
		return nil
	}
}

// ChildToolPolicy builds the execution policy for a role from the host's
// category mapping plus the role's own extra tools.
func ChildToolPolicy(role Role, byCategory map[ToolCategory][]string, extra map[string]bool) ToolPolicy {
	allowed := map[string]bool{}
	for _, category := range ChildRoleCategories(role) {
		for _, name := range byCategory[category] {
			if name = strings.TrimSpace(name); name != "" {
				allowed[name] = true
			}
		}
	}
	for name, on := range extra {
		if on && strings.TrimSpace(name) != "" {
			allowed[name] = true
		}
	}
	return ToolPolicy{Role: role, Allowed: allowed}
}

// ChildRolePurpose is the shared brief every read-only child starts from.
// Hosts append their own workspace and tool notes.
func ChildRolePurpose(role Role) string {
	switch role {
	case RoleReviewer:
		return "# Read-only coding child (reviewer)\n\n" +
			"You are a review/verification child for a coding task. Inspect only; do not edit files, commit or push. " +
			"Check the facts against the assigned work and report what is satisfied, what is not, what may still be wrong, " +
			"and which verification can run right now.\n"
	case RoleExplorer:
		return "# Read-only coding child (explorer)\n\n" +
			"You are an inspection child for a coding task. Inspect only; do not edit files, commit or push. " +
			"Map the code and report facts, file locations and call paths; do not propose an implementation.\n"
	default:
		return "# Read-only coding child\n\n" +
			"You are an explorer/reviewer child for a coding task. Inspect only; do not edit files, run commands, access SSH, invoke skills/MCP, send messages, or create durable records. " +
			"Use only the supplied read/list/web tools. Return concise findings, relevant paths, risks, and verification gaps.\n"
	}
}

// BoundChildSummary bounds what a child hands back to its parent. A host
// may tighten the limit; the shared ChildSummaryLimit is the default.
func BoundChildSummary(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 {
		limit = ChildSummaryLimit
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ChildEvidenceDigest fingerprints a child turn without keeping its text.
func ChildEvidenceDigest(result agent.LoopResult) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("iterations=%d|tools=%d|hard_exit=%t|usage=%d:%d",
		result.Iterations, result.ToolCalls, result.HardExit, result.Usage.InputTokens, result.Usage.OutputTokens)))
	return fmt.Sprintf("sha256:%x", sum[:])
}

// ChildResultNotice is the line a parent reads with the admission receipt.
func ChildResultNotice() string {
	return "Children run independently. Only bounded summaries/evidence are retained; a fresh parent attempt must explicitly review them."
}
