import {
    ClearUserProfile,
    RemoveUserProfileValue,
    ResetUserProfileDimension,
    SetUserProfileMode,
    UserProfileSnapshot,
} from '../../../wailsjs/go/main/App';
import { type Dispatch, type SetStateAction, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { corelib } from '../../../wailsjs/go/models';
import { localizeText } from '../../i18n';
import { openSettingsTab } from '../../utils/settingsNavigation';
import { useDialog } from '../CustomDialog';
import { DataDirectorySection } from './DataDirectorySection';

type ProfileDimension = {
    name?: string;
    label?: string;
    value?: string;
    values?: string[];
    multi_value?: boolean;
    confidence?: number;
    user_confirmed?: boolean;
    expired?: boolean;
    updated_at?: string;
    has_value?: boolean;
    cleared?: boolean;
};

type ProfileSnapshot = {
    owner_id?: string;
    mode?: string;
    mode_from_env?: boolean;
    store_path?: string;
    exists?: boolean;
    dimensions?: ProfileDimension[];
    filled?: number;
    expired?: number;
    read_error?: string;
    hub_status?: string;
    hub_error?: string;
};

type UserDataSettingsPanelProps = {
    lang: string;
    config: corelib.AppConfig | null;
    setConfig: Dispatch<SetStateAction<corelib.AppConfig | null>>;
    showToastMessage: (message: string) => void;
};

const textForLang = localizeText;

const DIMENSION_LABELS: Record<string, [string, string, string]> = {
    communication_style: ['Communication Style', '\u6c9f\u901a\u65b9\u5f0f', '\u6e9d\u901a\u65b9\u5f0f'],
    work_patterns: ['Work Patterns', '\u529e\u4e8b\u504f\u597d', '\u8fa6\u4e8b\u504f\u597d'],
    delivery_preferences: ['Delivery Preferences', '\u4ea4\u4ed8\u504f\u597d', '\u4ea4\u4ed8\u504f\u597d'],
    domain_expertise: ['Domain Expertise', '\u9886\u57df\u4e0e\u4e13\u957f', '\u9818\u57df\u8207\u5c08\u9577'],
    technical_level: ['Technical Level', '\u6280\u672f\u6c34\u5e73', '\u6280\u8853\u6c34\u5e73'],
    preferred_languages: ['Preferred Languages', '\u504f\u597d\u8bed\u8a00', '\u504f\u597d\u8a9e\u8a00'],
    tool_preferences: ['Tool Preferences', '\u5de5\u5177\u504f\u597d', '\u5de5\u5177\u504f\u597d'],
    current_goals: ['Current Goals', '\u5f53\u524d\u4e3b\u7ebf\u4e0e\u76ee\u6807', '\u7576\u524d\u4e3b\u7dda\u8207\u76ee\u6a19'],
    taboos: ['Taboos', '\u96f7\u533a\u4e0e\u7981\u5fcc', '\u96f7\u5340\u8207\u7981\u5fcc'],
    collaboration_rhythm: ['Collaboration Rhythm', '\u534f\u4f5c\u8282\u594f', '\u5354\u4f5c\u7bc0\u594f'],
};

const dimensionDisplayLabel = (lang: string, dim: ProfileDimension) => {
    const key = (dim.name || '').trim().toLowerCase();
    const entry = DIMENSION_LABELS[key];
    if (entry) {
        return textForLang(lang, entry[0], entry[1], entry[2]);
    }
    return dim.label || dim.name || '';
};

const profileModeButtonLabel = (lang: string, mode: 'on' | 'shadow' | 'off') => {
    if (mode === 'on') {
        return textForLang(lang, 'On', '\u5f00\u542f', '\u958b\u555f');
    }
    if (mode === 'off') {
        return textForLang(lang, 'Off', '\u5173\u95ed', '\u95dc\u9589');
    }
    return textForLang(lang, 'Shadow', '\u4ec5\u91c7\u96c6', '\u50c5\u91c7\u96c6');
};

/** 画像总开关的三种状态（§18.1）。 */
const profileModeLabel = (lang: string, mode: string) => {
    if (mode === 'on') {
        return textForLang(lang, 'Enabled', '\u5df2\u542f\u7528', '\u5df2\u555f\u7528');
    }
    if (mode === 'off') {
        return textForLang(lang, 'Disabled', '\u5df2\u5173\u95ed', '\u5df2\u95dc\u9589');
    }
    return textForLang(lang, 'Shadow (recorded, not applied)', '\u5f71\u5b50\u6a21\u5f0f\uff08\u8bb0\u5f55\u4f46\u4e0d\u6ce8\u5165\uff09', '\u5f71\u5b50\u6a21\u5f0f\uff08\u8a18\u9304\u4f46\u4e0d\u6ce8\u5165\uff09');
};

const profileModeHint = (lang: string, mode: string) => {
    if (mode === 'on') {
        return textForLang(
            lang,
            'The profile is collected and applied to every conversation.',
            '\u753b\u50cf\u6b63\u5728\u91c7\u96c6\uff0c\u5e76\u4f1a\u5e94\u7528\u5230\u6bcf\u4e00\u6b21\u5bf9\u8bdd\u3002',
            '\u756b\u50cf\u6b63\u5728\u91c7\u96c6\uff0c\u4e26\u6703\u61c9\u7528\u5230\u6bcf\u4e00\u6b21\u5c0d\u8a71\u3002',
        );
    }
    if (mode === 'off') {
        return textForLang(
            lang,
            'The profile is fully off: nothing is collected, stored, or applied. Existing data stays on disk until you clear it below.',
            '\u753b\u50cf\u5df2\u5b8c\u5168\u5173\u95ed\uff1a\u4e0d\u91c7\u96c6\u3001\u4e0d\u5b58\u50a8\u3001\u4e0d\u5e94\u7528\u3002\u5df2\u6709\u7684\u6570\u636e\u4ecd\u5728\u78c1\u76d8\u4e0a\uff0c\u6e05\u9664\u4e0b\u65b9\u7684\u6309\u94ae\u53ef\u4ee5\u5220\u6389\u3002',
            '\u756b\u50cf\u5df2\u5b8c\u5168\u95dc\u9589\uff1a\u4e0d\u91c7\u96c6\u3001\u4e0d\u5b58\u50a8\u3001\u4e0d\u61c9\u7528\u3002\u5df2\u6709\u7684\u8cc7\u6599\u4ecd\u5728\u78c1\u789f\u4e0a\uff0c\u6e05\u9664\u4e0b\u65b9\u7684\u6309\u9215\u53ef\u4ee5\u522a\u6389\u3002',
        );
    }
    return textForLang(
        lang,
        'The profile is collected and stored, but not applied to conversations yet.',
        '\u753b\u50cf\u6b63\u5728\u91c7\u96c6\u4e0e\u5b58\u50a8\uff0c\u4f46\u6682\u65f6\u4e0d\u4f1a\u5f71\u54cd\u5bf9\u8bdd\u3002',
        '\u756b\u50cf\u6b63\u5728\u91c7\u96c6\u8207\u5b58\u50a8\uff0c\u4f46\u66ab\u6642\u4e0d\u6703\u5f71\u97ff\u5c0d\u8a71\u3002',
    );
};

/** 云端同步状态在统计格里已经说了一句话；只有 error 才需要把原因展开讲。 */
const cloudSyncCellLabel = (lang: string, status?: string) => {
    if (status === 'synced') {
        return textForLang(lang, 'Synced', '\u5df2\u540c\u6b65', '\u5df2\u540c\u6b65');
    }
    if (status === 'pending') {
        return textForLang(lang, 'Syncing', '\u540c\u6b65\u4e2d', '\u540c\u6b65\u4e2d');
    }
    if (status === 'error') {
        return textForLang(lang, 'Failed', '\u672a\u5b8c\u6210', '\u672a\u5b8c\u6210');
    }
    return '\u2014';
};

const formatStamp = (value: string) => {
    if (!value) return '';
    const parsed = new Date(value);
    if (Number.isNaN(parsed.getTime())) return value;
    return parsed.toLocaleString();
};

export const UserDataSettingsPanel = ({ lang, setConfig, config, showToastMessage }: UserDataSettingsPanelProps) => {
    const { showConfirm } = useDialog();
    const [snapshot, setSnapshot] = useState<ProfileSnapshot | null>(null);
    const [loading, setLoading] = useState(false);
    const [clearing, setClearing] = useState(false);
    const [mutatingKey, setMutatingKey] = useState<string | null>(null);

    const loadSnapshot = useCallback(async () => {
        setLoading(true);
        try {
            const next = await UserProfileSnapshot();
            setSnapshot((next || null) as ProfileSnapshot | null);
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        } finally {
            setLoading(false);
        }
    }, [showToastMessage]);

    const busyRef = useRef(false);
    busyRef.current = clearing || mutatingKey !== null;

    useEffect(() => {
        void loadSnapshot();
    }, [loadSnapshot]);

    useEffect(() => {
        let off: (() => void) | undefined;
        try {
            if (typeof EventsOn === 'function') {
                off = EventsOn('user-profile-updated', () => {
                    if (!busyRef.current) {
                        void loadSnapshot();
                    }
                });
            }
        } catch {
            // Non-Wails test/preview environments stay on initial + manual reload.
        }
        return () => {
            if (typeof off === 'function') off();
        };
    }, [loadSnapshot]);

    // 后台云端推送未完成时定期刷新快照，待进入 synced / error 后自动停止。
    useEffect(() => {
        if (snapshot?.hub_status !== 'pending') return;
        const timer = window.setTimeout(() => {
            void loadSnapshot();
        }, 1500);
        return () => window.clearTimeout(timer);
    }, [snapshot?.hub_status, loadSnapshot]);

    const clearProfile = async () => {
        if (clearing) return;
        if (snapshot && !snapshot.exists && !snapshot.read_error) {
            // 本机根本没有画像：没什么可清的，也不该因为点了一次「清除」
            // 就造一份出来（后端那条路也是这么写的）。
            showToastMessage(textForLang(
                lang,
                'There is no profile on this machine yet.',
                '\u672c\u673a\u8fd8\u6ca1\u6709\u753b\u50cf\uff0c\u65e0\u9700\u6e05\u9664\u3002',
                '\u672c\u6a5f\u9084\u6c92\u6709\u756b\u50cf\uff0c\u7121\u9700\u6e05\u9664\u3002',
            ));
            return;
        }
        const confirmed = await showConfirm(
            textForLang(
                lang,
                'Clearing the profile removes every recorded preference, habit and taboo from this machine, and the deletion is synced to your cloud profile so other devices drop it too. This cannot be undone.',
                '\u6e05\u9664\u753b\u50cf\u4f1a\u5220\u6389\u672c\u673a\u8bb0\u5f55\u7684\u5168\u90e8\u504f\u597d\u3001\u4e60\u60ef\u4e0e\u96f7\u533a\uff0c\u5e76\u4e14\u4f1a\u540c\u6b65\u5230\u4e91\u7aef\u753b\u50cf\uff0c\u5176\u4ed6\u8bbe\u5907\u4e0a\u7684\u90a3\u4efd\u4e5f\u4f1a\u4e00\u8d77\u5220\u6389\u3002\u6b64\u64cd\u4f5c\u4e0d\u80fd\u64a4\u9500\u3002',
                '\u6e05\u9664\u756b\u50cf\u6703\u522a\u6389\u672c\u6a5f\u8a18\u9304\u7684\u5168\u90e8\u504f\u597d\u3001\u7fd2\u60ef\u8207\u96f7\u5340\uff0c\u4e26\u4e14\u6703\u540c\u6b65\u5230\u4e91\u7aef\u756b\u50cf\uff0c\u5176\u4ed6\u8a2d\u5099\u4e0a\u7684\u90a3\u4efd\u4e5f\u6703\u4e00\u8d77\u522a\u6389\u3002\u6b64\u64cd\u4f5c\u4e0d\u80fd\u64a4\u92b7\u3002',
            ),
            textForLang(lang, 'Clear user profile', '\u6e05\u9664\u7528\u6237\u753b\u50cf', '\u6e05\u9664\u4f7f\u7528\u8005\u756b\u50cf'),
            { confirmVariant: 'danger' },
        );
        if (!confirmed) return;
        setClearing(true);
        try {
            const next = await ClearUserProfile();
            setSnapshot((next || null) as ProfileSnapshot | null);
            showToastMessage(textForLang(
                lang,
                'User profile cleared.',
                '\u7528\u6237\u753b\u50cf\u5df2\u6e05\u9664\u3002',
                '\u4f7f\u7528\u8005\u756b\u50cf\u5df2\u6e05\u9664\u3002',
            ));
            // 云端那份是后台推的：推的结果稍后才有，此刻先按「本机已清空」显示。
            void loadSnapshot();
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        } finally {
            setClearing(false);
        }
    };

    const resetDimension = async (dim: ProfileDimension) => {
        const name = (dim.name || '').trim();
        if (!name || clearing || mutatingKey) return;
        const key = `dim:${name}`;
        setMutatingKey(key);
        try {
            const next = await ResetUserProfileDimension(name);
            setSnapshot((next || null) as ProfileSnapshot | null);
            const label = dim.label || name;
            showToastMessage(textForLang(
                lang,
                `Cleared "${label}".`,
                `\u5df2\u5220\u9664\u300c${label}\u300d\u3002`,
                `\u5df2\u522a\u9664\u300c${label}\u300d\u3002`,
            ));
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        } finally {
            setMutatingKey(null);
        }
    };

    const removeDimensionValue = async (dim: ProfileDimension, value: string) => {
        const name = (dim.name || '').trim();
        const val = value.trim();
        if (!name || !val || clearing || mutatingKey) return;
        const key = `val:${name}:${val}`;
        setMutatingKey(key);
        try {
            const next = await RemoveUserProfileValue(name, val);
            setSnapshot((next || null) as ProfileSnapshot | null);
            showToastMessage(textForLang(
                lang,
                `Removed "${val}".`,
                `\u5df2\u79fb\u9664\u300c${val}\u300d\u3002`,
                `\u5df2\u79fb\u9664\u300c${val}\u300d\u3002`,
            ));
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        } finally {
            setMutatingKey(null);
        }
    };

    const changeProfileMode = async (nextMode: 'on' | 'shadow' | 'off') => {
        if (clearing || loading || mutatingKey || snapshot?.mode_from_env || nextMode === mode) return;
        setMutatingKey(`mode:${nextMode}`);
        try {
            const next = await SetUserProfileMode(nextMode);
            setSnapshot((next || null) as ProfileSnapshot | null);
            setConfig((prev) => (prev ? new corelib.AppConfig({ ...prev, user_profile_mode: nextMode }) : prev));
            showToastMessage(textForLang(
                lang,
                `Profile mode switched to ${profileModeLabel(lang, nextMode)}.`,
                `\u753b\u50cf\u6a21\u5f0f\u5df2\u5207\u6362\u4e3a\uff1a${profileModeLabel(lang, nextMode)}\u3002`,
                `\u756b\u50cf\u6a21\u5f0f\u5df2\u5207\u63db\u70ba\uff1a${profileModeLabel(lang, nextMode)}\u3002`,
            ));
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        } finally {
            setMutatingKey(null);
        }
    };

    const dimensions = snapshot?.dimensions || [];
    const filled = snapshot?.filled ?? 0;
    const expired = snapshot?.expired ?? 0;
    const mode = snapshot?.mode || 'shadow';
    // error 之外的状态在「云端同步」统计格里已经说了；这里只展开 error 的原因。
    const hubErrorNote = useMemo(() => {
        if (snapshot?.hub_status !== 'error') return '';
        const reason = snapshot?.hub_error || '';
        return textForLang(
            lang,
            `Cloud sync did not finish: ${reason}`,
            `\u4e91\u7aef\u540c\u6b65\u672a\u5b8c\u6210\uff1a${reason}`,
            `\u96f2\u7aef\u540c\u6b65\u672a\u5b8c\u6210\uff1a${reason}`,
        );
    }, [lang, snapshot?.hub_status, snapshot?.hub_error]);

    return (
        <div className="settings-panel user-data-settings-panel">
            <section className="system-settings-card user-data-profile-section">
                <header className="user-data-card-head">
                    <div className="user-data-card-head__copy">
                        <h4>{textForLang(lang, 'User Profile', '\u7528\u6237\u753b\u50cf', '\u4f7f\u7528\u8005\u756b\u50cf')}</h4>
                        <p>
                            {textForLang(
                                lang,
                                'What MaClaw has learned about how you work: communication style, working habits, delivery preferences, expertise, tools, current goals, taboos and collaboration rhythm. It is private to your account.',
                                '\u8fd9\u662f MaClaw \u5b66\u4f1a\u7684\u300c\u4f60\u600e\u4e48\u5e72\u6d3b\u300d\uff1a\u6c9f\u901a\u65b9\u5f0f\u3001\u529e\u4e8b\u4e60\u60ef\u3001\u4ea4\u4ed8\u504f\u597d\u3001\u9886\u57df\u4e0e\u4e13\u957f\u3001\u5de5\u5177\u504f\u597d\u3001\u5f53\u524d\u4e3b\u7ebf\u3001\u96f7\u533a\u4e0e\u534f\u4f5c\u8282\u594f\u3002\u5b83\u5c5e\u4e8e\u4f60\u7684\u79c1\u6709\u6570\u636e\u3002',
                                '\u9019\u662f MaClaw \u5b78\u6703\u7684\u300c\u4f60\u600e\u500b\u5e72\u6d3b\u300d\uff1a\u6c9f\u901a\u65b9\u5f0f\u3001\u8fa6\u4e8b\u7fd2\u60ef\u3001\u4ea4\u4ed8\u504f\u597d\u3001\u9818\u57df\u8207\u5c08\u9577\u3001\u5de5\u5177\u504f\u597d\u3001\u7576\u524d\u4e3b\u7dda\u3001\u96f7\u5340\u8207\u5354\u4f5c\u7bc0\u594f\u3002\u5b83\u5c5c\u65bc\u4f60\u7684\u79c1\u6709\u8cc7\u6599\u3002',
                            )}
                        </p>
                    </div>
                    <button
                        type="button"
                        className="btn-secondary user-data-card-head__refresh"
                        disabled={loading || clearing}
                        onClick={() => void loadSnapshot()}
                    >
                        {textForLang(lang, 'Refresh', '\u5237\u65b0', '\u91cd\u65b0\u6574\u7406')}
                    </button>
                </header>

                <div className="user-data-profile-section__status">
                    <div className="user-data-profile-section__mode">
                        <span className={`user-data-profile-section__badge user-data-profile-section__badge--${mode}`}>
                            <i className="user-data-profile-section__badge-dot" aria-hidden="true" />
                            {profileModeLabel(lang, mode)}
                        </span>
                        <div className="user-data-profile-section__mode-switcher" role="group" aria-label={textForLang(lang, 'Profile mode', '\u753b\u50cf\u6a21\u5f0f', '\u756b\u50cf\u6a21\u5f0f')}>
                            {(['on', 'shadow', 'off'] as const).map((option) => (
                                <button
                                    key={option}
                                    type="button"
                                    className={`btn-secondary user-data-profile-section__mode-btn${mode === option ? ' is-active' : ''}`}
                                    data-testid={`user-profile-mode-${option}`}
                                    aria-pressed={mode === option}
                                    disabled={clearing || loading || mutatingKey !== null || Boolean(snapshot?.mode_from_env)}
                                    onClick={() => void changeProfileMode(option)}
                                >
                                    {profileModeButtonLabel(lang, option)}
                                </button>
                            ))}
                        </div>
                        <span className="user-data-profile-section__mode-hint">
                            {snapshot?.mode_from_env
                                ? textForLang(
                                    lang,
                                    `${profileModeHint(lang, mode)} (Locked by MACLAW_PROFILE environment variable.)`,
                                    `${profileModeHint(lang, mode)}\uff08\u5f53\u524d\u7531\u73af\u5883\u53d8\u91cf MACLAW_PROFILE \u5f3a\u5236\u6307\u5b9a\uff09`,
                                    `${profileModeHint(lang, mode)}\uff08\u76ee\u524d\u7531\u74b0\u5883\u8b8a\u6578 MACLAW_PROFILE \u5f37\u5236\u6307\u5b9a\uff09`,
                                )
                                : profileModeHint(lang, mode)}
                        </span>
                    </div>

                    <dl className="user-data-profile-section__stats">
                        <div>
                            <dt>{textForLang(lang, 'Dimensions learned', '\u5df2\u91c7\u96c6\u7ef4\u5ea6', '\u5df2\u91c7\u96c6\u7dad\u5ea6')}</dt>
                            <dd>{filled}</dd>
                        </div>
                        <div>
                            <dt>{textForLang(lang, 'Outdated', '\u5df2\u8fc7\u671f', '\u5df2\u904e\u671f')}</dt>
                            <dd>{expired}</dd>
                        </div>
                        <div>
                            <dt>{textForLang(lang, 'Stored locally', '\u672c\u673a\u5b58\u50a8', '\u672c\u6a5f\u5b58\u5132')}</dt>
                            <dd>{snapshot?.exists ? '\u2713' : '\u2014'}</dd>
                        </div>
                        <div>
                            <dt>{textForLang(lang, 'Cloud sync', '\u4e91\u7aef\u540c\u6b65', '\u96f2\u7aef\u540c\u6b65')}</dt>
                            <dd data-sync={snapshot?.hub_status === 'error' ? 'error' : undefined}>
                                {cloudSyncCellLabel(lang, snapshot?.hub_status)}
                            </dd>
                        </div>
                    </dl>

                    {snapshot?.store_path ? (
                        <div className="user-data-profile-section__path">
                            <span className="user-data-profile-section__path-label">
                                {textForLang(lang, 'Storage location', '\u5b58\u50a8\u4f4d\u7f6e', '\u5132\u5b58\u4f4d\u7f6e')}
                            </span>
                            <code>{snapshot.store_path}</code>
                        </div>
                    ) : null}
                </div>

                {snapshot?.read_error ? (
                    // div 而不是 p：设置页有一层 `.settings-panel p` 的次要色强制
                    // （!important），p 会把危险色的正文洗成灰色。
                    <div className="user-data-profile-section__error">
                        {textForLang(
                            lang,
                            `The profile store could not be read: ${snapshot.read_error}`,
                            `\u753b\u50cf\u5b58\u50a8\u8bfb\u4e0d\u52a8\uff1a${snapshot.read_error}`,
                            `\u756b\u50cf\u5b58\u50a8\u8b80\u4e0d\u52d5\uff1a${snapshot.read_error}`,
                        )}
                    </div>
                ) : null}

                {dimensions.length > 0 ? (
                    <ul className="user-data-profile-section__list">
                        {dimensions.map((dim) => (
                            <li key={dim.name} className={`user-data-profile-section__item${dim.has_value ? '' : ' user-data-profile-section__item--empty'}`}>
                                <div className="user-data-profile-section__item-head">
                                    <span className="user-data-profile-section__label">{dimensionDisplayLabel(lang, dim)}</span>
                                    {dim.user_confirmed ? (
                                        <span className="user-data-profile-section__tag user-data-profile-section__tag--confirmed">
                                            {textForLang(lang, 'Confirmed by you', '\u4f60\u786e\u8ba4\u8fc7', '\u4f60\u78ba\u8a8d\u904e')}
                                        </span>
                                    ) : null}
                                    {dim.expired ? (
                                        <span className="user-data-profile-section__tag user-data-profile-section__tag--expired">
                                            {textForLang(lang, 'Outdated', '\u5df2\u8fc7\u671f', '\u5df2\u904e\u671f')}
                                        </span>
                                    ) : null}
                                    {dim.cleared && !dim.has_value ? (
                                        <span className="user-data-profile-section__tag">
                                            {textForLang(lang, 'Cleared', '\u5df2\u5220\u9664', '\u5df2\u522a\u9664')}
                                        </span>
                                    ) : null}
                                    {dim.has_value && dim.name ? (
                                        <button
                                            type="button"
                                            className="user-data-profile-section__dim-clear"
                                            data-testid={`user-profile-reset-${dim.name}`}
                                            disabled={clearing || loading || mutatingKey !== null}
                                            onClick={() => void resetDimension(dim)}
                                        >
                                            {textForLang(lang, 'Delete', '\u5220\u9664', '\u522a\u9664')}
                                        </button>
                                    ) : null}
                                </div>
                                <div className="user-data-profile-section__value">
                                    {dim.has_value ? (
                                        (dim.multi_value || dim.name === 'taboos' || (dim.values && dim.values.length > 1)) && dim.values && dim.values.length > 0 ? (
                                            <div className="user-data-profile-section__chips">
                                                {dim.values.map((val, idx) => (
                                                    <span key={`${dim.name}-${val}-${idx}`} className="user-data-profile-section__chip">
                                                        <span>{val}</span>
                                                        <button
                                                            type="button"
                                                            className="user-data-profile-section__chip-remove"
                                                            data-testid={`user-profile-remove-${dim.name}-${idx}`}
                                                            aria-label={textForLang(
                                                                lang,
                                                                `Remove ${val}`,
                                                                `\u5220\u9664 ${val}`,
                                                                `\u522a\u9664 ${val}`,
                                                            )}
                                                            disabled={clearing || loading || mutatingKey !== null}
                                                            onClick={() => void removeDimensionValue(dim, val)}
                                                        >
                                                            {'\u00d7'}
                                                        </button>
                                                    </span>
                                                ))}
                                            </div>
                                        ) : (
                                            dim.values && dim.values.length > 0 ? dim.values.join('\u3001') : dim.value
                                        )
                                    ) : (
                                        textForLang(lang, 'Not learned yet', '\u8fd8\u6ca1\u5b66\u5230', '\u9084\u6c92\u5b78\u5230')
                                    )}
                                </div>
                                {dim.has_value ? (
                                    <div className="user-data-profile-section__meta">
                                        <span className="user-data-profile-section__confidence">
                                            <i style={{ width: `${Math.round(Math.max(0, Math.min(1, dim.confidence || 0)) * 100)}%` }} />
                                        </span>
                                        <span>
                                            {textForLang(
                                                lang,
                                                `Confidence ${Math.round(Math.max(0, Math.min(1, dim.confidence || 0)) * 100)}%`,
                                                `\u7f6e\u4fe1\u5ea6 ${Math.round(Math.max(0, Math.min(1, dim.confidence || 0)) * 100)}%`,
                                                `\u4fe1\u4efd\u5ea6 ${Math.round(Math.max(0, Math.min(1, dim.confidence || 0)) * 100)}%`,
                                            )}
                                        </span>
                                        {dim.updated_at ? <span>{formatStamp(dim.updated_at)}</span> : null}
                                    </div>
                                ) : null}
                            </li>
                        ))}
                    </ul>
                ) : (
                    <p className="user-data-profile-section__empty">
                        {textForLang(
                            lang,
                            'No profile has been collected on this machine yet.',
                            '\u672c\u673a\u8fd8\u6ca1\u6709\u91c7\u96c6\u5230\u4efb\u4f55\u753b\u50cf\u3002',
                            '\u672c\u6a5f\u9084\u6c92\u6709\u91c7\u96c6\u5230\u4efb\u4f55\u756b\u50cf\u3002',
                        )}
                    </p>
                )}

                {hubErrorNote ? (
                    <p className="user-data-profile-section__note">{hubErrorNote}</p>
                ) : null}

                <div className="user-data-profile-section__actions">
                    <button
                        type="button"
                        className="user-data-profile-section__clear"
                        disabled={clearing || loading || (snapshot !== null && snapshot.exists === false && !snapshot.read_error)}
                        onClick={() => void clearProfile()}
                    >
                        {clearing
                            ? textForLang(lang, 'Clearing…', '\u6e05\u9664\u4e2d\u2026', '\u6e05\u9664\u4e2d\u2026')
                            : textForLang(lang, 'Clear Profile', '\u6e05\u9664\u753b\u50cf', '\u6e05\u9664\u756b\u50cf')}
                    </button>
                    <span>
                        {textForLang(
                            lang,
                            'Clearing removes the profile from this machine and from your synced cloud profile.',
                            '\u6e05\u9664\u4f1a\u540c\u65f6\u5220\u6389\u672c\u673a\u4e0e\u5df2\u540c\u6b65\u7684\u4e91\u7aef\u753b\u50cf\u3002',
                            '\u6e05\u9664\u6703\u540c\u6642\u522a\u6389\u672c\u6a5f\u8207\u5df2\u540c\u6b65\u7684\u96f2\u7aef\u756b\u50cf\u3002',
                        )}
                    </span>
                </div>
            </section>

            <DataDirectorySection config={config} setConfig={setConfig} lang={lang} showToastMessage={showToastMessage} />

            <section className="system-settings-card user-data-related-section">
                <header className="user-data-card-head">
                    <div className="user-data-card-head__copy">
                        <h4>{textForLang(lang, 'Related Data', '\u76f8\u5173\u6570\u636e', '\u76f8\u95dc\u8cc7\u6599')}</h4>
                        <p>
                            {textForLang(
                                lang,
                                'Other stores that hold data about you.',
                                '\u5176\u4ed6\u5b58\u7740\u5173\u4e8e\u4f60\u7684\u6570\u636e\u7684\u5b58\u50a8\u3002',
                                '\u5176\u4ed6\u5b58\u8457\u95dc\u65bc\u4f60\u7684\u8cc7\u6599\u7684\u5b58\u50a8\u3002',
                            )}
                        </p>
                    </div>
                </header>
                <div className="user-data-related-section__links">
                    <button type="button" className="user-data-related-section__link" onClick={() => openSettingsTab('memory')}>
                        <span className="user-data-related-section__link-copy">
                            <strong>{textForLang(lang, 'Memory', '\u8bb0\u5fc6\u7ba1\u7406', '\u8a18\u61b6\u7ba1\u7406')}</strong>
                            <small>
                                {textForLang(
                                    lang,
                                    'Facts, preferences and agreements MaClaw remembers — view and edit them.',
                                    'MaClaw \u8bb0\u4f4f\u7684\u4e8b\u5b9e\u3001\u504f\u597d\u4e0e\u7ea6\u5b9a\uff0c\u53ef\u67e5\u770b\u4e0e\u7f16\u8f91\u3002',
                                    'MaClaw \u8a18\u4f4f\u7684\u4e8b\u5be6\u3001\u504f\u597d\u8207\u7d04\u5b9a\uff0c\u53ef\u67e5\u770b\u8207\u7de8\u8f2f\u3002',
                                )}
                            </small>
                        </span>
                        <span className="user-data-related-section__link-arrow" aria-hidden="true">{'\u203a'}</span>
                    </button>
                    <button type="button" className="user-data-related-section__link" onClick={() => openSettingsTab('knowledge')}>
                        <span className="user-data-related-section__link-copy">
                            <strong>{textForLang(lang, 'Knowledge', '\u77e5\u8bc6\u5e93', '\u77e5\u8b58\u5eab')}</strong>
                            <small>
                                {textForLang(
                                    lang,
                                    'Imported knowledge documents and the retrieval store.',
                                    '\u5bfc\u5165\u7684\u77e5\u8bc6\u6587\u6863\u4e0e\u68c0\u7d22\u5e93\u3002',
                                    '\u532f\u5165\u7684\u77e5\u8b58\u6587\u4ef6\u8207\u6aa2\u7d22\u5eab\u3002',
                                )}
                            </small>
                        </span>
                        <span className="user-data-related-section__link-arrow" aria-hidden="true">{'\u203a'}</span>
                    </button>
                </div>
            </section>
        </div>
    );
};
