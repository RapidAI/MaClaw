import { describe, expect, it } from 'vitest';
import { capReasoningForDisplay, REASONING_DISPLAY_MAX_CHARS } from '../assistantReasoningBody';

// A real transcript was found carrying a 1,041,748-character reasoning trail.
// Every render sanitized it, every render concatenated it into a cache key, and
// every save re-serialized it — together a multi-second main-thread block when
// the assistant panel restored. The cap bounds all three.
describe('capReasoningForDisplay', () => {
    it('leaves short trails untouched', () => {
        const short = 'thinking about the answer';
        expect(capReasoningForDisplay(short)).toBe(short);
    });

    it('leaves a trail exactly at the limit untouched', () => {
        const exact = 'x'.repeat(REASONING_DISPLAY_MAX_CHARS);
        expect(capReasoningForDisplay(exact)).toBe(exact);
        expect(capReasoningForDisplay(exact).length).toBe(REASONING_DISPLAY_MAX_CHARS);
    });

    it('keeps the head and the tail, because the head states the plan', () => {
        const head = 'A'.repeat(REASONING_DISPLAY_MAX_CHARS);
        const tail = 'FINAL_ANSWER_TAIL';
        const capped = capReasoningForDisplay(head + tail);

        expect(capped.length).toBeLessThan(REASONING_DISPLAY_MAX_CHARS + 16);
        expect(capped.endsWith(tail)).toBe(true);
        // The head is kept: it is the plan the user re-reads.
        expect(capped.startsWith('A')).toBe(true);
        // The middle is what gets dropped, and it says so.
        expect(capped).toContain('\n…\n');
    });

    it('drops a head cut inside a code fence so the tail still renders', () => {
        const source = 'before\n```js\n' + 'x'.repeat(REASONING_DISPLAY_MAX_CHARS) + '\nFINAL_TAIL';
        const capped = capReasoningForDisplay(source);

        expect(capped.endsWith('FINAL_TAIL')).toBe(true);
        // The unfinished fence is gone, so the tail is not swallowed by it.
        expect(capped).not.toContain('```');
    });

    it('drops an unbalanced fence in the tail so the conclusion is not swallowed', () => {
        const source = '```js\n' + 'x'.repeat(20_000) + '\n```\nFINAL_TAIL';
        const capped = capReasoningForDisplay(source);

        expect(capped.endsWith('FINAL_TAIL')).toBe(true);
        // An unterminated fence runs to the end of the text, so the
        // conclusion would be painted as code instead of prose.
        expect(capped).not.toContain('```');
    });

    it('keeps a balanced fence pair in the tail', () => {
        const source = 'A'.repeat(9_000) + 'B'.repeat(7_000) + '```\ncode\n```';
        const capped = capReasoningForDisplay(source);

        // Two fences are balanced: the block they open still closes.
        expect((capped.match(/```/g) || [])).toHaveLength(2);
        expect(capped.endsWith('```')).toBe(true);
    });

    it('drops the odd fence marker in a tail that carries several fences', () => {
        const source = 'A'.repeat(9_000) + 'B'.repeat(7_000) + '```\ncode\n```\ntail\n```';
        const capped = capReasoningForDisplay(source);

        // Three fences are one too many. The lonely marker goes, so the words
        // after it are not swallowed by an unterminated block.
        expect((capped.match(/```/g) || [])).toHaveLength(2);
        expect(capped.trimEnd().endsWith('tail')).toBe(true);
    });

    it('keeps the tail when the head lands inside a table', () => {
        const source = '| a | b |\n| --- | --- |\n' + '| x | y |\n'.repeat(3_000) + 'FINAL_TAIL';
        const capped = capReasoningForDisplay(source);

        // The table head survives, the tail survives, and the middle is
        // marked — a cut inside a table breaks the table, not the trail.
        expect(capped.startsWith('| a | b |')).toBe(true);
        expect(capped.endsWith('FINAL_TAIL')).toBe(true);
        expect(capped).toContain('\n…\n');
    });

    it('bounds a megabyte-sized trail by three orders of magnitude', () => {
        const huge = 'reasoning '.repeat(100_000); // ~1 MB, the observed size
        expect(huge.length).toBeGreaterThan(REASONING_DISPLAY_MAX_CHARS * 50);
        expect(capReasoningForDisplay(huge).length).toBeLessThan(REASONING_DISPLAY_MAX_CHARS + 16);
    });

    it('handles empty and undefined input', () => {
        expect(capReasoningForDisplay('')).toBe('');
        // The function is typed string but callers pass undefined in practice.
        expect(capReasoningForDisplay(undefined as unknown as string)).toBe(undefined);
    });

    it('keeps a surrogate pair at the head cut whole', () => {
        const headChars = Math.floor(REASONING_DISPLAY_MAX_CHARS * 0.25);
        const tailChars = REASONING_DISPLAY_MAX_CHARS - headChars;
        // The emoji straddles the head cut: its low surrogate lands one past it.
        const source = 'A'.repeat(headChars - 1) + '😀' + 'B'.repeat(tailChars + 1);
        const capped = capReasoningForDisplay(source);

        // The pair stays whole in the head, no replacement glyph at the seam.
        expect(capped.startsWith('A'.repeat(headChars - 1) + '😀')).toBe(true);
        expect(capped).toContain('\n…\n');
        expect(capped.endsWith('B')).toBe(true);
    });

    it('keeps a surrogate pair at the tail cut whole', () => {
        const headChars = Math.floor(REASONING_DISPLAY_MAX_CHARS * 0.25);
        const tailChars = REASONING_DISPLAY_MAX_CHARS - headChars;
        // The emoji straddles the tail start: its low surrogate is the first
        // code unit of the kept tail.
        const source = 'A'.repeat(headChars) + '😀' + 'B'.repeat(tailChars - 1);
        const capped = capReasoningForDisplay(source);

        expect(capped.startsWith('A')).toBe(true);
        expect(capped).toContain('\n…\n');
        expect(capped.endsWith('😀' + 'B'.repeat(tailChars - 1))).toBe(true);
    });
});
