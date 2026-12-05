package guiapp

import (
	"net/http"
	"strings"
)

// desktopEnvViewerPage reports whether the path asks for the viewer page
// instead of the picture itself. Both names answer the same page: a hub
// before the viewer page existed published the other one.
func desktopEnvViewerPage(urlPath string) bool {
	return strings.HasSuffix(urlPath, "vnc.html") || strings.HasSuffix(urlPath, "view.html")
}

// writeDesktopEnvViewer serves a viewer page. The page asks for the
// picture by a relative path, so the same page works on the machine and
// behind the hub proxy, which keeps the directory.
func writeDesktopEnvViewer(w http.ResponseWriter, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(page))
}

// desktopEnvHostViewerHTML is the page a person watches their own computer
// through. The picture is a PNG snapshot of the screen, so the page shows
// it scaled to the window. It asks for one picture per load: the hub hands
// out a new address on every watch, and the new address reloads this page.
func desktopEnvHostViewerHTML() string {
	return `<!doctype html>
<html lang="zh"><head><meta charset="utf-8"><title>电脑画面</title>
<style>html,body{margin:0;height:100%;background:#111;color:#eee}body{display:flex;align-items:center;justify-content:center}img{max-width:100%;max-height:100%;object-fit:contain}</style>
</head><body><img id="frame" alt="电脑画面"><script>
document.getElementById('frame').src='frame.png?ts='+Date.now();
</script></body></html>`
}
