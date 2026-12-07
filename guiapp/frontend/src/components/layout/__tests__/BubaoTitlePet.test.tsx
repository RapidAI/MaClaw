// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render } from '@testing-library/react';
import { BubaoTitlePet } from '../BubaoTitlePet';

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
    vi.unstubAllGlobals();
    Reflect.deleteProperty(window, 'matchMedia');
});

function renderOnBar(skin: string) {
    return render(
        <header className="bubao-chat__bar">
            <BubaoTitlePet skin={skin} />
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
        expect(pet?.className).toContain('bubao-chat__avatar--walker');
        expect(document.querySelector('.bubao-chat__avatar--slot')).toBeTruthy();
        expect(document.querySelectorAll('img')).toHaveLength(1);
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/110-mc-app-shell.css'), 'utf8');
        expect(css).toMatch(/\.bubao-chat__avatar--walker\s*\{[^}]*pointer-events:\s*none/);
        expect(css).toMatch(/\.bubao-chat__avatar--walker\s*\{[^}]*will-change:\s*transform/);
        expect(css).toMatch(/\.bubao-chat__bar\s*\{[^}]*position:\s*relative/);
    });

    it('keeps another skin as a still portrait', () => {
        renderOnBar('penguin');
        expect(document.querySelector('[data-testid="bubao-title-pet"]')).toBeNull();
        const img = document.querySelector('img');
        expect(img?.getAttribute('data-animated')).toBe('false');
        expect(img?.className).toBe('bubao-chat__avatar');
        expect(img?.getAttribute('src')).toBeTruthy();
    });

    it('holds a still when motion is reduced', () => {
        stubMotion(true);
        renderOnBar('ragdoll');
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
            expect(pet.style.transform).toBe('translate3d(24px, 12px, 0)');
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
            expect(pet.style.transform).toBe('translate3d(24px, 12px, 0)');

            box.bar = 900;
            box.slotW = 40;
            box.slotL = 24;
            box.slotT = 12;
            box.bugL = 700;
            fireResize();
            expect(pet.getAttribute('data-phase')).toBe('pause');
            expect(pet.getAttribute('src')).toBe(homeSrc);
            expect(pet.style.transform).toBe('translate3d(24px, 12px, 0)');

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
});
