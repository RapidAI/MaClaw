import { useCallback, useEffect, useRef, useState } from 'react';
import { WindowFullscreen, WindowIsFullscreen, WindowUnfullscreen } from '../../../wailsjs/runtime';
import { tailText } from '../../i18n/mnTail';
import { DesktopBotH264Player, type RemoteMonitorInfo } from '../bots/DesktopBotH264Player';
import { planMultiScreenFullscreen, type HostScreenRect } from './remoteMonitorPairing';
import type { RemoteControlGrant } from './RemoteControlPanel';

type RemoteOpFn = (grantID: string, op: string, body: string) => Promise<string>;

type TilePatch = {
    x: number;
    y: number;
    w: number;
    h: number;
    mime?: string;
    data_b64?: string;
};

type FrameResponse = {
    seq?: number;
    width?: number;
    height?: number;
    full?: boolean;
    unchanged?: boolean;
    tiles?: TilePatch[];
    jpeg_b64?: string;
    mime?: string;
    display_id?: string;
    monitors?: RemoteMonitorInfo[];
};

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

function normalizedPointInSurface(el: HTMLElement | null, natW: number, natH: number, clientX: number, clientY: number): { x: number; y: number } | null {
    if (!el) return null;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    const nw = natW > 0 ? natW : rect.width;
    const nh = natH > 0 ? natH : rect.height;
    const scale = Math.min(rect.width / nw, rect.height / nh);
    const drawW = nw * scale;
    const drawH = nh * scale;
    const offsetX = rect.left + (rect.width - drawW) / 2;
    const offsetY = rect.top + (rect.height - drawH) / 2;
    const nx = (clientX - offsetX) / drawW;
    const ny = (clientY - offsetY) / drawH;
    if (nx < 0 || nx > 1 || ny < 0 || ny > 1) return null;
    return { x: nx, y: ny };
}

type QualityPreset = 'smooth' | 'hd' | 'ultra' | '4k';

const QUALITY_PRESETS: Record<QualityPreset, { maxWidth: number; quality: number }> = {
    smooth: { maxWidth: 1280, quality: 68 },
    hd: { maxWidth: 1920, quality: 82 },
    ultra: { maxWidth: 2560, quality: 92 },
    '4k': { maxWidth: 3840, quality: 94 },
};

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
    const [fsBarOpen, setFsBarOpen] = useState(false);
    const [audioEnabled, setAudioEnabled] = useState(false);
    const [qualityPreset, setQualityPreset] = useState<QualityPreset>('hd');
    const [h264URL, setH264URL] = useState('');
    const [h264Ready, setH264Ready] = useState(false);
    const [h264Disabled, setH264Disabled] = useState(false);
    const [transportBadge, setTransportBadge] = useState('');
    const [streamStats, setStreamStats] = useState<{ fps: number; rttMs?: number; transport: 'webrtc' | 'ws'; width?: number; height?: number } | null>(null);
    const [monitors, setMonitors] = useState<RemoteMonitorInfo[]>([]);
    const [selectedDisplayId, setSelectedDisplayId] = useState('');
    const selectedDisplayIdRef = useRef('');
    selectedDisplayIdRef.current = selectedDisplayId;
    const [sideBySide, setSideBySide] = useState(false);
    const popoutWinsRef = useRef<Window[]>([]);
    const h264CandidatesRef = useRef<string[]>([]);
    const h264IdxRef = useRef(0);
    const [frameSrc, setFrameSrc] = useState('');
    const [hasTileFrame, setHasTileFrame] = useState(false);
    const [streamError, setStreamError] = useState('');
    const [retryTick, setRetryTick] = useState(0);
    const fullscreenBtnRef = useRef<HTMLButtonElement | null>(null);
    const fsRevealBtnRef = useRef<HTMLButtonElement | null>(null);
    const fsHideBtnRef = useRef<HTMLButtonElement | null>(null);
    const fsBarRef = useRef<HTMLDivElement | null>(null);
    const fsHideTimerRef = useRef<number | null>(null);
    const imgRef = useRef<HTMLImageElement | null>(null);
    const canvasRef = useRef<HTMLCanvasElement | null>(null);
    const surfaceSizeRef = useRef<{ w: number; h: number }>({ w: 0, h: 0 });
    const enteredOSFullscreenRef = useRef(false);
    const prevFullscreenRef = useRef(false);
    const lastMoveAtRef = useRef(0);
    const lastAudioSeqRef = useRef(0);
    const lastFrameSeqRef = useRef(0);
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

    const clearFsHideTimer = useCallback(() => {
        if (fsHideTimerRef.current !== null) {
            window.clearTimeout(fsHideTimerRef.current);
            fsHideTimerRef.current = null;
        }
    }, []);

    const scheduleFsHide = useCallback(() => {
        clearFsHideTimer();
        fsHideTimerRef.current = window.setTimeout(() => {
            fsHideTimerRef.current = null;
            const active = document.activeElement;
            if (active && fsBarRef.current?.contains(active) && active !== document.body) {
                return;
            }
            setFsBarOpen(false);
        }, 450);
    }, [clearFsHideTimer]);

    useEffect(() => {
        if (!fullscreen || !fsBarOpen) {
            clearFsHideTimer();
        }
    }, [fullscreen, fsBarOpen, clearFsHideTimer]);

    useEffect(() => {
        return () => {
            clearFsHideTimer();
        };
    }, [clearFsHideTimer]);

    const closePopoutScreens = useCallback(() => {
        for (const w of popoutWinsRef.current) {
            try { if (w && !w.closed) w.close(); } catch { /* ignore */ }
        }
        popoutWinsRef.current = [];
    }, []);

    // Open secondary remote monitors as separate windows mapped 1:1 to host physical
    // screens, prioritizing orientation match (portrait->portrait, landscape->landscape)
    // and falling back to cross-orientation only when no same-orientation screen exists.
    const openSecondaryMonitorWindows = useCallback(async () => {
        if (!h264URL || monitors.length <= 1) return;
        closePopoutScreens();

        let hostScreens: HostScreenRect[] = [];
        try {
            const winWithDetails = window as unknown as {
                getScreenDetails?: () => Promise<{
                    screens: Array<{ availLeft: number; availTop: number; availWidth: number; availHeight: number }>;
                    currentScreen?: { availLeft: number; availTop: number };
                }>;
            };
            if (typeof winWithDetails.getScreenDetails === 'function') {
                const details = await winWithDetails.getScreenDetails();
                if (Array.isArray(details?.screens) && details.screens.length > 0) {
                    const cur = details.currentScreen;
                    hostScreens = details.screens.map((s) => ({
                        availLeft: s.availLeft,
                        availTop: s.availTop,
                        availWidth: s.availWidth,
                        availHeight: s.availHeight,
                        isCurrent: Boolean(cur && s.availLeft === cur.availLeft && s.availTop === cur.availTop),
                    }));
                }
            }
        } catch {
            // Fall back to current window screen geometry when Window Management API is unavailable.
        }
        if (hostScreens.length === 0 && typeof window.screen !== 'undefined') {
            hostScreens = [{
                availLeft: (window.screen as unknown as { availLeft?: number }).availLeft ?? 0,
                availTop: (window.screen as unknown as { availTop?: number }).availTop ?? 0,
                availWidth: window.screen.availWidth || window.innerWidth,
                availHeight: window.screen.availHeight || window.innerHeight,
                isCurrent: true,
            }];
        }

        const plan = planMultiScreenFullscreen(monitors, hostScreens, selectedDisplayIdRef.current || undefined);
        if (!plan) return;
        if (plan.mainMonitor.id && plan.mainMonitor.id !== selectedDisplayIdRef.current) {
            setSelectedDisplayId(plan.mainMonitor.id);
        }

        plan.popouts.forEach(({ monitor: mon, hostScreen }, idx) => {
            try {
                const u = new URL(h264URL, window.location.href);
                u.searchParams.set('display_id', mon.id);
                if (!u.searchParams.get('session_id')) {
                    u.searchParams.set('session_id', `guiapp-${grant.id}`);
                }
                const popURL = new URL(window.location.href);
                popURL.search = '';
                popURL.hash = '';
                popURL.searchParams.set('rc_popout_stream', u.toString());
                popURL.searchParams.set('rc_popout_display', mon.id);
                popURL.searchParams.set('rc_popout_w', String(QUALITY_PRESETS[qualityPreset].maxWidth));
                const isPortrait = mon.height > mon.width;
                const w = hostScreen ? hostScreen.availWidth : (isPortrait ? 720 : 1280);
                const h = hostScreen ? hostScreen.availHeight : (isPortrait ? 1180 : 760);
                const left = hostScreen ? hostScreen.availLeft : (window.screenX + 60 + idx * 40);
                const top = hostScreen ? hostScreen.availTop : (window.screenY + 60 + idx * 40);
                const features = `popup=yes,left=${left},top=${top},width=${w},height=${h}`;
                const win = window.open(popURL.toString(), `maclaw-rc-mon-${grant.id}-${mon.id}`, features);
                if (win) popoutWinsRef.current.push(win);
            } catch {
                // Ignore popup blocker errors.
            }
        });
    }, [closePopoutScreens, grant.id, h264URL, monitors, qualityPreset]);

    useEffect(() => {
        const wasFullscreen = prevFullscreenRef.current;
        prevFullscreenRef.current = fullscreen;
        if (fullscreen) {
            enterOSFullscreen(enteredOSFullscreenRef);
            fsRevealBtnRef.current?.focus();
            // Only spawn secondary popouts on the transition into fullscreen (avoid
            // re-spawning when plan.mainMonitor updates selectedDisplayId).
            if (!wasFullscreen && sideBySide && monitors.length > 1 && h264URL) {
                void openSecondaryMonitorWindows();
            }
        } else {
            exitOSFullscreen(enteredOSFullscreenRef);
            closePopoutScreens();
            if (wasFullscreen) {
                fullscreenBtnRef.current?.focus();
            }
        }
    }, [fullscreen, sideBySide, monitors.length, h264URL, openSecondaryMonitorWindows, closePopoutScreens]);

    useEffect(() => {
        return () => {
            closePopoutScreens();
            exitOSFullscreen(enteredOSFullscreenRef);
        };
    }, [closePopoutScreens]);

    // Explicitly acquire/release the human takeover lease on the controlled desktop
    // so MBot input is paused while a human is driving and resumes immediately on close.
    useEffect(() => {
        if (!isOperate || resolvedURL) return;
        const op = remoteOpFn();
        if (!op) return;
        const sessionID = `guiapp-${grant.id}`;
        void op(grant.id, 'desktop_lease', JSON.stringify({ action: 'acquire', session_id: sessionID })).catch(() => undefined);
        return () => {
            void op(grant.id, 'desktop_lease', JSON.stringify({ action: 'release', session_id: sessionID })).catch(() => undefined);
        };
    }, [grant.id, isOperate, resolvedURL]);

    useEffect(() => {
        const onKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && fullscreen) {
                e.preventDefault();
                setFsBarOpen(false);
                setFullscreen(false);
            }
        };
        window.addEventListener('keydown', onKeyDown);
        return () => window.removeEventListener('keydown', onKeyDown);
    }, [fullscreen]);

    // Reset H.264 probe state when switching to a different remote grant.
    useEffect(() => {
        h264CandidatesRef.current = [];
        h264IdxRef.current = 0;
        setH264URL('');
        setH264Ready(false);
        setH264Disabled(false);
        setTransportBadge('');
    }, [grant.id]);

    // Probe relay route (private_relay -> public_relay -> hub_builtin) and direct
    // LAN H.264 stream capability. Falls back cleanly to dirty-tile JPEG if unavailable.
    useEffect(() => {
        if (resolvedURL || h264Disabled) return;
        const app = (window as unknown as {
            go?: {
                main?: {
                    App?: {
                        StartRDPRelaySession?: (grantID: string) => Promise<{ ok?: boolean; local_url?: string; mode?: string; relay_name?: string; fallback_from?: string }>;
                        CloseRDPRelaySession?: (grantID: string) => Promise<void>;
                    };
                };
            };
        }).go?.main?.App;
        const op = remoteOpFn();
        let cancelled = false;

        const probeDirectLAN = async () => {
            if (!op) return false;
            try {
                const raw = await op(grant.id, 'desktop_h264_stream', '{}');
                if (cancelled) return true;
                const parsed = JSON.parse(raw || '{}') as { available?: boolean; url?: string; direct_urls?: string[] };
                if (!parsed.available) return false;
                const rawList = Array.isArray(parsed.direct_urls) && parsed.direct_urls.length > 0
                    ? parsed.direct_urls
                    : (parsed.url ? [parsed.url] : []);
                const candidates = rawList
                    .map((item) => {
                        const resolved = resolveStreamURL(item, isOperate);
                        if (!resolved) return '';
                        try {
                            const u = new URL(resolved);
                            u.searchParams.set('session_id', `guiapp-${grant.id}`);
                            return u.toString();
                        } catch {
                            return resolved;
                        }
                    })
                    .filter((u) => u && !u.includes('127.0.0.1') && !u.includes('localhost'));
                if (candidates.length > 0) {
                    h264CandidatesRef.current = candidates;
                    h264IdxRef.current = 0;
                    setH264URL(candidates[0]);
                    setTransportBadge(tailText(lang, 'LAN Direct', '局域网直连'));
                    return true;
                }
            } catch {
                // ignore and fall through to relay
            }
            return false;
        };

        void (async () => {
            if (app?.StartRDPRelaySession) {
                try {
                    const relayRes = await app.StartRDPRelaySession(grant.id);
                    if (cancelled) return;
                    if (relayRes?.ok && relayRes.local_url) {
                        h264CandidatesRef.current = [relayRes.local_url];
                        h264IdxRef.current = 0;
                        const label = relayRes.mode === 'private_relay'
                            ? tailText(lang, `Private Relay${relayRes.relay_name ? ` · ${relayRes.relay_name}` : ''}`, `私有中继${relayRes.relay_name ? ` · ${relayRes.relay_name}` : ''}`)
                            : relayRes.mode === 'public_relay'
                                ? tailText(lang, `Public Relay${relayRes.relay_name ? ` · ${relayRes.relay_name}` : ''}`, `公有中继${relayRes.relay_name ? ` · ${relayRes.relay_name}` : ''}`)
                                : tailText(lang, 'Hub Default Relay', 'Hub 默认通道');
                        setTransportBadge(
                            relayRes.fallback_from
                                ? `${label} (${tailText(lang, 'fallback', '已降级')})`
                                : label,
                        );
                        setH264URL(relayRes.local_url);
                        return;
                    }
                } catch {
                    // Fall through to direct LAN probe or dirty-tile fallback.
                }
            }
            await probeDirectLAN();
        })();

        return () => {
            cancelled = true;
            if (app?.CloseRDPRelaySession) {
                void app.CloseRDPRelaySession(grant.id).catch(() => undefined);
            }
        };
    }, [grant.id, resolvedURL, isOperate, h264Disabled]);

    // Incremental dirty-tile streaming via RemoteControlOp("desktop_frame") with
    // seamless fallback to legacy full-frame JPEG when talking to an older peer.
    useEffect(() => {
        if (resolvedURL || h264URL) return;
        const op = remoteOpFn();
        if (!op) return;

        let cancelled = false;
        let timer: number | null = null;
        let consecutiveFailures = 0;
        lastFrameSeqRef.current = 0;

        const paintTiles = (width: number, height: number, tiles: TilePatch[], attemptsLeft = 5) => {
            const canvas = canvasRef.current;
            if (!canvas) {
                if (!cancelled && attemptsLeft > 0) {
                    window.requestAnimationFrame(() => paintTiles(width, height, tiles, attemptsLeft - 1));
                }
                return;
            }
            if (width <= 0 || height <= 0) return;
            if (canvas.width !== width || canvas.height !== height) {
                canvas.width = width;
                canvas.height = height;
            }
            surfaceSizeRef.current = { w: width, h: height };
            const ctx = canvas.getContext('2d');
            if (!ctx) return;
            for (const tile of tiles) {
                if (!tile.data_b64) continue;
                const mime = tile.mime || 'image/jpeg';
                const img = new Image();
                img.onload = () => {
                    if (!cancelled) {
                        ctx.drawImage(img, tile.x, tile.y, tile.w, tile.h);
                    }
                };
                img.src = `data:${mime};base64,${tile.data_b64}`;
            }
        };

        const pullNext = async () => {
            if (cancelled) return;
            try {
                const preset = QUALITY_PRESETS[qualityPreset];
                const reqObj: Record<string, unknown> = {
                    max_width: preset.maxWidth,
                    quality: preset.quality,
                    // In operate mode the controller displays its own 0ms native OS cursor
                    // (no fake cursor burned into the frame, zero double cursors).
                    show_cursor: !isOperate,
                };
                const isPrimaryDisplay = !selectedDisplayId || selectedDisplayId === '0' || selectedDisplayId === 'primary';
                if (!isPrimaryDisplay) {
                    reqObj.display_id = selectedDisplayId;
                } else {
                    reqObj.mode = 'tiles';
                    reqObj.since_seq = lastFrameSeqRef.current;
                }
                const reqBody = JSON.stringify(reqObj);
                const raw = await op(grant.id, 'desktop_frame', reqBody);
                if (cancelled) return;
                const parsed = JSON.parse(raw || '{}') as FrameResponse;
                if (Array.isArray(parsed.monitors) && parsed.monitors.length > 0) {
                    const nextMons = parsed.monitors;
                    setMonitors((prev) => {
                        if (
                            prev.length === nextMons.length &&
                            prev.every((m, idx) => {
                                const n = nextMons[idx];
                                return m.id === n.id && m.width === n.width && m.height === n.height && m.primary === n.primary;
                            })
                        ) {
                            return prev;
                        }
                        return nextMons;
                    });
                }

                // New incremental dirty-tile response
                if (parsed.unchanged === true) {
                    if (typeof parsed.seq === 'number' && parsed.seq > 0) {
                        lastFrameSeqRef.current = parsed.seq;
                    }
                    setStreamError('');
                    consecutiveFailures = 0;
                    timer = window.setTimeout(() => { void pullNext(); }, 120);
                    return;
                }
                if (Array.isArray(parsed.tiles) && parsed.tiles.length > 0 && parsed.width && parsed.height) {
                    if (typeof parsed.seq === 'number' && parsed.seq > 0) {
                        lastFrameSeqRef.current = parsed.seq;
                    }
                    setHasTileFrame(true);
                    setFrameSrc('');
                    setStreamError('');
                    consecutiveFailures = 0;
                    // Paint on next tick once canvas ref is guaranteed mounted.
                    window.requestAnimationFrame(() => paintTiles(parsed.width!, parsed.height!, parsed.tiles!));
                    timer = window.setTimeout(() => { void pullNext(); }, 140);
                    return;
                }

                // Legacy full-frame JPEG/PNG fallback
                if (parsed.jpeg_b64) {
                    const mime = parsed.mime || 'image/jpeg';
                    setHasTileFrame(false);
                    setFrameSrc(`data:${mime};base64,${parsed.jpeg_b64}`);
                    if (parsed.width && parsed.height) {
                        surfaceSizeRef.current = { w: parsed.width, h: parsed.height };
                    }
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
    }, [grant.id, resolvedURL, h264URL, lang, retryTick, qualityPreset, isOperate, selectedDisplayId]);

    // Optional remote audio polling via RemoteControlOp("desktop_audio") when user unmutes.
    // Queues WAV chunks sequentially (capped at 3 to bound latency) so jitter never clips playback.
    // Skip when MRDP/3 binary stream is active: DesktopBotH264Player already plays live 20ms Opus.
    const isMRDP3Active = h264URL.includes('/mrdp3/stream') || h264URL.includes('proto=mrdp3');
    useEffect(() => {
        if (!audioEnabled || resolvedURL || isMRDP3Active) return;
        const op = remoteOpFn();
        if (!op) return;
        let cancelled = false;
        let timer: number | null = null;
        let activeAudio: HTMLAudioElement | null = null;
        const queue: string[] = [];

        const playNext = () => {
            if (cancelled || activeAudio || queue.length === 0) return;
            const src = queue.shift()!;
            const el = new Audio(src);
            activeAudio = el;
            const finish = () => {
                if (activeAudio === el) {
                    activeAudio = null;
                }
                if (!cancelled) playNext();
            };
            el.addEventListener('ended', finish, { once: true });
            el.addEventListener('error', finish, { once: true });
            const played = el.play();
            if (played && typeof played.catch === 'function') {
                played.catch(finish);
            }
        };

        const pullAudio = async () => {
            if (cancelled) return;
            try {
                const raw = await op(grant.id, 'desktop_audio', '{}');
                if (cancelled) return;
                const parsed = JSON.parse(raw || '{}') as { seq?: number; wav_b64?: string; mime?: string };
                const seq = typeof parsed.seq === 'number' ? parsed.seq : 0;
                if (parsed.wav_b64 && seq !== lastAudioSeqRef.current) {
                    lastAudioSeqRef.current = seq;
                    const mime = parsed.mime || 'audio/wav';
                    if (queue.length >= 3) {
                        queue.shift();
                    }
                    queue.push(`data:${mime};base64,${parsed.wav_b64}`);
                    playNext();
                }
            } catch {
                // Silent when peer has no audio stream yet.
            }
            if (!cancelled) {
                timer = window.setTimeout(() => { void pullAudio(); }, 400);
            }
        };

        void pullAudio();
        return () => {
            cancelled = true;
            queue.length = 0;
            if (timer !== null) window.clearTimeout(timer);
            if (activeAudio) {
                activeAudio.pause();
                activeAudio.removeAttribute('src');
                activeAudio = null;
            }
        };
    }, [audioEnabled, grant.id, resolvedURL, isMRDP3Active]);

    const sendInput = useCallback((payload: Record<string, unknown>) => {
        if (!isOperate || resolvedURL) return;
        const op = remoteOpFn();
        if (!op) return;
        const body = selectedDisplayId ? { ...payload, display_id: selectedDisplayId } : payload;
        void op(grant.id, 'desktop_input', JSON.stringify(body)).catch(() => undefined);
    }, [grant.id, isOperate, resolvedURL, selectedDisplayId]);

    const pointFromEvent = (el: HTMLElement | null, clientX: number, clientY: number) => {
        const img = imgRef.current;
        const nw = hasTileFrame ? surfaceSizeRef.current.w : (img?.naturalWidth || surfaceSizeRef.current.w);
        const nh = hasTileFrame ? surfaceSizeRef.current.h : (img?.naturalHeight || surfaceSizeRef.current.h);
        return normalizedPointInSurface(el, nw, nh, clientX, clientY);
    };

    const handleMouseDown = (e: React.MouseEvent<HTMLElement>) => {
        if (!isOperate) return;
        const pt = pointFromEvent(e.currentTarget, e.clientX, e.clientY);
        if (!pt) return;
        e.currentTarget.focus();
        const btn = mapMouseButton(e.button);
        pressedButtonsRef.current.add(btn);
        lastPointRef.current = pt;
        sendInput({ kind: 'down', x: pt.x, y: pt.y, button: btn });
    };

    const handleMouseUp = (e: React.MouseEvent<HTMLElement>) => {
        if (!isOperate) return;
        const btn = mapMouseButton(e.button);
        const pt = pointFromEvent(e.currentTarget, e.clientX, e.clientY) ?? (pressedButtonsRef.current.has(btn) ? lastPointRef.current : null);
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

    // Release any held fallback-canvas mouse button if the window loses focus (e.g. Alt+Tab).
    useEffect(() => {
        if (!isOperate || resolvedURL || h264URL) return;
        const onBlur = () => {
            if (pressedButtonsRef.current.size === 0) return;
            const pt = lastPointRef.current;
            for (const btn of pressedButtonsRef.current) {
                sendInput({ kind: 'up', x: pt.x, y: pt.y, button: btn });
            }
            pressedButtonsRef.current.clear();
        };
        window.addEventListener('blur', onBlur);
        return () => window.removeEventListener('blur', onBlur);
    }, [isOperate, resolvedURL, h264URL, sendInput]);

    const handleMouseMove = (e: React.MouseEvent<HTMLElement>) => {
        if (!isOperate) return;
        const now = Date.now();
        if (now - lastMoveAtRef.current < 50) return;
        lastMoveAtRef.current = now;
        const pt = pointFromEvent(e.currentTarget, e.clientX, e.clientY);
        if (!pt) return;
        lastPointRef.current = pt;
        sendInput({ kind: 'move', x: pt.x, y: pt.y });
    };

    const handleWheel = (e: React.WheelEvent<HTMLElement>) => {
        if (!isOperate) return;
        const pt = pointFromEvent(e.currentTarget, e.clientX, e.clientY);
        if (!pt) return;
        sendInput({ kind: 'wheel', x: pt.x, y: pt.y, delta_y: e.deltaY });
    };

    const handleKeyDown = (e: React.KeyboardEvent<HTMLElement>) => {
        if (!isOperate) return;
        if (e.key === 'Escape' && fullscreen) return;
        e.preventDefault();
        sendInput({ kind: 'keydown', code: e.code, key: e.key });
    };

    const handleKeyUp = (e: React.KeyboardEvent<HTMLElement>) => {
        if (!isOperate) return;
        if (e.key === 'Escape' && fullscreen) return;
        e.preventDefault();
        sendInput({ kind: 'keyup', code: e.code, key: e.key });
    };

    const isReady = Boolean(resolvedURL || h264Ready || frameSrc || hasTileFrame);

    return (
        <>
            {!fullscreen ? <div className="rc-viewport-backdrop" aria-hidden="true" /> : null}
            <div
                className="rc-viewport"
                data-testid="remote-desktop-viewport"
                data-fullscreen={fullscreen ? 'true' : 'false'}
                data-fs-bar-open={fullscreen && fsBarOpen ? 'true' : 'false'}
                data-mode={grant.permission}
                role="dialog"
                aria-modal="true"
                aria-label={tailText(lang, `Remote desktop: ${peer}`, `远程桌面：${peer}`)}
            >
                <div
                    ref={fsBarRef}
                    className="rc-viewport__bar"
                    aria-hidden={fullscreen && !fsBarOpen ? true : undefined}
                    onMouseEnter={() => {
                        if (fullscreen) clearFsHideTimer();
                    }}
                    onMouseLeave={() => {
                        if (fullscreen && fsBarOpen) scheduleFsHide();
                    }}
                >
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
                        {transportBadge ? (
                            <span
                                className="rc-viewport__mode-badge"
                                data-testid="remote-desktop-transport-badge"
                                title={transportBadge}
                            >
                                {transportBadge}
                            </span>
                        ) : null}
                        {streamStats ? (
                            <span
                                className="rc-viewport__mode-badge"
                                data-testid="remote-desktop-stats-badge"
                                title={streamStats.width && streamStats.height ? `${streamStats.width}×${streamStats.height}` : undefined}
                            >
                                {`${streamStats.fps} fps`}
                                {typeof streamStats.rttMs === 'number' ? ` · ${streamStats.rttMs} ms` : ''}
                                {streamStats.transport === 'webrtc' ? ' · UDP' : ''}
                            </span>
                        ) : null}
                    </div>
                    <div className="rc-viewport__controls">
                        {!resolvedURL ? (
                            <>
                                {monitors.length > 1 ? (
                                    <>
                                        <button
                                            type="button"
                                            className="rc-viewport__btn"
                                            data-testid="remote-desktop-monitor-toggle"
                                            title={tailText(lang, 'Switch remote display', '切换被控端屏幕')}
                                            onClick={() => {
                                                setSideBySide(false);
                                                const idx = monitors.findIndex((m) => m.id === selectedDisplayId);
                                                const next = monitors[((idx < 0 ? 0 : idx) + 1) % monitors.length];
                                                if (next) setSelectedDisplayId(next.id);
                                            }}
                                        >
                                            {(() => {
                                                const idx = monitors.findIndex((m) => m.id === selectedDisplayId);
                                                const active = monitors[idx < 0 ? 0 : idx];
                                                const n = (idx < 0 ? 0 : idx) + 1;
                                                const orient = active && active.height > active.width ? tailText(lang, ' V', ' 竖') : '';
                                                return tailText(lang, `Disp ${n}/${monitors.length}${orient}`, `屏${n}/${monitors.length}${orient}`);
                                            })()}
                                        </button>
                                        {h264URL ? (
                                            <button
                                                type="button"
                                                className="rc-viewport__btn"
                                                data-testid="remote-desktop-multiview-toggle"
                                                aria-pressed={sideBySide}
                                                title={tailText(lang, 'Show all remote monitors side-by-side (fullscreen maps 1:1 to host screens)', '同屏显示多块屏幕（全屏时自动一一对应到主控多屏）')}
                                                onClick={() => setSideBySide((prev) => !prev)}
                                            >
                                                {sideBySide
                                                    ? tailText(lang, 'Single', '单屏')
                                                    : tailText(lang, 'All screens', '同屏多显')}
                                            </button>
                                        ) : null}
                                    </>
                                ) : null}
                                <button
                                    type="button"
                                    className="rc-viewport__btn"
                                    data-testid="remote-desktop-quality-toggle"
                                    title={tailText(lang, 'Switch image quality', '切换画面清晰度')}
                                    onClick={() => setQualityPreset((prev) => (prev === 'hd' ? 'ultra' : prev === 'ultra' ? '4k' : prev === '4k' ? 'smooth' : 'hd'))}
                                >
                                    {qualityPreset === '4k'
                                        ? '4K'
                                        : qualityPreset === 'ultra'
                                            ? tailText(lang, 'Ultra', '原画')
                                            : qualityPreset === 'hd'
                                                ? tailText(lang, 'HD', '高清')
                                                : tailText(lang, 'Smooth', '流畅')}
                                </button>
                                <button
                                    type="button"
                                    className="rc-viewport__btn"
                                    data-testid="remote-desktop-audio-toggle"
                                    aria-pressed={audioEnabled}
                                    onClick={() => setAudioEnabled((prev) => !prev)}
                                >
                                    {audioEnabled
                                        ? tailText(lang, 'Mute', '静音')
                                        : tailText(lang, 'Sound', '声音')}
                                </button>
                            </>
                        ) : null}
                        <button
                            ref={fullscreenBtnRef}
                            type="button"
                            className="rc-viewport__btn"
                            data-testid="remote-desktop-fullscreen-toggle"
                            title={fullscreen ? tailText(lang, 'Press Esc to restore window', '按 Esc 退出全屏') : undefined}
                            onClick={() => {
                                setFsBarOpen(false);
                                setFullscreen((prev) => !prev);
                            }}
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
                        {fullscreen ? (
                            <button
                                ref={fsHideBtnRef}
                                type="button"
                                className="rc-viewport__btn rc-viewport__btn--icon"
                                data-testid="remote-desktop-fs-hide"
                                title={tailText(lang, 'Hide toolbar', '隐藏操作条')}
                                aria-label={tailText(lang, 'Hide toolbar', '隐藏操作条')}
                                onClick={() => {
                                    clearFsHideTimer();
                                    setFsBarOpen(false);
                                    window.requestAnimationFrame(() => fsRevealBtnRef.current?.focus());
                                }}
                            >
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="m18 15-6-6-6 6" />
                                </svg>
                            </button>
                        ) : null}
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
                {fullscreen && !fsBarOpen ? (
                    <>
                        <div
                            className="rc-viewport__fs-hotzone"
                            data-testid="remote-desktop-fs-hotzone"
                            aria-hidden="true"
                            onMouseEnter={() => {
                                clearFsHideTimer();
                                setFsBarOpen(true);
                            }}
                        />
                        <button
                            ref={fsRevealBtnRef}
                            type="button"
                            className="rc-viewport__fs-handle"
                            data-testid="remote-desktop-fs-reveal"
                            title={tailText(lang, 'Show toolbar', '显示操作条')}
                            aria-label={tailText(lang, 'Show toolbar', '显示操作条')}
                            onClick={(e) => {
                                clearFsHideTimer();
                                setFsBarOpen(true);
                                // Only move focus into the bar for keyboard activation (detail === 0)
                                // so mouse clicks don't pin focus inside the bar and defeat auto-hide.
                                if (e.detail === 0) {
                                    window.requestAnimationFrame(() => fsHideBtnRef.current?.focus());
                                }
                            }}
                        >
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <path d="m6 9 6 6 6-6" />
                            </svg>
                        </button>
                    </>
                ) : null}
                <div className="rc-viewport__stage">
                    {resolvedURL ? (
                        <iframe
                            title={`remote-${peer}`}
                            src={resolvedURL}
                            allow="clipboard-read; clipboard-write; fullscreen"
                            className="rc-viewport__frame"
                        />
                    ) : h264URL && sideBySide && monitors.length > 1 && !fullscreen ? (
                        <div className="rc-viewport__multistage" data-testid="remote-desktop-multistage">
                            {monitors.map((mon) => {
                                const monURL = (() => {
                                    try {
                                        const u = new URL(h264URL, window.location.href);
                                        u.searchParams.set('display_id', mon.id);
                                        if (!u.searchParams.get('session_id')) {
                                            u.searchParams.set('session_id', `guiapp-${grant.id}`);
                                        }
                                        return u.toString();
                                    } catch {
                                        return h264URL;
                                    }
                                })();
                                return (
                                    <div key={mon.id} className="rc-viewport__multistage-pane" data-portrait={mon.height > mon.width ? 'true' : 'false'}>
                                        <DesktopBotH264Player
                                            url={monURL}
                                            displayId={mon.id}
                                            streamWidth={Math.min(QUALITY_PRESETS[qualityPreset].maxWidth, 1920)}
                                            silentFallbackMs={8000}
                                            onFrame={() => setH264Ready(true)}
                                            onStats={mon.primary ? setStreamStats : undefined}
                                        />
                                    </div>
                                );
                            })}
                        </div>
                    ) : h264URL ? (
                        <DesktopBotH264Player
                            url={h264URL}
                            displayId={selectedDisplayId || undefined}
                            onMonitors={(list, activeId) => {
                                setMonitors(list);
                                if (!selectedDisplayId && activeId) setSelectedDisplayId(activeId);
                            }}
                            streamWidth={QUALITY_PRESETS[qualityPreset].maxWidth}
                            silentFallbackMs={8000}
                            onFrame={() => setH264Ready(true)}
                            onStats={setStreamStats}
                            onDisconnect={() => { setH264Ready(false); setStreamStats(null); }}
                            onUnsupported={() => { setH264Ready(false); setStreamStats(null); setH264URL(''); setH264Disabled(true); }}
                            onStreamFailed={() => {
                                const nextIdx = h264IdxRef.current + 1;
                                const list = h264CandidatesRef.current;
                                if (nextIdx < list.length) {
                                    h264IdxRef.current = nextIdx;
                                    setH264Ready(false);
                                    setStreamStats(null);
                                    setH264URL(list[nextIdx]);
                                } else {
                                    setH264Ready(false);
                                    setStreamStats(null);
                                    setH264URL('');
                                    setH264Disabled(true);
                                }
                            }}
                        />
                    ) : hasTileFrame ? (
                        <canvas
                            ref={canvasRef}
                            className="rc-viewport__img"
                            data-testid="remote-desktop-canvas"
                            tabIndex={0}
                            onContextMenu={(e) => { if (isOperate) e.preventDefault(); }}
                            onMouseDown={handleMouseDown}
                            onMouseUp={handleMouseUp}
                            onMouseLeave={handleMouseLeave}
                            onMouseMove={handleMouseMove}
                            onWheel={handleWheel}
                            onKeyDown={handleKeyDown}
                            onKeyUp={handleKeyUp}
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
