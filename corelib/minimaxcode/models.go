package minimaxcode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// ModelsEndpoint is the catalog route beside the messages root.
// The Anthropic SDK appends /v1/models to the messages base, which lands on
// .../llm/v1/models. That path is not routed: the gateway answers 503
// direct_route_not_configured. The catalog is .../mavis/api/v1/models.
func ModelsEndpoint(apiBase string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(apiBase))
	if err != nil || parsed.Hostname() == "" || parsed.User != nil {
		return "", errors.New("minimax models endpoint is empty")
	}
	if !rosterHostAllowed(parsed) {
		return "", fmt.Errorf("minimax models host %q is not a coding endpoint", parsed.Hostname())
	}
	// Path is the decoded form, so %2e%2e is a real ".." before Clean.
	cleaned := path.Clean("/" + strings.Trim(parsed.Path, "/"))
	if strings.Contains(cleaned, "\\") || strings.Contains(cleaned, "..") {
		return "", errors.New("minimax models path is outside the coding catalog")
	}
	// A /models suffix is the broken SDK route only when it still sits on
	// /llm (.../llm/v1/models). The real catalog .../v1/models stays put.
	for _, suffix := range []string{"/v1/messages", "/messages", "/v1/models", "/models"} {
		parent, ok := trimCodingPathSuffix(cleaned, suffix)
		if !ok || !strings.HasSuffix(strings.ToLower(parent), "/llm") {
			continue
		}
		cleaned = parent
		break
	}
	if parent, ok := trimCodingPathSuffix(cleaned, "/llm"); ok {
		cleaned = parent
	}
	if !strings.EqualFold(cleaned, "/mavis/api/v1") && !strings.EqualFold(cleaned, "/mavis/api/v1/models") {
		return "", errors.New("minimax models path is outside the coding catalog")
	}
	// Drop an explicit port. The bearer goes to the host's default HTTPS
	// port; a non-443 port on the same name is not the coding catalog.
	parsed.Host = parsed.Hostname()
	parsed.Path = "/mavis/api/v1/models"
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func trimCodingPathSuffix(cleaned, suffix string) (string, bool) {
	if len(cleaned) <= len(suffix) || !strings.EqualFold(cleaned[len(cleaned)-len(suffix):], suffix) {
		return cleaned, false
	}
	parent := strings.TrimRight(cleaned[:len(cleaned)-len(suffix)], "/")
	if parent == "" {
		return cleaned, false
	}
	return parent, true
}

// CatalogModel is one id from the MiniMax Code roster.
type CatalogModel struct {
	ID   string
	Name string
}

// RosterError is a non-2xx catalog response. The catalog route is not a
// login oracle: 401 and 403 are the same kind of miss as 503. Unrouted is
// set when the body is direct_route_not_configured, so logs can tell a
// missing route from any other rejection. The grant itself is checked by
// the token refresh, not by this response.
type RosterError struct {
	Status   int
	Unrouted bool
}

func (e *RosterError) Error() string {
	if e == nil {
		return "HTTP 0"
	}
	if e.Unrouted {
		return fmt.Sprintf("HTTP %d direct_route_not_configured", e.Status)
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// ListModels reads the catalog beside the messages root.
// The access token is sent only to the MiniMax Code agent host, as
// Authorization: Bearer. Redirects are not followed.
func ListModels(ctx context.Context, apiBase, accessToken string, client *http.Client) ([]CatalogModel, error) {
	endpoint, err := ModelsEndpoint(apiBase)
	if err != nil {
		return nil, err
	}
	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return nil, errors.New("access token is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := rosterHTTPClient(client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &RosterError{
			Status:   resp.StatusCode,
			Unrouted: bytes.Contains(body, []byte("direct_route_not_configured")),
		}
	}
	models, err := parseModelRoster(body)
	if err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return nil, errors.New("model roster was empty")
	}
	return models, nil
}

func rosterHostAllowed(parsed *url.URL) bool {
	if parsed == nil || !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "agent.minimax.cn", "agent.minimax.io":
		return true
	default:
		return false
	}
}

func rosterHTTPClient(base *http.Client) *http.Client {
	// ErrUseLastResponse keeps the bearer token on the first host.
	cloned := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	if base == nil {
		return cloned
	}
	cloned.Timeout = base.Timeout
	cloned.Transport = base.Transport
	return cloned
}

func parseModelRoster(body []byte) ([]CatalogModel, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	nodes := rosterNodes(root)
	out := make([]CatalogModel, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		model, ok := catalogModelFromNode(node)
		if !ok {
			continue
		}
		key := strings.ToLower(model.ID)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, model)
	}
	return out, nil
}

func rosterNodes(root any) []any {
	switch value := root.(type) {
	case []any:
		return value
	case map[string]any:
		var empty []any
		for _, key := range []string{"data", "models", "model_list", "items"} {
			child, ok := value[key]
			if !ok {
				continue
			}
			if list, ok := child.([]any); ok {
				if len(list) > 0 {
					return list
				}
				if empty == nil {
					empty = list
				}
				continue
			}
			if nested, ok := child.(map[string]any); ok {
				if list := rosterNodes(nested); len(list) > 0 {
					return list
				}
			}
		}
		return empty
	default:
		return nil
	}
}

func catalogModelFromNode(node any) (CatalogModel, bool) {
	switch value := node.(type) {
	case string:
		id, ok := catalogModelID(value)
		if !ok {
			return CatalogModel{}, false
		}
		return CatalogModel{ID: id, Name: id}, true
	case map[string]any:
		id, ok := catalogModelID(firstString(value, "id", "model", "model_id", "name"))
		if !ok {
			return CatalogModel{}, false
		}
		name := catalogModelName(firstString(value, "display_name", "displayName", "name"), id)
		return CatalogModel{ID: id, Name: name}, true
	default:
		return CatalogModel{}, false
	}
}

func catalogModelID(raw string) (string, bool) {
	id := strings.TrimSpace(raw)
	if len(id) < 8 || len(id) > 80 || !strings.Contains(strings.ToLower(id), "minimax") {
		return "", false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '.', r == '_', r == ':':
		default:
			return "", false
		}
	}
	return id, true
}

func catalogModelName(raw, id string) string {
	name := strings.TrimSpace(raw)
	if name == "" || strings.EqualFold(name, id) {
		return id
	}
	runes := []rune(name)
	if len(runes) > 40 || strings.ContainsAny(name, "\r\n") {
		return id
	}
	return name
}

func firstString(payload map[string]any, keys ...string) string {
	for _, key := range keys {
		if text := stringField(payload, key); text != "" {
			return text
		}
	}
	return ""
}
