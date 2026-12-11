// Dev-only preview for the plan-confirmation surfaces (计划确认): the chat
// approval block, the composer plan bar + hover list, and the coding control
// popover. Never loaded by the product app or build; open
// `plan-confirmation-preview.html` via vite dev, `?theme=dark` for the dark
// scheme. Same pattern as topHeaderPreview: shim the Wails globals so the
// generated bindings resolve without a live backend, then render the real
// components with the real App.css.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { darkTheme, lightTheme, type Theme } from '../components/ai/aiAssistantPanelTheme'
import { buildCodingBannerChrome, CodingStepMark, CodingWorkbenchControlPanel, type CodingStepStatus } from '../components/ai/CodingWorkbenchControlPanel'
import { CodingAgentPlanChecklist } from '../components/ai/CodingAgentPlanChecklist'
import { renderMessage } from '../components/ai/aiAssistantMarkdown'

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(undefined),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'
const theme: Theme = isDark ? darkTheme : lightTheme
const chrome = buildCodingBannerChrome({ isDark, remote: false, theme })

const approvalSteps: CodingStepStatus[] = [
    { index: 1, title: '探索仓库并定位 NEON/Metal 热点', status: 'pending', summary: '列出 compute/ 与 metal/ 的派发路径' },
    { index: 2, title: '在 mac mini 上建立基线基准', status: 'pending', summary: '预热 + N 次迭代，取中位数' },
    { index: 3, title: '优化 NEON CPU 推理内核', status: 'pending' },
    { index: 4, title: '优化 Metal GPU 推理管线', status: 'pending' },
    { index: 5, title: '端到端验证与性能调优收尾', status: 'pending', summary: 'benchmarks/ 与 docs/' },
]

const mixedSteps: CodingStepStatus[] = [
    { index: 1, title: '探索仓库并定位热点', status: 'completed', summary: 'compute/ 与 metal/ 派发路径已列出' },
    { index: 2, title: '建立基线基准', status: 'completed' },
    { index: 3, title: '优化 NEON CPU 推理内核', status: 'running', summary: 'im2col+GEMM 改写中' },
    { index: 4, title: '优化 Metal GPU 推理管线', status: 'pending' },
    { index: 5, title: '端到端验证与收尾', status: 'failed', summary: 'fp16 容差超阈值' },
]

const approvalContent = [
    '## 需要确认执行计划',
    '',
    '确认后才会改文件。共 **5** 步。',
    '',
    '### T3: 优化 NEON CPU 推理内核',
    '针对步骤1定位的热点：改用 NHWC/分块布局提升访存局部性。',
    '',
    '### T4: 优化 Metal GPU 推理管线',
    '合并小 kernel 减少 dispatch 次数、预编码 command buffer 并复用。',
    '',
    '可用命令：`/plan approve` · `/plan skip` · `/plan reject` · `/plan mode auto|approve|off`',
].join('\n')

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    // #App 只承载主题属性（令牌重绑），布局走 .pcp-page —— 产品级 #App 规则
    // 是行向 flex + overflow hidden，不适用于预览排版。
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'} data-testid="ai-panel-root" data-ai-view="execution">
        <div className="pcp-page">
        <div className="pcp-section">
            <p className="pcp-label">聊天审批块（renderMessage：标题强调 + 动作按钮）</p>
            <div className="pcp-bubble">
                {renderMessage({
                    id: 'preview-plan-approval',
                    role: 'assistant',
                    content: approvalContent,
                    actions: [
                        { label: '开始实施', command: '/plan approve', style: 'primary' },
                        { label: '直接执行', command: '/plan skip', style: 'default' },
                        { label: '拒绝此规划', command: '/plan reject', style: 'danger' },
                    ],
                    timestamp: 1,
                }, () => {}, theme, false, '', 'zh', false)}
            </div>
        </div>

        <div className="pcp-section">
            <p className="pcp-label">底部计划条（悬浮清单 hover 打开；gate 按钮在条内）</p>
            <CodingAgentPlanChecklist
                lang="zh"
                theme={theme}
                chrome={chrome}
                steps={approvalSteps}
                understanding="你想要优化 neon 以及 metal GPU 上的推理性能。我将先对照当前实现列出可执行步骤，确认前不改文件。"
                pendingApproval={true}
                ready={true}
                gateCountdownSecs={42}
                onApprove={() => {}}
                onSkip={() => {}}
                onReject={() => {}}
            />
        </div>

        <div className="pcp-section">
            <p className="pcp-label">底部计划条（混合状态：completed / running / pending / failed）</p>
            <CodingAgentPlanChecklist
                lang="zh"
                theme={theme}
                chrome={chrome}
                steps={mixedSteps}
                pendingApproval={false}
                executionLive={true}
            />
        </div>

        <div className="pcp-section">
            <p className="pcp-label">编程环境弹层（分段芯片 + 计划待批准 callout + 执行步骤药丸）</p>
            <div className="pcp-stage">
                <CodingWorkbenchControlPanel
                    lang="zh"
                    theme={theme}
                    chrome={chrome}
                    remote={false}
                    stepStatuses={mixedSteps}
                    pendingApproval={true}
                    conflictCount={0}
                    lockExpanded={true}
                    expanded={true}
                    onExpandedChange={() => {}}
                >
                    <div className="aap-settings" data-testid="preview-plan-mode">
                        <div className="aap-setting-row">
                            <span className="aap-setting-label">任务处理</span>
                            <div className="aap-seg-group">
                                {(['auto', 'approve', 'off'] as const).map((mode, i) => (
                                    <button
                                        key={mode}
                                        type="button"
                                        className={`aap-seg-btn${i === 1 ? ' is-active' : ''}`}
                                        aria-pressed={i === 1}
                                    >
                                        {mode === 'auto' ? '自动决策' : mode === 'approve' ? '先给计划' : '快速执行'}
                                    </button>
                                ))}
                            </div>
                        </div>
                        <div className="aap-setting-row">
                            <span className="aap-setting-label">Worktree</span>
                            <div className="aap-seg-group">
                                {(['auto', 'always', 'off'] as const).map((mode, i) => (
                                    <button
                                        key={`wt-${mode}`}
                                        type="button"
                                        className={`aap-seg-btn${i === 0 ? ' is-active' : ''}`}
                                        aria-pressed={i === 0}
                                    >
                                        {mode === 'auto' ? '自动' : mode === 'always' ? '总是' : '关闭'}
                                    </button>
                                ))}
                            </div>
                        </div>
                        <div className="aap-pending-approval" data-testid="preview-pending-approval">
                            <span style={{ color: chrome.accentStrong, fontWeight: 600 }}>计划待批准</span>
                            <button type="button" className="aap-seg-btn">编辑计划</button>
                            <button type="button" className="aap-seg-btn aap-seg-btn--primary">开始实施</button>
                            <button type="button" className="aap-seg-btn">跳过规划</button>
                            <button type="button" className="aap-seg-btn aap-seg-btn--danger">拒绝</button>
                        </div>
                    </div>
                    {/* Real testids (coding-step-statuses / coding-step-N), not
                        preview-* ones: the pet-store reference skin keyed on the
                        same prefix once and silently re-styled the real card while
                        this preview stayed clean. Preview what the app renders. */}
                    <div data-testid="coding-step-statuses" className="mc-execution-timeline" style={{ marginTop: 8, border: `1px solid ${chrome.border}`, fontSize: 11, color: chrome.muted }}>
                        <div className="mc-execution-head">
                            <span className="mc-execution-head-title">执行步骤</span>
                            <span className="mc-execution-head-progress">
                                <span className="mc-execution-head-count">
                                    {`${mixedSteps.filter((s) => s.status === 'completed' || s.status === 'skipped').length}/${mixedSteps.length}`}
                                </span>
                                <span className="mc-execution-track" aria-hidden="true">
                                    <span
                                        className="mc-execution-fill"
                                        style={{
                                            width: `${(mixedSteps.filter((s) => s.status === 'completed' || s.status === 'skipped').length / mixedSteps.length) * 100}%`,
                                            background: chrome.accent,
                                        }}
                                    />
                                </span>
                            </span>
                        </div>
                        {mixedSteps.map((st) => (
                            <div key={st.index} data-testid={`coding-step-${st.index}`} data-status={st.status} className="mc-execution-step">
                                <span className="aap-step-icon" aria-hidden="true"><CodingStepMark status={st.status} live={true} /></span>
                                <span className="aap-step-index" aria-hidden="true">{`T${st.index}`}</span>
                                <span className="aap-step-summary">
                                    <span className="mc-execution-step-title">{st.title}</span>
                                    {st.summary ? <small className="mc-execution-step-summary">{st.summary}</small> : null}
                                </span>
                                <span className="aap-step-status">{st.status === 'completed' ? '已完成' : st.status === 'running' ? '进行中' : st.status === 'failed' ? '失败' : '待确认'}</span>
                            </div>
                        ))}
                    </div>
                </CodingWorkbenchControlPanel>
            </div>
        </div>
        </div>
    </div>,
)
