// Dev-only preview for the MBot 网络设置 dialog (BotNetworkSettingsDialog).
// Never loaded by the product app or build; open `bot-network-preview.html`
// via vite dev, `?theme=dark` for the dark scheme. Same pattern as
// planConfirmationPreview: shim the Wails globals so any generated binding
// resolves without a live backend, then render the real components with the
// real App.css. The dialog only takes props (no bindings of its own), so the
// shim is belt-and-braces.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
// 弹窗样式住在 DesktopBotWorkspace.css 里（产品里由 DesktopBotWorkspace.tsx
// 引入），预览只挂 BotNetworkSettingsDialog，要自己把这份 CSS 带上。
import '../components/bots/DesktopBotWorkspace.css'
import { BotNetworkSettingsDialog, BotSettingsTabs, type BotNetworkSettingsLabels, type BotNetworkState, type DesktopProxyModeState } from '../components/bots/BotNetworkSettingsDialog'

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(undefined),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const labels: BotNetworkSettingsLabels = {
    heading: '设置',
    title: '云桌面网络',
    hint: '云桌面访问网站的方式。切换后立即生效，桌面不会重启，登录状态保留。',
    current: (mode: string) => `当前：${mode}`,
    modes: {
        proxy: { name: '代理', hint: '所有网站都经海外代理访问。' },
        direct: { name: '直连', hint: '所有网站都由桌面主机直接访问。' },
        smart: { name: '智能', hint: '国内网站（京东、淘宝、百度等）直连，其余走代理。推荐。' },
        custom: { name: '自定义代理', hint: '所有网站都走你填写的代理服务器。' },
        relay: { name: '经我的 Mac 出网', hint: '流量从你自己的 MaClaw 机器出去，看起来就像你本机的网络。' },
    },
    followDefault: { name: '跟随账号默认', hint: '这个 MBot 跟着账号当前的出网方式。' },
    locked: '管理员已统一设置该项，这里无法修改。',
    save: '保存',
    cancel: '取消',
    close: '关闭',
    botTitle: '本 MBot',
    botHint: '只作用于这个 MBot 的出网方式，优先于账号设置。',
    botShared: '这个 MBot 共用账号的那台电脑，路由跟随账号默认。',
    botCurrent: (mode: string) => `现在生效：${mode}`,
    botAccountRoute: (mode: string) => `跟随账号默认，账号当前是 ${mode}。`,
    proxyUrlLabel: '代理服务器',
    proxyUrlPlaceholder: 'http://127.0.0.1:7890',
    proxyUrlRequired: '请填写代理服务器地址。',
    proxyUrlInvalid: '这不是有效的代理地址，请填写 http://主机:端口。',
    proxyUrlPort: '代理地址需要带端口，例如 http://127.0.0.1:7890。',
    intranetHint: '这是你在「桌面」里安装的 desktopd，流量从那台机器出去。',
}

const tabLabels = { model: '模型', network: '网络', computer: '电脑', desktop: '桌面', local: '本地访问', tools: 'MCP 与技能', voice: '语音', permission: '权限', im: 'IM', search: '搜索引擎' }

const unlockedState: DesktopProxyModeState = { mode: 'smart', locked: false, user_route: 'smart' }
const lockedState: DesktopProxyModeState = { mode: 'direct', locked: true }
const botFollowing: BotNetworkState = { route: 'default', account_route: 'smart', effective_route: 'smart', locked: false }

function renderDialog(state: DesktopProxyModeState, botState: BotNetworkState | null) {
    return (
        <BotNetworkSettingsDialog
            labels={labels}
            state={state}
            notice=""
            saving={false}
            botId={botState ? 'bot-1' : undefined}
            botState={botState ?? undefined}
            tabs={<BotSettingsTabs active="network" labels={tabLabels} onSelect={() => {}} />}
            onClose={() => {}}
            onSubmit={() => {}}
            onSubmitBot={() => {}}
        />
    )
}

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    // #App 只承载主题属性（令牌重绑），布局走 .bnp-page —— 产品级 #App 规则
    // 是行向 flex + overflow hidden，不适用于预览排版。
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="bnp-page">
            <div>
                <p className="bnp-label">账号 + 本 MBot（跟随账号默认）—— 常态</p>
                <div className="bnp-stage">{renderDialog(unlockedState, botFollowing)}</div>
            </div>
            <div>
                <p className="bnp-label">自定义代理（行内表单）</p>
                <div className="bnp-stage">{renderDialog({ ...unlockedState, mode: 'custom', user_route: 'custom', proxy_url: 'http://127.0.0.1:7890' }, null)}</div>
            </div>
            <div>
                <p className="bnp-label">租户锁定 + 内网桌面提示</p>
                <div className="bnp-stage">{renderDialog({ ...lockedState, intranet: true }, null)}</div>
            </div>
        </div>
    </div>,
)
