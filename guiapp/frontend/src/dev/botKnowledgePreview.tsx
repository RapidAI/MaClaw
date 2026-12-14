// Dev-only preview for the MBot 知识库 settings dialog
// (BotKnowledgeSettingsDialog, 720px two-column layout).
// Never loaded by the product app or build; open `bot-knowledge-preview.html`
// via vite dev, `?theme=dark` for the dark scheme. Same pattern as
// botNetworkPreview: shim the Wails globals so every generated binding
// resolves without a live backend (the generated App.js reads
// window.go.main.App.<method> at call time, so named fixtures below drive
// the real dialog), then render the real components with the real App.css.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
// 弹窗样式住在 DesktopBotWorkspace.css 里（产品里由 DesktopBotWorkspace.tsx
// 引入），预览只挂 BotKnowledgeSettingsDialog，要自己把这份 CSS 带上。
import '../components/bots/DesktopBotWorkspace.css'
import { BotKnowledgeSettingsDialog } from '../components/bots/BotKnowledgeSettingsDialog'
import { BotSettingsTabs } from '../components/bots/BotNetworkSettingsDialog'

type KbSource = { id: string; title: string; kind: string; status: string; updated_at: string }

// 每个舞台一个库快照：有数据（含截断）、空库。ListMBotKnowledge 在挂载时
// 调一次，所以按舞台给不同的 fixture。
const fullLibrary: { sources: KbSource[]; truncated: boolean; total: number } = {
    sources: [
        { id: 'src_1', title: '北京天气', kind: 'text', status: 'ready', updated_at: '2026-12-11T00:00:00Z' },
        { id: 'src_2', title: 'QmStampRegV26 项目说明（长标题拖到省略号）', kind: 'document', status: 'ready', updated_at: '2026-12-09T00:00:00Z' },
        { id: 'src_3', title: '产品截图', kind: 'image', status: 'ready', updated_at: '2026-12-02T00:00:00Z' },
        { id: 'src_4', title: '旧版周报', kind: 'file', status: 'ready', updated_at: '' },
        { id: 'src_5', title: '接口文档摘录', kind: 'url', status: 'ready', updated_at: '2026-11-20T00:00:00Z' },
    ],
    truncated: true,
    total: 107,
}
const emptyLibrary: { sources: KbSource[]; truncated: boolean; total: number } = { sources: [], truncated: false, total: 0 }

// 生成绑定在调用时才读 window.go，shim 是全局单例、两个舞台共享。两个弹窗
// 挂载时各调一次 ListMBotKnowledge，按出现顺序弹队列（先 full 后 empty）；
// 队列空了（之后点「刷新」）回落到 full 库 —— 演示页够用，不追求精确。
const stageQueue: { sources: KbSource[]; truncated: boolean; total: number }[] = [fullLibrary, emptyLibrary]
const listMBotKnowledge = () => Promise.resolve(stageQueue.length ? stageQueue.shift()! : fullLibrary)

const wailsShim = {
    ListMBotKnowledge: listMBotKnowledge,
    ImportMBotKnowledgeDirectory: () => Promise.resolve({ imported: 3, skipped: 1, failed: 0, notes: ['empty.txt 是空文件，已跳过'] }),
    ImportMBotKnowledgeDocuments: () => Promise.resolve({ imported: 1, skipped: 0, failed: 0, notes: [] }),
    ImportMBotKnowledgeText: () => Promise.resolve({ imported: 1, skipped: 0, failed: 0, notes: [] }),
    DeleteMBotKnowledgeSource: () => Promise.resolve(undefined),
    SelectKnowledgeDirectory: () => Promise.resolve('D:\\notes'),
    SelectKnowledgeFiles: () => Promise.resolve(['C:\\Users\\me\\周报.md']),
    SelectMBotKnowledgeImages: () => Promise.resolve(['D:\\shot.png']),
}
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const labels = { model: '模型', network: '网络', computer: '电脑', search: '搜索', knowledge: '知识库' }

function renderDialog() {
    return (
        <BotKnowledgeSettingsDialog
            heading="设置"
            lang="zh-CN"
            tabs={<BotSettingsTabs active="knowledge" labels={labels} onSelect={() => {}} />}
            onClose={() => {}}
        />
    )
}

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="bnp-page">
            <div>
                <p className="bnp-label">双栏 · 有内容（截断库，total=107，含空时间的老源）</p>
                <div className="bnp-stage">{renderDialog()}</div>
            </div>
            <div>
                <p className="bnp-label">双栏 · 空库（空状态引导块）</p>
                <div className="bnp-stage">{renderDialog()}</div>
            </div>
        </div>
    </div>,
)
