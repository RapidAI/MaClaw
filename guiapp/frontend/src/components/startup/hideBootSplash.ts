import { bootIntroSoundOff } from './bootIntroSoundSetting';

export const BOOT_SPLASH_ID = 'maclaw-boot-splash';
export const BOOT_INTRO_ELEMENT_ID = 'boot-intro';

const INTRO_CLOCK_KEY = '__maclawBootIntroClock';
const INTRO_SESSION_KEY = '__maclawBootIntro';
const INTRO_PASS_EVENT = 'maclaw-intro-pass-complete';
const INTRO_UNAVAILABLE_EVENT = 'maclaw-intro-unavailable';
const INTRO_HOLD_SLACK = 0.08;

/**
 * Length of the brand clip, used to bound the first-pass wait when the
 * media element never reported its own duration.
 */
const INTRO_CLIP_FALLBACK_MS = 7000;
/**
 * Slack after the expected end of a pass. The static splash and the React
 * splash hand the clip over, so the frame that ends a pass can arrive a
 * little after the clip length elapsed.
 */
const INTRO_FIRST_PASS_GRACE_MS = 4000;
/**
 * Fallback for a clip that never reported a start, so the wait cannot hang
 * the startup on a splash that will never animate.
 */
const INTRO_FIRST_PASS_TIMEOUT_MS = 9000;

export type BootIntroClock = {
    time: number;
    ended: boolean;
    muted: boolean;
};

/**
 * State the static splash in index.html and the React splash share through
 * `window`: the static splash starts the clip before any bundle exists.
 */
export type IntroSession = {
    /** A complete pass of the clip was on screen. */
    firstPass: boolean;
    /** The viewer asked for sound, so the loop must not silence it. */
    soundRequested: boolean;
    /** The clip cannot play at all. */
    unavailable: boolean;
    /** The static splash handed its clock to the React splash. */
    handoff: boolean;
    /** Wall-clock ms when playback was first attempted. */
    startedAt: number;
    /** Clip length in seconds, 0 while it is unknown. */
    duration: number;
};

function sessionStore(): Record<string, unknown> {
    return window as unknown as Record<string, unknown>;
}

export function introSession(): IntroSession {
    const store = sessionStore();
    let session = store[INTRO_SESSION_KEY] as IntroSession | undefined;
    if (!session) {
        session = {
            firstPass: false,
            soundRequested: false,
            unavailable: false,
            handoff: false,
            startedAt: 0,
            duration: 0,
        };
        store[INTRO_SESSION_KEY] = session;
        return session;
    }
    // index.html creates this session before any bundle exists, and the two
    // must agree on the shape. Normalize so a flag added here is never
    // undefined on the object that script made.
    session.firstPass = !!session.firstPass;
    session.soundRequested = !!session.soundRequested;
    session.unavailable = !!session.unavailable;
    session.handoff = !!session.handoff;
    return session;
}

export function markIntroStarted(): void {
    const session = introSession();
    if (session.startedAt > 0) return;
    session.startedAt = Date.now();
}

export function markIntroDuration(seconds: number): void {
    if (!Number.isFinite(seconds) || seconds <= 0) return;
    introSession().duration = seconds;
}

/**
 * The clip played from its first frame to its last at least once. The
 * startup holds the splash on this so a fast environment check cannot cut
 * the brand title short.
 */
export function noteIntroFirstPassComplete(): void {
    const session = introSession();
    if (session.firstPass) return;
    session.firstPass = true;
    try {
        window.dispatchEvent(new CustomEvent(INTRO_PASS_EVENT));
    } catch {
        // An environment without CustomEvent cannot report the pass.
    }
}

/** The clip cannot play: no decoder, or autoplay refused both attempts. */
export function noteIntroUnavailable(): void {
    const session = introSession();
    if (session.unavailable) return;
    session.unavailable = true;
    try {
        window.dispatchEvent(new CustomEvent(INTRO_UNAVAILABLE_EVENT));
    } catch {
        // An environment without CustomEvent cannot report the failure.
    }
}

export function markIntroSoundRequested(): void {
    introSession().soundRequested = true;
}

/**
 * A new loading session starts: drop the playback state of the previous
 * one. The clip plays from its first frame again and the startup holds for
 * a complete pass, exactly like the first run. The sound request survives:
 * that is the viewer's preference, not session state.
 */
export function resetIntroState(): void {
    const session = introSession();
    session.firstPass = false;
    session.unavailable = false;
    session.handoff = false;
    session.startedAt = 0;
    session.duration = 0;
    delete sessionStore()[INTRO_CLOCK_KEY];
}

/**
 * The static splash handed its clock to the React splash. The static
 * element must not wrap or restart after that: two elements playing the
 * same clip would show the title twice at once.
 */
export function markIntroHandoff(): void {
    introSession().handoff = true;
}

/**
 * When the current pass is expected to end. The clip runs 7s, so a pass
 * that started at T ends at T + 7s no matter which element plays it.
 */
function introDeadline(session: IntroSession, timeoutMs: number): number {
    const now = Date.now();
    // The wait always keeps its own budget. A start time from an earlier
    // session would otherwise cut the wait short and let a fast
    // environment check truncate the title.
    const floor = now + timeoutMs;
    if (session.startedAt <= 0) return floor;
    const lengthMs = session.duration > 0 ? session.duration * 1000 : INTRO_CLIP_FALLBACK_MS;
    return Math.max(session.startedAt + lengthMs + INTRO_FIRST_PASS_GRACE_MS, floor);
}

/**
 * Resolve once the intro played through from its first frame to its last.
 * A clip that cannot play resolves at once: the startup must never wait for
 * a video that will not arrive.
 */
export function waitForIntroFirstPass(timeoutMs: number = INTRO_FIRST_PASS_TIMEOUT_MS): Promise<boolean> {
    const session = introSession();
    if (session.firstPass) return Promise.resolve(true);
    if (session.unavailable) return Promise.resolve(false);
    return new Promise<boolean>((resolve) => {
        let settled = false;
        let timer = 0;
        const finish = (played: boolean) => {
            if (settled) return;
            settled = true;
            window.clearTimeout(timer);
            window.removeEventListener(INTRO_PASS_EVENT, onPass);
            window.removeEventListener(INTRO_UNAVAILABLE_EVENT, onUnavailable);
            resolve(played);
        };
        const onPass = () => finish(true);
        const onUnavailable = () => finish(false);
        timer = window.setTimeout(
            () => finish(session.firstPass),
            Math.max(0, introDeadline(session, timeoutMs) - Date.now()),
        );
        window.addEventListener(INTRO_PASS_EVENT, onPass);
        window.addEventListener(INTRO_UNAVAILABLE_EVENT, onUnavailable);
    });
}

/**
 * Restart the intro after it reached its last frame, so the brand clip
 * keeps playing until the environment screen is gone. The wrap is driven by
 * the `ended` event rather than the native `loop` attribute: the wrap is
 * also the signal that one complete pass was on screen, and a native loop
 * never reports it.
 */
export function loopIntroVideo(video: HTMLVideoElement): void {
    noteIntroFirstPassComplete();
    // The sting plays once. Repeating it every seven seconds for the whole
    // install is noise, so the loop stays quiet unless the viewer asked
    // for sound.
    if (!introSession().soundRequested) {
        try {
            video.muted = true;
        } catch {
            // A detached element cannot be muted; playback stops with it.
        }
    }
    try {
        video.currentTime = 0;
    } catch {
        // A detached element cannot seek.
    }
    try {
        const played = video.play();
        if (played && typeof played.catch === 'function') played.catch(() => {});
    } catch {
        // A detached element cannot play.
    }
}

function introClockOf(video: HTMLVideoElement): BootIntroClock {
    const duration = video.duration;
    const time = video.currentTime;
    const ended = video.ended || (Number.isFinite(duration) && duration > 0 && time >= duration - INTRO_HOLD_SLACK);
    return {
        time: Number.isFinite(time) ? time : 0,
        ended,
        muted: video.muted,
    };
}

export function rememberedBootIntro(): BootIntroClock | null {
    const clock = (window as unknown as Record<string, BootIntroClock | undefined>)[INTRO_CLOCK_KEY];
    if (!clock || typeof clock.time !== 'number') return null;
    return clock;
}

export function resetBootIntroClockForTests(): void {
    const store = sessionStore();
    delete store[INTRO_CLOCK_KEY];
    delete store[INTRO_SESSION_KEY];
}

function introHasFinished(video: HTMLVideoElement): boolean {
    if (video.ended) return true;
    const duration = video.duration;
    return Number.isFinite(duration) && duration > 0 && video.currentTime >= duration - INTRO_HOLD_SLACK;
}

const playGeneration = new WeakMap<HTMLVideoElement, number>();

/**
 * An interrupted play() is not a playback failure. A newer play() call (the
 * viewer unmuting) or a pause() (the splash going away) supersedes the
 * pending request, and the replacement owns the playback from there.
 */
function isInterruptedPlay(err: unknown): boolean {
    return !!err && typeof err === 'object' && (err as { name?: string }).name === 'AbortError';
}

function playIntroElement(video: HTMLVideoElement, muted: boolean, live: () => boolean): void {
    const attempt = (useMuted: boolean) => {
        if (!live()) return;
        video.muted = useMuted;
        try {
            const result = video.play();
            if (result && typeof result.catch === 'function') {
                result.catch((err) => {
                    if (!live()) return;
                    // The viewer unmuted, or the splash was torn down: their
                    // own play() takes over. Neither is a failure.
                    if (isInterruptedPlay(err)) return;
                    if (!useMuted) {
                        attempt(true);
                    } else {
                        noteIntroUnavailable();
                    }
                });
            }
        } catch {
            if (!live()) return;
            if (!useMuted) attempt(true);
            else noteIntroUnavailable();
        }
    };
    attempt(muted);
}

/**
 * Wait until the element is actually on `target`. currentTime reports the
 * requested position as soon as it is assigned, while seeking is still true,
 * and play() in that window starts at the old frame.
 * A seek that never settles releases the splash hold without playing.
 */
function seekThen(
    video: HTMLVideoElement,
    target: number,
    live: () => boolean,
    onLanded: () => void,
    onStalled: () => void,
): void {
    const landed = () => live() && !video.seeking && Math.abs(video.currentTime - target) < INTRO_HOLD_SLACK;
    if (landed()) {
        onLanded();
        return;
    }
    let settled = false;
    const finish = () => {
        if (!live()) {
            settled = true;
            video.removeEventListener('seeked', finish);
            return;
        }
        if (settled || !landed()) return;
        settled = true;
        video.removeEventListener('seeked', finish);
        onLanded();
    };
    video.addEventListener('seeked', finish);
    try {
        video.currentTime = target;
    } catch {
        video.removeEventListener('seeked', finish);
        if (live()) onLanded();
        return;
    }
    if (settled) return;
    if (landed()) {
        finish();
        return;
    }
    window.setTimeout(() => {
        if (settled || !live()) return;
        if (landed()) {
            settled = true;
            video.removeEventListener('seeked', finish);
            onLanded();
            return;
        }
        // Still decoding, or the seek ended on another frame. play() here
        // would start the sting on the old picture. Keep the seeked
        // listener while the element is still seeking so a late landing
        // can start; a finished seek that missed the frame never plays.
        if (!video.seeking) {
            settled = true;
            video.removeEventListener('seeked', finish);
        }
        onStalled();
    }, 1000);
}

/**
 * The resume point of a looping intro has to land on a real frame. The
 * clock may carry the exact end of the clip, which belongs to the next
 * pass.
 */
function introPhase(video: HTMLVideoElement, time: number): number {
    const duration = video.duration;
    if (!Number.isFinite(duration) || duration <= 0) return time;
    return time % duration;
}

/** HAVE_CURRENT_DATA: the first frame is decoded and ready to paint. */
const HAVE_CURRENT_DATA = 2;

/**
 * The splash may only hand over once the clip has a decoded frame. Handing
 * over earlier replaces the brand title with an empty box until the first
 * frame lands.
 */
function whenFrameReady(video: HTMLVideoElement, live: () => boolean, then: () => void): void {
    if (!live()) return;
    if (video.readyState >= HAVE_CURRENT_DATA) {
        then();
        return;
    }
    let settled = false;
    const onFrame = () => {
        if (settled) return;
        settled = true;
        video.removeEventListener('loadeddata', onFrame);
        video.removeEventListener('canplay', onFrame);
        if (live()) then();
    };
    video.addEventListener('loadeddata', onFrame);
    video.addEventListener('canplay', onFrame);
    // A clip that never paints must not hold the splash forever.
    window.setTimeout(onFrame, 1000);
}

/**
 * Play the intro from the splash clock. If the WebView blocks sound, keep the
 * picture moving muted. onReady fires when the splash may leave: playback
 * has the right frame, or a seek failed to settle.
 */
export function playIntroVideo(
    video: HTMLVideoElement,
    clock: BootIntroClock | null,
    onReady?: () => void,
): void {
    const generation = (playGeneration.get(video) ?? 0) + 1;
    playGeneration.set(video, generation);
    const live = () => playGeneration.get(video) === generation;
    let announced = false;
    const ready = () => {
        if (!live() || announced) return;
        announced = true;
        onReady?.();
    };
    const begin = () => {
        if (!live()) return;
        // 设置 → UI 设置 →「开机视频声音」off starts every pass muted; the
        // clock only carries what the previous element was doing, so the
        // stored preference applies on top of it.
        playIntroElement(video, Boolean(clock?.muted) || bootIntroSoundOff(), live);
        // The static splash stays until the clip has a decoded frame.
        whenFrameReady(video, live, ready);
    };
    let started = false;
    const start = () => {
        if (started || !live()) return;
        started = true;
        markIntroStarted();
        // The intro loops, so the resume point always belongs to a pass: a
        // clock that sits at the end of the clip resumes at its start.
        const resumeTime = clock?.ended ? 0 : (clock && clock.time > 0.05 ? clock.time : 0);
        const target = introPhase(video, resumeTime);
        if (target <= 0.05) {
            begin();
            return;
        }
        seekThen(video, target, live, begin, ready);
    };
    video.addEventListener('loadedmetadata', () => markIntroDuration(video.duration));
    // A clip that cannot be decoded must not hold the startup open.
    video.addEventListener('error', () => noteIntroUnavailable());
    if (video.readyState >= 1) start();
    else {
        video.addEventListener('loadedmetadata', start);
        window.setTimeout(() => {
            video.removeEventListener('loadedmetadata', start);
            start();
        }, 500);
    }
}

/**
 * Stop the intro and invalidate any pending resume for this element, so a
 * late seek cannot restart playback after the environment screen is gone.
 */
export function stopIntroVideo(video: HTMLVideoElement): void {
    playGeneration.set(video, (playGeneration.get(video) ?? 0) + 1);
    try {
        video.pause();
    } catch {
        // A detached element cannot pause; playback stops with the element.
    }
}

/**
 * Turn sound on without restarting a title that has already finished.
 * HTMLMediaElement.play() on an ended element seeks back to 0.
 */
export function unmuteIntroVideo(video: HTMLVideoElement): void {
    markIntroSoundRequested();
    if (!video.muted) return;
    video.muted = false;
    if (introHasFinished(video)) return;
    let played: Promise<void> | undefined;
    try {
        const result = video.play();
        played = result && typeof result.catch === 'function' ? result : undefined;
    } catch {
        video.muted = true;
        return;
    }
    played?.catch(() => { video.muted = true; });
}

/**
 * Remove the HTML boot splash. When both the splash video and the React
 * video are on screen, seek the React video to the splash clock first so
 * the sting does not restart underneath a still-playing splash.
 */
export function hideBootSplash(): void {
    const el = document.getElementById(BOOT_SPLASH_ID);
    if (!el || el.dataset.introHandoff === 'pending' || el.dataset.introHandoff === 'done') return;
    const boot = document.getElementById(BOOT_INTRO_ELEMENT_ID);
    const reactVideo = document.querySelector('.app-loading-mascot video');
    if (!(boot instanceof HTMLVideoElement) || !(reactVideo instanceof HTMLVideoElement)) {
        // React's first commit can miss the two-frame handoff. Dropping the
        // clock here makes the later splash start the sting over from 0.
        if (boot instanceof HTMLVideoElement) {
            (window as unknown as Record<string, BootIntroClock>)[INTRO_CLOCK_KEY] = introClockOf(boot);
            markIntroHandoff();
            boot.pause();
        }
        el.remove();
        return;
    }
    el.dataset.introHandoff = 'pending';
    let settled = false;
    const finish = () => {
        if (settled || !el.isConnected) return;
        settled = true;
        el.dataset.introHandoff = 'done';
        const clock = introClockOf(boot);
        (window as unknown as Record<string, BootIntroClock>)[INTRO_CLOCK_KEY] = clock;
        markIntroHandoff();
        boot.pause();
        const reveal = () => {
            if (el.isConnected) el.remove();
        };
        playIntroVideo(reactVideo, clock, reveal);
        // The React video can be stopped before its seek settles (the env
        // screen finished first). The splash must not survive that.
        window.setTimeout(reveal, 1500);
    };
    if (reactVideo.readyState >= 1) finish();
    else {
        reactVideo.addEventListener('loadedmetadata', finish, { once: true });
        window.setTimeout(finish, 500);
    }
}
