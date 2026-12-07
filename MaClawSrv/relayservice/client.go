package relayservice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// DesktopClient posts relay ops through the desktop API.
//
// The desktop API trusts the tenant and the user in the body: the token
// belongs to the srv, not to a person.
type DesktopClient struct {
	BaseURL string
	Token   string
	Timeout time.Duration
	Client  *http.Client
}

// Post sends one op to the desktop entry.
func (c *DesktopClient) Post(ctx context.Context, op string, body map[string]any) (localrelay.Reply, error) {
	return PostHub(ctx, PostOptions{
		BaseURL: c.BaseURL,
		Token:   c.Token,
		Timeout: c.Timeout,
		Client:  c.Client,
	}, "", op, body)
}

// CloudAgentClient posts relay ops through the cloud agent entry.
//
// The entry takes the instance id in the path and the srv admin secret in
// the header. Hub resolves the tenant and the owner from the instance, so
// the body never carries them: a cloud agent cannot reach another
// person's computer by naming one.
type CloudAgentClient struct {
	BaseURL     string
	AdminSecret string
	InstanceID  string
	Timeout     time.Duration
	Client      *http.Client
}

// Post sends one op to the cloud agent entry.
func (c *CloudAgentClient) Post(ctx context.Context, op string, body map[string]any) (localrelay.Reply, error) {
	return PostHub(ctx, PostOptions{
		BaseURL:     c.BaseURL,
		AdminSecret: c.AdminSecret,
		Timeout:     c.Timeout,
		Client:      c.Client,
	}, c.InstanceID, op, body)
}

// PostOptions are the transport settings of one Hub call.
type PostOptions struct {
	// BaseURL is Hub's address.
	BaseURL string
	// Token authenticates as the desktop API.
	Token string
	// AdminSecret authenticates as the srv that owns the instance.
	AdminSecret string
	// Timeout bounds one call. Zero means twelve minutes: an approval
	// waits for the person.
	Timeout time.Duration
	// Client is the HTTP client. nil uses a default one.
	Client *http.Client
}

// PostHub posts one relay op to Hub and reads the answer.
//
// instanceID names the cloud agent entry; an empty instanceID uses the
// desktop entry. The owner fields never travel from here: the desktop
// entry needs them, and the cloud agent entry must not have them.
func PostHub(ctx context.Context, opts PostOptions, instanceID, op string, body map[string]any) (localrelay.Reply, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		return localrelay.Reply{}, fmt.Errorf("this server is not connected to Hub, so the person's computer cannot be reached")
	}
	path := "/api/v1/desktop-services/relay"
	if id := strings.TrimSpace(instanceID); id != "" {
		// The id travels in the path, so it has to be escaped: an id with
		// a slash would address another route.
		path = "/api/v1/cloud-agents/" + url.PathEscape(id) + "/relay"
	}
	payload := map[string]any{}
	for k, v := range body {
		payload[k] = v
	}
	payload["op"] = op
	raw, err := json.Marshal(payload)
	if err != nil {
		return localrelay.Reply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return localrelay.Reply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret := strings.TrimSpace(opts.AdminSecret); secret != "" {
		req.Header.Set("X-MaClaw-Admin-Secret", secret)
	} else if token := strings.TrimSpace(opts.Token); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 12 * time.Minute
	}
	hc := opts.Client
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return localrelay.Reply{}, fmt.Errorf("Hub is unreachable: %v", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return localrelay.Reply{}, fmt.Errorf("this server's Hub does not have the local relay yet (it needs the newer Hub build)")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return localrelay.Reply{}, fmt.Errorf("%s", relayRejectedMessage(answer))
	}
	var out localrelay.Reply
	if err := json.Unmarshal(answer, &out); err != nil {
		return localrelay.Reply{}, fmt.Errorf("Hub returned an unreadable relay answer")
	}
	return out, nil
}

// relayRejectedMessage turns a refusal into a line the model can read.
func relayRejectedMessage(payload []byte) string {
	var body struct {
		Code    string `json:"code"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(payload, &body)
	for _, v := range []string{body.Error, body.Message} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return "the relay request was refused"
}
