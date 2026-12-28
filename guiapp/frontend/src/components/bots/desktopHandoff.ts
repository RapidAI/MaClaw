// One login or captcha handoff. The person operates the desktop once, then
// one continue gives it back. The same reason must not open a second task.

const MACHINE_ATTENTION = /^(login_wall|captcha_widget|mfa|login_qr|payment_confirm|consent_dialog|computer_takeover|login)$/i;

export function isMachineAttention(text: string | undefined | null): boolean {
    return MACHINE_ATTENTION.test(String(text || '').trim());
}

function scriptOf(lang: string): 'en' | 'hant' | 'hans' {
    const value = (lang || '').toLowerCase();
    if (value.startsWith('en')) return 'en';
    if (value.includes('hant') || value === 'zh-tw' || value === 'zh-hk') return 'hant';
    return 'hans';
}

// A reason code is not something to show. The person sees what to do instead.
export function visibleDesktopText(content: string, lang: string): string {
    const text = content || '';
    if (!isMachineAttention(text)) return text;
    const script = scriptOf(lang);
    const reason = text.trim().toLowerCase();
    if (reason === 'captcha_widget') {
        if (script === 'en') return 'Finish the check on this screen — drag the slider or complete the puzzle. Then press Verified, continue.';
        if (script === 'hant') return '請直接在這個畫面裡完成驗證（拖動滑塊或拼圖）。完成後點「驗證完成，繼續」。';
        return '请直接在这个画面里完成验证（拖动滑块或拼图）。完成后点「验证完成，继续」。';
    }
    if (reason === 'payment_confirm') {
        if (script === 'en') return "This step is payment. Press the desktop panel's Take control first, check the order and amount in this desktop browser, pay there, then press Hand back to MBot. The bot verifies the result after that.";
        if (script === 'hant') return '這一步是支付。請先點「人類接管」，在這個桌面的瀏覽器裡核對訂單和金額並完成支付；支付後再點「交還給 MBot」，bot 會接著核驗結果。';
        return '这一步是支付。请先点「人类接管」，在这个桌面的浏览器里核对订单和金额并完成支付；支付后再点「交还给 MBot」，bot 会接着核验结果。';
    }
    // A takeover that is not a login: the host asks for the person at the
    // computer, and the default sentence below would talk about signing in.
    if (reason === 'computer_takeover') {
        if (script === 'en') return 'This step needs you at the computer. Press Take control in the desktop panel, finish it on that screen, then press Hand back to MBot.';
        if (script === 'hant') return '這一步需要你在電腦上動手。請先點「人類接管」，在這個桌面上把這一步做完，然後點「交還給 MBot」，我接著往下做。';
        return '这一步需要你在电脑上手动做完。请先点「人类接管」，在当前桌面上完成这一步，然后点「交还给 MBot」，我接着往下做。';
    }
    if (reason === 'consent_dialog') {
        if (script === 'en') return 'This step needs your confirmation on the page. Press Take control in the desktop panel, confirm it there, then press Hand back to MBot.';
        if (script === 'hant') return '這一步需要你在頁面上確認或同意。請先點「人類接管」，在這個桌面上點確認，然後點「交還給 MBot」，我接著往下做。';
        return '这一步需要你在页面上确认或同意。请先点「人类接管」，在当前桌面上点确认，然后点「交还给 MBot」，我接着往下做。';
    }
    if (reason === 'login_qr') {
        if (script === 'en') return 'Scan the QR code in this browser to finish the sign-in. The sign-in stays here for the bot.';
        if (script === 'hant') return '請在這個桌面的瀏覽器裡掃描二維碼完成登入。登入會留在這個瀏覽器裡，完成後交還。';
        return '请在这个桌面的浏览器里扫描二维码完成登录。登录会留在这个浏览器里，完成后交还。';
    }
    if (script === 'en') return 'Finish the login or verification in this browser. The login stays here for the bot.';
    if (script === 'hant') return '請在這個桌面的瀏覽器裡完成登入或驗證。登入會留在這個瀏覽器裡，完成後交還。';
    return '请在这个桌面的浏览器里完成登录或验证。登录会留在这个浏览器里，完成后交还。';
}

// A handoff the person gave back. It belongs to the continuation that return
// started, not to a reason string: the page keeps showing the old captcha for
// a moment after the return, and a later real captcha can carry the very same
// reason code.
export type ReturnedHandoff = { at: number; reason: string };

// Long enough for the continuation's bubble or run mark to show up. Past it,
// with nothing running, the return is over and reports count again.
export const RETURNED_HANDOFF_GRACE_MS = 15_000;

export function returnedHandoffLive(closed: ReturnedHandoff | undefined, now: number, continuationAlive: boolean): boolean {
    if (!closed) return false;
    return continuationAlive || now - closed.at < RETURNED_HANDOFF_GRACE_MS;
}

// A sentence of the turn's own, rather than the reason code the page is
// still showing.
export function handoffAsksAgain(sentence: string, reason: string): boolean {
    const said = (sentence || '').trim();
    if (!said || isMachineAttention(said)) return false;
    return said !== (reason || '').trim();
}

// A settled result asks again when that turn handed the desktop back and
// said something: a sentence, or the reason code the first captcha arrives
// as. An empty result is the page the person just left, and a live picture
// is not a result. Neither asks.
export function handoffResultAsksAgain(sentence: string, _reason: string, handedOff: boolean): boolean {
    if (!handedOff) return false;
    // No sentence means the screen fields are the page the person just left.
    return (sentence || '').trim() !== '';
}

// What one desktop report means while a return is live.
// pass: says nothing about the handoff. hold: the returned episode, drop it.
// end: the return is over. A live picture never ends it, even when the code
// on that picture changes or we had not stored a code: the continuation has
// not asked. A settled result that hands the desktop back does, and so does
// an older turn that asks for something else, or an explicit quiet desktop.
export type HandoffReport = { reason: string; userControl: boolean; reported: boolean; turnStartedAt?: number; asksAgain?: boolean; settled?: boolean };
export function returnedHandoffVerdict(closed: ReturnedHandoff | undefined, report: HandoffReport): 'pass' | 'hold' | 'end' {
    if (!closed) return 'pass';
    const reason = (report.reason || '').trim();
    if (!report.userControl && reason === '') {
        if (!report.reported) return 'pass';
        // The turn's own result says the desktop is quiet. A picture of the
        // continuation going quiet is the keyboard just given back, not the
        // handoff finishing: the page can still be the captcha.
        if (report.settled) return 'end';
        const quietAt = report.turnStartedAt || 0;
        if (quietAt >= closed.at) return 'hold';
        return 'end';
    }
    if (report.asksAgain) return 'end';
    const started = report.turnStartedAt || 0;
    // This turn began with the return. Its picture is the page the person
    // just left, whatever code it still carries.
    if (started >= closed.at) return 'hold';
    if (started > 0 && reason !== '' && reason !== closed.reason) return 'end';
    return 'hold';
}

// A watch that left before the claim answered still says the keyboard is free.
// That report must not take the keyboard back.
export function watchMayRevokeGrant(watchStartedAt: number, claimedAt: number): boolean {
    if (!(claimedAt > 0)) return false;
    return watchStartedAt >= claimedAt;
}

const TRAILING_SAY_TAKEOVER_RE = /(点「接管」|點「接管」|点「人类接管」|點「人類接管」|tap Take over|Press Take control|浏览器里完成登录|瀏覽器裡完成登[入錄])/i;

/**
 * Reports whether an out-of-band trailing say notification (delivered after a
 * commitment wakeup) is asking the person to take over the desktop browser.
 */
export function trailingSayAsksTakeover(text?: string | null, messageKind?: string | null): boolean {
    if (String(messageKind || '').trim() !== 'needs_user') return false;
    return TRAILING_SAY_TAKEOVER_RE.test(String(text || ''));
}
