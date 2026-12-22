import { useEffect, useRef, useState } from 'react';
import { SkydiveHideTextInputWindow, SkydiveSubmitTextInput } from '../../../wailsjs/go/main/App';

// G4 typed-command input: a small window opened by a global shortcut
// while Skydive works. Enter submits through the voice pipeline and
// hands focus back to the operated window; Esc dismisses without
// submitting. The input autofocuses so the shortcut alone is enough.
export default function SkydiveTextInputWindow() {
    const [draft, setDraft] = useState('');
    const inputRef = useRef<HTMLInputElement | null>(null);

    useEffect(() => {
        inputRef.current?.focus();
    }, []);

    const submit = () => {
        const text = draft.trim();
        if (!text) return;
        if (typeof SkydiveSubmitTextInput === 'function') {
            try { void Promise.resolve(SkydiveSubmitTextInput(text)).catch(() => {}); } catch { /* older binding */ }
        }
        setDraft('');
    };

    const dismiss = () => {
        if (typeof SkydiveHideTextInputWindow === 'function') {
            try { void Promise.resolve(SkydiveHideTextInputWindow()).catch(() => {}); } catch { /* older binding */ }
        }
    };

    return (
        <div className="skydive-text-input" data-testid="skydive-text-input">
            <label className="skydive-text-input__label" htmlFor="skydive-text-input-field">给 Skydive 的指令</label>
            <input
                ref={inputRef}
                id="skydive-text-input-field"
                data-testid="skydive-text-input-field"
                type="text"
                value={draft}
                placeholder="输入指令，回车发送…"
                onChange={event => setDraft(event.target.value)}
                onKeyDown={event => {
                    // Enter during IME composition confirms a candidate,
                    // not a submission.
                    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
                    if (event.key === 'Enter') submit();
                    if (event.key === 'Escape') dismiss();
                }}
            />
            <p className="skydive-text-input__hint">回车发送，Esc 关闭；发送后焦点回到正在操作的窗口</p>
        </div>
    );
}
