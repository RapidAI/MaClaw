package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// semanticCapabilityExtension reports that a managed-plan failure is a missing
// built-in, not a safety refusal. The turn stays closed: the model may search
// and install a skill, or craft a one-off program, and nothing else is
// published. Policy denials, stale documents, ambiguous native documents, the
// workflow entry, and catalog-not-ready failures stay rejected.
func semanticCapabilityExtension(err error, userText string, attachments []MessageAttachment) (reason string, paths []string, ok bool) {
	if err == nil || errors.Is(err, errSemanticSessionCeilingSpent) || errors.Is(err, errSemanticAwaitingConfirmation) {
		return "", nil, false
	}
	if semanticCapabilityExtensionSafety(err) {
		return "", nil, false
	}
	if tool.IsTrustedInputMissingOrAmbiguous(err) {
		paths = semanticUnsupportedSelectedPaths(userText, attachments)
		if len(paths) == 0 {
			return "", nil, false
		}
		return "内置阅读器不支持这些文件", paths, true
	}
	var unmapped semanticUnmappedCapabilityError
	if errors.As(err, &unmapped) {
		return "内置工具没有「" + string(unmapped.Label) + "」这项能力", nil, true
	}
	if strings.Contains(err.Error(), "no governed capability needs") {
		reason = "内置工具没有覆盖这项请求"
		if strings.Contains(err.Error(), intent.CatalogGapReasonMark) {
			reason += "。不要用幻灯片、Word 或 PDF 顶替。用户要的是文字就直接回答；用户要的是内置工具做不出的文件时，再搜索 Skill，最后才编写程序，产物必须是用户要的那种文件"
		}
		return reason, nil, true
	}
	var unmet semanticUnmetNeedsError
	if errors.As(err, &unmet) {
		if semanticUnmetOnlyBudget(unmet.Unmet) {
			return "", nil, false
		}
		return "内置工具没有覆盖这项请求", nil, true
	}
	return "", nil, false
}

// semanticCapabilityExtensionSafety is the refusal set that must not grow a
// skill or a crafted program. A missing built-in is not in this set.
func semanticCapabilityExtensionSafety(err error) bool {
	if semanticTrustedDocumentContextError(err) || semanticProducedDocumentError(err) {
		return true
	}
	if errors.Is(err, errSemanticGenerateDeliveryConflict) {
		return true
	}
	if semanticUnmetHasReason(err, "policy_denied") || semanticUnmetHasReason(err, "artifact_dependency_missing") {
		return true
	}
	var unmapped semanticUnmappedCapabilityError
	if errors.As(err, &unmapped) && unmapped.Label == intent.LabelWorkflowTask {
		return true
	}
	var pinned semanticPinnedProviderUnavailableError
	if errors.As(err, &pinned) {
		return true
	}
	if semanticUnmetHasReason(err, tool.UnmetReasonPinnedProviderUnavailable) {
		return true
	}
	var unmet semanticUnmetNeedsError
	if errors.As(err, &unmet) && semanticUnmetOnlyReasons(unmet.Unmet,
		tool.CatalogCoverageReasonNotReady,
		tool.CatalogCoverageReasonIncomplete,
		tool.CatalogCoverageReasonStale) {
		return true
	}
	return false
}

// semanticUnsupportedSelectedPaths is the current selection when every file
// is outside the native document reader. A native document in the same
// selection stays on the document plan. An image is not an unsupported book.
func semanticUnsupportedSelectedPaths(userText string, attachments []MessageAttachment) []string {
	paths := agent.SelectedLocalFilePathsFromPrompt(userText)
	if len(paths) > 0 {
		unsupported := make([]string, 0, len(paths))
		for _, path := range paths {
			if agent.IsDocumentFilePath(path) || agent.IsImageFilePath(path) {
				continue
			}
			unsupported = append(unsupported, path)
		}
		if len(unsupported) == 0 || len(unsupported) != len(paths) {
			return nil
		}
		return unsupported
	}
	var names []string
	sawNative := false
	for _, attachment := range attachments {
		name := strings.TrimSpace(attachment.FileName)
		if attachment.Type == "image" || agent.IsImageFilePath(name) {
			continue
		}
		if name == "" {
			continue
		}
		if _, _, ok := agent.DocumentAttachmentFormat(name, attachment.MimeType); ok || agent.IsDocumentFilePath(name) {
			sawNative = true
			continue
		}
		names = append(names, name)
	}
	if sawNative || len(names) == 0 {
		return nil
	}
	return names
}

func semanticSurfaceIsModelDiscovery(surface *semanticCallSurface) bool {
	return surface != nil && surface.replan != nil && intent.ClassificationIsModelDiscovery(surface.replan.Classification)
}

// modelDiscoveryHidesGrant is the clock stand-in kept on the plan so a
// discovery turn can be published. It is not a function the model can call,
// and tools_search must not describe it as the settled surface.
func modelDiscoveryHidesGrant(name string) bool {
	return strings.TrimSpace(name) == "current_datetime"
}

func modelDiscoveryExtensionName(name string) bool {
	switch strings.TrimSpace(name) {
	case "search_and_install_skill", "craft_tool":
		return true
	default:
		return false
	}
}

// discoveryUnmatchedExtensionMessage is the host rejection while a discovery
// catalog miss has not yet run search_and_install_skill (and craft_tool, when
// that search installs nothing). selection_not_authorized is the wrong text:
// it tells the model to answer from evidence it does not have, which is how
// the picture turn dispatched a download.
const discoveryUnmatchedExtensionMessage = "所查的名字不在目录里。先调用 search_and_install_skill，query 用用户的原话；没有可用 Skill 时再调用 craft_tool。不要派后台任务，也不要用 web_search、download_file、generate_pdf、office 或 browser 顶替。"

// discoveryUnmatchedSubstituteMessage is the same turn after the extension
// path has actually run. Local tools can carry out the program it produced.
// Search, download, and a document renderer are still a different capability.
const discoveryUnmatchedSubstituteMessage = "这次目录没有对得上的能力，搜索和下载不能当作结果。用已经执行的 search_and_install_skill 或 craft_tool 的结果完成。需要在本机落盘时请愿 bash、write_file 或 read_file。不要派后台任务，也不要调用 web_search、download_file、generate_pdf、office 或 browser。"

// discoveryDispatchBeforeProbeMessage refuses dispatch while this assistant
// message still has a tools_search that has not run. The worker is not
// started, and the handoff fence stays open so that search can still record
// a catalog miss.
const discoveryDispatchBeforeProbeMessage = "这一条回复里的 tools_search 还没执行，后台任务没有开始。先看目录结果。对得上再派后台任务；对不上就调用 search_and_install_skill，没有可用 Skill 时再调用 craft_tool。"

// discoverySubstituteTool is a capability that can imitate a catalog miss by
// fetching or rendering something else. bash and write_file are not in this
// set: they are how a crafted program lands a file.
func discoverySubstituteTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "web_search", "web_fetch", "download_file", "generate_pdf", "office", "browser", chatTaskToolDispatch:
		return true
	default:
		return false
	}
}

// publicURLFetchByWebFetchReason is the admission result when a shell command
// is itself an HTTP client of a public URL. The matching capability is
// information.fetch.web. The sentence names web_fetch's url argument. It does
// not say to repeat the rejected call: that call's arguments belong to bash.
const publicURLFetchByWebFetchReason = "公开地址由 web_fetch 读取。调用 web_fetch，参数 url 为该公开地址。不要用 bash、craft_tool、browser 或 download_file 请求这个地址，也不要沿用它们的参数。"

// discoveryURLReadSubstitute is a tool that can read a public page by running
// its own HTTP client. information.fetch.web is web_fetch. web_search stays
// petitionable: a search is not that page read. ssh stays petitionable: a
// URL in the utterance is not a remote-shell request. write_file does not
// read the page.
func discoveryURLReadSubstitute(name string) bool {
	name = strings.TrimSpace(name)
	switch name {
	case "bash", "craft_tool", "browser", "download_file":
		return true
	}
	switch tool.CapabilityID(name) {
	case tool.CapabilityShellExecuteLocal, tool.CapabilityArtifactAcquireRemote, tool.CapabilityBrowserControlWeb:
		return true
	default:
		return false
	}
}

// suppliedPublicFetchText is the user's own wording. The file-picker block
// is host text glued on after that wording. A URL that appears only there
// is an attachment path, not a page the user asked to read.
func suppliedPublicFetchText(text string) string {
	return continuationWording(text)
}

// discoverySuppliedURLFetchPending reports that this discovery turn's user
// wording names a public http(s) address and web_fetch is not on the surface
// yet. Until that grant exists, a page-reader substitute is not authorized.
// A private or loopback address stays on the shell: web_fetch will not fetch
// it. A picture request keeps its own miss path.
func (c *sharedAgentLoopCallbacks) discoverySuppliedURLFetchPending() bool {
	if c == nil || !semanticSurfaceIsModelDiscovery(c.semanticSurface) || c.semanticGrantNamed("web_fetch") {
		return false
	}
	text := suppliedPublicFetchText(c.userText)
	return !discoveryPictureCreationUtterance(text) && len(publicHTTPURLs(text)) > 0
}

// shellPublicURLFetchRejectReason refuses a shell command that is itself an
// HTTP client of a public URL. The shell grant may exist for local work
// (git clone, a compiler); that grant is not information.fetch.web.
// Loopback stays on the shell. A command with no public URL stays on the shell.
func shellPublicURLFetchRejectReason(name, argsJSON string) string {
	switch strings.TrimSpace(name) {
	case "bash", semanticTrustedShellAdapter:
	default:
		return ""
	}
	if !shellCommandFetchesPublicURL(bashCommandArg(argsJSON)) {
		return ""
	}
	return publicURLFetchByWebFetchReason
}

func craftToolTaskArg(argsJSON string) string {
	var args map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &args) != nil || args == nil {
		return ""
	}
	task, _ := args["task"].(string)
	return task
}

// craftToolTaskHasFetchSignal reports whether a craft_tool task description
// expresses HTTP/network fetching intent (as opposed to offline uses of a URL
// such as generating a QR code or embedding a hyperlink in a local document).
func craftToolTaskHasFetchSignal(task string) bool {
	lower := strings.ToLower(task)
	for _, signal := range []string{
		"requests", "urllib", "httpx", "aiohttp", "http.client", "fetch",
		"curl", "wget", "scrape", "crawl", "http get", "get request", ".get(", "download",
		"请求", "抓取", "爬取", "拉取", "获取", "下载", "访问", "调用接口", "天气接口", "公开接口",
	} {
		if strings.Contains(lower, signal) {
			return true
		}
	}
	return false
}

// craftToolPublicURLFetchRejectReason refuses a discovery-turn craft_tool call
// whose task fetches a public HTTP(S) URL before web_fetch has been granted.
// Once web_fetch is already granted (for instance when web_fetch failed on an
// anti-bot page or a custom API), craft_tool stays open as the fallback.
// Private/loopback URLs and offline URL uses (QR codes, HTML links) stay on craft_tool.
func craftToolPublicURLFetchRejectReason(name, argsJSON string, webFetchGranted bool, loader string) string {
	if strings.TrimSpace(name) != "craft_tool" || webFetchGranted {
		return ""
	}
	task := craftToolTaskArg(argsJSON)
	urls := publicHTTPURLs(task)
	if len(urls) == 0 || !craftToolTaskHasFetchSignal(task) {
		return ""
	}
	call := webFetchURLCallMessage(urls)
	switch strings.TrimSpace(loader) {
	case legacyDiscoverToolName:
		return "公开地址由内置工具 web_fetch 读取，不要先用 craft_tool 写脚本抓取。请先调用 discover_tool，need 写 web_fetch；加载后" + call
	case "":
		return "公开地址由内置工具 web_fetch 读取，不要先用 craft_tool 写脚本抓取。" + call
	default:
		return "公开地址由内置工具 web_fetch 读取，不要先用 craft_tool 写脚本抓取。请先调用 tools_search，needs 里写 web_fetch（如还需搜索或生成文档可一并写 web_search、generate_pdf）；加载后" + call
	}
}

// shellWorkspaceFileEditRejectReason refuses a shell command that writes a
// workspace file. On Windows that command is cmd.exe, so a python -c quote
// or a redirection never becomes a reliable edit. write_file is the editor:
// path plus content, or path plus old_string and new_string. git, a compiler,
// and a local command stay on the shell.
func shellWorkspaceFileEditRejectReason(name, argsJSON string, writeGranted bool) string {
	return shellWorkspaceFileEditRejectReasonWithLoader(name, argsJSON, writeGranted, semanticToolsSearchName)
}

// shellWorkspaceFileEditRejectReasonWithLoader names the discovery call that
// is actually on the caller's surface. A legacy parent-carry turn has
// discover_tool, not tools_search; pointing it at an absent tools_search made
// the model try to run that name through bash instead of acquiring write_file
// (or calling a write_file that was already listed).
func shellWorkspaceFileEditRejectReasonWithLoader(name, argsJSON string, writeGranted bool, loader string) string {
	switch strings.TrimSpace(name) {
	case "bash", semanticTrustedShellAdapter:
	default:
		return ""
	}
	if !shellAuthorsWorkspaceFile(bashCommandArg(argsJSON)) {
		return ""
	}
	if writeGranted {
		return "这一步是修改工作区文件，调用 write_file。替换已有文件中的一段时参数是 path、old_string 和 new_string。新建或覆盖整文件时参数是 path 和 content。不要用 bash 写文件，也不要沿用这条命令的参数。"
	}
	if strings.TrimSpace(loader) == "" {
		return "这一步是修改工作区文件，bash 不能写文件。当前工具列表里没有 write_file，也没有可用的工具发现入口；不要用 bash 写文件，也不要把这一步说成已经完成。"
	}
	if strings.TrimSpace(loader) == legacyDiscoverToolName {
		return "这一步是修改工作区文件，bash 不能写文件。调用 discover_tool，need 写 write_file。加载后，替换一段传 path、old_string 和 new_string，新建或覆盖整文件传 path 和 content。不要沿用这条 bash 命令。"
	}
	return "这一步是修改工作区文件，bash 不能写文件。调用 tools_search，needs 写 write_file。装载后，替换一段传 path、old_string 和 new_string，新建或覆盖整文件传 path 和 content。不要沿用这条 bash 命令。"
}

func bashCommandArg(argsJSON string) string {
	var args map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &args) != nil || args == nil {
		return ""
	}
	command, _ := args["command"].(string)
	return command
}

// shellCommandFetchesPublicURL reports that the command invokes an HTTP
// client against a non-loopback http(s) URL. The program identity is the
// command token (curl, wget, an Invoke-WebRequest cmdlet, python urllib or
// requests). git and other local programs keep the URL.
func shellCommandFetchesPublicURL(command string) bool {
	if strings.TrimSpace(command) == "" || !commandHasPublicHTTPURL(command) {
		return false
	}
	lower := strings.ToLower(command)
	// Cmdlet names survive a quoted -Command string that the segment
	// splitter keeps as one field. They are not words that appear in
	// ordinary local commands.
	if strings.Contains(lower, "invoke-webrequest") || strings.Contains(lower, "invoke-restmethod") {
		return true
	}
	for _, segment := range shellCommandSegments(command) {
		if segmentInvokesHTTPClient(segment) {
			return true
		}
	}
	return false
}

func segmentInvokesHTTPClient(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	switch httpClientCommandBase(segment[0]) {
	case "curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod":
		return true
	case "python", "python3", "py":
		body := strings.ToLower(strings.Join(segment, " "))
		return strings.Contains(body, "urllib") || strings.Contains(body, "requests")
	}
	for _, token := range segment[1:] {
		switch httpClientCommandBase(token) {
		case "curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod":
			return true
		}
	}
	return false
}

func httpClientCommandBase(token string) string {
	token = strings.TrimSpace(token)
	if token == "" || strings.Contains(token, "://") {
		return ""
	}
	return strings.ToLower(commandNameBase(token))
}

func commandHasPublicHTTPURL(command string) bool {
	return len(publicHTTPURLs(command)) > 0
}

// publicHTTPHost is the same boundary web_fetch uses for a public resource.
// Loopback, RFC1918, link-local, CGNAT, and names such as .local stay on the
// shell: web_fetch will not fetch them, so pointing a LAN curl at it fails.
func publicHTTPHost(host string) bool {
	return !websearch.IsBlockedPublicHost(host)
}

// publicHTTPURLs returns the public http(s) addresses in text, in order,
// with the spelling the user wrote. A substituted web_fetch call has no
// prior arguments of its own, so the grant names these as the url values.
// The named spelling is the address itself: a quote, backtick, star, or
// bracket wrapped around it is not part of the resource, and a parenthesis
// the address opened stays. Cutting at the first ")" or keeping the wrapper
// makes web_fetch request a different resource.
func publicHTTPURLs(text string) []string {
	if text == "" {
		return nil
	}
	lower := strings.ToLower(text)
	var out []string
	seen := map[string]bool{}
	from := 0
	for from < len(lower) {
		rel := strings.Index(lower[from:], "://")
		if rel < 0 {
			break
		}
		i := from + rel
		next := i + len("://")
		// The scheme is the http(s) suffix of the letter run. A word glued
		// to the front (seehttps://) is still that URL. Walking the whole
		// run and requiring an exact scheme drops it.
		start, schemeOK := httpURLSchemeStart(lower, i)
		if !schemeOK {
			from = next
			continue
		}
		raw := httpURLCut(text[start:])
		if raw == "" {
			from = next
			continue
		}
		if u, err := url.Parse(strings.ToLower(raw)); err == nil && u.Host != "" && publicHTTPHost(u.Hostname()) && !seen[raw] {
			seen[raw] = true
			out = append(out, raw)
		}
		from = next
	}
	return out
}

// httpURLCut returns the address that begins at s. Whitespace, quotes, and
// other prose stop it. "(" and "[" stay only while the address opened them,
// so a wrapping ")" is not part of the url and a path such as
// "Foo_(bar)" is. Trailing sentence marks are not part of the address.
func httpURLCut(s string) string {
	paren, bracket := 0, 0
	end := len(s)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			end = i
			break
		}
		stop := false
		switch r {
		case ' ', '\t', '\r', '\n', '\'', '"', '`', '<', '>', '|', '{', '}':
			stop = true
		case '(':
			paren++
		case ')':
			if paren == 0 {
				stop = true
			} else {
				paren--
			}
		case '[':
			bracket++
		case ']':
			if bracket == 0 {
				stop = true
			} else {
				bracket--
			}
		default:
			if r < utf8.RuneSelf {
				if !httpURLByte(byte(r)) {
					stop = true
				}
			} else if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
				stop = true
			}
		}
		if stop {
			end = i
			break
		}
		i += size
	}
	return strings.TrimRight(s[:end], ".,;:!*?")
}

// httpURLByte reports that an ASCII byte can occur inside an http URL.
// Quotes and whitespace are wrappers and are decided before this check.
func httpURLByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	switch c {
	case '-', '.', '_', '~', ':', '/', '?', '#', '@', '!', '$', '&', '*', '+', ',', ';', '=', '%':
		return true
	default:
		return false
	}
}

// httpURLSchemeStart reports where an http(s) URL begins when "://" sits at
// sep. A longer letter run may be glued to the scheme; only the scheme
// suffix is the URL.
func httpURLSchemeStart(lower string, sep int) (int, bool) {
	i := sep
	for i > 0 {
		c := lower[i-1]
		if c < 'a' || c > 'z' {
			break
		}
		i--
	}
	word := lower[i:sep]
	switch {
	case strings.HasSuffix(word, "https"):
		return sep - len("https"), true
	case strings.HasSuffix(word, "http"):
		return sep - len("http"), true
	default:
		return 0, false
	}
}

// webFetchURLCallMessage names the web_fetch calls for these addresses.
// The required field is url. The rejected tool's arguments are not reused.
func webFetchURLCallMessage(urls []string) string {
	const tail = "不要沿用其它工具的参数。"
	if len(urls) == 0 {
		return "调用 web_fetch，参数 url 为用户给出的公开地址。" + tail
	}
	const maxNamed = 4
	more := false
	if len(urls) > maxNamed {
		urls = urls[:maxNamed]
		more = true
	}
	quoted := make([]string, len(urls))
	for i, raw := range urls {
		quoted[i] = "「" + raw + "」"
	}
	joined := strings.Join(quoted, "、")
	if more {
		return "调用 web_fetch，参数 url 先取" + joined + "。" + tail
	}
	if len(quoted) == 1 {
		return "调用 web_fetch，参数 url 为" + joined + "。" + tail
	}
	return "调用 web_fetch。每个地址各调用一次，参数 url 依次为" + joined + "。" + tail
}

// webFetchSuppliedURLCallMessage is the grant the model must follow when the
// host loaded web_fetch in place of another tool. The addresses are the
// public ones in the user's own wording. A later shell rejection names the
// address in that command instead: the model may be reading a page it found,
// and sending it back to the original address drops that page.
func webFetchSuppliedURLCallMessage(userText string) string {
	return webFetchURLCallMessage(publicHTTPURLs(suppliedPublicFetchText(userText)))
}

// shellAuthorsWorkspaceFile reports that the command writes file bytes.
// A redirection, Set-Content, or python -c that opens a file for writing is
// the editor. Running a script, git, and a compiler are not.
func shellAuthorsWorkspaceFile(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	lower := strings.ToLower(command)
	if strings.Contains(lower, "set-content") || strings.Contains(lower, "add-content") || strings.Contains(lower, "out-file") || strings.Contains(lower, "tee-object") {
		return true
	}
	if shellRedirectsToFile(command) {
		return true
	}
	for _, segment := range shellCommandSegments(command) {
		if segmentAuthorsWorkspaceFile(segment) {
			return true
		}
	}
	return false
}

func segmentAuthorsWorkspaceFile(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	base := strings.ToLower(commandNameBase(segment[0]))
	body := strings.ToLower(strings.Join(segment, " "))
	switch base {
	case "python", "python3", "py":
		if segmentHasDashFlag(segment, "-c") && pythonDashCWritesFile(body) {
			return true
		}
	case "node":
		if (segmentHasDashFlag(segment, "-e") || segmentHasDashFlag(segment, "--eval")) && (strings.Contains(body, "writefile") || strings.Contains(body, "appendfile")) {
			return true
		}
	case "sed":
		for _, token := range segment[1:] {
			if sedEditsInPlace(token) {
				return true
			}
		}
	case "perl":
		for _, token := range segment[1:] {
			if perlEditsInPlace(token) {
				return true
			}
		}
	}
	return false
}

// sedEditsInPlace is GNU/BSD sed's in-place flag. The check is
// case-sensitive: -i and -i.bak rewrite the file, --in-place does too,
// and -I, -n, and -e do not.
func sedEditsInPlace(token string) bool {
	if token == "--in-place" || strings.HasPrefix(token, "--in-place=") {
		return true
	}
	return strings.HasPrefix(token, "-i")
}

// perlEditsInPlace is perl's in-place flag. -i, -i.bak, -pi, and -pi.bak
// rewrite the file. -I and -Ilib add a directory to @INC. Folding -I to
// lower case made that include flag equal -i.
func perlEditsInPlace(token string) bool {
	if strings.HasPrefix(token, "-pi") {
		return true
	}
	return strings.HasPrefix(token, "-i")
}

// discoveryFileEditAlias is an unpublished spelling of fs.write.local.
// The rendered name is write_file. edit_file stays an inventory row so a
// query can explain it, and it is not a second model name.
func discoveryFileEditAlias(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "edit_file", "edit_lines":
		return true
	default:
		return false
	}
}

// discoveryFileEditAliasNote tells the model the alias it named is write_file
// and which arguments that call takes. It does not say to repeat the alias.
func discoveryFileEditAliasNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "needs 里的 " + strings.Join(names, "、") + " 就是 write_file。替换一段传 path、old_string 和 new_string。新建或覆盖整文件传 path 和 content。不要沿用别的参数名。\n"
}

// discoveryFileEditAliasCallMessage is the action the model follows.
// The needs note stays in the header to explain the fold. The grant
// replacement and the page tail use this sentence, so it has to be the
// call. A tail that starts with "needs 里的" is another tools_search.
func discoveryFileEditAliasCallMessage(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "调用 write_file。" + strings.Join(names, "、") + " 就是 write_file。替换一段传 path、old_string 和 new_string。新建或覆盖整文件传 path 和 content。不要沿用别的参数名。"
}

// discoveryWriteFileCallMessage is the first tools_search load of the
// rendered name. PetitionGrantedMessage says to repeat the call with the
// same arguments. This search is the load, so there is no write_file call
// to repeat. A later PetitionToolCall of write_file still says that.
func discoveryWriteFileCallMessage() string {
	return "调用 write_file。替换一段传 path、old_string 和 new_string。新建或覆盖整文件传 path 和 content。不要沿用别的参数名。"
}

// discoveryFileEditAliasDenyReason is what a direct edit_file call sees.
// authorizeLoopTool asks IsToolAllowed first. This name is not a grant, so
// the generic policy sentence is the one the model quotes, and it never
// names write_file. The call then goes back to bash.
func discoveryFileEditAliasDenyReason(name string, writeGranted bool) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "edit_file"
	}
	if writeGranted {
		return discoveryFileEditAliasCallMessage([]string{name})
	}
	return "这个名字就是 write_file。调用 tools_search，needs 写 write_file。装载后，替换一段传 path、old_string 和 new_string，新建或覆盖整文件传 path 和 content。不要沿用这个名字。"
}

// legacyFileEditAliasDenyReason is discoveryFileEditAliasDenyReason on a
// legacy request surface. The discovery alias assumes tools_search exists;
// a legacy surface has discover_tool (or neither entry), so naming an unlisted
// tools_search here would repeat the same dead end as the bash write refusal.
func legacyFileEditAliasDenyReason(name string, writeGranted bool, loader string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "edit_file"
	}
	if writeGranted {
		return discoveryFileEditAliasCallMessage([]string{name})
	}
	if strings.TrimSpace(loader) == "" {
		return "这个名字就是 write_file。当前工具列表里没有 write_file，也没有可用的工具发现入口；不要用 bash 写文件，也不要把这一步说成已经完成。"
	}
	if strings.TrimSpace(loader) == legacyDiscoverToolName {
		return "这个名字就是 write_file。调用 discover_tool，need 写 write_file。加载后，替换一段传 path、old_string 和 new_string，新建或覆盖整文件传 path 和 content。不要沿用这个名字。"
	}
	return "这个名字就是 write_file。调用 tools_search，needs 写 write_file。装载后，替换一段传 path、old_string 和 new_string，新建或覆盖整文件传 path 和 content。不要沿用这个名字。"
}

// discoveryFileEditAliasStatus is the directory mark for an unpublished
// edit name. "本轮不可用" told the model the editor had not been injected.
// The rendered tool is write_file. The mark must not be the on-surface
// sentence, or the page tail would tell the model to call edit_file.
func discoveryFileEditAliasStatus(writeGranted bool) string {
	if writeGranted {
		return "[此名即 write_file。调用 write_file]"
	}
	return "[此名即 write_file。needs 写 write_file]"
}

func segmentHasDashFlag(segment []string, flag string) bool {
	flag = strings.ToLower(flag)
	for _, token := range segment[1:] {
		if strings.ToLower(token) == flag {
			return true
		}
	}
	return false
}

func pythonDashCWritesFile(body string) bool {
	if strings.Contains(body, ".write(") || strings.Contains(body, ".writelines(") || strings.Contains(body, "write_text(") || strings.Contains(body, "write_bytes(") {
		return true
	}
	if !strings.Contains(body, "open(") {
		return false
	}
	for _, mode := range []string{"'w'", `"w"`, "'a'", `"a"`, "'x'", `"x"`, "'wb'", `"wb"`, "'ab'", `"ab"`, "'wt'", `"wt"`} {
		if strings.Contains(body, mode) {
			return true
		}
	}
	return false
}

// shellRedirectsToFile reports an unquoted redirection that creates or
// appends a file. 2>&1 keeps the compiler's output on the console, and
// null-device sinks (nul, /dev/null, $null) discard output without writing a
// workspace file.
func shellRedirectsToFile(command string) bool {
	var quote rune
	for i := 0; i < len(command); i++ {
		ch := rune(command[i])
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			continue
		case '>':
		default:
			continue
		}
		next := i + 1
		if next < len(command) && command[next] == '>' {
			next++
		}
		if next < len(command) && command[next] == '&' {
			j := next + 1
			for j < len(command) && command[j] >= '0' && command[j] <= '9' {
				j++
			}
			if j > next+1 {
				i = j - 1
				continue
			}
		}
		if end, ok := shellNullRedirectionTargetEnd(command, next); ok {
			i = end - 1
			continue
		}
		return true
	}
	return false
}

// shellNullRedirectionTargetEnd reports whether the redirection target
// starting at pos is a null sink (Windows nul / nul:, POSIX /dev/null, or
// PowerShell $null) and returns the index right after that token.
func shellNullRedirectionTargetEnd(command string, pos int) (int, bool) {
	j := pos
	for j < len(command) && (command[j] == ' ' || command[j] == '\t') {
		j++
	}
	if j >= len(command) {
		return 0, false
	}
	start := j
	var targetQuote byte
	if command[j] == '\'' || command[j] == '"' {
		targetQuote = command[j]
		j++
		start = j
		for j < len(command) && command[j] != targetQuote {
			j++
		}
		if j >= len(command) {
			return 0, false
		}
		token := command[start:j]
		if isShellNullSink(token) {
			return j + 1, true
		}
		return 0, false
	}
	for j < len(command) {
		switch command[j] {
		case ' ', '\t', '\r', '\n', ';', '&', '|', ')', '<', '>':
			goto done
		}
		j++
	}
done:
	if isShellNullSink(command[start:j]) {
		return j, true
	}
	return 0, false
}

func isShellNullSink(token string) bool {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "nul", "nul:", "/dev/null", "$null":
		return true
	default:
		return false
	}
}

// discoveryPictureCreationUtterance is a request to create a picture. The
// directory has no image tool. Search, download, and a document renderer are
// not that tool, and loading one of them used to close the catalog miss.
// A PDF, a diagram, a screenshot, and a request to find or download an
// existing picture keep the tools those tasks already use.
func discoveryPictureCreationUtterance(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || discoveryPictureCreationExcluded(text) || discoveryPictureIsDiagram(text) {
		return false
	}
	// 不画图 / 不要文生图 name the verb and cancel it. A later affirmed
	// phrase in the same sentence still counts.
	if discoveryHasAffirmed(text, "文生图") || discoveryHasAffirmed(text, "画图") {
		return true
	}
	for _, phrase := range []string{"画一张", "画一幅", "画一只"} {
		if discoveryHasAffirmed(text, phrase) {
			return true
		}
	}
	if discoveryLooseDrawIsPicture(text) {
		return true
	}
	folded := strings.ToLower(text)
	if discoveryAffirmedFoldedPhrase(folded, "text-to-image") || discoveryAffirmedFoldedPhrase(folded, "text to image") {
		return true
	}
	if discoveryEnglishPictureCreation(folded) {
		return true
	}
	return discoveryGeneratedPictureObject(text)
}

func discoveryPictureCreationExcluded(text string) bool {
	folded := strings.ToLower(text)
	// ASCII format names are whole words. "word" inside "password" and
	// "excel" inside "excellent" are not a document request.
	for _, word := range []string{
		"pdf", "ppt", "pptx", "word", "excel", "powerpoint",
		"download", "screenshot",
	} {
		if discoveryASCIIWord(folded, word) {
			return true
		}
	}
	for _, word := range []string{
		"文档", "报告", "幻灯", "表格", "演示文稿",
		"下载",
		"截图", "截屏", "截一",
		"找一张", "找一幅", "找个图", "搜一张", "搜索图片", "寻找", "查找图片", "现成",
		"find a picture", "find an image", "search for a picture", "search for an image",
	} {
		if strings.Contains(folded, word) {
			return true
		}
	}
	return false
}

func discoveryPictureIsDiagram(text string) bool {
	for _, word := range []string{"流程图", "架构图", "示意图", "思维导图", "框图", "时序图", "拓扑图", "结构图", "类图"} {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

func discoveryEnglishPictureCreation(folded string) bool {
	if !discoveryEnglishPictureNoun(folded) {
		return false
	}
	from := 0
	for from < len(folded) {
		verbAt, verbLen := discoveryNextEnglishPictureVerb(folded[from:])
		if verbAt < 0 {
			return false
		}
		abs := from + verbAt
		// A negated verb does not cancel a later affirmed one:
		// "do not generate a table, generate an image".
		if !discoveryEnglishVerbNegated(folded[:abs]) {
			return true
		}
		from = abs + verbLen
	}
	return false
}

func discoveryEnglishPictureNoun(folded string) bool {
	for _, noun := range []string{"image", "picture", "illustration"} {
		if discoveryASCIIWord(folded, noun) {
			return true
		}
	}
	return false
}

func discoveryNextEnglishPictureVerb(s string) (int, int) {
	best, bestLen := -1, 0
	if i := strings.Index(s, "generat"); i >= 0 {
		best, bestLen = i, len("generat")
	}
	for _, word := range []string{"draw", "paint"} {
		if i := discoveryASCIIWordIndex(s, word); i >= 0 && (best < 0 || i < best) {
			best, bestLen = i, len(word)
		}
	}
	return best, bestLen
}

func discoveryAffirmedFoldedPhrase(folded, phrase string) bool {
	from := 0
	for from < len(folded) {
		rel := strings.Index(folded[from:], phrase)
		if rel < 0 {
			return false
		}
		at := from + rel
		if !discoveryEnglishVerbNegated(folded[:at]) {
			return true
		}
		from = at + len(phrase)
	}
	return false
}

// discoveryEnglishVerbNegated is "do not / don't / not" immediately before
// the picture verb. "cannot" stays a request; the "not" there is not a word.
func discoveryEnglishVerbNegated(prefix string) bool {
	folded := strings.TrimRight(prefix, " \t")
	for _, neg := range []string{"do not", "don't", "dont", "not"} {
		if !strings.HasSuffix(folded, neg) {
			continue
		}
		at := len(folded) - len(neg)
		if at == 0 || !discoveryASCIILetter(folded[at-1]) {
			return true
		}
	}
	return false
}

func discoveryASCIIWord(folded, word string) bool {
	rest := folded
	for {
		i := strings.Index(rest, word)
		if i < 0 {
			return false
		}
		before := i == 0 || !discoveryASCIILetter(rest[i-1])
		after := i + len(word)
		if before && (after == len(rest) || !discoveryASCIILetter(rest[after])) {
			return true
		}
		base := len(folded) - len(rest)
		rest = folded[base+i+1:]
	}
}

func discoveryASCIIWordIndex(folded, word string) int {
	rest := folded
	for {
		i := strings.Index(rest, word)
		if i < 0 {
			return -1
		}
		at := len(folded) - len(rest) + i
		before := at == 0 || !discoveryASCIILetter(folded[at-1])
		after := at + len(word)
		if before && (after == len(folded) || !discoveryASCIILetter(folded[after])) {
			return at
		}
		rest = folded[at+1:]
	}
}

func discoveryASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// discoveryLooseDrawIsPicture is 画个 / 画一个 when that verb's object is not
// a plan. 画个猫 and 画个图 stay. 画一个方案 and 画一个方案图 do not. A plan
// word after a clause break belongs to another clause: 画个猫，方案另说
// still draws. 画 inside 动画 is not this verb.
func discoveryLooseDrawIsPicture(text string) bool {
	for _, phrase := range []string{"画一个", "画个"} {
		if discoveryDrawObjectIsPicture(text, phrase) {
			return true
		}
	}
	return false
}

func discoveryDrawObjectIsPicture(text, phrase string) bool {
	from := 0
	for from < len(text) {
		rel := strings.Index(text[from:], phrase)
		if rel < 0 {
			return false
		}
		at := from + rel
		objFrom := at + len(phrase)
		from = objFrom
		if discoveryVerbNegated(text[:at]) || discoveryAnimatedDraw(text, at) {
			continue
		}
		object := text[objFrom:]
		if i := discoveryClauseBreakIndex(object); i >= 0 {
			object = object[:i]
		}
		if !discoveryDrawPlanWord(object) {
			return true
		}
	}
	return false
}

func discoveryDrawPlanWord(object string) bool {
	for _, word := range []string{"方案", "计划", "清单", "名单", "步骤", "大纲", "原型", "流程"} {
		if strings.Contains(object, word) {
			return true
		}
	}
	return false
}

func discoveryAnimatedDraw(text string, at int) bool {
	prev, size := utf8.DecodeLastRuneInString(text[:at])
	return size > 0 && prev == '动'
}

func discoveryClauseBreakIndex(s string) int {
	return strings.IndexAny(s, "，,。！？!?:：；;\n")
}

// discoveryGeneratedPictureObject is a picture object of 生成.
// After the verb, the nearest created 图 within 16 runes counts, so a later
// 图 does not hide 生成老鼠戏猫图, and a 图 that only shows up after a long
// gap is not a picture. 一张 and 一幅 alone are not enough: 生成一张清单
// still searches. 图片 or 图像 with nothing between counts. A 图 that only
// points at an existing figure (如图, 见图, 图中) does not.
// Before the verb, only the head of the 把/将 phrase that actually introduces
// it counts, and only when 生成 does not already take some other object
// (把图片生成出来, not 参考图片生成说明).
func discoveryGeneratedPictureObject(text string) bool {
	const window = 16
	rest := text
	for len(rest) > 0 {
		i := strings.Index(rest, "生成")
		if i < 0 {
			return false
		}
		at := len(text) - len(rest) + i
		if discoveryVerbNegated(text[:at]) {
			rest = rest[i+len("生成"):]
			continue
		}
		suffix := text[at+len("生成"):]
		if discoveryPictureNounAfter(suffix, window) || discoveryPictureNounBefore(text[:at], suffix, window) {
			return true
		}
		rest = rest[i+len("生成"):]
	}
	return false
}

func discoveryPictureNounAfter(suffix string, window int) bool {
	offset := 0
	for offset < len(suffix) {
		rel := strings.Index(suffix[offset:], "图")
		if rel < 0 {
			return false
		}
		at := offset + rel
		n := utf8.RuneCountInString(suffix[:at])
		if n > window {
			return false
		}
		// 图片的说明 is a modifier. 生成图片交给我 is the object.
		if !discoveryPictureModifies(suffix, at) {
			if n == 0 && (strings.HasPrefix(suffix, "图片") || strings.HasPrefix(suffix, "图像")) {
				return true
			}
			if n > 0 && !discoveryReferencePicture(suffix, at) {
				return true
			}
		}
		offset = at + len("图")
	}
	return false
}

// discoveryPictureModifies is 图/图片/图像 followed by 的. The noun
// modifies whatever comes next, so it is not the object being created.
func discoveryPictureModifies(text string, at int) bool {
	rest := text[at+len("图"):]
	return strings.HasPrefix(rest, "的") || strings.HasPrefix(rest, "片的") || strings.HasPrefix(rest, "像的")
}

// discoveryReferencePicture is a 图 that points at an existing figure.
// 如图 and 见图 are references even at the end of the clause. 图中, 图里,
// 图示, and 图所 are modifiers. 上图 and 下图 are references too: 生成下图
// stays a search. 一下图 is not that 下图: 一下 is the softener.
func discoveryReferencePicture(text string, at int) bool {
	prev, prevSize := utf8.DecodeLastRuneInString(text[:at])
	// 一下图 is the softener plus 图. 下图 without that 一 is the figure below.
	if prev == '下' && prevSize > 0 {
		earlier, _ := utf8.DecodeLastRuneInString(text[:at-prevSize])
		if earlier != '一' {
			return true
		}
	} else {
		switch prev {
		case '如', '见', '上', '左', '右', '附':
			return true
		}
	}
	next, size := utf8.DecodeRuneInString(text[at+len("图"):])
	if size == 0 {
		return false
	}
	switch next {
	case '中', '里', '示', '所':
		return true
	}
	return false
}

// discoveryPictureNounBefore is the preverbal object of 生成.
// The picture noun has to be the head of the 把/将 phrase against the verb
// (把图片生成出来, 将一幅图生成出来, 把这张图生成出来). An earlier 把 in
// another clause does not count, and neither does 将 inside 将来 or 即将.
// The phrase counts only when what follows 生成 is empty or a complement
// such as 出来发给我. 参考图片生成说明 keeps its postverbal object.
func discoveryPictureNounBefore(prefix, suffix string, window int) bool {
	if window < utf8.RuneCountInString("图片") || !discoveryPictureSuffixContinues(suffix) {
		return false
	}
	trimmed := strings.TrimRight(prefix, " \t\r\n，,。！？!?:：；;、")
	nounAt, ok := discoveryPreverbalPictureHead(trimmed)
	if !ok {
		return false
	}
	beforeHead := trimmed[:nounAt]
	marker := discoveryDisposalMarker(beforeHead)
	if marker < 0 {
		return false
	}
	object := beforeHead[marker+len("把"):]
	return !discoveryClauseBreak(object)
}

func discoveryDisposalMarker(beforeHead string) int {
	best := -1
	for _, marker := range []string{"把", "将"} {
		from := 0
		for from < len(beforeHead) {
			rel := strings.Index(beforeHead[from:], marker)
			if rel < 0 {
				break
			}
			at := from + rel
			if marker == "把" || !discoveryLexicalizedJiang(beforeHead, at) {
				if at > best {
					best = at
				}
			}
			from = at + len(marker)
		}
	}
	return best
}

// discoveryLexicalizedJiang is 将 that does not take the following noun:
// 将来, 将要, 将近, and 即将.
func discoveryLexicalizedJiang(text string, at int) bool {
	prev, _ := utf8.DecodeLastRuneInString(text[:at])
	if prev == '即' {
		return true
	}
	next, _ := utf8.DecodeRuneInString(text[at+len("将"):])
	switch next {
	case '来', '要', '近':
		return true
	default:
		return false
	}
}

func discoveryClauseBreak(object string) bool {
	return strings.ContainsAny(object, "，,。！？!?:：；;\n")
}

// discoveryPictureSuffixContinues reports that 生成 has no separate
// postverbal object. A complement (出来, 一下) and a delivery tail
// (出来发给我) still leave the preverbal noun as the object. 了一个说明
// and 说明 do not.
func discoveryPictureSuffixContinues(suffix string) bool {
	s := strings.TrimLeft(suffix, " \t\r\n，,。！？!?:：；;、")
	if s == "" {
		return true
	}
	for _, comp := range []string{"出来", "起来", "一下"} {
		if strings.HasPrefix(s, comp) {
			s = strings.TrimLeft(s[len(comp):], " \t\r\n，,。！？!?:：；;、")
			break
		}
	}
	if s == "" {
		return true
	}
	switch s {
	case "好", "好了", "好吧", "完", "完了", "吧", "了", "啊", "呀", "呢", "吗":
		return true
	}
	for _, tail := range []string{"发给我", "发给", "发我", "给我", "保存"} {
		if strings.HasPrefix(s, tail) {
			// 给我一段说明 is a new object. 出来发给我 is only the tail.
			rest := strings.TrimLeft(s[len(tail):], " \t\r\n，,。！？!?:：；;、")
			return discoveryPictureTailOnly(rest)
		}
	}
	return false
}

func discoveryPictureTailOnly(s string) bool {
	switch s {
	case "", "好", "好了", "好吧", "完", "完了", "吧", "了", "啊", "呀", "呢", "吗", "一下":
		return true
	}
	return false
}

// discoveryHasAffirmed reports phrase occurs and is not cancelled by 不/别/勿
// or by 不要/不用/不必/不是/别再/不再 immediately in front of it.
// 画 inside 动画 is not the verb.
func discoveryHasAffirmed(text, phrase string) bool {
	from := 0
	for from < len(text) {
		rel := strings.Index(text[from:], phrase)
		if rel < 0 {
			return false
		}
		at := from + rel
		// 动画图 contains 画图, but that 画 is not the verb.
		if strings.HasPrefix(phrase, "画") && discoveryAnimatedDraw(text, at) {
			from = at + len(phrase)
			continue
		}
		if !discoveryVerbNegated(text[:at]) {
			return true
		}
		from = at + len(phrase)
	}
	return false
}

func discoveryVerbNegated(prefix string) bool {
	runes := []rune(strings.TrimRight(prefix, " \t\r\n"))
	if len(runes) == 0 {
		return false
	}
	switch runes[len(runes)-1] {
	case '不', '别', '勿', '非':
		return true
	}
	if len(runes) >= 2 {
		switch string(runes[len(runes)-2:]) {
		case "不要", "不用", "不必", "不是", "别再", "不再":
			return true
		}
	}
	return false
}

// discoveryPreverbalPictureHead reports the byte offset of a picture-object
// head at the end of phrase: 图片, 图像, 张图, or 幅图.
func discoveryPreverbalPictureHead(phrase string) (int, bool) {
	for _, head := range []string{"图片", "图像", "张图", "幅图"} {
		if strings.HasSuffix(phrase, head) {
			return len(phrase) - len(head), true
		}
	}
	return 0, false
}

func (c *sharedAgentLoopCallbacks) discoveryExtensionSettled() bool {
	return c != nil && (c.discoveryCraftRan || c.discoverySkillInstalled)
}

// discoveryPetitionBlocked reports that this discovery turn's catalog miss
// has not authorized name. Before the extension path runs, every other name
// is closed. After it runs, only the substitute set stays closed.
func (c *sharedAgentLoopCallbacks) discoveryPetitionBlocked(name string) (bool, string) {
	if c == nil || !c.discoveryUnmatchedObligation {
		return false, ""
	}
	name = strings.TrimSpace(name)
	if name == "" || name == semanticToolsSearchName || modelDiscoveryExtensionName(name) {
		return false, ""
	}
	// A user-supplied public URL is already information.fetch.web. The miss
	// closes every other name until craft_tool runs, and the URL gate closes
	// craft_tool until this grant exists. Leaving web_fetch inside that miss
	// means the page is never read. web_search and the other substitutes stay
	// closed: this exemption is the matched reader, not a bypass of the miss.
	if c.discoverySuppliedURLFetchPending() && (name == "web_fetch" || tool.CapabilityID(name) == tool.CapabilityInformationFetchWeb) {
		return false, ""
	}
	if !c.discoveryExtensionSettled() {
		return true, discoveryUnmatchedExtensionMessage
	}
	if discoverySubstituteTool(name) {
		return true, discoveryUnmatchedSubstituteMessage
	}
	return false, ""
}

// discoverySubstitutionBlocks is a needs list whose every name the miss gate
// refuses. The page must stay on the extension step. A mixed list that still
// contains a local tool is loaded name by name.
func (c *sharedAgentLoopCallbacks) discoverySubstitutionBlocks(names map[string]bool) bool {
	if c == nil || !c.discoveryUnmatchedObligation || len(names) == 0 {
		return false
	}
	for name := range names {
		if blocked, _ := c.discoveryPetitionBlocked(name); !blocked {
			return false
		}
	}
	return true
}

// notePetitionInputUnbound records a discovery expansion that failed
// because the capability's trusted-input contract is unmet, and that
// failure is not a missing built-in. An unsupported selected file still
// extends, so this returns false and the caller keeps the catalog miss.
// The stored note is what a later search of the same name repeats.
func (c *sharedAgentLoopCallbacks) notePetitionInputUnbound(name string, err error) bool {
	if c == nil || !tool.IsTrustedInputMissingOrAmbiguous(err) || c.discoveryTrustedInputExtends(err) {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if c.petitionInputUnbound == nil {
		c.petitionInputUnbound = map[string]string{}
	}
	code := petitionInputUnboundMissing
	if strings.Contains(err.Error(), tool.TrustedInputAmbiguous) {
		code = petitionInputUnboundAmbiguous
	}
	c.petitionInputUnbound[name] = code
	return true
}

// discoveryTrustedInputExtends reports that this trusted-input failure is
// the planner's missing-built-in case: the turn selected files the native
// reader does not accept. An empty selection, and an image, are not that
// case. semanticCapabilityExtension is the one classification.
func (c *sharedAgentLoopCallbacks) discoveryTrustedInputExtends(err error) bool {
	if c == nil || !tool.IsTrustedInputMissingOrAmbiguous(err) {
		return false
	}
	var attachments []MessageAttachment
	if c.semanticSurface != nil && c.semanticSurface.replan != nil {
		attachments = c.semanticSurface.replan.Attachments
	}
	_, _, ok := semanticCapabilityExtension(err, c.userText, attachments)
	return ok
}

func (c *sharedAgentLoopCallbacks) noteDiscoveryCatalogMiss() {
	if c == nil || !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return
	}
	// Freeze the acquisition list once. A fetch that already succeeded under
	// a matched needs list stays on the card. A fetch after this point is
	// the substitution the miss is closing.
	if !c.discoveryUnmatchedObligation {
		c.discoveryMissAcquisitionBase = len(c.remoteAcquisitionPaths)
	}
	c.discoveryUnmatchedObligation = true
	if c.loopCtx != nil {
		c.loopCtx.setDiscoveryCatalogMiss()
		if c.discoveryExtensionSettled() {
			c.loopCtx.markDiscoveryCatalogMissSettled()
		}
	}
}

func discoveryExtensionActuallyRan(result string) bool {
	result = strings.TrimSpace(result)
	if result == "" || result == "handler unavailable" {
		return false
	}
	if strings.Contains(result, "selection_not_authorized") || strings.HasPrefix(result, "[system rejected]") {
		return false
	}
	return true
}

// noteDiscoveryExtensionHost records an extension the executor actually
// entered. ok is the host outcome. Skill prose is not that bit: an import
// or download failure still returns a sentence, and treating every sentence
// that is not on the miss list as an install opened local tools while
// craft_tool was still required.
func (c *sharedAgentLoopCallbacks) noteDiscoveryExtensionHost(name, result string, ok bool) {
	if c == nil || !discoveryExtensionActuallyRan(result) {
		return
	}
	switch strings.TrimSpace(name) {
	case "craft_tool":
		if ok {
			c.discoveryCraftRan = true
		}
	case "search_and_install_skill":
		c.discoverySkillSearchRan = true
		if ok {
			c.discoverySkillInstalled = true
		}
	}
	c.noteDiscoveryMissSettled()
}

func (c *sharedAgentLoopCallbacks) noteDiscoveryMissSettled() {
	if c == nil || c.loopCtx == nil || !c.discoveryExtensionSettled() {
		return
	}
	c.loopCtx.markDiscoveryCatalogMissSettled()
}

func (c *sharedAgentLoopCallbacks) discoveryDispatchRejection(name string) string {
	if strings.TrimSpace(name) != chatTaskToolDispatch {
		return ""
	}
	// A miss already on the books uses that sentence. The probe hold only
	// covers the window before this batch's tools_search has executed.
	if c != nil && c.loopCtx != nil && c.loopCtx.discoveryBatchPendingSearchCount() > 0 && !c.discoveryUnmatchedObligation {
		return "[system rejected] " + discoveryDispatchBeforeProbeMessage
	}
	blocked, message := c.discoveryPetitionBlocked(name)
	if !blocked || strings.TrimSpace(message) == "" {
		return ""
	}
	return "[system rejected] " + message
}

// modelDiscoveryGrantPromptMark keeps the discovery fence idempotent. The
// directory sentence also says the turn did not preselect a tool, so the
// mark has to be a string that sentence does not contain.
const modelDiscoveryGrantPromptMark = "【发现模式】"

// modelDiscoveryGrantPromptFence is the contract for a turn that skipped the
// intent classifier. The ordinary grant fence names office as an unlisted
// name to call, which is how a picture request became a deck: every
// directory row is petitionable, and that sentence tells the model to pick
// one. This fence keeps the safety lines and refuses that substitution.
// A directory name is loaded by tools_search needs. The provider cannot
// emit a function that is absent from this request.
const modelDiscoveryGrantPromptFence = "\n【发现模式】预置函数是 tools_search、search_and_install_skill 和 craft_tool。目录里标了「可请愿」的名字，就是用户要的那种能力时，调用 tools_search 并把那个名字放进 needs。当前这一请求的函数列表里没有的名字不能调用，加载成功后它们出现在下一请求。一次 needs 可以写多个工作区工具。需要 bash、write_file、office 或 generate_pdf 时，把那个名字放进 needs。不要调用 office、generate_pdf、write_file 或 bash 来顶替另一个已经对得上的目录名字。没有哪种名字能做出用户要的文件时，先调用 search_and_install_skill，query 用用户的原话，再用 craft_tool。文字问题直接回答，不要为此做文件。工作区里的源码修改用 write_file：新建或覆盖整文件传 path 和 content，替换一段传 path、old_string 和 new_string。不要用 bash、python -c 或重定向写文件。标了等待用户确认的名字不要调用，也不要改用别的工具完成。不要发明 previous_turn_tool。auto_extract 的 error_class 若是 encrypted、malformed、source_changed、input_too_large 或 output_too_large，该文件已关闭，不要用 bash、pip、python 或其它 OCR 处理它。\n"

func ensureTurnGrantPromptFence(prompt string, result intent.ClassificationResult) string {
	if intent.ClassificationIsModelDiscovery(result) {
		return ensureModelDiscoveryGrantPromptFence(prompt)
	}
	return ensureSemanticGrantPromptFence(prompt)
}

func ensureModelDiscoveryGrantPromptFence(prompt string) string {
	if strings.Contains(prompt, modelDiscoveryGrantPromptMark) {
		return prompt
	}
	return prompt + modelDiscoveryGrantPromptFence
}

func turnGrantClassification(surface *semanticCallSurface) intent.ClassificationResult {
	if surface == nil || surface.replan == nil {
		return intent.ClassificationResult{}
	}
	return surface.replan.Classification
}

// modelDiscoveryVisibleTools is what the chat model may call before it
// petitions. The clock grant stays on the surface so the plan can be
// published, and stays off this list. Skill search and craft_tool are the
// last resort when the directory has no name for the request.
func modelDiscoveryVisibleTools(h *IMMessageHandler, grants []map[string]interface{}) []map[string]interface{} {
	kept := make([]map[string]interface{}, 0, len(grants)+3)
	for _, def := range grants {
		if modelDiscoveryHidesGrant(extractToolName(def)) {
			continue
		}
		kept = append(kept, def)
	}
	extra := append([]map[string]interface{}{semanticToolsSearchDefinition()}, capabilityExtensionToolDefs(h)...)
	return appendUniqueToolDefs(kept, extra)
}

func capabilityExtensionToolDefs(h *IMMessageHandler) []map[string]interface{} {
	if h == nil || h.registry == nil {
		return nil
	}
	// Discovery reads the registry directly. The legacy tool cache is the
	// only other place that used to register skill search, and a discovery
	// turn never rebuilds that cache, so the preset was craft_tool alone.
	if h.app != nil {
		h.syncSkillHubTools()
	}
	out := make([]map[string]interface{}, 0, 2)
	for _, name := range []string{"search_and_install_skill", "craft_tool"} {
		registered, ok := h.registry.Get(name)
		if !ok || registered == nil || registered.Status != RegToolAvailable {
			continue
		}
		out = append(out, registeredToolToDef(*registered))
	}
	return out
}

func capabilityExtensionPrompt(reason string, paths []string, tools []map[string]interface{}) string {
	have := map[string]bool{}
	for _, def := range tools {
		have[extractToolName(def)] = true
	}
	var b strings.Builder
	b.WriteString("## 内置能力未覆盖\n")
	if strings.Contains(reason, "不要用幻灯片、Word 或 PDF 顶替") {
		b.WriteString("最接近的内置工具做不了这件事。不要改用幻灯片、Word 或 PDF 交差。\n")
		b.WriteString("用户要文字内容时直接回答，不要为此做文件。\n")
		b.WriteString("用户要一种内置工具做不出的文件时，按下面的顺序。产物必须是用户要的那种文件。\n")
	} else {
		b.WriteString("这一轮的内置工具不能直接完成请求。不要拒绝，也不要让用户改格式或换软件。\n")
	}
	step := 1
	catalogGap := strings.Contains(reason, "不要用幻灯片、Word 或 PDF 顶替")
	if have["search_and_install_skill"] {
		if catalogGap {
			fmt.Fprintf(&b, "%d. 用户要一种内置工具做不出的文件时，调用 search_and_install_skill，query 用用户的原话。文字请求不要调用它。\n", step)
		} else {
			fmt.Fprintf(&b, "%d. 先调用 search_and_install_skill，query 用用户的原话，搜索并安装能完成这件事的 Skill。\n", step)
		}
		step++
	}
	if have["craft_tool"] {
		if catalogGap {
			fmt.Fprintf(&b, "%d. 没有可用 Skill，或 Skill 明确失败时，调用 craft_tool。产物必须是用户要的那种文件，不要生成 pptx、docx 或 pdf 来顶替。\n", step)
		} else {
			fmt.Fprintf(&b, "%d. 没有可用 Skill，或 Skill 明确失败时，调用 craft_tool 编写一次性程序完成。task 里写清目标；如果下面列了文件，写上完整路径。\n", step)
		}
	}
	b.WriteString("不要用脚本绕过 encrypted、malformed、source_changed、input_too_large、output_too_large。\n")
	if strings.TrimSpace(reason) != "" {
		b.WriteString("原因：")
		b.WriteString(reason)
		b.WriteString("\n")
	}
	if len(paths) > 0 {
		b.WriteString("已选文件：\n")
		for _, path := range paths {
			b.WriteString("- ")
			b.WriteString(path)
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}
