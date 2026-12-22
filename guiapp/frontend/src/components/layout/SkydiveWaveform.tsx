import { memo, type CSSProperties, type ReactElement } from 'react';

/** Live voice waveform for the Skydive panel: a bar trace of recent
 *  microphone loudness, oldest bar on the left, newest on the right. Levels
 *  are raw RMS values from the capture clock; heights map through a floor
 *  and gain so silence still reads as a calm baseline instead of zero. */
export const SKYDIVE_WAVE_BARS = 36;

/** Silence maps to this fraction of the strip, so the baseline is visible. */
const LEVEL_FLOOR = 0.14;
/** Speech RMS sits around 0.03–0.3; this gain fills the strip by ~0.14. */
const LEVEL_GAIN = 7;

export function skydiveLevelToHeight(rms: number): number {
    if (!Number.isFinite(rms) || rms <= 0) return LEVEL_FLOOR;
    const level = Math.min(1, rms * LEVEL_GAIN);
    return LEVEL_FLOOR + (1 - LEVEL_FLOOR) * level;
}

/** Ring push shared by the rail panel and the work-card window: the newest
 *  window of SKYDIVE_WAVE_BARS levels, oldest dropped off the left. Both
 *  surfaces must use this one implementation so their traces cannot drift. */
export function appendSkydiveWaveLevel(prev: number[], rms: number): number[] {
    const next = prev.length >= SKYDIVE_WAVE_BARS ? prev.slice(prev.length - SKYDIVE_WAVE_BARS + 1) : prev.slice();
    next.push(rms);
    return next;
}

const HEIGHT_STYLES: ReadonlyArray<CSSProperties> = Array.from({ length: 101 }, (_, pct) => ({ height: `${pct}%` }));

export const SkydiveWaveform = memo(function SkydiveWaveform({ levels, bars = SKYDIVE_WAVE_BARS }: { levels: number[]; bars?: number }) {
    // The strip always shows the NEWEST window: a longer history drops its
    // oldest samples off the left edge.
    const visibleCount = Math.min(levels.length, bars);
    const start = levels.length - visibleCount;
    const offset = bars - visibleCount;
    const items: Array<ReactElement> = new Array(bars);
    for (let i = 0; i < bars; i++) {
        const level = i < offset ? 0 : levels[start + (i - offset)] ?? 0;
        const pct = Math.max(0, Math.min(100, Math.round(skydiveLevelToHeight(level) * 100)));
        items[i] = (
            <span
                key={i}
                className="skydive-wave__bar"
                style={HEIGHT_STYLES[pct]}
            />
        );
    }
    return <div className="skydive-wave" aria-hidden="true">{items}</div>;
});
