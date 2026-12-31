import { useCallback, useEffect, useRef, useState } from 'react';
import { WindowFullscreen, WindowIsFullscreen, WindowUnfullscreen } from '../../../wailsjs/runtime';
import { tailText } from '../../i18n/mnTail';
import type { RemoteControlGrant } from './RemoteControlPanel';

type RemoteOpFn = (grantID: string, op: string, body: string) => Promise<string>;

function remoteOpFn(): RemoteOpFn | null {
    const app = (window as unknown as { go?: { main?: { App?: { RemoteControlOp?: RemoteOpFn } } } }).go?.main?.App;
    return typeof app?.RemoteControlOp === 'function' ? app.RemoteControlOp.bind(app) : null;
}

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

function enterOSFullscreen(enteredByUsRef: { current: boolean }): void {
    try {
        if (typeof WindowFullscreen === 'function') {
            if (typeof WindowIsFullscreen === 'function') {
                void Promise.resolve(WindowIsFullscreen()).then((already) => {
                    if (!already) {
                        enteredByUsRef.current = true;
                        WindowFullscreen();
                    }
                }).catch(() => {
                    enteredByUsRef.current = true;
                    WindowFullscreen();
                });
            } else {
                enteredByUsRef.current = true;
                WindowFullscreen();
            }
            return;
        }
    } catch {
        // Fall through to browser Fullscreen API outside Wails.
    }
    try {
        if (!document.fullscreenElement && document.documentElement?.requestFullscreen) {
            enteredByUsRef.current = true;
            void document.documentElement.requestFullscreen().catch(() => {
                enteredByUsRef.current = false;
            });
        }
    } catch {
        // Ignore unsupported fullscreen environments.
    }
}

function exitOSFullscreen(enteredByUsRef: { current: boolean }): void {
    if (!enteredByUsRef.current) return;
    enteredByUsRef.current = false;
    try {
        if (typeof WindowUnfullscreen === 'function') {
            WindowUnfullscreen();
            return;
        }
    } catch {
        // Fall through to browser Fullscreen API.
    }
    try {
        if (document.fullscreenElement && document.exitFullscreen) {
            void document.exitFullscreen().catch(() => undefined);
        }
    } catch {
        // Ignore unsupported fullscreen environments.
    }
}

function mapMouseButton(button: number): string {
    if (button === 2) return 'right';
    if (button === 1) return 'middle';
    return 'left';
}

function normalizedPointInImage(img: HTMLImageElement | null, clientX: number, clientY: number): { x: number; y: number } | null {
    if (!img) return null;
    const rect = img.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    const natW = img.naturalWidth || rect.width;
    const natH = img.naturalHeight || rect.height;
    const scale = Math.min(rect.width / natW, rect.height / natH);
    const drawW = natW * scale;
    const drawH = natH * scale;
    const offsetX = rect.left + (rect.width - drawW) / 2;
    const offsetY = rect.top + (rect.height - drawH) / 2;
    const nx = (clientX - offsetX) / drawW;
    const ny = (clientY - offsetY) / drawH;
    if (nx < 0 || nx > 1 || ny < 0 || ny > 1) return null;
    return { x: nx, y: ny };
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
    const [frameSrc, setFrameSrc] = useState('');
    const [streamError, setStreamError] = useState('');
    const [retryTick, setRetryTick] = useState(0);
    const fullscreenBtnRef = useRef<HTMLButtonElement | null>(null);
    const imgRef = useRef<HTMLImageElement | null>(null);
    const enteredOSFullscreenRef = useRef(false);
    const lastMoveAtRef = useRef(0);
    const pressedButtonsRef = useRef<Set<string>>(new Set());
    const lastPointRef = useRef<{ x: number; y: number }>({ x: 0.5, y: 0.5 });

    const peer = (grant.account || grant.machine_name || grant.machine_id || grant.id).trim();
    const peerSub = grant.account && grant.machine_name && grant.machine_name !== grant.account ? grant.machine_name : '';
    const isOperate = grant.permission === 'operate';
    const modeLabel = isOperate
        ? tailText(lang, 'Full control', '全功能控制')
        : tailText(lang, 'View only', '仅查看');
    const resolvedURL = resolveStreamURL(streamURL, isOperate);

    useEffect(() => {
        fullscreenBtnRef.current?.focus();
    }, []);

    useEffect(() => {
        if (fullscreen) {
            enterOSFullscreen(enteredOSFullscreenRef);
        } else {
            exitOSFullscreen(enteredOSFullscreenRef);
        }
    }, [fullscreen]);

    useEffect(() => {
        return () => {
            exitOSFullscreen(enteredOSFullscreenRef);
        };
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

    // Live frame streaming via RemoteControlOp("desktop_frame") when no direct iframe URL is active.
    useEffect(() => {
        if (resolvedURL) return;
        const op = remoteOpFn();
        if (!op) return;

        let cancelled = false;
        let timer: number | null = null;
        let consecutiveFailures = 0;

        const pullNext = async () => {
            if (cancelled) return;
            try {
                const raw = await op(grant.id, 'desktop_frame', JSON.stringify({ max_width: 1280, quality: 62 }));
                if (cancelled) return;
                const parsed = JSON.parse(raw || '{}') as { jpeg_b64?: string; mime?: string };
                if (parsed.jpeg_b64) {
                    const mime = parsed.mime || 'image/jpeg';
                    setFrameSrc(`data:${mime};base64,${parsed.jpeg_b64}`);
                    setStreamError('');
                    consecutiveFailures = 0;
                    timer = window.setTimeout(() => { void pullNext(); }, 180);
                    return;
                }
                consecutiveFailures += 1;
                if (consecutiveFailures >= 2) {
                    setStreamError(tailText(lang, 'Peer did not return a desktop frame.', '对端未返回桌面画面。'));
                }
            } catch (err) {
                if (cancelled) return;
                consecutiveFailures += 1;
                const msg = err instanceof Error ? err.message : typeof err === 'string' ? err : '';
                setStreamError(msg.trim() || tailText(lang, 'Failed to fetch remote desktop frame.', '获取对端远程桌面画面失败。'));
                if (consecutiveFailures >= 3) {
                    return;
                }
            }
            if (!cancelled) {
                timer = window.setTimeout(() => { void pullNext(); }, 1200);
            }
        };

        setStreamError('');
        void pullNext();

        return () => {
            cancelled = true;
            if (timer !== null) {
                window.clearTimeout(timer);
            }
        };
    }, [grant.id, resolvedURL, lang, retryTick]);

    const sendInput = useCallback((payload: Record<string, unknown>) => {
        if (!isOperate || resolvedURL) return;
        const op = remoteOpFn();
        if (!op) return;
        void op(grant.id, 'desktop_input', JSON.stringify(payload)).catch(() => undefined);
    }, [grant.id, isOperate, resolvedURL]);

    const handleMouseDown = (e: React.MouseEvent<HTMLImageElement>) => {
        if (!isOperate) return;
        const pt = normalizedPointInImage(imgRef.current, e.clientX, e.clientY);
        if (!pt) return;
        e.currentTarget.focus();
        const btn = mapMouseButton(e.button);
        pressedButtonsRef.current.add(btn);
        lastPointRef.current = pt;
        sendInput({ kind: 'down', x: pt.x, y: pt.y, button: btn });
    };

    const handleMouseUp = (e: React.MouseEvent<HTMLImageElement>) => {
        if (!isOperate) return;
        const btn = mapMouseButton(e.button);
        const pt = normalizedPointInImage(imgRef.current, e.clientX, e.clientY) ?? (pressedButtonsRef.current.has(btn) ? lastPointRef.current : null);
        if (!pt) return;
        pressedButtonsRef.current.delete(btn);
        lastPointRef.current = pt;
        sendInput({ kind: 'up', x: pt.x, y: pt.y, button: btn });
    };

    const handleMouseLeave = () => {
        if (!isOperate || pressedButtonsRef.current.size === 0) return;
        const pt = lastPointRef.current;
        for (const btn of pressedButtonsRef.current) {
            sendInput({ kind: 'up', x: pt.x, y: pt.y, button: btn });
        }
        pressedButtonsRef.current.clear();
    };

    const handleDoubleClick = (e: React.MouseEvent<HTMLImageElement>) => {
        if (!isOperate) return;
        const pt = normalizedPointInImage(imgRef.current, e.clientX, e.clientY);
        if (!pt) return;
        sendInput({ kind: 'dblclick', x: pt.x, y: pt.y, button: 'left' });
    };

    const handleMouseMove = (e: React.MouseEvent<HTMLImageElement>) => {
        if (!isOperate) return;
        const now = Date.now();
        if (now - lastMoveAtRef.current < 120) return;
        lastMoveAtRef.current = now;
        const pt = normalizedPointInImage(imgRef.current, e.clientX, e.clientY);
        if (!pt) return;
        lastPointRef.current = pt;
        sendInput({ kind: 'move', x: pt.x, y: pt.y });
    };

    const handleWheel = (e: React.WheelEvent<HTMLImageElement>) => {
        if (!isOperate) return;
        const pt = normalizedPointInImage(imgRef.current, e.clientX, e.clientY);
        if (!pt) return;
        sendInput({ kind: 'wheel', x: pt.x, y: pt.y, delta_y: e.deltaY });
    };

    const handleKeyDown = (e: React.KeyboardEvent<HTMLImageElement>) => {
        if (!isOperate) return;
        if (e.key === 'Escape' && fullscreen) return;
        e.preventDefault();
        sendInput({ kind: 'keydown', code: e.code, key: e.key });
    };

    const handleKeyUp = (e: React.KeyboardEvent<HTMLImageElement>) => {
        if (!isOperate) return;
        if (e.key === 'Escape' && fullscreen) return;
        e.preventDefault();
        sendInput({ kind: 'keyup', code: e.code, key: e.key });
    };

    const isReady = Boolean(resolvedURL || frameSrc);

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
                        <span className="rc-viewport__live-dot" data-ready={isReady ? 'true' : 'false'} aria-hidden="true" />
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
                    ) : frameSrc ? (
                        <img
                            ref={imgRef}
                            src={frameSrc}
                            alt={`remote-${peer}`}
                            className="rc-viewport__img"
                            data-testid="remote-desktop-frame"
                            tabIndex={0}
                            draggable={false}
                            onContextMenu={(e) => { if (isOperate) e.preventDefault(); }}
                            onMouseDown={handleMouseDown}
                            onMouseUp={handleMouseUp}
                            onMouseLeave={handleMouseLeave}
                            onDoubleClick={handleDoubleClick}
                            onMouseMove={handleMouseMove}
                            onWheel={handleWheel}
                            onKeyDown={handleKeyDown}
                            onKeyUp={handleKeyUp}
                        />
                    ) : streamError ? (
                        <div className="rc-viewport__waiting" data-testid="remote-desktop-error">
                            <p className="rc-viewport__waiting-title">
                                {tailText(lang, 'Unable to load remote desktop stream', '无法获取远程桌面画面')}
                            </p>
                            <p className="rc-viewport__waiting-sub">{streamError}</p>
                            <button
                                type="button"
                                className="rc-viewport__btn"
                                onClick={() => setRetryTick((n) => n + 1)}
                            >
                                {tailText(lang, 'Retry', '重试')}
                            </button>
                        </div>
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
