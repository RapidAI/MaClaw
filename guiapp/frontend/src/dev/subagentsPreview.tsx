// Dev-only preview for the coding-subagent chip (子代理): the popover over
// the checklist-bar mount and the standalone mount, with the popovers forced
// open so the geometry is screenshot-able. Never loaded by the product app or
// build; open `subagents-preview.html` via vite dev, `?theme=dark` for the
// dark scheme, `?wide=0` for a narrow column. Same shim-and-real-components
// pattern as planConfirmationPreview.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { darkTheme, lightTheme, type Theme } from '../components/ai/aiAssistantPanelTheme'
import { buildCodingBannerChrome, type CodingStepStatus } from '../components/ai/CodingWorkbenchControlPanel'
import { CodingAgentPlanChecklist } from '../components/ai/CodingAgentPlanChecklist'
import { CodingSubAgentsChip } from '../components/ai/CodingSubAgentsChip'

interface MockChild {
    child_task_id: string
    work?: string
    status: string
    started_at?: string
    finished_at?: string
    summary?: string
    steps?: Array<{ kind: string; label: string; ok: boolean; seq?: number }>
    files_read?: string[]
    files_modified?: string[]
    files_created?: string[]
    search_count?: number
    command_count?: number
    read_count?: number
}

const minutesAgo = (minutes: number): string => new Date(Date.now() - minutes * 60_000).toISOString()

// The reported session: ONE finished child — the case where the collapsed and
// expanded lists are identical and every control used to read as dead.
const singleChild: MockChild[] = [
    {
        child_task_id: 'explore-1',
        work: 'Find the current Linux desktop UI implementation',
        status: 'completed',
        started_at: minutesAgo(11),
        finished_at: minutesAgo(5.6),
        summary: '定位 xfwm4/plank/window_list 的实现与测试。',
        read_count: 6,
    },
]

// A busy session: running + collapsed finished history behind "+1".
const busyChildren: MockChild[] = [
    {
        child_task_id: 'run-1',
        work: '跑匹配测试验证不破坏 window_list / AT-SPI / wmctrl',
        status: 'running',
        started_at: minutesAgo(2),
        search_count: 3,
        steps: [
            { kind: 'search', label: 'go test -run TestMaximizedWindow', ok: true, seq: 1 },
            { kind: 'command', label: 'go vet ./desktopd', ok: true, seq: 2 },
        ],
        files_read: ['desktopd/supervisor.py', 'desktopd/plank.dconf'],
    },
    { child_task_id: 'done-1', work: '探索仓库并定位 Dock 遮挡热点', status: 'completed', started_at: minutesAgo(30), finished_at: minutesAgo(24), summary: '定位完成' },
    { child_task_id: 'done-2', work: '整理 _NET_WM_STRUT 文档结论', status: 'failed', started_at: minutesAgo(28), finished_at: minutesAgo(25), summary: '文档缺失' },
    { child_task_id: 'done-3', work: '被取消的旧方案调研', status: 'cancelled', started_at: minutesAgo(35), finished_at: minutesAgo(31), summary: '' },
]

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (...args: unknown[]) => {
        if (prop === 'GetCodingSessionChildren') {
            const path = String(args[0] || '')
            return Promise.resolve(path.endsWith('/busy') ? busyChildren : singleChild)
        }
        return Promise.resolve(undefined)
    },
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    ;(window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'
const theme: Theme = isDark ? darkTheme : lightTheme
const chrome = buildCodingBannerChrome({ isDark, remote: false, theme })

const planSteps: CodingStepStatus[] = [
    { index: 1, title: '定位当前 Linux 桌面 UI 实现', status: 'completed' },
    { index: 2, title: '实现并测试 dock 遮挡修复', status: 'running' },
    { index: 3, title: '跑匹配测试验证', status: 'pending' },
]

// Force every popover open on mount (the product opens on hover/focus; the
// preview has no pointer). React derives onMouseEnter from mouseover, so a
// bubbling mouseover is the synthetic-safe trigger.
function openChipPopovers(): void {
    const chips = document.querySelectorAll("[data-testid='coding-subagents-chip']")
    chips.forEach((chip) => {
        chip.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
        chip.dispatchEvent(new MouseEvent('mouseenter', { bubbles: false }))
    })
}

function Stage({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <section className="csp-stage">
            <p className="csp-label" style={{ position: 'absolute', top: 10, left: 14, margin: 0 }}>{label}</p>
            {children}
        </section>
    )
}

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')
createRoot(rootEl).render(
    <div className="csp-page" id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div style={{ width: '100%', maxWidth: 900 }}>
            <p className="csp-label">挂载一:计划检查栏 trailing(会话进行中)</p>
            <Stage label="checklist + chip popover(open)">
                <CodingAgentPlanChecklist
                    lang="zh"
                    theme={theme}
                    chrome={chrome}
                    steps={planSteps}
                    fileChanges={[]}
                    understanding=""
                    pendingApproval={false}
                    ready={true}
                    executionLive={true}
                    executionStatusLabel="运行中"
                    trailing={
                        <CodingSubAgentsChip
                            lang="zh"
                            theme={theme}
                            chrome={chrome}
                            projectPath="E:/workprj/maclaw"
                            onOpenFile={() => {}}
                            onOpenChild={() => {}}
                            onOpenCatalog={() => {}}
                        />
                    }
                />
            </Stage>
        </div>
        <div style={{ width: '100%', maxWidth: 900 }}>
            <p className="csp-label">挂载二:standalone(会话已完成、检查栏退役——截图事故现场)</p>
            <Stage label="standalone wrapper + popover(open)">
                <div className="capc-subs-standalone">
                    <CodingSubAgentsChip
                        lang="zh"
                        theme={theme}
                        chrome={chrome}
                        projectPath="E:/workprj/maclaw"
                        onOpenFile={() => {}}
                        onOpenChild={() => {}}
                        onOpenCatalog={() => {}}
                    />
                </div>
            </Stage>
        </div>
        <div style={{ width: '100%', maxWidth: 900 }}>
            <p className="csp-label">挂载三:standalone + 多条历史(折叠 + "+1" 溢出按钮)</p>
            <Stage label="standalone + busy session">
                <div className="capc-subs-standalone">
                    <CodingSubAgentsChip
                        lang="zh"
                        theme={theme}
                        chrome={chrome}
                        projectPath="E:/workprj/maclaw/busy"
                        onOpenFile={() => {}}
                        onOpenChild={() => {}}
                        onOpenCatalog={() => {}}
                    />
                </div>
            </Stage>
        </div>
    </div>,
)

// Popovers need the poll's first snapshot to land (rows.length > 0 gates the
// chip entirely), then the forced hover opens them.
setTimeout(openChipPopovers, 300)
setTimeout(openChipPopovers, 800)
