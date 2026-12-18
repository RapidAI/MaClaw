import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { IsASRReady, SkydiveArm, SkydiveDisarm, SkydiveMicFailed, SkydiveStatus } from '../../../wailsjs/go/main/App';
import { getActiveSessionKey } from '../ai/useAIAssistant';
import { startSkydivePartialCapture } from '../ai/skydivePartialClock';
import { setSkydiveHoldsMicrophone, voiceInputBusy } from '../ai/useVoiceInput';
import { SkydiveMark } from './SidebarNavIcons';
import {
    reduceSkydiveStatus,
    SKYDIVE_INITIAL_STATE,
    type SkydiveState,
    type SkydiveStatusPayload,
} from './skydiveStatus';

const CONSENT_KEY = 'maclaw:skydive-consent';

const CONSENT_COPY = '开启后会使用麦克风；你说话或前台窗口变化时，Skydive 会读取当前前台画面和窗口文本并发送给你配置的模型服务，然后操作这个窗口。密码和付款不会代填。再按一次 Skydive 即停止。';

function errorText(err: unknown, fallback: string): string {
    const text = err instanceof Error ? err.message : String(err || '');
    return text.trim() || fallback;
}

export function SkydiveRailButton() {
    const [skydive, setSkydive] = useState<SkydiveState>(SKYDIVE_INITIAL_STATE);
    const [confirmOpen, setConfirmOpen] = useState(false);
    const [toast, setToast] = useState('');
    const phase = skydive.phase;
    const pressed = phase === 'on' || phase === 'acting';
    const active = pressed;
    const pressedRef = useRef(false);
    pressedRef.current = pressed;

    const applyStatus = useCallback((payload: unknown) => {
        if (!payload || typeof payload !== 'object') return;
        const status = payload as SkydiveStatusPayload;
        setSkydive(prev => reduceSkydiveStatus(prev, status));
    }, []);

    useEffect(() => {
        setSkydiveHoldsMicrophone(pressed);
    }, [pressed]);

    useEffect(() => {
        let off: (() => void) | undefined;
        if (typeof EventsOn === 'function') {
            const cancel = EventsOn('skydive:status', (payload: unknown) => {
                applyStatus(payload);
            });
            if (typeof cancel === 'function') off = cancel;
        }
        let stop = false;
        if (typeof SkydiveStatus === 'function') {
            void Promise.resolve(SkydiveStatus()).then(status => {
                if (!stop) applyStatus(status);
            }).catch(() => {});
        }
        return () => {
            stop = true;
            off?.();
        };
    }, [applyStatus]);

    useEffect(() => {
        if (!active) return;
        return startSkydivePartialCapture({
            onError: (err) => {
                const msg = errorText(err, 'Skydive 没能识别这句话');
                if (/skydive is off/i.test(msg)) return;
                setToast(msg);
            },
            onFatal: (err) => {
                setSkydive(prev => ({ ...prev, phase: 'off', armed: false }));
                setSkydiveHoldsMicrophone(false);
                setToast(errorText(err, '麦克风不可用，Skydive 已关闭'));
                const report = typeof SkydiveMicFailed === 'function'
                    ? SkydiveMicFailed
                    : (typeof SkydiveDisarm === 'function' ? SkydiveDisarm : null);
                if (report) {
                    void Promise.resolve(report()).then(result => {
                        if (result && typeof result === 'object') applyStatus(result);
                    }).catch(() => {});
                }
            },
        });
    }, [active, applyStatus]);

    useEffect(() => {
        return () => {
            if (!pressedRef.current) return;
            setSkydiveHoldsMicrophone(false);
            if (typeof SkydiveDisarm === 'function') {
                void Promise.resolve(SkydiveDisarm()).catch(() => {});
            }
        };
    }, []);

    const title = pressed
        ? '正在听，并看着前台窗口。再按一次停止。'
        : '按下后，边说边操作当前窗口。再按一次停止。';

    const fail = (err: unknown) => {
        setSkydive(prev => ({ ...prev, phase: 'off', armed: false }));
        setSkydiveHoldsMicrophone(false);
        setToast(errorText(err, '没能开启 Skydive'));
    };

    const arm = async () => {
        if (typeof SkydiveArm !== 'function') {
            fail('没能开启 Skydive');
            return;
        }
        setToast('');
        setSkydive(prev => ({ ...prev, phase: 'arming', armed: false }));
        if (typeof IsASRReady === 'function') {
            try {
                const ready = await IsASRReady();
                if (ready === false) {
                    fail('语音识别还没准备好');
                    return;
                }
            } catch (err) {
                fail(err instanceof Error ? err : '语音识别还没准备好');
                return;
            }
        }
        try {
            const key = (typeof getActiveSessionKey === 'function' ? getActiveSessionKey() : '') || 'desktop-user';
            const busy = typeof voiceInputBusy === 'function' ? voiceInputBusy() : false;
            const result = await SkydiveArm(key, busy);
            if (result && typeof result === 'object') {
                applyStatus(result);
            } else {
                setSkydive(prev => ({ ...prev, phase: 'on', armed: true }));
            }
        } catch (err) {
            fail(err);
        }
    };

    const disarm = async () => {
        if (typeof SkydiveDisarm !== 'function') {
            setSkydive(prev => ({ ...prev, phase: 'off', armed: false }));
            setSkydiveHoldsMicrophone(false);
            return;
        }
        setSkydive(prev => ({ ...prev, phase: 'arming', armed: false }));
        try {
            const result = await SkydiveDisarm();
            if (result && typeof result === 'object') {
                applyStatus(result);
            } else {
                setSkydive(prev => ({ ...prev, phase: 'off', armed: false }));
            }
        } catch {
            setSkydive(prev => ({ ...prev, phase: 'on', armed: true }));
        }
    };

    const onClick = () => {
        if (phase === 'arming') return;
        if (pressed) {
            void disarm();
            return;
        }
        if (typeof localStorage !== 'undefined' && localStorage.getItem(CONSENT_KEY) !== 'yes') {
            setConfirmOpen(true);
            return;
        }
        void arm();
    };

    return (
        <>
            <button
                type="button"
                className={'sidebar-item left-nav-item left-nav-item--skydive' + (pressed ? ' active' : '')}
                data-testid="sidebar-skydive-nav"
                data-state={phase}
                aria-label="Skydive"
                aria-pressed={pressed}
                aria-busy={phase === 'arming' || undefined}
                title={title}
                onClick={onClick}
            >
                <span className="sidebar-icon"><span className="bot-nav-icon-badge"><SkydiveMark /></span></span>
                <span className="bot-nav-label">Skydive</span>
            </button>
            {toast && <div role="alert" className="skydive-rail-toast">{toast}</div>}
            {confirmOpen && (
                <div role="dialog" aria-label="开启 Skydive" className="skydive-rail-confirm">
                    <p>{CONSENT_COPY}</p>
                    <button type="button" onClick={() => {
                        localStorage.setItem(CONSENT_KEY, 'yes');
                        setConfirmOpen(false);
                        void arm();
                    }}>开启</button>
                    <button type="button" onClick={() => setConfirmOpen(false)}>取消</button>
                </div>
            )}
        </>
    );
}
