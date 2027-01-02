export interface DesktopBotAuthRequest {
    service: string;
    url: string;
    code: string;
}

const DEVICE_URL_RE = /(?:https?:\/\/)?([a-z0-9.-]+\.[a-z]{2,}\/(?:login|oauth)\/device(?:\?[^\s)）\]】"'`<>，。；、]+)?)/gi;
const USER_CODE_QUERY_RE = /[?&]user_code=([A-Z0-9]{4}-[A-Z0-9]{4})/i;
const DEVICE_CODE_INLINE_RE = /(?:验证码|授权码|code|user_code)[\s：:为是「『"']*([A-Z0-9]{4}-[A-Z0-9]{4})/gi;
// RFC 8628 device user_code format (e.g. A32E-19D0 or 3829-4017).
// For GitHub, codes are 4+4 uppercase hex; for generic OAuth device flows,
// require at least one digit so uppercase hyphenated prose (e.g. AUTO-TEST)
// does not match, and exclude YYYY-MMDD calendar dates (19xx/20xx).
const GITHUB_HEX_CODE_RE = /(?<![A-Z0-9-])(?!19\d\d-|20\d\d-)([0-9A-F]{4}-[0-9A-F]{4})(?![A-Z0-9-])/g;
const GENERIC_DEVICE_CODE_RE = /(?<![A-Z0-9-])(?!19\d\d-|20\d\d-)(?=[A-Z0-9-]*[0-9])([A-Z0-9]{4}-[A-Z0-9]{4})(?![A-Z0-9-])/g;

function lastGroupMatch(text: string, re: RegExp): string {
    let last = '';
    for (const m of text.matchAll(re)) {
        if (m[1]) last = m[1];
    }
    return last;
}

function matchDeviceCodeToken(text: string, isGitHub: boolean, pickLast = false): string {
    const primaryRe = isGitHub ? GITHUB_HEX_CODE_RE : GENERIC_DEVICE_CODE_RE;
    const primary = pickLast ? lastGroupMatch(text, primaryRe) : (Array.from(text.matchAll(primaryRe))[0]?.[1] || '');
    if (primary) return primary.toUpperCase();
    if (!isGitHub) return '';
    const fallback = pickLast ? lastGroupMatch(text, GENERIC_DEVICE_CODE_RE) : (Array.from(text.matchAll(GENERIC_DEVICE_CODE_RE))[0]?.[1] || '');
    return fallback.toUpperCase();
}

const AUTH_DONE_RE = /(授权已经恢复|授权已完成|已完成授权|授权成功|authorization\s+(?:succeeded|completed|restored))/i;
const AUTH_STILL_NEEDED_RE = /(重新授权|再次授权|还没|未完成|需要你|请.*授权|re-?authorize|still\s+need)/i;

/**
 * Extracts a prominent device-authorization call-to-action (e.g. GitHub device
 * flow URL + 8-char user code) from an assistant message so the UI can render
 * a high-visibility action card instead of burying the code inside plain text.
 */
export function extractDesktopBotAuthRequest(content?: string | null): DesktopBotAuthRequest | null {
    const text = String(content || '').trim();
    if (!text) return null;
    if (AUTH_DONE_RE.test(text) && !AUTH_STILL_NEEDED_RE.test(text)) {
        return null;
    }

    const urlMatches = Array.from(text.matchAll(DEVICE_URL_RE));
    const urlMatch = urlMatches.length > 0 ? urlMatches[urlMatches.length - 1] : null;
    if (urlMatch) {
        const rawPath = urlMatch[1].replace(/[.,;:!?。，；：！？`>]+$/, '');
        let url = /^https?:\/\//i.test(urlMatch[0]) ? urlMatch[0].replace(/[.,;:!?。，；：！？`>]+$/, '') : `https://${rawPath}`;
        const lower = url.toLowerCase();
        const isGitHub = lower.includes('github.com');
        const tailAfterUrl = urlMatch.index !== undefined ? text.slice(urlMatch.index + urlMatch[0].length) : text;
        const code = (
            url.match(USER_CODE_QUERY_RE)?.[1]
            || Array.from(tailAfterUrl.matchAll(DEVICE_CODE_INLINE_RE))[0]?.[1]
            || matchDeviceCodeToken(tailAfterUrl, isGitHub, false)
            || lastGroupMatch(text, DEVICE_CODE_INLINE_RE)
            || matchDeviceCodeToken(text, isGitHub, true)
            || ''
        ).toUpperCase();
        if (code && lower.includes('github.com/login/device') && !USER_CODE_QUERY_RE.test(url)) {
            url = `${url}${url.includes('?') ? '&' : '?'}user_code=${encodeURIComponent(code)}`;
        }
        const service = isGitHub ? 'GitHub' : lower.includes('gitlab') ? 'GitLab' : '账号';
        return { service, url, code };
    }

    if (/github/i.test(text) && /(设备授权|确认授权|授权页面|device)/i.test(text)) {
        const code = (lastGroupMatch(text, DEVICE_CODE_INLINE_RE) || matchDeviceCodeToken(text, true, true) || '').toUpperCase();
        if (code) {
            return {
                service: 'GitHub',
                url: `https://github.com/login/device?user_code=${encodeURIComponent(code)}`,
                code,
            };
        }
    }

    return null;
}
