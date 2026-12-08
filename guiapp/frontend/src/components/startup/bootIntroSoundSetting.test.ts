// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
    BOOT_INTRO_SOUND_STORAGE_KEY,
    bootIntroSoundOff,
    mirrorBootIntroSoundToStorage,
    publishBootIntroSound,
    resetBootIntroSoundSaveQueue,
} from './bootIntroSoundSetting';

afterEach(() => {
    window.localStorage.removeItem(BOOT_INTRO_SOUND_STORAGE_KEY);
    resetBootIntroSoundSaveQueue();
});

const settle = async () => {
    for (let i = 0; i < 4; i++) await Promise.resolve();
};

describe('bootIntroSoundSetting', () => {
    it('reads the off mirror for the video start paths', () => {
        expect(bootIntroSoundOff()).toBe(false);
        mirrorBootIntroSoundToStorage(false);
        expect(bootIntroSoundOff()).toBe(true);
        mirrorBootIntroSoundToStorage(true);
        expect(bootIntroSoundOff()).toBe(false);
    });

    it('publishes the choice to the mirror at once, before the backend save lands', () => {
        const setEnabled = vi.fn();
        const save = vi.fn(() => new Promise<void>(() => { }));
        publishBootIntroSound(false, { current: null }, setEnabled, save, async () => true);
        expect(setEnabled).toHaveBeenCalledWith(false);
        expect(save).toHaveBeenCalledWith(false);
        expect(window.localStorage.getItem(BOOT_INTRO_SOUND_STORAGE_KEY)).toBe('off');
    });

    it('reverts the switch and the mirror when the save failed and the stored value says on', async () => {
        const setEnabled = vi.fn();
        let rejectSave: ((err: unknown) => void) | undefined;
        const save = vi.fn(() => new Promise<void>((_resolve, reject) => {
            rejectSave = reject;
        }));
        const draft = { current: null as boolean | null };
        publishBootIntroSound(false, draft, setEnabled, save, async () => true);
        expect(draft.current).toBe(false);

        rejectSave!(new Error('offline'));
        await settle();

        // The stored value says on: the switch and the mirror follow it, and
        // the next boot must not stay muted behind a failed write.
        expect(setEnabled).toHaveBeenLastCalledWith(true);
        expect(window.localStorage.getItem(BOOT_INTRO_SOUND_STORAGE_KEY)).toBeNull();
        expect(draft.current).toBeNull();
    });
});
