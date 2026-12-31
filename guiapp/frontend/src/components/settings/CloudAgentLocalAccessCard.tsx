import { useCallback, useEffect, useMemo, useState } from 'react';
import { GetCloudAgentLocalAccess, PickBotLocalAccessFolder, SaveCloudAgentLocalAccess } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';

// The cloud agent's access to this computer.
//
// The two permissions belong to the cloud agent alone; the whitelist is
// shared with every other caller on this computer. The card says so next
// to the lists, because editing them changes what the bot may use too.
type AccessMode = 'ask' | 'full' | 'denied';

type CloudLocalRoot = {
    path: string;
    name?: string;
    write?: boolean;
};

type CloudLocalAccessState = {
    files: AccessMode;
    network: AccessMode;
    roots: CloudLocalRoot[];
    net_allow: string[];
    online?: boolean;
};

type CloudAgentLocalAccessCardProps = {
    lang: string;
    showToastMessage: (message: string) => void;
};

const ACCESS_MODES: AccessMode[] = ['ask', 'full', 'denied'];

const normalizeMode = (value: unknown): AccessMode => {
    const text = String(value || '').trim();
    return (ACCESS_MODES as string[]).includes(text) ? (text as AccessMode) : 'ask';
};

const parseHostLines = (text: string): string[] =>
    text.split('\n').map((line) => line.trim()).filter(Boolean);

const normalizeFolderKey = (path: string): string => {
    const trimmed = path.trim();
    const withoutTrailing = trimmed.replace(/[\\/]+$/, '');
    const base = withoutTrailing || trimmed;
    return /^[A-Za-z]:/.test(base) ? base.toLowerCase() : base;
};

const ShieldIcon = () => (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M12 3 4 6v6c0 4.4 3.4 8.4 8 9 4.6-.6 8-4.6 8-9V6l-8-3Z" />
        <path d="m9 12 2 2 4-4" />
    </svg>
);

const FolderIcon = () => (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
    </svg>
);

const PlusIcon = () => (
    <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M12 5v14M5 12h14" />
    </svg>
);

const snapshotSignature = (
    files: AccessMode,
    network: AccessMode,
    roots: CloudLocalRoot[],
    netAllow: string[],
) => JSON.stringify({
    files,
    network,
    roots: roots.map((r) => r.path),
    netAllow,
});

export const CloudAgentLocalAccessCard = ({ lang, showToastMessage }: CloudAgentLocalAccessCardProps) => {
    const t = useCallback((en: string, zhHans: string, zhHant?: string) => localizeText(lang, en, zhHans, zhHant || zhHans), [lang]);

    const [files, setFiles] = useState<AccessMode>('ask');
    const [network, setNetwork] = useState<AccessMode>('ask');
    const [roots, setRoots] = useState<CloudLocalRoot[]>([]);
    const [netText, setNetText] = useState('');
    const [savedSignature, setSavedSignature] = useState('');
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [online, setOnline] = useState(false);
    const [notice, setNotice] = useState('');

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const next = await GetCloudAgentLocalAccess();
            const nextFiles = normalizeMode(next?.files);
            const nextNetwork = normalizeMode(next?.network);
            const nextRoots = Array.isArray(next?.roots) ? next.roots : [];
            const allow = Array.isArray(next?.net_allow) ? next.net_allow : [];
            setFiles(nextFiles);
            setNetwork(nextNetwork);
            setRoots(nextRoots);
            setNetText(allow.join('\n'));
            setSavedSignature(snapshotSignature(nextFiles, nextNetwork, nextRoots, allow));
            setOnline(!!next?.online);
            setNotice('');
        } catch (error) {
            setNotice(error instanceof Error ? error.message : String(error));
        } finally {
            setLoading(false);
        }
    }, []);

    useEffect(() => { void load(); }, [load]);

    const hostRules = useMemo(() => parseHostLines(netText), [netText]);
    const hasUnsavedChanges = useMemo(
        () => !loading && savedSignature !== '' && snapshotSignature(files, network, roots, hostRules) !== savedSignature,
        [files, network, roots, hostRules, loading, savedSignature],
    );

    const modeOptions = (current: AccessMode, onPick: (mode: AccessMode) => void, name: string) => (
        <div className="cloud-agent-choice-grid cloud-agent-choice-grid--three" role="radiogroup" aria-label={name}>
            {ACCESS_MODES.map((mode) => (
                <label
                    key={mode}
                    className="cloud-agent-choice"
                    data-active={current === mode}
                    data-tone={mode}
                >
                    <input
                        type="radio"
                        name={name}
                        checked={current === mode}
                        disabled={saving}
                        onChange={() => onPick(mode)}
                    />
                    <span className="cloud-agent-choice__body">
                        <span className="cloud-agent-choice__title">
                            {mode === 'ask'
                                ? t('Ask', '询问')
                                : mode === 'full'
                                    ? t('Full control', '完全控制')
                                    : t('Deny', '禁止')}
                        </span>
                        <span className="cloud-agent-choice__desc">
                            {mode === 'ask'
                                ? t('New folders and hosts ask you first.', '新的目录和主机先问你。')
                                : mode === 'full'
                                    ? t('No questions, and the whitelist is not consulted.', '不再询问，也不看白名单。')
                                    : t('Refused outright, even for whitelisted targets.', '一律拒绝，白名单命中也拒绝。')}
                        </span>
                    </span>
                </label>
            ))}
        </div>
    );

    const addFolder = async () => {
        try {
            const picked = await PickBotLocalAccessFolder();
            if (!picked) return;
            const pickedKey = normalizeFolderKey(picked);
            if (roots.some((root) => normalizeFolderKey(root.path) === pickedKey)) {
                showToastMessage(t('This folder is already in the allowed list.', '该目录已在允许列表中。'));
                return;
            }
            setRoots([...roots, { path: picked, write: false }]);
        } catch (error) {
            showToastMessage(error instanceof Error ? error.message : String(error));
        }
    };

    const save = async () => {
        setSaving(true);
        setNotice('');
        try {
            const next = await SaveCloudAgentLocalAccess({
                files,
                network,
                roots,
                net_allow: hostRules,
            });
            const saved = next as CloudLocalAccessState;
            const nextFiles = normalizeMode(saved?.files);
            const nextNetwork = normalizeMode(saved?.network);
            const nextRoots = Array.isArray(saved?.roots) ? saved.roots : [];
            const allow = Array.isArray(saved?.net_allow) ? saved.net_allow : [];
            setFiles(nextFiles);
            setNetwork(nextNetwork);
            setRoots(nextRoots);
            setNetText(allow.join('\n'));
            setSavedSignature(snapshotSignature(nextFiles, nextNetwork, nextRoots, allow));
            if (typeof saved?.online === 'boolean') {
                setOnline(saved.online);
            }
            showToastMessage(t('Saved. The new rule applies to the next request.', '已保存，从下一个请求开始生效。'));
        } catch (error) {
            showToastMessage(error instanceof Error ? error.message : String(error));
        } finally {
            setSaving(false);
        }
    };

    return (
        <section className="im-settings-card cloud-agent-card">
            <div className="cloud-agent-card-head">
                <div className="cloud-agent-section-head">
                    <span className="cloud-agent-section-icon"><ShieldIcon /></span>
                    <div className="cloud-agent-section-head__text">
                        <h3 className="cloud-agent-section-title">{t('Local and intranet access', '本地与内网访问')}</h3>
                        <p className="cloud-agent-section-sub">
                            {t(
                                'This card governs how the cloud agent reaches THIS computer and the network it sits on. It only takes effect on this computer — other computers need their own setting.',
                                '这张卡管的是「云端 Agent 访问我这台电脑」以及这台电脑所在的内网。仅对本机生效：别的电脑要各自设置。',
                            )}
                        </p>
                    </div>
                </div>
                <span className="cloud-agent-status" data-online={online}>
                    <span className="cloud-agent-status__dot" />
                    {online ? t('Relay connected', '本地桥已连接') : t('Relay not connected', '本地桥未连接')}
                </span>
            </div>

            <div className="cloud-agent-group">
                <div className="cloud-agent-subsection">
                    <div className="cloud-agent-subhead">
                        <h4 className="cloud-agent-sub-title">{t('Intranet access', '内网访问权限')}</h4>
                    </div>
                    {modeOptions(network, setNetwork, 'cloud-agent-network-access')}
                </div>

                <div className="cloud-agent-subsection">
                    <div className="cloud-agent-subhead">
                        <h4 className="cloud-agent-sub-title">{t('Local file access', '本地文件权限')}</h4>
                    </div>
                    {modeOptions(files, setFiles, 'cloud-agent-file-access')}
                </div>
            </div>

            <div className="cloud-agent-divider" role="separator" />

            <div className="cloud-agent-group">
                <div className="cloud-agent-subsection">
                    <div className="cloud-agent-subhead">
                        <div className="cloud-agent-subhead__left">
                            <h4 className="cloud-agent-sub-title">{t('Allowed folders', '允许的目录')}</h4>
                            {!loading && (
                                <span className="cloud-agent-count-pill">
                                    {t(`${roots.length} folders`, `${roots.length} 个目录`)}
                                </span>
                            )}
                            <span className="cloud-agent-shared-pill">{t('Shared with MBot', '与 MBot 共享')}</span>
                        </div>
                        <button
                            type="button"
                            className="im-settings-button cloud-agent-btn-inline"
                            disabled={saving || loading}
                            onClick={() => void addFolder()}
                        >
                            <PlusIcon />
                            <span>{t('Add folder', '添加目录')}</span>
                        </button>
                    </div>
                    <p className="cloud-agent-section-sub">
                        {t(
                            'This list is shared on this computer: the bot and the cloud agent both read it. Editing it changes what the bot may use as well.',
                            '这份目录列表是这台电脑上共享的：MBot 和云端 Agent 都读它。编辑它同样会改变 MBot 能用哪些目录。',
                        )}
                    </p>
                    {roots.length > 0 ? (
                        <div className="cloud-agent-folder-list">
                            {roots.map((root) => (
                                <div key={root.path} className="cloud-agent-folder-row">
                                    <span className="cloud-agent-folder-row__icon"><FolderIcon /></span>
                                    <span className="cloud-agent-folder-row__path" title={root.path}>{root.path}</span>
                                    <button
                                        type="button"
                                        className="im-settings-button im-settings-button--danger cloud-agent-folder-row__remove"
                                        title={t('Remove ' + root.path, '移除 ' + root.path)}
                                        disabled={saving}
                                        onClick={() => setRoots(roots.filter((item) => item.path !== root.path))}
                                    >
                                        {t('Remove', '移除')}
                                    </button>
                                </div>
                            ))}
                        </div>
                    ) : (
                        !loading && (
                            <div className="cloud-agent-banner cloud-agent-banner--info">
                                {t(
                                    'No folder is allowed yet. While the list is empty the access asks you, and a target you approve is added here on its own.',
                                    '还没有允许任何目录。白名单为空时按「询问」执行，你批准过的目标会自动加入这里。',
                                )}
                            </div>
                        )
                    )}
                </div>

                <div className="cloud-agent-subsection">
                    <div className="cloud-agent-subhead">
                        <div className="cloud-agent-subhead__left">
                            <h4 className="cloud-agent-sub-title">{t('Allowed hosts', '允许的主机')}</h4>
                            {!loading && (
                                <span className="cloud-agent-count-pill">
                                    {t(`${hostRules.length} rules`, `${hostRules.length} 条规则`)}
                                </span>
                            )}
                            <span className="cloud-agent-shared-pill">{t('Shared with MBot', '与 MBot 共享')}</span>
                        </div>
                    </div>
                    <p className="cloud-agent-section-sub">
                        {t(
                            'One per line: an address with a port (10.0.0.5:22), a CIDR range (192.168.1.0/24) or a wildcard name (*.lan). This list is shared with the bot as well.',
                            '每行一个：带端口的地址（10.0.0.5:22）、网段（192.168.1.0/24）或通配域名（*.lan）。这份列表同样是与 MBot 共享的。',
                        )}
                    </p>
                    <textarea
                        className="form-input cloud-agent-hosts-input"
                        aria-label={t('Allowed hosts', '允许的主机')}
                        rows={4}
                        placeholder={'10.0.0.5:22\n192.168.1.0/24\n*.lan'}
                        value={netText}
                        disabled={saving}
                        onChange={(event) => setNetText(event.target.value)}
                    />
                </div>
            </div>

            <div className="cloud-agent-card-footer">
                <div className="cloud-agent-actions cloud-agent-actions--start">
                    <button type="button" className="im-settings-button im-settings-button--accent" disabled={saving || loading} onClick={() => void save()}>
                        {saving ? t('Saving…', '保存中…') : t('Save access settings', '保存访问设置')}
                    </button>
                    <button type="button" className="im-settings-button" disabled={loading || saving} onClick={() => void load()}>
                        {t('Refresh', '刷新')}
                    </button>
                </div>
                {hasUnsavedChanges && (
                    <span className="cloud-agent-dirty-pill">{t('Unsaved changes', '有未保存更改')}</span>
                )}
            </div>
            {notice && <div role="status" className="cloud-agent-banner cloud-agent-banner--error">{notice}</div>}
        </section>
    );
};
