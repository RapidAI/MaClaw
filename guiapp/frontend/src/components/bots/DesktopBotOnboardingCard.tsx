import { useState } from 'react';

/** Post-creation welcome card: numbered options, a free-text "other" answer and a skip. */
export function DesktopBotOnboardingCard({
    question,
    options,
    otherPlaceholder,
    skipLabel,
    onPick,
    onOther,
    onSkip,
}: {
    question: string;
    options: string[];
    otherPlaceholder: string;
    skipLabel: string;
    onPick: (option: string) => void;
    onOther: (text: string) => void;
    onSkip: () => void;
}) {
    const [typed, setTyped] = useState('');

    const submitOther = () => {
        const text = typed.trim();
        if (!text) return;
        onOther(text);
        setTyped('');
    };

    return (
        <div className="desktop-bot-chat__onboarding" data-testid="desktop-bot-onboarding">
            <div className="desktop-bot-chat__onboarding-prompt" data-testid="desktop-bot-onboarding-prompt">{question}</div>
            <div className="desktop-bot-chat__onboarding-options" role="group">
                {options.map((opt, index) => (
                    <button
                        type="button"
                        key={`${index}:${opt}`}
                        className="desktop-bot-chat__onboarding-option"
                        data-testid="desktop-bot-onboarding-option"
                        onClick={() => onPick(opt)}
                    >
                        <span className="desktop-bot-chat__onboarding-num" aria-hidden="true">{index + 1}</span>
                        <span>{opt}</span>
                    </button>
                ))}
            </div>
            <div className="desktop-bot-chat__onboarding-footer">
                <span className="desktop-bot-chat__onboarding-pen" aria-hidden="true">
                    <svg viewBox="0 0 16 16">
                        <path d="M11.3 2.2a1.7 1.7 0 0 1 2.4 2.4l-7.6 7.6-3 .9.9-3 7.6-7.6Z" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" />
                    </svg>
                </span>
                <input
                    className="desktop-bot-chat__onboarding-other"
                    data-testid="desktop-bot-onboarding-other"
                    value={typed}
                    placeholder={otherPlaceholder}
                    aria-label={otherPlaceholder}
                    onChange={event => setTyped(event.target.value)}
                    onKeyDown={event => {
                        if (event.key === 'Enter') {
                            event.preventDefault();
                            submitOther();
                        }
                    }}
                />
                <button type="button" className="desktop-bot-chat__onboarding-skip" data-testid="desktop-bot-onboarding-skip" onClick={onSkip}>{skipLabel}</button>
            </div>
        </div>
    );
}
