import { cleanup, render } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import { SkydiveWaveform, SKYDIVE_WAVE_BARS, skydiveLevelToHeight } from '../SkydiveWaveform';

afterEach(() => {
    cleanup();
});

function lastBarHeight(): string {
    const bars = document.querySelectorAll<HTMLElement>('.skydive-wave__bar');
    return bars[bars.length - 1].style.height;
}

describe('SkydiveWaveform', () => {
    it('renders the default bar count with a visible floor for silence', () => {
        render(<SkydiveWaveform levels={[]} />);
        const strip = document.querySelector('.skydive-wave');
        expect(strip).toBeTruthy();
        expect(strip!.getAttribute('aria-hidden')).toBe('true');
        expect(document.querySelectorAll('.skydive-wave__bar').length).toBe(SKYDIVE_WAVE_BARS);
        expect(lastBarHeight()).toBe('14%');
    });

    it('maps loudness into bar heights and slides the history window', () => {
        render(<SkydiveWaveform levels={[0.02, 0.5]} />);
        const bars = document.querySelectorAll<HTMLElement>('.skydive-wave__bar');
        // 0.5 * gain 7 clamps to full height.
        expect(lastBarHeight()).toBe('100%');
        // The window pads with floor bars on the left when history is short.
        expect(bars[0].style.height).toBe('14%');
        expect(bars[bars.length - 2].style.height).toBe(String(Math.round(skydiveLevelToHeight(0.02) * 100)) + '%');
    });

    it('caps the trace at the bar count, oldest falling off the left', () => {
        // Two loud samples at the HEAD of an over-long history must be the
        // ones dropped; the window keeps the newest end.
        const levels = [0.5, 0.5, ...Array.from({ length: SKYDIVE_WAVE_BARS }, () => 0.02)];
        render(<SkydiveWaveform levels={levels} />);
        const bars = document.querySelectorAll<HTMLElement>('.skydive-wave__bar');
        expect(bars.length).toBe(SKYDIVE_WAVE_BARS);
        const floorHeight = String(Math.round(skydiveLevelToHeight(0.02) * 100)) + '%';
        expect(bars[0].style.height).toBe(floorHeight);
        expect(lastBarHeight()).toBe(floorHeight);
    });

    it('treats negative and non-finite levels as silence', () => {
        expect(skydiveLevelToHeight(-1)).toBe(skydiveLevelToHeight(0));
        expect(skydiveLevelToHeight(Number.NaN)).toBe(skydiveLevelToHeight(0));
    });
});
