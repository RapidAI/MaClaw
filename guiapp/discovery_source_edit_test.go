package guiapp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// Discovery does not guess a source edit from the sentence. The model names
// write_file. The catalog line has to say that name is the editor, and a
// shell command that writes file bytes is refused because that effect is
// fs.write.local.
func TestDiscoveryDoesNotGuessASourceEditor(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	if semanticBaselineWorkspaceApplies(discovery) {
		t.Fatal("baseline workspace was turned back on")
	}
	for _, text := range []string{
		"review/fix/optimize 相关代码，提交&push",
		"如果发现bug, 先同步 e:\\workprj\\maclaw中的代码，再修改相关模块的单号，改完后，将代码提交&push, 交更新有问题的模块。",
		"为什么注册状态会不一致",
		"请提交这份表单",
		"生成一张图片，修改代码",
	} {
		defs, _, cb := turnDirectoryPlannedSurface(t, text, discovery)
		cb.userText = text
		have := turnDirectoryHave(modelDiscoveryVisibleTools(cb.handler, defs))
		for _, closed := range []string{"write_file", "read_file", "bash", "edit_file", "edit_lines", "git_status", "git_commit"} {
			if have[closed] {
				t.Fatalf("%q listed %s before the model named it", text, closed)
			}
		}
	}
	for _, entry := range modelDiscoveryDirectory() {
		if entry.Name == "edit_file" || entry.Name == "edit_lines" {
			t.Fatalf("unpublished edit name is a directory row: %s", entry.Name)
		}
	}
}

func TestWriteFileIndexLineStatesTheEditor(t *testing.T) {
	summary := semanticDirectorySummary("write_file")
	schema := tool.ExtractToolDescription(semanticTrustedFileWriteDefinition())
	for _, text := range []string{semanticToolsSearchOneLine(summary), semanticToolsSearchOneLine(schema)} {
		if !strings.Contains(text, "old_string") || !strings.Contains(text, "new_string") || strings.Contains(text, "edit_file") {
			t.Fatalf("catalog line hid the editor: %q", text)
		}
	}
	properties, ok := semanticTrustedFileWriteInvocationSchema()["properties"].(map[string]interface{})
	if !ok {
		t.Fatal("write_file schema has no properties")
	}
	desc := func(name string) string {
		t.Helper()
		prop, ok := properties[name].(map[string]interface{})
		if !ok {
			t.Fatalf("missing property %s", name)
		}
		text, _ := prop["description"].(string)
		if text == "" {
			t.Fatalf("property %s has no description", name)
		}
		return text
	}
	if !strings.Contains(desc("old_string"), "new_string") || !strings.Contains(desc("content"), "old_string") || !strings.Contains(desc("new_string"), "old_string") {
		t.Fatal("schema properties do not state the passage pair against whole-file content")
	}
	if !strings.Contains(desc("mode"), "passage") || !strings.Contains(desc("path"), "Workspace") {
		t.Fatal("path or mode description is missing")
	}
}

func TestShellAuthorsWorkspaceFile(t *testing.T) {
	authors := []string{
		`python -c "open('patch_reg.py','w').write('x')"`,
		`python -c "open(\"patch_reg.py\",\"a\").write('x')"`,
		`python3 -c "p.write_text('x')"`,
		`py -c "p.write_bytes(b'x')"`,
		`echo hi > patch.py`,
		`echo hi >> patch.py`,
		`Set-Content patch.py 'x'`,
		`Add-Content patch.py 'x'`,
		`node -e "require('fs').writeFileSync('a.txt','x')"`,
		`sed -i 's/a/b/' main.go`,
		`sed -i.bak 's/a/b/' main.go`,
		`sed --in-place 's/a/b/' main.go`,
		`perl -pi -e 's/a/b/' main.go`,
		`perl -i.bak -pe 's/a/b/' main.go`,
		`where pdftotext 2>nul > out.txt`,
		`echo hi > nul_file.txt`,
	}
	for _, command := range authors {
		if !shellAuthorsWorkspaceFile(command) {
			t.Fatalf("file write stayed on the shell: %s", command)
		}
		reason := shellWorkspaceFileEditRejectReason("bash", bashCommandJSON(t, command), false)
		if !strings.Contains(reason, "tools_search") || !strings.Contains(reason, "write_file") || !strings.Contains(reason, "old_string") || !strings.Contains(reason, "new_string") || strings.Contains(reason, "参数不变") {
			t.Fatalf("reason=%q command=%s", reason, command)
		}
	}
	local := []string{
		`git status`,
		`git commit -m "fix"`,
		`git push`,
		`python patch_reg.py`,
		`python -c "print(1)"`,
		`go build ./...`,
		`go build 2>&1`,
		`mkdir out`,
		`echo hi`,
		`echo "a > b"`,
		`perl -Ilib script.pl`,
		`perl -I lib script.pl`,
		`perl -pe 'print'`,
		`sed -n 's/a/b/' main.go`,
		`sed -e 's/a/b/' main.go`,
		`where pdftotext 2>nul`,
		`where pdftotext 2>nul && python -c "print(1)"`,
		`dir >nul 2>&1`,
		`dir > NUL:`,
		`ls 2>/dev/null`,
		`cmd 2> /dev/null && echo ok`,
		`Get-Item foo 2>$null`,
	}
	for _, command := range local {
		if shellAuthorsWorkspaceFile(command) {
			t.Fatalf("local command was treated as a file write: %s", command)
		}
		if reason := shellWorkspaceFileEditRejectReason("bash", bashCommandJSON(t, command), false); reason != "" {
			t.Fatalf("local command rejected: %s reason=%q", command, reason)
		}
	}
}

func TestBashPetitionStaysBashAndFileWriteNamesWriteFile(t *testing.T) {
	const ask = "review/fix/optimize 相关代码，提交&push"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, ask, discovery)
	cb.userText = ask
	page := semanticToolsSearchRun(cb, `{"query":"fix the registration bug","needs":["bash","git_status","git_commit"]}`)
	if !cb.semanticGrantNamed("bash") || !cb.semanticGrantNamed("git_status") || !cb.semanticGrantNamed("git_commit") || cb.semanticGrantNamed("write_file") {
		t.Fatalf("bash=%v git_status=%v git_commit=%v write=%v\n%s", cb.semanticGrantNamed("bash"), cb.semanticGrantNamed("git_status"), cb.semanticGrantNamed("git_commit"), cb.semanticGrantNamed("write_file"), page)
	}
	if strings.Contains(page, "edit_file") || strings.Contains(page, "edit_lines") {
		t.Fatalf("page leaked an edit alias:\n%s", page)
	}
	command := bashCommandJSON(t, `python -c "open('patch_reg.py','w').write('x')"`)
	if allowed, reason := cb.IsToolCallAllowed("bash", command); allowed || !strings.Contains(reason, "tools_search") || !strings.Contains(reason, "write_file") || !strings.Contains(reason, "old_string") || strings.Contains(reason, "参数不变") {
		t.Fatalf("authoring bash allowed=%v reason=%q", allowed, reason)
	}
	for _, local := range []string{`git status`, `python patch_reg.py`, `go build ./...`, `python -c "print(1)"`} {
		if allowed, reason := cb.IsToolCallAllowed("bash", bashCommandJSON(t, local)); !allowed {
			t.Fatalf("%s rejected: %s", local, reason)
		}
	}
	granted, message := cb.PetitionToolCall("write_file")
	if !granted || !cb.semanticGrantNamed("write_file") || strings.Contains(message, "edit_file") {
		t.Fatalf("write_file petition granted=%v message=%q", granted, message)
	}
	if allowed, reason := cb.IsToolCallAllowed("bash", command); allowed || !strings.Contains(reason, "调用 write_file") || !strings.Contains(reason, "old_string") || strings.Contains(reason, "tools_search") || strings.Contains(reason, "参数不变") {
		t.Fatalf("authoring after the grant allowed=%v reason=%q", allowed, reason)
	}
}

func TestEditFileNeedLoadsWriteFile(t *testing.T) {
	const ask = "review/fix/optimize 相关代码，提交&push"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, ask, discovery)
	cb.userText = ask
	before := semanticToolsSearchStatus(cb, "edit_file")
	if before != "[此名即 write_file。needs 写 write_file]" || strings.Contains(before, "本轮不可用") || strings.Contains(before, "参数不变") || strings.Contains(before, "[可请愿") {
		t.Fatalf("discovery edit_file status = %q", before)
	}
	if lines := semanticToolsSearchStatus(cb, "edit_lines"); lines != before {
		t.Fatalf("edit_lines status = %q", lines)
	}
	if list := semanticToolsSearchStatus(cb, "list_directory"); !strings.Contains(list, "本轮不可用") {
		t.Fatalf("list_directory status = %q", list)
	}
	if allowed, reason := cb.IsToolCallAllowed("edit_file", `{"path":"a.go","old_string":"a","new_string":"b"}`); allowed || !strings.Contains(reason, "tools_search") || !strings.Contains(reason, "write_file") || !strings.Contains(reason, "old_string") || strings.Contains(reason, "参数不变") {
		t.Fatalf("ungranted edit_file call allowed=%v reason=%q", allowed, reason)
	}
	if denial := cb.ToolDenialMessage("edit_file"); !strings.Contains(denial, "write_file") || !strings.Contains(denial, "old_string") || strings.Contains(denial, "参数不变") || strings.Contains(denial, "execution policy") {
		t.Fatalf("ungranted edit_file denial = %q", denial)
	}
	page := semanticToolsSearchRun(cb, `{"query":"edit the registration bug","needs":["edit_file"]}`)
	if !cb.semanticGrantNamed("write_file") {
		t.Fatalf("edit_file did not load write_file:\n%s", page)
	}
	if !strings.Contains(page, "就是 write_file") || !strings.Contains(page, "old_string") || !strings.Contains(page, "new_string") || strings.Contains(page, "参数不变") || strings.Contains(page, "- edit_file —") {
		t.Fatalf("alias page:\n%s", page)
	}
	last := semanticToolsSearchLastLine(page)
	if !strings.Contains(last, "调用 write_file") || !strings.Contains(last, "old_string") || strings.Contains(last, "needs 里的") || strings.Contains(last, "参数不变") || strings.Contains(last, semanticToolsSearchListedDirectivePrefix) || !strings.Contains(last, "不要再查询这些名字") {
		t.Fatalf("alias tail:\n%s", last)
	}
	if got := semanticToolsSearchStatus(cb, "edit_file"); got != "[此名即 write_file。调用 write_file]" || got == "[已在当前工具面]" {
		t.Fatalf("granted edit_file status = %q", got)
	}
	if allowed, reason := cb.IsToolCallAllowed("edit_lines", `{"path":"a.go","old_string":"a","new_string":"b"}`); allowed || !strings.Contains(reason, "调用 write_file") || !strings.Contains(reason, "old_string") || strings.Contains(reason, "tools_search") || strings.Contains(reason, "参数不变") {
		t.Fatalf("granted alias call allowed=%v reason=%q", allowed, reason)
	}
	if denial := cb.ToolDenialMessage("edit_file"); !strings.Contains(denial, "调用 write_file") || !strings.Contains(denial, "old_string") || strings.Contains(denial, "参数不变") || strings.Contains(denial, "execution policy") {
		t.Fatalf("granted edit_file denial = %q", denial)
	}
	if strings.Contains(page, semanticToolsSearchNeedsMissNote) || strings.Contains(page, "不会装载") {
		t.Fatalf("alias was a miss:\n%s", page)
	}
	granted, message := cb.PetitionToolCall("edit_lines")
	if !granted || strings.Contains(message, "参数不变") || strings.Contains(message, "needs 里的") || !strings.Contains(message, "调用 write_file") || !strings.Contains(message, "就是 write_file") || !strings.Contains(message, "old_string") {
		t.Fatalf("alias petition granted=%v message=%q", granted, message)
	}

	_, _, mixed := turnDirectoryPlannedSurface(t, ask, discovery)
	mixed.userText = ask
	mixedPage := semanticToolsSearchRun(mixed, `{"query":"edit and inspect","needs":["edit_lines","bash"]}`)
	if !mixed.semanticGrantNamed("write_file") || !mixed.semanticGrantNamed("bash") {
		t.Fatalf("write=%v bash=%v\n%s", mixed.semanticGrantNamed("write_file"), mixed.semanticGrantNamed("bash"), mixedPage)
	}
	if strings.Contains(mixedPage, semanticToolsSearchNeedsMissNote) || strings.Contains(mixedPage, "不会装载") || !strings.Contains(mixedPage, "就是 write_file") {
		t.Fatalf("mixed alias page:\n%s", mixedPage)
	}
	mixedLast := semanticToolsSearchLastLine(mixedPage)
	if !strings.Contains(mixedLast, "old_string") || !strings.Contains(mixedLast, "bash") || !strings.Contains(mixedLast, "同时已在") || strings.Contains(mixedLast, "参数不变") {
		t.Fatalf("mixed alias tail:\n%s", mixedLast)
	}

	_, _, byID := turnDirectoryPlannedSurface(t, ask, discovery)
	byID.userText = ask
	idPage := semanticToolsSearchRun(byID, `{"query":"write","needs":["fs.write.local"]}`)
	if !byID.semanticGrantNamed("write_file") || strings.Contains(idPage, "- edit_file —") || strings.Contains(idPage, "未装载") || strings.Contains(idPage, "参数不变") {
		t.Fatalf("capability id dragged the unpublished alias:\n%s", idPage)
	}
	if idLast := semanticToolsSearchLastLine(idPage); !strings.Contains(idLast, "调用 write_file") || !strings.Contains(idLast, "old_string") || strings.Contains(idLast, "edit_file") {
		t.Fatalf("capability id tail:\n%s", idLast)
	}

	_, _, missed := turnDirectoryPlannedSurface(t, ask, discovery)
	missed.userText = ask
	missed.discoveryUnmatchedObligation = true
	missPage := semanticToolsSearchRun(missed, `{"query":"edit","needs":["edit_file"]}`)
	if missed.semanticGrantNamed("write_file") || !strings.Contains(missPage, semanticToolsSearchNeedsMissNote) {
		t.Fatalf("open miss loaded the alias:\n%s", missPage)
	}

	office := petitionTestOfficeCallbacks(t, &intent.ClassificationResult{Primary: intent.LabelOffice, Confidence: .98})
	officePage := semanticToolsSearchRun(office, `{"query":"edit_file","needs":["edit_file"]}`)
	if !strings.Contains(officePage, "- edit_file — ") {
		t.Fatalf("classified query lost the inventory row:\n%s", officePage)
	}
	officeGranted, officeMessage := office.PetitionToolCall("edit_file")
	if officeGranted || strings.Contains(officeMessage, "就是 write_file") || office.semanticGrantNamed("write_file") {
		t.Fatalf("classified alias redirected granted=%v write=%v message=%q", officeGranted, office.semanticGrantNamed("write_file"), officeMessage)
	}
	if officeStatus := semanticToolsSearchStatus(office, "edit_file"); !strings.Contains(officeStatus, "本轮不可用") {
		t.Fatalf("classified edit_file status = %q", officeStatus)
	}
	if officeDenial := office.ToolDenialMessage("edit_file"); strings.Contains(officeDenial, "needs 写 write_file") {
		t.Fatalf("classified denial redirected: %q", officeDenial)
	}

	const withURL = "review/fix/optimize https://github.com/sous-labs/songe 的注册代码"
	_, _, both := turnDirectoryPlannedSurface(t, withURL, discovery)
	both.userText = withURL
	bothPage := semanticToolsSearchRun(both, `{"query":"edit and fetch","needs":["edit_file","bash"]}`)
	if both.semanticGrantNamed("bash") || !both.semanticGrantNamed("web_fetch") || !both.semanticGrantNamed("write_file") {
		t.Fatalf("bash=%v fetch=%v write=%v\n%s", both.semanticGrantNamed("bash"), both.semanticGrantNamed("web_fetch"), both.semanticGrantNamed("write_file"), bothPage)
	}
	bothLast := semanticToolsSearchLastLine(bothPage)
	if !strings.Contains(bothLast, "https://github.com/sous-labs/songe") || !strings.Contains(bothLast, "web_fetch") || !strings.Contains(bothLast, "调用 write_file") || !strings.Contains(bothLast, "old_string") || strings.Contains(bothLast, "参数不变") || strings.Contains(bothLast, "needs 里的") {
		t.Fatalf("joined tail:\n%s", bothLast)
	}

	_, _, named := turnDirectoryPlannedSurface(t, ask, discovery)
	named.userText = ask
	namedPage := semanticToolsSearchRun(named, `{"query":"write the registration patch","needs":["write_file"]}`)
	if !named.semanticGrantNamed("write_file") {
		t.Fatalf("write_file need did not load:\n%s", namedPage)
	}
	if strings.Contains(namedPage, "参数不变") || strings.Contains(namedPage, "edit_file") || strings.Contains(namedPage, "edit_lines") || strings.Contains(namedPage, "就是 write_file") {
		t.Fatalf("direct write_file page:\n%s", namedPage)
	}
	namedLast := semanticToolsSearchLastLine(namedPage)
	if !strings.Contains(namedLast, "调用 write_file") || !strings.Contains(namedLast, "old_string") || !strings.Contains(namedLast, "new_string") || !strings.Contains(namedLast, "content") || strings.Contains(namedLast, "参数不变") || strings.Contains(namedLast, "edit_file") || strings.Contains(namedLast, semanticToolsSearchListedDirectivePrefix) || !strings.Contains(namedLast, "不要再查询这些名字") {
		t.Fatalf("direct write_file tail:\n%s", namedLast)
	}
	// The name is already on this request. PetitionToolCall is not a second
	// grant, and it does not invent another argument sentence.
	retryGranted, retryMessage := named.PetitionToolCall("write_file")
	if retryGranted || retryMessage != "" {
		t.Fatalf("write_file already listed granted=%v message=%q", retryGranted, retryMessage)
	}

	_, _, fresh := turnDirectoryPlannedSurface(t, ask, discovery)
	fresh.userText = ask
	freshGranted, freshMessage := fresh.PetitionToolCall("write_file")
	if !freshGranted || !strings.Contains(freshMessage, "参数不变") || strings.Contains(freshMessage, "old_string") || strings.Contains(freshMessage, "edit_file") {
		t.Fatalf("direct petition granted=%v message=%q", freshGranted, freshMessage)
	}
	againPage := semanticToolsSearchRun(fresh, `{"query":"write the registration patch","needs":["write_file"]}`)
	againLast := semanticToolsSearchLastLine(againPage)
	if !strings.Contains(againLast, "调用 write_file") || !strings.Contains(againLast, "old_string") || strings.Contains(againLast, "参数不变") || strings.Contains(againPage, "参数不变") || strings.Contains(againPage, "edit_file") || strings.Contains(againLast, semanticToolsSearchListedDirectivePrefix) {
		t.Fatalf("re-request tail:\n%s\n%s", againLast, againPage)
	}

	_, _, withBash := turnDirectoryPlannedSurface(t, ask, discovery)
	withBash.userText = ask
	withBashPage := semanticToolsSearchRun(withBash, `{"query":"edit and test","needs":["write_file","bash"]}`)
	if !withBash.semanticGrantNamed("write_file") || !withBash.semanticGrantNamed("bash") {
		t.Fatalf("write=%v bash=%v\n%s", withBash.semanticGrantNamed("write_file"), withBash.semanticGrantNamed("bash"), withBashPage)
	}
	withBashLast := semanticToolsSearchLastLine(withBashPage)
	if !strings.Contains(withBashLast, "调用 write_file") || !strings.Contains(withBashLast, "old_string") || !strings.Contains(withBashLast, "bash") || strings.Contains(withBashLast, "参数不变") || strings.Contains(withBashLast, "edit_file") {
		t.Fatalf("direct write beside bash:\n%s", withBashLast)
	}
	if !strings.Contains(withBashPage, "对 bash 的调用（参数不变）") || strings.Contains(withBashPage, "对 write_file 的调用（参数不变）") {
		t.Fatalf("bash grant was rewritten with write_file:\n%s", withBashPage)
	}
}

func bashCommandJSON(t *testing.T, command string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
