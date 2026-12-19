package codingagent

import (
	"path"
	"regexp"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/security"
)

// advisor_diff.go filters and redacts a raw git diff before it becomes the
// advisor's diff excerpt.
//
// A raw `git diff` is not safe to hand to a review provider as-is: it can
// contain .env files, private keys, bearer tokens and database dumps, and it
// can be dominated by lockfiles, vendored code and generated artifacts that
// would crowd the bounded excerpt (AdvisorMaxDiffRunes). The host passes the
// raw text through FilterAdvisorDiff first; the returned text is what the
// payload and the materials digest are computed from.

var (
	advisorSensitiveDetectorOnce sync.Once
	advisorSensitiveDetector     *security.SensitiveDetector

	advisorPrivateKeyBlockRE = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
	advisorAuthorizationRE   = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(?:(?:bearer|basic|token)\s+)?[^\s"']+`)
	advisorBearerRE          = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]{8,}`)
	advisorURLUserInfoRE     = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/\s@]+@`)
	advisorAssignRE          = regexp.MustCompile(`(?im)\b([A-Z0-9_]*(?:KEY|TOKEN|SECRET|PASSWORD|PASSWD)[A-Z0-9_]*)(\s*=\s*)["']?[^\r\n"']*`)
)

func advisorDefaultSensitiveDetector() *security.SensitiveDetector {
	advisorSensitiveDetectorOnce.Do(func() {
		advisorSensitiveDetector = security.NewSensitiveDetector()
	})
	return advisorSensitiveDetector
}

// RedactAdvisorDiffText removes credentials from diff text: PEM private-key
// blocks, Authorization headers, bearer tokens, URL userinfo, assign-style
// secrets (API_KEY=..., TOKEN=...) and the shared sensitive detector's
// well-known token shapes. It deliberately over-redacts rather than risk
// sending a credential to the review provider.
func RedactAdvisorDiffText(text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	text = advisorPrivateKeyBlockRE.ReplaceAllString(text, "[已脱敏私钥]")
	text = advisorAuthorizationRE.ReplaceAllString(text, "${1}[REDACTED]")
	text = advisorBearerRE.ReplaceAllString(text, "${1} [REDACTED]")
	text = advisorURLUserInfoRE.ReplaceAllString(text, "${1}[REDACTED]@")
	text = advisorAssignRE.ReplaceAllString(text, "${1}${2}[REDACTED]")
	text = advisorDefaultSensitiveDetector().Redact(text)
	return text
}

// AdvisorDiffPathRejected reports whether a path is sensitive, binary-based,
// generated or a lockfile and therefore must not have its diff sent to the
// advisor. The caller only sees a placeholder line for such a path.
func AdvisorDiffPathRejected(rawPath string) bool {
	p := strings.TrimSpace(strings.ReplaceAll(rawPath, "\\", "/"))
	p = strings.TrimPrefix(p, "./")
	if p == "" {
		return true
	}
	p = strings.ToLower(p)
	base := path.Base(p)
	if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasPrefix(base, ".env") {
		return true
	}
	for _, name := range []string{
		".npmrc", ".pypirc", ".netrc", ".htpasswd", ".dockercfg",
		"credentials", "credentials.json", "secrets", "secrets.json", "secrets.yaml", "secrets.yml",
		"id_rsa", "id_rsa.pub", "id_dsa", "id_ecdsa", "id_ed25519", "authorized_keys",
	} {
		if base == name {
			return true
		}
	}
	if strings.Contains(base, "credentials") ||
		strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_dsa") ||
		strings.HasPrefix(base, "id_ecdsa") || strings.HasPrefix(base, "id_ed25519") ||
		strings.HasPrefix(base, "secret.") {
		return true
	}
	switch path.Ext(base) {
	case ".pem", ".key", ".p12", ".pfx", ".crt", ".cer", ".der", ".jks", ".keystore", ".kdbx", ".ppk":
		return true
	case ".sqlite", ".sqlite3", ".db", ".dump", ".bak", ".bin", ".exe", ".dll", ".so", ".dylib",
		".zip", ".gz", ".tgz", ".tar", ".7z", ".jar",
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf", ".psd",
		".woff", ".woff2", ".ttf", ".eot", ".otf", ".mp3", ".mp4", ".mov", ".wav", ".class", ".o", ".a":
		return true
	}
	if strings.Contains(base, "dump") && strings.HasSuffix(base, ".sql") {
		return true
	}
	switch base {
	case "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lockb", "cargo.lock",
		"poetry.lock", "pipfile.lock", "composer.lock", "gemfile.lock", "go.sum", "flake.lock":
		return true
	}
	for _, suffix := range []string{
		".min.js", ".min.css", ".map", ".snap", ".lock",
		".pb.go", "_generated.go", ".generated.go", ".generated.ts", ".generated.js",
		".g.dart", ".freezed.dart",
	} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	segments := strings.Split(p, "/")
	for _, seg := range segments[:len(segments)-1] {
		switch seg {
		case "vendor", "node_modules", "dist", "build", "coverage", "__generated__", "generated", "gen", ".git":
			return true
		}
	}
	return false
}

// FilterAdvisorDiff turns a raw git diff (as produced by GitDiffInspect) into
// a bounded-range excerpt safe for the advisor:
//   - allowPaths, when non-empty, limits the excerpt to those work-tree paths
//     (the turn's own changed files); unrelated changes are dropped entirely;
//   - sensitive/generated/binary paths are replaced with a placeholder line so
//     the advisor knows the file changed without reading its content;
//   - kept sections are passed through RedactAdvisorDiffText;
//   - the untracked-file list is filtered by the same rules.
//
// An empty result means there is nothing worth showing; the host then omits
// the diff section entirely.
func FilterAdvisorDiff(raw string, allowPaths []string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == GitDiffNoChanges {
		return ""
	}
	allowed := map[string]bool{}
	for _, item := range allowPaths {
		item = normalizeAdvisorDiffPath(item)
		if item != "" {
			allowed[item] = true
		}
	}
	diffPart, untrackedPart := splitAdvisorDiffUntracked(raw)

	var blocks []string
	if strings.TrimSpace(diffPart) != "" {
		blocks = append(blocks, filterAdvisorDiffSections(diffPart, allowed)...)
	}
	if strings.TrimSpace(untrackedPart) != "" {
		blocks = append(blocks, filterAdvisorDiffUntracked(untrackedPart, allowed))
	}
	cleaned := make([]string, 0, len(blocks))
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block != "" {
			cleaned = append(cleaned, block)
		}
	}
	return strings.TrimSpace(strings.Join(cleaned, "\n"))
}

// normalizeAdvisorDiffPath turns a work-tree path into the plain relative form
// used for allowPaths matching and placeholders.
//
// A path wrapped in double quotes is git's C-style quoting (core.quotepath),
// which git applies to non-ASCII names in diff headers and in `git ls-files`
// output: it has to be decoded before matching or every Chinese/UTF-8 file the
// host listed would never match its diff section. The a/ and b/ side prefix is
// deliberately NOT stripped here: allowPaths and untracked paths are already
// work-tree relative, and a real top-level directory named a/ or b/ must keep
// its segment. Only diff-side operands go through advisorGitSidePath.
func normalizeAdvisorDiffPath(raw string) string {
	p := strings.TrimSpace(raw)
	quoted := false
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		p = GitDiffUnquotePath(p)
		quoted = true
	}
	if !quoted {
		p = strings.ReplaceAll(p, "\\", "/")
	}
	p = strings.TrimPrefix(p, "./")
	return p
}

// advisorGitSidePath decodes one path operand from a diff header (the value
// after "--- " / "+++ " or one side of "diff --git") into a repo-relative path.
// It returns "" for /dev/null and for operands without an a/ or b/ prefix.
func advisorGitSidePath(raw string) string {
	p := strings.TrimSpace(raw)
	if strings.HasPrefix(p, `"`) {
		p = GitDiffUnquotePath(p)
	}
	if p == "" || p == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(p, "a/") || strings.HasPrefix(p, "b/") {
		p = p[2:]
	}
	return p
}

// advisorCutGitQuotedToken returns the leading "..." token (including its
// quotes) and the remainder of s. Escaped characters inside the token are
// skipped so an escaped quote cannot end it early.
func advisorCutGitQuotedToken(s string) (token, rest string, ok bool) {
	if !strings.HasPrefix(s, `"`) {
		return "", s, false
	}
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return s[:i+1], strings.TrimSpace(s[i+1:]), true
		}
	}
	return "", s, false
}

// advisorParseDiffGitHeader extracts the new-side path from the operands of a
// "diff --git" header line, covering git-quoted operands (either side), a
// quoted new side, and unquoted paths that contain spaces (including a rename
// whose two sides differ).
func advisorParseDiffGitHeader(rest string) string {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return ""
	}
	if strings.HasPrefix(rest, `"`) {
		_, tail, ok := advisorCutGitQuotedToken(rest)
		if !ok {
			return ""
		}
		if strings.HasPrefix(tail, `"`) {
			second, _, ok := advisorCutGitQuotedToken(tail)
			if !ok {
				return ""
			}
			return advisorGitSidePath(second)
		}
		return advisorGitSidePath(tail)
	}
	if idx := strings.Index(rest, ` "`); idx >= 0 {
		if second, _, ok := advisorCutGitQuotedToken(rest[idx+1:]); ok {
			return advisorGitSidePath(second)
		}
	}
	if strings.HasPrefix(rest, "a/") {
		best := -1
		for i := 2; i+2 < len(rest); i++ {
			if !strings.HasPrefix(rest[i:], " b/") {
				continue
			}
			best = i
			if rest[2:i] == rest[i+3:] {
				return rest[i+3:]
			}
		}
		if best >= 0 {
			return rest[best+3:]
		}
	}
	if fields := strings.Fields(rest); len(fields) >= 2 {
		return advisorGitSidePath(fields[len(fields)-1])
	}
	return ""
}

func splitAdvisorDiffUntracked(raw string) (diffPart, untrackedPart string) {
	const marker = "Untracked files:\n"
	idx := strings.LastIndex(raw, marker)
	if idx < 0 {
		return raw, ""
	}
	// The marker is separated from the diff body by a blank line when a diff
	// body exists; trim that separator off the diff part.
	diffPart = strings.TrimRight(raw[:idx], "\n")
	untrackedPart = raw[idx+len(marker):]
	return diffPart, untrackedPart
}

func filterAdvisorDiffSections(diffPart string, allowed map[string]bool) []string {
	// Keep any preamble before the first "diff --git" line (rare, but git can
	// print warnings) after redaction.
	const prefix = "diff --git "
	var blocks []string
	rest := diffPart
	for {
		idx := strings.Index(rest, prefix)
		if idx < 0 {
			break
		}
		if idx > 0 {
			if preamble := strings.TrimSpace(RedactAdvisorDiffText(rest[:idx])); preamble != "" {
				blocks = append(blocks, preamble)
			}
		}
		rest = rest[idx:]
		next := strings.Index(rest[len(prefix):], "\n"+prefix)
		section := rest
		if next >= 0 {
			section = rest[:len(prefix)+next]
			rest = rest[len(prefix)+next+1:]
		} else {
			rest = ""
		}
		if out := filterAdvisorDiffSection(section, allowed); out != "" {
			blocks = append(blocks, out)
		}
	}
	if strings.TrimSpace(rest) != "" {
		if tail := strings.TrimSpace(RedactAdvisorDiffText(rest)); tail != "" {
			blocks = append(blocks, tail)
		}
	}
	return blocks
}

func filterAdvisorDiffSection(section string, allowed map[string]bool) string {
	filePath := advisorDiffSectionPath(section)
	norm := normalizeAdvisorDiffPath(filePath)
	if norm == "" {
		// A section whose path cannot be established cannot be placed in the
		// turn's file list: returning it would smuggle unrelated work-tree
		// changes into a diff that claims to cover only this turn.
		if len(allowed) > 0 {
			return ""
		}
		return strings.TrimSpace(RedactAdvisorDiffText(section))
	}
	if len(allowed) > 0 && !advisorDiffPathAllowed(norm, allowed) {
		return ""
	}
	if strings.Contains(section, "Binary files ") || strings.Contains(section, "GIT binary patch") ||
		strings.Contains(section, "\x00") {
		return "[已过滤：" + norm + "（二进制文件，未提供差异）]"
	}
	if AdvisorDiffPathRejected(norm) {
		return "[已过滤：" + norm + "（敏感或生成文件，未提供差异）]"
	}
	return strings.TrimSpace(RedactAdvisorDiffText(section))
}

func advisorDiffPathAllowed(norm string, allowed map[string]bool) bool {
	if allowed[norm] {
		return true
	}
	for item := range allowed {
		if strings.HasSuffix(item, "/") && strings.HasPrefix(norm, item) {
			return true
		}
	}
	return false
}

// advisorDiffSectionPath returns the repo-relative path a `diff --git`
// section belongs to. The extended header's +++/--- operands are read before
// the first hunk marker (a hunk body can itself contain a line starting with
// "+++ "), preferring the new-side path and falling back to the old side for a
// deleted file. Binary and pure-rename sections that carry no ---/+++ lines
// fall back to parsing the `diff --git` operands.
func advisorDiffSectionPath(section string) string {
	lines := strings.Split(section, "\n")
	var newPath, oldPath string
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "@@") {
			break
		}
		if strings.HasPrefix(line, "+++ ") {
			if p := advisorGitSidePath(strings.TrimPrefix(line, "+++ ")); p != "" {
				newPath = p
			}
			continue
		}
		if strings.HasPrefix(line, "--- ") {
			if p := advisorGitSidePath(strings.TrimPrefix(line, "--- ")); p != "" {
				oldPath = p
			}
		}
	}
	if newPath != "" {
		return newPath
	}
	if oldPath != "" {
		return oldPath
	}
	if len(lines) > 0 {
		header := strings.TrimSpace(strings.TrimRight(lines[0], "\r"))
		if strings.HasPrefix(header, "diff --git ") {
			return advisorParseDiffGitHeader(strings.TrimPrefix(header, "diff --git "))
		}
	}
	return ""
}

func filterAdvisorDiffUntracked(untrackedPart string, allowed map[string]bool) string {
	lines := strings.Split(untrackedPart, "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "- ") {
			if trimmed == "["+GitDiffUntrackedTruncated+"]" {
				kept = append(kept, trimmed)
			}
			continue
		}
		item := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
		norm := normalizeAdvisorDiffPath(item)
		if norm == "" {
			continue
		}
		if len(allowed) > 0 && !advisorDiffPathAllowed(norm, allowed) {
			continue
		}
		if AdvisorDiffPathRejected(norm) {
			kept = append(kept, "- [已过滤："+norm+"（敏感或生成文件）]")
			continue
		}
		kept = append(kept, "- "+norm)
	}
	if len(kept) == 0 {
		return ""
	}
	return "Untracked files:\n" + strings.Join(kept, "\n")
}
