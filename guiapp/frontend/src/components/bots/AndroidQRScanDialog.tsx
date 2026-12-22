import { useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { EVENT_ANDROID_QR_SCAN } from '../../constants/events';
import { startVisibleInterval } from '../../utils/visibleInterval';
import {
    AckAndroidQRScan,
    FetchAndroidQRScreen,
    ResolveAndroidQRScan,
    SubmitAndroidQRFrame,
} from '../../../wailsjs/go/main/App';

type ScanRequest = {
    id?: string;
    bot_id?: string;
    reason?: string;
    direction?: string;
};

type Box = { x: number; y: number; w: number; h: number };

function jpegFromCanvas(canvas: HTMLCanvasElement): string {
    const url = canvas.toDataURL('image/jpeg', 0.85);
    const comma = url.indexOf(',');
    return comma >= 0 ? url.slice(comma + 1) : url;
}

export function AndroidQRScanDialog() {
    const [req, setReq] = useState<ScanRequest | null>(null);
    const [source, setSource] = useState<'region' | 'camera'>('region');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [screen, setScreen] = useState('');
    const videoRef = useRef<HTMLVideoElement | null>(null);
    const streamRef = useRef<MediaStream | null>(null);
    const boxRef = useRef<HTMLDivElement | null>(null);
    const drag = useRef<Box | null>(null);
    const open = (data: ScanRequest) => {
        const id = String(data?.id || '').trim();
        if (!id) return;
        setReq({
            id,
            bot_id: String(data.bot_id || ''),
            reason: String(data.reason || ''),
            direction: data.direction === 'to_gui' ? 'to_gui' : 'to_android',
        });
        setError('');
        setScreen('');
        setSource('region');
    };
    useEffect(() => {
        const onWatch = (event: Event) => {
            const detail = (event as CustomEvent<ScanRequest>).detail;
            if (!detail?.id) return;
            open(detail);
        };
        window.addEventListener('maclaw-android-qr-scan', onWatch);
        let off: (() => void) | undefined;
        try {
            off = EventsOn(EVENT_ANDROID_QR_SCAN, open);
        } catch {
            off = undefined;
        }
        return () => {
            window.removeEventListener('maclaw-android-qr-scan', onWatch);
            if (typeof off === 'function') off();
        };
    }, []);

    useEffect(() => {
        if (!req || req.direction !== 'to_gui' || !req.bot_id) return;
        let stop = false;
        let inFlight = false;
        let lastRaw = '';
        const pull = async () => {
            if (inFlight) return;
            inFlight = true;
            try {
                const shot = await FetchAndroidQRScreen(req.bot_id || '');
                if (stop) return;
                const raw = String(shot?.image_base64 || shot?.ImageBase64 || '');
                if (raw && raw !== lastRaw) {
                    lastRaw = raw;
                    setScreen(`data:image/png;base64,${raw}`);
                }
            } catch (err) {
                if (!stop) setError(err instanceof Error ? err.message : '无法取得机器人画面');
            } finally {
                inFlight = false;
            }
        };
        if (typeof document === 'undefined' || !document.hidden) {
            void pull();
        }
        const stopPoll = startVisibleInterval(() => { void pull(); }, 1200);
        return () => { stop = true; stopPoll(); };
    }, [req]);

    useEffect(() => {
        if (!req || source !== 'camera' || req.direction === 'to_gui') return;
        let stop = false;
        void navigator.mediaDevices?.getUserMedia({ video: true }).then((stream) => {
            if (stop) {
                stream.getTracks().forEach((track) => track.stop());
                return;
            }
            streamRef.current = stream;
            if (videoRef.current) videoRef.current.srcObject = stream;
        }).catch(() => setError('无法打开本机摄像头'));
        return () => {
            stop = true;
            streamRef.current?.getTracks().forEach((track) => track.stop());
            streamRef.current = null;
        };
    }, [req, source]);

    if (!req) return null;

    const close = async (cancelled: boolean) => {
        try {
            await ResolveAndroidQRScan(req.id || '', source, cancelled);
        } catch {
            // Expired or already handled.
        }
        if (cancelled && req.bot_id) {
            try {
                await AckAndroidQRScan(req.bot_id);
            } catch {
                // The next watch may open the popup once more.
            }
        }
        streamRef.current?.getTracks().forEach((track) => track.stop());
        setReq(null);
    };

    const sendFrame = async (jpeg: string) => {
        setBusy(true);
        setError('');
        try {
            await SubmitAndroidQRFrame(req.bot_id || '', jpeg);
            await close(false);
        } catch (err) {
            setError(err instanceof Error ? err.message : '画面没有送到虚拟摄像头');
        } finally {
            setBusy(false);
        }
    };

    const captureRegion = async () => {
        const box = boxRef.current?.getBoundingClientRect();
        if (!box) return;
        const canvas = document.createElement('canvas');
        canvas.width = Math.max(1, Math.round(box.width));
        canvas.height = Math.max(1, Math.round(box.height));
        const ctx = canvas.getContext('2d');
        if (!ctx) return;
        ctx.fillStyle = '#111';
        ctx.fillRect(0, 0, canvas.width, canvas.height);
        try {
            const shot = await navigator.mediaDevices.getDisplayMedia({ video: true });
            const track = shot.getVideoTracks()[0];
            const video = document.createElement('video');
            video.srcObject = shot;
            await video.play();
            ctx.drawImage(video, box.x, box.y, box.width, box.height, 0, 0, canvas.width, canvas.height);
            track.stop();
            shot.getTracks().forEach((item) => item.stop());
        } catch {
            setError('请允许截取屏幕，或改用本机摄像头');
            return;
        }
        await sendFrame(jpegFromCanvas(canvas));
    };

    const captureCamera = async () => {
        const video = videoRef.current;
        if (!video) return;
        const canvas = document.createElement('canvas');
        canvas.width = video.videoWidth || 640;
        canvas.height = video.videoHeight || 480;
        canvas.getContext('2d')?.drawImage(video, 0, 0, canvas.width, canvas.height);
        await sendFrame(jpegFromCanvas(canvas));
    };

    const onBoxDown = (event: React.PointerEvent<HTMLDivElement>) => {
        drag.current = { x: event.clientX, y: event.clientY, w: 0, h: 0 };
        event.currentTarget.setPointerCapture(event.pointerId);
    };
    const onBoxMove = (event: React.PointerEvent<HTMLDivElement>) => {
        const start = drag.current;
        const node = boxRef.current;
        if (!start || !node) return;
        const parent = node.parentElement?.getBoundingClientRect();
        if (!parent) return;
        const x = Math.min(start.x, event.clientX) - parent.left;
        const y = Math.min(start.y, event.clientY) - parent.top;
        node.style.left = `${Math.max(0, x)}px`;
        node.style.top = `${Math.max(0, y)}px`;
        node.style.width = `${Math.max(48, Math.abs(event.clientX - start.x))}px`;
        node.style.height = `${Math.max(48, Math.abs(event.clientY - start.y))}px`;
    };

    return (
        <div className="android-qr-scan" role="dialog" aria-modal="true" aria-label="扫码">
            <div className="android-qr-scan-card">
                <h2>扫码</h2>
                <p>{req.reason || 'App 需要扫码'}</p>
                {req.direction === 'to_gui' ? (
                    <div className="android-qr-scan-screen">
                        {screen ? <img src={screen} alt="机器人屏幕" /> : <span>正在取得机器人画面…</span>}
                        <p>请用另一台设备扫描上面的二维码。</p>
                    </div>
                ) : (
                    <>
                        <div className="android-qr-scan-sources">
                            <button type="button" className={source === 'region' ? 'is-on' : ''} onClick={() => setSource('region')}>截图框</button>
                            <button type="button" className={source === 'camera' ? 'is-on' : ''} onClick={() => setSource('camera')}>本机摄像头</button>
                        </div>
                        {source === 'region' ? (
                            <div className="android-qr-scan-stage" onPointerDown={onBoxDown} onPointerMove={onBoxMove}>
                                <div ref={boxRef} className="android-qr-scan-box" />
                            </div>
                        ) : (
                            <video ref={videoRef} className="android-qr-scan-video" autoPlay muted playsInline />
                        )}
                    </>
                )}
                {error ? <p className="android-qr-scan-error">{error}</p> : null}
                <div className="android-qr-scan-actions">
                    <button type="button" onClick={() => { void close(true); }}>取消</button>
                    {req.direction !== 'to_gui' ? (
                        <button type="button" className="btn-primary" disabled={busy} onClick={() => { void (source === 'camera' ? captureCamera() : captureRegion()); }}>
                            送到虚拟摄像头
                        </button>
                    ) : (
                        <button type="button" className="btn-primary" onClick={() => { void close(false); }}>完成</button>
                    )}
                </div>
            </div>
        </div>
    );
}
