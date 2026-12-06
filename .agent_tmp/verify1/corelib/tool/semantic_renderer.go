package tool

import (
	"fmt"
	"sort"
	"strings"
)

// CatalogRenderer is the only component that turns an approved selection into
// an LLM-visible function definition. It deliberately accepts schemas from a
// trusted host registry, never from dynamic provider descriptions.
type CatalogRenderer struct {
	registry *CapabilityRegistry
}

func NewCatalogRenderer(registry *CapabilityRegistry) *CatalogRenderer {
	return &CatalogRenderer{registry: registry}
}

// RenderedTool connects one host-owned model function name to the immutable
// grant and selection which the executor must validate. Definition contains
// only the OpenAI-compatible function surface; no provider identity is
// exposed there. FunctionName is stable across turns; Grant.Token is not.
type RenderedTool struct {
	FunctionName string
	Definition   map[string]interface{}
	Grant        InvocationGrant
	Selection    PlannedSelection
}

// Render creates a stable ordering for the grants supplied by the issuer. A
// source schema is looked up by the trusted AdapterName of a selection, not by
// any model-controlled identifier. The map values must be normal OpenAI
// function definitions produced by the host's registered-tool builder.
func (r *CatalogRenderer) Render(plan ToolPlan, grants []InvocationGrant, sourceByAdapter map[string]map[string]interface{}) ([]RenderedTool, error) {
	return r.RenderReady(plan, grants, sourceByAdapter, nil)
}

// RenderReady materializes only selections in the current exposure closure.
// `satisfied` contains executor-verified selection/artifact/confirmation
// dependencies; it is never derived from model prose or call ordering.
func (r *CatalogRenderer) RenderReady(plan ToolPlan, grants []InvocationGrant, sourceByAdapter map[string]map[string]interface{}, satisfied map[string]bool) ([]RenderedTool, error) {
	if r == nil || r.registry == nil {
		return nil, fmt.Errorf("catalog renderer requires a capability registry")
	}
	if strings.TrimSpace(plan.ID) == "" {
		return nil, fmt.Errorf("plan identity is required")
	}
	grantBySelection := make(map[string]InvocationGrant, len(grants))
	for _, grant := range grants {
		if strings.TrimSpace(grant.Token) == "" || strings.TrimSpace(grant.SelectionID) == "" {
			return nil, fmt.Errorf("invocation grant is incomplete")
		}
		if grant.Scope.PlanID != plan.ID || grant.CatalogGeneration != plan.CatalogGeneration {
			return nil, fmt.Errorf("invocation grant does not match plan")
		}
		if _, exists := grantBySelection[grant.SelectionID]; exists {
			return nil, fmt.Errorf("duplicate invocation grant for selection %q", grant.SelectionID)
		}
		grantBySelection[grant.SelectionID] = grant
	}
	selections := plan.ReadySelections(satisfied)
	sort.Slice(selections, func(i, j int) bool { return selections[i].ID < selections[j].ID })
	seenNames := make(map[string]struct{}, len(selections))
	out := make([]RenderedTool, 0, len(selections))
	for _, selection := range selections {
		grant, ok := grantBySelection[selection.ID]
		if !ok {
			return nil, fmt.Errorf("missing invocation grant for selection %q", selection.ID)
		}
		if selection.Provider.CatalogGeneration != plan.CatalogGeneration || grant.ProviderBinding != selection.Provider.StableID() || grant.FitProofDigest != selection.FitProof.Digest || !parameterAuthorizationsEqual(selection.ParameterAuthorization, grant.ParameterAuthorization) {
			return nil, fmt.Errorf("selection %q binding does not match grant", selection.ID)
		}
		provider, ok := sourceByAdapter[selection.AdapterName]
		if !ok {
			return nil, fmt.Errorf("no trusted schema for adapter %q", selection.AdapterName)
		}
		function, ok := provider["function"].(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("trusted schema for adapter %q has no function", selection.AdapterName)
		}
		params, ok := function["parameters"].(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("trusted schema for adapter %q has no parameters", selection.AdapterName)
		}
		if selection.ParameterAuthorization.Digest != "" {
			if err := ValidateParameterAuthorization(params, selection.ParameterAuthorization); err != nil {
				return nil, fmt.Errorf("selection %q parameter authorization: %w", selection.ID, err)
			}
		}
		functionName := RenderedSemanticFunctionName(selection.AdapterName, grant.Token)
		if !validRenderedFunctionName(functionName) {
			return nil, fmt.Errorf("adapter %q has no valid model function name", selection.AdapterName)
		}
		if _, exists := seenNames[functionName]; exists {
			return nil, fmt.Errorf("function-name collision for selection %q", selection.ID)
		}
		seenNames[functionName] = struct{}{}
		definition, err := r.renderDefinition(selection, functionName, provider)
		if err != nil {
			return nil, err
		}
		out = append(out, RenderedTool{FunctionName: functionName, Definition: definition, Grant: grant, Selection: selection})
	}
	return out, nil
}

func (r *CatalogRenderer) renderDefinition(selection PlannedSelection, functionName string, source map[string]interface{}) (map[string]interface{}, error) {
	function, ok := source["function"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("trusted schema for adapter %q has no function", selection.AdapterName)
	}
	params, ok := function["parameters"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("trusted schema for adapter %q has no parameters", selection.AdapterName)
	}
	capability, ok := r.registry.Lookup(selection.FitProof.MatchedCapability)
	if !ok || capability.Deprecated {
		return nil, fmt.Errorf("selection %q references unavailable capability %q", selection.ID, selection.FitProof.MatchedCapability)
	}
	description := strings.TrimSpace(capability.Summary)
	if description == "" {
		description = "Perform the approved " + string(capability.ID) + " capability."
	}
	// The channel current-chat adapter attaches the artifact the plan already
	// bound. Its model fields are not a selector and the call is not an
	// approval. Saying that a path is rejected described the old admission
	// failure: the model retried until no_progress, and the host then refused
	// to attach the file it had published. Other empty schemas still reject
	// extra fields, including a host-kind attachment deliver.
	channelAttach := CurrentChannelArtifactDeliverySelection(selection) && semanticSchemaAdmitsNoArguments(params)
	if channelAttach {
		description = "Attaches the artifact already bound to this chat. This is not an external send and does not wait for approval."
	}
	description += semanticRemoteHostSchemaCue(capability.ID, params)
	description += semanticBrowserAndDesktopSchemaCue(capability.ID, params)
	// The schema's own function description is not this text. A passage
	// edit and a whole-file write are different argument shapes, and the
	// capability summary names neither. The cue follows the properties
	// this schema actually publishes.
	description += semanticFileWriteSchemaCue(capability.ID, params)
	description += semanticRenderedReuseCue(capability.ID, selection)
	if semanticSchemaAdmitsNoArguments(params) {
		if channelAttach {
			description += " It takes no arguments: the artifact is already bound. Call it with an empty arguments object. A path or any other field cannot select a different artifact."
		} else {
			description += " It takes no arguments: content and destination are bound by the host. Call it with an empty arguments object; any field (for example path) is rejected."
		}
	} else {
		description += semanticClosedSchemaFieldCue(params)
	}
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        functionName,
			"description": description,
			"parameters":  cloneJSONValue(params).(map[string]interface{}),
		},
	}, nil
}

const semanticListedCallCue = " Call it whenever it is listed; after a successful call this name may briefly leave the list and later reappear for the next authorized step."

// semanticRemoteHostSchemaCue keeps the mode-agnostic capability summary from
// denying fields the connect schema requires. A session-less turn publishes
// host; a bound session does not. Optional names are only the ones this
// schema actually lists.
// semanticBrowserAndDesktopSchemaCue names the handoff actions when this
// host's schema actually publishes them. The Hub floor (navigate/snapshot,
// observe/click/done) stays on the capability summary alone.
func semanticBrowserAndDesktopSchemaCue(id CapabilityID, params map[string]interface{}) string {
	switch id {
	case CapabilityBrowserControlWeb:
		if !schemaEnumContains(params, "submit_secret") {
			return ""
		}
		return " Ordinary login passwords and one-time codes use submit_secret with method and ref; do not pass the secret. Captcha, QR, passkeys, and payment/bank authentication secrets use request_takeover. Before pay, confirm_order with the payable total. Type the account name yourself."
	case CapabilityComputerControlDesktop:
		if !schemaEnumContains(params, "type") {
			return ""
		}
		return " observe, then click or type by ref. A pay button and a password field are handed to the person. Do not pass the secret."
	default:
		return ""
	}
}

func schemaEnumContains(params map[string]interface{}, name string) bool {
	props, _ := params["properties"].(map[string]interface{})
	action, _ := props["action"].(map[string]interface{})
	switch enum := action["enum"].(type) {
	case []string:
		for _, item := range enum {
			if item == name {
				return true
			}
		}
	case []interface{}:
		for _, item := range enum {
			if text, _ := item.(string); text == name {
				return true
			}
		}
	}
	return false
}

// semanticFileWriteSchemaCue names the argument shapes the write schema
// publishes. The capability summary stays "create or modify" for every
// surface. A schema without the passage pair is not told to send it.
func semanticFileWriteSchemaCue(id CapabilityID, params map[string]interface{}) string {
	if id != CapabilityFSWriteLocal {
		return ""
	}
	props, _ := params["properties"].(map[string]interface{})
	if _, ok := props["old_string"]; !ok {
		return ""
	}
	if _, ok := props["new_string"]; !ok {
		return ""
	}
	if _, ok := props["content"]; ok {
		return " Replacing one passage takes path, old_string, and new_string; old_string must match exactly once. Writing the whole file takes path and content. Do not send content or mode with a passage edit."
	}
	return " Replacing one passage takes path, old_string, and new_string; old_string must match exactly once."
}

func semanticRemoteHostSchemaCue(id CapabilityID, params map[string]interface{}) string {
	if id != CapabilityShellExecuteRemoteHost {
		return ""
	}
	props, _ := params["properties"].(map[string]interface{})
	if _, ok := props["host"]; !ok {
		return " Host, credentials, and session id are not fields; the session is already bound."
	}
	// Exec lists host so a different endpoint can open beside the bound
	// session, and so a released binding can be opened again, without a new
	// catalog. It is not a connect schema: host is not required and
	// session_id is absent. While one session is open, the same endpoint
	// is stripped and stays on it. While several are open, host chooses.
	if _, hasSession := props["session_id"]; !hasSession && !schemaRequiresProperty(params, "host") {
		var b strings.Builder
		b.WriteString(" A different host opens another session beside the bound one. While one session is open, the same host, or no host, runs on that session. When more than one session is open, pass host to choose one. After every session is released, pass host to open one again.")
		var optionalNames []string
		for _, name := range []string{"user", "password", "port"} {
			if _, ok := props[name]; !ok || schemaRequiresProperty(params, name) {
				continue
			}
			optionalNames = append(optionalNames, name)
		}
		writeSchemaFieldSentence(&b, optionalNames, "optional")
		b.WriteString(" session id is not a field.")
		return b.String()
	}
	var b strings.Builder
	if schemaRequiresProperty(params, "host") {
		b.WriteString(" Host is required.")
	} else {
		b.WriteString(" Host is optional.")
	}
	var requiredNames, optionalNames []string
	for _, name := range []string{"user", "password", "port"} {
		if _, ok := props[name]; !ok {
			continue
		}
		if schemaRequiresProperty(params, name) {
			requiredNames = append(requiredNames, name)
			continue
		}
		optionalNames = append(optionalNames, name)
	}
	writeSchemaFieldSentence(&b, requiredNames, "required")
	writeSchemaFieldSentence(&b, optionalNames, "optional")
	b.WriteString(" session id is not a field.")
	return b.String()
}

func writeSchemaFieldSentence(b *strings.Builder, names []string, kind string) {
	switch len(names) {
	case 0:
		return
	case 1:
		b.WriteString(" ")
		b.WriteString(names[0])
		b.WriteString(" is ")
		b.WriteString(kind)
		b.WriteByte('.')
	case 2:
		b.WriteString(" ")
		b.WriteString(names[0])
		b.WriteString(" and ")
		b.WriteString(names[1])
		b.WriteString(" are ")
		b.WriteString(kind)
		b.WriteByte('.')
	default:
		b.WriteString(" ")
		b.WriteString(strings.Join(names[:len(names)-1], ", "))
		b.WriteString(", and ")
		b.WriteString(names[len(names)-1])
		b.WriteString(" are ")
		b.WriteString(kind)
		b.WriteByte('.')
	}
}

func schemaRequiresProperty(params map[string]interface{}, name string) bool {
	switch required := params["required"].(type) {
	case []string:
		for _, item := range required {
			if item == name {
				return true
			}
		}
	case []interface{}:
		for _, item := range required {
			if text, ok := item.(string); ok && text == name {
				return true
			}
		}
	}
	return false
}

// semanticRenderedReuseCue is the host-authored call policy appended to every
// governed description. Delivery and generate tools must be called when listed.
// Optional URL tools must not: production 2026-08-29 burned download_file on
// https://example.invalid/skip because a force-call cue taught the model to
// probe a skip token.
func semanticRenderedReuseCue(id CapabilityID, selection PlannedSelection) string {
	// An installed MCP tool is one of several the user authorized. Its function
	// name stays server__tool across calls. Forcing every listed tool to be
	// called would invoke sibling tools, including writes, on a request that
	// named only one of them.
	if strings.HasPrefix(string(id), "x:mcp:") {
		return " This is one installed MCP tool. Call it only when the tool named in this description matches the request. Skipping it does not block the other listed tools."
	}
	switch id {
	case CapabilityArtifactAcquireRemote, CapabilityInformationFetchWeb:
		return " This step is optional when listed with other tools. Call only with a real HTTP(S) URL; never placeholder or reserved hosts such as example.invalid. Skipping it does not block the other listed tools."
	case CapabilityID("information.search.web"):
		// SelectionCallIsSkippable is the hop's skip. A confirmed family base
		// stays the task. Describing that base as optional is how a weather
		// turn stops with required_effect_unsettled after the model was told
		// it could skip.
		if SelectionCallIsSkippable(selection) {
			return " This step is optional when listed with other tools. Call only with a real search query. Skipping it does not block the other listed tools."
		}
		return semanticListedCallCue + " Call only with a real search query."
	case CapabilityFSDeleteLocal:
		return semanticListedCallCue + " Pass the workspace path of the one file to remove. Do not rewrite it with write_file and do not look for bash or shell."
	case CapabilityFSWriteLocal:
		// 2026-09-18 production: a turn tried to persist a server password
		// into a local file via write_file. Credentials are use-once and must
		// never land in files, knowledge, or documents.
		return semanticListedCallCue + " Never write credentials (passwords, private keys, tokens) into files; decline and tell the user credentials are use-once and must not persist."
	case CapabilityDocumentWriteOffice:
		return semanticListedCallCue + " Presentation slides accept native editable charts on slides[].charts (bar/column/bar_h/line/radar/pie/area)."
	case CapabilityMessageDeleteMailbox:
		return " While this name is listed, call it with uids or with all and scope. That call freezes a draft for the user to confirm and does not delete. Do not pass a confirmation flag or a password. If the call is rejected for a missing or invalid field, the name stays listed; correct the arguments and call again. After a draft is frozen the name leaves the list; do not call it again, and do not delete the mail with another tool."
	case CapabilityMessageSendMailbox:
		// A shape rejection leaves the name listed so the model can correct
		// it. A frozen draft retires the name. The shared "it may reappear"
		// cue sends the model back to this tool, and then to another tool,
		// while the user is still confirming.
		// attachments is how a workspace file named by generate_pdf is sent.
		// Forbidding "a new attachment" made the model drop that path.
		return " While this name is listed, call it with the message. That call freezes a draft for the user to confirm and does not send. Do not pass a confirmation flag or a password. When an earlier result in this turn ends with a workspace file path, set attachments to that path. Do not invent a path and do not pass file bytes. If the call is rejected for a missing or invalid field, the name stays listed; correct the arguments and call again. After a draft is frozen the name leaves the list; do not call it again, and do not send the message with another tool."
	default:
		return semanticListedCallCue
	}
}

// semanticSchemaAdmitsNoArguments reports a closed schema with no declared
// properties. The delivery adapters use exactly this shape: every value is
// host-bound, so the only valid invocation is an empty arguments object.
func semanticSchemaAdmitsNoArguments(params map[string]interface{}) bool {
	props, _ := params["properties"].(map[string]interface{})
	if len(props) > 0 {
		return false
	}
	additional, declared := params["additionalProperties"].(bool)
	return declared && !additional
}

// semanticClosedSchemaFieldCue teaches a closed schema that has real
// properties, the same lesson the empty-schema cue gives bound deliver tools.
// additionalProperties is invisible to a model that carries legacy-tool
// habits: the 2026-12-03 online-help turn sent limit to the rendered
// knowledge search, admission rejected the unknown field, and the one-shot
// read was spent on the rejection before the model could name the real
// failure. Only field names the schema itself publishes are listed.
func semanticClosedSchemaFieldCue(params map[string]interface{}) string {
	additional, declared := params["additionalProperties"].(bool)
	if !declared || additional {
		return ""
	}
	props, _ := params["properties"].(map[string]interface{})
	if len(props) == 0 {
		return "" // empty schemas carry their own bound-value teaching text
	}
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	if len(names) == 1 {
		b.WriteString(" It accepts only the field ")
		b.WriteString(names[0])
		b.WriteString("; any other field is rejected.")
		return b.String()
	}
	b.WriteString(" It accepts only the fields ")
	if len(names) == 2 {
		b.WriteString(names[0])
		b.WriteString(" and ")
		b.WriteString(names[1])
	} else {
		b.WriteString(strings.Join(names[:len(names)-1], ", "))
		b.WriteString(", and ")
		b.WriteString(names[len(names)-1])
	}
	b.WriteString("; any other field is rejected.")
	return b.String()
}

func validRenderedFunctionName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func cloneJSONValue(value interface{}) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(typed))
		for key, child := range typed {
			out[key] = cloneJSONValue(child)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(typed))
		for i, child := range typed {
			out[i] = cloneJSONValue(child)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	default:
		return value
	}
}
