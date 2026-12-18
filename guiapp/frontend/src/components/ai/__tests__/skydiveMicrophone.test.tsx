import { act, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

vi.mock('../../../../wailsjs/go/main/App', () => ({
    DiarizeAndTranscribeAudioBase64: vi.fn(),
    TranscribeAudioBase64: vi.fn(),
    IsASRReady: vi.fn().mockResolvedValue(false),
    LoadConfig: vi.fn().mockResolvedValue({}),
    SpeakPlainText: vi.fn().mockResolvedValue(undefined),
    NormalizeVoiceCommand: vi.fn(),
    CorrectASRText: vi.fn(),
    SetDesktopPetState: vi.fn(),
    NotifyDesktopPetMicBusy: vi.fn().mockResolvedValue(undefined),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => () => {}),
}));

import { setSkydiveHoldsMicrophone, useVoiceInput, voiceInputBusy } from '../useVoiceInput';

describe('Skydive holds the assistant microphone', () => {
    afterEach(() => {
        setSkydiveHoldsMicrophone(false);
        vi.unstubAllGlobals();
    });

    it('does not call getUserMedia while Skydive is armed, and does after disarm', async () => {
        const getUserMedia = vi.fn().mockResolvedValue({
            getAudioTracks: () => [{ getSettings: () => ({}) }],
            getTracks: () => [],
        });
        vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
        vi.stubGlobal('AudioContext', class {
            sampleRate = 16000;
            destination = {};
            createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
            createScriptProcessor() { return { connect() {}, disconnect() {} }; }
            close() { return Promise.resolve(); }
        });
        setSkydiveHoldsMicrophone(true);
        const { result } = renderHook(() => useVoiceInput(() => {}, undefined, {
            externalStartEvent: false,
            petIntegration: false,
        }));
        await act(async () => {
            await result.current.toggle();
        });
        expect(getUserMedia).not.toHaveBeenCalled();

        setSkydiveHoldsMicrophone(false);
        await act(async () => {
            await result.current.toggle();
        });
        expect(getUserMedia).toHaveBeenCalledTimes(1);
    });

    it('reports busy while starting, listening and holding the microphone', async () => {
        let resolveMedia: (stream: unknown) => void = () => {};
        const getUserMedia = vi.fn(() => new Promise((resolve) => { resolveMedia = resolve; }));
        vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
        vi.stubGlobal('AudioContext', class {
            sampleRate = 16000;
            destination = {};
            createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
            createScriptProcessor() {
                return { connect() {}, disconnect() {}, onaudioprocess: null as unknown };
            }
            close() { return Promise.resolve(); }
        });
        setSkydiveHoldsMicrophone(false);
        const { result, unmount } = renderHook(() => useVoiceInput(() => {}, undefined, {
            externalStartEvent: false,
            petIntegration: false,
        }));
        const stream = {
            getAudioTracks: () => [{ getSettings: () => ({}) }],
            getTracks: () => [{ stop: vi.fn() }],
        };

        let starting: Promise<void> = Promise.resolve();
        await act(async () => {
            starting = result.current.toggle();
            await Promise.resolve();
        });
        expect(getUserMedia).toHaveBeenCalledTimes(1);
        expect(voiceInputBusy()).toBe(true);
        await act(async () => {
            resolveMedia(stream);
            await starting;
        });
        expect(result.current.state).toBe('listening');
        expect(voiceInputBusy()).toBe(true);
        await act(async () => {
            await result.current.toggle();
        });
        expect(voiceInputBusy()).toBe(false);

        let resolveHold: (value: unknown) => void = () => {};
        getUserMedia.mockImplementationOnce(() => new Promise((resolve) => { resolveHold = resolve; }));
        let holding: Promise<void> = Promise.resolve();
        await act(async () => {
            holding = result.current.startHold();
            await Promise.resolve();
        });
        expect(voiceInputBusy()).toBe(true);
        await act(async () => {
            resolveHold(stream);
            await holding;
        });
        expect(result.current.holdRecording).toBe(true);
        expect(voiceInputBusy()).toBe(true);
        await act(async () => {
            result.current.stopHold();
        });
        expect(result.current.holdRecording).toBe(false);
        expect(voiceInputBusy()).toBe(false);
        unmount();
    });
});
