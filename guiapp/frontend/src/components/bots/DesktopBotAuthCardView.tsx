import { useEffect, useRef, useState } from 'react';
import { BrowserOpenURL } from '../../../wailsjs/runtime/runtime';
import { extractDesktopBotAuthRequest } from './desktopBotAuthCard';

export function DesktopBotAuthCardView({ content, lang = 'zh-Hans' }: { content?: string | null; lang?: string }) {
    const authReq = extractDesktopBotAuthRequest(content);
    const [copied, setCopied] = useState(false);
    const timerRef = useRef<number | null>(null);

    useEffect(() => () => {
        if (timerRef.current !== null) {
            window.clearTimeout(timerRef.current);
            timerRef.current = null;
        }
    }, []);

    if (!authReq) return null;
    const isZh = lang.startsWith('zh');

    const handleCopy = () => {
        const writeText = navigator.clipboard?.writeText;
        if (!writeText) return;
        Promise.resolve(writeText.call(navigator.clipboard, authReq.code)).then(() => {
            setCopied(true);
            if (timerRef.current !== null) window.clearTimeout(timerRef.current);
            timerRef.current = window.setTimeout(() => {
                setCopied(false);
                timerRef.current = null;
            }, 1500);
        }).catch(() => {});
    };

    return (
        <div className="desktop-bot-auth-card" data-testid="desktop-bot-auth-card">
            <div className="desktop-bot-auth-card__head">
                <span className="desktop-bot-auth-card__badge" aria-hidden="true">!</span>
                <span className="desktop-bot-auth-card__title">
                    {isZh ? `需要 ${authReq.service} 授权` : `${authReq.service} authorization required`}
                </span>
            </div>
            {authReq.code ? (
                <div className="desktop-bot-auth-card__code-row">
                    <span className="desktop-bot-auth-card__code-label">{isZh ? '验证码' : 'Code'}</span>
                    <code className="desktop-bot-auth-card__code">{authReq.code}</code>
                    <button
                        type="button"
                        className="desktop-bot-auth-card__copy"
                        onClick={handleCopy}
                    >
                        {copied ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制' : 'Copy')}
                    </button>
                </div>
            ) : null}
            <div className="desktop-bot-auth-card__actions">
                <button
                    type="button"
                    className="desktop-bot-auth-card__primary"
                    onClick={() => BrowserOpenURL(authReq.url)}
                >
                    {isZh ? `前往 ${authReq.service} 授权 →` : `Authorize ${authReq.service} →`}
                </button>
            </div>
        </div>
    );
}
