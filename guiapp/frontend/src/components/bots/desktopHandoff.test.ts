import { describe, expect, it } from 'vitest';
import { RETURNED_HANDOFF_GRACE_MS, handoffAsksAgain, handoffResultAsksAgain, isMachineAttention, returnedHandoffLive, returnedHandoffVerdict, trailingSayAsksTakeover, visibleDesktopText, watchMayRevokeGrant } from './desktopHandoff';

describe('desktop handoff', () => {
    it('turns a captcha reason code into a sentence the person can act on', () => {
        expect(isMachineAttention('captcha_widget')).toBe(true);
        expect(isMachineAttention('请完成验证')).toBe(false);
        expect(visibleDesktopText('captcha_widget', 'zh-Hans')).toContain('拖动滑块');
        expect(visibleDesktopText('captcha_widget', 'zh-Hant')).toContain('拖動滑塊');
        expect(visibleDesktopText('captcha_widget', 'en')).toContain('slider');
        expect(visibleDesktopText('登录好了', 'zh-Hans')).toBe('登录好了');
    });

    it('turns a payment reason into takeover-then-continue instructions', () => {
        expect(isMachineAttention('payment_confirm')).toBe(true);
        expect(visibleDesktopText('payment_confirm', 'zh-Hans')).toContain('先点「人类接管」');
        expect(visibleDesktopText('payment_confirm', 'zh-Hans')).toContain('支付后再点「交还给 MBot」');
        expect(visibleDesktopText('payment_confirm', 'zh-Hant')).toContain('人類接管');
        expect(visibleDesktopText('payment_confirm', 'en')).toContain('Take control first');
    });

    it('does not talk about signing in when the step is not a login', () => {
        // The server speaks in closed classes now, and a takeover that is
        // not a login must not read like one.
        expect(isMachineAttention('computer_takeover')).toBe(true);
        expect(visibleDesktopText('computer_takeover', 'zh-Hans')).toContain('手动做完');
        expect(visibleDesktopText('computer_takeover', 'zh-Hans')).not.toContain('登录');
        expect(visibleDesktopText('computer_takeover', 'zh-Hant')).toContain('電腦上動手');
        expect(visibleDesktopText('computer_takeover', 'en')).toContain('Take control');
        expect(visibleDesktopText('consent_dialog', 'zh-Hans')).toContain('确认或同意');
        expect(visibleDesktopText('login_qr', 'zh-Hans')).toContain('扫描二维码');
    });

    it('keeps a return alive while its continuation runs, then lets it lapse', () => {
        const closed = { at: 1_000, reason: 'captcha_widget' };
        expect(returnedHandoffLive(closed, 1_000 + RETURNED_HANDOFF_GRACE_MS - 1, false)).toBe(true);
        expect(returnedHandoffLive(closed, 1_000 + RETURNED_HANDOFF_GRACE_MS + 1, false)).toBe(false);
        expect(returnedHandoffLive(closed, 1_000_000, true)).toBe(true);
        expect(returnedHandoffLive(undefined, 0, true)).toBe(false);
    });

    it('holds the returned episode and opens a new ask from a later turn', () => {
        const closed = { at: 2_000, reason: 'captcha_widget' };
        // The watch still sees the old captcha: same episode.
        expect(returnedHandoffVerdict(closed, { reason: 'captcha_widget', userControl: true, reported: true })).toBe('hold');
        // An older job's report of the same reason: same episode.
        expect(returnedHandoffVerdict(closed, { reason: 'captcha_widget', userControl: true, reported: true, turnStartedAt: 1_500 })).toBe('hold');
        // The continuation just started. Its bubble is stamped at the return,
        // and the page still shows the captcha the person finished.
        expect(returnedHandoffVerdict(closed, { reason: 'captcha_widget', userControl: true, reported: true, turnStartedAt: 2_000 })).toBe('hold');
        expect(returnedHandoffVerdict(closed, { reason: 'captcha_widget', userControl: true, reported: true, turnStartedAt: 2_500 })).toBe('hold');
        // The continuation's picture changed code, and the click had stored
        // none. Still the page it just left, until the turn itself asks.
        expect(returnedHandoffVerdict(closed, { reason: 'login_wall', userControl: true, reported: true, turnStartedAt: 2_500 })).toBe('hold');
        expect(returnedHandoffVerdict({ at: 2_000, reason: '' }, { reason: 'captcha_widget', userControl: true, reported: true, turnStartedAt: 2_500 })).toBe('hold');
        // The continuation's first picture can already have the keyboard back
        // and no reason yet. That is not the desktop saying the handoff is over.
        expect(returnedHandoffVerdict(closed, { reason: '', userControl: false, reported: true, turnStartedAt: 2_500 })).toBe('hold');
        expect(returnedHandoffVerdict(closed, { reason: '', userControl: false, reported: true, turnStartedAt: 2_500, settled: true })).toBe('end');
        expect(handoffAsksAgain('captcha_widget', 'captcha_widget')).toBe(false);
        expect(handoffAsksAgain('又出了验证码，麻烦再拖一下。', 'captcha_widget')).toBe(true);
        // A picture of the old code does not ask. The turn ending on that
        // code does: the first captcha arrives in exactly this shape.
        expect(handoffResultAsksAgain('captcha_widget', 'captcha_widget', false)).toBe(false);
        expect(handoffResultAsksAgain('captcha_widget', 'captcha_widget', true)).toBe(true);
        expect(handoffResultAsksAgain('登录好了', 'captcha_widget', false)).toBe(false);
        expect(handoffResultAsksAgain('登录好了', 'captcha_widget', true)).toBe(true);
        expect(handoffResultAsksAgain('', 'captcha_widget', true)).toBe(false);
        // That same turn asks again: a new handoff, sentence or reason code.
        expect(returnedHandoffVerdict(closed, { reason: 'captcha_widget', userControl: true, reported: true, turnStartedAt: 2_500, asksAgain: true })).toBe('end');
        expect(returnedHandoffVerdict(closed, { reason: 'captcha_widget', userControl: true, reported: true, asksAgain: true })).toBe('end');
        // An older job asks for something else: a new handoff.
        expect(returnedHandoffVerdict(closed, { reason: 'payment_confirm', userControl: true, reported: true, turnStartedAt: 1_500 })).toBe('end');
        // An explicit quiet desktop ends it; a payload without screen fields says nothing.
        expect(returnedHandoffVerdict(closed, { reason: '', userControl: false, reported: true })).toBe('end');
        expect(returnedHandoffVerdict(closed, { reason: '', userControl: false, reported: false })).toBe('pass');
        expect(returnedHandoffVerdict(undefined, { reason: 'captcha_widget', userControl: true, reported: true })).toBe('pass');
    });

    it('ignores a watch that started before the keyboard was claimed', () => {
        expect(watchMayRevokeGrant(1_000, 2_000)).toBe(false);
        expect(watchMayRevokeGrant(2_000, 2_000)).toBe(true);
        expect(watchMayRevokeGrant(3_000, 0)).toBe(false);
    });

    it('detects out-of-band needs_user takeover notifications without false positives', () => {
        expect(trailingSayAsksTakeover('这一步需要你在当前桌面的浏览器里完成登录或验证。\n\n请在电脑上完成，或点「接管」继续。', 'needs_user')).toBe(true);
        expect(trailingSayAsksTakeover('請在這個桌面的瀏覽器裡完成登入或驗證。', 'needs_user')).toBe(true);
        expect(trailingSayAsksTakeover('這一步是支付。請先點「人類接管」，在這個桌面的瀏覽器裡核對訂單。', 'needs_user')).toBe(true);
        expect(trailingSayAsksTakeover('Press Take control in the desktop panel, confirm it there.', 'needs_user')).toBe(true);
        expect(trailingSayAsksTakeover('Finish this on the computer, or tap Take over to continue.', 'needs_user')).toBe(true);
        expect(trailingSayAsksTakeover('请在电脑上完成，或点「接管」继续。', 'outcome')).toBe(false);
        expect(trailingSayAsksTakeover('v1.0.3 已经发上去了。', 'needs_user')).toBe(false);
    });
});
