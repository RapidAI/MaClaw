package guiapp

import (
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// A credential must not reach a log line or a trajectory. Both leave the
// machine: the diagnostics bundle is exported to whoever asks for it, and a
// password that lands there is a password that leaked.
//
// Five shapes are covered.
//
// A labelled credential is masked by its label: "password=secret",
// "password: secret", "密码：secret".
//
// A bare credential is masked by value. The user pasted the password into
// the request text ("更新 10.58.34.75 root <password> 上的…"), and no label
// marks it. Once the ssh adapter carries that password in an argument, the
// host knows the value and masks it wherever the value appears — in the
// goal, in the transcript, in the trajectory.
//
// A credential next to a target host is masked by its position: the request
// text names the host, the user, and the password in a row. The value is
// not known yet when a turn starts, so this is the only shape that covers
// the first line the turn writes.
//
// A command-line credential is masked by its flag: "--password secret",
// "sshpass -p secret".
//
// A credential in a JSON argument is masked by its key: the tool arguments
// are a JSON string, so "password":"secret" is the common shape.

// credentialSecretMask replaces a masked credential value.
const credentialSecretMask = "***"

// credentialSecretMinLength is the shortest value worth masking by value. A
// shorter value would mask ordinary words. A labelled value is masked
// whatever its length: the label carries the meaning there.
const credentialSecretMinLength = 4

// credentialSecretLimit bounds the registry so a long-running process cannot
// grow it without end.
const credentialSecretLimit = 64

var (
	credentialSecretMu sync.RWMutex
	credentialSecrets  = map[string]bool{}
	// credentialSecretOrder keeps the registration order so the bounded
	// registry can drop the oldest entry instead of refusing new ones.
	credentialSecretOrder []string

	// credentialAsciiLabelPattern matches a labelled credential whose label
	// is ASCII. The separator is ":" or "=" only: "pwd: /home/user" is a
	// shell transcript and "token budget" is a budget, so a space does not
	// separate a label from a value here.
	credentialAsciiLabelPattern = regexp.MustCompile(`(?i)(password|passwd|passphrase|secret|api[_-]?key|token)(["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s"',}\]]+)`)

	// credentialCJKLabelPattern matches a labelled credential whose label is
	// Chinese. Chinese text puts the label and the value apart with a space
	// far more often than with a colon.
	credentialCJKLabelPattern = regexp.MustCompile(`(密码|口令|密钥)(["']?\s*[:=：]\s*|["']?\s*是\s*|["']?\s+)("[^"]*"|'[^']*'|[^\s"',}\]]+)`)

	// credentialFlagPattern matches a command-line credential. "sshpass -p"
	// carries a password; a bare "-p" does not (ssh takes the port there).
	credentialFlagPattern = regexp.MustCompile(`(?i)(--password|--passwd|--token|--secret|--api[-_]?key|sshpass\s+-p)(["']?\s*[:=]\s*|["']?\s+)("[^"]*"|'[^']*'|[^\s"',}\]]+)`)

	// credentialHostAdjacentPattern matches the request-text shape: a target
	// host, the user, and the credential in a row. The credential is limited
	// to printable ASCII so a Chinese tail is not swallowed with it.
	credentialHostAdjacentPattern = regexp.MustCompile(`((?:\d{1,3}\.){3}\d{1,3})(\s+[^\s]+)\s+([!-~]{6,64})`)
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
	if credentialSecrets[value] {
		return
	}
	if len(credentialSecretOrder) >= credentialSecretLimit {
		// The registry is full. Dropping the oldest entry is better than
		// refusing the new one: the old credential was already written out,
		// and a password that is not registered is a password that lands in
		// clear. Silently refusing would hide the loss.
		oldest := credentialSecretOrder[0]
		credentialSecretOrder = credentialSecretOrder[1:]
		delete(credentialSecrets, oldest)
		log.Printf("[credential-redaction] secret registry is full; the oldest entry was dropped")
	}
	credentialSecrets[value] = true
	credentialSecretOrder = append(credentialSecretOrder, value)
}

// redactCredentialText masks credential values in text that is about to be
// written to a log or a trajectory.
func redactCredentialText(text string) string {
	if text == "" {
		return text
	}
	// The labelled rules come first: a labelled credential keeps its label,
	// and the position rule below must not swallow the label with the value.
	text = redactLabelledCredential(text, credentialAsciiLabelPattern)
	text = redactLabelledCredential(text, credentialCJKLabelPattern)
	text = redactLabelledCredential(text, credentialFlagPattern)
	text = redactHostAdjacentCredential(text)
	// The known values go last. Running them first replaces the label word
	// itself when a registered value happens to be a part of it ("pass" in
	// "password"), and the labelled rule then no longer matches — the value
	// it marked would survive in clear.
	text = redactKnownCredentialValues(text)
	return text
}

// safeTaskForLog returns the task text a log line may carry: the
// credentials masked and the text cut to the given length.
func safeTaskForLog(text string, limit int) string {
	return truncateRunes(redactCredentialText(text), limit)
}

// redactKnownCredentialValues masks every value the host has been told.
func redactKnownCredentialValues(text string) string {
	credentialSecretMu.RLock()
	secrets := make([]string, 0, len(credentialSecrets))
	for secret := range credentialSecrets {
		secrets = append(secrets, secret)
	}
	credentialSecretMu.RUnlock()
	if len(secrets) == 0 {
		return text
	}
	// The longest secret first: a short secret that is a prefix of a longer
	// one must not cut the longer one in half and leave its tail visible.
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, credentialSecretMask)
	}
	return text
}

// redactLabelledCredential masks the value a label points at.
func redactLabelledCredential(text string, pattern *regexp.Regexp) string {
	return pattern.ReplaceAllStringFunc(text, func(match string) string {
		groups := pattern.FindStringSubmatch(match)
		if len(groups) < 4 {
			return match
		}
		value := groups[3]
		replacement := credentialSecretMask
		// A quoted value keeps its quotes: the tool arguments are a JSON
		// string, and dropping the quotes would leave it unparseable.
		// 0x27 is the apostrophe.
		if len(value) >= 2 && (value[0] == '"' || value[0] == 0x27) && value[len(value)-1] == value[0] {
			replacement = string(value[0]) + credentialSecretMask + string(value[0])
		} else if credentialValueCouldBeJSONLiteral(value) {
			// An unquoted JSON literal — a number, a bool, null — would be
			// broken by a bare mask: the tool arguments are a JSON string,
			// and {"password":***} is not parseable. Quoting the mask keeps
			// the payload valid. A value that cannot be a JSON literal keeps
			// the bare mask, so a log line stays readable.
			replacement = `"` + credentialSecretMask + `"`
		}
		return groups[1] + groups[2] + replacement
	})
}

// redactHostAdjacentCredential masks a credential that sits behind a
// target host and a user name in the same text.
func redactHostAdjacentCredential(text string) string {
	return credentialHostAdjacentPattern.ReplaceAllStringFunc(text, func(match string) string {
		groups := credentialHostAdjacentPattern.FindStringSubmatch(match)
		if len(groups) < 4 || !looksLikeCredentialToken(groups[3]) {
			return match
		}
		token := groups[3]
		if strings.Contains(token, credentialSecretMask) {
			// Already masked.
			return match
		}
		// A token that carries its own label keeps the label. The label
		// rule may not know that shape, but the value still must not
		// reach the log.
		if idx := strings.IndexAny(token, "=:"); idx > 0 {
			return groups[1] + groups[2] + token[:idx+1] + credentialSecretMask
		}
		return groups[1] + groups[2] + credentialSecretMask
	})
}

// credentialValueCouldBeJSONLiteral reports whether an unquoted value
// could be a JSON literal. Those are the values a bare mask would break:
// the tool arguments are a JSON string, and {"password":***} is not
// parseable while {"password":"***"} is.
func credentialValueCouldBeJSONLiteral(value string) bool {
	if value == "" {
		return false
	}
	switch strings.ToLower(value) {
	case "true", "false", "null":
		return true
	}
	return credentialJSONNumberPattern.MatchString(value)
}

// credentialJSONNumberPattern matches a JSON number.
var credentialJSONNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// looksLikeCredentialToken reports whether a token reads as a credential.
// A digit is the strongest hint; a mixed-case word of some length is the
// weaker one. Ordinary words stay readable.
func looksLikeCredentialToken(value string) bool {
	if len(value) < 6 || len(value) > 64 {
		return false
	}
	var hasDigit, hasUpper, hasLower bool
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= 'a' && r <= 'z':
			hasLower = true
		}
	}
	if hasDigit {
		return true
	}
	return len(value) >= 8 && hasUpper && hasLower
}

// redactTrajectorySession returns a copy of the session whose credential
// strings are masked.
//
// The copy is deliberate: the skill pipeline reads the session the model
// produced, and masking that copy would change what the skill sees. Only
// the bytes on disk are masked.
func redactTrajectorySession(src *TrajectorySession) *TrajectorySession {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Tools != nil {
		if tools, ok := redactCredentialValue(src.Tools).([]interface{}); ok {
			cp.Tools = tools
		}
	}
	if src.HopRun != nil {
		hop := *src.HopRun
		hop.Goal = redactCredentialText(hop.Goal)
		cp.HopRun = &hop
	}
	if src.Entries != nil {
		entries := make([]TrajectoryEntry, len(src.Entries))
		for i, entry := range src.Entries {
			entry.Content = redactCredentialValue(entry.Content)
			entry.ToolCalls = redactCredentialValue(entry.ToolCalls)
			entry.Reasoning = redactCredentialText(entry.Reasoning)
			entries[i] = entry
		}
		cp.Entries = entries
	}
	return &cp
}

// redactCredentialValue masks the credentials inside a decoded JSON value.
// It builds new containers, so the value the caller passed in is untouched.
func redactCredentialValue(value interface{}) interface{} {
	switch typed := value.(type) {
	case string:
		return redactCredentialText(typed)
	case []interface{}:
		out := make([]interface{}, len(typed))
		for i, item := range typed {
			out[i] = redactCredentialValue(item)
		}
		return out
	case map[string]interface{}:
		out := make(map[string]interface{}, len(typed))
		for key, item := range typed {
			out[key] = redactCredentialValue(item)
		}
		return out
	case []llm.ToolCall:
		// The assistant rows carry the tool call the model wrote, and the
		// arguments are where the password is. This is the incident's own
		// shape, so a typed slice that falls through to the default branch
		// would keep the password in clear in the trajectory file.
		out := make([]llm.ToolCall, len(typed))
		copy(out, typed)
		for i := range out {
			out[i].Function.Arguments = redactCredentialText(out[i].Function.Arguments)
		}
		return out
	case []map[string]interface{}:
		out := make([]map[string]interface{}, len(typed))
		for i, item := range typed {
			redacted, ok := redactCredentialValue(item).(map[string]interface{})
			if !ok {
				redacted = item
			}
			out[i] = redacted
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(typed))
		for key, item := range typed {
			out[key] = redactCredentialText(item)
		}
		return out
	case []string:
		out := make([]string, len(typed))
		for i, item := range typed {
			out[i] = redactCredentialText(item)
		}
		return out
	default:
		return value
	}
}
