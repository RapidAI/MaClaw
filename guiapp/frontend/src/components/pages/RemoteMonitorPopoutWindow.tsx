import { useEffect, useState } from 'react';
import { DesktopBotH264Player } from '../bots/DesktopBotH264Player';

function sanitizePopoutStreamURL(raw: string): string {
    try {
        const u = new URL(raw, window.location.href);
        if (u.protocol === 'http:' || u.protocol === 'https:' || u.protocol === 'ws:' || u.protocol === 'wss:') {
            return u.toString();
        }
        return '';
    } catch {
        return '';
    }
}

// Lightweight auxiliary window opened for secondary remote monitors during
// 1:1 multi-screen fullscreen (landscape->landscape, portrait->portrait).
export default function RemoteMonitorPopoutWindow() {
    const params = new URLSearchParams(window.location.search);
    const streamURL = sanitizePopoutStreamURL(params.get('rc_popout_stream') || '');
    const displayId = params.get('rc_popout_display') || '';
    const streamWidth = Math.max(640, Math.min(3840, Number(params.get('rc_popout_w') || 1920) || 1920));
    const [isFs, setIsFs] = useState(false);

    useEffect(() => {
        const parsedIdx = Number(displayId);
        document.title = displayId
            ? (Number.isFinite(parsedIdx) ? `MaClaw 远程副屏 #${parsedIdx + 1}` : `MaClaw 远程副屏 (${displayId})`)
            : 'MaClaw 远程副屏';
        const onKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && e.ctrlKey) {
                window.close();
            }
        };
        const onFsChange = () => setIsFs(Boolean(document.fullscreenElement));
        window.addEventListener('keydown', onKeyDown);
        document.addEventListener('fullscreenchange', onFsChange);
        return () => {
            window.removeEventListener('keydown', onKeyDown);
            document.removeEventListener('fullscreenchange', onFsChange);
        };
    }, [displayId]);

    if (!streamURL) {
        return <div className="rc-popout-empty">无效的远程副屏地址</div>;
    }
    return (
        <div className="rc-popout-root">
            <div className="rc-popout-actions">
                <button
                    type="button"
                    className="rc-viewport__btn"
                    onClick={() => {
                        if (!document.fullscreenElement) {
                            void document.documentElement.requestFullscreen?.().catch(() => undefined);
                        } else {
                            void document.exitFullscreen?.().catch(() => undefined);
                        }
                    }}
                >
                    {isFs ? '退出全屏' : '全屏'}
                </button>
                <button
                    type="button"
                    className="rc-viewport__btn rc-viewport__btn--close"
                    onClick={() => window.close()}
                >
                    关闭
                </button>
            </div>
            <DesktopBotH264Player
                url={streamURL}
                displayId={displayId || undefined}
                streamWidth={streamWidth}
                silentFallbackMs={8000}
            />
        </div>
    );
}
