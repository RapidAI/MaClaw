// Dev-only preview for the Desktop Bot workspace styling. Never loaded by the
// product app or build; open `desktop-bot-preview.html?theme=dark` via vite dev.
// Wails globals are shimmed so the generated bindings resolve against fixtures.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { DialogProvider } from '../components/CustomDialog'
import { DesktopBotWorkspace } from '../components/bots/DesktopBotWorkspace'
import { MainTopHeader } from '../components/layout/MainTopHeader'

type PreviewBot = { id: string; title: string; description: string; instance_id: string; created_at?: string }

const params = new URLSearchParams(window.location.search)
const theme = params.get('theme') === 'dark' ? 'dark' : 'light'
const scheme = theme === 'dark' ? 'graphite' : ''

const bots: PreviewBot[] = [
    { id: 'bot_ops', title: 'Scheduler Sister', description: 'Travel and schedule portals: check in, save spreadsheets, and file weekly summaries.', instance_id: 'i1', created_at: '2026-10-01T09:30:00+08:00' },
    { id: 'bot_mods', title: 'Forum Handy', description: 'Community moderation: refresh the queue, clear the backlog, and record markdown. This is a multilingual note for testing overflow.', instance_id: 'i2', created_at: '2026-09-12T18:05:00+08:00' },
    { id: 'bot_data', title: 'Data Assistant', description: 'Pull web reports into Excel on the desktop every morning.', instance_id: 'i3' },
]

// ?bots=0 renders the workspace with no bots at all (empty-list state).
const botList = params.get('bots') === '0' ? [] : bots

// The arranged order, as the desktop app keeps it on this computer.
let previewBotOrder: string[] = (params.get('order') || '').split(',').map(item => item.trim()).filter(Boolean)

// A small valid desktop-looking PNG so BotShot's ReadDesktopBotShot path renders.
const SHOT_PNG_BASE64 = 'iVBORw0KGgoAAAANSUhEUgAAAEAAAAAoCAIAAADBrGu+AAAAUklEQVR4nO3PQQkAIBAAQVMYwAC+DWMM8xjDGGYyxXEIA/tfpsx9Q+vrhFYAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAC+A0QPwgG1ja8DyA4guweCrirTh/1q+QAAAABJRU5ErkJggg=='

const messages: any[] = [
    { id: 'm1', role: 'user', content: "Help me check in for the flight tomorrow morning at seven-thirty, and put the itinerary PDF on the 'Itinerary' folder of the desktop when you're done." },
    { id: 'm2', role: 'assistant', content: "I've got it. First I'll open the airline's check-in page, confirm seat 12A, then save the itinerary into the 'Itinerary' folder.\nOnce the morning run finishes I'll tell you where the file is.", ack: true, phase: 'plan' },
    { id: 'm3', role: 'user', content: 'Choose between two options: take a screenshot first before acting; or just do it and show results at the end.' },
    { id: 'm4', role: 'assistant', content: '**The itinerary PDF has been written to the desktop.**\n- Check-in completed, seat 12A\n- Itinerary: `D:\\MaClaw\\Desktop\\Itinerary\\2026-10-14-flight.pdf`', phase: 'execute', localPaths: ['D:\\MaClaw\\Desktop\\Itinerary\\2026-10-14-flight.pdf'] },
]

// A bot to exercise the harder conversation states: an inline desktop shot
// (BotShot preview), an askUser choice card, and a failed reply.
const modsMessages: any[] = [
    { id: 'n1', role: 'user', content: 'Load the backend at 10 p.m. and clear the pending moderation queue.' },
    {
        id: 'n2',
        role: 'assistant',
        content: "**The cleanup just wrapped up**, with 214 posts processed.",
        phase: 'execute',
        shotPaths: ['D:\\MaClaw\\shots\\2026-10-13-queue.png'],
    },
    { id: 'n3', role: 'user', content: 'Queued again a little later: 12 backlogs unprocessed.' },
    {
        id: 'n4',
        role: 'assistant',
        content: "Do you need me to shut down the external backfill link first before I do the direct cleanup?",
        phase: 'execute',
        askUser: { options: ['Close first, then clean up', 'Clean up directly, link untouched'] },
    },
    { id: 'n5', role: 'user', content: 'Rewrite the backup: 12 backlogs unprocessed.' },
    { id: 'n6', role: 'assistant', content: 'The desktop is busy and cannot complete this task. No actions were taken.', failed: true },
]

const messagesByBot: Record<string, any[]> = { bot_ops: messages, bot_mods: modsMessages }

// ?feed=1 seeds bot-to-bot traffic so the 协作动态 cards render: a six-report
// group (the screenshot case), a file-carrying group, a server status row and
// a one-report alert group, with a normal reply between them so grouping has
// to break. ?feedOpen=1 expands the big group for the expanded look.
const feedMessages: any[] = [
    { id: 'feed_1', role: 'assistant', chat: true, content: 'Bot 2 交代：把《钢铁黎明》主线打完，结算要拿到 EXTRACTED。', feed: { from: 'Bot 2', to: 'Scheduler Sister', word: '交代' } },
    { id: 'feed_2', role: 'assistant', chat: true, content: '发给 Bot 3（交代）：打《钢铁黎明》主线，结算目标 EXTRACTED。' },
    { id: 'feed_3', role: 'assistant', chat: true, content: 'Bot 3 进展：通讯塔已摧毁，军官还在沙袋墙后面，正在绕后压枪线。', feed: { from: 'Bot 3', to: 'Scheduler Sister', word: '进展' } },
    { id: 'feed_4', role: 'assistant', chat: true, content: 'Bot 3 卡住了：军官会向缺口靠过来，得沿西墙外侧撤才打得过。', feed: { from: 'Bot 3', to: 'Scheduler Sister', word: '卡住了' } },
    { id: 'feed_5', role: 'assistant', chat: true, content: 'Bot 2 说：卡点在南门内侧，拆完塔停在缺口收他。', feed: { from: 'Bot 2', to: 'Scheduler Sister', word: '说' } },
    { id: 'feed_6', role: 'assistant', chat: true, content: 'Bot 3 完成了：主线打完了。结算 EXTRACTED：通讯塔已摧毁，军官已击毙，已登上撤离直升机。终局坐标 872,531，倒计时 07:46，用时 13 秒，剩余生命 100。\n附件：钢铁黎明-终局.png', feed: { from: 'Bot 3', to: 'Scheduler Sister', word: '完成了', noteId: 'note_feed_final', stored: ['钢铁黎明-终局.png'] } },
    { id: 'feed_note', role: 'assistant', content: '这一轮协作的记录都在上面；需要的话我可以把复盘整理成文档。' },
    { id: 'feed_7', role: 'assistant', chat: true, content: 'Bot 3 交来文件：结算截图和复盘笔记都导出来了。\n附件：钢铁黎明-结算.png、钢铁黎明-复盘.md', feed: { from: 'Bot 3', to: 'Scheduler Sister', word: '交来文件', noteId: 'note_feed_preview', stored: ['钢铁黎明-复盘.md'] } },
    { id: 'feed_8', role: 'assistant', chat: true, content: '已在服务器上开始做这件（run_feed_preview），结算报告一会儿就回。' },
    { id: 'feed_9', role: 'assistant', chat: true, content: 'Bot 3 卡住了：登录要验证码，我这边过不去，先停在这里。', feed: { from: 'Bot 3', to: 'Scheduler Sister', word: '卡住了' } },
]
if (params.get('feed') === '1') messagesByBot.bot_ops = [...messages, ...feedMessages]

const schedules = [
    { id: 't1', name: 'Check flight status', action: 'Open the airline website, check the flight status, and send a summary in the conversation.', interval_minutes: 0, hour: 7, minute: 30, day_of_week: -1, next_run_at: '2026-10-14T07:30:00+08:00' },
    { id: 't2', name: 'Weekly report cleanup', action: 'Consolidate the weekly data report into one spreadsheet on the desktop.', interval_minutes: 10080, hour: 9, minute: 0, day_of_week: 1, next_run_at: '2026-10-19T09:00:00+08:00', status: 'paused' },
];

(window as any).runtime = {
    EventsOnMultiple() { return () => undefined },
    EventsOn() { return () => undefined },
    EventsOff() {},
    BrowserOpenURL() {},
} as any

// Proxy shim so any generated binding the tree touches resolves harmlessly.
function shimApp(): any {
    // ?credits=low|empty drives the credit readout into notice states.
    const creditsMode = params.get('credits') || ''
    const credits = creditsMode === 'empty'
        ? { applies: true, unlimited: false, limit: 1200, used: 1200, remaining: 0 }
        : creditsMode === 'low'
            ? { applies: true, unlimited: false, limit: 1200, used: 1120, remaining: 80 }
            : { applies: true, unlimited: false, limit: 1200, used: 640, remaining: 560 }
    const hubCredits = { active: true, credits_total: credits.limit, credits_used: credits.used, credits_remaining: credits.remaining }
    const base: Record<string, any> = {
        ListDesktopBots: async () => botList,
        // 排好的顺序。?order=bot_data,bot_ops 预置一个；拖动后保存下来，
        // 「按名字排序」按钮随之出现，点一下回到默认的名字顺序。
        LoadDesktopBotOrder: async () => previewBotOrder,
        SaveDesktopBotOrder: async (_userId: string, ids: string[]) => { previewBotOrder = Array.isArray(ids) ? ids.slice() : [] },
        ClearDesktopBotOrder: async () => { previewBotOrder = [] },
        CreateDesktopBot: async (name: string, description: string) => ({ id: 'bot_new', title: name, description, instance_id: '' }),
        GetDesktopBotBusy: async () => ({ seq: 1, marks: [{ bot_id: 'bot_ops', count: 1 }] }),
        GetActiveDesktopRuns: async () => [{ bot_id: 'bot_ops', run_id: 'r1', started_at: '2026-10-13T08:30:00+08:00' }],
        // ?busy=bot_ops puts that bot in a working state, so the row lamp and
        // the header lamp can be looked at.
        ListDesktopBotActiveRuns: async (botId: string) => (params.get('busy') === botId
            ? [{ run_id: 'r_busy', status: 'running', phase: 'execute', started_at: '2026-10-13T08:30:00+08:00' }]
            : []),
        QueryDesktopBotTaskStatus: async () => "'Scheduler Sister' is still processing the check-in process; screenshots will appear once they are produced.",
        GetDesktopBotCredits: async () => credits,
        GetHubLLMServiceStatus: async () => hubCredits,
        RefreshHubLLMServiceStatus: async () => hubCredits,
        ListDesktopBotSchedules: async () => schedules,
        WatchDesktopBot: async () => ({
            novnc_url: 'data:text/html;charset=utf-8,' + encodeURIComponent(fakeDesktopHtml()),
            user_control: false,
        }),
        ReadDesktopBotShot: async () => ({ mime: 'image/png', data: SHOT_PNG_BASE64 }),
        GetDesktopBotLLM: async () => ({ mode: 'custom', name: 'DeepSeek', model: 'deepseek-flash', key_set: true }),
        GetMaclawLLMProviders: async () => ({
            providers: [
                { name: 'DeepSeek', url: 'https://api.deepseek.com/v1', key: 'sk-preview', model: 'deepseek-chat', protocol: 'openai', models: ['deepseek-chat', 'deepseek-flash', 'deepseek-reasoner'] },
                { name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', key: 'sk-qwen', model: 'qwen-max', protocol: 'openai', models: ['qwen-max', 'qwen-plus'] },
                { name: 'Hub 线路', url: 'https://hub.example/v1', key: 'hub-key', model: 'hub-alias-1', protocol: 'openai', is_hub_service: true },
            ],
            current: 'DeepSeek',
        }),
        FetchProviderModels: async () => [],
        // ?netlocked=1 shows the tenant-locked network tab.
        GetDesktopProxyMode: async () => (params.get('netlocked') === '1'
            ? { mode: 'direct', route: 'direct', user_route: 'smart', tenant_default: 'direct', proxy_url: '', locked: true }
            : { mode: 'smart', route: 'smart', user_route: 'smart', tenant_default: 'smart', proxy_url: '', locked: false }),
        SaveDesktopProxyMode: async (route: string, proxyUrl: string) => ({ mode: route, route, user_route: route, tenant_default: 'smart', proxy_url: proxyUrl || '', locked: false }),
        // ?netbot=direct gives this MBot its own route; the default follows the account.
        GetBotNetwork: async () => (params.get('netbot') === 'direct'
            ? { bot_id: 'bot-preview', route: 'direct', proxy_url: '', effective_route: 'direct', effective_proxy_url: '', account_route: 'smart', tenant_default: 'smart', locked: false }
            : { bot_id: 'bot-preview', route: 'default', proxy_url: '', effective_route: 'smart', effective_proxy_url: '', account_route: 'smart', tenant_default: 'smart', locked: false }),
        SaveBotNetwork: async (botId: string, route: string, proxyUrl: string) => ({
            bot_id: botId,
            route,
            proxy_url: proxyUrl || '',
            effective_route: route === 'default' ? 'smart' : route,
            effective_proxy_url: '',
            account_route: 'smart',
            tenant_default: 'smart',
            locked: false,
        }),
        // ?pcruns=N seeds a running-task count; ?pcreset=0 hides the reset action.
        GetDesktopComputer: async () => ({
            restart_allowed: true,
            reset_allowed: params.get('pcreset') !== '0',
            active_runs: Number(params.get('pcruns') || 0) || 0,
        }),
        // ?pcnotice=done shows the finished-action banner; ?pcnotice=fail the error one.
        RestartDesktopComputer: async () => {
            if (params.get('pcnotice') === 'fail') throw new Error('这台电脑暂时联系不上，请稍后再试。')
            return { ok: true, busy: false }
        },
        ResetDesktopComputer: async () => ({ ok: true, busy: false }),
        LoadConfig: async () => ({ remote_hub_url: 'https://hub.example' }),
        // ?rooms=0 hides the top-header 群聊 entry (the real gate is this hub
        // features read; on by default so the moved entry stays reachable here).
        GetBotCollabFeatures: async () => ({ assignments: false, peer_review: false, say: false, rooms: params.get('rooms') !== '0' }),
        // ?roomsDialog=… fixtures: two rooms exercise the card list (a CJK name
        // and an overlong name for the ellipsis path); roomsDialog=empty reads
        // none so the empty state renders. One transcript line is stamped an
        // hour ago so the chat shows a today time, one a fixed past day.
        ListBotRooms: async () => params.get('roomsDialog') === 'empty' ? [] : [
            { id: 'room_write', name: '写作组', members: ['bot_ops', 'bot_mods', 'bot_data'], attention: { bot_mods: 'mentions', bot_data: 'off' }, created_at: '2026-11-20T09:30:00+08:00' },
            { id: 'room_daily', name: 'Daily morning run review across three desktops — overlong name to exercise the ellipsis', members: ['bot_ops', 'bot_data', 'bot_mods'], attention: {}, created_at: '2026-11-25T18:05:00+08:00' },
        ],
        ListBotSaid: async (roomId: string) => roomId === 'room_write' ? [
            { id: 's1', from: 'human', target: roomId, kind: 'room', text: '请大家先看一下今天的日程，然后各自报一下空闲时间段。', created_at: '2026-11-27T09:12:00+08:00' },
            { id: 's2', from: 'bot_ops', target: roomId, kind: 'say', text: '收到。我这边上午 10 点到 12 点有空，可以先做行程核对。', created_at: new Date(Date.now() - 3600e3).toISOString() },
            { id: 's3', from: 'bot_mods', target: roomId, kind: 'say', text: '我可以只在被 @ 的时候处理版务类请求，其余保持静默。', created_at: '2026-11-27T14:05:00+08:00' },
        ] : [],
        SaveBotRoom: async (id: string, name: string, members: string[], attention: Record<string, string>) => ({ id: id || 'room_new', name, members, attention, created_at: '' }),
        DeleteBotRoom: async () => undefined,
        PostBotRoomMessage: async (roomId: string, text: string) => ({ message: { id: `m${Date.now()}`, from: 'human', target: roomId, kind: 'room', text, created_at: new Date().toISOString() }, woken: ['bot_ops'] }),
        // The 搜索引擎 tab: the free defaults plus the paid engines, one of
        // them with a saved key so the key row renders in its saved state.
        GetBotSearchEngines: async () => ({
            preset: 'mainland',
            mode: 'priority',
            default_engine_ids: ['bing_cn', 'baidu'],
            engines: [
                { id: 'bing_cn', name: 'Bing', enabled: true, priority: 1, transport: 'http_html', needs_api_key: false, has_api_key: false },
                { id: 'baidu', name: '百度', enabled: true, priority: 2, transport: 'http_html', needs_api_key: false, has_api_key: false },
                { id: 'duckduckgo', name: 'DuckDuckGo', enabled: false, priority: 3, transport: 'http_html', needs_api_key: false, has_api_key: false },
                { id: 'yuanbao', name: '元宝搜索', enabled: false, priority: 4, transport: 'api', needs_api_key: true, has_api_key: false },
                { id: 'brave', name: 'Brave Search API', enabled: true, priority: 5, transport: 'api', needs_api_key: true, has_api_key: true },
                { id: 'serper', name: 'Serper（Google API）', enabled: false, priority: 6, transport: 'api', needs_api_key: true, has_api_key: false },
                { id: 'tinyfish', name: 'TinyFish', enabled: false, priority: 7, transport: 'api', needs_api_key: true, has_api_key: false },
                { id: 'tavily', name: 'Tavily', enabled: false, priority: 8, transport: 'api', needs_api_key: true, has_api_key: false },
            ],
        }),
        // The probe runs on the Hub: it answers with the outcome, never
        // with the key. ?searchTest=fail answers with a rejected key so
        // the error state is reachable in the preview.
        TestBotSearchEngine: async (req: { engine_id?: string; api_key?: string }) => {
            const failed = params.get('searchTest') === 'fail';
            return {
                engine_id: req?.engine_id ?? 'brave',
                name: 'Brave Search API',
                transport: 'api',
                ok: !failed,
                duration_ms: 412,
                result_count: failed ? 0 : 3,
                message: failed ? 'Brave Search API test failed: credentials were rejected' : 'Brave Search API test passed with 3 results',
                error: failed ? 'credentials were rejected' : '',
                preview_title: failed ? '' : 'Go - The Programming Language',
                preview_url: failed ? '' : 'https://go.dev/',
                preview_snippet: failed ? '' : 'Build simple, secure, scalable systems with Go.',
            };
        },
    }
    const handler: ProxyHandler<Record<string, any>> = {
        get(target, prop: string) {
            if (prop in target) return target[prop]
            return (..._args: any[]) => Promise.resolve(undefined)
        },
    }
    return new Proxy(base, handler)
}

function fakeDesktopHtml(): string {
    return '<!doctype html><html><body style="margin:0;background:#0e1524;color:#dbe4f3;font-family:Segoe UI,sans-serif;display:flex;align-items:center;justify-content:center;height:100vh"><div style="text-align:center"><div style="font-size:44px">🖥️</div><div style="margin-top:10px;opacity:.8">Simulated cloud desktop 1440×900</div></div></body></html>'
}

(window as any).go = { main: { App: shimApp() } }

// Seed the transcript so the conversation has content to style.
localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({ preview: messagesByBot }))

// ?unread=bot_ops leaves that bot's replies unseen, so the row dot can be
// looked at; every other bot's replies are written as already seen.
const unreadBot = (params.get('unread') || '').trim()
if (unreadBot) {
    const replyIds = (items: any[]) => items
        .filter(item => item.role === 'assistant' && !item.pending && !item.understood)
        .map(item => item.id)
    const seen: Record<string, string[]> = {}
    for (const [botId, items] of Object.entries(messagesByBot)) {
        if (botId === unreadBot) continue
        seen[botId] = replyIds(items)
    }
    localStorage.setItem('maclaw.desktopBotUnread.v1', JSON.stringify({ adopted: true, seen: { preview: seen } }))
}

const host = document.getElementById('root')!
host.setAttribute('data-ai-theme', theme)
if (scheme) host.setAttribute('data-ai-dark-scheme', scheme)

createRoot(host).render(
    <div id="App" data-ai-theme={theme} data-ai-dark-scheme={theme === 'dark' ? scheme : undefined} style={{ flexDirection: 'column' } as any}>
        <DialogProvider>
            {/* 群聊入口现在住在顶栏；预览补上同一顶栏，入口与真实 bots 页签一致。 */}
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
                handleWindowHide={() => {}}
                handleWindowMaximizeToggle={() => {}}
                windowMaximized={false}
            />
            {/* ?list=0 exercises the bots-tab sidebar collapse (header toggle /
                Ctrl+Shift+B): the whole left toolbar — nav rail AND this list —
                tucks away and the chat takes the freed width. */}
            <DesktopBotWorkspace lang="zh-Hans" userId="preview" listCollapsed={params.get('list') === '0'} />
        </DialogProvider>
    </div>,
)

// ?settings=model|network|computer opens the Settings dialog on that tab, for
// looking at the dialog itself rather than the workspace behind it.
const settingsTab = params.get('settings')
if (settingsTab === 'model' || settingsTab === 'network' || settingsTab === 'computer' || settingsTab === 'search') {
    const deadline = Date.now() + 15000
    const tick = window.setInterval(() => {
        const trigger = document.querySelector<HTMLButtonElement>('[data-testid="desktop-bot-llm"]')
        if (!trigger) {
            if (Date.now() > deadline) window.clearInterval(tick)
            return
        }
        window.clearInterval(tick)
        trigger.click()
        if (settingsTab !== 'model') {
            const tabTick = window.setInterval(() => {
                const tab = document.querySelector<HTMLButtonElement>(`[data-testid="bot-settings-tab-${settingsTab}"]`)
                if (!tab) {
                    if (Date.now() > deadline) window.clearInterval(tabTick)
                    return
                }
                window.clearInterval(tabTick)
                tab.click()
                // ?confirm=restart|reset opens that confirm step, to look at the
                // question rather than the tab that leads to it.
                const confirmStep = params.get('confirm')
                if (settingsTab === 'computer' && (confirmStep === 'restart' || confirmStep === 'reset')) {
                    const confirmTick = window.setInterval(() => {
                        const go = document.querySelector<HTMLButtonElement>(`[data-testid="bot-computer-${confirmStep}"]`)
                        if (!go) {
                            if (Date.now() > deadline) window.clearInterval(confirmTick)
                            return
                        }
                        window.clearInterval(confirmTick)
                        go.click()
                        // ?pcdone=1 also presses the confirm action, to see the
                        // banner a finished restart leaves behind.
                        if (params.get('pcdone') === '1') {
                            const doneTick = window.setInterval(() => {
                                const run = document.querySelector<HTMLButtonElement>(`[data-testid="bot-computer-confirm-${confirmStep}-go"]`)
                                if (!run) {
                                    if (Date.now() > deadline) window.clearInterval(doneTick)
                                    return
                                }
                                window.clearInterval(doneTick)
                                if (confirmStep === 'reset') {
                                    document.querySelector<HTMLInputElement>('[data-testid="bot-computer-reset-ack"]')?.click()
                                }
                                setTimeout(() => run.click(), 50)
                            }, 100)
                        }
                    }, 100)
                }
            }, 100)
        }
    }, 100)
}

if (params.get('panel') === '1') {
    const deadline = Date.now() + 15000
    const tick = window.setInterval(() => {
        const row = document.querySelector<HTMLElement>('[data-testid="desktop-bot-bot_ops"]')
        const chip = document.querySelector<HTMLButtonElement>('[data-testid="desktop-bot-open-desktop"]')
        if (!row) {
            if (Date.now() > deadline) window.clearInterval(tick)
            return
        }
        if (!chip) {
            row.querySelector<HTMLButtonElement>('button.desktop-bot-workspace__open')?.click()
            if (Date.now() > deadline) window.clearInterval(tick)
            return
        }
        window.clearInterval(tick)
        chip.click()
    }, 400)
}

// ?feedOpen=1 expands the first 协作动态 group, to look at the item rows and
// the full-text wells rather than the collapsed card.
if (params.get('feedOpen') === '1') {
    const deadline = Date.now() + 15000
    const tick = window.setInterval(() => {
        const group = document.querySelector<HTMLDetailsElement>('[data-testid="desktop-bot-feed-group"]')
        if (!group) {
            if (Date.now() > deadline) window.clearInterval(tick)
            return
        }
        window.clearInterval(tick)
        group.open = true
    }, 300)
}

// ?roomsDialog=list|empty|new|chat|edit opens the group-chat dialog in that
// state: the top-header 群聊 entry first, then the in-dialog navigation that
// lands on the requested view. The entry registers only once a bot is
// selected (the bridge gates on !!selected), so select the first bot on the
// way through.
const roomsDialog = params.get('roomsDialog')
if (roomsDialog) {
    const deadline = Date.now() + 15000
    const tick = window.setInterval(() => {
        const entry = document.querySelector<HTMLButtonElement>('[data-testid="bot-rooms-open"]')
        if (!entry) {
            document.querySelector<HTMLButtonElement>('[data-testid="desktop-bot-bot_ops"] button.desktop-bot-workspace__open')?.click()
            if (Date.now() > deadline) window.clearInterval(tick)
            return
        }
        window.clearInterval(tick)
        entry.click()
        const inner: Record<string, string> = {
            new: '[data-testid="bot-room-new"]',
            chat: '[data-testid^="bot-room-open-"]',
            edit: '[data-testid^="bot-room-edit-"]',
        }
        const selector = inner[roomsDialog]
        if (!selector) return
        const step = window.setInterval(() => {
            const button = document.querySelector<HTMLButtonElement>(selector)
            if (!button) {
                if (Date.now() > deadline) window.clearInterval(step)
                return
            }
            window.clearInterval(step)
            button.click()
        }, 100)
    }, 200)
}
