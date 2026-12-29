// @vitest-environment jsdom
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import type { ReactElement } from 'react';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { DialogProvider } from '../CustomDialog';
import { ToastProvider } from '../Toast';
import { EVENT_DESKTOP_STAGE_CLOSED } from '../../constants/events';

// Loose signatures: these mocks are exercised with mockResolvedValue,
// mockImplementation, and promise-resolve captures across tests, so no single
// strict parameter list type-checks for all call sites.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const sendTask = vi.hoisted(() => vi.fn<(...args: any[]) => any>());
const sentTurnRequestIds = vi.hoisted(() => [] as string[]);
const continueSessionSent = vi.hoisted(() => vi.fn<(session: string) => void>());
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const understandTask = vi.hoisted(() => vi.fn<(...args: any[]) => any>());
const classifyWorkStop = vi.hoisted(() => vi.fn<(...args: any[]) => any>());
const armSchedule = vi.hoisted(() => vi.fn(async (_botId?: string, _name?: string, _rest?: unknown): Promise<string> => 'task-1'));
const listSchedules = vi.hoisted(() => vi.fn(async (_botId?: string) => [] as Array<{ id: string; name: string; action: string; interval_minutes: number; hour: number; minute: number; day_of_week: number; next_run_at?: string; status?: string }>));
// 中继文件：详情面板「中继文件」tab 读的是本机保存的中继记录。
const listRelayFiles = vi.hoisted(() => vi.fn(async (_botId?: string) => [] as Array<Record<string, unknown>>));
const deleteSchedule = vi.hoisted(() => vi.fn(async (_botId?: string, _taskId?: string) => undefined));
const pauseSchedule = vi.hoisted(() => vi.fn(async (_botId?: string, _taskId?: string) => undefined));
const resumeSchedule = vi.hoisted(() => vi.fn(async (_botId?: string, _taskId?: string) => undefined));
type WatchMock = { novnc_url: string; user_control: boolean; attention_reason?: string; scan_reason?: string; scan_direction?: string; desktop_mode?: string; desktop_state?: string; desktop_type?: string; code?: string; input_granted?: boolean };
const wakeBot = vi.hoisted(() => vi.fn(async (_botId?: string, _epoch?: number): Promise<WatchMock | undefined> => ({ novnc_url: '', user_control: false })));
const watchBot = vi.hoisted(() => vi.fn(async (_botId?: string, _epoch?: number): Promise<WatchMock | undefined> => ({ novnc_url: '', user_control: false })));
const androidFrame = vi.hoisted(() => vi.fn(async (_botId?: string): Promise<{ desktop_state?: string; desktop_type?: string; device_name?: string; orientation_name?: string; width?: number; height?: number; image_base64?: string; mime?: string }> => ({ desktop_state: 'asleep', desktop_type: 'android_phone' })));
const setDesktopControl = vi.hoisted(() => vi.fn(async (_botId?: string, _hold?: boolean) => ({ input_granted: true })));
const getScreen = vi.hoisted(() => vi.fn(async (_botId?: string): Promise<{ novnc_url: string; user_control: boolean; attention_reason?: string; desktop_mode: string }> => ({ novnc_url: '', user_control: false, desktop_mode: 'shared' })));
const hubLink = vi.hoisted(() => vi.fn(async () => ({ state: 'connected' }) as Record<string, unknown> | null));
const handBack = vi.hoisted(() => vi.fn(async (_botId?: string): Promise<{ handed_back: boolean; accepted?: boolean; run_id?: string; status?: string; client_message_id?: string; handoff_client_message_id?: string; joined?: boolean; reply?: { text: string; send_to_user?: string } }> => ({ handed_back: true, accepted: true, run_id: 'run_1', status: 'running' })));
const setDesktopMode = vi.hoisted(() => vi.fn(async (_botId?: string, mode?: string) => mode || 'shared'));
const desktopAdmin = vi.hoisted(() => vi.fn(async () => false));
const collabFeatures = vi.hoisted(() => vi.fn(async () => ({ assignments: false, peer_review: false, say: false, rooms: false })));
const listBotSaid = vi.hoisted(() => vi.fn(async (_room?: string): Promise<Array<{ id: string; from: string; target: string; kind: string; message_kind?: string; text: string; created_at: string }>> => []));
const releaseWatch = vi.hoisted(() => vi.fn(async (_botId?: string, _epoch?: number) => undefined));
const saveSecret = vi.hoisted(() => vi.fn(async (_name?: string, _value?: string) => undefined));
const recallSecret = vi.hoisted(() => vi.fn(async (_name?: string) => false));
const fillSecret = vi.hoisted(() => vi.fn(async (_botId?: string, _name?: string) => ({ filled: 'SITE_PASSWORD' })));
type HubDesktopBot = { id: string; title: string; description: string; instance_id: string; created_at?: string; primary?: boolean; color?: string; shape?: string; desktop_mode?: string; node_id?: string; computer_node_id?: string; desktop_type?: string };
const listBots = vi.hoisted(() => vi.fn(async (): Promise<HubDesktopBot[]> => []));
// 网络设置的保存：bot 段走 SaveBotNetwork，账号段走 SaveDesktopProxyMode，
// 两条链各存各的（用例要断言「本段的保存不会碰到另一条」）。
const saveBotNetwork = vi.hoisted(() => vi.fn(async (_botId?: string, _route?: string, _proxyUrl?: string) => ({
    bot_id: _botId ?? '',
    route: _route ?? '',
    proxy_url: _proxyUrl ?? '',
    effective_route: _route || 'smart',
    account_route: 'smart',
    locked: false,
})));
const saveDesktopProxyMode = vi.hoisted(() => vi.fn(async (_route?: string, _proxyUrl?: string) => ({
    mode: _route || 'smart',
    route: _route || 'smart',
    user_route: _route || '',
    proxy_url: _proxyUrl || '',
    locked: false,
})));
const loadBotOrder = vi.hoisted(() => vi.fn(async (_userId?: string): Promise<string[]> => []));
const saveBotOrder = vi.hoisted(() => vi.fn(async (_userId?: string, _ids?: string[]) => undefined));
const clearBotOrder = vi.hoisted(() => vi.fn(async (_userId?: string) => undefined));
const getDesktopComputer = vi.hoisted(() => vi.fn(async (): Promise<{ restart_allowed: boolean; reset_allowed: boolean; active_runs: number; intranet?: boolean }> => ({ restart_allowed: true, reset_allowed: true, active_runs: 0 })));
const resetDesktopComputer = vi.hoisted(() => vi.fn(async (_force: boolean, _kind?: string) => ({ busy: false })));
const listDesktopNodes = vi.hoisted(() => vi.fn(async () => ({ enabled: false, nodes: [] as Array<{ id: string; name: string; mode: string; host?: string; port?: number; user?: string; status: string; active?: boolean; node_id?: string; with_srv?: boolean; desktopd_url?: string; desktopd_addr?: string; desktopd_port?: number; online?: boolean }> })));
const listBotRuntimeNodes = vi.hoisted(() => vi.fn(async () => [] as Array<{ id: string; name: string; kind?: string; host_kind?: string; device_kind?: string; platform?: string; direct_base?: string; advertise_url?: string; version?: string; desktopd_version?: string; srv_version?: string; last_seen?: string; has_srv: boolean; has_desktopd: boolean; online: boolean }>));
const getDesktopBotQuota = vi.hoisted(() => vi.fn(async () => ({ limit: null as number | null, used: 0, cloud_desktop: undefined as boolean | undefined, default_node_id: undefined as string | undefined, default_node_name: undefined as string | undefined })));
const createBot = vi.hoisted(() => vi.fn(async (name: string, description: string, _nodeID?: string): Promise<HubDesktopBot> => ({ id: 'bot_1', title: name, description, instance_id: '' })));
const createBotChoice = vi.hoisted(() => vi.fn(async (name: string, description: string, _color?: string, _shape?: string, _needs?: boolean, _nodeID?: string, _computerNodeID?: string): Promise<HubDesktopBot> => ({ id: 'bot_1', title: name, description, instance_id: '' })));
const listEnvComputers = vi.hoisted(() => vi.fn(async () => [] as Array<{ node_id: string; name?: string; device_kind?: string; online?: boolean }>));
const listSelfDesktopServices = vi.hoisted(() => vi.fn(async () => [] as Array<{ node_id: string; name?: string; online?: boolean; with_srv?: boolean }>));
const setAppearance = vi.hoisted(() => vi.fn(async (_botId?: string, _color?: string, _shape?: string): Promise<{ color?: string; shape?: string }> => ({})));
const renameBot = vi.hoisted(() => vi.fn(async (_id: string, _name: string, _description: string) => undefined));
const deleteBot = vi.hoisted(() => vi.fn(async (_id: string) => undefined));
const openFile = vi.hoisted(() => vi.fn(async (_path?: string) => undefined));
const showFile = vi.hoisted(() => vi.fn(async (_path?: string) => undefined));
const previewFile = vi.hoisted(() => vi.fn(async (_path?: string) => ({ preview_url: '' })));
const readShot = vi.hoisted(() => vi.fn(async (_path?: string) => ({ mime: 'image/png', data: 'iVBORw0KGgo=' })));
const fetchShot = vi.hoisted(() => vi.fn(async (_botId?: string, _id?: string) => ({ mime: 'image/png', data: 'iVBORw0KGgo=' })));
type BotLLMRole = { unused?: boolean; official?: boolean; name?: string; url?: string; key?: string; model?: string; protocol?: string; wire_api?: string };
type BotLLMView = { mode: string; name?: string; url?: string; model?: string; key_set: boolean; warning?: string; roles?: { foreground?: BotLLMRole; background?: BotLLMRole; computer_use?: BotLLMRole; grounder?: BotLLMRole } };
type BotLLMIn = { mode?: string; name?: string; url?: string; key?: string; model?: string; protocol?: string; wire_api?: string; roles?: BotLLMView['roles'] };
const getBotLLM = vi.hoisted(() => vi.fn(async (): Promise<BotLLMView> => ({ mode: 'default', key_set: false })));
type HubCreditsMock = { active: boolean; credits_total?: number; credits_used?: number; credits_remaining?: number };
const getHubCredits = vi.hoisted(() => vi.fn(async (): Promise<HubCreditsMock> => ({ active: false })));
const refreshHubCredits = vi.hoisted(() => vi.fn(async (): Promise<HubCreditsMock> => ({ active: false })));
const getBotCredits = vi.hoisted(() => vi.fn(async () => ({ applies: true, unlimited: true, limit: 0, used: 0, remaining: 0 })));
const loadConfig = vi.hoisted(() => vi.fn(async () => ({ remote_hub_url: 'https://hub.example' })));
const saveBotLLM = vi.hoisted(() => vi.fn(async (input?: BotLLMIn): Promise<BotLLMView> => ({
    mode: input?.mode ?? 'default',
    name: input?.name,
    model: input?.model,
    key_set: !!input?.key,
})));
const listProviders = vi.hoisted(() => vi.fn(async (): Promise<{ providers: Array<Record<string, unknown>>; current: string }> => ({ providers: [], current: '' })));
const fetchProviderModels = vi.hoisted(() => vi.fn(async (..._args: unknown[]): Promise<Array<{ id?: string; name?: string }>> => []));
const persistPreference = vi.hoisted(() => vi.fn(async (_botId?: string, _persona?: string) => undefined));
const queryTaskStatus = vi.hoisted(() => vi.fn(async (_botId?: string, _hint?: string, _lang?: string) => '「下载报表」还在进行。'));
const listBotTasks = vi.hoisted(() => vi.fn(async (_botId?: string) => [] as Array<{ run_id?: string; bot_id?: string; status?: string; task?: string }>));
const listActiveRuns = vi.hoisted(() => vi.fn(async (_botId?: string): Promise<Array<Record<string, unknown>>> => []));
const listSSHState = vi.hoisted(() => vi.fn(async (_botId?: string): Promise<Record<string, unknown>> => ({ scope: 'owner', sessions: [], background_tasks: [] })));
const closeSSHSession = vi.hoisted(() => vi.fn(async (_botId?: string, _sessionId?: string) => undefined));
const killSSHTask = vi.hoisted(() => vi.fn(async (_botId?: string, _taskId?: string) => undefined));
const listTaskRuns = vi.hoisted(() => vi.fn(async (_botId?: string) => [] as Array<Record<string, unknown>>));
const cancelRun = vi.hoisted(() => vi.fn(async (_botId?: string, _runId?: string) => undefined));
const pauseRun = vi.hoisted(() => vi.fn(async (_botId?: string, _runId?: string, _reason?: string): Promise<{ run_id?: string; paused: boolean }> => ({ run_id: _runId, paused: true })));
const cancelCommitment = vi.hoisted(() => vi.fn(async (_botId?: string, _commitmentId?: string) => undefined));
const completeCommitment = vi.hoisted(() => vi.fn(async (_botId?: string, _commitmentId?: string) => undefined));
const cancelQueueItem = vi.hoisted(() => vi.fn(async (_botId?: string, _clientMessageId?: string) => undefined));
const pauseCommitment = vi.hoisted(() => vi.fn(async (_botId?: string, _commitmentId?: string) => undefined));
const resumeCommitment = vi.hoisted(() => vi.fn(async (_botId?: string, _commitmentId?: string) => undefined));
const answerCommitment = vi.hoisted(() => vi.fn(async (_botId?: string, _commitmentId?: string, _answer?: string) => undefined));
const reprioritizeCommitment = vi.hoisted(() => vi.fn(async (_botId?: string, _commitmentId?: string, _priority?: number) => undefined));
const armAdmitCancel = vi.hoisted(() => vi.fn(async (_botId?: string) => undefined));
const armAdmitPause = vi.hoisted(() => vi.fn(async (_botId?: string, _reason?: string) => undefined));
type DesktopBusyMock = { seq: number; marks: Array<{ owner_id?: string; bot_id: string; count: number }>; runs?: string[] };
const getDesktopBusy = vi.hoisted(() => vi.fn(async (_owner?: string): Promise<DesktopBusyMock> => ({ seq: 0, marks: [] })));
const evaluateSupplement = vi.hoisted(() => vi.fn(async (_taskText?: string, _content?: string, _lang?: string): Promise<{ is_supplement?: boolean; decision?: string; instruction?: string } | null> => null));
const appendSupplement = vi.hoisted(() => vi.fn(async (_botId?: string, _runId?: string, _instruction?: string): Promise<{ accepted?: boolean; stage?: string; message?: string; supplement_id?: string } | null> => null));
const getSupplements = vi.hoisted(() => vi.fn(async (_botId?: string, _runId?: string): Promise<Array<{ id: string; state: string; content?: string }>> => []));
const pullCross = vi.hoisted(() => vi.fn(async () => [] as Array<Record<string, unknown>>));
const postCross = vi.hoisted(() => vi.fn(async (..._args: unknown[]): Promise<{ posted: boolean; ask?: string; primary_line: string; names: string[]; notes: Array<Record<string, unknown>> }> => ({ posted: false, ask: '', primary_line: '', names: [], notes: [] })));
const setPrimary = vi.hoisted(() => vi.fn(async (_id?: string): Promise<HubDesktopBot[]> => []));
const claimCross = vi.hoisted(() => vi.fn(async (_botId?: string, _noteId?: string): Promise<{ claimed: boolean; id?: string; from: string }> => ({ claimed: false, from: '' })));
const armCross = vi.hoisted(() => vi.fn(async (_botId?: string, _noteId?: string) => undefined));
const approveCross = vi.hoisted(() => vi.fn(async (_botId?: string, _noteId?: string) => undefined));
const rejectCross = vi.hoisted(() => vi.fn(async (_botId?: string, _noteId?: string) => undefined));
const uploadMaterialChunk = vi.hoisted(() => vi.fn(async (_botId?: string, _uploadId?: string, _name?: string, _offset?: number, total?: number, _data?: string, _allowOversize?: boolean) => ({ received: Number(total || 0), done: true, path: '~/素材/bot_1/demo.png' })));
// 跟进路由（1b132e0d 起）：默认没有接管者，走正常发送链；测试可覆写。
const routeFollowUp = vi.hoisted(() => vi.fn(async (_botId?: string, _content?: string): Promise<{ routed: boolean; to_bot?: string; ask?: string } | null> => null));
const writeAck = vi.hoisted(() => vi.fn(async (_ctx?: { kind?: string }): Promise<string> => ''));
const responseListeners = vi.hoisted(() => ({
    list: [] as Array<(payload: unknown) => void>,
    byEvent: {} as Record<string, (payload: unknown) => void>,
}));
// The GUI's own desktop watch reports the same display the live events
// describe, so every screen event keeps this in step for WatchDesktopBot.
const liveWatchView = vi.hoisted(() => ({
    current: { novnc_url: '', user_control: false, attention_reason: '' } as { novnc_url: string; user_control: boolean; attention_reason?: string; desktop_mode?: string },
}));
// Mirror screenOf's field mapping (desktopBotResultStore.ts).
const syncLiveWatchView = (payload: unknown) => {
    try {
        const data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown> | null;
        if (!data || typeof data !== 'object') return;
        const url = String(data.novnc_url || data.NovncURL || data.desktop_handoff_url || data.DesktopHandoffURL || '');
        const controlKeys = ['user_control', 'desktop_user_control', 'UserControl', 'DesktopUserControl', 'desktop_handoff', 'DesktopHandoff'];
        const hasControlKey = controlKeys.some(key => Object.prototype.hasOwnProperty.call(data, key));
        if (data.cleared === true || data.Cleared === true) {
            liveWatchView.current = { novnc_url: '', user_control: false };
        } else if (url || hasControlKey) {
            liveWatchView.current = {
                novnc_url: url,
                user_control: controlKeys.some(key => data[key] === true),
                attention_reason: String(data.attention_reason || data.desktop_attention_reason || data.AttentionReason || ''),
            };
        }
    } catch { /* malformed payloads still reach the handler */ }
};

vi.mock('../../../wailsjs/go/main/App', () => ({
    StartDesktopBotPlan: (botId: string, session: string) => sendTask(botId, 'start', session),
    SendDesktopBotTask: (...args: unknown[]) => sendTask(...args),
    SendDesktopBotTaskTo: (botId: string, text: string, phase: string, continueSession?: string, askRun?: string, requestId?: string) => {
        continueSessionSent(String(continueSession || ''));
        sentTurnRequestIds.push(String(requestId || ''));
        return askRun ? sendTask(botId, text, phase, askRun) : sendTask(botId, text, phase);
    },
    UnderstandDesktopBotTask: (content: string, phase: string, lang: string, earlier?: string[], persona?: string, catalog?: string) => understandTask(content, phase, lang, earlier || [], persona || '', catalog || ''),
    ClassifyDesktopWorkStop: (text: string, lang: string) => classifyWorkStop(text, lang),
    ArmDesktopBotSchedule: (...args: unknown[]) => armSchedule(...(args as [])) || 'task-1',
    ListDesktopBotSchedules: (botId: string) => listSchedules(botId),
    ListDesktopBotRelayFiles: (botId: string) => listRelayFiles(botId),
    ListDesktopBotActiveRuns: (botId: string) => listTaskRuns(botId),
    ListDesktopBotSSHState: (botId: string) => listSSHState(botId),
    CloseDesktopBotSSHSession: (botId: string, sessionId: string) => closeSSHSession(botId, sessionId),
    KillDesktopBotSSHBackgroundTask: (botId: string, taskId: string) => killSSHTask(botId, taskId),
    DeleteDesktopBotSchedule: (botId: string, taskId: string) => deleteSchedule(botId, taskId),
    PauseDesktopBotSchedule: (botId: string, taskId: string) => pauseSchedule(botId, taskId),
    ResumeDesktopBotSchedule: (botId: string, taskId: string) => resumeSchedule(botId, taskId),
    WatchDesktopBot: (arg: string, epoch?: number) => watchBot(arg, epoch),
    DesktopBotDesktopFrame: (arg: string) => androidFrame(arg),
    DesktopBotAndroidInput: vi.fn(async () => ({ ok: true })),
    SetDesktopBotControl: (botId: string, hold: boolean) => setDesktopControl(botId, hold),
    WakeDesktopBot: (arg: string, epoch?: number) => wakeBot(arg, epoch),
    ReleaseDesktopBotWatch: (arg: string, epoch?: number) => releaseWatch(arg, epoch),
    GetDesktopBotScreen: (botId: string) => getScreen(botId),
    HandBackDesktopBot: (botId: string) => handBack(botId),
    GetHubConnectionState: () => hubLink(),
    ReconnectHub: () => Promise.resolve({ state: 'connected' }),
    SetDesktopBotDesktopMode: (botId: string, mode: string) => setDesktopMode(botId, mode),
    DesktopBotDesktopAdmin: () => desktopAdmin(),
    GetBotCollabFeatures: () => collabFeatures(),
    ListBotSaid: (room?: string) => listBotSaid(room),
    ListBotAssignments: () => Promise.resolve([]),
    SaveBotSecret: (name: string, value: string) => saveSecret(name, value),
    StageDesktopBotSecret: vi.fn(),
    RecallBotSecret: (name: string) => recallSecret(name),
    FillBotSecret: (botId: string, name: string) => fillSecret(botId, name),
    ListDesktopBots: () => listBots(),
    LoadDesktopBotOrder: (userId: string) => loadBotOrder(userId),
    SaveDesktopBotOrder: (userId: string, ids: string[]) => saveBotOrder(userId, ids),
    ClearDesktopBotOrder: (userId: string) => clearBotOrder(userId),
    GetDesktopBotQuota: () => getDesktopBotQuota(),
    CreateDesktopBot: (name: string, description: string) => createBot(name, description),
    CreateDesktopBotWithComputer: (name: string, description: string, _color?: string, _shape?: string, _needs?: boolean, nodeID?: string) => createBot(name, description, nodeID),
    CreateDesktopBotWithComputerChoice: (name: string, description: string, color?: string, shape?: string, needs?: boolean, nodeID?: string, computerNodeID?: string) => createBotChoice(name, description, color, shape, needs, nodeID, computerNodeID),
    GetDesktopEnvComputers: () => listEnvComputers(),
    GetSelfDesktopServices: () => listSelfDesktopServices(),
    SetDesktopBotAppearance: (botId: string, color: string, shape: string) => setAppearance(botId, color, shape),
    GetDesktopBotStyle: vi.fn(),
    SaveDesktopBotStyle: vi.fn(),
    RollbackDesktopBotStyle: vi.fn(),
    RenameDesktopBot: (id: string, name: string, description: string) => renameBot(id, name, description),
    DeleteDesktopBot: (id: string) => deleteBot(id),
    OpenFileOrShowInFolder: (path: string) => openFile(path),
    ShowItemInFolder: (path: string) => showFile(path),
    PreviewTaskResultFile: (path: string) => previewFile(path),
    ForgetDesktopBotFiles: () => Promise.resolve(),
    FetchDesktopBotAttachment: (botId: string, id: string) => fetchShot(botId, id),
    FetchDesktopBotContainerFile: () => Promise.resolve(''),
    RefetchDesktopBotRunImage: () => Promise.resolve(null),
    ReadDesktopBotShot: (path: string) => readShot(path),
    GetDesktopBotLLM: () => getBotLLM(),
    SyncDesktopBotLLM: () => getBotLLM(),
    GetDesktopBotCredits: () => getBotCredits(),
    GetHubLLMServiceStatus: () => getHubCredits(),
    RefreshHubLLMServiceStatus: () => refreshHubCredits(),
    LoadConfig: () => loadConfig(),
    SaveDesktopBotLLM: (input: BotLLMIn) => saveBotLLM(input),
    GetMaclawLLMProviders: () => listProviders(),
    ListDesktopNodes: () => listDesktopNodes(),
    ListBotRuntimeNodes: () => listBotRuntimeNodes(),
    FetchProviderModels: (...args: unknown[]) => fetchProviderModels(...(args as [string, string, string, string])),
    PersistDesktopBotPreference: (botId: string, persona: string) => persistPreference(botId, persona),
    QueryDesktopBotTaskStatus: (botId: string, hint: string, lang: string) => queryTaskStatus(botId, hint, lang),
    ListDesktopBotTasks: (botId: string) => listBotTasks(botId),
    CancelDesktopBotRun: (botId: string, runId: string) => cancelRun(botId, runId),
    PauseDesktopBotRun: (botId: string, runId: string, reason?: string) => pauseRun(botId, runId, reason),
    AckDesktopBotDelivery: async () => undefined,
    CancelDesktopBotCommitment: (botId: string, commitmentId: string) => cancelCommitment(botId, commitmentId),
    CompleteDesktopBotCommitment: (botId: string, commitmentId: string) => completeCommitment(botId, commitmentId),
    CancelDesktopBotQueueItem: (botId: string, clientMessageId: string) => cancelQueueItem(botId, clientMessageId),
    PauseDesktopBotCommitment: (botId: string, commitmentId: string) => pauseCommitment(botId, commitmentId),
    ResumeDesktopBotCommitment: (botId: string, commitmentId: string) => resumeCommitment(botId, commitmentId),
    AnswerDesktopBotCommitment: (botId: string, commitmentId: string, answer: string) => answerCommitment(botId, commitmentId, answer),
    ReprioritizeDesktopBotCommitment: (botId: string, commitmentId: string, priority: number) => reprioritizeCommitment(botId, commitmentId, priority),
    ArmDesktopBotAdmitCancel: (botId: string) => armAdmitCancel(botId),
    ArmDesktopBotAdmitPause: (botId: string, reason?: string) => armAdmitPause(botId, reason),
    GetActiveDesktopRuns: (botId: string) => listActiveRuns(botId),
    GetDesktopBotBusy: (owner: string) => getDesktopBusy(owner),
    EvaluateDesktopTaskSupplement: (taskText: string, content: string, lang: string) => evaluateSupplement(taskText, content, lang),
    // stopped/idle/pause come back empty here so the minimal lines are checked.
    // A first-reply accept hangs unless a test says otherwise: the server's
    // sentence is the reply, and a stock line must not land ahead of it.
    WriteDesktopBotAck: (ctx?: { kind?: string }) => writeAck(ctx),
    AppendDesktopBotSupplement: (botId: string, runId: string, instruction: string) => appendSupplement(botId, runId, instruction),
    GetDesktopBotSupplements: (botId: string, runId: string) => getSupplements(botId, runId),
    SetDesktopBotPrimary: (id: string) => setPrimary(id),
    PostDesktopBotCross: (...args: unknown[]) => postCross(...args),
    PullDesktopBotCrossNotes: () => pullCross(),
    PullDesktopBotFeed: async () => [],
    FetchDesktopBotMailFile: async () => ({ name: '', mime: '', data: '' }),
    GetDesktopBotRunOutput: async () => ({ status: 'running', text: '', done: false }),
    ClaimDesktopBotCrossStart: (botId: string, noteId: string) => claimCross(botId, noteId),
    ArmDesktopBotCrossRun: (botId: string, noteId: string) => armCross(botId, noteId),
    ApproveDesktopBotCrossNote: (botId: string, noteId: string) => approveCross(botId, noteId),
    RejectDesktopBotCrossNote: (botId: string, noteId: string) => rejectCross(botId, noteId),
    GetBotControlMode: async () => 'ask',
    SetBotControlMode: async (mode: string) => mode,
    // The workspace reads the upload limit on mount and the permission
    // dialog writes it back. A mock without them fails the whole file:
    // the first missing export throws on every test.
    GetBotUploadLimit: async () => 1024,
    SetBotUploadLimit: async (mb: number) => mb,
    UploadDesktopBotMaterialChunk: (...args: unknown[]) => uploadMaterialChunk(...args as [string, string, string, number, number, string, boolean]),
    RouteDesktopBotFollowUp: (botId: string, content: string) => routeFollowUp(botId, content),
    GetDesktopProxyMode: async () => ({ mode: 'smart', route: 'smart', user_route: '', locked: false }),
    SaveDesktopProxyMode: (route: string, proxyUrl: string) => saveDesktopProxyMode(route, proxyUrl),
    GetBotNetwork: async (botId: string) => ({
        bot_id: botId,
        route: '',
        effective_route: 'smart',
        account_route: 'smart',
        locked: false,
    }),
    SaveBotNetwork: (botId: string, route: string, proxyUrl: string) => saveBotNetwork(botId, route, proxyUrl),
    GetDesktopComputer: (...args: unknown[]) => getDesktopComputer(...args as []),
    ResetDesktopComputer: (force: boolean, kind?: string) => resetDesktopComputer(force, kind),
    RestartDesktopComputer: async () => ({ busy: false }),
    LogFrontendDiagnostic: async () => undefined,
    // Voice input (composer mic) and the voice settings tab. ASR reports not
    // ready so the mic button stays inert; readback is a no-op.
    DiarizeAndTranscribeAudioBase64: async () => [],
    TranscribeAudioBase64: async () => '',
    IsASRReady: async () => false,
    SpeakPlainText: async () => undefined,
    SpeakDesktopBotReply: async () => undefined,
    NormalizeVoiceCommand: async () => ({}),
    CorrectASRText: async (text: string) => text,
    SetDesktopPetState: async () => undefined,
    NotifyDesktopPetMicBusy: async () => undefined,
    GetTTSEnabled: async () => false,
    SetTTSEnabled: async () => undefined,
    GetTTSVoiceID: async () => 'zf_xiaoyi',
    SetTTSVoiceID: async () => undefined,
    SynthesizeTTSPreview: async () => 'data:audio/wav;base64,',
    PatchConfigFields: async (patch: Record<string, unknown>) => patch,
    // Durable outbox bindings the delivery reconcile uses. Empty snapshot =
    // no unconfirmed sends; relaunch/mark-failed resolve so a retry can run.
    DesktopBotOutboxSnapshot: async () => ({ items: [] }),
    ListDesktopBotOutbox: async () => [],
    RelaunchDesktopBotOutbox: async () => undefined,
    MarkDesktopBotOutboxFailed: async () => undefined,
    DesktopBotSetOutboxStatus: async () => undefined,
}));

const browserOpenURL = vi.hoisted(() => vi.fn());

vi.mock('../../../wailsjs/runtime', () => ({
    BrowserOpenURL: (url: string) => browserOpenURL(url),
    EventsOn: (event: string, handler: (payload: unknown) => void) => {
        const fn = event === 'desktop-bot-view' || event === 'desktop-bot-report' || event === 'ai-assistant-response'
            ? (payload: unknown) => {
                syncLiveWatchView(payload);
                handler(payload);
            }
            : handler;
        responseListeners.list.push(fn);
        responseListeners.byEvent[event] = fn;
        return () => {
            responseListeners.list = responseListeners.list.filter(item => item !== fn);
            if (responseListeners.byEvent[event] === fn) delete responseListeners.byEvent[event];
        };
    },
}));

import { DesktopBotWorkspace, desktopBotBubbleBody, setDesktopBotParallelRuns, formatCreated, handleDesktopBotReport as persistDesktopBotReport, handleDesktopBotResult as persistDesktopBotResult, handleDesktopBotSupplementState, handleDesktopBotView as persistDesktopBotView, sshStatusLabel, sshStatusTone, handoffStepOf } from './DesktopBotWorkspace';

// Direct store-level calls describe the same desktop the GUI's own watch
// later reports, so they update liveWatchView exactly like the events do.
const handleDesktopBotView = (payload: Parameters<typeof persistDesktopBotView>[0]) => { syncLiveWatchView(payload); return persistDesktopBotView(payload); };
const handleDesktopBotReport = (payload: Parameters<typeof persistDesktopBotReport>[0]) => { syncLiveWatchView(payload); return persistDesktopBotReport(payload); };
const handleDesktopBotResult = (payload: Parameters<typeof persistDesktopBotResult>[0]) => { syncLiveWatchView(payload); return persistDesktopBotResult(payload); };
import { appearancesForUser, resetBotLookCacheForTest, saveBotAppearance, setBotLookLoaderForTest } from './botAppearance';
import type { BotPhase } from './desktopBots';
import { appendDesktopBotReport, applySupplementOutcomes, messagesForBot, saveBotMessages } from './desktopBots';
import { adoptExistingBotReplies, setBotWindowForeground, unreadBotReplyCount } from './botUnread';
import { currentDesktopBotRoomsVisible, resetDesktopBotHeaderBridgeForTests } from './desktopBotHeaderBridge';

const RETURN_TASK = '登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。';
const CONFIRM_TASK = '安排已确认。请按你上一条安排执行。做完、失败或需要我时，在对话里告诉我。';
const SAVED_TASK = /^已在本机保存 [A-Z][A-Z0-9_]{0,63}。$/;
const FILLED_TASK = /^[A-Z][A-Z0-9_]{0,63} 已在本地填入当前密码框。/;

function passedThrough(text: string, phase: string): boolean {
    const trimmed = text.trim();
    return !trimmed || trimmed === RETURN_TASK || SAVED_TASK.test(trimmed) || FILLED_TASK.test(trimmed) || (trimmed === CONFIRM_TASK && phase !== 'execute');
}

function childOrder(text: string, phase: BotPhase = 'plan', earlier: string[] = []): string {
    if (passedThrough(text, phase)) return text.trim();
    return `指令:${phase}:${text}:${earlier.join('|')}`;
}

function told(text: string, phase: BotPhase = 'plan'): string {
    if (passedThrough(text, phase)) return text.trim();
    return `表述:${text}`;
}

// While the bot drives, the panel offers takeover (pause) and an explicit stop.
function expectStopOnly() {
    expect(screen.getByTestId('desktop-bot-takeover')).toBeTruthy();
    expect(screen.getByTestId('desktop-bot-take-control')).toBeTruthy();
    expect(screen.getByTestId('desktop-bot-panel-stop')).toBeTruthy();
}

function renderBots(ui: ReactElement) {
    return render(<DialogProvider>{ui}</DialogProvider>);
}

// 列表里的行，按屏幕上的顺序读出来。
function listRowOrder(): string[] {
    const list = document.querySelector('.desktop-bot-workspace__list');
    if (!list) return [];
    return Array.from(list.querySelectorAll('[data-bot-row]')).map(row => row.getAttribute('data-testid')?.replace('desktop-bot-', '') ?? '');
}

// 完成/继续只有在接管发生后才出现。测试里显式走同一条用户路径：
// 有聊天里的「接管电脑」就点它；否则打开电脑面板后点面板里的接管。
function takeOverComputerForHandoff() {
    const chatButton = screen.queryByTestId('desktop-bot-take-computer');
    if (chatButton) {
        fireEvent.click(chatButton);
        return;
    }
    if (!screen.queryByTestId('desktop-bot-panel')) {
        const open = screen.queryByTestId('desktop-bot-open-desktop');
        if (open) fireEvent.click(open);
    }
    // fireEvent is wrapped in act, so the panel state from the open click is
    // already committed. A findBy/waitFor here wedges suites that use fake
    // timers.
    const panelButton = screen.getByTestId('desktop-bot-takeover');
    if (!panelButton.className.includes('is-active')) fireEvent.click(panelButton);
}

async function confirmBotDelete(label = '删除') {
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: label }));
}

// 行内操作已收进 ⋯ 菜单：先点触发器，再点弹出菜单里的目标项。
function openBotRowMenu(botId: string) {
    fireEvent.click(screen.getByTestId(`desktop-bot-more-${botId}`));
}

function clickBotAction(botId: string, action: 'edit' | 'style' | 'delete') {
    openBotRowMenu(botId);
    // 点击会把菜单关掉，节点引用必须先抓住再点。
    const item = screen.getByTestId(`desktop-bot-${action}-${botId}`);
    fireEvent.click(item);
    return item;
}

// jsdom has no WebCodecs — without these stubs the in-document H.264 player
// takes its real unsupported path and the stage swaps to the noVNC iframe.
class FakeVideoDecoder {
    static isConfigSupported() { return Promise.resolve({ supported: true }); }
    state = 'configured';
    decodeQueueSize = 0;
    constructor(_init: { output?: (frame: unknown) => void; error?: (e: unknown) => void }) {}
    configure() {}
    decode() {}
    reset() {}
    close() { this.state = 'closed'; }
}
// The player's video socket. Instances are recorded so a test can assert
// which /h264 URL a renegotiation opened.
const desktopWSInstances: { url: string; readyState: number }[] = [];
class FakeDesktopWebSocket {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSING = 2;
    static CLOSED = 3;
    url: string;
    binaryType = '';
    readyState = 0;
    onopen: (() => void) | null = null;
    onmessage: ((ev: { data: unknown }) => void) | null = null;
    onclose: (() => void) | null = null;
    onerror: (() => void) | null = null;
    constructor(url: string) {
        this.url = url;
        desktopWSInstances.push(this);
    }
    send() {}
    close() {
        if (this.readyState >= 2) return;
        this.readyState = 3;
        const onclose = this.onclose;
        // The real socket fires close asynchronously; an immediate invoke
        // keeps the player's 80ms renegotiate path ordered in tests.
        if (onclose) onclose();
    }
}

beforeEach(() => {
    localStorage.clear();
    resetBotLookCacheForTest();
    desktopWSInstances.length = 0;
    vi.stubGlobal('VideoDecoder', FakeVideoDecoder);
    vi.stubGlobal('EncodedVideoChunk', class { constructor(_init: unknown) {} });
    vi.stubGlobal('WebSocket', FakeDesktopWebSocket);
    setAppearance.mockReset();
    listBotRuntimeNodes.mockResolvedValue([]);
    getDesktopBotQuota.mockResolvedValue({ limit: null, used: 0, cloud_desktop: undefined, default_node_id: undefined, default_node_name: undefined });
    setAppearance.mockResolvedValue({});
    createBotChoice.mockReset();
    createBotChoice.mockImplementation(async (name: string, description: string) => ({ id: 'bot_1', title: name, description, instance_id: '' }));
    listEnvComputers.mockReset();
    listEnvComputers.mockResolvedValue([]);
    listSelfDesktopServices.mockReset();
    listSelfDesktopServices.mockResolvedValue([]);
    getDesktopComputer.mockReset();
    getDesktopComputer.mockResolvedValue({ restart_allowed: true, reset_allowed: true, active_runs: 0 });
    resetDesktopComputer.mockReset();
    resetDesktopComputer.mockResolvedValue({ busy: false });
    // Most cases check the noVNC URL; the H.264 player has its own case.
    localStorage.setItem('maclaw.desktop.viewer', 'vnc');
    sendTask.mockReset();
    sentTurnRequestIds.length = 0;
    continueSessionSent.mockReset();
    getSupplements.mockReset();
    getSupplements.mockResolvedValue([]);
    pullCross.mockReset();
    pullCross.mockResolvedValue([]);
    postCross.mockReset();
    postCross.mockResolvedValue({ posted: false, ask: '', primary_line: '', names: [], notes: [] });
    setPrimary.mockReset();
    setPrimary.mockResolvedValue([]);
    claimCross.mockReset();
    claimCross.mockResolvedValue({ claimed: false, from: '' });
    armCross.mockReset();
    armCross.mockResolvedValue(undefined);
    approveCross.mockReset();
    approveCross.mockResolvedValue(undefined);
    rejectCross.mockReset();
    rejectCross.mockResolvedValue(undefined);
    uploadMaterialChunk.mockReset();
    uploadMaterialChunk.mockImplementation(async (_botId?: string, _uploadId?: string, _name?: string, _offset?: number, total?: number) => ({ received: Number(total || 0), done: true, path: '~/素材/bot_1/demo.png' }));
    routeFollowUp.mockReset();
    routeFollowUp.mockResolvedValue(null);
    writeAck.mockReset();
    writeAck.mockImplementation(async (ctx?: { kind?: string }) => {
        if (ctx?.kind === 'stopping') return '还在收尾，停稳了告诉你。';
        if (['stopped', 'idle', 'pause', 'queued', 'stop_failed', 'continuing', 'status_notice', 'error', 'interrupted'].includes(ctx?.kind || '')) return '';
        return new Promise<string>(() => undefined);
    });
    understandTask.mockReset();
    classifyWorkStop.mockReset();
    classifyWorkStop.mockResolvedValue('unknown');
    armSchedule.mockReset();
    armSchedule.mockResolvedValue('task-1');
    listSchedules.mockReset();
    listSchedules.mockResolvedValue([]);
    listRelayFiles.mockReset();
    listRelayFiles.mockResolvedValue([]);
    listTaskRuns.mockReset();
    listTaskRuns.mockResolvedValue([]);
    deleteSchedule.mockReset();
    deleteSchedule.mockResolvedValue(undefined);
    understandTask.mockImplementation(async (content: string, phase: string, _lang: string, earlier: string[] = []) => {
        const text = String(content || '');
        if (passedThrough(text, phase)) return { told: text.trim(), instruction: text.trim() };
        return { told: `表述:${text}`, instruction: `指令:${phase}:${text}:${earlier.join('|')}`, pace: 'direct' };
    });
    setDesktopControl.mockReset();
    setDesktopControl.mockResolvedValue({ input_granted: true });
    watchBot.mockReset();
    liveWatchView.current = { novnc_url: '', user_control: false };
    watchBot.mockImplementation(() => Promise.resolve({ ...liveWatchView.current }));
    getScreen.mockReset();
    getScreen.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'shared' });
    hubLink.mockReset();
    hubLink.mockResolvedValue({ state: 'connected' });
    handBack.mockReset();
    handBack.mockResolvedValue({ handed_back: true, accepted: true, run_id: 'run_1', status: 'running' });
    setDesktopMode.mockReset();
    setDesktopMode.mockImplementation(async (_botId?: string, mode?: string) => mode || 'shared');
    desktopAdmin.mockReset();
    desktopAdmin.mockResolvedValue(false);
    releaseWatch.mockReset();
    releaseWatch.mockResolvedValue(undefined);
    saveSecret.mockReset();
    saveSecret.mockResolvedValue(undefined);
    recallSecret.mockReset();
    recallSecret.mockResolvedValue(false);
    fillSecret.mockReset();
    fillSecret.mockResolvedValue({ filled: 'SITE_PASSWORD' });
    collabFeatures.mockReset();
    collabFeatures.mockResolvedValue({ assignments: false, peer_review: false, say: false, rooms: false });
    listBotSaid.mockReset();
    listBotSaid.mockResolvedValue([]);
    resetDesktopBotHeaderBridgeForTests();
    listBots.mockReset();
    listBots.mockResolvedValue([]);
    loadBotOrder.mockReset();
    loadBotOrder.mockResolvedValue([]);
    saveBotOrder.mockReset();
    saveBotOrder.mockResolvedValue(undefined);
    clearBotOrder.mockReset();
    clearBotOrder.mockResolvedValue(undefined);
    getDesktopBusy.mockReset();
    getDesktopBusy.mockResolvedValue({ seq: 0, marks: [] });
    listActiveRuns.mockReset();
    listActiveRuns.mockResolvedValue([]);
    cancelRun.mockReset();
    cancelRun.mockResolvedValue(undefined);
    pauseRun.mockReset();
    pauseRun.mockResolvedValue({ paused: true });
    cancelCommitment.mockReset();
    cancelCommitment.mockResolvedValue(undefined);
    completeCommitment.mockReset();
    completeCommitment.mockResolvedValue(undefined);
    cancelQueueItem.mockReset();
    cancelQueueItem.mockResolvedValue(undefined);
    pauseCommitment.mockReset();
    pauseCommitment.mockResolvedValue(undefined);
    resumeCommitment.mockReset();
    resumeCommitment.mockResolvedValue(undefined);
    answerCommitment.mockReset();
    answerCommitment.mockResolvedValue(undefined);
    reprioritizeCommitment.mockReset();
    reprioritizeCommitment.mockResolvedValue(undefined);
    armAdmitCancel.mockReset();
    armAdmitCancel.mockResolvedValue(undefined);
    queryTaskStatus.mockReset();
    queryTaskStatus.mockImplementation(async () => '「下载报表」还在进行。');
    listBotTasks.mockReset();
    listBotTasks.mockResolvedValue([]);
    evaluateSupplement.mockReset();
    evaluateSupplement.mockResolvedValue(null);
    appendSupplement.mockReset();
    appendSupplement.mockResolvedValue(null);
    listDesktopNodes.mockReset();
    listDesktopNodes.mockResolvedValue({ enabled: false, nodes: [] });
    createBot.mockReset();
    createBot.mockImplementation(async (name: string, description: string) => ({ id: 'bot_1', title: name, description, instance_id: '' }));
    renameBot.mockReset();
    renameBot.mockResolvedValue(undefined);
    deleteBot.mockReset();
    deleteBot.mockResolvedValue(undefined);
    openFile.mockReset();
    openFile.mockResolvedValue(undefined);
    showFile.mockReset();
    showFile.mockResolvedValue(undefined);
    previewFile.mockReset();
    previewFile.mockResolvedValue({ preview_url: '' });
    getBotLLM.mockReset();
    getBotLLM.mockResolvedValue({ mode: 'default', key_set: false });
    getHubCredits.mockReset();
    getHubCredits.mockResolvedValue({ active: false });
    refreshHubCredits.mockReset();
    refreshHubCredits.mockResolvedValue({ active: false });
    getBotCredits.mockReset();
    getBotCredits.mockResolvedValue({ applies: true, unlimited: true, limit: 0, used: 0, remaining: 0 });
    loadConfig.mockReset();
    loadConfig.mockResolvedValue({ remote_hub_url: 'https://hub.example' });
    browserOpenURL.mockReset();
    saveBotLLM.mockReset();
    saveBotLLM.mockImplementation(async (input?: BotLLMIn) => ({
        mode: input?.mode ?? 'default',
        name: input?.name,
        model: input?.model,
        key_set: !!input?.key,
    }));
    listProviders.mockReset();
    listProviders.mockResolvedValue({ providers: [], current: '' });
    fetchProviderModels.mockReset();
    fetchProviderModels.mockResolvedValue([]);
    responseListeners.list = [];
    responseListeners.byEvent = {};
    setBotWindowForeground(false);
});

describe('DesktopBotWorkspace', () => {
    it('lets the same bot continue after a reply never came back', async () => {
        const started = Date.now() - 32 * 60 * 1000;
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: `m-${started.toString(36)}-old`,
                    role: 'assistant',
                    content: '',
                    pending: true,
                    handoffUrl: 'https://hub.example/api/v1/desktop-handoff/token/vnc.html?autoconnect=1',
                    userControl: true,
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-2', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(watchBot).not.toHaveBeenCalled();
        await takeOverComputerForHandoff();
        const back = await screen.findByTestId('desktop-bot-return-control');
        fireEvent.click(back);
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。', 'execute'));
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-2',
            session_key: 'alice:bot_1',
            text: '已在这个浏览器里继续',
            send_to_user: '已在这个浏览器里继续',
        });
        expect(await screen.findByText('已在这个浏览器里继续')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
    });

    it('forwards only explicit task picks and leaves routing to the server', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-thread',
                    role: 'assistant',
                    content: '报表在桌上',
                    pending: false,
                    conversation: 'bot_1#t-k-b',
                    conversationAt: Date.now(),
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-follow', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        // No local guess: a recent thread does not make the page pick it.
        expect(screen.queryByTestId('desktop-bot-continue')).toBeNull();
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '把日期也加上' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(continueSessionSent).toHaveBeenCalledWith(''));
        // The person picks the task: that choice is forwarded.
        continueSessionSent.mockClear();
        fireEvent.click(screen.getAllByTestId('desktop-bot-continue-thread')[0]);
        expect(await screen.findByTestId('desktop-bot-continue')).toBeTruthy();
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '再把金额加上' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(continueSessionSent).toHaveBeenCalledWith('bot_1#t-k-b'));
        // 改为新的事 is forwarded as main.
        continueSessionSent.mockClear();
        fireEvent.click(screen.getAllByTestId('desktop-bot-continue-thread')[0]);
        fireEvent.click(await screen.findByTestId('desktop-bot-continue-clear'));
        expect(screen.queryByTestId('desktop-bot-continue')).toBeNull();
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '另外一件事' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(continueSessionSent).toHaveBeenCalledWith('bot_1'));
    });

    it("shows the server's route on the person's line and undoes it as a new matter", async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-routed', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '把报表金额改成两位小数' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(continueSessionSent).toHaveBeenCalledWith(''));
        await waitFor(() => expect(responseListeners.byEvent['desktop-bot-routed']).toBeTruthy());
        act(() => {
            responseListeners.byEvent['desktop-bot-routed']?.({ bot_id: 'bot_1', request_id: 'desktop-bot-routed', session: 'bot_1#t-old', via: 'content', title: '整理上周订单报表' });
        });
        expect((await screen.findByTestId('desktop-bot-routed')).textContent).toContain('接着「整理上周订单报表」这件事');
        continueSessionSent.mockClear();
        fireEvent.click(screen.getByTestId('desktop-bot-routed-undo'));
        await waitFor(() => expect(continueSessionSent).toHaveBeenCalledWith('bot_1'));
        expect(screen.queryByTestId('desktop-bot-routed')).toBeNull();
    });

    it('sends a choice label as written, including 停下, in that turn phase', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-ask',
                    role: 'assistant',
                    content: '继续\n停下',
                    pending: false,
                    phase: 'plan',
                    runId: 'run-ask',
                    askUser: { options: ['继续', '停下'], inputType: 'choice' },
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-choice', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const chat = await screen.findByTestId('desktop-bot-chat');
        fireEvent.click(within(chat).getByRole('button', { name: '停下' }));
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '停下', '', 'run-ask'));
        expect(understandTask).not.toHaveBeenCalled();
        expect(cancelRun).not.toHaveBeenCalled();
    });

    it('sends an answer to a plan-phase question in execute', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-ask-plan',
                    role: 'assistant',
                    content: '要我现在启动桌面并继续吗',
                    pending: false,
                    phase: 'plan',
                    runId: 'run-wake',
                    askUser: { options: ['确认', '取消'], inputType: 'choice', question: '要我现在启动桌面并继续吗' },
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-wake', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const chat = await screen.findByTestId('desktop-bot-chat');
        fireEvent.click(within(chat).getByRole('button', { name: '确认' }));
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '确认', '', 'run-wake'));
    });



    it('lists a bot with its description and opens the chat on the right', async () => {
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);

        const lede = screen.getByText('MBot为24小时驻守远程电脑上的数字助理。').closest('.desktop-bot-workspace__lede');
        expect(lede).toBeTruthy();
        expect(lede?.closest('.desktop-bot-workspace__bar-head')).toBeNull();
        const topUp = lede?.querySelector('[data-testid="desktop-bot-list-topup"]');
        expect(topUp?.getAttribute('aria-label')).toBe('去充值');
        expect(topUp?.getAttribute('title')).toBe('去充值');
        expect(topUp?.textContent).toBe('');
        expect(topUp?.querySelector('svg')).toBeTruthy();
        expect(topUp?.parentElement?.classList.contains('desktop-bot-workspace__lede-credits')).toBe(true);
        // The robot icon and MBot title moved to MainTopHeader; the list pane
        // no longer duplicates an h1 heading.
        expect(screen.queryByTestId('desktop-bot-title-icon')).toBeNull();
        expect(screen.queryByTestId('sidebar-bot-icon')).toBeNull();
        expect(screen.getByTestId('desktop-bot-pick').textContent).toContain('选择一个 MBot');

        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        fireEvent.click(await screen.findByTestId('bot-edit-save'));
        expect((await screen.findAllByText('Bot 1')).length).toBeGreaterThan(0);
        const list = screen.getByLabelText('MBot');
        expect(list.textContent).toContain('远程电脑上的7x24小时数字助理。');
        expect(screen.getByTestId('desktop-bot-command')).toBeTruthy();

        clickBotAction('bot_1', 'edit');
        const editDialog = await screen.findByTestId('bot-edit-dialog');
        fireEvent.change(within(editDialog).getByLabelText('名称'), { target: { value: '值班' } });
        fireEvent.change(within(editDialog).getByLabelText('描述'), { target: { value: '晚上值守' } });
        fireEvent.click(within(editDialog).getByRole('button', { name: '保存' }));
        await waitFor(() => expect(screen.queryByTestId('bot-edit-dialog')).toBeNull());
        expect(await screen.findByText('晚上值守')).toBeTruthy();
        expect(list.textContent).toContain('值班');
        expect(list.textContent).toContain('晚上值守');

        const row = screen.getByText('晚上值守').closest('li');
        const botId = row?.getAttribute('data-testid')?.replace('desktop-bot-', '') ?? '';
        const remove = clickBotAction(botId, 'delete');
        expect(remove.textContent).toBe('删除');
        expect(remove.querySelector('svg')).toBeTruthy();
        const dialog = await screen.findByRole('dialog');
        expect(dialog.textContent).toContain('确定删除 MBot');
        expect(dialog.textContent).toContain('值班');
        expect(dialog.textContent).toContain('此操作不可撤销');
        expect(within(dialog).queryByRole('button', { name: '确认' })).toBeNull();
        fireEvent.click(within(dialog).getByRole('button', { name: '取消' }));
        await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
        expect(deleteBot).not.toHaveBeenCalled();
        expect(screen.getByText('晚上值守')).toBeTruthy();
        clickBotAction(botId, 'delete');
        await confirmBotDelete();
        expect(await screen.findByTestId('desktop-bot-empty')).toBeTruthy();
        expect(screen.queryByText('晚上值守')).toBeNull();
        expect(screen.getByTestId('desktop-bot-pick')).toBeTruthy();
    });

    // 列表顺序：没拖过之前按名字排；排过之后按排好的顺序；「按名字排序」能回到默认。
    it('sorts the MBot list by name until the order is arranged', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_3', title: 'Bot 3', description: '', instance_id: '' },
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_1', 'bot_2', 'bot_3']));
    });

    // Optional listCollapsed prop hides the list pane while keeping it mounted
    // (display:none), so scroll position and row menus survive expand; the
    // divider hides with the list. App.tsx intentionally does NOT tie this to
    // navRailCollapsed so toggling the function rail keeps the bot list visible.
    it('collapses the list pane when listCollapsed is set and restores it on expand', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
        ]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        const workspace = document.querySelector('.desktop-bot-workspace');
        expect(workspace?.classList.contains('is-list-collapsed')).toBe(false);
        expect(screen.getByTestId('desktop-bot-list-resize')).toBeTruthy();

        view.rerender(<DialogProvider><DesktopBotWorkspace lang="zh-Hans" userId="alice" listCollapsed /></DialogProvider>);
        expect(workspace?.classList.contains('is-list-collapsed')).toBe(true);
        const pane = screen.getByLabelText('MBot');
        expect(pane).toBeTruthy();

        const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
        const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
        const css = readFileSync(cssPath, 'utf8');
        expect(css).toMatch(/\.desktop-bot-workspace\.is-list-collapsed\s*\{\s*grid-template-columns:\s*minmax\(0,\s*1fr\)/);
        expect(css).toMatch(/\.desktop-bot-workspace\.is-list-collapsed \.desktop-bot-workspace__list-pane,\s*\.desktop-bot-workspace\.is-list-collapsed \.desktop-bot-workspace__resize\s*\{[^}]*display:\s*none/);
        expect(css).toMatch(/\.desktop-bot-workspace\.is-list-collapsed:has\(\.desktop-bot-panel\)\s*\{\s*grid-template-columns:\s*minmax\(0,\s*1fr\)\s+400px/);

        view.rerender(<DialogProvider><DesktopBotWorkspace lang="zh-Hans" userId="alice" /></DialogProvider>);
        expect(screen.getByLabelText('MBot')).toBe(pane);
        expect(workspace?.classList.contains('is-list-collapsed')).toBe(false);
    });

    it('keeps the MBot list visible in App.tsx when the nav rail collapses', () => {
        const fromFrontend = join(process.cwd(), 'src/App.tsx');
        const appPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/App.tsx');
        const appSource = readFileSync(appPath, 'utf8');
        const start = appSource.indexOf('<DesktopBotWorkspace');
        expect(start).toBeGreaterThan(-1);
        const end = appSource.indexOf('</Suspense>', start);
        expect(end).toBeGreaterThan(start);
        expect(appSource.slice(start, end)).not.toContain('listCollapsed');
    });

    it('renders statusFooter at the bottom of the MBot list pane and wires SidebarSystemStatus in App.tsx without pinned banner', () => {
        renderBots(
            <DesktopBotWorkspace
                lang="zh-Hans"
                userId="alice"
                statusFooter={<div data-testid="mock-user-status">364479@qq.com · 在线</div>}
            />,
        );
        const listPane = screen.getByLabelText('MBot');
        const lede = listPane.querySelector('.desktop-bot-workspace__lede');
        const footer = screen.getByTestId('desktop-bot-status-footer');
        expect(listPane.contains(footer)).toBe(true);
        expect(within(footer).getByTestId('mock-user-status').textContent).toContain('364479@qq.com');
        expect(lede?.nextElementSibling).toBe(footer);

        const fromFrontend = join(process.cwd(), 'src/App.tsx');
        const appPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/App.tsx');
        const appSource = readFileSync(appPath, 'utf8');
        const start = appSource.indexOf('<DesktopBotWorkspace');
        const end = appSource.indexOf('</Suspense>', start);
        expect(appSource.slice(start, end)).toContain('statusFooter={botStatusFooter}');
        const memoStart = appSource.indexOf('const botStatusFooter = useMemo');
        const memoEnd = appSource.indexOf('const bubaoSavedPet', memoStart);
        expect(memoStart).toBeGreaterThan(-1);
        expect(memoEnd).toBeGreaterThan(memoStart);
        const memoSlice = appSource.slice(memoStart, memoEnd);
        expect(memoSlice).toContain('<SidebarSystemStatus');
        expect(memoSlice).toContain('showPinnedBanner={false}');
        expect(appSource).toContain("navTab !== 'ai' && navTab !== 'bots'");
        expect(appSource).toContain("navTab === 'bots' ? { paddingBottom: 0 } : {}");
        expect(appSource).toContain('notificationTheme={bubaoWorkbenchTheme}');
    });

    it('keeps the order the person arranged', async () => {
        loadBotOrder.mockResolvedValue(['bot_3', 'bot_2', 'bot_1']);
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
            { id: 'bot_3', title: 'Bot 3', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_3', 'bot_2', 'bot_1']));
    });

    it('moves a row with the keyboard and keeps the new order', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        fireEvent.keyDown(screen.getByTestId('desktop-bot-grip-bot_1'), { key: 'ArrowDown' });
        await waitFor(() => expect(saveBotOrder).toHaveBeenCalledWith('alice', ['bot_2', 'bot_1']));
        expect(listRowOrder()).toEqual(['bot_2', 'bot_1']);
    });

    it('reorders the list when a row is dragged', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
            { id: 'bot_3', title: 'Bot 3', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        // jsdom 没有布局：给每一行一个高度，拖动才有落点可算。
        Array.from(document.querySelectorAll('[data-bot-row]')).forEach((row, index) => {
            const top = index * 40;
            (row as HTMLElement).getBoundingClientRect = () => ({ top, bottom: top + 40, height: 40, left: 0, right: 200, width: 200, x: 0, y: top, toJSON: () => ({}) }) as DOMRect;
        });
        const list = document.querySelector('.desktop-bot-workspace__list') as HTMLElement;
        fireEvent.pointerDown(screen.getByTestId('desktop-bot-grip-bot_1'), { pointerId: 1, pointerType: 'mouse', button: 0, clientY: 20 });
        fireEvent.pointerMove(list, { pointerId: 1, pointerType: 'mouse', clientY: 120 });
        fireEvent.pointerUp(list, { pointerId: 1, pointerType: 'mouse', clientY: 120 });
        await waitFor(() => expect(saveBotOrder).toHaveBeenCalledWith('alice', ['bot_2', 'bot_3', 'bot_1']));
        expect(listRowOrder()).toEqual(['bot_2', 'bot_3', 'bot_1']);
    });

    it('drops a cancelled drag instead of saving it', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        const list = document.querySelector('.desktop-bot-workspace__list') as HTMLElement;
        fireEvent.pointerDown(screen.getByTestId('desktop-bot-grip-bot_1'), { pointerId: 1, pointerType: 'mouse', button: 0, clientY: 20 });
        fireEvent.pointerMove(list, { pointerId: 1, pointerType: 'mouse', clientY: 120 });
        fireEvent.pointerCancel(list, { pointerId: 1, pointerType: 'mouse' });
        expect(saveBotOrder).not.toHaveBeenCalled();
        expect(listRowOrder()).toEqual(['bot_1', 'bot_2']);
    });

    it('keeps the drag when the focus moves inside the page', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        const list = document.querySelector('.desktop-bot-workspace__list') as HTMLElement;
        fireEvent.pointerDown(screen.getByTestId('desktop-bot-grip-bot_1'), { pointerId: 1, pointerType: 'mouse', button: 0, clientY: 20 });
        fireEvent.pointerMove(list, { pointerId: 1, pointerType: 'mouse', clientY: 120 });
        // The handle takes the focus, and the window fires blur for it: that
        // must not cancel the drag it just started.
        fireEvent.blur(window);
        fireEvent.focusOut(screen.getByTestId('desktop-bot-grip-bot_1'));
        fireEvent.pointerUp(list, { pointerId: 1, pointerType: 'mouse', clientY: 120 });
        await waitFor(() => expect(saveBotOrder).toHaveBeenCalledWith('alice', ['bot_2', 'bot_1']));
    });

    it('writes nothing when the drag ends where it started', async () => {
        loadBotOrder.mockResolvedValue(['bot_1', 'bot_2']);
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_1', 'bot_2']));
        const list = document.querySelector('.desktop-bot-workspace__list') as HTMLElement;
        fireEvent.pointerDown(screen.getByTestId('desktop-bot-grip-bot_1'), { pointerId: 1, pointerType: 'mouse', button: 0, clientY: 20 });
        fireEvent.pointerUp(list, { pointerId: 1, pointerType: 'mouse', clientY: 20 });
        expect(saveBotOrder).not.toHaveBeenCalled();
    });

    // 空点一下手柄不算排过序：磁盘上不留顺序，列表继续按名字排，
    // 后来新建的名字靠前的 MBot 才落在名字位置而不是末尾。
    it('writes nothing when the handle is clicked without a drag', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_1', 'bot_2']));
        const list = document.querySelector('.desktop-bot-workspace__list') as HTMLElement;
        fireEvent.pointerDown(screen.getByTestId('desktop-bot-grip-bot_1'), { pointerId: 1, pointerType: 'mouse', button: 0, clientY: 20 });
        fireEvent.pointerUp(list, { pointerId: 1, pointerType: 'mouse', clientY: 20 });
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_1', 'bot_2']));
        expect(saveBotOrder).not.toHaveBeenCalled();
        expect(clearBotOrder).not.toHaveBeenCalled();
        // 没有留下顺序，标题旁就不会冒出「按名字排序」。
        expect(screen.queryByTestId('desktop-bot-sort-by-name')).toBeNull();
    });

    // 挪回名字序就不再留自己的顺序：后来新建的 MBot 落在名字位置，不是末尾。
    it('drops the stored order when the rows land back on the name order', async () => {
        loadBotOrder.mockResolvedValue(['bot_2', 'bot_1']);
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_2', 'bot_1']));
        fireEvent.keyDown(screen.getByTestId('desktop-bot-grip-bot_2'), { key: 'ArrowDown' });
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_1', 'bot_2']));
        expect(saveBotOrder).not.toHaveBeenCalled();
        await waitFor(() => expect(clearBotOrder).toHaveBeenCalledWith('alice'));
        expect(screen.queryByTestId('desktop-bot-sort-by-name')).toBeNull();
    });

    // 重排之后焦点还在手柄上：React 搬动的是那一行自己的节点，浏览器会把
    // 焦点丢到页面，方向键于是只能按一次。
    it('keeps the focus on the handle after a keyboard move', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        const grip = screen.getByTestId('desktop-bot-grip-bot_1') as HTMLButtonElement;
        grip.focus();
        expect(document.activeElement).toBe(grip);
        fireEvent.keyDown(grip, { key: 'ArrowDown' });
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_2', 'bot_1']));
        expect(document.activeElement).toBe(screen.getByTestId('desktop-bot-grip-bot_1'));
    });

    // 第一次写盘还没回来时，方向键照样能再挪一行。
    it('moves the row again while the first write is still on its way', async () => {
        saveBotOrder.mockImplementation(() => new Promise<undefined>(() => undefined));
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
            { id: 'bot_3', title: 'Bot 3', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        fireEvent.keyDown(screen.getByTestId('desktop-bot-grip-bot_1'), { key: 'ArrowDown' });
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_2', 'bot_1', 'bot_3']));
        fireEvent.keyDown(screen.getByTestId('desktop-bot-grip-bot_1'), { key: 'ArrowDown' });
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_2', 'bot_3', 'bot_1']));
        expect(saveBotOrder).toHaveBeenCalledTimes(2);
    });

    it('goes back to the name order', async () => {
        loadBotOrder.mockResolvedValue(['bot_2', 'bot_1']);
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        await waitFor(() => expect(listRowOrder()).toEqual(['bot_2', 'bot_1']));
        const reset = screen.getByTestId('desktop-bot-sort-by-name');
        expect(reset.getAttribute('aria-label')).toBe('按名字排序');
        expect(reset.getAttribute('title')).toBe('按名字排序');
        fireEvent.click(reset);
        await waitFor(() => expect(clearBotOrder).toHaveBeenCalledWith('alice'));
        expect(listRowOrder()).toEqual(['bot_1', 'bot_2']);
    });

    // 头像：形状决定动作，忙起来快一倍并亮一圈琥珀光晕。
    it('gives every bot shape its own motion and speeds it up while the bot works', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
        ]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        const avatar = view.container.querySelector('.desktop-bot-workspace__avatar');
        expect(avatar?.getAttribute('data-shape')).toBeTruthy();
        // 柔光：身体之上再叠一层渐变路径，形状还认得出来。
        expect(avatar?.querySelectorAll('svg > path').length).toBe(2);
        expect(avatar?.querySelector('radialGradient')).toBeTruthy();
        const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
        const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
        const css = readFileSync(cssPath, 'utf8');
        for (const shape of ['blob', 'cloud', 'leaf', 'square', 'pill', 'circle']) {
            expect(css).toContain('.bot-avatar[data-shape="' + shape + '"]');
            expect(css).toContain('@keyframes bot-avatar-' + shape);
        }
        // 忙起来：动作快一倍 + 琥珀光晕。钩子挂在行上的 is-busy——行尾那颗点
        // 已经改说「有新消息」了，工作状态改由头像自己讲。
        expect(css).toContain('.desktop-bot-workspace__row.is-busy .desktop-bot-workspace__avatar');
        expect(css).toContain(':has(.desktop-bot-chat__status.is-working)');
        expect(css).toContain('animation-duration: var(--bot-avatar-fast)');
        // 减动效果下动作停、光晕留。
        expect(css).toMatch(/@media \(prefers-reduced-motion: reduce\)[\s\S]{0,600}\.bot-avatar\[data-shape="blob"\]/);
    });

    // 幅度：头像只有 36px，动作必须一眼看得出来（2026-12-06 用户反馈
    // 「动作不明显、幅度太小」）。这里把每种形状换算成"36px 上的可见位移"，
    // 钉住下限，免得以后又被调回 2~3px 的看不出来的小动作。
    it('keeps every avatar motion big enough to read on a 36px badge', () => {
        const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
        const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
        const css = readFileSync(cssPath, 'utf8');

        const keyframe = (shape: string) => {
            const start = css.indexOf('@keyframes bot-avatar-' + shape);
            expect(start).toBeGreaterThan(-1);
            const next = css.indexOf('@keyframes', start + 10);
            return css.slice(start, next === -1 ? css.length : next);
        };
        const numbers = (block: string, unit: string) => {
            const out: number[] = [];
            for (const m of block.matchAll(new RegExp('calc\\(\\s*(-?[\\d.]+)' + unit, 'g'))) out.push(Math.abs(parseFloat(m[1])));
            return out;
        };
        // 36px 徽章上的可见位移：平移 px、缩放带来的半径变化、旋转带来的弦长。
        const visibleShift = (block: string) => {
            const px = numbers(block, 'px').concat(
                Array.from(block.matchAll(/translate(?:Y)?\(\s*(-?[\d.]+)px/g)).map(m => Math.abs(parseFloat(m[1]))),
            );
            const deg = numbers(block, 'deg');
            let scale = 1;
            for (const m of block.matchAll(/scale\(\s*calc\(\s*1\s*([+-])\s*([\d.]+)\s*\*/g)) {
                scale = Math.max(scale, 1 + (m[1] === '-' ? -1 : 1) * parseFloat(m[2]));
            }
            for (const m of block.matchAll(/scale\(\s*(-?[\d.]+)/g)) scale = Math.max(scale, parseFloat(m[1]));
            const shift = px.length ? Math.max(...px) : 0;
            const grow = (scale - 1) * 36;
            const swing = deg.length ? 36 * Math.sin((deg[0] * Math.PI) / 180) : 0;
            return Math.max(shift, grow, swing);
        };

        for (const shape of ['blob', 'cloud', 'leaf', 'square', 'pill', 'circle']) {
            const block = keyframe(shape);
            expect(visibleShift(block), shape + ' 的动作在 36px 头像上要看得见').toBeGreaterThanOrEqual(4);
            // 幅度走总闸，聊天标题栏那枚药丸按钮才折得动。
            expect(block, shape + ' 的幅度要能按 --bot-avatar-amp 折算').toContain('var(--bot-avatar-amp)');
        }
        expect(css).toContain('--bot-avatar-amp: 1');
        expect(css).toMatch(/\.desktop-bot-chat__identity-btn \.bot-avatar\s*\{\s*--bot-avatar-amp: 0?\.5;\s*\}/);
    });

    // 眼睛：闲的时候两只白点一动不动，bot 干活时才眯一下、左右瞟一眼。
    // 小图标上身体动作太轻，这一眯一瞟才是「它在忙」最容易被看见的地方。
    it('animates the eyes only while the bot is working', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
        ]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        const rowAvatar = view.container.querySelector('.desktop-bot-workspace__avatar');
        expect(rowAvatar?.querySelectorAll('.bot-avatar__eye').length).toBe(2);
        // 大幅度的一瞟会被身体轮廓裁住，云朵和水滴边上不会飘出一截白点。
        const eyeClip = rowAvatar?.querySelector('.bot-avatar__eye')?.parentElement;
        expect(eyeClip?.tagName.toLowerCase()).toBe('g');
        expect(eyeClip?.getAttribute('clip-path') || '').toMatch(/^url\(#bot-avatar-clip-/);

        const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
        const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
        const css = readFileSync(cssPath, 'utf8');
        // 按花括号配对取块：@media / @keyframes 里一层套一层，切到"下一个
        // @keyframes"会跨掉几千行，后面全是别的规则（断言就成了假绿）。
        // 注释里的花括号要跳过——这份 CSS 的注释里确实出现过 "{ padding: 0 }"。
        // 做法：把注释按同样长度涂成空格（长度不变，索引还对得上），配对时用
        // 涂空版，取内容时仍用原文。
        const codeOnly = css.replace(/\/\*[\s\S]*?\*\//g, (m) => ' '.repeat(m.length));
        const blockAt = (at: number): string => {
            if (at === -1) return '';
            const open = codeOnly.indexOf('{', at);
            let depth = 0;
            for (let i = open; i < codeOnly.length; i += 1) {
                if (codeOnly[i] === '{') depth += 1;
                else if (codeOnly[i] === '}') {
                    depth -= 1;
                    if (depth === 0) return css.slice(open, i + 1);
                }
            }
            return '';
        };
        const blockOf = (marker: string): string => blockAt(codeOnly.indexOf(marker));
        const motionBlock = blockOf('@media (prefers-reduced-motion: no-preference)');
        // 眼睛的变换以自己那颗点为中心（fill-box），否则缩放会飘出脸。
        expect(css).toMatch(/\.bot-avatar__eye\s*\{[^}]*transform-box:\s*fill-box/);
        expect(css).toMatch(/\.bot-avatar__eye\s*\{[^}]*transform-origin:\s*center/);
        // 忙碌钩子：列表行、聊天标题栏、右栏大头像。
        expect(css).toContain('.desktop-bot-workspace__row.is-busy .desktop-bot-workspace__avatar .bot-avatar__eye');
        expect(css).toContain('.desktop-bot-chat__identity-btn:has(.desktop-bot-chat__status.is-working) .desktop-bot-workspace__avatar .bot-avatar__eye');
        expect(css).toContain('.desktop-bot-panel__avatar.is-busy .bot-avatar__eye');
        expect(css).toContain('@keyframes bot-avatar-eye-work');
        // 眼睛的位移不走 --bot-avatar-amp，也不用 px。px 不跟头像一起缩放，
        // 而且 ±2.2px 只在某一帧擦一下，36px 的头上被身体晃动盖掉。
        // 位移是眼睛自己包围盒的百分比。眨眼在左右注视上眯完再睁开，然后才离开。
        // 缝若在回正中的路上才睁开，36px 上那一眨是抹开的。缝停约 160ms、scaleY 0.42，
        // 不是只擦到一帧的 0.12（36px 上大约 0.5px，读成眼睛消失）。
        // 循环两端是右边的睁眼，接得上。每一瞥是一整段 linear（0%→22%、50%→72%），
        // 两边一样长。脸中间不再插一帧：插在时间中点以外会把同一段路切成两截，
        // 眼睛过正中会突然加速。长扫上的 linear 让 20% 停在去左边的路上，
        // 不会提前贴上 30% 的注视。眨眼段不写 linear，眯和睁仍用元素上的 ease-in-out。
        // 干活时保持 1.35，不缩回 1。translate 写在 scale 左边，位移不会再被放大乘一次。
        const eyeKeyframes = blockOf('@keyframes bot-avatar-eye-work');
        expect(eyeKeyframes).toMatch(/0%,\s*100%\s*\{[^}]*translateX\(150%\)\s*scale\(1\.35\)/);
        expect(eyeKeyframes).toMatch(/22%,\s*30%\s*\{[^}]*translateX\(-150%\)\s*scale\(1\.35\)/);
        expect(eyeKeyframes).toMatch(/34%,\s*42%\s*\{[^}]*translateX\(-150%\)\s*scale\(1\.35,\s*0\.42\)/);
        expect(eyeKeyframes).toMatch(/46%,\s*50%\s*\{[^}]*translateX\(-150%\)\s*scale\(1\.35\)/);
        expect(eyeKeyframes).toMatch(/72%,\s*80%\s*\{[^}]*translateX\(150%\)\s*scale\(1\.35\)/);
        expect(eyeKeyframes).toMatch(/84%,\s*92%\s*\{[^}]*translateX\(150%\)\s*scale\(1\.35,\s*0\.42\)/);
        expect(eyeKeyframes).toMatch(/96%\s*\{[^}]*translateX\(150%\)\s*scale\(1\.35\)/);
        expect(eyeKeyframes).not.toMatch(/translateX\(0\)/);
        expect(eyeKeyframes).not.toMatch(/scale\([^)]*0\.12\)/);
        expect(eyeKeyframes).not.toContain('var(--bot-avatar-amp)');
        expect(eyeKeyframes).not.toMatch(/translateX\([^)]*px\)/);
        expect(eyeKeyframes).toMatch(/0%,\s*100%\s*\{[^}]*animation-timing-function:\s*linear/);
        expect(eyeKeyframes).toMatch(/50%\s*\{[^}]*animation-timing-function:\s*linear/);
        for (const hold of [/22%,\s*30%\s*\{[^}]*\}/, /34%,\s*42%\s*\{[^}]*\}/, /72%,\s*80%\s*\{[^}]*\}/, /84%,\s*92%\s*\{[^}]*\}/]) {
            const rule = hold.exec(eyeKeyframes)?.[0] ?? '';
            expect(rule, hold.source).not.toBe('');
            expect(rule, hold.source).not.toContain('linear');
        }
        expect(motionBlock).toMatch(/animation-timing-function:\s*ease-in-out/);
        // 右栏大头像：光晕 + 身体加速，两样都得在。光晕不是动画，减动时
        // 眼睛停了它要留着（信息不丢），加速则是"它真的在忙"的另一半。
        const panelRule = /(\.desktop-bot-panel__avatar[^{]*\.is-busy)\s*\{([^}]*)\}/.exec(css);
        expect(panelRule, '右栏大头像要有 is-busy 规则').not.toBe(null);
        expect(panelRule![2]).toMatch(/animation-duration:\s*var\(--bot-avatar-fast\)/);
        expect(panelRule![2]).toMatch(/filter:\s*url\(#bot-avatar-busy-ring\)/);
        // 7px、0.42 的雾在 36px 绿头上测过，减动时等于没有。一串 CSS
        // drop-shadow 会一层描上一层，九层叠成浊晕。描边改成工作区里那张
        // 滤镜（一次膨胀）。颜色在 feFlood 上，不在这条规则里。
        expect(panelRule![2]).not.toMatch(/drop-shadow/);
        expect(panelRule![2]).not.toMatch(/0\.42\)/);
        const ring = view.container.querySelector('#bot-avatar-busy-ring');
        expect(ring, '忙碌描边滤镜要和头像在同一份文档里').not.toBeNull();
        expect(ring?.querySelector('feFlood')?.getAttribute('flood-color')).toBe('#b45309');
        expect(ring?.querySelector('feMorphology')?.getAttribute('radius')).toBe('1.5');
        const ringSvg = ring?.closest('svg');
        expect(ringSvg?.hasAttribute('hidden'), 'hidden 会让 Chromium 丢掉滤镜').toBe(false);
        expect(ringSvg?.getAttribute('style') || '').not.toMatch(/display:\s*none/i);
        const rowGlow = /\.desktop-bot-workspace__row\.is-busy \.desktop-bot-workspace__avatar\s*,[\s\S]*?\{([^}]*)\}/.exec(css);
        expect(rowGlow, '列表头像要有忙碌描边').not.toBe(null);
        expect(rowGlow![1]).toBe(panelRule![2]);
        // BotAvatar 把宿主圆角清成 0。右栏原来那圈 4px 板会变成方框，
        // 忙碌描边再沿着方框描出去。身体自己有投影，这块板要拿掉。
        expect(css).toMatch(/\.desktop-bot-panel__avatar\.bot-avatar\s*\{[^}]*box-shadow:\s*none/);
        // 宿主上的描边会把 SVG 的地面投影再描一圈，36px 上脸被雾吃掉。
        // 忙的时候拿掉这层投影，描边只贴身体。
        expect(css).toMatch(/\.desktop-bot-workspace__row\.is-busy \.desktop-bot-workspace__avatar svg\s*,[\s\S]*?\.desktop-bot-panel__avatar\.is-busy svg\s*\{[^}]*filter:\s*none/);
        // 选择器必须带 .bot-avatar：形状规则 .bot-avatar[data-shape] 与它同为
        // (0,2,0)，只靠书写顺序取胜——形状规则哪天挪到后面，右栏的加速就
        // 静悄悄地没了，不报任何错。带上就是 (0,3,0)，跟顺序无关。
        expect(panelRule![1]).toMatch(/\.bot-avatar(?!__)/);
        // 闲的时候眼睛不动：这个动画名只该出现在忙碌规则和关键帧定义里。
        // 多出现一次，就是有人把眼睛改成一直动了。
        // 现在是三处：no-preference 块里的忙碌规则、关键帧定义，加上应用内开关
        // 那条覆盖规则（它带 !important，只在根节点有 data-bot-busy-motion 时命中，
        // 而且选择器仍然要求 bot 在忙）。闲着的 bot 依旧不会眨眼。
        expect(css.split('bot-avatar-eye-work').length - 1).toBe(3);
        // 减动效果下眼睛也停；忙着的那个留一圈静止琥珀光晕，信息不丢。
        //
        // 这条不能靠「减动块里再抄一遍忙碌钩子」来保证：2026-12-06 实测踩过坑——
        // 只写 .bot-avatar__eye { animation: none } 压不住忙碌钩子（0,4,0 /
        // 0,5,0 / 0,3,0 更具体），结果是身体停了、眼睛还在动。
        // 现在眼睛的忙碌规则整体放在 prefers-reduced-motion: no-preference 里：
        // 减动时这条规则压根不生效，眼睛天然静止；以后加钩子也只改那一处。
        expect(motionBlock, '眼睛的忙碌规则要放在 no-preference 块里').not.toBe('');
        // 只能有一个 no-preference 块：blockOf 只取第一个，多了就等于没检查。
        expect(css.split('@media (prefers-reduced-motion: no-preference)').length - 1,
            'no-preference 块只能有一个').toBe(1);
        expect(motionBlock).toContain('.desktop-bot-workspace__row.is-busy .desktop-bot-workspace__avatar .bot-avatar__eye');
        expect(motionBlock).toContain('.desktop-bot-chat__identity-btn:has(.desktop-bot-chat__status.is-working) .desktop-bot-workspace__avatar .bot-avatar__eye');
        expect(motionBlock).toContain('.desktop-bot-panel__avatar.is-busy .bot-avatar__eye');
        expect(motionBlock).toContain('animation-name: bot-avatar-eye-work');
        // 块外只剩 @keyframes 的定义，加上应用内开关那条覆盖规则。
        // 覆盖规则必须挂在 data-bot-busy-motion 上，而且选择器仍要求 bot 在忙——
        // 否则闲着的 bot 会在减动时一直眨眼。
        const outsideBlock = css.replace(motionBlock, '');
        expect(outsideBlock.split('bot-avatar-eye-work').length - 1).toBe(2);
        const overrideRule = /html\[data-bot-busy-motion='always'\][^{]*\{([^}]*)\}/.exec(outsideBlock);
        expect(overrideRule, '应用内开关要有一条覆盖规则').not.toBe(null);
        expect(overrideRule![0]).toContain('.desktop-bot-workspace__row.is-busy');
        expect(overrideRule![0]).toContain(':has(.desktop-bot-chat__status.is-working)');
        expect(overrideRule![0]).toContain('.desktop-bot-panel__avatar.is-busy');
        // 减动块里那条 animation:none 是 !important 的，覆盖规则也必须带
        // !important，且是更高的特异性，否则压不住它。
        expect(overrideRule![1]).toMatch(/animation-name:\s*bot-avatar-eye-work\s*!important/);
        expect(overrideRule![1]).toMatch(/animation-duration:\s*2s\s*!important/);
        expect(overrideRule![1]).toMatch(/animation-iteration-count:\s*infinite\s*!important/);
        // 右栏那颗大头像的光晕必须在 no-preference 块**之外**——塞进去，减动时
        // 这盏灯就灭了，「它在忙」这条信息就彻底丢了。
        expect(css.replace(motionBlock, '')).toMatch(/\.desktop-bot-panel__avatar[^{]*\.is-busy\s*\{[^}]*url\(#bot-avatar-busy-ring\)/);
        // 同一列几个 bot 同时忙时，眼睛要错峰，不能齐刷刷地眨。
        expect(motionBlock).toMatch(/animation-delay:\s*var\(--bot-avatar-eye-delay,\s*0s\)/);
        expect(css).toMatch(/\.desktop-bot-workspace__row:nth-child\(4n\+1\)\s+\.bot-avatar\s*\{[^}]*--bot-avatar-eye-delay:/);
        // 四行都要有错峰、且四个值互不相同：少一行，那几行就一起退回 0s，
        // 齐刷刷地眨——正是这条改动要消除的现象。
        const eyeDelays = Array.from(codeOnly.matchAll(/--bot-avatar-eye-delay:\s*(-?[\d.]+)s/g)).map((m) => m[1]);
        expect(eyeDelays.length, '四个行相位都要给眼睛错峰').toBe(4);
        expect(new Set(eyeDelays).size, '四行的眼睛错峰值要互不相同').toBe(4);
        // 减动块里留一条兜底（万一有人把眼睛动画写到 no-preference 外面）。
        // 必须带 !important：.bot-avatar__eye 是 (0,1,0)，压不住块外的忙碌
        // 钩子（0,3,0 以上）；不带 !important 的兜底只是装饰，压不压得住
        // 全看谁更具体——2026-12-06 踩过的正是这个坑。
        const reducedBlocks: string[] = [];
        let rmAt = codeOnly.indexOf('@media (prefers-reduced-motion: reduce)');
        while (rmAt !== -1) {
            reducedBlocks.push(blockAt(rmAt));
            rmAt = codeOnly.indexOf('@media (prefers-reduced-motion: reduce)', rmAt + 1);
        }
        // 直接找带 !important 的兜底规则本身，而不是"哪个减动块提到过眼睛"——
        // 后者会被别处的注释/提及带偏，误判成"有兜底"。
        const eyeFallback = reducedBlocks.find((block) =>
            /\.bot-avatar__eye[^{]*\{\s*animation:\s*none\s*!important;/.test(block)) ?? '';
        expect(eyeFallback, '减动块里得有带 !important 的眼睛兜底').not.toBe('');
        // 反向护栏：这条兜底**只准**出现在减动块里。有人在 media query 之外
        // 加一条全局 .bot-avatar__eye { animation: none !important }，眼睛就永远
        // 不眨——而上面那些断言照样全绿（eye-work 总数仍是 2、减动块里仍找得到
        // 兜底、no-preference 块里仍有 animation-name）。这正是要防的那类
        // "静悄悄地没了"，方向反了而已。用涂空注释后的正文来数，注释里提到
        // 这条规则不算数。
        const eyeNoneRules = codeOnly.match(/\.bot-avatar__eye[^{]*\{[^}]*animation:\s*none[^}]*\}/g) ?? [];
        expect(eyeNoneRules.length, '眼睛的 animation:none 兜底全文只能有一条').toBe(1);
    });

    // 右栏那颗大头像的忙碌钩子：面板不在列表行里，is-busy 得由 TSX 自己挂上——
    // 挂错了不会报错，只会静悄悄地不眨眼，所以要钉住。
    it('marks the right-panel avatar busy while the selected bot works', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' }]);
        listTaskRuns.mockResolvedValue([{ run_id: 'run_1', status: 'running', phase: 'execute' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        fireEvent.click(screen.getByText('Bot 1'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const panel = await screen.findByTestId('desktop-bot-panel');
        await waitFor(() => {
            const avatar = panel.querySelector('.desktop-bot-panel__avatar');
            expect(avatar?.className || '').toContain('is-busy');
        });
    });

    // 反过来也要钉住：闲的时候不能给右栏大头像挂 is-busy——否则闲着的 bot
    // 也带着光晕在眨眼，看着像一直在忙。
    it('leaves the right-panel avatar alone while the selected bot is idle', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' }]);
        listTaskRuns.mockResolvedValue([]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        fireEvent.click(screen.getByText('Bot 1'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const panel = await screen.findByTestId('desktop-bot-panel');
        // 等忙碌判定落定：活跃任务是异步读回来的，得等它真的回来再断言，
        // 否则这条用例会在状态还没到之前就通过。
        await waitFor(() => expect(listTaskRuns).toHaveBeenCalled());
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 30)); });
        // 闲是服务端说的：轮询回来的确实是空列表（没有活跃任务），
        // 不是"还没轮到状态更新"。
        const lastPoll = listTaskRuns.mock.results[listTaskRuns.mock.results.length - 1];
        expect(await lastPoll?.value, '轮询回来的应是空列表').toEqual([]);
        const avatar = panel.querySelector('.desktop-bot-panel__avatar');
        expect(avatar, '右栏大头像要渲染出来').toBeTruthy();
        expect(avatar?.className || '').not.toContain('is-busy');
    });

    // 行尾那颗点现在说的是「这个 bot 有你还没看过的新消息」：
    // 工作状态交给头像，这里只管没看过的回复。
    it('lights the row dot only for the bots whose replies the user has not seen', async () => {
        const hasFocus = document.hasFocus.bind(document);
        document.hasFocus = () => false;
        try {
            adoptExistingBotReplies();
            listBots.mockResolvedValue([
                { id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' },
                { id: 'bot_2', title: 'Bot 2', description: '', instance_id: '' },
            ]);
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await screen.findByText('Bot 1');
            expect(screen.queryByTestId('desktop-bot-row-unread-bot_1')).toBeNull();
            expect(screen.queryByTestId('desktop-bot-row-unread-bot_2')).toBeNull();

            // 窗口在后面时 bot_1 来了两条回复：没人看过，行上要点出来。
            await act(async () => {
                appendDesktopBotReport('alice', 'bot_1', { content: '第一条。', failed: false, requestId: 'desktop-bot-sched-dot-1' });
                appendDesktopBotReport('alice', 'bot_1', { content: '第二条。', failed: false, requestId: 'desktop-bot-sched-dot-2' });
            });
            await waitFor(() => expect(screen.getByTestId('desktop-bot-row-unread-bot_1')).toBeTruthy());
            const dot = screen.getByTestId('desktop-bot-row-unread-bot_1');
            expect(dot.querySelector('b')?.textContent).toBe('2');
            // 读屏听到的是完整的一句，不是一个孤零零的数字。
            expect(dot.textContent).toContain('2 条未看消息');
            expect(screen.queryByTestId('desktop-bot-row-unread-bot_2')).toBeNull();

            // 打开这个 bot 的对话就算看过了，点消失。
            await act(async () => { window.dispatchEvent(new Event('focus')); });
            fireEvent.click(screen.getByText('Bot 1'));
            await waitFor(() => expect(screen.queryByTestId('desktop-bot-row-unread-bot_1')).toBeNull());
        } finally {
            document.hasFocus = hasFocus;
            setBotWindowForeground(false);
        }
    });

    // 承诺提醒走的是「主动说话」那条通道：它只出现在那个 bot 自己的
    // 窗口里，人没打开那个窗口就没有出口。所以除了行尾的角标，还要有
    // 一条 toast——「发到了 Hub」不等于「你看见了」。
    it('raises one toast and lights the row for a said note the person has not seen', async () => {
        localStorage.clear();
        try {
            adoptExistingBotReplies();
            // 上一次关掉 GUI 之前看到的那条，水位就停在那儿。
            localStorage.setItem('maclaw:said-unread-v1:alice', JSON.stringify({ bot_1: Date.now() - 60 * 60 * 1000 }));
            collabFeatures.mockResolvedValue({ assignments: false, peer_review: false, say: true, rooms: false });
            listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' }]);
            listBotSaid.mockResolvedValue([{ id: 'n1', from: 'bot_1', target: 'human', kind: 'say', text: '该你回答了', created_at: new Date().toISOString() }]);
            render(
                <ToastProvider>
                    <DialogProvider>
                        <DesktopBotWorkspace lang="zh-Hans" userId="alice" />
                    </DialogProvider>
                </ToastProvider>,
            );
            await screen.findByText('Bot 1');
            // 一条 toast，说清楚是哪个 bot、有几条。
            await waitFor(() => expect(screen.getByText(/Bot 1 有 1 条新消息/)).toBeTruthy());
            // 行尾的角标也跟着亮。
            await waitFor(() => expect(screen.getByTestId('desktop-bot-row-unread-bot_1')).toBeTruthy());
            expect(screen.getByTestId('desktop-bot-row-unread-bot_1').querySelector('b')?.textContent).toBe('1');
        } finally {
            localStorage.clear();
        }
    });

    // 从来没有过水位的账号，第一批只是历史：不许一开 GUI 就把 Hub 里还
    // 留着的老 note 全喊一遍。
    it('takes the first batch of a fresh profile as the baseline and stays quiet', async () => {
        localStorage.clear();
        try {
            adoptExistingBotReplies();
            collabFeatures.mockResolvedValue({ assignments: false, peer_review: false, say: true, rooms: false });
            listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' }]);
            listBotSaid.mockResolvedValue([{ id: 'n1', from: 'bot_1', target: 'human', kind: 'say', text: '历史消息', created_at: new Date().toISOString() }]);
            render(
                <ToastProvider>
                    <DialogProvider>
                        <DesktopBotWorkspace lang="zh-Hans" userId="alice" />
                    </DialogProvider>
                </ToastProvider>,
            );
            await screen.findByText('Bot 1');
            // 基线落盘了，说明这批已经被当成历史。
            await waitFor(() => expect(localStorage.getItem('maclaw:said-unread-v1:alice')).toBeTruthy());
            expect(screen.queryByText(/条新消息/)).toBeNull();
            expect(screen.queryByTestId('desktop-bot-row-unread-bot_1')).toBeNull();
        } finally {
            localStorage.clear();
        }
    });

    // 忙碌的行：钩子从「行尾那颗点」搬到了行身上的 is-busy，头像的加速和
    // 琥珀光晕靠它——搬错了不会报错，只会静悄悄地失效，所以要钉住。
    it('marks a working row busy so the avatar carries the working state', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '', instance_id: '' }]);
        listTaskRuns.mockResolvedValue([{ run_id: 'run_1', status: 'running', phase: 'execute' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByText('Bot 1');
        const row = await waitFor(() => {
            const element = screen.getByTestId('desktop-bot-bot_1');
            expect(element.className).toContain('is-busy');
            return element;
        });
        // 忙碌没有颜色可看，得有一句给读屏的话。
        expect(within(row).getByText('工作中')).toBeTruthy();
    });

    // 创建后的欢迎态：空会话先问候并给引导卡；回答即第一条真实消息，跳过只收卡片。
    it('greets a fresh bot with the onboarding card and sends the picked first task', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockResolvedValue({ request_id: 'req-onb', deferred: true });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const greeting = await screen.findByTestId('desktop-bot-welcome-greeting');
        expect(greeting.textContent).toBe('Hi，我是「值班」。告诉我你想完成什么，我们从第一步开始。');
        const options = screen.getAllByTestId('desktop-bot-onboarding-option');
        expect(options).toHaveLength(4);
        fireEvent.click(options[0]);
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-welcome')).toBeNull());
        expect(sendTask.mock.calls.some(call => call[1] === '帮我操作电脑完成任务（网页、文件、资料整理都行）')).toBe(true);
        expect(screen.getByTestId('desktop-bot-command')).toBeTruthy();
    });

    it('keeps only the greeting after skipping the onboarding card and does not send', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await screen.findByTestId('desktop-bot-onboarding');
        fireEvent.click(screen.getByTestId('desktop-bot-onboarding-skip'));
        expect(screen.queryByTestId('desktop-bot-onboarding')).toBeNull();
        expect(screen.getByTestId('desktop-bot-welcome-greeting')).toBeTruthy();
        expect(sendTask).not.toHaveBeenCalled();
        // 跳过被持久化：重挂载后仍是只有问候、没有卡片。
        view.unmount();
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        expect(await screen.findByTestId('desktop-bot-welcome-greeting')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-onboarding')).toBeNull();
        expect(sendTask).not.toHaveBeenCalled();
    });

    // 回答引导卡先写 localStorage（记录已答）。存储写满时这次写入会抛
    // QuotaExceededError——线上真实发生过：异常吞掉 onClick，点击看起来毫无反应，
    // 第一条任务也从未发出。写入必须静默失败，选项照常作为第一条任务发送。
    it('still sends the picked onboarding option when localStorage quota is exceeded', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockResolvedValue({ request_id: 'req-onb', deferred: true });
        const realSetItem = Storage.prototype.setItem;
        const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, key: string, value: string) {
            if (key === 'maclaw.desktopBotOnboarding.v1') {
                throw new DOMException('Failed to execute \'setItem\' on \'Storage\': Setting the value of \'maclaw.desktopBotOnboarding.v1\' exceeded the quota.', 'QuotaExceededError');
            }
            return realSetItem.call(this, key, value);
        });
        onTestFinished(() => spy.mockRestore());
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await screen.findByTestId('desktop-bot-onboarding');
        fireEvent.click(screen.getAllByTestId('desktop-bot-onboarding-option')[0]);
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-welcome')).toBeNull());
        expect(sendTask.mock.calls.some(call => call[1] === '帮我操作电脑完成任务（网页、文件、资料整理都行）')).toBe(true);
    });

    it('stays silent for a bot whose onboarding already finished', async () => {
        localStorage.setItem('maclaw.desktopBotOnboarding.v1', JSON.stringify({ alice: { bot_1: 'done' } }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await screen.findByTestId('desktop-bot-chat');
        expect(screen.queryByTestId('desktop-bot-welcome')).toBeNull();
        expect(screen.getByTestId('desktop-bot-pick').textContent).toContain('还没有对话');
    });

    it('does not leak the onboarding cache across accounts', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const alice = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await screen.findByTestId('desktop-bot-onboarding');
        fireEvent.click(screen.getByTestId('desktop-bot-onboarding-skip'));
        expect(screen.queryByTestId('desktop-bot-onboarding')).toBeNull();
        alice.unmount();
        // 另一个账户的同一 bot 没有跳过记录，引导卡必须重新出现。
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="bob" />);
        fireEvent.click(await screen.findByText('值班'));
        expect(await screen.findByTestId('desktop-bot-onboarding')).toBeTruthy();
    });

    // The reading of a message is a helper for the turn. When the helper
    // cannot answer, the turn must survive it: the chat says what happened and
    // keeps the words, instead of claiming the backend agent is unavailable.



    // Timed work whose time was never named cannot be armed from here, and it
    // cannot be sent as work either — only this person knows when it should run.

    // The failure of the helper must not be confused with a failure of the
    // backend: this is the exact bubble the product used to show instead.



    it('formats a bot reply and keeps the command on the user side', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-md',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '**不要排版**' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-md',
            session_key: 'alice:bot_1',
            text: '**错误原因分析**\n\n- `app_list` 失败',
            send_to_user: '**错误原因分析**\n\n- `app_list` 失败',
        });
        expect(await screen.findByText('错误原因分析')).toBeTruthy();
        expect(screen.getByText('app_list').tagName).toBe('CODE');
        expect(screen.queryByText(/\*\*错误原因分析\*\*/)).toBeNull();
        expect(screen.getByText('**不要排版**').closest('.desktop-bot-chat__entry')?.className).toContain('desktop-bot-chat__entry--user');
        expect(screen.getByText('错误原因分析').closest('.desktop-bot-chat__entry')?.className).toContain('desktop-bot-chat__entry--assistant');
    });

    it('reports delivery failures the way a colleague would', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockRejectedValue(new Error('bot service is unavailable, contact the administrator'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('这条没送到——我这边暂时连不上我的服务器。麻烦稍后再发一次。')).toBeTruthy();
        expect(screen.queryByText('bot service is unavailable, contact the administrator')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(watchBot).not.toHaveBeenCalled();
    });

    it('shows 接管电脑 in the chat when the bot needs a person and enters takeover', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-qr',
                    role: 'assistant',
                    content: '缺少用户扫描二维码登录小红书，笔记尚未发布。',
                    handoffUrl: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
                    userControl: true,
                    attentionReason: 'login_qr',
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: true, attention_reason: 'login_qr' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const button = await screen.findByTestId('desktop-bot-take-computer');
        expect(button.textContent).toBe('接管电脑');
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        fireEvent.click(button);
        const stage = await screen.findByTestId('desktop-bot-stage');
        expect(stage.className).toContain('is-fullscreen');
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live'));
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-take-computer')).toBeNull();
    });

    it('does not offer the same computer handoff again after the person hands it back', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-pay',
                    role: 'assistant',
                    content: '这一步是支付。请先点「接管电脑」，在这个桌面的浏览器里核对订单和金额并完成支付。',
                    handoffUrl: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
                    userControl: true,
                    attentionReason: 'payment_confirm',
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: true, attention_reason: 'payment_confirm' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-take-computer'));
        fireEvent.click(await screen.findByTestId('desktop-bot-handback'));
        await waitFor(() => expect(handBack).toHaveBeenCalledWith('bot_1'));
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-take-computer')).toBeNull());
        const stored = JSON.parse(localStorage.getItem('maclaw.desktopBotMessages.v1') || '{}') as Record<string, Record<string, Array<{ handoffResolved?: boolean }>>>;
        expect(stored.alice.bot_1[0].handoffResolved).toBe(true);
    });

    it('stays view-only when another device already holds this bot screen', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-qr',
                    role: 'assistant',
                    content: '缺少用户扫描二维码登录小红书，笔记尚未发布。',
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        setDesktopControl.mockResolvedValue({ input_granted: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-take-computer'));
        expect(await screen.findByTestId('desktop-bot-control-held')).toBeTruthy();
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('watch'));
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1');
    });

    it('shows a line drawing of a sleeping computer (no screen, no viewer chrome) when the desktop is asleep', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        const sleep = await screen.findByTestId('desktop-bot-sleep');
        expect(sleep.textContent || '').not.toContain('休眠中 Zzz');
        const zzz = screen.getByTestId('desktop-bot-wake');
        expect(zzz.getAttribute('aria-label')).toContain('休眠');
        const art = sleep.querySelector('.desktop-bot-sleep__art');
        expect(art).toBeTruthy();
        expect(art?.querySelector('[pathLength]')).toBeNull();
        expect(sleep.querySelectorAll('.desktop-bot-sleep__z').length).toBe(3);
        expect(sleep.querySelector('.desktop-bot-sleep__breath')).toBeTruthy();
        const bezel = art?.querySelector('rect');
        const bezelRight = Number(bezel?.getAttribute('x')) + Number(bezel?.getAttribute('width'));
        const z1 = Number((art?.querySelector('.desktop-bot-sleep__z--1 path')?.getAttribute('d') || '').match(/M(-?\d+(?:\.\d+)?)/)?.[1]);
        expect(z1).toBeGreaterThan(bezelRight);
        const deck = art?.querySelector('.desktop-bot-sleep__deck')?.getAttribute('d') || '';
        const deckBox = deck.match(/M(-?\d+(?:\.\d+)?) [\d.]+H(-?\d+(?:\.\d+)?)L(-?\d+(?:\.\d+)?) [\d.]+H(-?\d+(?:\.\d+)?)/);
        expect(deckBox).toBeTruthy();
        const topWidth = Number(deckBox?.[2]) - Number(deckBox?.[1]);
        const bottomWidth = Number(deckBox?.[3]) - Number(deckBox?.[4]);
        expect(bottomWidth).toBeGreaterThan(topWidth);
        const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
        const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
        const css = readFileSync(cssPath, 'utf8');
        expect(css).toMatch(/@keyframes desktop-bot-sleep-draw-52/);
        expect(css).toMatch(/@keyframes desktop-bot-sleep-draw-39/);
        expect(css).toMatch(/@keyframes desktop-bot-sleep-draw-26/);
        expect(css).toMatch(/@keyframes desktop-bot-sleep-float/);
        expect(css).toMatch(/@keyframes desktop-bot-sleep-breath/);
        expect(css).toMatch(/stroke-dashoffset:\s*52/);
        expect(css).toMatch(/stroke-dashoffset:\s*39/);
        expect(css).toMatch(/stroke-dashoffset:\s*26/);
        expect(css).toMatch(/stroke-dashoffset:\s*68/);
        expect(css).toMatch(/aspect-ratio:\s*200\s*\/\s*128/);
        expect(css).not.toMatch(/desktop-bot-sleep__z path\s*\{[^}]*stroke-dasharray:\s*1\s*;/);
        expect(css).toMatch(/prefers-reduced-motion:\s*reduce\)\s*\{[^@]*?\.desktop-bot-sleep__z--1 path[\s\S]*?animation:\s*none/);
        expect(css).toMatch(/prefers-reduced-motion:\s*reduce\)\s*\{[^@]*?\.desktop-bot-sleep__z--1 path[\s\S]*?stroke-dashoffset:\s*0/);
        expect(sleep.querySelectorAll('button').length).toBe(1);
        expect(screen.queryByTestId('desktop-bot-stage')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-watch-only')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-take-control')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-screen')).toBeNull();
        wakeBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        fireEvent.click(zzz);
        expect(await screen.findByTestId('desktop-bot-handoff')).toBeTruthy();
        expect(wakeBot).toHaveBeenCalledWith('bot_1', expect.any(Number));
        expect(screen.queryByTestId('desktop-bot-sleep')).toBeNull();
    });

    it('follows the real desktop state on an open 电脑 panel: asleep, live while the bot drives it, asleep again, without waking', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false });
        wakeBot.mockClear();
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(screen.getByTestId('desktop-bot-sleep')).toBeTruthy();
            // A bot step starts using the desktop: the next read-only poll shows it.
            const live = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
            watchBot.mockResolvedValue({ novnc_url: live, user_control: false });
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-sleep')).toBeNull();
            // The bot moved on: back to the sleeping drawing, no stale picture.
            watchBot.mockResolvedValue({ novnc_url: '', user_control: false });
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-sleep')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
            // Watching never asked for a wake.
            expect(wakeBot).not.toHaveBeenCalled();
        } finally {
            vi.useRealTimers();
        }
    });

    it('drops a stale frame when the display is stopped or the stream disconnects, then reconnects when a bot step wakes it', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        const stale = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        const live = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1&fresh=1';
        getScreen.mockResolvedValue({ novnc_url: stale, user_control: false, desktop_mode: 'shared' });
        watchBot.mockResolvedValue({ novnc_url: stale, desktop_state: 'display_stopped', user_control: false, desktop_mode: 'shared' });
        wakeBot.mockClear();
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(screen.getByTestId('desktop-bot-asleep-label').textContent).toBe('桌面在休眠');
            expect(screen.getByTestId('desktop-bot-wake').textContent).toContain('唤醒');
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
            watchBot.mockResolvedValue({ novnc_url: stale, desktop_state: 'running', user_control: false, desktop_mode: 'shared' });
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            const frame = screen.getByTestId('desktop-bot-handoff');
            expect(frame).toBeTruthy();
            // A disconnect from somewhere else does not touch the frame, and
            // the player's own disconnect does not unmount it while the watch
            // still says the screen is running.
            await act(async () => {
                window.dispatchEvent(new MessageEvent('message', { data: { source: 'maclaw-desktop', event: 'disconnect' } }));
            });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
            await act(async () => {
                window.dispatchEvent(new MessageEvent('message', {
                    data: { source: 'maclaw-desktop', event: 'disconnect' },
                    source: (frame as HTMLIFrameElement).contentWindow,
                }));
            });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-sleep')).toBeNull();
            // The re-check is what takes the frame down, once the watch says stopped.
            watchBot.mockResolvedValue({ novnc_url: stale, desktop_state: 'display_stopped', user_control: false, desktop_mode: 'shared' });
            await act(async () => {
                window.dispatchEvent(new MessageEvent('message', {
                    data: { source: 'maclaw-desktop', event: 'disconnect' },
                    source: (screen.getByTestId('desktop-bot-handoff') as HTMLIFrameElement).contentWindow,
                }));
                await Promise.resolve();
            });
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
            expect(screen.getByTestId('desktop-bot-asleep-label').textContent).toBe('桌面在休眠');
            watchBot.mockResolvedValue({ novnc_url: live, desktop_state: 'running', user_control: false, desktop_mode: 'shared' });
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('fresh=1');
            expect(screen.queryByTestId('desktop-bot-sleep')).toBeNull();
            expect(wakeBot).not.toHaveBeenCalled();
        } finally {
            vi.useRealTimers();
        }
    });

    it('shows 桌面在休眠 when open answers DESKTOP_ASLEEP, not a dead frame', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        getScreen.mockResolvedValue({ novnc_url: 'http://hub.example/stale/vnc.html', user_control: false, desktop_mode: 'shared' });
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/stale/vnc.html', user_control: false, code: 'DESKTOP_ASLEEP' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect((await screen.findByTestId('desktop-bot-asleep-label')).textContent).toBe('桌面在休眠');
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.queryByText('桌面画面连不上。可以重试连接，不用重发任务。')).toBeNull();
    });

    it('warns in the chat when the account credits are too low to finish a task', async () => {
        getHubCredits.mockResolvedValue({ active: true, credits_total: 100, credits_used: 80, credits_remaining: 20 });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const notice = await screen.findByTestId('desktop-bot-credit-notice');
        expect(notice.textContent).toContain('你的 Credits 快用完了');
        expect(refreshHubCredits).not.toHaveBeenCalled();
        const listCredits = await screen.findByTestId('desktop-bot-list-credits');
        expect(listCredits.textContent).toContain('剩余 Credits 20 / 100');
        expect(listCredits.nextElementSibling).toBe(screen.getByTestId('desktop-bot-list-topup'));
        const opened: unknown[] = [];
        const onOpen = (event: Event) => opened.push((event as CustomEvent).detail);
        window.addEventListener('maclaw:open-settings', onOpen);
        fireEvent.click(screen.getByTestId('desktop-bot-list-topup'));
        fireEvent.click(screen.getByTestId('desktop-bot-credit-topup'));
        window.removeEventListener('maclaw:open-settings', onOpen);
        expect(opened).toEqual([{ tab: 'redeem' }, { tab: 'redeem' }]);
        expect(browserOpenURL).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        expect((await screen.findByTestId('desktop-bot-credits-total')).textContent).toBe('100');
        expect(screen.getByTestId('desktop-bot-credits-left').textContent).toBe('20');
        fireEvent.click(screen.getByTestId('desktop-bot-credit-settings'));
        expect(await screen.findByText('MBot 用的模型')).toBeTruthy();
    });

    it('keeps an unlimited account balance quiet', async () => {
        getHubCredits.mockResolvedValue({ active: true });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        expect((await screen.findByTestId('desktop-bot-list-credits')).textContent).toContain('不限制');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        expect((await screen.findByTestId('desktop-bot-credits-total')).textContent).toBe('不限制');
        expect(screen.getByTestId('desktop-bot-credits-left').textContent).toBe('不限制');
        expect(screen.queryByTestId('desktop-bot-credit-notice')).toBeNull();
    });

    it('keeps the account balance in the list when the bot uses its own model', async () => {
        getBotLLM.mockResolvedValue({ mode: 'custom', name: 'own', model: 'm', key_set: true });
        getHubCredits.mockResolvedValue({ active: true, credits_total: 100, credits_used: 80, credits_remaining: 20 });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect((await screen.findByTestId('desktop-bot-list-credits')).textContent).toContain('剩余 Credits 20 / 100');
        expect(screen.getByTestId('desktop-bot-list-credits').getAttribute('data-notice')).toBe('low');
        expect(screen.queryByTestId('desktop-bot-credit-notice')).toBeNull();
        const mark = await screen.findByTestId('desktop-bot-custom-model');
        expect(mark.querySelector('svg')).toBeTruthy();
        expect(mark.getAttribute('role')).toBe('img');
        expect(mark.getAttribute('aria-label')).toBe('正在使用自定义模型：own · m');
        const create = screen.getByTestId('desktop-bot-create');
        expect(create.compareDocumentPosition(mark) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
    });

    it('paints the custom-model mark from the model dialog when the first read failed', async () => {
        getBotLLM.mockRejectedValueOnce(new Error('llm down'));
        getHubCredits.mockResolvedValue({ active: true, credits_total: 100, credits_used: 0, credits_remaining: 100 });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect((await screen.findByTestId('desktop-bot-list-credits')).textContent).toContain('剩余 Credits 100 / 100');
        expect(screen.queryByTestId('desktop-bot-custom-model')).toBeNull();
        getBotLLM.mockResolvedValue({ mode: 'custom', name: 'Qwen', model: 'qwen-max', key_set: true });
        fireEvent.click(screen.getByTestId('desktop-bot-llm'));
        expect((await screen.findByTestId('desktop-bot-custom-model')).getAttribute('aria-label')).toBe('正在使用自定义模型：Qwen · qwen-max');
        expect(await screen.findByTestId('bot-llm-dialog')).toBeTruthy();
    });

    it('shows the custom-model mark when the wallet cannot be read', async () => {
        getBotLLM.mockResolvedValue({ mode: 'custom', name: 'Qwen', model: 'qwen-max', key_set: true });
        getHubCredits.mockRejectedValue(new Error('hub down'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect((await screen.findByTestId('desktop-bot-custom-model')).getAttribute('aria-label')).toBe('正在使用自定义模型：Qwen · qwen-max');
        expect(screen.queryByTestId('desktop-bot-list-credits')).toBeNull();
    });

    it('grays out takeover while the bot is driving and fullscreens when idle', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        // While the human watches, the hub hold keeps the desktop alive, so the
        // watch poll keeps serving the same live picture.
        // A URL that already says view_only must be rewritten, not appended.
        // noVNC keeps the last copy, and an empty value is still view-only.
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1&resize=scale&view_only=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-operating',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-operating',
            session_key: 'alice:bot_1',
            novnc_url: liveDesktop,
        });
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.queryByRole('button', { name: '查看桌面' })).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await screen.findByTestId('desktop-bot-panel-stop');
        expectStopOnly();
        expect(screen.getByTestId('desktop-bot-ops').textContent).toContain('MBot 正在操作桌面，需要的话可以先停止它');
        const chatWhileDriving = screen.getByTestId('desktop-bot-chat');
        const panelWhileDriving = screen.getByTestId('desktop-bot-panel');
        const drivingSrc = (await screen.findByTestId('desktop-bot-handoff')).getAttribute('src') || '';
        expect(panelWhileDriving.contains(screen.getByTestId('desktop-bot-stage'))).toBe(true);
        expect(chatWhileDriving.contains(screen.getByTestId('desktop-bot-stage'))).toBe(false);
        expect(chatWhileDriving.contains(screen.getByTestId('desktop-bot-command'))).toBe(true);
        expect(drivingSrc).toContain('view_only=1');
        expect(drivingSrc.split('view_only=').length - 1).toBe(1);
        expect(screen.getByTestId('desktop-bot-screen-shield')).toBeTruthy();
        expectStopOnly();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-operating',
            session_key: 'alice:bot_1',
            text: '已打开 example.org',
            send_to_user: '已打开 example.org',
        });
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-panel-stop')).toBeNull());
        const idle = screen.getByTestId('desktop-bot-takeover');
        expect((idle as HTMLButtonElement).disabled).toBe(false);
        const watching = screen.getByTestId('desktop-bot-handoff');
        fireEvent.click(idle);
        // Takeover loads a new noVNC document with the keyboard on, and drops the watch shield.
        const stage = await screen.findByTestId('desktop-bot-stage');
        const controlling = screen.getByTestId('desktop-bot-handoff');
        expect(stage.className).toContain('is-fullscreen');
        expect(stage.className).toContain('is-user');
        expect(controlling).not.toBe(watching);
        expect(controlling.getAttribute('data-input')).toBe('live');
        const liveSrc = controlling.getAttribute('src') || '';
        expect(liveSrc).not.toContain('view_only=1');
        expect(liveSrc).toContain('view_only=0');
        expect(liveSrc.split('&').filter(part => part === 'view_only' || part.startsWith('view_only='))).toEqual(['view_only=0']);
        expect(liveSrc).toContain('autoconnect=1');
        expect(liveSrc).toContain('resize=scale');
        expect(liveSrc.split('view_only=').length - 1).toBe(1);
        expect(screen.queryByTestId('desktop-bot-screen-shield')).toBeNull();
        const sentBeforeExit = sendTask.mock.calls.length;
        fireEvent.click(screen.getByTestId('desktop-bot-exit-takeover'));
        const released = screen.getByTestId('desktop-bot-handoff');
        await waitFor(() => expect(screen.getByTestId('desktop-bot-stage').className).not.toContain('is-fullscreen'));
        expect(released).not.toBe(controlling);
        expect(released.getAttribute('data-input')).toBe('watch');
        expect(released.getAttribute('src') || '').toContain('view_only=1');
        expect((released.getAttribute('src') || '').split('view_only=').length - 1).toBe(1);
        expect(screen.getByTestId('desktop-bot-screen-shield')).toBeTruthy();
        expect(sendTask.mock.calls.length).toBe(sentBeforeExit);
    });

    it('keeps each bot composer draft and attachment on that bot', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '晚上', instance_id: 'inst_2' },
        ]);
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_1');
        openRow('bot_1');
        const typed = await screen.findByTestId('desktop-bot-command');
        fireEvent.change(typed, { target: { value: '只给值班的草稿' } });
        const file = new File(['x'], 'D:\\clips\\录屏2026.mov', { type: 'video/quicktime' });
        fireEvent.change(screen.getByTestId('desktop-bot-attach-input'), { target: { files: [file] } });
        expect(await screen.findByText('录屏2026.mov')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-material').textContent || '').not.toContain('D:\\clips');
        expect(screen.getByTestId('desktop-bot-material').textContent || '').not.toContain('~/素材');

        openRow('bot_2');
        await waitFor(() => expect((screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement).value).toBe(''));
        expect(screen.queryByText('录屏2026.mov')).toBeNull();
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '日报自己的' } });

        openRow('bot_1');
        await waitFor(() => expect((screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement).value).toBe('只给值班的草稿'));
        expect(screen.getByText('录屏2026.mov')).toBeTruthy();

        openRow('bot_2');
        await waitFor(() => expect((screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement).value).toBe('日报自己的'));
        expect(screen.queryByText('录屏2026.mov')).toBeNull();
    });

    it('asks before sending a file over the upload limit and sends it after confirm', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_1');
        const row = screen.getByTestId('desktop-bot-bot_1');
        const open = row.querySelector('button.desktop-bot-workspace__open');
        if (!open) throw new Error('missing row button');
        fireEvent.click(open);
        await screen.findByTestId('desktop-bot-attach-input');
        // 1.5 GB: above the 1 GB team limit, below the 2 GB transport ceiling.
        const file = new File(['x'], 'big.mp4', { type: 'video/mp4' });
        Object.defineProperty(file, 'size', { value: 1500 * 1024 * 1024 });
        fireEvent.change(screen.getByTestId('desktop-bot-attach-input'), { target: { files: [file] } });
        expect(await screen.findByText(/超过当前的上传上限/)).toBeTruthy();
        expect(uploadMaterialChunk).not.toHaveBeenCalled();
        fireEvent.click(screen.getByText('仍然发送'));
        await waitFor(() => expect(uploadMaterialChunk).toHaveBeenCalled());
        expect(uploadMaterialChunk.mock.calls[0][6]).toBe(true);
    });

    it('does not upload an oversize file when the person cancels', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_1');
        const row = screen.getByTestId('desktop-bot-bot_1');
        const open = row.querySelector('button.desktop-bot-workspace__open');
        if (!open) throw new Error('missing row button');
        fireEvent.click(open);
        await screen.findByTestId('desktop-bot-attach-input');
        const file = new File(['x'], 'big.mp4', { type: 'video/mp4' });
        Object.defineProperty(file, 'size', { value: 1500 * 1024 * 1024 });
        fireEvent.change(screen.getByTestId('desktop-bot-attach-input'), { target: { files: [file] } });
        expect(await screen.findByText(/超过当前的上传上限/)).toBeTruthy();
        fireEvent.click(screen.getByText('取消'));
        await waitFor(() => expect(screen.queryByText(/超过当前的上传上限/)).toBeNull());
        expect(uploadMaterialChunk).not.toHaveBeenCalled();
        expect(screen.queryByTestId('desktop-bot-material')).toBeNull();
    });

    it('refuses a file past the transport ceiling without asking', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_1');
        const row = screen.getByTestId('desktop-bot-bot_1');
        const open = row.querySelector('button.desktop-bot-workspace__open');
        if (!open) throw new Error('missing row button');
        fireEvent.click(open);
        await screen.findByTestId('desktop-bot-attach-input');
        const file = new File(['x'], 'huge.mp4', { type: 'video/mp4' });
        Object.defineProperty(file, 'size', { value: 3 * 1024 * 1024 * 1024 });
        fireEvent.change(screen.getByTestId('desktop-bot-attach-input'), { target: { files: [file] } });
        const chip = await screen.findByTestId('desktop-bot-material');
        expect(chip.textContent).toContain('超过 2 GB');
        expect(screen.queryByText('仍然发送')).toBeNull();
        expect(uploadMaterialChunk).not.toHaveBeenCalled();
    });

    it('lets a person take over an idle bot while another bot is using its own desktop', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: `desktop-bot-operating-${botId}`,
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_1');
        openRow('bot_1');
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-operating-bot_1',
            session_key: 'alice:bot_1',
            novnc_url: liveDesktop,
        });
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await screen.findByTestId('desktop-bot-panel-stop'); expectStopOnly();
        expect(screen.getByTestId('desktop-bot-ops').textContent).toContain('MBot 正在操作桌面，需要的话可以先停止它');

        openRow('bot_2');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const open = await screen.findByTestId('desktop-bot-takeover');
        expect((open as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByTestId('desktop-bot-ops').textContent || '').not.toContain('正在操作桌面');
        fireEvent.click(open);
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-fullscreen');
        await waitFor(() => {
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=0');
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live');
        });
    });

    it('keeps a takeover when another bot starts using its own desktop', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: `desktop-bot-operating-${botId}`,
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_2');
        openRow('bot_2');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-takeover'));
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-fullscreen');
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live'));

        openRow('bot_1');
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());

        openRow('bot_2');
        const held = await screen.findByTestId('desktop-bot-takeover');
        expect((held as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-fullscreen');
        expect(screen.getByTestId('desktop-bot-exit-takeover')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=0');
    });

    it('locks takeover only while this bot is using its own desktop', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_2');
        openRow('bot_2');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const takeover = await screen.findByTestId('desktop-bot-takeover');
        expect((takeover as HTMLButtonElement).disabled).toBe(false);

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', busy: true });
        });
        expect((screen.getByTestId('desktop-bot-takeover') as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByTestId('desktop-bot-ops').textContent || '').not.toContain('正在操作桌面');

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_2', busy: true });
        });
        expectStopOnly();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1');
        expect(screen.getByTestId('desktop-bot-ops').textContent).toContain('MBot 正在操作桌面，需要的话可以先停止它');

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_2', busy: false });
        });
        expect((screen.getByTestId('desktop-bot-takeover') as HTMLButtonElement).disabled).toBe(false);
    });

    it('keeps this bot locked until its own overlapping schedules finish', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const takeover = () => screen.getByTestId('desktop-bot-takeover') as HTMLButtonElement;
        expect((await screen.findByTestId('desktop-bot-takeover') as HTMLButtonElement).disabled).toBe(false);

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'bob', busy: true });
        });
        expect(takeover().disabled).toBe(false);

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', busy: true });
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', busy: true });
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_2', owner_id: 'alice', busy: true });
        });
        expectStopOnly();

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'bob', busy: false });
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', busy: false });
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_2', owner_id: 'alice', busy: false });
        });
        expectStopOnly();

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', busy: false });
        });
        expect(takeover().disabled).toBe(false);
    });

    it('does not lock takeover when another bot schedule is already driving', async () => {
        getDesktopBusy.mockResolvedValue({ seq: 4, marks: [{ owner_id: 'alice', bot_id: 'bot_1', count: 1 }] });
        listBots.mockResolvedValue([
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('日报'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const takeover = () => screen.getByTestId('desktop-bot-takeover') as HTMLButtonElement;
        await screen.findByTestId('desktop-bot-takeover');
        await waitFor(() => expect(takeover().disabled).toBe(false));
    });

    it('locks takeover when this bot schedule is already driving', async () => {
        getDesktopBusy.mockResolvedValue({ seq: 4, marks: [{ owner_id: 'alice', bot_id: 'bot_2', count: 1 }] });
        listBots.mockResolvedValue([
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('日报'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const takeover = () => screen.getByTestId('desktop-bot-takeover') as HTMLButtonElement;
        await screen.findByTestId('desktop-bot-panel-stop');
        expectStopOnly();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1');

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_2', owner_id: 'alice', busy: false, count: 0, seq: 3 });
        });
        expectStopOnly();

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_2', owner_id: 'alice', busy: false, count: 0, seq: 5 });
        });
        expect(takeover().disabled).toBe(false);
    });

    it('locks takeover only for the bot whose run is still on its desktop', async () => {
        const stale = Date.now() - 31 * 60 * 1000 - 5000;
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{ id: `m-${stale.toString(36)}-stale`, role: 'assistant', content: '', pending: true, phase: 'execute' }],
            },
        }));
        getDesktopBusy.mockResolvedValue({ seq: 2, marks: [], runs: ['bot_1'] });
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_2');
        openRow('bot_2');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const takeover = () => screen.getByTestId('desktop-bot-takeover') as HTMLButtonElement;
        await screen.findByTestId('desktop-bot-takeover');
        await waitFor(() => expect(takeover().disabled).toBe(false));

        openRow('bot_1');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await waitFor(() => expectStopOnly());
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1');

        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', run_driving: false });
        });
        await waitFor(() => expect(takeover().disabled).toBe(false));
    });

    it('does not treat an older login handoff as the keyboard while that bot is driving', async () => {
        const now = Date.now();
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [
                    { id: `m-${now.toString(36)}-old`, role: 'assistant', content: '请在这个浏览器里登录。', userControl: true, attentionReason: 'login', handoffUrl: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1' },
                    { id: `m-${now.toString(36)}-run`, role: 'assistant', content: '', pending: true, phase: 'execute' },
                ],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await screen.findByTestId('desktop-bot-panel-stop');
        expectStopOnly();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('watch');
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
    });

    it('keeps takeover locked when this bot schedule is running over an older login', async () => {
        const now = Date.now();
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{ id: `m-${now.toString(36)}-old`, role: 'assistant', content: '请在这个浏览器里登录。', userControl: true, attentionReason: 'login', handoffUrl: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1' }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const takeover = () => screen.getByTestId('desktop-bot-takeover') as HTMLButtonElement;
        await screen.findByTestId('desktop-bot-takeover');
        await act(async () => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', busy: true });
        });
        expectStopOnly();
        expect(screen.getByTestId('desktop-bot-ops').textContent).toContain('MBot 正在操作桌面，需要的话可以先停止它');
    });

    it('keeps a login handoff when another bot is using its own desktop', async () => {
        const now = Date.now();
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_2: [{
                    id: `m-${now.toString(36)}-hand`,
                    role: 'assistant',
                    content: '请在这个浏览器里登录。',
                    userControl: true,
                    attentionReason: 'login',
                    handoffUrl: liveDesktop,
                }],
            },
        }));
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: liveDesktop,
            user_control: botId === 'bot_2',
            attention_reason: botId === 'bot_2' ? 'login' : '',
        }));
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: `desktop-bot-operating-${botId}`,
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        await screen.findByTestId('desktop-bot-bot_2');
        openRow('bot_2');
        await takeOverComputerForHandoff();
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        expect((await screen.findByTestId('desktop-bot-takeover') as HTMLButtonElement).disabled).toBe(false);

        openRow('bot_1');
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());

        openRow('bot_2');
        expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
        const open = await screen.findByTestId('desktop-bot-takeover');
        expect((open as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByTestId('desktop-bot-ops').textContent || '').not.toContain('正在操作桌面');
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=0');
    });

    it('fullscreens the computer preview from the corner control and restores it without taking the keyboard', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const expand = await screen.findByTestId('desktop-bot-screen-expand');
        expect(expand.getAttribute('aria-label')).toBe('放大');
        const stage = screen.getByTestId('desktop-bot-stage');
        expect(stage.className).not.toContain('is-fullscreen');
        expect(stage.querySelector('.desktop-bot-stage__bar')?.contains(expand)).toBe(false);
        expect(stage.querySelector('.desktop-bot-stage__frame')?.contains(expand)).toBe(true);
        expect(stage.textContent).toContain('正在观看桌面。');
        expect(screen.queryByTestId('desktop-bot-exit-takeover')).toBeNull();

        fireEvent.click(expand);
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-fullscreen');
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-bot');
        expect(screen.getByTestId('desktop-bot-stage').textContent).toContain('正在观看桌面。');
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1');
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('tabindex')).toBe('-1');
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('watch');
        const shield = screen.getByTestId('desktop-bot-screen-shield');
        expect(shield.contains(screen.getByTestId('desktop-bot-screen-restore'))).toBe(false);
        expect(screen.getByTestId('desktop-bot-chat').inert).toBe(true);
        expect(screen.queryByTestId('desktop-bot-screen-expand')).toBeNull();
        const restore = screen.getByTestId('desktop-bot-screen-restore');
        expect(restore.textContent).toContain('恢复');
        expect(sendTask).not.toHaveBeenCalled();

        fireEvent.click(restore);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-stage').className).not.toContain('is-fullscreen'));
        expect(screen.getByTestId('desktop-bot-chat').inert).toBe(false);
        expect(screen.getByTestId('desktop-bot-screen-expand')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1');

        fireEvent.click(screen.getByTestId('desktop-bot-screen-expand'));
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-fullscreen');
        fireEvent.keyDown(window, { key: 'Escape' });
        await waitFor(() => expect(screen.getByTestId('desktop-bot-stage').className).not.toContain('is-fullscreen'));

        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('tabindex')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-screen-expand'));
        expect(screen.getByTestId('desktop-bot-chat').inert).toBe(true);
        await act(async () => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-clear',
                session_key: 'alice:bot_1',
                cleared: true,
            });
        });
        expect(screen.queryByTestId('desktop-bot-stage')).toBeNull();
        expect(screen.getByTestId('desktop-bot-chat').inert).toBe(false);
    });

    it('pops the desktop stage out to a native window when the binding is supported', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowWidth: vi.fn(async () => 1500),
            OpenDesktopStageWindow: vi.fn(async (_url: string) => undefined),
            CloseDesktopStageWindow: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));

        // probe resolves → the dock shows the pop-out control (v2 builds
        // without the binding never see it — the probe fails closed)
        const popout = await screen.findByTestId('desktop-bot-stage-popout');
        expect(stageBinding.DesktopStageWindowSupported).toHaveBeenCalled();
        expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();

        fireEvent.click(popout);
        await waitFor(() => expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledWith(expect.stringContaining('/api/v1/desktop-handoff/abc/h264.html')));
        expect(stageBinding.OpenDesktopStageWindow.mock.calls[0][0]).toContain('view_only=1');
        expect(stageBinding.OpenDesktopStageWindow.mock.calls[0][0]).toContain('fps=10');
        expect(stageBinding.OpenDesktopStageWindow.mock.calls[0][0]).toContain('w=1500');
        // the in-panel iframe is unmounted while the native window streams
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.getByTestId('desktop-bot-stage-popped')).toBeTruthy();
        expect(popout.textContent).toContain('回到主窗口');

        fireEvent.click(popout);
        await waitFor(() => expect(stageBinding.CloseDesktopStageWindow).toHaveBeenCalled());
        expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
    });

    it('serializes overlapping native stage open navigations in invocation order', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        let stageWidth = 1280;
        const openResolvers: Array<() => void> = [];
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowWidth: vi.fn(async () => stageWidth),
            OpenDesktopStageWindow: vi.fn((_url: string) => new Promise<void>(resolve => openResolvers.push(resolve))),
            CloseDesktopStageWindow: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));

        fireEvent.click(await screen.findByTestId('desktop-bot-stage-popout'));
        await waitFor(() => expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1));
        expect(stageBinding.OpenDesktopStageWindow.mock.calls[0][0]).toContain('w=1280');

        stageWidth = 1800;
        fireEvent.click(screen.getByTestId('desktop-bot-stage-popout'));
        await act(async () => { await Promise.resolve(); });
        expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1);

        openResolvers[0]();
        await waitFor(() => expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(2));
        expect(stageBinding.OpenDesktopStageWindow.mock.calls[1][0]).toContain('w=1800');
        openResolvers[1]?.();
    });

    it('drops queued native stage navigations after a direct close', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        let stageWidth = 1280;
        const openResolvers: Array<() => void> = [];
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowWidth: vi.fn(async () => stageWidth),
            OpenDesktopStageWindow: vi.fn((_url: string) => new Promise<void>(resolve => openResolvers.push(resolve))),
            CloseDesktopStageWindow: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));

        fireEvent.click(await screen.findByTestId('desktop-bot-stage-popout'));
        await waitFor(() => expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1));
        stageWidth = 1800;
        fireEvent.click(screen.getByTestId('desktop-bot-stage-popout'));
        await act(async () => { await Promise.resolve(); });

        // A direct native close invalidates the navigation that was still
        // queued behind the first open; it must not reopen the window later.
        act(() => { responseListeners.byEvent[EVENT_DESKTOP_STAGE_CLOSED]?.(null); });
        await act(async () => {
            openResolvers[0]();
            for (let i = 0; i < 10; i += 1) await Promise.resolve();
        });
        expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1);
    });

    it('queues owner cleanup behind an in-flight native stage open', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        const openResolvers: Array<() => void> = [];
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowWidth: vi.fn(async () => 1280),
            OpenDesktopStageWindow: vi.fn((_url: string) => new Promise<void>(resolve => openResolvers.push(resolve))),
            CloseDesktopStageWindow: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-stage-popout'));
        await waitFor(() => expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1));

        view.unmount();
        await act(async () => { await Promise.resolve(); });
        expect(stageBinding.CloseDesktopStageWindow).not.toHaveBeenCalled();

        await act(async () => {
            openResolvers[0]();
            for (let i = 0; i < 10; i += 1) await Promise.resolve();
        });
        expect(stageBinding.CloseDesktopStageWindow).toHaveBeenCalledTimes(1);
    });

    it('keeps the embedded frame when the native open binding is unavailable', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            CloseDesktopStageWindow: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-stage-popout'));
        await act(async () => { await Promise.resolve(); });

        expect(stageBinding.CloseDesktopStageWindow).not.toHaveBeenCalled();
        expect(screen.queryByTestId('desktop-bot-stage-popped')).toBeNull();
        expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
    });

    it('does not auto-pop on composition-hosted RDP; the embedded stage stays and a manual pop-out still works', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowPreferred: vi.fn(async () => true),
            DesktopStageWindowOpen: vi.fn(async () => true),
            OpenDesktopStageWindow: vi.fn(async (_url: string) => undefined),
            CloseDesktopStageWindow: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));

        // The in-document player removed the reason RDP preferred the native
        // window: the embedded stage must stay embedded even when preferred.
        await act(async () => { await Promise.resolve(); });
        expect(stageBinding.OpenDesktopStageWindow).not.toHaveBeenCalled();
        expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();

        fireEvent.click(await screen.findByTestId('desktop-bot-stage-popout'));
        await waitFor(() => expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalled());
        expect(stageBinding.OpenDesktopStageWindow.mock.calls[0][0]).toContain('/api/v1/desktop-handoff/abc/h264.html');
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.getByTestId('desktop-bot-stage-popped')).toBeTruthy();
    });

    it('renegotiates the stream width after a native stage resize settles', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        let stageWidth = 1280;
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowPreferred: vi.fn(async () => true),
            DesktopStageWindowOpen: vi.fn(async () => true),
            DesktopStageWindowWidth: vi.fn(async () => stageWidth),
            OpenDesktopStageWindow: vi.fn(async (_url: string) => undefined),
            CloseDesktopStageWindow: vi.fn(async () => undefined),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            fireEvent.click(screen.getByTestId('desktop-bot-stage-popout'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1);
            expect(stageBinding.OpenDesktopStageWindow.mock.calls[0][0]).toContain('w=1280');

            stageWidth = 1800;
            await act(async () => { await vi.advanceTimersByTimeAsync(600); });
            expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(2);
            expect(stageBinding.OpenDesktopStageWindow.mock.calls[1][0]).toContain('w=1800');
        } finally {
            vi.useRealTimers();
        }
    });

    it('treats closing the native window directly as a manual return to the panel', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        let stageOpen = false;
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowPreferred: vi.fn(async () => true),
            DesktopStageWindowOpen: vi.fn(async () => stageOpen),
            OpenDesktopStageWindow: vi.fn(async (_url: string) => { stageOpen = true; }),
            CloseDesktopStageWindow: vi.fn(async () => { stageOpen = false; }),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            fireEvent.click(screen.getByTestId('desktop-bot-stage-popout'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1);
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();

            // The backend reports a direct native-window close as an event;
            // the panel returns immediately and remembers that manual choice.
            stageOpen = false;
            act(() => { responseListeners.byEvent[EVENT_DESKTOP_STAGE_CLOSED]?.(null); });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();

            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps a visible native stage open while the main window is hidden, but closes a minimized one', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        let stageOpen = false;
        let stageVisible = true;
        const stageBinding = {
            DesktopStageWindowSupported: vi.fn(async () => true),
            DesktopStageWindowPreferred: vi.fn(async () => true),
            DesktopStageWindowOpen: vi.fn(async () => stageOpen),
            DesktopStageWindowVisible: vi.fn(async () => stageVisible),
            OpenDesktopStageWindow: vi.fn(async (_url: string) => { stageOpen = true; stageVisible = true; }),
            CloseDesktopStageWindow: vi.fn(async () => { stageOpen = false; }),
        };
        (window as unknown as { go?: unknown }).go = { main: { App: stageBinding } };
        onTestFinished(() => { delete (window as unknown as { go?: unknown }).go; });

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        const visibility = Object.getOwnPropertyDescriptor(document, 'visibilityState');
        const hiddenProp = Object.getOwnPropertyDescriptor(document, 'hidden');
        const setHidden = (value: boolean) => {
            Object.defineProperty(document, 'visibilityState', { configurable: true, value: value ? 'hidden' : 'visible' });
            Object.defineProperty(document, 'hidden', { configurable: true, value });
        };
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            fireEvent.click(screen.getByTestId('desktop-bot-stage-popout'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId('desktop-bot-stage-popped')).toBeTruthy();

            setHidden(true);
            await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
            await act(async () => { await vi.advanceTimersByTimeAsync(61_000); });
            expect(stageBinding.CloseDesktopStageWindow).not.toHaveBeenCalled();
            expect(screen.getByTestId('desktop-bot-stage-popped')).toBeTruthy();

            stageVisible = false;
            await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
            expect(stageBinding.CloseDesktopStageWindow).toHaveBeenCalled();
            expect(screen.queryByTestId('desktop-bot-stage-popped')).toBeNull();

            setHidden(false);
            await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            // No auto-reopen: pop-out is manual-only, so the panel keeps the
            // embedded player after the window closes.
            expect(stageBinding.OpenDesktopStageWindow).toHaveBeenCalledTimes(1);
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
        } finally {
            setHidden(false);
            vi.useRealTimers();
            if (visibility) Object.defineProperty(document, 'visibilityState', visibility);
            if (hiddenProp) Object.defineProperty(document, 'hidden', hiddenProp);
        }
    });

    it('scales the watch stream to the stage and caps it at 10fps, while a live frame keeps the server rate', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await waitFor(() => {
            const src = screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '';
            expect(src).toContain('h264.html');
            expect(src).toMatch(/[?&]w=\d+/);
            expect(src).toContain('fps=10');
        });
    });

    it('leaves fps to the server on a live frame', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
            input_granted: true,
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await waitFor(() => {
            const frame = screen.getByTestId('desktop-bot-handoff');
            expect(frame.getAttribute('data-input')).toBe('live');
            const src = frame.getAttribute('src') || '';
            expect(src).toContain('view_only=0');
            expect(src).toMatch(/[?&]w=\d+/);
            expect(src).not.toContain('fps=');
        });
    });

    it('keeps the same stream frame alive when the stage resizes to fullscreen and back', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: false,
        });
        const innerWidth = Object.getOwnPropertyDescriptor(window, 'innerWidth');
        Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1800 });
        onTestFinished(() => { if (innerWidth) Object.defineProperty(window, 'innerWidth', innerWidth); });
        localStorage.removeItem('maclaw.desktop.viewer');
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const embedded = await screen.findByTestId('desktop-bot-handoff');
        const src = embedded.getAttribute('src') || '';
        Object.defineProperty(screen.getByTestId('desktop-bot-stage'), 'clientWidth', { configurable: true, value: 800 });
        fireEvent.click(screen.getByTestId('desktop-bot-screen-expand'));
        const full = screen.getByTestId('desktop-bot-handoff');
        // Fullscreen is layout-only. The in-document player keeps its socket
        // and simply renegotiates the encode width on the next connect.
        expect(full).toBe(embedded);
        expect(full.getAttribute('src')).toBe(src);
        fireEvent.click(screen.getByTestId('desktop-bot-screen-restore'));
        expect(screen.getByTestId('desktop-bot-handoff')).toBe(full);
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src')).toBe(src);
        // Restoring renegotiates the open socket: the latest video socket
        // carries the embedded stage width rather than the fullscreen one.
        await waitFor(() => {
            const last = desktopWSInstances[desktopWSInstances.length - 1];
            expect(last && last.url).toContain('w=800');
        });
    });

    it('unmounts a watch frame after a minute hidden and reconnects on return, but never drops a live frame', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        const visibility = Object.getOwnPropertyDescriptor(document, 'visibilityState');
        const hiddenProp = Object.getOwnPropertyDescriptor(document, 'hidden');
        const setHidden = (value: boolean) => {
            Object.defineProperty(document, 'visibilityState', { configurable: true, value: value ? 'hidden' : 'visible' });
            Object.defineProperty(document, 'hidden', { configurable: true, value });
        };
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();

            setHidden(true);
            await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
            // A quick task switch keeps the mounted frame.
            await act(async () => { await vi.advanceTimersByTimeAsync(59_000); });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
            // Past the dwell the frame unmounts; coming back reconnects.
            await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
            setHidden(false);
            await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
        } finally {
            setHidden(false);
            vi.useRealTimers();
            if (visibility) Object.defineProperty(document, 'visibilityState', visibility);
            if (hiddenProp) Object.defineProperty(document, 'hidden', hiddenProp);
        }
    });

    it('keeps a live frame mounted while hidden because its connection holds the remote takeover', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
            input_granted: true,
        });
        const visibility = Object.getOwnPropertyDescriptor(document, 'visibilityState');
        const hiddenProp = Object.getOwnPropertyDescriptor(document, 'hidden');
        const setHidden = (value: boolean) => {
            Object.defineProperty(document, 'visibilityState', { configurable: true, value: value ? 'hidden' : 'visible' });
            Object.defineProperty(document, 'hidden', { configurable: true, value });
        };
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            const frame = screen.getByTestId('desktop-bot-handoff');
            expect(frame.getAttribute('data-input')).toBe('live');

            setHidden(true);
            await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
            await act(async () => { await vi.advanceTimersByTimeAsync(90_000); });
            // Unmounting would drop the WebSocket that heartbeats the gate's
            // viewer_takeover file — the bot would resume mid-takeover.
            expect(screen.getByTestId('desktop-bot-handoff')).toBe(frame);
        } finally {
            setHidden(false);
            vi.useRealTimers();
            if (visibility) Object.defineProperty(document, 'visibilityState', visibility);
            if (hiddenProp) Object.defineProperty(document, 'hidden', hiddenProp);
        }
    });

    it('keeps a watched desktop alive by polling the desktop watch', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        // The hold keeps this desktop up for the watcher, so every poll answers
        // with the live picture until the panel is closed.
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-watch',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-watch',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
        });
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(watchBot).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        expect(await screen.findByTestId('desktop-bot-handoff')).toBeTruthy();
        await waitFor(() => expect(watchBot).toHaveBeenCalledWith('bot_1', expect.any(Number)));
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-watch',
            session_key: 'alice:bot_1',
            text: '已打开 example.org',
            send_to_user: '已打开 example.org',
            desktop_handoff_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
        });
        // The panel stays open and keeps refreshing the hold after the reply.
        await waitFor(() => expect(watchBot.mock.calls.length).toBeGreaterThanOrEqual(1));
        expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
        // Collapsing the panel stops the watch loop.
        fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull());
        const callsAfterClose = watchBot.mock.calls.length;
        await new Promise(resolve => setTimeout(resolve, 1000));
        expect(watchBot.mock.calls.length).toBe(callsAfterClose);
    });











    it('keeps the login handoff usable while another job is still running', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        let counter = 0;
        sendTask.mockImplementation(async (botId: string) => {
            counter += 1;
            return { request_id: `desktop-bot-beside${counter}`, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(1));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '顺便截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));

        await act(async () => {
            responseListeners.byEvent['ai-assistant-response']?.({
                request_id: 'desktop-bot-beside1',
                session_key: 'alice:bot_1',
                text: '需要你登录',
                send_to_user: '需要你登录',
                desktop_handoff_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
                desktop_user_control: true,
            });
            // The screenshot job is still a live run. That signal used to
            // take the login keyboard back and hide this button.
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', run_driving: true });
        });
        await takeOverComputerForHandoff();
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live');
        expect(sendTask).toHaveBeenCalledTimes(2);

        fireEvent.click(screen.getByTestId('desktop-bot-return-control'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(3));
        expect(sendTask).toHaveBeenLastCalledWith('bot_1', '登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。', 'execute');
        expect(sendTask.mock.calls.filter(call => String(call[1]).includes('顺便截一张桌面'))).toHaveLength(1);
    });

    it('does not let another job quiet view end a login handoff', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        let counter = 0;
        sendTask.mockImplementation(async (botId: string) => {
            counter += 1;
            return { request_id: `desktop-bot-quiet${counter}`, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-quiet1')).toBe(true));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '顺便截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-quiet2')).toBe(true));
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-quiet1',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
        });
        await takeOverComputerForHandoff();
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-quiet2',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: false,
        });
        expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live');
    });

    it('lets the person drag a captcha while this bot is still marked operating', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        getDesktopBusy.mockResolvedValue({ seq: 4, marks: [{ owner_id: 'alice', bot_id: 'bot_1', count: 1 }] });
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({
            novnc_url: liveDesktop,
            user_control: true,
            attention_reason: 'captcha_widget',
            input_granted: true,
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await waitFor(() => {
            const frame = screen.getByTestId('desktop-bot-handoff');
            expect(frame.getAttribute('src') || '').toContain('view_only=0');
            expect(frame.getAttribute('data-input')).toBe('live');
        });
        expect(screen.queryByTestId('desktop-bot-screen-shield')).toBeNull();
        await takeOverComputerForHandoff();
        expect(screen.getByTestId('desktop-bot-return-control').textContent).toBe('验证完成，继续');
        expect(screen.getByTestId('desktop-bot-stage').textContent).toContain('拖动滑块');
        expect(screen.queryByText('captcha_widget')).toBeNull();
    });

    it('returns a captcha once, and the same reason does not open another task', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({
            novnc_url: liveDesktop,
            user_control: true,
            attention_reason: 'captcha_widget',
            input_granted: true,
        });
        let sends = 0;
        sendTask.mockImplementation(async (botId: string) => {
            sends += 1;
            return { request_id: sends === 1 ? 'desktop-bot-captcha' : `desktop-bot-captcha${sends}`, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开小红书' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(1));
        await act(async () => {
            responseListeners.byEvent['ai-assistant-response']?.({
                request_id: 'desktop-bot-captcha',
                session_key: 'alice:bot_1',
                text: 'captcha_widget',
                send_to_user: 'captcha_widget',
                desktop_handoff_url: liveDesktop,
                desktop_user_control: true,
                attention_reason: 'captcha_widget',
            });
        });
        expect((await screen.findAllByText(/拖动滑块/)).length).toBeGreaterThan(0);
        expect(screen.queryByText('captcha_widget')).toBeNull();
        await takeOverComputerForHandoff();
        const button = await screen.findByTestId('desktop-bot-return-control');
        fireEvent.click(button);
        fireEvent.click(button);
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));
        expect(sendTask.mock.calls.filter(call => String(call[1]).includes('沿用这个登录状态'))).toHaveLength(1);
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();

        await act(async () => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-captcha',
                session_key: 'alice:bot_1',
                novnc_url: liveDesktop,
                desktop_user_control: true,
                attention_reason: 'captcha_widget',
            });
        });
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await screen.findByTestId('desktop-bot-handoff');
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-handback')).toBeNull();
        expect(sendTask).toHaveBeenCalledTimes(2);

        // The continuation just started, and the picture still shows the
        // captcha the person finished. The button stays away; another click
        // would only be told the handoff is already continuing.
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-captcha2')).toBe(true));
        await act(async () => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-captcha2',
                session_key: 'alice:bot_1',
                novnc_url: liveDesktop,
                desktop_user_control: true,
                attention_reason: 'captcha_widget',
            });
        });
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        expect(sendTask).toHaveBeenCalledTimes(2);

        // The continuation's first picture already has the keyboard back and
        // no reason. The button stays away so the next captcha frame cannot
        // open a second task.
        await act(async () => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-captcha2',
                session_key: 'alice:bot_1',
                novnc_url: liveDesktop,
                desktop_user_control: false,
                attention_reason: '',
            });
        });
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        expect(sendTask).toHaveBeenCalledTimes(2);

        // The continuation itself meets the captcha again. Same reason code,
        // but a turn started after the return: a new handoff, not the old one.
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-captcha2')).toBe(true));
        await act(async () => {
            responseListeners.byEvent['ai-assistant-response']?.({
                request_id: 'desktop-bot-captcha2',
                session_key: 'alice:bot_1',
                text: '又出了验证码，麻烦再拖一下。',
                send_to_user: '又出了验证码，麻烦再拖一下。',
                desktop_handoff_url: liveDesktop,
                desktop_user_control: true,
                attention_reason: 'captcha_widget',
            });
        });
        await takeOverComputerForHandoff();
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-return-control'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(3));
    });

    it('keeps a pending handoff row flagged when an older ask is returned', async () => {
        // A parked run's transcript row is still pending and carries the
        // handoff fields: it is an ask nobody answered yet. Returning the
        // older handoff must not strip its flags — that erases the card and
        // its return button.
        const now = Date.now();
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [
                    { id: `m-${now.toString(36)}-first`, role: 'assistant', content: '这一步是支付。', requestId: 'turn-first', userControl: true, attentionReason: 'payment_confirm', handoffUrl: liveDesktop },
                    { id: `m-${now.toString(36)}-parked`, role: 'assistant', content: '又一步支付，等你完成。', pending: true, phase: 'execute', requestId: 'turn-parked', userControl: true, attentionReason: 'payment_confirm', handoffUrl: liveDesktop },
                ],
            },
        }));
        handBack.mockResolvedValue({ handed_back: true, accepted: true, run_id: 'run_first_cont', status: 'running', handoff_client_message_id: 'turn-first' });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: true, attention_reason: 'payment_confirm', input_granted: true });
        let sends = 0;
        sendTask.mockImplementation(async (botId: string) => {
            sends += 1;
            return { request_id: `desktop-bot-parked${sends}`, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await takeOverComputerForHandoff();
        fireEvent.click(await screen.findByTestId('desktop-bot-return-control'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(1));
        const items = messagesForBot('alice', 'bot_1');
        const parked = items.find(item => item.id.endsWith('-parked'));
        const first = items.find(item => item.id.endsWith('-first'));
        expect(parked?.pending).toBe(true);
        expect(parked?.userControl).toBe(true);
        expect(parked?.attentionReason).toBe('payment_confirm');
        expect(first?.userControl).toBeFalsy();
        expect(first?.attentionReason).toBeFalsy();
    });

    it('clears the only pending handoff row when the person hands it back', async () => {
        // A paused payment ask can remain pending: it is the episode being
        // returned, not a sibling ask parked beside one. If its flags survive
        // the continuation's success, the finished task asks for hand-back again.
        const now = Date.now();
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [
                    { id: `m-${now.toString(36)}-payment`, role: 'assistant', content: '这一步是支付。', pending: true, phase: 'execute', requestId: 'desktop-bot-payment', userControl: true, attentionReason: 'payment_confirm', handoffUrl: liveDesktop },
                ],
            },
        }));
        handBack.mockResolvedValue({ handed_back: true, accepted: true, run_id: 'run_pay_cont', status: 'running', handoff_client_message_id: 'desktop-bot-payment' });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: true, attention_reason: 'payment_confirm', input_granted: true });
        sendTask.mockImplementation(async (botId: string) => ({ request_id: 'desktop-bot-payment-cont', deferred: true, session_key: `alice:${botId}` }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await takeOverComputerForHandoff();
        fireEvent.click(await screen.findByTestId('desktop-bot-return-control'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(1));
        const row = messagesForBot('alice', 'bot_1').find(item => item.id.endsWith('-payment'));
        expect(row?.pending).toBe(true);
        expect(row?.userControl).toBeFalsy();
        expect(row?.attentionReason).toBeFalsy();
        expect(row?.handoffResolved).toBe(true);
    });

    it('opens the button when the continuation ends on the captcha code, and keeps it shut for the leftover picture', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({
            novnc_url: liveDesktop,
            user_control: true,
            attention_reason: 'captcha_widget',
            input_granted: true,
        });
        let sends = 0;
        sendTask.mockImplementation(async (botId: string) => {
            sends += 1;
            return { request_id: sends === 1 ? 'desktop-bot-code' : 'desktop-bot-code2', deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开小红书' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(1));
        await act(async () => {
            responseListeners.byEvent['ai-assistant-response']?.({
                request_id: 'desktop-bot-code',
                session_key: 'alice:bot_1',
                text: 'captcha_widget',
                send_to_user: 'captcha_widget',
                desktop_handoff_url: liveDesktop,
                desktop_user_control: true,
                attention_reason: 'captcha_widget',
            });
        });
        await takeOverComputerForHandoff();
        fireEvent.click(await screen.findByTestId('desktop-bot-return-control'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-code2')).toBe(true));
        await act(async () => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-code2',
                session_key: 'alice:bot_1',
                novnc_url: liveDesktop,
                desktop_user_control: true,
                attention_reason: 'captcha_widget',
            });
        });
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        await act(async () => {
            responseListeners.byEvent['ai-assistant-response']?.({
                request_id: 'desktop-bot-code2',
                session_key: 'alice:bot_1',
                text: 'captcha_widget',
                send_to_user: 'captcha_widget',
                desktop_handoff_url: liveDesktop,
                desktop_user_control: true,
                attention_reason: 'captcha_widget',
            });
        });
        await takeOverComputerForHandoff();
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        expect(screen.queryByText('captcha_widget')).toBeNull();
    });

    it('does not take the keyboard back when a watch that started before the claim says it is free', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        const pendingWatches: Array<(view: { novnc_url: string; user_control: boolean; input_granted: boolean }) => void> = [];
        watchBot.mockImplementation(() => new Promise(resolve => { pendingWatches.push(resolve); }));
        const grants: Array<(view: { input_granted: boolean }) => void> = [];
        setDesktopControl.mockImplementation((_botId?: string, hold?: boolean) => {
            if (!hold) return Promise.resolve({ input_granted: false });
            return new Promise(resolve => { grants.push(resolve); });
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-takeover'));
        await waitFor(() => expect(grants.length).toBeGreaterThan(0));
        await act(async () => { grants.forEach(release => release({ input_granted: true })); });
        await act(async () => {
            pendingWatches.forEach(release => release({ novnc_url: liveDesktop, user_control: false, input_granted: false }));
        });
        const frame = await screen.findByTestId('desktop-bot-handoff');
        expect(frame.getAttribute('src') || '').toContain('view_only=0');
        expect(frame.getAttribute('data-input')).toBe('live');
        expect(screen.queryByTestId('desktop-bot-screen-shield')).toBeNull();
    });

    it('keeps the login picture when a later job fails to send', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        let counter = 0;
        let failSecond: (() => void) | undefined;
        sendTask.mockImplementation((botId: string) => {
            counter += 1;
            if (counter === 2) {
                return new Promise((_resolve, reject) => {
                    failSecond = () => reject(new Error('bot service is unavailable, contact the administrator'));
                });
            }
            return Promise.resolve({ request_id: `desktop-bot-keep${counter}`, deferred: true, session_key: `alice:${botId}` });
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-keep1')).toBe(true));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '顺便截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-keep1',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
        });
        await takeOverComputerForHandoff();
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        if (!failSecond) throw new Error('second send did not start');
        failSecond();
        expect(await screen.findByText('这条没送到——我这边暂时连不上我的服务器。麻烦稍后再发一次。')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live');
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-user');
    });

    it('keeps the desktop picture when another job reports cleared', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        let counter = 0;
        sendTask.mockImplementation(async (botId: string) => {
            counter += 1;
            return { request_id: `desktop-bot-clear${counter}`, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-clear1')).toBe(true));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '顺便截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-clear2')).toBe(true));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        expect(await screen.findByTestId('desktop-bot-stage')).toBeTruthy();
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-clear2',
            session_key: 'alice:bot_1',
            cleared: true,
        });
        expect(screen.getByTestId('desktop-bot-stage')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('vnc.html');
    });

    it('keeps a login keyboard when a watch poll returns after a later job started', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        let releaseWatch: ((view: { novnc_url: string; user_control: boolean }) => void) | undefined;
        watchBot.mockImplementation(() => new Promise(resolve => { releaseWatch = resolve; }));
        let counter = 0;
        sendTask.mockImplementation(async (botId: string) => {
            counter += 1;
            return { request_id: `desktop-bot-poll${counter}`, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-poll1')).toBe(true));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await waitFor(() => expect(watchBot).toHaveBeenCalled());
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '顺便截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-poll2')).toBe(true));
        const release = releaseWatch;
        if (!release) throw new Error('desktop watch did not start');
        await act(async () => {
            release({ novnc_url: liveDesktop, user_control: true });
        });
        takeOverComputerForHandoff();
        expect(await screen.findByTestId('desktop-bot-return-control')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live');
        const login = messagesForBot('alice', 'bot_1').find(item => item.requestId === 'desktop-bot-poll1');
        const beside = messagesForBot('alice', 'bot_1').find(item => item.requestId === 'desktop-bot-poll2');
        expect(login?.userControl).toBe(true);
        expect(beside?.userControl).not.toBe(true);
    });

    it('refreshes the credit balance once for each finished job', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        let counter = 0;
        sendTask.mockImplementation(async (botId: string) => {
            counter += 1;
            return { request_id: `desktop-bot-credit${counter}`, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-credit1')).toBe(true));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '顺便截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === 'desktop-bot-credit2')).toBe(true));
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-credit1',
            session_key: 'alice:bot_1',
            text: '第一件做完了',
            send_to_user: '第一件做完了',
        });
        await waitFor(() => expect(refreshHubCredits).toHaveBeenCalledTimes(1));
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-credit2',
            session_key: 'alice:bot_1',
            text: '第二件做完了',
            send_to_user: '第二件做完了',
        });
        await waitFor(() => expect(refreshHubCredits).toHaveBeenCalledTimes(2));
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-credit1',
            session_key: 'alice:bot_1',
            text: '第一件做完了',
            send_to_user: '第一件做完了',
        });
        await waitFor(() => expect(screen.getByText('第二件做完了')).toBeTruthy());
        expect(refreshHubCredits).toHaveBeenCalledTimes(2);
    });



    it('keeps a collapsed desktop panel closed until a keyboard handoff', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-collapse',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-collapse',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
        });
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(watchBot).not.toHaveBeenCalled();
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-collapse',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
        });
        expect(await screen.findByTestId('desktop-bot-handoff')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-computer')).toBeTruthy();
        expect(screen.getByText('值班 的屏幕')).toBeTruthy();
        await takeOverComputerForHandoff();
        expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull());
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        const watched = watchBot.mock.calls.length;
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-collapse',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
        });
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(watchBot.mock.calls.length).toBe(watched);
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-collapse',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: false,
        });
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-collapse',
            session_key: 'alice:bot_1',
            text: '需要你登录',
            send_to_user: '需要你登录',
            desktop_handoff_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            desktop_user_control: true,
        });
        const stage = await screen.findByTestId('desktop-bot-stage');
        expect(stage.className).toContain('is-user');
        const src = screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '';
        expect(src).toContain('view_only=0');
        expect(src).not.toContain('view_only=1');
    });

    it('opens the next login after a collapsed handoff is released without the screen popping open on the quiet report', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-next',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-next',
            session_key: 'alice:bot_1',
            novnc_url: liveDesktop,
            user_control: true,
        });
        expect(await screen.findByTestId('desktop-bot-handoff')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull());
        // The next turn's first poll already sees the keyboard back. That report
        // ends the collapsed handoff and must not itself open the picture.
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-next',
            session_key: 'alice:bot_1',
            novnc_url: liveDesktop,
            user_control: false,
        });
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-later',
            session_key: 'alice:bot_1',
            novnc_url: liveDesktop,
            user_control: true,
        });
        const stage = await screen.findByTestId('desktop-bot-stage');
        expect(stage.className).toContain('is-user');
        expect(screen.getByTestId('desktop-bot-computer')).toBeTruthy();
    });


    it('clears local history when a bot is deleted', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: { bot_1: [{ id: 'm-1', role: 'user', content: '旧任务' }] },
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const row = screen.getByTestId('desktop-bot-bot_1');
        expect(row?.querySelector('.desktop-bot-workspace__more')).toBeTruthy();
        const removeButton = clickBotAction('bot_1', 'delete');
        expect(removeButton.textContent).toBe('删除');
        expect(removeButton.querySelector('svg')).toBeTruthy();
        await confirmBotDelete();
        expect(await screen.findByTestId('desktop-bot-empty')).toBeTruthy();
        const stored = JSON.parse(localStorage.getItem('maclaw.desktopBotMessages.v1') || '{}') as Record<string, Record<string, unknown[]>>;
        expect((stored.alice?.bot_1 || []).length).toBe(0);
    });

    it('ignores a second delete click until the first request finishes', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '早上', instance_id: 'inst_2' },
        ]);
        let release: (value?: undefined | PromiseLike<undefined>) => void = () => {};
        deleteBot.mockImplementation(() => new Promise(resolve => { release = resolve; }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        // 快速重复点删除项也只弹一个确认框（removeLock 顶住）。
        clickBotAction('bot_1', 'delete');
        const remove = clickBotAction('bot_1', 'delete');
        expect(await screen.findAllByRole('dialog')).toHaveLength(1);
        expect(remove.textContent).toBe('删除');
        expect(remove.querySelector('svg')).toBeTruthy();
        expect(deleteBot).not.toHaveBeenCalled();
        await confirmBotDelete();
        expect(deleteBot).toHaveBeenCalledTimes(1);
        clickBotAction('bot_1', 'delete');
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(deleteBot).toHaveBeenCalledTimes(1);
        fireEvent.click(screen.getByText('日报'));
        expect((screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement).placeholder).toBe('有什么想交给 日报？');
        await act(async () => { release(); });
        expect(screen.queryByTestId('desktop-bot-bot_1')).toBeNull();
        expect((screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement).placeholder).toBe('有什么想交给 日报？');
    });

    it('keeps the bot when delete fails and allows another try', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        deleteBot.mockRejectedValueOnce(new Error('MaClawSrv 不可达'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        clickBotAction('bot_1', 'delete');
        await confirmBotDelete();
        const alert = await screen.findByRole('dialog');
        expect(alert.textContent).toContain('无法删除 MBot');
        expect(alert.textContent).toContain('MaClawSrv 不可达');
        fireEvent.click(within(alert).getByRole('button', { name: /OK|确定/ }));
        expect((await screen.findByTestId('desktop-bot-list-error')).textContent).toBe('MaClawSrv 不可达');
        expect(screen.getByTestId('desktop-bot-bot_1')).toBeTruthy();
        deleteBot.mockResolvedValueOnce(undefined);
        clickBotAction('bot_1', 'delete');
        await confirmBotDelete();
        expect(await screen.findByTestId('desktop-bot-empty')).toBeTruthy();
        expect(deleteBot).toHaveBeenCalledTimes(2);
    });

    it('warns that deleting a bot will stop its running task', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([{ run_id: 'run_1', status: 'running', task: '训练模型' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        clickBotAction('bot_1', 'delete');
        const dialog = await screen.findByRole('dialog');
        expect(dialog.textContent).toContain('确定删除 MBot');
        expect(dialog.textContent).toContain('值班');
        expect(dialog.textContent).toContain('正在运行的任务');
        expect(dialog.textContent).toContain('删除将停止该任务');
        fireEvent.click(within(dialog).getByRole('button', { name: '取消' }));
        await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
        expect(deleteBot).not.toHaveBeenCalled();
        expect(screen.getByTestId('desktop-bot-bot_1')).toBeTruthy();
    });

    it('explains a running-task delete failure in an alert and keeps the bot', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        deleteBot.mockRejectedValueOnce(new Error('this bot has a running task'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        clickBotAction('bot_1', 'delete');
        await confirmBotDelete();
        const alert = await screen.findByRole('dialog');
        expect(alert.textContent).toContain('无法删除 MBot');
        expect(alert.textContent).toContain('有正在运行的任务');
        expect(alert.textContent).toContain('没能停下来');
        fireEvent.click(within(alert).getByRole('button', { name: /OK|确定/ }));
        expect((await screen.findByTestId('desktop-bot-list-error')).textContent).toContain('有正在运行的任务');
        expect(screen.getByTestId('desktop-bot-bot_1')).toBeTruthy();
    });

    it('clears local history when the page closes before delete returns', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: { bot_1: [{ id: 'm-1', role: 'user', content: '旧任务' }] },
        }));
        let release: (value?: undefined | PromiseLike<undefined>) => void = () => {};
        deleteBot.mockImplementation(() => new Promise(resolve => { release = resolve; }));
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        clickBotAction('bot_1', 'delete');
        await confirmBotDelete();
        expect(deleteBot).toHaveBeenCalledWith('bot_1');
        view.unmount();
        await act(async () => { release(); });
        const stored = JSON.parse(localStorage.getItem('maclaw.desktopBotMessages.v1') || '{}') as Record<string, Record<string, unknown[]>>;
        expect((stored.alice?.bot_1 || []).length).toBe(0);
    });


    it('shows the Hub error when the bot list cannot be loaded', async () => {
        listBots.mockRejectedValueOnce(new Error('MaClawSrv 不可达'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect((await screen.findByTestId('desktop-bot-list-error')).textContent).toBe('MaClawSrv 不可达');
        expect(screen.queryByTestId('desktop-bot-empty')).toBeNull();
    });

    it('offers row actions from the ⋯ menu and closes on Escape or outside pointer', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '值班', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('Bot 1')).toBeTruthy();
        // 收起时行内没有零散的操作按钮，只有一枚 ⋯。
        expect(screen.queryByTestId('desktop-bot-edit-bot_1')).toBeNull();
        const more = screen.getByTestId('desktop-bot-more-bot_1');
        expect(more.getAttribute('aria-haspopup')).toBe('menu');
        expect(more.getAttribute('aria-expanded')).toBe('false');
        expect(more.getAttribute('aria-label')).toBe('更多操作');
        expect(more.getAttribute('title')).toBe('更多操作');
        fireEvent.click(more);
        expect(more.getAttribute('aria-expanded')).toBe('true');
        const menu = screen.getByRole('menu');
        expect(within(menu).getByTestId('desktop-bot-edit-bot_1').textContent).toBe('编辑信息');
        expect(within(menu).getByTestId('desktop-bot-style-bot_1').textContent).toBe('性格与说话风格');
        expect(within(menu).getByTestId('desktop-bot-network-bot_1').textContent).toBe('网络设置');
        expect(within(menu).getByTestId('desktop-bot-delete-bot_1').textContent).toBe('删除');

        // Escape 关闭，并把焦点还给触发器。
        fireEvent.keyDown(menu, { key: 'Escape' });
        await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
        expect(document.activeElement).toBe(more);

        // 点击菜单之外（document pointerdown）也会关闭。
        openBotRowMenu('bot_1');
        expect(screen.getByRole('menu')).toBeTruthy();
        fireEvent.pointerDown(document.body);
        await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
    });

    // MBot 自己的网络设置从行菜单进入：弹窗标题是「网络设置」，段标题带
    // MBot 名字，缺省选中「走全局设置」，页脚是本段的保存按钮——公用设置的
    // 账号段不在里面。
    it('opens the per-MBot network dialog from the row menu', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '值班', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('Bot 1')).toBeTruthy();
        openBotRowMenu('bot_1');
        fireEvent.click(screen.getByTestId('desktop-bot-network-bot_1'));
        expect(await screen.findByTestId('bot-network-dialog')).toBeTruthy();
        expect(screen.getByText('MBot「Bot 1」')).toBeTruthy();
        expect(screen.getByTestId('bot-network-bot-current').textContent).toBe('当前生效：智能');
        expect(screen.getByTestId('bot-network-bot-mode-default')).toHaveProperty('checked', true);
        expect(screen.getByTestId('bot-network-bot-save')).toHaveProperty('disabled', true);
        expect(screen.queryByTestId('bot-network-current')).toBeNull();
        expect(screen.queryByTestId('bot-network-mode-smart')).toBeNull();
    });

    // 保存链路：MBot 弹窗的保存只走 SaveBotNetwork，账号的 SaveDesktopProxyMode
    // 不被碰到——两段各存各的，别让改一个 MBot 的路由动了全局默认。
    it('saves one MBot route through SaveBotNetwork only', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '值班', instance_id: 'inst_1' }]);
        saveBotNetwork.mockClear();
        saveDesktopProxyMode.mockClear();
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('Bot 1')).toBeTruthy();
        openBotRowMenu('bot_1');
        fireEvent.click(screen.getByTestId('desktop-bot-network-bot_1'));
        expect(await screen.findByTestId('bot-network-dialog')).toBeTruthy();
        const direct = screen.getByTestId('bot-network-bot-mode-direct').closest('.bot-llm-dialog__option') as HTMLElement;
        fireEvent.click(within(direct).getByText('直连'));
        fireEvent.click(screen.getByTestId('bot-network-bot-save'));
        await waitFor(() => expect(saveBotNetwork).toHaveBeenCalledWith('bot_1', 'direct', ''));
        expect(saveDesktopProxyMode).not.toHaveBeenCalled();
    });

    it('keeps only one row menu open at a time', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '早上', instance_id: 'inst_2' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('值班')).toBeTruthy();
        openBotRowMenu('bot_1');
        expect(screen.getAllByRole('menu')).toHaveLength(1);
        // 真实浏览器里 pointerdown 先关上一份菜单，再点开下一行。
        fireEvent.pointerDown(screen.getByTestId('desktop-bot-more-bot_2'));
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_2'));
        expect(screen.getAllByRole('menu')).toHaveLength(1);
        expect(screen.getByTestId('desktop-bot-delete-bot_2')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-delete-bot_1')).toBeNull();

        // 键盘 Enter 激活不经过 pointerdown：父组件抓手互斥，仍只留一份。
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        expect(screen.getAllByRole('menu')).toHaveLength(1);
        expect(screen.getByTestId('desktop-bot-delete-bot_1')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-delete-bot_2')).toBeNull();
    });

    it('keeps the bot when renaming fails', async () => {
        listBots.mockResolvedValueOnce([{ id: 'bot_1', title: 'Bot 1', description: '值班', instance_id: 'inst_1' }]);
        renameBot.mockRejectedValueOnce(new Error('MaClawSrv 不可达'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('Bot 1')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        fireEvent.click(screen.getByTestId('desktop-bot-edit-bot_1'));
        const editDialog = await screen.findByTestId('bot-edit-dialog');
        fireEvent.change(within(editDialog).getByLabelText('名称'), { target: { value: '新名字' } });
        fireEvent.click(within(editDialog).getByRole('button', { name: '保存' }));
        expect(await screen.findByText('MaClawSrv 不可达')).toBeTruthy();
        expect(screen.getByTestId('bot-edit-dialog')).toBeTruthy();
        fireEvent.click(within(editDialog).getByRole('button', { name: '取消' }));
        expect(screen.queryByTestId('bot-edit-dialog')).toBeNull();
        expect(screen.getByText('Bot 1')).toBeTruthy();
        expect(screen.queryByText('新名字')).toBeNull();
    });

    it('edits bot info through the modal dialog and cancels cleanly', async () => {
        listBots.mockResolvedValueOnce([{ id: 'bot_1', title: 'Bot 1', description: '值班', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('Bot 1')).toBeTruthy();

        // The dialog owns the fields; the row never turns into inputs.
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        fireEvent.click(screen.getByTestId('desktop-bot-edit-bot_1'));
        const dialog = screen.getByTestId('bot-edit-dialog');
        expect(within(dialog).getByLabelText('名称')).toBeTruthy();
        expect(within(screen.getByTestId('desktop-bot-bot_1')).queryByLabelText('名称')).toBeNull();

        // An empty name cannot be saved.
        const name = within(dialog).getByLabelText('名称') as HTMLInputElement;
        fireEvent.change(name, { target: { value: '  ' } });
        expect((within(dialog).getByRole('button', { name: '保存' }) as HTMLButtonElement).disabled).toBe(true);

        // Escape cancels without touching the backend.
        fireEvent.change(name, { target: { value: '值班' } });
        fireEvent.keyDown(dialog, { key: 'Escape' });
        expect(screen.queryByTestId('bot-edit-dialog')).toBeNull();
        expect(renameBot).not.toHaveBeenCalled();
        expect(screen.getByText('Bot 1')).toBeTruthy();

        // Reopen and save: the rename reaches the backend and refreshes the row.
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        fireEvent.click(screen.getByTestId('desktop-bot-edit-bot_1'));
        const reopened = screen.getByTestId('bot-edit-dialog');
        fireEvent.change(within(reopened).getByLabelText('名称'), { target: { value: '值班' } });
        fireEvent.change(within(reopened).getByLabelText('描述'), { target: { value: '晚上值守' } });
        fireEvent.click(within(reopened).getByRole('button', { name: '保存' }));
        await waitFor(() => expect(renameBot).toHaveBeenCalledWith('bot_1', '值班', '晚上值守'));
        expect(await screen.findByText('晚上值守')).toBeTruthy();
        expect(screen.queryByTestId('bot-edit-dialog')).toBeNull();
    });

    it('shows the result that arrived after leaving the bots page', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-1',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('打开示例网站')).toBeTruthy();
        view.unmount();
        handleDesktopBotResult({
            request_id: 'desktop-bot-1',
            session_key: 'alice:bot_1',
            text: '已打开 example.org',
            send_to_user: '已打开 example.org',
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        expect(await screen.findByText('已打开 example.org')).toBeTruthy();
        expect(screen.queryByText('正在工作')).toBeNull();
    });

    it('shows a desktop screenshot inside the bot reply', async () => {
        const png = 'iVBORw0KGgo=';
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-shot',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '看一下环境' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('看一下环境')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-shot',
            session_key: 'alice:bot_1',
            text: '桌面截图已生成',
            send_to_user: '桌面截图已生成',
            desktop_images: [
                { mime: 'image/png', data: png },
                { mime: 'text/html', data: png },
            ],
        });
        const img = await screen.findByTestId('desktop-bot-screenshot');
        expect(img.getAttribute('src')).toBe(`data:image/png;base64,${png}`);
        expect(img.getAttribute('alt')).toBe('桌面截图');
        expect(screen.getByText('桌面截图已生成')).toBeTruthy();

        fireEvent.click(screen.getByTestId('desktop-bot-screenshot-open'));
        const preview = await screen.findByTestId('desktop-bot-shot-preview');
        expect(preview.getAttribute('role')).toBe('dialog');
        expect(preview.getAttribute('aria-modal')).toBe('true');
        expect(preview.getAttribute('aria-label')).toBe('桌面截图');
        const full = within(preview).getByTestId('desktop-bot-shot-preview-image');
        expect(full.getAttribute('src')).toBe(`data:image/png;base64,${png}`);
        expect(full.getAttribute('alt')).toBe('');
        expect(screen.getByTestId('desktop-bot-shot-preview-close')).toBe(document.activeElement);
        fireEvent.keyDown(document, { key: 'Tab' });
        expect(full).toBe(document.activeElement);
        fireEvent.keyDown(document, { key: 'Tab' });
        expect(screen.getByTestId('desktop-bot-shot-preview-close')).toBe(document.activeElement);
        fireEvent.keyDown(document, { key: 'Tab', shiftKey: true });
        expect(screen.getByTestId('desktop-bot-command')).not.toBe(document.activeElement);
        fireEvent.mouseDown(full);
        fireEvent.click(full);
        expect(screen.getByTestId('desktop-bot-shot-preview')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-shot-preview').className).toContain('is-zoomed');
        expect(full.className).toContain('is-zoomed');
        expect(full.getAttribute('aria-label')).toBe('适合窗口');
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.getByTestId('desktop-bot-shot-preview')).toBeTruthy();
        expect(full.className).not.toContain('is-zoomed');

        fireEvent.click(screen.getByTestId('desktop-bot-shot-preview-close'));
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-shot-preview')).toBeNull());
        expect(screen.getByTestId('desktop-bot-screenshot-open')).toBe(document.activeElement);

        fireEvent.click(screen.getByTestId('desktop-bot-screenshot-open'));
        fireEvent.keyDown(document, { key: 'Escape' });
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-shot-preview')).toBeNull());

        fireEvent.click(screen.getByTestId('desktop-bot-screenshot-open'));
        const again = screen.getByTestId('desktop-bot-shot-preview');
        fireEvent.mouseDown(again);
        fireEvent.click(again);
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-shot-preview')).toBeNull());
        expect(document.body.style.overflow).toBe('');
    });

    it('shows a screenshot from the local file and does not store the bytes', async () => {
        const png = 'iVBORw0KGgo=';
        const shotPath = 'C:\\Users\\alice\\.maclaw\\data\\bot-files\\bot_1\\screenshot.png';
        readShot.mockResolvedValue({ mime: 'image/png', data: png });
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-shot-file',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '看一下环境' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('看一下环境')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-shot-file',
            session_key: 'alice:bot_1',
            text: '桌面截图已生成',
            send_to_user: '桌面截图已生成',
            desktop_shot_paths: ['../secret.png', shotPath],
            desktop_images: [{ mime: 'image/png', data: 'SHOULD_NOT_STORE' }],
        });
        const img = await screen.findByTestId('desktop-bot-screenshot');
        expect(img.getAttribute('src')).toBe(`data:image/png;base64,${png}`);
        fireEvent.click(screen.getByRole('button', { name: '查看大图' }));
        expect((await screen.findByTestId('desktop-bot-shot-preview-image')).getAttribute('src')).toBe(`data:image/png;base64,${png}`);
        fireEvent.click(screen.getByRole('button', { name: '关闭' }));
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-shot-preview')).toBeNull());
        expect(readShot).toHaveBeenCalledWith(shotPath);
        const stored = localStorage.getItem('maclaw.desktopBotMessages.v1') || '';
        expect(stored).toContain(JSON.stringify(shotPath));
        expect(stored).not.toContain('SHOULD_NOT_STORE');
        expect(stored).not.toContain(png);
    });

    it('fetches a screenshot by attachment id and does not keep the bytes', async () => {
        const png = 'iVBORw0KGgo=';
        fetchShot.mockResolvedValue({ mime: 'image/png', data: png });
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-shot-id',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '看一下环境' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('看一下环境')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-shot-id',
            session_key: 'alice:bot_1',
            text: '桌面截图已生成',
            send_to_user: '桌面截图已生成',
            desktop_attachment_ids: ['shot-1'],
        });
        const img = await screen.findByTestId('desktop-bot-screenshot');
        expect(img.getAttribute('src')).toBe(`data:image/png;base64,${png}`);
        expect(fetchShot).toHaveBeenCalledWith('bot_1', 'shot-1');
        const stored = localStorage.getItem('maclaw.desktopBotMessages.v1') || '';
        expect(stored).toContain('shot-1');
        expect(stored).not.toContain(png);
    });

    it('drops the screenshot preview when the account changes', async () => {
        const png = 'iVBORw0KGgo=';
        listBots.mockResolvedValue([
            { id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '早上', instance_id: 'inst_2' },
        ]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-shot-switch',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '看一下环境' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('看一下环境')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-shot-switch',
            session_key: 'alice:bot_1',
            text: '桌面截图已生成',
            send_to_user: '桌面截图已生成',
            desktop_images: [{ mime: 'image/png', data: png }],
        });
        fireEvent.click(await screen.findByTestId('desktop-bot-screenshot-open'));
        expect(await screen.findByTestId('desktop-bot-shot-preview')).toBeTruthy();
        fireEvent.click(screen.getByText('日报'));
        expect(screen.queryByTestId('desktop-bot-shot-preview')).toBeNull();
        expect(document.body.style.overflow).toBe('');

        fireEvent.click(screen.getByText('Bot 1'));
        fireEvent.click(await screen.findByTestId('desktop-bot-screenshot-open'));
        expect(screen.getByTestId('desktop-bot-shot-preview')).toBeTruthy();
        view.rerender(<DialogProvider><DesktopBotWorkspace lang="zh-Hans" userId="bob" /></DialogProvider>);
        expect(screen.queryByTestId('desktop-bot-shot-preview')).toBeNull();
        expect(document.body.style.overflow).toBe('');
    });

    it('shows a document download on the bot reply', async () => {
        const docx = 'application/vnd.openxmlformats-officedocument.wordprocessingml.document';
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-file',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '生成一篇word文档发我' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('生成一篇word文档发我')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-file',
            session_key: 'alice:bot_1',
            text: '文件已放在这条回复里',
            send_to_user: '文件已放在这条回复里',
            desktop_files: [
                { name: '../secret.docx', mime: docx, data: 'd29yZA==' },
                { name: '自我描述.docx', mime: docx, data: 'd29yZA==' },
            ],
        });
        expect(await screen.findByText('产出物')).toBeTruthy();
        expect(screen.getByText('自我描述.docx')).toBeTruthy();
        expect(screen.getByText('查看文档')).toBeTruthy();
        expect(screen.getByText('预览')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-file')).toBeNull();
        expect(screen.queryByText('下载 ../secret.docx')).toBeNull();
    });

    it('shows a pdf download on the bot reply', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-pdf',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '把北京天气的 PDF 发给我' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('把北京天气的 PDF 发给我')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-pdf',
            session_key: 'alice:bot_1',
            text: '天气文件已附在这条消息上',
            send_to_user: '天气文件已附在这条消息上',
            desktop_files: [
                { name: '../secret.pdf', mime: 'application/pdf', data: 'd29yZA==' },
                { name: '北京天气.pdf', mime: 'application/pdf', data: 'd29yZA==' },
            ],
        });
        expect(await screen.findByText('产出物')).toBeTruthy();
        expect(screen.getByText('北京天气.pdf')).toBeTruthy();
        expect(screen.getByText('查看文档')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-file')).toBeNull();
        expect(screen.queryByText('下载 ../secret.pdf')).toBeNull();
    });

    it('lists a saved document on the artifacts tab and opens it', async () => {
        const docPath = 'C:\\Users\\alice\\MaClaw\\bot-files\\北京天气.pdf';
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-artifacts',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '把天气 PDF 发给我' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('把天气 PDF 发给我')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-artifacts',
            session_key: 'alice:bot_1',
            text: '天气文件已放好',
            send_to_user: '天气文件已放好',
            local_file_paths: [docPath],
        });
        expect(await screen.findByText('北京天气.pdf')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-artifacts'));
        const table = await screen.findByTestId('desktop-bot-artifact-table');
        expect(table.textContent).toContain('名称');
        expect(table.textContent).toContain('北京天气.pdf');
        fireEvent.click(screen.getByTestId('desktop-bot-artifact-row'));
        expect(openFile).toHaveBeenCalledWith(docPath);
    });

    it('lists the relay files on the relay tab and opens one', async () => {
        const relayPath = 'C:\\Users\\alice\\MaClaw\\bot_1\\snapshot_dbs.py';
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        listRelayFiles.mockResolvedValue([
            { id: 'r1', bot_id: 'bot_1', direction: 'to_local', name: 'snapshot_dbs.py', local_path: relayPath, size: 821, done: 821, state: 'done', at: '2026-12-13T04:00:00Z' },
            { id: 'r2', bot_id: 'bot_1', direction: 'to_cloud', name: 'win_snapshot.ps1', local_path: 'C:\\Users\\alice\\MaClaw\\bot_1\\win_snapshot.ps1', size: 969, done: 969, state: 'done', at: '2026-12-13T03:00:00Z' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const tab = await screen.findByTestId('desktop-bot-tab-relay');
        expect(tab.textContent).toBe('中继文件');
        fireEvent.click(tab);
        const table = await screen.findByTestId('desktop-bot-relay-table');
        expect(table.textContent).toContain('名称');
        expect(table.textContent).toContain('snapshot_dbs.py');
        expect(table.textContent).toContain('存到本机');
        expect(table.textContent).toContain('传到云端');
        fireEvent.click(screen.getByText('snapshot_dbs.py'));
        expect(openFile).toHaveBeenCalledWith(relayPath);
    });

    it('clears the busy row whichever path delivers the final reply', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-final',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '做两页 PDF' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('做两页 PDF')).toBeTruthy();
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        expect(await screen.findByTestId('desktop-bot-processing')).toBeTruthy();
        // The result reaches the transcript through the store (as a timer pull
        // or a restart recovery does), not through this turn's live claim.
        handleDesktopBotResult({
            request_id: 'desktop-bot-final',
            session_key: 'alice:bot_1',
            text: '两页 PDF 做好了',
            send_to_user: '两页 PDF 做好了',
        });
        act(() => { window.dispatchEvent(new CustomEvent('maclaw-bot-synced', { detail: { userId: 'alice', botId: 'bot_1' } })); });
        expect(await screen.findByText('两页 PDF 做好了')).toBeTruthy();
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-processing')).toBeNull());
    });

    it('does not carry process notes into the next run', async () => {
        let runSeq = 0;
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: `desktop-bot-process-${++runSeq}`,
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '做第一件' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByTestId('desktop-bot-processing')).toBeTruthy();
        act(() => { responseListeners.byEvent['desktop-bot-process']?.({ bot_id: 'bot_1', run_id: 'run_p1', process: ['笔记一', '笔记二'] }); });
        expect(screen.getByTestId('desktop-bot-process-status-bot_1').textContent).toContain('过程 (2)');
        // The turn settles through the store, like a timer pull does.
        handleDesktopBotResult({
            request_id: 'desktop-bot-process-1',
            session_key: 'alice:bot_1',
            text: '第一件做完了',
            send_to_user: '第一件做完了',
        });
        act(() => { window.dispatchEvent(new CustomEvent('maclaw-bot-synced', { detail: { userId: 'alice', botId: 'bot_1' } })); });
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-processing')).toBeNull());
        // The next run opens with no chip: the previous run's log is gone.
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '做第二件' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByTestId('desktop-bot-processing')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-process-status-bot_1')).toBeNull();
        // A fresh process event for the new run replaces, not appends.
        act(() => { responseListeners.byEvent['desktop-bot-process']?.({ bot_id: 'bot_1', run_id: 'run_p2', process: ['新一件的笔记'] }); });
        expect(screen.getByTestId('desktop-bot-process-status-bot_1').textContent).toContain('过程 (1)');
        expect(screen.getByTestId('desktop-bot-process-status-bot_1').textContent).not.toContain('笔记一');
    });

    it('splits a reply into beats and corrects an attachment that never arrived', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-beats',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '把天气 PDF 发给我' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('把天气 PDF 发给我')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-beats',
            session_key: 'alice:bot_1',
            text: '天气 PDF 做好了。\n---\n两页 PDF 就附在这条消息里。',
            send_to_user: '天气 PDF 做好了。\n---\n两页 PDF 就附在这条消息里。',
        });
        const beat = await screen.findByTestId('desktop-bot-beat');
        expect(beat.textContent).toBe('天气 PDF 做好了。');
        expect(await screen.findByText(/更正：这条消息实际没有收到附件/)).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-log').textContent).not.toContain('---');
    });

    it('shows a saved document in the result area', async () => {
        const docx = 'application/vnd.openxmlformats-officedocument.wordprocessingml.document';
        const docPath = 'C:\\Users\\alice\\MaClaw\\bot-files\\自我描述.docx';
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-saved',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '生成一篇word文档发我' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('生成一篇word文档发我')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-saved',
            session_key: 'alice:bot_1',
            text: '文件已放在这条回复里',
            send_to_user: '文件已放在这条回复里',
            local_file_paths: ['../secret.docx', docPath],
            desktop_files: [
                { name: '自我描述.docx', mime: docx, data: 'd29yZA==' },
            ],
        });
        expect(await screen.findByTestId('task-result-view-btn')).toBeTruthy();
        expect(screen.getByText('查看文档')).toBeTruthy();
        expect(screen.getByTestId('task-result-export-btn').textContent).toContain('导出');
        expect(screen.getByText('自我描述.docx')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-file')).toBeNull();
        expect(screen.queryByText('../secret.docx')).toBeNull();
        const stored = localStorage.getItem('maclaw.desktopBotMessages.v1') || '';
        expect(stored).toContain(JSON.stringify(docPath));
        expect(stored).not.toContain('d29yZA==');
        fireEvent.click(screen.getByTestId('task-result-preview-btn'));
        const preview = await screen.findByTestId('bot-file-preview');
        expect(preview.getAttribute('aria-label')).toBe('文件预览');
        expect(screen.getByTestId('bot-file-preview-title').textContent).toBe('自我描述.docx');
        expect(previewFile).toHaveBeenCalledWith(docPath);
        expect(await screen.findByTestId('docx-preview-error')).toBeTruthy();
        expect(openFile).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('bot-file-preview-close'));
        await waitFor(() => expect(screen.queryByTestId('bot-file-preview')).toBeNull());
        fireEvent.click(screen.getByTestId('task-result-view-btn'));
        expect(openFile).toHaveBeenCalledWith(docPath);
        expect(showFile).not.toHaveBeenCalled();
    });

    it('shows the login desktop again after leaving the bots page', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-2',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('打开示例网站')).toBeTruthy();
        view.unmount();
        handleDesktopBotView({
            request_id: 'desktop-bot-2',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        await takeOverComputerForHandoff();
        expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
        await screen.findByTestId('desktop-bot-handoff');
        await waitFor(() => {
            const loginSrc = screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '';
            expect(loginSrc).toContain('view_only=0');
            expect(loginSrc).not.toContain('view_only=1');
        });
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-user');
    });

    it('shows a result that arrives after the bot page is open again', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-3',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('打开示例网站')).toBeTruthy();
        view.unmount();
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        expect(await screen.findByText('打开示例网站')).toBeTruthy();
        await act(async () => {
            responseListeners.byEvent['ai-assistant-response']?.({
                request_id: 'desktop-bot-3',
                session_key: 'alice:bot_1',
                text: '已打开 example.org',
                send_to_user: '已打开 example.org',
                desktop_handoff_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
                desktop_user_control: true,
            });
        });
        expect(await screen.findByText('已打开 example.org')).toBeTruthy();
        await takeOverComputerForHandoff();
        expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
    });

    it('shows the Hub error when a bot cannot be created', async () => {
        createBot.mockRejectedValueOnce(new Error('MaClawSrv 不可达'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        fireEvent.click(await screen.findByTestId('bot-edit-save'));
        expect((await screen.findByTestId('desktop-bot-list-error')).textContent).toBe('MaClawSrv 不可达');
        expect(screen.getByTestId('desktop-bot-empty')).toBeTruthy();
    });

    it('keeps the browser on screen when the command times out', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-4',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('打开示例网站')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-4',
            session_key: 'alice:bot_1',
            error: 'MaClawSrv 没有在时限内返回结果',
            desktop_handoff_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
        });
        // The timeout wording differs from the unreachable wording so the
        // colleague excuse matches what actually happened.
        expect(await screen.findByText('这个任务等了太久，我这边超时了。稍后再发一次试试。')).toBeTruthy();
        expect(screen.queryByText('MaClawSrv 没有在时限内返回结果')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-stage')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        expect(watchBot).not.toHaveBeenCalled();
    });

    it('says the bot credit allowance is used up instead of the server sentence', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-credits',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('打开示例网站')).toBeTruthy();
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-credits',
            session_key: 'alice:bot_1',
            error: 'selected model grant credits are exhausted',
        });
        expect(await screen.findByText('你的 Credits 已经用完。请充值，或把这个 MBot 改成自己的模型。')).toBeTruthy();
        expect(screen.queryByText('selected model grant credits are exhausted')).toBeNull();
    });























    it('stops the desktop from the pause mark above the composer', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '码卡龙本龙', description: '共用桌面', instance_id: 'inst_1' }]);
        understandTask.mockResolvedValue({ told: '好的，这就去小红书。', instruction: '去小红书打招呼', pace: 'direct' });
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-xhs', deferred: true, session_key: 'alice:bot_1' });
        listActiveRuns.mockImplementation(async () => (
            cancelRun.mock.calls.length > 0 ? [] : [{ run_id: 'run-xhs', task_text: '去小红书打招呼' }]
        ));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('码卡龙本龙'));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '去小红书上给大家打个招呼' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        const pause = await screen.findByTestId('desktop-bot-pause');
        expect(pause.getAttribute('aria-label')).toBe('暂停');
        fireEvent.click(pause);
        expect(await screen.findByText('先暂停了。交还或说继续后，同一项接着做。')).toBeTruthy();
        expect(pauseRun).toHaveBeenCalledWith('bot_1', 'run-xhs', 'pause');
        expect(cancelRun).not.toHaveBeenCalled();
    });

    it('stops a run this window did not start, found on Hub, once per tap burst', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '码卡龙本龙', description: '共用桌面', instance_id: 'inst_1' }]);
        understandTask.mockResolvedValue({ told: '好的，这就去知乎。', instruction: '做摘要发知乎', pace: 'direct' });
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-zh', deferred: true, session_key: 'alice:bot_1' });
        listActiveRuns.mockResolvedValue([]);
        listTaskRuns.mockImplementation(async () => (
            cancelRun.mock.calls.length > 0 ? [] : [{ run_id: 'run_eafb6f42', bot_id: 'bot_1', source: 'desktop', status: 'running', task: '做摘要发知乎' }]
        ));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('码卡龙本龙'));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '做今天的摘要发知乎' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        const pause = await screen.findByTestId('desktop-bot-pause');
        fireEvent.click(pause);
        fireEvent.click(pause);
        fireEvent.click(pause);
        await waitFor(() => expect(pauseRun).toHaveBeenCalledWith('bot_1', 'run_eafb6f42', 'pause'));
        expect(await screen.findByText('先暂停了。交还或说继续后，同一项接着做。')).toBeTruthy();
        expect(pauseRun).toHaveBeenCalledTimes(1);
        expect(cancelRun).not.toHaveBeenCalled();
        expect(screen.queryByText(/nothing|Say plainly/i)).toBeNull();
    });

    it('offers only 停止 while the bot drives and brings takeover back after the stop', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '码卡龙本龙', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1&resize=scale&view_only=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-xhs', deferred: true, session_key: 'alice:bot_1' });
        listActiveRuns.mockImplementation(async () => (
            cancelRun.mock.calls.length > 0 ? [] : [{ run_id: 'run-xhs', task_text: '去小红书打招呼' }]
        ));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('码卡龙本龙'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '去小红书上给大家打个招呼' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const stop = await screen.findByTestId('desktop-bot-panel-stop');
        expectStopOnly();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('watch');
        fireEvent.click(stop);
        await waitFor(() => expect(cancelRun).toHaveBeenCalledWith('bot_1', 'run-xhs'));
        // Once the run is gone the takeover controls come back.
        expect(await screen.findByTestId('desktop-bot-takeover')).toBeTruthy();
    });






    it('shows a result that finished while this GUI was offline', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        const report = {
            request_id: 'desktop-bot-deliver-run_done',
            session_key: 'alice:bot_1',
            delivery_report: true,
            text: '报表已下载',
            send_to_user: '报表已下载',
        };
        responseListeners.byEvent['desktop-bot-report']?.(report);
        responseListeners.byEvent['desktop-bot-report']?.(report);
        expect(await screen.findByText('报表已下载')).toBeTruthy();
        expect(screen.getAllByText('报表已下载')).toHaveLength(1);
    });



    it('keeps a schedule report that arrives while the bot page is closed', () => {
        const payload = {
            request_id: 'desktop-bot-sched-closed-1',
            session_key: 'alice:bot_1',
            schedule_report: true,
            text: '你好。',
            send_to_user: '你好。',
        };
        handleDesktopBotReport(payload);
        handleDesktopBotReport(payload);
        const stored = JSON.parse(localStorage.getItem('maclaw.desktopBotMessages.v1') || '{}') as { alice?: { bot_1?: Array<{ content?: string; phase?: string; requestId?: string }> } };
        expect(stored.alice?.bot_1).toHaveLength(1);
        expect(stored.alice?.bot_1?.[0].content).toBe('你好。');
        expect(stored.alice?.bot_1?.[0].phase).toBeUndefined();
        expect(stored.alice?.bot_1?.[0].requestId).toBe('desktop-bot-sched-closed-1');
    });

    it('lists this bot schedules and deletes one', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listSchedules.mockResolvedValue([
            { id: 'sched-1', name: '每分钟问好', action: '向用户问好一次。', interval_minutes: 1, hour: 0, minute: 0, day_of_week: -1, status: 'active' },
            { id: 'sched-2', name: '早间简报', action: '整理早间简报。', interval_minutes: 0, hour: 8, minute: 30, day_of_week: 1, status: 'active' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-schedules'));
        expect(await screen.findByText('每分钟问好')).toBeTruthy();
        expect(screen.getByText('每分钟')).toBeTruthy();
        expect(screen.getByText('周一 08:30')).toBeTruthy();
        expect(screen.getByText('向用户问好一次。')).toBeTruthy();
        expect(listSchedules).toHaveBeenCalledWith('bot_1');

        fireEvent.click(screen.getByTestId('desktop-bot-schedule-delete-sched-1'));
        await confirmBotDelete();
        await waitFor(() => expect(deleteSchedule).toHaveBeenCalledWith('bot_1', 'sched-1'));
        await waitFor(() => expect(screen.queryByText('每分钟问好')).toBeNull());
        expect(screen.getByText('早间简报')).toBeTruthy();
        expect(screen.getByText('周一 08:30')).toBeTruthy();
    });

    // The task list does not show a duty that is only waiting for its next
    // tick, so the 定时任务 tab is where a timer is held and released.
    it('holds a schedule from the schedules tab and lets it run again', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listSchedules.mockResolvedValue([
            { id: 'sched-1', name: '每分钟问好', action: '向用户问好一次。', interval_minutes: 1, hour: 0, minute: 0, day_of_week: -1, status: 'active' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-schedules'));

        const hold = await screen.findByTestId('desktop-bot-schedule-pause-sched-1');
        expect(hold.textContent).toBe('暂停');
        fireEvent.click(hold);
        await waitFor(() => expect(pauseSchedule).toHaveBeenCalledWith('bot_1', 'sched-1'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-schedule-pause-sched-1').textContent).toBe('继续'));

        fireEvent.click(screen.getByTestId('desktop-bot-schedule-pause-sched-1'));
        await waitFor(() => expect(resumeSchedule).toHaveBeenCalledWith('bot_1', 'sched-1'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-schedule-pause-sched-1').textContent).toBe('暂停'));
    });

    it('lists ongoing tasks and stops, cancels queued and closes stale ones', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            { run_id: 'run_a', bot_id: 'bot_1', source: 'desktop', status: 'running', task: '打开知乎发文章', step: '正在打开网页', started_at: '2026-10-22T07:05:00Z' },
            { run_id: 'run_old', bot_id: 'bot_1', source: 'server', status: 'running', task: '', stale: true, started_at: '2026-10-22T01:00:00Z' },
            { run_id: '', bot_id: 'bot_1', source: 'queue', status: 'queued', task: '下一件事', client_message_id: 'msg_wait' },
            { run_id: '', bot_id: 'bot_1', source: 'desktop', status: 'queued', task: '正在接单的事' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));
        // Status words and stamps now live in per-row pills and meta spans,
        // so assert them inside their own row: bare-text queries collide
        // with sibling suites that render the same stamps.
        const taskRows = await screen.findAllByTestId('desktop-bot-task-row');
        expect(taskRows).toHaveLength(4);
        expect(within(taskRows[0]).getByText('打开知乎发文章')).toBeTruthy();
        expect(within(taskRows[0]).getByText('正在打开网页')).toBeTruthy();
        expect(within(taskRows[0]).getByText('进行中')).toBeTruthy();
        expect(within(taskRows[0]).getByText(/开始 10-22 15:05/)).toBeTruthy();
        expect(within(taskRows[0]).getByTitle('run_a').textContent).toBe('a');
        expect(within(taskRows[1]).getByText('可能已中断').className).toContain('is-stale');
        expect(within(taskRows[1]).getByText(/开始 10-22 09:00/)).toBeTruthy();
        expect(within(taskRows[2]).getByText(/排队中/).className).toContain('is-off');
        expect(screen.getAllByText(/排队中/)).toHaveLength(2);
        expect(screen.getByTestId('desktop-bot-task-stop-run_a').textContent).toBe('停止');
        expect(screen.getByTestId('desktop-bot-task-stop-run_old').textContent).toBe('取消');
        expect(screen.getByTestId('desktop-bot-task-stop-queue:msg_wait').textContent).toBe('取消');
        expect(screen.getByTestId('desktop-bot-task-stop-queued').textContent).toBe('取消');

        fireEvent.click(screen.getByTestId('desktop-bot-task-stop-run_a'));
        await waitFor(() => expect(cancelRun).toHaveBeenCalledWith('bot_1', 'run_a'));
        fireEvent.click(screen.getByTestId('desktop-bot-task-stop-run_old'));
        await waitFor(() => expect(cancelRun).toHaveBeenCalledWith('bot_1', 'run_old'));
        fireEvent.click(screen.getByTestId('desktop-bot-task-stop-queue:msg_wait'));
        await waitFor(() => expect(cancelQueueItem).toHaveBeenCalledWith('bot_1', 'msg_wait'));
        fireEvent.click(screen.getByTestId('desktop-bot-task-stop-queued'));
        await waitFor(() => expect(armAdmitCancel).toHaveBeenCalledWith('bot_1'));
        expect(listTaskRuns).toHaveBeenCalledWith('bot_1');
    });

    it('lists and manages SSH connections and remote background tasks', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([]);
        listSSHState.mockResolvedValue({
            scope: 'owner',
            sessions: [{ session_id: 'ssh-1', host_id: 'root@gpu.example:22', host_label: 'gpu', status: 'running', created_at: '2026-10-22T07:05:00Z', last_output: 'train epoch 3 loss=0.42' }],
            background_tasks: [{ task_id: 'task-1', session_id: 'ssh-1', command: 'python train.py', status: 'running', pid: '42', started_at: '2026-10-22T07:10:00Z' }],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        expect(await screen.findByTestId('desktop-bot-ssh-panel')).toBeTruthy();
        expect(screen.getByText('gpu')).toBeTruthy();
        expect(screen.getByText('python train.py')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-ssh-output-ssh-1').textContent).toContain('train epoch 3');
        expect(listSSHState).toHaveBeenCalledWith('bot_1');

        fireEvent.click(screen.getByTestId('desktop-bot-ssh-close-ssh-1'));
        await confirmBotDelete('断开');
        await waitFor(() => expect(closeSSHSession).toHaveBeenCalledWith('bot_1', 'ssh-1'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-ssh-notice').textContent).toBe('SSH 已断开。'));
        fireEvent.click(screen.getByTestId('desktop-bot-ssh-kill-task-1'));
        await confirmBotDelete('终止');
        await waitFor(() => expect(killSSHTask).toHaveBeenCalledWith('bot_1', 'task-1'));
    });

    it('renders the SSH vacant card when no connections or background tasks exist', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 3', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([]);
        listSSHState.mockResolvedValue({ scope: 'owner', sessions: [], background_tasks: [] });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 3'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        expect(await screen.findByTestId('desktop-bot-ssh-empty').then(node => node.textContent)).toBe('没有 SSH 连接或远程后台任务。');
        expect(screen.queryByTestId('desktop-bot-ssh-session-row')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-ssh-task-row')).toBeNull();
    });

    it('keeps settled SSH background tasks read-only with a localized pill', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 4', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([]);
        listSSHState.mockResolvedValue({
            scope: 'owner',
            sessions: [],
            background_tasks: [{ task_id: 'task-done', command: 'tail -f app.log', status: 'done', started_at: '2026-10-22T07:10:00Z' }],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 4'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        expect(await screen.findByTestId('desktop-bot-ssh-task-row')).toBeTruthy();
        expect(screen.getByText('已完成')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-ssh-kill-task-done')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-ssh-empty')).toBeNull();
    });

    it('never shows the creation-time placeholder as the step of a duty that waits on the person', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting',
                task: '桌面已自动交还给你（对方一段时间没再操作）',
                commitment_id: 'cmt_handback', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_next_action: 'awaiting execution', started_at: '2026-12-10T11:52:29Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const taskRows = await screen.findAllByTestId('desktop-bot-task-row');
        expect(within(taskRows[0]).getByText('等待回复').className).toContain('is-attention');
        // The placeholder the backend wrote when the duty was created names
        // no piece of work: it must not stand in as the step.
        expect(screen.queryByText('awaiting execution')).toBeNull();
    });

    it('shows the durable commitment projection for active and waiting tasks', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: 'run_a', bot_id: 'bot_1', source: 'desktop', status: 'running', task: '打开知乎发文章',
                commitment_id: 'cmt_run', commitment_status: 'in_progress', commitment_wait_reason: 'none', commitment_priority: 10,
                commitment_progress_summary: '已经打开知乎页面', commitment_next_action: '继续整理正文', started_at: '2026-10-22T07:05:00Z',
            },
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '发布知乎文章',
                step: '现在发布，还是先保存草稿？', commitment_id: 'cmt_wait', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_open_question: '现在发布，还是先保存草稿？', commitment_next_action: '等待用户选择发布时间', started_at: '2026-10-22T07:10:00Z',
            },
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练模型并汇报结果',
                commitment_id: 'cmt_external', commitment_status: 'waiting', commitment_wait_reason: 'external_job',
                commitment_next_action: '等待训练任务结束后核对指标', started_at: '2026-10-22T07:11:00Z',
            },
            {
                run_id: 'run_paused', bot_id: 'bot_1', source: 'desktop', status: 'running', task: '整理调研材料', paused: true,
                commitment_id: 'cmt_paused', commitment_status: 'waiting', commitment_wait_reason: 'user_pause', started_at: '2026-10-22T07:12:00Z',
            },
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '等待下载完成',
                commitment_id: 'cmt_paused_external', commitment_status: 'waiting', commitment_wait_reason: 'user_pause', started_at: '2026-10-22T07:13:00Z',
            },
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '明早生成早报',
                commitment_id: 'cmt_timer', commitment_status: 'waiting', commitment_wait_reason: 'timer',
                commitment_next_action: '等待定时唤醒后继续', commitment_next_wake_at: '2026-11-15T01:00:00Z', commitment_wake_reason: 'schedule_timer',
                started_at: '2026-11-14T13:32:00Z',
            },
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '在 Mac mini 上训练',
                commitment_id: 'cmt_machine', commitment_status: 'waiting', commitment_wait_reason: 'recheck',
                commitment_next_action: 'waiting for the machine to come back', started_at: '2026-11-14T13:40:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const taskRows = await screen.findAllByTestId('desktop-bot-task-row');
        expect(taskRows).toHaveLength(7);
        expect(within(taskRows[0]).getByText('进行中').className).toContain('is-live');
        expect(within(taskRows[0]).getByText(/优先级 10 · 开始 10-22 15:05/)).toBeTruthy();
        expect(within(taskRows[0]).getByText('继续整理正文')).toBeTruthy();
        expect(screen.getByText('发布知乎文章')).toBeTruthy();
        expect(within(taskRows[1]).getByText('等待回复').className).toContain('is-attention');
        expect(within(taskRows[1]).getByText(/开始 10-22 15:10/)).toBeTruthy();
        // Duplicate step echoing commitment_open_question is suppressed so the question renders once.
        expect(within(taskRows[1]).getAllByText('现在发布，还是先保存草稿？')).toHaveLength(1);
        expect(within(taskRows[3]).getByText('已暂停').className).toContain('is-muted');
        expect(within(taskRows[5]).getByText('等待定时唤醒').className).toContain('is-waiting');
        expect(within(taskRows[5]).getByText(/开始 11-14 21:32 · 下次唤醒 11-15 09:00/)).toBeTruthy();
        // A duty that waits for a machine says so: it is not waiting for
        // the person, and it is not a plain unknown wait.
        expect(within(taskRows[6]).getByText('等机器回来').className).toContain('is-waiting');
        // Its next action names the wait, not a piece of work: it must
        // not stand in as the step.
        expect(screen.queryByText('waiting for the machine to come back')).toBeNull();
        // It can be held like any other waiting duty: the person may know
        // the machine is off for a while and want to stop the checks.
        expect(screen.getByTestId('desktop-bot-task-pause-cmt_machine')).toBeTruthy();

        fireEvent.click(screen.getByTestId('desktop-bot-task-pause-cmt_run'));
        await waitFor(() => expect(pauseCommitment).toHaveBeenCalledWith('bot_1', 'cmt_run'));
        fireEvent.click(screen.getByTestId('desktop-bot-task-resume-cmt_paused'));
        await waitFor(() => expect(resumeCommitment).toHaveBeenCalledWith('bot_1', 'cmt_paused'));

        fireEvent.click(screen.getByTestId('desktop-bot-task-pause-cmt_external'));
        await waitFor(() => expect(pauseCommitment).toHaveBeenCalledWith('bot_1', 'cmt_external'));
        fireEvent.click(screen.getByTestId('desktop-bot-task-resume-cmt_paused_external'));
        await waitFor(() => expect(resumeCommitment).toHaveBeenCalledWith('bot_1', 'cmt_paused_external'));

        fireEvent.click(screen.getByTestId('desktop-bot-task-answer-cmt_wait'));
        const inlineInput = await screen.findByTestId('desktop-bot-task-input-cmt_wait') as HTMLTextAreaElement;
        fireEvent.change(inlineInput, { target: { value: '先保存草稿' } });
        fireEvent.click(screen.getByTestId('desktop-bot-task-submit-cmt_wait'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_wait', '先保存草稿'));
        // Action feedback notice survives the post-action task reload.
        await waitFor(() => expect(screen.getByTestId('desktop-bot-task-notice').textContent).toContain('回复已发出'));

        fireEvent.click(screen.getByTestId('desktop-bot-task-priority-cmt_wait'));
        const promptInput = await waitFor(() => {
            const input = document.querySelector('.custom-dialog__input');
            expect(input).toBeTruthy();
            return input as HTMLInputElement;
        });
        fireEvent.change(promptInput, { target: { value: '20' } });
        fireEvent.click(document.querySelector('.custom-dialog .btn-primary') as HTMLButtonElement);
        await waitFor(() => expect(reprioritizeCommitment).toHaveBeenCalledWith('bot_1', 'cmt_wait', 20));

        fireEvent.click(screen.getByTestId('desktop-bot-task-stop-cmt_wait'));
        await waitFor(() => expect(cancelCommitment).toHaveBeenCalledWith('bot_1', 'cmt_wait'));
    });




    // A parked sentence is still the person's order. While another job is
    // running, choosing their own words starts that order beside it.


    // A task that waits on the person used to say only 「等待回复」: the
    // question and the choices lived in the chat, so a person who missed them
    // had nowhere to answer and the task hung. The task list carries the
    // question now, with the same buttons the chat offered.
    it('lists the pending confirmation under the task that waits for it', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_ask', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: 'Mac mini 现在够不到。你方便怎么给？',
                    options: ['A: 告诉我 mini 的 IP', 'B: 我去把 mini 唤醒'],
                },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        expect(within(row).getByText('Mac mini 现在够不到。你方便怎么给？')).toBeTruthy();
        const option = within(row).getByTestId('desktop-bot-task-option-cmt_ask-1');
        expect(option.textContent).toContain('B: 我去把 mini 唤醒');

        fireEvent.click(option);
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_ask', 'B: 我去把 mini 唤醒'));
    });

    // A defaultable question names the choice the host takes when nobody
    // replies, and says when that happens. The person can still take over
    // with any other choice.
    it('marks the default choice and its countdown on a defaultable task', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        const applyAt = new Date(Date.now() + 8 * 60 * 1000).toISOString();
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '整理周报',
                commitment_id: 'cmt_default', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: '这次用哪个路径？',
                    options: ['继续用 InferX', '先观察'],
                    requirement: 'defaultable',
                    default_answer: '继续用 InferX',
                    asked_at: new Date().toISOString(),
                    default_apply_at: applyAt,
                },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        expect(within(row).getByTestId('desktop-bot-task-default-badge-cmt_default-0').textContent).toBe('默认');
        expect(within(row).queryByTestId('desktop-bot-task-default-badge-cmt_default-1')).toBeNull();
        const note = within(row).getByTestId('desktop-bot-task-default-cmt_default').textContent || '';
        expect(note).toContain('未回复将在');
        expect(note).toContain('继续用 InferX');

        fireEvent.click(within(row).getByTestId('desktop-bot-task-option-cmt_default-0'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_default', '继续用 InferX'));
    });

    // A duty that checks itself can be pushed forward now: the person may
    // know the desktop is free before the next check tick.
    it('offers immediate continue on a self-checking wait', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '在 Mac mini 上训练',
                commitment_id: 'cmt_recheck', commitment_status: 'waiting', commitment_wait_reason: 'recheck',
                started_at: '2026-11-14T13:40:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        const resume = within(row).getByTestId('desktop-bot-task-resume-cmt_recheck');
        expect(resume.getAttribute('aria-label')).toBe('立即继续');
        fireEvent.click(resume);
        await waitFor(() => expect(resumeCommitment).toHaveBeenCalledWith('bot_1', 'cmt_recheck'));
    });

    it('marks only a required wait with the reply-needed badge', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        const applyAt = new Date(Date.now() + 8 * 60 * 1000).toISOString();
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_required', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: 'Mac mini 现在够不到。你方便怎么给？',
                    options: ['告诉我 mini 的 IP', '我去把 mini 唤醒'],
                },
                started_at: '2026-10-22T07:10:00Z',
            },
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '整理周报',
                commitment_id: 'cmt_default_required', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: '这次用哪个路径？',
                    options: ['继续用 InferX', '先观察'],
                    requirement: 'defaultable',
                    default_answer: '继续用 InferX',
                    asked_at: new Date().toISOString(),
                    default_apply_at: applyAt,
                },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const taskRows = await screen.findAllByTestId('desktop-bot-task-row');
        const requiredRow = taskRows.find(row => row.textContent?.includes('训练意图分类头'));
        const defaultRow = taskRows.find(row => row.textContent?.includes('整理周报'));
        if (!requiredRow || !defaultRow) throw new Error('task rows not rendered');
        expect(within(requiredRow).getByTestId('desktop-bot-task-required-cmt_required').textContent).toBe('需要你回复');
        expect(within(defaultRow).queryByTestId('desktop-bot-task-required-cmt_default_required')).toBeNull();
        expect(within(defaultRow).getByTestId('desktop-bot-task-default-badge-cmt_default_required-0').textContent).toBe('默认');
    });

    it('offers one-click confirm-complete on an unverified waiting task instead of only reply needed', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 3', description: '独立桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '去京东帮我下单买瓶最便宜的饮料',
                commitment_id: 'cmt_unverified', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_unverified_reason: 'payment result was not mechanically verified',
                commitment_pending_ask: {
                    question: '这件还不能确认已经完成，请以实际结果为准。买好了，订单在出库中。',
                    requirement: 'required',
                },
                started_at: '2026-12-24T10:57:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 3'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        expect(within(row).getByText('待确认结果')).toBeTruthy();
        expect(within(row).getByTestId('desktop-bot-task-unverified-cmt_unverified').textContent).toBe('可确认完成');
        expect(within(row).queryByTestId('desktop-bot-task-required-cmt_unverified')).toBeNull();

        listTaskRuns.mockResolvedValue([]);
        fireEvent.click(within(row).getByTestId('desktop-bot-task-complete-cmt_unverified'));
        await waitFor(() => expect(completeCommitment).toHaveBeenCalledWith('bot_1', 'cmt_unverified'));
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-task-row')).toBeNull());
    });

    it('names the desktop idle wait on a recheck task that waits for the desktop', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '整理共享桌面上的文件',
                commitment_id: 'cmt_desktop_idle', commitment_status: 'waiting', commitment_wait_reason: 'recheck',
                commitment_open_question: '你正在用这个桌面，等你交还了我再接着做。',
                started_at: '2026-11-14T13:40:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        expect(within(row).getByText('等待桌面空闲，自动继续').className).toContain('is-waiting');
        expect(within(row).getByTestId('desktop-bot-task-resume-cmt_desktop_idle').getAttribute('aria-label')).toBe('立即继续');
    });

    it('names a machine recheck as waiting for the machine even when the task title mentions the computer', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '整理远程电脑上的日志',
                commitment_id: 'cmt_machine_wait', commitment_status: 'waiting', commitment_wait_reason: 'recheck',
                commitment_open_question: '这一步在等那台机器（你那边的机器现在够不到）。我会自己复查，机器回来就接着做。',
                started_at: '2026-11-14T13:40:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        expect(within(row).getByText('等机器回来').className).toContain('is-waiting');
        expect(within(row).queryByText('等待桌面空闲，自动继续')).toBeNull();
    });

    // The chat card and the task row are two doors to the same question.
    // Answering in the task list takes the card's buttons away too, or the
    // person sees a question that was already answered and can send a second
    // answer.
    it('takes the chat card away once the task list answered the question', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-ask-mini',
                    role: 'assistant',
                    content: 'Mac mini 现在够不到。你方便怎么给？',
                    pending: false,
                    runId: 'run-mini',
                    askUser: {
                        question: 'Mac mini 现在够不到。你方便怎么给？',
                        options: ['A: 告诉我 mini 的 IP', 'B: 我去把 mini 唤醒'],
                        inputType: 'choice',
                    },
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_ask', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: 'Mac mini 现在够不到。你方便怎么给？',
                    options: ['A: 告诉我 mini 的 IP', 'B: 我去把 mini 唤醒'],
                },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        const chat = await screen.findByTestId('desktop-bot-chat');
        expect(within(chat).getByRole('button', { name: 'A: 告诉我 mini 的 IP' })).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        fireEvent.click(await screen.findByTestId('desktop-bot-task-option-cmt_ask-0'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_ask', 'A: 告诉我 mini 的 IP'));
        await waitFor(() => expect(within(chat).queryByRole('button', { name: 'A: 告诉我 mini 的 IP' })).toBeNull());
    });

    // A duty that waits on a job is not waiting on the person: it offers no
    // buttons, so nobody answers a question nobody was asked.
    it('offers no confirmation for a task that waits on something else', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '等待下载完成',
                commitment_id: 'cmt_external', commitment_status: 'waiting', commitment_wait_reason: 'external_job',
                started_at: '2026-10-22T07:11:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        await screen.findByTestId('desktop-bot-task-row');
        expect(screen.queryByTestId('desktop-bot-task-confirm-cmt_external')).toBeNull();
    });

    // A duty parked on the person is answerable from the task list even when
    // the bot asked in plain words and offered no choices: the one text button
    // takes the answer in the person's own words. A waiting task with no way
    // to answer it at all is the dead end this change removes.
    it('keeps a waiting task answerable when the bot offered no choices', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_prose', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        expect(within(row).getByTestId('desktop-bot-task-answer-cmt_prose')).toBeTruthy();
        // No choices, so no choice list: there is nothing to choose from.
        expect(screen.queryByTestId('desktop-bot-task-confirm-cmt_prose')).toBeNull();
    });

    // A waiting task with no recorded question still tells the person what
    // kind of reply is wanted. The reply dialog repeats the hint with a
    // placeholder instead of only the task title and an empty box.
    it('shows a reply hint when a waiting task has no recorded question', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_prose', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const row = await screen.findByTestId('desktop-bot-task-row');
        expect(within(row).getByTestId('desktop-bot-task-answer-hint').textContent).toContain('这个任务正在等你回复');
        fireEvent.click(within(row).getByTestId('desktop-bot-task-answer-cmt_prose'));
        const input = await screen.findByTestId('desktop-bot-task-input-cmt_prose') as HTMLTextAreaElement;
        expect(input.placeholder).toContain('输入回复内容');
        fireEvent.change(input, { target: { value: '继续整理' } });
        fireEvent.click(screen.getByTestId('desktop-bot-task-submit-cmt_prose'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_prose', '继续整理'));
    });

    // A question that takes more than one answer is answered by the set the
    // person picked, not by the first button they press.
    it('collects several choices before answering a multi-choice question', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_multi', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: '这次要跑哪几个？',
                    input_type: 'multi_choice',
                    options: ['继续用 InferX', '换成本地路径', '先观察'],
                },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        fireEvent.click(await screen.findByTestId('desktop-bot-task-option-cmt_multi-0'));
        fireEvent.click(screen.getByTestId('desktop-bot-task-option-cmt_multi-2'));
        fireEvent.click(screen.getByTestId('desktop-bot-task-send-cmt_multi'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_multi', '继续用 InferX；先观察'));
    });

    // The ticks of an answered question must not stay on the duty: the same
    // option texts would be pre-selected the next time it asks, and the
    // answer would go out as the old one without the person touching it.
    it('clears the picked choices once the multi-choice answer is sent', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_multi', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: '这次要跑哪几个？',
                    input_type: 'multi_choice',
                    options: ['继续用 InferX', '换成本地路径', '先观察'],
                },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        fireEvent.click(await screen.findByTestId('desktop-bot-task-option-cmt_multi-0'));
        expect((screen.getByTestId('desktop-bot-task-option-cmt_multi-0') as HTMLButtonElement).className).toContain('is-selected');
        fireEvent.click(screen.getByTestId('desktop-bot-task-send-cmt_multi'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_multi', '继续用 InferX'));
        await waitFor(() => expect((screen.getByTestId('desktop-bot-task-option-cmt_multi-0') as HTMLButtonElement).className).not.toContain('is-selected'));
    });

    // A question without choices still needs a door in the task row itself:
    // the question is written out there, so the answer belongs next to it.
    it('offers the free-text answer next to a question that has no choices', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '训练意图分类头',
                commitment_id: 'cmt_plain', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: { question: '现在发布，还是先存草稿？' },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const confirm = await screen.findByTestId('desktop-bot-task-confirm-cmt_plain');
        expect(within(confirm).getByText('现在发布，还是先存草稿？')).toBeTruthy();
        expect(within(confirm).getByTestId('desktop-bot-task-input-cmt_plain')).toBeTruthy();
        expect(within(confirm).getByTestId('desktop-bot-task-other-cmt_plain')).toBeTruthy();
        // No choices to pick, so there is no choice list.
        expect(screen.queryByTestId('desktop-bot-task-option-cmt_plain-0')).toBeNull();
        // Typing directly into the inline composer submits without opening a modal.
        fireEvent.change(within(confirm).getByTestId('desktop-bot-task-input-cmt_plain'), { target: { value: '先存草稿' } });
        fireEvent.click(within(confirm).getByTestId('desktop-bot-task-other-cmt_plain'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_plain', '先存草稿'));
    });

    it('protects secret task asks from plaintext submission in the task list', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '登录站点',
                commitment_id: 'cmt_secret', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: { question: '请提供登录密码', input_type: 'secret' },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        expect(await screen.findByTestId('desktop-bot-task-secret-cmt_secret')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-task-input-cmt_secret')).toBeNull();
    });

    it('preserves inline draft text when submitting a task answer fails', async () => {
        answerCommitment.mockRejectedValueOnce(new Error('network down'));
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '确认参数',
                commitment_id: 'cmt_retry', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: { question: '需要用哪个目录？' },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const input = await screen.findByTestId('desktop-bot-task-input-cmt_retry') as HTMLTextAreaElement;
        fireEvent.change(input, { target: { value: '/data/exp-2' } });
        fireEvent.click(screen.getByTestId('desktop-bot-task-other-cmt_retry'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_retry', '/data/exp-2'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-task-notice').textContent).toContain('network down'));
        expect((screen.getByTestId('desktop-bot-task-input-cmt_retry') as HTMLTextAreaElement).value).toBe('/data/exp-2');
    });

    it('resolves a takeover chat card when a handoff task is answered and shows sending status', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-takeover-1',
                    role: 'assistant',
                    content: '网站需要登录验证，请先在桌面完成登录。',
                    pending: false,
                    runId: 'run-login',
                    askUser: {
                        question: '请在桌面完成登录后告诉我',
                        options: [],
                        inputType: 'text',
                        takeover: true,
                    },
                }],
            },
        }));
        let resolveAnswer!: () => void;
        answerCommitment.mockImplementationOnce(() => new Promise<undefined>(resolve => { resolveAnswer = () => resolve(undefined); }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '登录并导出报表',
                commitment_id: 'cmt_handoff', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: {
                    question: '请在桌面完成登录',
                    input_type: 'choice',
                    options: ['我已完成这一步，请继续', '这一步我过不去，请帮我换个方式'],
                    handoff_answers: true,
                },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        fireEvent.click(await screen.findByTestId('desktop-bot-task-option-cmt_handoff-0'));
        expect(await screen.findByTestId('desktop-bot-task-sending-cmt_handoff')).toBeTruthy();
        resolveAnswer();
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_handoff', '我已完成这一步，请继续'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1')[0].askResolved).toBe(true));
    });

    it('shows a clear closed-task message when COMMITMENT_CLOSED is returned', async () => {
        answerCommitment.mockRejectedValueOnce(new Error('COMMITMENT_CLOSED: commitment is already finished or closed'));
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '确认参数',
                commitment_id: 'cmt_done', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                commitment_pending_ask: { question: '需要继续吗？', options: ['继续'] },
                started_at: '2026-10-22T07:10:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        fireEvent.click(await screen.findByTestId('desktop-bot-task-option-cmt_done-0'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-task-notice').textContent).toBe('这项任务已结束，无需再回复。'));
    });

    it('shows waiting-reply badge on the tasks tab and ignores a stale in-flight poll after answering', async () => {
        const waitingRow = {
            run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '确认部署',
            commitment_id: 'cmt_race', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
            waiting_for_user: true,
            commitment_pending_ask: { question: '是否现在发布？', options: ['立即发布', '暂缓'] },
            started_at: '2026-10-22T07:10:00Z',
        };
        const runningRow = {
            run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'in_progress', task: '确认部署',
            commitment_id: 'cmt_race', commitment_status: 'in_progress', commitment_wait_reason: 'none',
            waiting_for_user: false,
            started_at: '2026-10-22T07:10:00Z',
        };
        let resolveStalePoll: ((rows: Array<Record<string, unknown>>) => void) | null = null;
        let answered = false;
        let holdNextPoll = false;
        answerCommitment.mockImplementationOnce(async () => { answered = true; return undefined; });
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockImplementation(() => {
            if (answered) return Promise.resolve([runningRow]);
            if (holdNextPoll && !resolveStalePoll) {
                return new Promise<Array<Record<string, unknown>>>(resolve => { resolveStalePoll = resolve; });
            }
            return Promise.resolve([waitingRow]);
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));

        // Before switching to the tasks tab, the badge already shows 1 waiting task.
        expect((await screen.findByTestId('desktop-bot-tab-tasks-badge')).textContent).toBe('1');
        // Hold the poll that starts when opening the tasks tab so it stays in flight while answering.
        holdNextPoll = true;
        fireEvent.click(screen.getByTestId('desktop-bot-tab-tasks'));

        // Answer while the stale poll (started before answering) is still in flight.
        fireEvent.click(await screen.findByTestId('desktop-bot-task-option-cmt_race-0'));
        await waitFor(() => expect(answerCommitment).toHaveBeenCalledWith('bot_1', 'cmt_race', '立即发布'));

        // Now resolve the stale poll with the old waiting row: it MUST NOT bring the buttons back!
        expect(resolveStalePoll).not.toBeNull();
        const finishStalePoll = resolveStalePoll as ((rows: Array<Record<string, unknown>>) => void) | null;
        finishStalePoll?.([waitingRow]);
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-task-confirm-cmt_race')).toBeNull());
        expect(screen.queryByTestId('desktop-bot-tab-tasks-badge')).toBeNull();
    });

    it('hides backend placeholder next_action labels and resolves chat cards when a waiting task is cancelled', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_1: [{
                    id: 'm-ask-cancel',
                    role: 'assistant',
                    content: '确认继续执行吗？',
                    pending: false,
                    runId: 'run-c1',
                    askUser: {
                        question: '确认继续执行吗？',
                        options: ['继续', '取消'],
                        inputType: 'choice',
                    },
                }],
            },
        }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 2', description: '共用桌面', instance_id: 'inst_1' }]);
        listTaskRuns.mockResolvedValue([
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'waiting', task: '确认任务',
                commitment_id: 'cmt_cancel_ask', commitment_status: 'waiting', commitment_wait_reason: 'user_input',
                waiting_for_user: true,
                commitment_pending_ask: { question: '确认继续执行吗？', options: ['继续', '取消'] },
                started_at: '2026-10-22T07:10:00Z',
            },
            {
                run_id: '', bot_id: 'bot_1', source: 'commitment', status: 'in_progress', task: '恢复执行中',
                commitment_id: 'cmt_running_placeholder', commitment_status: 'in_progress', commitment_wait_reason: 'none',
                commitment_next_action: 'running', next_step: 'running',
                started_at: '2026-10-22T07:11:00Z',
            },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 2'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-tasks'));

        const rows = await screen.findAllByTestId('desktop-bot-task-row');
        expect(rows.length).toBe(2);
        // Raw English placeholder "running" must never render as a step line.
        expect(within(rows[1]).queryByText('running')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-task-stop-cmt_cancel_ask'));
        await waitFor(() => expect(cancelCommitment).toHaveBeenCalledWith('bot_1', 'cmt_cancel_ask'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1')[0].askResolved).toBe(true));
    });

    it('keeps an early result on the job that is still waiting for its id', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        let counter = 0;
        sendTask.mockImplementation(async (botId: string) => {
            counter += 1;
            const requestId = sentTurnRequestIds[counter - 1] || `desktop-bot-cross${counter}`;
            if (counter === 2) {
                responseListeners.byEvent['ai-assistant-response']?.({
                    request_id: requestId,
                    session_key: `alice:${botId}`,
                    text: '第二件做完了',
                    send_to_user: '第二件做完了',
                });
            }
            return { request_id: requestId, deferred: true, session_key: `alice:${botId}` };
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_1').some(item => item.requestId === sentTurnRequestIds[0])).toBe(true));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '顺便截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('第二件做完了')).toBeTruthy();
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));
        const stored = messagesForBot('alice', 'bot_1');
        expect(stored.some(item => item.pending && item.requestId === sentTurnRequestIds[0])).toBe(true);
        expect(stored.some(item => item.content === '第二件做完了' && item.requestId === sentTurnRequestIds[1] && !item.pending)).toBe(true);
    });




    it('does not send the stock confirm sentence, and lets the server choose the phase for a typed resume', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-discuss',
            text: '好，我按讨论来。',
            send_to_user: '好，我按讨论来。',
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: CONFIRM_TASK } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect((screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement).value).toBe(''));
        expect(sendTask).not.toHaveBeenCalled();
        expect(understandTask).not.toHaveBeenCalled();
        expect(screen.queryByText(CONFIRM_TASK)).toBeNull();
        expect(await screen.findByText('点安排下面那个按钮就行，打这句不会开始。')).toBeTruthy();
        const sentences = [
            '登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。',
            'SITE_PASSWORD 已在本地填入当前密码框。请沿用这个结果继续，不要向我索要它的内容。',
        ];
        let calls = 0;
        for (const sentence of sentences) {
            calls += 1;
            fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: sentence } });
            fireEvent.click(screen.getByTestId('desktop-bot-send'));
            await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(calls));
            expect(sendTask).toHaveBeenLastCalledWith('bot_1', sentence, '');
            await waitFor(() => expect(screen.getAllByText('好，我按讨论来。')).toHaveLength(calls));
        }
        expect(screen.queryByText(CONFIRM_TASK)).toBeNull();
    });

    it('keeps a queued resume on the execute phase', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        let release: (value: unknown) => void = () => {};
        sendTask.mockImplementation(() => new Promise(resolve => { release = resolve; }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '先看环境' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        expect(await screen.findByText('先看环境')).toBeTruthy();
        release({ request_id: 'desktop-bot-hold', deferred: true, session_key: 'alice:bot_1' });
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-hold',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
        });
        await takeOverComputerForHandoff();
        fireEvent.click(await screen.findByTestId('desktop-bot-return-control'));
        expect(sendTask).toHaveBeenCalledTimes(1);
        responseListeners.byEvent['ai-assistant-response']?.({
            request_id: 'desktop-bot-hold',
            session_key: 'alice:bot_1',
            text: '安排好了。',
            send_to_user: '安排好了。',
        });
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));
        expect(sendTask).toHaveBeenLastCalledWith('bot_1', '登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。', 'execute');
    });


    it('uses message-this-bot copy in English and traditional Chinese', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Duty', description: 'Shared desk', instance_id: 'inst_1' }]);
        const english = renderBots(<DesktopBotWorkspace lang="en" userId="alice" />);
        fireEvent.click(await screen.findByText('Duty'));
        expect((await screen.findByTestId('desktop-bot-command') as HTMLTextAreaElement).placeholder).toBe('What should Duty handle?');
        expect(screen.getByTestId('desktop-bot-status').textContent).toContain('Idle');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        expect(screen.getByRole('tab', { name: 'Details' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: 'Computer' })).toBeTruthy();
        expect(screen.getByText("Duty's screen")).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const details = screen.getByTestId('desktop-bot-details');
        expect(details.textContent).toContain('Status');
        expect(details.textContent).toContain('Idle');
        expect(details.textContent).toContain('Description');
        expect(details.textContent).toContain('Shared desk');
        expect(details.textContent).toContain('Created');
        expect(details.textContent).toContain('An MBot is a digital assistant stationed on the remote computer around the clock.');
        english.unmount();

        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hant" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        expect((await screen.findByTestId('desktop-bot-command') as HTMLTextAreaElement).placeholder).toBe('有什麼想交給 值班？');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        expect(screen.getByRole('tab', { name: '詳情' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: '電腦' })).toBeTruthy();
        expect(screen.getByText('值班 的螢幕')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-status').textContent).toContain('有空');
    });

    it('shows a retry on the computer card when the desktop picture fails', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        watchBot.mockRejectedValue(new Error('desktop picture unavailable'));
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            expect(screen.getByTestId('desktop-bot-stage-loading')).toBeTruthy();
            expect(screen.getByText('值班 的屏幕')).toBeTruthy();
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            const wake = screen.getByTestId('desktop-bot-wake');
            expect(wake).toBeTruthy();
            expect(screen.getByTestId('desktop-bot-panel').contains(wake)).toBe(true);
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
            expect(screen.queryByTestId('desktop-bot-stage')).toBeNull();
            const sends = sendTask.mock.calls.length;
            const epoch = watchBot.mock.calls[0][1];
            const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
            wakeBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false });
            fireEvent.click(wake);
            await act(async () => { await Promise.resolve(); });
            expect(sendTask.mock.calls.length).toBe(sends);
            expect(wakeBot).toHaveBeenLastCalledWith('bot_1', epoch);
            expect(releaseWatch).not.toHaveBeenCalled();
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-wake')).toBeNull();
            expect(sendTask.mock.calls.length).toBe(sends);
            fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
            await act(async () => { await Promise.resolve(); });
            expect(releaseWatch).toHaveBeenCalledWith('bot_1', watchBot.mock.calls[0][1]);
        } finally {
            vi.useRealTimers();
        }
    });

    it('frames the H.264 player by default and switches back to noVNC', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const cached = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        getScreen.mockResolvedValue({ novnc_url: cached, user_control: false, desktop_mode: 'shared' });
        watchBot.mockResolvedValue({ novnc_url: cached, user_control: false, desktop_mode: 'shared' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const frame = await screen.findByTestId('desktop-bot-handoff');
        const src = frame.getAttribute('src') || '';
        expect(src).toContain('/abc/h264.html?view_only=1&vnc=');
        expect(new URL(src).searchParams.get('vnc')).toBe('vnc.html?autoconnect=1&view_only=1');
        // The in-document player needs no iframe `allow` grant; data-viewer
        // marks which renderer owns the surface.
        expect(frame.getAttribute('data-viewer')).toBe('h264');
        fireEvent.click(screen.getByTestId('desktop-bot-viewer-switch'));
        await waitFor(() => {
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src')).toBe(cached + '&view_only=1');
        });
        expect(localStorage.getItem('maclaw.desktop.viewer')).toBe('vnc');
    });


    it('keeps a computer picture page (view.html) in the iframe instead of the H.264 player', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '本机屏幕', instance_id: 'inst_1' }]);
        const picture = 'http://hub.example/api/v1/desktop-handoff/abc/view.html';
        getScreen.mockResolvedValue({ novnc_url: picture, user_control: false, desktop_mode: 'shared' });
        watchBot.mockResolvedValue({ novnc_url: picture, user_control: false, desktop_mode: 'shared', desktop_state: 'running' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const frame = await screen.findByTestId('desktop-bot-handoff');
        expect(frame.tagName).toBe('IFRAME');
        expect(frame.getAttribute('data-viewer')).toBe('vnc');
        expect(frame.getAttribute('src')).toBe(picture + '?view_only=1');
        // A picture page has no H.264 stream, so the viewer switch is not offered.
        expect(screen.queryByTestId('desktop-bot-viewer-switch')).toBeNull();
    });

    it('re-arms the H.264 player when the fallen-back URL is replaced', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const dead = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        const minted = 'http://hub.example/api/v1/desktop-handoff/def/vnc.html?autoconnect=1';
        let watchURL = dead;
        getScreen.mockResolvedValue({ novnc_url: dead, user_control: false, desktop_mode: 'shared' });
        watchBot.mockImplementation(async () => ({ novnc_url: watchURL, user_control: false, desktop_mode: 'shared' }));
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const opened = screen.getByTestId('desktop-bot-handoff');
            expect(opened.getAttribute('data-viewer')).toBe('h264');
            // A dead token 404s the socket: eight pre-frame closes fall back
            // to noVNC, latching the session on the failed URL.
            for (let fails = 0; fails < 8; fails++) {
                const sock = desktopWSInstances[desktopWSInstances.length - 1] as FakeDesktopWebSocket;
                await act(async () => { sock.close(); await vi.advanceTimersByTimeAsync(Math.min(5000, 500 * (fails + 1))); });
            }
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-viewer')).toBe('vnc');
            // The handover is explained: the stage says why it left H.264.
            expect(screen.getByTestId('desktop-bot-compat-mode')).toBeTruthy();
            // A poll that still returns the dead URL must not re-arm.
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-viewer')).toBe('vnc');
            // The hub reminted the token: the fresh gated URL earns h264 a
            // new attempt instead of leaving the session on VNC.
            watchURL = minted;
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-viewer')).toBe('h264');
            // H.264 is back: the compatibility note goes with it.
            expect(screen.queryByTestId('desktop-bot-compat-mode')).toBeNull();
            const sock = desktopWSInstances[desktopWSInstances.length - 1];
            expect(sock.url).toContain('/api/v1/desktop-handoff/def/h264');
        } finally {
            vi.useRealTimers();
        }
    });

    it('retries H.264 on a slow cadence while the VNC fallback holds', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const dead = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        getScreen.mockResolvedValue({ novnc_url: dead, user_control: false, desktop_mode: 'shared' });
        watchBot.mockImplementation(async () => ({ novnc_url: dead, user_control: false, desktop_mode: 'shared' }));
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-viewer')).toBe('h264');
            // The socket keeps dying: the fallback latches on this URL.
            for (let fails = 0; fails < 8; fails++) {
                const sock = desktopWSInstances[desktopWSInstances.length - 1] as FakeDesktopWebSocket;
                await act(async () => { sock.close(); await vi.advanceTimersByTimeAsync(Math.min(5000, 500 * (fails + 1))); });
            }
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-viewer')).toBe('vnc');
            // No remint — the URL never changes — but the low-frequency
            // retry still gives H.264 another attempt on the same URL.
            await act(async () => { await vi.advanceTimersByTimeAsync(5 * 60 * 1000); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-viewer')).toBe('h264');
            const sock = desktopWSInstances[desktopWSInstances.length - 1];
            expect(sock.url).toContain('/api/v1/desktop-handoff/abc/h264');
        } finally {
            vi.useRealTimers();
        }
    });

    it('swaps straight to the asleep view when the stream reports a stopped display', async () => {
        localStorage.removeItem('maclaw.desktop.viewer');
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const cached = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        getScreen.mockResolvedValue({ novnc_url: cached, user_control: false, desktop_mode: 'shared' });
        // The first hold tick reports running so the stage mounts; after the
        // stream's stopped message, the next tick agrees with the gate.
        let watchCalls = 0;
        watchBot.mockImplementation(async () => ({
            novnc_url: cached,
            user_control: false,
            desktop_mode: 'shared',
            desktop_state: ++watchCalls <= 1 ? 'running' : 'display_stopped',
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await screen.findByTestId('desktop-bot-handoff');
        const sock = desktopWSInstances[desktopWSInstances.length - 1];
        expect(sock).toBeTruthy();
        // The gate knows the display is down; the stage must not sit on the
        // player's "not running" text while the watch catches up.
        await act(async () => {
            (sock as { onmessage?: (ev: { data: unknown }) => void }).onmessage?.({
                data: JSON.stringify({ type: 'hello', display_state: 'stopped' }),
            });
        });
        await waitFor(() => {
            expect(screen.getByTestId('desktop-bot-sleep')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        });
    });

    it('shows the sleep card for the screen on stage, not for the chat bot', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '自己的桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        const mine = 'http://hub.example/api/v1/desktop-handoff/mine/vnc.html?autoconnect=1';
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-1/vnc.html?autoconnect=1';
        // The owner's shared display is the one that stopped; the chat bot's
        // own isolated screen is fine.
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_1' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_1' ? 'isolated' : 'shared',
            desktop_state: botId === 'bot_2' ? 'display_stopped' : 'running',
        }));
        getScreen.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_1' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_1' ? 'isolated' : 'shared',
        }));
        wakeBot.mockClear();
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await Promise.resolve(); });
            // "我的电脑" puts the owner's shared display on stage, and that
            // screen is the one that stopped.
            fireEvent.click(screen.getByTestId('desktop-screen-mine'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-sleep')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
            // The wake belongs to the bot that owns the screen on stage.
            fireEvent.click(screen.getByTestId('desktop-bot-wake'));
            await act(async () => { await Promise.resolve(); });
            expect(wakeBot).toHaveBeenCalledWith('bot_2', expect.any(Number));
        } finally {
            vi.useRealTimers();
        }
    });

    it('shows a retry when the watch fails even if the screen list still has a picture', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const cached = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        getScreen.mockResolvedValue({ novnc_url: cached, user_control: false, desktop_mode: 'shared' });
        watchBot.mockRejectedValue(new Error('watch failed'));
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await Promise.resolve(); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src')).toContain(cached);
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-wake')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps my desktop up when an isolated bot watch fails', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '自己的桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        const mine = 'http://hub.example/api/v1/desktop-handoff/mine/vnc.html?autoconnect=1';
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-1/vnc.html?autoconnect=1';
        let bot1Up = true;
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_1' ? (bot1Up ? isolated : '') : mine,
            user_control: false,
            desktop_mode: botId === 'bot_1' ? 'isolated' : 'shared',
        }));
        getScreen.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_1' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_1' ? 'isolated' : 'shared',
        }));
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await Promise.resolve(); });
            await act(async () => { await Promise.resolve(); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src')).toContain('bot-1');
            fireEvent.click(screen.getByTestId('desktop-screen-mine'));
            await act(async () => { await Promise.resolve(); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src')).toContain('mine');
            bot1Up = false;
            await act(async () => { await vi.advanceTimersByTimeAsync(8000); });
            expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src')).toContain('mine');
            expect(screen.queryByTestId('desktop-bot-retry')).toBeNull();
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps the shared desktop when another open bot takes the stage', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '共用桌面', instance_id: 'inst_2' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        await screen.findByTestId('desktop-bot-bot_1');
        openRow('bot_1');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await waitFor(() => expect(watchBot).toHaveBeenCalledWith('bot_1', expect.any(Number)));
        const firstEpoch = watchBot.mock.calls[0][1];
        openRow('bot_2');
        await waitFor(() => expect(releaseWatch).toHaveBeenCalledWith('bot_1', firstEpoch));
        expect(releaseWatch).toHaveBeenCalledTimes(1);
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff')).toBeTruthy());
        const src = screen.getByTestId('desktop-bot-handoff').getAttribute('src');
        openRow('bot_1');
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src')).toBe(src);
        expect(screen.queryByTestId('desktop-bot-stage-loading')).toBeNull();
        await act(async () => { await Promise.resolve(); });
        expect(releaseWatch).toHaveBeenCalledTimes(1);
        await waitFor(() => expect(watchBot).toHaveBeenLastCalledWith('bot_1', expect.any(Number)));
        const returnedEpoch = watchBot.mock.calls.at(-1)?.[1];
        expect(returnedEpoch).not.toBe(firstEpoch);
        fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
        await act(async () => { await Promise.resolve(); });
        expect(releaseWatch).toHaveBeenCalledTimes(2);
        expect(releaseWatch).toHaveBeenLastCalledWith('bot_1', returnedEpoch);
        watchBot.mockImplementation(() => new Promise(() => undefined));
        openRow('bot_2');
        expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        expect(screen.getByTestId('desktop-bot-stage-loading')).toBeTruthy();
    });

    it('does not open the stage again when a retry finishes after it was hidden', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockRejectedValue(new Error('desktop picture unavailable'));
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-wake')).toBeTruthy();
            let resolveWake: (value: { novnc_url: string; user_control: boolean }) => void = () => {};
            wakeBot.mockImplementation(() => new Promise(resolve => { resolveWake = resolve; }));
            fireEvent.click(screen.getByTestId('desktop-bot-wake'));
            fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
            await act(async () => { await Promise.resolve(); });
            resolveWake({ novnc_url: liveDesktop, user_control: false });
            await act(async () => { await Promise.resolve(); });
            expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
            expect(screen.queryByTestId('desktop-bot-handoff')).toBeNull();
        } finally {
            vi.useRealTimers();
        }
    });

    it('shows the computer when a watch poll first reports a handoff during details', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false });
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await Promise.resolve(); await Promise.resolve(); });
            fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
            expect(screen.getByTestId('desktop-bot-details')).toBeTruthy();
            watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: true });
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-computer')).toBeTruthy();
            const src = screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '';
            expect(src).toContain('view_only=0');
            expect(src).not.toContain('view_only=1');
            fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-details')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-computer')).toBeNull();
        } finally {
            vi.useRealTimers();
        }
    });

    it('leaves fullscreen without finishing a login, and keeps the unanswered ask when the keyboard comes back', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-login',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-login',
            session_key: 'alice:bot_1',
            novnc_url: liveDesktop,
            user_control: true,
        });
        await screen.findByTestId('desktop-bot-handoff');
        await waitFor(() => {
            const loginSrc = screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '';
            expect(loginSrc).toContain('view_only=0');
            expect(loginSrc).not.toContain('view_only=1');
        });
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        expect(screen.getByTestId('desktop-bot-stage').textContent).toContain('请在这个桌面的浏览器里完成登录或验证');
        // The person has not taken over, so the screen bar must not offer a
        // button that would send 登录完成.
        expect(screen.queryByTestId('desktop-bot-exit-takeover')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-takeover'));
        expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-stage').className).toContain('is-fullscreen');
        const sentBeforeRelease = sendTask.mock.calls.length;
        fireEvent.click(screen.getByTestId('desktop-bot-exit-takeover'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-stage').className).not.toContain('is-fullscreen'));
        expect(screen.getByTestId('desktop-bot-panel')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=0');
        expect(sendTask.mock.calls.length).toBe(sentBeforeRelease);

        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-login',
            session_key: 'alice:bot_1',
            novnc_url: liveDesktop,
            user_control: false,
        });
        await waitFor(() => {
            expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        });
        expect(screen.getByTestId('desktop-bot-panel')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1');
        // The login ask is still unanswered: keyboard back does not wipe the
        // pending card — its prompt and the hand-back offer stay pinned.
        expect(screen.getByTestId('desktop-bot-stage').textContent).toContain('请在这个桌面的浏览器里完成登录或验证');
        expect(screen.getByTestId('desktop-bot-stage').textContent).toContain('交还给 MBot');
    });

    it('keeps a latched login when the watch poll reports the keyboard back', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' }]);
        const liveDesktop = 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: true });
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: 'desktop-bot-watch-login',
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
            fireEvent.click(screen.getByTestId('desktop-bot-send'));
            await act(async () => { await Promise.resolve(); });
            await act(async () => {
                responseListeners.byEvent['desktop-bot-view']?.({
                    request_id: 'desktop-bot-watch-login',
                    session_key: 'alice:bot_1',
                    novnc_url: liveDesktop,
                    user_control: true,
                });
            });
            await takeOverComputerForHandoff();
            expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
            fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
            expect(screen.getByTestId('desktop-bot-details')).toBeTruthy();
            await act(async () => { await Promise.resolve(); await Promise.resolve(); });
            watchBot.mockResolvedValue({ novnc_url: liveDesktop, user_control: false, attention_reason: '' });
            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(screen.getByTestId('desktop-bot-details')).toBeTruthy();
            // The ask is still pending and unanswered: its return-control
            // button stays until the person answers it. The computer panel
            // follows the live keyboard state, so it folds back to details.
            expect(screen.getByTestId('desktop-bot-return-control')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-computer')).toBeNull();
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps the listed bots when a create finishes before the list returns', async () => {
        const listedAt = '2024-01-15T00:30:00Z';
        const createdAt = '2023-11-04T16:45:00Z';
        let resolveList: (bots: HubDesktopBot[]) => void = () => {};
        listBots.mockReturnValue(new Promise(resolve => { resolveList = resolve; }));
        createBot.mockImplementation(async (name: string, description: string) => ({
            id: 'bot_new',
            title: name,
            description,
            instance_id: 'inst_new',
            created_at: createdAt,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        fireEvent.click(await screen.findByTestId('bot-edit-save'));
        expect(await screen.findByTestId('desktop-bot-bot_new')).toBeTruthy();
        await act(async () => {
            resolveList([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1', created_at: listedAt }]);
        });
        expect(await screen.findByTestId('desktop-bot-bot_1')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-bot_new')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-bot_1').querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        expect(screen.getByTestId('desktop-bot-details').textContent).toContain(formatCreated(Date.parse(listedAt)));
        fireEvent.click(screen.getByTestId('desktop-bot-bot_new').querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const details = screen.getByTestId('desktop-bot-details');
        expect(details.textContent).toContain(formatCreated(Date.parse(createdAt)));
        expect(details.textContent).not.toContain(formatCreated(Date.parse(listedAt)));
    });

    it('names the computer in bot details, and the machine for a local one', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_cloud', title: '云端助手', description: '', instance_id: 'inst_c' },
            { id: 'bot_local', title: '实验室', description: '', instance_id: 'inst_l', node_id: 'dn_lab' },
            { id: 'bot_none', title: '无电脑', description: '', instance_id: 'inst_n', desktop_mode: 'none' },
        ]);
        listDesktopNodes.mockResolvedValue({
            enabled: true,
            nodes: [{ id: 'n1', name: 'lab', mode: 'ssh', host: '192.168.1.49', user: 'znsoft', status: 'ready', node_id: 'dn_lab', with_srv: true }],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const openDetails = async (botId: string) => {
            const row = await screen.findByTestId('desktop-bot-' + botId);
            fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
            fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
            fireEvent.click(await screen.findByTestId('desktop-bot-tab-details'));
            return screen.findByTestId('desktop-bot-computer-place');
        };
        expect((await openDetails('bot_cloud')).textContent).toBe('云端');
        expect((await openDetails('bot_local')).textContent).toBe('本地 · znsoft@192.168.1.49');
        expect((await openDetails('bot_none')).textContent).toBe('无电脑');
    });

    it('shows clear device, agent runtime, and diagnostics for a cloud android tablet without raw key names', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_pad', title: 'angrybird', description: '', instance_id: 'inst_pad_123', desktop_mode: 'isolated', desktop_type: 'android_tablet' },
        ]);
        listDesktopNodes.mockResolvedValue({ enabled: true, nodes: [] });
        listBotRuntimeNodes.mockResolvedValue([]);
    getDesktopBotQuota.mockResolvedValue({ limit: null, used: 0, cloud_desktop: undefined, default_node_id: undefined, default_node_name: undefined });
        getDesktopBotQuota.mockResolvedValue({ limit: 5, used: 1, cloud_desktop: true, default_node_id: 'srv_def_1', default_node_name: 'gz-srv-01' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_pad');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-details'));
        expect((await screen.findByTestId('desktop-bot-location-summary')).textContent).toContain('云端池');
        expect(screen.getByTestId('desktop-bot-location-summary').textContent).toContain('Android 平板');
        expect(screen.getByTestId('desktop-bot-device-location').textContent).toBe('云端池');
        expect(screen.getByTestId('desktop-bot-device-host').textContent).toBe('云端分配');
        expect(screen.getByTestId('desktop-bot-device-type').textContent).toBe('Android 平板');
        expect(screen.getByTestId('desktop-bot-device-access').textContent).toBe('截图帧流');
        expect(screen.getByTestId('desktop-bot-agent-node').textContent).toBe('gz-srv-01');
        expect(screen.getByTestId('desktop-bot-desktopd-instance-id').textContent).toBe('inst_pad_123');
        expect(screen.getByTestId('desktop-bot-desktopd-address').textContent).toContain('帧流');
        expect(screen.getByTestId('desktop-bot-desktopd').hasAttribute('open')).toBe(false);
        expect(screen.getByTestId('desktop-bot-copy-diag')).toBeTruthy();
        const detailsText = screen.getByTestId('desktop-bot-details').textContent || '';
        expect(detailsText).not.toContain('desktop_mode');
    });

    it('shows separate desktop and agent nodes when computer_node_id differs from node_id', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_split', title: '分离主机', description: '', instance_id: 'inst_split', node_id: 'srv_agent', computer_node_id: 'pc_screen', desktop_mode: 'shared' },
        ]);
        listDesktopNodes.mockResolvedValue({ enabled: true, nodes: [] });
        listBotRuntimeNodes.mockResolvedValue([
            { id: 'srv_agent', name: 'agent-srv-01', has_srv: true, has_desktopd: false, online: true, platform: 'linux', kind: 'tunnel', direct_base: 'http://10.58.34.75:8080', version: '8.8.0.100', srv_version: '8.8.0.100' },
            { id: 'pc_screen', name: 'MacBook-Pro', has_srv: false, has_desktopd: true, online: true, platform: 'macos', host_kind: 'gui', kind: 'direct', direct_base: 'http://192.168.1.50:18082', version: '8.8.0.101', desktopd_version: '8.8.0.101', last_seen: '2026-12-26T00:00:00Z' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_split');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-details'));
        expect((await screen.findByTestId('desktop-bot-device-location')).textContent).toBe('我的电脑');
        expect(screen.getByTestId('desktop-bot-device-host').textContent).toContain('MacBook-Pro');
        expect(screen.getByTestId('desktop-bot-device-type').textContent).toBe('macOS 电脑');
        expect(screen.getByTestId('desktop-bot-desktopd-location').textContent).toContain('内网');
        expect(screen.getByTestId('desktop-bot-desktopd-service-version').textContent).toBe('8.8.0.101');
        expect(screen.getByTestId('desktop-bot-agent-node').textContent).toContain('agent-srv-01');
        expect(screen.getByTestId('desktop-bot-srv-location').textContent).toContain('内网');
        expect(screen.getByTestId('desktop-bot-srv-location').textContent).toContain('隧道');
        expect(screen.getByTestId('desktop-bot-srv-version').textContent).toBe('8.8.0.100');
        expect(screen.getByTestId('desktop-bot-desktopd-computer-node-id').textContent).toContain('pc_screen');
        expect(screen.getByTestId('desktop-bot-desktopd-computer-node-id').textContent).toContain('分离');
        expect(screen.getByTestId('desktop-bot-desktopd-version').textContent).toBe('8.8.0.101');
        expect(screen.getByTestId('desktop-bot-desktopd').hasAttribute('open')).toBe(true);
    });

    it('names the host the bot runs on and what that host provides', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_intranet', title: '内网助手', description: '', instance_id: 'inst_i', node_id: 'dn_intranet', desktop_mode: 'isolated' },
        ]);
        listDesktopNodes.mockResolvedValue({ enabled: true, nodes: [] });
        listBotRuntimeNodes.mockResolvedValue([
            { id: 'dn_intranet', name: '10.58.34.75', has_srv: true, has_desktopd: true, online: true },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_intranet');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-details'));
        const runtime = await screen.findByTestId('desktop-bot-desktopd-runtime');
        expect(runtime.textContent).toContain('maclawsrv');
        expect(runtime.textContent).toContain('desktopd');
        expect(screen.getByTestId('desktop-bot-desktopd-node-name').textContent).toContain('10.58.34.75');
    });

    it('lists desktopd connection under computer, with a warning when offline or unresolved', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_direct', title: '直连', description: '', instance_id: 'inst_d', node_id: 'dn_direct', desktop_mode: 'isolated' },
            { id: 'bot_hub', title: '中转', description: '', instance_id: 'inst_h', node_id: 'dn_hub', desktop_mode: 'shared' },
            { id: 'bot_down', title: '离线', description: '', instance_id: 'inst_o', node_id: 'dn_down', desktop_mode: 'shared' },
        ]);
        listDesktopNodes.mockResolvedValue({
            enabled: true,
            nodes: [
                { id: 'n1', name: 'lab', mode: 'direct', host: '10.0.0.9', user: 'znsoft', status: 'ready', node_id: 'dn_direct', desktopd_url: 'http://10.0.0.9:18082', online: true },
                { id: 'n2', name: 'relay', mode: 'ssh', host: '192.168.1.8', user: 'ops', status: 'ready', node_id: 'dn_hub', online: true },
                { id: 'n3', name: 'loop', mode: 'ssh', host: '192.168.1.9', user: 'ops', status: 'ready', node_id: 'dn_down', desktopd_addr: '127.0.0.1:18081', online: false },
            ],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const openConn = async (botId: string) => {
            const row = await screen.findByTestId('desktop-bot-' + botId);
            fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
            fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
            fireEvent.click(await screen.findByTestId('desktop-bot-tab-details'));
            expect(screen.getByTestId('desktop-bot-computer-place')).toBeTruthy();
            return screen.findByTestId('desktop-bot-desktopd');
        };
        const direct = await openConn('bot_direct');
        expect(direct.compareDocumentPosition(screen.getByTestId('desktop-bot-computer-place')) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-desktopd-link').textContent).toBe('直连');
        expect(screen.getByTestId('desktop-bot-desktopd-address').textContent).toBe('http://10.0.0.9:18082');
        expect(screen.getByTestId('desktop-bot-desktopd-node-id').textContent).toBe('dn_direct');
        expect(screen.getByTestId('desktop-bot-desktopd-node-name').textContent).toContain('lab');
        expect(screen.getByTestId('desktop-bot-desktopd-node-name').textContent).toContain('znsoft@10.0.0.9');
        expect(screen.getByTestId('desktop-bot-desktopd-online').textContent).toBe('在线');
        expect(screen.getByTestId('desktop-bot-desktopd-online').querySelector('.desktop-bot-panel__badge.is-danger')).toBeNull();
        expect(screen.getByTestId('desktop-bot-desktopd-mode').textContent).toBe('电脑·独立');
        expect(screen.queryByTestId('desktop-bot-desktopd-warn')).toBeNull();

        await openConn('bot_hub');
        expect(screen.getByTestId('desktop-bot-desktopd-link').textContent).toBe('经 Hub 中转');
        expect(screen.getByTestId('desktop-bot-desktopd-address').textContent).toBe('—');
        expect(screen.getByTestId('desktop-bot-desktopd-node-id').textContent).toBe('dn_hub');
        expect(screen.getByTestId('desktop-bot-computer-place').textContent).toBe('本地 · ops@192.168.1.8');

        await openConn('bot_down');
        expect(screen.getByTestId('desktop-bot-desktopd-link').textContent).toBe('经 Hub 中转');
        const offlineTag = screen.getByTestId('desktop-bot-desktopd-online').querySelector('.desktop-bot-panel__badge.is-danger');
        const unresolvedTag = screen.getByTestId('desktop-bot-desktopd-address').querySelector('.desktop-bot-panel__badge.is-danger');
        expect(offlineTag?.textContent).toBe('离线');
        expect(unresolvedTag?.textContent).toBe('解析不到');
        expect(offlineTag?.textContent).not.toMatch(/\p{Extended_Pictographic}/u);
        expect(screen.getByTestId('desktop-bot-desktopd-warn').textContent).toContain('已离线');
        expect(screen.getByTestId('desktop-bot-desktopd-warn').textContent).toContain('无法解析');
    });

    it('keeps the local connection mode when the hub lists the same node', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_both', title: '同一台', description: '', instance_id: 'inst_b', node_id: 'dn_both', desktop_mode: 'isolated' },
        ]);
        listDesktopNodes.mockResolvedValue({
            enabled: true,
            nodes: [
                { id: 'n1', name: 'lab', mode: 'direct', host: '10.0.0.9', user: 'znsoft', status: 'ready', node_id: 'dn_both', desktopd_url: 'http://10.0.0.9:18082', online: true },
            ],
        });
        listBotRuntimeNodes.mockResolvedValue([
            { id: 'dn_both', name: '10.58.34.75', has_srv: true, has_desktopd: true, online: false },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_both');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-details'));
        await screen.findByTestId('desktop-bot-desktopd');
        // The hub's copy of the node says what the host provides. It must
        // not turn a machine this computer dials directly into a hub relay.
        expect(screen.getByTestId('desktop-bot-desktopd-link').textContent).toBe('直连');
        expect(screen.getByTestId('desktop-bot-desktopd-address').textContent).toBe('http://10.0.0.9:18082');
        expect(screen.getByTestId('desktop-bot-desktopd-node-name').textContent).toContain('lab');
        expect(screen.getByTestId('desktop-bot-desktopd-online').textContent).toBe('在线');
        // What the host provides still comes from the hub.
        expect(screen.getByTestId('desktop-bot-desktopd-runtime').textContent).toContain('maclawsrv');
    });

    it('does not warn about an unresolved address for a host the hub reaches', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_relay', title: '中转', description: '', instance_id: 'inst_r', node_id: 'dn_relay', desktop_mode: 'shared' },
        ]);
        listDesktopNodes.mockResolvedValue({
            enabled: true,
            nodes: [
                { id: 'n1', name: 'relay', mode: 'ssh', host: '192.168.1.8', user: 'ops', status: 'ready', node_id: 'dn_relay', online: true },
            ],
        });
        listBotRuntimeNodes.mockResolvedValue([
            { id: 'dn_relay', name: '10.58.34.75', has_srv: true, has_desktopd: true, online: true },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_relay');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-tab-details'));
        await screen.findByTestId('desktop-bot-desktopd');
        expect(screen.getByTestId('desktop-bot-desktopd-link').textContent).toBe('经 Hub 中转');
        // The hub drives that desktopd, so this computer not resolving the
        // intranet address is not a fault and must not raise a red badge.
        expect(screen.getByTestId('desktop-bot-desktopd-address').querySelector('.desktop-bot-panel__badge.is-danger')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-desktopd-warn')).toBeNull();
    });

    it('does not ask Hub for the screen of a bot with no computer', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_cloud', title: '云端助手', description: '', instance_id: 'inst_c' },
            { id: 'bot_none', title: '无电脑', description: '', instance_id: 'inst_n', desktop_mode: 'none' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('云端助手'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_cloud'));
        expect(getScreen).not.toHaveBeenCalledWith('bot_none');
        expect(watchBot).not.toHaveBeenCalledWith('bot_none', expect.anything());
        expect(screen.queryByTestId('desktop-screen-bot-bot_none')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-bot-bot_none').querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        await act(async () => { await Promise.resolve(); });
        expect(watchBot).not.toHaveBeenCalledWith('bot_none', expect.anything());
        expect(screen.queryByTestId('desktop-bot-tab-computer')).toBeNull();
    });

    it('reads 手机 for an android bot and shows its polled frame instead of the linux stage', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_linux', title: 'LinuxBot', description: '', instance_id: 'inst_l' },
            { id: 'bot_phone', title: '手机Bot', description: '', instance_id: 'inst_p', desktop_mode: 'isolated', desktop_type: 'android_phone' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated', desktop_state: 'running', desktop_type: 'android_phone' });
        androidFrame.mockResolvedValue({ desktop_state: 'running', desktop_type: 'android_phone', device_name: '手机', orientation_name: '竖屏', width: 1080, height: 2400, image_base64: 'aGVsbG8=', mime: 'image/png' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        // The list row names the bot's own device, never a generic 电脑.
        expect((await screen.findByTestId('desktop-bot-mode-bot_phone')).textContent).toBe('手机·独立');
        expect(screen.getByTestId('desktop-bot-mode-bot_linux').textContent).toBe('电脑·共用');
        fireEvent.click(await screen.findByText('LinuxBot'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(screen.getByTestId('desktop-bot-tab-computer').textContent).toBe('电脑');
        fireEvent.click(screen.getByTestId('desktop-bot-bot_phone').querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(screen.getByTestId('desktop-bot-tab-computer').textContent).toBe('手机');
        fireEvent.click(screen.getByTestId('desktop-bot-tab-computer'));
        // A phone or tablet shows only its own frame — the desktop pick
        // chips would be dead controls on this panel.
        expect(screen.queryByTestId('desktop-screen-switch')).toBeNull();
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy());
        const img = screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement;
        expect(img.src).toContain('data:image/png;base64,aGVsbG8=');
        expect(screen.queryByTestId('desktop-bot-stage')).toBeNull();
        expect(androidFrame).toHaveBeenCalledWith('bot_phone');
        expect(screen.getByText('1080×2400')).toBeTruthy();
        // Device facts are plain text now (the fact/chip split); the pill
        // class only ever belongs to an alarm chip (stale / lost keystroke).
        expect(document.querySelector('.desktop-bot-android__fact')?.textContent).toBe('手机');
        expect(document.querySelector('.desktop-bot-android__chip')).toBeNull();
        // A phone panel gets the same caption shape as a tablet: the caption
        // describes the screen, it is not one more pill in the stack.
        expect(document.querySelector('.desktop-bot-screen__caption')?.className).toContain('desktop-bot-screen__caption--device');
    });

    it('keeps the device screen caption apart from the mode pills', async () => {
        // The caption names whose screen this is. On a phone/tablet it sits
        // right under the mode pills and the device chips, so it has to read
        // as a description and not as one more button.
        listBots.mockResolvedValue([
            { id: 'bot_tab', title: '平板Bot', description: '', instance_id: 'inst_t', desktop_mode: 'isolated', desktop_type: 'android_tablet' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated', desktop_state: 'running', desktop_type: 'android_tablet' });
        androidFrame.mockResolvedValue({ desktop_state: 'running', desktop_type: 'android_tablet', device_name: 'Android 平板', orientation_name: '横屏', width: 1920, height: 1200, image_base64: 'aGVsbG8=', mime: 'image/png' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_tab');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-computer'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy());
        const caption = document.querySelector('.desktop-bot-screen__caption');
        expect(caption?.className).toContain('desktop-bot-screen__caption--device');
        expect(caption?.textContent).toContain('平板Bot 的屏幕');
        // A description is not a control: it carries no button of its own.
        expect(caption?.querySelector('button')).toBeNull();
        expect(caption?.querySelector('svg')).toBeTruthy();
    });

    it('shows the tablet itself, not the shared desktop the screen route answers with', async () => {
        // The screen route answers with the owner's shared desktop for a bot
        // that has no page of its own. A tablet lane that streamed that
        // address showed a different screen and stopped the frame poll, so
        // the panel stayed empty (2026-12-06).
        listBots.mockResolvedValue([
            { id: 'bot_tab', title: '平板Bot', description: '', instance_id: 'inst_t', desktop_mode: 'isolated', desktop_type: 'android_tablet' },
            { id: 'bot_lin', title: '值班', description: '', instance_id: 'inst_l', desktop_mode: 'shared' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated', desktop_state: 'running', desktop_type: 'android_tablet' });
        getScreen.mockResolvedValue({ novnc_url: 'https://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1', user_control: false, desktop_mode: 'shared' });
        androidFrame.mockResolvedValue({ desktop_state: 'running', desktop_type: 'android_tablet', device_name: 'Android 平板', orientation_name: '横屏', width: 1920, height: 1200, image_base64: 'aGVsbG8=', mime: 'image/png' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_tab');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-computer'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy());
        // The borrowed address is not the device: no video stream in this
        // lane, and the polled frame is the picture.
        expect(screen.queryByTestId('desktop-bot-android-stream')).toBeNull();
        expect(androidFrame).toHaveBeenCalledWith('bot_tab');
    });

    it('keeps a raw device address out of the tablet lane', async () => {
        // Hub answers an android watch with no page at all — an adb serial
        // must never travel as one. If a raw address ever arrives, it is
        // not a player page: the stream would paint nothing and the lane
        // would go dark again (2026-12-06).
        listBots.mockResolvedValue([
            { id: 'bot_tab', title: '平板Bot', description: '', instance_id: 'inst_t', desktop_mode: 'isolated', desktop_type: 'android_tablet' },
        ]);
        watchBot.mockResolvedValue({ novnc_url: '127.0.0.1:28006', user_control: false, desktop_mode: 'isolated', desktop_state: 'running', desktop_type: 'android_tablet' });
        getScreen.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated' });
        androidFrame.mockResolvedValue({ desktop_state: 'running', desktop_type: 'android_tablet', device_name: 'Android 平板', orientation_name: '横屏', width: 1920, height: 1200, image_base64: 'aGVsbG8=', mime: 'image/png' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_tab');
        fireEvent.click(row.querySelector('button.desktop-bot-workspace__open') as HTMLButtonElement);
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-computer'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy());
        // The polled frame is the picture: no stream box over it.
        expect(screen.queryByTestId('desktop-bot-android-stream')).toBeNull();
        expect(androidFrame).toHaveBeenCalledWith('bot_tab');
    });

    it('renders the device default, not the saved pre-device computer default', async () => {
        // Bots created before a bot could be a phone or tablet carry the
        // computer default description; the list says what the bot is now.
        listBots.mockResolvedValue([
            { id: 'bot_phone', title: '手机Bot', description: '远程电脑上的7x24小时数字助理。', instance_id: 'inst_p', desktop_mode: 'isolated', desktop_type: 'android_phone' },
            { id: 'bot_custom', title: '自定义', description: '帮我盯着报价', instance_id: 'inst_c', desktop_mode: 'isolated', desktop_type: 'android_phone' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_phone');
        expect(row.textContent).toContain('远程手机上的7x24小时数字助理。');
        expect(row.textContent).not.toContain('远程电脑上的');
        // A description the person wrote is left as written.
        expect(screen.getByTestId('desktop-bot-bot_custom').textContent).toContain('帮我盯着报价');
        fireEvent.click(await screen.findByText('手机Bot'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(screen.getByTestId('desktop-bot-panel').textContent).toContain('远程手机上的7x24小时数字助理。');
    });

    it('reads 平板 for a tablet bot and draws the tablet sleep scene with tablet copy', async () => {
        // A wake that never answers keeps the 正在唤醒 status up for the assertions.
        wakeBot.mockImplementation(() => new Promise(() => { /* pending */ }));
        listBots.mockResolvedValue([
            { id: 'bot_tab', title: '平板Bot', description: '', instance_id: 'inst_t', desktop_mode: 'isolated', desktop_type: 'android_tablet' },
        ]);
        getScreen.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated' });
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated', desktop_state: 'asleep', desktop_type: 'android_tablet' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect((await screen.findByTestId('desktop-bot-mode-bot_tab')).textContent).toBe('平板·独立');
        fireEvent.click(await screen.findByText('平板Bot'));
        // The onboarding card speaks of the device, not the generic 电脑.
        expect(await screen.findByText('帮我操作平板完成任务（网页、文件、资料整理都行）')).toBeTruthy();
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(screen.getByTestId('desktop-bot-tab-computer').textContent).toBe('平板');
        // The panel copy follows the device, not the generic 电脑.
        expect(screen.getByTestId('desktop-bot-panel').textContent).toContain('远程平板上的7x24小时数字助理。');
        expect((await screen.findByTestId('desktop-bot-asleep-label')).textContent).toBe('屏幕在休眠');
        expect(document.querySelector('.desktop-bot-sleep__art--tablet')).toBeTruthy();
        expect(document.querySelector('.desktop-bot-sleep__art--phone')).toBeNull();
        expect(document.querySelector('.desktop-bot-sleep__machine rect')).toBeTruthy();
        expect(document.querySelector('.desktop-bot-sleep__deck')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-bot-wake'));
        expect((await screen.findByTestId('desktop-bot-waking')).textContent).toBe('正在唤醒平板…');
        // The details tab notes follow the device word too.
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        expect(screen.getByTestId('desktop-bot-details').textContent).toContain('MBot为24小时驻守远程平板上的数字助理。');
        const placeField = screen.getByTestId('desktop-bot-computer-place').closest('.desktop-bot-panel__field');
        expect(placeField?.querySelector('dt')?.textContent).toBe('平板');
        // The desktopd connection sheet names the device, not a computer.
        expect(screen.getByTestId('desktop-bot-desktopd-mode').textContent).toBe('平板·独立');
    });

    it('draws the phone sleep scene with phone copy when a phone bot is asleep', async () => {
        wakeBot.mockImplementation(() => new Promise(() => { /* pending */ }));
        listBots.mockResolvedValue([
            { id: 'bot_p', title: '手机Bot', description: '', instance_id: 'inst_p', desktop_mode: 'isolated', desktop_type: 'android_phone' },
        ]);
        getScreen.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated' });
        watchBot.mockResolvedValue({ novnc_url: '', user_control: false, desktop_mode: 'isolated', desktop_state: 'asleep', desktop_type: 'android_phone' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('手机Bot'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(screen.getByTestId('desktop-bot-tab-computer').textContent).toBe('手机');
        expect((await screen.findByTestId('desktop-bot-asleep-label')).textContent).toBe('屏幕在休眠');
        expect(document.querySelector('.desktop-bot-sleep__art--phone')).toBeTruthy();
        expect(document.querySelector('.desktop-bot-sleep__art--tablet')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-bot-wake'));
        expect((await screen.findByTestId('desktop-bot-waking')).textContent).toBe('正在唤醒手机…');
    });

    it('keeps the computer sleep scene and 桌面在休眠 for a linux bot', async () => {
        wakeBot.mockImplementation(() => new Promise(() => { /* pending */ }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '', instance_id: 'inst_1', desktop_mode: 'shared' }]);
        getScreen.mockResolvedValue({ novnc_url: 'http://hub.example/stale/vnc.html', user_control: false, desktop_mode: 'shared' });
        watchBot.mockResolvedValue({ novnc_url: 'http://hub.example/stale/vnc.html', user_control: false, code: 'DESKTOP_ASLEEP', desktop_mode: 'shared' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect((await screen.findByTestId('desktop-bot-asleep-label')).textContent).toBe('桌面在休眠');
        expect(document.querySelector('.desktop-bot-sleep__art--tablet')).toBeNull();
        expect(document.querySelector('.desktop-bot-sleep__art--phone')).toBeNull();
        expect(document.querySelector('.desktop-bot-sleep__deck')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-wake'));
        expect((await screen.findByTestId('desktop-bot-waking')).textContent).toBe('正在唤醒电脑…');
    });

    it('does not offer to take over the computer of a bot that has none', async () => {
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_none: [{
                    id: 'm-qr',
                    role: 'assistant',
                    content: '缺少用户扫描二维码登录小红书，笔记尚未发布。',
                    userControl: true,
                    attentionReason: 'login',
                }],
            },
        }));
        listBots.mockResolvedValue([
            { id: 'bot_none', title: '值班', description: '', instance_id: 'inst_n', desktop_mode: 'none' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        expect(await screen.findByText('缺少用户扫描二维码登录小红书，笔记尚未发布。')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-take-computer')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-return-control')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-tab-computer')).toBeNull();
    });

    it('does not open the desktop when a no-computer bot reports a handoff', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_none', title: '值班', description: '', instance_id: 'inst_n', desktop_mode: 'none' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await act(async () => {
            responseListeners.byEvent['desktop-bot-report']?.({
                session_key: 'alice:bot_none',
                novnc_url: 'http://hub.example/vnc.html',
                user_control: true,
                attention_reason: 'login',
            });
        });
        expect(screen.queryByTestId('desktop-bot-handoff-notice')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-tab-computer')).toBeNull();
    });

    it('does not offer a file attach for a bot that has no computer', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '有电脑', description: '', instance_id: 'inst_1', desktop_mode: 'shared' },
            { id: 'bot_none', title: '值班', description: '', instance_id: 'inst_n', desktop_mode: 'none' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('有电脑'));
        expect(await screen.findByTestId('desktop-bot-attach')).toBeTruthy();
        fireEvent.click(screen.getByText('值班'));
        expect(screen.queryByTestId('desktop-bot-attach')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-attach-input')).toBeNull();
    });


    it('sends a stored look again when the first copy does not stick', async () => {
        saveBotAppearance('alice', 'bot_1', { color: '#2563eb', shape: 'cloud' });
        let calls = 0;
        setAppearance.mockImplementation(() => {
            calls += 1;
            if (calls === 1) return Promise.reject(new Error('offline'));
            return Promise.resolve({ id: 'bot_1', color: '#2563eb', shape: 'cloud' });
        });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('值班')).toBeTruthy();
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(2));
        expect(setAppearance).toHaveBeenLastCalledWith('bot_1', '#2563eb', 'cloud');
        await act(async () => { await Promise.resolve(); });
        expect(setAppearance).toHaveBeenCalledTimes(2);
    });

    it('keeps a newer look when an older copy comes back', async () => {
        saveBotAppearance('alice', 'bot_1', { color: '#2563eb', shape: 'cloud' });
        let calls = 0;
        let releaseFirst: (value: { color: string; shape: string }) => void = () => {};
        setAppearance.mockImplementation(() => {
            calls += 1;
            if (calls === 1) return new Promise(resolve => { releaseFirst = resolve; });
            return Promise.resolve({});
        });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('值班')).toBeTruthy();
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(1));
        expect(setAppearance).toHaveBeenLastCalledWith('bot_1', '#2563eb', 'cloud');

        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        fireEvent.click(screen.getByTestId('desktop-bot-edit-bot_1'));
        fireEvent.click(screen.getByTestId('bot-edit-color-16a34a'));
        fireEvent.click(screen.getByTestId('bot-edit-shape-leaf'));
        fireEvent.click(within(screen.getByTestId('bot-edit-dialog')).getByRole('button', { name: '保存' }));
        await waitFor(() => {
            const avatar = view.container.querySelector('.desktop-bot-workspace__avatar');
            expect(avatar?.getAttribute('data-color')).toBe('#16a34a');
            expect(avatar?.getAttribute('data-shape')).toBe('leaf');
        });

        await act(async () => { releaseFirst({ color: '#2563eb', shape: 'cloud' }); });
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(2));
        expect(setAppearance).toHaveBeenLastCalledWith('bot_1', '#16a34a', 'leaf');
        const avatar = view.container.querySelector('.desktop-bot-workspace__avatar');
        expect(avatar?.getAttribute('data-color')).toBe('#16a34a');
        expect(avatar?.getAttribute('data-shape')).toBe('leaf');
        expect(appearancesForUser('alice').bot_1).toEqual({ color: '#16a34a', shape: 'leaf' });
        await act(async () => { await Promise.resolve(); });
        expect(setAppearance).toHaveBeenCalledTimes(2);
    });

    it('sends a later look after the copied one was accepted', async () => {
        saveBotAppearance('alice', 'bot_1', { color: '#2563eb', shape: 'cloud' });
        setAppearance.mockImplementation(async (_botId?: string, color?: string, shape?: string) => ({ color, shape }));
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('值班')).toBeTruthy();
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(1));
        expect(setAppearance).toHaveBeenLastCalledWith('bot_1', '#2563eb', 'cloud');

        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        fireEvent.click(screen.getByTestId('desktop-bot-edit-bot_1'));
        fireEvent.click(screen.getByTestId('bot-edit-color-16a34a'));
        fireEvent.click(screen.getByTestId('bot-edit-shape-leaf'));
        fireEvent.click(within(screen.getByTestId('bot-edit-dialog')).getByRole('button', { name: '保存' }));
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(2));
        expect(setAppearance).toHaveBeenLastCalledWith('bot_1', '#16a34a', 'leaf');
        await act(async () => { await Promise.resolve(); });
        expect(setAppearance).toHaveBeenCalledTimes(2);
        const avatar = view.container.querySelector('.desktop-bot-workspace__avatar');
        expect(avatar?.getAttribute('data-color')).toBe('#16a34a');
        expect(avatar?.getAttribute('data-shape')).toBe('leaf');
    });

    it('offers each local server when creating a bot and sends the one that was picked', async () => {
        listBots.mockResolvedValue([]);
        listDesktopNodes.mockResolvedValue({
            enabled: true,
            nodes: [
                { id: 'n1', name: 'lab', mode: 'ssh', host: '192.168.1.49', user: 'znsoft', status: 'ready', active: true, node_id: 'dn_a', with_srv: true },
                { id: 'n2', name: 'spare', mode: 'ssh', host: '192.168.1.50', user: 'znsoft', status: 'ready', active: false, node_id: 'dn_b', with_srv: true },
                { id: 'n3', name: 'desktop-only', mode: 'ssh', host: '192.168.1.51', user: 'znsoft', status: 'ready', active: false, node_id: 'dn_c', with_srv: false },
            ],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        expect(await screen.findByTestId('bot-create-server-dn_a')).toBeTruthy();
        expect(screen.queryByTestId('bot-create-server-dn_c')).toBeNull();
        expect((screen.getByTestId('bot-create-server-dn_a') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(screen.getByTestId('bot-create-server-dn_b'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        await waitFor(() => expect(createBot).toHaveBeenCalled());
        expect(createBot.mock.calls.at(-1)?.[2]).toBe('dn_b');
    });

    it('shows a private service without a desktop as a row that cannot be picked', async () => {
        listBots.mockResolvedValue([]);
        listDesktopNodes.mockResolvedValue({
            enabled: true,
            nodes: [
                { id: 'n2', name: 'spare', mode: 'ssh', host: '192.168.1.50', user: 'znsoft', status: 'ready', active: true, node_id: 'dn_b', with_srv: true },
            ],
        });
        listSelfDesktopServices.mockResolvedValue([
            { node_id: 'dn_srv', name: 'root@42.192.45.37', online: true, with_srv: true },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        // The account's own private service is visible: the owner finds it.
        expect(await screen.findByTestId('bot-create-server-dn_srv')).toBeTruthy();
        expect(screen.getByTestId('bot-create-server-nodesktop-tag-dn_srv').textContent).toBe('无画面');
        // It cannot be picked: it shows no screen, so the hub would refuse it.
        expect((screen.getByTestId('bot-create-server-dn_srv') as HTMLInputElement).disabled).toBe(true);
        expect((screen.getByTestId('bot-create-server-dn_b') as HTMLInputElement).disabled).toBe(false);
    });

    it('defaults to the cloud computer when the desktop in use cannot host a bot', async () => {
        listBots.mockResolvedValue([]);
        listDesktopNodes.mockResolvedValue({
            enabled: true,
            nodes: [
                { id: 'n3', name: 'desktop-only', mode: 'ssh', host: '192.168.1.51', user: 'znsoft', status: 'ready', active: true, node_id: 'dn_c', with_srv: false },
                { id: 'n2', name: 'spare', mode: 'ssh', host: '192.168.1.50', user: 'znsoft', status: 'ready', active: false, node_id: 'dn_b', with_srv: true },
            ],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        expect(await screen.findByTestId('bot-create-computer-cloud')).toBeTruthy();
        // 纯画面节点（无 srv）不进这台选择；有 srv 的 dn_b 直接成行但未选中。
        expect(screen.queryByTestId('bot-create-server-dn_c')).toBeNull();
        expect((screen.getByTestId('bot-create-server-dn_b') as HTMLInputElement).checked).toBe(false);
        expect((screen.getByTestId('bot-create-computer-cloud') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(await screen.findByTestId('bot-create-server-dn_b'));
        expect((screen.getByTestId('bot-create-server-dn_b') as HTMLInputElement).checked).toBe(true);
        expect(screen.getByTestId('bot-create-server-tag-dn_b').textContent).toBe('本机运行');
    });

    it('creates the bot on one of the own computers of the account', async () => {
        listEnvComputers.mockResolvedValue([
            { node_id: 'node_mac', name: 'MyMac', device_kind: 'macos', online: true },
            { node_id: 'node_sim', name: 'MyMac', device_kind: 'ios_simulator', online: true },
        ]);
        createBotChoice.mockImplementation(async (name: string, description: string) => ({
            id: 'bot_pc',
            title: name,
            description,
            instance_id: 'inst_pc',
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-create'));
        const dialog = await screen.findByTestId('bot-create-dialog');
        const own = await within(dialog).findByTestId('bot-create-computer-node_sim');
        expect(own).toBeTruthy();
        expect(within(dialog).getByTestId('bot-create-computer-node_mac')).toBeTruthy();
        fireEvent.click(own);
        fireEvent.click(within(dialog).getByTestId('bot-edit-save'));
        await waitFor(() => expect(createBotChoice).toHaveBeenCalled());
        expect(createBotChoice.mock.calls[0]?.[6]).toBe('node_sim');
    });

    it('sends a new bot look that the hub list has not returned, then the color chosen while that copy is out', async () => {
        listBots.mockResolvedValue([]);
        let releaseFirst: (value: { color?: string; shape?: string }) => void = () => {};
        setAppearance.mockImplementation(() => new Promise(resolve => { releaseFirst = resolve; }));
        createBot.mockImplementation(async (name: string, description: string) => ({
            id: 'bot_new',
            title: name,
            description,
            instance_id: 'inst_new',
            created_at: '2023-11-04T16:45:00Z',
        }));
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        const dialog = await screen.findByTestId('bot-create-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-edit-color-2563eb'));
        fireEvent.click(within(dialog).getByTestId('bot-edit-shape-cloud'));
        fireEvent.click(within(dialog).getByTestId('bot-edit-save'));
        expect(await screen.findByTestId('desktop-bot-bot_new')).toBeTruthy();
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(1));
        expect(setAppearance).toHaveBeenLastCalledWith('bot_new', '#2563eb', 'cloud');

        setAppearance.mockImplementation(async (_botId?: string, color?: string, shape?: string) => ({ color, shape }));
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_new'));
        fireEvent.click(screen.getByTestId('desktop-bot-edit-bot_new'));
        fireEvent.click(screen.getByTestId('bot-edit-color-16a34a'));
        fireEvent.click(screen.getByTestId('bot-edit-shape-leaf'));
        fireEvent.click(within(screen.getByTestId('bot-edit-dialog')).getByRole('button', { name: '保存' }));
        await waitFor(() => {
            const avatar = view.container.querySelector('.desktop-bot-workspace__avatar');
            expect(avatar?.getAttribute('data-color')).toBe('#16a34a');
        });
        await act(async () => { releaseFirst({ color: '#2563eb', shape: 'cloud' }); });
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(2));
        expect(setAppearance).toHaveBeenLastCalledWith('bot_new', '#16a34a', 'leaf');
        await act(async () => { await Promise.resolve(); });
        expect(setAppearance).toHaveBeenCalledTimes(2);
        expect(view.container.querySelector('.desktop-bot-workspace__avatar')?.getAttribute('data-color')).toBe('#16a34a');
        expect(appearancesForUser('alice').bot_new).toEqual({ color: '#16a34a', shape: 'leaf' });
    });

    it('does not send a look the hub already returned on create', async () => {
        let resolveList: (bots: { id: string; title: string; description: string; instance_id: string }[]) => void = () => {};
        listBots.mockReturnValue(new Promise(resolve => { resolveList = resolve; }));
        createBot.mockImplementation(async (name: string, description: string) => ({
            id: 'bot_new',
            title: name,
            description,
            instance_id: 'inst_new',
            created_at: '2023-11-04T16:45:00Z',
            color: '#16a34a',
            shape: 'leaf',
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        const dialog = await screen.findByTestId('bot-create-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-edit-color-16a34a'));
        fireEvent.click(within(dialog).getByTestId('bot-edit-shape-leaf'));
        fireEvent.click(within(dialog).getByTestId('bot-edit-save'));
        expect(await screen.findByTestId('desktop-bot-bot_new')).toBeTruthy();
        await act(async () => {
            resolveList([{ id: 'bot_new', title: 'Bot 1', description: '远程电脑上的7x24小时数字助理。', instance_id: 'inst_new' }]);
        });
        await act(async () => { await Promise.resolve(); });
        expect(setAppearance).not.toHaveBeenCalled();
    });

    it('prefills the create dialog with a free name even when the numbering has a gap', async () => {
        // Four bots, but "Bot 5" is taken: the old count-based default kept
        // suggesting the same colliding name on every open of the dialog.
        listBots.mockResolvedValue([
            { id: 'bot_2', title: 'Bot 2', description: '', instance_id: 'inst_2' },
            { id: 'bot_3', title: 'Bot 3', description: '', instance_id: 'inst_3' },
            { id: 'bot_4', title: 'Bot 4', description: '', instance_id: 'inst_4' },
            { id: 'bot_5', title: 'Bot 5', description: '', instance_id: 'inst_5' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-create'));
        const dialog = await screen.findByTestId('bot-create-dialog');
        expect(screen.getByDisplayValue('Bot 1')).toBeTruthy();
        expect(screen.queryByTestId('bot-edit-name-taken')).toBeNull();
        fireEvent.click(within(dialog).getByTestId('bot-edit-save'));
        await waitFor(() => expect(createBot.mock.calls.at(-1)?.[0]).toBe('Bot 1'));
    });

    it('sends a new bot look once more when the first copy fails, then stops', async () => {
        listBots.mockResolvedValue([]);
        let calls = 0;
        setAppearance.mockImplementation(() => {
            calls += 1;
            if (calls === 1) return Promise.reject(new Error('offline'));
            if (calls === 2) return Promise.resolve({ color: '#2563eb', shape: 'cloud' });
            return Promise.reject(new Error('offline'));
        });
        createBot.mockImplementation(async (name: string, description: string) => ({
            id: 'bot_new',
            title: name,
            description,
            instance_id: 'inst_new',
            created_at: '2023-11-04T16:45:00Z',
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByTestId('desktop-bot-empty')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        const dialog = await screen.findByTestId('bot-create-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-edit-color-2563eb'));
        fireEvent.click(within(dialog).getByTestId('bot-edit-shape-cloud'));
        fireEvent.click(within(dialog).getByTestId('bot-edit-save'));
        expect(await screen.findByTestId('desktop-bot-bot_new')).toBeTruthy();
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(2));
        expect(setAppearance).toHaveBeenNthCalledWith(1, 'bot_new', '#2563eb', 'cloud');
        expect(setAppearance).toHaveBeenNthCalledWith(2, 'bot_new', '#2563eb', 'cloud');
        await act(async () => { await Promise.resolve(); });
        expect(setAppearance).toHaveBeenCalledTimes(2);
    });

    it('does not keep sending a new bot look after two copies fail', async () => {
        listBots.mockResolvedValue([]);
        setAppearance.mockRejectedValue(new Error('offline'));
        createBot.mockImplementation(async (name: string, description: string) => ({
            id: 'bot_new',
            title: name,
            description,
            instance_id: 'inst_new',
            created_at: '2023-11-04T16:45:00Z',
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByTestId('desktop-bot-empty')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        fireEvent.click(await screen.findByTestId('bot-edit-save'));
        expect(await screen.findByTestId('desktop-bot-bot_new')).toBeTruthy();
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(2));
        await act(async () => { await Promise.resolve(); await Promise.resolve(); });
        expect(setAppearance).toHaveBeenCalledTimes(2);
    });

    it('does not restore a look cleared while its copy was in flight', async () => {
        saveBotAppearance('alice', 'bot_1', { color: '#2563eb', shape: 'cloud' });
        let calls = 0;
        let releaseFirst: (value: { color: string; shape: string }) => void = () => {};
        setAppearance.mockImplementation(() => {
            calls += 1;
            if (calls === 1) return new Promise(resolve => { releaseFirst = resolve; });
            return Promise.resolve({ color: '#2563eb', shape: 'cloud' });
        });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('值班')).toBeTruthy();
        await waitFor(() => expect(setAppearance).toHaveBeenCalledTimes(1));
        clickBotAction('bot_1', 'delete');
        await confirmBotDelete();
        expect(await screen.findByTestId('desktop-bot-empty')).toBeTruthy();
        await act(async () => { releaseFirst({ color: '#2563eb', shape: 'cloud' }); });
        await act(async () => { await Promise.resolve(); });
        expect(appearancesForUser('alice').bot_1).toBeUndefined();
        expect(setAppearance).toHaveBeenCalledTimes(1);
    });

    it('keeps an edited badge when the stored looks arrive afterwards', async () => {
        let releaseHydrate: (file: { looks: Record<string, { color: string; shape: string }>; migrated: string[] }) => void = () => {};
        setBotLookLoaderForTest(() => new Promise(resolve => { releaseHydrate = resolve; }));
        listBots.mockResolvedValue([{
            id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1', color: '#2563eb', shape: 'cloud',
        }]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByText('值班')).toBeTruthy();
        await waitFor(() => {
            expect(view.container.querySelector('.desktop-bot-workspace__avatar')?.getAttribute('data-color')).toBe('#2563eb');
        });
        expect(appearancesForUser('alice').bot_1).toEqual({ color: '#2563eb', shape: 'cloud' });
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        fireEvent.click(screen.getByTestId('desktop-bot-edit-bot_1'));
        fireEvent.click(screen.getByTestId('bot-edit-color-16a34a'));
        fireEvent.click(screen.getByTestId('bot-edit-shape-leaf'));
        fireEvent.click(within(screen.getByTestId('bot-edit-dialog')).getByRole('button', { name: '保存' }));
        await waitFor(() => {
            const avatar = view.container.querySelector('.desktop-bot-workspace__avatar');
            expect(avatar?.getAttribute('data-color')).toBe('#16a34a');
            expect(avatar?.getAttribute('data-shape')).toBe('leaf');
        });
        await act(async () => {
            releaseHydrate({ looks: { bot_1: { color: '#2563eb', shape: 'cloud' } }, migrated: [] });
        });
        await act(async () => { await Promise.resolve(); });
        const avatar = view.container.querySelector('.desktop-bot-workspace__avatar');
        expect(avatar?.getAttribute('data-color')).toBe('#16a34a');
        expect(avatar?.getAttribute('data-shape')).toBe('leaf');
        expect(appearancesForUser('alice').bot_1).toEqual({ color: '#16a34a', shape: 'leaf' });
        expect(setAppearance).not.toHaveBeenCalled();
    });

    it('creates a bot when the browser appearance store is over quota', async () => {
        const proto = Object.getPrototypeOf(window.localStorage) as Storage;
        const setItem = proto.setItem;
        proto.setItem = function (key: string, value: string) {
            if (key === 'maclaw.desktopBotAppearance.v1' || key === 'maclaw.desktopBotAppearance.v1.migrated') {
                throw new DOMException("Failed to execute 'setItem' on 'Storage': Setting the value of '" + key + "' exceeded the quota.", 'QuotaExceededError');
            }
            return setItem.call(this, key, value);
        };
        try {
            createBot.mockImplementation(async (name: string, description: string) => ({
                id: 'bot_new',
                title: name,
                description,
                instance_id: 'inst_new',
                created_at: '2023-11-04T16:45:00Z',
            }));
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            fireEvent.click(screen.getByTestId('desktop-bot-create'));
            fireEvent.click(await screen.findByTestId('bot-edit-save'));
            expect(await screen.findByTestId('desktop-bot-bot_new')).toBeTruthy();
            expect(screen.queryByTestId('desktop-bot-list-error')).toBeNull();
            expect(localStorage.getItem('maclaw.desktopBotAppearance.v1')).toBeNull();
        } finally {
            proto.setItem = setItem;
        }
    });

    it('shows the hub created time from the list and from the create response', async () => {
        const listedAt = '2024-01-15T00:30:00Z';
        const createdAt = '2023-11-04T16:45:00Z';
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1', created_at: listedAt }]);
        createBot.mockImplementation(async (name: string, description: string) => ({
            id: 'bot_new',
            title: name,
            description,
            instance_id: 'inst_new',
            created_at: createdAt,
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const listedText = formatCreated(Date.parse(listedAt));
        expect(screen.getByTestId('desktop-bot-details').textContent).toContain(listedText);
        expect(screen.getByTestId('desktop-bot-details').textContent).not.toContain(formatCreated(Date.now()));

        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        fireEvent.click(await screen.findByTestId('bot-edit-save'));
        expect(await screen.findByTestId('desktop-bot-bot_new')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const createdText = formatCreated(Date.parse(createdAt));
        const details = screen.getByTestId('desktop-bot-details');
        expect(details.textContent).toContain(createdText);
        expect(details.textContent).not.toContain(listedText);
        expect(details.textContent).not.toContain(formatCreated(Date.now()));
    });

    it('places the panel beside the chat when wide and over the chat when narrow', () => {
        const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
        const cssPath = existsSync(fromFrontend) ? fromFrontend : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
        const css = readFileSync(cssPath, 'utf8');
        const wideAt = css.indexOf('/* wide-panel:');
        const narrowAt = css.indexOf('/* narrow-panel:');
        expect(wideAt).toBeGreaterThan(0);
        expect(narrowAt).toBeGreaterThan(wideAt);
        const wide = css.slice(wideAt, narrowAt);
        const narrow = css.slice(narrowAt);
        expect(wide).toContain('.desktop-bot-panel');
        expect(wide).toContain('400px');
        expect(wide).toMatch(/grid-template-columns:[^;]*400px/);
        expect(css).toContain('--desktop-bot-list-width: 300px');
        expect(css).toMatch(/grid-template-columns:\s*var\(--desktop-bot-list-width\)\s+minmax\(0,\s*1fr\)/);
        expect(wide).toMatch(/var\(--desktop-bot-list-width\)/);
        expect(narrow).toContain('var(--desktop-bot-list-width, 300px)');
        expect(narrow).toContain('.desktop-bot-panel');
        expect(narrow).toContain('position: absolute');
        expect(narrow).not.toMatch(/\.desktop-bot-workspace__list-pane[^{]*\{[^}]*display:\s*none/);
        expect(css).toMatch(/\.desktop-bot-chat__chevron\s*\{[^}]*opacity:\s*0/);
        expect(css).toContain('.desktop-bot-chat__identity-btn:hover .desktop-bot-chat__chevron');
        expect(css).toContain('.desktop-bot-chat__identity-btn:focus-visible .desktop-bot-chat__chevron');
        expect(css).toMatch(/\.desktop-bot-workspace__row-menu\s*\{[^}]*position:\s*fixed/);
        expect(css).toMatch(/\.desktop-bot-workspace__more\s*\{[^}]*visibility:\s*hidden/);
        expect(css).toMatch(/prefers-reduced-motion:\s*reduce\)\s*\{[^@]*?\.desktop-bot-workspace__more\s*\{[^}]*transition:\s*none/);
        expect(css).toMatch(/\.desktop-bot-workspace__more\s*\{[^}]*margin:\s*0 6px 0 0/);
        expect(css).toMatch(/\.desktop-bot-workspace__row\.is-selected \.desktop-bot-workspace__more[^{]*\{[^}]*visibility:\s*visible/);
        expect(css).toMatch(/\.desktop-bot-workspace__row-menuitem\.is-danger\s*\{[^}]*var\(--theme-danger/);
        expect(css).toMatch(/\.bot-edit-dialog__input\s*\{[^}]*border-radius:\s*10px/);
        expect(css).toMatch(/\.bot-edit-dialog__notice\s*\{[^}]*var\(--theme-danger/);
        expect(css).toMatch(/\.desktop-bot-workspace__more\s*\{[^}]*width:\s*30px/);
        expect(css).toMatch(/\.desktop-bot-workspace__more\s*\{[^}]*height:\s*30px/);
        expect(css).toMatch(/\.desktop-bot-workspace__more\s*\{[^}]*padding:\s*0/);
        expect(css).toMatch(/\.desktop-bot-chat__identity-btn\s*\{[^}]*cursor:\s*grab/);
        expect(css).toMatch(/\.desktop-bot-chat__header\s*\{[^}]*touch-action:\s*none/);
        expect(css).toMatch(/\.desktop-bot-workspace\.is-identity-dragging iframe\s*\{[^}]*pointer-events:\s*none/);
        expect(css).toContain('--desktop-bot-gutter: 8%');
        expect(css).toMatch(/\.desktop-bot-chat__log-body\s*\{[^}]*display:\s*flex/);
        expect(css).toMatch(/\.desktop-bot-chat \.desktop-bot-chat__processing\s*\{[^}]*var\(--desktop-bot-gutter/);
        expect(css).toMatch(/\.desktop-bot-chat \.desktop-bot-chat__processing\s*\{[^}]*min\(720px/);
        expect(css).toMatch(/\.desktop-bot-chat__processing-label\s*\{[^}]*background-clip:\s*text/);
        expect(css).toMatch(/\.desktop-bot-chat__processing-label\s*\{[^}]*background-repeat:\s*repeat-x/);
        expect(css).toMatch(/@keyframes desktop-bot-processing-shimmer\s*\{\s*0%\s*\{\s*background-position:\s*100%\s*0;\s*\}\s*100%\s*\{\s*background-position:\s*0%\s*0;\s*\}/);
        expect(css).toMatch(/prefers-reduced-motion:\s*reduce\)\s*\{[\s\S]*?\.desktop-bot-chat__processing-label\s*\{[^}]*-webkit-text-fill-color:\s*currentColor/);
        expect(css).toMatch(/\.desktop-bot-chat__log\.is-following\s*\{[^}]*overflow-anchor:\s*none/);
        expect(css).toMatch(/\.desktop-bot-chat__entry--user\s*\{[^}]*align-self:\s*flex-end/);
        expect(css).toMatch(/\.desktop-bot-chat__bubble--user\s*\{[^}]*theme-primary/);
        expect(css).toMatch(/\.desktop-bot-chat__bubble--assistant\s*\{[^}]*var\(--theme-surface/);
        expect(css).toMatch(/\.desktop-bot-chat__action\s*\{[^}]*appearance:\s*none/);
        expect(css).toMatch(/\.desktop-bot-chat__bubble \+ \.desktop-bot-chat__action\s*,\s*\.desktop-bot-chat__bubble \+ \.desktop-bot-chat__secret\s*,\s*\.desktop-bot-chat__bubble \[data-testid="desktop-bot-take-computer"\]\s*\{[^}]*margin-top:\s*14px/);
        expect(css).toMatch(/\.desktop-bot-chat__shot-open\s*\{[^}]*appearance:\s*none/);
        expect(css).toMatch(/\.desktop-bot-chat__shot-open\s*\{[^}]*cursor:\s*zoom-in/);
        expect(css).toMatch(/\.desktop-bot-chat__shot\s*\{[^}]*max-width:\s*100%/);
        expect(css).toMatch(/\.desktop-bot-shot-preview\s*\{[^}]*position:\s*fixed/);
        expect(css).toMatch(/\.desktop-bot-shot-preview\s*\{[^}]*inset:\s*0/);
        expect(css).toMatch(/\.desktop-bot-shot-preview__close\s*\{[^}]*position:\s*fixed/);
        expect(css).toMatch(/\.desktop-bot-shot-preview__image\s*\{[^}]*cursor:\s*zoom-in/);
        expect(css).toMatch(/\.desktop-bot-shot-preview__image\.is-zoomed\s*\{[^}]*cursor:\s*zoom-out/);
        expect(css).toMatch(/\.desktop-bot-shot-preview\.is-zoomed\s*\{[^}]*align-items:\s*flex-start/);
        expect(css).toMatch(/\.desktop-bot-chat__shot\s*\{[^}]*max-height:\s*360px/);
        expect(css).toMatch(/\.desktop-bot-chat__entry--assistant:has\(\.desktop-bot-chat__shot\)\s*\{[^}]*width:\s*100%/);
        // Same pin for a mermaid figure: its svg is width:100% of the bubble,
        // and a shrink-wrapped column collapses it to the 300px default.
        expect(css).toMatch(/\.desktop-bot-chat__entry--assistant:has\(\.amd-figure\)\s*\{[^}]*width:\s*100%/);
        expect(css).toMatch(/\.desktop-bot-chat \.desktop-bot-chat__body li > p,[\s\S]*?\{[^}]*margin-top:\s*4px/);
        expect(css).toMatch(/\.desktop-bot-chat \.desktop-bot-chat__pre code\s*\{[^}]*background:\s*transparent/);
        expect(css).toContain('padding: 12px 16px 12px');
        expect(css).toContain('aspect-ratio: 1440 / 900');
        expect(css).toMatch(/\.desktop-bot-panel \.desktop-bot-stage:not\(\.is-fullscreen\)\s*\{[^}]*display:\s*block/);
        expect(css).toMatch(/\.desktop-bot-panel \.desktop-bot-stage:not\(\.is-fullscreen\)\s*\{[^}]*flex:\s*0\s+0\s+auto/);
        expect(css).toMatch(/\.desktop-bot-stage__bar p\s*\{[^}]*pointer-events:\s*auto/);
        expect(css).toMatch(/\.desktop-bot-stage__bar\s*\{[^}]*background:\s*none/);
        expect(css).toMatch(/\.desktop-bot-stage__bar button\s*\{[^}]*appearance:\s*none/);
        expect(css).toMatch(/\.desktop-bot-stage__bar button\s*\{[^}]*background-color:\s*#101828/);
        expect(css).toMatch(/\.desktop-bot-stage__bar button\s*\{[^}]*color:\s*#fff/);
        expect(css).toMatch(/\.desktop-bot-stage__bar button\s*\{[^}]*flex-shrink:\s*0/);
        expect(css).toMatch(/\.desktop-bot-stage\.is-fullscreen\.is-user:has\(\.desktop-bot-stage__bar-actions\)\s*\{[^}]*--desktop-bot-fit-reserve:\s*0px/);
        expect(css).not.toMatch(/\.desktop-bot-stage\.is-user\s*\{[^}]*--desktop-bot-fit-reserve:\s*0px/);
        expect(css).toMatch(/\.desktop-bot-stage__fit\s*\{[^}]*top:\s*6px/);
        expect(css).toMatch(/\.desktop-bot-stage__fit\s*\{[^}]*right:\s*6px/);
        expect(css).toMatch(/\.desktop-bot-panel__toolbar\s*\{[^}]*position:\s*absolute/);
        expect(css).toMatch(/\.desktop-bot-panel__close\s*\{[^}]*padding:\s*0/);
        expect(narrow).toMatch(/\.desktop-bot-panel__who\s*\{[^}]*padding-inline:/);
    });

    it('starts the bot list at five sixths of the old width and resizes it from the divider', () => {
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const workspace = screen.getByTestId('desktop-bot-workspace');
        const handle = screen.getByTestId('desktop-bot-list-resize');
        expect(handle.getAttribute('role')).toBe('separator');
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('300px');

        fireEvent.pointerDown(handle, { button: 0, clientX: 300, pointerId: 1 });
        fireEvent.pointerMove(handle, { clientX: 372, pointerId: 1 });
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('372px');
        fireEvent.pointerUp(handle, { clientX: 372, pointerId: 1 });
        expect(localStorage.getItem('maclaw.desktopBotListWidth.v1')).toBe('372');

        fireEvent.pointerDown(handle, { button: 0, clientX: 372, pointerId: 2 });
        fireEvent.pointerMove(handle, { clientX: 900, pointerId: 2 });
        fireEvent.pointerUp(handle, { clientX: 900, pointerId: 2 });
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('480px');

        fireEvent.keyDown(handle, { key: 'ArrowLeft' });
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('464px');
        fireEvent.keyDown(handle, { key: 'Home' });
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('240px');
        fireEvent.keyDown(handle, { key: 'End' });
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('480px');
        fireEvent.doubleClick(handle);
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('300px');
        expect(localStorage.getItem('maclaw.desktopBotListWidth.v1')).toBe('300');
    });

    it('restores a saved bot list width and ignores a value outside the drag range', () => {
        localStorage.setItem('maclaw.desktopBotListWidth.v1', '900');
        const wide = renderBots(<DesktopBotWorkspace lang="en" userId="alice" />);
        expect(screen.getByTestId('desktop-bot-workspace').style.getPropertyValue('--desktop-bot-list-width')).toBe('480px');
        wide.unmount();

        localStorage.setItem('maclaw.desktopBotListWidth.v1', 'nope');
        renderBots(<DesktopBotWorkspace lang="en" userId="alice" />);
        expect(screen.getByTestId('desktop-bot-workspace').style.getPropertyValue('--desktop-bot-list-width')).toBe('300px');
    });

    it('tracks the divider in layout pixels when the shell is scaled', () => {
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const workspace = screen.getByTestId('desktop-bot-workspace');
        const handle = screen.getByTestId('desktop-bot-list-resize');
        Object.defineProperty(workspace, 'clientWidth', { configurable: true, value: 1000 });
        vi.spyOn(workspace, 'getBoundingClientRect').mockReturnValue({
            x: 0, y: 0, top: 0, left: 0, right: 500, bottom: 100, width: 500, height: 100, toJSON() { return {}; },
        });
        fireEvent.pointerDown(handle, { button: 0, clientX: 150, pointerId: 1 });
        fireEvent.pointerMove(handle, { clientX: 190, pointerId: 1 });
        expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('380px');
    });

    it('keeps a saved list width when the profile panel only clamps the column', async () => {
        localStorage.setItem('maclaw.desktopBotListWidth.v1', '480');
        const original = window.matchMedia;
        window.matchMedia = vi.fn((query: string) => ({
            matches: query.includes('1181'),
            media: query,
            onchange: null,
            addListener: () => {},
            removeListener: () => {},
            addEventListener: () => {},
            removeEventListener: () => {},
            dispatchEvent: () => false,
        })) as unknown as typeof window.matchMedia;
        try {
            listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst', created_at: '2026-01-01T00:00:00Z' }]);
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            const workspace = screen.getByTestId('desktop-bot-workspace');
            Object.defineProperty(workspace, 'clientWidth', { configurable: true, value: 1000 });
            fireEvent.click(await screen.findByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('280px');
            const handle = screen.getByTestId('desktop-bot-list-resize');
            fireEvent.pointerDown(handle, { button: 0, clientX: 280, pointerId: 1 });
            fireEvent.pointerUp(handle, { clientX: 280, pointerId: 1 });
            expect(localStorage.getItem('maclaw.desktopBotListWidth.v1')).toBe('480');
            expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('280px');
            fireEvent.keyDown(handle, { key: 'ArrowRight' });
            expect(localStorage.getItem('maclaw.desktopBotListWidth.v1')).toBe('480');
            expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('280px');
            fireEvent.keyDown(handle, { key: 'ArrowLeft' });
            expect(workspace.style.getPropertyValue('--desktop-bot-list-width')).toBe('264px');
            expect(localStorage.getItem('maclaw.desktopBotListWidth.v1')).toBe('264');
        } finally {
            window.matchMedia = original;
        }
    });

    it('registers the top-header rooms entry while a bot is selected and revokes it on unmount', async () => {
        collabFeatures.mockResolvedValue({ assignments: false, peer_review: false, say: false, rooms: true });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst', created_at: '2026-01-01T00:00:00Z' }]);
        const { unmount } = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        try {
            // Nothing selected yet: the header must not offer the rooms entry.
            await waitFor(() => expect(collabFeatures).toHaveBeenCalled());
            expect(currentDesktopBotRoomsVisible()).toBe(false);
            fireEvent.click(await screen.findByText('值班'));
            await waitFor(() => expect(currentDesktopBotRoomsVisible()).toBe(true));
        } finally {
            unmount();
        }
        // Unmount revokes the registration so other tabs never inherit it.
        expect(currentDesktopBotRoomsVisible()).toBe(false);
    });

    it('drags the identity chip, remembers the place, and a plain click still opens the desktop', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst', created_at: '2026-01-01T00:00:00Z' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const chat = screen.getByTestId('desktop-bot-chat');
        const header = screen.getByTestId('desktop-bot-identity');
        const button = screen.getByTestId('desktop-bot-open-desktop');
        // The bug-report control moved to the app top header (bots tab);
        // the floating identity chip no longer carries one.
        expect(screen.queryByTestId('task-bug-report-btn')).toBeNull();
        Object.defineProperty(chat, 'clientWidth', { configurable: true, value: 800 });
        Object.defineProperty(chat, 'clientHeight', { configurable: true, value: 600 });
        Object.defineProperty(header, 'offsetWidth', { configurable: true, value: 160 });
        Object.defineProperty(header, 'offsetHeight', { configurable: true, value: 48 });
        const box = (left: number, top: number, width: number, height: number) => ({
            x: left, y: top, left, top, right: left + width, bottom: top + height, width, height, toJSON() { return {}; },
        });
        vi.spyOn(chat, 'getBoundingClientRect').mockReturnValue(box(0, 0, 800, 600));
        vi.spyOn(header, 'getBoundingClientRect').mockReturnValue(box(320, 10, 160, 48));

        fireEvent.pointerDown(button, { button: 0, clientX: 400, clientY: 30, pointerId: 1 });
        expect(screen.getByTestId('desktop-bot-workspace').className).toContain('is-identity-dragging');
        fireEvent.pointerMove(button, { clientX: 402, clientY: 31, pointerId: 1 });
        fireEvent.pointerUp(button, { clientX: 402, clientY: 31, pointerId: 1 });
        expect(screen.getByTestId('desktop-bot-workspace').className).not.toContain('is-identity-dragging');
        fireEvent.click(button);
        expect(screen.getByTestId('desktop-bot-panel')).toBeTruthy();
        expect(localStorage.getItem('maclaw.desktopBotIdentityPos.v1')).toBeNull();
        fireEvent.click(button);
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();

        fireEvent.pointerDown(button, { button: 0, clientX: 400, clientY: 30, pointerId: 3 });
        fireEvent.pointerMove(button, { clientX: 500, clientY: 70, pointerId: 3 });
        expect(header.style.left).toBe('420px');
        expect(header.style.top).toBe('50px');
        expect(screen.getByTestId('desktop-bot-workspace').className).toContain('is-identity-dragging');
        fireEvent.pointerUp(button, { clientX: 500, clientY: 70, pointerId: 3 });
        fireEvent.click(button);
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        const saved = JSON.parse(localStorage.getItem('maclaw.desktopBotIdentityPos.v1') || '{}') as { nx: number; ny: number };
        expect(saved.nx).toBeCloseTo((420 - 8) / 624);
        expect(saved.ny).toBeCloseTo((50 - 8) / 536);

        vi.spyOn(header, 'getBoundingClientRect').mockReturnValue(box(420, 50, 160, 48));
        fireEvent.pointerDown(button, { button: 0, clientX: 500, clientY: 70, pointerId: 4 });
        fireEvent.pointerMove(button, { clientX: 1500, clientY: 1200, pointerId: 4 });
        expect(header.style.left).toBe('632px');
        expect(header.style.top).toBe('544px');
        fireEvent.pointerUp(button, { clientX: 1500, clientY: 1200, pointerId: 4 });

        const form = chat.querySelector('.desktop-bot-chat__form');
        if (!(form instanceof HTMLElement)) throw new Error('composer missing');
        const formBox = vi.spyOn(form, 'getBoundingClientRect').mockReturnValue(box(64, 400, 672, 72));
        vi.spyOn(header, 'getBoundingClientRect').mockReturnValue(box(632, 544, 160, 48));
        fireEvent.pointerDown(button, { button: 0, clientX: 700, clientY: 560, pointerId: 5 });
        fireEvent.pointerMove(button, { clientX: 700, clientY: 900, pointerId: 5 });
        expect(header.style.left).toBe('632px');
        expect(header.style.top).toBe('344px');
        fireEvent.pointerUp(button, { clientX: 700, clientY: 900, pointerId: 5 });
        fireEvent.click(button);
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });

        // The send box starts above the chip. The drag still cannot cover it.
        formBox.mockReturnValue(box(64, 30, 672, 140));
        vi.spyOn(header, 'getBoundingClientRect').mockReturnValue(box(632, 344, 160, 48));
        fireEvent.pointerDown(button, { button: 0, clientX: 700, clientY: 360, pointerId: 6 });
        fireEvent.pointerMove(button, { clientX: 700, clientY: 900, pointerId: 6 });
        expect(header.style.left).toBe('632px');
        expect(header.style.top).toBe('8px');
        fireEvent.pointerUp(button, { clientX: 700, clientY: 900, pointerId: 6 });

        const kept = localStorage.getItem('maclaw.desktopBotIdentityPos.v1');
        fireEvent.doubleClick(button);
        expect(localStorage.getItem('maclaw.desktopBotIdentityPos.v1')).toBe(kept);
        expect(header.className).toContain('is-placed');
        fireEvent.click(button);
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
        fireEvent.click(button);
        expect(screen.getByTestId('desktop-bot-panel')).toBeTruthy();

        vi.spyOn(header, 'getBoundingClientRect').mockReturnValue(box(8, 8, 160, 48));
        fireEvent.pointerDown(button, { button: 0, clientX: 40, clientY: 20, pointerId: 7 });
        fireEvent.pointerMove(button, { clientX: 80, clientY: 80, pointerId: 7 });
        fireEvent.pointerCancel(button, { clientX: 80, clientY: 80, pointerId: 7 });
        fireEvent.click(button);
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
    });

    it('drags the identity chip in layout pixels when the shell is scaled', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst', created_at: '2026-01-01T00:00:00Z' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        const chat = screen.getByTestId('desktop-bot-chat');
        const header = screen.getByTestId('desktop-bot-identity');
        const button = screen.getByTestId('desktop-bot-open-desktop');
        Object.defineProperty(chat, 'clientWidth', { configurable: true, value: 800 });
        Object.defineProperty(chat, 'clientHeight', { configurable: true, value: 600 });
        Object.defineProperty(header, 'offsetWidth', { configurable: true, value: 160 });
        Object.defineProperty(header, 'offsetHeight', { configurable: true, value: 48 });
        const box = (left: number, top: number, width: number, height: number) => ({
            x: left, y: top, left, top, right: left + width, bottom: top + height, width, height, toJSON() { return {}; },
        });
        vi.spyOn(chat, 'getBoundingClientRect').mockReturnValue(box(0, 0, 400, 300));
        vi.spyOn(header, 'getBoundingClientRect').mockReturnValue(box(160, 5, 80, 24));
        fireEvent.pointerDown(button, { button: 0, clientX: 200, clientY: 20, pointerId: 1 });
        fireEvent.pointerMove(button, { clientX: 250, clientY: 40, pointerId: 1 });
        expect(header.style.left).toBe('420px');
        expect(header.style.top).toBe('50px');
    });

    it('restores a saved identity place and ignores a place that cannot be read', async () => {
        const clientWidth = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(800);
        const clientHeight = vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(600);
        const offsetWidth = vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(160);
        const offsetHeight = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(48);
        try {
            localStorage.setItem('maclaw.desktopBotIdentityPos.v1', JSON.stringify({ nx: 0, ny: 1 }));
            listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst', created_at: '2026-01-01T00:00:00Z' }]);
            const placed = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            fireEvent.click(await screen.findByText('值班'));
            const header = screen.getByTestId('desktop-bot-identity');
            expect(header.style.left).toBe('8px');
            expect(header.style.top).toBe('544px');
            expect(header.className).toContain('is-placed');
            placed.unmount();

            localStorage.setItem('maclaw.desktopBotIdentityPos.v1', '{');
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            fireEvent.click(await screen.findByText('值班'));
            expect(screen.getByTestId('desktop-bot-identity').style.left).toBe('');
        } finally {
            clientWidth.mockRestore();
            clientHeight.mockRestore();
            offsetWidth.mockRestore();
            offsetHeight.mockRestore();
        }
    });

    it('remembers typed commands for this account and does not touch the assistant history', async () => {
        localStorage.setItem('ai-assistant-prompt-history', JSON.stringify(['助手里的一句']));
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' },
            { id: 'bot_2', title: '日报', description: '早上', instance_id: 'inst_2' },
        ]);
        sendTask.mockImplementation(async (botId: string) => ({
            request_id: `desktop-bot-${botId}`,
            deferred: true,
            session_key: `alice:${botId}`,
        }));
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '再截一张桌面' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        const box = screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement;
        await waitFor(() => expect(box.value).toBe(''));
        fireEvent.keyDown(box, { key: 'ArrowUp' });
        await waitFor(() => expect(box.value).toBe('再截一张桌面'));
        box.setSelectionRange(box.value.length, box.value.length);
        fireEvent.keyDown(box, { key: 'ArrowUp' });
        await waitFor(() => expect(box.value).toBe('打开示例网站'));

        const stored = JSON.parse(localStorage.getItem('maclaw.desktopBotInputHistory.v1') || '{}') as { alice?: string[] };
        expect(stored.alice).toEqual(['打开示例网站', '再截一张桌面']);
        expect(JSON.parse(localStorage.getItem('ai-assistant-prompt-history') || '[]')).toEqual(['助手里的一句']);

        fireEvent.click(screen.getByText('日报'));
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '' } });
        const other = screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement;
        other.setSelectionRange(0, 0);
        fireEvent.keyDown(other, { key: 'ArrowUp' });
        await waitFor(() => expect(other.value).toBe('再截一张桌面'));

        view.rerender(<DialogProvider><DesktopBotWorkspace lang="zh-Hans" userId="bob" /></DialogProvider>);
        fireEvent.click(await screen.findByText('值班'));
        const bobBox = screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement;
        fireEvent.change(bobBox, { target: { value: '' } });
        bobBox.setSelectionRange(0, 0);
        fireEvent.keyDown(bobBox, { key: 'ArrowUp' });
        expect(bobBox.value).toBe('');
        expect(screen.queryByTestId('desktop-bot-input-history')).toBeNull();
    });

    it('follows the chat tail when the transcript grows and stays put after a scroll up', async () => {
        let height = 480;
        const tops = new WeakMap<HTMLElement, number>();
        const scrollHeight = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (this: HTMLElement) {
            return this.dataset?.testid === 'desktop-bot-log' ? height : 0;
        });
        const clientHeight = vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(function (this: HTMLElement) {
            return this.dataset?.testid === 'desktop-bot-log' ? 120 : 0;
        });
        const ownedScrollTop = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollTop');
        Object.defineProperty(HTMLElement.prototype, 'scrollTop', {
            configurable: true,
            get() { return tops.get(this) || 0; },
            set(value: number) { tops.set(this, value); },
        });
        const callbacks: ResizeObserverCallback[] = [];
        class FakeResizeObserver {
            private cb: ResizeObserverCallback;
            constructor(cb: ResizeObserverCallback) {
                this.cb = cb;
                callbacks.push(cb);
            }
            observe() { /* size changes are fired by the test */ }
            unobserve() { /* no per-element tracking */ }
            disconnect() { /* observe() after disconnect still notifies */ }
        }
        vi.stubGlobal('ResizeObserver', FakeResizeObserver);
        const fireResize = () => {
            for (const cb of [...callbacks]) cb([], {} as ResizeObserver);
        };
        const flushFrame = () => act(async () => {
            await new Promise<void>(resolve => requestAnimationFrame(() => resolve()));
        });
        try {
            localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
                alice: {
                    bot_1: [
                        { id: 'm1', role: 'user', content: '早' },
                        { id: 'm2', role: 'assistant', content: '在。' },
                    ],
                },
            }));
            listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst' }]);
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            fireEvent.click(await screen.findByText('值班'));
            expect(await screen.findByText('在。')).toBeTruthy();
            const log = screen.getByTestId('desktop-bot-log');
            await flushFrame();
            expect(log.scrollTop).toBe(480 - 120);
            expect(log.className).toContain('is-following');

            fireEvent.pointerDown(log);
            height = 640;
            await act(async () => { fireResize(); });
            await flushFrame();
            expect(log.scrollTop).toBe(640 - 120);

            tops.set(log, 0);
            fireEvent.scroll(log);
            expect(log.className).not.toContain('is-following');
            height = 900;
            await act(async () => { fireResize(); });
            await flushFrame();
            expect(log.scrollTop).toBe(0);

            tops.set(log, 900 - 120);
            fireEvent.scroll(log);
            expect(log.className).toContain('is-following');
            height = 1000;
            await act(async () => { fireResize(); });
            await flushFrame();
            expect(log.scrollTop).toBe(1000 - 120);

            tops.set(log, 0);
            fireEvent.scroll(log);
            fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '再看一眼' } });
            fireEvent.click(screen.getByTestId('desktop-bot-send'));
            expect(await screen.findByText('再看一眼')).toBeTruthy();
            await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
            await flushFrame();
            expect(log.scrollTop).toBe(1000 - 120);
        } finally {
            scrollHeight.mockRestore();
            clientHeight.mockRestore();
            if (ownedScrollTop) Object.defineProperty(HTMLElement.prototype, 'scrollTop', ownedScrollTop);
            else delete (HTMLElement.prototype as { scrollTop?: number }).scrollTop;
            vi.unstubAllGlobals();
        }
    });

    it('marks the open bot seen when this window is in front, including while the desktop frame has the keyboard', async () => {
        const hasFocus = document.hasFocus.bind(document);
        const visibility = Object.getOwnPropertyDescriptor(document, 'visibilityState');
        document.hasFocus = () => false;
        try {
            adoptExistingBotReplies();
            appendDesktopBotReport('alice', 'bot_1', { content: '你好！很高兴见到你。', failed: false, requestId: 'desktop-bot-sched-seen' });
            expect(unreadBotReplyCount('alice')).toBe(1);
            listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            fireEvent.click(await screen.findByText('值班'));
            expect(unreadBotReplyCount('alice')).toBe(1);

            await act(async () => { window.dispatchEvent(new Event('focus')); });
            expect(unreadBotReplyCount('alice')).toBe(0);
            appendDesktopBotReport('alice', 'bot_1', { content: '第二句问候。', failed: false, requestId: 'desktop-bot-sched-seen-2' });
            expect(unreadBotReplyCount('alice')).toBe(0);

            await act(async () => { window.dispatchEvent(new Event('blur')); });
            appendDesktopBotReport('alice', 'bot_1', { content: '窗口到了后面。', failed: false, requestId: 'desktop-bot-sched-seen-3' });
            expect(unreadBotReplyCount('alice')).toBe(1);

            Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
            await act(async () => { window.dispatchEvent(new Event('focus')); });
            expect(unreadBotReplyCount('alice')).toBe(1);

            Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
            await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
            expect(unreadBotReplyCount('alice')).toBe(0);
        } finally {
            document.hasFocus = hasFocus;
            setBotWindowForeground(false);
            if (visibility) Object.defineProperty(document, 'visibilityState', visibility);
            else Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
        }
    });

    it('puts the model entry in the header, to the right of 新建', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '', instance_id: '' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const create = await screen.findByTestId('desktop-bot-create');
        const model = screen.getByTestId('desktop-bot-llm');
        expect(model.compareDocumentPosition(create) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-custom-model')).toBeNull();
    });

    it('sends the whole provider route when a bot owner picks one', async () => {
        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [
                { name: '空的', url: 'https://empty.example/v1', key: '', model: 'x' },
                { name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', key: 'sk-qwen', model: 'qwen-max', protocol: 'openai', wire_api: '' },
            ],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-llm-mode-custom'));
        // The provider carries its own model, so the common case needs no typing.
        expect(within(dialog).getByTestId('bot-role-foreground-model')).toHaveProperty('value', 'qwen-max');
        fireEvent.click(within(dialog).getByTestId('bot-llm-save'));
        const qwen = {
            name: 'Qwen',
            url: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
            key: 'sk-qwen',
            model: 'qwen-max',
            protocol: 'openai',
            wire_api: '',
        };
        await waitFor(() => expect(saveBotLLM).toHaveBeenCalledWith({
            mode: 'custom',
            ...qwen,
            roles: {
                foreground: qwen,
                background: qwen,
                computer_use: qwen,
                grounder: { unused: true },
                // The decision role follows the foreground model until the
                // owner picks one, so an untouched decision row saves as
                // "inherit" rather than pinning a model.
                decision: { inherit: true },
            },
        }));
        await waitFor(() => expect(screen.queryByTestId('bot-llm-dialog')).toBeNull());
    });

    // The model is picked, not typed: the dropdown is seeded from the provider's
    // cached models and refreshed from the service, and the saved model stays
    // selectable even when the provider default has since moved on.
    it('offers the provider models as a dropdown, saved model included', async () => {
        getBotLLM.mockResolvedValue({ mode: 'custom', name: 'Qwen', model: 'qwen-turbo', key_set: true });
        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [{
                name: 'Qwen',
                url: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
                key: 'sk-qwen',
                model: 'qwen-max',
                protocol: 'openai',
                models: ['qwen-plus'],
            }],
        });
        fetchProviderModels.mockResolvedValue([{ id: 'qwen3-max' }, { id: 'qwen-plus' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        const model = within(dialog).getByTestId('bot-role-foreground-model') as HTMLSelectElement;
        expect(model.tagName).toBe('SELECT');
        // Saved model first, then the live catalog, cached models merged in.
        await waitFor(() => expect(Array.from(model.options).map(o => o.value)).toEqual(['qwen-turbo', 'qwen3-max', 'qwen-plus']));
        fireEvent.change(model, { target: { value: 'qwen3-max' } });
        fireEvent.click(within(dialog).getByTestId('bot-llm-save'));
        await waitFor(() => expect(saveBotLLM).toHaveBeenCalledWith(expect.objectContaining({
            mode: 'custom',
            model: 'qwen3-max',
            roles: expect.objectContaining({
                foreground: expect.objectContaining({ model: 'qwen3-max' }),
                background: expect.objectContaining({ model: 'qwen-turbo' }),
            }),
        })));
    });

    // The dropdown must never flash "no models" while the service is still
    // answering: the first frame is seeded from the provider itself, with the
    // loading hint standing in until the live catalog lands.
    it('seeds the dropdown and says it is loading before the service answers', async () => {
        fetchProviderModels.mockReturnValue(new Promise(() => { /* never settles */ }));
        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [{
                name: 'Qwen',
                url: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
                key: 'sk-qwen',
                model: 'qwen-max',
                protocol: 'openai',
                models: ['qwen-plus'],
            }],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-llm-mode-custom'));
        const model = within(dialog).getByTestId('bot-role-foreground-model') as HTMLSelectElement;
        expect(Array.from(model.options).map(o => o.value)).toEqual(['qwen-max', 'qwen-plus']);
        expect(model).toHaveProperty('value', 'qwen-max');
        expect(within(dialog).getAllByText('正在获取模型列表…').length).toBeGreaterThan(0);
        expect(within(dialog).queryByText('这个服务商暂时没有可选模型。')).toBeNull();
    });

    // Switching provider re-points the model at the new provider's own list in
    // the same commit: the two selects never disagree, and a model picked for
    // the previous provider is not carried over.
    it('re-points the model at the new provider instead of carrying the old pick', async () => {
        fetchProviderModels.mockResolvedValue([]);
        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [
                { name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', key: 'sk-qwen', model: 'qwen-max', protocol: 'openai' },
                { name: 'DeepSeek', url: 'https://api.deepseek.com/v1', key: 'sk-ds', model: 'deepseek-chat', protocol: 'openai' },
            ],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-llm-mode-custom'));
        const provider = within(dialog).getByTestId('bot-role-foreground-provider') as HTMLSelectElement;
        const model = within(dialog).getByTestId('bot-role-foreground-model') as HTMLSelectElement;
        expect(model).toHaveProperty('value', 'qwen-max');
        fireEvent.change(provider, { target: { value: 'DeepSeek' } });
        expect(model).toHaveProperty('value', 'deepseek-chat');
        expect(within(dialog).getByTestId('bot-role-background-model')).toHaveProperty('value', 'qwen-max');
        fireEvent.click(within(dialog).getByTestId('bot-llm-save'));
        await waitFor(() => expect(saveBotLLM).toHaveBeenCalledWith(expect.objectContaining({
            mode: 'custom',
            name: 'DeepSeek',
            model: 'deepseek-chat',
            roles: expect.objectContaining({
                foreground: expect.objectContaining({ name: 'DeepSeek', model: 'deepseek-chat' }),
                background: expect.objectContaining({ name: 'Qwen', model: 'qwen-max' }),
            }),
        })));
    });

    // A provider with no model anywhere still lets the owner save: the list
    // shows the reason instead of a blank box that fails validation.
    it('says so when the provider exposes no models to pick', async () => {        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [{ name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', key: 'sk-qwen', model: '', protocol: 'openai' }],
        });
        fetchProviderModels.mockResolvedValue([]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-llm-mode-custom'));
        expect((await within(dialog).findAllByText('这个服务商暂时没有可选模型。')).length).toBeGreaterThan(0);
        expect(within(dialog).getByTestId('bot-llm-save')).toHaveProperty('disabled', true);
    });

    // Hub-resolved providers are served by the service, not by a public models
    // endpoint; their saved model stays selectable without a fetch.
    it('keeps the saved hub model selectable without calling the models endpoint', async () => {
        getBotLLM.mockResolvedValue({ mode: 'custom', name: 'Hub 线路', model: 'hub-alias-1', key_set: true });
        listProviders.mockResolvedValue({
            current: 'Hub 线路',
            providers: [{ name: 'Hub 线路', url: 'https://hub.example/v1', key: 'hub-key', model: 'hub-alias-1', protocol: 'openai', is_hub_service: true }],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        const model = within(dialog).getByTestId('bot-role-foreground-model') as HTMLSelectElement;
        // The official service publishes capability bands instead of a
        // model catalog, so the bands are synthesized for the picker. The
        // saved alias stays in the list.
        await waitFor(() => expect(Array.from(model.options).map(o => o.value)).toEqual(['auto', 'official-low', 'official-mid', 'official-high', 'hub-alias-1']));
        expect(fetchProviderModels).not.toHaveBeenCalled();
    });

    // What "默认" restores is whatever the service resolves this owner right now,
    // so the request must carry nothing else — no remembered provider or model
    // to fall back to, whether the default comes from the system or an admin.
    it('asks for plain default when the owner leaves their own model behind', async () => {
        getBotLLM.mockResolvedValue({ mode: 'custom', name: 'Qwen', model: 'qwen-max', key_set: true });
        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [{ name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', key: 'sk-qwen', model: 'qwen-max', protocol: 'openai' }],
        });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        await waitFor(() => expect(within(dialog).getByTestId('bot-llm-mode-custom')).toHaveProperty('checked', true));
        expect(within(dialog).getByTestId('bot-role-foreground-model')).toHaveProperty('value', 'qwen-max');
        fireEvent.click(within(dialog).getByTestId('bot-llm-mode-default'));
        fireEvent.click(within(dialog).getByTestId('bot-llm-save'));
        await waitFor(() => expect(saveBotLLM).toHaveBeenCalledWith({ mode: 'default' }));
        await waitFor(() => expect(screen.queryByTestId('bot-llm-dialog')).toBeNull());
    });

    it('keeps the dialog open and shows why when the hub refuses a provider', async () => {
        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [{ name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', key: 'sk-qwen', model: 'qwen-max' }],
        });
        saveBotLLM.mockRejectedValue(new Error('服务商名已被占用'));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-llm-mode-custom'));
        fireEvent.click(within(dialog).getByTestId('bot-llm-save'));
        expect(await within(dialog).findByText('服务商名已被占用')).toBeTruthy();
        expect(screen.queryByTestId('bot-llm-dialog')).not.toBeNull();
    });

    // The hub keeps the choice even when it cannot reach MaClawSrv at that
    // moment. Closing would look like nothing happened, so the dialog repeats
    // the reason instead of pretending the change landed everywhere.
    it('says so when the choice was stored but reached no bot yet', async () => {
        listProviders.mockResolvedValue({
            current: 'Qwen',
            providers: [{ name: 'Qwen', url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', key: 'sk-qwen', model: 'qwen-max' }],
        });
        saveBotLLM.mockResolvedValue({ mode: 'custom', name: 'Qwen', model: 'qwen-max', key_set: true, warning: '这台云服务器暂时连不上，下次打开 bot 时会带上。' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        const dialog = await screen.findByTestId('bot-llm-dialog');
        fireEvent.click(within(dialog).getByTestId('bot-llm-mode-custom'));
        fireEvent.click(within(dialog).getByTestId('bot-llm-save'));
        expect(await within(dialog).findByText('这台云服务器暂时连不上，下次打开 bot 时会带上。')).toBeTruthy();
        expect(screen.queryByTestId('bot-llm-dialog')).not.toBeNull();
        expect(screen.getByTestId('desktop-bot-custom-model').getAttribute('aria-label')).toBe('正在使用自定义模型：Qwen · qwen-max');
    });
    it('upgrades a queued supplement receipt when the run reports the outcome', () => {
        saveBotMessages('alice', 'bot_1', [
            { id: 'm-task', role: 'assistant', content: '正在打开订单页面', pending: false },
            { id: 'm-sup', role: 'assistant', content: '已收到，会在当前任务的下一步生效。', ack: true, understood: true, supplementId: 'sup-1', supplementRunId: 'run-42' },
        ]);
        handleDesktopBotSupplementState({
            bot_id: 'bot_1',
            session_key: 'alice:bot_1',
            run_id: 'run-42',
            items: [{ id: 'sup-1', state: 'missed', content: '只要前5条' }],
        });
        const sup = messagesForBot('alice', 'bot_1').find(item => item.id === 'm-sup');
        expect(sup?.supplementOutcome).toBe('missed');
        expect(sup?.failed).toBe(true);
        expect(sup?.content).toBe('任务已结束，这条补充没能生效。');
        expect(sup?.noReading?.text).toBe('只要前5条');
        expect(sup?.noReading?.kind).toBe('unrouted');
        // The task bubble next to it is untouched.
        expect(messagesForBot('alice', 'bot_1').find(item => item.id === 'm-task')?.content).toBe('正在打开订单页面');
    });

    it('marks an applied supplement without parking anything', () => {
        saveBotMessages('alice', 'bot_1', [
            { id: 'm-sup', role: 'assistant', content: '已收到，会在当前任务的下一步生效。', ack: true, supplementId: 'sup-9', supplementRunId: 'run-9' },
        ]);
        applySupplementOutcomes('alice', 'bot_1', 'run-9', [{ id: 'sup-9', state: 'applied' }]);
        const sup = messagesForBot('alice', 'bot_1').find(item => item.id === 'm-sup');
        expect(sup?.supplementOutcome).toBe('applied');
        // The bot's own line stays; only the outcome is marked.
        expect(sup?.content).toBe('已收到，会在当前任务的下一步生效。');
        expect(sup?.failed).toBeUndefined();
        expect(sup?.noReading).toBeUndefined();
    });

    it('renders with Hub reconnecting, offline, or answering nothing', async () => {
        for (const state of [{ state: 'connecting', next_retry_ms: 3000 }, { state: 'offline' }, null]) {
            hubLink.mockResolvedValue(state as Record<string, unknown> | null);
            const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            expect(await screen.findByTestId('desktop-bot-workspace')).toBeTruthy();
            if (state?.state === 'connecting') expect(await screen.findByTestId('desktop-bot-hub-link')).toBeTruthy();
            if (!state) expect(screen.queryByTestId('desktop-bot-hub-link')).toBeNull();
            view.unmount();
        }
    });

    it('renders with an empty bot list and odd stored messages', async () => {
        listBots.mockResolvedValue(null as unknown as never);
        saveBotMessages('alice', 'bot_1', [
            { id: 'odd-1', role: 'assistant', content: '' },
            { id: 'odd-2', role: 'user', content: undefined as unknown as string },
            { id: 'odd-3', role: 'assistant', content: 'x', pending: true, requestId: 'gone' },
        ]);
        renderBots(<DesktopBotWorkspace lang="en" userId="alice" />);
        expect(await screen.findByTestId('desktop-bot-workspace')).toBeTruthy();
    });


    it('starts a second job beside the one already running when the bot is under its cap', async () => {
        listBotTasks.mockResolvedValue([{ run_id: 'run-1', bot_id: 'bot_1', status: 'running', task: '早报' }]);
        sendTask.mockResolvedValue({ request_id: 'req-parallel', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(screen.getByTestId('desktop-bot-create'));
        fireEvent.click(await screen.findByTestId('bot-edit-save'));
        expect(await screen.findByTestId('desktop-bot-command')).toBeTruthy();
        act(() => {
            responseListeners.byEvent['desktop-bot-busy']?.({ bot_id: 'bot_1', owner_id: 'alice', run_driving: true });
        });
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(1));
        expect(screen.queryByText('好，这个等手上的做完我就做。')).toBeNull();
    });



    it('never rewrites a receipt that already has its terminal answer', () => {
        saveBotMessages('alice', 'bot_1', [
            { id: 'm-sup', role: 'assistant', content: '补充已生效。', ack: true, supplementId: 'sup-2', supplementRunId: 'run-2', supplementOutcome: 'applied' },
        ]);
        applySupplementOutcomes('alice', 'bot_1', 'run-2', [{ id: 'sup-2', state: 'missed', content: '原文' }]);
        const sup = messagesForBot('alice', 'bot_1').find(item => item.id === 'm-sup');
        expect(sup?.supplementOutcome).toBe('applied');
        expect(sup?.content).toBe('补充已生效。');
    });


    it('replaces the working line with the step the desktop is actually in', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: 'Bot 1', description: '共用桌面', instance_id: 'inst_1' }]);
        understandTask.mockResolvedValue({ told: '', instruction: '打开示例网站', pace: 'direct' });
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-activity', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 1'));
        fireEvent.change(await screen.findByTestId('desktop-bot-command'), { target: { value: '打开示例网站' } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在一点点推进'));
        const emit = (payload: unknown) => {
            act(() => {
                responseListeners.byEvent['desktop-bot-activity']?.(payload);
            });
        };
        emit({ bot_id: 'bot_1', activity: '正在输入' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在输入');
        emit({ bot_id: 'bot_2', activity: '正在点击' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在输入');
        emit({ bot_id: 'bot_1', activity: '正在输入 hello' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在输入');
        emit({ bot_id: 'bot_1', activity: '正在处理' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在输入');
        emit(JSON.stringify({ bot_id: 'bot_1', activity: '正在点击' }));
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在点击');
        emit({ bot_id: 'bot_1', activity: '' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在一点点推进');
        emit({ bot_id: 'bot_1', run_id: 'run_a', activity: '正在编辑' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在编辑');
        emit({ bot_id: 'bot_1', run_id: 'run_b', activity: '' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在编辑');
        emit({ bot_id: 'bot_1', run_id: 'run_a', activity: '' });
        expect(screen.getByTestId('desktop-bot-processing').textContent).toBe('正在一点点推进');
    });

    it('marks exactly one primary bot and moves the mark from the details tab', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        setPrimary.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: false },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: true },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        expect(await screen.findByTestId('desktop-bot-primary-bot_1')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-primary-bot_6')).toBeNull();
        expect(screen.getByTestId('desktop-bot-primary-bot_1').textContent).toBe('主');
        fireEvent.click(screen.getByText('值班'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const current = screen.getByTestId('desktop-bot-set-primary');
        expect(current.textContent).toBe('已是主 MBot');
        expect(current.hasAttribute('disabled')).toBe(true);
        openBotRowMenu('bot_1');
        expect(screen.getByTestId('desktop-bot-edit-bot_1')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        fireEvent.click(screen.getByText('Bot 6'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const next = screen.getByTestId('desktop-bot-set-primary');
        expect(next.textContent).toBe('设为主 MBot');
        expect(next.hasAttribute('disabled')).toBe(false);
        fireEvent.click(next);
        await waitFor(() => expect(setPrimary).toHaveBeenCalledWith('bot_6'));
        expect(await screen.findByTestId('desktop-bot-primary-bot_6')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-primary-bot_1')).toBeNull();
        expect(screen.getByTestId('desktop-bot-set-primary').textContent).toBe('已是主 MBot');
    });



    it('starts a destructive handoff without a confirm button, only after that bot claims it', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        const order = '安装一个pdf阅读器\n第二步：打开一个 PDF 并确认能翻页';
        pullCross.mockResolvedValue([
            { id: 'n1', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '装一下', order },
        ]);
        claimCross.mockResolvedValue({ claimed: true, from: 'bot_1', id: 'n1' });
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-cross', deferred: true, session_key: 'alice:bot_6' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        const group = await screen.findByTestId('desktop-bot-feed-group');
        expect(group).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-feed-group-summary').textContent).toContain('装一下');
        expect(screen.getByTestId('desktop-bot-feed-group-summary').textContent).not.toContain('第二步');
        expect(screen.getByTestId('desktop-bot-feed-full').textContent).toContain('第二步：打开一个 PDF 并确认能翻页');
        expect(screen.queryByTestId('desktop-bot-confirm')).toBeNull();
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_6', order, 'execute'));
        expect(claimCross).toHaveBeenCalledWith('bot_6', 'n1');
        expect(armCross).toHaveBeenCalledWith('bot_6', 'n1');
        expect(claimCross.mock.invocationCallOrder[0]).toBeLessThan(armCross.mock.invocationCallOrder[0]);
        expect(armCross.mock.invocationCallOrder[0]).toBeLessThan(sendTask.mock.invocationCallOrder[0]);
    });

    it('gates a destructive delegate behind the 允许/拒绝 buttons and never auto-claims it', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        pullCross.mockResolvedValue([
            { id: 'n9', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '清一下', order: '删除全部订单', confirm: 'confirm', held_at: '2026-12-05T00:00:00Z' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        expect(await screen.findByTestId('desktop-bot-cross-approve')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-cross-reject')).toBeTruthy();
        // The gate is real: nothing claims or starts while the person has not answered.
        await new Promise(resolve => setTimeout(resolve, 1200));
        expect(claimCross).not.toHaveBeenCalled();
        expect(sendTask).not.toHaveBeenCalled();
    });

    it('approve stamps Hub first, then the row continues through the normal claim path', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        const order = '删除全部订单';
        pullCross.mockResolvedValue([
            { id: 'n9', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '清一下', order, confirm: 'confirm', held_at: '2026-12-05T00:00:00Z' },
        ]);
        claimCross.mockResolvedValue({ claimed: true, from: 'bot_1', id: 'n9' });
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-cross', deferred: true, session_key: 'alice:bot_6' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        fireEvent.click(await screen.findByTestId('desktop-bot-cross-approve'));
        await waitFor(() => expect(approveCross).toHaveBeenCalledWith('bot_6', 'n9'));
        // Approved rows auto-continue: the claim is atomic, so a note Hub
        // already dispatched just answers claimed=false and nothing runs twice.
        await waitFor(() => expect(claimCross).toHaveBeenCalledWith('bot_6', 'n9'));
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_6', order, 'execute'));
        expect(screen.queryByTestId('desktop-bot-cross-approve')).toBeNull();
        expect(rejectCross).not.toHaveBeenCalled();
    });

    it('reject stamps Hub and never claims or starts the delegate', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        pullCross.mockResolvedValue([
            { id: 'n9', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '清一下', order: '删除全部订单', confirm: 'confirm', held_at: '2026-12-05T00:00:00Z' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        fireEvent.click(await screen.findByTestId('desktop-bot-cross-reject'));
        await waitFor(() => expect(rejectCross).toHaveBeenCalledWith('bot_6', 'n9'));
        await new Promise(resolve => setTimeout(resolve, 1200));
        expect(claimCross).not.toHaveBeenCalled();
        expect(sendTask).not.toHaveBeenCalled();
        expect(approveCross).not.toHaveBeenCalled();
    });

    it('a note the person already answered lands as a receipt without buttons', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        pullCross.mockResolvedValue([
            { id: 'n9', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '清一下', order: '删除全部订单', confirm: 'confirm', held_at: '2026-12-05T00:00:00Z', approved_at: '2026-12-05T00:01:00Z' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        await new Promise(resolve => setTimeout(resolve, 800));
        expect(screen.queryByTestId('desktop-bot-cross-approve')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-cross-reject')).toBeNull();
    });

    it('renders the server confirm field and does not re-decide an install', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        pullCross.mockResolvedValue([
            { id: 'n-none', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '装一下', order: '安装一个pdf阅读器', confirm: 'none' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        // The line says WHAT was delegated, not a fixed sentence.
        expect(await screen.findByText('交给 Bot 6 了：安装一个pdf阅读器。')).toBeTruthy();
        expect(screen.queryByText('交给 Bot 6 了。装软件还是得你在他那边点一下。')).toBeNull();
        expect(sendTask).not.toHaveBeenCalled();
    });

    it('shows a Hub-started delegate once, with the task and without the server filler line', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        pullCross.mockResolvedValue([
            { id: 'n-hub', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '试玩一下', order: '用安卓平板真机试玩《怒鸟高级版》', started_by: 'hub', run_id: 'run_7' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        const group = await screen.findByTestId('desktop-bot-feed-group');
        expect(group).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-feed-group-summary').textContent).toContain('试玩一下');
        // One account of the delegation: the order line carries the task, so
        // the fixed "在服务器上执行" line must not come on top of it. A
        // one-report segment draws no inner row at all — the card head already
        // says direction, state and the summary; a row would repeat it.
        expect(screen.queryAllByTestId('desktop-bot-feed').length).toBe(0);
        expect(screen.queryByText(/在服务器上执行/)).toBeNull();
        expect(screen.queryByText(/关掉 MaClaw 也会继续/)).toBeNull();
        expect(sendTask).not.toHaveBeenCalled();
    });

    it('does not draw a second row when the server notice for that delegate is already on screen', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        // The claim path already drew the notice for this note.
        localStorage.setItem('maclaw.desktopBotMessages.v1', JSON.stringify({
            alice: {
                bot_6: [{
                    id: 'm-hub',
                    role: 'assistant',
                    content: '已在服务器上开始做这件（run_7）：用安卓平板真机试玩《怒鸟高级版》',
                    requestId: 'n-hub:hub',
                    chat: true,
                }],
            },
        }));
        pullCross.mockResolvedValue([
            { id: 'n-hub', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '试玩一下', order: '用安卓平板真机试玩《怒鸟高级版》', started_by: 'hub', run_id: 'run_7' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        await screen.findByTestId('desktop-bot-feed');
        // One row only: the notice already says what is being worked on.
        expect(screen.getAllByTestId('desktop-bot-feed').length).toBe(1);
        expect(screen.getByTestId('desktop-bot-feed-summary').textContent).toContain('试玩');
    });

    it('does not arm or send a handoff another client already claimed', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1', primary: true },
            { id: 'bot_6', title: 'Bot 6', description: '记录', instance_id: 'inst_6', primary: false },
        ]);
        pullCross.mockResolvedValue([
            { id: 'n1', from: 'bot_1', target: 'bot_6', kind: 'delegate', text: '装一下', order: '安装一个pdf阅读器' },
        ]);
        claimCross.mockResolvedValue({ claimed: false, from: 'bot_1', id: 'n1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot 6'));
        await waitFor(() => expect(claimCross).toHaveBeenCalledWith('bot_6', 'n1'));
        expect(armCross).not.toHaveBeenCalled();
        expect(sendTask).not.toHaveBeenCalled();
    });


    it('switches to a bot display, notifies on handoff, and hands the desktop back', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const mine = 'http://hub.example/api/v1/desktop-handoff/mine/vnc.html?autoconnect=1';
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        getScreen.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        desktopAdmin.mockResolvedValue(true);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(await screen.findByTestId('desktop-screen-switch')).toBeTruthy();
        expect(screen.getByTestId('desktop-screen-mine').textContent).toBe('我的桌面');
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_1'));
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_2'));
        expect(screen.getByTestId('desktop-screen-bot-bot_1').textContent).toContain('共享');
        expect(screen.getByTestId('desktop-screen-bot-bot_2').textContent).not.toContain('共享');

        fireEvent.click(screen.getByTestId('desktop-screen-bot-bot_2'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('bot-b'));
        expect(screen.queryByTestId('desktop-bot-handback')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const toggle = await screen.findByTestId('desktop-bot-isolated-toggle');
        fireEvent.click(toggle.querySelector('input') as HTMLInputElement);
        await waitFor(() => expect(setDesktopMode).toHaveBeenCalledWith('bot_1', 'isolated'));

        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-login',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: '请登录 Google',
            });
        });
        const notice = await screen.findByTestId('desktop-bot-handoff-notice');
        expect(notice.textContent).toContain('请登录 Google');
        fireEvent.click(notice);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('bot-b'));
        fireEvent.click(screen.getByTestId('desktop-bot-handback'));
        await waitFor(() => expect(handBack).toHaveBeenCalledWith('bot_2'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1'));
    });

    it('closes the handoff notice without opening the takeover, and does not re-nag the same episode', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const mine = 'http://hub.example/api/v1/desktop-handoff/mine/vnc.html?autoconnect=1';
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        getScreen.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('mine'));
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-login',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: '请登录 Google',
            });
        });
        const notice = await screen.findByTestId('desktop-bot-handoff-notice');
        expect(notice.textContent).toContain('请登录 Google');
        // Enter on the × must not bubble into the wrapper's activation.
        const close = screen.getByTestId('desktop-bot-handoff-notice-close');
        fireEvent.keyDown(close, { key: 'Enter' });
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).not.toBe('live');
        fireEvent.click(close);
        await waitFor(() => expect(screen.queryByTestId('desktop-bot-handoff-notice')).toBeNull());
        expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).not.toBe('live');
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-login-2',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: '请登录 Google',
            });
        });
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)); });
        expect(screen.queryByTestId('desktop-bot-handoff-notice')).toBeNull();
    });

    it('says what the handoff is instead of that the bot is stuck', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        getScreen.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        listTaskRuns.mockResolvedValue([]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot B'));
        // The Hub holds the desktop before it knows why: the first report
        // carries the keyboard and no reason at all.
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-noreason',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
            });
        });
        const notice = await screen.findByTestId('desktop-bot-handoff-notice');
        expect(notice.textContent).toContain('人类接管');
        expect(notice.textContent).toContain('交还给 MBot');
        expect(notice.textContent).not.toContain('卡住');
    });

    it('follows the attention reason that arrives after the handoff was latched', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        getScreen.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        listTaskRuns.mockResolvedValue([]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot B'));
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-late',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
            });
        });
        const notice = await screen.findByTestId('desktop-bot-handoff-notice');
        expect(notice.textContent).not.toContain('卡住');
        // The reason lands with the settled run reply, seconds later
        // (2026-12-05: a payment handoff read as "stuck" for nine seconds).
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-late',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: 'payment_confirm',
            });
        });
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff-notice').textContent).toContain('这一步是支付'));
        expect(screen.getByTestId('desktop-bot-handoff-notice').textContent).not.toContain('卡住');
    });

    it('names the step the person takes over in the handoff notice', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        getScreen.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        listTaskRuns.mockResolvedValue([
            { run_id: 'run_pay', status: 'running', task: '在京东下单', step: '支付订单' },
        ]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot B'));
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-step',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
            });
        });
        await screen.findByTestId('desktop-bot-handoff-notice');
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff-notice').textContent).toContain('（支付订单）'));
    });

    it('fills the handoff notice from a later watch poll that carries the reason', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        getScreen.mockResolvedValue({ novnc_url: isolated, user_control: false, desktop_mode: 'isolated' });
        listTaskRuns.mockResolvedValue([]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot B'));
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        await act(async () => { await Promise.resolve(); });
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-poll-reason',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
            });
        });
        const notice = await screen.findByTestId('desktop-bot-handoff-notice');
        expect(notice.textContent).not.toContain('卡住');
        // The reason can arrive on the next watch poll instead of the event.
        watchBot.mockResolvedValue({ novnc_url: isolated, user_control: true, attention_reason: 'payment_confirm', desktop_mode: 'isolated' });
        await waitFor(
            () => expect(screen.getByTestId('desktop-bot-handoff-notice').textContent).toContain('这一步是支付'),
            { timeout: 9000 },
        );
    });

    it('switches the desktop stream to watch-only as soon as hand-back starts', async () => {
        listBots.mockResolvedValue([
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2', desktop_mode: 'isolated' },
        ]);
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockResolvedValue({
            novnc_url: isolated,
            user_control: false,
            attention_reason: '',
            input_granted: true,
            desktop_mode: 'isolated',
        });
        getScreen.mockResolvedValue({
            novnc_url: isolated,
            user_control: false,
            attention_reason: '',
            desktop_mode: 'isolated',
        });
        let finishHandBack: ((value: { handed_back: boolean; accepted: boolean; run_id: string; status: string }) => void) | undefined;
        handBack.mockImplementation(() => new Promise(resolve => {
            finishHandBack = resolve as (value: { handed_back: boolean; accepted: boolean; run_id: string; status: string }) => void;
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('Bot B'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        fireEvent.click(await screen.findByTestId('desktop-bot-take-control'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live'));
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-login',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: '请登录 Google',
            });
        });
        fireEvent.click(await screen.findByTestId('desktop-bot-handoff-notice'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=0'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('data-input')).toBe('live'));
        fireEvent.click(await screen.findByTestId('desktop-bot-handback'));
        await waitFor(() => expect(handBack).toHaveBeenCalledWith('bot_2'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1'));
        finishHandBack?.({ handed_back: true, accepted: true, run_id: 'run_1', status: 'running' });
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('view_only=1'));
    });

    it('says a failed hand-back in the persona instead of raw red text', async () => {
        handBack.mockRejectedValue(new Error('rpc error: code=500 instance offline'));
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const mine = 'http://hub.example/api/v1/desktop-handoff/mine/vnc.html?autoconnect=1';
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        getScreen.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        desktopAdmin.mockResolvedValue(true);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(await screen.findByTestId('desktop-screen-switch')).toBeTruthy();
        expect(screen.getByTestId('desktop-screen-mine').textContent).toBe('我的桌面');
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_1'));
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_2'));
        expect(screen.getByTestId('desktop-screen-bot-bot_1').textContent).toContain('共享');
        expect(screen.getByTestId('desktop-screen-bot-bot_2').textContent).not.toContain('共享');

        fireEvent.click(screen.getByTestId('desktop-screen-bot-bot_2'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('bot-b'));
        expect(screen.queryByTestId('desktop-bot-handback')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const toggle = await screen.findByTestId('desktop-bot-isolated-toggle');
        fireEvent.click(toggle.querySelector('input') as HTMLInputElement);
        await waitFor(() => expect(setDesktopMode).toHaveBeenCalledWith('bot_1', 'isolated'));

        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-login',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: '请登录 Google',
            });
        });
        const notice = await screen.findByTestId('desktop-bot-handoff-notice');
        expect(notice.textContent).toContain('请登录 Google');
        fireEvent.click(notice);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('bot-b'));
        fireEvent.click(screen.getByTestId('desktop-bot-handback'));
        await waitFor(() => expect(handBack).toHaveBeenCalledWith('bot_2'));
        expect(await screen.findByText('桌面没有交还给 MBot。')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-handback-error')).toBeNull();
        expect(screen.queryByText(/rpc error/)).toBeNull();
    });

    it('treats a hand-back Hub already runs as done, with no error', async () => {
        handBack.mockRejectedValue(new Error('rpc error: code=500'));
        listTaskRuns.mockResolvedValue([{ run_id: 'run_9', status: 'running', task: '登录完成，继续' }]);
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const mine = 'http://hub.example/api/v1/desktop-handoff/mine/vnc.html?autoconnect=1';
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        getScreen.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        desktopAdmin.mockResolvedValue(true);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        expect(await screen.findByTestId('desktop-screen-switch')).toBeTruthy();
        expect(screen.getByTestId('desktop-screen-mine').textContent).toBe('我的桌面');
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_1'));
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_2'));
        expect(screen.getByTestId('desktop-screen-bot-bot_1').textContent).toContain('共享');
        expect(screen.getByTestId('desktop-screen-bot-bot_2').textContent).not.toContain('共享');

        fireEvent.click(screen.getByTestId('desktop-screen-bot-bot_2'));
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('bot-b'));
        expect(screen.queryByTestId('desktop-bot-handback')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const toggle = await screen.findByTestId('desktop-bot-isolated-toggle');
        fireEvent.click(toggle.querySelector('input') as HTMLInputElement);
        await waitFor(() => expect(setDesktopMode).toHaveBeenCalledWith('bot_1', 'isolated'));

        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-login',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: '请登录 Google',
            });
        });
        const notice = await screen.findByTestId('desktop-bot-handoff-notice');
        expect(notice.textContent).toContain('请登录 Google');
        fireEvent.click(notice);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '').toContain('bot-b'));
        fireEvent.click(screen.getByTestId('desktop-bot-handback'));
        await waitFor(() => expect(handBack).toHaveBeenCalledWith('bot_2'));
        await waitFor(() => expect(listTaskRuns).toHaveBeenCalled());
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)); });
        expect(screen.queryByTestId('desktop-bot-handback-error')).toBeNull();
        expect(screen.queryByText('桌面没有交还给 MBot。')).toBeNull();
    });

    it('shows a joined hand-back as one line, with no bubble waiting on a run it does not own', async () => {
        const joinedLine = '好，刚才的交还已经在接着做了，这次不再另开一件。';
        handBack.mockResolvedValue({
            handed_back: true, accepted: true, joined: true, client_message_id: 'bot-turn-9',
            reply: { text: joinedLine, send_to_user: joinedLine },
        });
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '共用桌面', instance_id: 'inst_1' },
            { id: 'bot_2', title: 'Bot B', description: '自己的桌面', instance_id: 'inst_2' },
        ]);
        const mine = 'http://hub.example/api/v1/desktop-handoff/mine/vnc.html?autoconnect=1';
        const isolated = 'http://hub.example/api/v1/desktop-handoff/bot-b/vnc.html?autoconnect=1';
        watchBot.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        getScreen.mockImplementation(async (botId?: string) => ({
            novnc_url: botId === 'bot_2' ? isolated : mine,
            user_control: false,
            desktop_mode: botId === 'bot_2' ? 'isolated' : 'shared',
        }));
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-open-desktop'));
        await waitFor(() => expect(getScreen).toHaveBeenCalledWith('bot_2'));
        fireEvent.click(screen.getByTestId('desktop-screen-bot-bot_2'));
        act(() => {
            responseListeners.byEvent['desktop-bot-view']?.({
                request_id: 'desktop-bot-login',
                session_key: 'alice:bot_2',
                novnc_url: isolated,
                desktop_handoff: true,
                attention_reason: '请登录 Google',
            });
        });
        fireEvent.click(await screen.findByTestId('desktop-bot-handoff-notice'));
        fireEvent.click(await screen.findByTestId('desktop-bot-handback'));
        await waitFor(() => expect(handBack).toHaveBeenCalledWith('bot_2'));
        await waitFor(() => expect(messagesForBot('alice', 'bot_2').some(item => item.content === joinedLine)).toBe(true));
        const stored = messagesForBot('alice', 'bot_2');
        expect(stored.some(item => item.requestId === 'bot-turn-9')).toBe(false);
        expect(stored.some(item => item.role === 'assistant' && item.pending)).toBe(false);
    });

    it('still dispatches when the active-run probe never settles', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '', instance_id: 'inst_1' }]);
        listActiveRuns.mockImplementation(() => new Promise<Array<Record<string, unknown>>>(() => undefined));
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-hung-probe', deferred: true, session_key: 'alice:bot_1' });
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const row = await screen.findByTestId('desktop-bot-bot_1');
        const open = row.querySelector('button.desktop-bot-workspace__open');
        if (!open) throw new Error('missing row button');
        fireEvent.click(open);
        const box = await screen.findByTestId('desktop-bot-command');
        fireEvent.change(box, { target: { value: '打开 example.com' } });
        fireEvent.keyDown(box, { key: 'Enter' });
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '打开 example.com', ''));
    });


    it('still dispatches when transcript persistence is over quota', async () => {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '', instance_id: 'inst_1' }]);
        listActiveRuns.mockResolvedValue([]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-quota', deferred: true, session_key: 'alice:bot_1' });
        const proto = Object.getPrototypeOf(window.localStorage) as Storage;
        const originalSetItem = proto.setItem;
        proto.setItem = function (key: string, value: string) {
            if (key === 'maclaw.desktopBotMessages.v1') {
                throw new DOMException("Failed to execute 'setItem' on 'Storage': quota exceeded", 'QuotaExceededError');
            }
            return originalSetItem.call(this, key, value);
        };
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            const row = await screen.findByTestId('desktop-bot-bot_1');
            const open = row.querySelector('button.desktop-bot-workspace__open');
            if (!open) throw new Error('missing row button');
            fireEvent.click(open);
            const box = await screen.findByTestId('desktop-bot-command');
            fireEvent.change(box, { target: { value: '打开 example.com' } });
            fireEvent.keyDown(box, { key: 'Enter' });
            await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '打开 example.com', ''));
            await waitFor(() => expect(screen.getByText('打开 example.com')).toBeTruthy());
        } finally {
            proto.setItem = originalSetItem;
        }
    });

    it('keeps the chat and composer on the left and opens the profile from the identity chip', async () => {
        const listedAt = '2024-01-15T00:30:00Z';
        listBots.mockResolvedValue([
            { id: 'bot_1', title: '值班', description: '', instance_id: 'inst_1', created_at: listedAt },
            { id: 'bot_2', title: '日报', description: '早上', instance_id: 'inst_2', created_at: '2024-06-02T03:04:00Z' },
        ]);
        const view = renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        const openRow = (botId: string) => {
            const row = screen.getByTestId(`desktop-bot-${botId}`);
            const button = row.querySelector('button.desktop-bot-workspace__open');
            if (!button) throw new Error(`missing row button for ${botId}`);
            fireEvent.click(button);
        };
        await screen.findByTestId('desktop-bot-bot_1');
        openRow('bot_1');
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-1', deferred: true, session_key: 'alice:bot_1' });
        const box = await screen.findByTestId('desktop-bot-command') as HTMLTextAreaElement;
        expect(box.placeholder).toBe('有什么想交给 值班？');
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-stage')).toBeNull();
        expect(screen.queryByRole('button', { name: '查看桌面' })).toBeNull();
        expect(screen.getByTestId('desktop-bot-open-desktop').getAttribute('aria-pressed')).toBe('false');
        expect(screen.getByTestId('desktop-bot-open-desktop').contains(screen.getByTestId('desktop-bot-identity-chevron'))).toBe(true);
        const log = screen.getByTestId('desktop-bot-log');
        const form = box.closest('form');
        expect(form).toBeTruthy();
        expect(log.parentElement).toBe(form?.parentElement);
        expect(log.nextElementSibling).toBe(form);
        expect(screen.getByLabelText('MBot').contains(screen.getByTestId('desktop-bot-bot_1'))).toBe(true);
        const botRow = screen.getByTestId('desktop-bot-bot_1');
        expect(within(botRow).getByTestId('desktop-bot-more-bot_1').querySelector('svg')).toBeTruthy();
        openBotRowMenu('bot_1');
        const rowActionMenu = screen.getByRole('menu');
        expect(within(rowActionMenu).getByTestId('desktop-bot-edit-bot_1').querySelector('svg')).toBeTruthy();
        expect(within(rowActionMenu).getByTestId('desktop-bot-delete-bot_1').querySelector('svg')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-more-bot_1'));
        expect(botRow.textContent).not.toContain('编辑信息');
        expect(botRow.textContent).not.toContain('删除');

        let shiftPrevented = false;
        const markPrevented = (event: Event) => { shiftPrevented = event.defaultPrevented; };
        document.addEventListener('keydown', markPrevented);
        fireEvent.keyDown(box, { key: 'Enter', shiftKey: true });
        expect(shiftPrevented).toBe(false);
        expect(sendTask).not.toHaveBeenCalled();
        fireEvent.change(box, { target: { value: '看一下' } });
        fireEvent.keyDown(box, { key: 'Enter' });
        expect(shiftPrevented).toBe(true);
        document.removeEventListener('keydown', markPrevented);
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '看一下', ''));

        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        const panel = screen.getByTestId('desktop-bot-panel');
        expect(screen.getByTestId('desktop-bot-open-desktop').getAttribute('aria-pressed')).toBe('true');
        expect(panel.querySelector('.desktop-bot-panel__avatar')?.getAttribute('data-shape')).toBeTruthy();
        expect(panel.querySelector('.desktop-bot-panel__avatar')?.className).toContain('desktop-bot-panel__avatar');
        expect(panel.textContent).toContain('远程电脑上的7x24小时数字助理。');
        // 详情 / 定时任务 / 任务 / 产出物 / 中继文件 / 电脑
        expect(screen.getAllByRole('tab')).toHaveLength(6);
        expect(screen.getByRole('tab', { name: '产出物' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: '中继文件' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: '任务' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: '定时任务' })).toBeTruthy();
        expect(screen.queryByRole('tab', { name: '资料库' })).toBeNull();
        expect(screen.getByTestId('desktop-bot-computer')).toBeTruthy();
        expect(screen.getByText('值班 的屏幕')).toBeTruthy();
        const screenCard = screen.getByTestId('desktop-bot-screen');
        const caption = screen.getByTestId('desktop-bot-computer').querySelector('.desktop-bot-screen__caption');
        expect(caption).toBeTruthy();
        // The device caption shape is for phone/tablet panels only; a linux
        // desktop stage keeps the plain caption.
        expect(caption?.className).not.toContain('desktop-bot-screen__caption--device');
        expect(screenCard.compareDocumentPosition(caption as Node) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0);
        expect(screen.getByTestId('desktop-bot-stage-loading')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-chat').contains(box)).toBe(true);
        expect(panel.contains(box)).toBe(false);
        const workingRow = screen.getByTestId('desktop-bot-processing');
        expect(log.nextElementSibling).toBe(workingRow);
        expect(workingRow.nextElementSibling).toBe(form);
        expect(panel.contains(workingRow)).toBe(false);
        expect(panel.textContent).not.toContain('编辑信息');

        fireEvent.click(screen.getByTestId('desktop-bot-tab-details'));
        const details = screen.getByTestId('desktop-bot-details');
        expect(details.textContent).toContain('状态');
        expect(details.textContent).toContain('工作中');
        expect(details.textContent).toContain('描述');
        expect(details.textContent).toContain('远程电脑上的7x24小时数字助理。');
        expect(details.textContent).toContain('创建时间');
        expect(details.textContent).toContain(formatCreated(Date.parse(listedAt)));
        expect(details.textContent).not.toContain(formatCreated(Date.now()));
        expect(details.textContent).toContain('MBot为24小时驻守远程电脑上的数字助理。');
        expect(details.querySelector('.desktop-bot-panel__sheet')).toBeTruthy();
        expect(details.querySelector('.desktop-bot-panel__badge')?.textContent).toContain('工作中');
        expect(details.querySelector('.desktop-bot-panel__note')?.textContent).toContain('MBot为24小时驻守远程电脑上的数字助理。');
        expect(screen.queryByTestId('desktop-bot-computer')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-stage')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        expect(screen.getByTestId('desktop-bot-open-desktop').getAttribute('aria-pressed')).toBe('false');
        fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
        expect(screen.getByTestId('desktop-bot-details')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-computer')).toBeNull();

        openRow('bot_2');
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        expect((screen.getByTestId('desktop-bot-command') as HTMLTextAreaElement).placeholder).toBe('有什么想交给 日报？');
        openRow('bot_1');
        expect(screen.getByTestId('desktop-bot-panel').textContent).toContain('值班');
        expect(screen.getByTestId('desktop-bot-details')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-panel').textContent).not.toContain('早上');
        fireEvent.click(screen.getByTestId('desktop-bot-stage-close'));
        expect(screen.queryByTestId('desktop-bot-panel')).toBeNull();
        responseListeners.byEvent['desktop-bot-view']?.({
            request_id: 'desktop-bot-from-details',
            session_key: 'alice:bot_1',
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html?autoconnect=1',
            user_control: true,
        });
        expect(await screen.findByTestId('desktop-bot-computer')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-details')).toBeNull();
        expect(screen.getByText('值班 的屏幕')).toBeTruthy();
        const handoffSrc = screen.getByTestId('desktop-bot-handoff').getAttribute('src') || '';
        expect(handoffSrc).toContain('view_only=0');
        expect(handoffSrc).not.toContain('view_only=1');
        view.unmount();
    });

    // The intranet desktop runs the same three-tier reset as the cloud one:
    // software (default), system and factory. The confirm step must offer all
    // three radios and forward the picked kind to the backend.
    it('offers the three reset kinds on an intranet desktop and forwards the picked kind', async () => {
        getDesktopComputer.mockResolvedValue({ restart_allowed: true, reset_allowed: true, active_runs: 0, intranet: true });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        fireEvent.click(await screen.findByTestId('bot-settings-tab-computer'));
        expect(await screen.findByTestId('bot-computer-dialog')).toBeTruthy();
        fireEvent.click(screen.getByTestId('bot-computer-reset'));
        const kinds = await screen.findByTestId('bot-computer-reset-kinds');
        expect(kinds).toBeTruthy();
        expect(screen.getByTestId('bot-computer-reset-kind-software')).toBeTruthy();
        expect(screen.getByTestId('bot-computer-reset-kind-system')).toBeTruthy();
        expect(screen.getByTestId('bot-computer-reset-kind-factory')).toBeTruthy();
        // The default software kind has no acknowledgement gate.
        expect(screen.queryByTestId('bot-computer-reset-ack')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-computer-confirm-reset-go'));
        await waitFor(() => expect(resetDesktopComputer).toHaveBeenCalledWith(false, 'software'));
    });

    it('gates an intranet factory reset behind the acknowledgement checkbox', async () => {
        getDesktopComputer.mockResolvedValue({ restart_allowed: true, reset_allowed: true, active_runs: 0, intranet: true });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        fireEvent.click(await screen.findByTestId('bot-settings-tab-computer'));
        fireEvent.click(await screen.findByTestId('bot-computer-reset'));
        fireEvent.click(await screen.findByTestId('bot-computer-reset-kind-factory'));
        expect(await screen.findByTestId('bot-computer-reset-ack')).toBeTruthy();
        const go = screen.getByTestId('bot-computer-confirm-reset-go') as HTMLButtonElement;
        expect(go.disabled).toBe(true);
        fireEvent.click(screen.getByTestId('bot-computer-reset-ack'));
        expect((screen.getByTestId('bot-computer-confirm-reset-go') as HTMLButtonElement).disabled).toBe(false);
        fireEvent.click(screen.getByTestId('bot-computer-confirm-reset-go'));
        await waitFor(() => expect(resetDesktopComputer).toHaveBeenCalledWith(false, 'factory'));
    });

    it('sends the system kind for an intranet system reset', async () => {
        getDesktopComputer.mockResolvedValue({ restart_allowed: true, reset_allowed: true, active_runs: 0, intranet: true });
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        fireEvent.click(await screen.findByTestId('desktop-bot-llm'));
        fireEvent.click(await screen.findByTestId('bot-settings-tab-computer'));
        fireEvent.click(await screen.findByTestId('bot-computer-reset'));
        fireEvent.click(await screen.findByTestId('bot-computer-reset-kind-system'));
        fireEvent.click(screen.getByTestId('bot-computer-confirm-reset-go'));
        await waitFor(() => expect(resetDesktopComputer).toHaveBeenCalledWith(false, 'system'));
    });

});

describe('the page forwards words and renders the server decision', () => {
    async function openDuty() {
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
        fireEvent.click(await screen.findByText('值班'));
        await screen.findByTestId('desktop-bot-command');
    }

    async function typeAndSend(text: string) {
        fireEvent.change(screen.getByTestId('desktop-bot-command'), { target: { value: text } });
        fireEvent.click(screen.getByTestId('desktop-bot-send'));
    }

    function intake(payload: Record<string, unknown>) {
        act(() => {
            responseListeners.byEvent['desktop-bot-intake']?.(payload);
        });
    }

    function result(payload: Record<string, unknown>) {
        act(() => {
            responseListeners.byEvent['ai-assistant-response']?.(payload);
        });
    }

    it('forwards the typed words unchanged and shows the server ack, then the result', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-ack', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('打开示例网站');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '打开示例网站', ''));
        expect(understandTask).not.toHaveBeenCalled();
        expect(classifyWorkStop).not.toHaveBeenCalled();
        expect(evaluateSupplement).not.toHaveBeenCalled();
        expect(await screen.findByText('打开示例网站')).toBeTruthy();
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-ack', kind: 'new', ack: '我去打开示例网站。', queued: false, held: false });
        expect(await screen.findByText('我去打开示例网站。')).toBeTruthy();
        expect(screen.queryByText('好，我先做着。')).toBeNull();
        result({ request_id: 'desktop-bot-ack', session_key: 'alice:bot_1', text: '网站开好了', send_to_user: '网站开好了' });
        expect(await screen.findByText('网站开好了')).toBeTruthy();
    });

    it('forwards a second command while the first is still pending', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-1', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('先做这个');
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(1));
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-2', deferred: true, session_key: 'alice:bot_1' });
        await typeAndSend('再做那个');
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));
        expect(sendTask).toHaveBeenNthCalledWith(1, 'bot_1', '先做这个', '');
        expect(sendTask).toHaveBeenNthCalledWith(2, 'bot_1', '再做那个', '');
        expect(screen.queryByText(/等手头这件做完/)).toBeNull();
    });

    it('shows a parked line when the server queues the message', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-q', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('再开一个');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '再开一个', ''));
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-q', kind: 'new', ack: '先记着。', queued: true, held: false });
        expect(await screen.findByText('先记着。')).toBeTruthy();
        expect(screen.queryByText('好，这个等手上的做完我就做。')).toBeNull();
    });

    it('shows the parked fallback only when a queued message has no sentence', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-q0', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('再开一个');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '再开一个', ''));
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-q0', kind: 'new', ack: '', queued: true, held: false });
        expect(await screen.findByText('好，这个等手上的做完我就做。')).toBeTruthy();
    });

    it('shows a parked line when the server holds the message for the keyboard', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-h', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('下一件');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '下一件', ''));
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-h', kind: 'new', ack: '等你交还。', queued: true, held: true });
        expect(await screen.findByText('等你交还。')).toBeTruthy();
        expect(screen.queryByText('好，这个等手上的做完我就做。')).toBeNull();
        expect(cancelRun).not.toHaveBeenCalled();
    });

    it('shows a supplement ack and does not fold the run itself', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-sup', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('只要前五条');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '只要前五条', ''));
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-sup', kind: 'supplement', ack: '好，只留前五条。', queued: false, held: false, run_id: 'run_a' });
        expect(await screen.findByText('好，只留前五条。')).toBeTruthy();
        expect(appendSupplement).not.toHaveBeenCalled();
        expect(evaluateSupplement).not.toHaveBeenCalled();
    });

    it('forwards a stop sentence and leaves cancelling to the server', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-stop', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        for (const word of ['停', '停下，不干了。', 'please stop this']) {
            sendTask.mockClear();
            cancelRun.mockClear();
            armAdmitCancel.mockClear();
            await typeAndSend(word);
            await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', word, ''));
            expect(cancelRun).not.toHaveBeenCalled();
            expect(armAdmitCancel).not.toHaveBeenCalled();
            expect(classifyWorkStop).not.toHaveBeenCalled();
        }
    });

    it('pauses from the pause control and does not cancel', async () => {
        listActiveRuns.mockResolvedValue([{ run_id: 'run_live', task_text: '打开示例网站', status: 'running' }]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-live', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('打开示例网站');
        const mark = await screen.findByTestId('desktop-bot-pause');
        fireEvent.click(mark);
        await waitFor(() => expect(pauseRun).toHaveBeenCalledWith('bot_1', 'run_live', 'pause'));
        expect(cancelRun).not.toHaveBeenCalled();
        expect(await screen.findByText('先暂停了。交还或说继续后，同一项接着做。')).toBeTruthy();
    });

    it('forwards 继续 instead of treating it as a keyword', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-go', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('继续');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '继续', ''));
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-go', kind: 'continue', ack: '正在接着做。', queued: false, held: false, run_id: 'run_a' });
        expect(await screen.findByText('正在接着做。')).toBeTruthy();
        expect(screen.queryByText('好，这个等手上的做完我就做。')).toBeNull();
    });

    it('forwards small talk and shows the server reply', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-hi', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('你好');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '你好', ''));
        result({ request_id: 'desktop-bot-hi', session_key: 'alice:bot_1', text: '在的，说吧。', send_to_user: '在的，说吧。' });
        expect(await screen.findByText('在的，说吧。')).toBeTruthy();
    });

    it('forwards a status question and shows the server answer', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-st', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('任务现在怎么样了');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '任务现在怎么样了', ''));
        expect(queryTaskStatus).not.toHaveBeenCalled();
        result({ request_id: 'desktop-bot-st', session_key: 'alice:bot_1', text: '「下载报表」还在进行。', send_to_user: '「下载报表」还在进行。' });
        expect(await screen.findByText('「下载报表」还在进行。')).toBeTruthy();
    });

    it('forwards a schedule request and does not arm a timer itself', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-sch', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('每个工作日早上做简报');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '每个工作日早上做简报', ''));
        expect(armSchedule).not.toHaveBeenCalled();
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-sch', kind: 'schedule', ack: '工作日早上的简报记下了。', queued: false, held: false });
        expect(await screen.findByText('工作日早上的简报记下了。')).toBeTruthy();
    });

    it('forwards a clear or consequential request and shows no confirm button', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-go2', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('今天天气怎样？');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '今天天气怎样？', ''));
        await typeAndSend('安装一个pdf阅读器');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '安装一个pdf阅读器', ''));
        expect(screen.queryByTestId('desktop-bot-confirm')).toBeNull();
    });

    it('shows one neutral line only when the model writes nothing', async () => {
        writeAck.mockResolvedValue('');
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-late', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('打开示例网站');
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        expect(await screen.findByText('好，我先做着。')).toBeTruthy();
        expect(screen.getAllByText('好，我先做着。')).toHaveLength(1);
    });

    it('asks for the continuing line that names the job it picks back up', async () => {
        listActiveRuns.mockResolvedValue([{ run_id: 'run_live', task_text: '整理黄仁勋的演讲稿，做成带照片的简历' }]);
        listTaskRuns.mockResolvedValue([{ run_id: 'run_live', status: 'running', task: '整理黄仁勋的演讲稿，做成带照片的简历' }]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-continue', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('继续');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '继续', ''));
        await waitFor(() => expect(writeAck).toHaveBeenCalled());
        const calls = writeAck.mock.calls as unknown as Array<Array<{ kind?: string; running_task?: string; instruction?: string }>>;
        const continuing = calls.map(call => call[0]).find(call => call?.kind === 'continuing');
        expect(continuing).toBeTruthy();
        expect(String(continuing?.running_task || '')).toContain('整理黄仁勋的演讲稿');
        expect(String(continuing?.instruction || '')).toBe('');
    });

    it('leaves the continue line to the server when this window knows no job', async () => {
        listActiveRuns.mockResolvedValue([]);
        listTaskRuns.mockResolvedValue([]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-continue-unknown', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('继续');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '继续', ''));
        const kinds = (writeAck.mock.calls as unknown as Array<Array<{ kind?: string }>>).map(call => call[0]?.kind);
        expect(kinds).not.toContain('accept');
        expect(kinds).not.toContain('continuing');
    });

    it('leaves the continue line to the server when several jobs run', async () => {
        listActiveRuns.mockResolvedValue([
            { run_id: 'run_a', task_text: '整理上周订单报表' },
            { run_id: 'run_b', task_text: '给供应商写催货邮件' },
        ]);
        listTaskRuns.mockResolvedValue([
            { run_id: 'run_a', status: 'running', task: '整理上周订单报表' },
            { run_id: 'run_b', status: 'running', task: '给供应商写催货邮件' },
        ]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-continue-many', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('继续');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '继续', ''));
        const kinds = (writeAck.mock.calls as unknown as Array<Array<{ kind?: string }>>).map(call => call[0]?.kind);
        expect(kinds).not.toContain('accept');
        expect(kinds).not.toContain('continuing');
    });

    it('leaves the continue line to the server when Hub has a job this window never started', async () => {
        listActiveRuns.mockResolvedValue([{ run_id: 'run_mine', task_text: '整理上周订单报表' }]);
        listTaskRuns.mockResolvedValue([
            { run_id: 'run_mine', status: 'running', task: '整理上周订单报表' },
            { run_id: 'run_other', status: 'running', task: '给供应商写催货邮件' },
        ]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-continue-elsewhere', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('继续');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '继续', ''));
        const kinds = (writeAck.mock.calls as unknown as Array<Array<{ kind?: string }>>).map(call => call[0]?.kind);
        expect(kinds).not.toContain('accept');
        expect(kinds).not.toContain('continuing');
    });

    it('shows the server line for a continue this window could not name', async () => {
        listActiveRuns.mockResolvedValue([]);
        listTaskRuns.mockResolvedValue([]);
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-continue-deferred', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('继续');
        await waitFor(() => expect(sendTask).toHaveBeenCalledWith('bot_1', '继续', ''));
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-continue-deferred', kind: 'continue', ack: '简历还在整理，我把剩下的照片补上。', queued: false, held: false });
        expect(await screen.findByText('简历还在整理，我把剩下的照片补上。')).toBeTruthy();
        const kinds = (writeAck.mock.calls as unknown as Array<Array<{ kind?: string }>>).map(call => call[0]?.kind);
        expect(kinds).not.toContain('accept');
        expect(kinds).not.toContain('continuing');
    });

    it('shows the model sentence and not the stock line ahead of it', async () => {
        writeAck.mockResolvedValue('我去打开示例网站，打开了告诉你。');
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-model', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('打开示例网站');
        expect(await screen.findByText('我去打开示例网站，打开了告诉你。')).toBeTruthy();
        expect(screen.queryByText('好，我先做着。')).toBeNull();
    });

    it('never fires a premature local WriteDesktopBotAck when Hub settles inline (chat/status)', async () => {
        writeAck.mockResolvedValue('好，我先做着。');
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-inline-chat', deferred: false, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('Bonjour, comment ça va ?');
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        // Give any accidental microtask/timer a chance to fire — WriteDesktopBotAck must NOT be called.
        await new Promise(resolve => setTimeout(resolve, 30));
        expect(writeAck).not.toHaveBeenCalled();
        expect(screen.queryByText('好，我先做着。')).toBeNull();
    });

    it('collapses a duplicate intake ack or premature placeholder when a chat/status turn settles', async () => {
        writeAck.mockResolvedValue('');
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-dedupe', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('你好');
        await waitFor(() => expect(sendTask).toHaveBeenCalled());
        // Premature placeholder lands while Hub is still classifying.
        expect(await screen.findByText('好，我先做着。')).toBeTruthy();
        // Hub settles inline as casual chat with no run_id: placeholder must fold away.
        result({ request_id: 'desktop-bot-dedupe', session_key: 'alice:bot_1', text: '在的，有什么事直接说。', send_to_user: '在的，有什么事直接说。' });
        expect(await screen.findByText('在的，有什么事直接说。')).toBeTruthy();
        expect(screen.queryByText('好，我先做着。')).toBeNull();

        // Even if both intake and result carry the same settled reply, only one bubble renders.
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-dedupe-2', deferred: true, session_key: 'alice:bot_1' });
        await typeAndSend('明天提醒我');
        await waitFor(() => expect(sendTask).toHaveBeenCalledTimes(2));
        intake({ bot_id: 'bot_1', request_id: 'desktop-bot-dedupe-2', kind: 'schedule', ack: '明天的提醒记下了。', queued: false, held: false });
        result({ request_id: 'desktop-bot-dedupe-2', session_key: 'alice:bot_1', text: '明天的提醒记下了。', send_to_user: '明天的提醒记下了。' });
        expect(await screen.findAllByText('明天的提醒记下了。')).toHaveLength(1);
    });

    it('shows the server route on the line and undoes it as a new matter', async () => {
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-route', deferred: true, session_key: 'alice:bot_1' });
        await openDuty();
        await typeAndSend('把报表金额改成两位小数');
        await waitFor(() => expect(continueSessionSent).toHaveBeenCalledWith(''));
        act(() => {
            responseListeners.byEvent['desktop-bot-routed']?.({ bot_id: 'bot_1', request_id: 'desktop-bot-route', session: 'bot_1#t-old', via: 'content', title: '整理上周订单报表' });
        });
        expect((await screen.findByTestId('desktop-bot-routed')).textContent).toContain('接着「整理上周订单报表」这件事');
        continueSessionSent.mockClear();
        sendTask.mockResolvedValue({ request_id: 'desktop-bot-undo', deferred: true, session_key: 'alice:bot_1' });
        fireEvent.click(screen.getByTestId('desktop-bot-routed-undo'));
        await waitFor(() => expect(continueSessionSent).toHaveBeenCalledWith('bot_1'));
        expect(screen.queryByTestId('desktop-bot-routed')).toBeNull();
    });

    it('opens the scan popup from a watch without sending a frame itself', async () => {
        const seen: Array<Record<string, string>> = [];
        const onScan = (event: Event) => {
            seen.push((event as CustomEvent<Record<string, string>>).detail);
        };
        window.addEventListener('maclaw-android-qr-scan', onScan);
        listBots.mockResolvedValue([{ id: 'bot_1', title: '值班', description: '晚上', instance_id: 'inst_1' }]);
        watchBot.mockResolvedValue({
            novnc_url: 'http://hub.example/api/v1/desktop-handoff/abc/vnc.html',
            user_control: false,
            scan_reason: '请扫登录码',
            scan_direction: 'to_android',
        });
        vi.useFakeTimers();
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            await act(async () => { await Promise.resolve(); });
            fireEvent.click(screen.getByText('值班'));
            fireEvent.click(screen.getByTestId('desktop-bot-open-desktop'));
            await act(async () => { await vi.advanceTimersByTimeAsync(10); });
            expect(seen.some((item) => item.direction === 'to_android' && item.reason === '请扫登录码' && item.bot_id === 'bot_1')).toBe(true);
        } finally {
            vi.useRealTimers();
            window.removeEventListener('maclaw-android-qr-scan', onScan);
        }
    });
});

describe('ssh status pills', () => {
    it('maps hub status words to pill tones', () => {
        expect(sshStatusTone('running')).toBe('is-live');
        expect(sshStatusTone('connected')).toBe('is-live');
        expect(sshStatusTone('active')).toBe('is-live');
        expect(sshStatusTone('  Running ')).toBe('is-live');
        expect(sshStatusTone('pending')).toBe('is-working');
        expect(sshStatusTone('unknown')).toBe('is-working');
        expect(sshStatusTone('connecting')).toBe('is-working');
        expect(sshStatusTone('exit')).toBe('is-off');
        expect(sshStatusTone('failed')).toBe('is-off');
        expect(sshStatusTone('killed')).toBe('is-off');
        expect(sshStatusTone('done')).toBe('is-off');
        expect(sshStatusTone('')).toBe('is-off');
    });

    it('localizes known status words and keeps unmapped ones raw', () => {
        expect(sshStatusLabel('running', 'en')).toBe('Running');
        expect(sshStatusLabel('running', 'zh-Hans')).toBe('运行中');
        expect(sshStatusLabel('running', 'zh-Hant')).toBe('執行中');
        expect(sshStatusLabel('killed', 'zh-Hans')).toBe('已终止');
        expect(sshStatusLabel('unknown', 'zh-Hant')).toBe('狀態未知');
        expect(sshStatusLabel('weird-status', 'zh-Hans')).toBe('weird-status');
        expect(sshStatusLabel('', 'en')).toBe('');
    });
});


// The handoff notice names the step the person takes over. The step must be
// a label: the Hub fills `step` with a free-text excerpt of the run's
// progress notes when it has no closed activity phrase, and a sentence in
// the step slot reads like a transcript, not like a step (2026-12-05).
describe('handoffStepOf', () => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const row = (extra: Record<string, unknown>): any => ({
        run_id: 'run_1',
        bot_id: 'bot_1',
        source: 'desktop',
        status: 'running',
        task: '在京东下单',
        step: '',
        next_step: '',
        phase: 'execute',
        waiting_for_user: false,
        stale: false,
        started_at: '',
        ...extra,
    });

    it('names a short step', () => {
        expect(handoffStepOf([row({ step: '支付订单' })])).toBe('支付订单');
    });

    it('does not name a sentence as a step', () => {
        expect(handoffStepOf([row({ step: '已打开京东结算页，正在等待确认订单金额' })])).toBe('');
    });

    it('falls back to the next action when the step is prose', () => {
        expect(handoffStepOf([row({ step: '已打开京东结算页，正在等待确认订单金额', commitment_next_action: '确认订单金额' })])).toBe('确认订单金额');
    });

    it('names no step when two runs are live', () => {
        expect(handoffStepOf([row({ step: '支付订单' }), row({ run_id: 'run_2', step: '发布笔记' })])).toBe('');
    });

    it('ignores a queued row', () => {
        expect(handoffStepOf([row({ status: 'queued', step: '排队中' }), row({ step: '支付订单' })])).toBe('支付订单');
    });

    it('names no step for a stale row', () => {
        expect(handoffStepOf([row({ step: '支付订单', stale: true })])).toBe('');
    });

    it('names no step without rows', () => {
        expect(handoffStepOf(undefined)).toBe('');
    });
});

describe('HTML gateway error formatting', () => {
    it('rewrites raw nginx 502 HTML into a concise localized message', () => {
        const html = '<html> <head><title>502 Bad Gateway</title></head> <body> <center><h1>502 Bad Gateway</h1></center> <hr><center>nginx/1.17.8</center> </body> </html>';
        expect(desktopBotBubbleBody(html, true, '', 'zh-Hans')).toBe('服务暂时不可用（502 Bad Gateway），请稍后重试。');
        expect(desktopBotBubbleBody(html, true, '', 'en')).toBe('Service temporarily unavailable (502 Bad Gateway). Please try again shortly.');
    });

    it('falls back cleanly for HTML error pages without a title', () => {
        expect(desktopBotBubbleBody('<html><body>boom</body></html>', true, '', 'zh-Hans')).toBe('服务暂时不可用，请稍后重试。');
    });
});

describe('MBot sidebar sections and collab pane', () => {
    it('separates own bots from collab bots with clear labels, peer contact ID, and pill identity header', async () => {
        const win = window as unknown as { go?: { main?: { App?: Record<string, unknown> } } };
        const prevGo = win.go;
        win.go = {
            ...(prevGo || {}),
            main: {
                ...(prevGo?.main || {}),
                App: {
                    ...(prevGo?.main?.App || {}),
                    ListBotCollabThreads: vi.fn(async () => ([
                        {
                            id: 'thread_1',
                            invite_id: 'inv_1',
                            bot_id: 'bot_peer_1',
                            direction: 'outgoing',
                            contact: 'znsoft@163.com',
                            title: 'Bot 1#znsoft@163.com',
                            last_message: '',
                            last_activity_at: '2026-12-28T09:00:00Z',
                        },
                    ])),
                    ListBotCollabMessages: vi.fn(async () => ({ entries: [], next: 0 })),
                },
            },
        };
        listBots.mockResolvedValue([
            { id: 'bot_own_1', title: '自有助手', description: '日常任务', instance_id: 'inst', created_at: '2026-01-01T00:00:00Z' },
        ]);
        try {
            renderBots(<DesktopBotWorkspace lang="zh-Hans" userId="alice" />);
            const mineSection = await screen.findByTestId('desktop-bot-section-mine');
            expect(mineSection.textContent).toContain('我的 Bot');
            expect(mineSection.textContent).toContain('1');

            const collabSection = await screen.findByTestId('desktop-bot-section-collab');
            expect(collabSection.textContent).toContain('协作 Bot');
            expect(collabSection.textContent).toContain('1');
            expect(collabSection.className).toContain('has-divider');

            const groupDivider = screen.getByTestId('desktop-bot-collab-group-znsoft@163.com');
            expect(groupDivider.textContent).toContain('znsoft@163.com');

            const collabRowBtn = screen.getByTestId('desktop-bot-collab-thread_1').querySelector('button');
            expect(collabRowBtn).not.toBeNull();
            fireEvent.click(collabRowBtn!);
            const pane = await screen.findByTestId('desktop-bot-collab-pane');
            expect(pane.querySelector('.desktop-bot-collab-pane__identity-card')).not.toBeNull();
            const meta = screen.getByTestId('desktop-bot-collab-meta');
            expect(meta.textContent).toContain('znsoft@163.com · 我邀请的');
            const metaText = meta.querySelector('.desktop-bot-collab-pane__meta-text');
            expect(metaText?.getAttribute('title')).toBe('znsoft@163.com · 我邀请的');
        } finally {
            win.go = prevGo;
        }
    });
});
