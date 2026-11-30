package guiapp

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var repoWikiRequiredPages = []string{"index.md", "architecture.md", "modules.md", "files.md", "api.md"}

const (
	repoWikiPromptMaxFiles        = 160
	repoWikiPromptContentFiles    = 10
	repoWikiPromptContentBytes    = 8 * 1024
	repoWikiPromptContentBudget   = 64 * 1024
	repoWikiMaxGeneratedPageBytes = 48 * 1024
	// Editors can add trailing whitespace to an existing navigation line.
	repoWikiNavigationPrefixSlack = 64
)

var repoWikiAPIPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+['"]?(/[^\s'"]+)['"]?`),
	regexp.MustCompile(`(?i)\b(HandleFunc|Handle|Get|Post|Put|Patch|Delete|Route|Group)\s*\(\s*['"]([^'"]+)['"]`),
	regexp.MustCompile(`(?i)@(app|router)\.(get|post|put|patch|delete)\s*\(\s*['"]([^'"]+)['"]`),
	regexp.MustCompile(`(?i)\b(GET|POST|PUT|PATCH|DELETE)\s*:\s*['"]([^'"]+)['"]`),
}

func parseRepoWikiPages(content string) ([]RepoWikiPage, error) {
	content = strings.TrimSpace(content)
	if strings.HasPrefix(content, "```") {
		if first := strings.IndexByte(content, '\n'); first >= 0 {
			content = content[first+1:]
		}
		if last := strings.LastIndex(content, "```"); last >= 0 {
			content = content[:last]
		}
	}
	start, end := strings.IndexByte(content, '{'), strings.LastIndexByte(content, '}')
	if start < 0 || end < start {
		return nil, fmt.Errorf("model output is not a JSON object")
	}
	var payload struct {
		Pages []struct {
			Path    string `json:"path"`
			Title   string `json:"title"`
			Content string `json:"content"`
		} `json:"pages"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &payload); err != nil {
		return nil, err
	}
	pages := make([]RepoWikiPage, 0, len(payload.Pages))
	for _, page := range payload.Pages {
		name := path.Base(strings.TrimSpace(page.Path))
		if !repoWikiRequiredPage(name) || strings.TrimSpace(page.Content) == "" {
			continue
		}
		if len(page.Content) > repoWikiMaxGeneratedPageBytes {
			page.Content = repoWikiTruncateUTF8(page.Content, repoWikiMaxGeneratedPageBytes)
		}
		pages = append(pages, RepoWikiPage{Path: repoWikiDir + "/" + name, Title: page.Title, Content: page.Content})
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("model output has no valid pages")
	}
	return pages, nil
}

func mergeRepoWikiPages(fallback, generated []RepoWikiPage) []RepoWikiPage {
	byName := make(map[string]string, len(fallback))
	for _, page := range fallback {
		byName[path.Base(page.Path)] = page.Content
	}
	for _, page := range generated {
		if strings.TrimSpace(page.Content) != "" {
			byName[path.Base(page.Path)] = page.Content
		}
	}
	pages := make([]RepoWikiPage, 0, len(repoWikiRequiredPages))
	for _, name := range repoWikiRequiredPages {
		pagePath := repoWikiDir + "/" + name
		pages = append(pages, RepoWikiPage{Path: pagePath, Title: repoWikiPageTitle(name), Content: repoWikiWithPageNavigation(pagePath, byName[name])})
	}
	return pages
}

func repoWikiWithPageNavigation(pagePath, content string) string {
	navigation := repoWikiPageNavigation(pagePath)
	content = repoWikiStripPageNavigation(content, navigation)
	bodyLimit := repoWikiMaxGeneratedPageBytes - len(navigation)
	if len(content) > bodyLimit {
		content = repoWikiTruncateUTF8(content, bodyLimit)
	}
	return navigation + content
}

func repoWikiPageNavigation(pagePath string) string {
	name := path.Base(pagePath)
	for i, required := range repoWikiRequiredPages {
		if name == required && i > 0 {
			return fmt.Sprintf("[返回首页](index.md) | [上一页](%s)\n\n", repoWikiRequiredPages[i-1])
		}
	}
	return ""
}

func repoWikiStripPageNavigation(content, navigation string) string {
	withoutBOM := strings.TrimPrefix(content, "\uFEFF")
	if navigation == "" {
		return withoutBOM
	}
	if strings.HasPrefix(withoutBOM, navigation) {
		return withoutBOM[len(navigation):]
	}
	navigationLine := navigation
	if firstLineEnd := strings.IndexByte(navigation, '\n'); firstLineEnd >= 0 {
		navigationLine = navigation[:firstLineEnd]
	}
	firstLineEnd := strings.IndexByte(withoutBOM, '\n')
	if firstLineEnd < 0 {
		return withoutBOM
	}
	firstLine := strings.TrimRight(strings.TrimSuffix(withoutBOM[:firstLineEnd], "\r"), " \t")
	if firstLine != navigationLine {
		return withoutBOM
	}
	body := withoutBOM[firstLineEnd+1:]
	if strings.HasPrefix(body, "\r\n") {
		return body[2:]
	}
	return strings.TrimPrefix(body, "\n")
}

func fallbackRepoWikiPages(snapshot repoWikiSnapshot) []RepoWikiPage {
	readme := repoWikiReadmeExcerpt(snapshot)
	stack := repoWikiStack(snapshot)
	modules := repoWikiModules(snapshot)
	return mergeRepoWikiPages(nil, []RepoWikiPage{
		{Path: repoWikiDir + "/index.md", Content: repoWikiFallbackIndex(snapshot, readme)},
		{Path: repoWikiDir + "/architecture.md", Content: repoWikiFallbackArchitecture(snapshot, stack)},
		{Path: repoWikiDir + "/modules.md", Content: repoWikiFallbackModules(modules)},
		{Path: repoWikiDir + "/files.md", Content: repoWikiFallbackFiles(snapshot, modules)},
		{Path: repoWikiDir + "/api.md", Content: repoWikiFallbackAPI(snapshot)},
	})
}

func repoWikiFallbackIndex(snapshot repoWikiSnapshot, readme string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", repoWikiDisplayName(snapshot.RootName))
	b.WriteString("## 项目介绍\n\n")
	if readme != "" {
		b.WriteString(readme)
		b.WriteString("\n\n")
	} else {
		b.WriteString("当前仓库快照中没有可读取的 README。以下内容来自目录结构、构建清单和代表性源码。\n\n")
	}
	b.WriteString("## 目录\n\n")
	b.WriteString("- [项目介绍](#项目介绍)\n- [技术架构](architecture.md)\n- [模块介绍](modules.md)\n- [代码文件](files.md)\n- [功能与 API](api.md)\n")
	return b.String()
}

func repoWikiFallbackArchitecture(snapshot repoWikiSnapshot, stack []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 技术架构\n\n## 技术栈\n\n")
	if len(stack) == 0 {
		b.WriteString("快照中没有识别到明确的构建清单，暂时无法确定主要技术栈。\n")
	} else {
		for _, item := range stack {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	b.WriteString("\n## 仓库结构\n\n```text\n")
	for i, file := range snapshot.Files {
		if i >= 40 {
			b.WriteString("...\n")
			break
		}
		fmt.Fprintf(&b, "%s\n", file.Path)
	}
	b.WriteString("```\n\n## 关键组件\n\n")
	modules := repoWikiModules(snapshot)
	if len(modules) == 0 {
		b.WriteString("未识别到独立的模块目录。\n")
	} else {
		for _, module := range modules {
			fmt.Fprintf(&b, "- `%s`：%d 个代表性文件\n", module.Name, len(module.Files))
		}
	}
	return b.String()
}

func repoWikiFallbackModules(modules []repoWikiModule) string {
	var b strings.Builder
	b.WriteString("# 模块介绍\n\n")
	if len(modules) == 0 {
		b.WriteString("当前快照中没有可划分的代码模块。\n")
		return b.String()
	}
	for _, module := range modules {
		fmt.Fprintf(&b, "## %s\n\n", module.Name)
		b.WriteString("职责：根据目录和文件命名推断，建议结合源码进一步确认。\n\n")
		b.WriteString("代表性文件：\n\n")
		for _, file := range module.Files {
			fmt.Fprintf(&b, "- `%s`\n", file)
		}
		b.WriteString("\n")
	}
	b.WriteString("完整文件列表见 [代码文件](files.md)，接口线索见 [功能与 API](api.md)。\n")
	return b.String()
}

func repoWikiFallbackFiles(snapshot repoWikiSnapshot, modules []repoWikiModule) string {
	var b strings.Builder
	b.WriteString("# 代码文件\n\n")
	if len(snapshot.Files) == 0 {
		b.WriteString("当前快照中没有可列出的文本源码文件。\n")
		return b.String()
	}
	grouped := map[string][]string{}
	for _, file := range snapshot.Files {
		name := strings.Split(file.Path, "/")[0]
		if !strings.Contains(file.Path, "/") {
			name = "根目录"
		}
		grouped[name] = append(grouped[name], file.Path)
	}
	for _, module := range modules {
		fmt.Fprintf(&b, "## %s\n\n", module.Name)
		for _, file := range grouped[module.Name] {
			fmt.Fprintf(&b, "- `%s`\n", file)
		}
		fmt.Fprintf(&b, "\n[模块说明](modules.md#%s)\n\n", repoWikiAnchor(module.Name))
	}
	if snapshot.Truncated {
		b.WriteString("> 仓库较大，本次扫描已达到上限；列表可能不完整。\n")
	}
	return b.String()
}

func repoWikiFallbackAPI(snapshot repoWikiSnapshot) string {
	var b strings.Builder
	b.WriteString("# 功能与 API\n\n")
	seen := map[string]bool{}
	rows := []string{}
	for _, file := range snapshot.Files {
		for _, line := range strings.Split(file.Content, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || len(line) > 300 {
				continue
			}
			for _, pattern := range repoWikiAPIPatterns {
				match := pattern.FindStringSubmatch(line)
				if len(match) < 2 {
					continue
				}
				entry := "`" + file.Path + "`: `" + strings.TrimSpace(match[0]) + "`"
				if !seen[entry] {
					seen[entry] = true
					rows = append(rows, "- "+entry)
				}
				break
			}
			if len(rows) >= 100 {
				break
			}
		}
		if len(rows) >= 100 {
			break
		}
	}
	if len(rows) == 0 {
		b.WriteString("当前有界快照中没有识别到明确的 HTTP 路由或 API 声明。请结合 [代码文件](files.md) 和具体模块继续核对。\n")
	} else {
		b.WriteString("以下内容是从代表性源码中提取的接口线索：\n\n")
		b.WriteString(strings.Join(rows, "\n"))
		b.WriteString("\n")
	}
	return b.String()
}

type repoWikiModule struct {
	Name  string
	Files []string
}

func repoWikiModules(snapshot repoWikiSnapshot) []repoWikiModule {
	grouped := map[string][]string{}
	for _, file := range snapshot.Files {
		top := strings.Split(file.Path, "/")[0]
		if !strings.Contains(file.Path, "/") {
			top = "根目录"
		}
		grouped[top] = append(grouped[top], file.Path)
	}
	names := make([]string, 0, len(grouped))
	for name := range grouped {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if names[i] == "根目录" {
			return false
		}
		if names[j] == "根目录" {
			return true
		}
		return names[i] < names[j]
	})
	modules := make([]repoWikiModule, 0, len(names))
	for _, name := range names {
		files := grouped[name]
		if len(files) > 30 {
			files = files[:30]
		}
		modules = append(modules, repoWikiModule{Name: name, Files: files})
	}
	return modules
}

func repoWikiReadmeExcerpt(snapshot repoWikiSnapshot) string {
	for _, file := range snapshot.Files {
		if strings.EqualFold(path.Base(file.Path), "readme.md") && strings.TrimSpace(file.Content) != "" {
			content := strings.TrimSpace(file.Content)
			if len(content) > 3000 {
				content = repoWikiTruncateUTF8(content, 3000) + "\n\n..."
			}
			return content
		}
	}
	return ""
}

func repoWikiStack(snapshot repoWikiSnapshot) []string {
	has := func(name string) bool {
		for _, file := range snapshot.Files {
			if strings.EqualFold(path.Base(file.Path), name) {
				return true
			}
		}
		return false
	}
	stack := []string{}
	if has("go.mod") {
		stack = append(stack, "Go（go.mod）")
	}
	if has("package.json") {
		stack = append(stack, "Node.js / JavaScript 或 TypeScript（package.json）")
	}
	if has("Cargo.toml") {
		stack = append(stack, "Rust（Cargo.toml）")
	}
	if has("pyproject.toml") || has("requirements.txt") {
		stack = append(stack, "Python")
	}
	if has("CMakeLists.txt") {
		stack = append(stack, "C/C++（CMake）")
	}
	hasReact := false
	hasVue := false
	for _, file := range snapshot.Files {
		name := strings.ToLower(file.Path)
		if strings.HasSuffix(name, ".tsx") || strings.HasSuffix(name, ".jsx") {
			hasReact = true
		}
		if strings.HasSuffix(name, ".vue") {
			hasVue = true
		}
	}
	if hasReact {
		stack = append(stack, "React 前端")
	}
	if hasVue {
		stack = append(stack, "Vue 前端")
	}
	return stack
}

func repoWikiModelPayload(snapshot repoWikiSnapshot) ([]byte, error) {
	files := append([]repoWikiSnapshotFile(nil), snapshot.Files...)
	sortRepoWikiSnapshotFiles(files)
	truncated := snapshot.Truncated || len(files) > repoWikiPromptMaxFiles
	if len(files) > repoWikiPromptMaxFiles {
		files = files[:repoWikiPromptMaxFiles]
	}
	type promptFile struct {
		Path      string `json:"path"`
		Size      int64  `json:"size,omitempty"`
		Content   string `json:"content,omitempty"`
		Truncated bool   `json:"truncated,omitempty"`
	}
	out := make([]promptFile, 0, len(files))
	used := 0
	for i, file := range files {
		item := promptFile{Path: file.Path, Size: file.Size}
		if i < repoWikiPromptContentFiles && strings.TrimSpace(file.Content) != "" && used < repoWikiPromptContentBudget {
			content := file.Content
			limit := repoWikiPromptContentBytes
			if remaining := repoWikiPromptContentBudget - used; limit > remaining {
				limit = remaining
			}
			if len(content) > limit {
				content = repoWikiTruncateUTF8(content, limit)
				item.Truncated = true
			}
			item.Content = content
			used += len(item.Content)
		}
		out = append(out, item)
	}
	return json.Marshal(struct {
		RootName  string       `json:"root_name"`
		Files     []promptFile `json:"files"`
		Truncated bool         `json:"truncated"`
	}{RootName: snapshot.RootName, Files: out, Truncated: truncated})
}

func repoWikiTruncateUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	if utf8.ValidString(value) {
		return value
	}
	// User-edited pages can contain invalid bytes; rescanning the whole tail
	// after every removed byte makes that case quadratic.
	for i := 0; i < len(value); {
		_, size := utf8.DecodeRuneInString(value[i:])
		if size == 1 && value[i] >= utf8.RuneSelf {
			return value[:i]
		}
		i += size
	}
	return value
}

func repoWikiRequiredPage(name string) bool {
	for _, required := range repoWikiRequiredPages {
		if name == required {
			return true
		}
	}
	return false
}

func repoWikiDisplayName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == string(filepathSeparator) {
		return "Repo Wiki"
	}
	return name
}

func repoWikiAnchor(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSpace(r) || r == '-' || r == '_' {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimSpace(value)))
	return strings.Join(strings.Fields(value), "-")
}

const filepathSeparator = "/"
