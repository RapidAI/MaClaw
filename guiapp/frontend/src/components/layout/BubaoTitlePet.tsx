import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { getPetSkinOption } from '../petSkins';
import { bubaoTitleFrame, bubaoTitlePreload, bubaoTitleStand, bubaoTitleWalk } from './bubaoTitleFrames';
import {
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

function nowMs(): number {
    return typeof performance !== 'undefined' ? performance.now() : Date.now();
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

function skinStrolls(skin: string, reduce: boolean): boolean {
    return ((skin || '').trim() || 'ragdoll') === 'ragdoll' && !reduce;
}

function hiddenNow(): boolean {
    return typeof document !== 'undefined' && document.visibilityState === 'hidden';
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

function preloadFrame(src: string, frames: Map<string, HTMLImageElement>) {
    if (frames.has(src)) return;
    const image = new Image();
    image.src = src;
    frames.set(src, image);
    if (typeof image.decode === 'function') image.decode().catch(() => {});
}

function paintPet(
    img: HTMLImageElement,
    travel: Travel,
    sample: StrollSample,
    painted: { src: string; want: string; waiting: string; transform: string; phase: string; facing: string },
    frames: Map<string, HTMLImageElement>,
) {
    const next = bubaoTitleFrame(sample.phase, sample.frame);
    if (next !== painted.src) {
        painted.want = next;
        const cached = frames.get(next);
        const publish = () => {
            if (painted.want !== next) return;
            img.src = next;
            painted.src = next;
        };
        // A browser drops the current bitmap when src changes before the next
        // frame is decoded. Hold the picture until that decode finishes.
        // jsdom has no decode(); the attribute itself is the assertion.
        // No decode (jsdom) or an already-decoded bitmap: swap immediately.
        // Otherwise keep the current picture until this one is ready.
        if (!cached || typeof cached.decode !== 'function' || cached.complete) {
            publish();
        } else if (painted.waiting !== next) {
            painted.waiting = next;
            const ready = cached;
            const onReady = () => {
                if (ready.naturalWidth > 0) publish();
            };
            ready.addEventListener('load', onReady, { once: true });
            if (ready.complete) onReady();
            else ready.decode().then(onReady).catch(() => {});
        }
    }
    // CSS applies the rightmost function first: mirror around the sprite,
    // then translate. Writing the mirror on the left would flip the travel.
    const flip = sample.facing === 'left' ? ' scaleX(-1)' : '';
    const transform = `translate3d(${Math.round(travel.startX + sample.x)}px, ${Math.round(travel.y)}px, 0)${flip}`;
    if (transform !== painted.transform) {
        img.style.transform = transform;
        painted.transform = transform;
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
 * Ragdoll title mascot. She stands in the name slot, walks to just before
 * the first window button, and on the way stops to rest, look around, bend,
 * or hop. Other skins and reduced motion stay on the still portrait.
 */
export function BubaoTitlePet({ skin }: { skin: string }) {
    const slotRef = useRef<HTMLSpanElement>(null);
    const imgRef = useRef<HTMLImageElement>(null);
    const reduce = usePrefersReducedMotion();
    const stroll = skinStrolls(skin, reduce);

    useLayoutEffect(() => {
        if (!stroll) return undefined;
        const img = imgRef.current;
        const slot = slotRef.current;
        const bar = slot?.closest('.bubao-chat__bar');
        if (!img || !slot || !(bar instanceof HTMLElement)) return undefined;

        const frames = new Map<string, HTMLImageElement>();
        for (const frame of bubaoTitlePreload) preloadFrame(frame, frames);

        let state: StrollState = createStrollState();
        let travel = measureTravel(slot, img, bar);
        const painted = { src: '', want: '', waiting: '', transform: '', phase: '', facing: '' };
        let last = nowMs();
        let clock: Clock | null = null;
        let measureClock: Clock | null = null;
        let stopped = false;
        let parked = false;
        let onScreen = true;

        const pose = (dt: number) => {
            const stepped = stepStroll(state, dt, travel.span, bubaoTitleWalk.length, Math.random);
            state = stepped.state;
            paintPet(img, travel, stepped.sample, painted, frames);
            // The tick that finishes an endpoint act still reports that act's
            // last frame, while pauseMs is already the stand pause. Sleeping
            // on that sample would freeze the bend, rest, or hop for the
            // whole pause. Paint the stand before the sleep.
            if (state.act === 'none' && state.pauseMs > 0 && stepped.sample.phase !== 'pause') {
                const stood = stepStroll(state, 0, travel.span, bubaoTitleWalk.length);
                state = stood.state;
                paintPet(img, travel, stood.sample, painted, frames);
            }
        };

        const onClock = (now: number) => {
            if (stopped || parked) return;
            if (bar.offsetWidth <= 0) {
                park();
                return;
            }
            const dt = Math.max(0, now - last);
            last = now;
            pose(dt);
            arm();
        };

        const arm = () => {
            cancelClock(clock);
            clock = null;
            if (stopped || parked) return;
            if (state.act === 'none' && state.pauseMs > PAUSE_SLEEP_MS && travel.span >= BUBAO_STROLL_MIN_SPAN) {
                const wait = state.pauseMs;
                clock = {
                    purpose: 'pause',
                    kind: 'timeout',
                    id: window.setTimeout(() => onClock(nowMs()), wait),
                };
                return;
            }
            clock = requestClock((now) => onClock(now), 'frame');
        };

        const park = () => {
            if (parked || stopped) return;
            const now = nowMs();
            if (state.act === 'none' && state.pauseMs > 0 && travel.span >= BUBAO_STROLL_MIN_SPAN) pose(Math.max(0, now - last));
            last = now;
            parked = true;
            cancelClock(clock);
            clock = null;
        };

        const wake = () => {
            if (stopped || !parked || hiddenNow() || !onScreen) return;
            const next = measureTravel(slot, img, bar);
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
            const wantSleep = state.act === 'none' && state.pauseMs > PAUSE_SLEEP_MS && travel.span >= BUBAO_STROLL_MIN_SPAN;
            if (wantSleep !== (clock?.purpose === 'pause')) arm();
        };

        const scheduleMeasure = () => {
            if (measureClock || stopped) return;
            measureClock = requestClock(() => {
                measureClock = null;
                if (stopped) return;
                applyMeasure();
            }, 'measure');
        };

        pose(0);
        const onVisibility = () => {
            if (hiddenNow()) park();
            else wake();
        };
        document.addEventListener('visibilitychange', onVisibility);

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

        let intersection: IntersectionObserver | null = null;
        if (typeof IntersectionObserver === 'function') {
            intersection = new IntersectionObserver((entries) => {
                const latest = entries[entries.length - 1];
                onScreen = latest?.isIntersecting !== false;
                if (!onScreen || hiddenNow()) park();
                else wake();
            });
            intersection.observe(bar);
        }

        if (hiddenNow() || !onScreen || !travel.laidOut) parked = true;
        else arm();

        return () => {
            stopped = true;
            cancelClock(clock);
            cancelClock(measureClock);
            resize?.disconnect();
            intersection?.disconnect();
            document.removeEventListener('visibilitychange', onVisibility);
        };
    }, [stroll]);

    if (!stroll) {
        return (
            <img
                className="bubao-chat__avatar"
                data-animated="false"
                alt=""
                draggable={false}
                src={getPetSkinOption(skin).image}
            />
        );
    }

    return (
        <>
            <span ref={slotRef} className="bubao-chat__avatar bubao-chat__avatar--slot" aria-hidden="true" />
            <img
                ref={imgRef}
                className="bubao-chat__avatar bubao-chat__avatar--walker"
                data-testid="bubao-title-pet"
                data-animated="true"
                aria-hidden="true"
                alt=""
                draggable={false}
                src={bubaoTitleStand}
            />
        </>
    );
}
