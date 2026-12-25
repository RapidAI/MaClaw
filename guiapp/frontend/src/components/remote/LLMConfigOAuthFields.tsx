import { useState } from 'react';
import { ImportCodexAuth } from '../../../wailsjs/go/main/App';
import { ClipboardSetText } from '../../../wailsjs/runtime';
import { colors } from './styles';
import { labelStyle, type LLMProvider } from './LLMConfigPanelShared';
import { isCursorProvider, isDevEcoProvider, isGeminiUltraProvider, isKimiCodeProvider, isLobsterAIProvider, isMiniMaxCodeProvider, isQoderProvider, isTraeProvider, isWorkBuddyProvider } from './providerLogos';

type Translate = (en: string, zhHans: string, zhHant?: string) => string;

export async function copyKimiCodeUserCode(code: string): Promise<boolean> {
    const value = code.trim();
    if (!value) return false;
    try {
        return await ClipboardSetText(value) !== false;
    } catch {
        return false;
    }
}

function oauthSignInLabel(name: string, t: Translate): string {
    if (name === 'GitHub Copilot') return t('Sign in with GitHub', '\u4f7f\u7528 GitHub \u8d26\u53f7\u767b\u5f55');
    if (name === 'Anthropic') return t('Sign in with Claude.ai', '\u4f7f\u7528 Claude.ai \u8d26\u53f7\u767b\u5f55');
    if (name === 'xAI-Grok') return t('Sign in with xAI', '\u4f7f\u7528 xAI \u8d26\u53f7\u767b\u5f55');
    if (name === 'Devin') return t('Sign in with Devin', '\u4f7f\u7528 Devin \u8d26\u53f7\u767b\u5f55');
    if (isWorkBuddyProvider(name)) return t('Sign in with WorkBuddy', '\u4f7f\u7528 WorkBuddy \u8d26\u53f7\u767b\u5f55');
    if (isCursorProvider(name)) return t('Sign in with Cursor', '\u4f7f\u7528 Cursor \u8d26\u53f7\u767b\u5f55');
    if (isKimiCodeProvider(name)) return t('Sign in with Kimi Code', '\u4f7f\u7528 Kimi Code \u8d26\u53f7\u767b\u5f55');
    if (isMiniMaxCodeProvider(name)) return t('Sign in with MiniMax Code', '\u4f7f\u7528 MiniMax Code \u8d26\u53f7\u767b\u5f55');
    if (isQoderProvider(name)) return t('Sign in with Qoder', '\u4f7f\u7528 Qoder \u8d26\u53f7\u767b\u5f55');
    if (isTraeProvider(name)) return t('Sign in with Trae', '\u4f7f\u7528 Trae \u8d26\u53f7\u767b\u5f55');
    if (isLobsterAIProvider(name)) return t('Sign in with LobsterAI', '\u4f7f\u7528 LobsterAI \u8d26\u53f7\u767b\u5f55');
    if (isDevEcoProvider(name)) return t('Sign in with DevEco Code', '\u4f7f\u7528 DevEco Code \u8d26\u53f7\u767b\u5f55');
    if (isGeminiUltraProvider(name)) return t('Sign in with Gemini Ultra', '使用 Gemini Ultra 登录');
    return t('Sign in with OpenAI', '\u4f7f\u7528 OpenAI \u8d26\u53f7\u767b\u5f55');
}

export function LLMConfigOAuthFields({
    provider,
    oauthBusy,
    testFailed,
    hint,
    t,
    onLogin,
    onCancel,
    onImported,
    onImportError,
    onDevinToken,
    onOAuthClientChange,
}: {
    provider: LLMProvider;
    oauthBusy: boolean;
    testFailed: boolean;
    hint?: string;
    t: Translate;
    onLogin: () => void;
    onCancel: () => void;
    onImported: (msg: string) => Promise<void> | void;
    onImportError: (error: unknown) => void;
    onDevinToken?: (token: string) => Promise<void> | void;
    onOAuthClientChange?: (patch: { oauth_client_id?: string; oauth_client_secret?: string }) => void;
}) {
    const [devinToken, setDevinToken] = useState('');
    const [devinTokenBusy, setDevinTokenBusy] = useState(false);
    const geminiUltra = isGeminiUltraProvider(provider.name);
    return (
        <div>
            <label style={labelStyle}>{t('Authentication', '\u8ba4\u8bc1\u65b9\u5f0f')}</label>
            {geminiUltra && onOAuthClientChange ? (
                <div style={{ marginBottom: 10, display: 'flex', flexDirection: 'column', gap: 8 }}>
                    <div>
                        <label style={labelStyle}>{t('OAuth Client ID (optional)', 'OAuth Client ID（可选）')}</label>
                        <input
                            type="text"
                            value={provider.oauth_client_id || ''}
                            spellCheck={false}
                            disabled={oauthBusy}
                            placeholder={t('Leave blank to use the built-in client', '留空则使用内置客户端')}
                            onChange={e => onOAuthClientChange({ oauth_client_id: e.target.value })}
                            style={{ width: '100%', fontSize: '0.78rem', padding: '7px 10px', boxSizing: 'border-box', border: `1px solid ${colors.border}`, borderRadius: 4, background: colors.surface, color: colors.text }}
                        />
                    </div>
                    <div>
                        <label style={labelStyle}>{t('OAuth Client Secret (optional)', 'OAuth Client Secret（可选）')}</label>
                        <input
                            type="password"
                            value={provider.oauth_client_secret || ''}
                            spellCheck={false}
                            disabled={oauthBusy}
                            placeholder={t('Leave blank for PKCE public client', 'PKCE 公共客户端可留空')}
                            onChange={e => onOAuthClientChange({ oauth_client_secret: e.target.value })}
                            style={{ width: '100%', fontSize: '0.78rem', padding: '7px 10px', boxSizing: 'border-box', border: `1px solid ${colors.border}`, borderRadius: 4, background: colors.surface, color: colors.text }}
                        />
                    </div>
                    <p style={{ fontSize: '0.68rem', color: colors.textMuted, margin: 0, lineHeight: 1.4 }}>
                        {t(
                            'Signs in with the Google AI Ultra plan using a built-in Google desktop OAuth client (PKCE + DPoP). Leave both fields blank to use it; a custom client can be supplied here or via MACLAW_GOOGLE_AI_ULTRA_CLIENT_ID. Requests follow the Google AI Unpaid Services terms (https://ai.google.dev/gemini-api/terms#unpaid-services): Google may log and review prompts and responses.',
                            '通过内置的 Google 桌面端 OAuth 客户端登录 Google AI Ultra 计划（PKCE + DPoP）。两项留空即可直接使用；也可在此填写自定义客户端，或通过环境变量 MACLAW_GOOGLE_AI_ULTRA_CLIENT_ID 提供。Google AI Ultra 计划的请求适用 Google AI 非付费服务条款（https://ai.google.dev/gemini-api/terms#unpaid-services）：Google 可能会记录并审查提示和回复。',
                        )}
                    </p>
                </div>
            ) : null}
            {provider.key ? (
                <div style={{
                    display: 'flex', alignItems: 'center', gap: 10,
                    padding: '8px 12px', borderRadius: 4,
                    background: colors.successBg, border: `1px solid color-mix(in srgb, ${colors.success} 30%, transparent)`,
                }}>
                    <span style={{ fontSize: '0.76rem', color: colors.success, flex: 1 }}>
                        {t('OAuth authenticated', 'OAuth \u5df2\u8ba4\u8bc1')}
                    </span>
                    <button onClick={onLogin} disabled={oauthBusy} style={{
                        fontSize: '0.72rem', padding: '4px 12px', cursor: 'pointer',
                        background: 'transparent', color: 'var(--theme-primary)',
                        border: `1px solid ${colors.primary}`, borderRadius: 4,
                        opacity: oauthBusy ? 0.5 : 1,
                    }}>
                        {oauthBusy ? (provider.name === 'xAI-Grok' || geminiUltra ? t('Waiting for browser authorization...', '\u7b49\u5f85\u6d4f\u89c8\u5668\u6388\u6743...') : t('Logging in...', '\u767b\u5f55\u4e2d...')) : t('Re-login', '\u91cd\u65b0\u767b\u5f55')}
                    </button>
                </div>
            ) : (
                <>
                    <button onClick={onLogin} disabled={oauthBusy} style={{
                        width: '100%', padding: '10px 0', fontSize: '0.8rem',
                        cursor: oauthBusy ? 'default' : 'pointer',
                        background: colors.primaryLight, color: colors.primaryDark,
                        border: `1px solid ${colors.primary}`, borderRadius: 4,
                        opacity: oauthBusy ? 0.6 : 1,
                    }}>
                        {oauthBusy
                            ? t('Waiting for browser authorization...', '\u7b49\u5f85\u6d4f\u89c8\u5668\u6388\u6743...')
                            : oauthSignInLabel(provider.name, t)}
                    </button>
                    {provider.name === 'OpenAI' && testFailed && !oauthBusy && (
                        <button onClick={async () => {
                            try {
                                const msg = await ImportCodexAuth();
                                await onImported(msg || '\u5df2\u4ece Codex \u5bfc\u5165');
                            } catch (e) {
                                onImportError(e);
                            }
                        }} style={{
                            width: '100%', padding: '8px 0', fontSize: '0.76rem',
                            cursor: 'pointer', marginTop: 6,
                            background: 'transparent', color: colors.primary,
                            border: `1px dashed ${colors.primary}`, borderRadius: 4,
                        }}>
                            {t('Import from Codex CLI (if already logged in)', '\u4ece Codex CLI \u5bfc\u5165\uff08\u5982\u5df2\u5728 Codex \u4e2d\u767b\u5f55\uff09')}
                        </button>
                    )}
                </>
            )}
            {provider.name === 'Devin' && !provider.key && onDevinToken ? (
                <div style={{ marginTop: 10 }}>
                    <label style={labelStyle}>{t('Auth token', '授权令牌')}</label>
                    <div style={{ display: 'flex', gap: 8 }}>
                        <input
                            value={devinToken}
                            spellCheck={false}
                            placeholder={t('Paste the Devin auth token', '粘贴 Devin 授权令牌')}
                            onChange={e => setDevinToken(e.target.value)}
                            style={{ flex: 1, fontSize: '0.78rem', padding: '8px 10px' }}
                        />
                        <button
                            type="button"
                            disabled={devinTokenBusy || !devinToken.trim()}
                            onClick={() => {
                                setDevinTokenBusy(true);
                                Promise.resolve(onDevinToken(devinToken))
                                    .then(() => setDevinToken(''))
                                    .catch(onImportError)
                                    .finally(() => setDevinTokenBusy(false));
                            }}
                            style={{
                                fontSize: '0.76rem', padding: '0 14px', cursor: 'pointer',
                                background: 'transparent', color: 'var(--theme-primary)',
                                border: `1px solid ${colors.primary}`, borderRadius: 4,
                            }}
                        >
                            {devinTokenBusy ? t('Signing in...', '登录中...') : t('Done', '完成')}
                        </button>
                    </div>
                    <p style={{ fontSize: '0.68rem', color: colors.textMuted, margin: '4px 0 0', lineHeight: 1.4 }}>
                        {t('From the login page, or Devin Provide auth token.', '登录页给出的令牌，或 Devin 的 Provide auth token。')}
                    </p>
                </div>
            ) : null}
            {oauthBusy && hint ? (
                <p style={{ fontSize: '0.76rem', color: colors.textSecondary, margin: '8px 0 0', lineHeight: 1.45, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
                    {hint}
                </p>
            ) : null}
            {oauthBusy && (
                <button aria-label={t('Cancel OAuth login', '\u53d6\u6d88 OAuth \u767b\u5f55')} onClick={onCancel} style={{
                    width: '100%', padding: '8px 0', fontSize: '0.76rem',
                    cursor: 'pointer', marginTop: 6,
                    background: 'transparent', color: colors.textMuted,
                    border: `1px solid ${colors.border}`, borderRadius: 4,
                }}>
                    {t('Cancel', '\u53d6\u6d88')}
                </button>
            )}
        </div>
    );
}