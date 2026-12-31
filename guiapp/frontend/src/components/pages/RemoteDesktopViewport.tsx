import { useEffect, useRef, useState } from 'react';
import { tailText } from '../../i18n/mnTail';
import type { RemoteControlGrant } from './RemoteControlPanel';

function resolveStreamURL(streamURL: string | undefined, isOperate: boolean): string {
    if (!streamURL) return '';
    const trimmed = streamURL.trim();
    if (!trimmed) return '';
    try {
        const base = typeof window !== 'undefined' ? window.location.href : 'http://localhost';
        const isAbsolute = /^[a-zA-Z][a-zA-Z\d+\-.]*:/.test(trimmed);
        const u = new URL(trimmed, base);
        u.searchParams.set('view_only', isOperate ? '0' : '1');
        return isAbsolute ? u.toString() : `${u.pathname}${u.search}${u.hash}`;
    } catch {
        return trimmed;
    }
}

export function RemoteDesktopViewport({
    lang,
    grant,
    streamURL,
    onClose,
}: {
    lang: string;
    grant: RemoteControlGrant;
    streamURL?: string;
    onClose: () => void;
}) {
    const [fullscreen, setFullscreen] = useState(false);
    const fullscreenBtnRef = useRef<HTMLButtonElement | null>(null);

    useEffect(() => {
        fullscreenBtnRef.current?.focus();
    }, []);

    useEffect(() => {
        const onKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && fullscreen) {
                e.preventDefault();
                setFullscreen(false);
            }
        };
        window.addEventListener('keydown', onKeyDown);
        return () => window.removeEventListener('keydown', onKeyDown);
    }, [fullscreen]);

    const peer = (grant.account || grant.machine_name || grant.machine_id || grant.id).trim();
    const peerSub = grant.account && grant.machine_name && grant.machine_name !== grant.account ? grant.machine_name : '';
    const isOperate = grant.permission === 'operate';
    const modeLabel = isOperate
        ? tailText(lang, 'Full control', '全功能控制')
        : tailText(lang, 'View only', '仅查看');
    const resolvedURL = resolveStreamURL(streamURL, isOperate);

    return (
        <>
            {!fullscreen ? <div className="rc-viewport-backdrop" aria-hidden="true" /> : null}
            <div
                className="rc-viewport"
                data-testid="remote-desktop-viewport"
                data-fullscreen={fullscreen ? 'true' : 'false'}
                data-mode={grant.permission}
                role="dialog"
                aria-modal="true"
                aria-label={tailText(lang, `Remote desktop: ${peer}`, `远程桌面：${peer}`)}
            >
                <div className="rc-viewport__bar">
                    <div className="rc-viewport__identity">
                        <span className="rc-viewport__live-dot" data-ready={resolvedURL ? 'true' : 'false'} aria-hidden="true" />
                        <strong className="rc-viewport__peer">{peer}</strong>
                        {peerSub ? <span className="rc-viewport__sub">{peerSub}</span> : null}
                        <span
                            className="rc-viewport__mode-badge"
                            data-testid="remote-desktop-mode-badge"
                            data-operate={isOperate ? 'true' : 'false'}
                        >
                            {modeLabel}
                        </span>
                    </div>
                    <div className="rc-viewport__controls">
                        <button
                            ref={fullscreenBtnRef}
                            type="button"
                            className="rc-viewport__btn"
                            data-testid="remote-desktop-fullscreen-toggle"
                            title={fullscreen ? tailText(lang, 'Press Esc to restore window', '按 Esc 退出全屏') : undefined}
                            onClick={() => setFullscreen((prev) => !prev)}
                        >
                            {fullscreen ? (
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M8 3v3a2 2 0 0 1-2 2H3M21 8h-3a2 2 0 0 1-2-2V3M3 16h3a2 2 0 0 1 2 2v3M16 21v-3a2 2 0 0 1 2-2h3" />
                                </svg>
                            ) : (
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7" />
                                </svg>
                            )}
                            {fullscreen
                                ? tailText(lang, 'Restore window', '恢复窗口')
                                : tailText(lang, 'Fullscreen', '全屏')}
                        </button>
                        <button
                            type="button"
                            className="rc-viewport__btn rc-viewport__btn--close"
                            data-testid="remote-desktop-close"
                            onClick={onClose}
                        >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <path d="M18 6 6 18M6 6l12 12" />
                            </svg>
                            {tailText(lang, 'Close', '关闭')}
                        </button>
                    </div>
                </div>
                <div className="rc-viewport__stage">
                    {resolvedURL ? (
                        <iframe
                            title={`remote-${peer}`}
                            src={resolvedURL}
                            allow="clipboard-read; clipboard-write; fullscreen"
                            className="rc-viewport__frame"
                        />
                    ) : (
                        <div className="rc-viewport__waiting">
                            <span className="rc-viewport__spinner" aria-hidden="true" />
                            <p className="rc-viewport__waiting-title">
                                {tailText(lang, 'Connected in ', '已连接：')}
                                {modeLabel}
                            </p>
                            <p className="rc-viewport__waiting-sub">
                                {tailText(lang, 'Waiting for remote desktop video stream…', '等待对端远程桌面视频流…')}
                            </p>
                        </div>
                    )}
                </div>
            </div>
        </>
    );
}
