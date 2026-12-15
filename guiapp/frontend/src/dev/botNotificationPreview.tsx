// Dev-only preview for the MBot 通知提醒 settings dialog
// (BotNotificationSettingsDialog). Never loaded by the product app or build;
// open `bot-notification-preview.html` via vite dev, `?theme=dark` for the
// dark scheme. Same pattern as botNetworkPreview: shim the Wails globals so any
// generated binding resolves without a live backend, then render the real
// components with the real App.css. The dialog reads its state through
// LoadConfig, so the shim answers with one preset already stored.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
// 弹窗样式住在 DesktopBotWorkspace.css 里（产品里由 DesktopBotWorkspace.tsx
// 引入），预览只挂 BotNotificationSettingsDialog，要自己把这份 CSS 带上。
import '../components/bots/DesktopBotWorkspace.css'
import { BotNotificationSettingsDialog } from '../components/bots/BotNotificationSettingsDialog'
import { BotSettingsTabs } from '../components/bots/BotNetworkSettingsDialog'

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(undefined),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const labels = {
    model: '模型',
    network: '网络',
    computer: '电脑',
    desktop: '桌面',
    local: '本地访问',
    tools: 'MCP 与技能',
    voice: '语音',
    motion: '动效',
    notification: '通知提醒',
    permission: '权限',
    im: 'IM',
    search: '搜索引擎',
    knowledge: '知识库',
}

function Stage({ title, children }: { title: string; children: React.ReactNode }) {
    return (
        <div className="bnp-page">
            <p className="bnp-label">{title}</p>
            <div className="bnp-stage">{children}</div>
        </div>
    )
}

function Root() {
    return (
        <>
            <Stage title="通知提醒（提醒音开着，默认风铃）">
                <BotNotificationSettingsDialog
                    heading="设置"
                    lang="zh-Hans"
                    tabs={<BotSettingsTabs active="notification" labels={labels} onSelect={() => {}} />}
                    onClose={() => {}}
                />
            </Stage>
            <Stage title="同一个页签（英文）">
                <BotNotificationSettingsDialog
                    heading="Settings"
                    lang="en"
                    tabs={<BotSettingsTabs active="notification" labels={{ ...labels, notification: 'Alerts', model: 'Model', network: 'Network', computer: 'Computer', desktop: 'Desktops', local: 'This computer', tools: 'MCP & skills', voice: 'Voice', motion: 'Motion', permission: 'Permissions', im: 'IM', search: 'Search', knowledge: 'Knowledge' }} onSelect={() => {}} />}
                    onClose={() => {}}
                />
            </Stage>
        </>
    )
}

const root = createRoot(document.getElementById('root') as HTMLElement)
root.render(<Root />)

if (isDark) {
    document.documentElement.setAttribute('data-theme', 'dark')
}
