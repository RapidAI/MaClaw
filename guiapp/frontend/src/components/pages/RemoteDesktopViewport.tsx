import { useEffect, useState } from 'react';
import { tailText } from '../../i18n/mnTail';
import type { RemoteControlGrant } from './RemoteControlPanel';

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
    const isOperate = grant.permission === 'operate';
    const modeLabel = isOperate
        ? tailText(lang, 'Full control', '全功能控制')
        : tailText(lang, 'View only', '仅查看');

    const containerStyle: React.CSSProperties = fullscreen
        ? {
            position: 'fixed',
            inset: 0,
            zIndex: 9999,
            background: '#111',
            display: 'flex',
            flexDirection: 'column',
            borderRadius: 0,
        }
        : {
            position: 'fixed',
            top: '50%',
            left: '50%',
            transform: 'translate(-50%, -50%)',
            width: 'min(1120px, 90vw)',
            height: 'min(720px, 84vh)',
            zIndex: 9999,
            background: '#18181b',
            display: 'flex',
            flexDirection: 'column',
            borderRadius: 12,
            overflow: 'hidden',
            boxShadow: '0 24px 64px rgba(0,0,0,0.45)',
            border: '1px solid rgba(255,255,255,0.12)',
        };

    const resolvedURL = streamURL
        ? (() => {
            try {
                const u = new URL(streamURL);
                u.searchParams.set('view_only', isOperate ? '0' : '1');
                return u.toString();
            } catch {
                return streamURL;
            }
        })()
        : '';

    return (
        <div
            data-testid="remote-desktop-viewport"
            data-fullscreen={fullscreen ? 'true' : 'false'}
            data-mode={grant.permission}
            role="dialog"
            aria-modal="true"
            style={containerStyle}
        >
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', padding: '10px 14px', background: '#202024', color: '#f4f4f5', gap: 12 }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
                    <strong style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{peer}</strong>
                    <span
                        data-testid="remote-desktop-mode-badge"
                        style={{
                            fontSize: 12,
                            padding: '2px 8px',
                            borderRadius: 999,
                            background: isOperate ? 'rgba(34,197,94,0.2)' : 'rgba(59,130,246,0.2)',
                            color: isOperate ? '#86efac' : '#93c5fd',
                        }}
                    >
                        {modeLabel}
                    </span>
                </div>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                    <button
                        type="button"
                        data-testid="remote-desktop-fullscreen-toggle"
                        onClick={() => setFullscreen((prev) => !prev)}
                    >
                        {fullscreen
                            ? tailText(lang, 'Restore window', '恢复窗口')
                            : tailText(lang, 'Fullscreen', '全屏')}
                    </button>
                    <button
                        type="button"
                        data-testid="remote-desktop-close"
                        onClick={onClose}
                    >
                        {tailText(lang, 'Close', '关闭')}
                    </button>
                </div>
            </div>
            <div style={{ flex: 1, display: 'flex', alignItems: 'center', justifyContent: 'center', color: '#a1a1aa', overflow: 'hidden' }}>
                {resolvedURL ? (
                    <iframe
                        title={`remote-${peer}`}
                        src={resolvedURL}
                        allow="clipboard-read; clipboard-write; fullscreen"
                        style={{ width: '100%', height: '100%', border: 0 }}
                    />
                ) : (
                    <div style={{ textAlign: 'center', padding: 24 }}>
                        <p style={{ margin: 0, fontSize: 15, color: '#e4e4e7' }}>
                            {tailText(lang, 'Connected in ', '已连接：')}
                            {modeLabel}
                        </p>
                        <p style={{ marginTop: 8, fontSize: 13 }}>
                            {tailText(lang, 'Waiting for remote desktop video stream…', '等待对端远程桌面视频流…')}
                        </p>
                    </div>
                )}
            </div>
        </div>
    );
}
