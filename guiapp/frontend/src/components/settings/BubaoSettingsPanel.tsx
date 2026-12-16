import { useEffect, useState } from 'react';
import { corelib } from '../../../wailsjs/go/models';
import { localizeText } from '../../i18n';

type BubaoSettingsPanelProps = {
    config: corelib.AppConfig | null;
    lang: string;
    saveRemoteConfigField: (patch: Record<string, any>) => void;
};

/** 没设置时用几次：两轮够修掉一次手滑，不至于把时间全烧在同一个坑上。 */
const DEFAULT_RETRY_LIMIT = 2;
/** 上限：每一轮都是任务真跑一遍，次数得小。 */
const MAX_RETRY_LIMIT = 10;
/** 布宝同时执行的任务上限（P2-1）：默认 4 是保守占位，范围 1–16。 */
const DEFAULT_MAX_CONCURRENT = 4;
const MIN_MAX_CONCURRENT = 1;
const MAX_MAX_CONCURRENT = 16;

type PatrolCadenceKind = "daily" | "every";

interface PatrolDraft {
    enabled: boolean;
    mode: string;
    cadenceKind: PatrolCadenceKind;
    dailyTime: string;
    everyHours: string;
    scope: string;
    projects: string;
    lines: string;
    catchUpOnStartup: boolean;
}

function patrolCadenceFromConfig(cadence: unknown): { cadenceKind: PatrolCadenceKind; dailyTime: string; everyHours: string } {
    const raw = typeof cadence === "string" ? cadence.trim().toLowerCase() : "";
    if (raw.startsWith("every")) {
        const match = raw.match(/(\d+)/);
        const parsed = match ? Number(match[1]) : 3;
        const hours = Number.isFinite(parsed) ? Math.max(1, Math.min(24, parsed)) : 3;
        return { cadenceKind: "every", dailyTime: "09:00", everyHours: String(hours) };
    }
    const time = raw.startsWith("daily@") ? raw.slice("daily@".length).trim() : "09:00";
    return { cadenceKind: "daily", dailyTime: /^\d{2}:\d{2}$/.test(time) ? time : "09:00", everyHours: "3" };
}

function patrolSplitList(value: string): string[] {
    return value.split(/[,，\n]/).map((item) => item.trim()).filter(Boolean);
}

function patrolDraftFromConfig(raw: any): PatrolDraft {
    const cadence = patrolCadenceFromConfig(raw?.cadence);
    return {
        enabled: raw?.enabled === true,
        mode: typeof raw?.mode === "string" && raw.mode ? raw.mode : "suggest",
        cadenceKind: cadence.cadenceKind,
        dailyTime: cadence.dailyTime,
        everyHours: cadence.everyHours,
        scope: typeof raw?.scope === "string" && raw.scope ? raw.scope : "all",
        projects: Array.isArray(raw?.projects) ? raw.projects.join(", ") : "",
        lines: Array.isArray(raw?.lines) ? raw.lines.join(", ") : "",
        catchUpOnStartup: raw?.catch_up_on_startup === true,
    };
}

/** 布宝设置。
 *
 * 四张卡：外观（标题栏宠物动画）、任务照看（异常失败后的自动重试）、
 * 启动声音和定时巡场（P1-4，bubao_patrol_config 结构化对象）。
 * 开关直接读写 config 里对应的键，保存走 saveRemoteConfigField（乐观更新
 * + PatchConfigFields），输入框保留本地 draft 以免逐字保存。
 */
export const BubaoSettingsPanel = ({ config, lang, saveRemoteConfigField }: BubaoSettingsPanelProps) => {
    const stored = (config as any)?.bubao_retry_limit;
    // 0 是有意义的答案（不自动重试），null 才是没设置。
    const limit = typeof stored === 'number' && Number.isFinite(stored) ? stored : DEFAULT_RETRY_LIMIT;
    const [draft, setDraft] = useState<string>(String(limit));

    // 配置从别处改回来时（同步、切换面板），输入框跟着走。
    useEffect(() => {
        setDraft(String(limit));
    }, [limit]);

    // 并发与排队（P2-1）。
    const storedConcurrent = (config as any)?.bubao_max_concurrent_tasks;
    const maxConcurrent = typeof storedConcurrent === 'number' && Number.isFinite(storedConcurrent)
        ? Math.max(MIN_MAX_CONCURRENT, Math.min(MAX_MAX_CONCURRENT, Math.round(storedConcurrent)))
        : DEFAULT_MAX_CONCURRENT;
    const [concurrentDraft, setConcurrentDraft] = useState<string>(String(maxConcurrent));
    useEffect(() => {
        setConcurrentDraft(String(maxConcurrent));
    }, [maxConcurrent]);
    const queueRestoreOnRestart = (config as any)?.bubao_queue_restore_on_restart === true;

    // 标题栏宠物动画：null（没设置）与 true 都是动，显式 false 才是静止。
    const titlePetAnimated = (config as any)?.bubao_title_pet_animated !== false;

    // 定时巡场（P1-4）：本地 draft 跟随后端配置回填；每次改动先校验再保存，
    // 避免把不合法（如 scope=projects 但清单为空）的中间态发给宿主被拒。
    const storedPatrol = (config as any)?.bubao_patrol_config;
    const storedPatrolKey = JSON.stringify(storedPatrol ?? null);
    const [patrol, setPatrol] = useState<PatrolDraft>(() => patrolDraftFromConfig(storedPatrol));
    useEffect(() => {
        setPatrol(patrolDraftFromConfig((config as any)?.bubao_patrol_config));
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [storedPatrolKey]);

    const commitPatrol = (patch: Partial<PatrolDraft>) => {
        const next = { ...patrol, ...patch };
        setPatrol(next);
        const projects = patrolSplitList(next.projects);
        const lines = patrolSplitList(next.lines);
        if (next.scope === "projects" && projects.length === 0) return;
        if (next.scope === "lines" && lines.length === 0) return;
        const hours = Number(next.everyHours);
        if (next.cadenceKind === "every" && (!Number.isFinite(hours) || hours < 1 || hours > 24)) return;
        const time = next.dailyTime.trim();
        if (next.cadenceKind === "daily" && !/^\d{2}:\d{2}$/.test(time)) return;
        const cadence = next.cadenceKind === "daily" ? "daily@" + time : "every " + Math.round(hours) + " h";
        saveRemoteConfigField({
            bubao_patrol_config: {
                enabled: next.enabled,
                mode: next.mode,
                cadence,
                scope: next.scope,
                projects,
                lines,
                catch_up_on_startup: next.catchUpOnStartup,
            },
        });
    };

    const commit = (raw: string) => {
        const parsed = Number(raw);
        const next = Number.isFinite(parsed)
            ? Math.max(0, Math.min(MAX_RETRY_LIMIT, Math.round(parsed)))
            : DEFAULT_RETRY_LIMIT;
        setDraft(String(next));
        saveRemoteConfigField({ bubao_retry_limit: next });
    };

    const commitConcurrent = (raw: string) => {
        const parsed = Number(raw);
        const next = Number.isFinite(parsed)
            ? Math.max(MIN_MAX_CONCURRENT, Math.min(MAX_MAX_CONCURRENT, Math.round(parsed)))
            : DEFAULT_MAX_CONCURRENT;
        setConcurrentDraft(String(next));
        saveRemoteConfigField({ bubao_max_concurrent_tasks: next });
    };

    return (
        <div className="settings-panel bubao-settings-panel">
            <header className="settings-panel-header">
                <div>
                    <h3 className="settings-panel-title">{localizeText(lang, 'Bubao', '布宝', '布寶')}</h3>
                    <p className="settings-panel-desc">
                        {localizeText(
                            lang,
                            'Hand a task out, and Bubao watches it for you: appearance and how it reacts to a failure live here.',
                            '把活交待出去，布宝替你盯着；它的外观和失败后的处置都在这里设置。',
                            '把活交待出去，布寶替你盯著；它的外觀和失敗後的處置都在這裡設定。',
                        )}
                    </p>
                </div>
            </header>
            <section className="bubao-settings-card">
                <header className="bubao-settings-card-head">
                    <h4>{localizeText(lang, 'Appearance', '外观', '外觀')}</h4>
                    <p>{localizeText(lang, 'The mascot on the Bubao workbench title bar.', '布宝工作台标题栏上的形象。', '布寶工作臺標題欄上的形象。')}</p>
                </header>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-title-pet-animated">{localizeText(lang, 'Pet Animation', '宠物动画', '寵物動畫')}</label></h5>
                        <p>{localizeText(lang, 'When on, the title-bar pet walks along the bar; when off it stays a still portrait.', '开启时，标题栏的宠物会在标题栏里走动；关闭后只显示一个静止的宠物形象。', '開啟時，標題欄的寵物會在標題欄裡走動；關閉後只顯示一個靜止的寵物形象。')}</p>
                    </div>
                    <div className="bubao-setting-control bubao-setting-control--switch">
                        <label className="proxy-settings-switch">
                            <input
                                id="bubao-title-pet-animated"
                                type="checkbox"
                                role="switch"
                                data-testid="bubao-title-pet-animated"
                                checked={titlePetAnimated}
                                onChange={(event) => saveRemoteConfigField({ bubao_title_pet_animated: event.target.checked })}
                            />
                            <span aria-hidden="true" />
                        </label>
                    </div>
                </div>
                <div className="bubao-settings-help-row">
                    <span>
                        {localizeText(
                            lang,
                            'The global pet motion switches in Settings → Pet also apply: with motion disabled there, every pet surface stays still.',
                            '同时遵循 设置 → 宠物 的动作动画总开关：那里关闭后，任何位置的宠物都不会动。',
                            '同時遵循 設定 → 寵物 的動作動畫總開關：那裡關閉後，任何位置的寵物都不會動。',
                        )}
                    </span>
                </div>
            </section>

            <section className="bubao-settings-card">
                <header className="bubao-settings-card-head">
                    <h4>{localizeText(lang, 'Task Care', '任务照看', '任務照看')}</h4>
                    <p>{localizeText(lang, 'What Bubao does when a task it handed out fails or stalls.', '布宝交待出去的任务失败或停滞时的处理方式。', '布寶交待出去的任務失敗或停滯時的處理方式。')}</p>
                </header>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-retry-limit">{localizeText(lang, 'Automatic Retries', '自动重试次数', '自動重試次數')}</label></h5>
                        <p>{localizeText(lang, 'Each retry is a real run of the task; 0 turns the automatic retry off.', '每一轮重试都是任务真跑一遍；0 表示不自动重试。', '每一輪重試都是任務真跑一遍；0 表示不自動重試。')}</p>
                    </div>
                    <div className="bubao-setting-control">
                        <input
                            id="bubao-retry-limit"
                            className="form-input bubao-settings-number"
                            data-testid="bubao-retry-limit"
                            type="number"
                            min={0}
                            max={MAX_RETRY_LIMIT}
                            step={1}
                            value={draft}
                            onChange={(e) => setDraft(e.target.value)}
                            onBlur={(e) => commit(e.target.value)}
                            title={localizeText(
                                lang,
                                'How many times Bubao retries a task that failed or stalled. 0 turns the automatic retry off: the failure is reported straight away.',
                                '任务失败或停滞后，布宝自动重试几次。设为 0 表示不自动重试，失败直接报告。',
                                '任務失敗或停滯後，布寶自動重試幾次。設為 0 表示不自動重試，失敗直接報告。',
                            )}
                        />
                    </div>
                </div>
                <div className="bubao-settings-help-row">
                    <span>
                        {localizeText(
                            lang,
                            'Bubao watches the tasks it handed out. When one fails or stalls it retries on its own; once the retries are used up it reports the problem and asks you to take over the task yourself. The intermediate retries are not reported.',
                            '布宝会盯着自己交待出去的任务。任务失败或停滞时它自己重试；次数用完后，它会报告问题并请你亲自接管这个任务。中间的重试不会打扰你。',
                            '布寶會盯著自己交待出去的任務。任務失敗或停滯時它自己重試；次數用完後，它會報告問題並請你親自接管這個任務。中間的重試不會打擾你。',
                        )}
                    </span>
                </div>
            </section>

            <section className="bubao-settings-card">
                <header className="bubao-settings-card-head">
                    <h4>{localizeText(lang, 'Concurrency & Queue', '并发与排队', '並發與排隊')}</h4>
                    <p>{localizeText(lang, 'How many tasks Bubao runs at once. Extra tasks wait in line as Queued and start in dispatch order when the tasks ahead finish.', '布宝同时执行的任务数；超出上限的新任务显示「排队中」，前面的任务结束后按派发顺序自动开始。', '布寶同時執行的任務數；超出上限的新任務顯示「排隊中」，前面的任務結束後按派發順序自動開始。')}</p>
                </header>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-max-concurrent-tasks">{localizeText(lang, 'Max Concurrent Tasks', '同时执行上限', '同時執行上限')}</label></h5>
                        <p>{localizeText(lang, 'Range 1–16, default 4.', '范围 1–16，默认 4。', '範圍 1–16，預設 4。')}</p>
                    </div>
                    <div className="bubao-setting-control">
                        <input
                            id="bubao-max-concurrent-tasks"
                            className="form-input bubao-settings-number"
                            data-testid="bubao-max-concurrent-tasks"
                            type="number"
                            min={MIN_MAX_CONCURRENT}
                            max={MAX_MAX_CONCURRENT}
                            step={1}
                            value={concurrentDraft}
                            onChange={(e) => setConcurrentDraft(e.target.value)}
                            onBlur={(e) => commitConcurrent(e.target.value)}
                        />
                    </div>
                </div>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-queue-restore">{localizeText(lang, 'Restore queued tasks after restart', '重启后恢复排队任务', '重啟後恢復排隊任務')}</label></h5>
                        <p>{localizeText(lang, 'Off by default: queued tasks that never started are not kept after a restart. When on, they are restored from the local queue file.', '默认关闭：重启后未开始的排队任务不保留。打开后会从本地队列文件恢复未开始的排队任务。', '預設關閉：重啟後未開始的排隊任務不保留。打開後會從本地佇列檔案恢復未開始的排隊任務。')}</p>
                    </div>
                    <div className="bubao-setting-control bubao-setting-control--switch">
                        <label className="proxy-settings-switch">
                            <input
                                id="bubao-queue-restore"
                                type="checkbox"
                                role="switch"
                                data-testid="bubao-queue-restore"
                                checked={queueRestoreOnRestart}
                                onChange={(event) => saveRemoteConfigField({ bubao_queue_restore_on_restart: event.target.checked })}
                            />
                            <span aria-hidden="true" />
                        </label>
                    </div>
                </div>
                <div className="bubao-settings-help-row">
                    <span>
                        {localizeText(
                            lang,
                            'Queued tasks are not running yet: they show as Queued, are not watched as running or waiting for you, and cancelling one removes it without creating any task files. By default, queued tasks that had not started are not kept after a restart.',
                            '排队中的任务还没有开始执行：只显示「排队中」，不会被当成进行中或在等你，取消排队直接移除、不留下空目录。默认重启后未开始的排队任务不保留。',
                            '排隊中的任務還沒有開始執行：只顯示「排隊中」，不會被當成進行中或在等你，取消排隊直接移除、不留下空目錄。預設重啟後未開始的排隊任務不保留。',
                        )}
                    </span>
                </div>
            </section>

            <section className="bubao-settings-card">
                <header className="bubao-settings-card-head">
                    <h4>{localizeText(lang, 'Scheduled Patrol', '定时巡场', '定時巡場')}</h4>
                    <p>{localizeText(lang, 'At the set time Bubao wakes up on its own, looks over the task board, task progress and open incidents, and puts what it found back in the main chat. Off by default; nothing is created or changed until you confirm.', '到点布宝自己醒来巡一遍任务板、任务进度与未结异常，把看到的和可选的调整建议摆回主对话。默认关闭；派活要你点头确认，不会自动建任务或改任务。', '到點布寶自己醒來巡一遍任務板、任務進度與未結異常，把看到的和可選的調整建議擺回主對話。預設關閉；派活要你點頭確認，不會自動建任務或改任務。')}</p>
                </header>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-patrol-enabled">{localizeText(lang, 'Enable Patrol', '开启定时巡场', '開啟定時巡場')}</label></h5>
                        <p>{localizeText(lang, 'Needs the computer awake and the app running. Missed slots are skipped by default; turn on catch-up to run once on the next start.', '需要电脑保持唤醒且客户端在运行。错过时段默认不补跑，打开「启动补跑一次」后才补。', '需要電腦保持喚醒且用戶端在執行。錯過時段預設不補跑，打開「啟動補跑一次」後才補。')}</p>
                    </div>
                    <div className="bubao-setting-control bubao-setting-control--switch">
                        <label className="proxy-settings-switch">
                            <input
                                id="bubao-patrol-enabled"
                                type="checkbox"
                                role="switch"
                                data-testid="bubao-patrol-enabled"
                                checked={patrol.enabled}
                                onChange={(event) => commitPatrol({ enabled: event.target.checked })}
                            />
                            <span aria-hidden="true" />
                        </label>
                    </div>
                </div>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-patrol-mode">{localizeText(lang, 'Mode', '巡场模式', '巡場模式')}</label></h5>
                        <p>{localizeText(lang, 'Observe stays silent; Summary + suggestions reports in chat; Summary + suggestion cards also shows cards you confirm one by one before anything is dispatched.', '静默只记录；摘要 + 建议在对话里报告；摘要 + 建议卡还会摆出可逐条确认的建议卡，确认后才会派活。', '靜默只記錄；摘要 + 建議在對話裡報告；摘要 + 建議卡還會擺出可逐條確認的建議卡，確認後才會派活。')}</p>
                    </div>
                    <div className="bubao-setting-control">
                        <select
                            id="bubao-patrol-mode"
                            className="form-input"
                            data-testid="bubao-patrol-mode"
                            value={patrol.mode}
                            onChange={(event) => commitPatrol({ mode: event.target.value })}
                        >
                            <option value="observe">{localizeText(lang, 'Observe (silent)', '静默', '靜默')}</option>
                            <option value="suggest">{localizeText(lang, 'Summary + suggestions', '摘要 + 建议', '摘要 + 建議')}</option>
                            <option value="confirm_dispatch">{localizeText(lang, 'Summary + suggestion cards', '摘要 + 建议卡', '摘要 + 建議卡')}</option>
                        </select>
                    </div>
                </div>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-patrol-cadence-kind">{localizeText(lang, 'When', '巡场时间', '巡場時間')}</label></h5>
                        <p>{localizeText(lang, 'A local time every day, or every N hours (1–24).', '按本机时区每天固定时刻，或每隔 N 小时（1–24）。', '按本機時區每天固定時刻，或每隔 N 小時（1–24）。')}</p>
                    </div>
                    <div className="bubao-setting-control bubao-setting-control--cadence">
                        <select
                            id="bubao-patrol-cadence-kind"
                            className="form-input"
                            data-testid="bubao-patrol-cadence-kind"
                            value={patrol.cadenceKind}
                            onChange={(event) => commitPatrol({ cadenceKind: event.target.value === 'every' ? 'every' : 'daily' })}
                        >
                            <option value="daily">{localizeText(lang, 'Daily at', '每天', '每天')}</option>
                            <option value="every">{localizeText(lang, 'Every N hours', '每隔 N 小时', '每隔 N 小時')}</option>
                        </select>
                        {patrol.cadenceKind === 'daily' ? (
                            <input
                                id="bubao-patrol-daily-time"
                                className="form-input bubao-settings-number"
                                data-testid="bubao-patrol-daily-time"
                                type="time"
                                aria-label={localizeText(lang, 'Daily patrol time', '每天巡场时刻', '每天巡場時刻')}
                                value={patrol.dailyTime}
                                onChange={(event) => commitPatrol({ dailyTime: event.target.value })}
                            />
                        ) : (
                            <input
                                id="bubao-patrol-every-hours"
                                className="form-input bubao-settings-number"
                                data-testid="bubao-patrol-every-hours"
                                type="number"
                                min={1}
                                max={24}
                                step={1}
                                aria-label={localizeText(lang, 'Patrol interval in hours (1-24)', '巡场间隔小时数（1–24）', '巡場間隔小時數（1–24）')}
                                value={patrol.everyHours}
                                onChange={(event) => commitPatrol({ everyHours: event.target.value })}
                            />
                        )}
                    </div>
                </div>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-patrol-scope">{localizeText(lang, 'Scope', '巡场范围', '巡場範圍')}</label></h5>
                        <p>{localizeText(lang, 'All tasks, only the chosen projects, or only the chosen lines.', '全部任务、只看选定的项目，或只看选定的工作线。', '全部任務、只看選定的專案，或只看選定的工作線。')}</p>
                    </div>
                    <div className="bubao-setting-control">
                        <select
                            id="bubao-patrol-scope"
                            className="form-input"
                            data-testid="bubao-patrol-scope"
                            value={patrol.scope}
                            onChange={(event) => commitPatrol({ scope: event.target.value })}
                        >
                            <option value="all">{localizeText(lang, 'All', '全部', '全部')}</option>
                            <option value="projects">{localizeText(lang, 'Chosen projects', '指定项目', '指定專案')}</option>
                            <option value="lines">{localizeText(lang, 'Chosen lines', '指定工作线', '指定工作線')}</option>
                        </select>
                    </div>
                </div>
                {patrol.scope === 'projects' ? (
                    <div className="bubao-setting-row bubao-setting-row--wide">
                        <div className="bubao-setting-copy">
                            <h5><label htmlFor="bubao-patrol-projects">{localizeText(lang, 'Projects', '项目名或目录', '專案名稱或目錄')}</label></h5>
                            <p>{localizeText(lang, 'Separate several with commas.', '多个用逗号分隔。', '多個用逗號分隔。')}</p>
                        </div>
                        <div className="bubao-setting-control">
                            <input
                                id="bubao-patrol-projects"
                                className="form-input"
                                data-testid="bubao-patrol-projects"
                                type="text"
                                value={patrol.projects}
                                onChange={(event) => commitPatrol({ projects: event.target.value })}
                            />
                        </div>
                    </div>
                ) : null}
                {patrol.scope === 'lines' ? (
                    <div className="bubao-setting-row bubao-setting-row--wide">
                        <div className="bubao-setting-copy">
                            <h5><label htmlFor="bubao-patrol-lines">{localizeText(lang, 'Lines', '工作线', '工作線')}</label></h5>
                            <p>{localizeText(lang, 'Separate several with commas.', '多个用逗号分隔。', '多個用逗號分隔。')}</p>
                        </div>
                        <div className="bubao-setting-control">
                            <input
                                id="bubao-patrol-lines"
                                className="form-input"
                                data-testid="bubao-patrol-lines"
                                type="text"
                                value={patrol.lines}
                                onChange={(event) => commitPatrol({ lines: event.target.value })}
                            />
                        </div>
                    </div>
                ) : null}
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-patrol-catch-up">{localizeText(lang, 'Catch up once on startup', '启动补跑一次', '啟動補跑一次')}</label></h5>
                        <p>{localizeText(lang, 'When on, a slot missed while the app was closed runs once after the next start. Off by default.', '打开后，应用没开着而错过的时段在下次启动后补跑一次。默认关闭。', '打開後，應用沒開著而錯過的時段在下次啟動後補跑一次。預設關閉。')}</p>
                    </div>
                    <div className="bubao-setting-control bubao-setting-control--switch">
                        <label className="proxy-settings-switch">
                            <input
                                id="bubao-patrol-catch-up"
                                type="checkbox"
                                role="switch"
                                data-testid="bubao-patrol-catch-up"
                                checked={patrol.catchUpOnStartup}
                                onChange={(event) => commitPatrol({ catchUpOnStartup: event.target.checked })}
                            />
                            <span aria-hidden="true" />
                        </label>
                    </div>
                </div>
                <div className="bubao-settings-help-row">
                    <span>
                        {localizeText(
                            lang,
                            'Patrol only reports and suggests; creating a task or adjusting an old one always waits for your confirmation on the suggestion card. Confirmed new tasks use the workbench authorization tier you have selected right now.',
                            '巡场只报告和建议；新建任务或调整旧任务都要在建议卡上点头后宿主才动手，确认后新建的任务取工作台当前授权档位。',
                            '巡場只報告和建議；新建任務或調整舊任務都要在建議卡上點頭後宿主才動手，確認後新建的任務取工作台目前授權檔位。',
                        )}
                    </span>
                </div>
            </section>
        </div>
    );
};
