package guiapp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/codesearch"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	codeNavigationToolName     = "code_navigation"
	codeSearchToolName         = "code_search"
	reportLocalizationToolName = "report_localization"
	codegraphNPMPackage        = "@colbymchenry/codegraph"
)

// navigationRemoteFileSymbolPattern keeps definitions. A bare call ends in ';'.
const navigationRemoteFileSymbolPattern = `^[[:space:]]*(#define|typedef|struct|class|enum)[[:space:]]|^[[:space:]]*(static[[:space:]]+|const[[:space:]]+|inline[[:space:]]+|virtual[[:space:]]+)*([A-Za-z_][[:alnum:]_:]*[[:space:]]+)+[~A-Za-z_][[:alnum:]_:]*[[:space:]]*\([^;]*\)[[:space:]]*(const[[:space:]]*)?\{[[:space:]]*$`

var codegraphScorePattern = regexp.MustCompile(`\((\d+)%\)`)
var codegraphANSIPattern = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")
var codegraphEmptySymbolsHeaderRE = regexp.MustCompile(`^\*\*.*?\*\*\s*[—–-]\s*0\s+symbols?\b`)

// CodingSubAgentBugSignal is the normalized, machine-auditable form of a bug report.
type CodingSubAgentBugSignal struct {
	ErrorStrings     []string `json:"error_strings,omitempty"`
	StackFrames      []string `json:"stack_frames,omitempty"`
	EntryPoints      []string `json:"entry_points,omitempty"`
	ExpectedBehavior string   `json:"expected_behavior,omitempty"`
	ActualBehavior   string   `json:"actual_behavior,omitempty"`
	Reproduction     string   `json:"reproduction,omitempty"`
}

// CodingSubAgentLocalizationCandidate is a ranked suspect with explainable evidence.
type CodingSubAgentLocalizationCandidate struct {
	File                  string   `json:"file"`
	Symbol                string   `json:"symbol,omitempty"`
	Score                 float64  `json:"score"`
	SupportingEvidence    []string `json:"supporting_evidence,omitempty"`
	ContradictingEvidence []string `json:"contradicting_evidence,omitempty"`
	NextProbe             string   `json:"next_probe,omitempty"`
}

// CodingSubAgentLocalizationEvidence is shared by local, remote, worker, and explorer agents.
type CodingSubAgentLocalizationEvidence struct {
	Signal             CodingSubAgentBugSignal               `json:"signal"`
	Candidates         []CodingSubAgentLocalizationCandidate `json:"candidates,omitempty"`
	RootCauseFile      string                                `json:"root_cause_file"`
	RootCauseSymbol    string                                `json:"root_cause_symbol,omitempty"`
	CausalPath         []string                              `json:"causal_path"`
	Reproduction       string                                `json:"reproduction"`
	SupportingEvidence []string                              `json:"supporting_evidence"`
	RejectedHypotheses []string                              `json:"rejected_hypotheses,omitempty"`
	FocusedTests       []string                              `json:"focused_tests,omitempty"`
	ResearchDecision   string                                `json:"research_decision"`
	ResearchReason     string                                `json:"research_reason"`
	ExternalSources    []string                              `json:"external_sources,omitempty"`
	Confidence         float64                               `json:"confidence"`
	ReportedAt         time.Time                             `json:"reported_at"`
}

type codingSubAgentLocalizationState struct {
	mu       sync.Mutex
	evidence *CodingSubAgentLocalizationEvidence
	// revision is a callback-local control-plane generation. It is deliberately
	// not a provider response/tool-call identity and is never persisted or used
	// as a grant/journal key. It only prevents evidence accepted for an older
	// rendered static surface from authorizing an edit after replacement.
	revision uint64
}

func (s *codingSubAgentLocalizationState) set(e CodingSubAgentLocalizationEvidence) {
	s.setForRevision(e, 0)
}

func (s *codingSubAgentLocalizationState) setForRevision(e CodingSubAgentLocalizationEvidence, revision uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copy := normalizeLocalizationEvidence(e)
	if len(copy.FocusedTests) == 0 {
		copy.FocusedTests = localizationFocusedTestSuggestions(copy.RootCauseFile, copy.RootCauseSymbol)
	}
	copy.Candidates = rankLocalizationCandidates(copy.Candidates)
	copy.ReportedAt = time.Now().UTC()
	s.evidence = &copy
	s.revision = revision
}

func localizationCandidatesFromOutput(output string) []CodingSubAgentLocalizationCandidate {
	seen := map[string]*CodingSubAgentLocalizationCandidate{}
	for _, line := range strings.Split(output, "\n") {
		for _, m := range localizationStackFrameRE.FindAllStringSubmatch(line, -1) {
			if len(m) < 2 {
				continue
			}
			file := filepath.ToSlash(strings.TrimSpace(m[1]))
			candidate := seen[file]
			if candidate == nil {
				candidate = &CodingSubAgentLocalizationCandidate{File: file, Score: 1, NextProbe: "read symbol context and trace references/callers"}
				seen[file] = candidate
			}
			candidate.Score += 1
			candidate.SupportingEvidence = append(candidate.SupportingEvidence, truncateRunesForSubAgent(strings.TrimSpace(line), 240))
		}
	}
	out := make([]CodingSubAgentLocalizationCandidate, 0, len(seen))
	for _, c := range seen {
		out = append(out, *c)
	}
	return rankLocalizationCandidates(out)
}

// codegraphCandidateProbe is the next lookup after a codegraph hit whose
// source is already in the tool result. A miss, that file's own stale banner,
// and every other backend still read the file. A banner that names a
// different file leaves this file on code_navigation.
func codegraphCandidateProbe(backend, output, file, probe string) string {
	if backend != "codegraph" || codegraphMCPIndexedFileMiss(output) || codegraphCandidateKeepsRead(output, file) {
		return probe
	}
	return "code_navigation node, file_symbols, callers, or callees"
}

// codegraphCandidateKeepsRead reports that this file is the one the result
// told the model to open. "Read them directly" follows the stale path list,
// so a file that is not on that list keeps the source already shown.
func codegraphCandidateKeepsRead(output, file string) bool {
	if codegraphOutsideFenceContains(output, "Read the file directly") || codegraphOutsideFenceContains(output, "directly for its current content") {
		return true
	}
	if codegraphMCPStaleFile(output, file) {
		return true
	}
	if codegraphMCPStale(output) {
		return false
	}
	return codegraphOutsideFenceContains(output, "Read them directly")
}

func retargetCodegraphCandidateProbes(backend, output string, candidates []CodingSubAgentLocalizationCandidate) []CodingSubAgentLocalizationCandidate {
	for i := range candidates {
		candidates[i].NextProbe = codegraphCandidateProbe(backend, output, candidates[i].File, candidates[i].NextProbe)
	}
	return candidates
}

func (s *codingSubAgentLocalizationState) snapshot() *CodingSubAgentLocalizationEvidence {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.evidence == nil {
		return nil
	}
	out := normalizeLocalizationEvidence(*s.evidence)
	out.ReportedAt = s.evidence.ReportedAt
	return &out
}

// snapshotForRevision returns evidence only when it was accepted for the same
// callback-local rendered-surface generation. Revision zero is the explicit
// direct-host compatibility path; it never becomes evidence for a later model
// request because the first rendered surface is revision one.
func (s *codingSubAgentLocalizationState) snapshotForRevision(revision uint64) *CodingSubAgentLocalizationEvidence {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.evidence == nil || s.revision != revision {
		return nil
	}
	out := normalizeLocalizationEvidence(*s.evidence)
	out.ReportedAt = s.evidence.ReportedAt
	return &out
}

func rankLocalizationCandidates(in []CodingSubAgentLocalizationCandidate) []CodingSubAgentLocalizationCandidate {
	out := make([]CodingSubAgentLocalizationCandidate, len(in))
	copy(out, in)
	for i := range out {
		out[i] = normalizeLocalizationCandidate(out[i])
	}
	// Score remains the model/tool's base score. Compute evidence weight only in
	// the comparator so ranking the same candidates repeatedly is idempotent.
	effectiveScore := func(c CodingSubAgentLocalizationCandidate) float64 {
		score := c.Score + float64(len(c.SupportingEvidence))*2 - float64(len(c.ContradictingEvidence))*3
		if c.Symbol != "" {
			score += 2
		}
		return score
	}
	sort.SliceStable(out, func(i, j int) bool {
		left, right := effectiveScore(out[i]), effectiveScore(out[j])
		if left == right {
			return out[i].File < out[j].File
		}
		return left > right
	})
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}

func normalizeLocalizationCandidate(c CodingSubAgentLocalizationCandidate) CodingSubAgentLocalizationCandidate {
	c.File = strings.TrimSpace(c.File)
	c.Symbol = strings.TrimSpace(c.Symbol)
	c.NextProbe = strings.TrimSpace(c.NextProbe)
	c.SupportingEvidence = normalizeLocalizationStrings(c.SupportingEvidence)
	c.ContradictingEvidence = normalizeLocalizationStrings(c.ContradictingEvidence)
	return c
}

func normalizeLocalizationEvidence(e CodingSubAgentLocalizationEvidence) CodingSubAgentLocalizationEvidence {
	e.Signal.StackFrames = normalizeLocalizationStrings(e.Signal.StackFrames)
	e.Signal.ErrorStrings = normalizeLocalizationStrings(e.Signal.ErrorStrings)
	e.Signal.EntryPoints = normalizeLocalizationStrings(e.Signal.EntryPoints)
	e.RootCauseFile = strings.TrimSpace(e.RootCauseFile)
	e.RootCauseSymbol = strings.TrimSpace(e.RootCauseSymbol)
	e.Reproduction = strings.TrimSpace(e.Reproduction)
	e.ResearchDecision = strings.ToLower(strings.TrimSpace(e.ResearchDecision))
	e.ResearchReason = strings.TrimSpace(e.ResearchReason)
	e.CausalPath = normalizeLocalizationStrings(e.CausalPath)
	e.SupportingEvidence = normalizeLocalizationStrings(e.SupportingEvidence)
	e.RejectedHypotheses = normalizeLocalizationStrings(e.RejectedHypotheses)
	e.FocusedTests = normalizeLocalizationStrings(e.FocusedTests)
	e.ExternalSources = normalizeLocalizationStrings(e.ExternalSources)
	candidates := e.Candidates
	e.Candidates = make([]CodingSubAgentLocalizationCandidate, len(candidates))
	for i, candidate := range candidates {
		e.Candidates[i] = normalizeLocalizationCandidate(candidate)
	}
	return e
}

func validateLocalizationEvidencePath(field, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	// Evidence can describe a remote path whose separator differs from the
	// coordinator's, so validate components without host-dependent filepath.Clean.
	normalized := strings.ReplaceAll(value, `\`, "/")
	if normalized == "." || normalized == "/" {
		return fmt.Errorf("%s must identify a source file", field)
	}
	if strings.HasSuffix(normalized, "/") {
		return fmt.Errorf("%s must identify a source file, not a directory", field)
	}
	for _, component := range strings.Split(normalized, "/") {
		if component == ".." {
			return fmt.Errorf("%s must not contain unresolved parent traversal", field)
		}
	}
	return nil
}

func normalizeLocalizationStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, value := range in {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var (
	localizationStackFrameRE = regexp.MustCompile(`(?m)((?:[A-Za-z]:)?[A-Za-z0-9_./\\-]+\.(?:go|py|js|jsx|ts|tsx|rs|java|kt|cpp|cc|c|h|cs|rb|php))(?::|\()(\d+)`)
	localizationQuotedRE     = regexp.MustCompile(`["'“”]([^"'“”\r\n]{4,180})["'“”]`)
)

func extractCodingSubAgentBugSignal(text string) CodingSubAgentBugSignal {
	text = strings.TrimSpace(text)
	signal := CodingSubAgentBugSignal{}
	for _, m := range localizationStackFrameRE.FindAllStringSubmatch(text, 12) {
		signal.StackFrames = append(signal.StackFrames, m[1]+":"+m[2])
	}
	for _, m := range localizationQuotedRE.FindAllStringSubmatch(text, 12) {
		v := strings.TrimSpace(m[1])
		lowerV := strings.ToLower(v)
		if strings.Contains(lowerV, "error") || strings.Contains(lowerV, "fail") || strings.Contains(lowerV, "panic") || strings.Contains(lowerV, "crash") || strings.Contains(lowerV, "exception") || strings.ContainsAny(v, "错误异常失败崩溃") {
			signal.ErrorStrings = append(signal.ErrorStrings, v)
		}
	}
	lower := strings.ToLower(text)
	if i := strings.Index(lower, "expected"); i >= 0 {
		signal.ExpectedBehavior = truncateRunesForSubAgent(text[i:], 240)
	}
	if i := strings.Index(lower, "actual"); i >= 0 {
		signal.ActualBehavior = truncateRunesForSubAgent(text[i:], 240)
	}
	if strings.ContainsAny(text, "复现重现") || strings.Contains(lower, "repro") {
		signal.Reproduction = truncateRunesForSubAgent(text, 500)
	}
	signal.StackFrames = uniqueSortedSubAgentStrings(signal.StackFrames)
	signal.ErrorStrings = uniqueSortedSubAgentStrings(signal.ErrorStrings)
	return signal
}

func codingTaskNeedsLocalization(text string) bool {
	// Host compile repair already has a file and line from the compiler.
	// The diagnostic text contains "error", which would otherwise force a
	// localization report before the one-line edit.
	if strings.Contains(text, hostCompileRepairMarker) {
		return false
	}
	lower := strings.ToLower(codingTaskLocalizationIntent(text))
	if lower == "" {
		return false
	}
	for _, marker := range []string{
		"bug", "fix", "broken", "regression", "crash", "panic", "exception",
		"error", "fault", "incorrect", "fail", "failed", "fails", "failing", "failure",
		"hang", "hangs", "hanging", "hung", "timeout",
	} {
		if localizationContainsWord(lower, marker) {
			return true
		}
	}
	for _, marker := range []string{"错误", "异常", "崩溃", "故障", "修复", "不正确", "失效", "失败", "根因"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	// Bare "定位" matches tool/meta prose ("定位报告", "先定位相关路径") and then
	// poisons a feature task into the bug-fix edit gate. Require a bug-shaped
	// collocation instead.
	for _, marker := range []string{"故障定位", "根因定位", "问题定位", "定位根因", "定位崩溃", "定位故障", "定位问题", "定位错误"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// codingTaskLocalizationIntent drops machine carry-over (prior-step status,
// last-turn summaries, file lists). Those blocks often contain "failed" /
// "error" / "定位报告" from the previous gate and would otherwise reclassify a
// feature step as a bug-fix, forcing report_localization in a retry loop.
func codingTaskLocalizationIntent(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	cut := len(text)
	for _, marker := range []string{
		"previous turn summary:",
		"files modified earlier:",
		"prior plan step ",
	} {
		if i := strings.Index(lower, marker); i >= 0 && i < cut {
			cut = i
		}
	}
	return strings.TrimSpace(text[:cut])
}

// codingTaskNeedsExternalResearch identifies bug reports whose answer depends
// on unfamiliar, version-sensitive, or third-party facts that cannot be proven
// from the repository alone. Keep this deliberately narrower than the general
// bug detector so ordinary local logic bugs do not incur mandatory network use.
func codingTaskNeedsExternalResearch(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	strongWordMarkers := []string{
		"unknown", "unfamiliar", "latest", "upgrade", "upgraded", "deprecated", "deprecation",
		"dependency", "compatibility", "sdk", "protocol", "driver", "version", "vendor",
	}
	for _, marker := range strongWordMarkers {
		if localizationContainsWord(lower, marker) {
			return true
		}
	}
	phraseMarkers := []string{
		"never seen", "don't know", "do not know", "current version", "new version",
		"third-party", "third party", "breaking change", "api changed", "vendor error",
		"不知道", "不清楚", "不熟悉", "没见过", "陌生", "未知",
		"最新版", "新版本", "升级后", "更新后", "弃用", "第三方", "依赖", "兼容性", "协议",
		"错误码", "官方文档", "外部服务", "云服务商", "供应商",
	}
	for _, marker := range phraseMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if localizationResearchHasNamedExternalSurface(text) {
		return true
	}
	// Generic engineering nouns also describe repository-owned abstractions
	// ("internal API", "local provider", "package parser"). Treat them as an
	// external signal only when the report does not explicitly scope the failure
	// to repository-owned code. This keeps research proactive without forcing a
	// network dependency for ordinary local implementation bugs.
	for _, marker := range []string{"package", "library", "framework", "api", "plugin", "extension", "provider"} {
		if localizationContainsWord(lower, marker) && !localizationResearchGenericSurfaceIsLocallyQualified(lower, marker) {
			return true
		}
	}
	return false
}

func localizationResearchGenericSurfaceIsLocallyQualified(text, surface string) bool {
	for _, phrase := range []string{
		"仓内 " + surface, "仓库内 " + surface, "本地 " + surface,
		"内部 " + surface, "自研 " + surface,
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	localQualifiers := map[string]bool{
		"internal": true, "local": true, "repository": true, "repo": true,
		"private": true, "custom": true, "in-house": true, "our": true,
	}
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '-'
	})
	for index, token := range tokens {
		if token != surface {
			continue
		}
		for offset := 1; offset <= 2 && index-offset >= 0; offset++ {
			if localQualifiers[tokens[index-offset]] {
				return true
			}
		}
		return false
	}
	return false
}

var localizationNamedExternalSurfaceRE = regexp.MustCompile(`\b([A-Z][A-Za-z0-9.+_-]{2,})\s+(?i:API|framework|library|plugin|extension|provider)\b`)

func localizationResearchHasNamedExternalSurface(text string) bool {
	for _, indexes := range localizationNamedExternalSurfaceRE.FindAllStringSubmatchIndex(text, -1) {
		if len(indexes) < 4 {
			continue
		}
		match := text[indexes[2]:indexes[3]]
		prefixStart := indexes[0] - 32
		if prefixStart < 0 {
			prefixStart = 0
		}
		prefix := strings.ToLower(text[prefixStart:indexes[0]])
		if localizationResearchNamedSurfaceIsLocallyQualified(prefix) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(match)) {
		case "internal", "local", "repository", "private", "custom":
			continue
		default:
			return true
		}
	}
	return false
}

func localizationResearchNamedSurfaceIsLocallyQualified(prefix string) bool {
	tokens := strings.FieldsFunc(prefix, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '-'
	})
	if len(tokens) == 0 {
		return false
	}
	start := len(tokens) - 3
	if start < 0 {
		start = 0
	}
	for _, token := range tokens[start:] {
		switch token {
		case "internal", "local", "private", "custom", "in-house", "our", "自研", "内部", "本地":
			return true
		}
	}
	return false
}

func localizationContainsWord(text, word string) bool {
	for start := 0; ; {
		index := strings.Index(text[start:], word)
		if index < 0 {
			return false
		}
		index += start
		end := index + len(word)
		leftOK := index == 0 || !localizationASCIIWordByte(text[index-1])
		rightOK := end == len(text) || !localizationASCIIWordByte(text[end])
		if leftOK && rightOK {
			return true
		}
		start = index + 1
		if start >= len(text) {
			return false
		}
	}
}

func localizationASCIIWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}
func codingWebResearchResultLooksFailed(result string) bool {
	lower := strings.ToLower(strings.TrimSpace(result))
	if lower == "" {
		return true
	}
	// toolWebSearch emits this stable header only after receiving a non-empty
	// result slice. Check it before scanning snippets: a legitimate article may
	// itself discuss "no results" or "search failed" and must not turn the whole
	// audited search into a false failure.
	if codingWebResearchHasSuccessfulResultHeader(lower) {
		return false
	}
	for _, marker := range []string{
		"web_search unavailable", "search unavailable", "search failed", "request failed",
		"no search provider", "provider not configured", "timed out", "timeout",
		"no results", "no relevant results", "nothing found",
		"搜索不可用", "搜索失败", "未配置", "超时", "未找到相关结果", "没有找到相关结果",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func codingWebFetchResultLooksFailed(result string) bool {
	if remoteHostDownloadSaved(result) || remoteWebFetchPageRetrieved(result) {
		return false
	}
	if remoteWebFetchHostFailure(result) || remoteWebFetchToolEnvelopeFailed(result) {
		return true
	}
	trimmed := strings.TrimSpace(result)
	lower := strings.ToLower(trimmed)
	if lower == "" {
		return true
	}
	if codingWebFetchEnvelopeHasFailureMarker(trimmed) {
		return true
	}
	// A successful page extraction contains enough title/body material to audit.
	// Tiny acknowledgements such as "ok" or a bare URL do not prove that the
	// declared source was actually read.
	if utf8.RuneCountInString(trimmed) < 24 {
		return true
	}
	return false
}

// codingWebFetchEnvelopeHasFailureMarker matches role refusals in the opening
// line. The phrases are the tool's own wording, not a general "read-only" sentence.
func codingWebFetchEnvelopeHasFailureMarker(result string) bool {
	head := result
	if i := strings.IndexAny(head, "\r\n"); i >= 0 {
		head = head[:i]
	}
	runes := []rune(head)
	if len(runes) > 120 {
		head = string(runes[:120])
	}
	lower := strings.ToLower(head)
	for _, marker := range []string{
		"is not allowed for a read-only coding child",
		"is not allowed for this coding-agent role",
		"is not available for nested role",
		"is unavailable for a read-only repository inquiry",
		"is unavailable for a run/build/demo request",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

var codingWebResearchSuccessHeaderRE = regexp.MustCompile(`(?m)(?:搜索\s+.+?找到|search(?:ed)?\s+.+?found)\s+([1-9][0-9]*)\s+(?:条结果|results?)`)

const localizationWebAuditMaxRunes = 20000

func truncateLocalizationWebAudit(result string) string {
	result = strings.TrimSpace(result)
	runes := []rune(result)
	if len(runes) <= localizationWebAuditMaxRunes {
		return result
	}
	// Search sources and fetch metadata commonly appear near the tail. Preserve
	// both ends so validation does not silently lose a declared URL just because
	// a provider returned a long body or many snippets.
	const marker = "\n…（研究审计内容已截断）…\n"
	markerRunes := []rune(marker)
	available := localizationWebAuditMaxRunes - len(markerRunes)
	head := available * 3 / 4
	tail := available - head
	return string(runes[:head]) + marker + string(runes[len(runes)-tail:])
}

func codingWebResearchHasSuccessfulResultHeader(result string) bool {
	return codingWebResearchSuccessHeaderRE.MatchString(strings.ToLower(strings.TrimSpace(result)))
}

func codingWebResearchSourceCoversAudit(source string, searches []CodingSubAgentSearchResult) bool {
	source = strings.TrimSpace(source)
	if source == "" {
		return false
	}
	if strings.Contains(source, "://") && !localizationResearchSourceIsHTTPURL(source) {
		return false
	}
	for _, search := range searches {
		if !strings.EqualFold(strings.TrimSpace(search.Tool), "web_search") ||
			!search.Succeeded || codingWebResearchResultLooksFailed(search.Summary) {
			continue
		}
		// toolWebSearch repeats the query in its success header. Match sources only
		// against the result body so an echoed query cannot validate itself, while
		// still allowing a genuine result whose title happens to equal the query.
		if localizationAuditContainsSource(localizationWebSearchResultBody(search.Summary), source) {
			return true
		}
	}
	return false
}

func localizationWebSearchResultBody(summary string) string {
	lines := strings.Split(strings.ReplaceAll(summary, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if codingWebResearchHasSuccessfulResultHeader(line) {
			return strings.Join(lines[i+1:], "\n")
		}
		break
	}
	return summary
}

func localizationResearchSourceIsHTTPURL(source string) bool {
	parsed, ok := localizationResearchParsedHTTPURL(source)
	return ok && parsed.User == nil
}

func localizationResearchParsedHTTPURL(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, false
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, false
	}
	if strings.Contains(parsed.Hostname(), "%") || !localizationResearchValidPort(parsed.Port()) {
		return nil, false
	}
	return parsed, true
}

func localizationResearchValidPort(port string) bool {
	if port == "" {
		return true
	}
	value, err := strconv.Atoi(port)
	return err == nil && value >= 1 && value <= 65535
}

func localizationAuditContainsSource(summary, source string) bool {
	summaryLower := strings.ToLower(summary)
	sourceLower := strings.ToLower(strings.TrimSpace(source))
	if sourceLower == "" {
		return false
	}
	// URLs are strong source identities. Match them as bounded URL tokens so a
	// prefix such as https://vendor.example cannot validate a different page.
	if strings.Contains(sourceLower, "://") {
		for _, token := range localizationHTTPURLTokens(summaryLower) {
			if sameLocalizationResearchURL(token, sourceLower) {
				return true
			}
		}
		return false
	}
	// Non-URL source labels need a meaningful title-sized value and bounded
	// occurrence. Tiny fragments such as "docs" are too easy to fabricate.
	if utf8.RuneCountInString(sourceLower) < 8 {
		return false
	}
	for start := 0; ; {
		index := strings.Index(summaryLower[start:], sourceLower)
		if index < 0 {
			return false
		}
		index += start
		end := index + len(sourceLower)
		leftOK := index == 0 || !localizationASCIIWordByte(summaryLower[index-1])
		rightOK := end == len(summaryLower) || !localizationASCIIWordByte(summaryLower[end])
		if leftOK && rightOK {
			return true
		}
		start = index + 1
	}
}

var localizationHTTPURLTokenRE = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `()\[\]{}]+`)

func localizationHTTPURLTokens(text string) []string {
	matches := localizationHTTPURLTokenRE.FindAllString(text, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		match = strings.TrimRight(match, ".,;:!?")
		if match != "" {
			out = append(out, match)
		}
	}
	return out
}

const localizationIncompleteReportGuidance = ` If this is exploration or new-feature work, stop calling report_localization and continue with read/search/edit. Bug-fix reports need ALL of: root_cause_file, causal_path (string array), reproduction, supporting_evidence (string array), research_decision (searched|not_needed|unavailable), research_reason, confidence (number in (0,1]). Example: {"root_cause_file":"src/foo.cpp","causal_path":["caller","foo.bar"],"reproduction":"command X fails with Y","supporting_evidence":["src/foo.cpp:12 takes the failing branch"],"research_decision":"not_needed","research_reason":"failure is fully visible in repository control flow","confidence":0.8}`

const localizationReportNotRequiredMessage = "report_localization skipped: this task is not a bug-fix of existing code. Do not retry this tool. Continue exploring or implementing with read/search/edit tools."

const localizationReportOptionalMessage = "report_localization skipped: a localization report is not required for this turn. Do not retry this tool. Continue with the edit."

func localizationInvalidEvidenceMessage(err error) string {
	if err == nil {
		return "invalid localization evidence"
	}
	msg := "invalid localization evidence: " + err.Error()
	if strings.Contains(err.Error(), "missing required fields") {
		return msg + localizationIncompleteReportGuidance
	}
	return msg
}

func localizationMissingRequiredFields(e CodingSubAgentLocalizationEvidence) []string {
	var missing []string
	if strings.TrimSpace(e.RootCauseFile) == "" {
		missing = append(missing, "root_cause_file")
	}
	if len(e.CausalPath) == 0 {
		missing = append(missing, "causal_path")
	}
	if strings.TrimSpace(e.Reproduction) == "" {
		missing = append(missing, "reproduction")
	}
	if len(e.SupportingEvidence) == 0 {
		missing = append(missing, "supporting_evidence")
	}
	if strings.TrimSpace(e.ResearchDecision) == "" {
		missing = append(missing, "research_decision")
	}
	if strings.TrimSpace(e.ResearchReason) == "" {
		missing = append(missing, "research_reason")
	}
	if e.Confidence == 0 {
		missing = append(missing, "confidence")
	}
	return missing
}

func (s *codingSubAgentLocalizationState) evidenceRevision() (uint64, bool) {
	if s == nil {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.evidence == nil {
		return 0, false
	}
	return s.revision, true
}

func localizationStaleControlPlaneEvidenceDetail(state *codingSubAgentLocalizationState, currentRevision uint64) string {
	stored, ok := state.evidenceRevision()
	if !ok {
		return "missing localization evidence"
	}
	return fmt.Sprintf("previous report is bound to an older control-plane surface (evidence_revision=%d current_revision=%d); re-submit the full report_localization including causal_path, reproduction, supporting_evidence, research_decision, research_reason, and confidence", stored, currentRevision)
}

func localizationEvidenceAcceptedText(revision uint64, evidenceJSON string) string {
	return fmt.Sprintf("localization evidence accepted (control_plane_revision=%d). Matching edits stay authorized on later turns until the tool surface actually changes.\n%s", revision, evidenceJSON)
}

func localizationBugFixEditBlocked(remote bool, detail string) string {
	target := "an existing file"
	if remote {
		target = "remote code"
	}
	return "bug-fix edit blocked: submit report_localization with root-cause evidence before modifying " + target + ": " + detail
}

func validateLocalizationEvidence(e *CodingSubAgentLocalizationEvidence, expectedPath string) error {
	if e == nil {
		return fmt.Errorf("missing localization evidence")
	}
	normalized := normalizeLocalizationEvidence(*e)
	e = &normalized
	if missing := localizationMissingRequiredFields(*e); len(missing) > 0 {
		return fmt.Errorf("missing required fields: %s", strings.Join(missing, ", "))
	}
	if err := validateLocalizationEvidencePath("root_cause_file", e.RootCauseFile); err != nil {
		return err
	}
	if expectedPath != "" && !localizationEvidenceCoversPath(e, expectedPath) {
		return fmt.Errorf("root cause/candidates do not cover edit target %q", expectedPath)
	}
	for i, candidate := range e.Candidates {
		candidate = normalizeLocalizationCandidate(candidate)
		if err := validateLocalizationEvidencePath(fmt.Sprintf("candidates[%d].file", i), candidate.File); err != nil {
			return err
		}
		for previous := 0; previous < i; previous++ {
			if sameLocalizationPath(e.Candidates[previous].File, candidate.File) {
				return fmt.Errorf("candidates[%d].file duplicates candidates[%d].file", i, previous)
			}
		}
		if math.IsNaN(candidate.Score) || math.IsInf(candidate.Score, 0) {
			return fmt.Errorf("candidates[%d].score must be finite", i)
		}
		if len(candidate.SupportingEvidence) == 0 && len(candidate.ContradictingEvidence) == 0 {
			return fmt.Errorf("candidates[%d] requires supporting_evidence or contradicting_evidence", i)
		}
		if len(candidate.SupportingEvidence) > 0 && candidate.Score <= 0 {
			return fmt.Errorf("candidates[%d].score must be greater than 0 when supporting_evidence is present", i)
		}
	}
	decision := strings.ToLower(strings.TrimSpace(e.ResearchDecision))
	if decision != "searched" && decision != "not_needed" && decision != "unavailable" {
		return fmt.Errorf("research_decision must be searched, not_needed, or unavailable")
	}
	if decision == "searched" && len(e.ExternalSources) == 0 {
		return fmt.Errorf("external_sources is required when research_decision is searched")
	}
	if math.IsNaN(e.Confidence) || math.IsInf(e.Confidence, 0) || e.Confidence <= 0 || e.Confidence > 1 {
		return fmt.Errorf("confidence must be greater than 0 and at most 1")
	}
	return nil
}

func validateLocalizationResearchEvidence(taskText string, e *CodingSubAgentLocalizationEvidence, searches []CodingSubAgentSearchResult) error {
	if e == nil {
		return fmt.Errorf("missing localization evidence")
	}
	researchContext := localizationResearchContext(taskText, e)
	decision := strings.ToLower(strings.TrimSpace(e.ResearchDecision))
	successful, attempted := false, false
	relevantSearches := make([]CodingSubAgentSearchResult, 0, len(searches))
	for _, search := range searches {
		if strings.EqualFold(strings.TrimSpace(search.Tool), "web_search") {
			if !localizationResearchQueryRelevant(researchContext, search.Query) {
				continue
			}
			attempted = true
			relevantSearches = append(relevantSearches, search)
			if search.Succeeded && !codingWebResearchResultLooksFailed(search.Summary) {
				successful = true
			}
		}
	}
	if decision == "searched" && !successful {
		return fmt.Errorf("research_decision=searched requires a successful audited web_search query relevant to the reported bug")
	}
	if decision == "searched" {
		for _, source := range e.ExternalSources {
			if !codingWebResearchSourceCoversAudit(source, relevantSearches) {
				return fmt.Errorf("external source %q is not present in relevant audited web_search evidence", source)
			}
		}
		if codingTaskNeedsExternalResearch(researchContext) && !localizationResearchHasFetchedDeclaredSource(researchContext, e.ExternalSources, relevantSearches, searches) {
			return fmt.Errorf("external/version-sensitive research requires a successful audited web_fetch of at least one declared HTTP source")
		}
	}
	if decision == "unavailable" {
		if !attempted {
			return fmt.Errorf("research_decision=unavailable requires an audited web_search attempt")
		}
		if successful {
			return fmt.Errorf("research_decision=unavailable is invalid because web_search returned usable results")
		}
		if !localizationResearchUnavailableAttemptSufficient(researchContext, relevantSearches) {
			return fmt.Errorf("research_decision=unavailable requires two distinct relevant web_search attempts when the first attempt merely returns no results")
		}
	}
	if codingTaskNeedsExternalResearch(researchContext) && decision == "not_needed" {
		return fmt.Errorf("task contains unfamiliar/current/third-party signals; use web_search, or attempt it and report unavailable")
	}
	return nil
}

func localizationResearchDebugSummary(taskText string, e *CodingSubAgentLocalizationEvidence, searches []CodingSubAgentSearchResult) string {
	decision := "missing"
	sources := 0
	if e != nil {
		decision = strings.ToLower(strings.TrimSpace(e.ResearchDecision))
		sources = len(e.ExternalSources)
	}
	researchContext := localizationResearchContext(taskText, e)
	relevant, successful, failed, fetches, auditableFetches := 0, 0, 0, 0, 0
	lastSeq := uint64(0)
	for _, search := range searches {
		if search.seq > lastSeq {
			lastSeq = search.seq
		}
		switch strings.ToLower(strings.TrimSpace(search.Tool)) {
		case "web_search":
			if !localizationResearchQueryRelevant(researchContext, search.Query) {
				continue
			}
			relevant++
			if search.Succeeded && !codingWebResearchResultLooksFailed(search.Summary) {
				successful++
			} else {
				failed++
			}
		case "web_fetch":
			fetches++
			if search.Succeeded && !codingWebFetchResultLooksFailed(search.Summary) &&
				(!search.FetchAuditKnown || search.FetchRangeKnown) {
				auditableFetches++
			}
		}
	}
	return fmt.Sprintf(
		"decision=%s needs_external=%t sources=%d searches_total=%d relevant=%d successful=%d failed=%d fetches=%d auditable_fetches=%d last_seq=%d",
		decision, codingTaskNeedsExternalResearch(researchContext), sources, len(searches), relevant, successful, failed, fetches, auditableFetches, lastSeq,
	)
}

func localizationResearchToolDebugSummary(search CodingSubAgentSearchResult) string {
	tool := strings.ToLower(strings.TrimSpace(search.Tool))
	if tool == "web_search" {
		fingerprint := localizationResearchQueryFingerprint(search.Query)
		queryHash := sha256.Sum256([]byte(fingerprint))
		failedLooking := codingWebResearchResultLooksFailed(search.Summary)
		return fmt.Sprintf("tool=web_search seq=%d success=%t failed_looking=%t failure_kind=%s query_terms=%d query_hash=%x result_runes=%d",
			search.seq, search.Succeeded, failedLooking, localizationResearchSearchDebugFailureKind(search, failedLooking),
			len(strings.Fields(fingerprint)), queryHash[:8], utf8.RuneCountInString(search.Summary))
	}
	if tool == "web_fetch" {
		host := ""
		if parsed, ok := localizationResearchParsedHTTPURL(search.FetchResolvedURL); ok {
			host = strings.ToLower(parsed.Hostname())
		}
		failedLooking := codingWebFetchResultLooksFailed(search.Summary)
		return fmt.Sprintf("tool=web_fetch seq=%d success=%t failed_looking=%t failure_kind=%s host=%q audit_known=%t range_known=%t range=%d-%d/%d has_more=%t result_runes=%d",
			search.seq, search.Succeeded, failedLooking, localizationResearchFetchDebugFailureKind(search, failedLooking), host,
			search.FetchAuditKnown, search.FetchRangeKnown, search.FetchOffset, search.FetchNextOffset,
			search.FetchTotalChars, search.FetchHasMore, utf8.RuneCountInString(search.Summary))
	}
	return fmt.Sprintf("tool=%s seq=%d success=%t", tool, search.seq, search.Succeeded)
}

func localizationResearchSearchDebugFailureKind(search CodingSubAgentSearchResult, failedLooking bool) string {
	if search.Succeeded && !failedLooking {
		return "none"
	}
	if localizationResearchSearchNoResults(search.Summary) {
		return "no_results"
	}
	if localizationResearchSearchTerminalFailure(search.Summary) {
		return "unavailable"
	}
	if !search.Succeeded {
		return "tool_failure"
	}
	return "ambiguous"
}

func localizationResearchFetchDebugFailureKind(search CodingSubAgentSearchResult, failedLooking bool) string {
	if !search.Succeeded {
		return "tool_failure"
	}
	if failedLooking {
		return "invalid_content"
	}
	if search.FetchAuditKnown && !search.FetchRangeKnown {
		return "missing_range_audit"
	}
	return "none"
}

func remoteLocalizationLogProject(c *remoteCodingCallbacks) string {
	if c == nil || c.agent == nil {
		return ""
	}
	return compactCodingSubAgentLogText(c.agent.projectDir, 300)
}

func localizationResearchUnavailableAttemptSufficient(researchContext string, searches []CodingSubAgentSearchResult) bool {
	seenQueries := make(map[string]bool)
	retryableFailures := 0
	for _, search := range searches {
		if !strings.EqualFold(strings.TrimSpace(search.Tool), "web_search") ||
			!localizationResearchQueryRelevant(researchContext, search.Query) ||
			(search.Succeeded && !codingWebResearchResultLooksFailed(search.Summary)) {
			continue
		}
		query := localizationResearchQueryFingerprint(search.Query)
		if query == "" || seenQueries[query] {
			continue
		}
		seenQueries[query] = true
		if localizationResearchSearchNoResults(search.Summary) {
			retryableFailures++
			continue
		}
		if localizationResearchSearchTerminalFailure(search.Summary) {
			// Provider/network/configuration failures are conclusive for the current
			// tool invocation; repeating the same request only wastes time.
			return true
		}
		// Empty, truncated, or otherwise ambiguous failures need a distinct retry.
		retryableFailures++
	}
	return retryableFailures >= 2
}

func localizationResearchQueryFingerprint(query string) string {
	normalized := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '.' || r == '+' || r == '#' {
			return unicode.ToLower(r)
		}
		return ' '
	}, query)
	tokens := strings.Fields(normalized)
	if len(tokens) == 0 {
		return ""
	}
	ignored := map[string]bool{
		"a": true, "an": true, "and": true, "error": true, "for": true, "in": true,
		"of": true, "on": true, "or": true, "please": true, "search": true,
		"the": true, "to": true, "with": true,
	}
	filtered := tokens[:0]
	for _, token := range tokens {
		if !ignored[token] {
			filtered = append(filtered, token)
		}
	}
	tokens = filtered
	if len(tokens) == 0 {
		return ""
	}
	sort.Strings(tokens)
	unique := tokens[:0]
	for _, token := range tokens {
		if len(unique) == 0 || unique[len(unique)-1] != token {
			unique = append(unique, token)
		}
	}
	return strings.Join(unique, " ")
}

func localizationResearchSearchNoResults(summary string) bool {
	lower := strings.ToLower(strings.TrimSpace(summary))
	for _, marker := range []string{"no results", "no relevant results", "nothing found", "未找到相关结果", "没有找到相关结果"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func localizationResearchSearchTerminalFailure(summary string) bool {
	lower := strings.ToLower(strings.TrimSpace(summary))
	if lower == "" {
		return false
	}
	for _, marker := range []string{
		"unavailable", "provider not configured", "no search provider", "invalid api key",
		"unauthorized", "forbidden", "timed out", "timeout", "network error", "connection refused",
		"搜索不可用", "未配置", "无可用搜索", "鉴权失败", "认证失败", "超时", "网络错误", "连接被拒绝",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func localizationResearchHasFetchedDeclaredSource(researchContext string, sources []string, relevantSearches, searches []CodingSubAgentSearchResult) bool {
	declared := make([]string, 0, len(sources))
	for _, source := range sources {
		if localizationResearchSourceIsHTTPURL(source) {
			declared = append(declared, strings.TrimSpace(source))
		}
	}
	for _, source := range declared {
		coveringSearches := make([]CodingSubAgentSearchResult, 0, len(relevantSearches))
		for _, search := range relevantSearches {
			if !strings.EqualFold(strings.TrimSpace(search.Tool), "web_search") ||
				!search.Succeeded || codingWebResearchResultLooksFailed(search.Summary) ||
				!localizationAuditContainsSource(localizationWebSearchResultBody(search.Summary), source) {
				continue
			}
			coveringSearches = append(coveringSearches, search)
		}
		if len(coveringSearches) == 0 {
			continue
		}
		for _, discovery := range coveringSearches {
			var fetches []CodingSubAgentSearchResult
			for _, fetch := range searches {
				if !strings.EqualFold(strings.TrimSpace(fetch.Tool), "web_fetch") ||
					!fetch.Succeeded || codingWebFetchResultLooksFailed(fetch.Summary) ||
					!sameLocalizationResearchURL(fetch.Query, source) {
					continue
				}
				// seq=0 is retained for legacy/unsequenced audit records and unit
				// fixtures. Live local and remote callbacks always assign a sequence.
				if discovery.seq != 0 && fetch.seq != 0 && fetch.seq <= discovery.seq {
					continue
				}
				// Live callbacks mark every web_fetch audit. A live result without the
				// stable read-range metadata is a download/save result or malformed
				// output, not proof that the page body was inspected. Legacy fixtures
				// remain compatible because their audit provenance is unknown.
				if fetch.FetchAuditKnown && !fetch.FetchRangeKnown {
					continue
				}
				if fetch.FetchAuditKnown &&
					!sameLocalizationResearchURL(fetch.FetchResolvedURL, source) &&
					!sameLocalizationResearchOrigin(fetch.FetchResolvedURL, source) {
					continue
				}
				body := localizationWebFetchResultBody(fetch.Summary)
				// Do not force pagination when one page already proves every required
				// precision token. This keeps research fast for large documents.
				if localizationResearchFetchedBodyRelevant(researchContext, body) {
					return true
				}
				fetches = append(fetches, fetch)
			}
			if localizationResearchContinuousFetchesRelevant(researchContext, fetches) {
				return true
			}
		}
	}
	return false
}

var (
	localizationWebFetchRangeRE      = regexp.MustCompile(`(?m)^已读取:\s*(\d+)\s*-\s*(\d+)\s*/\s*(\d+)\s*字符\s*$`)
	localizationWebFetchPaginationRE = regexp.MustCompile(`(?im)^truncated:\s*(true|false)\s*\|\s*has_more:\s*(true|false)\s*\|\s*next_offset:\s*(\d+)\s*$`)
)

func localizationWebFetchPagination(tool string, args map[string]interface{}, result string) (offset, nextOffset, totalChars int, hasMore, known bool) {
	if !strings.EqualFold(strings.TrimSpace(tool), "web_fetch") {
		return 0, 0, 0, false, false
	}
	requestedOffset := localizationIntArg(args, "offset", 0)
	header := localizationWebFetchHeader(result)
	rangeMatch := localizationWebFetchRangeRE.FindStringSubmatch(header)
	pageMatch := localizationWebFetchPaginationRE.FindStringSubmatch(header)
	if len(rangeMatch) != 4 || len(pageMatch) != 4 {
		return requestedOffset, 0, 0, false, false
	}
	start, startErr := strconv.Atoi(rangeMatch[1])
	end, endErr := strconv.Atoi(rangeMatch[2])
	total, totalErr := strconv.Atoi(rangeMatch[3])
	nextOffset, nextErr := strconv.Atoi(pageMatch[3])
	truncated := strings.EqualFold(pageMatch[1], "true")
	hasMore = strings.EqualFold(pageMatch[2], "true")
	if startErr != nil || endErr != nil || totalErr != nil || nextErr != nil ||
		start < 0 || end < start || total < end || nextOffset != end ||
		truncated != hasMore ||
		(hasMore && end >= total) || (!hasMore && end != total) {
		return requestedOffset, 0, 0, false, false
	}
	// The returned range is authoritative. This also handles string-valued
	// offsets accepted by the host's permissive argument decoder without letting
	// an audit-side type mismatch relabel a later page as offset zero.
	return start, nextOffset, total, hasMore, true
}

func localizationWebFetchHeader(result string) string {
	normalized := strings.ReplaceAll(result, "\r\n", "\n")
	if split := strings.Index(normalized, "\n\n"); split >= 0 {
		return normalized[:split]
	}
	return normalized
}

func localizationWebFetchResolvedURL(result string) string {
	for _, line := range strings.Split(localizationWebFetchHeader(result), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trimmed), "url:") {
			return strings.TrimSpace(trimmed[len("url:"):])
		}
	}
	return ""
}

func localizationIntArg(args map[string]interface{}, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	switch value := args[key].(type) {
	case int:
		if value >= 0 {
			return value
		}
	case int64:
		if value >= 0 && value <= math.MaxInt {
			return int(value)
		}
	case float64:
		if value >= 0 && value <= math.MaxInt && value == math.Trunc(value) {
			return int(value)
		}
	case json.Number:
		if parsed, err := strconv.Atoi(string(value)); err == nil && parsed >= 0 {
			return parsed
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && parsed >= 0 {
			return parsed
		}
	}
	return fallback
}

// localizationResearchContinuousFetchesRelevant combines only a continuous,
// non-overlapping chain beginning at offset zero. Duplicate offsets are ignored
// after the first observation, so repeated first-page reads cannot manufacture
// evidence. Reading to EOF is unnecessary once the accumulated chain proves all
// required tokens.
func localizationResearchContinuousFetchesRelevant(researchContext string, fetches []CodingSubAgentSearchResult) bool {
	known := make([]CodingSubAgentSearchResult, 0, len(fetches))
	for _, fetch := range fetches {
		if fetch.FetchRangeKnown {
			known = append(known, fetch)
		}
	}
	sort.SliceStable(known, func(i, j int) bool {
		if known[i].FetchOffset == known[j].FetchOffset {
			return known[i].seq < known[j].seq
		}
		return known[i].FetchOffset < known[j].FetchOffset
	})
	expected := 0
	expectedTotal := -1
	seenOffsets := make(map[int]bool, len(known))
	var bodies []string
	for _, fetch := range known {
		if seenOffsets[fetch.FetchOffset] {
			continue
		}
		seenOffsets[fetch.FetchOffset] = true
		if fetch.FetchOffset != expected {
			break
		}
		if expectedTotal >= 0 && fetch.FetchTotalChars != expectedTotal {
			break
		}
		expectedTotal = fetch.FetchTotalChars
		bodies = append(bodies, localizationWebFetchResultBody(fetch.Summary))
		expected = fetch.FetchNextOffset
		if localizationResearchFetchedBodyRelevant(researchContext, strings.Join(bodies, "\n")) {
			return true
		}
		if !fetch.FetchHasMore {
			break
		}
	}
	return false
}

func localizationWebFetchResultBody(summary string) string {
	normalized := strings.ReplaceAll(summary, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	sawFetchMetadata := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(trimmed, "标题:") || strings.HasPrefix(trimmed, "URL:") ||
			strings.HasPrefix(trimmed, "类型:") || strings.HasPrefix(trimmed, "已读取:") ||
			strings.HasPrefix(lower, "truncated:") {
			sawFetchMetadata = true
			continue
		}
		if sawFetchMetadata && trimmed == "" {
			return strings.Join(lines[i+1:], "\n")
		}
		if !sawFetchMetadata && trimmed != "" {
			return summary
		}
	}
	if sawFetchMetadata {
		return ""
	}
	return summary
}

func localizationResearchFetchedBodyRelevant(researchContext, summary string) bool {
	contextTokens := localizationResearchTokenRE.FindAllString(strings.ToLower(researchContext), -1)
	summaryTokens := localizationResearchTokenRE.FindAllString(strings.ToLower(summary), -1)
	if len(contextTokens) == 0 || len(summaryTokens) == 0 {
		return false
	}
	// Precise versions and diagnostics are the strongest evidence that the page
	// actually addresses the concrete failure, rather than merely being a fetched
	// URL with generic boilerplate.
	precision := localizationResearchRequiredPrecisionTokens(contextTokens)
	if len(precision) > 0 {
		for _, token := range precision {
			if !localizationResearchTokensContain(summaryTokens, token) {
				return false
			}
		}
		return true
	}
	generic := map[string]bool{
		"api": true, "bug": true, "client": true, "compatibility": true,
		"dependency": true, "docs": true, "documentation": true, "error": true,
		"failure": true, "fix": true, "guide": true, "official": true,
		"request": true, "response": true, "sdk": true, "version": true,
	}
	for _, token := range contextTokens {
		if !localizationResearchIdentityToken(token, generic) {
			continue
		}
		if localizationResearchTokensContain(summaryTokens, token) {
			return true
		}
	}
	return false
}

func sameLocalizationResearchURL(a, b string) bool {
	normalize := func(raw string) string {
		parsed, ok := localizationResearchParsedHTTPURL(raw)
		if !ok || parsed.User != nil {
			return ""
		}
		host := strings.ToLower(parsed.Hostname())
		port := parsed.Port()
		if port == "" || parsed.Scheme == "https" && port == "443" || parsed.Scheme == "http" && port == "80" {
			parsed.Host = host
		} else {
			parsed.Host = host + ":" + port
		}
		parsed.Fragment = ""
		if parsed.Path != "/" {
			parsed.Path = strings.TrimSuffix(parsed.Path, "/")
		}
		return parsed.String()
	}
	left, right := normalize(a), normalize(b)
	return left != "" && left == right
}

func sameLocalizationResearchOrigin(a, b string) bool {
	type origin struct {
		scheme string
		host   string
		port   string
	}
	parse := func(raw string) (origin, bool) {
		parsed, ok := localizationResearchParsedHTTPURL(raw)
		if !ok || parsed.User != nil {
			return origin{}, false
		}
		scheme := parsed.Scheme
		host := strings.ToLower(parsed.Hostname())
		port := parsed.Port()
		if port == "" {
			if scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		return origin{scheme: scheme, host: host, port: port}, host != ""
	}
	left, leftOK := parse(a)
	right, rightOK := parse(b)
	if !leftOK || !rightOK || left.host != right.host {
		return false
	}
	if left.scheme == right.scheme {
		return left.port == right.port
	}
	return left.scheme == "https" && right.scheme == "http" && left.port == "443" && right.port == "80"
}

func localizationResearchContext(taskText string, e *CodingSubAgentLocalizationEvidence) string {
	if e == nil {
		return taskText
	}
	parts := []string{
		taskText,
		e.Reproduction,
		e.Signal.ExpectedBehavior,
		e.Signal.ActualBehavior,
		e.Signal.Reproduction,
	}
	parts = append(parts, e.Signal.ErrorStrings...)
	parts = append(parts, e.Signal.StackFrames...)
	parts = append(parts, e.Signal.EntryPoints...)
	parts = append(parts, e.CausalPath...)
	parts = append(parts, e.SupportingEvidence...)
	return strings.Join(parts, "\n")
}

var localizationResearchTokenRE = regexp.MustCompile(`[a-z0-9][a-z0-9._+/#-]*`)

func localizationResearchQueryRelevant(taskText, query string) bool {
	taskText = strings.ToLower(strings.TrimSpace(taskText))
	query = strings.ToLower(strings.TrimSpace(query))
	if taskText == "" || query == "" {
		return false
	}
	// Product names, package names, versions, error codes, and API identifiers
	// survive this tokenization. Generic debugging words do not count: otherwise
	// a query such as "how to fix error" could satisfy every task.
	generic := map[string]bool{
		"a": true, "after": true, "an": true, "and": true, "api": true, "bug": true,
		"compatibility": true, "crash": true, "dependency": true, "driver": true,
		"error": true, "exception": true, "fail": true, "failed": true, "failing": true,
		"failure": true, "fix": true, "for": true, "framework": true, "guide": true,
		"how": true, "in": true, "issue": true, "latest": true, "library": true,
		"module": true, "of": true, "on": true, "package": true, "problem": true,
		"party": true, "protocol": true, "sdk": true, "the": true, "third": true,
		"third-party": true, "to": true,
		"unknown": true, "upgrade": true, "upgraded": true, "vendor": true,
		"version": true, "with": true,
	}
	rawTaskTokens := localizationResearchTokenRE.FindAllString(taskText, -1)
	rawQueryTokens := localizationResearchTokenRE.FindAllString(query, -1)
	// When localization has already surfaced a precise version or diagnostic
	// code, retain it in the query. A component-name-only search is too broad to
	// verify the concrete failure the agent is about to fix.
	for _, required := range localizationResearchRequiredPrecisionTokens(rawTaskTokens) {
		if !localizationResearchTokensContain(rawQueryTokens, required) {
			return false
		}
	}
	taskTokens := map[string]bool{}
	for _, token := range rawTaskTokens {
		if localizationResearchIdentityToken(token, generic) {
			taskTokens[token] = true
		}
	}
	for _, token := range rawQueryTokens {
		if taskTokens[token] {
			return true
		}
	}
	// A fully non-ASCII report may legitimately be searched using an English
	// translation. Require a substantive query, while tasks containing product
	// identifiers must retain at least one of them in the search.
	if len(taskTokens) == 0 {
		if len(rawTaskTokens) > 0 {
			taskDomains := localizationResearchDomainTokens(rawTaskTokens)
			for domain := range localizationResearchDomainTokens(rawQueryTokens) {
				if taskDomains[domain] {
					return true
				}
			}
			return false
		}
		for _, token := range rawQueryTokens {
			if len(token) >= 3 && !generic[token] {
				return true
			}
		}
		return len(localizationResearchDomainTokens(rawQueryTokens)) > 0
	}
	return false
}

func localizationResearchRequiredPrecisionTokens(tokens []string) []string {
	// Reproduction logs may contain dates, hashes and incidental identifiers.
	// Bound mandatory precision so the resulting search remains practical.
	versions := make([]string, 0, 2)
	canonicalDiagnostics := make([]string, 0, 2)
	vendorDiagnostics := make([]string, 0, 2)
	seen := map[string]bool{}
	for index, token := range tokens {
		token = strings.ToLower(strings.TrimSpace(token))
		if token == "" || seen[token] {
			continue
		}
		if localizationResearchVersionToken(token) && len(versions) < 2 {
			seen[token] = true
			versions = append(versions, token)
			continue
		}
		if localizationResearchCanonicalDiagnosticToken(token) && len(canonicalDiagnostics) < 2 {
			seen[token] = true
			canonicalDiagnostics = append(canonicalDiagnostics, token)
			continue
		}
		if localizationResearchHTTPStatusToken(tokens, index) && len(canonicalDiagnostics) < 2 {
			seen[token] = true
			canonicalDiagnostics = append(canonicalDiagnostics, token)
			continue
		}
		if localizationResearchDiagnosticToken(token) && len(vendorDiagnostics) < 2 {
			seen[token] = true
			vendorDiagnostics = append(vendorDiagnostics, token)
		}
	}
	diagnostics := append(canonicalDiagnostics, vendorDiagnostics...)
	if len(diagnostics) > 2 {
		diagnostics = diagnostics[:2]
	}
	return append(versions, diagnostics...)
}

func localizationResearchHTTPStatusToken(tokens []string, index int) bool {
	if index < 0 || index >= len(tokens) {
		return false
	}
	token := strings.TrimSpace(tokens[index])
	if len(token) != 3 {
		return false
	}
	status, err := strconv.Atoi(token)
	if err != nil || status < 400 || status > 599 {
		return false
	}
	// A bare three-digit number may be a line, port fragment, or issue number.
	// Require nearby protocol/status language before treating it as an exact
	// external diagnostic that every research query must retain.
	for offset := 1; offset <= 2; offset++ {
		for _, neighbor := range []int{index - offset, index + offset} {
			if neighbor < 0 || neighbor >= len(tokens) {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(tokens[neighbor])) {
			case "http", "https", "status", "statuscode", "response", "responsecode":
				return true
			}
		}
	}
	return false
}

func localizationResearchTokensContain(tokens []string, want string) bool {
	for _, token := range tokens {
		if strings.EqualFold(strings.TrimSpace(token), want) {
			return true
		}
	}
	return false
}

func localizationResearchVersionToken(token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	prefixed := strings.HasPrefix(token, "v")
	trimmed := strings.TrimPrefix(token, "v")
	if trimmed == "" || !prefixed && !strings.Contains(trimmed, ".") {
		return false
	}
	for _, r := range trimmed {
		if (r < '0' || r > '9') && r != '.' && r != '-' && r != '_' {
			return false
		}
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	if !prefixed && len(parts) >= 3 && len(parts[0]) == 4 {
		if year, err := strconv.Atoi(parts[0]); err == nil && year >= 1900 && year <= 2100 {
			return false
		}
	}
	return true
}

func localizationResearchDiagnosticToken(token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	if len(token) < 4 || len(token) > 32 || localizationResearchVersionToken(token) {
		return false
	}
	if localizationResearchCanonicalDiagnosticToken(token) {
		return true
	}
	letters, digits := 0, 0
	for _, r := range token {
		if r >= 'a' && r <= 'z' {
			letters++
		} else if r >= '0' && r <= '9' {
			digits++
		} else {
			return false
		}
	}
	return letters >= 1 && letters <= 3 && digits >= 3 && digits <= 6
}

func localizationResearchCanonicalDiagnosticToken(token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	for _, prefix := range []string{"err_", "error_", "cve-"} {
		if strings.HasPrefix(token, prefix) {
			return true
		}
	}
	return false
}

func localizationResearchDomainTokens(tokens []string) map[string]bool {
	out := map[string]bool{}
	for _, token := range tokens {
		switch strings.ToLower(strings.TrimSpace(token)) {
		case "api", "compatibility", "dependency", "driver", "framework", "library", "module", "package", "protocol", "sdk", "vendor", "version":
			out[strings.ToLower(strings.TrimSpace(token))] = true
		}
	}
	return out
}

func localizationResearchIdentityToken(token string, generic map[string]bool) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	if len(token) < 3 || generic[token] {
		return false
	}
	// A version number is valuable search context but not an identity. Matching
	// only "v2" or "4.2" can connect an unrelated result to any versioned bug.
	trimmed := strings.TrimPrefix(token, "v")
	if trimmed != "" {
		versionLike := true
		for _, r := range trimmed {
			if (r < '0' || r > '9') && r != '.' && r != '-' && r != '_' {
				versionLike = false
				break
			}
		}
		if versionLike {
			return false
		}
	}
	return true
}

func localizationEvidenceCoversPath(e *CodingSubAgentLocalizationEvidence, path string) bool {
	if e == nil {
		return false
	}
	if sameLocalizationPath(e.RootCauseFile, path) {
		return true
	}
	for _, candidate := range e.Candidates {
		if sameLocalizationPath(candidate.File, path) && localizationCandidateAuthorizesEdit(candidate) {
			return true
		}
	}
	// Focused regression tests are legitimate secondary edits when explicitly
	// named in the evidence report.
	for _, test := range e.FocusedTests {
		if localizationPathLooksLikeTestSource(path) && localizationFocusedTestNamesPath(test, path) {
			return true
		}
	}
	return false
}

func localizationCandidateAuthorizesEdit(candidate CodingSubAgentLocalizationCandidate) bool {
	candidate = normalizeLocalizationCandidate(candidate)
	return candidate.Score > 0 && !math.IsNaN(candidate.Score) && !math.IsInf(candidate.Score, 0) && len(candidate.SupportingEvidence) > 0
}

func localizationPathLooksLikeTestSource(path string) bool {
	path = strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if path == "" {
		return false
	}
	base := filepath.Base(path)
	return strings.Contains(path, "/test/") || strings.Contains(path, "/tests/") ||
		strings.Contains(path, "/__tests__/") || strings.HasPrefix(path, "test/") ||
		strings.HasPrefix(path, "tests/") || strings.HasPrefix(base, "test_") ||
		strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, "_test.py") ||
		strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
}

func localizationFocusedTestNamesPath(test, path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	for _, token := range strings.Fields(test) {
		token = strings.Trim(token, "\"'`[](){},;:")
		if token != "" && sameLocalizationPath(token, path) {
			return true
		}
	}
	return false
}

func summarizeLocalizationQuality(taskText string, existingFilesModified []string, e *CodingSubAgentLocalizationEvidence, searches []CodingSubAgentSearchResult) string {
	if len(existingFilesModified) == 0 || !codingTaskNeedsLocalization(taskText) {
		return ""
	}
	if err := validateLocalizationEvidence(e, ""); err != nil {
		return "bug localization quality gate failed: " + err.Error()
	}
	if err := validateLocalizationResearchEvidence(taskText, e, searches); err != nil {
		return "bug localization research gate failed: " + err.Error()
	}
	rootCauseModified := false
	for _, file := range existingFilesModified {
		if sameLocalizationPath(e.RootCauseFile, file) {
			rootCauseModified = true
			continue
		}
		if !localizationEvidenceCoversPath(e, file) {
			return fmt.Sprintf("bug localization quality gate failed: modified existing file %q is not covered by root cause, supported candidates, or an explicitly named focused test", file)
		}
	}
	if rootCauseModified {
		return ""
	}
	return fmt.Sprintf("bug localization quality gate failed: root cause %q does not match any modified existing file", e.RootCauseFile)
}

func sameLocalizationPath(a, b string) bool {
	rawA, rawB := strings.TrimSpace(a), strings.TrimSpace(b)
	a = filepath.ToSlash(filepath.Clean(rawA))
	b = filepath.ToSlash(filepath.Clean(rawB))
	windowsPath := localizationPathIsWindowsAbs(rawA) || localizationPathIsWindowsAbs(rawB)
	equal := func(left, right string) bool {
		if windowsPath {
			return strings.EqualFold(left, right)
		}
		return left == right
	}
	hasSuffix := func(value, suffix string) bool {
		if windowsPath {
			return strings.HasSuffix(strings.ToLower(value), strings.ToLower(suffix))
		}
		return strings.HasSuffix(value, suffix)
	}
	if equal(a, b) {
		return true
	}
	// Suffix matching is only for an absolute-vs-relative comparison. Treating
	// two different relative paths (or a bare basename and a nested path) as the
	// same could authorize an edit to the wrong same-named file.
	absA, absB := localizationPathIsAbs(rawA), localizationPathIsAbs(rawB)
	if absA == absB {
		return false
	}
	if absA {
		return hasSuffix(a, "/"+b)
	}
	return hasSuffix(b, "/"+a)
}

func localizationPathIsAbs(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	// Remote paths are POSIX paths even when the coordinator runs on Windows,
	// where filepath.IsAbs("/repo/file.go") is false.
	return filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "/")
}

func localizationPathIsWindowsAbs(path string) bool {
	path = strings.TrimSpace(filepath.ToSlash(path))
	driveAbs := len(path) >= 3 && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) && path[1] == ':' && path[2] == '/'
	return driveAbs || strings.HasPrefix(path, "//")
}

func buildCodeNavigationToolDefinition() map[string]interface{} {
	return buildRemoteToolDef(codeNavigationToolName,
		"Explore source structure with codegraph. Use node for one symbol, file_symbols for a file, callers or callees for call edges, and explore for an area overview. A returned hit is evidence. A different symbol, file, or call edge is a new code_navigation call. A text search that already returned lines also counts. If the codegraph command is missing, tries npm install -g @colbymchenry/codegraph once; if the project has no .codegraph/ index, tries codegraph init.",
		map[string]interface{}{
			"operation": map[string]interface{}{"type": "string", "enum": []string{"explore", "node", "workspace_symbol", "definition", "references", "implementation", "callers", "callees", "file_symbols"}},
			"query":     map[string]interface{}{"type": "string", "description": "Symbol, file, or code question"},
			"file":      map[string]interface{}{"type": "string", "description": "Optional context file"},
			"line":      map[string]interface{}{"type": "number", "description": "Optional 1-based line"},
			"column":    map[string]interface{}{"type": "number", "description": "Optional 1-based column"},
			"depth":     map[string]interface{}{"type": "number", "description": "Traversal depth, default 2, max 5"},
		}, []string{"operation", "query"})
}

func buildReportLocalizationToolDefinition() map[string]interface{} {
	return buildRemoteToolDef(reportLocalizationToolName,
		"Submit structured root-cause evidence before editing an existing file for a bug fix. Do not call this for exploration or new-feature work. The report becomes an enforced audit gate.",
		map[string]interface{}{
			"root_cause_file":     map[string]interface{}{"type": "string", "minLength": 1},
			"root_cause_symbol":   map[string]interface{}{"type": "string"},
			"causal_path":         map[string]interface{}{"type": "array", "minItems": 1, "items": map[string]interface{}{"type": "string", "minLength": 1}},
			"reproduction":        map[string]interface{}{"type": "string", "minLength": 1},
			"supporting_evidence": map[string]interface{}{"type": "array", "minItems": 1, "items": map[string]interface{}{"type": "string", "minLength": 1}},
			"rejected_hypotheses": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"focused_tests":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"research_decision":   map[string]interface{}{"type": "string", "enum": []string{"searched", "not_needed", "unavailable"}, "description": "searched after web_search; not_needed only for repository-internal facts; unavailable only after a failed search attempt"},
			"research_reason":     map[string]interface{}{"type": "string", "minLength": 1, "description": "Why external research was needed or safely unnecessary/unavailable"},
			"external_sources":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "URLs/titles actually found; required for searched"},
			"confidence":          map[string]interface{}{"type": "number", "exclusiveMinimum": 0, "maximum": 1},
			"candidates": map[string]interface{}{"type": "array", "items": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"file":                   map[string]interface{}{"type": "string", "minLength": 1},
					"symbol":                 map[string]interface{}{"type": "string"},
					"score":                  map[string]interface{}{"type": "number"},
					"supporting_evidence":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"contradicting_evidence": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"next_probe":             map[string]interface{}{"type": "string"},
				},
				"required": []string{"file", "score"},
			}},
		}, []string{"root_cause_file", "causal_path", "reproduction", "supporting_evidence", "research_decision", "research_reason", "confidence"})
}

func localizationEvidenceFromArgs(args map[string]interface{}, signal CodingSubAgentBugSignal) (CodingSubAgentLocalizationEvidence, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return CodingSubAgentLocalizationEvidence{}, err
	}
	var e CodingSubAgentLocalizationEvidence
	if err := json.Unmarshal(raw, &e); err != nil {
		return e, err
	}
	e.Signal = signal
	e = normalizeLocalizationEvidence(e)
	if err := validateLocalizationEvidence(&e, ""); err != nil {
		return e, err
	}
	return e, nil
}

func (c *codingSubAgentCallbacks) executeReportLocalization(args map[string]interface{}) codingToolExecutionResult {
	if c == nil {
		return codingToolExecutionResult{Text: "localization state unavailable", Outcome: codingToolOutcomeFailed}
	}
	if c.bugInvestigationNeedsReviewChild() {
		return codingToolExecutionResult{Text: codingReviewChildRequiredMessage, Outcome: codingToolOutcomeBlocked}
	}
	if !c.codingQualityGateOn() {
		log.Printf("[coding-localization] report skipped stage=quality_gate_off task=%d", taskDisplayNumber(c.task))
		return codingToolExecutionResult{Text: localizationReportOptionalMessage, Outcome: codingToolOutcomeSuccess}
	}
	text := ""
	if c.task != nil {
		text = c.task.Title + "\n" + c.task.Description
	}
	if strings.TrimSpace(text) != "" && !codingTaskNeedsLocalization(text) {
		log.Printf("[coding-localization] report skipped stage=not_bug task=%d", taskDisplayNumber(c.task))
		return codingToolExecutionResult{Text: localizationReportNotRequiredMessage, Outcome: codingToolOutcomeSuccess}
	}
	e, err := localizationEvidenceFromArgs(args, extractCodingSubAgentBugSignal(text))
	if err != nil {
		log.Printf("[coding-localization] report rejected stage=evidence task=%d error=%q", taskDisplayNumber(c.task), compactCodingSubAgentLogText(err.Error(), 500))
		return codingToolExecutionResult{Text: localizationInvalidEvidenceMessage(err), Outcome: codingToolOutcomeFailed}
	}
	searches := c.getSearchesRun()
	if err := validateLocalizationResearchEvidence(text, &e, searches); err != nil {
		log.Printf("[coding-localization] report rejected stage=research task=%d root=%q confidence=%.2f %s error=%q",
			taskDisplayNumber(c.task), compactCodingSubAgentLogText(e.RootCauseFile, 240), e.Confidence,
			localizationResearchDebugSummary(text, &e, searches), compactCodingSubAgentLogText(err.Error(), 500))
		return codingToolExecutionResult{Text: "invalid localization research evidence: " + err.Error(), Outcome: codingToolOutcomeFailed}
	}
	revision := c.storeLocalizationForCurrentControlPlaneRevision(e)
	log.Printf("[coding-localization] report accepted task=%d root=%q symbol=%q candidates=%d confidence=%.2f %s",
		taskDisplayNumber(c.task), compactCodingSubAgentLogText(e.RootCauseFile, 240), compactCodingSubAgentLogText(e.RootCauseSymbol, 160),
		len(e.Candidates), e.Confidence, localizationResearchDebugSummary(text, &e, searches))
	accepted := c.localization.snapshotForRevision(revision)
	out, _ := json.MarshalIndent(accepted, "", "  ")
	return codingToolExecutionResult{Text: localizationEvidenceAcceptedText(revision, string(out)), Outcome: codingToolOutcomeSuccess}
}

func (c *codingSubAgentCallbacks) requireLocalizationBeforeExistingBugEdit(path string, created bool) string {
	if c == nil || created || (c.subagent != nil && c.subagent.horizonPosture) || !c.codingQualityGateOn() || c.task == nil || !codingTaskNeedsLocalization(c.task.Title+"\n"+c.task.Description) {
		return ""
	}
	if c.bugInvestigationNeedsReviewChild() {
		return codingReviewChildRequiredMessage
	}
	e := c.localizationForCurrentControlPlaneRevision()
	if e == nil {
		detail := localizationStaleControlPlaneEvidenceDetail(&c.localization, c.currentControlPlaneRevision())
		log.Printf("[coding-localization] edit blocked stage=evidence task=%d path=%q error=%q",
			taskDisplayNumber(c.task), compactCodingSubAgentLogText(c.displayProjectPath(path), 300), compactCodingSubAgentLogText(detail, 500))
		return localizationBugFixEditBlocked(false, detail)
	}
	if err := validateLocalizationEvidence(e, c.displayProjectPath(path)); err != nil {
		log.Printf("[coding-localization] edit blocked stage=evidence task=%d path=%q error=%q",
			taskDisplayNumber(c.task), compactCodingSubAgentLogText(c.displayProjectPath(path), 300), compactCodingSubAgentLogText(err.Error(), 500))
		return localizationBugFixEditBlocked(false, err.Error())
	}
	searches := c.getSearchesRun()
	if err := validateLocalizationResearchEvidence(c.task.Title+"\n"+c.task.Description, e, searches); err != nil {
		log.Printf("[coding-localization] edit blocked stage=research task=%d path=%q %s error=%q",
			taskDisplayNumber(c.task), compactCodingSubAgentLogText(c.displayProjectPath(path), 300),
			localizationResearchDebugSummary(c.task.Title+"\n"+c.task.Description, e, searches), compactCodingSubAgentLogText(err.Error(), 500))
		return "bug-fix edit blocked: localization research evidence is no longer valid: " + err.Error()
	}
	log.Printf("[coding-localization] edit authorized task=%d path=%q root=%q",
		taskDisplayNumber(c.task), compactCodingSubAgentLogText(c.displayProjectPath(path), 300), compactCodingSubAgentLogText(e.RootCauseFile, 240))
	return ""
}

func (c *remoteCodingCallbacks) executeRemoteReportLocalization(args map[string]interface{}) string {
	if c == nil {
		return "localization state unavailable"
	}
	if c.bugInvestigationNeedsReviewChild() {
		return codingReviewChildRequiredMessage
	}
	if !c.remoteQualityGateEnabled() {
		log.Printf("[remote-localization] report skipped stage=quality_gate_off project=%q", remoteLocalizationLogProject(c))
		return localizationReportOptionalMessage
	}
	taskText := c.task + "\n" + c.taskContext
	if strings.TrimSpace(taskText) != "" && !codingTaskNeedsLocalization(taskText) {
		log.Printf("[remote-localization] report skipped stage=not_bug project=%q", remoteLocalizationLogProject(c))
		return localizationReportNotRequiredMessage
	}
	e, err := localizationEvidenceFromArgs(args, extractCodingSubAgentBugSignal(taskText))
	if err != nil {
		log.Printf("[remote-localization] report rejected stage=evidence project=%q error=%q",
			remoteLocalizationLogProject(c), compactCodingSubAgentLogText(err.Error(), 500))
		return localizationInvalidEvidenceMessage(err)
	}
	if err := validateLocalizationResearchEvidence(c.task+"\n"+c.taskContext, &e, c.searchesRun); err != nil {
		log.Printf("[remote-localization] report rejected stage=research project=%q root=%q confidence=%.2f %s error=%q",
			remoteLocalizationLogProject(c), compactCodingSubAgentLogText(e.RootCauseFile, 240), e.Confidence,
			localizationResearchDebugSummary(c.task+"\n"+c.taskContext, &e, c.searchesRun), compactCodingSubAgentLogText(err.Error(), 500))
		return "invalid localization research evidence: " + err.Error()
	}
	revision := c.storeLocalizationForCurrentControlPlaneRevision(e)
	log.Printf("[remote-localization] report accepted project=%q root=%q symbol=%q candidates=%d confidence=%.2f %s",
		remoteLocalizationLogProject(c), compactCodingSubAgentLogText(e.RootCauseFile, 240),
		compactCodingSubAgentLogText(e.RootCauseSymbol, 160), len(e.Candidates), e.Confidence,
		localizationResearchDebugSummary(c.task+"\n"+c.taskContext, &e, c.searchesRun))
	accepted := c.localization.snapshotForRevision(revision)
	out, _ := json.MarshalIndent(accepted, "", "  ")
	return localizationEvidenceAcceptedText(revision, string(out))
}

func (c *remoteCodingCallbacks) requireRemoteLocalizationBeforeBugEdit(args map[string]interface{}, definitelyExisting bool) string {
	if c == nil || !c.remoteQualityGateEnabled() || !codingTaskNeedsLocalization(c.task+"\n"+c.taskContext) {
		return ""
	}
	path := remoteArgStr(args, "path")
	if path == "" {
		return ""
	}
	// ssh_edit_file always targets an existing file. ssh_write_file may create a
	// new file, but when localization already points elsewhere it must not bypass
	// the root-cause gate by rewriting that existing target wholesale.
	e := c.localizationForCurrentControlPlaneRevision()
	if !definitelyExisting {
		resolved := remoteCleanPath(c.resolvePath(path))
		exists, tracked := c.knownExisting[resolved]
		if !tracked {
			log.Printf("[remote-localization] edit blocked stage=existence project=%q path=%q error=%q",
				remoteLocalizationLogProject(c), compactCodingSubAgentLogText(path, 300), "target existence is unknown")
			return "bug-fix write blocked: use ssh_read_file/code_navigation to determine whether the target exists, then submit report_localization before editing existing code"
		}
		if !exists {
			log.Printf("[remote-localization] edit exempt reason=new_file project=%q path=%q",
				remoteLocalizationLogProject(c), compactCodingSubAgentLogText(path, 300))
			return ""
		}
	}
	if c.bugInvestigationNeedsReviewChild() {
		return codingReviewChildRequiredMessage
	}
	if e == nil {
		detail := localizationStaleControlPlaneEvidenceDetail(&c.localization, c.currentControlPlaneRevision())
		log.Printf("[remote-localization] edit blocked stage=evidence project=%q path=%q error=%q",
			remoteLocalizationLogProject(c), compactCodingSubAgentLogText(path, 300), compactCodingSubAgentLogText(detail, 500))
		return localizationBugFixEditBlocked(true, detail)
	}
	if err := validateLocalizationEvidence(e, path); err != nil {
		log.Printf("[remote-localization] edit blocked stage=evidence project=%q path=%q error=%q",
			remoteLocalizationLogProject(c), compactCodingSubAgentLogText(path, 300), compactCodingSubAgentLogText(err.Error(), 500))
		return localizationBugFixEditBlocked(true, err.Error())
	}
	if err := validateLocalizationResearchEvidence(c.task+"\n"+c.taskContext, e, c.searchesRun); err != nil {
		log.Printf("[remote-localization] edit blocked stage=research project=%q path=%q %s error=%q",
			remoteLocalizationLogProject(c), compactCodingSubAgentLogText(path, 300),
			localizationResearchDebugSummary(c.task+"\n"+c.taskContext, e, c.searchesRun), compactCodingSubAgentLogText(err.Error(), 500))
		return "bug-fix edit blocked: localization research evidence is no longer valid: " + err.Error()
	}
	log.Printf("[remote-localization] edit authorized project=%q path=%q root=%q",
		remoteLocalizationLogProject(c), compactCodingSubAgentLogText(path, 300), compactCodingSubAgentLogText(e.RootCauseFile, 240))
	return ""
}

type codeNavigationOutput struct {
	Backend      string `json:"backend"`
	Operation    string `json:"operation"`
	Query        string `json:"query"`
	Output       string `json:"output"`
	Truncated    bool   `json:"truncated,omitempty"`
	ContinueWith string `json:"continue_with,omitempty"`
}

// codegraphKeepUsingHint is attached to a real codegraph hit. The hit is
// evidence. Naming the next lookup must not retract this one: "an earlier
// miss is stale" was read as "the search that just returned did not happen."
const codegraphKeepUsingHint = "This codegraph lookup succeeded; the lines above are the current source and are evidence. Do not repeat this search, and do not read_file or ripgrep a symbol already shown here. The next symbol, file, caller, or callee lookup should call code_navigation (node, file_symbols, callers, or callees)."

// codegraphExploreRemainderHint is for an explore that was narrowed to the
// named directory or that left files without a body. The keep-using hint
// only mentioned symbols already shown, and the model listed the directory
// and read build files to find the rest.
const codegraphExploreRemainderHint = "This codegraph lookup succeeded; the lines above are the current source and are evidence. For a path listed below that has no body here, call code_navigation with operation file_symbols and that path, or node with the symbol name. list_directory repeats this map. read_file remains for build and documentation files CodeGraph does not index."

// codegraphListedSourceSteer is appended to a directory listing that sits
// inside a tree explore already returned. The listing stays, so CMakeLists
// and README remain visible.
const codegraphListedSourceSteer = "CodeGraph already mapped source files under this directory. The next source lookup is code_navigation with operation file_symbols and the path, or node with the symbol name. read_file is for build and documentation files CodeGraph does not index, such as CMakeLists.txt and README."

// codegraphNamesHint is for a hit that lists names or locations and does not
// include a definition. Calling that list the current source made the model
// edit from the map, or read the whole file, instead of asking for the body.
const codegraphNamesHint = "This codegraph lookup succeeded with names and locations. Those names are evidence. Do not repeat this search. The body is a new lookup: call code_navigation with operation node and a name below. Do not read_file the file to find that body."

// codegraphFileMapHint is for a file lookup. The symbol list plus the
// file-scope declarations are the survey. Reading the whole file repeats it.
const codegraphFileMapHint = "This codegraph lookup succeeded with the file structure. The symbol names, locations, includes, and file-scope declarations are the map. Do not read_file or ripgrep this file to survey its sections or globals. A body is a new lookup: call code_navigation with operation node and a name below."

// codegraphIndexedFileMissHint is CodeGraph's own "this file is not in the
// index" sentence. That result is not source. read_file is how it is read.
const codegraphIndexedFileMissHint = "CodeGraph has no indexed file by this name. Read it with read_file. Do not repeat this lookup, and do not treat this result as the file's source."

// codegraphEmptyFileHint is for a file the index knows but holds no symbols
// in (a comment-only or package-clause-only file). There is no symbol body
// for node to return, so the symbol edit gate cannot apply; read_file is the
// only way to obtain its bytes.
const codegraphEmptyFileHint = "CodeGraph reports no indexed symbols in this file, so there is no symbol body to fetch. Read it with read_file. Do not repeat this lookup."

// codegraphDirectReadHint is for a names result that tells the model to
// read the file. The names hint forbids that, so a withheld config value,
// a file codegraph could not open, or a staleness banner would stay unread.
const codegraphDirectReadHint = "This codegraph lookup succeeded. The names above are evidence. Do not repeat this search. A source symbol's body is a new lookup: call code_navigation with operation node and that name. Read the file directly when codegraph withheld a value, could not read the file, or tells you to read it directly."

// codegraphSearchAgainHint is attached after a text search that already ran.
// It must not say the search is stale, or that code_navigation had to run
// before ripgrep. That wording discards the result the tool just returned.
const codegraphSearchAgainHint = "This text search already ran and counts. Use these lines. Do not repeat this search."

// codegraphSearchPageHint is the same evidence rule for a result that stopped
// at the match cap. "Do not repeat" there hides every later page.
const codegraphSearchPageHint = "This text search already ran and counts. Use these lines. The result stopped at max_results, so a later page of this same pattern may pass offset."

// codegraphSearchWalkHint is for a walk that hit the time limit before the
// tree was finished. "Do not repeat" there hides every file the walk never opened.
const codegraphSearchWalkHint = "This text search already ran and counts. Use these lines. The walk stopped before the tree was finished, so a narrower path may follow."

const remoteCodegraphHitMarker = "MACLAW_CODEGRAPH_HIT"

// takeRemoteCodegraphHitMarker reports whether codegraph itself produced a hit.
// Only a line that is exactly the marker counts, so a source file that contains
// the same word stays in the output and does not flip the hint.
func takeRemoteCodegraphHitMarker(result string) (string, bool) {
	if !strings.Contains(result, remoteCodegraphHitMarker) {
		return result, false
	}
	lines := strings.Split(result, "\n")
	hit := false
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == remoteCodegraphHitMarker {
			hit = true
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n"), hit
}

func codegraphContinueHint(backend, output string) string {
	if backend == "codegraph" {
		// A file miss is not a map. Attaching "File structure for" or the
		// names hint would tell the model the lookup succeeded and not to
		// read the file CodeGraph just refused.
		if codegraphMCPIndexedFileMiss(output) {
			return codegraphIndexedFileMissHint
		}
		// A zero-symbol file map carries no names or body to fetch. Saying
		// "call node with a name below" sent the model after a symbol that
		// cannot exist and left the edit gate closed.
		if codegraphEmptySymbolMap(output) {
			return codegraphEmptyFileHint
		}
		if strings.TrimSpace(output) != "" && len(codegraphFilesReadyToEdit(output)) == 0 {
			if codegraphOutputAllowsDirectRead(output) {
				return codegraphDirectReadHint
			}
			if strings.Contains(output, "File structure for ") {
				return codegraphFileMapHint
			}
			return codegraphNamesHint
		}
		return codegraphKeepUsingHint
	}
	// "before ripgrep" told the model the lookup it just made does not count.
	return "This lookup did not return a codegraph hit. The output above still counts. A literal or regular-expression search may follow it."
}

func codegraphOutputAllowsDirectRead(output string) bool {
	return codegraphOutsideFenceContains(output, "Read the file directly") || codegraphOutsideFenceContains(output, "directly for its current content") || codegraphOutsideFenceContains(output, "Read them directly") || codegraphMCPStale(output)
}

// codegraphPrepareExplore narrows an explore result to the directory the query
// names, and reports whether the model still needs file_symbols for a path
// that has no body. Other operations pass through.
func codegraphPrepareExplore(operation, query, output string) (string, []string, bool) {
	if operation != "explore" {
		return output, nil, false
	}
	// The model copies the #### path into the next file_symbols call. A "./"
	// prefix on that header is not the path the index and the list steer use.
	output = codegraphNormalizeExploreHeaders(output)
	focused, narrowed := codegraphFocusExplore(query, output)
	paths := codegraphExploreSectionPaths(focused)
	// Narrowing already means some indexed files are not in this result. The
	// trim footer is kept when a section is dropped. The same words inside a
	// source fence are the file's text, including a fence that belonged to a
	// dropped project, and must not make a complete hit look partial.
	remainder := narrowed || codegraphExploreWasTrimmed(focused)
	return focused, paths, remainder
}

// codegraphPresentExplore appends the path inventory and selects the remainder
// hint. A complete hit keeps the hint the caller already chose.
func codegraphPresentExplore(output string, paths []string, remainder bool, hint string) (string, string) {
	if !remainder {
		return output, hint
	}
	// "Found 85 symbols across 17 files" survives a focus that kept 4 files.
	// The model quoted that total and listed the directory to find the rest.
	output = codegraphRetargetExploreFileCount(output, len(paths))
	// The daemon footer says to run codegraph_explore again and compares it
	// with Read. The coding tool is code_navigation. Leaving the footer in
	// place sent the next lookup at the wrong name.
	output = codegraphRetargetTrimBanners(output)
	if len(paths) > 0 {
		output = codegraphAppendExploreInventory(output, paths)
	}
	if hint == codegraphKeepUsingHint {
		hint = codegraphExploreRemainderHint
	}
	return output, hint
}

// codegraphRetargetExploreFileCount replaces the daemon's index total when
// this result shows a different number of files. An equal count stays, so a
// complete explore still reads as the daemon wrote it.
func codegraphRetargetExploreFileCount(output string, files int) string {
	if files < 1 {
		return output
	}
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		n, ok := codegraphExploreFileCount(strings.TrimSpace(line))
		if !ok || n == files {
			continue
		}
		lines[i] = codegraphExploreShownFilesLine(files, n)
		return strings.Join(lines, "\n")
	}
	return output
}

func codegraphExploreShownFilesLine(shown, total int) string {
	if total > shown {
		if shown == 1 {
			return fmt.Sprintf("Showing 1 of %d indexed files in this result. Further indexed files are a code_navigation explore or file_symbols lookup.", total)
		}
		return fmt.Sprintf("Showing %d of %d indexed files in this result. Further indexed files are a code_navigation explore or file_symbols lookup.", shown, total)
	}
	if shown == 1 {
		return "Showing 1 indexed file in this result."
	}
	return fmt.Sprintf("Showing %d indexed files in this result.", shown)
}

func codegraphExploreFileCount(trim string) (int, bool) {
	if !strings.HasPrefix(trim, "Found ") {
		return 0, false
	}
	marker := " symbols across "
	i := strings.Index(trim, marker)
	if i < 0 {
		return 0, false
	}
	tail := strings.TrimSuffix(strings.TrimSpace(trim[i+len(marker):]), ".")
	fields := strings.Fields(tail)
	if len(fields) != 2 || (fields[1] != "file" && fields[1] != "files") {
		return 0, false
	}
	n, err := strconv.Atoi(fields[0])
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func codegraphExploreWasTrimmed(output string) bool {
	return codegraphOutsideFenceContains(output, "trimmed for size")
}

const codegraphTrimBanner = "> Some file sections were trimmed for size. For a path listed below that has no body here, call code_navigation with operation file_symbols and that path, or node with the symbol name."

// codegraphRetargetTrimBanners rewrites the daemon trim footer. Source inside
// a fence can mention the same words and must stay byte for byte.
func codegraphRetargetTrimBanners(output string) string {
	lines := strings.Split(output, "\n")
	inFence := false
	changed := false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.HasPrefix(trim, ">") || !strings.Contains(trim, "trimmed for size") {
			continue
		}
		lines[i] = codegraphTrimBanner
		changed = true
	}
	if !changed {
		return output
	}
	return strings.Join(lines, "\n")
}

func codegraphAppendExploreInventory(output string, paths []string) string {
	if len(paths) == 0 {
		return output
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(output, "\n"))
	b.WriteString("\n\nIndexed files in this result:\n")
	for _, path := range paths {
		b.WriteString(path)
		b.WriteByte('\n')
	}
	return b.String()
}

// codegraphFocusExplore drops files outside the one directory the query names.
// "snake" matches snake/ and leaves angry-birds out. "game" and "src" do not
// choose a directory. Nothing is dropped when every file is already inside
// that directory, or when two directories both match.
func codegraphFocusExplore(query, output string) (string, bool) {
	paths := codegraphExploreSectionPaths(output)
	prefix, ok := codegraphExploreFocusPrefix(query, paths)
	if !ok {
		return output, false
	}
	var outside []string
	for _, path := range paths {
		if !codegraphExplorePathUnder(path, prefix) {
			outside = append(outside, path)
		}
	}
	if len(outside) == 0 {
		return output, false
	}
	filtered := codegraphDropExplorePaths(output, outside)
	if filtered == output {
		return output, false
	}
	// The other project's stale path line is gone. The banner header and
	// "Read them directly" would otherwise name no file and send the next
	// lookup to read_file.
	return codegraphStripEmptyStaleBanner(filtered), true
}

func codegraphExploreFocusPrefix(query string, paths []string) (string, bool) {
	if len(paths) == 0 {
		return "", false
	}
	var slash []string
	var dirs []string
	for _, tok := range codegraphExploreQueryTokens(query) {
		cleaned := codegraphCleanExplorePath(tok)
		if cleaned != "" && strings.Contains(cleaned, "/") && codegraphExplorePrefixHits(cleaned, paths) {
			slash = codegraphAppendUniqueFold(slash, cleaned)
			continue
		}
		tok = strings.Trim(tok, "/")
		if tok == "" || strings.Contains(tok, "/") || codegraphGenericExploreToken(tok) {
			continue
		}
		if comp := codegraphMatchingFirstComponent(tok, paths); comp != "" {
			dirs = codegraphAppendUniqueFold(dirs, comp)
		}
	}
	if len(slash) == 1 {
		// snake/src and snake name one tree. snake/src and angry-birds name
		// two, and focusing the slash prefix would hide the second tree.
		if codegraphExploreFocusAgrees(slash[0], dirs) {
			return slash[0], true
		}
		return "", false
	}
	if len(slash) > 1 {
		return "", false
	}
	if len(dirs) == 1 {
		return dirs[0], true
	}
	return "", false
}

func codegraphExploreQueryTokens(query string) []string {
	return strings.FieldsFunc(query, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '/' && r != '\\' && r != '.' && r != '-'
	})
}

func codegraphGenericExploreToken(tok string) bool {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "a", "an", "and", "app", "call", "callee", "callees", "caller", "callers", "class", "code", "core", "does", "explore", "file", "files", "for", "function", "game", "how", "implementation", "in", "include", "lib", "main", "node", "of", "on", "overview", "project", "source", "src", "symbol", "symbols", "test", "tests", "the", "to", "with", "work":
		return true
	default:
		return false
	}
}

func codegraphExploreFocusAgrees(prefix string, dirs []string) bool {
	for _, dir := range dirs {
		if strings.EqualFold(dir, prefix) || codegraphExplorePathUnder(prefix, dir) || codegraphExplorePathUnder(dir, prefix) {
			continue
		}
		return false
	}
	return true
}

func codegraphExplorePrefixHits(prefix string, paths []string) bool {
	for _, path := range paths {
		if codegraphExplorePathUnder(path, prefix) {
			return true
		}
	}
	return false
}

func codegraphMatchingFirstComponent(tok string, paths []string) string {
	for _, path := range paths {
		comp := codegraphExploreFirstComponent(path)
		if comp != "" && strings.EqualFold(comp, tok) {
			return comp
		}
	}
	return ""
}

func codegraphExploreFirstComponent(path string) string {
	path = codegraphCleanExplorePath(path)
	i := strings.IndexByte(path, '/')
	if i <= 0 {
		return ""
	}
	return path[:i]
}

func codegraphAppendUniqueFold(dst []string, item string) []string {
	for _, have := range dst {
		if strings.EqualFold(have, item) {
			return dst
		}
	}
	return append(dst, item)
}

func codegraphExplorePathUnder(file, dir string) bool {
	file = codegraphCleanExplorePath(file)
	dir = codegraphCleanExplorePath(dir)
	if file == "" {
		return false
	}
	if dir == "" {
		return true
	}
	if strings.EqualFold(file, dir) {
		return true
	}
	return len(file) > len(dir) && strings.EqualFold(file[:len(dir)+1], dir+"/")
}

// codegraphStripDotSlash removes the daemon's "./" prefix. "." itself stays:
// filepath.Rel uses it for the project root, and the list steer treats that
// as every explored file.
func codegraphStripDotSlash(path string) string {
	path = strings.TrimSpace(strings.ReplaceAll(path, `\`, "/"))
	for strings.HasPrefix(path, "./") {
		path = path[len("./"):]
	}
	return path
}

func codegraphCleanExplorePath(path string) string {
	path = strings.Trim(codegraphStripDotSlash(path), "/")
	if path == "" || path == "." || navigationQueryEscapesRoot(path) {
		return ""
	}
	return path
}

// codegraphNormalizeExploreHeaders rewrites #### paths to the cleaned
// relative form. Source inside a fence can contain the same characters.
func codegraphNormalizeExploreHeaders(output string) string {
	if !strings.Contains(output, "#### ") {
		return output
	}
	lines := strings.Split(output, "\n")
	inFence := false
	changed := false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		path, _ := codegraphMCPExploreHeader(line)
		if path == "" {
			continue
		}
		cleaned := codegraphCleanExplorePath(path)
		if cleaned == "" || cleaned == path {
			continue
		}
		lines[i] = strings.Replace(line, path, cleaned, 1)
		changed = true
	}
	if !changed {
		return output
	}
	return strings.Join(lines, "\n")
}

func codegraphExploreSectionPaths(output string) []string {
	var paths []string
	seen := map[string]bool{}
	inFence := false
	for _, line := range strings.Split(output, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		path, _ := codegraphMCPExploreHeader(line)
		path = codegraphCleanExplorePath(path)
		if path == "" {
			continue
		}
		key := strings.ToLower(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		paths = append(paths, path)
	}
	return paths
}

func codegraphDropExplorePaths(output string, outside []string) string {
	outsideSet := map[string]bool{}
	for _, path := range outside {
		path = codegraphCleanExplorePath(path)
		if path != "" {
			outsideSet[strings.ToLower(path)] = true
		}
	}
	lines := strings.Split(output, "\n")
	var b strings.Builder
	inFence := false
	skipping := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if !skipping && strings.HasPrefix(trim, "```") {
			inFence = !inFence
			b.WriteString(line)
			b.WriteByte('\n')
			continue
		}
		if inFence {
			b.WriteString(line)
			b.WriteByte('\n')
			continue
		}
		if path, _ := codegraphMCPExploreHeader(line); path != "" {
			skipping = outsideSet[strings.ToLower(codegraphCleanExplorePath(path))]
			if skipping {
				continue
			}
			b.WriteString(line)
			b.WriteByte('\n')
			continue
		}
		if skipping {
			if codegraphExploreTrailer(trim) {
				skipping = false
				b.WriteString(line)
				b.WriteByte('\n')
			}
			continue
		}
		if codegraphLineNamesOutside(line, outside) {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func codegraphExploreTrailer(trim string) bool {
	// A skipped file is dropped until the next section. A line that merely
	// starts with ">" or "In " is source, and ending the skip there printed
	// the rest of the other project. Only the tool footer and a following
	// heading stop the skip.
	if strings.HasPrefix(trim, "## ") || strings.HasPrefix(trim, "Declarations referenced") {
		return true
	}
	if !strings.HasPrefix(trim, ">") {
		return false
	}
	return strings.Contains(trim, "trimmed for size") || strings.Contains(trim, "code_navigation") || strings.Contains(trim, "codegraph_")
}

func codegraphLineNamesOutside(line string, outside []string) bool {
	for _, path := range outside {
		if codegraphLineHasPath(line, path) {
			return true
		}
	}
	return false
}

func codegraphLineHasPath(line, path string) bool {
	path = codegraphCleanExplorePath(path)
	if path == "" {
		return false
	}
	folded := strings.ToLower(strings.ReplaceAll(line, `\`, "/"))
	needle := strings.ToLower(path)
	for start := 0; start < len(folded); {
		i := strings.Index(folded[start:], needle)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(needle)
		if codegraphPathLeftEdge(folded, i) && (end >= len(folded) || !codegraphPathByte(folded[end])) {
			return true
		}
		start = i + 1
		if start > len(folded) {
			break
		}
	}
	return false
}

// codegraphPathLeftEdge reports that index i starts a path. A leading "./"
// is the daemon's prefix, not a longer name, including "././".
func codegraphPathLeftEdge(line string, i int) bool {
	for i >= 2 && line[i-2] == '.' && line[i-1] == '/' {
		i -= 2
	}
	return i == 0 || !codegraphPathByte(line[i-1])
}

func codegraphPathByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '.' || b == '-' || b == '/'
}

// noteCodegraphReadSnapshots records files whose current body was just
// returned. The edit gate otherwise demands a separate read_file of the
// whole file even though this lookup already read it.
func (c *codingSubAgentCallbacks) noteCodegraphReadSnapshots(root, output string) {
	if c == nil || strings.TrimSpace(root) == "" {
		return
	}
	for _, rel := range codegraphFilesReadyToEdit(output) {
		abs := rel
		if !filepath.IsAbs(rel) {
			abs = filepath.Join(root, filepath.FromSlash(rel))
		}
		if !navigationWithinRoot(root, abs) {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil {
			continue
		}
		c.refreshFileSnapshot(abs)
		// The body is an index hit. Note it after the snapshot: a content
		// change drops the survey cache, and this path must still be indexed.
		c.noteCodegraphOwnership(abs, info, true)
	}
}

// noteCodegraphExplored remembers source paths from an explore result so a
// later list_directory can name them. Build and documentation files stay out
// of that map: the steer would send the next lookup to code_navigation, and a
// stuck index hit would block read_file. A trimmed source file is indexed for
// the edit gate and does not receive a read snapshot. A stale path stays out.
func (c *codingSubAgentCallbacks) noteCodegraphExplored(root, output string, paths []string) {
	if c == nil {
		return
	}
	ready := map[string]bool{}
	for _, rel := range codegraphFilesReadyToEdit(output) {
		ready[strings.ToLower(codegraphCleanExplorePath(rel))] = true
	}
	kept := make([]string, 0, len(paths))
	for _, rel := range paths {
		rel = codegraphCleanExplorePath(rel)
		if rel == "" || codegraphMCPStaleFile(output, rel) || !codegraphExplorePathOwnsIndex(rel) {
			continue
		}
		kept = append(kept, rel)
		// A definition snapshot already recorded this path.
		if ready[strings.ToLower(rel)] || strings.TrimSpace(root) == "" {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if !navigationWithinRoot(root, abs) {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		c.noteCodegraphOwnership(abs, info, true)
	}
	c.rememberCodegraphExplored(kept)
}

func (c *codingSubAgentCallbacks) rememberCodegraphExplored(paths []string) {
	if c == nil || len(paths) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.codegraphExplored == nil {
		c.codegraphExplored = map[string]struct{}{}
	}
	for _, path := range paths {
		path = codegraphCleanExplorePath(path)
		if path != "" {
			c.codegraphExplored[path] = struct{}{}
		}
	}
}

// codegraphListSteer names source files explore already returned under dir.
// An empty result leaves the directory listing unchanged.
func (c *codingSubAgentCallbacks) codegraphListSteer(dir string) string {
	if c == nil {
		return ""
	}
	rel, ok := codegraphExploredDir(c.projectPath(), dir)
	if !ok {
		return ""
	}
	c.mu.Lock()
	under := make([]string, 0, len(c.codegraphExplored))
	for path := range c.codegraphExplored {
		if codegraphExplorePathUnder(path, rel) {
			under = append(under, path)
		}
	}
	c.mu.Unlock()
	if len(under) == 0 {
		return ""
	}
	sort.Strings(under)
	var b strings.Builder
	b.WriteString("\n")
	b.WriteString(codegraphListedSourceSteer)
	b.WriteByte('\n')
	for _, path := range under {
		b.WriteString(path)
		b.WriteByte('\n')
	}
	return b.String()
}

// codegraphExploredDir is the project-relative directory a listing asked for.
// The empty string matches every explored file. That match is only for the
// project root. list_directory joins "." and an empty path onto the absolute
// project path first, and that absolute path must still steer. A path outside
// the project returns ok false so it cannot inherit the whole map.
func codegraphExploredDir(root, dir string) (string, bool) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || trimmed == "." {
		return "", true
	}
	rel := codegraphFileWithinRoot(root, trimmed)
	if rel == "." {
		return "", true
	}
	if rel == "" {
		return "", false
	}
	return rel, true
}

// codegraphExplorePathOwnsIndex reports a path whose explore outline is an
// index hit. Build and documentation files are named in the result and still
// read from disk. Marking them owned would stick: a later file_symbols miss
// does not clear a hit for the same size and modification time.
func codegraphExplorePathOwnsIndex(path string) bool {
	base := strings.ToLower(filepath.Base(filepath.FromSlash(path)))
	switch base {
	case "cmakelists.txt", "cmakelists.txt.in", "readme", "license", "licence", "copying", "makefile", "gnumakefile":
		return false
	}
	if strings.HasPrefix(base, "readme.") {
		return false
	}
	switch filepath.Ext(base) {
	case ".md", ".markdown", ".json", ".cmake":
		return false
	default:
		return true
	}
}

// codegraphFilesReadyToEdit lists files whose current definition was
// included. A symbol map, or a fenced slice that does not contain the
// definition, does not count as a read of that file.
func codegraphFilesReadyToEdit(output string) []string {
	lines := strings.Split(output, "\n")
	var files []string
	seen := map[string]bool{}
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			return
		}
		// A relative escape stays out. An absolute path is a concrete file;
		// callers that have a project root drop anything outside that root.
		// Rejecting every absolute path dropped a body the edit gate can use.
		if !filepath.IsAbs(path) && navigationQueryEscapesRoot(path) {
			return
		}
		seen[path] = true
		files = append(files, path)
	}
	heading := ""
	fromDisk := map[string]bool{}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if name, kind, ok := codegraphMCPHeading(line); ok && codegraphMCPKindHasBody(kind) {
			heading = name
		}
		if strings.HasPrefix(line, "Body for ") && strings.HasSuffix(line, ".") {
			rest := strings.TrimSuffix(strings.TrimPrefix(line, "Body for "), ".")
			if j := strings.LastIndex(rest, " in "); j >= 0 {
				path := strings.TrimSpace(rest[j+len(" in "):])
				add(path)
				// The definition was read from the file. A staleness banner
				// for that path describes the indexed lines, not this body.
				fromDisk[path] = true
			}
		}
		fence := codegraphFenceAfter(lines, i)
		if fence == "" {
			continue
		}
		if loc := codegraphLocationPath(line); strings.Contains(line, "**Location:**") && heading != "" && codegraphExcerptDefinesFile(fence, heading, loc) {
			add(loc)
		}
		if path, symbols := codegraphMCPExploreHeader(line); path != "" {
			for _, sym := range symbols {
				// A focused header lists bare names. An empty kind still
				// counts when the fence defines that name. A class or other
				// non-body kind stays a map.
				if sym.kind != "" && !codegraphMCPKindHasBody(sym.kind) {
					continue
				}
				if codegraphExcerptDefinesFile(fence, sym.name, path) {
					add(path)
					break
				}
			}
		}
	}
	// A file still named by the staleness banner was not replaced from disk.
	// Its indexed lines are not a read of the current file. A "Body for"
	// line was read from disk, so that path stays a snapshot.
	if codegraphMCPStale(output) {
		kept := files[:0]
		for _, path := range files {
			if !fromDisk[path] && codegraphMCPStaleFile(output, path) {
				delete(seen, path)
				continue
			}
			kept = append(kept, path)
		}
		files = kept
	}
	return files
}

func codegraphFenceAfter(lines []string, header int) string {
	fence := -1
	for i := header + 1; i < len(lines) && i <= header+40; i++ {
		trim := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trim, "##") {
			break
		}
		if strings.HasPrefix(trim, "```") {
			fence = i
			break
		}
	}
	if fence < 0 {
		return ""
	}
	end := fence + 1
	for end < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[end]), "```") {
		end++
	}
	if end >= len(lines) {
		return ""
	}
	return strings.Join(lines[fence+1:end], "\n")
}

// appendCodegraphSearchHint is added only after a text search that returned
// match lines, and only when this project or a parent already has an index.
// A miss stays unmarked: "do not repeat" on "no matches" tells the model the
// empty result is final and the next pattern must not run.
func (c *codingSubAgentCallbacks) appendCodegraphSearchHint(text string) string {
	if c == nil || !codegraphSearchResultHasLines(text) || codegraphSearchHintAlreadyPresent(text) {
		return text
	}
	if codegraphNearestIndexRoot(c.projectPath()) == "" {
		return text
	}
	hint := codegraphSearchAgainHint
	if codegraphSearchStoppedAtCap(text) {
		hint = codegraphSearchPageHint
	} else if codegraphSearchWalkStopped(text) {
		hint = codegraphSearchWalkHint
	}
	return strings.TrimSpace(text) + "\n" + hint
}

// codegraphSearchStoppedAtCap is true only for the tool footer. A source
// line that mentions max_results is a match, not a sign that paging remains.
func codegraphSearchStoppedAtCap(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "... reached max_results=") {
			return true
		}
	}
	return false
}

func codegraphSearchWalkStopped(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "... search stopped before the tree was finished" {
			return true
		}
	}
	return false
}

func codegraphSearchHintAlreadyPresent(text string) bool {
	lines := strings.Split(text, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	return last == codegraphSearchAgainHint || last == codegraphSearchPageHint || last == codegraphSearchWalkHint
}

func codegraphSearchResultHasLines(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "... reached max_results=") || line == "... search stopped before the tree was finished" || codegraphSearchCommandStatusLine(line) {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "no matches") || strings.HasPrefix(lower, "no match") {
			return false
		}
		return true
	}
	return false
}

// codegraphSearchCommandStatusLine is the shell wrapper around a search, not
// a hit. Sealing "command exited with code 1" told the model an empty rg or
// Select-String had already been searched.
func codegraphSearchCommandStatusLine(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	return strings.HasPrefix(lower, "command exited with code ") ||
		strings.HasPrefix(lower, "(command completed with no output)") ||
		strings.HasPrefix(lower, "command timed out") ||
		strings.HasPrefix(lower, "command cancelled") ||
		strings.HasPrefix(lower, "a match was found; quiet mode printed nothing")
}

func normalizeCodeNavigationArgs(args map[string]interface{}) (operation, query string, depth int, err error) {
	operation = strings.ToLower(strings.TrimSpace(fmt.Sprint(args["operation"])))
	query = strings.TrimSpace(fmt.Sprint(args["query"]))
	if query == "" || query == "<nil>" {
		return "", "", 0, fmt.Errorf("query is required")
	}
	allowed := map[string]bool{"explore": true, "node": true, "workspace_symbol": true, "definition": true, "references": true, "implementation": true, "callers": true, "callees": true, "file_symbols": true}
	if !allowed[operation] {
		return "", "", 0, fmt.Errorf("unsupported operation %q", operation)
	}
	depth = 2
	if n, ok := codingSubAgentArgumentIntegerValue(args["depth"]); ok {
		depth = int(n)
	}
	if depth < 1 {
		depth = 1
	}
	if depth > 5 {
		depth = 5
	}
	return operation, query, depth, nil
}

func navigationQuestion(operation, query string, depth int) string {
	switch operation {
	case "node", "file_symbols":
		return query
	case "definition":
		return fmt.Sprintf("Find the definition of %s and show its source", query)
	case "references":
		return fmt.Sprintf("Find references and usages of %s", query)
	case "implementation":
		return fmt.Sprintf("Find implementations of %s", query)
	case "callers":
		return fmt.Sprintf("Find callers of %s and trace incoming call paths to depth %d", query, depth)
	case "callees":
		return fmt.Sprintf("Find functions called by %s and trace outgoing call paths to depth %d", query, depth)
	default:
		return query
	}
}

// codegraphCommandList picks narrow CodeGraph commands. A prose question
// becomes a few location queries, including short tokens such as bmp, instead
// of one fuzzy explore that prints source.
func codegraphCommandList(operation, query, question, file string) [][]string {
	file = codegraphPinFile(file)
	switch operation {
	case "file_symbols":
		return [][]string{codegraphNodeArgs(query, true)}
	case "node", "definition":
		if file != "" && !codegraphTargetIsFile(query) {
			return [][]string{{"node", "--file", file, query}}
		}
		return [][]string{codegraphNodeArgs(query, codegraphTargetIsFile(query))}
	case "workspace_symbol", "implementation":
		return [][]string{{"query", query}}
	case "references", "callers":
		if file != "" {
			return [][]string{{"callers", query, "--file", file}}
		}
		return [][]string{{"callers", query}}
	case "callees":
		if file != "" {
			return [][]string{{"callees", query, "--file", file}}
		}
		return [][]string{{"callees", query}}
	default:
		target := strings.TrimSpace(question)
		if target == "" {
			target = strings.TrimSpace(query)
		}
		if codegraphTargetIsFile(target) {
			return [][]string{codegraphNodeArgs(target, true)}
		}
		if codegraphTargetIsSymbol(target) {
			return [][]string{{"node", target}}
		}
		if tokens := navigationSearchTokens(target, 3); len(tokens) > 0 {
			cmds := make([][]string, len(tokens))
			for i, token := range tokens {
				cmds[i] = []string{"query", "--limit", "4", token}
			}
			return cmds
		}
		return [][]string{{"explore", "--max-files", "8", target}}
	}
}

// codegraphPinFile is a project-relative file the CLI may use to pick one
// overload. callers itself cannot take a file, and a path outside the project
// must not be passed through.
func codegraphPinFile(file string) string {
	file = codegraphStripDotSlash(file)
	if file == "" || file == "<nil>" || navigationQueryEscapesRoot(file) || strings.ContainsAny(file, "\r\n'\"") {
		return ""
	}
	return file
}

// codegraphFileWithinRoot accepts the path the edit gate prints. That path is
// absolute. An absolute path is not an escape when it stays inside the project;
// dropping it made the node lookup the gate just demanded run unpinned.
// A Windows junction is lexically inside and still must not be pinned: the
// codegraph process opens it and follows the junction out of the project.
func codegraphFileWithinRoot(root, file string) string {
	file = codegraphUnwrapPath(file)
	if file == "" || file == "<nil>" {
		return ""
	}
	if root != "" {
		candidate := file
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, candidate)
		}
		if !navigationWithinRoot(root, candidate) {
			return ""
		}
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return ""
		}
		file = rel
	}
	return codegraphPinFile(file)
}

// codegraphUnwrapPath drops one pair of quotes or backticks. The edit gate
// prints the path with %q, and a copied argument keeps those quotes. Pin
// rejects a quoted path, so the node lookup the gate just demanded runs unpinned.
func codegraphUnwrapPath(file string) string {
	file = strings.TrimSpace(file)
	if len(file) < 2 {
		return file
	}
	a, b := file[0], file[len(file)-1]
	if (a == '"' && b == '"') || (a == '\'' && b == '\'') || (a == '`' && b == '`') {
		return strings.TrimSpace(file[1 : len(file)-1])
	}
	return file
}

// codegraphNodeSymbolArg is the symbol of a node lookup. File mode and
// --symbols-only are not symbol names.
func codegraphNodeSymbolArg(args []string) string {
	if len(args) < 2 || args[0] != "node" {
		return ""
	}
	for _, arg := range args {
		if arg == "--symbols-only" {
			return ""
		}
	}
	symbol := args[len(args)-1]
	if codegraphTargetIsFile(symbol) {
		return ""
	}
	return symbol
}

func codegraphArgs(operation, query, question string) []string {
	cmds := codegraphCommandList(operation, query, question, "")
	if len(cmds) == 0 {
		return []string{"explore", question}
	}
	return cmds[0]
}

// codegraphNodeArgs reads one symbol in full. A file path uses the symbol map
// only; the numbered full-file view is the same cost as read_file.
func codegraphNodeArgs(target string, symbolsOnly bool) []string {
	if codegraphTargetIsFile(target) {
		if cleaned := codegraphCleanExplorePath(target); cleaned != "" {
			target = cleaned
		}
	}
	if symbolsOnly {
		return []string{"node", "--symbols-only", target}
	}
	return []string{"node", target}
}

func codegraphTargetIsFile(target string) bool {
	target = strings.TrimSpace(target)
	if target == "" || strings.ContainsAny(target, " \t\n") {
		return false
	}
	if strings.ContainsAny(target, `/\`) {
		return true
	}
	return codegraphSourceExt(target)
}

func codegraphSourceExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".java", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".rb", ".php", ".vue", ".svelte", ".kt", ".swift":
		return true
	default:
		return false
	}
}

func codegraphTargetIsSymbol(target string) bool {
	if target == "" || strings.ContainsAny(target, " \t\n\"'`，。！？、；：（）") {
		return false
	}
	for _, r := range target {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return false
		}
	}
	return true
}

func formatCodegraphRemoteArgs(args []string) string {
	var b strings.Builder
	for i, arg := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		if i == 0 {
			b.WriteString(arg)
			continue
		}
		b.WriteString(remoteShellQuote(arg))
	}
	return b.String()
}

// formatCodegraphRemoteInvocation runs one command, or several location
// queries when a question has more than one distinctive word.
func formatCodegraphRemoteInvocation(cmds [][]string) string {
	if len(cmds) == 0 {
		return ":"
	}
	if len(cmds) == 1 && len(cmds[0]) >= 2 && (cmds[0][0] == "callers" || cmds[0][0] == "callees") && (len(cmds[0]) == 2 || (len(cmds[0]) == 4 && cmds[0][2] == "--file")) {
		file := ""
		if len(cmds[0]) == 4 {
			file = cmds[0][3]
		}
		return codegraphRemoteEdgeAfterExactNode(cmds[0][0], cmds[0][1], file)
	}
	if len(cmds) == 1 {
		accept := codegraphRemoteAcceptHit
		if symbol := codegraphNodeSymbolArg(cmds[0]); symbol != "" {
			accept = codegraphRemoteAcceptNamedNode(symbol)
		}
		script := "if _cg_out=$(\"$_cg_bin\" " + formatCodegraphRemoteArgs(cmds[0]) + " 2>&1); then " + accept
		if file, symbol, ok := codegraphPinnedNode(cmds[0]); ok {
			// node --file names the symbol and omits its source. The body is
			// read from the current file only after that name matched.
			script += "; if [ \"$_cg_hit\" -eq 1 ]; then " + codegraphRemotePinnedBody(file, symbol) + "; fi"
		}
		script += "; fi"
		if cmds[0][0] == "query" {
			script += "; " + codegraphRemoteSymbolMapFrom("_cg_out")
		}
		return script
	}
	var b strings.Builder
	b.WriteString("_cg_blob=; for _cg_term in")
	for _, cmd := range cmds {
		b.WriteByte(' ')
		b.WriteString(remoteShellQuote(cmd[len(cmd)-1]))
	}
	b.WriteString("; do _cg_term_hit=0; if _cg_out=$(\"$_cg_bin\" query --limit 4 \"$_cg_term\" 2>&1); then " + codegraphRemoteAcceptHit + "; fi; if [ \"$_cg_term_hit\" -eq 1 ]; then _cg_blob=\"${_cg_blob}\n${_cg_out}\"; fi; if [ \"$_cg_term_hit\" -eq 0 ]; then _cg_miss=\"${_cg_miss} ${_cg_term}\"; fi; done; " + codegraphRemoteSymbolMapFrom("_cg_blob") + "; if [ \"$_cg_hit\" -eq 1 ] && [ -n \"$_cg_miss\" ]; then for _cg_term in $_cg_miss; do if _cg_found=$(command -v rg 2>&1); then rg -n --no-heading --color never -m 20 -- \"$_cg_term\" .; else grep -RIn -m 20 -- \"$_cg_term\" .; fi; done; fi")
	return b.String()
}

// codegraphSymbolMapNote tells the model the names in a file map are the next
// lookups. The prose query that found the file does not include those bodies.
const codegraphSymbolMapNote = "Symbol map for %s. A name below is a symbol: call code_navigation with operation node and that name for its body. Do not read_file the file to find that body."

// codegraphDominantFileAwk prints score:file for each source file named by a
// query location. The score is the one on the immediately previous line. The
// shell keeps the highest score whose file is still on disk.
const codegraphDominantFileAwk = `{
  s=$0
  gsub(/\033\[[0-9;]*[A-Za-z]/, "", s)
  sub(/\r$/, "", s)
  sub(/^[ \t]+/, "", s)
  sub(/[ \t]+$/, "", s)
  cur=0
  got=0
  if (match(s, /\(([0-9]+)%\)/)) {
    sc=substr(s, RSTART, RLENGTH)
    gsub(/[^0-9]/, "", sc)
    cur=sc+0
    got=1
  }
  if (s ~ /^[A-Za-z0-9_.\/\\-]+:[0-9]+$/) {
    f=s
    sub(/:[0-9]+$/, "", f)
    ext=f
    sub(/^.*\./, "", ext)
    use=0
    if (had) use=prev
    if (f ~ /\.[A-Za-z0-9]+$/ && index(f, "..") == 0 && index(f, "/") != 1 && index(f, ".codegraph") == 0 && ext ~ /^(go|ts|tsx|js|jsx|py|rs|java|c|h|cc|cpp|hpp|cs|rb|php|vue|svelte|kt|swift)$/) {
      if (!(f in seen) || bestsc[f] < use) bestsc[f]=use
      seen[f]=1
    }
    had=0
    prev=0
  } else {
    had=got
    prev=cur
  }
}
END { for (f in seen) print bestsc[f] ":" f }`

// codegraphSymbolMapFilterAwk drops the CLI footer that tells the model to
// read the whole file. With hit line numbers it keeps the dozen symbols on
// either side of the one that contains each hit. A fixed span of source lines
// drops the next function when that function starts far below the hit.
const codegraphSymbolMapFilterAwk = `BEGIN { nh=0; if (hits != "") nh=split(hits, hv, ",") }
{
  if (index($0, "like Read") != 0) next
  n++
  a[n]=$0
}
END {
  if (0 < nh && 90 < n) {
    scount=0
    matched=0
    for (j=1; j<=n; j++) {
      t=a[j]
      sub(/\r$/, "", t)
      sub(/^[ \t]+/, "", t)
      sym=0
      ln=0
      if (t ~ /^- /) {
        sym=1
        if (match(t, /:[0-9]+$/)) ln=substr(t, RSTART+1)+0
      }
      if (sym) {
        scount++
        sj[scount]=j
        sl[scount]=ln
      } else {
        m++
        b[m]=a[j]
        gap=0
      }
    }
    for (k=1; k<=scount; k++) {
      if (k <= 15) keep[k]=1
    }
    for (i=1; i<=nh; i++) {
      chosen=0
      for (k=1; k<=scount; k++) {
        if (sl[k] == hv[i]) chosen=k
      }
      if (chosen == 0) continue
      matched=1
      lo=chosen-12
      if (lo < 1) lo=1
      hi=chosen+12
      if (scount < hi) hi=scount
      for (k=lo; k<=hi; k++) keep[k]=1
    }
    if (matched == 1) {
    gap=0
    m=0
    seen=0
    for (j=1; j<=n; j++) {
      t=a[j]
      sub(/\r$/, "", t)
      sub(/^[ \t]+/, "", t)
      if (t ~ /^- /) {
        seen++
        if (keep[seen]) { m++; b[m]=a[j]; gap=0 }
        else if (0 < m && gap == 0) { m++; b[m]="..."; gap=1 }
      } else {
        m++
        b[m]=a[j]
        gap=0
      }
    }
    for (i=1; i<=m; i++) print b[i]
    exit
    }
  }
  if (n <= 90) { for (i=1; i<=n; i++) print a[i]; exit }
  for (i=1; i<=45; i++) print a[i]
  print "..."
  s=n-44
  for (i=s; i<=n; i++) print a[i]
}`

// codegraphFileHitLinesAwk prints the comma-separated line numbers of one
// source file in a query result. The symbol map uses them to keep the
// surrounding names.
const codegraphFileHitLinesAwk = `{
  s=$0
  gsub(/\033\[[0-9;]*[A-Za-z]/, "", s)
  sub(/\r$/, "", s)
  sub(/^[ \t]+/, "", s)
  sub(/[ \t]+$/, "", s)
  if (s ~ /^[A-Za-z0-9_.\/\\-]+:[0-9]+$/) {
    path=s
    sub(/:[0-9]+$/, "", path)
    if (path == f) {
      ln=s
      sub(/^.*:/, "", ln)
      k++
      lv[k]=ln+0
    }
  }
}
END {
  out=""
  for (i=1; i<=k; i++) {
    if (1 < i) out=out ","
    out=out lv[i]
  }
  if (out != "") print out
}`

func codegraphRemoteSymbolMapFrom(varName string) string {
	quoted := "\"$" + varName + "\""
	return "if [ \"$_cg_hit\" -eq 1 ]; then _cg_map_file=; _cg_best=-1; for _cg_row in $(printf '%s\\n' " + quoted + " | awk " + remoteShellQuote(codegraphDominantFileAwk) + "); do _cg_sc=${_cg_row%%:*}; _cg_f=${_cg_row#*:}; if [ -n \"$_cg_f\" ] && [ -f \"$_cg_f\" ] && [ \"$_cg_sc\" -gt \"$_cg_best\" ]; then _cg_best=$_cg_sc; _cg_map_file=$_cg_f; fi; done; if [ -n \"$_cg_map_file\" ]; then " + codegraphRemoteHitBodies(quoted) + "; if _cg_map=$(\"$_cg_bin\" node --symbols-only \"$_cg_map_file\" 2>&1); then if printf '%s\\n' \"$_cg_map\" | grep -F -q '### Symbols'; then printf '%s\\n' \"" + fmt.Sprintf(codegraphSymbolMapNote, "${_cg_map_file}") + "\"; _cg_hits=$(printf '%s\\n' " + quoted + " | awk -v f=\"$_cg_map_file\" " + remoteShellQuote(codegraphFileHitLinesAwk) + "); printf '%s\\n' \"$_cg_map\" | awk -v hits=\"$_cg_hits\" " + remoteShellQuote(codegraphSymbolMapFilterAwk) + "; fi; fi; fi; fi"
}

// codegraphNamedHitAwk prints score:name for each query hit in one file.
// The name is the token before the score, and only the following location
// line belongs to that score.
const codegraphNamedHitAwk = `{
  s=$0
  gsub(/\033\[[0-9;]*[A-Za-z]/, "", s)
  sub(/\r$/, "", s)
  sub(/^[ \t]+/, "", s)
  sub(/[ \t]+$/, "", s)
  if (match(s, /\(([0-9]+)%\)/)) {
    sc=substr(s, RSTART, RLENGTH)
    gsub(/[^0-9]/, "", sc)
    name=s
    sub(/ *\([0-9][0-9]*%\).*/, "", name)
    sub(/^[^ ]+ +/, "", name)
    if (name ~ /^[A-Za-z_][A-Za-z0-9_:.]*$/) { pending=name; pscore=sc+0; got=1 }
  }
  if (s ~ /^[A-Za-z0-9_.\/\\-]+:[0-9]+$/) {
    path=s
    sub(/:[0-9]+$/, "", path)
    if (got && path == f && 2000 <= pscore) print pscore ":" pending
    got=0
  }
}`

// codegraphSourceBodyAwk prints the current definition of one symbol.
// codegraph node --file omits the source, and node without --file prints the
// indexed byte range, which stays on the old line after the file changes.
const codegraphSourceBodyAwk = `{
  s = $0
  sub(/\r$/, "", s)
  if (taking == 0) {
    t = s
    sub(/^[ \t]+/, "", t)
    if (pending == 0 && (t ~ /^\/\// || t ~ /^\/\*/ || t ~ /^\*/ || t ~ /^#/)) next
    if (pending == 0) {
      key = name "("
      p = index(s, key)
      if (p == 0) next
      if (1 < p) {
        ch = substr(s, p - 1, 1)
        if (ch ~ /[A-Za-z0-9_]/) next
        q = p - 1
        while (0 < q && (substr(s, q, 1) == " " || substr(s, q, 1) == "\t")) q = q - 1
        ch = substr(s, q, 1)
        if (ch == "(" || ch == ".") next
      }
      cmt = index(s, "//")
      if (0 < cmt && cmt < p) next
      rest = substr(s, p)
      br = index(rest, "{")
      sm = index(rest, ";")
      if (0 < br && (sm == 0 || br < sm)) taking = 1
      else if (sm == 0 && br == 0) { pending = 1; held = NR "\t" s; heldn = 1; next }
      else next
    } else {
      if (6 < heldn) { pending = 0; held = ""; next }
      br = index(s, "{")
      sm = index(s, ";")
      if (0 < br && (sm == 0 || br < sm)) { taking = 1; pending = 0; n = heldn; print held }
      else if (0 < sm && (br == 0 || sm < br)) { pending = 0; held = ""; next }
      else { held = held "\n" NR "\t" s; heldn++; next }
    }
  }
  n++
  print NR "\t" s
  cut = s
  cmt = index(cut, "//")
  if (0 < cmt) cut = substr(cut, 1, cmt - 1)
  tmp = cut
  o = gsub(/{/, "{", tmp)
  tmp = cut
  c = gsub(/}/, "}", tmp)
  depth = depth + o - c
  if (0 < o) seen = 1
  if (seen == 1 && depth < 1) exit
  if (400 < n) { print "..."; exit }
}`

// codegraphPinnedNode is `node --file <file> <symbol>`. That CLI form pins
// an overload and does not set includeCode, so the result has no body.
func codegraphPinnedNode(args []string) (file, symbol string, ok bool) {
	if len(args) != 4 || args[0] != "node" || args[1] != "--file" {
		return "", "", false
	}
	if args[2] == "" || navigationQueryEscapesRoot(args[2]) || codegraphTargetIsFile(args[3]) || !codegraphRemoteNodeSymbol(args[3]) {
		return "", "", false
	}
	return args[2], args[3], true
}

// codegraphRemotePinnedBody prints the current definition after a pinned node
// hit. The indexed trail stays; the body comes from the file on disk.
func codegraphRemotePinnedBody(file, symbol string) string {
	header := "Body for " + symbol + " in " + file + "."
	return "if [ -f " + remoteShellQuote(file) + " ]; then _cg_src=$(awk -v name=" + remoteShellQuote(symbol) + " " + remoteShellQuote(codegraphSourceBodyAwk) + " " + remoteShellQuote(file) + "); if [ -n \"$_cg_src\" ]; then printf '%s\\n' " + remoteShellQuote(header) + "; printf '%s\\n' \"$_cg_src\"; fi; fi"
}

func codegraphRemoteHitBodies(quoted string) string {
	return "_cg_b1=; _cg_s1=-1; _cg_b2=; _cg_s2=-1; for _cg_row in $(printf '%s\\n' " + quoted + " | awk -v f=\"$_cg_map_file\" " + remoteShellQuote(codegraphNamedHitAwk) + "); do _cg_sc=${_cg_row%%:*}; _cg_nm=${_cg_row#*:}; if [ -n \"$_cg_nm\" ] && [ \"$_cg_sc\" -gt \"$_cg_s1\" ]; then if [ \"$_cg_nm\" != \"$_cg_b1\" ]; then _cg_s2=$_cg_s1; _cg_b2=$_cg_b1; fi; _cg_s1=$_cg_sc; _cg_b1=$_cg_nm; elif [ -n \"$_cg_nm\" ] && [ \"$_cg_nm\" != \"$_cg_b1\" ] && [ \"$_cg_nm\" != \"$_cg_b2\" ] && [ \"$_cg_sc\" -gt \"$_cg_s2\" ]; then _cg_s2=$_cg_sc; _cg_b2=$_cg_nm; fi; done; for _cg_nm in $_cg_b1 $_cg_b2; do if [ -n \"$_cg_nm\" ] && [ -f \"$_cg_map_file\" ]; then _cg_src=$(awk -v name=\"$_cg_nm\" " + remoteShellQuote(codegraphSourceBodyAwk) + " \"$_cg_map_file\"); if [ -n \"$_cg_src\" ]; then printf '%s\\n' \"Body for ${_cg_nm} in ${_cg_map_file}.\"; printf '%s\\n' \"$_cg_src\"; fi; fi; done"
}

var codegraphHitLocationPattern = regexp.MustCompile(`^[ \t]*([A-Za-z0-9_./\\-]+\.[A-Za-z0-9]+):([0-9]+)(?::[0-9]+)?[ \t]*$`)

// codegraphSourceBodyLines is the longest function text attached to a query
// hit. drawScene in the snake program is 127 lines, so a shorter cap drops
// its closing brace. A function that never balances stops here.
const codegraphSourceBodyLines = 400

func codegraphQueryBatch(cmds [][]string) bool {
	if len(cmds) == 0 {
		return false
	}
	for _, cmd := range cmds {
		if len(cmd) == 0 || cmd[0] != "query" {
			return false
		}
	}
	return true
}

func codegraphIndexedSourcePath(rel string) bool {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".java", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".rb", ".php", ".vue", ".svelte", ".kt", ".swift":
		return true
	default:
		return false
	}
}

// codegraphDominantHitFile is the source file of the highest-scoring query
// hit that is still on disk. A missing top hit must not hide the next file.
func codegraphDominantHitFile(output, root string) string {
	plain := codegraphANSIPattern.ReplaceAllString(output, "")
	best, bestScore := "", -1
	prevScore, prevHad := 0, false
	for _, line := range strings.Split(plain, "\n") {
		line = strings.TrimRight(line, "\r")
		thisScore, thisHad := 0, false
		if match := codegraphScorePattern.FindStringSubmatch(line); match != nil {
			if score, err := strconv.Atoi(match[1]); err == nil {
				thisScore, thisHad = score, true
			}
		}
		match := codegraphHitLocationPattern.FindStringSubmatch(line)
		if match == nil {
			prevScore, prevHad = thisScore, thisHad
			continue
		}
		rel := filepath.ToSlash(strings.TrimSpace(match[1]))
		score := 0
		if prevHad {
			score = prevScore
		}
		prevScore, prevHad = 0, false
		if rel == "" || strings.Contains(rel, "..") || strings.HasPrefix(rel, "/") || strings.Contains(rel, ".codegraph") || filepath.IsAbs(rel) || !codegraphIndexedSourcePath(rel) {
			continue
		}
		if root != "" {
			info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
			if err != nil || info.IsDir() {
				continue
			}
		}
		if score > bestScore {
			best, bestScore = rel, score
		}
	}
	return best
}

var codegraphQueryScoreLine = regexp.MustCompile(`^(\S+)\s+(\S+)\s+\((\d+)%\)\s*$`)

// codegraphBodyTargets is the highest-scoring symbol names in one file.
// A prose query only lists those names. The model then ripgreps guesses and
// reads the whole file unless the tool also returns the bodies.
func codegraphBodyTargets(output, file string) []string {
	plain := codegraphANSIPattern.ReplaceAllString(output, "")
	file = filepath.ToSlash(strings.TrimSpace(file))
	type namedHit struct {
		name  string
		score int
	}
	var hits []namedHit
	pending, pendingScore := "", -1
	for _, line := range strings.Split(plain, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if match := codegraphQueryScoreLine.FindStringSubmatch(line); match != nil {
			score, err := strconv.Atoi(match[3])
			if err != nil || !codegraphRemoteNodeSymbol(match[2]) {
				pending, pendingScore = "", -1
				continue
			}
			pending, pendingScore = match[2], score
			continue
		}
		loc := codegraphHitLocationPattern.FindStringSubmatch(line)
		if loc == nil || pending == "" {
			continue
		}
		if filepath.ToSlash(strings.TrimSpace(loc[1])) == file && pendingScore >= 2000 {
			hits = append(hits, namedHit{name: pending, score: pendingScore})
		}
		pending, pendingScore = "", -1
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return hits[i].score > hits[j].score
	})
	var names []string
	seen := map[string]bool{}
	for _, hit := range hits {
		if seen[hit.name] {
			continue
		}
		seen[hit.name] = true
		names = append(names, hit.name)
		if len(names) == 2 {
			break
		}
	}
	return names
}

// codegraphSourceBody is the function as it exists in the file now.
// The brace may be on the same line or on one of the next few lines.
// A call such as drawScene(dc); or if (drawScene(dc)) { is not a definition.
func codegraphSourceBody(root, file, name string) string {
	if root == "" || !codegraphRemoteNodeSymbol(name) || navigationQueryEscapesRoot(file) {
		return ""
	}
	abs := filepath.Join(root, filepath.FromSlash(file))
	if !navigationWithinRoot(root, abs) {
		return ""
	}
	data, err := os.ReadFile(abs)
	if err != nil || len(data) > 2<<20 {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	lua := codegraphLuaFile(file)
	start, matched := codegraphDefinitionMatch(lines, name, lua)
	if start < 0 {
		return ""
	}
	// The line may contain only the short heading name. Keyword and brace
	// checks use that name, the same one that located the definition.
	if codegraphKeywordDefines(strings.TrimRight(lines[start], "\r"), matched) && !codegraphBlockBrace(lines, start, matched, lua) {
		return codegraphUnbracedBody(lines, start, lua)
	}
	return codegraphBracedSpan(lines, start, lua)
}

func codegraphLuaFile(file string) bool {
	return strings.EqualFold(filepath.Ext(file), ".lua")
}

// codegraphDeclaredBody is a const, type, or other declaration that is not a
// function. The edit gate asks for a node lookup of the symbol being changed.
// A header constant and a struct have no name(, so the function reader
// returned nothing and the lookup could not open the gate.
func codegraphDeclaredBody(root, file, name string) string {
	if root == "" || !codegraphRemoteNodeSymbol(name) || navigationQueryEscapesRoot(file) {
		return ""
	}
	abs := filepath.Join(root, filepath.FromSlash(file))
	if !navigationWithinRoot(root, abs) {
		return ""
	}
	data, err := os.ReadFile(abs)
	if err != nil || len(data) > 2<<20 {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	lua := codegraphLuaFile(file)
	start := codegraphDeclarationStart(lines, name, lua)
	if start < 0 {
		return ""
	}
	if codegraphBraceFollowsDecl(lines, start, lua) {
		return codegraphBracedSpan(lines, start, lua)
	}
	if codegraphSigEndsBlock(lines[start]) {
		return codegraphUnbracedBody(lines, start, lua)
	}
	return codegraphStatementSpan(lines, start)
}

// codegraphHeadingCandidates is the full query, then its short heading
// name. The short name is only for a file that does not spell the full
// query. A prototype or a use of Foo::Bar must not bind to another Bar.
func codegraphHeadingCandidates(lines []string, name string) []string {
	names := codegraphNodeHeadingNames(name)
	if len(names) < 2 || !codegraphLinesHaveIdent(lines, names[0]) {
		return names
	}
	return names[:1]
}

func codegraphLinesHaveIdent(lines []string, name string) bool {
	if name == "" {
		return false
	}
	for _, line := range lines {
		raw := strings.TrimRight(line, "\r")
		idx := codegraphIdentIndex(raw, name)
		if idx < 0 {
			continue
		}
		// X::Foo::Bar spells a longer name. It is not the symbol Foo::Bar.
		if _, longer := codegraphPrecedingQualifier(raw, idx); longer {
			continue
		}
		return true
	}
	return false
}

// codegraphDeclarationStart picks the declaration of name. A braced type
// beats a later use. A mention inside an expression is not a declaration.
// The full string is tried before the short heading name, and the short
// name is skipped when the file already spells that full string.
func codegraphDeclarationStart(lines []string, name string, lua bool) int {
	lines = codegraphMaskComments(lines, lua)
	for _, candidate := range codegraphHeadingCandidates(lines, name) {
		// A fitting qualifier beats an earlier unqualified short name.
		// struct Bar must not answer ns::Foo::Bar when Foo::Bar is declared.
		qualifiedOnly := candidate != name && codegraphLinesHaveFittingQualifier(lines, name, candidate)
		if start := codegraphDeclarationPick(lines, name, candidate, qualifiedOnly); start >= 0 || qualifiedOnly {
			return start
		}
	}
	return -1
}

func codegraphDeclarationPick(lines []string, query, name string, qualifiedOnly bool) int {
	best, score := -1, 0
	for i, line := range lines {
		raw := strings.TrimRight(line, "\r")
		if qualifiedOnly && !codegraphLineHasFittingQualifier(raw, query, name) {
			continue
		}
		kind := codegraphDeclarationKind(raw, query, name)
		if kind > score {
			best, score = i, kind
		}
	}
	return best
}

func codegraphDeclarationKind(line, query, name string) int {
	if codegraphCodeIndex(line) < 0 {
		return 0
	}
	code := codegraphCodeHead(line)
	visible := code
	if at := codegraphCodeIndex(code); at >= 0 {
		visible = code[at:]
	}
	if strings.HasPrefix(strings.TrimSpace(visible), "#define") {
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(visible), "#define"))
		if codegraphIdentIndex(rest, name) == 0 {
			return 1
		}
		return 0
	}
	idx := codegraphIdentForQuery(code, query, name)
	if idx < 0 {
		return 0
	}
	if codegraphTypeIntroduces(code[:idx]) {
		if codegraphBraceOpens(code) {
			return 2
		}
		return 1
	}
	if !codegraphValueDecl(code, name, idx) {
		return 0
	}
	if codegraphBraceOpens(code) {
		return 2
	}
	return 1
}

func codegraphTypeIntroduces(before string) bool {
	toks := codegraphCodeTokens(before)
	if len(toks) == 0 {
		return false
	}
	prev := toks[len(toks)-1]
	switch prev {
	case "struct", "class", "enum", "interface", "trait", "union", "record", "type", "module", "object", "protocol":
		return true
	}
	return len(toks) >= 2 && toks[len(toks)-2] == "enum" && (prev == "class" || prev == "struct")
}

func codegraphValueDecl(line, name string, idx int) bool {
	if idx < 0 || idx+len(name) > len(line) {
		return false
	}
	if idx > 0 {
		prev, _ := utf8.DecodeLastRuneInString(line[:idx])
		if prev == '.' || prev == '>' {
			return false
		}
	}
	left := strings.TrimSpace(line[:idx])
	if left == "" {
		return false
	}
	right := strings.TrimSpace(line[idx+len(name):])
	if right == "" {
		return false
	}
	switch right[0] {
	case '=', '[', ':', '{':
	case ';':
		if codegraphOutsideLiteralIndex(line[:idx], '=') >= 0 {
			return false
		}
	default:
		return false
	}
	toks := codegraphCodeTokens(left)
	if len(toks) == 0 || codegraphStatementWord(toks[0]) {
		return false
	}
	return true
}

func codegraphStatementWord(word string) bool {
	switch word {
	case "return", "if", "else", "for", "while", "switch", "case", "goto", "throw", "delete", "sizeof", "alignof", "new", "do", "break", "continue", "yield", "await", "assert":
		return true
	default:
		return false
	}
}

func codegraphIdentTokens(s string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		out = append(out, b.String())
		b.Reset()
	}
	for _, r := range s {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return out
}

// codegraphCodeTokens is the ident-like words that sit in code. A word inside
// a string or a comment is not one of them, so a comment cannot supply the
// declaration's first or last token.
func codegraphCodeTokens(s string) []string {
	var out []string
	var b strings.Builder
	flush := func(at int) {
		if b.Len() == 0 {
			return
		}
		start := at - b.Len()
		word := b.String()
		b.Reset()
		if codegraphInLiteral(s, start) {
			return
		}
		out = append(out, word)
	}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if size < 1 {
			break
		}
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			i += size
			continue
		}
		flush(i)
		i += size
	}
	flush(len(s))
	return out
}

// codegraphWalkLine scans a single source line. cut is the byte index of a
// line comment, or -1 when the line has none. // and /* inside a string, a
// character literal, or a raw string do not start a comment. inLiteral is
// true when p sits in one of those or in a comment, so the spelling at p is
// not a symbol. p < 0 only asks for the comment cut. A string or comment
// opened on an earlier line is not tracked.
func codegraphWalkLine(line string, p int) (cut int, inLiteral bool) {
	inString := byte(0)
	inBlock := false
	for i := 0; i < len(line); i++ {
		if p >= 0 && i == p {
			return -1, inString != 0 || inBlock
		}
		if inBlock {
			if line[i] == '*' && i+1 < len(line) && line[i+1] == '/' {
				if p == i+1 {
					return -1, true
				}
				inBlock = false
				i++
			}
			continue
		}
		if inString != 0 {
			// The escaped byte is still inside the quote. A raw string has
			// no escape, so a backslash there is an ordinary character.
			if inString != '`' && line[i] == '\\' && i+1 < len(line) {
				if p == i+1 {
					return -1, true
				}
				i++
				continue
			}
			if line[i] == inString {
				inString = 0
			}
			continue
		}
		switch line[i] {
		case '"', '\'', '`':
			inString = line[i]
			continue
		}
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '/' {
			if p > i {
				return i, true
			}
			return i, false
		}
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '*' {
			if p == i+1 {
				return -1, true
			}
			inBlock = true
			i++
			continue
		}
	}
	if p >= 0 && p <= len(line) && (inString != 0 || inBlock) {
		return -1, true
	}
	return -1, false
}

func codegraphInLiteral(line string, p int) bool {
	if p < 0 || p > len(line) {
		return false
	}
	_, in := codegraphWalkLine(line, p)
	return in
}

// codegraphCodeIndex is the first byte of this line that is still code.
// -1 means the line is blank, a line comment, an unclosed block comment, or
// a javadoc star continuation. A closed block comment does not cover the
// code after it, and "*/" only closes a comment that started earlier.
func codegraphCodeIndex(line string) int {
	i := 0
	for i < len(line) {
		if line[i] == ' ' || line[i] == '\t' || line[i] == '\r' {
			i++
			continue
		}
		if strings.HasPrefix(line[i:], "//") || strings.HasPrefix(line[i:], "--") {
			return -1
		}
		if strings.HasPrefix(line[i:], "/*") {
			end := strings.Index(line[i+2:], "*/")
			if end < 0 {
				return -1
			}
			i += 2 + end + 2
			continue
		}
		if strings.HasPrefix(line[i:], "*/") {
			i += 2
			continue
		}
		if line[i] == '*' {
			return -1
		}
		return i
	}
	return -1
}

func codegraphOutsideLiteralIndex(line string, want byte) int {
	from := 0
	for from < len(line) {
		rel := strings.IndexByte(line[from:], want)
		if rel < 0 {
			return -1
		}
		at := from + rel
		if !codegraphInLiteral(line, at) {
			return at
		}
		from = at + 1
	}
	return -1
}

func codegraphIdentIndex(line, name string) int {
	if name == "" {
		return -1
	}
	for i := 0; i+len(name) <= len(line); {
		if !strings.HasPrefix(line[i:], name) {
			_, size := utf8.DecodeRuneInString(line[i:])
			if size < 1 {
				break
			}
			i += size
			continue
		}
		if i > 0 {
			prev, _ := utf8.DecodeLastRuneInString(line[:i])
			if prev == '_' || unicode.IsLetter(prev) || unicode.IsDigit(prev) {
				i += len(name)
				continue
			}
		}
		after := i + len(name)
		if after < len(line) {
			next, _ := utf8.DecodeRuneInString(line[after:])
			if next == '_' || unicode.IsLetter(next) || unicode.IsDigit(next) || codegraphIdentContinues(line, after) {
				i += len(name)
				continue
			}
		}
		if codegraphInLiteral(line, i) {
			i += len(name)
			continue
		}
		return i
	}
	return -1
}

// codegraphIdentContinues reports that the spelling is the front of a
// longer qualified name. Foo::Bar is not a symbol in Foo::Bar::baz.
func codegraphIdentContinues(line string, after int) bool {
	if strings.HasPrefix(line[after:], "::") {
		return true
	}
	if after >= len(line) || line[after] != '.' || after+1 >= len(line) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(line[after+1:])
	return next == '_' || unicode.IsLetter(next) || unicode.IsDigit(next)
}

// codegraphIdentForQuery finds name on line. A short heading name may
// follow a qualifier only when that qualifier is the query's qualifier
// or a shorter suffix of it. Other::Bar does not bind to Foo::Bar.
func codegraphIdentForQuery(line, query, name string) int {
	offset := 0
	rest := line
	for {
		idx := codegraphIdentIndex(rest, name)
		if idx < 0 {
			return -1
		}
		abs := offset + idx
		if fits, _ := codegraphMatchQualifier(line, abs, query, name); fits {
			return abs
		}
		step := idx + len(name)
		if step >= len(rest) {
			return -1
		}
		offset += step
		rest = rest[step:]
	}
}

// codegraphMatchQualifier reports whether the spelling at idx can answer
// query. qualified is set when a Foo:: or Foo. prefix is present.
// The full query rejects a longer chain. A short name accepts that prefix
// when it is the query's qualifier or a shorter suffix of it.
func codegraphMatchQualifier(line string, idx int, query, name string) (fits, qualified bool) {
	qual, qualified := codegraphPrecedingQualifier(line, idx)
	if !qualified {
		return true, false
	}
	if name == query {
		return false, true
	}
	want := codegraphQueryQualifier(query)
	fits = want != "" && (qual == want || strings.HasSuffix(want, "::"+qual) || strings.HasSuffix(want, "."+qual))
	return fits, true
}

func codegraphLinesHaveFittingQualifier(lines []string, query, name string) bool {
	for _, line := range lines {
		if codegraphLineHasFittingQualifier(strings.TrimRight(line, "\r"), query, name) {
			return true
		}
	}
	return false
}

func codegraphLineHasFittingQualifier(line, query, name string) bool {
	offset := 0
	rest := line
	for {
		idx := codegraphIdentIndex(rest, name)
		if idx < 0 {
			return false
		}
		fits, qualified := codegraphMatchQualifier(line, offset+idx, query, name)
		if fits && qualified {
			return true
		}
		step := idx + len(name)
		if step >= len(rest) {
			return false
		}
		offset += step
		rest = rest[step:]
	}
}

func codegraphQueryQualifier(query string) string {
	if i := strings.LastIndex(query, "::"); i >= 0 {
		return query[:i]
	}
	if i := strings.LastIndex(query, "."); i > 0 {
		return query[:i]
	}
	return ""
}

func codegraphPrecedingQualifier(line string, idx int) (string, bool) {
	if idx < 1 || idx > len(line) {
		return "", false
	}
	i := idx
	for {
		if i >= 2 && strings.HasSuffix(line[:i], "::") {
			i -= 2
		} else if i >= 1 && line[i-1] == '.' {
			i--
		} else {
			break
		}
		end := i
		for i > 0 {
			r, size := utf8.DecodeLastRuneInString(line[:i])
			if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
				i -= size
				continue
			}
			break
		}
		if i == end {
			return "", false
		}
	}
	if i == idx {
		return "", false
	}
	qual := strings.TrimSuffix(strings.TrimSuffix(line[i:idx], "::"), ".")
	if qual == "" {
		return "", false
	}
	return qual, true
}

func codegraphBraceFollowsDecl(lines []string, i int, lua bool) bool {
	lines = codegraphMaskComments(lines, lua)
	if i < 0 || i >= len(lines) {
		return false
	}
	if codegraphBraceOpens(lines[i]) {
		return true
	}
	if codegraphSemiEnds(lines[i]) {
		return false
	}
	for j := i + 1; j < len(lines) && j <= i+6; j++ {
		if codegraphBraceOpens(lines[j]) {
			return true
		}
		if codegraphSemiEnds(lines[j]) {
			return false
		}
	}
	return false
}

func codegraphBracedSpan(lines []string, start int, lua bool) string {
	masked := codegraphMaskComments(lines, lua)
	var b strings.Builder
	depth, seen := 0, false
	for i := start; i < len(lines) && i < start+codegraphSourceBodyLines; i++ {
		line := strings.TrimRight(lines[i], "\r")
		fmt.Fprintf(&b, "%d\t%s\n", i+1, line)
		opens, closes := codegraphBraceDelta(masked[i])
		depth += opens - closes
		if opens > 0 {
			seen = true
		}
		if seen && depth < 1 {
			break
		}
	}
	if !seen {
		return ""
	}
	text := strings.TrimSpace(b.String())
	if start+codegraphSourceBodyLines < len(lines) && depth > 0 {
		text += "\n..."
	}
	return text
}

func codegraphStatementSpan(lines []string, start int) string {
	var b strings.Builder
	for i := start; i < len(lines) && i < start+12; i++ {
		line := strings.TrimRight(lines[i], "\r")
		fmt.Fprintf(&b, "%d\t%s\n", i+1, line)
		head := strings.TrimSpace(codegraphCodeHead(line))
		visible := head
		if at := codegraphCodeIndex(head); at >= 0 {
			visible = strings.TrimSpace(head[at:])
		}
		if strings.HasSuffix(visible, `\`) {
			continue
		}
		if codegraphOutsideLiteralIndex(visible, ';') >= 0 || strings.HasPrefix(visible, "#define") {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// codegraphMaskComments blanks comments, strings, and dead preprocessor
// branches, and keeps every other byte in place. #if 0 / #if false and the
// inactive side of #if 1 are the same lines the survey drops. A block comment,
// a Lua long comment (--[[ / --[=[), or an unclosed quote stays open on the
// following lines. A quote does not start a comment, and a comment does not
// start a quote. Once a block comment is open, */ closes it. A backslash
// escapes the next byte in " and ', not in a raw string. In a Lua file, --
// after code is a comment, and [[ / [=[ is a long string until its closer.
// Elsewhere a -- after code stays code, so a decrement does not open a long
// comment, and [[ stays code.
func codegraphMaskComments(lines []string, lua bool) []string {
	return codegraphMaskCommentsMode(lines, lua, false)
}

// codegraphMaskSurvey blanks comments and Lua long strings but keeps quoted
// text. Include paths and call-style initializers such as g_title("snake")
// live inside those quotes.
func codegraphMaskSurvey(lines []string, lua bool) []string {
	return codegraphMaskCommentsMode(lines, lua, true)
}

func codegraphMaskCommentsMode(lines []string, lua bool, keepStrings bool) []string {
	lines = strings.Split(codegraphLiveSource(strings.Join(lines, "\n"), lua), "\n")
	return codegraphMaskLines(lines, lua, keepStrings)
}

// codegraphMaskLines blanks comments and strings. It does not apply #if
// filtering. Live source calls this first so a directive inside a comment
// or a string is not a branch.
func codegraphMaskLines(lines []string, lua bool, keepStrings bool) []string {
	out := make([]string, len(lines))
	inBlock := false
	inString := byte(0)
	longLevel := -1
	for i, line := range lines {
		raw := strings.TrimRight(line, "\r")
		// A markdown fence is an odd run of backticks. Treating it as a raw
		// string swallows the fenced source that follows.
		if !inBlock && inString == 0 && longLevel < 0 && codegraphFenceLine(raw) {
			out[i] = raw
			continue
		}
		out[i], inBlock, inString, longLevel = codegraphMaskLine(raw, inBlock, inString, longLevel, lua, keepStrings)
	}
	return out
}

func codegraphFenceLine(line string) bool {
	trim := strings.TrimSpace(line)
	if len(trim) < 3 || trim[0] != '`' {
		return false
	}
	n := 0
	for n < len(trim) && trim[n] == '`' {
		n++
	}
	if n < 3 {
		return false
	}
	for _, r := range trim[n:] {
		if r == '_' || r == '+' || r == '-' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		return false
	}
	return true
}

func codegraphMaskLine(line string, inBlock bool, inString byte, longLevel int, lua bool, keepStrings bool) (string, bool, byte, int) {
	b := []byte(line)
	for i := 0; i < len(b); i++ {
		if longLevel >= 0 {
			if n := codegraphLongBracketClose(b[i:], longLevel); n > 0 {
				for j := 0; j < n; j++ {
					b[i+j] = ' '
				}
				i += n - 1
				longLevel = -1
				continue
			}
			b[i] = ' '
			continue
		}
		if inBlock {
			if b[i] == '*' && i+1 < len(b) && b[i+1] == '/' {
				b[i] = ' '
				b[i+1] = ' '
				i++
				inBlock = false
				continue
			}
			b[i] = ' '
			continue
		}
		if inString != 0 {
			if keepStrings {
				if inString != '`' && b[i] == '\\' && i+1 < len(b) {
					i++
					continue
				}
				if b[i] == inString {
					inString = 0
				}
				continue
			}
			if inString != '`' && b[i] == '\\' && i+1 < len(b) {
				b[i] = ' '
				b[i+1] = ' '
				i++
				continue
			}
			if b[i] == inString {
				inString = 0
			}
			b[i] = ' '
			continue
		}
		if keepStrings && (b[i] == '"' || b[i] == '\'' || b[i] == '`') {
			quote := b[i]
			j := i + 1
			for j < len(b) {
				if quote != '`' && b[j] == '\\' && j+1 < len(b) {
					j += 2
					continue
				}
				if b[j] == quote {
					i = j
					break
				}
				j++
			}
			if j >= len(b) {
				inString = quote
				break
			}
			continue
		}
		switch b[i] {
		case '"', '\'', '`':
			inString = b[i]
			b[i] = ' '
			continue
		}
		if i+1 < len(b) && b[i] == '-' && b[i+1] == '-' && (lua || !codegraphMaskHasCode(b[:i])) {
			if level, n := codegraphLongBracketOpen(b[i+2:]); n > 0 {
				end := i + 2 + n
				for j := i; j < end; j++ {
					b[j] = ' '
				}
				longLevel = level
				i = end - 1
				continue
			}
			for j := i; j < len(b); j++ {
				b[j] = ' '
			}
			break
		}
		if lua && b[i] == '[' {
			if level, n := codegraphLongBracketOpen(b[i:]); n > 0 {
				end := i + n
				for j := i; j < end; j++ {
					b[j] = ' '
				}
				longLevel = level
				i = end - 1
				continue
			}
		}
		if b[i] == '#' && codegraphHashComment(b[i:]) {
			for j := i; j < len(b); j++ {
				b[j] = ' '
			}
			break
		}
		if i+1 < len(b) && b[i] == '/' && b[i+1] == '/' {
			for j := i; j < len(b); j++ {
				b[j] = ' '
			}
			break
		}
		if i+1 < len(b) && b[i] == '/' && b[i+1] == '*' {
			b[i] = ' '
			b[i+1] = ' '
			i++
			inBlock = true
			continue
		}
	}
	return string(b), inBlock, inString, longLevel
}

// codegraphLongBracketOpen reads a Lua long bracket after "--".
// [[ is level 0 and [=[ is level 1. A short comment returns n == 0.
func codegraphLongBracketOpen(rest []byte) (level int, n int) {
	if len(rest) < 2 || rest[0] != '[' {
		return -1, 0
	}
	i := 1
	for i < len(rest) && rest[i] == '=' {
		i++
	}
	if i >= len(rest) || rest[i] != '[' {
		return -1, 0
	}
	return i - 1, i + 1
}

// codegraphLongBracketClose matches the closer for a long-bracket level.
// Level 0 closes on ]] and level 1 closes on ]=].
func codegraphLongBracketClose(rest []byte, level int) int {
	if level < 0 || len(rest) < level+2 || rest[0] != ']' {
		return 0
	}
	for i := 1; i <= level; i++ {
		if rest[i] != '=' {
			return 0
		}
	}
	if rest[level+1] != ']' {
		return 0
	}
	return level + 2
}

func codegraphMaskHasCode(prefix []byte) bool {
	for _, c := range prefix {
		if c != ' ' && c != '\t' && c != '\r' {
			return true
		}
	}
	return false
}

// codegraphHashComment reports a # comment. A preprocessor line stays, so
// #define is still a declaration and #if still selects a branch.
func codegraphHashComment(rest []byte) bool {
	s := strings.TrimSpace(string(rest))
	if !strings.HasPrefix(s, "#") {
		return false
	}
	s = strings.TrimSpace(s[1:])
	if s == "" {
		return true
	}
	name, _, _ := strings.Cut(s, " ")
	if i := strings.IndexByte(name, '('); i >= 0 {
		name = name[:i]
	}
	switch name {
	case "define", "include", "if", "ifdef", "ifndef", "elif", "else", "endif", "pragma", "error", "warning", "line", "undef":
		return false
	default:
		return true
	}
}

// codegraphDefinitionStart keeps a definition of the full name. The short
// heading name is used only when the file does not spell that full name.
func codegraphDefinitionStart(lines []string, name string, lua bool) int {
	start, _ := codegraphDefinitionMatch(lines, name, lua)
	return start
}

// codegraphDefinitionMatch returns the line and the heading name that
// located it. A later check has to use that name: the query can be
// Type::name while the line only contains name.
func codegraphDefinitionMatch(lines []string, name string, lua bool) (int, string) {
	lines = codegraphMaskComments(lines, lua)
	for _, candidate := range codegraphHeadingCandidates(lines, name) {
		if start := codegraphDefinitionStartExact(lines, name, candidate); start >= 0 {
			return start, candidate
		}
	}
	return -1, ""
}

func codegraphDefinitionStartExact(lines []string, query, name string) int {
	qualifiedOnly := name != query && codegraphLinesHaveFittingQualifier(lines, query, name)
	return codegraphDefinitionPass(lines, query, name, qualifiedOnly)
}

func codegraphDefinitionPass(lines []string, query, name string, qualifiedOnly bool) int {
	for i, line := range lines {
		raw := strings.TrimRight(line, "\r")
		rest, ok := codegraphNameCall(raw, name)
		if !ok || !codegraphCallQualifierFits(raw, query, name) {
			continue
		}
		if qualifiedOnly && !codegraphLineHasFittingQualifier(raw, query, name) {
			continue
		}
		// A focused explore keeps an opening line when it drops the body:
		// "47\tvoid reset() {" and the next line is queueDir. The brace is
		// not the function. A body indents the next line, or it closes.
		if codegraphBraceFollowsCall(lines, i, name) && !codegraphCollapsedSignature(lines, i) {
			return i
		}
		if codegraphSemiEnds(rest) {
			continue
		}
		// function/def/fn bodies are still definitions when the language
		// does not use braces. A call has the name and no keyword.
		if codegraphKeywordDefines(raw, name) {
			return i
		}
	}
	return -1
}

// codegraphCollapsedSignature reports a definition line whose body was
// omitted. The daemon leaves the opening brace and continues with the next
// symbol. A real body is indented under that line, or the brace closes.
func codegraphCollapsedSignature(lines []string, i int) bool {
	if i < 0 || i >= len(lines) {
		return false
	}
	raw := strings.TrimRight(lines[i], "\r")
	if !codegraphBraceOpens(raw) || codegraphBraceGroupCloses(raw) {
		return false
	}
	next := i + 1
	for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
		next++
	}
	if next >= len(lines) {
		return true
	}
	curText := codegraphStripNumberedLine(raw)
	nextRaw := strings.TrimRight(lines[next], "\r")
	nextText := codegraphStripNumberedLine(nextRaw)
	if codegraphIndent(nextText) > codegraphIndent(curText) {
		curN, curOK := codegraphLeadingLineNumber(raw)
		nextN, nextOK := codegraphLeadingLineNumber(nextRaw)
		if !curOK || !nextOK || nextN <= curN+1 {
			return false
		}
	}
	return codegraphSiblingSignature(nextText)
}

func codegraphLeadingLineNumber(line string) (int, bool) {
	i := strings.IndexByte(line, '\t')
	if i <= 0 || i >= 8 {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(line[:i]))
	if err != nil {
		return 0, false
	}
	return n, true
}

// codegraphBraceGroupCloses reports that a '{' on this line is matched here.
func codegraphBraceGroupCloses(line string) bool {
	opens, closes := codegraphBraceDelta(line)
	return opens > 0 && closes >= opens
}

// codegraphSiblingSignature is the next symbol in a focused fence, not a
// statement or a control block inside the function. opposite() is followed
// by "class Game", which is the next symbol and not a function signature.
func codegraphSiblingSignature(line string) bool {
	trim := strings.TrimSpace(line)
	if trim == "" {
		return false
	}
	if codegraphIntroducesType(trim) {
		return true
	}
	if !strings.Contains(trim, "(") || !codegraphBraceOpens(trim) {
		return false
	}
	fields := strings.Fields(trim)
	if len(fields) == 0 {
		return false
	}
	switch strings.Trim(fields[0], "*&") {
	case "if", "for", "while", "switch", "catch", "do", "else", "try", "foreach":
		return false
	default:
		return true
	}
}

func codegraphIntroducesType(trim string) bool {
	for _, kw := range []string{"class", "struct", "enum", "namespace", "union"} {
		if trim == kw || strings.HasPrefix(trim, kw+" ") || strings.HasPrefix(trim, kw+"\t") || strings.HasPrefix(trim, kw+"{") {
			return true
		}
	}
	return false
}

func codegraphBraceFollowsCall(lines []string, i int, name string) bool {
	if i < 0 || i >= len(lines) {
		return false
	}
	rest, ok := codegraphNameCall(strings.TrimRight(lines[i], "\r"), name)
	if !ok {
		return false
	}
	if codegraphBraceOpens(rest) {
		return true
	}
	if codegraphSemiEnds(rest) {
		return false
	}
	for j := i + 1; j < len(lines) && j <= i+6; j++ {
		part := strings.TrimRight(lines[j], "\r")
		if codegraphBraceOpens(part) {
			return true
		}
		if codegraphSemiEnds(part) {
			return false
		}
	}
	return false
}

// codegraphBlockBrace is true when `{` opens the function. A balanced `{}`
// in the parameter list, and a table or dict in the body, do not: the body
// still runs to `end` or the next dedent. A `{` that is still open, or that
// sits on the line which closes the parameter list, is the function block.
func codegraphBlockBrace(lines []string, i int, name string, lua bool) bool {
	lines = codegraphMaskComments(lines, lua)
	if i < 0 || i >= len(lines) {
		return false
	}
	rest, ok := codegraphNameCall(strings.TrimRight(lines[i], "\r"), name)
	if !ok || codegraphSemiEnds(rest) {
		return false
	}
	if codegraphBraceLeftOpen(rest) {
		return true
	}
	paren := codegraphParenDelta(rest)
	for j := i + 1; j < len(lines) && j <= i+6; j++ {
		raw := strings.TrimRight(lines[j], "\r")
		part := strings.TrimSpace(raw)
		if part == "" || strings.HasPrefix(part, "//") || strings.HasPrefix(part, "--") || strings.HasPrefix(part, "#") {
			continue
		}
		if codegraphBraceLeftOpen(raw) {
			return true
		}
		paren += codegraphParenDelta(raw)
		if paren <= 0 {
			return false
		}
	}
	return false
}

func codegraphBraceLeftOpen(line string) bool {
	opens, closes := codegraphBraceDelta(line)
	return opens > closes
}

func codegraphKeywordDefines(line, name string) bool {
	rest, ok := codegraphNameCall(line, name)
	if !ok {
		return false
	}
	return codegraphHeadKeyword(line, len(line)-len(rest))
}

// codegraphHeadKeyword reads the definition keyword before name. A qualifier
// may sit between them: function Audio.playTone, function Audio:playTone,
// and function Audio::playTone.
func codegraphHeadKeyword(line string, idx int) bool {
	if idx < 0 || idx > len(line) {
		return false
	}
	head := strings.TrimSpace(line[:idx])
	for head != "" {
		fields := strings.Fields(head)
		word := strings.Trim(fields[len(fields)-1], "*&")
		if codegraphDefineKeyword(word) {
			return true
		}
		cut := strings.TrimSpace(strings.TrimRight(head, ":."))
		if cut == head {
			return false
		}
		fields = strings.Fields(cut)
		if len(fields) == 0 {
			return false
		}
		head = strings.TrimSpace(strings.TrimSuffix(cut, fields[len(fields)-1]))
	}
	return false
}

func codegraphDefineKeyword(word string) bool {
	switch word {
	case "function", "def", "fn", "func", "fun", "sub", "proc", "method", "macro", "defn":
		return true
	default:
		return false
	}
}

func codegraphUnbracedBody(lines []string, start int, lua bool) string {
	// Indent and block words come from the masked line. A raw comment still
	// has an indent, which would close a Python body, and an end inside a
	// Lua long comment would close the function.
	masked := codegraphMaskComments(lines, lua)
	base := codegraphIndent(lines[start])
	python := codegraphSigEndsBlock(lines[start])
	depth := 1
	var b strings.Builder
	for i := start; i < len(lines) && i < start+codegraphSourceBodyLines; i++ {
		line := strings.TrimRight(lines[i], "\r")
		visible := line
		if i < len(masked) {
			visible = strings.TrimRight(masked[i], "\r")
		}
		trim := strings.TrimSpace(visible)
		if i > start && trim != "" && codegraphIndent(visible) <= base {
			if python || (depth <= 1 && codegraphUnbracedSibling(trim)) {
				break
			}
		}
		fmt.Fprintf(&b, "%d\t%s\n", i+1, line)
		if python || i == start {
			continue
		}
		depth += codegraphUnbracedOpenCount(trim) - codegraphUnbracedEndCount(trim)
		if depth <= 0 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func codegraphSigEndsBlock(line string) bool {
	return strings.HasSuffix(strings.TrimSpace(codegraphVisibleCode(line)), ":")
}

func codegraphUnbracedSibling(trim string) bool {
	switch codegraphFirstWord(trim) {
	case "function", "def", "fn", "func", "fun", "sub", "class", "module", "defn":
		return true
	default:
		return false
	}
}

func codegraphUnbracedOpenCount(trim string) int {
	switch codegraphFirstWord(trim) {
	case "if", "for", "while", "function", "do", "repeat", "class", "def", "fn", "func", "unless", "begin", "case", "module", "sub", "fun":
		return 1
	default:
		return 0
	}
}

func codegraphUnbracedEndCount(trim string) int {
	return codegraphWordHits(codegraphVisibleCode(trim), "end")
}

func codegraphFirstWord(line string) string {
	scan := strings.TrimSpace(codegraphVisibleCode(line))
	if scan == "" {
		return ""
	}
	i := 0
	for i < len(scan) {
		r, size := utf8.DecodeRuneInString(scan[i:])
		if unicode.IsLetter(r) || r == '_' {
			break
		}
		i += size
	}
	j := i
	for j < len(scan) {
		r, size := utf8.DecodeRuneInString(scan[j:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			break
		}
		j += size
	}
	return scan[i:j]
}

func codegraphWordHits(scan, word string) int {
	n := 0
	for _, field := range strings.FieldsFunc(scan, func(r rune) bool {
		return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if field == word {
			n++
		}
	}
	return n
}

// codegraphVisibleCode drops strings and line comments so a word inside
// them is not a block boundary.
func codegraphVisibleCode(line string) string {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			b.WriteByte(' ')
			continue
		}
		if c == '#' || (c == '-' && i+1 < len(line) && line[i+1] == '-') || (c == '/' && i+1 < len(line) && line[i+1] == '/') {
			break
		}
		b.WriteByte(c)
	}
	return b.String()
}

func codegraphIndent(line string) int {
	n := 0
	for _, r := range line {
		switch r {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

func codegraphCallQualifierFits(line, query, name string) bool {
	rest, ok := codegraphNameCall(line, name)
	if !ok {
		return false
	}
	fits, _ := codegraphMatchQualifier(line, len(line)-len(rest), query, name)
	return fits
}

func codegraphNameCall(line, name string) (string, bool) {
	at := codegraphCodeIndex(line)
	if at < 0 || line[at] == '#' {
		return "", false
	}
	key := name + "("
	for from := 0; from+len(key) <= len(line); {
		rel := strings.Index(line[from:], key)
		if rel < 0 {
			return "", false
		}
		p := from + rel
		if codegraphNameCallAt(line, p) {
			return line[p:], true
		}
		from = p + 1
	}
	return "", false
}

// codegraphNameCallAt reports that name( at p is a definition. A longer
// ident, a parenthesized call, obj.name(), obj->name(), and obj:name() are
// not. :: stays a qualifier. function Audio:playTone stays a definition.
func codegraphNameCallAt(line string, p int) bool {
	if codegraphInLiteral(line, p) {
		return false
	}
	if p <= 0 {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(line[:p])
	if prev == '_' || unicode.IsLetter(prev) || unicode.IsDigit(prev) {
		return false
	}
	head := strings.TrimRight(line[:p], " \t")
	if head == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(head)
	singleColon := r == ':' && !strings.HasSuffix(head, "::")
	if r == '(' || r == '>' || ((r == '.' || singleColon) && !codegraphHeadKeyword(line, p)) {
		return false
	}
	return true
}

func codegraphCodeHead(line string) string {
	if cut, _ := codegraphWalkLine(line, -1); cut >= 0 {
		return line[:cut]
	}
	return line
}

func codegraphBraceOpens(line string) bool {
	brace := codegraphOutsideLiteralIndex(line, '{')
	semi := codegraphOutsideLiteralIndex(line, ';')
	return brace >= 0 && (semi < 0 || brace < semi)
}

func codegraphSemiEnds(line string) bool {
	brace := codegraphOutsideLiteralIndex(line, '{')
	semi := codegraphOutsideLiteralIndex(line, ';')
	return semi >= 0 && (brace < 0 || semi < brace)
}

func codegraphBraceDelta(line string) (opens, closes int) {
	line = codegraphCodeHead(line)
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{':
			opens++
		case '}':
			closes++
		}
	}
	return opens, closes
}

func codegraphCapText(text string, max int) string {
	text = strings.TrimSpace(text)
	if len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + "\n..."
}

// codegraphRetargetReadAdvice replaces CodeGraph's own "Read the file"
// footer. A symbols-only result ends with that line, and the model then
// reads the whole file instead of asking for the named body. A zero-symbol
// file has no named body at all: its advice must send the model to read_file
// instead of forbidding it.
func codegraphRetargetReadAdvice(output string) string {
	if !strings.Contains(output, ">") {
		return output
	}
	advice := "> Call code_navigation with operation node and a name above for its body. Do not read_file this file to find it."
	if codegraphEmptySymbolMap(output) {
		advice = "> This file has no indexed symbols. Read it with read_file."
	}
	lines := strings.Split(output, "\n")
	changed := false
	for i, line := range lines {
		if !codegraphReadAdviceLine(strings.TrimSpace(line)) {
			continue
		}
		lines[i] = advice
		changed = true
	}
	if !changed {
		return output
	}
	return strings.Join(lines, "\n")
}

func codegraphReadAdviceLine(trim string) bool {
	if !strings.HasPrefix(trim, ">") {
		return false
	}
	if strings.Contains(trim, "do NOT Read") || strings.Contains(trim, "do not Read") {
		return false
	}
	if strings.Contains(trim, "like Read") {
		return true
	}
	// Already retargeted advice stays idempotent across a second pass.
	if strings.HasPrefix(trim, "> Call code_navigation with operation node and a name above") {
		return true
	}
	if strings.HasPrefix(trim, "> This file has no indexed symbols.") {
		return true
	}
	// A member outline offers Read or codegraph_node. The body is a node
	// lookup. A file codegraph could not read, and a config value it
	// withholds, still have to be read directly.
	return strings.Contains(trim, "Read `") && strings.Contains(trim, "codegraph_node")
}

// codegraphTrimSymbolMap removes the CLI footer. Hit line numbers keep the
// symbols around those lines, including one that sits in the middle of a long
// file. Without hit lines, both ends are kept so the list is not only its first page.
func codegraphTrimSymbolMap(data string, hits []int) string {
	var lines []string
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimRight(line, "\r")
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, ">") || strings.Contains(trim, "like Read") {
			continue
		}
		if trim == "" && len(lines) == 0 {
			continue
		}
		lines = append(lines, line)
	}
	if len(hits) > 0 && len(lines) > 90 {
		type mapRow struct {
			text   string
			symbol int
		}
		var rows []mapRow
		var starts []int
		symbols := 0
		for _, line := range lines {
			lineNo, isSymbol := codegraphMapSymbolLine(line)
			if !isSymbol {
				rows = append(rows, mapRow{text: line})
				continue
			}
			symbols++
			rows = append(rows, mapRow{text: line, symbol: symbols})
			starts = append(starts, lineNo)
		}
		keep := make([]bool, symbols+1)
		headN := symbols
		if headN > 15 {
			headN = 15
		}
		for i := 1; i <= headN; i++ {
			keep[i] = true
		}
		matched := false
		for _, hit := range hits {
			chosen := 0
			for i, start := range starts {
				if start == hit {
					chosen = i + 1
				}
			}
			if chosen == 0 {
				continue
			}
			matched = true
			lo, hi := chosen-12, chosen+12
			if lo < 1 {
				lo = 1
			}
			if hi > symbols {
				hi = symbols
			}
			for i := lo; i <= hi; i++ {
				keep[i] = true
			}
		}
		if matched {
			var kept []string
			gap := false
			for _, row := range rows {
				if row.symbol == 0 {
					kept = append(kept, row.text)
					gap = false
					continue
				}
				if keep[row.symbol] {
					kept = append(kept, row.text)
					gap = false
					continue
				}
				if len(kept) > 0 && !gap {
					kept = append(kept, "...")
					gap = true
				}
			}
			return strings.TrimSpace(strings.Join(kept, "\n"))
		}
	}
	const head, tail = 45, 45
	if len(lines) > head+tail {
		kept := make([]string, 0, head+tail+1)
		kept = append(kept, lines[:head]...)
		kept = append(kept, "...")
		kept = append(kept, lines[len(lines)-tail:]...)
		lines = kept
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func codegraphMapSymbolLine(line string) (int, bool) {
	trim := strings.TrimSpace(line)
	if !strings.HasPrefix(trim, "- ") {
		return 0, false
	}
	colon := strings.LastIndex(trim, ":")
	if colon < 0 {
		return 0, true
	}
	n, err := strconv.Atoi(strings.TrimSpace(trim[colon+1:]))
	if err != nil || n <= 0 {
		return 0, true
	}
	return n, true
}

func codegraphHitLinesForFile(output, file string) []int {
	plain := codegraphANSIPattern.ReplaceAllString(output, "")
	file = filepath.ToSlash(strings.TrimSpace(file))
	var lines []int
	for _, line := range strings.Split(plain, "\n") {
		line = strings.TrimRight(line, "\r")
		match := codegraphHitLocationPattern.FindStringSubmatch(line)
		if match == nil || filepath.ToSlash(strings.TrimSpace(match[1])) != file {
			continue
		}
		n, err := strconv.Atoi(match[2])
		if err != nil || n <= 0 {
			continue
		}
		lines = append(lines, n)
	}
	return lines
}

// codegraphAttachReferencedDecls adds file-scope constants, globals, and macros
// used by a returned function body. The body is the current source of that
// function; it is not the top of the file, and reading the file to find
// CLIENT_W or g_polishEnabled repeats work codegraph already located.
func codegraphAttachReferencedDecls(root, output string) string {
	if root == "" || strings.Contains(output, "Declarations referenced by this result") {
		return output
	}
	idents := codegraphFenceIdents(output)
	if len(idents) == 0 {
		return output
	}
	seen := map[string]bool{}
	var filePieces []codegraphDeclPiece
	var headers []string
	seenPath := map[string]bool{}
	for _, rel := range codegraphFilesReadyToEdit(output) {
		abs := rel
		if !filepath.IsAbs(rel) {
			abs = filepath.Join(root, filepath.FromSlash(rel))
		}
		abs = filepath.Clean(abs)
		if seenPath[abs] || !navigationWithinRoot(root, abs) {
			continue
		}
		seenPath[abs] = true
		data, err := os.ReadFile(abs)
		if err != nil || len(data) > 2<<20 {
			continue
		}
		lua := codegraphLuaFile(rel)
		filePieces = append(filePieces, codegraphCollectDeclPieces(string(data), output, "", idents, seen, lua)...)
		for _, inc := range codegraphQuotedIncludes(string(data), lua) {
			header := codegraphResolveInclude(root, abs, inc)
			if header == "" || seenPath[header] {
				continue
			}
			seenPath[header] = true
			headers = append(headers, header)
		}
	}
	var headerOnly, headerRest []codegraphDeclPiece
	fileNames := map[string]bool{}
	for _, piece := range filePieces {
		for _, name := range piece.names {
			fileNames[name] = true
		}
	}
	for _, header := range headers {
		data, err := os.ReadFile(header)
		if err != nil || len(data) > 2<<20 {
			continue
		}
		label, err := filepath.Rel(root, header)
		if err != nil || !navigationWithinRoot(root, header) {
			continue
		}
		for _, piece := range codegraphCollectDeclPieces(string(data), output, filepath.ToSlash(label), idents, seen, codegraphLuaFile(label)) {
			only := false
			for _, name := range piece.names {
				if !fileNames[name] {
					only = true
					break
				}
			}
			if only {
				headerOnly = append(headerOnly, piece)
			} else {
				headerRest = append(headerRest, piece)
			}
		}
	}
	reserve := len(headerOnly)
	if reserve > 6 {
		reserve = 6
	}
	reservedBytes := 0
	for i := 0; i < reserve; i++ {
		reservedBytes += len(headerOnly[i].block) + len(headerOnly[i].label) + 16
	}
	fileBytes := codegraphDeclBytes - reservedBytes
	if fileBytes < 400 {
		fileBytes = 400
	}
	var b strings.Builder
	added := 0
	wrote := map[string]bool{}
	emit := func(pieces []codegraphDeclPiece, countLimit, byteLimit int) int {
		n := 0
		for _, piece := range pieces {
			if added >= countLimit || b.Len() > byteLimit {
				break
			}
			if piece.label != "" && !wrote[piece.label] {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString("In " + piece.label + ":\n")
				wrote[piece.label] = true
			} else if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(piece.block)
			added++
			n++
		}
		return n
	}
	n := emit(filePieces, codegraphDeclCap-reserve, fileBytes)
	emit(headerOnly, codegraphDeclCap, codegraphDeclBytes)
	if n < len(filePieces) {
		emit(filePieces[n:], codegraphDeclCap, codegraphDeclBytes)
	}
	emit(headerRest, codegraphDeclCap, codegraphDeclBytes)
	if b.Len() == 0 {
		return output
	}
	return strings.TrimSpace(output) + codegraphDeclSection + b.String()
}

const codegraphDeclSection = "\n\nDeclarations referenced by this result, from the current file:\n"
const codegraphDeclCap = 24
const codegraphDeclBytes = 2500

type codegraphDeclPiece struct {
	label string
	block string
	names []string
}

func codegraphCollectDeclPieces(src, output, label string, idents, seen map[string]bool, lua bool) []codegraphDeclPiece {
	var out []codegraphDeclPiece
	for _, block := range codegraphFileScopeDecls(src, idents, lua) {
		key := strings.TrimSpace(block)
		if key == "" || seen[key] || strings.Contains(output, key) {
			continue
		}
		seen[key] = true
		line := block
		if i := strings.IndexByte(block, '\n'); i >= 0 {
			line = block[:i]
		}
		out = append(out, codegraphDeclPiece{label: label, block: block, names: codegraphDefinedNames(line)})
		if len(out) >= 40 {
			break
		}
	}
	return out
}

// codegraphQuotedIncludes lists headers the file itself includes. A constant
// used by the function often lives in that header, not in the function file.
// System includes use angle brackets and are not project source.
func codegraphQuotedIncludes(src string, lua bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, code := range codegraphMaskSurvey(strings.Split(src, "\n"), lua) {
		trim := strings.TrimSpace(code)
		if strings.HasPrefix(trim, "#") {
			trim = "#" + strings.TrimSpace(trim[1:])
		}
		if !strings.HasPrefix(trim, "#include \"") {
			continue
		}
		rest := strings.TrimPrefix(trim, "#include \"")
		end := strings.Index(rest, "\"")
		if end <= 0 || seen[rest[:end]] {
			continue
		}
		seen[rest[:end]] = true
		out = append(out, rest[:end])
	}
	return out
}

func codegraphResolveInclude(root, fromFile, inc string) string {
	inc = strings.TrimSpace(inc)
	if inc == "" || strings.Contains(inc, "\x00") {
		return ""
	}
	inc = filepath.Clean(filepath.FromSlash(inc))
	candidates := []string{
		filepath.Join(filepath.Dir(fromFile), inc),
		filepath.Join(root, inc),
	}
	for _, abs := range candidates {
		abs = filepath.Clean(abs)
		if !navigationWithinRoot(root, abs) {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		return abs
	}
	return ""
}

func codegraphFenceIdents(output string) map[string]bool {
	want := map[string]bool{}
	in := false
	lua := false
	var body []string
	add := func(lines []string) {
		if len(lines) == 0 {
			return
		}
		// The same mask as disk lookup. A name inside a comment, a string,
		// or a Lua long string is not a referenced declaration. A #if 0
		// region in the fence is not one either.
		live := codegraphLiveSource(strings.Join(lines, "\n"), lua)
		for _, code := range codegraphMaskLines(strings.Split(live, "\n"), lua, false) {
			for _, id := range codegraphScanIdents(code) {
				if len(id) < 3 || codegraphDeclSkip[id] {
					continue
				}
				want[id] = true
			}
		}
	}
	for _, line := range strings.Split(output, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			if in {
				add(body)
				body = nil
				in = false
				lua = false
				continue
			}
			in = true
			if lang := strings.TrimSpace(strings.TrimPrefix(trim, "```")); lang != "" {
				lua = codegraphFenceLangLua(lang)
			}
			continue
		}
		if in {
			body = append(body, codegraphStripNumberedLine(line))
			continue
		}
		if strings.Contains(line, "**Location:**") {
			if loc := codegraphLocationPath(line); loc != "" {
				lua = codegraphLuaFile(loc)
			}
		}
	}
	if in {
		add(body)
	}
	return want
}

func codegraphFenceLangLua(lang string) bool {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if i := strings.IndexAny(lang, " \t{"); i >= 0 {
		lang = lang[:i]
	}
	return lang == "lua"
}

func codegraphStripNumberedLine(line string) string {
	if i := strings.IndexByte(line, '\t'); i > 0 && i < 8 {
		if _, err := strconv.Atoi(line[:i]); err == nil {
			return line[i+1:]
		}
	}
	return line
}

func codegraphScanIdents(line string) []string {
	var ids []string
	start := -1
	for i, r := range line {
		if r == '_' || unicode.IsLetter(r) || (start >= 0 && unicode.IsDigit(r)) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			ids = append(ids, line[start:i])
			start = -1
		}
	}
	if start >= 0 {
		ids = append(ids, line[start:])
	}
	return ids
}

var codegraphDeclSkip = map[string]bool{
	"auto": true, "bool": true, "break": true, "case": true, "char": true, "class": true,
	"const": true, "continue": true, "default": true, "double": true, "else": true, "enum": true,
	"false": true, "float": true, "for": true, "goto": true, "int": true, "long": true,
	"nullptr": true, "return": true, "short": true, "signed": true, "sizeof": true, "static": true,
	"struct": true, "switch": true, "this": true, "true": true, "unsigned": true, "void": true, "while": true,
}

type codegraphPPFrame struct {
	live     bool
	keepBoth bool
	taken    bool
}

// codegraphLiveSource blanks lines in a #if 0 / #if false region. An
// unbalanced brace or include there is not code. #if 1 keeps its then-branch
// only. An unknown condition keeps both branches. Directives are read from
// the comment and string mask, so a #if inside a comment, a quote, or a Lua
// long string does not change the live region. Outside Lua, [[ stays code.
func codegraphLiveSource(src string, lua bool) string {
	// "# if 0" is a real directive. A check for the exact text "#if" skips it
	// and then the disabled branch is surveyed as live code.
	if !strings.Contains(src, "#") {
		return src
	}
	lines := strings.Split(src, "\n")
	masked := codegraphMaskLines(lines, lua, false)
	out := make([]string, len(lines))
	var stack []codegraphPPFrame
	for i, line := range lines {
		visible := ""
		if i < len(masked) {
			visible = masked[i]
		}
		dir, arg := codegraphDirective(visible)
		if dir != "" {
			codegraphPPApply(dir, arg, &stack)
			continue
		}
		if codegraphPPSkipping(stack) {
			continue
		}
		out[i] = strings.TrimRight(line, "\r")
	}
	return strings.Join(out, "\n")
}

func codegraphDirective(visible string) (string, string) {
	trim := strings.TrimSpace(visible)
	if !strings.HasPrefix(trim, "#") {
		return "", ""
	}
	rest := strings.TrimSpace(trim[1:])
	name, arg, _ := strings.Cut(rest, " ")
	if i := strings.IndexByte(name, '('); i >= 0 {
		arg = strings.TrimSpace(name[i:] + " " + arg)
		name = name[:i]
	}
	switch name {
	case "if", "ifdef", "ifndef", "elif", "else", "endif":
		return name, strings.TrimSpace(arg)
	default:
		return "", ""
	}
}

func codegraphPPConstFalse(arg string) bool {
	arg = strings.TrimSpace(arg)
	return arg == "0" || arg == "(0)" || arg == "false" || arg == "(false)"
}

func codegraphPPConstTrue(arg string) bool {
	arg = strings.TrimSpace(arg)
	return arg == "1" || arg == "(1)" || arg == "true" || arg == "(true)"
}

func codegraphPPSkipping(stack []codegraphPPFrame) bool {
	for i := range stack {
		if !stack[i].live {
			return true
		}
	}
	return false
}

func codegraphPPApply(dir, arg string, stack *[]codegraphPPFrame) {
	switch dir {
	case "if", "ifdef", "ifndef":
		frame := codegraphPPFrame{live: true, keepBoth: true, taken: true}
		if codegraphPPSkipping(*stack) {
			frame = codegraphPPFrame{}
		} else if dir == "if" && codegraphPPConstFalse(arg) {
			frame = codegraphPPFrame{}
		} else if dir == "if" && codegraphPPConstTrue(arg) {
			frame = codegraphPPFrame{live: true, taken: true}
		}
		*stack = append(*stack, frame)
	case "else":
		codegraphPPAlt(stack, false, "")
	case "elif":
		codegraphPPAlt(stack, true, arg)
	case "endif":
		if len(*stack) > 0 {
			*stack = (*stack)[:len(*stack)-1]
		}
	}
}

func codegraphPPAlt(stack *[]codegraphPPFrame, elif bool, cond string) {
	s := *stack
	if len(s) == 0 {
		return
	}
	top := &s[len(s)-1]
	if codegraphPPSkipping(s[:len(s)-1]) {
		top.live = false
		return
	}
	if top.keepBoth {
		top.live = true
		return
	}
	if top.taken {
		top.live = false
		return
	}
	if elif && codegraphPPConstFalse(cond) {
		top.live = false
		return
	}
	top.live = true
	top.taken = true
}

func codegraphFileScopeDecls(src string, want map[string]bool, lua bool) []string {
	lines := strings.Split(codegraphLiveSource(src, lua), "\n")
	// Survey keeps quoted text so an include path and a call initializer stay
	// readable. Comments and Lua long strings are still blank. A declaration
	// or a brace inside them is not file scope.
	masked := codegraphMaskSurvey(lines, lua)
	var out []string
	depth := 0
	funcDepth := -1
	pendingFn := false
	for i := 0; i < len(lines); i++ {
		line := ""
		if i < len(masked) {
			line = strings.TrimRight(masked[i], "\r")
		}
		opens, closes := codegraphBraceDelta(line)
		if funcDepth >= 0 {
			depth += opens - closes
			if depth < 0 {
				depth = 0
			}
			if depth <= funcDepth {
				funcDepth = -1
			}
			continue
		}
		if pendingFn && !codegraphBreaksSignature(line) {
			if codegraphSignatureOpens(line) {
				base := depth
				depth += opens - closes
				if depth < 0 {
					depth = 0
				}
				if depth > base {
					funcDepth = base
				}
				pendingFn = false
				continue
			}
			if codegraphSemiEnds(line) {
				pendingFn = false
				continue
			}
			if !codegraphBraceOpens(line) {
				continue
			}
			pendingFn = false
		}
		pendingFn = false
		if codegraphLineOpensFunction(line) {
			base := depth
			depth += opens - closes
			if depth < 0 {
				depth = 0
			}
			if depth > base {
				funcDepth = base
			} else if !codegraphSemiEnds(line) {
				pendingFn = true
			}
			continue
		}
		if codegraphDirectFunctionDecl(line) {
			depth += opens - closes
			if depth < 0 {
				depth = 0
			}
			continue
		}
		if codegraphIsFileScopeDecl(line) && (want == nil || codegraphNamesWanted(line, want)) {
			block, consumed := codegraphTakeDecl(lines, masked, i, lua)
			if strings.TrimSpace(block) != "" {
				out = append(out, block)
			}
			for n := 0; n <= consumed && i+n < len(masked); n++ {
				visible := strings.TrimRight(masked[i+n], "\r")
				opens, closes := codegraphBraceDelta(visible)
				depth += opens - closes
			}
			if depth < 0 {
				depth = 0
			}
			i += consumed
			continue
		}
		opens, closes = codegraphBraceDelta(line)
		depth += opens - closes
		if depth < 0 {
			depth = 0
		}
	}
	return out
}

func codegraphIsFileScopeDecl(line string) bool {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, "//") || strings.HasPrefix(trim, "/*") || strings.HasPrefix(trim, "*") || strings.HasPrefix(trim, "#include") {
		return false
	}
	if strings.HasPrefix(trim, "#define ") {
		return true
	}
	return strings.Contains(trim, ";") || strings.Contains(trim, "=")
}

func codegraphNamesWanted(line string, want map[string]bool) bool {
	for _, name := range codegraphDefinedNames(line) {
		if want[name] {
			return true
		}
	}
	return false
}

// codegraphDefinedNames is the name a declaration introduces. A later
// constant that only mentions CLIENT_W in its initializer is not that name,
// so it does not take a slot from the global the function actually uses.
func codegraphDefinedNames(line string) []string {
	line = codegraphCodeHead(line)
	trim := strings.TrimSpace(line)
	if strings.HasPrefix(trim, "#define") {
		rest := strings.TrimSpace(strings.TrimPrefix(trim, "#define"))
		ids := codegraphScanIdents(rest)
		if len(ids) == 0 || len(ids[0]) < 3 || codegraphDeclSkip[ids[0]] {
			return nil
		}
		return []string{ids[0]}
	}
	var names []string
	seen := map[string]bool{}
	paren := 0
	init := false
	pending := ""
	flush := func(next byte) {
		name := pending
		pending = ""
		if name == "" || init || paren > 0 || len(name) < 3 || codegraphDeclSkip[name] || seen[name] {
			return
		}
		switch next {
		case '=', '[', ',', ';':
			seen[name] = true
			names = append(names, name)
		}
	}
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == '"' || r == '\'' {
			flush(0)
			i = codegraphSkipString(line, i)
			continue
		}
		if r == '_' || unicode.IsLetter(r) {
			flush(0)
			start := i
			i += size
			for i < len(line) {
				r2, s2 := utf8.DecodeRuneInString(line[i:])
				if r2 == '_' || unicode.IsLetter(r2) || unicode.IsDigit(r2) {
					i += s2
					continue
				}
				break
			}
			pending = line[start:i]
			continue
		}
		switch r {
		case '(':
			if name := codegraphParenDeclarator(line, i); name != "" && !init && paren == 0 && len(name) >= 3 && !codegraphDeclSkip[name] && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
			if !init && paren == 0 && pending != "" && len(pending) >= 3 && !codegraphDeclSkip[pending] && !seen[pending] && codegraphArgsAreInitializer(line, i) {
				seen[pending] = true
				names = append(names, pending)
			}
			flush('(')
			if !init {
				paren++
			}
		case ')':
			flush(')')
			if paren > 0 && !init {
				paren--
			}
		case '=':
			flush('=')
			if paren == 0 {
				init = true
			}
		case ',':
			flush(',')
			if paren == 0 {
				init = false
			}
		case ';':
			flush(';')
		case '[':
			flush('[')
		case ' ', '\t', '*', '&', ':':
		default:
			flush(0)
		}
		i += size
	}
	flush(0)
	return names
}

// codegraphParenDeclarator reads (*name) and (*name[n]). A function pointer
// introduces that name; the parentheses are not a function parameter list.
func codegraphParenDeclarator(line string, open int) string {
	j := open + 1
	sawStar := false
	for j < len(line) {
		r, size := utf8.DecodeRuneInString(line[j:])
		if r == ' ' || r == '\t' || r == '*' || r == '&' {
			if r == '*' {
				sawStar = true
			}
			j += size
			continue
		}
		break
	}
	if !sawStar || j >= len(line) {
		return ""
	}
	r, size := utf8.DecodeRuneInString(line[j:])
	if r != '_' && !unicode.IsLetter(r) {
		return ""
	}
	start := j
	j += size
	for j < len(line) {
		r, size = utf8.DecodeRuneInString(line[j:])
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			j += size
			continue
		}
		break
	}
	name := line[start:j]
	for {
		for j < len(line) {
			r, size = utf8.DecodeRuneInString(line[j:])
			if r == ' ' || r == '\t' {
				j += size
				continue
			}
			break
		}
		if j < len(line) && line[j] == '[' {
			for j < len(line) && line[j] != ']' {
				j++
			}
			if j < len(line) && line[j] == ']' {
				j++
			}
			continue
		}
		break
	}
	if j >= len(line) || line[j] != ')' {
		return ""
	}
	return name
}

// codegraphArgsAreInitializer reports a parenthesized initializer such as
// Rect g_rect(0, 0, W, H). A parameter list such as void draw(int x) is not
// one, so that name is not kept as a global.
func codegraphArgsAreInitializer(line string, open int) bool {
	depth := 1
	argStart := true
	for i := open + 1; i < len(line) && depth > 0; {
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == '"' || r == '\'' {
			if depth == 1 && argStart {
				return true
			}
			i = codegraphSkipString(line, i)
			argStart = false
			continue
		}
		if r == ' ' || r == '\t' {
			i += size
			continue
		}
		if depth == 1 && argStart && codegraphExprArg(line, i) {
			return true
		}
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 1 {
				argStart = true
				i += size
				continue
			}
		}
		argStart = false
		i += size
	}
	return false
}

func codegraphExprArg(line string, i int) bool {
	if i >= len(line) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(line[i:])
	switch r {
	case '"', '\'', '{', '+', '-', '!', '~', '.':
		return true
	}
	if unicode.IsDigit(r) {
		return true
	}
	if r != '_' && !unicode.IsLetter(r) {
		return false
	}
	for i < len(line) {
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			i += size
			continue
		}
		break
	}
	for {
		for i < len(line) {
			r, size := utf8.DecodeRuneInString(line[i:])
			if r == ' ' || r == '\t' {
				i += size
				continue
			}
			break
		}
		if i+1 < len(line) && line[i] == ':' && line[i+1] == ':' {
			i += 2
			for i < len(line) {
				r, size := utf8.DecodeRuneInString(line[i:])
				if r == ' ' || r == '\t' {
					i += size
					continue
				}
				break
			}
			if i >= len(line) {
				return false
			}
			r, size := utf8.DecodeRuneInString(line[i:])
			if r != '_' && !unicode.IsLetter(r) {
				return false
			}
			i += size
			for i < len(line) {
				r, size = utf8.DecodeRuneInString(line[i:])
				if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
					i += size
					continue
				}
				break
			}
			continue
		}
		return i < len(line) && line[i] == '(' && !codegraphNextIsStar(line, i+1)
	}
}

// codegraphDirectFunctionDecl reports a prototype or a file-scope call.
// Those lines introduce no variable, and a header full of them would crowd
// out the constants a file survey is meant to show. A function pointer and
// any other line that does introduce a name stays.
func codegraphDirectFunctionDecl(line string) bool {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, "#") || len(codegraphDefinedNames(line)) > 0 {
		return false
	}
	if !strings.Contains(line, "(") || !strings.Contains(line, ";") {
		return false
	}
	paren := 0
	lastIdent := false
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == '"' || r == '\'' {
			i = codegraphSkipString(line, i)
			lastIdent = false
			continue
		}
		if r == '_' || unicode.IsLetter(r) {
			i += size
			for i < len(line) {
				r2, s2 := utf8.DecodeRuneInString(line[i:])
				if r2 == '_' || unicode.IsLetter(r2) || unicode.IsDigit(r2) {
					i += s2
					continue
				}
				break
			}
			lastIdent = true
			continue
		}
		switch r {
		case ' ', '\t':
			i += size
			continue
		case '(':
			if paren == 0 && lastIdent && !codegraphNextIsStar(line, i+size) {
				return true
			}
			paren++
			lastIdent = false
		case ')':
			if paren > 0 {
				paren--
			}
			lastIdent = false
		case '=':
			if paren == 0 {
				return false
			}
			lastIdent = false
		case '*', '&':
			lastIdent = false
		default:
			lastIdent = false
		}
		i += size
	}
	return false
}

func codegraphNextIsStar(line string, i int) bool {
	for i < len(line) {
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == ' ' || r == '\t' {
			i += size
			continue
		}
		return r == '*'
	}
	return false
}

func codegraphSkipString(line string, i int) int {
	if i >= len(line) {
		return len(line)
	}
	quote := line[i]
	i++
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		if line[i] == quote {
			return i + 1
		}
		i++
	}
	return len(line)
}

// codegraphBreaksSignature reports a new declaration that follows a line
// which only looked like the start of a function. A macro call has
// parentheses and no brace; the next global still has to be kept.
func codegraphBreaksSignature(line string) bool {
	trim := strings.TrimSpace(codegraphCodeHead(line))
	if strings.HasPrefix(trim, "#define ") || strings.HasPrefix(trim, "namespace ") || strings.HasPrefix(trim, "class ") || strings.HasPrefix(trim, "struct ") || strings.HasPrefix(trim, "enum ") {
		return true
	}
	return strings.Contains(trim, "=") && len(codegraphDefinedNames(line)) > 0
}

// codegraphSignatureOpens reports the brace that begins a split function.
// namespace { also has a brace, and it is not that function.
func codegraphSignatureOpens(line string) bool {
	if !codegraphBraceOpens(line) {
		return false
	}
	head := strings.TrimSpace(codegraphCodeHead(line))
	if strings.HasPrefix(head, "{") {
		return true
	}
	brace := strings.Index(head, "{")
	return brace > 0 && strings.Contains(head[:brace], ")")
}

// codegraphLineOpensFunction reports a function definition. A macro and a
// global initialized by a call also contain parentheses. The macro starts
// with #, and the initializer has '=' before the call.
func codegraphLineOpensFunction(line string) bool {
	trim := strings.TrimSpace(line)
	if strings.HasPrefix(trim, "#") || !strings.Contains(line, "(") {
		return false
	}
	head := codegraphCodeHead(line)
	if eq := strings.Index(head, "="); eq >= 0 {
		if paren := strings.Index(head, "("); paren < 0 || eq < paren {
			return false
		}
	}
	if codegraphBraceOpens(line) {
		return true
	}
	return !strings.Contains(head, ";")
}

func codegraphTakeDecl(lines, masked []string, start int, lua bool) (string, int) {
	if start < 0 || start >= len(lines) {
		return "", 0
	}
	visibleAt := func(n int) string {
		i := start + n
		if i < 0 || i >= len(masked) {
			return ""
		}
		return strings.TrimRight(masked[i], "\r")
	}
	first := visibleAt(0)
	if strings.HasPrefix(strings.TrimSpace(first), "#define ") {
		var b []string
		for n := 0; n < 8 && start+n < len(lines); n++ {
			line := strings.TrimRight(lines[start+n], "\r")
			b = append(b, line)
			if !strings.HasSuffix(strings.TrimRight(visibleAt(n), " \t"), `\`) {
				return strings.Join(b, "\n"), n
			}
		}
		return strings.Join(b, "\n"), len(b) - 1
	}
	var b []string
	depth := 0
	paren := 0
	for n := 0; n < 8 && start+n < len(lines); n++ {
		line := strings.TrimRight(lines[start+n], "\r")
		visible := visibleAt(n)
		if n > 0 && depth <= 0 && paren <= 0 && codegraphLineOpensFunction(visible) {
			break
		}
		// A Lua assignment has no semicolon. The next named declaration ends
		// this one. Trailing comment lines are not part of the value.
		if lua && n > 0 && depth <= 0 && paren <= 0 && strings.TrimSpace(visible) != "" && codegraphIsFileScopeDecl(visible) {
			for len(b) > 0 && strings.TrimSpace(visibleAt(len(b)-1)) == "" {
				b = b[:len(b)-1]
			}
			if len(b) == 0 {
				return "", 0
			}
			return strings.Join(b, "\n"), len(b) - 1
		}
		b = append(b, line)
		opens, closes := codegraphBraceDelta(visible)
		depth += opens - closes
		paren += codegraphParenDelta(visible)
		if strings.Contains(visible, ";") && depth <= 0 && paren <= 0 {
			return strings.Join(b, "\n"), n
		}
		// A declaration that does not continue must not swallow the next
		// function. Languages without semicolons put that function on the
		// following line.
		if n == 0 && depth <= 0 && paren <= 0 && !strings.Contains(visible, ";") && !codegraphDeclContinues(visible) {
			return line, 0
		}
	}
	if len(b) == 0 {
		return "", 0
	}
	return strings.Join(b, "\n"), len(b) - 1
}

func codegraphDeclContinues(line string) bool {
	trim := strings.TrimSpace(line)
	if trim == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(trim)
	switch r {
	case '\\', ',', '=', '(', '{', '[':
		return true
	default:
		return false
	}
}

func codegraphParenDelta(line string) int {
	line = codegraphCodeHead(line)
	delta := 0
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			delta++
		case ')':
			delta--
		}
	}
	return delta
}

// codegraphMissedNodeBody is the current definition when a pinned node lookup
// returned nothing. An index that has not caught a new symbol still leaves
// that definition in the file. The "Body for" line is what records the edit
// snapshot. A name that is not in the file stays a miss. definition is the
// same lookup as node.
func codegraphMissedNodeBody(root, operation, query, file string) (string, bool) {
	if operation != "node" && operation != "definition" {
		return "", false
	}
	pin := codegraphFileWithinRoot(root, file)
	symbol := strings.TrimSpace(query)
	if pin == "" || !codegraphRemoteNodeSymbol(symbol) || codegraphTargetIsFile(symbol) {
		return "", false
	}
	body := strings.TrimSpace(codegraphSourceBody(root, pin, symbol))
	if body == "" {
		body = strings.TrimSpace(codegraphDeclaredBody(root, pin, symbol))
	}
	if body == "" {
		return "", false
	}
	return "Body for " + symbol + " in " + pin + ".\n" + body, true
}

// codegraphFinishPinnedNode keeps a node result that already read the pinned
// file. A hit that does not — a symbol map, a stale span, a not-found note —
// is replaced by the definition on disk. Returning that hit left the edit
// gate closed after the model had called the lookup the gate demanded.
func codegraphFinishPinnedNode(root, operation, query, file, output string) string {
	if operation != "node" && operation != "definition" {
		return output
	}
	// The index has no such file. The definition on disk is not an index hit.
	// Replacing this sentence would record one, and the next survey would
	// refuse to read the bytes.
	if codegraphMCPIndexedFileMiss(output) {
		return output
	}
	if codegraphFileWithinRoot(root, file) == "" {
		return output
	}
	if codegraphOutputReadiesPin(root, file, output) {
		return output
	}
	if body, ok := codegraphMissedNodeBody(root, operation, query, file); ok {
		return body
	}
	return output
}

func codegraphOutputReadiesPin(root, pin, output string) bool {
	for _, path := range codegraphFilesReadyToEdit(output) {
		if codegraphSamePinnedFile(root, pin, path) {
			return true
		}
	}
	return false
}

func codegraphSamePinnedFile(root, pin, listed string) bool {
	pin = strings.TrimPrefix(codegraphFileWithinRoot(root, pin), "./")
	other := codegraphFileWithinRoot(root, listed)
	if other == "" {
		other = strings.TrimSpace(strings.ReplaceAll(listed, `\`, "/"))
	}
	other = strings.TrimPrefix(other, "./")
	if pin == "" {
		return false
	}
	if pin == other {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(pin, other)
}

// attachCodegraphPinnedNodeBody supplies the definition `node --file` leaves
// out. A result that already contains that definition is left as it is.
// A staleness banner means those lines are the old index, so the disk body
// replaces them. Keeping the banner withdrew the edit snapshot.
func attachCodegraphPinnedNodeBody(root, output string, cmds [][]string) string {
	if root == "" || len(cmds) != 1 {
		return output
	}
	file, symbol, ok := codegraphPinnedNode(cmds[0])
	if !ok {
		return output
	}
	stale := codegraphMCPStale(output) && codegraphMCPStaleFile(output, file)
	if !stale && codegraphExcerptDefinesFile(output, symbol, file) {
		return output
	}
	body := strings.TrimSpace(codegraphSourceBody(root, file, symbol))
	if body == "" {
		return output
	}
	fresh := "Body for " + symbol + " in " + file + ".\n" + body
	if stale {
		return fresh
	}
	return fresh + "\n" + strings.TrimSpace(output)
}

func attachCodegraphSymbolMap(bin, root, output string, cmds [][]string) string {
	if bin == "" || root == "" || !codegraphQueryBatch(cmds) {
		return output
	}
	file := codegraphDominantHitFile(output, root)
	if file == "" {
		return output
	}
	var bodies strings.Builder
	for _, name := range codegraphBodyTargets(output, file) {
		// node --file returns the trail only. node without --file returns the
		// indexed range, which can be an older line of a different function.
		body := codegraphSourceBody(root, file, name)
		if body == "" {
			continue
		}
		if bodies.Len() > 0 {
			bodies.WriteString("\n\n")
		}
		bodies.WriteString("Body for " + name + " in " + file + ".\n")
		bodies.WriteString(codegraphCapText(body, 8000))
	}
	ctx, cancel := codegraphStepContext()
	defer cancel()
	data, err := runCodegraphCommand(ctx, bin, root, "node", "--symbols-only", file)
	if err != nil || !strings.Contains(data, "### Symbols") {
		if bodies.Len() == 0 {
			return output
		}
		return strings.TrimSpace(output) + "\n\n" + bodies.String()
	}
	data = codegraphTrimSymbolMap(data, codegraphHitLinesForFile(output, file))
	result := strings.TrimSpace(output)
	if bodies.Len() > 0 {
		result += "\n\n" + bodies.String()
	}
	return result + "\n\n" + fmt.Sprintf(codegraphSymbolMapNote, file) + "\n" + data
}

// codegraphRemoteAcceptHit keeps a codegraph result. A one-line miss, or a
// query score below 2000, falls through to text search. execute() puts a
// staleness banner and a worktree notice in front of the tool sentence, so
// the first letter line of the raw text is not that sentence. The instruction
// match stops at "For accurate content": the words that follow contain " of ",
// which the shell mutation check reads as dd.
const codegraphRemoteAcceptHit = "_cg_esc=$(printf '\\033'); _cg_plain=$(printf '%s\\n' \"$_cg_out\" | sed \"s/${_cg_esc}\\\\[[0-9;]*[A-Za-z]//g\"); _cg_first=$(printf '%s\\n' \"$_cg_plain\" | sed -n '/were edited since the last index sync/d; /CodeGraph results below come from a different git worktree/d; /^[[:space:]]*For accurate content/d; /^[[:space:]]*- .* (edited .*ms ago/d; /[[:alpha:]]/p' | head -n 1); _cg_score=$(printf '%s\\n' \"$_cg_plain\" | sed -n 's/.*(\\([0-9][0-9]*\\)%).*/\\1/p' | head -n 1); case \"$_cg_first\" in *'Symbol \"'*' not found'*) ;; *'No results found'*) ;; *'No relevant code found'*) ;; *'No files indexed'*) ;; *'No indexed file matches'*) ;; *'No callers found'*) ;; *'No callees found'*) ;; *'Search Results'*) if [ -z \"$_cg_score\" ] || [ \"$_cg_score\" -ge 2000 ]; then printf '%s\\n' \"$_cg_out\"; _cg_hit=1; _cg_term_hit=1; fi ;; *[![:space:]]*) printf '%s\\n' \"$_cg_out\"; _cg_hit=1; _cg_term_hit=1 ;; esac"

// codegraphRemoteAcceptNamedNode is the node accept path. A misspelled name
// still prints the nearest symbol and exits 0; that body is not the symbol
// the caller asked for, so the text search has to run.
func codegraphRemoteAcceptNamedNode(symbol string) string {
	if !codegraphRemoteNodeSymbol(symbol) {
		return codegraphRemoteAcceptHit
	}
	const printed = "printf '%s\\n' \"$_cg_out\"; _cg_hit=1; _cg_term_hit=1"
	var heads []string
	for _, name := range codegraphNodeHeadingNames(symbol) {
		heads = append(heads, "'## "+name+" '*|'## "+name+"'|'## '*'::"+name+" '*|'## '*'."+name+" '*")
	}
	head := strings.Join(heads, "|")
	named := "*'definitions named \"" + symbol + "\"'*"
	replacement := "_cg_head=$(printf '%s\\n' \"$_cg_plain\" | sed -n '/^## /p' | head -n 1); case \"$_cg_head\" in " + head + ") " + printed + " ;; *) case \"$_cg_plain\" in " + named + ") " + printed + " ;; esac ;; esac ;; esac"
	needle := "*[![:space:]]*) " + printed + " ;; esac"
	if !strings.Contains(codegraphRemoteAcceptHit, needle) {
		return codegraphRemoteAcceptHit
	}
	return strings.Replace(codegraphRemoteAcceptHit, needle, "*[![:space:]]*) "+replacement, 1)
}

// codegraphRemoteEdgeAfterExactNode runs callers or callees only after node
// names that symbol. Those commands otherwise return the nearest symbol's
// edges and label them with the name that was asked.
func codegraphRemoteEdgeAfterExactNode(verb, symbol, file string) string {
	if verb != "callers" && verb != "callees" {
		return ":"
	}
	if codegraphRemoteNodeSymbol(symbol) && (file != "" || codegraphSymbolIsQualified(symbol)) {
		// callers compares the whole string with node.name and ignores --file.
		// A qualified name misses, and a file pin would still mix in every
		// other file's edges. The node trail is already scoped.
		return codegraphRemoteQualifiedTrail(verb, symbol, file)
	}
	edge := "if _cg_out=$(\"$_cg_bin\" " + formatCodegraphRemoteArgs([]string{verb, symbol}) + " 2>&1); then " + codegraphRemoteAcceptHit + "; fi"
	if !codegraphRemoteNodeSymbol(symbol) {
		return edge
	}
	return "_cg_named=0; if _cg_out=$(\"$_cg_bin\" " + formatCodegraphRemoteArgs([]string{"node", symbol}) + " 2>&1); then " + codegraphRemoteNodeNameGate(symbol) + "; fi; if [ \"$_cg_named\" -eq 1 ]; then " + edge + "; fi"
}

// codegraphQualifiedAwk prints the heading, location, and one trail line for
// each section whose heading names the symbol. The program is single-quoted
// into a command substitution, so it must not contain a single quote.
const codegraphQualifiedAwk = `function ends(s, suf) { return length(s) >= length(suf) && substr(s, length(s) - length(suf) + 1) == suf } function want(h) { if (h == a || (b != "" && h == b)) return 1; if (a != "" && (ends(h, "." a) || ends(h, "::" a))) return 1; if (b != "" && (ends(h, "." b) || ends(h, "::" b))) return 1; return 0 } function flush() { if (keep && trail != "") { print head; if (loc != "") print loc; print trail } } { sub(/\r$/, ""); sub(/^[ \t]+/, "") } /^## / { flush(); head = $0; loc = ""; trail = ""; h = $0; sub(/^## /, "", h); sub(/ \(.*/, "", h); keep = want(h); next } keep && /^\*\*Location:/ && loc == "" { loc = $0; next } keep && index($0, label) == 1 { trail = $0; next } END { flush() }`

// codegraphRemoteQualifiedTrail keeps the resolved symbol's location and
// trail. callers compares the whole qualified string with node.name, misses,
// and then attaches the top neighbor's edges.
func codegraphRemoteQualifiedTrail(verb, symbol, file string) string {
	label := "**Called by \u2190"
	if verb == "callees" {
		label = "**Calls \u2192"
	}
	names := codegraphNodeHeadingNames(symbol)
	a, b := "", ""
	if len(names) > 0 {
		a = names[0]
	}
	if len(names) > 1 {
		b = names[1]
	}
	nodeArgs := []string{"node", symbol}
	if file != "" {
		nodeArgs = []string{"node", "--file", file, symbol}
	}
	return "_cg_named=0; if _cg_out=$(\"$_cg_bin\" " + formatCodegraphRemoteArgs(nodeArgs) + " 2>&1); then " + codegraphRemoteNodeNameGate(symbol) + "; fi; if [ \"$_cg_named\" -eq 1 ]; then _cg_edges=$(printf '%s\\n' \"$_cg_plain\" | awk -v a=" + remoteShellQuote(a) + " -v b=" + remoteShellQuote(b) + " -v label=" + remoteShellQuote(label) + " " + remoteShellQuote(codegraphQualifiedAwk) + "); if [ -n \"$_cg_edges\" ]; then printf '%s\\n' \"$_cg_edges\"; _cg_hit=1; _cg_term_hit=1; fi; fi"
}

// codegraphRemoteNodeNameGate sets _cg_named when the node heading is the
// requested symbol. It does not print the definition.
func codegraphRemoteNodeNameGate(symbol string) string {
	var heads []string
	for _, name := range codegraphNodeHeadingNames(symbol) {
		heads = append(heads, "'## "+name+" '*|'## "+name+"'|'## '*'::"+name+" '*|'## '*'."+name+" '*")
	}
	named := "*'definitions named \"" + symbol + "\"'*"
	return "_cg_esc=$(printf '\\033'); _cg_plain=$(printf '%s\\n' \"$_cg_out\" | sed \"s/${_cg_esc}\\\\[[0-9;]*[A-Za-z]//g\"); _cg_head=$(printf '%s\\n' \"$_cg_plain\" | sed -n '/^## /p' | head -n 1); case \"$_cg_head\" in " + strings.Join(heads, "|") + ") _cg_named=1 ;; *) case \"$_cg_plain\" in " + named + ") _cg_named=1 ;; esac ;; esac"
}

func codegraphRemoteNodeSymbol(symbol string) bool {
	if symbol == "" || len(symbol) > 200 {
		return false
	}
	for _, r := range symbol {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != ':' && r != '.' {
			return false
		}
	}
	return true
}

// codegraphOutputUseful reports whether CodeGraph returned a real hit.
// A miss still exits 0 and prints a one-line "not found" message; treating
// that as success would skip the text-search fallback.
func codegraphOutputUseful(output string) bool {
	text := strings.TrimSpace(output)
	if text == "" {
		return false
	}
	// Query output starts with a color-only line. The ranking header is the
	// next line that contains a letter. Source that merely mentions that
	// header later is still a hit.
	first := codegraphFirstLetterLine(text)
	if strings.Contains(first, "No results found") || strings.Contains(first, "No relevant code found") || strings.Contains(first, "No files indexed") || strings.Contains(first, "No indexed file matches") || strings.Contains(first, "No callers found") || strings.Contains(first, "No callees found") {
		return false
	}
	if strings.Contains(first, "Symbol \"") && strings.Contains(first, " not found") {
		return false
	}
	if strings.Contains(first, "Search Results") {
		if score, ok := codegraphBestScore(text); ok && score < 2000 {
			return false
		}
	}
	return true
}

// codegraphEmptySymbolMap reports a CodeGraph file answer that knows the file
// but holds no symbols in it. Comment-only and package-clause files produce
// this: the map carries no source, and no node query can return a body. Such a
// file must read from disk like an unindexed file; the edit gate must not
// demand a symbol lookup that cannot succeed.
func codegraphEmptySymbolMap(output string) bool {
	if strings.TrimSpace(output) == "" {
		return false
	}
	if codegraphEmptySymbolNote(output) {
		return true
	}
	first := strings.TrimSpace(codegraphFirstLetterLine(output))
	return codegraphEmptySymbolsHeaderRE.MatchString(first)
}

// codegraphEmptySymbolNote reports CodeGraph's empty-file sentence as an
// answer line. Source that quotes it inside a fence is not an answer, and a
// file whose path merely contains the words is not an empty map.
func codegraphEmptySymbolNote(output string) bool {
	if !strings.Contains(output, "No indexed symbols in this file") {
		return false
	}
	plain := codegraphANSIPattern.ReplaceAllString(output, "")
	inFence := false
	for _, line := range strings.Split(plain, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		switch trim {
		case "_No indexed symbols in this file._", "No indexed symbols in this file.", "_No indexed symbols in this file_.":
			return true
		}
	}
	return false
}

// codegraphEmptySymbolMapResult is codegraphEmptySymbolMap over the JSON
// payload executeLocalCodeNavigation returns.
func codegraphEmptySymbolMapResult(result codingToolExecutionResult) bool {
	if result.Outcome != codingToolOutcomeSuccess {
		return false
	}
	var payload codeNavigationOutput
	if err := json.Unmarshal([]byte(result.Text), &payload); err != nil {
		return false
	}
	return payload.Backend == "codegraph" && codegraphEmptySymbolMap(payload.Output)
}

// codegraphFileSymbolsOwnership classifies one file_symbols answer. A
// zero-symbol map is a known file the symbol index does not own: there is no
// body to return and no symbol to anchor an edit to.
func codegraphFileSymbolsOwnership(text string) (owned, known bool) {
	if strings.TrimSpace(text) == "" {
		return false, false
	}
	if codegraphEmptySymbolMap(text) {
		return false, true
	}
	return codegraphOutputUseful(text), true
}

// codegraphFirstLetterLine skips the color-only line codegraph prints before
// a query header, and the staleness or worktree preface it prepends to a
// tool sentence. That preface is not the answer. A later source line that
// quotes a miss stays a hit, because only this first answer line counts.
func codegraphFirstLetterLine(output string) string {
	output = codegraphANSIPattern.ReplaceAllString(output, "")
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || codegraphAnswerPreamble(line) {
			continue
		}
		for _, r := range line {
			if unicode.IsLetter(r) {
				return line
			}
		}
	}
	return ""
}

// codegraphAnswerPreamble reports a line CodeGraph adds in front of the tool
// sentence. The sentence itself starts on the next line.
func codegraphAnswerPreamble(line string) bool {
	if strings.Contains(line, "were edited since the last index sync") {
		return true
	}
	if strings.HasPrefix(line, "- ") && strings.Contains(line, " (edited ") && strings.Contains(line, "ms ago") {
		return true
	}
	if strings.HasPrefix(line, "For accurate content of those specific files") {
		return true
	}
	return strings.Contains(line, "CodeGraph results below come from a different git worktree")
}

// codegraphBestScore reads the first "(NNN%)" relevance codegraph query prints.
// A weak score is a fuzzy name, not a symbol the caller asked for.
func codegraphBestScore(output string) (int, bool) {
	match := codegraphScorePattern.FindStringSubmatch(output)
	if match == nil {
		return 0, false
	}
	score, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}
	return score, true
}

// codegraphCommandAccepted reports a usable codegraph result. node prints the
// nearest symbol when the exact name is missing, and that source must not
// count as a hit for the name that was asked.
func codegraphCommandAccepted(args []string, data string) bool {
	if symbol := codegraphNodeSymbolArg(args); symbol != "" {
		return codegraphNodeNamesSymbol(data, symbol)
	}
	return codegraphOutputUseful(data)
}

// codegraphNodeNamesSymbol is true when the node heading is the requested
// symbol. A heading for a different symbol is a fuzzy neighbor.
func codegraphNodeNamesSymbol(output, symbol string) bool {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" || !codegraphOutputUseful(output) {
		return false
	}
	plain := codegraphANSIPattern.ReplaceAllString(output, "")
	if strings.Contains(plain, "definitions named \""+symbol+"\"") {
		return true
	}
	for _, line := range strings.Split(plain, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		// The first heading is the symbol. A later ## line is source or a
		// following section, and must not make a neighbor count as a hit.
		name := strings.TrimSpace(strings.TrimPrefix(line, "## "))
		if i := strings.Index(name, " ("); i >= 0 {
			name = strings.TrimSpace(name[:i])
		}
		return codegraphHeadingNameMatches(name, symbol)
	}
	return false
}

// codegraphSymbolIsQualified reports a lookup whose CLI heading is the short
// name. callers and callees do not resolve that qualifier.
func codegraphSymbolIsQualified(symbol string) bool {
	symbol = strings.TrimSpace(symbol)
	if strings.Contains(symbol, "::") {
		return true
	}
	dot := strings.LastIndex(symbol, ".")
	return dot > 0 && dot < len(symbol)-1
}

// codegraphQualifiedEdges keeps the heading and location of each section that
// names the symbol, plus that section's trail. A later heading is a different
// symbol, and a prose line that merely starts with "Calls" is not an edge.
func codegraphQualifiedEdges(output, symbol, verb string) string {
	label := "**Called by \u2190"
	if verb == "callees" {
		label = "**Calls \u2192"
	}
	plain := codegraphANSIPattern.ReplaceAllString(output, "")
	var b strings.Builder
	var heading, location, trail string
	match := false
	flush := func() {
		if !match || trail == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(heading)
		if location != "" {
			b.WriteByte('\n')
			b.WriteString(location)
		}
		b.WriteByte('\n')
		b.WriteString(trail)
	}
	for _, line := range strings.Split(plain, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "## ") {
			flush()
			heading = line
			location = ""
			trail = ""
			name := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if i := strings.Index(name, " ("); i >= 0 {
				name = strings.TrimSpace(name[:i])
			}
			match = codegraphHeadingNameMatches(name, symbol)
			continue
		}
		if !match {
			continue
		}
		if location == "" && strings.HasPrefix(line, "**Location:") {
			location = line
			continue
		}
		if trail == "" && strings.HasPrefix(line, label) {
			trail = line
		}
	}
	flush()
	return b.String()
}

// codegraphNodeHeadingNames includes the short name of a qualified lookup.
// node prints ## playTone for Audio::playTone; a bare misspelling has no
// shorter form, so playTon still does not match playTone.
func codegraphNodeHeadingNames(symbol string) []string {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		return nil
	}
	names := []string{symbol}
	tail := ""
	if i := strings.LastIndex(symbol, "::"); i >= 0 {
		tail = symbol[i+2:]
	} else if i := strings.LastIndex(symbol, "."); i > 0 && i < len(symbol)-1 {
		tail = symbol[i+1:]
	}
	if tail != "" && tail != symbol {
		names = append(names, tail)
	}
	return names
}

func codegraphHeadingNameMatches(name, symbol string) bool {
	for _, candidate := range codegraphNodeHeadingNames(symbol) {
		if name == candidate || strings.HasSuffix(name, "."+candidate) || strings.HasSuffix(name, "::"+candidate) {
			return true
		}
	}
	return false
}

func (c *codingSubAgentCallbacks) executeLocalCodeNavigation(args map[string]interface{}) codingToolExecutionResult {
	operation, query, depth, err := normalizeCodeNavigationArgs(args)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	root := c.projectPath()
	if root == "" {
		return codingToolExecutionResult{Text: "project path unavailable", Outcome: codingToolOutcomeFailed}
	}
	file := strings.TrimSpace(fmt.Sprint(args["file"]))
	if file == "<nil>" {
		file = ""
	}
	line, _ := codingSubAgentArgumentIntegerValue(args["line"])
	column, _ := codingSubAgentArgumentIntegerValue(args["column"])
	bootstrap := c.codegraphBootstrapAllowed()
	backend, output, runErr := codegraphLocalNavigate(root, operation, query, file, int(line), int(column), depth, bootstrap)
	if runErr != nil {
		return codingToolExecutionResult{Text: runErr.Error(), Outcome: codingToolOutcomeFailed}
	}
	output = codegraphRetargetReadAdvice(output)
	var explorePaths []string
	var exploreRemainder bool
	var truncated bool
	// A file miss names the file as absent. Do not read it to decorate that
	// sentence as a symbol map, and do not record an edit snapshot.
	if backend == "codegraph" && !codegraphMCPIndexedFileMiss(output) {
		// Narrow before the cap so an unrelated project cannot spend the budget.
		output, explorePaths, exploreRemainder = codegraphPrepareExplore(operation, query, output)
		// A function body does not include the globals and constants it uses.
		// The model otherwise read_file's the top of the file and ripgreps those names.
		// A file lookup also keeps its structure section, so a long symbol list
		// cannot cut off the includes and file-scope declarations.
		fileQuery := ""
		if operation == "file_symbols" || codegraphTargetIsFile(query) {
			fileQuery = query
		}
		output, truncated = codegraphCapWithDecls(root, fileQuery, output)
		c.noteCodegraphReadSnapshots(root, output)
		c.noteCodegraphExplored(root, output, explorePaths)
	} else if backend != "codegraph" {
		output, truncated = capCodeNavigationOutput(output)
	}
	hint := codegraphContinueHint(backend, output)
	output, hint = codegraphPresentExplore(output, explorePaths, exploreRemainder, hint)
	payload, _ := json.Marshal(codeNavigationOutput{Backend: backend, Operation: operation, Query: query, Output: output, Truncated: truncated, ContinueWith: hint})
	// Candidate ranking is included in the structured output so the model can
	// compare suspects without rereading every raw match.
	candidates := retargetCodegraphCandidateProbes(backend, output, localizationCandidatesFromOutput(output))
	if len(candidates) > 0 {
		var wrapper map[string]interface{}
		_ = json.Unmarshal(payload, &wrapper)
		wrapper["candidates"] = candidates
		payload, _ = json.Marshal(wrapper)
	}
	return codingToolExecutionResult{Text: string(payload), Outcome: codingToolOutcomeSuccess}
}

// codegraphReadInstead answers a survey read with the codegraph file map when
// the index knows that file. There is no language whitelist: a hit is the map,
// a miss is a normal read. lines is the page cap on that survey, not a request
// for the body. start_line and offset name a window CodeGraph does not store,
// so those calls read the file. A stale snapshot of an indexed file stays on
// the map: code_navigation node refreshes the edit gate. A failed survey of a
// regular file that is already indexed does not fall through to its bytes.
// A path that is gone still does, so the missing-file error surfaces.
func (c *codingSubAgentCallbacks) codegraphReadInstead(fileArgs map[string]interface{}) (codingToolExecutionResult, bool) {
	path, _ := fileArgs["path"].(string)
	if c == nil || readArgsAskForBytes(fileArgs) || !c.sourceReadShouldUseCodegraph(path) {
		return codingToolExecutionResult{}, false
	}
	if result, ok := c.codegraphFileMap(path); ok {
		return result, true
	}
	// A failed survey is not a miss. A regular file that was already an index
	// hit stays off the byte path. A missing path or a directory has nothing
	// to protect, and the disk read reports that error without a snapshot.
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && c.codegraphPathWasIndexed(path) {
		return indexedSurveyUnavailable(path), true
	}
	return codingToolExecutionResult{}, false
}

func indexedSurveyUnavailable(path string) codingToolExecutionResult {
	return codingToolExecutionResult{
		Text:    fmt.Sprintf("文件 %q 在 CodeGraph 索引中，这次调查没有返回符号图。请调用 code_navigation，operation 用 node，query 填要修改的符号，file 填 %q。不要改为读取整份源码。", path, path),
		Outcome: codingToolOutcomeFailed,
	}
}

// readArgsAskForBytes reports a read_file that names a position. Callers
// normalize aliases onto start_line, end_line, and offset before this check.
// lines is only the maximum page size, including its limit alias, so it stays a survey.
func readArgsAskForBytes(args map[string]interface{}) bool {
	if n, ok := codingSubAgentArgumentIntegerValue(args["start_line"]); ok && n >= 1 {
		return true
	}
	if n, ok := codingSubAgentArgumentIntegerValue(args["end_line"]); ok && n >= 1 {
		return true
	}
	if n, ok := codingSubAgentArgumentIntegerValue(args["offset"]); ok && n >= 1 {
		return true
	}
	return false
}

// lineWindowSkipsEditSnapshot keeps a positioned read of an indexed file from
// unlocking edit_file. The window is the bytes at that position. The symbol
// body returned by code_navigation node is the edit snapshot.
func (c *codingSubAgentCallbacks) lineWindowSkipsEditSnapshot(args map[string]interface{}, path string) bool {
	if !readArgsAskForBytes(args) {
		return false
	}
	if c.codegraphOwnsSource(path) {
		return true
	}
	// The probe did not answer. A path already known to be indexed stays
	// locked; one line is not the symbol body.
	return c.codegraphPathWasIndexed(path)
}

// codegraphFileMapCache is one survey answer for an unchanged file. A write
// drops it. size and mod keep a later edit from replaying the old map.
type codegraphFileMapCache struct {
	size   int64
	mod    time.Time
	result codingToolExecutionResult
}

// codegraphFileOwnership is a hit or miss for one size and modification time.
// A miss is not kept after the file changes, so a later index update can be seen.
type codegraphFileOwnership struct {
	size  int64
	mod   time.Time
	owned bool
}

// codegraphFileMap is the indexed file map for a survey read. It does not
// record an edit snapshot. A symbol body from code_navigation node does.
func (c *codingSubAgentCallbacks) codegraphFileMap(path string) (codingToolExecutionResult, bool) {
	if c == nil {
		return codingToolExecutionResult{}, false
	}
	if remembered, ok := c.rememberedCodegraphFileMap(path); ok {
		return remembered, true
	}
	// This file version already missed. The line-window probe uses the same
	// record. A survey must not open the database again.
	if known, owned := c.codegraphSurveyKnown(path); known && !owned {
		return codingToolExecutionResult{}, false
	}
	if codegraphNavigationBinary() == "" {
		return codingToolExecutionResult{}, false
	}
	if codegraphFileLooksBinary(path) {
		return codingToolExecutionResult{}, false
	}
	query := c.codegraphProjectQuery(path)
	if strings.TrimSpace(query) == "" {
		return codingToolExecutionResult{}, false
	}
	before, err := os.Stat(path)
	if err != nil {
		return codingToolExecutionResult{}, false
	}
	result := c.executeLocalCodeNavigation(map[string]interface{}{
		"operation": "file_symbols",
		"query":     query,
	})
	if codegraphEmptySymbolMapResult(result) {
		// The index knows the file but has no symbols in it. There is no map
		// to return and no node body to unlock an edit; it must stay off the
		// symbol gate so read_file returns the bytes and records the snapshot.
		c.noteCodegraphEmptyFile(path, before)
		return codingToolExecutionResult{}, false
	}
	if !codegraphNavigationHit(result) {
		// A definite CodeGraph miss is remembered for this file version. The
		// next survey and the next line window both use it. An error is not a miss.
		if codegraphAnsweredMiss(result) {
			c.noteCodegraphOwnership(path, before, false)
		}
		return codingToolExecutionResult{}, false
	}
	c.noteCodegraphOwnership(path, before, true)
	c.trackSearchResult(codeNavigationToolName, map[string]interface{}{"operation": "file_symbols", "query": query}, result.Text, true)
	c.rememberCodegraphFileMap(path, before, result)
	return result, true
}

// codegraphAnsweredMiss reports a CodeGraph reply that names no indexed file.
// A fallback outline or a transport error is not an answer.
func codegraphAnsweredMiss(result codingToolExecutionResult) bool {
	if result.Outcome != codingToolOutcomeSuccess {
		return false
	}
	var payload codeNavigationOutput
	if err := json.Unmarshal([]byte(result.Text), &payload); err != nil {
		return false
	}
	return payload.Backend == "codegraph" && !codegraphOutputUseful(payload.Output)
}

func (c *codingSubAgentCallbacks) rememberedCodegraphFileMap(path string) (codingToolExecutionResult, bool) {
	info, err := os.Stat(path)
	if err != nil || c == nil {
		return codingToolExecutionResult{}, false
	}
	key := canonicalCodingPath(path)
	c.mu.Lock()
	entry, ok := c.codegraphFileMaps[key]
	c.mu.Unlock()
	if !ok || entry.size != info.Size() || !entry.mod.Equal(info.ModTime()) {
		return codingToolExecutionResult{}, false
	}
	return entry.result, true
}

func (c *codingSubAgentCallbacks) rememberCodegraphFileMap(path string, before os.FileInfo, result codingToolExecutionResult) {
	if c == nil || before == nil || !codegraphFileStatUnchanged(path, before) {
		return
	}
	key := canonicalCodingPath(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.codegraphFileMaps == nil {
		c.codegraphFileMaps = map[string]codegraphFileMapCache{}
	}
	c.codegraphFileMaps[key] = codegraphFileMapCache{size: before.Size(), mod: before.ModTime(), result: result}
}

func codegraphFileStatUnchanged(path string, before os.FileInfo) bool {
	if before == nil {
		return false
	}
	after, err := os.Stat(path)
	if err != nil {
		return false
	}
	return after.Size() == before.Size() && after.ModTime().Equal(before.ModTime())
}

func (c *codingSubAgentCallbacks) codegraphMappedRead(path string) bool {
	if c == nil {
		return false
	}
	_, owned := c.codegraphSurveyKnown(path)
	return owned
}

// codegraphSurveyKnown reports whether this path was already resolved against
// the index for the file's current size and modification time. A miss from an
// older version is not an answer.
func (c *codingSubAgentCallbacks) codegraphSurveyKnown(path string) (known, owned bool) {
	info, err := os.Stat(path)
	if c == nil || err != nil {
		return false, false
	}
	key := canonicalCodingPath(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.codegraphOwned[key]
	if !ok || entry.size != info.Size() || !entry.mod.Equal(info.ModTime()) {
		return false, false
	}
	return true, entry.owned
}

// codegraphPathWasIndexed reports an index hit remembered for this path.
// Editing the file drops the cached map, but the hit stays so a later stale
// survey does not dump the bytes. A definitive miss for the new bytes replaces it.
func (c *codingSubAgentCallbacks) codegraphPathWasIndexed(path string) bool {
	if c == nil || strings.TrimSpace(path) == "" {
		return false
	}
	key := canonicalCodingPath(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.codegraphOwned[key]
	return ok && entry.owned
}

// noteCodegraphOwnership records a hit or miss for the file version in before.
// The file changing during the query leaves the question unanswered. A hit for
// this same version is not replaced by a later miss.
func (c *codingSubAgentCallbacks) noteCodegraphOwnership(path string, before os.FileInfo, owned bool) {
	c.noteCodegraphOwnershipFor(path, before, owned, false)
}

// noteCodegraphEmptyFile records that the index knows the file but has no
// symbols in it for this version. A zero-symbol answer is definitive for
// these bytes, so it replaces an earlier hit: keeping that hit left the edit
// gate demanding a symbol body that cannot exist.
func (c *codingSubAgentCallbacks) noteCodegraphEmptyFile(path string, before os.FileInfo) {
	c.noteCodegraphOwnershipFor(path, before, false, true)
}

func (c *codingSubAgentCallbacks) noteCodegraphOwnershipFor(path string, before os.FileInfo, owned, replaceHit bool) {
	if c == nil || !codegraphFileStatUnchanged(path, before) {
		return
	}
	key := canonicalCodingPath(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.codegraphOwned == nil {
		c.codegraphOwned = map[string]codegraphFileOwnership{}
	}
	if prev, ok := c.codegraphOwned[key]; ok && prev.owned && !owned && !replaceHit && prev.size == before.Size() && prev.mod.Equal(before.ModTime()) {
		return
	}
	c.codegraphOwned[key] = codegraphFileOwnership{size: before.Size(), mod: before.ModTime(), owned: owned}
}

// codegraphOwnsSource reports that a survey of path is a codegraph hit. The
// answer is remembered. A project with no index is not probed, so a line
// window cannot install codegraph or create the database.
func (c *codingSubAgentCallbacks) codegraphOwnsSource(path string) bool {
	if c == nil || strings.TrimSpace(path) == "" {
		return false
	}
	if known, owned := c.codegraphSurveyKnown(path); known {
		return owned
	}
	before, err := os.Stat(path)
	if err != nil || codegraphNavigationBinary() == "" || codegraphNearestIndexRoot(c.projectPath()) == "" || codegraphFileLooksBinary(path) {
		return false
	}
	query := strings.TrimSpace(c.codegraphProjectQuery(path))
	if query == "" {
		return false
	}
	// Ask CodeGraph only. The full navigation falls through to a file outline
	// and ripgrep, and a timeout is not evidence that the file is unindexed.
	owned, known := codegraphIndexedFile(c.projectPath(), query)
	if !known {
		return false
	}
	c.noteCodegraphOwnership(path, before, owned)
	return owned
}

// codegraphIndexedFile reports whether the index has query. known is false
// when CodeGraph did not answer, so the caller must not remember a miss. A
// zero-symbol file is known but not owned: read_file must stay open for it.
func codegraphIndexedFile(root, query string) (owned, known bool) {
	bin := codegraphNavigationBinary()
	if bin == "" || strings.TrimSpace(query) == "" || codegraphNearestIndexRoot(root) == "" {
		return false, false
	}
	question := navigationQuestion("file_symbols", query, 0)
	// Nonempty text is the index's answer, including a file miss. A miss is
	// not useful, and it must not start the CLI on the daemon's database.
	if text, err := codegraphMCPNavigate(root, bin, "file_symbols", query, question, "", 0); err == nil && strings.TrimSpace(text) != "" {
		return codegraphFileSymbolsOwnership(text)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, _ := runCodegraphCommands(ctx, bin, root, codegraphCommandList("file_symbols", query, question, ""))
	return codegraphFileSymbolsOwnership(output)
}

func codegraphFileLooksBinary(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	return bytes.IndexByte(buf[:n], 0) >= 0
}

func (c *codingSubAgentCallbacks) sourceReadShouldUseCodegraph(path string) bool {
	// An index hit is a survey even when the edit snapshot is stale.
	// Checking that snapshot would read the whole file.
	if c.codegraphPathWasIndexed(path) {
		return true
	}
	ok, msg := c.validateReadSnapshot(path)
	return ok || msg == ""
}

func (c *codingSubAgentCallbacks) codegraphProjectQuery(path string) string {
	path = strings.TrimSpace(path)
	root := c.projectPath()
	if root != "" && filepath.IsAbs(path) {
		rel, err := filepath.Rel(root, path)
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !strings.HasPrefix(filepath.ToSlash(rel), "../") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(path)
}

func codegraphNavigationHit(result codingToolExecutionResult) bool {
	if result.Outcome != codingToolOutcomeSuccess {
		return false
	}
	var payload codeNavigationOutput
	if err := json.Unmarshal([]byte(result.Text), &payload); err != nil {
		return false
	}
	return payload.Backend == "codegraph" && codegraphOutputUseful(payload.Output)
}

// codegraphBootstrapAllowed is the write gate for install and codegraph init.
// A missing index is not a reason to skip the tool, but creating that index
// is a project write. Inquiry, launch/host commands, read-only nested roles,
// and the compatibility surface must not do it.
func (c *codingSubAgentCallbacks) codegraphBootstrapAllowed() bool {
	if c == nil || codingTaskLooksInquiry(c.task) || codingTaskLooksOperational(c.task) || taskIsGoalPlanPhase(c.task, c.reqCtx) {
		return false
	}
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		return false
	}
	if c.subagent != nil && c.subagent.nestDepth > 0 &&
		(c.subagent.role == codingRoleExplorer || c.subagent.role == codingRoleReviewer) {
		return false
	}
	return true
}

func runLocalCodeNavigation(root, operation, query string, depth int) (string, string, error) {
	return runLocalCodeNavigationWithPosition(root, operation, query, "", 0, 0, depth, true)
}

func runLocalCodeNavigationWithPosition(root, operation, query, file string, line, column, depth int, bootstrap bool) (string, string, error) {
	file = codegraphFileWithinRoot(root, file)
	// Install and index use their own budgets. The 30s query clock starts
	// afterward, so a slow bootstrap cannot cancel the codegraph call or the
	// ripgrep fallback that follows it.
	bin := lookCodegraphBinary()
	if bin == "" && bootstrap {
		bin = ensureLocalCodegraphBinary()
	}
	// A parent project can already own the index. CodeGraph queries walk up to
	// it, so a subdirectory must not build a second database beside that one.
	haveIndex := bin != "" && (codegraphNearestIndexRoot(root) != "" || (bootstrap && ensureLocalCodegraphIndex(root, bin)))
	if haveIndex {
		if text, mcpErr := codegraphMCPNavigate(root, bin, operation, query, navigationQuestion(operation, query, depth), file, line); mcpErr == nil && strings.TrimSpace(text) != "" {
			// The text may be a file miss. It is still the index answer, so
			// the CLI does not open the same database again.
			return "codegraph", codegraphFinishPinnedNode(root, operation, query, file, text), nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		argsList := codegraphCommandList(operation, query, navigationQuestion(operation, query, depth), file)
		output, missed := runCodegraphCommands(ctx, bin, root, argsList)
		cancel()
		if strings.TrimSpace(output) != "" {
			output = attachCodegraphSymbolMap(bin, root, output, argsList)
			output = attachCodegraphPinnedNodeBody(root, output, argsList)
			if len(missed) > 0 {
				extraCtx, extraCancel := context.WithTimeout(context.Background(), 30*time.Second)
				extra, _, extraErr := runLocalNavigationTextFallback(extraCtx, root, "explore", strings.Join(missed, " "))
				extraCancel()
				if extraErr == nil && strings.TrimSpace(extra) != "" {
					output = strings.TrimSpace(output) + "\n" + extra
				}
			}
		}
		// A symbol map or an empty node hit is not the body. The definition
		// still in the file is what the edit gate asked the model to fetch.
		if text := codegraphFinishPinnedNode(root, operation, query, file, output); strings.TrimSpace(text) != "" {
			return "codegraph", text, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if backend, output, ok := runLocalLSPNavigation(ctx, root, operation, query, file, line, column); ok {
		return backend, output, nil
	}
	return runLocalNavigationTextFallback(ctx, root, operation, query)
}

func runCodegraphCommands(ctx context.Context, bin, root string, cmds [][]string) (string, []string) {
	if len(cmds) == 0 {
		return "", nil
	}
	outs := make([]string, len(cmds))
	var wg sync.WaitGroup
	for i, args := range cmds {
		wg.Add(1)
		go func(i int, args []string) {
			defer wg.Done()
			if len(args) >= 2 && (args[0] == "callers" || args[0] == "callees") && (len(args) == 2 || (len(args) == 4 && args[2] == "--file")) {
				symbol := args[1]
				pin := ""
				if len(args) == 4 {
					pin = args[3]
				}
				// The name check and the edge list each get a full query
				// budget. One shared clock let a slow node cancel the callers
				// command, and the text search then ran for a symbol that exists.
				probeCtx, probeCancel := codegraphStepContext()
				nodeArgs := []string{"node", symbol}
				if pin != "" {
					nodeArgs = []string{"node", "--file", pin, symbol}
				}
				probe, _ := runCodegraphCommand(probeCtx, bin, root, nodeArgs...)
				probeCancel()
				if !codegraphNodeNamesSymbol(probe, symbol) {
					return
				}
				if pin != "" || codegraphSymbolIsQualified(symbol) {
					if edges := codegraphQualifiedEdges(probe, symbol, args[0]); edges != "" {
						outs[i] = edges
					}
					return
				}
				edgeCtx, edgeCancel := codegraphStepContext()
				data, err := runCodegraphCommand(edgeCtx, bin, root, args...)
				edgeCancel()
				if err == nil && codegraphOutputUseful(data) {
					outs[i] = data
				}
				return
			}
			data, err := runCodegraphCommand(ctx, bin, root, args...)
			if err == nil && codegraphCommandAccepted(args, data) {
				outs[i] = data
			}
		}(i, args)
	}
	wg.Wait()
	var b strings.Builder
	var missed []string
	for i, out := range outs {
		out = strings.TrimSpace(out)
		if out == "" {
			if len(cmds) > 1 && len(cmds[i]) > 0 && (cmds[i][0] == "query" || cmds[i][0] == "node") {
				missed = append(missed, cmds[i][len(cmds[i])-1])
			}
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(out)
	}
	return b.String(), missed
}

// codegraphStepContext is one query budget. The navigation clock that
// started the name check must not become the callers deadline: once that
// clock is done, callers would be skipped for a symbol that was found.
func codegraphStepContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func runLocalLSPNavigation(ctx context.Context, root, operation, query, file string, line, column int) (string, string, bool) {
	if file == "" {
		return "", "", false
	}
	abs := file
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, file)
	}
	if strings.EqualFold(filepath.Ext(abs), ".go") {
		if _, err := exec.LookPath("gopls"); err != nil {
			return "", "", false
		}
		verb := map[string]string{"definition": "definition", "references": "references", "implementation": "implementation"}[operation]
		if verb == "" {
			return "", "", false
		}
		if line < 1 {
			line = 1
		}
		if column < 1 {
			column = 1
		}
		cmd := exec.CommandContext(ctx, "gopls", verb, fmt.Sprintf("%s:%d:%d", abs, line, column))
		cmd.Dir = root
		hideCommandWindow(cmd)
		data, err := cmd.CombinedOutput()
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return "gopls", string(data), true
		}
	}
	// Generic LSP clients can be provided by the environment through lsp-cli.
	// Its stable command form lets non-Go projects participate without coupling
	// this harness to every language-server protocol implementation.
	if _, err := exec.LookPath("lsp-cli"); err == nil {
		cmd := exec.CommandContext(ctx, "lsp-cli", operation, "--file", abs, "--line", strconv.Itoa(line), "--column", strconv.Itoa(column), "--query", query)
		cmd.Dir = root
		hideCommandWindow(cmd)
		data, err := cmd.CombinedOutput()
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return "lsp-cli", string(data), true
		}
	}
	return "", "", false
}

func runLocalNavigationTextFallback(ctx context.Context, root, operation, query string) (string, string, error) {
	// A filename is not text inside the file. Searching the tree for
	// "snake.cpp" misses the file the caller asked to outline.
	if navigationShouldOutlineFile(operation, query) {
		if outline, ok := navigationFileSymbolOutline(root, query); ok {
			return "file", outline, nil
		}
	}
	rg := "rg"
	if _, err := navigationRipgrepPath(); err != nil {
		// Windows installs commonly have neither codegraph nor ripgrep. The
		// coding turn keeps the in-process code index warm, so answer the same
		// query from it instead of failing every navigation of the turn.
		if text, ok := runLocalCodeSearchFallback(ctx, root, query); ok {
			return "codesearch", text, nil
		}
		return "", "", fmt.Errorf("code navigation unavailable: codegraph produced no result, rg is not installed, and the in-process search found nothing")
	}
	pattern := navigationFallbackPattern(operation, query)
	cmd := exec.CommandContext(ctx, rg, "-n", "--no-heading", "--color", "never", "-m", "80", pattern, ".")
	cmd.Dir = root
	hideCommandWindow(cmd)
	data, err := cmd.CombinedOutput()
	if err != nil && len(data) == 0 {
		return "ripgrep", "", fmt.Errorf("no navigation matches for %q", query)
	}
	return "ripgrep", string(data), nil
}

// navigationRipgrepPath is the ripgrep lookup with a seam, so the fallback
// tests are deterministic on machines that do have ripgrep installed.
var navigationRipgrepPath = func() (string, error) {
	return exec.LookPath("rg")
}

// runLocalCodeSearchFallback ranks chunks from the in-process code index. It
// is the ripgrep substitute when this host has no rg binary: same project
// scope and query, no shell. The result names the backend so the model knows
// these are snippets, not a source read.
func runLocalCodeSearchFallback(ctx context.Context, root, query string) (string, bool) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", false
		}
	}
	query = strings.TrimSpace(query)
	root = strings.TrimSpace(root)
	if query == "" || root == "" {
		return "", false
	}
	res := codesearch.Search(codesearch.Request{
		Root:  root,
		Query: query,
		TopK:  8,
		// The index is warmed when the coding turn starts, so this window
		// usually buys nothing. A cold build that cannot finish here must not
		// block the tool call (a large repo can take minutes): answer with a
		// retry hint and let the background build finish.
		Wait: 2 * time.Second,
	})
	if res.Freshness == "warming" {
		return "in-process code index is still building (ripgrep is not installed); retry this navigation in a few seconds, or use list_directory / read_file meanwhile", true
	}
	if len(res.Hits) == 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteString("in-process code search (ripgrep is not installed); ranked snippets, not a full source read:\n")
	for _, hit := range res.Hits {
		fmt.Fprintf(&b, "\n%s:%d-%d", filepath.ToSlash(hit.Path), hit.StartLine, hit.EndLine)
		if hit.Symbol != "" {
			b.WriteString("  " + hit.Symbol)
		}
		b.WriteString("\n")
		b.WriteString(strings.TrimRight(hit.Snippet, "\n"))
		b.WriteString("\n")
	}
	return b.String(), true
}

func navigationFallbackPattern(operation, query string) string {
	quoted := regexp.QuoteMeta(strings.TrimSpace(query))
	switch operation {
	case "definition":
		// C and C++ definitions look like `void playTone(...) {` or `class Game`.
		// A call such as `playTone(440);` has a semicolon before any brace.
		return `(?i)((^|[^[:alnum:]_])` + quoted + `[[:space:]]*\([^;\n]*\{|(^|[^[:alnum:]_])(class|struct|enum|interface|func|function|def|type|typedef)\s+` + quoted + `([^[:alnum:]_]|$))`
	case "workspace_symbol":
		return `(?i)(^|[^[:alnum:]_])` + quoted + `([^[:alnum:]_]|$)`
	}
	fields := strings.Fields(query)
	if len(fields) < 2 {
		return quoted
	}
	var parts []string
	for _, field := range fields {
		field = strings.Trim(field, ".,;:!?\"'`()[]{}")
		if len([]rune(field)) < 3 || navigationFallbackStopWord(field) {
			continue
		}
		parts = append(parts, regexp.QuoteMeta(field))
		if len(parts) >= 6 {
			break
		}
	}
	if len(parts) == 0 {
		return quoted
	}
	return "(?i)(" + strings.Join(parts, "|") + ")"
}

func navigationFallbackStopWord(word string) bool {
	switch strings.ToLower(word) {
	case "the", "and", "for", "with", "from", "that", "this", "how", "what", "when", "where", "which", "into", "over", "code", "file", "data", "test", "tests", "check", "checks", "works", "using", "based",
		"int", "str", "err", "ctx", "buf", "tmp", "val", "ptr", "nil", "new", "var", "let", "get", "set", "len", "cap", "idx", "obj", "arg", "ret", "fmt", "raw", "out", "end", "max", "min", "pos", "num",
		"fix", "run", "use", "try", "put", "can", "may", "not", "but", "all", "one", "two", "its", "our", "you", "are", "was", "has", "had", "did", "own", "per", "via", "too", "now":
		return true
	default:
		return false
	}
}

// navigationSearchTokens picks a few search words from a prose question.
// A 3-letter token such as bmp is kept, but a 4-letter word does not outrank
// a longer specific word.
func navigationSearchTokens(query string, limit int) []string {
	if limit < 1 {
		return nil
	}
	type scoredToken struct {
		token string
		score int
		index int
	}
	var acronyms []string
	var rest []scoredToken
	for i, field := range strings.Fields(query) {
		field = strings.Trim(field, ".,;:!?\"'`()[]{}")
		if len([]rune(field)) < 3 || navigationFallbackStopWord(field) {
			continue
		}
		if len([]rune(field)) == 3 && navigationTokenIsAcronym(field) && len(acronyms) < 2 {
			acronyms = append(acronyms, field)
			continue
		}
		rest = append(rest, scoredToken{token: field, score: len([]rune(field)), index: i})
	}
	sort.SliceStable(rest, func(i, j int) bool {
		// Vague words such as sound/audio must not crowd out the project name.
		gi, gj := navigationTokenIsGeneric(rest[i].token), navigationTokenIsGeneric(rest[j].token)
		if gi != gj {
			return !gi
		}
		if rest[i].score != rest[j].score {
			return rest[i].score > rest[j].score
		}
		return rest[i].index < rest[j].index
	})
	out := make([]string, 0, limit)
	out = append(out, acronyms...)
	for _, item := range rest {
		if len(out) >= limit {
			break
		}
		out = append(out, item.token)
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func navigationTokenIsGeneric(token string) bool {
	switch strings.ToLower(token) {
	case "sound", "audio", "beep", "game", "tone", "noise", "music":
		return true
	default:
		return false
	}
}

func navigationTokenIsAcronym(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

func navigationResolveFile(root, query string) string {
	query = strings.TrimSpace(query)
	if query == "" || !codegraphTargetIsFile(query) {
		return ""
	}
	candidate := query
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, filepath.FromSlash(query))
	}
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && navigationWithinRoot(root, candidate) {
		return candidate
	}
	base := filepath.Base(query)
	bestDepth := -1
	var found string
	_ = walkDirFollowingJunctionRoot(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (name == ".git" || name == "build" || name == "node_modules" || codegraphIsDataDir(name)) {
				return fs.SkipDir
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr == nil && rel != "." && strings.Count(rel, string(filepath.Separator)) > 3 {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(name, base) || !navigationWithinRoot(root, path) {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		depth := strings.Count(rel, string(filepath.Separator))
		if found == "" || depth < bestDepth {
			found = path
			bestDepth = depth
		}
		if bestDepth == 0 {
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// walkDirFollowingJunctionRoot is filepath.WalkDir, except when root itself is
// a Windows directory junction. WalkDir uses Lstat, which does not report that
// junction as a directory, so a project reached through one used to look empty.
// A junction discovered under another directory is not followed.
// filepath.WalkDir turns SkipAll into a nil error, so a child directory is
// walked through a wrapper that still stops the rest of this root.
func walkDirFollowingJunctionRoot(root string, fn fs.WalkDirFunc) error {
	info, lerr := os.Lstat(root)
	if lerr != nil || info.Mode()&os.ModeIrregular == 0 {
		return filepath.WalkDir(root, fn)
	}
	followed, serr := os.Stat(root)
	if serr != nil || !followed.IsDir() {
		return filepath.WalkDir(root, fn)
	}
	entry := fs.FileInfoToDirEntry(followed)
	if err := fn(root, entry, nil); err != nil {
		if err == filepath.SkipDir || err == filepath.SkipAll {
			return nil
		}
		return err
	}
	children, err := os.ReadDir(root)
	if err != nil {
		err = fn(root, entry, err)
		if err == nil || err == filepath.SkipDir || err == filepath.SkipAll {
			return nil
		}
		return err
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	stopped := false
	wrapped := func(path string, d fs.DirEntry, err error) error {
		if stopped {
			return filepath.SkipAll
		}
		werr := fn(path, d, err)
		if werr == filepath.SkipAll {
			stopped = true
		}
		return werr
	}
	for _, child := range children {
		childPath := filepath.Join(root, child.Name())
		var walkErr error
		if child.IsDir() {
			walkErr = filepath.WalkDir(childPath, wrapped)
			if stopped {
				return nil
			}
			if walkErr != nil {
				return walkErr
			}
			continue
		}
		walkErr = wrapped(childPath, child, nil)
		if stopped || walkErr == filepath.SkipAll || walkErr == filepath.SkipDir {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
	}
	return nil
}

// navigationWithinRoot reports whether opening path stays inside root.
// Lexical containment is not enough. os.ReadFile follows a Windows junction,
// and a junction child resolves outside the project.
func navigationWithinRoot(root, path string) bool {
	root = filepath.Clean(strings.TrimSpace(root))
	path = filepath.Clean(strings.TrimSpace(path))
	if root == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	ok, err := isPathWithinDir(path, root)
	return err == nil && ok
}

func navigationFileSymbolOutline(root, query string) (string, bool) {
	path := navigationResolveFile(root, query)
	if path == "" {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 512<<10))
	if err != nil && len(data) == 0 {
		return "", false
	}
	rel := path
	if r, err := filepath.Rel(root, path); err == nil {
		rel = r
	}
	var preview strings.Builder
	var symbolLines []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	previewCount := 0
	for sc.Scan() {
		lineNo++
		raw := strings.TrimRight(sc.Text(), "\r")
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if previewCount < 40 {
			fmt.Fprintf(&preview, "%d: %s\n", lineNo, navigationTrimLine(trimmed, 180))
			previewCount++
		}
		if navigationLineLooksLikeSymbol(trimmed) {
			symbolLines = append(symbolLines, fmt.Sprintf("%d: %s", lineNo, navigationTrimLine(trimmed, 180)))
		}
	}
	if len(symbolLines) > 0 {
		shown := symbolLines
		if len(shown) > 80 {
			head := append([]string{}, shown[:40]...)
			head = append(head, "...")
			shown = append(head, shown[len(shown)-40:]...)
		}
		return filepath.ToSlash(rel) + "\n" + strings.Join(shown, "\n") + "\n", true
	}
	if previewCount == 0 {
		return "", false
	}
	return filepath.ToSlash(rel) + "\n" + preview.String(), true
}

func navigationTrimLine(line string, max int) string {
	if len([]rune(line)) <= max {
		return line
	}
	return string([]rune(line)[:max])
}

func navigationShouldOutlineFile(operation, query string) bool {
	switch operation {
	case "file_symbols", "node", "explore", "definition":
		return codegraphTargetIsFile(query)
	default:
		return false
	}
}

func navigationLineLooksLikeSymbol(line string) bool {
	trimmed := strings.TrimSpace(line)
	lower := strings.ToLower(trimmed)
	if trimmed == "" || strings.HasPrefix(lower, "//") || strings.HasPrefix(lower, "/*") || strings.HasPrefix(lower, "*") || strings.HasPrefix(lower, "#include") {
		return false
	}
	for _, prefix := range []string{"if ", "if(", "for ", "for(", "while ", "while(", "switch ", "switch(", "return ", "else "} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	if fields := strings.Fields(lower); len(fields) > 0 {
		switch fields[0] {
		case "func", "function", "class", "struct", "enum", "interface", "typedef", "#define", "def", "fn", "type":
			return true
		}
	}
	// Calls such as playTone(440); share parentheses with definitions.
	// A definition has a return type before the name and is not a statement.
	if strings.HasSuffix(lower, ";") || !strings.Contains(trimmed, "(") || !strings.Contains(trimmed, ")") {
		return false
	}
	open := strings.Index(trimmed, "(")
	head := strings.TrimSpace(trimmed[:open])
	if head == "" || strings.Contains(head, ".") || len(strings.Fields(head)) < 2 {
		return false
	}
	r, _ := utf8.DecodeRuneInString(trimmed)
	return unicode.IsLetter(r) || r == '_' || r == '~'
}

func (c *remoteCodingCallbacks) executeRemoteCodeNavigation(args map[string]interface{}) string {
	operation, query, depth, err := normalizeCodeNavigationArgs(args)
	if err != nil {
		return err.Error()
	}
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return "remote code navigation unavailable"
	}
	question := navigationQuestion(operation, query, depth)
	file := strings.TrimSpace(fmt.Sprint(args["file"]))
	if file == "<nil>" {
		file = ""
	}
	line, _ := codingSubAgentArgumentIntegerValue(args["line"])
	column, _ := codingSubAgentArgumentIntegerValue(args["column"])
	// Claim the one-shot install before SSH. If the command never ran, release
	// the claim so a dropped connection can try again.
	bootstrap, releaseBootstrap := c.claimRemoteCodegraphBootstrap()
	// The call that is still running init owns a partial database. Another
	// call must not query that file until init has finished.
	allowQuery := remoteCodegraphQueryAllowed(c.agent.projectDir, bootstrap)
	var result string
	codegraphHit := false
	succeeded := false
	if allowQuery && c.remoteCodegraphIndexCachedOrProbe() {
		// The index is already usable. Release the init claim before the
		// daemon handshake, or every other lookup in this task skips
		// codegraph while this connection is opening.
		if bootstrap {
			releaseBootstrap(false)
			bootstrap = false
		}
		text, mcpErr := c.callRemoteCodegraphMCP(operation, query, question, file, int(line))
		if mcpErr == nil && strings.TrimSpace(text) != "" {
			result = text
			codegraphHit = true
			succeeded = true
		} else if mcpErr != nil {
			// A symbol miss is an empty result, not a dead index. Drop the
			// cache only when the proxy itself failed.
			remoteCodegraphForgetIndex(c.agent.projectDir)
		}
	}
	if result == "" {
		command := remoteCodeNavigationCommand(operation, query, question, file, int(line), int(column), bootstrap, allowQuery)
		result = c.sshBash(map[string]interface{}{"command": command, "working_dir": c.agent.projectDir})
		_, ran := remoteCodingParseAuthoritativeExitMarker(result)
		releaseBootstrap(ran)
		succeeded = remoteCodingToolOutcome(result) == "success"
		// The marker is its own line, checked before the output cap. A long result
		// must not lose it, and a source line that merely mentions the word must
		// not count as a hit. The status test after the marker keeps a failed
		// text search from being reported as success.
		result, codegraphHit = takeRemoteCodegraphHitMarker(result)
		if codegraphHit {
			remoteCodegraphRememberIndex(c.agent.projectDir)
		}
	}
	var explorePaths []string
	var exploreRemainder bool
	if codegraphHit {
		result = codegraphRetargetReadAdvice(result)
		result, explorePaths, exploreRemainder = codegraphPrepareExplore(operation, query, result)
	}
	result, truncated := capCodeNavigationOutput(result)
	hintBackend := "remote:auto"
	if codegraphHit {
		hintBackend = "codegraph"
	}
	hint := codegraphContinueHint(hintBackend, result)
	result, hint = codegraphPresentExplore(result, explorePaths, exploreRemainder, hint)
	if succeeded {
		c.trackRemoteSearch(codeNavigationToolName, question, c.agent.projectDir, result, true)
	}
	payload, _ := json.Marshal(map[string]interface{}{"backend": hintBackend, "operation": operation, "query": query, "output": result, "truncated": truncated, "continue_with": hint, "candidates": retargetCodegraphCandidateProbes(hintBackend, result, localizationCandidatesFromOutput(result))})
	return string(payload)
}

// navigationQueryEscapesRoot reports a path code_navigation must not open.
// The remote shell's working directory is the project, so ".." and absolute
// paths would read outside it.
func navigationQueryEscapesRoot(query string) bool {
	query = strings.TrimSpace(query)
	if query == "" {
		return true
	}
	if strings.HasPrefix(query, "/") || strings.HasPrefix(query, `\`) || filepath.IsAbs(query) {
		return true
	}
	slash := strings.ReplaceAll(query, `\`, "/")
	for _, part := range strings.Split(slash, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// remoteNavigationFileOutline locates a source file inside the project and
// prints its definitions. More than 80 symbols keep the first and last 40.
func remoteNavigationFileOutline(query string) string {
	base := remoteShellQuote(filepath.Base(filepath.FromSlash(strings.ReplaceAll(strings.TrimSpace(query), `\`, "/"))))
	locate := remoteShallowFileAssignment(base)
	if !navigationQueryEscapesRoot(query) {
		quoted := remoteShellQuote(query)
		locate = "if [ -f " + quoted + " ]; then _cg_file=" + quoted + "; else " + remoteShallowFileAssignment(base) + "; fi"
	}
	pattern := remoteShellQuote(navigationRemoteFileSymbolPattern)
	return locate + "; if [ -n \"$_cg_file\" ] && [ -f \"$_cg_file\" ]; then _cg_syms=$(grep -nE " + pattern + " \"$_cg_file\"); _cg_n=$(printf '%s\\n' \"$_cg_syms\" | grep -c '[^[:space:]]' || true); if [ \"$_cg_n\" -gt 80 ]; then _cg_head=$(printf '%s\\n' \"$_cg_syms\" | head -n 40); _cg_tail=$(printf '%s\\n' \"$_cg_syms\" | tail -n 40); printf '%s\\n...\\n%s\\n' \"$_cg_head\" \"$_cg_tail\"; elif [ -n \"$_cg_syms\" ]; then printf '%s\\n' \"$_cg_syms\"; else head -n 40 \"$_cg_file\"; fi; else "
}

func remoteShallowFileAssignment(quotedBase string) string {
	return "_cg_file=$(find . -maxdepth 5 -type f -iname " + quotedBase + " ! -path '*/.git/*' ! -path '*/node_modules/*' ! -path '*/build/*' ! -path '*/.codegraph/*' ! -path '*/.codegraph-*/*' ! -path \"*/${_cg_dir}/*\" | awk 'BEGIN{bestn=999}{n=split($0,a,\"/\"); if(n>0 && n<bestn){bestn=n; best=$0}} END{if(best!=\"\") print best}')"
}

// remoteCodeNavigationShell prefers codegraph explore/node. When
// allowBootstrap is set and the command is missing, it tries the global npm
// package once, then codegraph init if the project has no index. A missing
// binary, a failed command, or empty output falls through to gopls/lsp/rg/grep.
func remoteCodeNavigationShell(operation, query, question, file string, line, column int, allowBootstrap bool) string {
	return remoteCodeNavigationCommand(operation, query, question, file, line, column, allowBootstrap, true)
}

func remoteCodeNavigationCommand(operation, query, question, file string, line, column int, allowBootstrap, allowQuery bool) string {
	invocation := formatCodegraphRemoteInvocation(codegraphCommandList(operation, query, question, file))
	var b strings.Builder
	// Keep stdout in variables. File redirections such as >/dev/null are
	// rejected as shell writes before this command can run. npm's global bin
	// is often absent from a login PATH, so an existing install is also
	// resolved from `npm prefix -g` before any install is attempted.
	b.WriteString(remoteCodegraphDirAssignment())
	b.WriteString("_cg_hit=0; ")
	if allowQuery {
		b.WriteString("_cg_miss=; _cg_bin=; if _cg_found=$(command -v codegraph 2>&1); then _cg_bin=codegraph; elif _cg_found=$(command -v codegraph.cmd 2>&1); then _cg_bin=codegraph.cmd; elif _cg_found=$(command -v npm 2>&1); then _cg_prefix=$(npm prefix -g); if [ -x \"$_cg_prefix/bin/codegraph\" ]; then _cg_bin=\"$_cg_prefix/bin/codegraph\"; elif [ -f \"$_cg_prefix/codegraph.cmd\" ]; then _cg_bin=\"$_cg_prefix/codegraph.cmd\"; fi; ")
		if allowBootstrap {
			b.WriteString("if [ -z \"$_cg_bin\" ]; then _cg_install=$(npm install -g " + remoteShellQuote(codegraphNPMPackage) + " 2>&1) || true; if _cg_found=$(command -v codegraph 2>&1); then _cg_bin=codegraph; elif _cg_found=$(command -v codegraph.cmd 2>&1); then _cg_bin=codegraph.cmd; else _cg_prefix=$(npm prefix -g); if [ -x \"$_cg_prefix/bin/codegraph\" ]; then _cg_bin=\"$_cg_prefix/bin/codegraph\"; elif [ -f \"$_cg_prefix/codegraph.cmd\" ]; then _cg_bin=\"$_cg_prefix/codegraph.cmd\"; fi; fi; fi; ")
		}
		b.WriteString("fi; if [ -n \"$_cg_bin\" ]; then ")
		b.WriteString(remoteCodegraphHasDBFunc())
		if allowBootstrap {
			// A killed init leaves a non-empty database. status rejects that
			// fragment. A status check still running after 20s is not a
			// rejection: a large database can outlive the short check. The
			// background pid is a shell, and its node child holds the database,
			// so the whole process tree is stopped and the lock is cleared
			// before the index is queried. A parent index already covers this
			// directory; init runs only when nothing above it is indexed.
			b.WriteString(remoteCodegraphProcessHelpers())
			b.WriteString("if [ -s \"$_cg_dir/codegraph.db\" ]; then if _cg_db_ok; then :; else _cg_unlock=$(\"$_cg_bin\" unlock . 2>&1) || true; if _cg_db_ok; then :; else rm -f \"$_cg_dir/codegraph.db\" \"$_cg_dir/codegraph.db-wal\" \"$_cg_dir/codegraph.db-shm\" \"$_cg_dir/daemon.pid\"; fi; fi; fi; ")
			b.WriteString("if ! _cg_has_db; then _cg_init=$(\"$_cg_bin\" init . 2>&1) || true; fi; ")
		}
		b.WriteString("if _cg_has_db; then " + invocation + "; fi; fi; ")
	}
	b.WriteString("if [ \"$_cg_hit\" -eq 0 ]; then ")
	if codegraphTargetIsFile(query) && navigationShouldOutlineFile(operation, query) {
		// An exact relative path is outlined in place. A missing file is found
		// by basename inside the project. Absolute paths and ".." are not opened.
		b.WriteString(remoteNavigationFileOutline(query))
	}
	if file != "" && (operation == "definition" || operation == "references" || operation == "implementation") {
		b.WriteString("if _cg_found=$(command -v gopls 2>&1) && [ " + remoteShellQuote(strings.ToLower(filepath.Ext(file))) + " = .go ]; then gopls " + operation + " " + remoteShellQuote(fmt.Sprintf("%s:%d:%d", file, maxLocalizationInt(line, 1), maxLocalizationInt(column, 1))))
		b.WriteString("; elif _cg_found=$(command -v lsp-cli 2>&1); then lsp-cli " + remoteShellQuote(operation) + " --file " + remoteShellQuote(file) + " --line " + strconv.Itoa(maxLocalizationInt(line, 1)) + " --column " + strconv.Itoa(maxLocalizationInt(column, 1)) + " --query " + remoteShellQuote(query))
		b.WriteString("; elif ")
	} else {
		b.WriteString("if ")
	}
	rgPattern := query
	if !codegraphTargetIsFile(query) {
		rgPattern = navigationFallbackPattern(operation, query)
	}
	b.WriteString("_cg_found=$(command -v rg 2>&1); then rg -n --no-heading --color never -m 80 -- " + remoteShellQuote(rgPattern) + " .; else grep -RIn -m 80 -- " + remoteShellQuote(query) + " .; fi")
	if codegraphTargetIsFile(query) && navigationShouldOutlineFile(operation, query) {
		b.WriteString("; fi")
	}
	b.WriteString("; fi; _cg_rc=$?; if [ \"$_cg_hit\" -eq 1 ]; then printf '%s\\n' " + remoteCodegraphHitMarker + "; fi; [ \"$_cg_rc\" -eq 0 ]")
	return b.String()
}

var (
	codegraphBootstrapMu        sync.Mutex
	codegraphInstallFailed      bool
	codegraphInstallBusy        bool
	codegraphInstallRetryAt     time.Time
	codegraphIndexMu            sync.Mutex
	codegraphIndexLocks         keyedMutexTable
	codegraphIndexBuilding      = map[string]bool{}
	codegraphIndexFailed        = map[string]bool{}
	remoteCodegraphBootstrapTry sync.Map
)

const (
	codegraphIndexFailedMaxEntries   = 128
	remoteCodegraphBootstrapCacheMax = 256
)

// rememberRemoteCodegraphBootstrapDone marks a project as bootstrapped and
// keeps the per-project set bounded. In-flight "running" claims are never
// evicted.
func rememberRemoteCodegraphBootstrapDone(key string) {
	remoteCodegraphBootstrapTry.Store(key, "done")
	live := 0
	remoteCodegraphBootstrapTry.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live <= remoteCodegraphBootstrapCacheMax {
		return
	}
	remoteCodegraphBootstrapTry.Range(func(k, v any) bool {
		if k == key || v == remoteCodegraphBootstrapRunning {
			return true
		}
		remoteCodegraphBootstrapTry.Delete(k)
		live--
		return live > remoteCodegraphBootstrapCacheMax
	})
}

const (
	remoteCodegraphBootstrapRunning = "running"

	// codegraphInstallBudget bounds one background npm install. A registry
	// that never answers must not leave the install goroutine running forever.
	codegraphInstallBudget = 2 * time.Minute
	// codegraphInstallCooldown keeps a timed-out background install from
	// starting again on the next navigation call. The binary is an
	// optimization: the fallback answers while the install is not there.
	codegraphInstallCooldown = 10 * time.Minute
)

// codegraphInstallCommand runs the one global npm install. A test seam: the
// install-state tests never run npm on the developer's machine.
var codegraphInstallCommand = func(ctx context.Context, npmBin string) (string, error) {
	return runCodegraphCommand(ctx, npmBin, "", "install", "-g", codegraphNPMPackage)
}

// codegraphBinaryOnDisk is lookCodegraphBinary with a seam, so install-state
// tests do not depend on the tools installed on this machine.
var codegraphBinaryOnDisk = lookCodegraphBinary

// codegraphNavigationBinary probes the CLI for file-map and line-window
// answers. A seam keeps the gate tests independent of the installed tools.
var codegraphNavigationBinary = lookCodegraphBinary

// codegraphLocalNavigate executes one local code_navigation lookup. A seam
// keeps the gate tests off the real CLI and index.
var codegraphLocalNavigate = runLocalCodeNavigationWithPosition

// codegraphNPMOnPath is the npm lookup with a seam, so install-state tests do
// not depend on this machine's PATH.
var codegraphNPMOnPath = func() string { return lookExecutable("npm", "npm.cmd") }

// codegraphInstallSpawnAllowed keeps a test binary from installing a package
// globally on the developer's machine. Tests replace it to exercise the
// scheduling path.
var codegraphInstallSpawnAllowed = func() bool { return !testing.Testing() }

// claimRemoteCodegraphBootstrap lets the first writable call install and
// init. release(false) drops the claim when the remote command never ran.
func (c *remoteCodingCallbacks) claimRemoteCodegraphBootstrap() (bool, func(bool)) {
	noop := func(bool) {}
	if c == nil || c.agent == nil || !c.agent.codegraphBootstrapAllowed() {
		return false, noop
	}
	key := c.agent.projectDir
	if _, loaded := remoteCodegraphBootstrapTry.LoadOrStore(key, remoteCodegraphBootstrapRunning); loaded {
		return false, noop
	}
	return true, func(ran bool) {
		if !ran {
			remoteCodegraphBootstrapTry.Delete(key)
			return
		}
		rememberRemoteCodegraphBootstrapDone(key)
	}
}

// remoteCodegraphQueryAllowed reports whether this call may read the index.
// The call that claimed bootstrap runs init and then queries. Every other
// call waits until that init is no longer in progress, because the database
// file appears before it is complete.
func remoteCodegraphQueryAllowed(projectDir string, bootstrapClaimed bool) bool {
	if bootstrapClaimed {
		return true
	}
	state, ok := remoteCodegraphBootstrapTry.Load(projectDir)
	return !ok || state != remoteCodegraphBootstrapRunning
}

// codegraphBootstrapAllowed reports whether this remote turn may install
// codegraph or create .codegraph/. Read-only and command-only turns may query
// an index that already exists.
func (a *RemoteCodingSubAgent) codegraphBootstrapAllowed() bool {
	if a == nil || a.readOnlyInquiry || a.operationalRequest {
		return false
	}
	return a.nestDepth == 0 || (a.role != codingRoleExplorer && a.role != codingRoleReviewer)
}

func lookCodegraphBinary() string {
	if runtime.GOOS == "windows" {
		if bin := lookExecutable("codegraph.cmd", "codegraph.exe"); bin != "" {
			return bin
		}
	}
	return lookExecutable("codegraph", "codegraph.cmd", "codegraph.exe")
}

func lookExecutable(names ...string) string {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && path != "" {
			return path
		}
	}
	return ""
}

// ensureLocalCodegraphBinary returns the codegraph command, starting one
// background npm install when it is missing. A global install is an
// opportunistic optimization: it must never hold a foreground tool call for
// its full timeout (npm has been observed stalling past 100s on a registry
// that never answers), so this call answers "" and the navigation fallback
// runs instead. The next call finds the binary once npm finishes. A hard npm
// failure is final; a timed-out attempt cools down before another start.
func ensureLocalCodegraphBinary() string {
	if bin := codegraphBinaryOnDisk(); bin != "" {
		return bin
	}
	npmBin := codegraphNPMOnPath()
	if npmBin != "" {
		if bin := codegraphBinaryBesideNPM(npmBin); bin != "" {
			return bin
		}
	}
	codegraphBootstrapMu.Lock()
	started := codegraphScheduleInstallLocked(npmBin)
	codegraphBootstrapMu.Unlock()
	if started {
		go codegraphRunBackgroundInstall(npmBin)
		return ""
	}
	// A concurrent install may have finished between the lookup and the lock.
	if bin := codegraphBinaryOnDisk(); bin != "" {
		return bin
	}
	if npmBin != "" {
		if bin := codegraphBinaryBesideNPM(npmBin); bin != "" {
			return bin
		}
	}
	return ""
}

// codegraphScheduleInstallLocked decides whether this call starts the single
// background install. The caller holds codegraphBootstrapMu. A missing npm is
// a final failure; a timed-out attempt waits out the cooldown.
func codegraphScheduleInstallLocked(npmBin string) bool {
	if codegraphInstallFailed || codegraphInstallBusy {
		return false
	}
	if npmBin == "" {
		codegraphInstallFailed = true
		log.Printf("[codegraph] install skipped: npm is not installed")
		return false
	}
	if !codegraphInstallSpawnAllowed() {
		return false
	}
	if !codegraphInstallRetryAt.IsZero() && time.Now().Before(codegraphInstallRetryAt) {
		return false
	}
	codegraphInstallBusy = true
	return true
}

// codegraphRunBackgroundInstall runs the one global npm install and records
// the outcome. It is not tied to the turn that started it: a slow or failed
// install only ever costs a later call a fallback answer.
func codegraphRunBackgroundInstall(npmBin string) {
	ctx, cancel := context.WithTimeout(context.Background(), codegraphInstallBudget)
	defer cancel()
	out, err := codegraphInstallCommand(ctx, npmBin)
	bin := codegraphBinaryOnDisk()
	if bin == "" {
		bin = codegraphBinaryBesideNPM(npmBin)
	}
	codegraphFinishBackgroundInstall(bin, out, err, ctx.Err())
}

// codegraphFinishBackgroundInstall records one finished background attempt.
func codegraphFinishBackgroundInstall(bin, out string, err, ctxErr error) {
	codegraphBootstrapMu.Lock()
	defer codegraphBootstrapMu.Unlock()
	codegraphInstallBusy = false
	if bin != "" {
		codegraphInstallRetryAt = time.Time{}
		log.Printf("[codegraph] npm install -g %s ready: %s", codegraphNPMPackage, bin)
		return
	}
	if codegraphInstallFailureIsFinal(ctxErr) {
		codegraphInstallFailed = true
		log.Printf("[codegraph] npm install -g %s failed: %v %s", codegraphNPMPackage, err, compactCodingSubAgentLogText(out, 400))
		return
	}
	codegraphInstallRetryAt = time.Now().Add(codegraphInstallCooldown)
	log.Printf("[codegraph] npm install -g %s timed out after %s; process tree stopped, next background attempt after %s: %s",
		codegraphNPMPackage, codegraphInstallBudget, codegraphInstallRetryAt.Format(time.RFC3339), compactCodingSubAgentLogText(out, 200))
}

// codegraphInstallFailureIsFinal reports a finished npm error. A deadline
// means the install was interrupted; a later call may start it again after the
// cooldown.
func codegraphInstallFailureIsFinal(ctxErr error) bool {
	return !errors.Is(ctxErr, context.DeadlineExceeded)
}

func codegraphBinaryBesideNPM(npmPath string) string {
	dir := filepath.Dir(npmPath)
	names := []string{"codegraph", "codegraph.cmd", "codegraph.exe"}
	if runtime.GOOS == "windows" {
		names = []string{"codegraph.cmd", "codegraph.exe", "codegraph"}
	}
	for _, name := range names {
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// codegraphDataDirName is the index directory CodeGraph will use. CODEGRAPH_DIR
// may rename that single path segment (for example .codegraph-win). An unsafe
// value is ignored, matching the command's own rule.
func codegraphDataDirName() string {
	name := strings.TrimSpace(os.Getenv("CODEGRAPH_DIR"))
	if codegraphDataDirNameSafe(name) {
		return name
	}
	return ".codegraph"
}

func codegraphDataDirNameSafe(name string) bool {
	// Match codegraph's own rule: one path segment inside the project.
	// A quote is also rejected so the remote shell can quote the name.
	if name == "" || name == "." || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\'\"\n\r") || filepath.IsAbs(name) {
		return false
	}
	return true
}

// codegraphIsDataDir reports an index directory. CodeGraph skips .codegraph,
// .codegraph-* siblings, and the active CODEGRAPH_DIR override.
func codegraphIsDataDir(name string) bool {
	if name == ".codegraph" || strings.HasPrefix(name, ".codegraph-") {
		return true
	}
	override := codegraphDataDirName()
	return override != ".codegraph" && name == override
}

// remoteCodegraphDirAssignment resolves the same directory name inside the
// remote shell. The value is a single safe path segment, never a path.
func remoteCodegraphDirAssignment() string {
	// Trim like the codegraph command, then keep one path segment. Spaces and
	// long names are valid. Quotes and separators are rejected through printf
	// so this script does not contain a raw quote the shell-write check would
	// treat as a redirection.
	return `_cg_dir=.codegraph; _cg_raw=${CODEGRAPH_DIR-}; while :; do case "$_cg_raw" in [[:space:]]*) _cg_raw=${_cg_raw#?} ;; *[[:space:]]) _cg_raw=${_cg_raw%?} ;; *) break ;; esac; done; case "$_cg_raw" in ''|.|..) ;; *..*) ;; *) if printf '%s' "$_cg_raw" | grep -q "$(printf '[\042\047/\134]')"; then :; else _cg_dir=$_cg_raw; fi ;; esac; `
}

// remoteCodegraphHasDBFunc is true when this directory or a parent already
// has a database. CodeGraph queries walk up to that parent, so a missing
// local file is not a reason to init a second index.
func remoteCodegraphHasDBFunc() string {
	return `_cg_has_db() { _cg_at=$(pwd); while :; do if [ -s "$_cg_at/$_cg_dir/codegraph.db" ]; then return 0; fi; _cg_up=$(dirname "$_cg_at"); if [ "$_cg_up" = "$_cg_at" ]; then return 1; fi; _cg_at=$_cg_up; done; }; `
}

// remoteCodegraphProcessHelpers stops a status check that outlives its budget.
// /proc sees the node child and a finished zombie; ps -o is only the fallback
// where /proc does not exist. kill -0 on a zombie stays true in some shells,
// which would ignore a failed status and keep a broken database.
func remoteCodegraphProcessHelpers() string {
	return `_cg_kill_tree() { if [ -d /proc ]; then for _cg_ent in /proc/[0-9]*; do _cg_ppid=$(sed -n 's/^PPid:[[:space:]]*//p' "$_cg_ent/status" 2>&1) || _cg_ppid=; if [ "$_cg_ppid" = "$1" ]; then _cg_kill_tree "${_cg_ent#/proc/}"; fi; done; else _cg_ps=$(ps -o pid=,ppid= 2>&1) || _cg_ps=; _cg_kids=$(printf '%s\n' "$_cg_ps" | awk -v p="$1" '$1 ~ /^[0-9]+$/ && $2 == p { print $1 }'); for _cg_kid in $_cg_kids; do _cg_kill_tree "$_cg_kid"; done; fi; _cg_sig=$(kill "$1" 2>&1) || true; }; ` +
		`_cg_running() { if [ -r "/proc/$1/status" ]; then _cg_state=$(sed -n 's/^State:[[:space:]]*\(.\).*/\1/p' "/proc/$1/status" 2>&1) || return 1; case "$_cg_state" in Z|z|"") return 1 ;; esac; return 0; fi; _cg_ping=$(kill -0 "$1" 2>&1); }; ` +
		`_cg_db_ok() { _cg_status=$("$_cg_bin" status 2>&1) & _cg_pid=$!; _cg_n=0; while [ "$_cg_n" -lt 20 ]; do if ! _cg_running "$_cg_pid"; then break; fi; sleep 1; _cg_n=$((_cg_n + 1)); done; if _cg_running "$_cg_pid"; then _cg_kill_tree "$_cg_pid"; _cg_wait=$(wait "$_cg_pid" 2>&1) || true; _cg_unlock=$("$_cg_bin" unlock . 2>&1) || true; return 0; fi; wait "$_cg_pid"; }; `
}

// codegraphIndexUsable reports a database that no init is currently writing.
func codegraphIndexUsable(root string) bool {
	if !codegraphIndexReady(root) {
		return false
	}
	key := codegraphIndexFailureKey(root)
	codegraphIndexMu.Lock()
	building := key != "" && codegraphIndexBuilding[key]
	codegraphIndexMu.Unlock()
	return !building
}

func codegraphMarkIndexBuilding(root string, building bool) {
	key := codegraphIndexFailureKey(root)
	if key == "" {
		return
	}
	codegraphIndexMu.Lock()
	if building {
		codegraphIndexBuilding[key] = true
	} else {
		delete(codegraphIndexBuilding, key)
	}
	codegraphIndexMu.Unlock()
}

// codegraphLockProject serializes init for one project. A different project
// can init at the same time.
func codegraphLockProject(root string) func() {
	key := codegraphIndexFailureKey(root)
	if key == "" {
		return func() {}
	}
	return codegraphIndexLocks.lock(key)
}

func codegraphIndexReady(root string) bool {
	root = strings.TrimSpace(root)
	if root == "" {
		return false
	}
	// A cloned tree can contain .codegraph/.gitignore with no database.
	// CodeGraph itself treats the project as initialized only when codegraph.db exists.
	info, err := os.Stat(filepath.Join(root, codegraphDataDirName(), "codegraph.db"))
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// codegraphNearestIndexRoot is the directory CodeGraph will query. The project
// itself wins. While this process is writing that database, there is no usable
// index yet. Otherwise the nearest parent database is the one queries walk up to.
func codegraphNearestIndexRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	root = filepath.Clean(root)
	if codegraphIndexUsable(root) {
		return root
	}
	if !filepath.IsAbs(root) || codegraphIndexIsBuilding(root) {
		return ""
	}
	current := root
	for {
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		if codegraphIndexReady(parent) {
			return parent
		}
		current = parent
	}
}

func codegraphIndexIsBuilding(root string) bool {
	key := codegraphIndexFailureKey(root)
	if key == "" {
		return false
	}
	codegraphIndexMu.Lock()
	building := codegraphIndexBuilding[key]
	codegraphIndexMu.Unlock()
	return building
}

// ensureLocalCodegraphIndex builds .codegraph/ once per project when the
// command is already installed. A failed init is not repeated for that root.
func ensureLocalCodegraphIndex(root, bin string) bool {
	root = strings.TrimSpace(root)
	if root == "" || strings.TrimSpace(bin) == "" {
		return false
	}
	if codegraphIndexUsable(root) {
		return true
	}
	unlockProject := codegraphLockProject(root)
	defer unlockProject()
	if codegraphIndexUsable(root) {
		return true
	}
	if codegraphIndexAttemptFailed(root) {
		return false
	}
	// Publish the build before init creates the file. A non-empty database
	// appears while node is still writing it; other calls must not query or
	// delete that file until this build releases it.
	codegraphMarkIndexBuilding(root, true)
	defer codegraphMarkIndexBuilding(root, false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := runCodegraphCommand(ctx, bin, root, "init", ".")
	// A timeout can be reported after init has already committed the database.
	// Keep that index. Only a database status rejects is a fragment to delete.
	ready := codegraphIndexReady(root)
	statusOK := false
	if ready && err != nil {
		// A killed init leaves daemon.pid. status cannot accept a finished
		// database until that lock is gone, and a lock error must not delete it.
		codegraphUnlockPartialIndex(root, bin)
		statusOK = codegraphIndexAcceptsQueries(root, bin)
	}
	if codegraphInitResultUsable(err, ready, statusOK) {
		return true
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The process tree, including node started by codegraph.cmd, is already
		// stopped. Drop the fragment it was writing so the next call can init.
		codegraphRemovePartialIndex(root)
		log.Printf("[codegraph] init timed out for %s; partial index removed so the next call can retry: %s", root, compactCodingSubAgentLogText(out, 200))
		return false
	}
	codegraphRemovePartialIndex(root)
	codegraphRememberIndexFailure(root)
	log.Printf("[codegraph] init failed for %s: %v %s", root, err, compactCodingSubAgentLogText(out, 400))
	return false
}

// codegraphInitResultUsable reports whether the database left by init can be
// queried. A clean exit is enough. A cancelled exit still counts when status
// accepts the file, because the wait can lose the race with process exit.
func codegraphInitResultUsable(commandErr error, ready, statusOK bool) bool {
	if !ready {
		return false
	}
	return commandErr == nil || statusOK
}

// codegraphIndexAcceptsQueries asks codegraph status whether the database is
// readable. A non-empty fragment of a killed init still looks like a database
// file, and status is what rejects it.
func codegraphIndexAcceptsQueries(root, bin string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(bin) == "" || !codegraphIndexReady(root) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := runCodegraphCommand(ctx, bin, root, "status")
	return codegraphIndexStatusKeepsDatabase(err, ctx.Err())
}

// codegraphIndexStatusKeepsDatabase keeps the file when status accepts it.
// A status check that only runs out of time is not a rejection: a large
// database can outlive the short check, and deleting it would force another init.
func codegraphIndexStatusKeepsDatabase(statusErr, statusCtxErr error) bool {
	if statusErr == nil && statusCtxErr == nil {
		return true
	}
	return errors.Is(statusCtxErr, context.DeadlineExceeded)
}

// runCodegraphCommand runs one codegraph invocation and stops its process tree
// when ctx ends. codegraph.cmd starts node; killing only the batch host leaves
// that child holding the index lock.
// codegraphCommandOutputLimit bounds what one codegraph CLI invocation keeps
// in memory. Callers only use the first 24KB (capCodeNavigationOutput) or
// probe headings, so an oversized dump — a query spread over a generated file,
// a full symbol map — was previously held in full and then copied again by
// Buffer.String(). The sink keeps draining the pipe past the limit so the child
// never blocks on a full pipe.
const codegraphCommandOutputLimit = 2 << 20

// codegraphOutputSink retains at most max bytes of combined stdout/stderr.
// It is a pointer type shared by cmd.Stdout and cmd.Stderr: os/exec compares
// the two writers and serializes writes through one goroutine when equal.
type codegraphOutputSink struct {
	buf []byte
	max int
}

func (s *codegraphOutputSink) Write(p []byte) (int, error) {
	if remain := s.max - len(s.buf); remain > 0 {
		if len(p) > remain {
			s.buf = append(s.buf, p[:remain]...)
		} else {
			s.buf = append(s.buf, p...)
		}
	}
	return len(p), nil
}

func (s *codegraphOutputSink) String() string { return string(s.buf) }

func runCodegraphCommand(ctx context.Context, bin, root string, args ...string) (string, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = root
	hideCommandWindow(cmd)
	tool.PrepareCommandForTreeKill(cmd)
	output := &codegraphOutputSink{max: codegraphCommandOutputLimit}
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Start(); err != nil {
		return "", err
	}
	err := tool.WaitCommandWithContext(ctx, cmd)
	return output.String(), err
}

func codegraphUnlockPartialIndex(root, bin string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, _ = runCodegraphCommand(ctx, bin, root, "unlock", ".")
}

func codegraphRemovePartialIndex(root string) {
	base := filepath.Join(root, codegraphDataDirName())
	for _, name := range []string{"codegraph.db", "codegraph.db-wal", "codegraph.db-shm", "daemon.pid"} {
		_ = os.Remove(filepath.Join(base, name))
	}
}

func codegraphIndexFailureKey(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	return filepath.Clean(root)
}

func codegraphIndexAttemptFailed(root string) bool {
	key := codegraphIndexFailureKey(root)
	if key == "" {
		return false
	}
	codegraphIndexMu.Lock()
	defer codegraphIndexMu.Unlock()
	return codegraphIndexFailed[key]
}

func codegraphRememberIndexFailure(root string) {
	key := codegraphIndexFailureKey(root)
	if key == "" {
		return
	}
	codegraphIndexMu.Lock()
	if _, exists := codegraphIndexFailed[key]; !exists && len(codegraphIndexFailed) >= codegraphIndexFailedMaxEntries {
		for stale := range codegraphIndexFailed {
			delete(codegraphIndexFailed, stale)
			break
		}
	}
	codegraphIndexFailed[key] = true
	codegraphIndexMu.Unlock()
}

func capCodeNavigationOutput(output string) (string, bool) {
	return capCodeNavigationOutputTo(output, 24000)
}

func capCodeNavigationOutputTo(output string, maxBytes int) (string, bool) {
	if maxBytes < 1 || len(output) <= maxBytes {
		return output, false
	}
	cut := maxBytes
	for cut > 0 && cut < len(output) && !utf8.RuneStart(output[cut]) {
		cut--
	}
	if cut <= 0 {
		cut = maxBytes
	}
	return output[:cut], true
}

// codegraphCapWithDecls keeps the referenced-declaration section when the
// function body is long enough to fill the output cap. Cutting that section
// is what sent the model back to read the top of the file.
func codegraphCapWithDecls(root, file, output string) (string, bool) {
	if codegraphTargetIsFile(file) {
		output = codegraphAttachFileSurvey(root, file, output)
	}
	attached := codegraphAttachReferencedDecls(root, output)
	body, suffix := codegraphPreservedTail(attached)
	if suffix == "" {
		return capCodeNavigationOutput(attached)
	}
	const maxBytes = 24000
	if len(suffix) >= maxBytes {
		return capCodeNavigationOutput(attached)
	}
	capped, truncated := capCodeNavigationOutputTo(body, maxBytes-len(suffix))
	return capped + suffix, truncated
}

func codegraphPreservedTail(output string) (string, string) {
	cut := -1
	for _, marker := range []string{codegraphDeclSection, "\n\nFile structure for "} {
		if i := strings.Index(output, marker); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if cut < 0 {
		return output, ""
	}
	return output[:cut], output[cut:]
}

// codegraphAttachFileSurvey adds the includes and file-scope declarations of
// a file lookup. symbolsOnly is only a name list, so the model otherwise
// read_file's the whole file to find sections and globals.
func codegraphAttachFileSurvey(root, file, output string) string {
	if root == "" || strings.Contains(output, "File structure for ") {
		return output
	}
	file = strings.TrimSpace(strings.ReplaceAll(file, `\`, "/"))
	if !codegraphTargetIsFile(file) || navigationQueryEscapesRoot(file) {
		return output
	}
	abs := filepath.Join(root, filepath.FromSlash(file))
	if !navigationWithinRoot(root, abs) {
		return output
	}
	data, err := os.ReadFile(abs)
	if err != nil || len(data) > 2<<20 {
		return output
	}
	src := string(data)
	var b strings.Builder
	b.WriteString("\n\nFile structure for ")
	b.WriteString(file)
	b.WriteString(".\n")
	lua := codegraphLuaFile(file)
	for _, inc := range codegraphIncludeLines(src, lua) {
		if b.Len() > 1500 {
			break
		}
		b.WriteString(inc)
		b.WriteByte('\n')
	}
	defined := map[string]bool{}
	var own []string
	for _, block := range codegraphFileScopeDecls(src, nil, lua) {
		key := strings.TrimSpace(block)
		if key == "" || strings.Contains(output, key) {
			continue
		}
		own = append(own, block)
		for _, name := range codegraphSurveyNames(block) {
			defined[name] = true
		}
		if len(own) >= 40 {
			break
		}
	}
	type surveyExtra struct {
		label string
		block string
	}
	var extras []surveyExtra
	seenHeader := map[string]bool{}
	for _, inc := range codegraphQuotedIncludes(src, lua) {
		header := codegraphResolveInclude(root, abs, inc)
		if header == "" || seenHeader[header] {
			continue
		}
		seenHeader[header] = true
		hdata, err := os.ReadFile(header)
		if err != nil || len(hdata) > 2<<20 {
			continue
		}
		label, err := filepath.Rel(root, header)
		if err != nil || !navigationWithinRoot(root, header) {
			continue
		}
		label = filepath.ToSlash(label)
		for _, block := range codegraphFileScopeDecls(string(hdata), nil, codegraphLuaFile(label)) {
			names := codegraphSurveyNames(block)
			fresh := false
			for _, name := range names {
				if !defined[name] {
					fresh = true
					break
				}
			}
			if !fresh {
				continue
			}
			key := strings.TrimSpace(block)
			if key == "" || strings.Contains(output, key) {
				continue
			}
			extras = append(extras, surveyExtra{label: label, block: block})
			for _, name := range names {
				defined[name] = true
			}
			if len(extras) >= 20 {
				break
			}
		}
	}
	added := 0
	writeBlock := func(block string) bool {
		if added >= 60 || b.Len() > 5000 {
			b.WriteString("More file-scope declarations remain. Call code_navigation with operation node and a name.\n")
			return false
		}
		b.WriteString(block)
		b.WriteByte('\n')
		added++
		return true
	}
	for _, block := range own {
		if !writeBlock(block) {
			break
		}
	}
	lastLabel := ""
	for _, extra := range extras {
		if extra.label != lastLabel {
			if b.Len() > 5000 {
				break
			}
			b.WriteString("In " + extra.label + ":\n")
			lastLabel = extra.label
		}
		if !writeBlock(extra.block) {
			break
		}
	}
	if added == 0 && !strings.Contains(b.String(), "#include") {
		return output
	}
	return strings.TrimSpace(output) + b.String()
}

func codegraphSurveyNames(block string) []string {
	line := block
	if i := strings.IndexByte(block, '\n'); i >= 0 {
		line = block[:i]
	}
	return codegraphDefinedNames(line)
}

func codegraphIncludeLines(src string, lua bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, code := range codegraphMaskSurvey(strings.Split(src, "\n"), lua) {
		trim := strings.TrimSpace(code)
		if strings.HasPrefix(trim, "#") {
			trim = "#" + strings.TrimSpace(trim[1:])
		}
		if !strings.HasPrefix(trim, "#include ") || seen[trim] {
			continue
		}
		seen[trim] = true
		out = append(out, trim)
		if len(out) >= 40 {
			break
		}
	}
	return out
}

func maxLocalizationInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func localizationFocusedTestSuggestions(rootCauseFile, symbol string) []string {
	file := filepath.ToSlash(strings.TrimSpace(rootCauseFile))
	if file == "" {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(file))
	dir := filepath.ToSlash(filepath.Dir(file))
	base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	var out []string
	switch ext {
	case ".go":
		if symbol != "" {
			out = append(out, "go test ./"+dir+" -run "+regexp.QuoteMeta(symbol))
		}
		out = append(out, "go test ./"+dir)
	case ".py":
		out = append(out, "pytest "+dir+" -k "+strconv.Quote(symbol))
	case ".ts", ".tsx", ".js", ".jsx":
		out = append(out, "npm test -- "+base)
	case ".rs":
		out = append(out, "cargo test "+symbol)
	}
	return uniqueSortedSubAgentStrings(out)
}

func persistLocalizationExperience(app *App, store *knowledge.CodingKnowledgeStore, projectPath, taskTitle string, e *CodingSubAgentLocalizationEvidence, commands []CodingSubAgentCommandResult, runtimeTaskID string) {
	if store == nil || e == nil || validateLocalizationEvidence(e, "") != nil {
		return
	}
	runtimeTaskID = strings.TrimSpace(runtimeTaskID)
	if strings.HasPrefix(runtimeTaskID, "horizon:") || strings.HasPrefix(runtimeTaskID, "horizon-") {
		return
	}
	if len(e.FocusedTests) == 0 {
		e.FocusedTests = localizationFocusedTestSuggestions(e.RootCauseFile, e.RootCauseSymbol)
	}
	failed := make([]string, 0)
	for _, c := range commands {
		if !c.Succeeded {
			failed = append(failed, truncateRunesForSubAgent(c.Command+": "+c.Summary, 300))
		}
	}
	content, _ := json.Marshal(e)
	exp := knowledge.CodingExperience{
		Title:            "Bug localization: " + truncateRunesForSubAgent(taskTitle, 120),
		Category:         knowledge.CodingCategoryPitfall,
		Scope:            knowledge.CodingScopeProject,
		ProjectPath:      projectPath,
		TriggerCondition: strings.Join(append(append([]string{}, e.Signal.ErrorStrings...), e.Signal.StackFrames...), " "),
		Content:          string(content),
		FailedAttempts:   append(failed, e.RejectedHypotheses...),
		Labels:           []string{"bug-localization", "root-cause", filepath.ToSlash(e.RootCauseFile)},
		SourceTaskTitle:  taskTitle,
		CreatedBy:        "runtime",
		// Agent-produced localization is reusable guidance, not a reviewed rule.
		// Keep it staged even when the execution evidence was strong.
		Status:     knowledge.CodingStatusCandidate,
		Confidence: 0.8 + e.Confidence*0.4,
	}
	if app == nil {
		// Keep legacy/direct callers from silently writing a model-generated
		// active rule when they do not execute under the durable Runtime.
		log.Printf("[coding-localization] skip automatic experience without runtime application binding")
		return
	}
	provenance, err := codingExperienceRuntimeProvenance(app, runtimeTaskID)
	if err != nil {
		log.Printf("[coding-localization] skip automatic experience without runtime provenance: %v", err)
		return
	}
	exp.SourceRuntimeTaskID = provenance.TaskID
	exp.SourceRuntimeAttemptID = provenance.AttemptID
	exp.EvidenceDigest = provenance.EvidenceDigest
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = store.SaveRuntimeExperience(ctx, exp)
}
