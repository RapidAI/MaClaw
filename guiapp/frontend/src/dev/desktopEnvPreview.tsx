// Dev-only preview for the desktop-environment surfaces (桌面环境服务): the
// panel with a pending authorization request, and the create-bot dialog with
// the computers of the account. Never loaded by the product app or build;
// open `desktop-env-preview.html` via vite dev (`?theme=dark` for the dark
// scheme, `?view=dialog` for the create-bot chooser alone). Same pattern as
// planConfirmationPreview: shim the Wails globals so the generated bindings
// resolve without a live backend, then render the real components with the
// real App.css.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import '../components/pages/UtilitiesPage.css'
import '../components/bots/DesktopBotWorkspace.css'
import { DesktopEnvPanel } from '../components/pages/DesktopEnvPanel'
import { BotEditDialog } from '../components/bots/BotEditDialog'

const previewOS = new URLSearchParams(window.location.search).get('os') === 'windows' ? 'windows' : 'darwin'
const authStatus = {
    enabled: true,
    status: 'online',
    hub_url: 'https://hub.example.com',
    default_hub: 'https://hub.example.com',
    account: 'alice@example.com',
    os: previewOS,
    mode: 'queue',
    online: true,
    simulator_ok: previewOS === 'darwin',
    simulator_name: previewOS === 'darwin' ? 'iPhone 15' : '',
    simulator_reason: previewOS === 'darwin' ? '' : 'iOS Simulator is only available on macOS',
    machine_name: previewOS === 'darwin' ? 'MacBook-Pro' : 'DESKTOP-7K2M9Q',
    auth_required: true,
    auth_request_id: 'req-1',
    auth_title: '安装驱动需要管理员权限',
    auth_reason: '驱动安装程序要一个管理员密码；请在本机自己完成提权，密码不会经过机器人。',
    auth_device: 'macos',
    devices: previewOS === 'darwin'
        ? [
            { device: 'macos', node_id: 'node_mac', name: 'MacBook-Pro', online: true },
            { device: 'ios_simulator', node_id: 'node_sim', name: 'MacBook-Pro · iOS 模拟器', online: true },
        ]
        : [{ device: 'macos', node_id: 'node_win', name: 'DESKTOP-7K2M9Q', online: true }],
}

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = {
    GetDesktopEnvStatus: async () => authStatus,
    SetDesktopEnvEnabled: async () => authStatus,
    RegisterDesktopEnv: async () => authStatus,
    VerifyDesktopEnvRegistration: async () => authStatus,
    ResolveDesktopEnvAuth: async () => ({ ...authStatus, auth_required: false }),
}
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const labels = {
    title: '新建 MBot',
    name: '名称',
    description: '描述',
    save: '新建',
    cancel: '取消',
    close: '关闭',
    color: '颜色',
    shape: '形状',
    nameTaken: '已有同名 MBot',
    look: '外观',
    computerTitle: '运行电脑',
}

const computer = {
    label: '这个 MBot 需要电脑',
    quota: '已用 1 / 5',
    locked: false,
    cloudLabel: '云端电脑',
    serverMissing: '请选择一台本地电脑',
    runHereTag: '本机运行',
    runCloudTag: '云端运行',
    computerHint: 'Bot 的大脑默认在云端运行；标了「本机运行」的电脑会在那台机器上运行 Bot，其余电脑由云端远程控制。',
    server: 'dn_a',
    servers: [
        { id: 'dn_a', label: 'znsoft@192.168.1.49' },
        { id: 'dn_b', label: 'znsoft@192.168.1.50' },
    ],
    desktopTypeLegend: '桌面类型',
    desktopTypes: [
        { id: 'linux', label: 'Linux 远程桌面' },
        { id: 'android_tablet', label: 'Android 平板' },
        { id: 'android_phone', label: 'Android 手机' },
    ],
    desktopType: 'linux',
    computerLegend: '用哪台电脑',
    computers: [
        { id: 'node_mac', label: 'MacBook-Pro · macOS', deviceKind: 'macos', online: true },
        { id: 'node_sim', label: 'MacBook-Pro · iOS 模拟器', deviceKind: 'ios_simulator', online: true },
    ],
}

const view = new URLSearchParams(window.location.search).get('view') || 'panel'
const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

function Preview() {
    return (
        <div className="dep-page">
            {view !== 'dialog' && (
                <div className="dep-section">
                    <p className="dep-label">桌面环境服务 · 待人工授权</p>
                    <DesktopEnvPanel lang="zh-Hans" onBack={() => undefined} />
                </div>
            )}
            {view !== 'panel' && (
                <div className="dep-section">
                    <p className="dep-label">新建 MBot · 选择这台电脑</p>
                    <BotEditDialog
                        initialTitle="MacBook 上的巡检 Bot"
                        initialDescription=""
                        labels={labels}
                        notice=""
                        saving={false}
                        onClose={() => undefined}
                        onSubmit={() => undefined}
                        computer={computer}
                    />
                </div>
            )}
        </div>
    )
}

const rootEl = document.getElementById('root')!
// 主题属性挂在 #root 上（不能挂 <html>：深色令牌与 :root 浅色令牌同为
// (0,1,0) 特异度，挂在同一元素上时由源码顺序决出胜负）。
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')
createRoot(rootEl).render(<Preview />)
