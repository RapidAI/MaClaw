import { describe, it, expect } from 'vitest';
import { checkRegistrationIdentity, looksLikeValidRegistrationEmail, splitRegistrationIdentityScheme } from '../registrationIdentity';

describe('registration identity validation', () => {
    it('treats a scheme-qualified email as a prefixed identity, not an address', () => {
        const check = checkRegistrationIdentity('mail:121438331@qq.com');
        expect(check.problem).toBe('prefixed');
        expect(check.prefix).toBe('mail:');
        expect(looksLikeValidRegistrationEmail('mail:121438331@qq.com')).toBe(false);
    });

    it('keeps the phone scheme out of the email field as well', () => {
        expect(checkRegistrationIdentity('phone:13800138000').problem).toBe('prefixed');
        expect(checkRegistrationIdentity('tel:13800138000').problem).toBe('prefixed');
    });

    it('splits a scheme prefix case-insensitively', () => {
        expect(splitRegistrationIdentityScheme('MAIL:someone@example.com')).toEqual({ scheme: 'mail', rest: 'someone@example.com' });
        expect(splitRegistrationIdentityScheme('someone@example.com')).toBeNull();
        expect(splitRegistrationIdentityScheme('13800138000')).toBeNull();
    });

    it('accepts plain email addresses and phone numbers', () => {
        expect(checkRegistrationIdentity('someone@example.com').problem).toBe('ok');
        expect(checkRegistrationIdentity('user+tag@example.com').problem).toBe('ok');
        expect(checkRegistrationIdentity('13800138000').problem).toBe('ok');
        expect(checkRegistrationIdentity('+86 138 0013 8000').problem).toBe('ok');
    });

    it('rejects malformed addresses and phone numbers', () => {
        expect(checkRegistrationIdentity('someone@example').problem).toBe('invalid-email');
        expect(checkRegistrationIdentity('someone @example.com').problem).toBe('invalid-email');
        expect(checkRegistrationIdentity('12345').problem).toBe('invalid-phone');
        expect(checkRegistrationIdentity('   ').problem).toBe('empty');
    });
});
