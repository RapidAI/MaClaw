import { useCallback, useEffect, useRef, useState } from 'react';
import {
    DownloadDesktopBotWorkspaceFile,
    ListDesktopBotWorkspaceTree,
    OpenFileOrShowInFolder,
    ShowItemInFolder,
} from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { formatBytes } from './botLocalAccess';

export type CloudWorkspaceEntry = {
    name: string;
    path: string;
    is_dir: boolean;
    size: number;
    mtime_unix: number;
};

type CloudWorkspaceTree = {
    path?: string;
    entries?: CloudWorkspaceEntry[];
};

function formatUnixWhen(unixSec: number): string {
    if (!unixSec || unixSec <= 0) return '—';
    try {
        const d = new Date(unixSec * 1000);
        const pad = (n: number) => String(n).padStart(2, '0');
        return `${d.getMonth() + 1}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
    } catch {
        return '—';
    }
}

function parentCloudPath(p: string): string {
    const clean = p.replace(/\/+$/, '');
    const idx = clean.lastIndexOf('/');
    if (idx <= 0) return '';
    const parent = clean.slice(0, idx);
    if (parent === '/home/desktop' || parent === '/') return '';
    return parent;
}

/**
 * Zero-wake browser for a bot's persistent cloud workspace (/home/desktop/work/<bot>).
 * Backed by Hub GET /api/v1/bots/{bot_id}/workspace/tree and /workspace/file,
 * which read directly from desktopd's persistent volume without waking the GUI desktop.
 */
export function DesktopBotCloudWorkspace({ botId, lang }: { botId: string; lang: string }) {
    const [currentPath, setCurrentPath] = useState('');
    const [resolvedPath, setResolvedPath] = useState('');
    const [entries, setEntries] = useState<CloudWorkspaceEntry[]>([]);
    const [loading, setLoading] = useState(false);
    const [downloading, setDownloading] = useState('');
    const [notice, setNotice] = useState('');
    const [noticeError, setNoticeError] = useState(false);
    const botIdRef = useRef(botId);
    botIdRef.current = botId;
    const reqIdRef = useRef(0);

    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);

    const load = useCallback(async (targetPath: string) => {
        const forBot = botId;
        const reqId = ++reqIdRef.current;
        setLoading(true);
        try {
            const res = (await ListDesktopBotWorkspaceTree(forBot, '', targetPath)) as CloudWorkspaceTree | null;
            if (botIdRef.current !== forBot || reqIdRef.current !== reqId) return;
            setResolvedPath(res?.path || targetPath || '');
            setEntries(Array.isArray(res?.entries) ? res.entries : []);
            setNotice('');
            setNoticeError(false);
        } catch {
            if (botIdRef.current !== forBot || reqIdRef.current !== reqId) return;
            setEntries([]);
            setNotice(L('Could not read the cloud workspace.', '暂无法读取云端工作区。', '暫無法讀取雲端工作區。'));
            setNoticeError(true);
        } finally {
            if (botIdRef.current === forBot && reqIdRef.current === reqId) {
                setLoading(false);
            }
        }
    }, [botId, lang]);

    useEffect(() => {
        setCurrentPath('');
        setResolvedPath('');
        void load('');
    }, [botId, load]);

    const openDir = (dirPath: string) => {
        setCurrentPath(dirPath);
        void load(dirPath);
    };

    const goUp = () => {
        const up = parentCloudPath(resolvedPath || currentPath);
        setCurrentPath(up);
        void load(up);
    };

    const openFile = async (entry: CloudWorkspaceEntry) => {
        if (downloading) return;
        const forBot = botId;
        setDownloading(entry.path);
        setNotice('');
        setNoticeError(false);
        try {
            const localPath = await DownloadDesktopBotWorkspaceFile(forBot, entry.path);
            if (botIdRef.current !== forBot) return;
            if (localPath) {
                void OpenFileOrShowInFolder(localPath).catch(() => ShowItemInFolder(localPath));
            }
        } catch {
            if (botIdRef.current !== forBot) return;
            setNotice(L('Could not download this file.', '下载该文件失败。', '下載該檔案失敗。'));
            setNoticeError(true);
        } finally {
            if (botIdRef.current === forBot) {
                setDownloading('');
            }
        }
    };

    const canGoUp = !!parentCloudPath(resolvedPath || currentPath);

    return (
        <section className="desktop-bot-cloud-workspace" data-testid="desktop-bot-cloud-workspace">
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, marginTop: 16, marginBottom: 6 }}>
                <span className="desktop-bot-relay__hint" data-testid="desktop-bot-cloud-workspace-path">
                    {L('Cloud workspace', '云端工作区', '雲端工作區')}
                    {resolvedPath ? ` · ${resolvedPath}` : ''}
                </span>
                <span style={{ display: 'inline-flex', gap: 6 }}>
                    {canGoUp ? (
                        <button
                            type="button"
                            className="desktop-bot-schedule__action-btn"
                            data-testid="desktop-bot-cloud-workspace-up"
                            onClick={goUp}
                            disabled={loading}
                        >{L('Up', '上级', '上級')}</button>
                    ) : null}
                    <button
                        type="button"
                        className="desktop-bot-schedule__action-btn"
                        data-testid="desktop-bot-cloud-workspace-refresh"
                        onClick={() => { void load(currentPath); }}
                        disabled={loading}
                    >{loading ? L('Loading…', '读取中…', '讀取中…') : L('Refresh', '刷新', '重新整理')}</button>
                </span>
            </div>
            {notice ? <p className={'desktop-bot-panel__empty' + (noticeError ? ' is-error' : '')} role="alert">{notice}</p> : null}
            {!loading && entries.length === 0 ? (
                <p className="desktop-bot-panel__empty" data-testid="desktop-bot-cloud-workspace-empty">
                    {L('No cloud workspace files yet.', '云端工作区暂时没有文件。', '雲端工作區暫時沒有檔案。')}
                </p>
            ) : entries.length > 0 ? (
                <table className="desktop-bot-artifacts desktop-bot-relay" data-testid="desktop-bot-cloud-workspace-table">
                    <thead>
                        <tr>
                            <th scope="col">{L('Name', '名称', '名稱')}</th>
                            <th scope="col">{L('Type', '类型', '類型')}</th>
                            <th scope="col">{L('Size', '大小', '大小')}</th>
                            <th scope="col">{L('Modified', '修改时间', '修改時間')}</th>
                        </tr>
                    </thead>
                    <tbody>
                        {entries.map(entry => (
                            <tr key={entry.path}>
                                <td>
                                    <button
                                        type="button"
                                        className="desktop-bot-artifacts__open"
                                        disabled={downloading === entry.path}
                                        onClick={() => {
                                            if (entry.is_dir) {
                                                openDir(entry.path);
                                            } else {
                                                void openFile(entry);
                                            }
                                        }}
                                    >
                                        {downloading === entry.path ? `${entry.name} (${L('downloading…', '下载中…', '下載中…')})` : entry.name}
                                    </button>
                                </td>
                                <td>{entry.is_dir ? L('Folder', '文件夹', '資料夾') : L('File', '文件', '檔案')}</td>
                                <td>{entry.is_dir ? '—' : formatBytes(entry.size)}</td>
                                <td>{formatUnixWhen(entry.mtime_unix)}</td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            ) : null}
        </section>
    );
}
