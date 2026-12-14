package acpagent

import (
	"sort"
	"strings"
)

// redactedCredentialPlaceholder replaces configured credentials in errors and
// diagnostics. The operator still sees that a credential was involved, never
// its value.
const redactedCredentialPlaceholder = "[redacted]"

// minRedactableSecretLength keeps tiny environment values ("1", "on") from
// rewriting ordinary error text.
const minRedactableSecretLength = 4

// runnerSecrets collects the credential values configured for one turn.
//
// The tcp token, the authenticate credential, string values of AuthParams and
// the extra agent environment are all candidates: any of them may be echoed
// back by an agent error message.
func runnerSecrets(cfg RunnerConfig) []string {
	seen := map[string]struct{}{}
	var secrets []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if len(value) < minRedactableSecretLength {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		secrets = append(secrets, value)
	}
	add(cfg.Token)
	add(cfg.AuthToken)
	for _, value := range cfg.AuthParams {
		if text, ok := value.(string); ok {
			add(text)
		}
	}
	for _, value := range cfg.Env {
		add(value)
	}
	// Longest first so a secret that contains another one is replaced as a
	// whole instead of leaving a tail behind.
	sort.Slice(secrets, func(i, j int) bool {
		if len(secrets[i]) != len(secrets[j]) {
			return len(secrets[i]) > len(secrets[j])
		}
		return secrets[i] < secrets[j]
	})
	return secrets
}

// redactCredentialText replaces every configured secret in text.
func redactCredentialText(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, redactedCredentialPlaceholder)
	}
	return text
}

// redactedError keeps the error chain (errors.As still finds *RPCError while
// the message carries no configured credential).
type redactedError struct {
	message string
	err     error
}

func (e *redactedError) Error() string { return e.message }
func (e *redactedError) Unwrap() error { return e.err }

// redactError returns err with configured credentials removed from its
// message. An error that carries no secret is returned untouched so existing
// wrapping stays identical.
func redactError(err error, secrets []string) error {
	if err == nil || len(secrets) == 0 {
		return err
	}
	message := redactCredentialText(err.Error(), secrets)
	if message == err.Error() {
		return err
	}
	return &redactedError{message: message, err: err}
}
