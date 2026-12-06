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
    hint: '云桌面访问网站的方式，也是 MBot 的默认出网方式。切换后立即生效，桌面不会重启，登录状态保留。',
    defaultMark: '默认方式',
    current: (mode: string) => `当前：${mode}`,
    modes: {
        proxy: { name: '海外代理', hint: '所有网站都经内置的海外代理访问。' },
        direct: { name: '直连', hint: '所有网站都不经代理，由桌面直接访问。' },
        smart: { name: '智能', hint: '国内网站（京东、淘宝、百度等）直连，其余走代理。推荐。' },
        custom: { name: '自定义代理', hint: '所有网站都走你填写的代理服务器。' },
        relay: { name: '经当前桌面出网', hint: '流量从你正在用的这台电脑出去，网站看到的就是你本机的网络。' },
    },
    followDefault: { name: '走全局设置', hint: '没有单独设置时，跟着全局设置的出网方式。' },
    locked: '管理员已统一设置该项，这里无法修改。',
    save: '保存',
    cancel: '取消',
    close: '关闭',
    botTitle: '本 MBot',
    botTitleFor: (name: string) => `MBot「${name}」`,
    botHint: '只作用于这个 MBot 的出网方式，优先于全局设置。',
    botShared: '这个 MBot 与账号共用一台电脑，出网方式跟随账号。',
    botCurrent: (mode: string) => `当前生效：${mode}`,
    botAccountRoute: (mode: string) => `走全局设置，全局当前是${mode}。`,
    proxyUrlLabel: '代理服务器',
    proxyUrlPlaceholder: 'http://127.0.0.1:7890',
    proxyUrlRequired: '请填写代理服务器地址。',
    proxyUrlInvalid: '这不是有效的代理地址，请填写 http://主机:端口。',
    proxyUrlPort: '代理地址需要带端口，例如 http://127.0.0.1:7890。',
    intranetHint: '这是你在「桌面」里安装的内网桌面，流量从那台机器出去。',
}

const tabLabels = { model: '模型', network: '网络', computer: '电脑', desktop: '桌面', local: '本地访问', tools: 'MCP 与技能', voice: '语音', permission: '权限', im: 'IM', search: '搜索引擎' }

const unlockedState: DesktopProxyModeState = { mode: 'smart', locked: false, user_route: 'smart' }
const lockedState: DesktopProxyModeState = { mode: 'direct', locked: true }
const botFollowing: BotNetworkState = { route: 'default', account_route: 'smart', effective_route: 'smart', locked: false }

// 公用设置（账号）与 MBot 独立设置已是两个入口：设置 → 网络页签只渲染账号段
// （variant="account"），MBot 自己的路由从行 ⋯ 菜单的「网络设置」进入
// （variant="bot"，标题就是 MBot 名字，无页签）。
function renderAccountDialog(state: DesktopProxyModeState) {
    return (
        <BotNetworkSettingsDialog
            labels={labels}
            state={state}
            notice=""
            saving={false}
            tabs={<BotSettingsTabs active="network" labels={tabLabels} onSelect={() => {}} />}
            onClose={() => {}}
            onSubmit={() => {}}
        />
    )
}

function renderBotDialog(state: DesktopProxyModeState, botState: BotNetworkState) {
    return (
        <BotNetworkSettingsDialog
            variant="bot"
            labels={{ ...labels, heading: '网络设置' }}
            state={state}
            notice=""
            saving={false}
            botName="小圆"
            botState={botState}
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
                <p className="bnp-label">公用设置 · 账号段（常态）</p>
                <div className="bnp-stage">{renderAccountDialog(unlockedState)}</div>
            </div>
            <div>
                <p className="bnp-label">公用设置 · 自定义代理（行内表单）</p>
                <div className="bnp-stage">{renderAccountDialog({ ...unlockedState, mode: 'custom', user_route: 'custom', proxy_url: 'http://127.0.0.1:7890' })}</div>
            </div>
            <div>
                <p className="bnp-label">公用设置 · 租户锁定 + 内网桌面提示</p>
                <div className="bnp-stage">{renderAccountDialog({ ...lockedState, intranet: true })}</div>
            </div>
            <div>
                <p className="bnp-label">MBot 独立设置（行 ⋯ 菜单 → 网络设置）</p>
                <div className="bnp-stage">{renderBotDialog(unlockedState, botFollowing)}</div>
            </div>
        </div>
    </div>,
)
