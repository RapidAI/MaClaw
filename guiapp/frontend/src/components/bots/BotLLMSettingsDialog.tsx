import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { buildSidebarModelOptions, replaceCachedModelsWithLiveCatalog } from '../../utils/sidebarModelOptions';
import { hubCapabilityModelOptions, orderCapabilityModels } from '../../utils/capabilityModelLabel';
import { isQoderProvider, providerNameForModelFetch } from '../remote/providerLogos';
import { formatProviderTestErrorOrFallback } from '../remote/LLMConfigPanelShared';
import { panelText } from '../../i18n/mnPanel';
import { FetchProviderModels } from '../../../wailsjs/go/main/App';

// One entry the owner can pick for a bot role. Key is carried here because the
// bot needs it to call the provider; it never reaches the dialog's markup, only
// the save payload.
export type BotLLMProviderOption = {
    name: string;
    url: string;
    key: string;
    model: string;
    protocol: string;
    wireAPI: string;
    /** Model IDs discovered earlier and cached on the provider, when any. */
    models: string[];
    agentType: string;
    isHubService: boolean;
};

export type BotLLMRoleSetting = {
    unused?: boolean;
    official?: boolean;
    inherit?: boolean;
    name?: string;
    url?: string;
    model?: string;
    protocol?: string;
    wireAPI?: string;
};

export type BotLLMRolesSetting = {
    foreground?: BotLLMRoleSetting;
    background?: BotLLMRoleSetting;
    computer_use?: BotLLMRoleSetting;
    grounder?: BotLLMRoleSetting;
    /** The model that decides what a message means. Unset follows the foreground model. */
    decision?: BotLLMRoleSetting;
};

export type BotLLMRoleSubmit = {
    unused?: boolean;
    official?: boolean;
    inherit?: boolean;
    name?: string;
    url?: string;
    key?: string;
    model?: string;
    protocol?: string;
    wire_api?: string;
};

export type BotLLMSettingsSubmit = {
    mode: 'default' | 'custom';
    /** Mirrors foreground so an older Hub, which stores one provider, still accepts the save. */
    name?: string;
    url?: string;
    key?: string;
    model?: string;
    protocol?: string;
    wire_api?: string;
    roles?: {
        foreground: BotLLMRoleSubmit;
        background: BotLLMRoleSubmit;
        computer_use: BotLLMRoleSubmit;
        grounder: BotLLMRoleSubmit;
        decision: BotLLMRoleSubmit;
    };
    /** Four stages for a locally installed desktop. Independent of mode. */
    localRoles?: {
        foreground: BotLLMRoleSubmit;
        background: BotLLMRoleSubmit;
        computer_use: BotLLMRoleSubmit;
        grounder: BotLLMRoleSubmit;
        decision: BotLLMRoleSubmit;
    };
};

export type BotLLMSettingsDialogLabels = {
    title: string;
    sharedHint: string;
    useDefault: string;
    defaultHint: string;
    useCustom: string;
    customHint: string;
    providerLabel: string;
    modelLabel: string;
    modelLoading: string;
    modelEmpty: string;
    noProviders: string;
    roleSaveHint: string;
    test: string;
    testing: string;
    testOk: string;
    save: string;
    cancel: string;
    close: string;
};

type RoleKey = 'foreground' | 'background' | 'computer_use' | 'grounder' | 'decision';

type RoleDraft = {
    providerName: string;
    model: string;
    unused: boolean;
    inherit: boolean;
};

type BotLLMSettingsDialogProps = {
    labels: BotLLMSettingsDialogLabels;
    providers: BotLLMProviderOption[];
    initialMode: 'default' | 'custom';
    /** Legacy single-provider fields. Used when the server has not sent roles. */
    initialName: string;
    initialModel: string;
    initialRoles?: BotLLMRolesSetting | null;
    needsRoleSave?: boolean;
    /** Save failure shown inside the dialog; the dialog stays open for another try. */
    notice: string;
    saving: boolean;
    onClose: () => void;
    onSubmit: (payload: BotLLMSettingsSubmit) => void;
    /** Header title when the dialog is the Model tab of the Settings dialog; labels.title then heads the body. */
    heading?: string;
    /** "添加服务商" jump into the app's provider management; sits on the section-title row. */
    onAddProvider?: () => void;
    /** Tab strip rendered under the header (Settings dialog). */
    tabs?: ReactNode;
    lang?: string;
    /** A desktop service is installed locally, so the four local stages are required. */
    localDesktop?: boolean;
    initialLocalRoles?: BotLLMRolesSetting | null;
};

const ROLE_KEYS: RoleKey[] = ['foreground', 'background', 'computer_use', 'grounder', 'decision'];

function willFetchModels(provider: BotLLMProviderOption | undefined): provider is BotLLMProviderOption {
    if (provider == null || provider.isHubService || provider.url.trim() === '') return false;
    return provider.key.trim() !== '' || isQoderProvider(provider.name);
}

function modelChoices(provider: BotLLMProviderOption | undefined, current: string, fetched: string[]): string[] {
    const input = {
        configuredModel: current.trim() || provider?.model.trim() || '',
        cachedModels: provider?.models ?? [],
        fetchedModels: fetched,
    };
    if (provider?.isHubService) {
        // The official service publishes capability bands (auto, low, mid,
        // high) and does not answer a catalog request here, so the bands are
        // synthesized. The decision row needs them: the question every
        // message asks cannot wait for the slowest band to answer.
        return orderCapabilityModels([input.configuredModel, ...hubCapabilityModelOptions([])]);
    }
    return isQoderProvider(provider?.name)
        ? replaceCachedModelsWithLiveCatalog(input)
        : buildSidebarModelOptions(input);
}

function seedModel(provider: BotLLMProviderOption | undefined, current: string): string {
    const options = modelChoices(provider, '', []);
    if (current && options.includes(current)) return current;
    return options[0] ?? '';
}

/**
 * Probe one role selection without saving. The backend resolves the provider
 * by name from this computer's config (refreshing a managed OAuth login if
 * needed), sends the tiny chat completion, and does not persist anything. The
 * binding loads on demand so stubs of the Wails App module do not have to
 * export a method they never call (same shape as the share-dialog probe).
 */
async function probeBotRoleModel(providerName: string, model: string): Promise<string> {
    const { ProbeMaclawLLMProviderModel } = await import('../../../wailsjs/go/main/App');
    const result = await ProbeMaclawLLMProviderModel(providerName, model);
    return String((result as { message?: string } | null)?.message ?? '').trim();
}

type RoleTestState = { state: 'idle' | 'testing' | 'success' | 'error'; message: string };

/**
 * One choice for every bot on this account.
 * Default hands every role back to the service. Custom expands the four role
 * rows and is the only place a provider and model are set. There is no
 * per-role "follow Hub" switch: that is what Default already means. The
 * grounding model keeps "not used", because leaving it unset is not the same
 * as following the service — the computer-use model then clicks by itself.
 */
export function BotLLMSettingsDialog({
    labels,
    providers,
    initialMode,
    initialName,
    initialModel,
    initialRoles,
    needsRoleSave = false,
    notice,
    saving,
    onClose,
    onSubmit,
    heading,
    onAddProvider,
    tabs,
    lang,
    localDesktop = false,
    initialLocalRoles,
}: BotLLMSettingsDialogProps) {
    const titleId = useId();
    const t = (en: string, zhHans: string, zhHant = zhHans) => panelText(lang ?? '', en, zhHans, zhHant);
    const options = useMemo(() => collectProviderOptions(providers, initialRoles, initialMode === 'custom' ? initialName : '', initialMode === 'custom' ? initialModel : ''), [providers, initialRoles, initialMode, initialName, initialModel]);
    const localOptions = useMemo(() => withOfficial(collectProviderOptions(providers, initialLocalRoles, '', '')), [providers, initialLocalRoles]);
    const [mode, setMode] = useState<'default' | 'custom'>(initialMode === 'custom' && options.length > 0 ? 'custom' : initialMode === 'custom' && options.length === 0 ? 'default' : initialMode);
    const [drafts, setDrafts] = useState<Record<RoleKey, RoleDraft>>(() => initialDrafts(options, initialMode, initialName, initialModel, initialRoles));
    const [localDrafts, setLocalDrafts] = useState<Record<RoleKey, RoleDraft>>(() => initialLocalDrafts(localOptions, initialLocalRoles));
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !saving });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!saving) onClose(); } });

    const roleReady = (key: RoleKey) => {
        const draft = drafts[key];
        if (key === 'grounder' && draft.unused) return true;
        return draft.providerName.trim() !== '' && draft.model.trim() !== '';
    };
    const localReady = (key: RoleKey) => localDrafts[key].providerName.trim() !== '' && localDrafts[key].model.trim() !== '';
    const canSave = !saving && (mode === 'default' || (options.length > 0 && ROLE_KEYS.every(roleReady))) && (!localDesktop || ROLE_KEYS.every(localReady));

    const chooseMode = (next: 'default' | 'custom') => {
        if (next === 'custom' && options.length === 0) return;
        setMode(next);
    };

    const pickProvider = (key: RoleKey, name: string) => {
        const provider = options.find(item => item.name === name);
        setDrafts(prev => ({
            ...prev,
            [key]: {
                providerName: name,
                model: seedModel(provider, prev[key].model),
                unused: false,
                inherit: false,
            },
        }));
    };

    const setModel = (key: RoleKey, model: string) => {
        // A model the owner picked is a choice, not an inheritance. The row
        // kept `inherit` otherwise, the payload was `{inherit:true}`, and
        // the choice was thrown away on save (review 2026-12-13).
        setDrafts(prev => ({ ...prev, [key]: { ...prev[key], model, inherit: false } }));
    };

    const setGrounderUnused = (unused: boolean) => {
        setDrafts(prev => ({ ...prev, grounder: { ...prev.grounder, unused } }));
    };

    const pickLocalProvider = (key: RoleKey, name: string) => {
        const provider = localOptions.find(item => item.name === name);
        setLocalDrafts(prev => ({
            ...prev,
            [key]: {
                providerName: name,
                model: seedModel(provider, prev[key].model),
                unused: false,
                inherit: false,
            },
        }));
    };

    const setLocalModel = (key: RoleKey, model: string) => {
        // The same contract as the cloud row: picking a model ends the
        // inheritance (review 2026-12-13).
        setLocalDrafts(prev => ({ ...prev, [key]: { ...prev[key], model, inherit: false } }));
    };

    const submit = () => {
        if (!canSave) return;
        const localRoles = localDesktop ? localRolePayload(localDrafts, localOptions) : undefined;
        if (mode === 'default') {
            onSubmit({ mode: 'default', localRoles });
            return;
        }
        const roles = {
            foreground: rolePayload(drafts.foreground, options, false),
            background: rolePayload(drafts.background, options, false),
            computer_use: rolePayload(drafts.computer_use, options, false),
            grounder: rolePayload(drafts.grounder, options, true),
            decision: rolePayload(drafts.decision, options, false),
        };
        const foreground = roles.foreground;
        onSubmit({
            mode: 'custom',
            name: foreground.official ? undefined : foreground.name,
            url: foreground.official ? undefined : foreground.url,
            key: foreground.official ? undefined : foreground.key,
            model: foreground.model,
            protocol: foreground.official ? undefined : foreground.protocol,
            wire_api: foreground.official ? undefined : foreground.wire_api,
            roles,
            localRoles,
        });
    };

    const handleKeyDown = (event: ReactKeyboardEvent) => {
        if (event.key === 'Enter') {
            const native = event.nativeEvent as KeyboardEvent;
            if (native.isComposing || native.keyCode === 229) return;
            if (event.target instanceof HTMLButtonElement) return;
            if (event.target instanceof Element && event.target.closest('[data-testid="bot-llm-roles"], [data-testid="bot-local-roles"]')) return;
            event.preventDefault();
            event.stopPropagation();
            submit();
            return;
        }
        onKeyDown(event);
    };

    const rows: Array<[RoleKey, string, string]> = [
        ['foreground', t('Foreground', '前台交互', '前台互動'), t('Planning and chat', '规划与对话', '規劃與對話')],
        ['background', t('Background', '后台执行', '後台執行'), t('Worker loops', '后台任务循环', '後台任務循環')],
        ['computer_use', t('Computer use', '电脑操作', '電腦操作'), t('Screenshots and clicks', '截图与点击', '截圖與點擊')],
        ['decision', t('Decision model', '判定模型', '判定模型'), t(
            'Decides what each message means: a new task, a supplement, the answer to a question, or chat. Left as it is, it follows the foreground model.',
            '判断每条消息是新任务、补充、对提问的回答还是聊天。保持默认即跟随前台交互模型。',
            '判斷每條訊息是新任務、補充、對提問的回答還是聊天。保持預設即跟隨前台互動模型。',
        )],
        ['grounder', t('Grounding model', '定位模型', '定位模型'), t(
            'Optional. Finds the click point when Computer Use names a target in words (e.g. UI-TARS, Qwen-VL). If unset or it fails, the Computer Use model clicks by itself.',
            '可选。电脑操作用文字描述点击目标时，由它给出坐标（如 UI-TARS、Qwen-VL）。不设置或定位失败时，由电脑操作模型自己点击。',
            '可選。電腦操作用文字描述點擊目標時，由它給出座標（如 UI-TARS、Qwen-VL）。不設定或定位失敗時，由電腦操作模型自己點擊。',
        )],
    ];

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={handleKeyDown}>
            <div
                className="modal-content custom-dialog bot-llm-dialog"
                ref={dialogRef}
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid="bot-llm-dialog"
                tabIndex={-1}
                {...dialogProps}
            >
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading ?? labels.title}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={labels.close} disabled={saving} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
                                <path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                            </svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body">
                    {heading || onAddProvider ? (
                        <h4 className="bot-llm-dialog__section">
                            {heading ? <span>{labels.title}</span> : null}
                            {onAddProvider ? (
                                <button type="button" disabled={saving} data-testid="bot-llm-add-provider" onClick={onAddProvider}>
                                    {t('Add provider', '添加服务商', '添加服務商')}
                                </button>
                            ) : null}
                        </h4>
                    ) : null}
                    <p className="bot-llm-dialog__hint">{labels.sharedHint}</p>
                    {needsRoleSave ? <p className="bot-llm-dialog__notice" role="status">{labels.roleSaveHint}</p> : null}

                    <div
                        className={`bot-llm-dialog__option${mode === 'default' ? ' is-selected' : ''}`}
                        onClick={() => { if (!saving) chooseMode('default'); }}
                    >
                        <label className="bot-llm-dialog__radio">
                            <input
                                type="radio"
                                name="bot-llm-mode"
                                value="default"
                                checked={mode === 'default'}
                                disabled={saving}
                                onChange={() => chooseMode('default')}
                                data-testid="bot-llm-mode-default"
                            />
                            <span>{labels.useDefault}</span>
                        </label>
                        <p className="bot-llm-dialog__subhint">{labels.defaultHint}</p>
                    </div>

                    <div
                        className={`bot-llm-dialog__option${mode === 'custom' ? ' is-selected' : ''}${options.length === 0 ? ' is-disabled' : ''}`}
                        onClick={() => { if (!saving) chooseMode('custom'); }}
                    >
                        <label className="bot-llm-dialog__radio">
                            <input
                                type="radio"
                                name="bot-llm-mode"
                                value="custom"
                                checked={mode === 'custom'}
                                disabled={saving || options.length === 0}
                                onChange={() => chooseMode('custom')}
                                data-testid="bot-llm-mode-custom"
                            />
                            <span>{labels.useCustom}</span>
                        </label>
                        <p className="bot-llm-dialog__subhint">{labels.customHint}</p>
                        {options.length === 0 ? <p className="bot-llm-dialog__subhint" role="status">{labels.noProviders}</p> : null}

                        {mode === 'custom' && options.length > 0 ? (
                            <div className="bot-llm-dialog__roles is-inline" data-testid="bot-llm-roles">
                                {rows.map(([key, title, hint]) => (
                                    <RoleRow
                                        key={key}
                                        roleKey={key}
                                        title={title}
                                        hint={hint}
                                        draft={drafts[key]}
                                        options={options}
                                        labels={labels}
                                        saving={saving}
                                        lang={lang}
                                        savedModel={savedModelFor(key, initialRoles, initialName, initialModel)}
                                        onProvider={name => pickProvider(key, name)}
                                        onModel={model => setModel(key, model)}
                                        onUnused={key === 'grounder' ? setGrounderUnused : undefined}
                                    />
                                ))}
                            </div>
                        ) : null}
                    </div>

                    {localDesktop ? (
                        <div className="bot-llm-dialog__local" data-testid="bot-llm-local">
                            <h4 className="bot-llm-dialog__section">{t('Local stage models', '本地阶段模型', '本地階段模型')}</h4>
                            <p className="bot-llm-dialog__hint">{t(
                                'A local desktop always uses these stages. Default and Custom above apply only to the cloud. Each stage starts as MaClaw official.',
                                '本地桌面固定使用这些阶段。上面的默认和自定义只影响云端。每一阶段默认是 MaClaw 官方。',
                                '本地桌面固定使用這些階段。上面的預設和自訂只影響雲端。每一階段預設是 MaClaw 官方。',
                            )}</p>
                            <div className="bot-llm-dialog__roles" data-testid="bot-local-roles">
                                {rows.map(([key, title]) => (
                                    <RoleRow
                                        key={key}
                                        roleKey={key}
                                        title={title}
                                        hint={t('MaClaw official, or a provider on this computer.', 'MaClaw 官方，或这台电脑上的服务商。', 'MaClaw 官方，或這台電腦上的服務商。')}
                                        draft={localDrafts[key]}
                                        options={localOptions}
                                        labels={labels}
                                        saving={saving}
                                        lang={lang}
                                        savedModel={savedModelFor(key, initialLocalRoles, '', '')}
                                        testIdPrefix="bot-local-role"
                                        onProvider={name => pickLocalProvider(key, name)}
                                        onModel={model => setLocalModel(key, model)}
                                    />
                                ))}
                            </div>
                        </div>
                    ) : null}

                    {notice ? <p className="bot-llm-dialog__notice" role="status">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={saving}>{labels.cancel}</button>
                    <button type="button" className="btn-primary" data-testid="bot-llm-save" onClick={submit} disabled={!canSave}>{labels.save}</button>
                </div>
            </div>
        </div>
    );
}

function RoleRow({
    roleKey,
    title,
    hint,
    draft,
    options,
    labels,
    saving,
    lang,
    savedModel,
    testIdPrefix = 'bot-role',
    onProvider,
    onModel,
    onUnused,
}: {
    roleKey: RoleKey;
    title: string;
    hint: string;
    draft: RoleDraft;
    options: BotLLMProviderOption[];
    labels: BotLLMSettingsDialogLabels;
    saving: boolean;
    lang?: string;
    savedModel: string;
    testIdPrefix?: string;
    onProvider: (name: string) => void;
    onModel: (model: string) => void;
    onUnused?: (unused: boolean) => void;
}) {
    const t = (en: string, zhHans: string, zhHant = zhHans) => panelText(lang ?? '', en, zhHans, zhHant);
    const providerId = useId();
    const modelId = useId();
    const provider = options.find(item => item.name === draft.providerName) ?? options[0];
    const showFields = roleKey !== 'grounder' || !draft.unused;
    const [test, setTest] = useState<RoleTestState>({ state: 'idle', message: '' });
    const testSeq = useRef(0);
    // A concrete provider row (not the Hub/MaClaw official pseudo-entry) is
    // what the backend can resolve by name; official rows have no URL to hit.
    const testable = !!provider && !provider.isHubService && provider.name.trim() !== '';
    const testModel = draft.model.trim() || provider?.model.trim() || '';

    // Switching provider or model invalidates a shown result: the sentence
    // describes a different combination. The seq bump also aborts a test
    // that is still in flight for the previous combo.
    useEffect(() => {
        testSeq.current += 1;
        setTest({ state: 'idle', message: '' });
    }, [provider?.name, testModel]);

    const runTest = () => {
        if (!testable || saving || test.state === 'testing') return;
        const providerName = provider?.name.trim() ?? '';
        if (providerName === '' || testModel === '') return;
        const current = ++testSeq.current;
        setTest({ state: 'testing', message: '' });
        probeBotRoleModel(providerName, testModel)
            .then(reply => {
                if (current !== testSeq.current) return;
                setTest({ state: 'success', message: reply });
            })
            .catch(error => {
                if (current !== testSeq.current) return;
                const raw = error instanceof Error ? error.message : String(error);
                setTest({ state: 'error', message: formatProviderTestErrorOrFallback(raw, t) });
            });
    };

    return (
        <div className="bot-role-assignments__row is-customized" data-testid={`${testIdPrefix}-${roleKey}`}>
            <div className="bot-role-assignments__head">
                <div className="bot-role-assignments__label" title={hint}>
                    <span className="bot-role-assignments__title">{title}</span>
                    <span className="bot-role-assignments__hint">{hint}</span>
                    {draft.inherit ? (
                        <span
                            className="bot-role-assignments__inherit"
                            data-testid={`${testIdPrefix}-${roleKey}-inherit`}
                        >
                            {t('Follows the foreground model', '跟随前台交互模型', '跟隨前台互動模型')}
                        </span>
                    ) : null}
                </div>
                {onUnused ? (
                    <label className="bot-role-assignments__follow">
                        <input
                            type="checkbox"
                            aria-label={t('Grounding model not used', '不使用定位模型', '不使用定位模型')}
                            checked={draft.unused}
                            disabled={saving}
                            data-testid="bot-role-grounder-unused"
                            onChange={event => onUnused(event.target.checked)}
                        />
                        {t('Not used', '不使用', '不使用')}
                    </label>
                ) : null}
            </div>
            {showFields ? (
                <>
                    <div className={`bot-role-assignments__fields${testable ? ' has-test' : ''}`}>
                        <div className="bot-role-assignments__field">
                            <label className="bot-role-assignments__field-label" htmlFor={providerId}>{labels.providerLabel}</label>
                            <select
                                id={providerId}
                                className="form-input bot-llm-dialog__select"
                                aria-label={`${title} ${labels.providerLabel}`}
                                value={provider?.name ?? ''}
                                disabled={saving}
                                data-testid={`${testIdPrefix}-${roleKey}-provider`}
                                onClick={event => event.stopPropagation()}
                                onChange={event => onProvider(event.target.value)}
                            >
                                {options.map(item => (
                                    <option key={item.name} value={item.name}>{item.name}</option>
                                ))}
                            </select>
                        </div>
                        <RoleModelSelect
                            id={modelId}
                            title={title}
                            provider={provider}
                            model={draft.model}
                            savedModel={draft.providerName === provider?.name ? savedModel : ''}
                            labels={labels}
                            saving={saving}
                            testId={`${testIdPrefix}-${roleKey}-model`}
                            onChange={onModel}
                        />
                        {testable ? (
                            <button
                                type="button"
                                className="bot-role-assignments__test-btn"
                                disabled={saving || test.state === 'testing' || testModel === ''}
                                aria-busy={test.state === 'testing' || undefined}
                                data-testid={`${testIdPrefix}-${roleKey}-test`}
                                onClick={event => { event.stopPropagation(); runTest(); }}
                            >
                                {test.state === 'testing' ? labels.testing : labels.test}
                            </button>
                        ) : null}
                    </div>
                    {testable && test.state !== 'idle' ? (
                        <p
                            className="bot-llm-dialog__test-result bot-role-assignments__test-inline-result"
                            role="status"
                            data-state={test.state}
                            data-testid={`${testIdPrefix}-${roleKey}-test-result`}
                        >
                            {test.state === 'testing' ? labels.testing : test.state === 'success' ? labels.testOk : test.message}
                        </p>
                    ) : null}
                </>
            ) : null}
        </div>
    );
}

function RoleModelSelect({
    id,
    title,
    provider,
    model,
    savedModel,
    labels,
    saving,
    testId,
    onChange,
}: {
    id: string;
    title: string;
    provider: BotLLMProviderOption | undefined;
    model: string;
    savedModel: string;
    labels: BotLLMSettingsDialogLabels;
    saving: boolean;
    testId: string;
    onChange: (model: string) => void;
}) {
    const preferred = savedModel.trim() || model;
    const [choices, setChoices] = useState<string[]>(() => modelChoices(provider, preferred, []));
    const [loading, setLoading] = useState(() => willFetchModels(provider));
    const seq = useRef(0);
    const providerName = provider?.name ?? '';
    const providerURL = provider?.url ?? '';
    const providerKey = provider?.key ?? '';

    useEffect(() => {
        const current = ++seq.current;
        const seeded = modelChoices(provider, preferred, []);
        setChoices(seeded);
        if (!seeded.includes(model) && seeded[0]) onChange(seeded[0]);
        if (!willFetchModels(provider)) {
            setLoading(false);
            return;
        }
        setLoading(true);
        const fetchArgs: [string, string, string, string, string?] = [
            provider.url,
            provider.key,
            provider.protocol || 'openai',
            provider.agentType || 'openclaw',
        ];
        const fetchProviderName = providerNameForModelFetch(provider.name);
        if (fetchProviderName) fetchArgs.push(fetchProviderName);
        FetchProviderModels(...fetchArgs)
            .then(items => {
                if (current !== seq.current) return;
                const fetched = (Array.isArray(items) ? items : [])
                    .map(item => String(item?.id ?? item?.name ?? '').trim())
                    .filter(item => item !== '');
                const next = modelChoices(provider, preferred, fetched);
                setChoices(next);
                if (!next.includes(model) && next[0]) onChange(next[0]);
            })
            .catch(() => {
                // Keep the seeded options; the service may not expose a list.
            })
            .finally(() => {
                if (current === seq.current) setLoading(false);
            });
        // The model is read when the provider changes. Following it would
        // refetch on every selection.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [providerName, providerURL, providerKey]);

    return (
        <div className="bot-role-assignments__field">
            <label className="bot-role-assignments__field-label" htmlFor={id}>{labels.modelLabel}</label>
            <select
                id={id}
                className="form-input bot-llm-dialog__select"
                aria-label={`${title} ${labels.modelLabel}`}
                value={choices.includes(model) ? model : (choices[0] ?? '')}
                disabled={saving || choices.length === 0}
                data-testid={testId}
                onClick={event => event.stopPropagation()}
                onChange={event => onChange(event.target.value)}
            >
                {choices.map(item => (
                    <option key={item} value={item}>{item}</option>
                ))}
            </select>
            {loading ? <p className="bot-llm-dialog__subhint" role="status">{labels.modelLoading}</p> : null}
            {!loading && choices.length === 0 ? <p className="bot-llm-dialog__subhint" role="status">{labels.modelEmpty}</p> : null}
        </div>
    );
}

function rolePayload(draft: RoleDraft, options: BotLLMProviderOption[], grounder: boolean): BotLLMRoleSubmit {
    if (grounder && draft.unused) return { unused: true };
    if (draft.inherit) return grounder ? { unused: true } : { inherit: true };
    const provider = options.find(item => item.name === draft.providerName) ?? options[0];
    if (!provider) return { model: draft.model };
    if (provider.isHubService) return { official: true, model: draft.model };
    return {
        name: provider.name,
        url: provider.url,
        key: provider.key,
        model: draft.model,
        protocol: provider.protocol || '',
        wire_api: provider.wireAPI || '',
    };
}

function collectProviderOptions(providers: BotLLMProviderOption[], roles: BotLLMRolesSetting | null | undefined, legacyName: string, legacyModel: string): BotLLMProviderOption[] {
    const usable = providers.filter(item => item.name.trim() !== '' && (item.key.trim() !== '' || item.isHubService));
    const names = new Set(usable.map(item => item.name));
    const extras: BotLLMProviderOption[] = [];
    const addSaved = (role?: BotLLMRoleSetting) => {
        const name = role?.name?.trim() ?? '';
        if (!role || role.unused || role.official || name === '' || names.has(name)) return;
        names.add(name);
        extras.push({
            name,
            url: role.url?.trim() || '',
            key: '',
            model: role.model?.trim() || '',
            protocol: role.protocol?.trim() || '',
            wireAPI: role.wireAPI?.trim() || '',
            models: role.model?.trim() ? [role.model.trim()] : [],
            agentType: '',
            isHubService: false,
        });
    };
    if (roles) {
        addSaved(roles.foreground);
        addSaved(roles.background);
        addSaved(roles.computer_use);
        addSaved(roles.grounder);
        addSaved(roles.decision);
    } else if (legacyName.trim() !== '' && !names.has(legacyName.trim())) {
        addSaved({ name: legacyName, model: legacyModel });
    }
    const wantsOfficial = !!roles && [roles.foreground, roles.background, roles.computer_use, roles.grounder, roles.decision].some(role => role?.official);
    if (wantsOfficial && !usable.some(item => item.isHubService)) {
        extras.unshift({
            name: 'Hub',
            url: '',
            key: '',
            model: '',
            protocol: '',
            wireAPI: '',
            models: [],
            agentType: '',
            isHubService: true,
        });
    }
    return [...usable, ...extras];
}

function savedModelFor(key: RoleKey, roles: BotLLMRolesSetting | null | undefined, legacyName: string, legacyModel: string): string {
    const role = roles?.[key];
    if (role?.model?.trim()) return role.model.trim();
    if (!roles && key !== 'grounder') return legacyModel.trim();
    return '';
}

const OFFICIAL_PROVIDER: BotLLMProviderOption = {
    name: 'MaClaw 官方',
    url: '',
    key: '',
    model: 'auto',
    protocol: '',
    wireAPI: '',
    models: ['auto'],
    agentType: '',
    isHubService: true,
};

function withOfficial(options: BotLLMProviderOption[]): BotLLMProviderOption[] {
    const usableHub = options.some(item => item.isHubService && (item.model.trim() !== '' || item.models.length > 0));
    if (usableHub) return options;
    const rest = options.filter(item => !item.isHubService && item.name !== OFFICIAL_PROVIDER.name);
    return [OFFICIAL_PROVIDER, ...rest];
}

function localRolePayload(drafts: Record<RoleKey, RoleDraft>, options: BotLLMProviderOption[]): BotLLMSettingsSubmit['localRoles'] {
    return {
        foreground: rolePayload(drafts.foreground, options, false),
        background: rolePayload(drafts.background, options, false),
        computer_use: rolePayload(drafts.computer_use, options, false),
        grounder: rolePayload(drafts.grounder, options, false),
        decision: rolePayload(drafts.decision, options, false),
    };
}

function initialLocalDrafts(options: BotLLMProviderOption[], roles: BotLLMRolesSetting | null | undefined): Record<RoleKey, RoleDraft> {
    const official = { official: true, model: 'auto' };
    return {
        foreground: draftFor(roles?.foreground?.official || roles?.foreground?.name ? roles.foreground : official, options, false),
        background: draftFor(roles?.background?.official || roles?.background?.name ? roles.background : official, options, false),
        computer_use: draftFor(roles?.computer_use?.official || roles?.computer_use?.name ? roles.computer_use : official, options, false),
        grounder: draftFor(roles?.grounder?.official || roles?.grounder?.name ? roles.grounder : official, options, false),
        decision: roles?.decision ? draftFor(roles.decision, options, false) : inheritDraft(options),
    };
}

function initialDrafts(options: BotLLMProviderOption[], mode: 'default' | 'custom', legacyName: string, legacyModel: string, roles: BotLLMRolesSetting | null | undefined): Record<RoleKey, RoleDraft> {
    const legacy = mode === 'custom' && !roles ? { name: legacyName.trim(), model: legacyModel.trim() } : undefined;
    return {
        foreground: draftFor(roles?.foreground ?? legacy, options, false),
        background: draftFor(roles?.background ?? legacy, options, false),
        computer_use: draftFor(roles?.computer_use ?? legacy, options, false),
        grounder: draftFor(roles?.grounder, options, true),
        // The decision follows the foreground model until the owner picks
        // one: it is asked on every message and must not need a model of
        // its own to work.
        decision: roles?.decision ? draftFor(roles.decision, options, false) : inheritDraft(options),
    };
}

// inheritDraft is the default of a role that follows the service, and so
// the foreground model. It keeps a provider so the row renders a model,
// and inherit so the save pins nothing.
function inheritDraft(options: BotLLMProviderOption[]): RoleDraft {
    const first = options[0];
    return { providerName: first?.name ?? '', model: seedModel(first, first?.model ?? ''), unused: false, inherit: true };
}

function draftFor(role: BotLLMRoleSetting | undefined, options: BotLLMProviderOption[], grounder: boolean): RoleDraft {
    const first = options[0];
    const blank: RoleDraft = { providerName: first?.name ?? '', model: seedModel(first, first?.model ?? ''), unused: grounder, inherit: false };
    if (role?.inherit && !grounder) {
        return { ...blank, unused: false, inherit: true };
    }
    if (!role || (grounder && (role.unused || role.inherit || (!role.official && !role.name?.trim() && !role.model?.trim())))) {
        return blank;
    }
    if (role.official) {
        const hub = options.find(item => item.isHubService) ?? first;
        const model = role.model?.trim() || seedModel(hub, '');
        return { providerName: hub?.name ?? '', model, unused: false, inherit: false };
    }
    const name = role.name?.trim() ?? '';
    const match = options.find(item => item.name === name) ?? first;
    const model = role.model?.trim() || seedModel(match, '');
    if (!match) return { providerName: '', model, unused: false, inherit: false };
    return { providerName: match.name, model: model || seedModel(match, ''), unused: false, inherit: false };
}
