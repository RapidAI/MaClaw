import { useEffect, useId, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { BotAvatar } from './BotAvatar';
import { BOT_COLORS, BOT_SHAPES, type BotAppearance, type BotShape } from './botAppearance';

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
};

/** One desktop kind a computer bot can bind: the remote Linux desktop, or an
 * Android tablet/phone container. The bot keeps the kind for its lifetime. */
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
    /** "macos" or "ios_simulator". Empty is a container node. */
    deviceKind?: string;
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
    /** Local servers with MaClawSrv. Empty hides the picker. */
    servers?: BotServerChoice[];
    /** Initially selected server. Empty is the cloud computer. */
    server?: string;
    /** False when this account has no assigned cloud computer: the cloud radio hides and the choice is local only. */
    cloudAvailable?: boolean;
    /** Why the cloud option is unavailable, shown when local servers are listed. */
    cloudHint?: string;
    cloudLabel?: string;
    localLabel?: string;
    serverLegend?: string;
    /** Shown when local is selected but that server is no longer listed. */
    serverMissing?: string;
    /** Desktop kinds the create dialog offers. Empty hides the kind picker. */
    desktopTypes?: BotDesktopTypeChoice[];
    /** Initially selected desktop kind. Empty is the first offered kind. */
    desktopType?: string;
    /** Legend for the desktop-kind radios. */
    desktopTypeLegend?: string;
    /** Computers the user owns. Empty hides the picker. */
    computers?: BotOwnComputerChoice[];
    /** Initially selected own computer. Empty is the cloud computer. */
    computerNodeID?: string;
    /** Legend for the own-computer radios. */
    computerLegend?: string;
    /** The cloud computer as a screen choice. */
    computerCloudLabel?: string;

};

function initialComputerChoice(computer?: BotComputerChoice): { place: 'cloud' | 'local'; server: string } {
    const servers = computer?.servers ?? [];
    const next = (computer?.server || '').trim();
    if (servers.some(item => item.id === next)) return { place: 'local', server: next };
    if (computer?.cloudAvailable === false && servers.length > 0) {
        return { place: 'local', server: servers[0]?.id || '' };
    }
    return { place: 'cloud', server: servers[0]?.id || '' };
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
    const openingChoice = initialComputerChoice(computer);
    const [place, setPlace] = useState<'cloud' | 'local'>(openingChoice.place);
    const [server, setServer] = useState(openingChoice.server);
    // The computer this bot drives. Empty is the cloud computer; a value is
    // one of the caller's own machines.
    const [computerNodeID, setComputerNodeID] = useState(() => (computer?.computerNodeID || '').trim());
    const desktopTypes = computer?.desktopTypes ?? [];
    const [desktopType, setDesktopType] = useState(() => {
        const offered = desktopTypes.map(item => item.id);
        const initial = (computer?.desktopType || '').trim();
        return offered.includes(initial) ? initial : (offered[0] || '');
    });
    // An Android bot runs its own container: no shared screen, and no
    // cloud/local computer pick, so the server block hides for these kinds.
    const androidDesktop = desktopType.startsWith('android');
    const [choiceError, setChoiceError] = useState('');
    const choiceTouched = useRef(false);
    useEffect(() => {
        if (computer?.locked) setNeedsComputer(false);
    }, [computer?.locked]);
    useEffect(() => {
        if (choiceTouched.current) return;
        const servers = computer?.servers ?? [];
        const next = (computer?.server || '').trim();
        if (servers.some(item => item.id === next)) {
            setPlace('local');
            setServer(next);
            return;
        }
        setPlace(computer?.cloudAvailable === false && servers.length > 0 ? 'local' : 'cloud');
        setServer(servers[0]?.id || '');
    }, [computer?.server, computer?.servers, computer?.cloudAvailable]);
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
        // An Android bot binds its own container: the cloud/local computer
        // pick does not apply, so the kind goes out with an empty server.
        if (needsComputer && androidDesktop) {
            setChoiceError('');
            // An Android bot drives its own container: it has no own computer.
            onSubmit(title.trim(), description.trim(), { color, shape }, true, '', desktopType, '');
            return;
        }
        if (needsComputer && servers.length > 0) {
            let picked = '';
            if (place === 'cloud' && computer?.cloudAvailable === false) {
                setChoiceError(computer?.cloudHint || computer?.serverMissing || 'Choose a local computer');
                return;
            }
            if (place === 'local') {
                picked = servers.find(item => item.id === server)?.id || '';
                if (!picked && servers.length === 1) picked = servers[0].id;
                if (!picked) {
                    setChoiceError(computer?.serverMissing || 'Choose a local computer');
                    return;
                }
            }
            setChoiceError('');
            onSubmit(title.trim(), description.trim(), { color, shape }, true, picked, desktopType || undefined, computerNodeID);
            return;
        }
        if (computer) {
            onSubmit(title.trim(), description.trim(), { color, shape }, needsComputer, undefined, needsComputer ? (desktopType || undefined) : undefined, computerNodeID);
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
                            {/* 开关打开后的具体配置（桌面类型 / 用哪台电脑）收进同一块
                                软底子面板，层级跟随开关，视觉上不再和标题挤在一起。 */}
                            {needsComputer && ((desktopTypes.length > 0) || (!!computer.servers && computer.servers.length > 0) || (!!computer.computers && computer.computers.length > 0)) ? (
                            <div className="bot-edit-dialog__config">
                            {desktopTypes.length > 0 ? (
                                <div className="bot-edit-dialog__servers" data-testid="bot-create-desktop-types">
                                    <div role="radiogroup" aria-label={computer.desktopTypeLegend || 'Desktop type'}>
                                        <span className="form-label bot-edit-dialog__label">{computer.desktopTypeLegend || 'Desktop type'}</span>
                                        {desktopTypes.map(item => (
                                            <label key={item.id} className="bot-edit-dialog__computer">
                                                <input
                                                    type="radio"
                                                    name="bot-create-desktop-type"
                                                    data-testid={`bot-create-desktop-type-${item.id}`}
                                                    checked={desktopType === item.id}
                                                    disabled={saving}
                                                    onChange={() => { choiceTouched.current = true; setChoiceError(''); setDesktopType(item.id); }}
                                                />
                                                <span>{item.label}</span>
                                            </label>
                                        ))}
                                    </div>
                                </div>
                            ) : null}
                            {!androidDesktop && computer.servers && computer.servers.length > 0 ? (
                                <div className="bot-edit-dialog__servers" data-testid="bot-create-servers">
                                    <div className="bot-edit-dialog__server-group" role="radiogroup" aria-label={computer.serverLegend || 'Server'}>
                                        <span className="form-label bot-edit-dialog__label">{computer.serverLegend || 'Server'}</span>
                                        <div className="bot-edit-dialog__cards">
                                            {computer.cloudAvailable !== false ? (
                                                <label className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                    <input
                                                        type="radio"
                                                        name="bot-create-place"
                                                        data-testid="bot-create-place-cloud"
                                                        checked={place === 'cloud'}
                                                        disabled={saving}
                                                        onChange={() => { choiceTouched.current = true; setChoiceError(''); setPlace('cloud'); }}
                                                    />
                                                    <span>{computer.cloudLabel || 'Cloud computer'}</span>
                                                </label>
                                            ) : null}
                                            <label className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                <input
                                                    type="radio"
                                                    name="bot-create-place"
                                                    data-testid="bot-create-place-local"
                                                    checked={place === 'local'}
                                                    disabled={saving}
                                                    onChange={() => {
                                                        choiceTouched.current = true;
                                                        setChoiceError('');
                                                        setPlace('local');
                                                        if (!(computer.servers ?? []).some(item => item.id === server)) setServer(computer.servers?.[0]?.id || '');
                                                    }}
                                                />
                                                <span>{computer.localLabel || 'Local computer'}{computer.servers.length === 1 ? ' · ' : ''}</span>
                                                {computer.servers.length === 1 ? <span data-testid="bot-create-local-only">{computer.servers[0].label}</span> : null}
                                            </label>
                                        </div>
                                    </div>
                                    {place === 'local' && computer.servers.length > 1 ? (
                                        <div className="bot-edit-dialog__cards bot-edit-dialog__cards--stack" role="radiogroup" aria-label={computer.localLabel || 'Local computer'} data-testid="bot-create-local-servers">
                                            {computer.servers.map(item => (
                                                <label key={item.id} className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                    <input
                                                        type="radio"
                                                        name="bot-create-server"
                                                        data-testid={`bot-create-server-${item.id}`}
                                                        checked={server === item.id}
                                                        disabled={saving}
                                                        onChange={() => { choiceTouched.current = true; setChoiceError(''); setServer(item.id); }}
                                                    />
                                                    <span>{item.label}</span>
                                                </label>
                                            ))}
                                        </div>
                                    ) : null}
                                    {choiceError ? <p className="bot-edit-dialog__notice" role="alert" data-testid="bot-create-server-missing">{choiceError}</p> : null}
                                </div>
                            ) : null}
                            {!androidDesktop && computer.computers && computer.computers.length > 0 ? (
                                <div className="bot-edit-dialog__servers" data-testid="bot-create-computers">
                                    <div className="bot-edit-dialog__server-group" role="radiogroup" aria-label={computer.computerLegend || 'Computer'}>
                                        <span className="form-label bot-edit-dialog__label">{computer.computerLegend || 'Computer'}</span>
                                        <div className="bot-edit-dialog__cards">
                                            <label className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                <input
                                                    type="radio"
                                                    name="bot-create-computer"
                                                    data-testid="bot-create-computer-cloud"
                                                    checked={computerNodeID === ''}
                                                    disabled={saving}
                                                    onChange={() => { choiceTouched.current = true; setChoiceError(''); setComputerNodeID(''); }}
                                                />
                                                <span>{computer.computerCloudLabel || 'Cloud computer'}</span>
                                            </label>
                                            {computer.computers.map(item => (
                                                <label key={item.id} className="bot-edit-dialog__computer bot-edit-dialog__card">
                                                    <input
                                                        type="radio"
                                                        name="bot-create-computer"
                                                        data-testid={`bot-create-computer-${item.id}`}
                                                        checked={computerNodeID === item.id}
                                                        disabled={saving}
                                                        onChange={() => { choiceTouched.current = true; setChoiceError(''); setComputerNodeID(item.id); }}
                                                    />
                                                    <span>{item.label}</span>
                                                </label>
                                            ))}
                                        </div>
                                    </div>
                                </div>
                            ) : null}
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
