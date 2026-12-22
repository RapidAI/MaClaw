import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyEvent } from 'react';
import {
    GetPetStoreAccount,
    GetPetStoreCreatorReport,
    GetPetStoreInstalledPackDetails,
    GetPetStoreRankings,
    InstallPetStorePack,
    ListPetStorePacks,
    PurchasePetStorePack,
    WithdrawPetStorePack,
} from '../../wailsjs/go/main/App';
import { useDialog } from './CustomDialog';
import { openSettingsTab } from '../utils/settingsNavigation';
import { intlLocale } from '../i18n';
import { chromeText } from '../i18n/chromeText';

type Lang = 'en' | 'zh-Hans' | 'zh-Hant' | string;
type StorePack = Record<string, any>;

const ACCOUNT_TABS = ['uploads', 'purchases'] as const;
type AccountTab = (typeof ACCOUNT_TABS)[number];
const REPORT_PERIODS = ['day', 'month', 'year'] as const;
type ReportPeriod = (typeof REPORT_PERIODS)[number];

const t = (lang: Lang, zh: string, en: string) => chromeText(lang, en, zh);
const localeFor = (lang: Lang) => intlLocale(lang);
const errText = (err: unknown) => err instanceof Error ? err.message : String(err || 'Unknown error');
// A purchase that HubCenter reports as already owned is still an ownership
// confirmation: the caller should flip the card to Install instead of leaving
// it on Get for another failing round-trip.
const isAlreadyOwnedError = (err: unknown) => errText(err).toLowerCase().includes('already own this pet pack');
const petStoreErrorText = (lang: Lang, err: unknown) => {
    const message = errText(err);
    const normalized = message.toLowerCase();
    if (normalized.includes('already own this pet pack')) {
        return t(lang, '您已拥有此宠物包，无需重复获取。', 'You already own this pet pack.');
    }
    if (normalized.includes('local pet pack') && normalized.includes('already exists')) {
        return t(lang, '本地已存在相同 ID 的宠物包。请先卸载或重命名本地宠物包，再从市场安装。', 'A local pet pack with the same ID is already installed. Uninstall or rename it before installing the market pack.');
    }
    if (normalized.includes('pet pack has been removed')) {
        return t(lang, '该宠物包已被作者移除，无法安装。', 'This pet pack has been removed by its creator and cannot be installed.');
    }
    if (normalized.includes('already bound to another user')) {
        return t(lang, '该邮箱已绑定其他市场账号。请用原 HubCenter 账号登录，或联系管理员合并账号。', 'This email is already bound to another market account. Sign in with the original HubCenter account, or ask an administrator to merge them.');
    }
    if (normalized.includes('session refresh failed') || normalized.includes('session expired or invalid')) {
        return t(lang, '登录已过期或 HubCenter 会话刷新失败，请重新连接 HubCenter 后重试。', 'The HubCenter session expired or could not be refreshed. Reconnect this device and try again.');
    }
    return message;
};
// Every Pet Store binding returns this message when no HubCenter is configured
// (see errPetStoreHubCenterMissing in pet_bridge.go). Surface it as a clear
// empty-state explanation instead of a raw request error.
const isHubCenterMissingError = (err: unknown) => errText(err).toLowerCase().includes('未配置 hubcenter');
// The creator report additionally requires a signed-in HubCenter session; Go
// returns this message otherwise. Render a sign-in empty state, not an error.
const isPetStoreSignInError = (err: unknown) => errText(err).toLowerCase().includes('please sign in to hubcenter');
const storeLoadErrorText = (lang: Lang, err: unknown) => isHubCenterMissingError(err)
    ? t(lang, '未配置 HubCenter，宠物市场不可用。请先在设置中连接 HubCenter，然后重试。', 'HubCenter is not configured, so the Pet Store is unavailable. Connect to HubCenter in Settings, then retry.')
    : petStoreErrorText(lang, err);
const PET_NUMBER_FORMATTER = new Intl.NumberFormat();
const PET_DATE_FORMATTERS = new Map<string, Intl.DateTimeFormat>();
const number = (value: unknown) => {
    const numericValue = Number(value);
    return Number.isFinite(numericValue) ? PET_NUMBER_FORMATTER.format(numericValue) : '—';
};
const date = (value: unknown, lang: Lang) => {
    if (!value) return '—';
    const parsed = new Date(String(value));
    if (Number.isNaN(parsed.getTime())) return '—';
    const locale = localeFor(lang);
    let formatter = PET_DATE_FORMATTERS.get(locale);
    if (!formatter) {
        formatter = new Intl.DateTimeFormat(locale, {
            year: 'numeric',
            month: 'numeric',
            day: 'numeric',
        });
        PET_DATE_FORMATTERS.set(locale, formatter);
    }
    return formatter.format(parsed);
};
const isoDate = (value: Date) => value.toISOString().slice(0, 10);
const todayISO = () => isoDate(new Date());
const PET_REPORT_DATE_FORMATTERS = new Map<string, Intl.DateTimeFormat>();

const reportDateLabel = (value: unknown, period: ReportPeriod, lang: Lang) => {
    const fallback = typeof value === 'string' ? value : '—';
    const parsed = new Date(`${fallback.slice(0, 10)}T00:00:00Z`);
    if (Number.isNaN(parsed.getTime())) return fallback;
    if (period === 'year') return String(parsed.getUTCFullYear());
    const locale = localeFor(lang);
    const kind = period === 'month' ? 'month' : 'day';
    const key = `${locale}:${kind}`;
    let formatter = PET_REPORT_DATE_FORMATTERS.get(key);
    if (!formatter) {
        formatter = new Intl.DateTimeFormat(
            locale,
            kind === 'month'
                ? { year: 'numeric', month: 'long', timeZone: 'UTC' }
                : { year: 'numeric', month: 'short', day: 'numeric', timeZone: 'UTC' },
        );
        PET_REPORT_DATE_FORMATTERS.set(key, formatter);
    }
    return formatter.format(parsed);
};
// Loose semver compare for manifest versions ("1.2.3"): positive when the
// first argument is newer. Non-numeric versions fall back to inequality so a
// changed string still offers the update path.
const normalizePackVersion = (value: unknown) => String(value || '').trim().replace(/^v/i, '');
const comparePackVersions = (a: string, b: string) => {
    const pa = a.split('.').map(Number);
    const pb = b.split('.').map(Number);
    if (pa.some((n) => !Number.isFinite(n)) || pb.some((n) => !Number.isFinite(n))) {
        return a === b ? 0 : 1;
    }
    const len = Math.max(pa.length, pb.length);
    for (let i = 0; i < len; i++) {
        const diff = (pa[i] || 0) - (pb[i] || 0);
        if (diff !== 0) return diff;
    }
    return 0;
};
const probeText = (detail: StorePack, ...keys: string[]) => {
    for (const key of keys) {
        const value = detail?.[key];
        if (value != null && String(value).trim() !== '') return String(value).trim();
    }
    return '';
};
// The installed copy is identified by source pack id. Only its version is
// needed to decide 更新 vs 已安装.
const installedDetailFromProbe = (raw: unknown): { version: string } => {
    const detail = (raw && typeof raw === 'object') ? raw as StorePack : {};
    return { version: normalizePackVersion(probeText(detail, 'version', 'Version')) };
};
const isActiveAccountPack = (entry: StorePack) => String(entry.status || 'active').toLowerCase() === 'active';
// Buyers and the author can always download active/withdrawn/paused packs;
// only deleted/purged listings return 410 (HubCenter download semantics).
const isAccountPackInstallable = (entry: StorePack) => {
    const status = String(entry.status || 'active').toLowerCase();
    return status !== 'deleted' && status !== 'purged';
};
// Account IDs are implementation details and must never become a customer-facing
// identity. Accept only a real email address or phone-like value returned by
// HubCenter, with email taking precedence when both are present.
const accountContact = (user: StorePack) => {
    const email = String(user.email || '').trim();
    if (/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) return email;
    const phone = String(user.phone_number || user.phone || user.mobile || '').trim();
    return /^[+()\d][\d\s()\-]{6,}$/.test(phone) ? phone : '';
};
const shiftReportDateValue = (dateValue: string, period: ReportPeriod, offset: number) => {
    const parsed = new Date(`${dateValue}T00:00:00Z`);
    if (Number.isNaN(parsed.getTime())) return dateValue;
    if (period === 'day') parsed.setUTCDate(parsed.getUTCDate() + offset);
    else if (period === 'month') parsed.setUTCMonth(parsed.getUTCMonth() + offset);
    else parsed.setUTCFullYear(parsed.getUTCFullYear() + offset);
    return isoDate(parsed);
};

export function PetStoreDialog({ lang, onClose }: { lang: Lang; onClose: () => void }) {
    const { showAlert, showConfirm } = useDialog();
    const [query, setQuery] = useState('');
    const restoreFocusOnCloseRef = useRef(true);

    const openAssetManagement = () => {
        // The destination settings tab owns focus after navigation.
        restoreFocusOnCloseRef.current = false;
        openSettingsTab('assetManagement');
        onClose();
    };
    const [submittedQuery, setSubmittedQuery] = useState('');
    const [sort, setSort] = useState('published');
    const [order, setOrder] = useState<'asc' | 'desc'>('desc');
    const [page, setPage] = useState(1);
    const [packs, setPacks] = useState<StorePack[]>([]);
    const [totalPages, setTotalPages] = useState(1);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [packsSignInRequired, setPacksSignInRequired] = useState(false);
    const [accountOpen, setAccountOpen] = useState(false);
    const [accountTab, setAccountTab] = useState<AccountTab>('uploads');
    const [account, setAccount] = useState<Record<string, any> | null>(null);
    const [accountLoading, setAccountLoading] = useState(false);
    const [report, setReport] = useState<Record<string, any> | null>(null);
    const [reportPeriod, setReportPeriod] = useState<ReportPeriod>('month');
    const [reportDate, setReportDate] = useState(() => new Date().toISOString().slice(0, 10));
    const [reportLoading, setReportLoading] = useState(true);
    const [reportError, setReportError] = useState('');
    const [reportSignInRequired, setReportSignInRequired] = useState(false);
    const [rankings, setRankings] = useState<Record<string, any> | null>(null);
    const [accountError, setAccountError] = useState('');
    const [accountSignInRequired, setAccountSignInRequired] = useState(false);
    const [busyID, setBusyID] = useState('');
    // Marketplace listings can be withdrawn and later re-issued. Ownership is
    // therefore keyed by the immutable manifest/source ID, not a listing ID.
    const [ownedSourcePackIDs, setOwnedSourcePackIDs] = useState<Set<string>>(() => new Set());
    // Ownership is also tracked by listing ID: purchase records join on the
    // listing, which still identifies an entitlement when a legacy listing
    // carries an empty source_pack_id.
    const [ownedListingIDs, setOwnedListingIDs] = useState<Set<string>>(() => new Set());
    const [installedPackIDs, setInstalledPackIDs] = useState<Set<string>>(() => new Set());
    // Listing IDs installed in this dialog session, keyed by the immutable
    // listing ID. Legacy listings can carry an empty source_pack_id, so the
    // source-ID probe alone can never mark them installed; the listing alias
    // keeps a just-completed install on 已安装 instead of inviting another
    // redundant download.
    const [installedListingIDs, setInstalledListingIDs] = useState<Set<string>>(() => new Set());
    // Installed versions keyed by source pack ID. The same id with a higher
    // listing version is an update; the same version stays 已安装.
    const [installedDetails, setInstalledDetails] = useState<Map<string, { version: string }>>(() => new Map());
    const searchRef = useRef<HTMLInputElement>(null);
    const shellRef = useRef<HTMLElement>(null);
    const tablistRef = useRef<HTMLDivElement>(null);
    const accountOpenRef = useRef(false);
    const packsRequestRef = useRef(0);
    const accountRequestRef = useRef(0);
    const rankingsRequestRef = useRef(0);
    const reportRequestRef = useRef(0);
    const installedRequestRef = useRef(0);
    const installedProbeCacheRef = useRef<Map<string, boolean>>(new Map());
    // Same caching rule as installedProbeCacheRef: account refreshes and
    // paging must not repeat bridge calls for a pack whose installed version
    // was already read this session.
    const installedDetailCacheRef = useRef<Map<string, { version: string }>>(new Map());
    // Source and listing IDs the server confirmed as owned during this dialog
    // session — either by a successful purchase or by an "already own"
    // response. Merged into every account refresh so a lagging read cannot
    // revert a card to Get after the entitlement was granted.
    const sessionOwnedRef = useRef<{ sourcePackIDs: Set<string>; listingIDs: Set<string> }>({ sourcePackIDs: new Set(), listingIDs: new Set() });
    const accountLoadedOnceRef = useRef(false);
    const packBusyKey = (pack: StorePack) => `pack:${String(pack.id)}`;
    const isPackBusy = (pack: StorePack) => busyID === packBusyKey(pack);
    const isPackInstalled = (pack: StorePack) => {
        const sourcePackID = String(pack.source_pack_id || '');
        return (!!sourcePackID && installedPackIDs.has(sourcePackID)) || installedListingIDs.has(String(pack.id || ''));
    };
    // New vs old is the source pack id plus version. A higher listing version
    // for that id enables 更新. The same version, a missing version, or a
    // missing probe stays on disabled 已安装. updated_at is not a version.
    const packHasUpdate = (pack: StorePack) => {
        const sourcePackID = String(pack.source_pack_id || '').trim();
        if (!sourcePackID) return false;
        const installedVersion = normalizePackVersion(installedDetails.get(sourcePackID)?.version);
        const serverVersion = normalizePackVersion(pack.version);
        if (!serverVersion || !installedVersion) return false;
        return comparePackVersions(serverVersion, installedVersion) > 0;
    };
    const packUpdateTitle = (pack: StorePack) => {
        if (!packHasUpdate(pack)) return undefined;
        const serverVersion = normalizePackVersion(pack.version);
        const installedVersion = normalizePackVersion(installedDetails.get(String(pack.source_pack_id || '').trim())?.version);
        return t(lang, '有新版本 v{server}（当前 v{installed}），点击更新。', 'Update to v{server} (installed v{installed}).').replace('{server}', serverVersion).replace('{installed}', installedVersion);
    };
    // Probe native installation state only when the set of source pack IDs
    // changes. Account refreshes otherwise recreate the same data and used to
    // repeat one bridge call per visible pack.
    const sourcePackIDsKey = useMemo(() => Array.from(new Set([
        ...packs,
        ...(Array.isArray(account?.uploads) ? account.uploads.filter(isAccountPackInstallable) : []),
        ...(Array.isArray(account?.purchases) ? account.purchases.map((entry: StorePack) => entry.pack || entry).filter(isAccountPackInstallable) : []),
    ].map((entry) => String((entry.pack || entry).source_pack_id || '')).filter(Boolean))).sort().join('\u0000'), [account, packs]);

    useEffect(() => {
        if (page > totalPages) setPage(totalPages);
    }, [page, totalPages]);

    const loadPacks = useCallback(async () => {
        const requestID = ++packsRequestRef.current;
        setLoading(true); setError(''); setPacksSignInRequired(false);
        try {
            const result = await ListPetStorePacks(submittedQuery, sort, order, page, 20);
            if (requestID !== packsRequestRef.current) return;
            setPacks(Array.isArray(result?.packs) ? result.packs : []);
            const reportedPages = Math.floor(Number(result?.total_pages));
            setTotalPages(Number.isFinite(reportedPages) ? Math.max(1, reportedPages) : 1);
        } catch (err) {
            if (requestID !== packsRequestRef.current) return;
            if (isPetStoreSignInError(err)) setPacksSignInRequired(true);
            else setError(storeLoadErrorText(lang, err));
        } finally {
            if (requestID === packsRequestRef.current) setLoading(false);
        }
    }, [lang, order, page, sort, submittedQuery]);

    const loadAccount = useCallback(async () => {
        const requestID = ++accountRequestRef.current;
        setAccountError('');
        setAccountSignInRequired(false);
        setAccountLoading(true);
        try {
            const nextAccount = await GetPetStoreAccount();
            if (requestID !== accountRequestRef.current) return;
            setAccount(nextAccount);
            const purchases = Array.isArray(nextAccount?.purchases) ? nextAccount.purchases : [];
            // Union with session-confirmed ownership so a stale read cannot
            // flip a just-purchased (or already-owned) card back to Get.
            setOwnedSourcePackIDs(new Set([
                ...purchases.map((entry: StorePack) => String((entry.pack || entry).source_pack_id || '')).filter(Boolean),
                ...sessionOwnedRef.current.sourcePackIDs,
            ]));
            setOwnedListingIDs(new Set([
                ...purchases.map((entry: StorePack) => String((entry.pack || entry).id || '')).filter(Boolean),
                ...sessionOwnedRef.current.listingIDs,
            ]));

        }
        catch (err) {
            if (requestID !== accountRequestRef.current) return;
            if (isPetStoreSignInError(err)) setAccountSignInRequired(true);
            else setAccountError(storeLoadErrorText(lang, err));
        } finally {
            if (requestID === accountRequestRef.current) setAccountLoading(false);
        }
    }, [lang]);
    const loadRankings = useCallback(async () => {
        const requestID = ++rankingsRequestRef.current;
        try {
            const nextRankings = await GetPetStoreRankings();
            if (requestID === rankingsRequestRef.current) setRankings(nextRankings);
        } catch {
            // Rankings are supplementary; browsing stays available.
        }
    }, []);
    const loadReport = useCallback(async () => {
        const requestID = ++reportRequestRef.current;
        setReportLoading(true); setReportError(''); setReportSignInRequired(false);
        try {
            const nextReport = await GetPetStoreCreatorReport(reportPeriod, reportDate);
            if (requestID === reportRequestRef.current) setReport(nextReport);
        }
        catch (err) {
            if (requestID !== reportRequestRef.current) return;
            if (isPetStoreSignInError(err)) setReportSignInRequired(true);
            else setReportError(storeLoadErrorText(lang, err));
        }
        finally {
            if (requestID === reportRequestRef.current) setReportLoading(false);
        }
    }, [lang, reportDate, reportPeriod]);

    useEffect(() => { void loadPacks(); }, [loadPacks]);
    useEffect(() => { void loadRankings(); }, [loadRankings]);
    useEffect(() => { void loadReport(); }, [loadReport]);
    // Browse actions depend on permanent purchase ownership, not just the
    // visible account drawer. Load it on entry so owned packs immediately
    // offer Install instead of a misleading Get action. Reopening the drawer
    // still refreshes balance and listing state after the first load.
    useEffect(() => {
        if (!accountLoadedOnceRef.current) {
            accountLoadedOnceRef.current = true;
            void loadAccount();
            return;
        }
        if (accountOpen) void loadAccount();
    }, [accountOpen, loadAccount]);
    useEffect(() => {
        accountOpenRef.current = accountOpen;
    }, [accountOpen]);
    // The same market pack can appear in browse results, uploads, purchases,
    // and later pages. Cache each native registry result for this dialog so
    // paging does not repeat bridge calls for an already-checked pack. One
    // batch call returns both facts at once: a key's presence means the pack
    // is market-installed, its value is the on-disk manifest version.
    useEffect(() => {
        const requestID = ++installedRequestRef.current;
        const sourcePackIDs = sourcePackIDsKey ? sourcePackIDsKey.split('\u0000') : [];
        if (sourcePackIDs.length === 0) {
            setInstalledPackIDs(new Set());
            return;
        }
        const missingSourcePackIDs = sourcePackIDs.filter((sourcePackID) => !installedProbeCacheRef.current.has(sourcePackID));
        const applyInstalledState = () => setInstalledPackIDs(new Set(
            sourcePackIDs.filter((sourcePackID) => installedProbeCacheRef.current.get(sourcePackID)),
        ));
        const applyInstalledVersions = () => setInstalledDetails((current) => {
            const next = new Map(current);
            for (const [id, detail] of installedDetailCacheRef.current) next.set(id, detail);
            return next;
        });
        if (missingSourcePackIDs.length === 0) {
            applyInstalledState();
            applyInstalledVersions();
            return;
        }
        void GetPetStoreInstalledPackDetails(missingSourcePackIDs).then((result) => {
            const details = (result && typeof result === 'object') ? result : {};
            // Cache every per-id result even when this run was superseded —
            // discarding the whole batch would leave those packs unprobed
            // until the key set changes again. A confirmed install/probe true
            // must not be overwritten by an older in-flight false.
            missingSourcePackIDs.forEach((sourcePackID) => {
                const installed = Object.prototype.hasOwnProperty.call(details, sourcePackID);
                if (installedProbeCacheRef.current.get(sourcePackID) !== true) {
                    installedProbeCacheRef.current.set(sourcePackID, installed);
                }
                // First writer wins for the detail too: a batch that started
                // before a just-finished install must not clobber the newer
                // version recordPackInstalled recorded.
                if (installed && !installedDetailCacheRef.current.has(sourcePackID)) {
                    installedDetailCacheRef.current.set(sourcePackID, installedDetailFromProbe(details[sourcePackID]));
                }
            });
            if (requestID === installedRequestRef.current) {
                applyInstalledState();
                applyInstalledVersions();
                return;
            }
            // Stale run: the list rebuild belongs to a newer effect, but the
            // freshly probed installs still count — merge them additively
            // instead of waiting for the next key change.
            setInstalledPackIDs((current) => {
                const next = new Set(current);
                for (const sourcePackID of sourcePackIDs) {
                    if (installedProbeCacheRef.current.get(sourcePackID)) next.add(sourcePackID);
                }
                return next;
            });
            applyInstalledVersions();
        }).catch(() => {
            // Bridge failure leaves the IDs uncached so a later key change
            // retries; cards stay on Get/Install rather than a wrong 已安装.
        });
    }, [sourcePackIDsKey]);
    // Focus management mirrors CustomDialog: move focus into the dialog on
    // open, cycle Tab inside the shell, restore focus to the invoker on close.
    // This handoff effect is mount-only and separate from the keydown binding:
    // the parent passes an inline onClose, so re-running on identity changes
    // would restore focus to the invoker while the dialog is still open.
    useEffect(() => {
        const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        const focusFrame = window.requestAnimationFrame(() => {
            if (!accountOpenRef.current) searchRef.current?.focus();
        });
        return () => {
            window.cancelAnimationFrame(focusFrame);
            if (restoreFocusOnCloseRef.current && previousFocus?.isConnected) previousFocus.focus();
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);
    // CustomDialog listens in capture phase and consumes Escape while a
    // confirmation is open. This bubble-phase listener therefore only closes
    // the store when it owns the active interaction.
    useEffect(() => {
        const keydown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                if (event.defaultPrevented) return;
                event.preventDefault();
                event.stopPropagation();
                onClose();
                return;
            }
            if (event.key !== 'Tab') return;
            const focusable = shellRef.current?.querySelectorAll<HTMLElement>(
                'button:not([disabled]):not([tabindex="-1"]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [href]',
            );
            if (!focusable?.length) return;
            const items = Array.from(focusable);
            const currentIndex = items.indexOf(document.activeElement as HTMLElement);
            const nextIndex = event.shiftKey
                ? (currentIndex <= 0 ? items.length - 1 : currentIndex - 1)
                : (currentIndex === items.length - 1 ? 0 : currentIndex + 1);
            event.preventDefault();
            items[nextIndex].focus();
        };
        window.addEventListener('keydown', keydown);
        return () => window.removeEventListener('keydown', keydown);
    }, [onClose]);

    const onTabListKeyDown = (event: ReactKeyEvent<HTMLDivElement>) => {
        const { key } = event;
        if (key !== 'ArrowLeft' && key !== 'ArrowRight' && key !== 'Home' && key !== 'End') return;
        event.preventDefault();
        const current = ACCOUNT_TABS.indexOf(accountTab);
        const next = key === 'Home' ? 0
            : key === 'End' ? ACCOUNT_TABS.length - 1
            : (current + (key === 'ArrowRight' ? 1 : ACCOUNT_TABS.length - 1)) % ACCOUNT_TABS.length;
        setAccountTab(ACCOUNT_TABS[next]);
        tablistRef.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus();
    };


    // Record confirmed ownership under every alias the card can carry so a
    // later account read cannot flip it back to Get.
    const recordPackOwned = (pack: StorePack) => {
        const sourcePackID = String(pack.source_pack_id || '').trim();
        const listingID = String(pack.id || '');
        if (sourcePackID) {
            sessionOwnedRef.current.sourcePackIDs.add(sourcePackID);
            setOwnedSourcePackIDs((current) => new Set(current).add(sourcePackID));
        }
        if (listingID) {
            sessionOwnedRef.current.listingIDs.add(listingID);
            setOwnedListingIDs((current) => new Set(current).add(listingID));
        }
    };
    // Record a confirmed install under every alias the card can carry: the
    // listing's source ID, the manifest ID the bridge actually installed, and
    // the listing ID itself. Legacy listings can ship an empty source_pack_id;
    // the listing-ID fallback keeps those cards on 已安装 as well.
    const recordPackInstalled = (pack: StorePack, manifestID: string) => {
        const sourcePackID = String(pack.source_pack_id || '').trim();
        const installedID = String(manifestID || '').trim();
        // Route any in-flight probe batch to its additive merge: an older run
        // must not wholesale-rebuild the set from its stale source list and
        // drop this just-installed alias.
        installedRequestRef.current++;
        for (const key of [sourcePackID, installedID]) {
            if (key) installedProbeCacheRef.current.set(key, true);
        }
        setInstalledPackIDs((current) => {
            const next = new Set(current);
            for (const key of [sourcePackID, installedID]) {
                if (key) next.add(key);
            }
            return next;
        });
        const listingID = String(pack.id || '');
        if (listingID) setInstalledListingIDs((current) => new Set(current).add(listingID));
        // A completed install carries the listing's declared version and the
        // install just happened, so the card drops straight back to 已安装
        // instead of offering an update to the version that was just
        // downloaded.
        const detail = { version: normalizePackVersion(pack.version) };
        for (const key of [sourcePackID, installedID]) {
            if (key) installedDetailCacheRef.current.set(key, detail);
        }
        setInstalledDetails((current) => {
            const next = new Map(current);
            for (const key of [sourcePackID, installedID]) {
                if (key) next.set(key, detail);
            }
            return next;
        });
        // A market install implies the entitlement; record it so an account
        // refresh cannot flip the card back to Get.
        recordPackOwned(pack);
    };
    // Re-probe one pack's native install state so a card whose local copy is
    // already on disk (installed before this dialog opened, or on another tab)
    // can jump straight to 已安装 without a redundant download. The version
    // probe returns both facts at once; an on-disk copy at an older version
    // lands on 更新 instead.
    const refreshPackInstalled = async (pack: StorePack) => {
        const sourcePackID = String(pack.source_pack_id || '').trim();
        if (!sourcePackID) return;
        try {
            const details = await GetPetStoreInstalledPackDetails([sourcePackID]);
            if (details && Object.prototype.hasOwnProperty.call(details, sourcePackID)) {
                recordPackInstalled(pack, sourcePackID);
                // recordPackInstalled seeds the listing version. Replace it
                // with the on-disk version so an older local copy still
                // compares as older than the listing.
                const detail = installedDetailFromProbe(details[sourcePackID]);
                installedDetailCacheRef.current.set(sourcePackID, detail);
                setInstalledDetails((current) => new Map(current).set(sourcePackID, detail));
            }
        } catch {
            // Presentation state only; the Install action stays authoritative.
        }
    };
    // One-step flow: Get purchases the entitlement and installs the pack in
    // the same click, so the user never has to press a second button.
    const purchase = async (pack: StorePack) => {
        const price = Number(pack.price || 0);
        const ok = await showConfirm(
            price > 0
                ? t(lang, '确认使用 {price} Credits 买断并安装「{name}」？购买后永久可下载。', 'Buy and install “{name}” permanently for {price} Credits?').replace('{price}', String(price)).replace('{name}', String(pack.name))
                : t(lang, '确认免费获取并安装「{name}」？', 'Get and install “{name}” for free?').replace('{name}', String(pack.name)),
            t(lang, '确认购买', 'Confirm purchase'),
            { confirmText: t(lang, '获取并安装', 'Get & Install'), cancelText: t(lang, '取消', 'Cancel') },
        );
        if (!ok) return;
        setBusyID(packBusyKey(pack));
        try {
            try {
                await PurchasePetStorePack(String(pack.id));
            } catch (err) {
                // An already-owned response still confirms the entitlement;
                // continue into the install instead of surfacing a purchase
                // error that forces a second click.
                if (!isAlreadyOwnedError(err)) throw err;
            }
            // An account refresh is the authoritative source for every other
            // entitlement; keep the clicked card responsive while it is in flight.
            recordPackOwned(pack);
            try {
                const id = await installPack(pack);
                await showAlert(t(lang, '已安装宠物包：{id}', 'Installed pet pack: {id}').replace('{id}', id), t(lang, '安装完成', 'Installed'));
            } catch (err) {
                await showAlert(petStoreErrorText(lang, err), t(lang, '安装失败', 'Install failed'));
                // The entitlement was still granted, so rankings moved even
                // though installPack never got to refresh them.
                void loadRankings();
                // The pack may already be installed locally — installed on
                // another surface after this dialog's probe ran, or behind a
                // probe result cached as false. Re-probe in the background so
                // the card can jump straight to 已安装 without a redundant
                // download; otherwise it stays on 安装 for a manual retry.
                void refreshPackInstalled(pack);
            }
            await loadAccount();
            await loadPacks();
        }
        catch (err) {
            await showAlert(petStoreErrorText(lang, err), t(lang, '购买失败', 'Purchase failed'));
        }
        finally { setBusyID(''); }
    };
    // Shared install body used by the Install action and by the one-step
    // Get & Install flow. Throws on failure so the caller picks the alert.
    const installPack = async (pack: StorePack) => {
        const id = String(await InstallPetStorePack(String(pack.id)) || '');
        recordPackInstalled(pack, id);
        await loadRankings();
        return id;
    };
    const install = async (pack: StorePack) => {
        setBusyID(packBusyKey(pack));
        try {
            const id = await installPack(pack);
            await showAlert(t(lang, '已安装宠物包：{id}', 'Installed pet pack: {id}').replace('{id}', id), t(lang, '安装完成', 'Installed'));
        }
        catch (err) { await showAlert(petStoreErrorText(lang, err), t(lang, '安装失败', 'Install failed')); }
        finally { setBusyID(''); }
    };
    const withdraw = async (pack: StorePack) => {
        const ok = await showConfirm(t(lang, '下架「{name}」后不会再被新用户获取；已购买用户仍可下载。', 'Unlist “{name}”? Existing buyers keep lifetime downloads.').replace('{name}', String(pack.name)), t(lang, '下架宠物包', 'Unlist pet pack'), { confirmText: t(lang, '下架', 'Unlist'), cancelText: t(lang, '取消', 'Cancel'), confirmVariant: 'danger' });
        if (!ok) return;
        setBusyID(packBusyKey(pack));
        try { await WithdrawPetStorePack(String(pack.id)); await loadAccount(); await loadPacks(); await loadReport(); }
        catch (err) { await showAlert(petStoreErrorText(lang, err), t(lang, '下架失败', 'Unlist failed')); }
        finally { setBusyID(''); }
    };

    const user = account?.user || {};
    const userContact = accountContact(user);
    const uploads = Array.isArray(account?.uploads) ? account.uploads.filter(isAccountPackInstallable) : [];
    const purchases = Array.isArray(account?.purchases) ? account.purchases : [];
    const accountPackStatus = (pack: StorePack) => String(pack.status || 'active').toLowerCase();
    const accountPackUnavailable = (pack: StorePack) => !isAccountPackInstallable(pack);
    const accountPackStatusLabel = (pack: StorePack) => accountPackStatus(pack) === 'paused'
        ? t(lang, '已暂停', 'Paused')
        : accountPackStatus(pack) === 'deleted' || accountPackStatus(pack) === 'purged'
            ? t(lang, '已删除', 'Removed')
            : t(lang, '已下架', 'Unlisted');
    const accountPackUnavailableTitle = (pack: StorePack) => t(
        lang,
        `该宠物包${accountPackStatusLabel(pack)}，无法下载。`,
        `This pet pack was removed and cannot be downloaded.`,
    );
    const shiftReportDate = (offset: number) => {
        const next = shiftReportDateValue(reportDate, reportPeriod, offset);
        if (next <= todayISO()) {
            setReport(null);
            setReportDate(next);
        }
    };
    const selectReportPeriod = (period: ReportPeriod) => {
        if (period === reportPeriod) return;
        setReport(null);
        setReportPeriod(period);
    };
    const paidSummary = report?.paid_summary || {};
    const previousPaidSummary = report?.previous_paid_summary || {};
    const paidPacks = Array.isArray(report?.paid_packs) ? report.paid_packs : [];
    const freeDownloadPacks = Array.isArray(report?.free_download_packs) ? report.free_download_packs : [];
    return (
        <div className="pet-store-overlay" role="dialog" aria-modal="true" aria-label={t(lang, '宠物市场', 'Pet Store')}>
            <section className="pet-store-shell" ref={shellRef}>
                <header className="pet-store-header">
                    <div><h2>{t(lang, '宠物市场', 'Pet Store')}</h2><p>{t(lang, '所有宠物包均为一次性买断，购买后永久可下载。', 'Every pack is a one-time purchase with permanent download access.')}</p></div>
                    <div className="pet-store-header-actions">
                        <button className="pet-store-account-button" type="button" onClick={() => setAccountOpen(v => !v)} aria-expanded={accountOpen} aria-label={t(lang, '切换我的市场', 'Toggle My market')}>
                            <span>{t(lang, '我的市场', 'My market')}</span>
                        </button>
                        <button className="pet-store-close" type="button" onClick={onClose} aria-label={t(lang, '关闭', 'Close')}>×</button>
                    </div>
                </header>
                <div className="pet-store-layout">
                    <main className="pet-store-main" aria-busy={loading}>
                        <section className="pet-store-rankings" aria-label={t(lang, '宠物市场排行榜', 'Pet Store rankings')}>
                            <RankingRail title={t(lang, '制作者排行', 'Top creators')} items={Array.isArray(rankings?.creators) ? rankings.creators : []} metric={(item) => `${number(item.sales_amount)} Credits`} label={(item) => String(item.creator || '—')} />
                            <RankingRail title={t(lang, '宠物下载排行', 'Most downloaded')} items={Array.isArray(rankings?.downloads) ? rankings.downloads : []} metric={(item) => `${number(item.download_count)} ${t(lang, '下载', 'downloads')}`} label={(item) => String(item.name || '—')} />
                            <RankingRail title={t(lang, '宠物销售排行', 'Top sales')} items={Array.isArray(rankings?.sales) ? rankings.sales : []} metric={(item) => `${number(item.sales_amount)} Credits`} label={(item) => String(item.name || '—')} />
                        </section>
                        <form className="pet-store-toolbar" role="search" onSubmit={(event) => { event.preventDefault(); setPage(1); setSubmittedQuery(query.trim()); }}>
                            <input ref={searchRef} value={query} onChange={e => setQuery(e.target.value)} placeholder={t(lang, '搜索宠物包', 'Search pet packs')} aria-label={t(lang, '搜索宠物包', 'Search pet packs')} />
                            <select value={sort} onChange={e => { setSort(e.target.value); setPage(1); }} aria-label={t(lang, '排序字段', 'Sort field')}>
                                <option value="published">{t(lang, '发布时间', 'Published')}</option><option value="downloads">{t(lang, '下载量', 'Downloads')}</option><option value="sales">{t(lang, '销售额', 'Sales')}</option>
                            </select>
                            <button type="button" className="pet-store-order" onClick={() => { setOrder(v => v === 'desc' ? 'asc' : 'desc'); setPage(1); }} aria-label={t(lang, '切换排序方向', 'Toggle sort direction')}>{order === 'desc' ? t(lang, '降序 ↓', 'Descending ↓') : t(lang, '升序 ↑', 'Ascending ↑')}</button>
                            <button type="submit" className="btn-primary">{t(lang, '搜索', 'Search')}</button>
                        </form>
                        {packsSignInRequired ? (
                            <div className="pet-store-empty"><strong>{t(lang, '登录后使用宠物市场', 'Sign in to use the Pet Store')}</strong><span>{t(lang, '登录 HubCenter 后即可浏览、获取和安装宠物包。', 'Sign in to HubCenter to browse, get, and install pet packs.')}</span></div>
                        ) : error ? <div className="pet-store-message" role="alert"><span>{error}</span><button type="button" onClick={() => void loadPacks()}>{t(lang, '重试', 'Retry')}</button></div> : null}
                        {loading ? (
                            <>
                                <span className="pet-store-visually-hidden" role="status">{t(lang, '正在加载宠物市场…', 'Loading Pet Store…')}</span>
                                <PackGridSkeleton />
                            </>
                        ) : (
                            <div className="pet-store-grid" aria-live="polite">
                                {packs.map((pack, index) => {
                                    const owned = ownedSourcePackIDs.has(String(pack.source_pack_id || '')) || ownedListingIDs.has(String(pack.id || ''));
                                    const installed = isPackInstalled(pack);
                                    const hasUpdate = packHasUpdate(pack);
                                    const description = String(pack.description || '').trim();
                                    return <article className="pet-store-pack" key={String(pack.id)}>
                                    <div className="pet-store-pack-art">{pack.preview_data_url ? <img src={String(pack.preview_data_url)} alt={t(lang, '{name} 预览', '{name} preview').replace('{name}', String(pack.name))} loading={index < 4 ? 'eager' : 'lazy'} decoding="async" /> : <span aria-hidden="true">{[...String(pack.name || '?')][0]}</span>}</div>
                                    <div className="pet-store-pack-copy"><h3 title={String(pack.name || '')}>{pack.name}</h3><p className="pet-store-pack-desc" title={description || undefined}>{description || t(lang, '创作者未填写简介。', 'No description from the creator.')}</p></div>
                                    <dl><div><dt>{t(lang, '下载', 'Downloads')}</dt><dd>{number(pack.download_count)}</dd></div><div><dt>{t(lang, '销售额', 'Sales')}</dt><dd>{number(pack.sales_amount)}</dd></div><div><dt>{t(lang, '发布', 'Published')}</dt><dd>{date(pack.created_at, lang)}</dd></div></dl>
                                    <footer><span className={Number(pack.price) > 0 ? 'pet-store-price' : 'pet-store-free'}>{Number(pack.price) > 0 ? `${number(pack.price)} Credits` : t(lang, '免费', 'Free')}</span><button type="button" className="btn-primary" disabled={busyID !== '' || (installed && !hasUpdate)} title={packUpdateTitle(pack)} onClick={() => void (installed || owned ? install(pack) : purchase(pack))}>{isPackBusy(pack) ? t(lang, '处理中…', 'Working…') : installed ? (hasUpdate ? t(lang, '更新', 'Update') : t(lang, '已安装', 'Installed')) : owned ? t(lang, '安装', 'Install') : t(lang, '获取', 'Get')}</button></footer>
                                </article>;
                                })}
                            </div>
                        )}
                        {!loading && !error && !packsSignInRequired && packs.length === 0 ? <div className="pet-store-empty"><strong>{t(lang, '没有找到匹配的宠物包', 'No matching pet packs')}</strong><span>{submittedQuery ? t(lang, '试试更换关键词，或清空搜索查看全部。', 'Try a different keyword, or clear the search to browse everything.') : t(lang, '宠物包上架后会显示在这里。', 'Published pet packs will appear here.')}</span></div> : null}
                        <nav className="pet-store-pagination" aria-label={t(lang, '分页', 'Pagination')}><button type="button" disabled={page <= 1} onClick={() => setPage(v => v - 1)}>{t(lang, '上一页', 'Previous')}</button><span>{page} / {totalPages} · {t(lang, '每页 20 个', '20 per page')}</span><button type="button" disabled={page >= totalPages} onClick={() => setPage(v => v + 1)}>{t(lang, '下一页', 'Next')}</button></nav>
                    </main>
                    <aside className={`pet-store-account ${accountOpen ? 'is-open' : ''}`} aria-label={t(lang, '我的市场', 'My market')}>
                        <div className="pet-store-account-head"><div><strong>{userContact || t(lang, '用户中心', 'Your account')}</strong><span>{accountLoading ? t(lang, '正在更新账户…', 'Updating account…') : t(lang, '当前可用余额', 'Available balance')}</span></div><div className="pet-store-account-assets"><b>{account ? `${number(account.credits)} ` : '— '}<small>Credits</small></b><button type="button" onClick={openAssetManagement}>{t(lang, '资产管理', 'Asset Management')}</button></div></div>
                        <section className="pet-store-report" aria-busy={reportLoading}>
                            <div className="pet-store-report-title"><h3>{t(lang, '我的市场', 'My market')}</h3><button type="button" onClick={() => void loadReport()}>{t(lang, '刷新', 'Refresh')}</button></div>
                            <div className="pet-store-report-controls" role="group" aria-label={t(lang, '报表周期', 'Report period')}>
                                {REPORT_PERIODS.map(period => <button key={period} type="button" className={reportPeriod === period ? 'active' : ''} aria-pressed={reportPeriod === period} onClick={() => selectReportPeriod(period)}>{period === 'day' ? t(lang, '日', 'Day') : period === 'month' ? t(lang, '月', 'Month') : t(lang, '年', 'Year')}</button>)}
                            </div>
                            <div className="pet-store-report-date"><button type="button" onClick={() => shiftReportDate(-1)} aria-label={t(lang, '上一周期', 'Previous period')}>‹</button><time dateTime={report?.start_at || reportDate}>{reportDateLabel(report?.start_at || reportDate, reportPeriod, lang)}</time><button type="button" onClick={() => shiftReportDate(1)} disabled={shiftReportDateValue(reportDate, reportPeriod, 1) > todayISO()} aria-label={t(lang, '下一周期', 'Next period')}>›</button></div>
                            {reportSignInRequired ? (
                                <div className="pet-store-empty"><strong>{t(lang, '登录后查看创作者报表', 'Sign in to view your creator report')}</strong><span>{t(lang, '登录 HubCenter 后，这里会显示你的宠物包销售与下载数据。', 'Once signed in to HubCenter, sales and download stats for your pet packs appear here.')}</span></div>
                            ) : reportError ? <div className="pet-store-message" role="alert"><span>{reportError}</span><button type="button" onClick={() => void loadReport()}>{t(lang, '重试', 'Retry')}</button></div> : null}
                            {reportSignInRequired ? null : reportLoading && !report ? <><span className="pet-store-visually-hidden" role="status">{t(lang, '正在加载销售报表…', 'Loading sales report…')}</span><ReportSkeleton /></> : <>
                                <div className="pet-store-report-summary"><div><span>{t(lang, '销售额', 'Sales')}</span><strong>{number(paidSummary.sales_amount)} <small>Credits</small></strong>{Number(previousPaidSummary.sales_amount) > 0 ? <em>{`${number(Number(paidSummary.sales_amount) - Number(previousPaidSummary.sales_amount))} Credits`}</em> : null}</div><div><span>{t(lang, '销量', 'Sold')}</span><strong>{number(paidSummary.sales_count)}</strong><em>{t(lang, '收费宠物', 'Paid pets')} {number(paidSummary.paid_pack_count)}</em></div></div>
                                <ReportList title={t(lang, '收费宠物销售', 'Paid pet sales')} items={paidPacks} metric={(pack) => `${number(pack.sales_count)} · ${number(pack.sales_amount)} Credits`} empty={t(lang, '本周期暂无收费宠物成交', 'No paid pet sales this period.')} />
                                <ReportList title={t(lang, '免费宠物下载', 'Free pet downloads')} items={freeDownloadPacks} metric={(pack) => `${number(pack.download_count)} ${t(lang, '下载', 'downloads')}`} empty={t(lang, '本周期暂无免费宠物下载', 'No free pet downloads this period.')} />
                            </>}
                        </section>
                        {accountOpen ? <>
                        <div className="pet-store-tabs" role="tablist" ref={tablistRef} onKeyDown={onTabListKeyDown} aria-label={t(lang, '用户中心面板', 'Account panels')}>
                        {ACCOUNT_TABS.map(tab => <button key={tab} type="button" role="tab" id={`pet-store-tab-${tab}`} tabIndex={accountTab === tab ? 0 : -1} aria-selected={accountTab === tab} aria-controls={`pet-store-panel-${tab}`} className={accountTab === tab ? 'active' : ''} onClick={() => setAccountTab(tab)}>{tab === 'uploads' ? t(lang, '我的上传', 'Uploads') : t(lang, '已购买', 'Purchased')}</button>)}
                        </div>
                        {accountSignInRequired ? (
                            <div className="pet-store-empty"><strong>{t(lang, '登录后使用宠物市场', 'Sign in to use the Pet Store')}</strong><span>{t(lang, '登录 HubCenter 后即可管理你的宠物包与购买记录。', 'Sign in to HubCenter to manage your pet packs and purchases.')}</span></div>
                        ) : accountError ? <div className="pet-store-message" role="alert"><span>{accountError}</span><button type="button" onClick={() => void loadAccount()}>{t(lang, '重试', 'Retry')}</button></div> : null}
                        {accountTab === 'uploads' && <div className="pet-store-account-list" role="tabpanel" id="pet-store-panel-uploads" aria-labelledby="pet-store-tab-uploads">{uploads.map((pack: StorePack) => {
                            const unavailable = accountPackUnavailable(pack);
                            const hasUpdate = !unavailable && packHasUpdate(pack);
                            return <div className="pet-store-account-item" key={String(pack.id)}><div><strong>{pack.name}</strong><span>{unavailable ? accountPackStatusLabel(pack) : t(lang, '已上架', 'Listed')} · {number(pack.download_count)} {t(lang, '下载', 'downloads')}</span></div><div className="pet-store-account-actions"><button type="button" className="btn-primary" onClick={() => void install(pack)} disabled={busyID !== '' || unavailable || (isPackInstalled(pack) && !hasUpdate)} title={unavailable ? accountPackUnavailableTitle(pack) : packUpdateTitle(pack)}>{isPackBusy(pack) ? t(lang, '处理中…', 'Working…') : isPackInstalled(pack) ? (hasUpdate ? t(lang, '更新', 'Update') : t(lang, '已安装', 'Installed')) : unavailable ? accountPackStatusLabel(pack) : t(lang, '安装', 'Install')}</button>{pack.status === 'active' ? <button type="button" onClick={() => void withdraw(pack)} disabled={busyID !== ''}>{isPackBusy(pack) ? t(lang, '处理中…', 'Working…') : t(lang, '下架', 'Unlist')}</button> : null}</div></div>;
                        })}{uploads.length === 0 && <div className="pet-store-empty"><strong>{t(lang, '还没有上传的宠物包', 'No uploaded pet packs')}</strong><span>{t(lang, '在自定义宠物包上选择“分享”即可发布。', 'Use “Share” on a custom pet pack to publish it.')}</span></div>}</div>}
                        {accountTab === 'purchases' && <div className="pet-store-account-list" role="tabpanel" id="pet-store-panel-purchases" aria-labelledby="pet-store-tab-purchases">{purchases.map((entry: StorePack) => { const pack = entry.pack || entry; const unavailable = accountPackUnavailable(pack); const hasUpdate = !unavailable && packHasUpdate(pack); return <div className="pet-store-account-item" key={String(pack.id)}><div><strong>{pack.name}</strong><span>{!isActiveAccountPack(pack) ? `${accountPackStatusLabel(pack)} · ` : t(lang, '永久拥有 · ', 'Lifetime owned · ')}{date(entry.purchased_at, lang)}</span></div><button type="button" className="btn-primary" disabled={busyID !== '' || unavailable || (isPackInstalled(pack) && !hasUpdate)} title={unavailable ? accountPackUnavailableTitle(pack) : packUpdateTitle(pack)} onClick={() => void install(pack)}>{isPackBusy(pack) ? t(lang, '处理中…', 'Working…') : isPackInstalled(pack) ? (hasUpdate ? t(lang, '更新', 'Update') : t(lang, '已安装', 'Installed')) : unavailable ? accountPackStatusLabel(pack) : t(lang, '安装', 'Install')}</button></div>; })}{purchases.length === 0 && <div className="pet-store-empty"><strong>{t(lang, '还没有购买的宠物包', 'No purchased pet packs')}</strong><span>{t(lang, '获取的宠物包会永久保存在这里。', 'Packs you get stay here permanently.')}</span></div>}</div>}
                        </> : null}
                    </aside>
                </div>
            </section>
        </div>
    );
}

function PackGridSkeleton() {
    return (
        <div className="pet-store-grid" aria-hidden="true">
            {Array.from({ length: 8 }, (_, index) => (
                <div className="pet-store-pack pet-store-skeleton" key={index}>
                    <div className="pet-store-skeleton-art" />
                    <div className="pet-store-skeleton-lines">
                        <span className="pet-store-skeleton-line" style={{ width: '62%' }} />
                        <span className="pet-store-skeleton-line" style={{ width: '92%' }} />
                        <span className="pet-store-skeleton-line" style={{ width: '78%' }} />
                    </div>
                    <div className="pet-store-skeleton-foot">
                        <span className="pet-store-skeleton-line" style={{ width: '34%' }} />
                        <span className="pet-store-skeleton-line" style={{ width: '22%' }} />
                    </div>
                </div>
            ))}
        </div>
    );
}

function ReportSkeleton() {
    return <div className="pet-store-report-skeleton" aria-hidden="true">
        <div className="pet-store-report-skeleton-summary"><span /><span /></div>
        <div className="pet-store-report-skeleton-list"><span /><i /><i /></div>
        <div className="pet-store-report-skeleton-list"><span /><i /><i /></div>
    </div>;
}

function RankingRail({ title, items, metric, label }: { title: string; items: StorePack[]; metric: (item: StorePack) => string; label: (item: StorePack) => string }) {
    return <section className="pet-store-ranking"><h3>{title}<small>Top 10</small></h3><ol>{items.length ? items.map((item, index) => <li key={String(item.id || item.creator || index)}><span>{index + 1}</span><strong title={label(item)}>{label(item)}</strong><em>{metric(item)}</em></li>) : <li className="pet-store-ranking-empty">—</li>}</ol></section>;
}

function ReportList({ title, items, metric, empty }: { title: string; items: StorePack[]; metric: (item: StorePack) => string; empty: string }) {
    return <section className="pet-store-report-list"><h4>{title}</h4>{items.length ? <ol>{items.slice(0, 5).map((pack) => <li key={String(pack.id)}><div>{pack.preview_data_url ? <img src={String(pack.preview_data_url)} alt="" /> : <span aria-hidden="true">{[...String(pack.name || '?')][0]}</span>}<strong title={String(pack.name || '')}>{String(pack.name || '—')}</strong></div><em>{metric(pack)}</em></li>)}</ol> : <p>{empty}</p>}</section>;
}
