export interface DesktopBotAuthRequest {
    service: string;
    url: string;
    code: string;
}

const DEVICE_URL_RE = /(?:https?:\/\/)?([a-z0-9.-]+\.[a-z]{2,}\/(?:login|oauth)\/device(?:\?[^\s)）\]】"'，。；、]+)?)/i;
const USER_CODE_QUERY_RE = /[?&]user_code=([A-Z0-9]{4}-[A-Z0-9]{4})/i;
const DEVICE_CODE_INLINE_RE = /(?:验证码|授权码|code|user_code)[\s：:为是「『"']*([A-Z0-9]{4}-[A-Z0-9]{4})/i;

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

    const urlMatch = text.match(DEVICE_URL_RE);
    if (urlMatch) {
        const rawPath = urlMatch[1].replace(/[.,;:!?。，；：！？]+$/, '');
        const url = /^https?:\/\//i.test(urlMatch[0]) ? urlMatch[0].replace(/[.,;:!?。，；：！？]+$/, '') : `https://${rawPath}`;
        const code = (url.match(USER_CODE_QUERY_RE)?.[1] || text.match(DEVICE_CODE_INLINE_RE)?.[1] || '').toUpperCase();
        const lower = url.toLowerCase();
        const service = lower.includes('github.com') ? 'GitHub' : lower.includes('gitlab') ? 'GitLab' : '账号';
        return { service, url, code };
    }

    if (/github/i.test(text) && /(设备授权|确认授权|授权页面|device)/i.test(text)) {
        const code = (text.match(DEVICE_CODE_INLINE_RE)?.[1] || '').toUpperCase();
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
