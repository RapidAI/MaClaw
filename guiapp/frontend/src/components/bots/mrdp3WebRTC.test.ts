import { afterEach, describe, expect, it, vi } from 'vitest';
import { connectMRDP3WebRTC, deriveMRDP3WebRTCSignalURL } from './mrdp3WebRTC';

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
});
