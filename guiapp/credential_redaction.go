package guiapp

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// A credential must not reach a log line or a trajectory. Both leave the
// machine: the diagnostics bundle is exported to whoever asks for it, and a
// password that lands there is a password that leaked.
//
// Two shapes are covered.
//
// A labelled credential is masked by its label: "password=…", "密码:…".
//
// A bare credential is masked by value. The user pasted the password into
// the request text ("更新 10.58.34.75 root <password> 上的…"), and no label
// marks it. Once the ssh adapter carries that password in an argument, the
// host knows the value and masks it wherever the value appears — in the
// goal, in the transcript, in the trajectory.

// credentialSecretMask replaces a masked credential value.
const credentialSecretMask = "***"

// credentialSecretMinLength is the shortest value worth masking. A shorter
// value would mask ordinary words.
const credentialSecretMinLength = 4

// credentialSecretLimit bounds the registry so a long-running process cannot
// grow it without end.
const credentialSecretLimit = 64

var (
	credentialSecretMu sync.RWMutex
	credentialSecrets  = map[string]bool{}

	// credentialLabelledPattern matches a labelled credential and keeps the
	// label: "password=secret" becomes "password=***".
	credentialLabelledPattern = regexp.MustCompile(`(?i)(password|passwd|pwd|passphrase|secret|api[_-]?key|token|密码|口令)(\s*[:=：]\s*|\s*是\s*)("[^"]*"|'[^']*'|\S+)`)
)

// rememberCredentialSecret registers a credential value the host has seen.
//
// Only values that are long enough to be a credential are registered: a
// shorter value would mask ordinary words wherever it appears.
func rememberCredentialSecret(value string) {
	value = strings.TrimSpace(value)
	if len(value) < credentialSecretMinLength {
		return
	}
	credentialSecretMu.Lock()
	defer credentialSecretMu.Unlock()
	if len(credentialSecrets) >= credentialSecretLimit {
		return
	}
	credentialSecrets[value] = true
}

// redactCredentialText masks credential values in text that is about to be
// written to a log or a trajectory.
func redactCredentialText(text string) string {
	if text == "" {
		return text
	}
	credentialSecretMu.RLock()
	secrets := make([]string, 0, len(credentialSecrets))
	for secret := range credentialSecrets {
		secrets = append(secrets, secret)
	}
	credentialSecretMu.RUnlock()
	// The longest secret first: a short secret that is a prefix of a longer
	// one must not cut the longer one in half and leave its tail visible.
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, credentialSecretMask)
	}
	return credentialLabelledPattern.ReplaceAllString(text, "${1}${2}"+credentialSecretMask)
}
