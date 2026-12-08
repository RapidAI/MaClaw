// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
    BOOT_INTRO_ELEMENT_ID,
    BOOT_SPLASH_ID,
    hideBootSplash,
    introSession,
    loopIntroVideo,
    markIntroSoundRequested,
    noteIntroFirstPassComplete,
    noteIntroUnavailable,
    playIntroVideo,
    resetIntroState,
    rememberedBootIntro,
    resetBootIntroClockForTests,
    unmuteIntroVideo,
    waitForIntroFirstPass,
} from './hideBootSplash';

afterEach(() => {
    document.getElementById(BOOT_SPLASH_ID)?.remove();
    resetBootIntroClockForTests();
});

describe('hideBootSplash', () => {
    it('removes the HTML boot splash when it is still mounted', () => {
        const el = document.createElement('div');
        el.id = BOOT_SPLASH_ID;
        document.body.appendChild(el);
        hideBootSplash();
        expect(document.getElementById(BOOT_SPLASH_ID)).toBeNull();
    });

    it('is a no-op when the boot splash is already gone', () => {
        expect(() => hideBootSplash()).not.toThrow();
        expect(document.getElementById(BOOT_SPLASH_ID)).toBeNull();
    });

    it('seeks the React opening video to the splash clock before removing the splash', () => {
        const splash = document.createElement('div');
        splash.id = BOOT_SPLASH_ID;
        const boot = document.createElement('video');
        boot.id = BOOT_INTRO_ELEMENT_ID;
        boot.currentTime = 2.4;
        const pause = vi.fn();
        boot.pause = pause;
        splash.appendChild(boot);
        const react = document.createElement('video');
        react.className = 'app-loading-mascot';
        const holder = document.createElement('div');
        holder.className = 'app-loading-mascot';
        holder.appendChild(react);
        // readyState 2 = HAVE_CURRENT_DATA: the first frame is decoded, so
        // the splash may hand over.
        Object.defineProperty(react, 'readyState', { get: () => 2 });
        react.play = vi.fn(() => Promise.resolve());
        document.body.append(splash, holder);

        vi.useFakeTimers();
        hideBootSplash();
        vi.advanceTimersByTime(300);

        expect(pause).toHaveBeenCalled();
        expect(react.currentTime).toBeCloseTo(2.4);
        expect(react.play).toHaveBeenCalled();
        expect(document.getElementById(BOOT_SPLASH_ID)).toBeNull();
        holder.remove();
        vi.useRealTimers();
    });

    it('keeps the splash clock when React has not mounted the opening video yet', () => {
        const splash = document.createElement('div');
        splash.id = BOOT_SPLASH_ID;
        const boot = document.createElement('video');
        boot.id = BOOT_INTRO_ELEMENT_ID;
        boot.currentTime = 1.6;
        const pause = vi.fn();
        boot.pause = pause;
        splash.appendChild(boot);
        document.body.appendChild(splash);

        hideBootSplash();

        expect(document.getElementById(BOOT_SPLASH_ID)).toBeNull();
        expect(pause).toHaveBeenCalled();
        expect(rememberedBootIntro()).toMatchObject({ time: 1.6, ended: false });
    });

    it('plays a resumed title only after the seek has landed', () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'readyState', { get: () => 1 });
        video.play = vi.fn(() => {
            expect(video.currentTime).toBeCloseTo(2.4);
            return Promise.resolve();
        });
        document.body.appendChild(video);
        vi.useFakeTimers();
        playIntroVideo(video, { time: 2.4, ended: false, muted: true });
        if ((video.play as ReturnType<typeof vi.fn>).mock.calls.length === 0) {
            vi.advanceTimersByTime(300);
        }
        expect(video.play).toHaveBeenCalledOnce();
        expect(video.currentTime).toBeCloseTo(2.4);
        video.remove();
        vi.useRealTimers();
    });

    it('starts every pass muted when the boot sound setting is off', () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'readyState', { configurable: true, get: () => 1 });
        video.play = vi.fn(() => Promise.resolve());
        document.body.appendChild(video);
        // 设置 → UI 设置 →「开机视频声音」off: the mirror wins over the clock,
        // which only carries what the previous element was doing.
        window.localStorage.setItem('maclaw:boot-intro-sound', 'off');
        try {
            playIntroVideo(video, { time: 0, ended: false, muted: false });
            expect(video.muted).toBe(true);
        } finally {
            window.localStorage.removeItem('maclaw:boot-intro-sound');
        }
        video.remove();
    });

    it('unmutes a finished title without replaying it', () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'duration', { get: () => 7 });
        Object.defineProperty(video, 'ended', { get: () => true });
        video.muted = true;
        video.currentTime = 7;
        video.play = vi.fn(() => Promise.resolve());
        unmuteIntroVideo(video);
        expect(video.muted).toBe(false);
        expect(video.play).not.toHaveBeenCalled();
    });

    it('unmutes a title that is still playing', () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'duration', { get: () => 7 });
        Object.defineProperty(video, 'ended', { get: () => false });
        video.muted = true;
        video.currentTime = 1.2;
        video.play = vi.fn(() => Promise.resolve());
        unmuteIntroVideo(video);
        expect(video.muted).toBe(false);
        expect(video.play).toHaveBeenCalledOnce();
    });

    it('does not start playback while the resume seek is still running', () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'readyState', { configurable: true, get: () => 1 });
        const pending = holdSeek(video);
        video.play = vi.fn(() => Promise.resolve());
        document.body.appendChild(video);
        vi.useFakeTimers();
        try {
            playIntroVideo(video, { time: 2.4, ended: false, muted: true });
            vi.advanceTimersByTime(300);
            expect(video.play).not.toHaveBeenCalled();
            expect(video.currentTime).toBeCloseTo(2.4);
            expect(video.seeking).toBe(true);
            pending.land();
            expect(video.play).toHaveBeenCalledOnce();
        } finally {
            video.remove();
            vi.useRealTimers();
        }
    });

    it('leaves the splash up until the react video is on the splash frame', () => {
        const splash = document.createElement('div');
        splash.id = BOOT_SPLASH_ID;
        const boot = document.createElement('video');
        boot.id = BOOT_INTRO_ELEMENT_ID;
        boot.currentTime = 2.4;
        boot.pause = vi.fn();
        splash.appendChild(boot);
        const react = document.createElement('video');
        const holder = document.createElement('div');
        holder.className = 'app-loading-mascot';
        holder.appendChild(react);
        // readyState 2 = HAVE_CURRENT_DATA: the first frame is decoded, so
        // the splash may hand over.
        Object.defineProperty(react, 'readyState', { configurable: true, get: () => 2 });
        const pending = holdSeek(react);
        react.play = vi.fn(() => Promise.resolve());
        document.body.append(splash, holder);
        vi.useFakeTimers();
        try {
            hideBootSplash();
            vi.advanceTimersByTime(300);
            expect(boot.pause).toHaveBeenCalled();
            expect(react.play).not.toHaveBeenCalled();
            expect(document.getElementById(BOOT_SPLASH_ID)).toBe(splash);
            pending.land();
            expect(react.play).toHaveBeenCalledOnce();
            expect(document.getElementById(BOOT_SPLASH_ID)).toBeNull();
        } finally {
            holder.remove();
            splash.remove();
            vi.useRealTimers();
        }
    });

    it('drops the splash when a seek stays pending, and plays only once that frame lands', () => {
        const splash = document.createElement('div');
        splash.id = BOOT_SPLASH_ID;
        const boot = document.createElement('video');
        boot.id = BOOT_INTRO_ELEMENT_ID;
        boot.currentTime = 2.4;
        boot.pause = vi.fn();
        splash.appendChild(boot);
        const react = document.createElement('video');
        const holder = document.createElement('div');
        holder.className = 'app-loading-mascot';
        holder.appendChild(react);
        Object.defineProperty(react, 'readyState', { configurable: true, get: () => 1 });
        const pending = holdSeek(react);
        react.play = vi.fn(() => Promise.resolve());
        document.body.append(splash, holder);
        vi.useFakeTimers();
        try {
            hideBootSplash();
            vi.advanceTimersByTime(1000);
            expect(react.play).not.toHaveBeenCalled();
            expect(document.getElementById(BOOT_SPLASH_ID)).toBeNull();
            pending.land();
            expect(react.play).toHaveBeenCalledOnce();
        } finally {
            holder.remove();
            splash.remove();
            vi.useRealTimers();
        }
    });

    it('wraps the clip back to its first frame when a pass ends', () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'duration', { configurable: true, get: () => 7 });
        video.currentTime = 7;
        const play = vi.fn(() => Promise.resolve());
        video.play = play;
        document.body.appendChild(video);

        loopIntroVideo(video);

        expect(video.currentTime).toBe(0);
        expect(play).toHaveBeenCalledOnce();
        expect(introSession().firstPass).toBe(true);
        video.remove();
    });

    it('mutes the wrap so the sting does not repeat every seven seconds', () => {
        const video = document.createElement('video');
        video.play = vi.fn(() => Promise.resolve());
        document.body.appendChild(video);

        loopIntroVideo(video);

        expect(video.muted).toBe(true);
        video.remove();
    });

    it('keeps the sound when the viewer asked for it before the wrap', () => {
        const video = document.createElement('video');
        video.play = vi.fn(() => Promise.resolve());
        document.body.appendChild(video);

        markIntroSoundRequested();
        loopIntroVideo(video);

        expect(video.muted).toBe(false);
        video.remove();
    });

    it('resolves the first-pass wait when the clip completes a pass', async () => {
        const session = introSession();
        session.startedAt = Date.now();
        session.duration = 7;

        const pending = waitForIntroFirstPass();
        noteIntroFirstPassComplete();

        await expect(pending).resolves.toBe(true);
    });

    it('gives up the first-pass wait when the clip cannot play', async () => {
        const pending = waitForIntroFirstPass();
        noteIntroUnavailable();

        await expect(pending).resolves.toBe(false);
    });

    it('keeps its own budget when the start time comes from an earlier session', async () => {
        vi.useFakeTimers();
        try {
            const session = introSession();
            session.startedAt = Date.now() - 60000;
            session.duration = 7;
            let settled = false;
            const pending = waitForIntroFirstPass(9000).then((played) => {
                settled = true;
                return played;
            });

            await Promise.resolve();
            expect(settled).toBe(false);

            vi.advanceTimersByTime(9000);
            await pending;
            expect(settled).toBe(true);
        } finally {
            vi.useRealTimers();
        }
    });

    it('falls back to a muted playback when the sound is refused', async () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'readyState', { configurable: true, get: () => 1 });
        const rejects: Array<(err: unknown) => void> = [];
        video.play = vi.fn(() => new Promise<void>((_resolve, reject) => {
            rejects.push(reject);
        }));
        document.body.appendChild(video);

        playIntroVideo(video, { time: 0, ended: false, muted: false });
        expect(video.muted).toBe(false);

        rejects[0](new DOMException('blocked', 'NotAllowedError'));
        await Promise.resolve();
        await Promise.resolve();

        // The muted retry took over; the clip is not lost.
        expect(video.muted).toBe(true);
        expect(introSession().unavailable).toBe(false);
        video.remove();
    });

    it('gives the clip up when even the muted playback is refused', async () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'readyState', { configurable: true, get: () => 1 });
        const rejects: Array<(err: unknown) => void> = [];
        video.play = vi.fn(() => new Promise<void>((_resolve, reject) => {
            rejects.push(reject);
        }));
        document.body.appendChild(video);

        playIntroVideo(video, { time: 0, ended: false, muted: true });
        rejects[0](new DOMException('blocked', 'NotAllowedError'));
        await Promise.resolve();
        await Promise.resolve();

        expect(introSession().unavailable).toBe(true);
        video.remove();
    });

    it('does not mark the clip unavailable when the viewer unmutes it', async () => {
        const video = document.createElement('video');
        Object.defineProperty(video, 'readyState', { configurable: true, get: () => 1 });
        const rejects: Array<(err: unknown) => void> = [];
        video.play = vi.fn(() => new Promise<void>((_resolve, reject) => {
            rejects.push(reject);
        }));
        document.body.appendChild(video);

        playIntroVideo(video, { time: 0, ended: false, muted: true });
        expect(video.muted).toBe(true);

        unmuteIntroVideo(video);
        expect(video.muted).toBe(false);
        expect(introSession().soundRequested).toBe(true);

        // The muted play is aborted by the new one. That is not a failure.
        rejects[0](new DOMException('aborted', 'AbortError'));
        await Promise.resolve();
        await Promise.resolve();

        expect(introSession().unavailable).toBe(false);
        expect(video.muted).toBe(false);
        video.remove();
    });

    it('still starts the react video when its seek lands after the splash fallback fired', () => {
        const splash = document.createElement('div');
        splash.id = BOOT_SPLASH_ID;
        const boot = document.createElement('video');
        boot.id = BOOT_INTRO_ELEMENT_ID;
        boot.currentTime = 2.4;
        boot.pause = vi.fn();
        splash.appendChild(boot);
        const react = document.createElement('video');
        const holder = document.createElement('div');
        holder.className = 'app-loading-mascot';
        holder.appendChild(react);
        Object.defineProperty(react, 'readyState', { configurable: true, get: () => 1 });
        const pending = holdSeek(react);
        react.play = vi.fn(() => Promise.resolve());
        document.body.append(splash, holder);

        vi.useFakeTimers();
        try {
            hideBootSplash();
            // Past the splash fallback: the static splash is gone, but the
            // React video must still start once its seek lands.
            vi.advanceTimersByTime(1500);
            expect(document.getElementById(BOOT_SPLASH_ID)).toBeNull();
            expect(react.play).not.toHaveBeenCalled();

            pending.land();
            expect(react.play).toHaveBeenCalledOnce();
        } finally {
            holder.remove();
            splash.remove();
            vi.useRealTimers();
        }
    });

    it('starts a new loading session from a clean slate', () => {
        const session = introSession();
        session.startedAt = Date.now();
        session.duration = 7;
        noteIntroFirstPassComplete();
        markIntroSoundRequested();
        (window as unknown as Record<string, unknown>).__maclawBootIntroClock = {
            time: 4.83,
            ended: false,
            muted: true,
        };

        resetIntroState();

        expect(session.firstPass).toBe(false);
        expect(session.startedAt).toBe(0);
        expect(session.duration).toBe(0);
        // The viewer's sound request is a preference, not session state.
        expect(session.soundRequested).toBe(true);
        expect(rememberedBootIntro()).toBeNull();
    });

    it('hands the clock over and counts the shared pass as one complete pass', () => {
        const splash = document.createElement('div');
        splash.id = BOOT_SPLASH_ID;
        const boot = document.createElement('video');
        boot.id = BOOT_INTRO_ELEMENT_ID;
        boot.currentTime = 2.4;
        boot.pause = vi.fn();
        splash.appendChild(boot);
        const react = document.createElement('video');
        const holder = document.createElement('div');
        holder.className = 'app-loading-mascot';
        holder.appendChild(react);
        Object.defineProperty(react, 'readyState', { configurable: true, get: () => 1 });
        react.play = vi.fn(() => Promise.resolve());
        document.body.append(splash, holder);

        vi.useFakeTimers();
        try {
            hideBootSplash();
            vi.advanceTimersByTime(300);

            // The static splash must not play the title a second time.
            expect(introSession().handoff).toBe(true);
            expect(rememberedBootIntro()).toMatchObject({ time: 2.4 });

            // The React splash finishes the pass the static splash started.
            loopIntroVideo(react);
            expect(introSession().firstPass).toBe(true);
        } finally {
            holder.remove();
            splash.remove();
            vi.useRealTimers();
        }
    });
});

/** currentTime reports the requested position while seeking is still true. */
function holdSeek(video: HTMLVideoElement): { land: () => void } {
    let time = 0;
    let seeking = false;
    Object.defineProperty(video, 'currentTime', {
        configurable: true,
        get: () => time,
        set: (value: number) => {
            seeking = true;
            time = value;
        },
    });
    Object.defineProperty(video, 'seeking', {
        configurable: true,
        get: () => seeking,
    });
    return {
        land: () => {
            seeking = false;
            video.dispatchEvent(new Event('seeked'));
        },
    };
}
