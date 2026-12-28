package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/intent"
)

func TestShellCommandFetchesPublicURL(t *testing.T) {
	public := []string{
		`curl.exe -fsSL https://raw.githubusercontent.com/sous-labs/songe/main/README.md`,
		`cd %TEMP% && curl -L https://github.com/sous-labs/songe`,
		`wget https://example.com/readme`,
		`powershell -Command "Invoke-WebRequest https://github.com/sous-labs/songe"`,
		`powershell -Command "iwr https://github.com/sous-labs/songe"`,
		`curl 'https://example.com/readme'`,
		`python -c "import urllib.request; urllib.request.urlopen('https://github.com/sous-labs/songe')"`,
		`python -c "import requests; requests.get('https://example.com/a')"`,
	}
	for _, command := range public {
		if !shellCommandFetchesPublicURL(command) {
			t.Fatalf("public fetch was treated as a local command: %s", command)
		}
	}
	local := []string{
		`git clone https://github.com/sous-labs/songe.git`,
		`python -c "print(1)"`,
		`curl.exe http://127.0.0.1:8080/health`,
		`curl http://localhost/readme`,
		`curl http://192.168.1.1/status`,
		`curl http://10.1.2.3/`,
		`curl http://172.16.0.5/admin`,
		`curl http://169.254.1.1/`,
		`curl http://100.64.0.1/`,
		`curl http://nas.local/readme`,
		`curl http://[fe80::1]/`,
		`dir`,
		`echo hello`,
	}
	for _, command := range local {
		if shellCommandFetchesPublicURL(command) {
			t.Fatalf("local command was treated as a public fetch: %s", command)
		}
	}
}

func TestDiscoverySuppliedURLLoadsWebFetchNotBash(t *testing.T) {
	const text = "介绍下以下仓库的原理与优势：https://github.com/sous-labs/songe"
	if !hasStructuralFullExecutionSignal(text) {
		t.Fatal("a typed public URL is still a structural execution signal")
	}
	if !hasStructuralFullExecutionSignal(`看看 C:\slides\pic.png`) {
		t.Fatal("a typed local path is still a structural execution signal")
	}
	discovery := intent.ModelDiscoveryClassification()

	_, _, cb := turnDirectoryPlannedSurface(t, text, discovery)
	cb.userText = text
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", `{"task":"fetch the readme"}`); allowed || !strings.Contains(reason, "web_fetch") {
		t.Fatalf("craft_tool before web_fetch allowed=%v reason=%q", allowed, reason)
	}
	if allowed, reason := cb.IsToolCallAllowed("search_and_install_skill", `{"query":"songe"}`); !allowed || reason != "" {
		t.Fatalf("skill search closed: allowed=%v reason=%q", allowed, reason)
	}

	page := semanticToolsSearchRun(cb, `{"query":"fetch web page URL content, run shell commands","needs":["bash"]}`)
	last := semanticToolsSearchLastLine(page)
	if cb.semanticGrantNamed("bash") || !cb.semanticGrantNamed("web_fetch") {
		t.Fatalf("bash=%v web_fetch=%v\n%s", cb.semanticGrantNamed("bash"), cb.semanticGrantNamed("web_fetch"), page)
	}
	if !strings.Contains(last, "web_fetch") || strings.Contains(last, "bash") {
		t.Fatalf("last=%q\n%s", last, page)
	}
	if !strings.Contains(last, "https://github.com/sous-labs/songe") || !strings.Contains(last, "url") || strings.Contains(page, "参数不变") {
		t.Fatalf("substituted grant kept the same-args contract: last=%q\n%s", last, page)
	}
	if strings.Contains(page, "工具 bash 已由主机授权") {
		t.Fatalf("page granted bash:\n%s", page)
	}
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", `{"task":"format a local note"}`); !allowed || reason != "" {
		t.Fatalf("craft_tool after the grant allowed=%v reason=%q", allowed, reason)
	}

	_, _, direct := turnDirectoryPlannedSurface(t, text, discovery)
	direct.userText = text
	granted, message := direct.PetitionToolCall("bash")
	if !granted || !strings.Contains(message, "web_fetch") || strings.Contains(message, "参数不变") || !strings.Contains(message, "url") || !strings.Contains(message, "https://github.com/sous-labs/songe") || direct.semanticGrantNamed("bash") || !direct.semanticGrantNamed("web_fetch") {
		t.Fatalf("direct bash granted=%v bash=%v fetch=%v message=%q", granted, direct.semanticGrantNamed("bash"), direct.semanticGrantNamed("web_fetch"), message)
	}
	granted, message = direct.PetitionToolCall("bash")
	if !granted || !direct.semanticGrantNamed("bash") || !strings.Contains(message, "bash") || !strings.Contains(message, "参数不变") {
		t.Fatalf("bash after web_fetch granted=%v message=%q", granted, message)
	}
	const rawReadme = "https://raw.githubusercontent.com/sous-labs/songe/main/README.md"
	curl := `{"command":"curl.exe -fsSL ` + rawReadme + `"}`
	if allowed, reason := direct.IsToolCallAllowed("bash", curl); allowed || !strings.Contains(reason, "web_fetch") || !strings.Contains(reason, rawReadme) || strings.Contains(reason, "参数不变") || strings.Contains(reason, "https://github.com/sous-labs/songe") {
		t.Fatalf("curl allowed=%v reason=%q", allowed, reason)
	}
	py := `{"command":"python -c \"import urllib.request; urllib.request.urlopen('https://github.com/sous-labs/songe')\""}`
	if allowed, reason := direct.IsToolCallAllowed("bash", py); allowed || !strings.Contains(reason, "web_fetch") {
		t.Fatalf("python urllib allowed=%v reason=%q", allowed, reason)
	}
	if allowed, reason := direct.IsToolCallAllowed("bash", `{"command":"git clone https://github.com/sous-labs/songe.git"}`); !allowed {
		t.Fatalf("git clone rejected: %s", reason)
	}
	if allowed, reason := direct.IsToolCallAllowed("bash", `{"command":"python -c \"print(1)\""}`); !allowed {
		t.Fatalf("local python rejected: %s", reason)
	}
	if allowed, reason := direct.IsToolCallAllowed("bash", `{"command":"curl.exe http://127.0.0.1:8080/health"}`); !allowed {
		t.Fatalf("loopback curl rejected: %s", reason)
	}
	if allowed, reason := direct.IsToolCallAllowed("bash", `{"command":"curl.exe http://192.168.1.1/status"}`); !allowed {
		t.Fatalf("lan curl rejected: %s", reason)
	}

	_, _, search := turnDirectoryPlannedSurface(t, text, discovery)
	search.userText = text
	searchPage := semanticToolsSearchRun(search, `{"query":"search","needs":["web_search"]}`)
	if !search.semanticGrantNamed("web_search") || search.semanticGrantNamed("bash") || search.semanticGrantNamed("web_fetch") {
		t.Fatalf("web_search=%v bash=%v fetch=%v\n%s", search.semanticGrantNamed("web_search"), search.semanticGrantNamed("bash"), search.semanticGrantNamed("web_fetch"), searchPage)
	}

	_, _, browser := turnDirectoryPlannedSurface(t, text, discovery)
	browser.userText = text
	browserPage := semanticToolsSearchRun(browser, `{"query":"open the page","needs":["browser"]}`)
	if browser.semanticGrantNamed("browser") || !browser.semanticGrantNamed("web_fetch") {
		t.Fatalf("browser=%v fetch=%v\n%s", browser.semanticGrantNamed("browser"), browser.semanticGrantNamed("web_fetch"), browserPage)
	}
	if browserLast := semanticToolsSearchLastLine(browserPage); !strings.Contains(browserLast, "url") || strings.Contains(browserPage, "参数不变") {
		t.Fatalf("browser substitution kept the same-args contract: last=%q\n%s", browserLast, browserPage)
	}

	_, _, mixed := turnDirectoryPlannedSurface(t, text, discovery)
	mixed.userText = text
	mixedPage := semanticToolsSearchRun(mixed, `{"query":"read and save","needs":["bash","write_file"]}`)
	if mixed.semanticGrantNamed("bash") || !mixed.semanticGrantNamed("web_fetch") || !mixed.semanticGrantNamed("write_file") {
		t.Fatalf("bash=%v fetch=%v write=%v\n%s", mixed.semanticGrantNamed("bash"), mixed.semanticGrantNamed("web_fetch"), mixed.semanticGrantNamed("write_file"), mixedPage)
	}
	mixedLast := semanticToolsSearchLastLine(mixedPage)
	if !strings.Contains(mixedLast, "https://github.com/sous-labs/songe") || !strings.Contains(mixedLast, "write_file") || !strings.Contains(mixedLast, "old_string") || strings.Contains(mixedLast, "参数不变") || strings.Contains(mixedPage, "对 web_fetch 的调用（参数不变）") || strings.Contains(mixedPage, "对 write_file 的调用（参数不变）") {
		t.Fatalf("mixed substitution last=%q\n%s", mixedLast, mixedPage)
	}

	_, _, sshCB := turnDirectoryPlannedSurface(t, text, discovery)
	sshCB.userText = text
	if _, admitted, _, _ := sshCB.admitDiscoverySearchNeeds([]string{"ssh"}); !admitted || !sshCB.semanticGrantNamed("ssh") || sshCB.semanticGrantNamed("web_fetch") {
		t.Fatalf("ssh admitted=%v ssh=%v fetch=%v", admitted, sshCB.semanticGrantNamed("ssh"), sshCB.semanticGrantNamed("web_fetch"))
	}

	_, _, plain := turnDirectoryPlannedSurface(t, "跑一段命令", discovery)
	plain.userText = "跑一段命令"
	if granted, message := plain.PetitionToolCall("bash"); !granted || !plain.semanticGrantNamed("bash") {
		t.Fatalf("plain bash granted=%v message=%q", granted, message)
	}
	if allowed, reason := plain.IsToolCallAllowed("bash", curl); allowed || !strings.Contains(reason, "web_fetch") {
		t.Fatalf("plain curl allowed=%v reason=%q", allowed, reason)
	}
}

func TestDiscoveryPictureURLDoesNotLoadWebFetch(t *testing.T) {
	const text = "生成一张图片，参考 https://example.com/cat.png"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, text, discovery)
	cb.userText = text
	if cb.discoverySuppliedURLFetchPending() {
		t.Fatal("a picture utterance took the public-URL fetch gate")
	}
	page := semanticToolsSearchRun(cb, `{"query":"draw","needs":["bash"]}`)
	if cb.semanticGrantNamed("web_fetch") {
		t.Fatalf("picture URL loaded web_fetch:\n%s", page)
	}
}

func TestDiscoveryPrivateURLStaysOnBash(t *testing.T) {
	const text = "看看 http://192.168.1.1/status"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, text, discovery)
	cb.userText = text
	if cb.discoverySuppliedURLFetchPending() {
		t.Fatal("a private URL armed web_fetch")
	}
	page := semanticToolsSearchRun(cb, `{"query":"router status","needs":["bash"]}`)
	if !cb.semanticGrantNamed("bash") || cb.semanticGrantNamed("web_fetch") {
		t.Fatalf("bash=%v fetch=%v\n%s", cb.semanticGrantNamed("bash"), cb.semanticGrantNamed("web_fetch"), page)
	}
}

func TestDiscoveryPickerBlockURLDoesNotArmWebFetch(t *testing.T) {
	const picked = "看看这份说明\n\n[用户选择的本地文件路径]\nhttps://example.com/notes.md"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, picked, discovery)
	cb.userText = picked
	if cb.discoverySuppliedURLFetchPending() {
		t.Fatal("a URL only in the file-picker block armed web_fetch")
	}
	page := semanticToolsSearchRun(cb, `{"query":"read the file","needs":["bash"]}`)
	if !cb.semanticGrantNamed("bash") || cb.semanticGrantNamed("web_fetch") {
		t.Fatalf("bash=%v fetch=%v\n%s", cb.semanticGrantNamed("bash"), cb.semanticGrantNamed("web_fetch"), page)
	}

	const typed = "介绍 https://github.com/sous-labs/songe\n\n[用户选择的本地文件路径]\nhttp://192.168.1.1/status"
	_, _, typedCB := turnDirectoryPlannedSurface(t, typed, discovery)
	typedCB.userText = typed
	if !typedCB.discoverySuppliedURLFetchPending() {
		t.Fatal("a typed public URL before the picker block did not arm web_fetch")
	}
	typedPage := semanticToolsSearchRun(typedCB, `{"query":"read","needs":["bash"]}`)
	last := semanticToolsSearchLastLine(typedPage)
	if !typedCB.semanticGrantNamed("web_fetch") || typedCB.semanticGrantNamed("bash") || !strings.Contains(last, "https://github.com/sous-labs/songe") || strings.Contains(last, "192.168.1.1") {
		t.Fatalf("last=%q bash=%v fetch=%v\n%s", last, typedCB.semanticGrantNamed("bash"), typedCB.semanticGrantNamed("web_fetch"), typedPage)
	}
}

func TestPublicHTTPURLsKeepUserSpelling(t *testing.T) {
	got := publicHTTPURLs("先看 https://github.com/sous-labs/songe ，再看 http://192.168.1.1/ 和 http://Example.COM/Readme。")
	if len(got) != 2 || got[0] != "https://github.com/sous-labs/songe" || got[1] != "http://Example.COM/Readme" {
		t.Fatalf("urls=%q", got)
	}
	cases := []struct {
		in, want string
	}{
		{"seehttps://github.com/sous-labs/songe", "https://github.com/sous-labs/songe"},
		{"`https://github.com/sous-labs/songe`", "https://github.com/sous-labs/songe"},
		{"[https://github.com/sous-labs/songe]", "https://github.com/sous-labs/songe"},
		{"**https://github.com/sous-labs/songe**", "https://github.com/sous-labs/songe"},
		{"(https://github.com/sous-labs/songe).", "https://github.com/sous-labs/songe"},
		{"https://en.wikipedia.org/wiki/Go_(programming_language)", "https://en.wikipedia.org/wiki/Go_(programming_language)"},
		{"https://example.com/file_(1).md", "https://example.com/file_(1).md"},
		{"[text](https://github.com/sous-labs/songe)", "https://github.com/sous-labs/songe"},
	}
	for _, tc := range cases {
		got := publicHTTPURLs(tc.in)
		if len(got) != 1 || got[0] != tc.want {
			t.Fatalf("in=%q urls=%q", tc.in, got)
		}
	}
	if urls := publicHTTPURLs("http://[fe80::1]/"); len(urls) != 0 {
		t.Fatalf("link-local=%q", urls)
	}
}

// An open catalog miss used to refuse web_fetch, while the URL gate refused
// craft_tool until that grant existed. The two waits never finished, so a
// model that searched a name the directory does not have could not read the
// page it was given. The miss still refuses a search that is not this read.
func TestDiscoveryOpenMissStillLoadsSuppliedURLFetch(t *testing.T) {
	const text = "介绍下以下仓库的原理与优势：https://github.com/sous-labs/songe"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, text, discovery)
	cb.userText = text
	miss := semanticToolsSearchRun(cb, `{"query":"songe analyzer","needs":["image.generate"]}`)
	if !cb.discoveryUnmatchedObligation {
		t.Fatalf("miss did not open:\n%s", miss)
	}
	if cb.semanticGrantNamed("web_fetch") {
		t.Fatalf("the unmatched search loaded web_fetch:\n%s", miss)
	}
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", `{"task":"fetch the readme"}`); allowed || !strings.Contains(reason, "web_fetch") || !strings.Contains(reason, "https://github.com/sous-labs/songe") {
		t.Fatalf("craft_tool during miss allowed=%v reason=%q", allowed, reason)
	}
	page := semanticToolsSearchRun(cb, `{"query":"fetch","needs":["bash"]}`)
	last := semanticToolsSearchLastLine(page)
	if cb.semanticGrantNamed("bash") || !cb.semanticGrantNamed("web_fetch") || !cb.discoveryUnmatchedObligation {
		t.Fatalf("bash=%v fetch=%v miss=%v\n%s", cb.semanticGrantNamed("bash"), cb.semanticGrantNamed("web_fetch"), cb.discoveryUnmatchedObligation, page)
	}
	if !strings.Contains(last, "https://github.com/sous-labs/songe") || !strings.Contains(last, "url") || strings.Contains(page, "参数不变") {
		t.Fatalf("last=%q\n%s", last, page)
	}
	search := semanticToolsSearchRun(cb, `{"query":"search","needs":["web_search"]}`)
	if cb.semanticGrantNamed("web_search") {
		t.Fatalf("miss loaded web_search:\n%s", search)
	}

	_, _, direct := turnDirectoryPlannedSurface(t, text, discovery)
	direct.userText = text
	direct.noteDiscoveryCatalogMiss()
	granted, message := direct.PetitionToolCall("bash")
	if !granted || direct.semanticGrantNamed("bash") || !direct.semanticGrantNamed("web_fetch") || strings.Contains(message, "参数不变") || !strings.Contains(message, "https://github.com/sous-labs/songe") {
		t.Fatalf("direct during miss granted=%v bash=%v fetch=%v message=%q", granted, direct.semanticGrantNamed("bash"), direct.semanticGrantNamed("web_fetch"), message)
	}
}

// Directory synonyms of a page reader (shell, 下载, 网页) are not tool names.
// After a catalog miss they used to be dropped, because the miss blocks bash,
// download_file, and browser, so the URL rewrite never saw them.
func TestDiscoveryMissResolvesPageReaderSynonymToWebFetch(t *testing.T) {
	const text = "介绍下以下仓库的原理与优势：https://github.com/sous-labs/songe"
	discovery := intent.ModelDiscoveryClassification()
	for _, token := range []string{"shell", "下载", "网页"} {
		_, _, cb := turnDirectoryPlannedSurface(t, text, discovery)
		cb.userText = text
		miss := semanticToolsSearchRun(cb, `{"query":"analyzer","needs":["image.generate"]}`)
		if !cb.discoveryUnmatchedObligation {
			t.Fatalf("needs=%s miss did not open:\n%s", token, miss)
		}
		page := semanticToolsSearchRun(cb, `{"query":"read","needs":["`+token+`"]}`)
		last := semanticToolsSearchLastLine(page)
		if cb.semanticGrantNamed("bash") || cb.semanticGrantNamed("browser") || cb.semanticGrantNamed("download_file") || !cb.semanticGrantNamed("web_fetch") || !cb.discoveryUnmatchedObligation {
			t.Fatalf("needs=%s bash=%v browser=%v download=%v fetch=%v miss=%v\n%s", token, cb.semanticGrantNamed("bash"), cb.semanticGrantNamed("browser"), cb.semanticGrantNamed("download_file"), cb.semanticGrantNamed("web_fetch"), cb.discoveryUnmatchedObligation, page)
		}
		if !strings.Contains(last, "https://github.com/sous-labs/songe") || !strings.Contains(last, "url") || strings.Contains(page, "参数不变") {
			t.Fatalf("needs=%s last=%q\n%s", token, last, page)
		}
		if cb.semanticGrantNamed("web_search") {
			t.Fatalf("needs=%s loaded web_search:\n%s", token, page)
		}
	}
}

func TestDiscoveryCraftToolPublicURLRedirectsToWebFetch(t *testing.T) {
	const text = "重庆天气，生成pdf"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, text, discovery)
	cb.userText = text
	cb.contentRetrievalMemoryDone = true
	cb.contentRetrievalKnowledgeDone = true

	// Before web_fetch is granted, craft_tool fetching a public URL must be redirected to tools_search + web_fetch.
	const fetchTask = `{"task":"使用 Python requests 库请求 https://wttr.in/Chongqing?format=j1 获取重庆天气数据"}`
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", fetchTask); allowed || !strings.Contains(reason, "web_fetch") || !strings.Contains(reason, "tools_search") || !strings.Contains(reason, "https://wttr.in/Chongqing?format=j1") {
		t.Fatalf("craft_tool public URL before web_fetch allowed=%v reason=%q", allowed, reason)
	}

	// Private/loopback URLs, offline URL uses (QR code / HTML link), and local tasks stay open on craft_tool.
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", `{"task":"请求 http://127.0.0.1:8080/health 检查本机服务"}`); !allowed || reason != "" {
		t.Fatalf("craft_tool loopback URL rejected: allowed=%v reason=%q", allowed, reason)
	}
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", `{"task":"用 Python qrcode 库为 https://example.com 生成二维码 PNG"}`); !allowed || reason != "" {
		t.Fatalf("craft_tool offline QR code with URL rejected: allowed=%v reason=%q", allowed, reason)
	}
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", `{"task":"把本地数据整理成表格"}`); !allowed || reason != "" {
		t.Fatalf("craft_tool local task rejected: allowed=%v reason=%q", allowed, reason)
	}

	// Open catalog-miss fallback stays open on craft_tool.
	cb.discoveryUnmatchedObligation = true
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", fetchTask); !allowed || reason != "" {
		t.Fatalf("craft_tool during open catalog miss rejected: allowed=%v reason=%q", allowed, reason)
	}
	cb.discoveryUnmatchedObligation = false

	// Once web_fetch has been granted, craft_tool remains available as a fallback.
	page := semanticToolsSearchRun(cb, `{"query":"重庆天气","needs":["web_fetch"]}`)
	if !cb.semanticGrantNamed("web_fetch") {
		t.Fatalf("web_fetch not granted:\n%s", page)
	}
	if allowed, reason := cb.IsToolCallAllowed("craft_tool", fetchTask); !allowed || reason != "" {
		t.Fatalf("craft_tool after web_fetch grant rejected: allowed=%v reason=%q", allowed, reason)
	}
}
