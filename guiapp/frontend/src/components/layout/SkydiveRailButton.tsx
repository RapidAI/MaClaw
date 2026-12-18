import { useEffect, useRef, useState } from 'react';
import { SkydiveArm, SkydiveDisarm, SkydiveStatus } from '../../../wailsjs/go/main/App';
import { getActiveSessionKey } from '../ai/useAIAssistant';
import { startSkydivePartialCapture } from '../ai/skydivePartialClock';
import { setSkydiveHoldsMicrophone, voiceInputIsListening } from '../ai/useVoiceInput';
import { SkydiveMark } from './SidebarNavIcons';

const CONSENT_KEY = 'maclaw:skydive-consent';

const CONSENT_COPY = '开启后会使用麦克风，并在你说话或前台窗口变化时操作这个窗口。密码和付款不会代填。再按一次 Skydive 即停止。';

type Phase = 'off' | 'arming' | 'on' | 'acting';

function readPhase(status: { armed?: boolean; phase?: string } | null | undefined): Phase {
    if (!status?.armed) return 'off';
    return status.phase === 'acting' ? 'acting' : 'on';
}

function errorText(err: unknown, fallback: string): string {
    const text = err instanceof Error ? err.message : String(err || '');
    return text.trim() || fallback;
}

export function SkydiveRailButton() {
    const [phase, setPhase] = useState<Phase>('off');
    const [confirmOpen, setConfirmOpen] = useState(false);
    const [toast, setToast] = useState('');
    const pressedRef = useRef(false);

    const pressed = phase === 'on' || phase === 'acting';
    pressedRef.current = pressed;

    useEffect(() => {
        if (typeof SkydiveStatus !== 'function') return;
        let stop = false;
        void SkydiveStatus().then(status => {
            if (stop) return;
            const next = readPhase(status);
            setPhase(next);
            setSkydiveHoldsMicrophone(next === 'on' || next === 'acting');
        }).catch(() => {});
        return () => { stop = true; };
    }, []);

    useEffect(() => {
        if (phase !== 'on' && phase !== 'acting') return;
        return startSkydivePartialCapture({
            onError: (err) => {
                setToast(errorText(err, 'Skydive 没能识别这句话'));
            },
            onFatal: (err) => {
                setPhase('off');
                setSkydiveHoldsMicrophone(false);
                setToast(errorText(err, '麦克风不可用，Skydive 已关闭'));
                if (typeof SkydiveDisarm === 'function') {
                    void SkydiveDisarm().catch(() => {});
                }
            },
        });
    }, [phase]);

    useEffect(() => {
        return () => {
            if (!pressedRef.current) return;
            setSkydiveHoldsMicrophone(false);
            if (typeof SkydiveDisarm === 'function') {
                void SkydiveDisarm().catch(() => {});
            }
        };
    }, []);

    const title = pressed
        ? '正在听，并看着前台窗口。再按一次停止。'
        : '按下后，边说边操作当前窗口。再按一次停止。';

    const fail = (err: unknown) => {
        setPhase('off');
        setSkydiveHoldsMicrophone(false);
        setToast(errorText(err, '没能开启 Skydive'));
    };

    const arm = () => {
        if (typeof SkydiveArm !== 'function') {
            fail('没能开启 Skydive');
            return;
        }
        setToast('');
        setPhase('arming');
        const key = getActiveSessionKey() || 'desktop-user';
        void SkydiveArm(key, voiceInputIsListening()).then(() => {
            setPhase('on');
            setSkydiveHoldsMicrophone(true);
        }).catch(fail);
    };

    const disarm = () => {
        if (typeof SkydiveDisarm !== 'function') {
            setPhase('off');
            setSkydiveHoldsMicrophone(false);
            return;
        }
        setPhase('arming');
        void SkydiveDisarm().then(() => {
            setPhase('off');
            setSkydiveHoldsMicrophone(false);
        }).catch(() => {
            setPhase('on');
            setSkydiveHoldsMicrophone(true);
        });
    };

    const onClick = () => {
        if (phase === 'arming') return;
        if (pressed) {
            disarm();
            return;
        }
        if (typeof localStorage !== 'undefined' && localStorage.getItem(CONSENT_KEY) !== 'yes') {
            setConfirmOpen(true);
            return;
        }
        arm();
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
                        arm();
                    }}>开启</button>
                    <button type="button" onClick={() => setConfirmOpen(false)}>取消</button>
                </div>
            )}
        </>
    );
}
