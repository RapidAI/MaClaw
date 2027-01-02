package httpapi

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/plugin/spec"
)

// hubPublicDoc is one plain-text runbook published under /docs/.
// Path is registered for both the bare name and the .md name.
// The visible title is the file's first heading, not a second copy.
type hubPublicDoc struct {
	Path    string
	Summary string
	Body    []byte
}

func (d hubPublicDoc) Title() string {
	return plainDocTitle(d.Body)
}

func plainDocTitle(body []byte) string {
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	line, _, _ := bytes.Cut(body, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	const mark = "# "
	if !bytes.HasPrefix(line, []byte(mark)) {
		return ""
	}
	return strings.TrimSpace(string(line[len(mark):]))
}

// publicDocs is the only list. The directory page and the routes both use it.
var publicDocs = []hubPublicDoc{
	{
		Path:    "/docs/hub-install",
		Summary: "在 Linux 上编译并启动 Hub，写好管理员，并向 Hub Center 注册。",
		Body:    hubInstallDoc,
	},
	{
		Path:    "/docs/botnode",
		Summary: "节点与桌面服务的安装运行手册。Bot 节点用注册码注册到指定 Hub 的租户，私有走内网隧道，公网另填对外地址，可选同时安装 MaClawSrv，安卓 bot 另配内核 binderfs。macOS（iDroid）只在 ARM64 Linux、内核不低于 5.13 且支持 LSE、镜像 maclaw-macos:1 就绪时报告 supported=true；x86_64 服务器不支持。每 Bot 建议 6–9 GB 内存，磁盘约 25 GB 共享只读 rootfs-base 加每 Bot overlayfs。DESKTOPD_MACOS_ROOT 是宿主机共享根，默认为 /opt/idroid，只读挂到容器内 /opt/idroid-shared，不要把环境变量设成容器挂载点。共享 rootfs-base/{root,firmware} 未就绪时容器内完成固件下载和 fwprep 后原子写入 ready 标记，就绪后只读挂载。第一部分自装内网桌面由桌面客户端发起（原 /docs/self-desktopd，已合并到本页），只装 desktopd 或连 MaClawSrv 一起装，不安装 botnode。",
		Body:    botnodeDoc,
	},
	{
		Path:    "/docs/maclawsrv_only",
		Summary: "安装 MaClawSrv 和到 Hub 的隧道，让云端任务跑在这台机器上。不安装桌面。",
		Body:    maclawsrvOnlyDoc,
	},
	{
		Path:    pluginSpecDocPath,
		Summary: "编写 go_module 插件：目录、plugin.yaml、stdio 协议、权限、已签名源码包，以及 GUI 旁边的 plugintest。",
		Body:    spec.Markdown,
	},
}

// pluginSpecDocPath is the public authoring document. registerPluginSpec
// serves it so the bytes stay the single embed in corelib/plugin/spec.
const pluginSpecDocPath = "/docs/maclaw_plugin"

// registerPluginSpec publishes the authoring spec with no login.
// GET /docs/maclaw_plugin and GET /docs/maclaw_plugin.md are the same bytes.
func registerPluginSpec(mux *http.ServeMux) {
	registerPlainDoc(mux, pluginSpecDocPath, spec.Markdown)
}

func publicDocPathOK(path string) bool {
	rest, ok := strings.CutPrefix(path, "/docs/")
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return false
	}
	for i, r := range rest {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case (r == '-' || r == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}

func validatePublicDocs(docs []hubPublicDoc) error {
	seen := make(map[string]struct{}, len(docs))
	for _, doc := range docs {
		if !publicDocPathOK(doc.Path) {
			return fmt.Errorf("public doc path %q must be a single /docs/ slug", doc.Path)
		}
		if _, ok := seen[doc.Path]; ok {
			return fmt.Errorf("duplicate public doc %s", doc.Path)
		}
		seen[doc.Path] = struct{}{}
		if strings.TrimSpace(doc.Summary) == "" || doc.Title() == "" || len(doc.Body) == 0 {
			return fmt.Errorf("public doc %s is incomplete", doc.Path)
		}
	}
	return nil
}

func writePlainDoc(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}

func registerPlainDoc(mux *http.ServeMux, path string, body []byte) {
	serve := func(w http.ResponseWriter, r *http.Request) {
		writePlainDoc(w, body)
	}
	mux.HandleFunc("GET "+path, serve)
	mux.HandleFunc("GET "+path+".md", serve)
}

var docsIndexTmpl = template.Must(template.New("docs").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>文档</title>
<link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Crect width='32' height='32' rx='7' fill='%231d4ed8'/%3E%3Cpath d='M9 22V10h3l5 8 5-8h3v12h-3v-7l-4 6h-2l-4-6v7z' fill='white'/%3E%3C/svg%3E">
<style>
  :root { --ink:#0f172a; --muted:#5b6478; --line:#e7e9f2; --brand:#1d4ed8; --bg:#f7f8fc; }
  * { box-sizing: border-box; }
  body { margin: 0; background: var(--bg); color: var(--ink);
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif;
    line-height: 1.6; }
  main { max-width: 760px; margin: 0 auto; padding: 40px 22px 64px; }
  .back { color: var(--muted); font-size: 14px; text-decoration: none; }
  .back:hover { color: var(--brand); }
  h1 { font-size: 32px; margin: 18px 0 8px; letter-spacing: -.3px; }
  .lede { color: var(--muted); margin: 0 0 28px; }
  ul { list-style: none; margin: 0; padding: 0; display: grid; gap: 12px; }
  li.card { position: relative; background: #fff; border: 1px solid var(--line); border-radius: 14px; padding: 18px 20px; }
  li.card:hover { border-color: #bfdbfe; }
  li.card:focus-within { outline: 2px solid var(--brand); outline-offset: 2px; }
  h2 { font-size: 18px; margin: 0 0 6px; }
  h2 a { color: var(--brand); text-decoration: none; }
  h2 a::after { content: ""; position: absolute; inset: 0; }
  li.card:hover h2 a { text-decoration: underline; }
  h2 a:focus-visible { outline: none; }
  p { margin: 8px 0 0; color: #334155; }
  code { position: relative; z-index: 1; display: inline-block; margin-top: 8px; cursor: text;
    font-family: ui-monospace, "Cascadia Code", Consolas, monospace;
    font-size: 13px; color: var(--ink); background: #f1f5f9; padding: 2px 6px; border-radius: 6px; user-select: all; }
</style>
</head>
<body>
<main>
  <a class="back" href="/">首页</a>
  <h1>文档</h1>
  <p class="lede">公开的安装说明。点开是纯文本，安装用的 AI 读到的是同一份。地址末尾加上 .md 也是同一份。</p>
  <ul>
  {{range .}}
    <li class="card"><h2><a href="{{.Path}}">{{.Title}}</a></h2><p>{{.Summary}}</p><code>{{.Path}}</code></li>
  {{end}}
  </ul>
</main>
</body>
</html>
`))

// The directory never changes at runtime, so render it once.
var docsIndexHTML = func() []byte {
	if err := validatePublicDocs(publicDocs); err != nil {
		panic(err)
	}
	var buf bytes.Buffer
	if err := docsIndexTmpl.Execute(&buf, publicDocs); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

func serveDocsIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/docs" && r.URL.Path != "/docs/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(docsIndexHTML)
}

// registerPublicDocs publishes the directory and every runbook it lists.
func registerPublicDocs(mux *http.ServeMux) {
	for _, doc := range publicDocs {
		if doc.Path == pluginSpecDocPath {
			continue
		}
		registerPlainDoc(mux, doc.Path, doc.Body)
	}
	registerPluginSpec(mux)
	registerLegacySelfDesktopdDoc(mux)
	registerRDPRelayDoc(mux)
	mux.HandleFunc("GET /docs/{$}", serveDocsIndex)
	mux.HandleFunc("GET /docs", serveDocsIndex)
}
