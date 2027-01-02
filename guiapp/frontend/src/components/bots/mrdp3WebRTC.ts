// MRDP/3 WebRTC DataChannel client with automatic 2.5s timeout fallback to WS.
// Signaling uses POST /v1/mrdp3/webrtc/signal matching rdpd/webrtc_signal_http.go.

export const MRDP3_DC_VIDEO = 'mrdp-video';
export const MRDP3_DC_CTRL = 'mrdp-ctrl';
export const MRDP3_WEBRTC_TIMEOUT_MS = 2500;

export type MRDP3WebRTCHandle = {
    sessionID: string;
    sendVideo: (frame: ArrayBuffer | Uint8Array) => void;
    sendCtrl: (frame: ArrayBuffer | Uint8Array) => void;
    close: () => void;
};

export type MRDP3WebRTCOptions = {
    sessionID?: string;
    timeoutMS?: number;
    iceServers?: RTCIceServer[];
    onVideo?: (data: ArrayBuffer) => void;
    onCtrl?: (data: ArrayBuffer) => void;
    onClose?: () => void;
    fetchImpl?: typeof fetch;
};

export function deriveMRDP3WebRTCSignalURL(streamURL: string): { signalURL: string; token: string } | null {
    try {
        const base = typeof window !== 'undefined' ? window.location.href : 'http://localhost';
        const u = new URL(streamURL, base);
        const token = u.searchParams.get('token') || '';
        u.protocol = u.protocol === 'wss:' || u.protocol === 'https:' ? 'https:' : 'http:';
        u.pathname = u.pathname.replace(/\/mrdp3\/stream\/?$/, '/mrdp3/webrtc/signal');
        if (!u.pathname.endsWith('/mrdp3/webrtc/signal')) {
            return null;
        }
        u.search = '';
        u.hash = '';
        return { signalURL: u.toString(), token };
    } catch {
        return null;
    }
}

export async function connectMRDP3WebRTC(
    streamURL: string,
    opts: MRDP3WebRTCOptions = {},
): Promise<MRDP3WebRTCHandle> {
    if (typeof RTCPeerConnection !== 'function') {
        throw new Error('webrtc_unavailable');
    }
    const derived = deriveMRDP3WebRTCSignalURL(streamURL);
    if (!derived) {
        throw new Error('invalid_webrtc_signal_url');
    }
    const fetchFn = opts.fetchImpl ?? fetch;
    const timeoutMS = opts.timeoutMS ?? MRDP3_WEBRTC_TIMEOUT_MS;
    const sessionID = opts.sessionID || `mrdp3-web-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
    const headers: Record<string, string> = { 'Content-Type': 'application/json' };
    if (derived.token) {
        headers.Authorization = `Bearer ${derived.token}`;
    }

    const pc = new RTCPeerConnection({ iceServers: opts.iceServers ?? [] });
    const vdc = pc.createDataChannel(MRDP3_DC_VIDEO, { ordered: false, maxRetransmits: 0 });
    const cdc = pc.createDataChannel(MRDP3_DC_CTRL, { ordered: true });
    vdc.binaryType = 'arraybuffer';
    cdc.binaryType = 'arraybuffer';

    let closed = false;
    let deleted = false;
    let clearOpenTimer: (() => void) | null = null;
    const cleanup = () => {
        if (closed) return;
        closed = true;
        if (clearOpenTimer) {
            clearOpenTimer();
            clearOpenTimer = null;
        }
        try { vdc.close(); } catch { /* ignore */ }
        try { cdc.close(); } catch { /* ignore */ }
        try { pc.close(); } catch { /* ignore */ }
    };

    const deleteURL = derived.signalURL.replace(/\/signal$/, `/session?session_id=${encodeURIComponent(sessionID)}`);
    const deleteRemoteSession = () => {
        if (deleted) return;
        deleted = true;
        void fetchFn(deleteURL, { method: 'DELETE', headers }).catch(() => undefined);
    };

    const postSignal = async (body: Record<string, unknown>) => {
        const resp = await fetchFn(derived.signalURL, {
            method: 'POST',
            headers,
            body: JSON.stringify(body),
        });
        if (!resp.ok) {
            throw new Error(`webrtc_signal_http_${resp.status}`);
        }
        return resp.json() as Promise<{ kind?: string; sdp?: string }>;
    };

    pc.onicecandidate = (ev) => {
        if (closed || !ev.candidate?.candidate) return;
        void postSignal({
            kind: 'webrtc_ice_candidate',
            session_id: sessionID,
            candidate: ev.candidate.candidate,
            sdp_mid: ev.candidate.sdpMid ?? undefined,
            sdp_mline_index: ev.candidate.sdpMLineIndex ?? undefined,
        }).catch(() => undefined);
    };

    vdc.onmessage = (ev) => {
        if (!closed && ev.data instanceof ArrayBuffer) opts.onVideo?.(ev.data);
    };
    cdc.onmessage = (ev) => {
        if (!closed && ev.data instanceof ArrayBuffer) opts.onCtrl?.(ev.data);
    };

    const opened = new Promise<void>((resolve, reject) => {
        let vOpen = false;
        let cOpen = false;
        let settled = false;
        const timer = setTimeout(() => {
            if (settled) return;
            settled = true;
            cleanup();
            reject(new Error('webrtc_timeout'));
        }, timeoutMS);
        clearOpenTimer = () => clearTimeout(timer);

        const done = () => {
            if (settled || !vOpen || !cOpen) return;
            settled = true;
            clearTimeout(timer);
            resolve();
        };
        const fail = (err: Error) => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            cleanup();
            reject(err);
        };

        vdc.onopen = () => { vOpen = true; done(); };
        cdc.onopen = () => { cOpen = true; done(); };
        vdc.onclose = () => { if (!closed) opts.onClose?.(); };
        cdc.onclose = () => { if (!closed) opts.onClose?.(); };
        pc.onconnectionstatechange = () => {
            if (pc.connectionState === 'failed' || pc.connectionState === 'closed') {
                fail(new Error(`webrtc_${pc.connectionState}`));
                if (!closed) opts.onClose?.();
            }
        };
    });

    let offerPosted = false;
    try {
        const offer = await pc.createOffer();
        await pc.setLocalDescription(offer);
        const ans = await postSignal({
            kind: 'webrtc_offer',
            session_id: sessionID,
            sdp: offer.sdp || '',
        });
        offerPosted = true;
        if (!ans?.sdp) {
            throw new Error('webrtc_missing_answer');
        }
        await pc.setRemoteDescription({ type: 'answer', sdp: ans.sdp });
        await opened;
    } catch (err) {
        cleanup();
        if (offerPosted) {
            deleteRemoteSession();
        }
        throw err;
    }

    return {
        sessionID,
        sendVideo: (frame) => {
            if (closed || vdc.readyState !== 'open') {
                throw new Error('webrtc_video_not_open');
            }
            vdc.send(frame as ArrayBuffer);
        },
        sendCtrl: (frame) => {
            if (closed || cdc.readyState !== 'open') {
                throw new Error('webrtc_ctrl_not_open');
            }
            cdc.send(frame as ArrayBuffer);
        },
        close: () => {
            cleanup();
            deleteRemoteSession();
        },
    };
}
