// Dev-only preview of the full product app. Never loaded by the product build;
// open `app-preview.html` via vite dev. Wails globals are shimmed so the real
// App mounts in a plain browser for UI review.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type AnyFn = (...args: any[]) => unknown;

// Name-shaped defaults so broad calls stay usable without fixtures:
// lists return [], singletons return null, booleans false, counters 0.
function smartDefault(name: string): unknown {
    if (/^(Is|Has|Can|Should|Check|Exists)/.test(name)) return false;
    if (/^Count/.test(name)) return 0;
    if (/(List|Find|All|Search)s?$/.test(name)) return [];
    return null;
}

// Minimal config so the app leaves the loading gate without the real backend.
const CONFIG_FIXTURE = {
    projects: [],
    current_project: '',
    active_tool: 'claude',
    default_tool: 'claude',
    default_launch_mode: 'local',
    language: 'zh-Hans',
    hide_startup_popup: true,
    hide_maclaw_llm_popup: true,
    onboarding_done: true,
    show_codex: true, show_opencode: true, show_codebuddy: true, show_iflow: true, show_kilo: true,
    claude: { models: [], current_model: '', api_key: '', base_url: '' },
    check_update_on_startup: false,
    pause_env_check: true,
    env_check_done: true,
    remote_enabled: false,
    power_optimization: false,
    workstation_mode: false,
    ui_zoom_factor: 0,
};

// Opt-in task rows for reviewing the task list itself (selection frame,
// context menu, folder grouping): open app-preview.html?fixtures=tasks.
// Default preview stays empty so product states are not faked silently.
const TASK_FIXTURES_ENABLED =
    typeof window !== 'undefined' && window.location.search.includes('fixtures=tasks');
const TASK_FIXTURES = [
    {
        id: 'task-ams-1',
        name: '查看当前前后端定时任务项都设置在哪些地方',
        project_path: 'D:/work/tasks/ams/view-current',
        working_dir: 'D:/work/tasks/ams',
        tags: ['task_management'],
        created_at: '2026-11-20T10:00:00Z',
        preview: '定时任务设置位置',
        has_output: true,
    },
    {
        id: 'task-ams-2',
        name: '分析',
        project_path: 'D:/work/tasks/ams/analyze',
        working_dir: 'D:/work/tasks/ams',
        tags: ['task_management'],
        created_at: '2026-11-19T10:00:00Z',
        preview: '分析结果',
    },
    {
        id: 'task-ams-3',
        name: '模块操作列选择默认展示设置',
        project_path: 'D:/work/tasks/ams/module-column',
        working_dir: 'D:/work/tasks/ams',
        tags: ['task_management'],
        created_at: '2026-11-19T09:00:00Z',
        preview: '模块操作列',
    },
    {
        id: 'task-ams-4',
        name: '请帮我开发一个热门网站',
        project_path: 'D:/work/tasks/ams/hot-site',
        working_dir: 'D:/work/tasks/ams',
        tags: ['coding_dev'],
        created_at: '2026-11-17T09:00:00Z',
        preview: '热门网站开发',
    },
];

const appProxy: Record<string, AnyFn> = new Proxy({}, {
    get(_target, prop: string) {
        return (...args: unknown[]) => {
            const gw = window as unknown as { __maclawCalls?: string[] };
            const log = gw.__maclawCalls ?? (gw.__maclawCalls = []);
            log.push(`${prop}(${JSON.stringify(args)?.slice(0, 160)})`);
            if (log.length > 400) log.splice(0, log.length - 400);
            if (prop === 'LoadConfigForUI' || prop === 'LoadConfig') return Promise.resolve({ ...CONFIG_FIXTURE });
            if (prop === 'GetUIZoomFactor') return Promise.resolve(0);
            // Keep the "来，配置一下 MaClaw 吧" LLM-setup wizard out of the
            // preview — it legitimately fires when the LLM ping fails.
            if (prop === 'PingMaclawLLM') return Promise.resolve({ online: true });
            if (TASK_FIXTURES_ENABLED) {
                // The task list blocks row opens until the assistant reports
                // ready; fake the handshake so clicks select a task.
                if (prop === 'ListTasks') return Promise.resolve(TASK_FIXTURES);
                if (prop === 'IsAIAssistantReady') return Promise.resolve(true);
                if (prop === 'GetAIAssistantInitStatus') return Promise.resolve('ready');
                if (prop === 'ResumeTask') return Promise.resolve(true);
                // App's createTask reads created.project_path and treats a
                // miss as a creation failure — shape the result like a task.
                if (prop === 'CreateTask') return Promise.resolve({
                    name: String(args[0] || '新任务'),
                    project_path: `D:/work/tasks/preview-created-${Date.now()}`,
                    tags: ['task_management'],
                    created_at: new Date().toISOString(),
                });
            }
            return Promise.resolve(smartDefault(prop));
        };
    },
});

// Event registry so the reviewer can fire backend events from the console:
//   window.__maclawEmit('env-check-done')
const eventHandlers = new Map<string, Array<(data: unknown) => void>>();
const runtimeShim: Record<string, AnyFn> = {
    EventsOn: (name: string, cb: (data: unknown) => void) => {
        const list = eventHandlers.get(name) ?? [];
        list.push(cb);
        eventHandlers.set(name, list);
        return () => {
            const cur = eventHandlers.get(name) ?? [];
            const idx = cur.indexOf(cb);
            if (idx !== -1) cur.splice(idx, 1);
        };
    },
    EventsOnMultiple: (name: string, cb: (data: unknown) => void) => runtimeShim.EventsOn(name, cb),
    EventsOff: (name: string) => { eventHandlers.delete(name); },
    EventsEmit: () => {},
    LogPrint: () => {}, LogTrace: () => {}, LogDebug: () => {},
    LogInfo: () => {}, LogWarning: () => {}, LogError: () => {}, LogFatal: () => {},
    WindowGetSize: () => Promise.resolve({ w: 1440, h: 900 }),
    WindowGetPosition: () => Promise.resolve({ x: 0, y: 0 }),
    WindowIsMaximised: () => Promise.resolve(false),
    WindowIsFullscreen: () => Promise.resolve(false),
    WindowSetSize: () => {}, WindowHide: () => {}, WindowShow: () => {},
    WindowCenter: () => {}, WindowToggleMaximise: () => {},
    WindowUnmaximise: () => {}, WindowMaximise: () => {},
    Quit: () => {}, BrowserOpenURL: () => {},
    ClipboardGetText: () => Promise.resolve(''),
    ClipboardSetText: () => Promise.resolve(true),
    Environment: () => Promise.resolve({ buildType: 'dev', platform: 'windows', arch: 'amd64' }),
};

const globalWindow = window as unknown as Record<string, unknown>;
globalWindow['go'] = { main: { App: appProxy } };
// wails3-bridge shim: wailsjs/runtime/runtime.js (v3bridge.js) routes every
// call through window.__maclawV3Runtime, which index.html preloads from
// /wails/runtime.js — a URL only the Wails asset server serves. Point the
// same promise at the shim so EventsOn/effects resolve in the plain browser.
globalWindow['__maclawV3Runtime'] = Promise.resolve({
    Call: {
        ByName: (name: string, ...args: unknown[]) => {
            const method = (name || '').split('.').pop() || '';
            return (appProxy as Record<string, AnyFn>)[method](...args);
        },
    },
});
globalWindow['runtime'] = runtimeShim;
globalWindow['__maclawEmit'] = (name: string, data?: unknown) => {
    for (const cb of eventHandlers.get(name) ?? []) cb(data);
};

void import('../main');

// Let the startup flow pass its env-check gate like the real backend would.
setTimeout(() => {
    for (const cb of eventHandlers.get('env-check-done') ?? []) cb(undefined);
}, 1200);
