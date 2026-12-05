// Dev-only preview for the Mermaid diagram style: the chat card, the
// document preview surface, and the export bitmap. Never loaded by the
// product app or build; open `mermaid-style-preview.html` via vite dev,
// `?theme=dark` for the dark scheme. Same pattern as
// planConfirmationPreview: shim the Wails globals so the generated bindings
// resolve without a live backend, then render the real components.
import React from 'react'
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { darkTheme, lightTheme, type Theme } from '../components/ai/aiAssistantPanelTheme'
import { AssistantMermaidDiagram } from '../components/ai/AssistantMermaidDiagram'
import { getMermaidTheme, mermaidAccentHex, reinforceMermaidSvg } from '../components/ai/mermaidDiagramStyle'
import { mermaidDiagramSource, type DocPreviewTheme } from '../components/ai/WorkflowDocPreview'
import { svgReadyForRaster } from '../components/ai/AssistantMermaidDiagram'

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(undefined),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const params = new URLSearchParams(window.location.search)
const isDark = params.get('theme') === 'dark'
/** ?view=others shows the remaining diagram types, ?view=export only the bitmap. */
const view = params.get('view') || 'main'
const theme: Theme = isDark ? darkTheme : lightTheme

const FLOW = [
    'flowchart TD',
    '  A([开始]) --> B[接收请求]',
    '  B --> C{校验通过?}',
    '  C -->|是| D[生成报告]',
    '  C -->|否| E[返回错误]',
    '  D --> F[(数据入库)]',
    '  subgraph 编排层',
    '    G[步骤一] --> H[步骤二]',
    '  end',
    '  E --> G',
].join('\n')

const STATE = [
    'stateDiagram-v2',
    '  [*] --> Idle',
    '  Idle --> Running: 启动',
    '  Running --> Done: 完成',
    '  Running --> Failed: 异常',
    '  Failed --> Idle: 重试',
    '  Done --> [*]',
].join('\n')

const SEQUENCE = [
    'sequenceDiagram',
    '  participant U as 用户',
    '  participant G as 网关',
    '  participant S as 服务',
    '  U->>G: 请求',
    '  G->>S: 转发',
    '  S-->>G: 结果',
    '  G-->>U: 响应',
].join('\n')

const CLASS_DIAGRAM = [
    'classDiagram',
    '  class 计划 {',
    '    +String 标题',
    '    +int 步骤数',
    '    +开始()',
    '  }',
    '  class 报告 {',
    '    +String 正文',
    '  }',
    '  计划 <|-- 报告',
].join('\n')

const ER = [
    'erDiagram',
    '  USER ||--o{ TASK : owns',
    '  TASK }o--|| PROJECT : belongs_to',
    '  USER {',
    '    string id',
    '    string name',
    '  }',
    '  TASK {',
    '    string id',
    '    string title',
    '  }',
].join('\n')

const GANTT = [
    'gantt',
    '  title 发布计划',
    '  dateFormat YYYY-MM-DD',
    '  section 设计',
    '  需求评审 :a1, 2024-01-01, 3d',
    '  技术方案 :a2, after a1, 4d',
    '  section 实现',
    '  编码 :b1, after a2, 5d',
    '  验收 :b2, after b1, 2d',
].join('\n')

const PIE = [
    'pie title 代码构成',
    '  "前端" : 42',
    '  "后端" : 33',
    '  "测试" : 15',
    '  "文档" : 10',
].join('\n')

const JOURNEY = [
    'journey',
    '  title 用户旅程',
    '  section 接入',
    '  打开应用 : 5: 用户',
    '  完成配置 : 3: 用户',
    '  section 日常',
    '  提交任务 : 4: 用户, 助手',
].join('\n')

const MINDMAP = [
    'mindmap',
    '  root((项目))',
    '    需求',
    '      访谈',
    '      文档',
    '    设计',
    '      原型',
].join('\n')

const BLOCK = [
    'block-beta',
    '  columns 3',
    '  a["接入层"] b["编排层"] c["执行层"]',
    '  a --> b --> c',
].join('\n')

const ARCHITECTURE = [
    'architecture-beta',
    '    group api(cloud)[API]',
    '    service db(database)[Database] in api',
    '    service cache(disk)[Storage] in api',
    '    db:L -- R:cache',
].join('\n')

const KANBAN = [
    'kanban',
    '  待办',
    '    [需求梳理]',
    '    [接口联调]',
    '  进行中',
    '    [编码实现]',
    '  已完成',
    '    [方案评审]',
].join('\n')

const TIMELINE = [
    'timeline',
    '    title 交付节奏',
    '    2024 Q1 : 需求评审 : 方案设计',
    '    2024 Q2 : 开发 : 联调',
    '    2024 Q3 : 上线 : 复盘',
].join('\n')

const QUADRANT = [
    'quadrantChart',
    '    title Quadrants',
    '    x-axis Low --> High',
    '    y-axis Low --> High',
    '    quadrant-1 Expand',
    '    quadrant-2 Promote',
    '    quadrant-3 Re-evaluate',
    '    quadrant-4 Improve',
    '    A: [0.3, 0.6]',
    '    B: [0.7, 0.2]',
].join('\n')

const XYCHART = [
    'xychart-beta',
    '    title "代码构成趋势"',
    '    x-axis [jan, feb, mar]',
    '    y-axis "占比" 0 --> 100',
    '    bar [30, 50, 80]',
    '    line [30, 50, 80]',
].join('\n')

/** The document preview paints its diagram with the same module. */
function DocumentSurface({ code, theme }: { code: string; theme: DocPreviewTheme }) {
    const [svg, setSvg] = React.useState('')
    const idRef = React.useRef('')
    if (!idRef.current) idRef.current = `msp-doc-${++surfaceSeq}`
    React.useEffect(() => {
        let cancelled = false
        surfaceQueue = surfaceQueue
            .catch(() => { /* a prior failure must not block the queue */ })
            .then(async () => {
                const mermaidModule = await import('mermaid')
                const mermaid = (mermaidModule.default || mermaidModule) as any
                // The app hands the document theme to the diagram. The prose
                // around it is greyscale, but a diagram keeps the accent.
                const source = mermaidDiagramSource(theme)
                mermaid.initialize(getMermaidTheme(source))
                const rendered = await mermaid.render(idRef.current, code)
                if (!cancelled) setSvg(reinforceMermaidSvg(rendered.svg, source, 1))
            })
        return () => { cancelled = true }
    }, [code, theme])
    return <div className="msp-wdp" dangerouslySetInnerHTML={{ __html: svg }} />
}

/** The bitmap the PDF/PNG export produces. */
function ExportSurface({ code, theme }: { code: string; theme: DocPreviewTheme }) {
    const [png, setPng] = React.useState('')
    React.useEffect(() => {
        let cancelled = false
        void (async () => {
            const mermaidModule = await import('mermaid')
            const mermaid = (mermaidModule.default || mermaidModule) as any
            const source = mermaidDiagramSource(theme)
            mermaid.initialize(getMermaidTheme(source))
            const rendered = await mermaid.render(`msp-export-${Date.now()}`, code)
            const sized = svgReadyForRaster(reinforceMermaidSvg(rendered.svg, source, 1))
            const match = sized.match(/viewBox="([\d.\s-]+)"/)
            const parts = match ? match[1].trim().split(/[\s,]+/).map(Number) : []
            const width = parts.length === 4 ? parts[2] : 0
            const height = parts.length === 4 ? parts[3] : 0
            if (!width || !height) return
            const canvas = document.createElement('canvas')
            canvas.width = Math.round(width * 2)
            canvas.height = Math.round(height * 2)
            const image = new Image()
            image.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(sized)
            await new Promise((resolve) => { image.onload = resolve; image.onerror = resolve })
            const context = canvas.getContext('2d')!
            context.fillStyle = source.fieldBg
            context.fillRect(0, 0, canvas.width, canvas.height)
            context.drawImage(image, 0, 0, canvas.width, canvas.height)
            if (!cancelled) setPng(canvas.toDataURL('image/png'))
        })().catch(() => { /* the preview reports the failure in the panel */ })
        return () => { cancelled = true }
    }, [code, theme])
    return png ? <img className="msp-png" src={png} alt="" /> : <p className="msp-label">导出中…</p>
}

// Mermaid keeps one configuration and one DOM id space. Two surfaces
// rendering at the same moment would collide, so they queue like the app does.
let surfaceSeq = 0
let surfaceQueue: Promise<void> = Promise.resolve()

/** The document preview panel builds its theme from the app theme. */
function docPreviewThemeOf(theme: Theme): DocPreviewTheme {
    return {
        isDark: theme.isDark === true,
        bg: theme.bg,
        text: theme.text,
        textMuted: theme.textMuted,
        border: theme.divider,
        headerBg: theme.titleBarBg,
        accentColor: theme.btnColor,
        diagramAccent: mermaidAccentHex(theme),
        accentBg: theme.fieldBg,
        successColor: theme.isDark ? '#7aa89a' : '#3f685b',
        successBg: theme.fieldBg,
        successText: theme.text,
        dangerColor: theme.errorText,
        dangerBg: theme.errorBg,
        dangerText: theme.errorText,
        codeBg: theme.codeBg,
        codeText: theme.codeText,
        codeBlockBg: theme.codeBlockBg,
        codeBlockBorder: theme.codeBlockBorder,
        headingColor: theme.headingColor,
        linkColor: theme.linkColor,
        quoteBorder: theme.quoteBorder,
        quoteText: theme.quoteText,
        quoteBg: theme.fieldBg,
    }
}

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

const docTheme = docPreviewThemeOf(theme)
const OTHERS: Array<[string, string]> = [
    ['状态图', STATE],
    ['时序图', SEQUENCE],
    ['类图', CLASS_DIAGRAM],
    ['ER 图', ER],
    ['甘特图', GANTT],
    ['饼图', PIE],
    ['用户旅程', JOURNEY],
    ['思维导图', MINDMAP],
    ['方块图', BLOCK],
    ['架构图', ARCHITECTURE],
    ['看板', KANBAN],
    ['时间线', TIMELINE],
    ['象限图', QUADRANT],
    ['xy 图表', XYCHART],
]

createRoot(rootEl).render(
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="msp-page">
            {view !== 'others' && (
                <>
                    <div className="msp-section">
                        <p className="msp-label">聊天内联图表（AssistantMermaidDiagram）</p>
                        <div className="msp-surface">
                            <AssistantMermaidDiagram code={FLOW} theme={theme} />
                        </div>
                    </div>
                    <div className="msp-section">
                        <p className="msp-label">文档预览面板（.wdp-diagram，同一套样式）</p>
                        <div className="msp-surface">
                            <DocumentSurface code={FLOW} theme={docTheme} />
                        </div>
                    </div>
                </>
            )}
            {view !== 'others' && (
                <div className="msp-section">
                    <p className="msp-label">导出位图（PNG / PDF 走这条路）</p>
                    <div className="msp-surface">
                        <ExportSurface code={FLOW} theme={docTheme} />
                    </div>
                </div>
            )}
            {view === 'others' && (
                <div className="msp-section">
                    <p className="msp-label">其他图表类型（同一套调色板）</p>
                    <div className="msp-surface">
                        {OTHERS.map(([label, code]) => (
                            <div key={label}>
                                <p className="msp-label">{label}</p>
                                <DocumentSurface code={code} theme={docTheme} />
                            </div>
                        ))}
                    </div>
                </div>
            )}
        </div>
    </div>,
)
