import { useEffect } from 'react';
import { DesktopBotH264Player } from '../bots/DesktopBotH264Player';

// Lightweight auxiliary window opened for secondary remote monitors during
// 1:1 multi-screen fullscreen (landscape->landscape, portrait->portrait).
export default function RemoteMonitorPopoutWindow() {
    const params = new URLSearchParams(window.location.search);
    const streamURL = params.get('rc_popout_stream') || '';
    const displayId = params.get('rc_popout_display') || '';
    const streamWidth = Math.max(640, Math.min(3840, Number(params.get('rc_popout_w') || 1920) || 1920));

    useEffect(() => {
        document.title = displayId ? `MaClaw 远程副屏 #${Number(displayId) + 1}` : 'MaClaw 远程副屏';
        const onKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && e.ctrlKey) {
                window.close();
            }
        };
        window.addEventListener('keydown', onKeyDown);
        return () => window.removeEventListener('keydown', onKeyDown);
    }, [displayId]);

    if (!streamURL) {
        return <div className="rc-popout-empty">无效的远程副屏地址</div>;
    }
    return (
        <div className="rc-popout-root">
            <DesktopBotH264Player
                url={streamURL}
                displayId={displayId || undefined}
                streamWidth={streamWidth}
                silentFallbackMs={8000}
            />
        </div>
    );
}
