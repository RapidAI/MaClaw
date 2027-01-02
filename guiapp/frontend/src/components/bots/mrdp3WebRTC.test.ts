import { afterEach, describe, expect, it, vi } from 'vitest';
import { connectMRDP3WebRTC, connectMRDP3WebRTCInband, deriveMRDP3WebRTCSignalURL } from './mrdp3WebRTC';

describe('MRDP/3 WebRTC DataChannel client', () => {
    const origPC = globalThis.RTCPeerConnection;

    afterEach(() => {
        globalThis.RTCPeerConnection = origPC;
        vi.useRealTimers();
    });

    it('derives signaling URL and bearer token from stream URL', () => {
        const res = deriveMRDP3WebRTCSignalURL('ws://192.168.1.177:19100/v1/mrdp3/stream?input=1&token=abc123');
        expect(res).toEqual({
            signalURL: 'http://192.168.1.177:19100/v1/mrdp3/webrtc/signal',
            token: 'abc123',
        });
        expect(deriveMRDP3WebRTCSignalURL('ws://192.168.1.177:19100/v1/mrdp/h264')).toBeNull();
    });

    it('rejects cleanly for WS fallback when RTCPeerConnection is unavailable', async () => {
        // @ts-expect-error simulating missing WebRTC API
        globalThis.RTCPeerConnection = undefined;
        await expect(connectMRDP3WebRTC('ws://192.168.1.177:19100/v1/mrdp3/stream?token=t')).rejects.toThrow('webrtc_unavailable');
    });

    it('times out and closes PeerConnection after timeoutMS so caller falls back to WS', async () => {
        vi.useFakeTimers();
        const closeSpy = vi.fn();
        class FakeDC {
            binaryType = 'arraybuffer';
            readyState = 'connecting';
            onmessage: ((ev: { data: unknown }) => void) | null = null;
            onopen: (() => void) | null = null;
            onclose: (() => void) | null = null;
            close = vi.fn();
            send = vi.fn();
        }
        class FakePC {
            connectionState = 'connecting';
            onicecandidate: unknown = null;
            onconnectionstatechange: (() => void) | null = null;
            createDataChannel = () => new FakeDC();
            createOffer = async () => ({ type: 'offer', sdp: 'v=0' });
            setLocalDescription = async () => undefined;
            setRemoteDescription = async () => undefined;
            close = closeSpy;
        }
        // @ts-expect-error fake RTCPeerConnection for unit test
        globalThis.RTCPeerConnection = FakePC;

        const promise = connectMRDP3WebRTC('ws://192.168.1.177:19100/v1/mrdp3/stream?token=t', {
            timeoutMS: 2500,
            fetchImpl: async () => new Response(JSON.stringify({ kind: 'webrtc_answer', sdp: 'v=0' }), { status: 200 }),
        });
        const expectation = expect(promise).rejects.toThrow('webrtc_timeout');
        await vi.advanceTimersByTimeAsync(2600);
        await expectation;
        expect(closeSpy).toHaveBeenCalledTimes(1);
    });

    it('completes in-band WS WebRTC signaling with queued ICE candidates and opens both DataChannels', async () => {
        const sentSignals: Array<Record<string, unknown>> = [];
        const addIceSpy = vi.fn(async () => undefined);
        const dcs: Array<{ readyState: string; onopen: (() => void) | null; send: ReturnType<typeof vi.fn>; close: ReturnType<typeof vi.fn> }> = [];
        class FakeDC {
            binaryType = 'arraybuffer';
            readyState = 'connecting';
            onmessage: ((ev: { data: unknown }) => void) | null = null;
            onopen: (() => void) | null = null;
            onclose: (() => void) | null = null;
            close = vi.fn();
            send = vi.fn();
        }
        class FakePC {
            connectionState = 'connecting';
            onicecandidate: unknown = null;
            onconnectionstatechange: (() => void) | null = null;
            createDataChannel = () => {
                const dc = new FakeDC();
                dcs.push(dc);
                return dc;
            };
            createOffer = async () => ({ type: 'offer', sdp: 'v=0\r\na=offer' });
            setLocalDescription = async () => undefined;
            setRemoteDescription = async () => undefined;
            addIceCandidate = addIceSpy;
            close = vi.fn();
        }
        // @ts-expect-error fake RTCPeerConnection for unit test
        globalThis.RTCPeerConnection = FakePC;

        const sess = connectMRDP3WebRTCInband({
            sessionID: 'sid-inband-1',
            timeoutMS: 2500,
            sendSignal: (msg) => sentSignals.push(msg),
        });
        await Promise.resolve();
        await Promise.resolve();
        expect(sentSignals.some((m) => m.type === 'webrtc_offer' && m.session_id === 'sid-inband-1')).toBe(true);

        // Candidate arriving before answer should be queued and flushed after answer.
        sess.handleSignal({ type: 'webrtc_ice_candidate', session_id: 'sid-inband-1', candidate: 'candidate:1 1 UDP 1 1.2.3.4 5000 typ srflx' });
        expect(addIceSpy).toHaveBeenCalledTimes(0);

        sess.handleSignal({ type: 'webrtc_answer', session_id: 'sid-inband-1', sdp: 'v=0\r\na=answer' });
        await Promise.resolve();
        await Promise.resolve();
        expect(addIceSpy).toHaveBeenCalledTimes(1);

        // Open both DataChannels -> promise resolves with live handle.
        for (const dc of dcs) {
            dc.readyState = 'open';
            dc.onopen?.();
        }
        const handle = await sess.promise;
        expect(handle.sessionID).toBe('sid-inband-1');
        handle.sendCtrl(new ArrayBuffer(8));
        expect(dcs[1].send).toHaveBeenCalledTimes(1);

        // Closed handle must throw on sendCtrl so caller falls back to WS with 0 dropped clicks.
        handle.close();
        expect(() => handle.sendCtrl(new ArrayBuffer(8))).toThrow('webrtc_ctrl_not_open');
    });
});
