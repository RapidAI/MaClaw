import { memo, useCallback, type CSSProperties } from 'react';
import { tailText } from '../../i18n/mnTail'

type AppStatusMessageBarProps = {
    status: string;
    lang: string;
    config: any;
    qqBotStatus: string;
    telegramStatus: string;
    weixinStatus: string;
    lansengerStatus: string;
    messengerStatus?: string;
    maclawLLMOnline: boolean;
    maclawLLMConfigured: boolean;
    /**
     * The limit a model request was refused for, as a stable backend code
     * (corelib/llmreason). When it is set the row names the cause instead
     * of saying the model is unreachable.
     */
    maclawLLMReasonCode?: string;
    remoteActivated: boolean;
    showLansenger?: boolean;
    navTab: string;
    settingsTab: string;
    backgroundInstallStatus: string;
    lobsterOffline: string;
    lobsterHalf: string;
    onOpenIMSettings: () => void;
    onOpenLLMSettings: () => void;
    /**
     * row — full-width strip under main content (tool pages).
     * inline — compact cluster for the AI quick-settings bar (same row as chips).
     */
    variant?: 'row' | 'inline';
};

// The reason a model request was refused, as the person reads it. The codes
// come from the backend (corelib/llmreason); the wording is ours, so the row
// stays localizable.
const LLM_LIMIT_ROW_TEXT: Record<string, { en: string; zh: string }> = {
    rate_limited: { en: 'Model rate limited, remote commands unavailable', zh: '模型被限流，远程指令不可用' },
    quota_exhausted: { en: 'Model quota used up, remote commands unavailable', zh: '模型额度已用尽，远程指令不可用' },
    credits_insufficient: { en: 'Model credits insufficient, remote commands unavailable', zh: '模型额度不足，远程指令不可用' },
    credits_required: { en: 'Model needs credits, remote commands unavailable', zh: '模型需要有效额度，远程指令不可用' },
    grant_expired: { en: 'Model grant expired, remote commands unavailable', zh: '模型授权已过期，远程指令不可用' },
    grant_queued: { en: 'Model grant not active yet, remote commands unavailable', zh: '模型授权尚未生效，远程指令不可用' },
    provider_rate_limited: { en: 'Upstream model rate limited, remote commands unavailable', zh: '上游模型被限流，远程指令不可用' },
    queue_full: { en: 'Model queue is full, remote commands unavailable', zh: '模型服务队列已满，远程指令不可用' },
};

// llmLimitReasonCodeOf reads the limit reason out of the profile panel
// state. The request path reports it directly; the probe reports it through
// the assistant's own reason code, and only when that code is a limit.
export const llmLimitReasonCodeOf = (panel: any): string => {
    const direct = String(panel?.limit_reason_code ?? '').trim();
    if (direct && LLM_LIMIT_ROW_TEXT[direct]) return direct;
    const assistantCode = String(panel?.assistant?.reason_code ?? '').trim();
    if (assistantCode && LLM_LIMIT_ROW_TEXT[assistantCode]) return assistantCode;
    return '';
};

const ROOT_STYLE_INLINE: CSSProperties = {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'flex-end',
    gap: 8,
    minWidth: 0,
    maxWidth: 'min(52%, 28rem)',
    flex: '0 1 auto',
    marginLeft: 'auto',
    overflow: 'hidden',
    fontSize: '0.72rem',
    lineHeight: 1.2,
};

const ROOT_STYLE_ROW: CSSProperties = {
    padding: '2px 20px 4px 20px',
    display: 'flex',
    justifyContent: 'space-between',
    alignItems: 'center',
    flexShrink: 0,
};

const TEXT_STYLE_INLINE_DANGER: CSSProperties = {
    color: 'var(--theme-danger, #dc1f25)',
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    flex: '0 1 auto',
};

const TEXT_STYLE_INLINE_SUCCESS: CSSProperties = {
    color: 'var(--theme-success, #11813a)',
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    flex: '0 1 auto',
};

const TEXT_STYLE_ROW_DANGER: CSSProperties = { color: 'var(--theme-danger, #dc1f25)' };
const TEXT_STYLE_ROW_SUCCESS: CSSProperties = { color: 'var(--theme-success, #11813a)' };

const SIDE_STYLE_INLINE: CSSProperties = {
    display: 'flex',
    alignItems: 'center',
    gap: 8,
    minWidth: 0,
    flexShrink: 1,
    overflow: 'hidden',
};

const SIDE_STYLE_ROW: CSSProperties = {
    display: 'flex',
    alignItems: 'center',
    gap: 10,
    minWidth: 0,
};

const WARN_STYLE_INLINE: CSSProperties = {
    fontSize: '0.72rem',
    color: 'var(--theme-text-muted, #5b6b80)',
    cursor: 'pointer',
    display: 'flex',
    alignItems: 'center',
    gap: '3px',
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    flexShrink: 1,
};

// Row variant: an informational state, not an error —
// read as a quiet status chip instead of a bare red
// line floating at the window's bottom edge.
const WARN_STYLE_ROW: CSSProperties = {
    fontSize: '0.72rem',
    color: 'var(--theme-text-secondary, #46586f)',
    cursor: 'pointer',
    display: 'inline-flex',
    alignItems: 'center',
    gap: '5px',
    minWidth: 0,
    maxWidth: '100%',
    overflow: 'hidden',
    whiteSpace: 'nowrap',
    flexShrink: 1,
    padding: '2px 10px',
    borderRadius: 'var(--radius-pill, 999px)',
    border: '1px solid var(--theme-border-subtle, #e2e9f3)',
    background: 'var(--theme-surface-muted, #f1f6fc)',
};

const INSTALL_STYLE_SUCCESS: CSSProperties = {
    fontSize: '0.75rem',
    color: 'var(--theme-success, #11813a)',
    display: 'flex',
    alignItems: 'center',
    gap: '4px',
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    flexShrink: 1,
};

const INSTALL_STYLE_MUTED: CSSProperties = {
    fontSize: '0.75rem',
    color: 'var(--theme-text-muted, #5b6b80)',
    display: 'flex',
    alignItems: 'center',
    gap: '4px',
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    flexShrink: 1,
};

export const AppStatusMessageBar = memo(({
    status,
    lang,
    config,
    qqBotStatus,
    telegramStatus,
    weixinStatus,
    lansengerStatus,
    messengerStatus = '',
    maclawLLMOnline,
    maclawLLMConfigured,
    maclawLLMReasonCode = '',
    remoteActivated,
    showLansenger = false,
    navTab,
    settingsTab,
    backgroundInstallStatus,
    lobsterOffline,
    lobsterHalf,
    onOpenIMSettings,
    onOpenLLMSettings,
    variant = 'row',
}: AppStatusMessageBarProps) => {
    const lansengerConnected = showLansenger && lansengerStatus === 'connected';
    const lansengerConfigured = showLansenger && !!config?.lansenger_enabled;
    const imConnected = qqBotStatus === 'connected' || telegramStatus === 'connected' || weixinStatus === 'connected' || lansengerConnected || messengerStatus === 'connected';
    const anyImConfigured = !!config?.qqbot_enabled || !!config?.telegram_enabled || !!config?.weixin_enabled || !!config?.messenger_enabled || lansengerConfigured;
    const showImWarning = anyImConfigured && !imConnected;
    // A limit is more specific than "the model is unreachable": it says what
    // the person has to fix, so it wins the row.
    const limitRowText = maclawLLMReasonCode && LLM_LIMIT_ROW_TEXT[maclawLLMReasonCode]
        ? tailText(lang ?? '', LLM_LIMIT_ROW_TEXT[maclawLLMReasonCode].en, LLM_LIMIT_ROW_TEXT[maclawLLMReasonCode].zh)
        : '';
    const showWarning = (!maclawLLMOnline || !remoteActivated || showImWarning || !!limitRowText) && !(navTab === 'settings' && settingsTab === 'llm');
    const isImIssue = maclawLLMOnline && remoteActivated && showImWarning;
    const handleWarningClick = useCallback(() => {
        if (isImIssue) {
            onOpenIMSettings();
        } else {
            onOpenLLMSettings();
        }
    }, [isImIssue, onOpenIMSettings, onOpenLLMSettings]);
    const statusText = String(status || '').trim();
    const installStatus = String(backgroundInstallStatus || '').trim();
    // Collapse entirely when idle so neither the tool-page strip nor the AI
    // quick-settings row reserves empty height.
    if (!statusText && !showWarning && !installStatus) {
        return null;
    }
    const successMarker = installStatus.startsWith('?') || installStatus.startsWith('??');
    const isErrorStatus = statusText.includes("Error") || statusText.includes("!");
    const inline = variant === 'inline';

    // Inline sits after chips: take only natural width (can shrink), do not compete
    // with chips for free space (flex-grow would force early chip scrolling).
    const rootStyle = inline ? ROOT_STYLE_INLINE : ROOT_STYLE_ROW;
    const textStyle = inline
        ? (isErrorStatus ? TEXT_STYLE_INLINE_DANGER : TEXT_STYLE_INLINE_SUCCESS)
        : (isErrorStatus ? TEXT_STYLE_ROW_DANGER : TEXT_STYLE_ROW_SUCCESS);
    const sideStyle = inline ? SIDE_STYLE_INLINE : SIDE_STYLE_ROW;
    const hasSide = !!(showWarning || installStatus);

    return (
        <div
            className={inline ? 'status-message status-message--inline' : 'status-message'}
            data-testid="app-status-message-bar"
            data-variant={variant}
            style={rootStyle}
        >
            {statusText ? (
                <span key={statusText} style={textStyle} title={statusText}>
                    {statusText}
                </span>
            ) : null}
            {hasSide ? <div style={sideStyle}>
                {showWarning && (
                    <span
                        style={inline ? WARN_STYLE_INLINE : WARN_STYLE_ROW}
                        onClick={handleWarningClick}
                        title={tailText(lang ?? "", 'Click to configure', '点击配置')}
                    >
                        <img src={(!maclawLLMOnline && !remoteActivated) ? lobsterOffline : lobsterHalf} alt="" className="asmb-warn-icon" />
                        <span className="asmb-ellipsis">
                            {limitRowText
                                ? limitRowText
                                : (!maclawLLMOnline
                                    ? (maclawLLMConfigured
                                        ? (tailText(lang ?? "", 'LLM unreachable, remote commands unavailable', '大模型不可达，远程指令不可用'))
                                        : (tailText(lang ?? "", 'LLM not configured, remote commands unavailable', '未配置大模型，远程指令不可用')))
                                    : !remoteActivated
                                        ? (tailText(lang ?? "", 'Mobile not registered', '手机端未注册'))
                                            : (tailText(lang ?? "", 'IM not connected', 'IM 未连接')))}
                        </span>
                    </span>
                )}
                {installStatus && (
                    <span
                        style={successMarker ? INSTALL_STYLE_SUCCESS : INSTALL_STYLE_MUTED}
                        title={installStatus}
                    >
                        {!successMarker && (
                            <span className="asmb-spinner"></span>
                        )}
                        <span className="asmb-ellipsis">{installStatus}</span>
                    </span>
                )}
            </div> : null}
        </div>
    );
});
