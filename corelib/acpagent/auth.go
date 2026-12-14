package acpagent

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// maxAuthAttempts bounds the authenticate calls of one delegated turn.
//
// An agent may scope its credential to a session, so one handshake after a
// refused session is enough. More attempts would only repeat a credential
// the agent already refused.
const maxAuthAttempts = 2

// authCredentialParam is the params key that carries the credential when the
// operator did not replace the whole params object.
const authCredentialParam = "apiKey"

// acpAuth drives the ACP authenticate handshake for one delegated turn.
//
// An agent that needs a credential refuses session/new with an
// authentication error until the client authenticates. The agent advertises
// the methods it accepts in the initialize result, so the client can report
// what the operator may choose instead of failing with a bare RPC error.
type acpAuth struct {
	client *Client
	cfg    RunnerConfig

	// advertised holds the method ids the agent offered.
	advertised []string
	// attempts counts the authenticate calls that were sent.
	attempts int
	// lastOK reports whether the most recent authenticate call succeeded.
	lastOK bool
	// lastErr holds the most recent authenticate failure.
	lastErr error
}

// newACPAuth reads the advertised methods from the initialize result.
func newACPAuth(client *Client, cfg RunnerConfig, advertised []string) *acpAuth {
	return &acpAuth{client: client, cfg: cfg, advertised: advertised}
}

// configured reports whether the operator picked an authentication method.
func (a *acpAuth) configured() bool {
	return a != nil && strings.TrimSpace(a.cfg.AuthMethod) != ""
}

// methods returns the method ids the agent offered.
func (a *acpAuth) methods() []string {
	if a == nil {
		return nil
	}
	return a.advertised
}

// required reports whether the agent asked for authentication.
//
// The ACP agents that need a credential answer with an error that names the
// problem ("Authentication required"), so the message is the signal. The
// JSON-RPC code alone is not decisive: -32000 carries every server error an
// agent has no dedicated code for.
func (a *acpAuth) required(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, needle := range []string{
		"authentication required",
		"authentication failed",
		"auth required",
		"not authenticated",
		"unauthenticated",
		"unauthorized",
		"please authenticate",
	} {
		if strings.Contains(message, needle) {
			return true
		}
	}
	return false
}

// authenticate sends the authenticate request and reports whether it worked.
//
// A failure is kept instead of returned: an agent that advertises methods it
// does not require must still be usable without a credential, so the caller
// only reports the failure when the session itself is refused.
func (a *acpAuth) authenticate(ctx context.Context) bool {
	if a == nil || a.client == nil {
		return false
	}
	if a.attempts >= maxAuthAttempts {
		return false
	}
	a.attempts++
	method := strings.TrimSpace(a.cfg.AuthMethod)
	if method == "" {
		a.lastErr = errors.New("no authentication method is configured")
		a.lastOK = false
		return false
	}
	params := make(map[string]any, len(a.cfg.AuthParams)+2)
	for key, value := range a.cfg.AuthParams {
		params[key] = value
	}
	if _, ok := params["methodId"]; !ok {
		params["methodId"] = method
	}
	if token := strings.TrimSpace(a.cfg.AuthToken); token != "" {
		if _, ok := params[authCredentialParam]; !ok {
			params[authCredentialParam] = token
		}
	}
	callCtx := ctx
	if callCtx == nil {
		callCtx = context.Background()
	}
	authCtx, cancel := context.WithTimeout(callCtx, 60*time.Second)
	defer cancel()
	if _, err := a.client.Authenticate(authCtx, method, params); err != nil {
		a.lastErr = err
		a.lastOK = false
		return false
	}
	a.lastErr = nil
	a.lastOK = true
	return true
}

// failure explains what the operator must do when the agent refuses a
// session because it is not authenticated.
func (a *acpAuth) failure(err error) error {
	methods := strings.Join(a.advertised, ", ")
	if methods == "" {
		methods = "the agent advertised none"
	}
	var b strings.Builder
	b.WriteString("acpagent: the external agent requires authentication (methods: ")
	b.WriteString(methods)
	b.WriteString(")")
	secrets := runnerSecrets(a.cfg)
	configured := strings.TrimSpace(a.cfg.AuthMethod)
	switch {
	case configured == "":
		b.WriteString("; set acp_agent_auth_method with a credential (prefer acp_agent_env), or sign in on the agent side first")
	case len(a.advertised) > 0 && !containsMethod(a.advertised, configured):
		b.WriteString("; the configured method ")
		b.WriteString(configured)
		b.WriteString(" is not one of the advertised methods")
	case a.lastErr != nil:
		b.WriteString("; authentication failed: ")
		b.WriteString(redactCredentialText(a.lastErr.Error(), secrets))
	}
	if err != nil {
		b.WriteString("; agent error: ")
		b.WriteString(redactCredentialText(err.Error(), secrets))
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) {
			b.WriteString(" (code ")
			b.WriteString(strconv.Itoa(rpcErr.Code))
			b.WriteString(")")
		}
	}
	return errors.New(b.String())
}

// containsMethod reports whether the list carries the method id.
func containsMethod(methods []string, method string) bool {
	for _, candidate := range methods {
		if strings.EqualFold(candidate, method) {
			return true
		}
	}
	return false
}
