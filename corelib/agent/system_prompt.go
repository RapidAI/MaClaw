package agent

import (
	"os"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/steering"
)

// SystemPromptConfig holds the configuration values needed to build the system prompt.
type SystemPromptConfig struct {
	RoleName          string
	RoleDescription   string
	IsProMode         bool
	Nickname          string
	TrialReflect      bool
	HasCodingSessions bool

	// PromptProfile selects full vs light system prompt bulk.
	// Empty / unknown defaults to PromptProfileFull.
	// Use PromptProfileFromUserText / PromptProfileFromTask for adaptive turns.
	PromptProfile PromptProfile

	// ManagedSemantic replaces soup-name core principles on a grant-bound
	// turn. The execution layer may still be full; the listed tools are not
	// the legacy send_file(path=)/manage_skill catalog.
	ManagedSemantic bool

	// ModelDiscovery is a managed turn whose first functions are the
	// discovery preset, not a host skill selection. The admission bullet
	// stays off that prompt. Classified managed turns leave this false.
	ModelDiscovery bool

	// SuppressCodingGateRules suppresses the coding workflow confirmation gate
	// rules from the system prompt. Used during V2 workflow agent loops where
	// the phase prompt provides all necessary instructions and the confirmation
	// gate rules conflict with phase-specific output constraints.
	SuppressCodingGateRules bool

	// LiveDataFactTurn replaces the shared one-lookup stop. That sentence treats
	// any returned snippet as a successful live query. A current-fact turn still
	// reads the result page when the snippet does not state the fact.
	LiveDataFactTurn bool

	// OutputLanguage is the active interface language tag (for example
	// "en", "zh-Hans", "zh-Hant", "mn"). BuildPromptBundle renders the
	// reply-language contract from it so the model never infers the answer
	// language from this mostly-Chinese prompt or from Chinese tool results.
	// Empty keeps a neutral same-as-user-message rule.
	OutputLanguage string

	// DiagramRenderingSupported marks reply surfaces that actually draw
	// ```mermaid fences as diagrams (the GUI markdown pipeline renders them
	// via AssistantMermaidDiagram). Default false, deliberately: hosts whose
	// replies land in a plain-text or code-fence-only channel — terminal TUI,
	// third-party IM platforms, bot chat bodies that render fences as <pre> —
	// must NOT be told to emit diagrams, or the model dumps raw mermaid source
	// nobody can render. Opt in per surface; a missing declaration means "no
	// diagrams", never "maybe".
	DiagramRenderingSupported bool
}

// DiagramRenderingEnvKey is the operator kill switch for the visualization
// block. Set to off/0/false/no to stop asking for ```mermaid fences everywhere,
// without rebuilding or rolling back.
//
// DiagramRenderingSupported decides per REPLY SURFACE and is the right long-term
// control, but it cannot help when the model itself starts emitting fences that
// fail to parse across the board (for example after a provider model swap).
// Then every GUI reply degrades into raw source and the only escape for an
// operator would be a rollback. This keeps that escape available at runtime.
const DiagramRenderingEnvKey = "MACLAW_DIAGRAM_RENDERING"

// EnableDiagramRendering reports whether the visualization block should be
// written for this prompt. It is the single decision point used by every
// injection site so the two independent reasons it can be off — an unsupported
// reply surface, or an operator kill switch — cannot get out of sync.
func EnableDiagramRendering(cfg SystemPromptConfig) bool {
	if !cfg.DiagramRenderingSupported {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(DiagramRenderingEnvKey))) {
	case "0", "off", "false", "no":
		return false
	default:
		return true
	}
}

// SystemPromptDeps holds the dependencies needed to build the system prompt.
// All fields are optional; nil fields disable the corresponding prompt sections.
type SystemPromptDeps struct {
	Config           SystemPromptConfig
	MemoryStore      *memory.Store
	SkipMemoryRecall bool

	// MemoryOwnerID scopes the self-identity summary. Empty keeps the
	// historical all-owner summary for stores that are already one user per
	// directory. MemoryStrictOwner also hides legacy empty-owner identity rows.
	MemoryOwnerID     string
	MemoryStrictOwner bool

	// EffectiveProjectDir returns the project directory that tools actually
	// use as their default cwd / relative-path base. This is the SINGLE SOURCE
	// OF TRUTH for "where am I working" — system prompt, tool definitions, and
	// tool execution all reference the same resolved value.
	//
	// The resolved value depends on the active tab:
	//   - Project Tab with workingDir tag → that directory
	//   - Project Tab without workingDir → taskDir/workspace/
	//   - Local Tab → config.WorkingDirectory or ~/.maclaw/workspace
	//
	// When nil, falls back to corelib.EffectiveWorkspaceDir().
	EffectiveProjectDir func() string

	// ScratchDir returns the temp directory for intermediate/scratch files
	// that should NOT pollute the project directory. Defaults to os.TempDir().
	ScratchDir func() string

	// SkillLister supplies the "Registered Skills" catalog. Everything it
	// returns is advertised to the model unprompted, so a caller whose skill
	// pool is partitioned (for example self-learned skills scoped to coding vs
	// general work) must filter before returning: this layer cannot know which
	// scope the turn belongs to. No production caller wires this today.
	SkillLister      func() []SkillInfo
	MCPServerLister  func() []MCPServerInfo
	SteeringResolver func(userMessage string, contextTokens int) []steering.File

	// CodingProviderInfo is retained for legacy callers but intentionally ignored
	// by prompt construction. Coding flow is described through the internal path.
	CodingProviderInfo func() string

	SSHHostLister      func() []corelib.SSHHostEntry
	UserProfileSection func() string
	HasKnowledgeBase   bool

	PostCorePrinciples func(b *strings.Builder)
	PostCodingWorkflow func(b *strings.Builder)
	PostSSHRules       func(b *strings.Builder)
	Epilogue           func(b *strings.Builder)
}

// SkillInfo describes an active skill for the system prompt.
type SkillInfo struct {
	Name        string
	Description string
	Publisher   string
}

// MCPServerInfo describes a registered MCP server for the system prompt.
type MCPServerInfo struct {
	ID    string
	Name  string
	Tools []string
}

// BuildSystemPrompt constructs the full system prompt from cache-friendly segments.
func BuildSystemPrompt(deps SystemPromptDeps, userMessage string, isFirstTurn bool) string {
	return BuildPromptBundle(deps, userMessage, isFirstTurn).String()
}

// appendMemoryRecall appends the memory snapshot to the system prompt.
// The count catalog stays out: category totals change between turns and
// would break the prefix. isFirstTurn does not change this text. The
// snapshot itself is replaced only when the conversation is summarized.
func appendMemoryRecall(b *strings.Builder, store *memory.Store, userMessage string, isFirstTurn bool) {
	_ = userMessage
	_ = isFirstTurn
	b.WriteString("\n\n")
	b.WriteString(memory.PromptSectionUserMemory)
	b.WriteByte('\n')
	b.WriteString(store.StaticMemorySectionForPrompt(memory.RecallHintAndGuidePromptOptions(true, memory.BuildTUIProactiveMemoryPrompt())))
}

// SteeringFileKey builds a per-user key for steering context file tracking.
func SteeringFileKey(userID, path string) string {
	return userID + "\x00" + path
}

// LooksLikeFilePath returns true if the string looks like a filesystem path
// rather than a URL, hostname, or other string value.
func LooksLikeFilePath(s string) bool {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "ftp://") {
		return false
	}
	hasSep := strings.ContainsAny(s, "/\\")
	hasDot := strings.Contains(s, ".")
	if hasDot && !hasSep {
		return false
	}
	return hasSep || hasDot
}

// ExtractSteeringRefs extracts #name references from user message text for
// manual steering file inclusion.
func ExtractSteeringRefs(text string) []string {
	if text == "" {
		return nil
	}
	var refs []string
	runes := []rune(text)
	i := 0
	for i < len(runes) {
		if runes[i] != '#' {
			i++
			continue
		}
		j := i + 1
		for j < len(runes) {
			r := runes[j]
			if r >= 0x4e00 && r <= 0x9fff {
				j++
			} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				j++
			} else {
				break
			}
		}
		if j > i+1 {
			name := string(runes[i+1 : j])
			allDigits := true
			for _, r := range name {
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if !allDigits {
				refs = append(refs, name)
			}
		}
		i = j
	}
	return refs
}

// FilePathParamNames are common parameter names that contain file paths.
var FilePathParamNames = []string{"path", "file_path", "file", "local_path", "source", "destination"}
