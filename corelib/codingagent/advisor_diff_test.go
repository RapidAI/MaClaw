package codingagent

import (
	"strings"
	"testing"
)

func TestFilterAdvisorDiffDropsSensitiveAndGeneratedFilesAndRedacts(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/config/.env b/config/.env",
		"--- a/config/.env",
		"+++ b/config/.env",
		"@@ -0,0 +1 @@",
		"+API_KEY=super-secret-value",
		"diff --git a/keys/server.pem b/keys/server.pem",
		"--- a/keys/server.pem",
		"+++ b/keys/server.pem",
		"@@ -1,2 +1,3 @@",
		"+-----BEGIN RSA PRIVATE KEY-----",
		"+MIIBOgIBAAJBAKj34GkxFhD90vcNLYLInFEX6Ppy1tPf9Cnzj4p4WGeKLs1Pt8Qu",
		"+-----END RSA PRIVATE KEY-----",
		"diff --git a/src/auth.go b/src/auth.go",
		"--- a/src/auth.go",
		"+++ b/src/auth.go",
		"@@ -1 +1,2 @@",
		"+	Authorization: Bearer tok_abcdefghijklmnop",
		"+	apiKey := os.Getenv(\"API_KEY\")",
		"diff --git a/vendor/lib.go b/vendor/lib.go",
		"--- a/vendor/lib.go",
		"+++ b/vendor/lib.go",
		"@@ -1 +1 @@",
		"+generated vendor code",
		"diff --git a/package-lock.json b/package-lock.json",
		"--- a/package-lock.json",
		"+++ b/package-lock.json",
		"@@ -1 +1 @@",
		"+lockfile",
		"diff --git a/assets/logo.png b/assets/logo.png",
		"Binary files a/assets/logo.png and b/assets/logo.png differ",
		"",
		"Untracked files:",
		"- src/new.go",
		"- .env.local",
	}, "\n")
	got := FilterAdvisorDiff(raw, nil)
	for _, leaked := range []string{
		"super-secret-value",
		"MIIBOgIBAAJBAKj34GkxFhD90vcNLYLInFEX6Ppy1tPf9Cnzj4p4WGeKLs1Pt8Qu",
		"tok_abcdefghijklmnop",
		"generated vendor code",
		"+lockfile",
	} {
		if strings.Contains(got, leaked) {
			t.Fatalf("filtered diff leaked %q:\n%s", leaked, got)
		}
	}
	for _, want := range []string{
		"[已过滤：config/.env（敏感或生成文件，未提供差异）]",
		"[已过滤：keys/server.pem（敏感或生成文件，未提供差异）]",
		"[已过滤：assets/logo.png（二进制文件，未提供差异）]",
		"[已过滤：vendor/lib.go（敏感或生成文件，未提供差异）]",
		"[已过滤：package-lock.json（敏感或生成文件，未提供差异）]",
		"src/auth.go",
		"- src/new.go",
		"- [已过滤：.env.local（敏感或生成文件）]",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("filtered diff lost %q:\n%s", want, got)
		}
	}
}

func TestFilterAdvisorDiffLimitsToAllowedPaths(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/src/a.go b/src/a.go",
		"--- a/src/a.go",
		"+++ b/src/a.go",
		"@@ -1 +1 @@",
		"+a",
		"diff --git a/src/unrelated.go b/src/unrelated.go",
		"--- a/src/unrelated.go",
		"+++ b/src/unrelated.go",
		"@@ -1 +1 @@",
		"+unrelated",
		"",
		"Untracked files:",
		"- src/a_test.go",
		"- src/unrelated_test.go",
	}, "\n")
	got := FilterAdvisorDiff(raw, []string{"src/a.go", "src/a_test.go"})
	if !strings.Contains(got, "src/a.go") || !strings.Contains(got, "- src/a_test.go") {
		t.Fatalf("allowed paths must survive:\n%s", got)
	}
	if strings.Contains(got, "unrelated") {
		t.Fatalf("unrelated work-tree changes must not enter a pathspec-filtered diff:\n%s", got)
	}
	if empty := FilterAdvisorDiff(raw, []string{"src/other.go"}); empty != "" {
		t.Fatalf("no allowed changes must yield an empty excerpt, got %q", empty)
	}
	if noChanges := FilterAdvisorDiff(GitDiffNoChanges, nil); noChanges != "" {
		t.Fatalf("(no changes) must yield an empty excerpt, got %q", noChanges)
	}
}

func TestBuildAdvisorUserPromptTrimsAdviceHistoryFirstWhenTheBudgetIsTight(t *testing.T) {
	prompt := BuildAdvisorUserPrompt(AdvisorRequest{
		Requirement:   "修复保存崩溃",
		Plan:          strings.Repeat("计划", 1500),
		Changes:       strings.Repeat("改动", 1500),
		Verification:  strings.Repeat("验证", 1500),
		AdviceHistory: []string{"第一条旧建议", "第二条旧建议"},
		Question:      "这个方向站得住吗",
	})
	if runes := len([]rune(prompt)); runes > AdvisorMaxPayloadRunes {
		t.Fatalf("payload = %d runes, want <= %d", runes, AdvisorMaxPayloadRunes)
	}
	if strings.Contains(prompt, "第一条旧建议") || strings.Contains(prompt, "第二条旧建议") {
		t.Fatalf("the advice history is the lowest priority and must be cut first:\n%s", prompt)
	}
	if !strings.Contains(prompt, "## 之前收到的建议\n"+advisorPayloadDroppedMarker) {
		t.Fatalf("the dropped advice section must stay visible as a marked section:\n%s", prompt)
	}
	if !strings.Contains(prompt, "修复保存崩溃") || !strings.Contains(prompt, "这个方向站得住吗") {
		t.Fatalf("the requirement and question must survive:\n%s", prompt)
	}
}

func TestBuildAdvisorUserPromptCarriesDiffScopeAndHistory(t *testing.T) {
	prompt := BuildAdvisorUserPrompt(AdvisorRequest{
		Question:      "请核对改动",
		Diff:          "diff --git a/a.go b/a.go\n+ok",
		DiffScope:     AdvisorDiffScopeTurnFiles,
		AdviceHistory: []string{"第一条建议", "第二条建议", "第三条建议"},
	})
	if !strings.Contains(prompt, "## 改动差异（diff 节选 · 本轮改动文件 · 已过滤敏感/生成文件，仅节选）") {
		t.Fatalf("the diff section must carry its range and filter note:\n%s", prompt)
	}
	if strings.Contains(prompt, "第一条建议") {
		t.Fatalf("only the newest AdvisorMaxAdviceEntries entries may survive:\n%s", prompt)
	}
	if !strings.Contains(prompt, "### 建议 1\n第二条建议") || !strings.Contains(prompt, "### 建议 2\n第三条建议") {
		t.Fatalf("advice history must be numbered and bounded:\n%s", prompt)
	}
	workTree := BuildAdvisorUserPrompt(AdvisorRequest{
		Question: "核对",
		Diff:     "diff --git a/a.go b/a.go\n+ok",
	})
	if !strings.Contains(workTree, "工作区全部未提交改动") {
		t.Fatalf("an unfiltered diff must say it covers the whole work tree:\n%s", workTree)
	}
	noDiff := BuildAdvisorUserPrompt(AdvisorRequest{Question: "核对"})
	if strings.Contains(noDiff, "## 改动差异") && !strings.Contains(noDiff, advisorPayloadDroppedMarker) {
		t.Fatalf("an empty diff must not leave an empty section behind:\n%s", noDiff)
	}
}

func TestFilterAdvisorDiffDecodesGitQuotedPathsAndMatchesAllowPaths(t *testing.T) {
	quotedOld := `"a/docs/\344\270\255\346\226\207\350\257\264\346\230\216.txt"`
	quotedNew := `"b/docs/\344\270\255\346\226\207\350\257\264\346\230\216.txt"`
	quotedPemOld := `"a/\345\257\206\351\222\245/server.pem"`
	quotedPemNew := `"b/\345\257\206\351\222\245/server.pem"`
	quotedUntracked := `"a/\346\226\260\345\242\236\346\226\207\344\273\266.go"`
	raw := strings.Join([]string{
		"diff --git " + quotedOld + " " + quotedNew,
		"--- " + quotedOld,
		"+++ " + quotedNew,
		"@@ -1 +1 @@",
		"-旧内容",
		"+新内容中",
		"diff --git a/docs/with space.txt b/docs/with space.txt",
		"--- a/docs/with space.txt\t",
		"+++ b/docs/with space.txt\t",
		"@@ -1 +1 @@",
		"-old spaced",
		"+new spaced",
		"diff --git a/docs/old notes.md b/docs/old notes.md",
		"deleted file mode 100644",
		"--- a/docs/old notes.md\t",
		"+++ /dev/null",
		"@@ -1 +0,0 @@",
		"-gone line",
		"diff --git " + quotedPemOld + " " + quotedPemNew,
		"--- " + quotedPemOld,
		"+++ " + quotedPemNew,
		"@@ -1 +1 @@",
		"+PRIVATE PAYLOAD",
		"diff --git a/src/unrelated.go b/src/unrelated.go",
		"--- a/src/unrelated.go",
		"+++ b/src/unrelated.go",
		"@@ -1 +1 @@",
		"-old",
		"+unrelated change",
		"",
		"Untracked files:",
		"- " + quotedUntracked,
		"- src/unrelated_extra.go",
	}, "\n")
	allow := []string{"docs/中文说明.txt", "docs/with space.txt", "docs/old notes.md", "密钥/server.pem", "a/新增文件.go"}
	got := FilterAdvisorDiff(raw, allow)
	for _, want := range []string{
		"+新内容中",
		"+new spaced",
		"-gone line",
		"[已过滤：密钥/server.pem（敏感或生成文件，未提供差异）]",
		"- a/新增文件.go",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("filtered diff lost %q:\n%s", want, got)
		}
	}
	for _, banned := range []string{"unrelated", "PRIVATE PAYLOAD"} {
		if strings.Contains(got, banned) {
			t.Fatalf("filtered diff leaked %q:\n%s", banned, got)
		}
	}
}

func TestFilterAdvisorDiffKeepsTopLevelDirectoryNamedA(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/a/foo.go b/a/foo.go",
		"--- a/a/foo.go",
		"+++ b/a/foo.go",
		"@@ -1 +1 @@",
		"-old",
		"+new in a dir",
		"diff --git a/a/vendor/lib.go b/a/vendor/lib.go",
		"--- a/a/vendor/lib.go",
		"+++ b/a/vendor/lib.go",
		"@@ -1 +1 @@",
		"+vendor payload",
		"diff --git a/a/old name.go b/a/new name.go",
		"similarity index 100%",
		"rename from a/old name.go",
		"rename to a/new name.go",
		"diff --git a/src/other.go b/src/other.go",
		"--- a/src/other.go",
		"+++ b/src/other.go",
		"@@ -1 +1 @@",
		"-old",
		"+unrelated",
		"",
		"Untracked files:",
		"- a/new_test.go",
		"- src/other_test.go",
	}, "\n")
	got := FilterAdvisorDiff(raw, []string{"a/foo.go", "a/new name.go", "a/vendor/lib.go", "a/new_test.go"})
	for _, want := range []string{
		"+new in a dir",
		"[已过滤：a/vendor/lib.go（敏感或生成文件，未提供差异）]",
		"rename to a/new name.go",
		"- a/new_test.go",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("top-level a/ directory path must survive: lost %q:\n%s", want, got)
		}
	}
	for _, banned := range []string{"vendor payload", "unrelated", "src/other"} {
		if strings.Contains(got, banned) {
			t.Fatalf("filtered diff leaked %q:\n%s", banned, got)
		}
	}
}

func TestFilterAdvisorDiffDropsUnidentifiableSectionWhenScoped(t *testing.T) {
	raw := "diff --git ???\n+some content"
	if got := FilterAdvisorDiff(raw, []string{"src/a.go"}); got != "" {
		t.Fatalf("a section without a resolvable path must not bypass the turn-file filter, got %q", got)
	}
}
