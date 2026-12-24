// 布宝工作台：任务信息编辑。
//
// 图片里那一幕正是这个入口：布宝替用户派了一个跨两台机器的清理任务，任务
// 挂在「事项」下，说明里刻意不点名；用户后来问「完成没」「还没清除?」——
// 他能改的，是这件活本身的信息。
//
// 这一层管的是**一个任务的哪些字段**：
//
//   - 名字（改名，和板面上行内改名同一个后端）
//   - 说明（用户当初交待的那句 —— 结果好坏是拿它量的）
//   - 工作目录（这件活跑在哪）
//   - 模型（这一件用哪个模型）
//   - 远端目标（主机、用户、端口、远程目录）
//
// 保存走的是后端那一个统一入口（bubaoDataManage.writeBubaoData），不是
// 各域各调一次 —— 布宝改的和用户在面板上改的是同一件事。
//
// 空字段＝不改那一项：用户没碰的字段不许被写空。

import { useEffect, useId, useRef, useState } from "react";
import { localizeText } from "../../i18n";
import {
    bubaoTaskEditDiff,
    bubaoTaskEditHasChanges,
    readBubaoData,
    writeBubaoData,
} from "./bubaoDataManage";

export interface BubaoTaskEditDialogProps {
    /** 这件活的目录：没有目录的记录动不了。 */
    projectPath: string;
    /** 行上显示的名字。 */
    taskName: string;
    lang?: string;
    onClose: () => void;
    /** 保存成了：布宝要知道，好刷新那一行。 */
    onSaved?: (message: string) => void;
    /** 没做成：把后端的原话给用户看。 */
    onFailed?: (reason: string) => void;
}

/** 一件活现在的信息（从后端读回来的）。 */
interface TaskEditState {
    name: string;
    description: string;
    working_dir: string;
    provider: string;
    model: string;
    ssh_host: string;
    ssh_user: string;
    ssh_port: string;
    ssh_work_dir: string;
}

const EMPTY_TASK_EDIT: TaskEditState = {
    name: "",
    description: "",
    working_dir: "",
    provider: "",
    model: "",
    ssh_host: "",
    ssh_user: "",
    ssh_port: "",
    ssh_work_dir: "",
};

export function BubaoTaskEditDialog({
    projectPath,
    taskName,
    lang,
    onClose,
    onSaved,
    onFailed,
}: BubaoTaskEditDialogProps) {
    const titleId = useId();
    const [state, setState] = useState<TaskEditState>(EMPTY_TASK_EDIT);
    /** 读回来的原值：保存时只送**变了**的那几项。
     *
     * 没有它，弹窗会把读回来的原值原样写回去 —— 那不是改，是白写一遍：
     * 后端会收到一个「什么都没改」的请求，还可能把没碰过的字段写空。
     */
    const [original, setOriginal] = useState<TaskEditState>(EMPTY_TASK_EDIT);
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState("");
    const [remoteOpen, setRemoteOpen] = useState(false);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const savingRef = useRef(saving);
    savingRef.current = saving;

    useEffect(() => {
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === "Escape" && !savingRef.current) {
                event.preventDefault();
                event.stopPropagation();
                onCloseRef.current();
            }
        };
        window.addEventListener("keydown", onKeyDown, true);
        return () => {
            window.removeEventListener("keydown", onKeyDown, true);
        };
    }, []);

    // 读回来的这一件活：拿后端说的为准，不拿行上的旧快照。
    useEffect(() => {
        let alive = true;
        void (async () => {
            try {
                const data = await readBubaoData({ action: "task.read", id: projectPath });
                if (!alive) return;
                const loaded: TaskEditState = {
                    name: String(data?.name || taskName || "").trim(),
                    description: String(data?.description || ""),
                    working_dir: String(data?.working_dir || "").trim(),
                    provider: String(data?.provider || "").trim(),
                    model: String(data?.model || "").trim(),
                    ssh_host: String(data?.ssh_host || "").trim(),
                    ssh_user: String(data?.ssh_user || "").trim(),
                    ssh_port: String(data?.ssh_port || "").trim(),
                    ssh_work_dir: String(data?.ssh_work_dir || "").trim(),
                };
                setState(loaded);
                setOriginal(loaded);
                if (loaded.ssh_host || loaded.ssh_user || loaded.ssh_work_dir) {
                    setRemoteOpen(true);
                }
            } catch (err) {
                if (!alive) return;
                setError(String((err as Error)?.message || err || "").trim());
            } finally {
                if (alive) setLoading(false);
            }
        })();
        return () => {
            alive = false;
        };
    }, [projectPath, taskName]);

    async function save() {
        // 只送变了的那几项：没碰的字段不写回去。
        // 模型那对（服务商 + 模型）和远端目标那组是**整组**送：改了任一头，
        // 整组都去 —— 只送一半要么被后端当成「清掉」，要么钉出一个不搭的组合。
        const fields = bubaoTaskEditDiff(state, original);
        if (!bubaoTaskEditHasChanges(fields)) {
            setError(localizeText(
                lang,
                "Nothing to change.",
                "没有要改的内容。",
                "沒有要改的內容。",
            ));
            return;
        }
        setSaving(true);
        setError("");
        try {
            const result = await writeBubaoData({
                action: "task.edit",
                id: projectPath,
                ...fields,
            });
            const message = String(result?.message || "").trim()
                || localizeText(lang, "Saved.", "改好了。", "改好了。");
            onSaved?.(message);
            onClose();
        } catch (err) {
            const reason = String((err as Error)?.message || err || "").trim();
            setError(reason || localizeText(lang, "Could not save.", "没能改。", "沒能改。"));
            onFailed?.(reason);
        } finally {
            setSaving(false);
        }
    }

    const set = (key: keyof TaskEditState) => (event: { target: { value: string } }) => {
        setState((prev) => ({ ...prev, [key]: event.target.value }));
    };

    // 换了服务商，模型得重新选一个：模型是配着服务商走的，留着上一个服务商的
    // 模型就是钉一个不搭的组合（后端也会拒）。所以这里把模型清空，让用户
    // 明确地选一个。
    const setProvider = (event: { target: { value: string } }) => {
        const next = event.target.value;
        setState((prev) => (prev.provider === next ? prev : { ...prev, provider: next, model: "" }));
    };

    // 服务商和模型是一对：只填了一个就说不通 —— 这一栏别让用户猜。
    const pairIncomplete = (() => {
        const provider = (state.provider || "").trim();
        const model = (state.model || "").trim();
        return (provider !== "") !== (model !== "");
    })();

    return (
        <div
            className="modal-overlay"
            data-testid="bubao-task-edit-overlay"
            onClick={(event) => {
                if (event.target === event.currentTarget && !saving) {
                    onClose();
                }
            }}
        >
            <div
                className="modal-content bubao-task-edit"
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid="bubao-task-edit"
                onKeyDown={(event) => {
                    if ((event.ctrlKey || event.metaKey) && event.key === "Enter" && !saving && !loading && !pairIncomplete) {
                        event.preventDefault();
                        void save();
                    }
                }}
            >
                <div className="bubao-task-edit__header">
                    <h3 id={titleId}>{localizeText(lang, "Task information", "任务信息", "任務資訊")}</h3>
                    <button
                        type="button"
                        className="modal-close"
                        onClick={onClose}
                        disabled={saving}
                        aria-label={localizeText(lang, "Close", "关闭", "關閉")}
                    >
                        &times;
                    </button>
                </div>

                <div className="bubao-task-edit__body" data-loading={loading ? "true" : undefined}>
                    <div className="bubao-task-edit__field">
                        <label className="form-label" htmlFor="bubao-task-edit-name">
                            {localizeText(lang, "Name", "名字", "名字")}
                        </label>
                        <input
                            id="bubao-task-edit-name"
                            data-testid="bubao-task-edit-name"
                            className="form-input"
                            value={state.name}
                            onChange={set("name")}
                            placeholder={taskName}
                        />
                    </div>

                    <div className="bubao-task-edit__field">
                        <label className="form-label" htmlFor="bubao-task-edit-description">
                            {localizeText(lang, "Description", "说明", "說明")}
                        </label>
                        <textarea
                            id="bubao-task-edit-description"
                            data-testid="bubao-task-edit-description"
                            className="form-input"
                            rows={4}
                            value={state.description}
                            onChange={set("description")}
                            placeholder={localizeText(
                                lang,
                                "What this task should do.",
                                "这件活要做什么。",
                                "這件活要做什麼。",
                            )}
                        />
                    </div>

                    <div className="bubao-task-edit__field">
                        <label className="form-label" htmlFor="bubao-task-edit-working-dir">
                            {localizeText(lang, "Working directory", "工作目录", "工作目錄")}
                        </label>
                        <input
                            id="bubao-task-edit-working-dir"
                            data-testid="bubao-task-edit-working-dir"
                            className="form-input"
                            value={state.working_dir}
                            onChange={set("working_dir")}
                        />
                    </div>

                    <div className="bubao-task-edit__row">
                        <div className="bubao-task-edit__field">
                            <label className="form-label" htmlFor="bubao-task-edit-provider">
                                {localizeText(lang, "Provider", "服务商", "服務商")}
                            </label>
                            <input
                                id="bubao-task-edit-provider"
                                data-testid="bubao-task-edit-provider"
                                className="form-input"
                                value={state.provider}
                                onChange={setProvider}
                            />
                        </div>
                        <div className="bubao-task-edit__field">
                            <label className="form-label" htmlFor="bubao-task-edit-model">
                                {localizeText(lang, "Model", "模型", "模型")}
                            </label>
                            <input
                                id="bubao-task-edit-model"
                                data-testid="bubao-task-edit-model"
                                className="form-input"
                                value={state.model}
                                onChange={set("model")}
                            />
                            {pairIncomplete && (
                                <p className="bubao-task-edit__hint" data-testid="bubao-task-edit-pair-hint">
                                    {localizeText(
                                        lang,
                                        "Provider and model go together.",
                                        "服务商和模型要一起填。",
                                        "服務商和模型要一起填。",
                                    )}
                                </p>
                            )}
                        </div>
                    </div>

                    <details
                        className="bubao-task-edit__remote"
                        data-testid="bubao-task-edit-remote"
                        open={remoteOpen}
                        onToggle={(event) => {
                            setRemoteOpen((event.currentTarget as HTMLDetailsElement).open);
                        }}
                    >
                        <summary>
                            {localizeText(lang, "Remote target", "远端目标", "遠端目標")}
                        </summary>
                        <div className="bubao-task-edit__row">
                            <div className="bubao-task-edit__field">
                                <label className="form-label" htmlFor="bubao-task-edit-ssh-host">
                                    {localizeText(lang, "Host", "主机", "主機")}
                                </label>
                                <input
                                    id="bubao-task-edit-ssh-host"
                                    data-testid="bubao-task-edit-ssh-host"
                                    className="form-input"
                                    value={state.ssh_host}
                                    onChange={set("ssh_host")}
                                />
                            </div>
                            <div className="bubao-task-edit__field">
                                <label className="form-label" htmlFor="bubao-task-edit-ssh-user">
                                    {localizeText(lang, "User", "用户", "使用者")}
                                </label>
                                <input
                                    id="bubao-task-edit-ssh-user"
                                    data-testid="bubao-task-edit-ssh-user"
                                    className="form-input"
                                    value={state.ssh_user}
                                    onChange={set("ssh_user")}
                                />
                            </div>
                        </div>
                        <div className="bubao-task-edit__row">
                            <div className="bubao-task-edit__field">
                                <label className="form-label" htmlFor="bubao-task-edit-ssh-port">
                                    {localizeText(lang, "Port", "端口", "埠")}
                                </label>
                                <input
                                    id="bubao-task-edit-ssh-port"
                                    data-testid="bubao-task-edit-ssh-port"
                                    className="form-input"
                                    value={state.ssh_port}
                                    onChange={set("ssh_port")}
                                />
                            </div>
                            <div className="bubao-task-edit__field">
                                <label className="form-label" htmlFor="bubao-task-edit-ssh-work-dir">
                                    {localizeText(lang, "Remote directory", "远程目录", "遠端目錄")}
                                </label>
                                <input
                                    id="bubao-task-edit-ssh-work-dir"
                                    data-testid="bubao-task-edit-ssh-work-dir"
                                    className="form-input"
                                    value={state.ssh_work_dir}
                                    onChange={set("ssh_work_dir")}
                                />
                            </div>
                        </div>
                    </details>

                    {error && (
                        <p className="bubao-task-edit__error" data-testid="bubao-task-edit-error">{error}</p>
                    )}
                </div>

                <div className="bubao-task-edit__actions">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={saving}>
                        {localizeText(lang, "Cancel", "取消", "取消")}
                    </button>
                    <button
                        type="button"
                        className="btn-primary"
                        data-testid="bubao-task-edit-save"
                        onClick={() => { void save(); }}
                        disabled={saving || loading || pairIncomplete}
                    >
                        {saving
                            ? localizeText(lang, "Saving...", "保存中…", "儲存中…")
                            : localizeText(lang, "Save", "保存", "儲存")}
                    </button>
                </div>
            </div>
        </div>
    );
}
