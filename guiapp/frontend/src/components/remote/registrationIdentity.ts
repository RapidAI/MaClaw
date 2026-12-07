/**
 * Validation for the onboarding "用户ID" field, which accepts either an email
 * address or a phone number.
 *
 * A scheme-qualified value ("mail:someone@qq.com", "phone:13800138000") is
 * not a bare address. The Hub defines exactly one scheme ("phone:"), and an
 * email field never accepts a prefix, so such a value is always a typo the
 * operator has to fix. It is rejected here, before any request is sent,
 * instead of being forwarded and reported back as an opaque INVALID_EMAIL.
 */

export type RegistrationIdentityProblem =
    | "ok"
    | "empty"
    | "prefixed"
    | "invalid-email"
    | "invalid-phone";

export type RegistrationIdentityCheck = {
    problem: RegistrationIdentityProblem;
    /** Lower-cased scheme prefix ("mail:") when problem === "prefixed". */
    prefix?: string;
};

// Scheme-qualified identity, e.g. "mail:someone@qq.com".
const SCHEME_PATTERN = /^([a-z][a-z0-9+.-]*):(.+)$/i;

export function splitRegistrationIdentityScheme(value: string): { scheme: string; rest: string } | null {
    const trimmed = String(value || "").trim();
    const match = SCHEME_PATTERN.exec(trimmed);
    if (!match) return null;
    return { scheme: match[1].toLowerCase(), rest: match[2].trim() };
}

/**
 * Mirror of the Hub's looksLikeRegistrationContactEmail: one "@", a dotted
 * domain, no whitespace, and no scheme prefix.
 */
export function looksLikeValidRegistrationEmail(value: string): boolean {
    const trimmed = String(value || "").trim();
    if (!trimmed) return false;
    if (/\s/.test(trimmed)) return false;
    if (splitRegistrationIdentityScheme(trimmed)) return false;
    const at = trimmed.lastIndexOf("@");
    if (at <= 0 || at >= trimmed.length - 1) return false;
    if (trimmed.slice(0, at).includes("@")) return false;
    return trimmed.slice(at + 1).includes(".");
}

/**
 * Classify a 用户ID input. Mirrors the Hub's own routing rule: a value with
 * an "@" is an email, anything else must look like a phone number.
 */
export function checkRegistrationIdentity(value: string): RegistrationIdentityCheck {
    const trimmed = String(value || "").trim();
    if (!trimmed) return { problem: "empty" };
    const scheme = splitRegistrationIdentityScheme(trimmed);
    if (scheme) return { problem: "prefixed", prefix: `${scheme.scheme}:` };
    if (trimmed.includes("@")) {
        return { problem: looksLikeValidRegistrationEmail(trimmed) ? "ok" : "invalid-email" };
    }
    const digits = trimmed.replace(/\D/g, "");
    if (digits.length >= 6 && /^[+\d\s().-]+$/.test(trimmed)) return { problem: "ok" };
    return { problem: "invalid-phone" };
}
