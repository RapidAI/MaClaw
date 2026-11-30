import { useCallback, useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { cloudAgentWorkspaceDownloadPending, downloadCloudAgentProjectWorkspace } from '../ai/remoteWorkspaceDownload';
import { EventsOn } from '../../../wailsjs/runtime';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { localizeText } from '../../i18n';
import { extractErrorMessage } from '../ai/participantAddError';
import { CodePreviewWorkspace, workspaceErrorMessage } from '../ai/CodePreviewWorkspace';
import { GlyphClose, GlyphCloudDrive, GlyphDownload, GlyphRefresh } from './cloudDriveGlyphs';
import { cloudFilesDarkTheme, cloudFilesLightTheme, portalThemeMode } from './CloudWorkspaceFilesDialog';
import type { CloudAgentListItem } from './taskPlace';
import './cloudOverview.css';

const textForLang = localizeText;
const FILES_DIALOG_Z_INDEX = 100000;

// manageFiles mode never calls this, but keep one stable reference so the
// workspace's openFile callback deps do not churn on every dialog render.
const noopOpenFile = () => {};

/**
 * Live file browser inside a cloud agent instance. Unlike the cloud workspace
 * dialog there is no sync: the tree reads through remotecontrol cloud ops and
 * the project path is the instance's "cloud-agent:<id>" session key, which the
 * desktop's workbench bindings dispatch to the ops.
 */
export function CloudAgentFilesDialog({
    lang,
    themeMode,
    item,
    onClose,
}: {
    lang: string;
    themeMode?: 'light' | 'dark';
    item: CloudAgentListItem;
    onClose: () => void;
}) {
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const refreshRef = useRef<(() => void) | null>(null);
    const [treeRefreshing, setTreeRefreshing] = useState(false);
    const [downloading, setDownloading] = useState(() => Boolean(cloudAgentWorkspaceDownloadPending(`cloud-agent:${item.id}`)));
    const [downloadNotice, setDownloadNotice] = useState('');
    const [downloadError, setDownloadError] = useState('');
    const handleRefreshReady = useCallback((refresh: () => void, busy: boolean) => {
        refreshRef.current = refresh;
        setTreeRefreshing(prev => (prev === busy ? prev : busy));
    }, []);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);
    const title = (item.name || item.id).trim() || item.id;
    const projectPath = `cloud-agent:${item.id}`;
    const previewTheme = portalThemeMode(themeMode) === 'dark' ? cloudFilesDarkTheme : cloudFilesLightTheme;
    const reportDownloadResult = useCallback((dest: string) => {
        if (!dest) return;
        setDownloadError('');
        setDownloadNotice(textForLang(lang, `Saved to ${dest}`, `已保存到 ${dest}`, `已儲存到 ${dest}`));
    }, [lang]);
    const reportDownloadError = useCallback((error: unknown) => {
        const raw = extractErrorMessage(error);
        setDownloadNotice('');
        setDownloadError(raw
            ? workspaceErrorMessage(error, true, lang)
            : textForLang(lang, 'Cloud operation failed', '云端操作失败', '雲端操作失敗'));
    }, [lang]);
    // A different cloud task must not keep the previous pack's result line.
    useEffect(() => {
        setDownloadNotice('');
        setDownloadError('');
    }, [projectPath]);
    // The file tree can start the pack before this dialog opens. The shared
    // map is the in-flight record; this effect only paints that pack here.
    // Cleanup must not leave downloading stuck when the task changes or the
    // pack has already left the map: the waiter flag only covers the promise
    // this pass subscribed to.
    useEffect(() => {
        const pending = cloudAgentWorkspaceDownloadPending(projectPath);
        if (!pending) {
            setDownloading(false);
            return;
        }
        let live = true;
        setDownloading(true);
        void pending.then(
            (dest) => { if (live) reportDownloadResult(dest); },
            (error: unknown) => { if (live) reportDownloadError(error); },
        ).finally(() => { if (live) setDownloading(false); });
        return () => { live = false; };
    }, [projectPath, reportDownloadError, reportDownloadResult]);
    const downloadWorkspace = useCallback(async () => {
        setDownloading(true);
        setDownloadNotice('');
        setDownloadError('');
        try {
            const dest = await downloadCloudAgentProjectWorkspace(projectPath, title);
            reportDownloadResult(dest);
        } catch (error) {
            reportDownloadError(error);
        } finally {
            setDownloading(false);
        }
    }, [projectPath, reportDownloadError, reportDownloadResult, title]);

    useEffect(() => {
        const focusTimer = window.setTimeout(() => dialogRef.current?.focus(), 0);
        return () => window.clearTimeout(focusTimer);
    }, [item.id]);

    // Workspace mutations from the task context menu (upload, delete) reach
    // the open dialog through this event; a missing payload id refreshes too.
    useEffect(() => {
        let off: (() => void) | undefined;
        try {
            off = EventsOn('cloud-agent-files-changed', (payload: unknown) => {
                const id = typeof payload === 'object' && payload !== null
                    ? String((payload as { instance_id?: string }).instance_id || '')
                    : '';
                if (!id || id === item.id) refreshRef.current?.();
            });
        } catch {
            off = undefined;
        }
        return () => off?.();
    }, [item.id]);

    return createPortal(
        <div
            className="modal-backdrop"
            data-testid="cloud-agent-files-dialog"
            data-ai-theme={portalThemeMode(themeMode)}
            data-ai-dark-scheme={document.getElementById('App')?.getAttribute('data-ai-dark-scheme') || undefined}
            data-ai-light-scheme={document.getElementById('App')?.getAttribute('data-ai-light-scheme') || undefined}
            style={{ zIndex: FILES_DIALOG_Z_INDEX }}
            {...backdropProps}
        >
            <div
                ref={dialogRef}
                className="modal-content mc-cloud-files"
                role="dialog"
                aria-modal="true"
                aria-labelledby="cloud-agent-files-title"
                tabIndex={-1}
                {...dialogProps}
            >
                <div className="mc-cloud-files__head">
                    <span className="mc-cloud-files__head-icon" aria-hidden="true">
                        <GlyphCloudDrive size={20} />
                    </span>
                    <div className="mc-cloud-files__head-copy">
                        <h3 id="cloud-agent-files-title">{title}</h3>
                        <p className="mc-cloud-files__head-sub">
                            {textForLang(lang, 'Files in this cloud task. Right-click a file or folder to open, download, or delete it.', '云端任务里的文件。右键文件或文件夹可以打开、下载或删除。', '雲端任務裡的檔案。右鍵檔案或資料夾可以開啟、下載或刪除。')}
                        </p>
                    </div>
                    <div className="mc-cloud-files__head-actions">
                        <button
                            type="button"
                            data-testid="cloud-agent-files-download"
                            className="mc-cloud-files__refresh"
                            aria-label={textForLang(lang, 'Download all cloud files (.tar.gz)', '下载全部云端文件（.tar.gz）', '下載全部雲端檔案（.tar.gz）')}
                            title={textForLang(lang, 'Pack the whole cloud directory as .tar.gz and download it', '将整个云端目录打包为 .tar.gz 下载', '將整個雲端目錄打包為 .tar.gz 下載')}
                            aria-busy={downloading}
                            disabled={downloading}
                            onClick={() => void downloadWorkspace()}
                        >
                            <GlyphDownload size={14} />
                            {downloading
                                ? textForLang(lang, 'Downloading…', '下载中…', '下載中…')
                                : textForLang(lang, 'Download', '下载', '下載')}
                        </button>
                        <button
                            type="button"
                            className="mc-cloud-files__refresh"
                            aria-label={textForLang(lang, 'Refresh cloud files', '刷新云端文件', '重新整理雲端檔案')}
                            title={textForLang(lang, 'Refresh', '刷新', '重新整理')}
                            aria-busy={treeRefreshing}
                            onClick={() => refreshRef.current?.()}
                        >
                            <GlyphRefresh size={14} />
                            {textForLang(lang, 'Refresh', '刷新', '重新整理')}
                        </button>
                        <button
                            type="button"
                            className="mc-cloud-files__close"
                            aria-label={textForLang(lang, 'Close', '关闭', '關閉')}
                            title={textForLang(lang, 'Close', '关闭', '關閉')}
                            onClick={onClose}
                        >
                            <GlyphClose size={16} />
                        </button>
                    </div>
                </div>
                {downloadError ? (
                    <p className="mc-cloud-files__refresh-error" role="alert" data-testid="cloud-agent-files-download-error">{downloadError}</p>
                ) : downloadNotice ? (
                    <p className="mc-cloud-files__download-notice" role="status" data-testid="cloud-agent-files-download-notice">{downloadNotice}</p>
                ) : null}
                <div className="mc-cloud-files__body">
                    <CodePreviewWorkspace
                        projectPath={projectPath}
                        cloudMode
                        manageFiles
                        hideHeader
                        lang={lang}
                        theme={previewTheme}
                        onRefreshReady={handleRefreshReady}
                        onOpenFile={noopOpenFile}
                    />
                </div>
            </div>
        </div>,
        document.body,
    );
}
