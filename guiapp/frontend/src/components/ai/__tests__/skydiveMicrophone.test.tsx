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

import { setSkydiveHoldsMicrophone, useVoiceInput } from '../useVoiceInput';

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
});
