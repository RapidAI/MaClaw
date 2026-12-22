import { useEffect, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';

/**
 * G6 pointer label: a small, pointer-transparent pill shown beside the
 * 48px click circle with the action caption ("点击 保存"). The Go
 * side positions the window and pushes the text on
 * `skydive:pointer-label`; this surface only renders the latest text
 * and never takes input.
 */
export default function SkydiveLabelWindow() {
    const [text, setText] = useState('');
    useEffect(() => {
        const cancel = EventsOn('skydive:pointer-label', (payload: unknown) => {
            if (!payload || typeof payload !== 'object') return;
            const ev = payload as { text?: unknown };
            setText(typeof ev.text === 'string' ? ev.text : '');
        });
        return () => { if (typeof cancel === 'function') cancel(); };
    }, []);
    return (
        <div className="skydive-pointer-label" data-testid="skydive-pointer-label" aria-hidden="true">
            {text && <span className="skydive-pointer-label__pill">{text}</span>}
        </div>
    );
}
