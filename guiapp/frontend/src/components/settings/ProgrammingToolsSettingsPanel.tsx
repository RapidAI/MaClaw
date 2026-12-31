import { useEffect, useMemo, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { DiscoverLocalACPTargets, GetACPHostStatus, RestartACPHost } from '../../../wailsjs/go/main/App';
import { corelib } from '../../../wailsjs/go/models';
import { localizeText } from '../../i18n';
import { CodingKnowledgeSection } from './CodingKnowledgeSection';
import { LocalACPTargetsSection } from './LocalACPTargetsSection';
import { cfgVal, saveConfigPatch } from './programmingToolsConfig';

type Props = {
    config: corelib.AppConfig | null;
    setConfig: Dispatch<SetStateAction<corelib.AppConfig | null>>;
    lang: string;
};

type DiscoveredACPCandidate = {
    id: string;
    name?: string;
    kind?: string;
    command?: string;
    args?: string[];
    exists?: boolean;
    detail?: string;
};

const t = (lang: string, en: string, zh: string, hant = zh) => localizeText(lang, en, zh, hant);

const GEMINI_DESKTOP_TASK_ID = 'gemini-desktop';
const GEMINI_DESKTOP_CHAT_ID = 'gemini-desktop-chat';

function formatArgs(args?: string[]): string {
    if (!Array.isArray(args) || args.length === 0) return '';
    return args.map((arg) => (/[\s"]/.test(arg) ? JSON.stringify(arg) : arg)).join(' ');
}

function normalizeCommandPath(cmd: string): string {
    return (cmd || '').trim().replace(/^["']|["']$/g, '').trim().replace(/\\/g, '/').toLowerCase();
}

function commandBaseName(cmd: string): string {
    const parts = normalizeCommandPath(cmd).split('/');
    return parts[parts.length - 1] || '';
}

function isGeminiDesktopBridgeCommand(cmd: string, taskCmd?: string, chatCmd?: string): boolean {
    const norm = normalizeCommandPath(cmd);
    if (!norm) return false;
    if (taskCmd && norm === normalizeCommandPath(taskCmd)) return true;
    if (chatCmd && norm === normalizeCommandPath(chatCmd)) return true;
    const base = commandBaseName(norm);
    return base === 'gemini-desktop-acp.exe' || base === 'gemini-desktop-acp';
}

function detectGeminiDesktopMode(args: string): 'task' | 'chat' {
    return /(?:^|\s)--?mode(?:=|\s+)["']?chat["']?(?:\s|$)/i.test(args || '') ? 'chat' : 'task';
}

/** Settings owned by the built-in coding SubAgent and its ACP bridge.
 * External CLI/editor tool registration intentionally does not belong here. */
export function ProgrammingToolsSettingsPanel({ config, setConfig, lang }: Props) {
    const versionRef = useRef(0);
    const [status, setStatus] = useState<Record<string, any> | null>(null);
    const [statusError, setStatusError] = useState('');
    const [discoveredCandidates, setDiscoveredCandidates] = useState<DiscoveredACPCandidate[]>([]);
    const enabled = (cfgVal(config, 'acp_host_enabled', true) as boolean) !== false;
    const mirrorUI = (cfgVal(config, 'acp_host_mirror_ui', true) as boolean) !== false;
    const port = Number(cfgVal(config, 'acp_host_port', 0)) || 0;
    const advisor = cfgVal<boolean>(config, 'coding_advisor_enabled', true);
    const finalReview = cfgVal<boolean>(config, 'coding_final_review_enabled', true);
    const planCoverage = cfgVal<boolean>(config, 'coding_plan_coverage_check_enabled', false);
    const acpClientEnabled = cfgVal<boolean>(config, 'acp_client_enabled', false);
    const acpTransport = (cfgVal(config, 'acp_agent_transport', 'stdio') as string) || 'stdio';
    const acpCommand = (cfgVal(config, 'acp_agent_command', '') as string) || '';
    const acpArgs = (cfgVal(config, 'acp_agent_args', '') as string) || '';
    const acpHost = (cfgVal(config, 'acp_agent_host', '127.0.0.1') as string) || '127.0.0.1';
    const acpPort = Number(cfgVal(config, 'acp_agent_port', 0)) || 0;
    const acpToken = (cfgVal(config, 'acp_agent_token', '') as string) || '';
    const acpEnv = (cfgVal(config, 'acp_agent_env', '') as string) || '';
    const acpAuthMethod = (cfgVal(config, 'acp_agent_auth_method', '') as string) || '';
    const acpAuthToken = (cfgVal(config, 'acp_agent_auth_token', '') as string) || '';
    const acpAuthParams = (cfgVal(config, 'acp_agent_auth_params', '') as string) || '';
    const acpAutoApprove = cfgVal<boolean>(config, 'acp_agent_auto_approve', true);

    const refresh = () => {
        void GetACPHostStatus().then((next) => { setStatus(next || null); setStatusError(''); })
            .catch((err) => setStatusError(String(err?.message || err || '')));
    };
    useEffect(() => { refresh(); }, []);
    useEffect(() => {
        let cancelled = false;
        void DiscoverLocalACPTargets()
            .then((res: any) => {
                if (cancelled || !res || res.ok === false || !Array.isArray(res.candidates)) return;
                setDiscoveredCandidates(res.candidates as DiscoveredACPCandidate[]);
            })
            .catch(() => { /* best-effort discovery only */ });
        return () => { cancelled = true; };
    }, []);

    const geminiTaskCandidate = useMemo(
        () => discoveredCandidates.find((c) => c.id === GEMINI_DESKTOP_TASK_ID) || null,
        [discoveredCandidates],
    );
    const geminiChatCandidate = useMemo(
        () => discoveredCandidates.find((c) => c.id === GEMINI_DESKTOP_CHAT_ID) || null,
        [discoveredCandidates],
    );
    const otherInstalledCandidates = useMemo(
        () => discoveredCandidates.filter((c) => c.exists && c.command && c.id !== GEMINI_DESKTOP_TASK_ID && c.id !== GEMINI_DESKTOP_CHAT_ID),
        [discoveredCandidates],
    );
    const isGeminiDesktopSelected = acpTransport === 'stdio' && isGeminiDesktopBridgeCommand(acpCommand, geminiTaskCandidate?.command, geminiChatCandidate?.command);
    const isGeminiDesktopActive = acpClientEnabled && isGeminiDesktopSelected;
    const geminiDesktopMode = detectGeminiDesktopMode(acpArgs);
    const geminiDesktopInstalled = !!(
        (geminiTaskCandidate?.exists && geminiTaskCandidate.command)
        || (geminiChatCandidate?.exists && geminiChatCandidate.command)
    );

    const patch = (fields: Record<string, any>) => saveConfigPatch(config, setConfig, fields, versionRef);
    const applyCandidate = (candidate: DiscoveredACPCandidate, clearAuth = false) => {
        const next: Record<string, any> = {
            acp_client_enabled: true,
            acp_agent_transport: 'stdio',
            acp_agent_command: candidate.command || '',
            acp_agent_args: formatArgs(candidate.args),
        };
        if (clearAuth) {
            next.acp_agent_env = '';
            next.acp_agent_auth_method = '';
            next.acp_agent_auth_token = '';
            next.acp_agent_auth_params = '';
        }
        return patch(next);
    };
    const toggleGeminiDesktop = (checked: boolean) => {
        if (!checked) {
            return patch({ acp_client_enabled: false });
        }
        const targetMode = isGeminiDesktopSelected ? geminiDesktopMode : 'task';
        const preferred = targetMode === 'chat' && geminiChatCandidate?.exists
            ? geminiChatCandidate
            : (geminiTaskCandidate?.exists ? geminiTaskCandidate : geminiChatCandidate);
        if (preferred?.command) {
            return applyCandidate(preferred, true);
        }
        return patch({ acp_client_enabled: true, acp_agent_transport: 'stdio' });
    };
    const switchGeminiDesktopMode = (mode: 'task' | 'chat') => {
        const candidate = mode === 'chat' ? geminiChatCandidate : geminiTaskCandidate;
        const command = candidate?.command || acpCommand;
        const args = candidate?.args?.length ? formatArgs(candidate.args) : `-mode ${mode}`;
        return patch({
            acp_client_enabled: true,
            acp_agent_transport: 'stdio',
            acp_agent_command: command,
            acp_agent_args: args,
            acp_agent_env: '',
            acp_agent_auth_method: '',
            acp_agent_auth_token: '',
            acp_agent_auth_params: '',
        });
    };
    const restart = async () => {
        try { setStatus(await RestartACPHost()); setStatusError(''); }
        catch (err: any) { setStatusError(String(err?.message || err || '')); }
    };

    const manualStdioFields = (
        <>
            <div className="prog-tools__field">
                <label className="prog-tools__field-label" htmlFor="acp-command">{t(lang, 'Agent command', 'Agent 命令')}</label>
                <input id="acp-command" className="form-input" placeholder="gemini --experimental-acp" value={acpCommand} onChange={(e) => patch({ acp_agent_command: e.target.value })} />
                <div className="settings-help-text">{t(lang, 'The executable of the external ACP agent. It speaks NDJSON JSON-RPC on stdin/stdout.', '外部 ACP Agent 的可执行文件。它通过 stdin/stdout 收发 NDJSON JSON-RPC。')}</div>
            </div>
            <div className="prog-tools__field">
                <label className="prog-tools__field-label" htmlFor="acp-args">{t(lang, 'Extra arguments', '附加参数')}</label>
                <input id="acp-args" className="form-input" value={acpArgs} onChange={(e) => patch({ acp_agent_args: e.target.value })} />
            </div>
            <div className="prog-tools__field">
                <label className="prog-tools__field-label" htmlFor="acp-env">{t(lang, 'Agent environment', 'Agent 环境变量')}</label>
                <textarea id="acp-env" className="form-input" rows={3} placeholder="GEMINI_API_KEY=..." value={acpEnv} onChange={(e) => patch({ acp_agent_env: e.target.value })} />
                <div className="settings-help-text">{t(lang, 'Extra environment variables for the agent process, one KEY=VALUE per line. An agent that signs in from its own environment (GEMINI_API_KEY) needs it here.', '外部 Agent 进程的环境变量，每行一个 KEY=VALUE。需要从自身环境变量登录的 Agent（例如 GEMINI_API_KEY）要在这里填写。')}</div>
            </div>
            <div className="prog-tools__field">
                <label className="prog-tools__field-label" htmlFor="acp-auth-method">{t(lang, 'Authentication method', '认证方式')}</label>
                <input id="acp-auth-method" className="form-input" placeholder="gemini-api-key" value={acpAuthMethod} onChange={(e) => patch({ acp_agent_auth_method: e.target.value })} />
                <div className="settings-help-text">{t(lang, 'The method id the agent advertises when MaClaw connects. Leave it empty when the agent needs no credential.', 'MaClaw 连接时 Agent 公布的认证方式 id。Agent 不需要凭据时留空。')}</div>
            </div>
            <div className="prog-tools__field">
                <label className="prog-tools__field-label" htmlFor="acp-auth-token">{t(lang, 'Authentication credential', '认证凭据')}</label>
                <input id="acp-auth-token" className="form-input" type="password" value={acpAuthToken} onChange={(e) => patch({ acp_agent_auth_token: e.target.value })} />
            </div>
            <div className="prog-tools__field">
                <label className="prog-tools__field-label" htmlFor="acp-auth-params">{t(lang, 'Authentication params (JSON)', '认证参数（JSON）')}</label>
                <textarea id="acp-auth-params" className="form-input" rows={2} placeholder='{"methodId":"gemini-api-key"}' value={acpAuthParams} onChange={(e) => patch({ acp_agent_auth_params: e.target.value })} />
                <div className="settings-help-text">{t(lang, 'Optional JSON object merged into the authenticate request params. Leave it empty for the default {methodId, apiKey} request.', '可选，JSON 对象，会合并进 authenticate 请求参数。留空时使用默认的 {methodId, apiKey} 请求。')}</div>
            </div>
        </>
    );

    return (
        <div className="settings-content settings-content--stacked">
            <section className="prog-tools__card">
                <div className="prog-tools__section-title">{t(lang, 'Coding', '编程')}</div>
                <div className="prog-tools__field">
                    <div>
                        <label htmlFor="coding-advisor"><strong>{t(lang, 'Review-model advisor', '审查模型顾问', '審查模型顧問')}</strong></label>
                        <div className="settings-help-text">{t(lang, 'When on, the coding model may ask the review model for advice before acting, while stuck, before changing direction, and before it calls the work done. The advisor only reads what the coding model hands it: its answer is advice, never an authorization and never a substitute for your own verification. On by default — but an advisor that is on by default does not mean the work has been independently reviewed (plan coverage check stays off by default; final review runs only when coding and review use distinct models).', '开启后，编程模型可以在动手前、卡住时、准备换方向时、认为完成时向审查模型请教。顾问只读编程模型交给它的内容：它的意见是建议，不是授权，也不能替代你自己的验证。默认开启——但顾问默认开启不等于产出已经过独立复核（需求覆盖核对仍默认关闭；产出复核仅在编码与审查使用不同模型时运行）。', '開啟後，程式模型可以在動手前、卡住時、準備換方向時、認為完成時向審查模型請教。顧問只讀程式模型交給它的內容：它的意見是建議，不是授權，也不能替代你自己的驗證。預設開啟——但顧問預設開啟不等於產出已經過獨立複核（需求覆蓋核對仍預設關閉；產出複核僅在程式與審查使用不同模型時運行）。')}</div>
                    </div>
                    <input id="coding-advisor" type="checkbox" checked={advisor} onChange={(e) => patch({ coding_advisor_enabled: e.target.checked })} />
                </div>
                <div className="prog-tools__field">
                    <div>
                        <label htmlFor="coding-final-review"><strong>{t(lang, 'Final review', '产出复核', '產出複核')}</strong></label>
                        <div className="settings-help-text">{t(lang, 'When on, a finished coding task whose changes match a review trigger (multi-file, bug fix, multi-item requirement) is reviewed in the background on the review model. Skipped automatically when coding and review use the same model. It is advisory only: it never blocks delivery or grants permission. On by default.', '开启后，已完成的编程任务若改动命中复核触发器（多文件、修复缺陷、需求条目多），会在后台由审查模型复核产出；编码与审查为同一模型时自动跳过。只给建议：不阻塞交付，也不授予权限。默认开启。', '開啟後，已完成的程式任務若改動命中複核觸發器（多檔案、修復缺陷、需求條目多），會在背景下由審查模型複核產出；程式與審查為同一模型時自動跳過。只給建議：不阻塞交付，也不授予權限。預設開啟。')}</div>
                    </div>
                    <input id="coding-final-review" type="checkbox" checked={finalReview} onChange={(e) => patch({ coding_final_review_enabled: e.target.checked })} />
                </div>
                <div className="prog-tools__field">
                    <div>
                        <label htmlFor="coding-plan-coverage-check"><strong>{t(lang, 'Requirement coverage check', '需求覆盖核对', '需求覆蓋核對')}</strong></label>
                        <div className="settings-help-text">{t(lang, 'When on, the coding model checks before you approve a plan that every requirement has a step, and rewrites a plan with gaps once. A check that cannot run is recorded as coverage_unchecked and never blocks. Off by default (gray rollout).', '开启后，计划批准前由编程模型核对每条需求是否都有对应步骤，缺项会重写一次计划。无法核对时记为 coverage_unchecked，不阻塞。默认关闭（灰度）。', '開啟後，計畫批准前由程式模型核對每條需求是否都有對應步驟，缺項會重寫一次計畫。無法核對時記為 coverage_unchecked，不阻塞。預設關閉（灰度）。')}</div>
                    </div>
                    <input id="coding-plan-coverage-check" type="checkbox" checked={planCoverage} onChange={(e) => patch({ coding_plan_coverage_check_enabled: e.target.checked })} />
                </div>
            </section>
            <section className="prog-tools__card">
                <div className="prog-tools__section-title">{t(lang, 'Built-in coding agent', '内置编程子 Agent')}</div>
                <div className="prog-tools__field">
                    <div>
                        <strong>{t(lang, 'ACP bridge', 'ACP 编程桥接')}</strong>
                        <div className="settings-help-text">{t(lang, 'Allow VS Code ACP clients to use the built-in MaClaw coding agent.', '允许 VS Code ACP 客户端使用内置 MaClaw 编程子 Agent。')}</div>
                    </div>
                    <input type="checkbox" checked={enabled} onChange={(e) => patch({ acp_host_enabled: e.target.checked })} />
                </div>
                <div className="prog-tools__field">
                    <label className="prog-tools__field-label" htmlFor="acp-host-port">{t(lang, 'Port (0 = automatic)', '端口（0 = 自动）')}</label>
                    <input id="acp-host-port" className="form-input" type="number" min="0" max="65535" value={port} onChange={(e) => patch({ acp_host_port: Math.max(0, Math.min(65535, Number(e.target.value) || 0)) })} />
                </div>
                <div className="prog-tools__field">
                    <label className="prog-tools__field-label" htmlFor="acp-mirror-ui">{t(lang, 'Mirror activity to AI assistant', '同步活动到 AI 助手界面')}</label>
                    <input id="acp-mirror-ui" type="checkbox" checked={mirrorUI} onChange={(e) => patch({ acp_host_mirror_ui: e.target.checked })} />
                </div>
                <div className="prog-tools__field">
                    <span>{status?.ready ? t(lang, 'Running', '运行中') : t(lang, 'Stopped or not ready', '未运行或未就绪')}</span>
                    <button type="button" className="btn-secondary" onClick={() => void restart()}>{t(lang, 'Restart ACP', '重启 ACP')}</button>
                </div>
                {statusError && <div className="settings-error">{statusError}</div>}
            </section>
            <section className="prog-tools__card">
                <div className="prog-tools__section-title">{t(lang, 'External ACP agent', '外部 ACP Agent')}</div>
                <div className="prog-tools__field">
                    <div>
                        <label htmlFor="acp-client-enabled"><strong>{t(lang, 'Call an external ACP agent', '调用外部 ACP Agent')}</strong></label>
                        <div className="settings-help-text">{t(lang, 'Let MaClaw delegate a coding task to an external Agent Client Protocol agent (Gemini Desktop, Gemini CLI, claude-code-acp, another MaClaw ACP endpoint, ...). The external agent works in the current project directory and the files it writes land on disk.', '允许 MaClaw 把编程任务委派给外部 Agent Client Protocol Agent（Gemini 桌面端、Gemini CLI、claude-code-acp、另一个 MaClaw 的 ACP 端点……）。外部 Agent 在当前项目目录里干活，写出的文件直接落在磁盘上。')}</div>
                    </div>
                    <input id="acp-client-enabled" type="checkbox" checked={acpClientEnabled} onChange={(e) => patch({ acp_client_enabled: e.target.checked })} />
                </div>
                {(geminiTaskCandidate || otherInstalledCandidates.length > 0) && (
                    <div className="prog-tools__card" data-testid="external-acp-presets">
                        {geminiTaskCandidate && (
                            <div className="prog-tools__field">
                                <div>
                                    <label htmlFor="acp-gemini-desktop-enabled"><strong>{t(lang, 'Gemini Desktop ACP (ready to use)', 'Gemini 桌面端 ACP（勾选即用）', 'Gemini 桌面端 ACP（勾選即用）')}</strong></label>
                                    <div className="settings-help-text">
                                        {geminiDesktopInstalled
                                            ? t(lang, 'Uses the local gemini-desktop-acp bridge with your signed-in Gemini for Windows account. No API key or manual command needed — just make sure Gemini Desktop is logged in.', '使用本机已安装的 gemini-desktop-acp 桥，复用 Gemini for Windows 已登录账号。无需 API Key 或手动填写命令，只要保证 Gemini 桌面端已登录即可。', '使用本機已安裝的 gemini-desktop-acp 橋，複用 Gemini for Windows 已登入帳號。無需 API Key 或手動填寫命令，只要保證 Gemini 桌面端已登入即可。')
                                            : (geminiTaskCandidate.detail || t(lang, 'gemini-desktop-acp bridge binary not found on this computer.', '未在本机找到 gemini-desktop-acp 桥接程序。', '未在本機找到 gemini-desktop-acp 橋接程式。'))}
                                    </div>
                                    {isGeminiDesktopActive && (
                                        <div style={{ display: 'flex', gap: '12px', marginTop: '6px', flexWrap: 'wrap' }}>
                                            <label className="settings-help-text">
                                                <input
                                                    type="radio"
                                                    name="acp-gemini-desktop-mode"
                                                    checked={geminiDesktopMode === 'task'}
                                                    onChange={() => void switchGeminiDesktopMode('task')}
                                                />{' '}
                                                {t(lang, 'Task mode (attaches working folder)', '任务模式（自动附加工作目录）', '任務模式（自動附加工作目錄）')}
                                            </label>
                                            <label className="settings-help-text">
                                                <input
                                                    type="radio"
                                                    name="acp-gemini-desktop-mode"
                                                    checked={geminiDesktopMode === 'chat'}
                                                    onChange={() => void switchGeminiDesktopMode('chat')}
                                                />{' '}
                                                {t(lang, 'Chat mode (no folder required)', '对话模式（不需要工作目录）', '對話模式（不需要工作目錄）')}
                                            </label>
                                        </div>
                                    )}
                                </div>
                                <input
                                    id="acp-gemini-desktop-enabled"
                                    type="checkbox"
                                    checked={isGeminiDesktopActive}
                                    disabled={!geminiDesktopInstalled && !isGeminiDesktopActive}
                                    onChange={(e) => void toggleGeminiDesktop(e.target.checked)}
                                />
                            </div>
                        )}
                        {otherInstalledCandidates.length > 0 && (
                            <div className="prog-tools__field prog-tools__field--vertical">
                                <span className="settings-help-text">{t(lang, 'Other installed local ACP bridges (click to enable):', '其他本机已安装的 ACP（点击即可启用）：', '其他本機已安裝的 ACP（點擊即可啟用）：')}</span>
                                <div className="prog-tools__tool-grid">
                                    {otherInstalledCandidates.map((candidate) => {
                                        const active = acpClientEnabled
                                            && acpTransport === 'stdio'
                                            && normalizeCommandPath(acpCommand) === normalizeCommandPath(candidate.command || '');
                                        return (
                                            <button
                                                key={candidate.id}
                                                type="button"
                                                className="btn-secondary"
                                                aria-pressed={active}
                                                title={[candidate.command, formatArgs(candidate.args)].filter(Boolean).join(' ')}
                                                onClick={() => void applyCandidate(candidate)}
                                            >
                                                {active ? '✓ ' : ''}{candidate.name || candidate.id}
                                            </button>
                                        );
                                    })}
                                </div>
                            </div>
                        )}
                    </div>
                )}
                <div className="prog-tools__field">
                    <label className="prog-tools__field-label" htmlFor="acp-transport">{t(lang, 'Transport', '连接方式')}</label>
                    <select id="acp-transport" className="form-input" value={acpTransport} onChange={(e) => patch({ acp_agent_transport: e.target.value })}>
                        <option value="stdio">{t(lang, 'Local process (stdio)', '本地进程（stdio）')}</option>
                        <option value="tcp">{t(lang, 'Running ACP host (TCP)', '已运行的 ACP 端点（TCP）')}</option>
                        <option value="localrelay">{t(lang, 'Local ACP host via local bridge', '本机 ACP（本地桥）')}</option>
                    </select>
                </div>
                {acpTransport === 'localrelay' ? (
                    <div className="prog-tools__field">
                        <div className="settings-help-text">{t(lang, 'Reach the ACP host running on this computer through the local bridge. Cloud bots use the same transport to drive this computer\'s local ACP host through the person\'s MaClaw client; the ACP token stays on the computer and is never sent to the cloud.', '经本地桥调用本机上运行的 ACP 端点。云端 bot 也用这个连接方式，通过用户电脑上的 MaClaw 客户端调用本机的本地 ACP；ACP 令牌只留在本机，不会下发到云端。')}</div>
                    </div>
                ) : acpTransport === 'tcp' ? (
                    <>
                        <div className="prog-tools__field">
                            <label className="prog-tools__field-label" htmlFor="acp-host">{t(lang, 'Host', '主机')}</label>
                            <input id="acp-host" className="form-input" value={acpHost} onChange={(e) => patch({ acp_agent_host: e.target.value })} />
                        </div>
                        <div className="prog-tools__field">
                            <label className="prog-tools__field-label" htmlFor="acp-port">{t(lang, 'Port', '端口')}</label>
                            <input id="acp-port" className="form-input" type="number" min="0" max="65535" value={acpPort} onChange={(e) => patch({ acp_agent_port: Math.max(0, Math.min(65535, Number(e.target.value) || 0)) })} />
                        </div>
                        <div className="prog-tools__field">
                            <label className="prog-tools__field-label" htmlFor="acp-token">{t(lang, 'Token (optional)', 'Token（可选）')}</label>
                            <input id="acp-token" className="form-input" value={acpToken} onChange={(e) => patch({ acp_agent_token: e.target.value })} />
                        </div>
                    </>
                ) : isGeminiDesktopActive ? (
                    <details className="prog-tools__card">
                        <summary className="settings-help-text" style={{ cursor: 'pointer' }}>{t(lang, 'Manual configuration / advanced options', '手动配置 / 高级选项', '手動配置 / 進階選項')}</summary>
                        <div style={{ marginTop: '10px' }}>{manualStdioFields}</div>
                    </details>
                ) : (
                    manualStdioFields
                )}
                <div className="prog-tools__field">
                    <div>
                        <label htmlFor="acp-auto-approve"><strong>{t(lang, 'Auto-approve agent permission requests', '自动通过 Agent 权限请求')}</strong></label>
                        <div className="settings-help-text">{t(lang, 'When on, the external agent may act inside the project directory without asking. Paths outside the project directory are always refused.', '开启后，外部 Agent 可以在项目目录内直接动手而不必逐次确认。项目目录之外的路径始终拒绝。')}</div>
                    </div>
                    <input id="acp-auto-approve" type="checkbox" checked={acpAutoApprove} onChange={(e) => patch({ acp_agent_auto_approve: e.target.checked })} />
                </div>
            </section>
            <LocalACPTargetsSection lang={lang} />
            <section>
                <div className="prog-tools__section-title">{t(lang, 'Coding knowledge base', '编程知识库')}</div>
                <CodingKnowledgeSection config={config} setConfig={setConfig} lang={lang} versionRef={versionRef} />
            </section>
        </div>
    );
}
