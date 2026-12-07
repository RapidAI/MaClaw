import { describe, expect, it } from 'vitest';
import { localizeOnboardingRegistrationError, onboardingErrorText } from '../onboardingErrors';

// Wails v3 rejects Go binding errors with this Error subclass; `message`
// carries the bare Go text while `String()` adds the "RuntimeError:" prefix.
class RuntimeError extends Error {
    constructor(message: string) {
        super(message);
        this.name = 'RuntimeError';
    }
}

describe('onboardingErrorText', () => {
    it('uses the bare message of thrown Error instances', () => {
        expect(onboardingErrorText(new Error('INVALID_EMAIL: valid email is required'))).toBe('INVALID_EMAIL: valid email is required');
    });

    it('strips the runtime name from Wails RuntimeError instances and prefixed strings', () => {
        expect(onboardingErrorText(new RuntimeError('INVALID_EMAIL: valid email is required'))).toBe('INVALID_EMAIL: valid email is required');
        expect(onboardingErrorText('RuntimeError: INVALID_EMAIL: valid email is required')).toBe('INVALID_EMAIL: valid email is required');
        expect(onboardingErrorText('Error: boom')).toBe('boom');
    });

    it('stringifies non-Error values without dropping empty-string input', () => {
        expect(onboardingErrorText({ message: 'plain failure' })).toBe('plain failure');
        expect(onboardingErrorText({ code: 'X' })).toBe('{"code":"X"}');
        expect(onboardingErrorText('kept as-is')).toBe('kept as-is');
        expect(onboardingErrorText(null)).toBe('');
    });
});

describe('localizeOnboardingRegistrationError', () => {
    it('maps the local email validation error thrown before the hub call', () => {
        const error = new RuntimeError('INVALID_EMAIL: valid email is required');
        expect(localizeOnboardingRegistrationError(error, 'en')).toBe('Please enter a valid email address.');
        expect(localizeOnboardingRegistrationError(error, 'zh-CN')).toBe('请输入有效的邮箱地址');
        expect(localizeOnboardingRegistrationError(error, 'zh-TW')).toBe('請輸入有效的電子郵件地址');
    });

    it('maps registration and SMS codes reached through the fallthrough paths', () => {
        expect(localizeOnboardingRegistrationError('EMAIL_ALREADY_REGISTERED: Email is already registered', 'en')).toBe('This email address is already registered.');
        expect(localizeOnboardingRegistrationError('INVALID_PHONE_NUMBER: valid phone number is required', 'zh-CN')).toBe('请输入有效手机号');
        expect(localizeOnboardingRegistrationError('MACHINE_UNAUTHORIZED: registered machine credentials are required', 'en')).toContain('machine credentials are missing or expired');
    });

    it('keeps the per-day SMS limit from the detail text', () => {
        const message = 'SMS_DAILY_LIMIT_REACHED: daily limit reached (max 5 per day)';
        expect(localizeOnboardingRegistrationError(message, 'en')).toBe('Daily SMS verification limit reached (max 5 per day). Try again tomorrow or contact an administrator.');
        expect(localizeOnboardingRegistrationError(message, 'zh-CN')).toBe('今日短信验证码次数已达上限（每天最多 5 次），请明天再试或联系管理员。');
    });

    it('embeds the hub label in the mail-delivery wording', () => {
        expect(localizeOnboardingRegistrationError('MAIL_NOT_CONFIGURED: Mail delivery is not configured', 'en', { hubLabel: ' (hub.example.com)' }))
            .toBe('This Hub (hub.example.com) has not configured email delivery. Contact an administrator.');
    });

    it('passes unknown errors through with only the runtime prefix stripped', () => {
        const error = new RuntimeError('dial tcp 10.0.0.1:443: connection refused');
        expect(localizeOnboardingRegistrationError(error, 'zh-CN')).toBe('dial tcp 10.0.0.1:443: connection refused');
    });
});
