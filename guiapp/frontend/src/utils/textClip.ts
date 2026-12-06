/**
 * Cut a string at a character boundary.
 *
 * Characters are counted, not code units: an emoji is one character, so a
 * limit of 300 keeps 300 characters whatever they are made of. A cut that
 * landed inside a surrogate pair would leave half a character behind, which
 * renders as a replacement glyph, so a pair is kept whole or dropped whole.
 *
 * The string is walked instead of being turned into an array of characters:
 * a request can run to megabytes and the goal row re-renders on every token
 * flush.
 */
export function cutAtRune(text: string, limit: number): string {
    // A limit of zero (or less) keeps nothing. Check it before the length
    // test: slice(0, -1) would drop the last character instead.
    if (limit <= 0) return "";
    if (text.length <= limit) return text;
    let count = 0;
    let index = 0;
    while (index < text.length && count < limit) {
        const code = text.charCodeAt(index);
        // A high surrogate starts a pair: that character is two code units.
        index += code >= 0xd800 && code <= 0xdbff ? 2 : 1;
        count += 1;
    }
    return text.slice(0, index);
}
