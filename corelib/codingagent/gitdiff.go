package codingagent

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

// The shared git_diff contract.
//
// The desktop coding agent and the cloud coding agent both answer "what
// changed in the work tree" through a git_diff tool, and a read-only
// reviewer child may read that diff on either surface. The wording, the
// untracked-file block and the truncation rule must therefore not drift: a
// diff that reads one way on the desktop has to read the same way in the
// cloud, otherwise the same review reaches two different conclusions.
//
// What each host keeps is the execution. The desktop runs the diff through
// its audited shell so the command lands in the coding ledger; the cloud
// runs git directly inside its jail. The semantics live here.

const (
	// GitDiffToolName is the tool both surfaces expose.
	GitDiffToolName = "git_diff"
	// GitDiffKeepLines is how many diff lines survive truncation.
	GitDiffKeepLines = 80
	// GitDiffTruncateTokens is the size at which a diff is trimmed.
	GitDiffTruncateTokens = 2000
	// GitDiffNoChanges is the answer for a work tree without changes.
	GitDiffNoChanges = "(no changes)"
	// GitDiffOutputCap is the stdout budget of one diff.
	GitDiffOutputCap = 8192
	// GitDiffStderrCap is the stderr budget of one diff. The desktop shell
	// wrapper has always capped a command's warning block at 4 KB; the
	// cloud uses the same budget, so both surfaces show the same diff.
	GitDiffStderrCap = 4096
	// GitDiffUntrackedTruncated is the marker a host appends as the last
	// entry when its untracked file list hit a capture limit. The section
	// renders it as a note, so a cut list never reads as a complete one.
	GitDiffUntrackedTruncated = "(untracked list truncated)"
)

// GitDiffNonGitMarkers are the phrases git (or a shell wrapper) uses when the
// target simply is not a repository.
//
// The list is shared so the contract, the desktop's quality gate and the
// cloud agree on one meaning of "not a repository". A probe that failed for
// another reason - git is missing, the directory cannot be read - matches no
// marker and stays a hard failure: reporting it as "not a repository" would
// let a final self-check pass without a diff.
var GitDiffNonGitMarkers = []string{
	"not a git repository",
	"not a git work tree",
	"not a git worktree",
	"outside a work tree",
	"must be run in a work tree",
	"不是 git 仓库",
	"不是一个 git 仓库",
	"不是 git 工作树",
	"不在工作树中",
}

// GitDiffOutputLooksNonGit reports whether text says the target is not a
// repository.
func GitDiffOutputLooksNonGit(text string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if normalized == "" {
		return false
	}
	for _, marker := range GitDiffNonGitMarkers {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

// GitDiffFailedMessage is the failure text both surfaces return when the
// diff itself could not be produced. The detail is git's warning block when
// it printed one.
func GitDiffFailedMessage(detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return "git diff failed"
	}
	return "git diff failed: " + detail
}

// GitDiffCommand is the git invocation that produces the diff.
func GitDiffCommand(staged bool) string {
	if staged {
		return "git diff --staged -- ."
	}
	return "git diff -- ."
}

// GitDiffRunner runs the three read-only git commands behind git_diff.
// Every host supplies its own: the desktop runs the diff through the
// audited shell, the cloud runs git directly inside its jail.
type GitDiffRunner interface {
	// Diff returns the unified diff of the work tree.
	Diff(ctx context.Context, dir string, staged bool) (string, error)
	// UntrackedFiles lists the files git does not track.
	UntrackedFiles(ctx context.Context, dir string) ([]string, error)
	// WorkTree reports whether dir is inside a git work tree. raw carries
	// git's own output so the caller can report why it said no.
	WorkTree(ctx context.Context, dir string) (ok bool, raw string, err error)
}

// GitDiffInspect runs the whole read-only git_diff sequence for workDir.
//
// nonGit reports that the workspace simply is not a repository: the caller
// answers that softly instead of failing the turn. err carries the message
// for every other failure.
func GitDiffInspect(ctx context.Context, runner GitDiffRunner, workDir string, staged bool) (text string, nonGit bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	workDir = strings.TrimSpace(workDir)
	if workDir == "" {
		workDir = "."
	}
	info, statErr := os.Stat(workDir)
	if statErr != nil {
		return "", false, fmt.Errorf("git diff unavailable: cannot inspect %s: %v", workDir, statErr)
	}
	if !info.IsDir() {
		return "", false, fmt.Errorf("git diff unavailable: %s is not a directory", workDir)
	}
	ok, raw, workErr := runner.WorkTree(ctx, workDir)
	if workErr != nil {
		if GitDiffOutputLooksNonGit(raw) {
			return "", true, fmt.Errorf("git diff unavailable: %s is not a git repository (%s)", workDir, strings.TrimSpace(raw))
		}
		// The probe failed for another reason: git is missing, the directory
		// cannot be read, or the probe was cut short. Calling that "not a
		// repository" would let the final self-check pass without a diff,
		// so it stays a hard failure.
		return "", false, fmt.Errorf("git diff unavailable: cannot inspect %s: %v", workDir, workErr)
	}
	if !ok {
		return "", true, fmt.Errorf("git diff unavailable: %s is not a git work tree", workDir)
	}
	diff, diffErr := runner.Diff(ctx, workDir, staged)
	if diffErr != nil {
		return "", false, diffErr
	}
	if !staged {
		// A missing untracked list is not a failure: the diff itself is
		// still the answer.
		if files, listErr := runner.UntrackedFiles(ctx, workDir); listErr == nil {
			diff = GitDiffUntrackedSection(diff, files)
		}
	}
	if strings.TrimSpace(diff) == "" {
		diff = GitDiffNoChanges
	}
	return diff, false, nil
}

// GitDiffJoinOutput joins git's stdout and stderr the way both surfaces
// present a diff: the diff body first, a warning block after it. The desktop
// shell wrapper produces this shape; the cloud joins the two streams the same
// way, so the same change reads the same on both surfaces.
func GitDiffJoinOutput(stdout, stderr string) string {
	if len(stdout) > GitDiffOutputCap {
		stdout = gitDiffTruncateBytes(stdout, GitDiffOutputCap, "\n... (output truncated)")
	}
	stderr = strings.TrimRight(stderr, "\r\n")
	if stderr == "" {
		return stdout
	}
	if len(stderr) > GitDiffStderrCap {
		stderr = gitDiffTruncateBytes(stderr, GitDiffStderrCap, "\n... (stderr truncated)")
	}
	// The warning block follows the diff body. When the body is empty the
	// block stands alone, exactly as the desktop shell wrapper prints it.
	if stdout == "" {
		return "[stderr] " + stderr
	}
	return stdout + "\n[stderr] " + stderr
}

// gitDiffTruncateBytes cuts at a UTF-8 boundary so the diff never ends in a
// half code point.
func gitDiffTruncateBytes(text string, maxBytes int, suffix string) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.ValidString(text[:cut]) {
		cut--
	}
	if cut <= 0 {
		return suffix
	}
	return text[:cut] + suffix
}

// GitDiffUntrackedSection appends the untracked file list to a diff. The
// block is the same on every surface: a diff that omits the new files is
// not a review of the change.
func GitDiffUntrackedSection(diffText string, files []string) string {
	names := GitDiffUniqueFiles(files)
	if len(names) == 0 {
		return diffText
	}
	// The truncation note is not a file name: it belongs at the end of the
	// list, not sorted into it.
	var listed []string
	truncated := false
	for _, name := range names {
		if name == GitDiffUntrackedTruncated {
			truncated = true
			continue
		}
		listed = append(listed, name)
	}
	body := strings.TrimSpace(diffText)
	var b strings.Builder
	b.WriteString(body)
	if body != "" {
		b.WriteString("\n\n")
	}
	b.WriteString("Untracked files:\n")
	for _, name := range listed {
		b.WriteString("- ")
		b.WriteString(name)
		b.WriteString("\n")
	}
	if truncated {
		// A cut list must say so: a reader that took it for the whole list
		// would miss the files that were dropped.
		b.WriteString("[")
		b.WriteString(GitDiffUntrackedTruncated)
		b.WriteString("]")
	}
	return strings.TrimSpace(b.String())
}

// GitDiffUniqueFiles sorts and de-duplicates a file list.
func GitDiffUniqueFiles(files []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(files))
	for _, file := range files {
		file = strings.TrimSpace(file)
		if file == "" || seen[file] {
			continue
		}
		seen[file] = true
		out = append(out, file)
	}
	sort.Strings(out)
	return out
}

// GitDiffUnquotePath decodes git's C-style quoted path: a leading/trailing
// double quote around backslash escapes, where octal \NNN escapes encode each
// byte of a non-ASCII name (\344\270\255 -> 中). Git applies this quoting
// (core.quotepath, on by default) to non-ASCII names in diff headers and in
// `git ls-files` output, so every consumer of GitDiffInspect's text needs it
// before comparing paths. A path that is not wrapped in double quotes is
// returned with surrounding whitespace trimmed.
func GitDiffUnquotePath(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '"' {
		return s
	}
	if strings.HasSuffix(s, `"`) {
		s = s[1 : len(s)-1]
	} else {
		s = s[1:]
	}
	var out []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			out = append(out, c)
			continue
		}
		i++
		switch next := s[i]; next {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '\\', '"':
			out = append(out, next)
		case '0', '1', '2', '3', '4', '5', '6', '7':
			value := int(next - '0')
			for digits := 1; digits < 3 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7'; digits++ {
				i++
				value = value*8 + int(s[i]-'0')
			}
			out = append(out, byte(value))
		default:
			out = append(out, next)
		}
	}
	return string(out)
}

// GitDiffTruncate keeps the head of a diff and marks the rest omitted.
func GitDiffTruncate(result string) string {
	lines := strings.Split(result, "\n")
	totalLines := gitDiffLineCount(result)
	if GitDiffKeepLines >= totalLines {
		return result
	}
	var b strings.Builder
	for i := 0; i < GitDiffKeepLines; i++ {
		b.WriteString(lines[i])
		b.WriteString("\n")
	}
	b.WriteString(fmt.Sprintf("\n[... %d more diff lines omitted. The full diff is available via git_diff tool ...]\n", totalLines-GitDiffKeepLines))
	return b.String()
}

// gitDiffLineCount counts the lines a diff really has. A trailing
// newline ends the last line; it does not start a new one.
func gitDiffLineCount(text string) int {
	if text == "" {
		return 0
	}
	count := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		count++
	}
	return count
}

// GitDiffTokenEstimate is the shared size estimate for a tool result:
// roughly 2.5 bytes per token.
func GitDiffTokenEstimate(text string) int { return (len(text)*10 + 24) / 25 }

// GitDiffTruncateIfLarge trims a diff that would crowd the transcript.
func GitDiffTruncateIfLarge(text string) string {
	if GitDiffTokenEstimate(text) <= GitDiffTruncateTokens {
		return text
	}
	return GitDiffTruncate(text)
}

// GitDiffNonGitSummary is the soft answer for a workspace that is not a
// repository: the tool did not fail, there was simply nothing to diff.
func GitDiffNonGitSummary(label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "."
	}
	return fmt.Sprintf("Git diff self-check unavailable: %s is not a Git repository. File changes were tracked by the coding audit instead.", label)
}
