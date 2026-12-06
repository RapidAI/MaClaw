import { describe, expect, it } from 'vitest';
import { cutAtRune } from '../textClip';

describe('cutAtRune', () => {
    it('leaves short text untouched', () => {
        expect(cutAtRune('帮我修一下', 10)).toBe('帮我修一下');
        expect(cutAtRune('', 10)).toBe('');
    });

    it('cuts at the limit', () => {
        expect(cutAtRune('帮我修一下这个渲染入口', 5)).toBe('帮我修一下');
    });

    it('counts a character, not a code unit', () => {
        // An emoji is one character: a limit of two keeps it whole.
        const text = 'a\uD83D\uDE00b';
        expect(cutAtRune(text, 1)).toBe('a');
        expect(cutAtRune(text, 2)).toBe('a\uD83D\uDE00');
        expect(cutAtRune(text, 3)).toBe('a\uD83D\uDE00b');
    });

    it('does not split a surrogate pair', () => {
        // The cut lands between two characters, never inside a pair.
        const text = '\uD83D\uDE00\uD83D\uDE01';
        expect(cutAtRune(text, 1)).toBe('\uD83D\uDE00');
        expect(cutAtRune(text, 2)).toBe('\uD83D\uDE00\uD83D\uDE01');
    });

    it('keeps nothing for a limit of zero or less', () => {
        // slice(0, -1) would drop the last character instead of the whole
        // string, so the limit is checked before the length test.
        expect(cutAtRune('abcdef', 0)).toBe('');
        expect(cutAtRune('abcdef', -1)).toBe('');
        expect(cutAtRune('', 0)).toBe('');
    });
});
