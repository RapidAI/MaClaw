// Dev-only preview for the bots-tab top-header cluster (群聊 + 故障报告).
// Never loaded by the product app or build; open `top-header-preview.html`
// via vite dev. Same pattern as desktopBotPreview: shim the Wails globals so
// the generated bindings resolve without a live backend, poke the
// desktopBotHeaderBridge the way DesktopBotWorkspace would, and record
// window-control calls so browser automation can assert that double-clicks
// on the cluster do not toggle maximize.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { MainTopHeader } from '../components/layout/MainTopHeader'
import { noteDesktopBotRooms } from '../components/bots/desktopBotHeaderBridge'

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(undefined),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const recorder = window as unknown as { __maximizeCalls?: number; __hideCalls?: number; __roomsOpens?: number }
recorder.__maximizeCalls = 0
recorder.__hideCalls = 0
recorder.__roomsOpens = 0

const root = document.getElementById('root')!
root.setAttribute('data-ai-theme', 'light')

// Register like a workspace with a selected bot + rooms feature on.
noteDesktopBotRooms({ visible: true, open: () => { recorder.__roomsOpens = (recorder.__roomsOpens || 0) + 1 } })

createRoot(root).render(
    <div id="App" data-ai-theme="light">
        <MainTopHeader
            navTab="bots"
            lang="zh-Hans"
            t={(key) => key}
            activeTool="codex"
            switchTool={() => {}}
            handleAddNewProject={() => {}}
            setRefreshStatus={() => {}}
            setTutorialContent={() => {}}
            setRefreshKey={() => {}}
            setShowModelSettings={() => {}}
            setSelectedSkillsToInstall={() => {}}
            setShowInstallSkillModal={() => {}}
            handleWindowHide={() => { recorder.__hideCalls = (recorder.__hideCalls || 0) + 1 }}
            handleWindowMaximizeToggle={() => { recorder.__maximizeCalls = (recorder.__maximizeCalls || 0) + 1 }}
            windowMaximized={false}
        />
    </div>,
)
