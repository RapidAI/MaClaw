import React from 'react'
import { installFrontendIssueReporting } from './frontendIssueReport'
import {createRoot} from 'react-dom/client'
import './style.css'
import './App.css'
import { readFileCompanionBootFlag, applyCompanionBootTheme, publishStoredUIAppearance } from './components/filecompanion/fileCompanionBootFlag'
import { readSkydiveWorkBootFlag } from './components/skydive/skydiveWorkBootFlag'
import { readSkydiveTextInputBootFlag } from './components/skydive/skydiveTextInputBootFlag'
import { readSkydiveLabelBootFlag } from './components/skydive/skydiveLabelBootFlag'
import { readSkydivePaintBootFlag } from './components/skydive/skydivePaintBootFlag'
import { applyHostPlatformAttributes } from './utils/hostPlatform'
import { DialogProvider } from './components/CustomDialog'
import { ToastProvider } from './components/Toast'
import { KnowledgeImportProvider } from './components/settings/KnowledgeImportContext'
import { installWindowDragHandler } from './utils/windowDrag'
import { hideBootSplash } from './components/startup/hideBootSplash'
import { installPerfReporting } from './perfReporting'
import { normalizeLang } from './i18n/langNormalize'

const loadApp = () => import('./App')
const App = React.lazy(loadApp)
const FileCompanionWindow = React.lazy(() => import('./components/filecompanion/FileCompanionWindow'))
const SkydiveWorkWindow = React.lazy(() => import('./components/skydive/SkydiveWorkWindow'))
const SkydiveTextInputWindow = React.lazy(() => import('./components/skydive/SkydiveTextInputWindow'))
const SkydiveLabelWindow = React.lazy(() => import('./components/skydive/SkydiveLabelWindow'))
const SkydivePaintCanvas = React.lazy(() => import('./components/skydive/SkydivePaintCanvas'))
const RemoteMonitorPopoutWindow = React.lazy(() => import('./components/pages/RemoteMonitorPopoutWindow'))
const isFileCompanionWindow = readFileCompanionBootFlag()
// The Skydive work card shares the bundle; its boot flag picks the compact
// always-on-top surface instead of the workbench.
const isSkydiveWorkWindow = readSkydiveWorkBootFlag()
const isSkydiveTextInputWindow = readSkydiveTextInputBootFlag()
const isSkydiveLabelWindow = readSkydiveLabelBootFlag()
const isSkydivePaintWindow = readSkydivePaintBootFlag()
const isRCPopoutWindow = (() => {
    try {
        return new URLSearchParams(window.location.search).has('rc_popout_stream')
    } catch {
        return false
    }
})()
const isAuxiliaryWindow = isFileCompanionWindow || isSkydiveWorkWindow || isSkydiveTextInputWindow || isSkydiveLabelWindow || isSkydivePaintWindow || isRCPopoutWindow
// Warm the two main-window chunks in parallel to eliminate the serial
// main -> App -> AIAssistantPanel dynamic import waterfall.
if (!isAuxiliaryWindow) {
    void loadApp().catch(() => {})
    void import('./components/ai/AIAssistantPanel').catch(() => {})
}
// macOS windows use native AppKit traffic lights; stamp the host before any
// React paint so CSS can hide the Windows-style caption buttons and reserve
// the traffic-light gutter in every top bar.
applyHostPlatformAttributes()
// The lazy companion window is behind a loading shell. Stamp the theme first
// so that shell inherits dark tokens instead of light text on a dark page.
// Auxiliary windows take the localStorage-only theme path (the Go middleware
// mirrors the stored choice into localStorage before this runs), so their
// boot publishes no config write of its own. The main window publishes the
// same stored choice now, before its own bundle loads, so a companion opened
// during that gap does not keep the previous file.
if (isAuxiliaryWindow) applyCompanionBootTheme()
else publishStoredUIAppearance()

installWindowDragHandler()
// PDF mermaid rasterization is only needed in the main window when Go asks for
// a diagram PNG. Skip auxiliary windows so they do not even fetch the listener.
if (!isAuxiliaryWindow) {
    void import('./components/ai/mermaidPdfRaster')
        .then(({ installMermaidPdfRaster }) => installMermaidPdfRaster())
        .catch(() => { /* diagram raster stays unavailable; Go keeps fence source */ })
}
// Install before the first render so the paint observer is buffered and the
// first contentful paint is not missed. Auxiliary windows (companion,
// skydive card) tag their milestones so the backend never treats them as
// main-window startup readiness.
installPerfReporting({ companionWindow: isAuxiliaryWindow })
try { void fetch('/maclaw-boot/ping?stage=react'); } catch { /* WebView may not have fetch during tests */ }

// Cancel the browser default for external file drags as early as possible.
// WebView2 navigates the whole webview to the dropped file whenever a drop
// lands outside a handler that calls preventDefault(); component dropzones
// (cloud drive, AI composer, ...) handle their own drops, this guard only
// protects the rest of the window. Listeners do NOT stopPropagation, so all
// component-level drag handlers still run first.
const maclawIsFileDrag = (e: DragEvent) => Array.from(e.dataTransfer?.types || []).includes('Files')
window.addEventListener('dragover', (e) => { if (maclawIsFileDrag(e)) e.preventDefault() })
window.addEventListener('drop', (e) => { if (maclawIsFileDrag(e)) e.preventDefault() })

function getStartupLang() {
    return normalizeLang(document.documentElement.lang || navigator.language || 'en')
}

function localizeStartupText(en: string, zhHans: string, zhHant: string = zhHans) {
    const lang = getStartupLang()
    if (lang === 'zh-Hans') return zhHans
    if (lang === 'zh-Hant') return zhHant
    if (lang === 'mn') {
        if (en === 'Startup error') return 'Эхлүүлэх алдаа'
        if (en === 'Loading…') return 'Ачаалж байна…'
        return en
    }
    return en
}

let startupErrorShown = false

function renderStartupError(error: unknown) {
    if (startupErrorShown) return  // idempotent — avoid double-render on re-entrant calls
    startupErrorShown = true
    hideBootSplash()
    const container = document.getElementById('root')
    if (!container) return
    const message = error instanceof Error ? `${error.name}: ${error.message}` : String(error)
    const errorView = (
        <div style={{ fontFamily: 'Arial, sans-serif', padding: 24, color: 'var(--theme-text-primary, #111827)', background: 'var(--theme-surface, #ffffff)', minHeight: '100%', boxSizing: 'border-box' }}>
            <h2 style={{ margin: '0 0 12px', color: 'var(--theme-danger, #dc2626)' }}>{localizeStartupText('Startup error', '启动错误', '啟動錯誤')}</h2>
            <pre style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word', background: 'var(--theme-surface-muted, #f9fafb)', border: '1px solid var(--theme-border, #e5e7eb)', borderRadius: 8, padding: 12 }}>{message}</pre>
        </div>
    )
    if (appRoot) {
        try {
            appRoot.render(errorView)
        } catch {
            // React root itself is corrupted — fall back to raw text.
            container.textContent = message
        }
        return
    }
    container.textContent = message
}

const container = document.getElementById('root')

if (!container) {
    throw new Error('Missing #root container')
}

let appRoot: ReturnType<typeof createRoot> | null = createRoot(container, {
    // React 18 reports errors that don't crash the tree here (e.g. hydration
    // mismatches, recoverable errors in Suspense boundaries).  Log them to
    // console rather than crashing.
    onRecoverableError(error, errorInfo) {
        console.error('[react] Recoverable error:', error, errorInfo)
    },
})

// Tracks whether the initial render() call completed without synchronous
// failure.  Note: React 18 createRoot.render() is asynchronous — component-
// level errors propagate via reportError / window.error, not as a synchronous
// throw from render().  This flag is set immediately after render() returns,
// meaning it guards only against infrastructure-level failures (missing
// container, broken JSX transform, etc.).
let renderScheduled = false

// The static splash in index.html owns the very first paint. Once React has
// been scheduled, hand off to the React startup or lazy-loading surface after
// the next compositor frame so the static layer never reveals a blank window.
function scheduleBootSplashHandoff() {
    const remove = () => hideBootSplash()
    if (typeof window.requestAnimationFrame === 'function') {
        window.requestAnimationFrame(() => window.requestAnimationFrame(remove))
    } else {
        setTimeout(remove, 0)
    }
}

function renderApp() {
    if (!appRoot) {
        renderStartupError(new Error('React root is missing'))
        return
    }
    try {
        console.log('[startup-trace] main.tsx: scheduling React render')
        appRoot.render(
            <React.StrictMode>
                <ToastProvider>
                    <KnowledgeImportProvider>
                        <DialogProvider>
                            <React.Suspense fallback={
                                <div className="app-loading-shell" aria-busy="true">
                                    <div className="app-loading-card">
                                        <p className="app-loading-status" role="status">
                                            {localizeStartupText('Loading…', '正在加载…', '正在載入…')}
                                        </p>
                                    </div>
                                </div>
                            }>
                                {isFileCompanionWindow
                                    ? <FileCompanionWindow />
                                    : isRCPopoutWindow ? <RemoteMonitorPopoutWindow />
                                    : isSkydiveTextInputWindow ? <SkydiveTextInputWindow />
                                    : isSkydiveLabelWindow ? <SkydiveLabelWindow />
                                    : isSkydivePaintWindow ? <SkydivePaintCanvas />
                                    : isSkydiveWorkWindow ? <SkydiveWorkWindow /> : <App />}
                            </React.Suspense>
                        </DialogProvider>
                    </KnowledgeImportProvider>
                </ToastProvider>
            </React.StrictMode>
        )
        renderScheduled = true
        scheduleBootSplashHandoff()
        console.log('[startup-trace] main.tsx: render scheduled OK')
    } catch (error) {
        console.error('Failed to schedule initial render', error)
        renderStartupError(error)
    }
}

// The companion reader keeps highlights and its typed-question history in
// SQLite. Hydrate the synchronous mirror before the first render so the reader
// never paints without them. Only the companion window renders that reader, so
// the main window skips the read and renders synchronously without a 2s timer.
if (isFileCompanionWindow) {
    let timerId: number | undefined
    const companionReaderState = import('./components/filecompanion/companionReaderState')
        .then((m) => m.hydrateCompanionReaderState())
    void Promise.race([
        companionReaderState,
        new Promise<void>((resolve) => { timerId = window.setTimeout(resolve, 2000) }),
    ])
        .catch((error) => {
            console.warn('[companion-reader] state hydration failed', error)
        })
        .finally(() => {
            if (timerId !== undefined) window.clearTimeout(timerId)
            renderApp()
        })
} else {
    renderApp()
}

installFrontendIssueReporting()

window.addEventListener('error', (event) => {
    if (!renderScheduled) {
        // Render was never scheduled — show the startup error page.
        console.error('[startup] Unhandled error before render:', event.error || event.message)
        renderStartupError(event.error || event.message)
    } else {
        // App is running.  Do NOT replace the React tree — that would destroy
        // all context providers (DialogProvider, ToastProvider, etc.) and cause
        // cascading "must be used within Provider" errors + white screen.
        // React's own Suspense/ErrorBoundary propagation handles component
        // failures; we just log here for diagnostics.
        console.error('[runtime] Unhandled error:', event.error || event.message)
    }
})

window.addEventListener('unhandledrejection', (event) => {
    // Catches lazy-chunk import() failures and async errors.
    // Same principle: never nuke the React tree after it's running.
    if (!renderScheduled) {
        console.error('[startup] Unhandled rejection before render:', event.reason)
        renderStartupError(event.reason)
    } else {
        console.error('[runtime] Unhandled rejection:', event.reason)
    }
})
