import { memo, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { GetPetPackPreviewDataURL, GetPetPackPreviewReel, GetPetPackStateFrameDataURL } from '../../../wailsjs/go/main/App';
import { getPetSkinOption } from '../petSkins';
import { bubaoTitleFrame, bubaoTitlePreload, bubaoTitleStand, bubaoTitleWalk } from './bubaoTitleFrames';
import {
    BUBAO_STROLL_ACT_HOLDS,
    BUBAO_STROLL_MIN_SPAN,
    BUBAO_STROLL_STOP_SELECTORS,
    createStrollState,
    stepStroll,
    strollSpan,
    type StrollSample,
    type StrollState,
} from './bubaoTitleStroll';

const SLOT_FALLBACK = 40;
/** Below this, a pause stays on the animation clock instead of a timer. */
const PAUSE_SLEEP_MS = 40;

interface Travel {
    startX: number;
    y: number;
    span: number;
    /** False when the bar has no box. A hidden tab is not a narrow bar. */
    laidOut: boolean;
}

interface Clock {
    purpose: 'pause' | 'frame' | 'measure';
    kind: 'raf' | 'timeout';
    id: number;
}

interface Painted {
    src: string;
    want: string;
    waiting: string;
    transform: string;
    phase: string;
    facing: string;
    moving: boolean;
}

/** Successful pack portraits only. A miss stays out so a later read can succeed. */
const portraitCache = new Map<string, string>();
const portraitInflight = new Map<string, Promise<string>>();

/** One idle performance: walk, run, jump, bend, sing, and the rest of that pool. */
interface TitleFilm {
    frameMs: number;
    frames: string[];
}

interface FilmClock {
    mark: string;
    epoch: number;
}

/** Successful films only. An empty reel is not cached, so a later read can succeed. */
const filmCache = new Map<string, TitleFilm>();
const filmInflight = new Map<string, Promise<TitleFilm | null>>();

function filmMarkOf(film: TitleFilm): string {
    return `${film.frameMs}:${film.frames.length}:${film.frames[0]}`;
}

/**
 * The frame whose limbs should be on screen. `adopt` starts a new film at
 * `now`. A render must not move that epoch, or a parent paint would skip ahead.
 */
function readFilmFrame(film: TitleFilm | null, now: number, clock: FilmClock, adopt: boolean): string {
    if (!film || film.frames.length < 2 || !(film.frameMs > 0)) {
        if (adopt) clock.mark = '';
        return '';
    }
    const mark = filmMarkOf(film);
    if (clock.mark !== mark) {
        if (!adopt) return film.frames[0];
        clock.mark = mark;
        clock.epoch = now;
    }
    const index = Math.floor(Math.max(0, now - clock.epoch) / film.frameMs) % film.frames.length;
    return film.frames[index] || film.frames[0];
}

function asTitleFilm(raw: { frame_ms?: number; frames?: string[] | null } | null | undefined): TitleFilm | null {
    const frames = (raw?.frames ?? []).filter((url) => typeof url === 'string' && url.startsWith('data:image/'));
    const frameMs = raw?.frame_ms ?? 0;
    if (!(frameMs > 0) || frames.length < 2) return null;
    return { frameMs, frames };
}

async function readPackFilm(skin: string): Promise<TitleFilm | null> {
    try {
        if (typeof GetPetPackPreviewReel !== 'function') return null;
        return asTitleFilm(await GetPetPackPreviewReel(skin, 'idle', 'default'));
    } catch {
        return null;
    }
}

function loadPetFilm(skin: string): Promise<TitleFilm | null> {
    const key = portraitKey(skin);
    const hit = filmCache.get(key);
    if (hit) return Promise.resolve(hit);
    const pending = filmInflight.get(key);
    if (pending) return pending;
    const job = readPackFilm(skin).then((film) => {
        if (film) filmCache.set(key, film);
        return film;
    });
    filmInflight.set(key, job);
    void job.finally(() => {
        if (filmInflight.get(key) === job) filmInflight.delete(key);
    });
    return job;
}

function nowMs(): number {
    return typeof performance !== 'undefined' ? performance.now() : Date.now();
}

/** Ms left in the act, including the frame on screen. One sleep can finish it. */
function actRemainMs(state: StrollState): number {
    const act = state.act;
    if (act === 'none') return 0;
    const holds = BUBAO_STROLL_ACT_HOLDS[act];
    let ms = Math.max(0, state.actMs);
    for (let i = state.actFrame + 1; i < holds.length; i += 1) ms += holds[i];
    return ms;
}

function prefersReducedMotion(): boolean {
    return typeof window.matchMedia === 'function'
        && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

function usePrefersReducedMotion(): boolean {
    const [reduce, setReduce] = useState(prefersReducedMotion);
    useEffect(() => {
        if (typeof window.matchMedia !== 'function') return undefined;
        const mq = window.matchMedia('(prefers-reduced-motion: reduce)');
        const onChange = () => setReduce(mq.matches);
        onChange();
        if (typeof mq.addEventListener === 'function') {
            mq.addEventListener('change', onChange);
            return () => mq.removeEventListener('change', onChange);
        }
        const legacy = mq as MediaQueryList & {
            addListener?: (listener: () => void) => void;
            removeListener?: (listener: () => void) => void;
        };
        legacy.addListener?.(onChange);
        return () => legacy.removeListener?.(onChange);
    }, []);
    return reduce;
}

/** Baked walk reels exist only for the official ragdoll. Empty and the legacy
 * clawmate id are that same character. Every other pack walks the same path.
 * A pack with a performance plays those frames, so the limbs move. A pack
 * with no reel keeps its one portrait and the stand, rest, turn, bend, and
 * jump poses. */
function titleReel(skin: string): 'ragdoll' | 'portrait' {
    const id = (skin || '').trim().toLowerCase();
    if (id === '' || id === 'ragdoll' || id === 'clawmate') return 'ragdoll';
    return 'portrait';
}

function skinStrolls(reduce: boolean): boolean {
    return !reduce;
}

function portraitKey(skin: string): string {
    return (skin || '').trim().toLowerCase();
}

async function readPackPortrait(skin: string): Promise<string> {
    try {
        if (typeof GetPetPackStateFrameDataURL === 'function') {
            const frame = await GetPetPackStateFrameDataURL(skin, 'idle', 'default');
            if (typeof frame === 'string' && frame.startsWith('data:image/')) return frame;
        }
        if (typeof GetPetPackPreviewDataURL === 'function') {
            const preview = await GetPetPackPreviewDataURL(skin);
            if (typeof preview === 'string' && preview.startsWith('data:image/')) return preview;
        }
    } catch {
        // The builtin picture still walks when the pack preview cannot be read.
    }
    return '';
}

function loadPetPortrait(skin: string): Promise<string> {
    const key = portraitKey(skin);
    const hit = portraitCache.get(key);
    if (hit) return Promise.resolve(hit);
    const pending = portraitInflight.get(key);
    if (pending) return pending;
    const job = readPackPortrait(skin).then((url) => {
        if (url.startsWith('data:image/')) portraitCache.set(key, url);
        return url;
    });
    portraitInflight.set(key, job);
    void job.finally(() => {
        if (portraitInflight.get(key) === job) portraitInflight.delete(key);
    });
    return job;
}

/** Tests share this module cache. A leaked portrait or film would skip the next load. */
export function clearBubaoTitlePortraitsForTests(): void {
    portraitCache.clear();
    portraitInflight.clear();
    filmCache.clear();
    filmInflight.clear();
}

function usePetPortrait(skin: string, reel: 'ragdoll' | 'portrait'): string {
    const fallback = getPetSkinOption(skin).image;
    const key = portraitKey(skin);
    const [src, setSrc] = useState(() => (reel === 'portrait' && portraitCache.get(key)) || fallback);
    useEffect(() => {
        if (reel !== 'portrait') return undefined;
        const hit = portraitCache.get(key);
        if (hit) {
            setSrc(hit);
            return undefined;
        }
        // Keep the picture already on screen. Putting the ragdoll fallback up
        // here flashes the wrong character between two pack skins, and again
        // when this load finishes.
        let cancelled = false;
        void loadPetPortrait(skin).then((next) => {
            if (cancelled) return;
            setSrc(next.startsWith('data:image/') ? next : fallback);
        });
        return () => {
            cancelled = true;
        };
    }, [skin, reel, fallback, key]);
    return reel === 'ragdoll' ? bubaoTitleStand : (src || fallback);
}

function requestClock(cb: (t: number) => void, purpose: Clock['purpose']): Clock {
    if (typeof requestAnimationFrame === 'function') {
        return { purpose, kind: 'raf', id: requestAnimationFrame(cb) };
    }
    return {
        purpose,
        kind: 'timeout',
        id: window.setTimeout(() => cb(nowMs()), 80),
    };
}

function cancelClock(clock: Clock | null) {
    if (!clock) return;
    if (clock.kind === 'raf' && typeof cancelAnimationFrame === 'function') cancelAnimationFrame(clock.id);
    else window.clearTimeout(clock.id);
}

function measureTravel(slot: HTMLElement, img: HTMLImageElement, bar: HTMLElement): Travel {
    // display:none (the AI tab's hidden attribute) collapses every offset to 0.
    // That is an absent box, not a bar too narrow to cross. Stepping it would
    // march her home and throw away the pause.
    if (bar.offsetWidth <= 0) return { startX: 0, y: 0, span: 0, laidOut: false };
    const width = slot.offsetWidth || img.offsetWidth || SLOT_FALLBACK;
    const startX = slot.offsetLeft;
    const y = slot.offsetTop;
    const stop = BUBAO_STROLL_STOP_SELECTORS
        .map((sel) => bar.querySelector(sel))
        .find((el): el is HTMLElement => el instanceof HTMLElement);
    const stopLeft = stop ? stop.offsetLeft : startX + width;
    return { startX, y, span: strollSpan(startX, stopLeft, width), laidOut: true };
}

const ragdollFrameSet = new Set<string>(bubaoTitlePreload);

function preloadFrame(src: string, frames: Map<string, HTMLImageElement>) {
    if (frames.has(src)) return;
    const image = new Image();
    image.src = src;
    frames.set(src, image);
    if (typeof image.decode === 'function') image.decode().catch(() => {});
}

/** Pack portraits are large. Keep the one on screen; the ragdoll reel stays. */
function dropOtherPortraits(url: string, frames: Map<string, HTMLImageElement>) {
    if (ragdollFrameSet.has(url)) return;
    for (const key of frames.keys()) {
        if (key !== url && !ragdollFrameSet.has(key)) frames.delete(key);
    }
}

/** Keep every frame of this film. A one-url eviction would drop the siblings. */
function retainFilmFrames(film: TitleFilm, frames: Map<string, HTMLImageElement>) {
    const keep = new Set(film.frames);
    for (const key of frames.keys()) {
        if (!keep.has(key) && !ragdollFrameSet.has(key)) frames.delete(key);
    }
    for (const url of film.frames) preloadFrame(url, frames);
}

/** Pictures whose bitmap is ready. `complete` only means the bytes arrived. */
const decodedPictures = new WeakSet<HTMLImageElement>();

/**
 * Swap the visible picture only once `url` can be shown. Assigning src on the
 * on-screen img starts a new decode and drops the current bitmap, so a pack
 * portrait that arrives mid-stroll blanks her for a frame. The decode happens
 * on a separate Image; the walker keeps the previous picture until it is ready.
 * A failed decode still publishes, or a later frame never replaces the old one.
 */
function commitPicture(
    img: HTMLImageElement,
    url: string,
    painted: Painted,
    frames: Map<string, HTMLImageElement>,
    stopped: { current: boolean },
    onShown: (url: string) => void,
) {
    if (!url || stopped.current) return;
    const live = img.getAttribute('src') || '';
    // Already on screen. Assigning src again starts a new decode and blanks her.
    if (live === url) {
        painted.src = url;
        painted.want = url;
        painted.waiting = '';
        return;
    }
    // The bitmap was published, then a render wrote a different src over it.
    // Put the decoded picture back. Another decode wait would leave the
    // builtin thumbnail up, and the next call would see painted.src and stop.
    if (painted.src === url) {
        img.src = url;
        painted.want = url;
        painted.waiting = '';
        onShown(url);
        return;
    }
    painted.want = url;
    let ready = frames.get(url);
    if (!ready) {
        dropOtherPortraits(url, frames);
        ready = new Image();
        ready.src = url;
        frames.set(url, ready);
    }
    const picture = ready;
    const publish = () => {
        if (stopped.current || painted.want !== url) return;
        if (img.getAttribute('src') !== url) img.src = url;
        painted.src = url;
        painted.waiting = '';
        decodedPictures.add(picture);
        onShown(url);
    };
    // `complete` flips when the bytes arrive, which for a data URL is the
    // same turn, before a bitmap exists. Assigning src then blanks the
    // walker. Wait for decode(). A pre-decoded frame swaps immediately.
    // jsdom has no decode, so the tests still swap in the same turn.
    if (typeof picture.decode !== 'function' || decodedPictures.has(picture)) {
        publish();
        return;
    }
    if (painted.waiting === url) return;
    painted.waiting = url;
    picture.decode().then(publish).catch(publish);
}

function paintPet(
    img: HTMLImageElement,
    walker: HTMLElement,
    travel: Travel,
    sample: StrollSample,
    painted: Painted,
    frames: Map<string, HTMLImageElement>,
    picture: string,
    filming: boolean,
    stopped: { current: boolean },
    onShown: (url: string) => void,
) {
    const next = picture;
    // A render can write a different src over a picture we already published.
    // Comparing only the remembered url would leave that thumbnail in place.
    // Film frames stay imperative. Publishing each one would re-render the bar.
    if (next && (next !== painted.src || (img.getAttribute('src') || '') !== next)) {
        commitPicture(img, next, painted, frames, stopped, filming ? () => {} : onShown);
    }
    if (filming) img.dataset.film = '1';
    else if (img.dataset.film) delete img.dataset.film;
    // Travel lives on the walker. A still portrait's bob is a CSS animation
    // on the picture, so that stand can sleep without freezing the bob. A
    // pack film draws its own limbs, and the whole-sprite poses stay off.
    // CSS applies the rightmost function first: mirror around the sprite,
    // then translate. Writing the mirror on the left would flip the travel.
    const flip = sample.facing === 'left' ? ' scaleX(-1)' : '';
    const transform = `translate3d(${Math.round(travel.startX + sample.x)}px, ${Math.round(travel.y)}px, 0)${flip}`;
    if (transform !== painted.transform) {
        walker.style.transform = transform;
        painted.transform = transform;
    }
    const moving = sample.phase === 'walk' || sample.phase === 'march';
    if (moving !== painted.moving) {
        walker.classList.toggle('is-moving', moving);
        painted.moving = moving;
    }
    if (sample.phase !== painted.phase) {
        img.dataset.phase = sample.phase;
        painted.phase = sample.phase;
    }
    if (sample.facing !== painted.facing) {
        img.dataset.facing = sample.facing;
        painted.facing = sample.facing;
    }
}

/**
 * Title mascot. She is taken out of the name slot and hung on the bar, then
 * walks to just before the first window button. The official ragdoll uses her
 * baked reels. Any other skin from 设置 → 宠物 walks the same path. A pack
 * with its own performance plays those frames. A pack without one plays the
 * acts on its portrait. `animate` carries the app's own motion switch;
 * without it the browser's reduced-motion query decides.
 */
export const BubaoTitlePet = memo(function BubaoTitlePet({ skin, animate }: { skin: string; animate?: boolean }) {
    const slotRef = useRef<HTMLSpanElement>(null);
    const walkerRef = useRef<HTMLSpanElement>(null);
    const imgRef = useRef<HTMLImageElement>(null);
    const reduce = usePrefersReducedMotion();
    const reel = titleReel(skin);
    const portrait = usePetPortrait(skin, reel);
    const portraitRef = useRef(portrait);
    portraitRef.current = portrait;
    // The stroll clock and the portrait swap share one picture. A fresh object
    // per effect would let a late decode paint over the skin that replaced it.
    const paintedRef = useRef<Painted>({ src: '', want: '', waiting: '', transform: '', phase: '', facing: '', moving: false });
    const framesRef = useRef(new Map<string, HTMLImageElement>());
    const stoppedRef = useRef(false);
    const filmKey = portraitKey(skin);
    const filmRef = useRef<TitleFilm | null>(null);
    const seenFilmKey = useRef<string | null>(null);
    const filmClockRef = useRef<FilmClock>({ mark: '', epoch: 0 });
    const nudgeFilmRef = useRef<((film: TitleFilm) => void) | null>(null);
    // A skin change drops the previous film before the clock effect runs, so
    // the old limbs cannot stay on the new pack. A same-skin render leaves an
    // in-flight load alone. The cache is filled only after a real reel arrives.
    if (reel !== 'portrait') {
        filmRef.current = null;
    } else if (seenFilmKey.current !== filmKey) {
        seenFilmKey.current = filmKey;
        filmRef.current = filmCache.get(filmKey) ?? null;
        filmClockRef.current.mark = '';
    } else {
        const cached = filmCache.get(filmKey);
        if (cached) filmRef.current = cached;
    }
    const liveFilm = reel === 'portrait'
        ? readFilmFrame(filmRef.current, nowMs(), filmClockRef.current, false)
        : '';
    // 设置 → 宠物 decides whether the pet moves. The browser's
    // prefers-reduced-motion query is only a fallback for callers that do not
    // pass the app's own switch: in this WebView it reports the *display's*
    // animation capability, so the mascot froze as soon as the window landed
    // on the other monitor.
    const stroll = animate === undefined ? skinStrolls(reduce) : animate;
    // The src React owns. Empty until a pack bitmap has decoded, so the
    // builtin stays up through the decode and a skin change does not flash
    // it back over the picture already on screen. Ragdoll frames stay
    // imperative: publishing every tick would re-render the bar.
    const fallback = getPetSkinOption(skin).image;
    const [packed, setPacked] = useState('');
    const shown = packed.startsWith('data:image/') ? packed : fallback;
    const publishShownRef = useRef<(url: string) => void>(() => {});
    publishShownRef.current = (url: string) => {
        if (titleReel(skin) !== 'portrait') return;
        if (url.startsWith('data:image/')) {
            setPacked((cur) => (cur === url ? cur : url));
            return;
        }
        setPacked((cur) => (cur ? '' : cur));
    };

    useLayoutEffect(() => {
        if (!stroll) return undefined;
        const img = imgRef.current;
        const walker = walkerRef.current;
        const slot = slotRef.current;
        const bar = slot?.closest('.bubao-chat__bar');
        if (!img || !walker || !slot || !(bar instanceof HTMLElement)) return undefined;

        stoppedRef.current = false;
        const frames = framesRef.current;
        const painted = paintedRef.current;
        // An in-flight decode from the previous reel must not land on this one.
        painted.src = '';
        painted.want = '';
        painted.waiting = '';
        painted.transform = '';
        painted.phase = '';
        painted.facing = '';
        painted.moving = false;
        if (reel === 'ragdoll') {
            for (const frame of bubaoTitlePreload) preloadFrame(frame, frames);
        } else if (filmRef.current && filmRef.current.frames.length > 1) {
            retainFilmFrames(filmRef.current, frames);
        }

        let state: StrollState = createStrollState();
        let travel = measureTravel(slot, img, bar);
        let last = nowMs();
        let clock: Clock | null = null;
        let measureClock: Clock | null = null;
        let parked = false;
        // Both reels share the act clock. A portrait with no performance uses
        // CSS poses. A pack film swaps a frame per tick, the same way the
        // ragdoll swaps her baked reel.
        const rng = Math.random;
        const showPacked = (url: string) => publishShownRef.current(url);
        const hasFilm = () => {
            const film = filmRef.current;
            return Boolean(film && film.frames.length > 1);
        };
        const filmUrlNow = () => readFilmFrame(reel === 'portrait' ? filmRef.current : null, nowMs(), filmClockRef.current, true);
        const paintSample = (sample: StrollSample) => {
            const filmUrl = filmUrlNow();
            const picture = reel === 'ragdoll'
                ? bubaoTitleFrame(sample.phase, sample.frame)
                : (filmUrl || portraitRef.current || painted.src);
            paintPet(img, walker, travel, sample, painted, frames, picture, Boolean(filmUrl), stoppedRef, showPacked);
        };

        const pose = (dt: number) => {
            const stepped = stepStroll(state, dt, travel.span, bubaoTitleWalk.length, rng);
            state = stepped.state;
            paintSample(stepped.sample);
            // The tick that finishes an endpoint act still reports that act's
            // last frame, while pauseMs is already the stand pause. Sleeping
            // on that sample would freeze the bend, rest, or hop for the
            // whole pause. Paint the stand before the sleep. This tick is
            // zero on purpose: it must not roll for another act.
            if (state.act === 'none' && state.pauseMs > 0 && stepped.sample.phase !== 'pause') {
                const stood = stepStroll(state, 0, travel.span, bubaoTitleWalk.length);
                state = stood.state;
                paintSample(stood.sample);
            }
        };

        // Reading bar.offsetWidth on every 60-144Hz rAF tick forces a synchronous
        // layout whenever the DOM changed in that frame. ResizeObserver already
        // calls park() when the bar hides, so throttle the fallback poll to 500ms.
        let lastWidthCheckAt = nowMs();
        const hasResizeObserver = typeof ResizeObserver === 'function';
        const onClock = (now: number) => {
            if (stoppedRef.current || parked) return;
            if (!hasResizeObserver || now - lastWidthCheckAt >= 500) {
                lastWidthCheckAt = now;
                if (bar.offsetWidth <= 0) {
                    park();
                    return;
                }
            }
            const dt = Math.max(0, now - last);
            last = now;
            pose(dt);
            arm();
        };

        const arm = () => {
            cancelClock(clock);
            clock = null;
            if (stoppedRef.current || parked) return;
            // A film has to keep ticking or one bitmap freezes for the whole
            // stand. With no film, both reels sleep a stand: the portrait bob
            // is CSS and keeps moving while this timer waits.
            if (!hasFilm() && state.act === 'none' && state.pauseMs > PAUSE_SLEEP_MS && travel.span >= BUBAO_STROLL_MIN_SPAN) {
                const wait = state.pauseMs;
                clock = {
                    purpose: 'pause',
                    kind: 'timeout',
                    id: window.setTimeout(() => onClock(nowMs()), wait),
                };
                return;
            }
            // A portrait with no film sleeps the act: one CSS pose covers the
            // hold. A pack film, like the ragdoll, swaps a frame per tick.
            // One full-hold tick finishes the act, then the zero-dt tick above
            // paints the stand before the next sleep.
            if (!hasFilm() && reel === 'portrait' && state.act !== 'none') {
                const remain = actRemainMs(state);
                if (remain > PAUSE_SLEEP_MS) {
                    clock = {
                        purpose: 'frame',
                        kind: 'timeout',
                        id: window.setTimeout(() => onClock(nowMs()), remain),
                    };
                    return;
                }
            }
            clock = requestClock((now) => onClock(now), 'frame');
        };

        const park = () => {
            if (parked || stoppedRef.current) return;
            const now = nowMs();
            if (state.act === 'none' && state.pauseMs > 0 && travel.span >= BUBAO_STROLL_MIN_SPAN) pose(Math.max(0, now - last));
            last = now;
            parked = true;
            cancelClock(clock);
            clock = null;
        };

        const wake = () => {
            if (stoppedRef.current || !parked) return;
            const next = measureTravel(slot, img, bar);
            // A bar with a box is the workbench the person is looking at.
            // document.visibilityState stays "hidden" in this WebView while
            // the window is on screen. Do not park on it. A zero-width bar
            // (the AI tab's hidden attribute) is the off-screen signal, and
            // ResizeObserver already reports that box.
            if (!next.laidOut) return;
            parked = false;
            travel = next;
            last = nowMs();
            if (state.act === 'none' && travel.span < BUBAO_STROLL_MIN_SPAN && state.pauseMs > 0) pose(16);
            else pose(0);
            arm();
        };

        const applyMeasure = () => {
            const next = measureTravel(slot, img, bar);
            if (!next.laidOut) {
                park();
                return;
            }
            if (parked) {
                wake();
                return;
            }
            const prev = travel.span;
            travel = next;
            if (prev >= BUBAO_STROLL_MIN_SPAN && travel.span < BUBAO_STROLL_MIN_SPAN) {
                pose(16);
                last = nowMs();
            } else {
                pose(0);
            }
            const wantSleep = !hasFilm() && state.act === 'none' && state.pauseMs > PAUSE_SLEEP_MS && travel.span >= BUBAO_STROLL_MIN_SPAN;
            if (wantSleep !== (clock?.purpose === 'pause')) arm();
        };

        // The film load lives outside this effect. Arriving must not restart
        // the stroll: preload the limbs, paint the current frame, and if a
        // stand is sleeping, wake the frame clock so the limbs start moving.
        nudgeFilmRef.current = (film: TitleFilm) => {
            if (stoppedRef.current) return;
            retainFilmFrames(film, frames);
            filmRef.current = film;
            if (parked) return;
            const url = filmUrlNow();
            if (url) {
                commitPicture(img, url, painted, frames, stoppedRef, () => {});
                img.dataset.film = '1';
                // One publish, not one per frame. A later skin keeps this
                // bitmap until its own picture decodes, instead of the builtin.
                publishShownRef.current(url);
            }
            if (clock?.kind === 'timeout') arm();
        };

        const scheduleMeasure = () => {
            if (measureClock || stoppedRef.current) return;
            measureClock = requestClock(() => {
                measureClock = null;
                if (stoppedRef.current) return;
                applyMeasure();
            }, 'measure');
        };

        pose(0);

        let resize: ResizeObserver | null = null;
        if (typeof ResizeObserver === 'function') {
            resize = new ResizeObserver(scheduleMeasure);
            resize.observe(bar);
            resize.observe(slot);
            const titles = bar.querySelector('.bubao-chat__titles');
            if (titles instanceof HTMLElement) resize.observe(titles);
            for (const sel of BUBAO_STROLL_STOP_SELECTORS) {
                const stop = bar.querySelector(sel);
                if (stop instanceof HTMLElement) resize.observe(stop);
            }
        }

        // Missed the first layout (the cover is still measuring): look again
        // on the next frame and once more shortly after. A bar that already
        // has a box starts now.
        scheduleMeasure();
        const retry = window.setTimeout(scheduleMeasure, 240);
        if (!travel.laidOut) parked = true;
        else arm();

        return () => {
            stoppedRef.current = true;
            nudgeFilmRef.current = null;
            cancelClock(clock);
            cancelClock(measureClock);
            window.clearTimeout(retry);
            resize?.disconnect();
        };
        // portrait is read through portraitRef. The film is read through
        // filmRef. Restarting this clock when either arrives would drop her
        // back on the home slot.
    }, [stroll, reel]);

    useLayoutEffect(() => {
        if (!stroll || reel !== 'portrait' || stoppedRef.current) return;
        const img = imgRef.current;
        if (!img) return;
        const film = filmRef.current;
        if (film && film.frames.length > 1) return;
        if (img.dataset.film) delete img.dataset.film;
        const next = portraitRef.current;
        if (!next) return;
        // Decode off the walker. Writing img.src here would drop the bitmap
        // that is already on screen, including while the opening stand sleeps.
        commitPicture(img, next, paintedRef.current, framesRef.current, stoppedRef, (url) => publishShownRef.current(url));
    }, [portrait, filmKey, stroll, reel]);

    useEffect(() => {
        if (!stroll || reel !== 'portrait') return undefined;
        const key = filmKey;
        let cancelled = false;
        const apply = (film: TitleFilm | null) => {
            if (cancelled || seenFilmKey.current !== key || !film) return;
            filmRef.current = film;
            nudgeFilmRef.current?.(film);
        };
        const hit = filmCache.get(key);
        if (hit) {
            apply(hit);
            return undefined;
        }
        void loadPetFilm(skin).then(apply);
        return () => {
            cancelled = true;
        };
    }, [skin, filmKey, stroll, reel]);

    if (!stroll) {
        return (
            <img
                className="bubao-chat__avatar"
                data-animated="false"
                data-skin={skin || 'ragdoll'}
                alt=""
                draggable={false}
                src={reel === 'portrait' ? portrait : getPetSkinOption(skin).image}
            />
        );
    }

    return (
        <>
            <span ref={slotRef} className="bubao-chat__avatar bubao-chat__avatar--slot" aria-hidden="true" />
            <span ref={walkerRef} className="bubao-chat__avatar bubao-chat__avatar--walker" aria-hidden="true">
                <img
                    ref={imgRef}
                    className="bubao-chat__avatar--frame"
                    data-testid="bubao-title-pet"
                    data-animated="true"
                    data-skin={skin || 'ragdoll'}
                    data-reel={reel}
                    data-film={liveFilm ? '1' : undefined}
                    aria-hidden="true"
                    alt=""
                    draggable={false}
                    src={reel === 'ragdoll' ? bubaoTitleStand : (liveFilm || shown)}
                />
            </span>
        </>
    );
});
