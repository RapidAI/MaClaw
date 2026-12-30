package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
)

const defaultMCPReadPromptTimeout = 30 * time.Second

func cloneSlice[T any](in []T) []T {
	if len(in) == 0 {
		return nil
	}
	out := make([]T, len(in))
	copy(out, in)
	return out
}

// MCPServerCapabilitiesView is the Wails-facing summary of an MCP server's
// advertised capabilities from the initialize handshake.
type MCPServerCapabilitiesView struct {
	Tools                bool `json:"tools"`
	Resources            bool `json:"resources"`
	ResourcesSubscribe   bool `json:"resources_subscribe,omitempty"`
	Prompts              bool `json:"prompts"`
	ToolsListChanged     bool `json:"tools_list_changed,omitempty"`
	ResourcesListChanged bool `json:"resources_list_changed,omitempty"`
	PromptsListChanged   bool `json:"prompts_list_changed,omitempty"`
}

// MCPResourceView is a static MCP resource exposed to Wails.
type MCPResourceView struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mime_type,omitempty"`
	Size        *int64 `json:"size,omitempty"`
}

// MCPResourceTemplateView is a parameterized MCP resource template exposed to Wails.
type MCPResourceTemplateView struct {
	URITemplate string `json:"uri_template"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mime_type,omitempty"`
}

// MCPResourceContentView is one content entry returned by ReadMCPResource.
type MCPResourceContentView struct {
	URI         string `json:"uri"`
	MIMEType    string `json:"mime_type,omitempty"`
	Text        string `json:"text,omitempty"`
	BlobSummary string `json:"blob_summary,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// MCPResourceReadResult is the Wails-facing result of ReadMCPResource.
type MCPResourceReadResult struct {
	ServerID  string                   `json:"server_id"`
	URI       string                   `json:"uri"`
	Contents  []MCPResourceContentView `json:"contents"`
	Text      string                   `json:"text"`
	Truncated bool                     `json:"truncated,omitempty"`
}

// MCPPromptArgumentView describes one argument of an MCP prompt template.
type MCPPromptArgumentView struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// MCPPromptView is an MCP prompt template exposed to Wails.
type MCPPromptView struct {
	Name        string                  `json:"name"`
	Description string                  `json:"description,omitempty"`
	Arguments   []MCPPromptArgumentView `json:"arguments,omitempty"`
}

// MCPPromptEmbeddedResourceView represents an embedded resource inside a prompt message.
type MCPPromptEmbeddedResourceView struct {
	URI         string `json:"uri"`
	MIMEType    string `json:"mime_type,omitempty"`
	Text        string `json:"text,omitempty"`
	BlobSummary string `json:"blob_summary,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// MCPPromptMessageView is one message returned by GetMCPPrompt.
type MCPPromptMessageView struct {
	Role             string                         `json:"role"`
	Text             string                         `json:"text,omitempty"`
	EmbeddedResource *MCPPromptEmbeddedResourceView `json:"embedded_resource,omitempty"`
	Truncated        bool                           `json:"truncated,omitempty"`
}

// MCPPromptGetResult is the Wails-facing result of GetMCPPrompt.
type MCPPromptGetResult struct {
	ServerID    string                 `json:"server_id"`
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Messages    []MCPPromptMessageView `json:"messages"`
	Text        string                 `json:"text"`
	Truncated   bool                   `json:"truncated,omitempty"`
}

// MCPServerResourcesPayload bundles static resources and URI templates for one server.
type MCPServerResourcesPayload struct {
	ServerID          string                    `json:"server_id"`
	Resources         []MCPResourceView         `json:"resources"`
	ResourceTemplates []MCPResourceTemplateView `json:"resource_templates"`
}

// MCPServerResourceEntry aggregates a server's resources for global pickers.
type MCPServerResourceEntry struct {
	ServerID          string                    `json:"server_id"`
	ServerName        string                    `json:"server_name"`
	Source            string                    `json:"source"` // "local" or "remote"
	Resources         []MCPResourceView         `json:"resources"`
	ResourceTemplates []MCPResourceTemplateView `json:"resource_templates"`
}

// MCPServerPromptEntry aggregates a server's prompts for global pickers.
type MCPServerPromptEntry struct {
	ServerID   string          `json:"server_id"`
	ServerName string          `json:"server_name"`
	Source     string          `json:"source"` // "local" or "remote"
	Prompts    []MCPPromptView `json:"prompts"`
}

func mcpCapsToView(c mcputil.ServerCapabilities) MCPServerCapabilitiesView {
	return MCPServerCapabilitiesView{
		Tools:                c.Tools,
		Resources:            c.Resources,
		ResourcesSubscribe:   c.ResourcesSubscribe,
		Prompts:              c.Prompts,
		ToolsListChanged:     c.ToolsListChanged,
		ResourcesListChanged: c.ResourcesListChanged,
		PromptsListChanged:   c.PromptsListChanged,
	}
}

func mcpResourcesToViews(in []mcputil.Resource) []MCPResourceView {
	if len(in) == 0 {
		return nil
	}
	out := make([]MCPResourceView, len(in))
	for i, r := range in {
		out[i] = MCPResourceView{
			URI:         r.URI,
			Name:        r.Name,
			Description: r.Description,
			MIMEType:    r.MIMEType,
			Size:        r.Size,
		}
	}
	return out
}

func mcpResourceTemplatesToViews(in []mcputil.ResourceTemplate) []MCPResourceTemplateView {
	if len(in) == 0 {
		return nil
	}
	out := make([]MCPResourceTemplateView, len(in))
	for i, rt := range in {
		out[i] = MCPResourceTemplateView{
			URITemplate: rt.URITemplate,
			Name:        rt.Name,
			Description: rt.Description,
			MIMEType:    rt.MIMEType,
		}
	}
	return out
}

func mcpPromptsToViews(in []mcputil.Prompt) []MCPPromptView {
	if len(in) == 0 {
		return nil
	}
	out := make([]MCPPromptView, len(in))
	for i, p := range in {
		var args []MCPPromptArgumentView
		if len(p.Arguments) > 0 {
			args = make([]MCPPromptArgumentView, len(p.Arguments))
			for j, a := range p.Arguments {
				args[j] = MCPPromptArgumentView{
					Name:        a.Name,
					Description: a.Description,
					Required:    a.Required,
				}
			}
		}
		out[i] = MCPPromptView{
			Name:        p.Name,
			Description: p.Description,
			Arguments:   args,
		}
	}
	return out
}

func mcpResourceReadToView(serverID, uri string, r mcputil.ResourceReadResult) MCPResourceReadResult {
	contents := make([]MCPResourceContentView, len(r.Contents))
	for i, c := range r.Contents {
		contents[i] = MCPResourceContentView{
			URI:         c.URI,
			MIMEType:    c.MIMEType,
			Text:        c.Text,
			BlobSummary: c.BlobSummary,
			Truncated:   c.Truncated,
		}
	}
	return MCPResourceReadResult{
		ServerID:  serverID,
		URI:       uri,
		Contents:  contents,
		Text:      r.Text,
		Truncated: r.Truncated,
	}
}

func mcpPromptGetToView(serverID, name string, r mcputil.PromptResult) MCPPromptGetResult {
	msgs := make([]MCPPromptMessageView, len(r.Messages))
	for i, m := range r.Messages {
		view := MCPPromptMessageView{
			Role:      m.Role,
			Text:      m.Text,
			Truncated: m.Truncated,
		}
		if m.EmbeddedResource != nil {
			view.EmbeddedResource = &MCPPromptEmbeddedResourceView{
				URI:         m.EmbeddedResource.URI,
				MIMEType:    m.EmbeddedResource.MIMEType,
				Text:        m.EmbeddedResource.Text,
				BlobSummary: m.EmbeddedResource.BlobSummary,
				Truncated:   m.EmbeddedResource.Truncated,
			}
		}
		msgs[i] = view
	}
	return MCPPromptGetResult{
		ServerID:    serverID,
		Name:        name,
		Description: r.Description,
		Messages:    msgs,
		Text:        r.Text,
		Truncated:   r.Truncated,
	}
}

// --- LocalMCPClient resources & prompts ---

func (c *LocalMCPClient) GetCapabilities() MCPServerCapabilitiesView {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return mcpCapsToView(c.capabilities)
}

func (c *LocalMCPClient) GetResources() []MCPResourceView {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if len(c.resources) == 0 {
		return nil
	}
	out := make([]MCPResourceView, len(c.resources))
	copy(out, c.resources)
	return out
}

func (c *LocalMCPClient) GetResourceTemplates() []MCPResourceTemplateView {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if len(c.resourceTemplates) == 0 {
		return nil
	}
	out := make([]MCPResourceTemplateView, len(c.resourceTemplates))
	copy(out, c.resourceTemplates)
	return out
}

func (c *LocalMCPClient) GetPrompts() []MCPPromptView {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if len(c.prompts) == 0 {
		return nil
	}
	out := make([]MCPPromptView, len(c.prompts))
	copy(out, c.prompts)
	return out
}

// DiscoverResourcesContext calls resources/list with cursor pagination and
// caches the result. Unsupported servers or -32601 degrade gracefully to nil.
func (c *LocalMCPClient) DiscoverResourcesContext(ctx context.Context) ([]MCPResourceView, error) {
	c.stateMu.RLock()
	supported := c.capabilities.Resources
	c.stateMu.RUnlock()
	if !supported {
		return nil, nil
	}
	var all []mcputil.Resource
	seenURIs := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]interface{}{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.sendRequestContext(ctx, "resources/list", params)
		if err != nil {
			if mcputil.IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		items, err := mcputil.ParseResourcesList(raw)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seenURIs[item.URI] {
				continue
			}
			seenURIs[item.URI] = true
			all = append(all, item)
		}
		next := mcputil.NextCursor(raw)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP resources/list returned repeated cursor %q", next)
		}
		if page+1 >= mcputil.DefaultClientMaxToolPages {
			return nil, fmt.Errorf("MCP resources/list exceeded %d page limit", mcputil.DefaultClientMaxToolPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	views := mcpResourcesToViews(all)
	c.stateMu.Lock()
	c.resources = views
	c.stateMu.Unlock()
	return views, nil
}

// DiscoverResourceTemplatesContext calls resources/templates/list with cursor
// pagination and caches the result.
func (c *LocalMCPClient) DiscoverResourceTemplatesContext(ctx context.Context) ([]MCPResourceTemplateView, error) {
	c.stateMu.RLock()
	supported := c.capabilities.Resources
	c.stateMu.RUnlock()
	if !supported {
		return nil, nil
	}
	var all []mcputil.ResourceTemplate
	seen := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]interface{}{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.sendRequestContext(ctx, "resources/templates/list", params)
		if err != nil {
			if mcputil.IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		items, err := mcputil.ParseResourceTemplatesList(raw)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seen[item.URITemplate] {
				continue
			}
			seen[item.URITemplate] = true
			all = append(all, item)
		}
		next := mcputil.NextCursor(raw)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP resources/templates/list returned repeated cursor %q", next)
		}
		if page+1 >= mcputil.DefaultClientMaxToolPages {
			return nil, fmt.Errorf("MCP resources/templates/list exceeded %d page limit", mcputil.DefaultClientMaxToolPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	views := mcpResourceTemplatesToViews(all)
	c.stateMu.Lock()
	c.resourceTemplates = views
	c.stateMu.Unlock()
	return views, nil
}

// ReadResourceContext calls resources/read on the local stdio MCP server.
func (c *LocalMCPClient) ReadResourceContext(ctx context.Context, uri string) (MCPResourceReadResult, error) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return MCPResourceReadResult{}, fmt.Errorf("mcp resource uri is required")
	}
	raw, err := c.sendRequestContext(ctx, "resources/read", map[string]interface{}{"uri": uri})
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	parsed, err := mcputil.ParseResourceReadResult(raw, mcputil.DefaultToolResultBytes)
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	return mcpResourceReadToView(c.entry.ID, uri, parsed), nil
}

// DiscoverPromptsContext calls prompts/list with cursor pagination and caches
// the result.
func (c *LocalMCPClient) DiscoverPromptsContext(ctx context.Context) ([]MCPPromptView, error) {
	c.stateMu.RLock()
	supported := c.capabilities.Prompts
	c.stateMu.RUnlock()
	if !supported {
		return nil, nil
	}
	var all []mcputil.Prompt
	seenNames := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]interface{}{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.sendRequestContext(ctx, "prompts/list", params)
		if err != nil {
			if mcputil.IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		items, err := mcputil.ParsePromptsList(raw)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seenNames[item.Name] {
				continue
			}
			seenNames[item.Name] = true
			all = append(all, item)
		}
		next := mcputil.NextCursor(raw)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP prompts/list returned repeated cursor %q", next)
		}
		if page+1 >= mcputil.DefaultClientMaxToolPages {
			return nil, fmt.Errorf("MCP prompts/list exceeded %d page limit", mcputil.DefaultClientMaxToolPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	views := mcpPromptsToViews(all)
	c.stateMu.Lock()
	c.prompts = views
	c.stateMu.Unlock()
	return views, nil
}

// GetPromptContext calls prompts/get on the local stdio MCP server.
func (c *LocalMCPClient) GetPromptContext(ctx context.Context, name string, args map[string]string) (MCPPromptGetResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return MCPPromptGetResult{}, fmt.Errorf("mcp prompt name is required")
	}
	params := map[string]interface{}{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	raw, err := c.sendRequestContext(ctx, "prompts/get", params)
	if err != nil {
		return MCPPromptGetResult{}, err
	}
	parsed, err := mcputil.ParsePromptGetResult(raw, mcputil.DefaultToolResultBytes)
	if err != nil {
		return MCPPromptGetResult{}, err
	}
	return mcpPromptGetToView(c.entry.ID, name, parsed), nil
}

// --- LocalMCPManager resources & prompts ---

// discoverOptionalCapabilities runs best-effort resources/prompts discovery
// after tools/list succeeds. Failures never mark the server unhealthy or fail
// startup synchronization.
func (m *LocalMCPManager) discoverOptionalCapabilities(ctx context.Context, client *LocalMCPClient) {
	if client == nil {
		return
	}
	caps := client.GetCapabilities()
	if caps.Resources {
		if _, err := client.DiscoverResourcesContext(ctx); err != nil {
			log.Printf("[LocalMCP] optional resources/list for %s skipped: %v", client.entry.Name, err)
		}
		if _, err := client.DiscoverResourceTemplatesContext(ctx); err != nil {
			log.Printf("[LocalMCP] optional resources/templates/list for %s skipped: %v", client.entry.Name, err)
		}
	}
	if caps.Prompts {
		if _, err := client.DiscoverPromptsContext(ctx); err != nil {
			log.Printf("[LocalMCP] optional prompts/list for %s skipped: %v", client.entry.Name, err)
		}
	}
}

func (m *LocalMCPManager) getRunningSharedClient(serverID string) *LocalMCPClient {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	client := m.clients[serverID]
	m.mu.RUnlock()
	if client == nil || !client.IsRunning() {
		return nil
	}
	return client
}

func (m *LocalMCPManager) ensureClientForOwner(ownerID, serverID string) (*LocalMCPClient, error) {
	ownerID = strings.TrimSpace(ownerID)
	if m.registry != nil && m.registry.app != nil {
		if blocked, reason := m.registry.app.mcpRuntimeSyncGate(serverID); blocked {
			return nil, fmt.Errorf("local MCP runtime for %q is not ready: %s", strings.TrimSpace(serverID), reason)
		}
	}
	if ownerID != "" {
		return m.clientForOwner(serverID, ownerID)
	}
	if client := m.getRunningSharedClient(serverID); client != nil {
		return client, nil
	}
	return m.startSharedClient(serverID)
}

func (m *LocalMCPManager) GetServerTools(serverID string) []MCPToolView {
	if client := m.getRunningSharedClient(serverID); client != nil {
		return client.GetTools()
	}
	return nil
}

func (m *LocalMCPManager) GetServerCapabilities(serverID string) MCPServerCapabilitiesView {
	if client := m.getRunningSharedClient(serverID); client != nil {
		return client.GetCapabilities()
	}
	return MCPServerCapabilitiesView{}
}

func (m *LocalMCPManager) GetServerResources(serverID string) ([]MCPResourceView, []MCPResourceTemplateView) {
	if client := m.getRunningSharedClient(serverID); client != nil {
		return client.GetResources(), client.GetResourceTemplates()
	}
	return nil, nil
}

func (m *LocalMCPManager) GetServerPrompts(serverID string) []MCPPromptView {
	if client := m.getRunningSharedClient(serverID); client != nil {
		return client.GetPrompts()
	}
	return nil
}

func (m *LocalMCPManager) ReadResource(serverID, uri string) (MCPResourceReadResult, error) {
	return m.ReadResourceForOwner("", serverID, uri)
}

func (m *LocalMCPManager) ReadResourceForOwner(ownerID, serverID, uri string) (MCPResourceReadResult, error) {
	client, err := m.ensureClientForOwner(ownerID, serverID)
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultMCPReadPromptTimeout)
	defer cancel()
	return client.ReadResourceContext(ctx, uri)
}

func (m *LocalMCPManager) GetPrompt(serverID, name string, args map[string]string) (MCPPromptGetResult, error) {
	return m.GetPromptForOwner("", serverID, name, args)
}

func (m *LocalMCPManager) GetPromptForOwner(ownerID, serverID, name string, args map[string]string) (MCPPromptGetResult, error) {
	client, err := m.ensureClientForOwner(ownerID, serverID)
	if err != nil {
		return MCPPromptGetResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultMCPReadPromptTimeout)
	defer cancel()
	return client.GetPromptContext(ctx, name, args)
}

// --- Remote MCPRegistry resources & prompts ---

func (r *MCPRegistry) setServerCapabilities(serverID string, caps mcputil.ServerCapabilities) {
	r.mu.Lock()
	if r.capabilitiesCache == nil {
		r.capabilitiesCache = make(map[string]mcputil.ServerCapabilities)
	}
	r.capabilitiesCache[serverID] = caps
	r.mu.Unlock()
}

func (r *MCPRegistry) getServerCapabilities(serverID string) mcputil.ServerCapabilities {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.capabilitiesCache == nil {
		return mcputil.ServerCapabilities{}
	}
	return r.capabilitiesCache[serverID]
}

// refreshOptionalCapabilities performs best-effort resources/prompts discovery
// for a remote server after tools/list succeeds. Errors never affect health.
func (r *MCPRegistry) refreshOptionalCapabilities(ctx context.Context, target *corelib.MCPServerEntry) {
	if r == nil || target == nil {
		return
	}
	caps := r.getServerCapabilities(target.ID)
	if caps.Resources {
		if resources, err := r.fetchRemoteResources(ctx, target); err == nil {
			r.mu.Lock()
			if r.resourcesCache == nil {
				r.resourcesCache = make(map[string][]MCPResourceView)
			}
			r.resourcesCache[target.ID] = resources
			r.mu.Unlock()
		} else {
			log.Printf("[MCPRegistry] optional resources/list for %s skipped: %v", target.ID, err)
		}
		if templates, err := r.fetchRemoteResourceTemplates(ctx, target); err == nil {
			r.mu.Lock()
			if r.resourceTemplatesCache == nil {
				r.resourceTemplatesCache = make(map[string][]MCPResourceTemplateView)
			}
			r.resourceTemplatesCache[target.ID] = templates
			r.mu.Unlock()
		} else {
			log.Printf("[MCPRegistry] optional resources/templates/list for %s skipped: %v", target.ID, err)
		}
	}
	if caps.Prompts {
		if prompts, err := r.fetchRemotePrompts(ctx, target); err == nil {
			r.mu.Lock()
			if r.promptsCache == nil {
				r.promptsCache = make(map[string][]MCPPromptView)
			}
			r.promptsCache[target.ID] = prompts
			r.mu.Unlock()
		} else {
			log.Printf("[MCPRegistry] optional prompts/list for %s skipped: %v", target.ID, err)
		}
	}
}

func remoteJSONRPCError(payload []byte) error {
	var env struct {
		Error *mcputil.JSONRPCProtocolError `json:"error"`
	}
	if err := json.Unmarshal(payload, &env); err == nil && env.Error != nil {
		return env.Error
	}
	return nil
}

func (r *MCPRegistry) fetchRemoteResources(ctx context.Context, target *corelib.MCPServerEntry) ([]MCPResourceView, error) {
	var all []mcputil.Resource
	seenURIs := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]interface{}{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		reqBody := mcputil.NewJSONRPCRequest(page+10, "resources/list", params)
		payload, err := r.doMCPRoundTripContext(ctx, target, reqBody)
		if err != nil {
			if mcputil.IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		if rpcErr := remoteJSONRPCError(payload); rpcErr != nil {
			if mcputil.IsMethodNotFound(rpcErr) {
				return nil, nil
			}
			return nil, rpcErr
		}
		items, err := mcputil.ParseResourcesList(payload)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seenURIs[item.URI] {
				continue
			}
			seenURIs[item.URI] = true
			all = append(all, item)
		}
		next := mcputil.NextCursor(payload)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP resources/list returned repeated cursor %q", next)
		}
		if page+1 >= mcputil.DefaultClientMaxToolPages {
			return nil, fmt.Errorf("MCP resources/list exceeded %d page limit", mcputil.DefaultClientMaxToolPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return mcpResourcesToViews(all), nil
}

func (r *MCPRegistry) fetchRemoteResourceTemplates(ctx context.Context, target *corelib.MCPServerEntry) ([]MCPResourceTemplateView, error) {
	var all []mcputil.ResourceTemplate
	seen := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]interface{}{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		reqBody := mcputil.NewJSONRPCRequest(page+30, "resources/templates/list", params)
		payload, err := r.doMCPRoundTripContext(ctx, target, reqBody)
		if err != nil {
			if mcputil.IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		if rpcErr := remoteJSONRPCError(payload); rpcErr != nil {
			if mcputil.IsMethodNotFound(rpcErr) {
				return nil, nil
			}
			return nil, rpcErr
		}
		items, err := mcputil.ParseResourceTemplatesList(payload)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seen[item.URITemplate] {
				continue
			}
			seen[item.URITemplate] = true
			all = append(all, item)
		}
		next := mcputil.NextCursor(payload)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP resources/templates/list returned repeated cursor %q", next)
		}
		if page+1 >= mcputil.DefaultClientMaxToolPages {
			return nil, fmt.Errorf("MCP resources/templates/list exceeded %d page limit", mcputil.DefaultClientMaxToolPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return mcpResourceTemplatesToViews(all), nil
}

func (r *MCPRegistry) fetchRemotePrompts(ctx context.Context, target *corelib.MCPServerEntry) ([]MCPPromptView, error) {
	var all []mcputil.Prompt
	seenNames := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]interface{}{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		reqBody := mcputil.NewJSONRPCRequest(page+50, "prompts/list", params)
		payload, err := r.doMCPRoundTripContext(ctx, target, reqBody)
		if err != nil {
			if mcputil.IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		if rpcErr := remoteJSONRPCError(payload); rpcErr != nil {
			if mcputil.IsMethodNotFound(rpcErr) {
				return nil, nil
			}
			return nil, rpcErr
		}
		items, err := mcputil.ParsePromptsList(payload)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seenNames[item.Name] {
				continue
			}
			seenNames[item.Name] = true
			all = append(all, item)
		}
		next := mcputil.NextCursor(payload)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP prompts/list returned repeated cursor %q", next)
		}
		if page+1 >= mcputil.DefaultClientMaxToolPages {
			return nil, fmt.Errorf("MCP prompts/list exceeded %d page limit", mcputil.DefaultClientMaxToolPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return mcpPromptsToViews(all), nil
}

func (r *MCPRegistry) ReadResource(serverID, uri string) (MCPResourceReadResult, error) {
	return r.ReadResourceForOwner("", serverID, uri)
}

func (r *MCPRegistry) ReadResourceForOwner(ownerID, serverID, uri string) (MCPResourceReadResult, error) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return MCPResourceReadResult{}, fmt.Errorf("mcp resource uri is required")
	}
	if r.app != nil {
		if blocked, reason := r.app.mcpRuntimeSyncGate(serverID); blocked {
			return MCPResourceReadResult{}, fmt.Errorf("MCP runtime for %q is not ready: %s", strings.TrimSpace(serverID), reason)
		}
	}
	target, err := r.findServer(serverID)
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultMCPReadPromptTimeout)
	defer cancel()
	if err := r.ensureSessionContext(ctx, target, ownerID); err != nil {
		return MCPResourceReadResult{}, err
	}
	reqBody := mcputil.NewJSONRPCRequest(1, "resources/read", map[string]interface{}{"uri": uri})
	payload, err := r.doMCPRoundTripContext(ctx, target, reqBody, ownerID)
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	if rpcErr := remoteJSONRPCError(payload); rpcErr != nil {
		return MCPResourceReadResult{}, rpcErr
	}
	parsed, err := mcputil.ParseResourceReadResult(payload, mcputil.DefaultToolResultBytes)
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	return mcpResourceReadToView(target.ID, uri, parsed), nil
}

func (r *MCPRegistry) GetPrompt(serverID, name string, args map[string]string) (MCPPromptGetResult, error) {
	return r.GetPromptForOwner("", serverID, name, args)
}

func (r *MCPRegistry) GetPromptForOwner(ownerID, serverID, name string, args map[string]string) (MCPPromptGetResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return MCPPromptGetResult{}, fmt.Errorf("mcp prompt name is required")
	}
	if r.app != nil {
		if blocked, reason := r.app.mcpRuntimeSyncGate(serverID); blocked {
			return MCPPromptGetResult{}, fmt.Errorf("MCP runtime for %q is not ready: %s", strings.TrimSpace(serverID), reason)
		}
	}
	target, err := r.findServer(serverID)
	if err != nil {
		return MCPPromptGetResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultMCPReadPromptTimeout)
	defer cancel()
	if err := r.ensureSessionContext(ctx, target, ownerID); err != nil {
		return MCPPromptGetResult{}, err
	}
	params := map[string]interface{}{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	reqBody := mcputil.NewJSONRPCRequest(1, "prompts/get", params)
	payload, err := r.doMCPRoundTripContext(ctx, target, reqBody, ownerID)
	if err != nil {
		return MCPPromptGetResult{}, err
	}
	if rpcErr := remoteJSONRPCError(payload); rpcErr != nil {
		return MCPPromptGetResult{}, rpcErr
	}
	parsed, err := mcputil.ParsePromptGetResult(payload, mcputil.DefaultToolResultBytes)
	if err != nil {
		return MCPPromptGetResult{}, err
	}
	return mcpPromptGetToView(target.ID, name, parsed), nil
}

// --- Wails bindings for Tools, Resources, and Prompts ---

// ListMCPTools returns the cached tools for a local or remote MCP server (Wails binding).
func (a *App) ListMCPTools(serverID string) ([]MCPToolView, error) {
	id, isLocal, err := a.resolveMCPServerRef(serverID)
	if err != nil {
		return nil, err
	}
	if isLocal {
		if a.localMCPManager == nil {
			return nil, nil
		}
		return a.localMCPManager.GetServerTools(id), nil
	}
	if a.mcpRegistry == nil {
		return nil, nil
	}
	a.mcpRegistry.mu.RLock()
	tools := cloneSlice(a.mcpRegistry.toolsCache[id])
	a.mcpRegistry.mu.RUnlock()
	return tools, nil
}

// ListMCPResources returns static resources and URI templates for one MCP server (Wails binding).
func (a *App) ListMCPResources(serverID string) (MCPServerResourcesPayload, error) {
	id, isLocal, err := a.resolveMCPServerRef(serverID)
	if err != nil {
		return MCPServerResourcesPayload{}, err
	}
	if isLocal {
		if a.localMCPManager == nil {
			return MCPServerResourcesPayload{ServerID: id}, nil
		}
		res, tmpl := a.localMCPManager.GetServerResources(id)
		return MCPServerResourcesPayload{
			ServerID:          id,
			Resources:         res,
			ResourceTemplates: tmpl,
		}, nil
	}
	if a.mcpRegistry == nil {
		return MCPServerResourcesPayload{ServerID: id}, nil
	}
	a.mcpRegistry.mu.RLock()
	res := cloneSlice(a.mcpRegistry.resourcesCache[id])
	tmpl := cloneSlice(a.mcpRegistry.resourceTemplatesCache[id])
	a.mcpRegistry.mu.RUnlock()
	return MCPServerResourcesPayload{
		ServerID:          id,
		Resources:         res,
		ResourceTemplates: tmpl,
	}, nil
}

// ListAllMCPResources returns aggregated resources across all running local
// and healthy remote MCP servers (Wails binding).
func (a *App) ListAllMCPResources() []MCPServerResourceEntry {
	var out []MCPServerResourceEntry
	if a.mcpRegistry == nil {
		return out
	}
	a.ensureLocalMCPManager()
	if a.localMCPManager != nil {
		for _, entry := range a.mcpRegistry.ListLocalServers() {
			if entry.Disabled || !a.localMCPManager.IsRunning(entry.ID) {
				continue
			}
			res, tmpl := a.localMCPManager.GetServerResources(entry.ID)
			if len(res) == 0 && len(tmpl) == 0 {
				continue
			}
			out = append(out, MCPServerResourceEntry{
				ServerID:          entry.ID,
				ServerName:        entry.Name,
				Source:            "local",
				Resources:         res,
				ResourceTemplates: tmpl,
			})
		}
	}
	for _, srv := range a.mcpRegistry.ListServers() {
		if len(srv.Resources) == 0 && len(srv.ResourceTemplates) == 0 {
			continue
		}
		out = append(out, MCPServerResourceEntry{
			ServerID:          srv.ID,
			ServerName:        srv.Name,
			Source:            "remote",
			Resources:         srv.Resources,
			ResourceTemplates: srv.ResourceTemplates,
		})
	}
	return out
}

// ReadMCPResource reads a single resource URI from a local or remote MCP server (Wails binding).
func (a *App) ReadMCPResource(serverID, uri string) (MCPResourceReadResult, error) {
	id, isLocal, err := a.resolveMCPServerRef(serverID)
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	if isLocal {
		if a.localMCPManager == nil {
			return MCPResourceReadResult{}, fmt.Errorf("local MCP manager is not initialized")
		}
		return a.localMCPManager.ReadResource(id, uri)
	}
	if a.mcpRegistry == nil {
		return MCPResourceReadResult{}, fmt.Errorf("MCP registry is not initialized")
	}
	return a.mcpRegistry.ReadResource(id, uri)
}

// ListMCPPrompts returns prompt templates for one local or remote MCP server (Wails binding).
func (a *App) ListMCPPrompts(serverID string) ([]MCPPromptView, error) {
	id, isLocal, err := a.resolveMCPServerRef(serverID)
	if err != nil {
		return nil, err
	}
	if isLocal {
		if a.localMCPManager == nil {
			return nil, nil
		}
		return a.localMCPManager.GetServerPrompts(id), nil
	}
	if a.mcpRegistry == nil {
		return nil, nil
	}
	a.mcpRegistry.mu.RLock()
	prompts := cloneSlice(a.mcpRegistry.promptsCache[id])
	a.mcpRegistry.mu.RUnlock()
	return prompts, nil
}

// ListAllMCPPrompts returns aggregated prompts across all running local and
// healthy remote MCP servers (Wails binding).
func (a *App) ListAllMCPPrompts() []MCPServerPromptEntry {
	var out []MCPServerPromptEntry
	if a.mcpRegistry == nil {
		return out
	}
	a.ensureLocalMCPManager()
	if a.localMCPManager != nil {
		for _, entry := range a.mcpRegistry.ListLocalServers() {
			if entry.Disabled || !a.localMCPManager.IsRunning(entry.ID) {
				continue
			}
			prompts := a.localMCPManager.GetServerPrompts(entry.ID)
			if len(prompts) == 0 {
				continue
			}
			out = append(out, MCPServerPromptEntry{
				ServerID:   entry.ID,
				ServerName: entry.Name,
				Source:     "local",
				Prompts:    prompts,
			})
		}
	}
	for _, srv := range a.mcpRegistry.ListServers() {
		if len(srv.Prompts) == 0 {
			continue
		}
		out = append(out, MCPServerPromptEntry{
			ServerID:   srv.ID,
			ServerName: srv.Name,
			Source:     "remote",
			Prompts:    srv.Prompts,
		})
	}
	return out
}

// GetMCPPrompt expands a named MCP prompt with optional arguments (Wails binding).
func (a *App) GetMCPPrompt(serverID, name string, args map[string]string) (MCPPromptGetResult, error) {
	id, isLocal, err := a.resolveMCPServerRef(serverID)
	if err != nil {
		return MCPPromptGetResult{}, err
	}
	if isLocal {
		if a.localMCPManager == nil {
			return MCPPromptGetResult{}, fmt.Errorf("local MCP manager is not initialized")
		}
		return a.localMCPManager.GetPrompt(id, name, args)
	}
	if a.mcpRegistry == nil {
		return MCPPromptGetResult{}, fmt.Errorf("MCP registry is not initialized")
	}
	return a.mcpRegistry.GetPrompt(id, name, args)
}
