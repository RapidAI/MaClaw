package httpapi

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/httpgzip"
)

// staticContentCache memoizes brand-processed admin static responses
// (index.html and JS bundles) so repeat requests skip disk reads and string
// replacement. Failed reads are not cached.
type staticContentCache struct {
	mu          sync.Mutex
	index       []byte
	indexLoaded bool
	files       map[string][]byte
}

func newStaticContentCache() *staticContentCache {
	return &staticContentCache{files: map[string][]byte{}}
}

func (c *staticContentCache) adminIndex(indexPath, brandName string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.indexLoaded {
		return c.index, true
	}
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, false
	}
	html := string(data)
	// Inject brand name as a runtime JS variable instead of string-replacing
	// inside admin.js. This avoids the fragile escapeInlineScript path that
	// causes "Unexpected end of input" when the 107KB admin.js is inlined.
	if brandName != "" && brandName != "MaClaw" {
		html = strings.ReplaceAll(html, "MaClaw", brandName)
		brandInjection := `<script>window.__MACLAW_BRAND__=` + strconv.Quote(brandName) + `;</script>`
		if idx := strings.Index(html, "<script"); idx >= 0 {
			html = html[:idx] + brandInjection + "\n" + html[idx:]
		}
	}
	c.index = []byte(html)
	c.indexLoaded = true
	return c.index, true
}

func (c *staticContentCache) brandedJS(path, brandName string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if data, ok := c.files[path]; ok {
		return data, true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	replaced := []byte(strings.ReplaceAll(string(data), "MaClaw", brandName))
	c.files[path] = replaced
	return replaced, true
}

func registerSharedStaticAssets(mux *http.ServeMux, staticDir string) {
	staticDir = resolveStaticDir(staticDir)
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}
	cssPath := filepath.Join(staticDir, "pro-ui.css")
	mux.HandleFunc("GET /pro-ui.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		httpgzip.ServeFile(w, r, cssPath)
	})
}

func registerAdminStaticRoutes(mux *http.ServeMux, staticDir string, routePrefix string) {
	staticDir = resolveStaticDir(staticDir)
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}
	if routePrefix == "" {
		routePrefix = "/admin"
	}
	if !strings.HasPrefix(routePrefix, "/") {
		routePrefix = "/" + routePrefix
	}
	routePrefix = strings.TrimRight(routePrefix, "/")

	brandName := brand.Current().DisplayName
	cache := newStaticContentCache()

	serve := func(w http.ResponseWriter, r *http.Request) {
		// The admin console's role-based navigation is client-side. Never allow a
		// shared intermediary cache to serve an older JavaScript bundle after an
		// authorization UI change: doing so can temporarily expose tenant-only
		// navigation to a global administrator. The existing no-store policy for
		// JS/CSS must also apply to HEAD responses, which net/http dispatches to
		// the matching GET route.
		if r.Method == http.MethodHead {
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		}
		relPath := strings.TrimPrefix(r.URL.Path, routePrefix)
		relPath = strings.TrimPrefix(relPath, "/")

		if relPath != "" {
			candidate := filepath.Join(staticDir, filepath.FromSlash(relPath))
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				ext := strings.ToLower(filepath.Ext(relPath))
				if ext == ".js" || ext == ".css" {
					w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
				}
				if ext == ".js" && brandName != "" && brandName != "MaClaw" {
					data, ok := cache.brandedJS(candidate, brandName)
					if !ok {
						http.NotFound(w, r)
						return
					}
					w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
					_, _ = w.Write(data)
					return
				}
				httpgzip.ServeFile(w, r, candidate)
				return
			}
			ext := strings.ToLower(filepath.Ext(relPath))
			if staticAssetExtensions[ext] {
				http.NotFound(w, r)
				return
			}
		}

		indexPath := filepath.Join(staticDir, "index.html")
		htmlData, ok := cache.adminIndex(indexPath, brandName)
		if !ok {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		_, _ = w.Write(htmlData)
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		mux.HandleFunc(method+" "+routePrefix, serve)
		mux.HandleFunc(method+" "+routePrefix+"/{rest...}", serve)
	}
}

// registerHomeStaticRoutes serves the public default landing page at the site
// root "/". It is a single self-contained index.html (inline CSS/JS, no local
// assets) so only the exact root path is handled; everything else keeps
// matching its own API/static route or falls through to 404. Brand name is
// injected the same way as the admin console so rebranded builds stay
// consistent.
func registerHomeStaticRoutes(mux *http.ServeMux, staticDir string, routePrefix string) {
	staticDir = resolveStaticDir(staticDir)
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}
	indexPath := filepath.Join(staticDir, "index.html")
	brandName := brand.Current().DisplayName

	serve := func(w http.ResponseWriter, r *http.Request) {
		// GET / is a method catch-all in Go 1.22's ServeMux, so only serve the
		// landing page at the exact root path; everything else keeps its own
		// specific route or falls through to a real 404 (we must not mask API
		// 404s with the home page).
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		data, err := os.ReadFile(indexPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		html := string(data)
		if brandName != "" && brandName != "MaClaw" {
			html = strings.ReplaceAll(html, "MaClaw", brandName)
		}
		_, _ = w.Write([]byte(html))
	}

	// Register the methodless "/" catch-all. A method-qualified "GET /"
	// conflicts with existing methodless subtree patterns such as
	// "/api/a2a/consultations/" (Go 1.22 mux panics on that conflict), while
	// the methodless "/" is the legitimate fallback and lets more specific
	// routes win. The exact-path guard below keeps 404 semantics for any
	// path other than "/".
	mux.HandleFunc("/", serve)
}

func escapeInlineScript(js string) string {
	var out strings.Builder
	searchStart := 0
	for {
		idx := strings.Index(strings.ToLower(js[searchStart:]), "</script")
		if idx < 0 {
			out.WriteString(js[searchStart:])
			return out.String()
		}
		idx += searchStart
		out.WriteString(js[searchStart:idx])
		out.WriteString("<\\/script")
		searchStart = idx + len("</script")
	}
}

func registerBindStaticRoutes(mux *http.ServeMux, staticDir string, routePrefix string) {
	staticDir = resolveStaticDir(staticDir)
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}
	if routePrefix == "" {
		routePrefix = "/bind"
	}
	if !strings.HasPrefix(routePrefix, "/") {
		routePrefix = "/" + routePrefix
	}
	routePrefix = strings.TrimRight(routePrefix, "/")
	indexPath := filepath.Join(staticDir, "index.html")

	allowIframe := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Frame-Options", "ALLOWALL")
			w.Header().Set("Content-Security-Policy", "frame-ancestors *")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			next(w, r)
		}
	}

	mux.HandleFunc("GET "+routePrefix, allowIframe(func(w http.ResponseWriter, r *http.Request) {
		serveStaticIndexFallback(w, r, staticDir, indexPath, routePrefix)
	}))
	mux.HandleFunc("GET "+routePrefix+"/{rest...}", allowIframe(func(w http.ResponseWriter, r *http.Request) {
		serveStaticIndexFallback(w, r, staticDir, indexPath, routePrefix)
	}))
}

func registerGetCreditsStaticRoutes(mux *http.ServeMux, staticDir string, routePrefix string) {
	staticDir = resolveStaticDir(staticDir)
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}
	if routePrefix == "" {
		routePrefix = "/get-credits"
	}
	if !strings.HasPrefix(routePrefix, "/") {
		routePrefix = "/" + routePrefix
	}
	routePrefix = strings.TrimRight(routePrefix, "/")
	indexPath := filepath.Join(staticDir, "index.html")

	mux.HandleFunc("GET "+routePrefix, func(w http.ResponseWriter, r *http.Request) {
		serveStaticIndexFallback(w, r, staticDir, indexPath, routePrefix)
	})
	mux.HandleFunc("GET "+routePrefix+"/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		serveStaticIndexFallback(w, r, staticDir, indexPath, routePrefix)
	})
}

func registerCardStoreStaticRoutes(mux *http.ServeMux, staticDir string, routePrefix string) {
	staticDir = resolveStaticDir(staticDir)
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}
	if routePrefix == "" {
		routePrefix = "/card_store"
	}
	if !strings.HasPrefix(routePrefix, "/") {
		routePrefix = "/" + routePrefix
	}
	routePrefix = strings.TrimRight(routePrefix, "/")
	indexPath := filepath.Join(staticDir, "index.html")

	mux.HandleFunc("GET "+routePrefix, func(w http.ResponseWriter, r *http.Request) {
		serveStaticIndexFallback(w, r, staticDir, indexPath, routePrefix)
	})
	mux.HandleFunc("GET "+routePrefix+"/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		serveStaticIndexFallback(w, r, staticDir, indexPath, routePrefix)
	})
}

func registerStaticRoutes(mux *http.ServeMux, staticDir string, routePrefix string) {
	staticDir = resolveStaticDir(staticDir)
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}

	if routePrefix == "" {
		routePrefix = "/app"
	}
	if !strings.HasPrefix(routePrefix, "/") {
		routePrefix = "/" + routePrefix
	}
	routePrefix = strings.TrimRight(routePrefix, "/")
	indexPath := filepath.Join(staticDir, "index.html")

	serve := func(w http.ResponseWriter, r *http.Request) {
		if routePrefix == "/connector" {
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'; script-src 'self'; style-src 'self'")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
		}
		serveStaticIndexFallback(w, r, staticDir, indexPath, routePrefix)
	}
	mux.HandleFunc("GET "+routePrefix, serve)
	mux.HandleFunc("GET "+routePrefix+"/{rest...}", serve)
}

func resolveStaticDir(staticDir string) string {
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return ""
	}
	if filepath.IsAbs(staticDir) {
		if dirExists(staticDir) {
			return filepath.Clean(staticDir)
		}
		return filepath.Clean(staticDir)
	}

	baseDirs := []string{"."}
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		baseDirs = append(baseDirs, exeDir, filepath.Join(exeDir, ".."), filepath.Join(exeDir, "..", ".."))
	}
	return resolveStaticDirFromBases(staticDir, baseDirs)
}

func resolveStaticDirFromBases(staticDir string, baseDirs []string) string {
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return ""
	}
	if filepath.IsAbs(staticDir) {
		return filepath.Clean(staticDir)
	}

	seen := map[string]struct{}{}
	for _, baseDir := range baseDirs {
		baseDir = strings.TrimSpace(baseDir)
		if baseDir == "" {
			continue
		}
		candidate := filepath.Clean(filepath.Join(baseDir, staticDir))
		if _, ok := seen[candidate]; ok {
			continue
		}
		seen[candidate] = struct{}{}
		if dirExists(candidate) {
			return candidate
		}
	}
	return filepath.Clean(staticDir)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

var staticAssetExtensions = map[string]bool{
	".js": true, ".mjs": true, ".css": true, ".map": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true, ".ico": true, ".webp": true,
	".woff": true, ".woff2": true, ".ttf": true, ".eot": true, ".otf": true,
	".json": true, ".xml": true, ".txt": true, ".webmanifest": true,
	".wasm": true, ".mp4": true, ".webm": true, ".mp3": true, ".ogg": true, ".pdf": true,
}

func serveStaticIndexFallback(w http.ResponseWriter, r *http.Request, staticDir string, indexPath string, routePrefix string) {
	relPath := strings.TrimPrefix(r.URL.Path, routePrefix)
	relPath = strings.TrimPrefix(relPath, "/")
	if relPath == "" {
		relPath = "index.html"
	}

	candidate := filepath.Join(staticDir, filepath.FromSlash(relPath))
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		if strings.ToLower(filepath.Ext(relPath)) == ".html" || relPath == "index.html" {
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		}
		httpgzip.ServeFile(w, r, candidate)
		return
	}

	ext := strings.ToLower(filepath.Ext(relPath))
	if staticAssetExtensions[ext] {
		http.NotFound(w, r)
		return
	}

	if _, err := os.Stat(indexPath); err == nil {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		httpgzip.ServeFile(w, r, indexPath)
		return
	}

	http.NotFound(w, r)
}
