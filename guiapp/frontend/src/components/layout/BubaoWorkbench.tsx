import { useEffect, useRef, useState, useSyncExternalStore, type KeyboardEvent } from "react";
import { BubaoCreateTask, BubaoSendTaskCommand, BubaoStopTask, CancelAIAssistantSessionForSession, CreateScheduledTask, PauseScheduledTask, SelectAIAssistantFiles, SetBubaoPetWorking } from "../../../wailsjs/go/main/App";
import { EventsEmit } from "../../../wailsjs/runtime";
import { useTextCompositionGuard } from "../ai/useTextCompositionGuard";
import { useVoiceInput } from "../ai/useVoiceInput";
import { EVENT_PROJECT_TASK_ACTIVATE } from "../../constants/events";
import { localizeText } from "../../i18n";
import { getPetSkinOption } from "../petSkins";
import {
    applyStewardTaskStatus,
    attachStewardProjectPath,
    attachStewardScheduleId,
    catalogTaskLooksCancelled,
    catalogTaskLooksFinished,
    clipStewardDraft,
    commitStewardPlan,
    displayPet,
    getStewardTasks,
    holdStewardFinishUntilLive,
    latestStewardTaskWithPath,
    noteResumedTasks,
    planStewardTurn,
    resolveBubaoModel,
    resumeLimit,
    resumeUtterance,
    unfinishedResumeTargets,
    releaseStewardFinishHold,
    sameStewardPath,
    stewardFinishHeldUntilLive,
    stewardPathIsLive,
    stewardCreatePrompt,
    stewardFileKind,
    stewardSessionKey,
    subscribeStewardTasks,
    type BubaoProfileRef,
    type BubaoProviderRef,
    type StewardFile,
    type StewardPlan,
    type StewardTask,
} from "./bubaoSteward";

export interface BubaoCatalogTask {
    name?: string;
    project_path?: string;
    status?: string;
    has_output?: boolean;
    active_workflow?: { status?: string; phase?: string; pending_review?: boolean } | null;
    last_activity?: string;
}

export interface BubaoSavedPet {
    skin?: string;
    enabled?: boolean;
}

function fileNameFromPath(path: string): string {
    const trimmed = path.trim().replace(/[\\/]+$/, "");
    const slash = Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\"));
    return slash >= 0 ? trimmed.slice(slash + 1) : trimmed;
}

/** Status-pill tone: running is live, the settled words each get a quieter
    distinct wash, and 需要处理 is the one genuine needs-action state (amber);
    anything unrecognized stays the neutral settle. */
function bubaoStatusTone(status: string): string {
    if (status === "进行中") return "running";
    if (status === "待处理") return "pending";
    if (status === "已暂停") return "paused";
    if (status === "已取消") return "cancelled";
    if (status === "已完成") return "done";
    if (status === "需要处理") return "attention";
    return "settle";
}

interface Bubble {
    role: "user" | "assistant";
    text: string;
}

const LIVE_PATHS_EMPTY: readonly string[] = [];

interface Props {
    lang?: string;
    underlyingTabId?: string | null;
    tasks?: BubaoCatalogTask[];
    /** Catalog paths that are executing right now. Leftover output on one of
     * these must not flip the board row to 已完成. */
    livePaths?: readonly string[];
    savedPet?: BubaoSavedPet;
    profile?: BubaoProfileRef | null;
    providers?: BubaoProviderRef[];
    availability?: string;
    onOpenTask: (projectPath: string) => void;
    onClose: () => void;
}

export function BubaoWorkbench({
    lang,
    underlyingTabId,
    tasks: catalog = [],
    livePaths,
    savedPet,
    profile,
    providers = [],
    availability = "",
    onOpenTask,
    onClose,
}: Props) {
    const stewardTasks = useSyncExternalStore(subscribeStewardTasks, getStewardTasks, getStewardTasks);
    const [draft, setDraft] = useState("");
    const [attached, setAttached] = useState<StewardFile[]>([]);
    const [bubbles, setBubbles] = useState<Bubble[]>([]);
    const [pending, setPending] = useState<StewardPlan | null>(null);
    const [working, setWorking] = useState(false);
    const [effects, setEffects] = useState<string[]>([]);
    const draftRef = useRef<HTMLTextAreaElement>(null);
    const logRef = useRef<HTMLDivElement>(null);
    const cancelBtnRef = useRef<HTMLButtonElement>(null);
    const confirmBtnRef = useRef<HTMLButtonElement>(null);
    const pendingRef = useRef<StewardPlan | null>(null);
    const pendingFilesRef = useRef<StewardFile[]>([]);
    const workingRef = useRef(false);
    const busyRef = useRef(false);

    const voice = useVoiceInput((spoken) => {
        setDraft((prev) => clipStewardDraft(`${prev}${spoken}`));
    }, undefined, { petIntegration: false, externalStartEvent: false, commandFilter: false });
    const textComposition = useTextCompositionGuard();

    const board = [...stewardTasks].sort((a, b) => b.recency - a.recency);
    const pet = displayPet(savedPet, working || pending != null);
    const model = resolveBubaoModel(profile, providers, availability);
    const title = localizeText(lang, "Bubao workbench", "布宝工作台", "布寶工作台");

    useEffect(() => {
        const live = livePaths ?? LIVE_PATHS_EMPTY;
        for (const task of getStewardTasks()) {
            if (!task.projectPath) continue;
            if (stewardPathIsLive(task.projectPath, live)) {
                releaseStewardFinishHold(task.projectPath);
                if (task.status === "已完成") applyStewardTaskStatus(task.id, "进行中");
                continue;
            }
            if (task.status !== "进行中") continue;
            // Resume already told this row to keep going. The catalog finish bit
            // is the earlier run, so it waits until the path has been live again.
            if (stewardFinishHeldUntilLive(task.projectPath)) continue;
            const hit = catalog.find((item) => sameStewardPath(item.project_path, task.projectPath));
            // Cancel is terminal. A resume hold still blocks it, and the live
            // branch above does not turn 已取消 back into 进行中.
            if (hit && catalogTaskLooksCancelled(hit)) {
                applyStewardTaskStatus(task.id, "已取消");
                continue;
            }
            if (hit && catalogTaskLooksFinished(hit)) applyStewardTaskStatus(task.id, "已完成");
        }
    }, [catalog, stewardTasks, livePaths]);

    useEffect(() => {
        const log = logRef.current;
        if (!log || bubbles.length === 0) return;
        log.scrollTop = log.scrollHeight;
    }, [bubbles]);

    // Opening the cover must land focus inside it: keyboard users otherwise
    // stay on body, and focusing the composer means the first message can be
    // typed immediately. The confirm dialog re-routes focus when it appears.
    useEffect(() => {
        draftRef.current?.focus({ preventScroll: true });
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    useEffect(() => {
        if (!pending) return;
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.key !== "Escape") return;
            event.preventDefault();
            cancel();
        };
        document.addEventListener("keydown", onKey);
        cancelBtnRef.current?.focus();
        return () => {
            document.removeEventListener("keydown", onKey);
            if (draftRef.current && document.contains(draftRef.current)) draftRef.current.focus();
        };
        // cancel reads refs only; re-binding on every pending identity is enough.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [pending]);

    async function finish(plan: StewardPlan, files: StewardFile[]) {
        const result = commitStewardPlan(plan, { confirmed: true, files });
        setEffects(result.effects);
        if (result.effects.includes("resume")) {
            const targets = plan.resumeTargets || [];
            for (const target of targets) {
                const hit = catalog.find((item) => sameStewardPath(item.project_path, target.projectPath));
                if (hit && catalogTaskLooksFinished(hit)) holdStewardFinishUntilLive(target.projectPath);
            }
            noteResumedTasks(targets);
            for (const target of targets) {
                try {
                    await BubaoSendTaskCommand(target.projectPath, plan.goal);
                } catch {
                    // The board already shows the task continuing.
                }
            }
            return;
        }
        if (result.effects.includes("command")) {
            const victim = latestStewardTaskWithPath();
            if (victim?.projectPath) {
                try {
                    await BubaoSendTaskCommand(victim.projectPath, plan.goal);
                } catch {
                    // The existing task stays as it was.
                }
            }
            return;
        }
        if (result.effects.includes("delete")) {
            const victim = latestStewardTaskWithPath(result.task?.id);
            if (victim?.projectPath) {
                try {
                    await BubaoStopTask(victim.projectPath);
                } catch {
                    // The board still records the cancellation.
                }
                applyStewardTaskStatus(victim.id, "已取消");
            }
            return;
        }
        const task = result.task;
        if (!task) return;
        const createsTask = result.effects.some((effect) => (
            effect === "create_task"
            || effect === "config"
            || effect === "manage_local"
            || effect === "manage_cloud"
            || effect === "manage_mbot"
        ));
        if (createsTask) {
            try {
                const view = await BubaoCreateTask(plan.name, stewardCreatePrompt(plan.goal, files), plan.mode, "", plan.location);
                const path = String(view?.project_path || "");
                if (path) attachStewardProjectPath(task.id, path);
                if (catalogTaskLooksFinished({ status: String(view?.status || "") })) {
                    applyStewardTaskStatus(task.id, "已完成");
                }
            } catch {
                // The row stays, but it is not running. A path-less 进行中 row
                // would be the next pause, and the real task would keep going.
                applyStewardTaskStatus(task.id, "需要处理");
                setBubbles((prev) => [
                    ...prev,
                    { role: "assistant", text: localizeText(
                        lang,
                        "That task did not come up, so I marked it needs attention.",
                        "这项任务没有建起来，所以我把它标成需要处理。",
                        "這項任務沒有建起來，所以我把它標成需要處理。",
                    ) },
                ]);
            }
        }
        if (result.effects.includes("schedule") && plan.hour != null && plan.minute != null) {
            try {
                // -1 is the scheduler's every-day sentinel, same as the schedule panel.
                const id = await CreateScheduledTask(
                    plan.name,
                    plan.goal,
                    plan.hour,
                    plan.minute,
                    -1,
                    -1,
                    0,
                    "",
                    "",
                    "process",
                );
                if (id) attachStewardScheduleId(task.id, String(id));
            } catch {
                // The row stays 待处理 even when the scheduler rejects the slot.
            }
        }
        if (result.effects.includes("pause")) {
            if (task.scheduleId) {
                try {
                    await PauseScheduledTask(task.scheduleId);
                } catch {
                    // The board already shows 已暂停.
                }
            }
            const sessionKey = stewardSessionKey(task.projectPath);
            if (sessionKey) {
                try {
                    await CancelAIAssistantSessionForSession(sessionKey);
                } catch {
                    // The board already shows 已暂停.
                }
            }
        }
    }

    function markIdle() {
        busyRef.current = false;
        workingRef.current = false;
        setWorking(false);
        void SetBubaoPetWorking(false);
    }

    async function send() {
        if (pendingRef.current || busyRef.current) return;
        const text = draft;
        const files = attached.slice();
        if (!text.trim() && files.length === 0) return;
        busyRef.current = true;
        const resumeTargets = resumeUtterance(text)
            ? unfinishedResumeTargets(getStewardTasks(), catalog, resumeLimit(text), livePaths ?? LIVE_PATHS_EMPTY)
            : [];
        const plan = planStewardTurn(text, files, resumeTargets);
        setBubbles((prev) => [
            ...prev,
            { role: "user", text },
            { role: "assistant", text: plan.reply },
        ]);
        setDraft("");
        setAttached([]);
        void SetBubaoPetWorking(true);
        workingRef.current = true;
        setWorking(true);
        if (plan.needsConfirm) {
            pendingRef.current = plan;
            pendingFilesRef.current = files;
            setPending(plan);
            setEffects([]);
            return;
        }
        try {
            await finish(plan, files);
        } finally {
            markIdle();
        }
    }

    async function confirm() {
        const plan = pendingRef.current;
        const files = pendingFilesRef.current;
        if (!plan) return;
        pendingRef.current = null;
        pendingFilesRef.current = [];
        setPending(null);
        try {
            await finish(plan, files);
        } finally {
            markIdle();
        }
    }

    function cancel() {
        pendingRef.current = null;
        pendingFilesRef.current = [];
        setPending(null);
        setEffects([]);
        markIdle();
    }

    function requestClose() {
        if (workingRef.current || pendingRef.current) {
            void SetBubaoPetWorking(false);
        }
        onClose();
    }

    function onDraftKey(event: KeyboardEvent<HTMLTextAreaElement>) {
        if (textComposition.shouldIgnoreKeyDown(event)) return;
        if (event.key !== "Enter" || event.shiftKey) return;
        event.preventDefault();
        void send();
    }

    function trapConfirmFocus(event: KeyboardEvent<HTMLDivElement>) {
        if (event.key !== "Tab") return;
        const first = cancelBtnRef.current;
        const last = confirmBtnRef.current;
        if (!first || !last) return;
        if (event.shiftKey && document.activeElement === first) {
            event.preventDefault();
            last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
            event.preventDefault();
            first.focus();
        }
    }

    async function pickFiles() {
        // WebView2 never sets File.path on an <input type="file">.
        // SelectAIAssistantFiles returns the native dialog paths.
        let selected: string[] | undefined;
        try {
            selected = await SelectAIAssistantFiles();
        } catch {
            return;
        }
        if (!Array.isArray(selected) || selected.length === 0) return;
        const next: StewardFile[] = [];
        for (const raw of selected) {
            const path = typeof raw === "string" ? raw.trim() : "";
            if (!path) continue;
            const name = fileNameFromPath(path);
            if (!name) continue;
            next.push({ name, kind: stewardFileKind(name), path });
        }
        if (next.length === 0) return;
        setAttached((prev) => [...prev, ...next]);
    }

    function removeFile(index: number) {
        setAttached((prev) => prev.filter((_, item) => item !== index));
    }

    function activate(task: StewardTask) {
        let path = task.projectPath;
        if (!path) {
            const hit = catalog.find((item) => {
                const name = item.name || "";
                return !!item.project_path && (name === task.goal || name === task.name);
            });
            path = hit?.project_path || "";
        }
        if (!path) return;
        EventsEmit(EVENT_PROJECT_TASK_ACTIVATE, { projectPath: path, local: true });
        onOpenTask(path);
        onClose();
    }

    return (
        <div
            className="bubao-cover"
            data-testid="bubao-cover"
            data-underlying-tab={underlyingTabId || ""}
            data-pet-skin={pet.skin}
            data-pet-enabled={pet.enabled ? "true" : "false"}
            data-pet-persist="false"
            data-effects={effects.join(",")}
            data-bubao-model={model.model}
            data-model={model.model}
            data-bubao-fallback={model.fellBack ? "true" : "false"}
            data-bubao-official={model.official ? "true" : "false"}
            data-bubao-provider={model.providerId}
        >
            <section className="bubao-workbench" aria-label={title}>
                <div className="bubao-chat">
                    <header className="bubao-chat__bar">
                        <img className="bubao-chat__avatar" src={getPetSkinOption(pet.skin).image} alt="" />
                        <h1>{title}</h1>
                        <button
                            type="button"
                            className="bubao-chat__close"
                            data-testid="bubao-close"
                            aria-label={localizeText(lang, "Close", "关闭", "關閉")}
                            title={localizeText(lang, "Close", "关闭", "關閉")}
                            onClick={requestClose}
                        >
                            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true" focusable="false"><path d="M6 6l12 12M18 6L6 18" /></svg>
                        </button>
                    </header>
                    <div className="bubao-chat__log" ref={logRef} role="log" aria-live="polite">
                        <p className="bubao-bubble" data-role="assistant">{localizeText(lang, "I am Bubao, the steward of MaClaw.", "我是布宝，MaClaw 的管家。", "我是布寶，MaClaw 的管家。")}</p>
                        <p className="bubao-bubble" data-role="assistant">{localizeText(
                            lang,
                            "Hand me task arrangement, system settings, the local assistant, cloud agents, and MBot. I arrange the work. Writing code, editing files, and running commands happen inside the task. I ask before a deletion, a key change, a deploy, or spending.",
                            "任务安排、系统配置、本机助手、云端 Agent 和 MBot，都可以交给我。我负责安排；写代码、改文件、跑命令这些具体的事，交给对应的任务去做。删除、改密钥、部署或花钱之前，我会先问你。",
                            "任務安排、系統設定、本機助手、雲端 Agent 和 MBot，都可以交給我。我負責安排；寫程式、改檔案、跑命令這些具體的事，交給對應的任務去做。刪除、改密鑰、部署或花錢之前，我會先問你。",
                        )}</p>
                        <p className="bubao-bubble" data-role="assistant">{localizeText(lang, "Tell me what to arrange.", "有要安排的，直接跟我说。", "有要安排的，直接跟我說。")}</p>
                        {bubbles.map((bubble, index) => (
                            <p
                                key={`${bubble.role}-${index}`}
                                className="bubao-bubble"
                                data-role={bubble.role}
                                data-testid={bubble.role === "assistant" ? "bubao-reply" : "bubao-user"}
                                data-host-authored="false"
                            >
                                {bubble.text}
                            </p>
                        ))}
                    </div>
                    <div className="bubao-composer">
                        {attached.length > 0 && (
                            <ul className="bubao-files">
                                {attached.map((file, index) => (
                                    <li key={`${file.path}-${index}`} data-testid="bubao-attachment">
                                        <span>{file.name}</span>
                                        <button
                                            type="button"
                                            aria-label={localizeText(lang, `Remove ${file.name}`, `移除${file.name}`, `移除${file.name}`)}
                                            onClick={() => removeFile(index)}
                                        >
                                            ×
                                        </button>
                                    </li>
                                ))}
                            </ul>
                        )}
                        <textarea
                            ref={draftRef}
                            data-testid="bubao-draft"
                            value={draft}
                            aria-label={localizeText(lang, "Tell me what to arrange", "跟我说要安排的事", "跟我說要安排的事")}
                            placeholder={localizeText(lang, "Tell me what to arrange", "跟我说要安排的事", "跟我說要安排的事")}
                            onChange={(event) => setDraft(clipStewardDraft(event.target.value))}
                            onCompositionStart={textComposition.onCompositionStart}
                            onCompositionEnd={textComposition.onCompositionEnd}
                            onKeyDown={onDraftKey}
                        />
                        <div className="bubao-composer__actions">
                            <button type="button" className="bubao-composer__tool" data-testid="bubao-file" onClick={() => { void pickFiles(); }}>
                                {localizeText(lang, "Choose file", "选择文件", "選擇檔案")}
                            </button>
                            <button
                                type="button"
                                className="bubao-composer__tool"
                                data-testid="bubao-voice"
                                aria-pressed={voice.state !== "idle"}
                                onClick={() => { void voice.toggle(); }}
                            >
                                {localizeText(lang, "Voice", "语音", "語音")}
                            </button>
                            <button
                                type="button"
                                className="bubao-composer__send"
                                data-testid="bubao-send"
                                disabled={(!draft.trim() && attached.length === 0) || pending != null || working}
                                onClick={() => { void send(); }}
                            >
                                {localizeText(lang, "Send", "发送", "傳送")}
                            </button>
                        </div>
                    </div>
                </div>
                <aside className="bubao-board" data-testid="bubao-board">
                    <h2>{localizeText(lang, "Tasks", "任务", "任務")}</h2>
                    {board.length === 0 ? (
                        <div className="bubao-board__idle">
                            <img className="bubao-board__pet" src={getPetSkinOption(pet.skin).image} alt="" />
                            <p className="bubao-board__empty">{localizeText(lang, "Tasks I am stewarding show up here", "交给我的任务会出现在这里", "交給我的任務會出現在這裡")}</p>
                            <button type="button" className="bubao-board__new" data-testid="bubao-new-task" onClick={() => draftRef.current?.focus()}>
                                {localizeText(lang, "New task", "新建任务", "新建任務")}
                            </button>
                        </div>
                    ) : board.map((task) => (
                        <button
                            key={task.id}
                            type="button"
                            className="bubao-task"
                            data-testid="bubao-task"
                            data-id={task.id}
                            data-goal={task.goal}
                            data-status={task.status}
                            data-recency={String(task.recency)}
                            data-files={task.referenceFiles.map((file) => file.name).join(",")}
                            data-project-path={task.projectPath}
                            data-host-authored="false"
                            data-hour={task.hour == null ? undefined : String(task.hour)}
                            data-minute={task.minute == null ? undefined : String(task.minute)}
                            onClick={() => activate(task)}
                        >
                            <span>{task.name}</span>
                            <span className="bubao-task__status" data-tone={bubaoStatusTone(task.status)}>{task.status}</span>
                        </button>
                    ))}
                </aside>
            </section>
            {pending && (
                <div
                    className="bubao-confirm"
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="bubao-confirm-question"
                    onClick={cancel}
                    onKeyDown={trapConfirmFocus}
                >
                    <div className="bubao-confirm__card" onClick={(event) => event.stopPropagation()}>
                        <p id="bubao-confirm-question">{pending.reply}</p>
                        <div className="bubao-confirm__actions">
                            <button type="button" ref={cancelBtnRef} data-testid="bubao-cancel" onClick={cancel}>
                                {localizeText(lang, "Cancel", "取消", "取消")}
                            </button>
                            <button type="button" ref={confirmBtnRef} data-testid="bubao-confirm" onClick={() => { void confirm(); }}>
                                {localizeText(lang, "Confirm", "确认", "確認")}
                            </button>
                        </div>
                    </div>
                </div>
            )}
        </div>
    );
}
