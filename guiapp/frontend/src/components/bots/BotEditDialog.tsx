import { useEffect, useId, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { BotAvatar } from './BotAvatar';
import { BOT_COLORS, BOT_SHAPES, type BotAppearance, type BotShape } from './botAppearance';
import { DesktopTypeIcon } from './DesktopTypeIcon';

export type BotEditDialogLabels = {
    title: string;
    name: string;
    description: string;
    save: string;
    cancel: string;
    close: string;
    color?: string;
    shape?: string;
    /** Shown when another bot already uses the name. */
    nameTaken?: string;
    /** Optional section header above the color/shape rows. */
    look?: string;
    /** Optional section header above the computer choice (create only). */
    computerTitle?: string;
};

/** One local server the new bot can run on. */
export type BotServerChoice = {
    id: string;
    label: string;
    /** Host OS reported by the machine (e.g. "windows", "linux"). */
    platform?: string;
    /** True for a private service without a desktop of its own: it runs bots
     * but shows no screen, so it cannot be picked as the computer a bot
     * drives. The row stays visible so the owner sees the service. */
    noDesktop?: boolean;
};

/** One cloud container kind offered as its own row at the end of the
 * computer list: a PocketNT Windows desktop or an Android tablet/phone
 * container. A container bot has no machine — it provisions its own
 * desktop container. */
export type BotDesktopTypeChoice = {
    id: string;
    label: string;
};

/** One computer the user owns: the screen a bot drives. A machine that has
 * no MaClawSrv of its own — a GUI desktop environment machine — is one of
 * these too. */
export type BotOwnComputerChoice = {
    id: string;
    label: string;
    /** "macos" or "ios_simulator". Empty is a container or host own screen. */
    deviceKind?: string;
    /** Host OS reported by the computer (e.g. "windows", "darwin", "linux"). */
    platform?: string;
    online?: boolean;
};

/** Create-only: whether this bot should use a computer, plus the quota line. */
export type BotComputerChoice = {
    label: string;
    quota: string;
    /** True when the grant is already used up, so a new bot cannot take a computer. */
    locked: boolean;
    /** True when no cloud or local computer is bound: the switch hides and only unavailableText shows. */
    unavailable?: boolean;
    /** Line shown in place of the switch while unavailable. */
    unavailableText?: string;
    /** Local servers with MaClawSrv — the agent can run on these. */
    servers?: BotServerChoice[];
    /** The account's active server, preselected when listed. Empty is the cloud computer. */
    server?: string;
    /** False when this account has no assigned cloud computer: the cloud radio hides and the choice is local only. */
    cloudAvailable?: boolean;
    /** Why the cloud option is unavailable, shown when local servers are listed. */
    cloudHint?: string;
    /** Label of the cloud radio row. */
    cloudLabel?: string;
    /** Shown when the picked server is no longer listed. */
    serverMissing?: string;
    /** Cloud container kinds (Android tablet/phone) offered as rows after the
     * machines. Empty hides those rows. */
    containerTypes?: BotDesktopTypeChoice[];
    /** Row tag for the container rows (they are cloud containers, no machine). */
    containerTag?: string;
    /** Computers the user owns — the screens a bot can drive. Machines that
     * also host a srv appear once, as server rows (the agent runs there). */
    computers?: BotOwnComputerChoice[];
    /** Initially selected own computer. Empty is the cloud computer. */
    computerNodeID?: string;
    /** Legend for the merged computer radios. */
    computerLegend?: string;
    /** Row tag for a machine that runs the bot itself (a srv server). */
    runHereTag?: string;
    /** Row tag for a private service that has no desktop of its own. */
    noDesktopTag?: string;
    /** Why a private service without a desktop cannot be picked. */
    noDesktopHint?: string;
    /** Row tag for a machine the cloud bot drives from afar. */
    runCloudTag?: string;
    /** One-line explanation of the run-here vs driven-remotely model. */
    computerHint?: string;
};

/** One merged row of the computer list: the cloud (''), a srv server (agent
 * runs there), an own computer the cloud bot drives, or an Android container
 * (its own cloud desktop). The desktop type rides the row — a device's kind
 * is fixed, so picking the device picks the type. */
type BotComputerPick = '' | `srv:${string}` | `scr:${string}` | `and:${string}`;

function initialComputerPick(computer?: BotComputerChoice): BotComputerPick {
    const wantScreen = (computer?.computerNodeID || '').trim();
    if (wantScreen && (computer?.computers ?? []).some(item => item.id === wantScreen)) return `scr:${wantScreen}`;
    // A private service without a desktop cannot be picked, so it is never
    // preselected — not from the account's active server either.
    const wantSrv = (computer?.server || '').trim();
    if (wantSrv && (computer?.servers ?? []).some(item => item.id === wantSrv && !item.noDesktop)) return `srv:${wantSrv}`;
    if (computer?.cloudAvailable === false) {
        const first = (computer?.servers ?? []).find(item => !item.noDesktop)?.id;
        if (first) return `srv:${first}`;
    }
    return '';
}

type BotEditDialogProps = {
    initialTitle: string;
    initialDescription: string;
    labels: BotEditDialogLabels;
    /** Save failure shown inside the dialog; the dialog stays open for another try. */
    notice: string;
    saving: boolean;
    onClose: () => void;
    onSubmit: (title: string, description: string, look: BotAppearance, needsComputer?: boolean, serverID?: string, desktopType?: string, computerNodeID?: string) => void;
    initialAppearance?: BotAppearance;
    /** Returns true when the name is already used by another bot. */
    isNameTaken?: (title: string) => boolean;
    testId?: string;
    /** Present only while creating. Editing a bot does not change this here. */
    computer?: BotComputerChoice;
};

// Same caps as the rename inputs this dialog replaces.
const TITLE_MAX = 40;
const DESCRIPTION_MAX = 80;

/**
 * Modal editor for a bot's name and description. Rendered inside #App, so the
 * custom-dialog classes pick up the theme variables directly.
 */
export function BotEditDialog({ initialTitle, initialDescription, labels, notice, saving, onClose, onSubmit, initialAppearance, isNameTaken, testId, computer }: BotEditDialogProps) {
    const titleId = useId();
    const nameId = useId();
    const descriptionId = useId();
    const [title, setTitle] = useState(initialTitle);
    const [description, setDescription] = useState(initialDescription);
    const titleRef = useRef<HTMLInputElement | null>(null);
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const previousFocusRef = useRef<HTMLElement | null>(null);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !saving });
    const [color, setColor] = useState(initialAppearance?.color || BOT_COLORS[0]);
    const [shape, setShape] = useState<BotShape>(initialAppearance?.shape || 'circle');
    const [needsComputer, setNeedsComputer] = useState(computer ? !computer.locked : true);
    // The merged computer pick — the desktop type rides the row. '' is the
    // cloud computer (Linux remote desktop, agent and screen in the cloud);
    // srv:<id> runs the agent on that server and drives its machine;
    // scr:<id> keeps the agent in the cloud and drives that own computer;
    // and:<id> provisions an Android tablet/phone container (no machine).
    const [pick, setPick] = useState<BotComputerPick>(() => initialComputerPick(computer));
    const [choiceError, setChoiceError] = useState('');
    const choiceTouched = useRef(false);
    // Until the user clicks a row the pick is derived from the props on every
    // render (derived state, not an effect): the machine lists stream in while
    // the dialog is open, and a render-time derivation can never show a row
    // checked with a value the next effect has not committed yet. Once
    // touched, the state stands on its own; a vanished server is refused at
    // submit.
    const effectivePick: BotComputerPick = choiceTouched.current ? pick : initialComputerPick(computer);
    // The desktop kind the pick implies. Machines are Linux-kind today (the
    // hub stamps desktop_type on the instance; own-computer screen bots have
    // always shipped 'linux' alongside computer_node_id).
    const pickedDesktopType = effectivePick.startsWith('and:') ? effectivePick.slice(4) : 'linux';
    useEffect(() => {
        if (computer?.locked) setNeedsComputer(false);
    }, [computer?.locked]);
    const taken = !!isNameTaken && title.trim() !== '' && isNameTaken(title.trim());
    const canSave = title.trim() !== '' && !taken && !saving;

    useEffect(() => {
        previousFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        const focusTimer = window.setTimeout(() => {
            titleRef.current?.focus();
            titleRef.current?.select();
        }, 0);
        return () => {
            window.clearTimeout(focusTimer);
            const previousFocus = previousFocusRef.current;
            previousFocusRef.current = null;
            if (previousFocus?.isConnected) previousFocus.focus({ preventScroll: true });
        };
    }, []);

    // Keep keyboard focus inside the modal while it is open, as CustomDialog does.
    useEffect(() => {
        const handleFocusIn = (event: FocusEvent) => {
            if (event.target instanceof Node && !dialogRef.current?.contains(event.target)) {
                titleRef.current?.focus();
            }
        };
        document.addEventListener('focusin', handleFocusIn, true);
        return () => document.removeEventListener('focusin', handleFocusIn, true);
    }, []);

    const submit = () => {
        if (!canSave) return;
        const servers = computer?.servers ?? [];
        if (needsComputer && (servers.length > 0 || (computer?.computers?.length ?? 0) > 0 || (computer?.containerTypes?.length ?? 0) > 0)) {
            // A vanished server pick must not create a bot pointed at nothing.
            // (The cloud-with-no-row case cannot happen: while untouched the
            // pick derives to the first server, and the cloud row only renders
            // when the cloud is available.)
            if (effectivePick.startsWith('srv:') && !servers.some(item => item.id === effectivePick.slice(4) && !item.noDesktop)) {
                setChoiceError(computer?.serverMissing || 'Choose a computer');
                return;
            }
            setChoiceError('');
            const serverID = effectivePick.startsWith('srv:') ? effectivePick.slice(4) : '';
            const screenID = effectivePick.startsWith('scr:') ? effectivePick.slice(4) : '';
            // An and:<id> pick sends both ids empty: the bot binds its own
            // Android container, there is no machine behind it.
            onSubmit(title.trim(), description.trim(), { color, shape }, true, serverID, pickedDesktopType, screenID);
            return;
        }
        if (computer) {
            // No rows are offered at all (no machines, no containers): omit
            // the desktop kind, like the dialog always did without a picker.
            onSubmit(title.trim(), description.trim(), { color, shape }, needsComputer, undefined, undefined, '');
            return;
        }
        onSubmit(title.trim(), description.trim(), { color, shape });
    };

    const onKeyDown = (event: ReactKeyboardEvent) => {
        if (event.key === 'Escape') {
            event.preventDefault();
            event.stopPropagation();
            if (!saving) onClose();
            return;
        }
        if (event.key === 'Enter') {
            // IME composition and a focused button own Enter.
            const native = event.nativeEvent as KeyboardEvent;
            if (native.isComposing || native.keyCode === 229) return;
            if (event.target instanceof HTMLButtonElement) return;
            event.preventDefault();
            event.stopPropagation();
            submit();
            return;
        }
        if (event.key === 'Tab') {
            const focusable = dialogRef.current?.querySelectorAll<HTMLElement>(
                'button:not([disabled]), input:not([disabled]), textarea:not([disabled]), [href]',
            );
            if (!focusable?.length) return;
            const items = Array.from(focusable);
            const currentIndex = items.indexOf(document.activeElement as HTMLElement);
            const nextIndex = event.shiftKey
                ? (currentIndex <= 0 ? items.length - 1 : currentIndex - 1)
                : (currentIndex === items.length - 1 ? 0 : currentIndex + 1);
            event.preventDefault();
            items[nextIndex].focus();
        }
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-edit-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div
                className="modal-content custom-dialog bot-edit-dialog bot-edit-form"
                ref={dialogRef}
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid={testId || "bot-edit-dialog"}
                {...dialogProps}
            >
                <div className="modal-header custom-dialog__header">
                    <div className="custom-dialog__heading">
                        <h3 id={titleId} className="custom-dialog__title">{labels.title}</h3>
                    </div>
                    <button type="button" className="btn-close custom-dialog__close" aria-label={labels.close} disabled={saving} onClick={onClose}>
                        <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
                            <path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                        </svg>
                    </button>
                </div>
                <div className="modal-body custom-dialog__body bot-edit-dialog__body">
                    {/* 身份区：实时头像预览 + 名称/描述。 */}
                    <div className="bot-edit-dialog__identity">
                        <span className="bot-edit-dialog__preview-wrap" style={{ '--bot-sel-color': color } as CSSProperties}>
                            <BotAvatar color={color} shape={shape} className="bot-edit-dialog__preview" testId="bot-edit-preview" />
                        </span>
                        <div className="bot-edit-dialog__fields">
                            <div className="bot-edit-dialog__field">
                                <label className="form-label bot-edit-dialog__label" htmlFor={nameId}>{labels.name}</label>
                                <input
                                    id={nameId}
                                    ref={titleRef}
                                    className="form-input bot-edit-dialog__input"
                                    type="text"
                                    value={title}
                                    maxLength={TITLE_MAX}
                                    onChange={event => setTitle(event.target.value)}
                                    autoComplete="off"
                                    spellCheck={false}
                                    disabled={saving}
                                />
                            </div>
                            <div className="bot-edit-dialog__field">
                                <label className="form-label bot-edit-dialog__label" htmlFor={descriptionId}>{labels.description}</label>
                                <input
                                    id={descriptionId}
                                    className="form-input bot-edit-dialog__input"
                                    type="text"
                                    value={description}
                                    maxLength={DESCRIPTION_MAX}
                                    onChange={event => setDescription(event.target.value)}
                                    autoComplete="off"
                                    spellCheck={false}
                                    disabled={saving}
                                />
                            </div>
                            {taken ? <p className="bot-edit-dialog__notice" role="alert" data-testid="bot-edit-name-taken">{labels.nameTaken || 'Name already used'}</p> : null}
                        </div>
                    </div>
                    {/* 外观卡片：颜色 + 形状。 */}
                    <section className="bot-edit-dialog__section">
                        {labels.look ? <p className="bot-edit-dialog__section-title">{labels.look}</p> : null}
                        <div className="bot-edit-dialog__field" role="radiogroup" aria-label={labels.color || 'Color'}>
                            <span className="form-label bot-edit-dialog__label">{labels.color || 'Color'}</span>
                            <div className="bot-edit-dialog__swatches">
                                {BOT_COLORS.map(c => (
                                    <button
                                        key={c}
                                        type="button"
                                        role="radio"
                                        aria-checked={c === color}
                                        aria-label={c}
                                        data-testid={'bot-edit-color-' + c.slice(1)}
                                        className={'bot-edit-dialog__swatch' + (c === color ? ' is-selected' : '')}
                                        style={{ background: c, '--bot-swatch-color': c } as CSSProperties}
                                        disabled={saving}
                                        onClick={() => setColor(c)}
                                    />
                                ))}
                            </div>
                        </div>
                        <div className="bot-edit-dialog__field" role="radiogroup" aria-label={labels.shape || 'Shape'}>
                            <span className="form-label bot-edit-dialog__label">{labels.shape || 'Shape'}</span>
                            <div className="bot-edit-dialog__shapes">
                                {BOT_SHAPES.map(sh => (
                                    <button
                                        key={sh}
                                        type="button"
                                        role="radio"
                                        aria-checked={sh === shape}
                                        aria-label={sh}
                                        data-testid={'bot-edit-shape-' + sh}
                                        className={'bot-edit-dialog__shape' + (sh === shape ? ' is-selected' : '')}
                                        disabled={saving}
                                        onClick={() => setShape(sh)}
                                    >
                                        <BotAvatar color={color} shape={sh} />
                                    </button>
                                ))}
                            </div>
                        </div>
                    </section>
                    {computer ? (
                        <section className="bot-edit-dialog__section">
                            {/* 卡片标题行：标题居左，配额胶囊居右。 */}
                            {labels.computerTitle || computer.quota ? (
                                <div className="bot-edit-dialog__section-head">
                                    {labels.computerTitle ? <p className="bot-edit-dialog__section-title">{labels.computerTitle}</p> : null}
                                    {!computer.unavailable && computer.quota ? (
                                        <span className="bot-edit-dialog__quota bot-edit-dialog__quota--chip" data-testid="bot-create-quota">{computer.quota}</span>
                                    ) : null}
                                </div>
                            ) : null}
                            {computer.unavailable ? (
                                <p className="bot-edit-dialog__quota" data-testid="bot-create-no-computer">{computer.unavailableText || computer.label}</p>
                            ) : (
                            <>
                            <div className="bot-edit-dialog__computer-row">
                                <label className="bot-edit-dialog__computer">
                                    {/* 房式 iOS 开关：60-hub-updates-models.css 的无作用域共享 chrome。 */}
                                    <input
                                        type="checkbox"
                                        role="switch"
                                        className="model-config-switch__input"
                                        data-testid="bot-create-needs-computer"
                                        checked={needsComputer}
                                        disabled={saving || computer.locked}
                                        onChange={event => setNeedsComputer(event.target.checked)}
                                    />
                                    <span>{computer.label}</span>
                                </label>
                            </div>
                            {computer.cloudAvailable === false && computer.cloudHint ? <p className="bot-edit-dialog__quota" data-testid="bot-create-cloud-hint">{computer.cloudHint}</p> : null}
                            {/* 开关打开后的具体配置收进同一块软底子面板，层级跟随开关。
                                只有一个单选组：每行是一台设备（或云端容器），类型图标
                                标在行首——设备的类型是固定的，选设备即选类型。 */}
                            {needsComputer && ((computer.servers?.length ?? 0) > 0 || (computer.computers?.length ?? 0) > 0 || (computer.containerTypes?.length ?? 0) > 0) ? (
                            <div className="bot-edit-dialog__config">
                                <div className="bot-edit-dialog__servers" data-testid="bot-create-computers">
                                    {/* 云端 / 带 srv 的机器（本机运行 Bot）/ 纯画面机器（云端 Bot
                                        远程控制）/ Android 云端容器。提交时拆回 nodeID +
                                        computer_node_id + desktop_type 三个字段，hub 语义不变。 */}
                                    <div className="bot-edit-dialog__server-group" role="radiogroup" aria-label={computer.computerLegend || 'Computer'} title={computer.computerHint}>
                                        <span className="form-label bot-edit-dialog__label">{computer.computerLegend || 'Computer'}</span>
                                        <div className="bot-edit-dialog__cards bot-edit-dialog__cards--pair">
                                            {computer.cloudAvailable !== false ? (
                                                <label className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                    <input
                                                        type="radio"
                                                        name="bot-create-computer"
                                                        data-testid="bot-create-computer-cloud"
                                                        checked={effectivePick === ''}
                                                        disabled={saving}
                                                        onChange={() => { choiceTouched.current = true; setChoiceError(''); setPick(''); }}
                                                    />
                                                    <span className="bot-edit-dialog__row-icon" aria-hidden="true"><DesktopTypeIcon id="linux" /></span>
                                                    <span className="bot-edit-dialog__row-label">{computer.cloudLabel || 'Cloud computer'}</span>
                                                </label>
                                            ) : null}
                                            {(computer.servers ?? []).map(item => (
                                                <label
                                                    key={item.id}
                                                    className="bot-edit-dialog__computer bot-edit-dialog__card"
                                                    title={item.noDesktop ? (computer.noDesktopHint || '') : undefined}
                                                >
                                                    <input
                                                        type="radio"
                                                        name="bot-create-computer"
                                                        data-testid={`bot-create-server-${item.id}`}
                                                        checked={effectivePick === `srv:${item.id}`}
                                                        disabled={saving || !!item.noDesktop}
                                                        onChange={() => { choiceTouched.current = true; setChoiceError(''); setPick(`srv:${item.id}`); }}
                                                    />
                                                    <span className="bot-edit-dialog__row-icon" aria-hidden="true"><DesktopTypeIcon id={item.platform?.toLowerCase() === 'windows' ? 'windows_host' : 'linux'} /></span>
                                                    <span className="bot-edit-dialog__row-label">{item.label}</span>
                                                    {item.noDesktop ? (
                                                        <span className="bot-edit-dialog__card-tag" data-testid={`bot-create-server-nodesktop-tag-${item.id}`}>{computer.noDesktopTag || 'No screen'}</span>
                                                    ) : computer.runHereTag ? (
                                                        <span className="bot-edit-dialog__card-tag" data-testid={`bot-create-server-tag-${item.id}`}>{computer.runHereTag}</span>
                                                    ) : null}
                                                </label>
                                            ))}
                                            {(computer.computers ?? []).filter(item => !(computer.servers ?? []).some(srv => srv.id === item.id)).map(item => (
                                                <label key={item.id} className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                    <input
                                                        type="radio"
                                                        name="bot-create-computer"
                                                        data-testid={`bot-create-computer-${item.id}`}
                                                        checked={effectivePick === `scr:${item.id}`}
                                                        disabled={saving}
                                                        onChange={() => { choiceTouched.current = true; setChoiceError(''); setPick(`scr:${item.id}`); }}
                                                    />
                                                    <span className="bot-edit-dialog__row-icon" aria-hidden="true"><DesktopTypeIcon id={item.deviceKind || (item.platform?.toLowerCase() === 'windows' ? 'windows_host' : '')} /></span>
                                                    <span className="bot-edit-dialog__row-label">{item.label}</span>
                                                    {computer.runCloudTag ? <span className="bot-edit-dialog__card-tag" data-testid={`bot-create-computer-tag-${item.id}`}>{computer.runCloudTag}</span> : null}
                                                </label>
                                            ))}
                                            {(computer.containerTypes ?? []).map(item => (
                                                <label key={item.id} className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                    <input
                                                        type="radio"
                                                        name="bot-create-computer"
                                                        data-testid={`bot-create-desktop-type-${item.id}`}
                                                        checked={effectivePick === `and:${item.id}`}
                                                        disabled={saving}
                                                        onChange={() => { choiceTouched.current = true; setChoiceError(''); setPick(`and:${item.id}`); }}
                                                    />
                                                    <span className="bot-edit-dialog__row-icon" aria-hidden="true"><DesktopTypeIcon id={item.id} /></span>
                                                    <span className="bot-edit-dialog__row-label">{item.label}</span>
                                                    {computer.containerTag ? <span className="bot-edit-dialog__card-tag" data-testid={`bot-create-container-tag-${item.id}`}>{computer.containerTag}</span> : null}
                                                </label>
                                            ))}
                                        </div>
                                    </div>
                                    {choiceError ? <p className="bot-edit-dialog__notice" role="alert" data-testid="bot-create-server-missing">{choiceError}</p> : null}
                                </div>
                            </div>
                            ) : null}
                            </>
                            )}
                        </section>
                    ) : null}
                    {notice ? <p className="bot-edit-dialog__notice" role="status">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={saving}>{labels.cancel}</button>
                    <button type="button" className="btn-primary" data-testid="bot-edit-save" onClick={submit} disabled={!canSave}>{labels.save}</button>
                </div>
            </div>
        </div>
    );
}
