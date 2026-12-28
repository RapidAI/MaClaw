import { Component, Fragment, type ErrorInfo, type ReactNode } from 'react';
import { localizeText } from '../../i18n';
import { formatErrorStackFrames, reportFrontendIssue } from '../../frontendIssueReport';

type Props = {
    lang: string;
    area?: string;
    children: ReactNode;
};

type State = {
    error: Error | null;
    retry: number;
};

/**
 * Keeps a render crash inside the AI assistant panel (including React #185
 * update-depth loops) from unmounting the whole application to a white screen.
 * Reports the component stack to maclaw.log and offers a retry remount.
 */
export class AIAssistantErrorBoundary extends Component<Props, State> {
    state: State = { error: null, retry: 0 };

    static getDerivedStateFromError(error: Error): Partial<State> {
        return { error };
    }

    componentDidCatch(error: Error, info: ErrorInfo) {
        const componentStack = String(info?.componentStack || '')
            .split('\n')
            .map(line => line.trim())
            .filter(Boolean)
            .slice(0, 8)
            .join(' < ')
            .slice(0, 400);
        console.error('[AIAssistantErrorBoundary]', error, info.componentStack);
        reportFrontendIssue(this.props.area || 'ai-assistant-crash', `${error?.name || 'Error'}: ${error?.message || ''}`, {
            componentStack,
            stack: formatErrorStackFrames(error?.stack),
        });
    }

    render() {
        if (!this.state.error) {
            return <Fragment key={this.state.retry}>{this.props.children}</Fragment>;
        }
        const lang = this.props.lang;
        return (
            <div
                data-testid="ai-assistant-crash"
                role="alert"
                style={{
                    display: 'flex',
                    flexDirection: 'column',
                    alignItems: 'center',
                    justifyContent: 'center',
                    gap: 12,
                    padding: 24,
                    height: '100%',
                    boxSizing: 'border-box',
                    textAlign: 'center',
                }}
            >
                <p style={{ margin: 0, fontWeight: 600 }}>
                    {localizeText(lang, 'The assistant panel hit a render error and was stopped.', '助手面板渲染出错，已自动隔离防止白屏。', '助手面板渲染出錯，已自動隔離防止白屏。')}
                </p>
                <p style={{ margin: 0, opacity: 0.72, fontSize: 12, maxWidth: 520, wordBreak: 'break-word' }}>
                    {`${this.state.error.name || 'Error'}: ${this.state.error.message || ''}`}
                </p>
                <button
                    type="button"
                    data-testid="ai-assistant-crash-retry"
                    onClick={() => this.setState(prev => ({ error: null, retry: prev.retry + 1 }))}
                    style={{
                        padding: '6px 16px',
                        borderRadius: 6,
                        border: '1px solid currentColor',
                        background: 'transparent',
                        color: 'inherit',
                        cursor: 'pointer',
                    }}
                >
                    {localizeText(lang, 'Try again', '重试', '重試')}
                </button>
            </div>
        );
    }
}
