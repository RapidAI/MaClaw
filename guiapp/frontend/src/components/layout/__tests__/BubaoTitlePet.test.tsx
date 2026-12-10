// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render } from '@testing-library/react';
import { BubaoTitlePet, clearBubaoTitlePortraitsForTests } from '../BubaoTitlePet';

const filmGate = vi.hoisted(() => {
    let next: { frame_ms: number; frames: string[] } | null = { frame_ms: 0, frames: [] as string[] };
    const waiters: Array<(reel: { frame_ms: number; frames: string[] }) => void> = [];
    return {
        take(): Promise<{ frame_ms: number; frames: string[] }> {
            if (next) return Promise.resolve(next);
            return new Promise((resolve) => { waiters.push(resolve); });
        },
        release(reel: { frame_ms: number; frames: string[] }) {
            next = reel;
            const batch = waiters.splice(0);
            for (const resolve of batch) resolve(reel);
        },
        /** The next read waits. A resolved empty reel must not be cached as a film. */
        arm() {
            next = null;
        },
        reset() {
            next = { frame_ms: 0, frames: [] };
            const batch = waiters.splice(0);
            for (const resolve of batch) resolve({ frame_ms: 0, frames: [] });
        },
    };
});

const portraitGate = vi.hoisted(() => {
    let next: string | null = null;
    const waiters: Array<(url: string) => void> = [];
    return {
        take(): Promise<string> {
            if (next !== null) return Promise.resolve(next);
            return new Promise((resolve) => { waiters.push(resolve); });
        },
        release(url: string) {
            next = url;
            const batch = waiters.splice(0);
            for (const resolve of batch) resolve(url);
        },
        /** Drop the last release so the next read waits. Do not settle a read already waiting. */
        arm() {
            next = null;
        },
        reset() {
            next = null;
            const batch = waiters.splice(0);
            for (const resolve of batch) resolve('');
        },
    };
});

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetPetPackStateFrameDataURL: () => portraitGate.take(),
    GetPetPackPreviewDataURL: () => Promise.resolve(''),
    GetPetPackPreviewReel: () => filmGate.take(),
}));

function stubMotion(reduce: boolean) {
    const fn = (query: string) => ({
        matches: reduce && query.includes('prefers-reduced-motion'),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
    });
    window.matchMedia = fn as unknown as typeof window.matchMedia;
}

afterEach(() => {
    cleanup();
    portraitGate.reset();
    filmGate.reset();
    clearBubaoTitlePortraitsForTests();
    vi.unstubAllGlobals();
    Reflect.deleteProperty(window, 'matchMedia');
});

function strollBox(pet: Element | null): HTMLElement {
    const box = pet?.parentElement;
    if (!(box instanceof HTMLElement)) throw new Error('title pet is not hung on the walker');
    return box;
}

function renderOnBar(skin: string, animate?: boolean) {
    return render(
        <header className="bubao-chat__bar">
            <BubaoTitlePet skin={skin} animate={animate} />
            <span className="bubao-chat__bug" />
        </header>,
    );
}

describe('BubaoTitlePet', () => {
    it('walks the ragdoll and keeps a slot where the title used to sit', () => {
        renderOnBar('ragdoll');
        const pet = document.querySelector('[data-testid="bubao-title-pet"]');
        expect(pet).toBeTruthy();
        expect(pet?.getAttribute('data-animated')).toBe('true');
        expect(pet?.getAttribute('aria-hidden')).toBe('true');
        expect(strollBox(pet).className).toContain('bubao-chat__avatar--walker');
        expect(document.querySelector('.bubao-chat__avatar--slot')).toBeTruthy();
        expect(document.querySelectorAll('img')).toHaveLength(1);
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.bubao-chat__avatar--walker\s*\{[^}]*pointer-events:\s*none/);
        expect(css).toMatch(/\.bubao-chat__avatar--walker\s*\{[^}]*will-change:\s*transform/);
        expect(css).toMatch(/\.bubao-chat__bar\s*\{[^}]*position:\s*relative/);
    });

    it('hangs another skin on the bar and walks her portrait', () => {
        renderOnBar('penguin');
        const pet = document.querySelector('[data-testid="bubao-title-pet"]');
        expect(pet).toBeTruthy();
        expect(pet?.getAttribute('data-animated')).toBe('true');
        expect(pet?.getAttribute('data-reel')).toBe('portrait');
        expect(pet?.getAttribute('data-skin')).toBe('penguin');
        expect(strollBox(pet).className).toContain('bubao-chat__avatar--walker');
        expect(document.querySelector('.bubao-chat__avatar--slot')).toBeTruthy();
        expect(document.querySelectorAll('img')).toHaveLength(1);
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/@keyframes bubao-title-bob/);
        expect(css).toMatch(/\.bubao-chat__avatar--frame\[data-reel='portrait'\]/);
        expect(css).toMatch(/@keyframes bubao-title-step/);
        expect(css).toMatch(/@keyframes bubao-title-rest/);
        expect(css).toMatch(/@keyframes bubao-title-turn/);
        expect(css).toMatch(/@keyframes bubao-title-bend/);
        expect(css).toMatch(/@keyframes bubao-title-jump/);
        expect(css).toMatch(/\[data-phase='rest'\]/);
        expect(css).toMatch(/\[data-phase='turn'\]/);
        expect(css).toMatch(/\[data-phase='bend'\]/);
        expect(css).toMatch(/\[data-phase='jump'\]/);
        const pose = css.slice(
            css.indexOf('.bubao-chat__avatar--frame'),
            css.indexOf('.bubao-chat__maximize'),
        );
        expect(pose).not.toMatch(/prefers-reduced-motion/);
        expect(pose).toMatch(/animation-duration:\s*880ms\s*!important/);
        expect(pose).toMatch(/animation-duration:\s*2160ms\s*!important/);
        expect(pose).toMatch(/animation-iteration-count:\s*infinite\s*!important/);
        const restFrames = css.slice(css.indexOf('@keyframes bubao-title-rest'), css.indexOf('@keyframes bubao-title-turn'));
        expect(restFrames).toMatch(/100%\s*\{[^}]*translateY\(0\)[^}]*scale\(1,\s*1\)/);
        expect(restFrames).not.toMatch(/28%,\s*100%/);
        const jumpAt = pose.indexOf("[data-phase='jump']");
        const filmAt = pose.indexOf("[data-film='1']");
        expect(filmAt).toBeGreaterThan(jumpAt);
        expect(pose.slice(filmAt)).toMatch(/animation:\s*none\s*!important/);
    });

    it('keeps walking when the document is reported hidden and the bar has a box', () => {
        const prior = Object.getOwnPropertyDescriptor(document, 'visibilityState');
        const width = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth');
        const left = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetLeft');
        const top = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetTop');
        const waits: number[] = [];
        const realSetTimeout = window.setTimeout.bind(window);
        const realClearTimeout = window.clearTimeout.bind(window);
        try {
            Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
            Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__bar')) return 900;
                    if (this.classList.contains('bubao-chat__avatar--slot')) return 40;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetLeft', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__avatar--slot')) return 24;
                    if (this.classList.contains('bubao-chat__bug')) return 700;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetTop', {
                configurable: true,
                get() {
                    return this.classList.contains('bubao-chat__avatar--slot') ? 12 : 0;
                },
            });
            vi.stubGlobal('IntersectionObserver', class {
                constructor(cb: IntersectionObserverCallback) {
                    cb([{ isIntersecting: false, intersectionRatio: 0 } as IntersectionObserverEntry], this as unknown as IntersectionObserver);
                }
                observe() {}
                unobserve() {}
                disconnect() {}
            });
            vi.stubGlobal('setTimeout', (fn: TimerHandler, ms?: number) => {
                const delay = ms ?? 0;
                if (typeof fn === 'function' && delay >= 40) {
                    waits.push(delay);
                    return waits.length;
                }
                return realSetTimeout(fn, ms);
            });
            vi.stubGlobal('clearTimeout', (id?: number) => {
                if (typeof id === 'number' && id > 0 && id <= waits.length) return;
                realClearTimeout(id);
            });
            renderOnBar('ragdoll');
            const pet = document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');
            expect(waits.some((delay) => delay >= 600)).toBe(true);
        } finally {
            if (prior) Object.defineProperty(document, 'visibilityState', prior);
            else Reflect.deleteProperty(document, 'visibilityState');
            if (width) Object.defineProperty(HTMLElement.prototype, 'offsetWidth', width);
            if (left) Object.defineProperty(HTMLElement.prototype, 'offsetLeft', left);
            if (top) Object.defineProperty(HTMLElement.prototype, 'offsetTop', top);
        }
    });

    it('holds a still when motion is reduced', () => {
        // No app switch: the system query is the only answer available.
        stubMotion(true);
        renderOnBar('ragdoll');
        expect(document.querySelector('[data-testid="bubao-title-pet"]')).toBeNull();
        expect(document.querySelector('.bubao-chat__avatar--slot')).toBeNull();
        expect(document.querySelector('img')?.getAttribute('data-animated')).toBe('false');
    });

    it('walks when the app allows motion, even if the system reports reduced motion', () => {
        // 设置 → 宠物 decides. The system query tracks the *display's* animation
        // capability in this WebView, so it used to freeze her whenever the
        // window landed on the other monitor.
        stubMotion(true);
        renderOnBar('ragdoll', true);
        expect(document.querySelector('[data-testid="bubao-title-pet"]')).toBeTruthy();
        expect(document.querySelector('.bubao-chat__avatar--walker')).toBeTruthy();
        expect(document.querySelector('.bubao-chat__avatar--slot')).toBeTruthy();
    });

    it('holds a still when the app asks for reduced motion', () => {
        stubMotion(false);
        renderOnBar('ragdoll', false);
        expect(document.querySelector('[data-testid="bubao-title-pet"]')).toBeNull();
        expect(document.querySelector('.bubao-chat__avatar--slot')).toBeNull();
        expect(document.querySelector('img')?.getAttribute('data-animated')).toBe('false');
    });

    it('keeps her place when the bar loses its box, and still marches on a narrow bar', () => {
        const box = { bar: 900, slotW: 40, slotL: 24, slotT: 12, bugL: 700 };
        const width = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth');
        const left = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetLeft');
        const top = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetTop');
        const restore = () => {
            if (width) Object.defineProperty(HTMLElement.prototype, 'offsetWidth', width);
            if (left) Object.defineProperty(HTMLElement.prototype, 'offsetLeft', left);
            if (top) Object.defineProperty(HTMLElement.prototype, 'offsetTop', top);
        };
        const queued: FrameRequestCallback[] = [];
        const flushOne = () => {
            const cb = queued.shift();
            if (cb) cb(performance.now());
        };
        try {
            Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__bar')) return box.bar;
                    if (this.classList.contains('bubao-chat__avatar--slot')) return box.slotW;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetLeft', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__avatar--slot')) return box.slotL;
                    if (this.classList.contains('bubao-chat__bug')) return box.bugL;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetTop', {
                configurable: true,
                get() {
                    return this.classList.contains('bubao-chat__avatar--slot') ? box.slotT : 0;
                },
            });
            vi.stubGlobal('IntersectionObserver', class {
                observe() {}
                unobserve() {}
                disconnect() {}
            });
            vi.stubGlobal('ResizeObserver', class {
                cb: ResizeObserverCallback;
                constructor(cb: ResizeObserverCallback) { this.cb = cb; }
                observe() {}
                unobserve() {}
                disconnect() {}
            });
            // The component keeps one ResizeObserver. Grab its callback from the instance
            // the effect constructs. A second stub below records that instance.
            let observer: { cb: ResizeObserverCallback } | null = null;
            vi.stubGlobal('ResizeObserver', class {
                constructor(cb: ResizeObserverCallback) { observer = { cb }; }
                observe() {}
                unobserve() {}
                disconnect() {}
            });
            vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
                queued.push(cb);
                return queued.length;
            });
            vi.stubGlobal('cancelAnimationFrame', () => {});
            renderOnBar('ragdoll');
            const pet = document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');
            const homeSrc = pet.getAttribute('src');

            const fireResize = () => {
                act(() => {
                    observer?.cb([], observer as unknown as ResizeObserver);
                    flushOne();
                });
            };

            box.bar = 0;
            box.slotW = 0;
            box.slotL = 0;
            box.bugL = 0;
            fireResize();
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(pet.getAttribute('src')).toBe(homeSrc);
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');

            box.bar = 900;
            box.slotW = 40;
            box.slotL = 24;
            box.slotT = 12;
            box.bugL = 700;
            fireResize();
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(pet.getAttribute('src')).toBe(homeSrc);
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');

            // A visible bar that cannot fit the trip still marches. Width stays non-zero.
            box.bar = 200;
            box.bugL = 50;
            fireResize();
            expect(pet.getAttribute('data-phase')).toBe('march');
            expect(pet.getAttribute('src')).not.toBe(homeSrc);
        } finally {
            restore();
        }
    });

    it('shows the stand pose through the pause after an act at the far end', () => {
        const box = { bar: 900, slotW: 40, slotL: 24, slotT: 12, bugL: 162 };
        const width = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth');
        const left = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetLeft');
        const top = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetTop');
        const restore = () => {
            if (width) Object.defineProperty(HTMLElement.prototype, 'offsetWidth', width);
            if (left) Object.defineProperty(HTMLElement.prototype, 'offsetLeft', left);
            if (top) Object.defineProperty(HTMLElement.prototype, 'offsetTop', top);
        };
        let now = 10000;
        const queued: { id: number; cb: FrameRequestCallback }[] = [];
        let rafId = 0;
        let timer: { fn: () => void; at: number; id: number } | null = null;
        let timerId = 0;
        const realSetTimeout = window.setTimeout.bind(window);
        const realClearTimeout = window.clearTimeout.bind(window);
        const random = vi.spyOn(Math, 'random').mockReturnValue(0);
        const clock = vi.spyOn(performance, 'now').mockImplementation(() => now);
        const flushOne = (step = 80) => {
            const item = queued.shift();
            if (!item) throw new Error('no frame queued');
            now += step;
            act(() => item.cb(now));
        };
        const fireTimer = () => {
            if (!timer || now < timer.at) return;
            const fn = timer.fn;
            timer = null;
            act(() => fn());
        };
        try {
            Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__bar')) return box.bar;
                    if (this.classList.contains('bubao-chat__avatar--slot')) return box.slotW;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetLeft', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__avatar--slot')) return box.slotL;
                    if (this.classList.contains('bubao-chat__bug')) return box.bugL;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetTop', {
                configurable: true,
                get() {
                    return this.classList.contains('bubao-chat__avatar--slot') ? box.slotT : 0;
                },
            });
            vi.stubGlobal('IntersectionObserver', class {
                observe() {}
                unobserve() {}
                disconnect() {}
            });
            vi.stubGlobal('ResizeObserver', class {
                observe() {}
                unobserve() {}
                disconnect() {}
            });
            vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
                rafId += 1;
                queued.push({ id: rafId, cb });
                return rafId;
            });
            vi.stubGlobal('cancelAnimationFrame', (id: number) => {
                const index = queued.findIndex((item) => item.id === id);
                if (index >= 0) queued.splice(index, 1);
            });
            vi.stubGlobal('setTimeout', (fn: TimerHandler, ms?: number) => {
                const delay = ms ?? 0;
                if (typeof fn === 'function' && delay >= 40) {
                    timerId += 1;
                    const id = timerId;
                    timer = { fn: () => fn(), at: now + delay, id };
                    return id;
                }
                return realSetTimeout(fn, ms);
            });
            vi.stubGlobal('clearTimeout', (id?: number) => {
                if (timer && timer.id === id) {
                    timer = null;
                    return;
                }
                realClearTimeout(id);
            });
            renderOnBar('ragdoll');
            const pet = document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            const homeSrc = pet.getAttribute('src');
            expect(pet.getAttribute('data-phase')).toBe('pause');

            now += 700;
            fireTimer();
            expect(pet.getAttribute('data-phase')).toBe('pause');

            let guard = 0;
            while (pet.getAttribute('data-phase') !== 'rest') {
                flushOne();
                guard += 1;
                expect(guard).toBeLessThan(40);
            }
            expect(pet.getAttribute('src')).not.toBe(homeSrc);

            flushOne(5000);
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(pet.getAttribute('src')).toBe(homeSrc);
            expect(strollBox(pet).style.transform).toBe('translate3d(112px, 12px, 0)');

            const held = strollBox(pet).style.transform;
            now += 200;
            fireTimer();
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(pet.getAttribute('src')).toBe(homeSrc);
            expect(strollBox(pet).style.transform).toBe(held);
        } finally {
            random.mockRestore();
            clock.mockRestore();
            restore();
        }
    });

    it('stops the stroll when reduced motion turns on', () => {
        let listener: (() => void) | null = null;
        const mq = {
            matches: false,
            media: '(prefers-reduced-motion: reduce)',
            addEventListener: (_type: string, fn: () => void) => { listener = fn; },
            removeEventListener: () => { listener = null; },
            dispatchEvent: () => false,
        };
        window.matchMedia = ((query: string) => (
            query.includes('prefers-reduced-motion') ? mq : { ...mq, matches: false }
        )) as unknown as typeof window.matchMedia;
        renderOnBar('ragdoll');
        expect(document.querySelector('[data-testid="bubao-title-pet"]')).toBeTruthy();
        mq.matches = true;
        act(() => { listener?.(); });
        expect(document.querySelector('[data-testid="bubao-title-pet"]')).toBeNull();
        expect(document.querySelector('img')?.getAttribute('data-animated')).toBe('false');
    });

    it('shows the pack portrait when motion is reduced', async () => {
        stubMotion(true);
        renderOnBar('still-fox');
        const img = document.querySelector('img') as HTMLImageElement;
        expect(img.getAttribute('data-animated')).toBe('false');
        const before = img.getAttribute('src');
        await act(async () => {
            portraitGate.release('data:image/png;base64,stillfox');
            await Promise.resolve();
            await Promise.resolve();
        });
        expect(img.getAttribute('src')).toBe('data:image/png;base64,stillfox');
        expect(img.getAttribute('src')).not.toBe(before);
        expect(document.querySelector('[data-testid="bubao-title-pet"]')).toBeNull();
    });

    it('keeps her place when the portrait arrives, and sleeps the opening stand', async () => {
        const width = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth');
        const left = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetLeft');
        const top = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetTop');
        const restore = () => {
            if (width) Object.defineProperty(HTMLElement.prototype, 'offsetWidth', width);
            if (left) Object.defineProperty(HTMLElement.prototype, 'offsetLeft', left);
            if (top) Object.defineProperty(HTMLElement.prototype, 'offsetTop', top);
        };
        let now = 10000;
        const queued: { id: number; cb: FrameRequestCallback }[] = [];
        let rafId = 0;
        let timer: { fn: () => void; at: number; id: number } | null = null;
        let timerId = 0;
        const waits: number[] = [];
        const realSetTimeout = window.setTimeout.bind(window);
        const realClearTimeout = window.clearTimeout.bind(window);
        const random = vi.spyOn(Math, 'random').mockReturnValue(0);
        const clock = vi.spyOn(performance, 'now').mockImplementation(() => now);
        const flushOne = (step = 80) => {
            const item = queued.shift();
            if (!item) throw new Error('no frame queued');
            now += step;
            act(() => item.cb(now));
        };
        const fireTimer = () => {
            if (!timer || now < timer.at) return;
            const fn = timer.fn;
            timer = null;
            act(() => fn());
        };
        try {
            Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__bar')) return 900;
                    if (this.classList.contains('bubao-chat__avatar--slot')) return 40;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetLeft', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__avatar--slot')) return 24;
                    if (this.classList.contains('bubao-chat__bug')) return 700;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetTop', {
                configurable: true,
                get() {
                    return this.classList.contains('bubao-chat__avatar--slot') ? 12 : 0;
                },
            });
            vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
                rafId += 1;
                queued.push({ id: rafId, cb });
                return rafId;
            });
            vi.stubGlobal('cancelAnimationFrame', (id: number) => {
                const index = queued.findIndex((item) => item.id === id);
                if (index >= 0) queued.splice(index, 1);
            });
            vi.stubGlobal('setTimeout', (fn: TimerHandler, ms?: number) => {
                const delay = ms ?? 0;
                if (typeof fn === 'function' && delay >= 40) {
                    waits.push(delay);
                    timerId += 1;
                    const id = timerId;
                    timer = { fn: () => fn(), at: now + delay, id };
                    return id;
                }
                return realSetTimeout(fn, ms);
            });
            vi.stubGlobal('clearTimeout', (id?: number) => {
                if (timer && timer.id === id) {
                    timer = null;
                    return;
                }
                realClearTimeout(id);
            });
            const view = renderOnBar('stroll-fox');
            const pet = document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            expect(pet.getAttribute('data-reel')).toBe('portrait');
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');
            expect(strollBox(pet).classList.contains('is-moving')).toBe(false);
            expect(waits.some((delay) => delay >= 600)).toBe(true);

            now = 10700;
            fireTimer();
            expect(pet.getAttribute('data-phase')).toBe('pause');

            let sawWalk = false;
            let guard = 0;
            while (pet.getAttribute('data-phase') !== 'rest') {
                if (pet.getAttribute('data-phase') === 'walk') sawWalk = true;
                flushOne();
                guard += 1;
                expect(guard).toBeLessThan(40);
            }
            expect(sawWalk).toBe(true);
            expect(strollBox(pet).classList.contains('is-moving')).toBe(false);
            const traveled = strollBox(pet).style.transform;
            expect(traveled).not.toBe('translate3d(24px, 12px, 0)');
            const rolls = random.mock.calls.length;
            expect(rolls).toBeGreaterThan(0);

            await act(async () => {
                portraitGate.release('data:image/png;base64,strollfox');
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(pet.getAttribute('src')).toBe('data:image/png;base64,strollfox');
            expect(pet.getAttribute('data-phase')).toBe('rest');
            expect(strollBox(pet).style.transform).toBe(traveled);
            expect(random.mock.calls.length).toBe(rolls);

            const shown = () => document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            act(() => {
                view.rerender(
                    <header className="bubao-chat__bar">
                        <BubaoTitlePet skin="stroll-fox" />
                        <span className="bubao-chat__bug" />
                    </header>,
                );
            });
            expect(shown().isConnected).toBe(true);
            expect(shown().getAttribute('src')).toBe('data:image/png;base64,strollfox');
            expect(strollBox(shown()).style.transform).toBe(traveled);

            portraitGate.arm();
            act(() => {
                view.rerender(
                    <header className="bubao-chat__bar">
                        <BubaoTitlePet skin="stroll-owl" />
                        <span className="bubao-chat__bug" />
                    </header>,
                );
            });
            expect(shown().getAttribute('data-skin')).toBe('stroll-owl');
            expect(shown().getAttribute('src')).toBe('data:image/png;base64,strollfox');
            expect(shown().getAttribute('src')).not.toContain('maclaw-ragdoll');
            expect(shown().getAttribute('data-phase')).toBe('rest');
            expect(strollBox(shown()).style.transform).toBe(traveled);
            expect(random.mock.calls.length).toBe(rolls);

            await act(async () => {
                portraitGate.release('data:image/png;base64,strollowl');
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(shown().getAttribute('src')).toBe('data:image/png;base64,strollowl');
            expect(shown().getAttribute('data-phase')).toBe('rest');
            expect(strollBox(shown()).style.transform).toBe(traveled);
            expect(random.mock.calls.length).toBe(rolls);
        } finally {
            random.mockRestore();
            clock.mockRestore();
            restore();
        }
    });

    it('holds the portrait until its bitmap has decoded', async () => {
        stubMotion(false);
        const releases: Array<() => void> = [];
        const proto = HTMLImageElement.prototype as HTMLImageElement & { decode?: () => Promise<void> };
        const previousDecode = proto.decode;
        const previousComplete = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, 'complete');
        proto.decode = () => new Promise((resolve) => { releases.push(resolve); });
        // Bytes can be "complete" before the bitmap exists. That must not swap.
        Object.defineProperty(HTMLImageElement.prototype, 'complete', {
            configurable: true,
            get() { return true; },
        });
        try {
            renderOnBar('decode-fox');
            const shown = () => document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            const fallback = shown().getAttribute('src');
            expect(fallback).toContain('maclaw-ragdoll');
            await act(async () => {
                portraitGate.release('data:image/png;base64,decodefox');
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(shown().getAttribute('src')).toBe(fallback);
            expect(releases.length).toBeGreaterThan(0);
            await act(async () => {
                releases.splice(0).forEach((resolve) => resolve());
                await Promise.resolve();
            });
            expect(shown().getAttribute('src')).toBe('data:image/png;base64,decodefox');
            expect(document.querySelectorAll('img')).toHaveLength(1);
        } finally {
            if (previousDecode) proto.decode = previousDecode;
            // decode 在 HTMLImageElement 上是非可选方法，直接 delete 会 TS2790；
            // 转成 Record 再删，仅用于清掉上面 605 行装的 stub（2026-12-08 构建解锁）。
            else delete (proto as unknown as Record<string, unknown>).decode;
            if (previousComplete) Object.defineProperty(HTMLImageElement.prototype, 'complete', previousComplete);
        }
    });

    it('plays a pack film so the limbs move while she walks', async () => {
        const width = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth');
        const left = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetLeft');
        const top = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetTop');
        const restore = () => {
            if (width) Object.defineProperty(HTMLElement.prototype, 'offsetWidth', width);
            if (left) Object.defineProperty(HTMLElement.prototype, 'offsetLeft', left);
            if (top) Object.defineProperty(HTMLElement.prototype, 'offsetTop', top);
        };
        let now = 10000;
        const queued: { id: number; cb: FrameRequestCallback }[] = [];
        let rafId = 0;
        let timer: { fn: () => void; at: number; id: number } | null = null;
        let timerId = 0;
        const waits: number[] = [];
        const realSetTimeout = window.setTimeout.bind(window);
        const realClearTimeout = window.clearTimeout.bind(window);
        const frames = [
            'data:image/png;base64,limba',
            'data:image/png;base64,limbb',
            'data:image/png;base64,limbc',
        ];
        const random = vi.spyOn(Math, 'random').mockReturnValue(0);
        const clock = vi.spyOn(performance, 'now').mockImplementation(() => now);
        const flushOne = (step = 80) => {
            const item = queued.shift();
            if (!item) throw new Error('no frame queued');
            now += step;
            act(() => item.cb(now));
        };
        try {
            Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__bar')) return 900;
                    if (this.classList.contains('bubao-chat__avatar--slot')) return 40;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetLeft', {
                configurable: true,
                get() {
                    if (this.classList.contains('bubao-chat__avatar--slot')) return 24;
                    if (this.classList.contains('bubao-chat__bug')) return 700;
                    return 0;
                },
            });
            Object.defineProperty(HTMLElement.prototype, 'offsetTop', {
                configurable: true,
                get() {
                    return this.classList.contains('bubao-chat__avatar--slot') ? 12 : 0;
                },
            });
            vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
                rafId += 1;
                queued.push({ id: rafId, cb });
                return rafId;
            });
            vi.stubGlobal('cancelAnimationFrame', (id: number) => {
                const index = queued.findIndex((item) => item.id === id);
                if (index >= 0) queued.splice(index, 1);
            });
            vi.stubGlobal('setTimeout', (fn: TimerHandler, ms?: number) => {
                const delay = ms ?? 0;
                if (typeof fn === 'function' && delay >= 40) {
                    waits.push(delay);
                    timerId += 1;
                    const id = timerId;
                    timer = { fn: () => fn(), at: now + delay, id };
                    return id;
                }
                return realSetTimeout(fn, ms);
            });
            vi.stubGlobal('clearTimeout', (id?: number) => {
                if (timer && timer.id === id) {
                    timer = null;
                    return;
                }
                realClearTimeout(id);
            });
            filmGate.arm();
            const view = render(
                <header className="bubao-chat__bar">
                    <BubaoTitlePet skin="film-cat" animate />
                    <span className="bubao-chat__bug" />
                </header>,
            );
            const pet = document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            expect(pet.getAttribute('data-reel')).toBe('portrait');
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(pet.getAttribute('data-film')).toBeNull();
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');
            expect(waits.some((delay) => delay >= 600)).toBe(true);

            await act(async () => {
                filmGate.release({ frame_ms: 50, frames });
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(pet.getAttribute('data-film')).toBe('1');
            expect(pet.getAttribute('src')).toBe(frames[0]);
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');

            flushOne(80);
            expect(pet.getAttribute('src')).toBe(frames[1]);
            expect(pet.getAttribute('data-film')).toBe('1');
            expect(strollBox(pet).style.transform).toBe('translate3d(24px, 12px, 0)');

            let guard = 0;
            while (pet.getAttribute('data-phase') === 'pause') {
                flushOne(80);
                guard += 1;
                expect(guard).toBeLessThan(20);
            }
            expect(pet.getAttribute('data-phase')).toBe('walk');
            expect(frames).toContain(pet.getAttribute('src'));
            expect(pet.getAttribute('data-film')).toBe('1');
            expect(strollBox(pet).style.transform).not.toBe('translate3d(24px, 12px, 0)');
            const walking = pet.getAttribute('src');
            act(() => {
                view.rerender(
                    <header className="bubao-chat__bar">
                        <BubaoTitlePet skin="film-cat" animate />
                        <span className="bubao-chat__bug" />
                    </header>,
                );
            });
            const again = document.querySelector('[data-testid="bubao-title-pet"]') as HTMLImageElement;
            expect(again.getAttribute('src')).toBe(walking);
            expect(again.getAttribute('src')).not.toContain('maclaw-ragdoll');
            expect(again.getAttribute('data-film')).toBe('1');
        } finally {
            random.mockRestore();
            clock.mockRestore();
            restore();
        }
    });
});
