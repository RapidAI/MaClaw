import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../wailsjs/runtime';
import { main } from '../../wailsjs/go/models';
import { GetPetCompanionStatus, PerformPetCareAction } from '../../wailsjs/go/main/App';
import { normalizeLang } from '../i18n/langSelect';
import { petMn } from '../i18n/mnPet';

type Lang = 'en' | 'zh-Hans' | 'zh-Hant' | string;

interface PetCompanionNurtureCardProps {
    packId: string;
    lang: Lang;
}

function t(lang: Lang, zhHans: string, zhHant: string, en: string): string {
    if (lang === 'zh-Hans') return zhHans;
    if (lang === 'zh-Hant') return zhHant;
    if (normalizeLang(lang) === 'mn') return petMn(lang, en);
    return en;
}

function bondTitle(lang: Lang, key: string): string {
    switch (key) {
        case 'lv2_sync':
            return t(lang, '渐生默契', '漸生默契', 'Growing Closer');
        case 'lv3_pal':
            return t(lang, '贴心伙伴', '貼心夥伴', 'Trusted Companion');
        case 'lv4_close':
            return t(lang, '亲密挚友', '親密摯友', 'Dear Friend');
        case 'lv5_soul':
            return t(lang, '灵魂伴侣', '靈魂伴侶', 'Soulmate');
        case 'lv1_meet':
        default:
            return t(lang, '初见相识', '初見相識', 'First Meeting');
    }
}

function moodLabel(lang: Lang, tag: string): string {
    switch (tag) {
        case 'excited':
            return t(lang, '雀跃', '雀躍', 'Excited');
        case 'affectionate':
            return t(lang, '粘人', '黏人', 'Affectionate');
        case 'pleased':
            return t(lang, '开心', '開心', 'Happy');
        case 'sleepy':
            return t(lang, '犯困', '犯睏', 'Sleepy');
        case 'shy':
            return t(lang, '有点害羞', '有點害羞', 'Shy');
        case 'calm':
        default:
            return t(lang, '惬意', '愜意', 'Calm');
    }
}

function greetingLine(lang: Lang, key: string): string {
    switch (key) {
        case 'sleepy':
            return t(lang, '有点犯困啦，陪我小憩一会儿或喂点零食吧～', '有點犯睏啦，陪我小憩一會兒或餵點零食吧～', 'Feeling a little sleepy—how about a quick nap or snack?');
        case 'ecstatic':
            return t(lang, '今天状态满格！随时准备和你一起攻克新任务！', '今天狀態滿格！隨時準備和你一起攻克新任務！', 'Feeling awesome today! Ready to tackle tasks with you!');
        case 'morning':
            return t(lang, '早安！新的一天，我在桌面陪你一起开工。', '早安！新的一天，我在桌面陪你一起開工。', 'Good morning! Right here on your desktop to start the day.');
        case 'noon':
            return t(lang, '午间好，忙完这阵记得伸个懒腰休息一下。', '午間好，忙完這陣記得伸個懶腰休息一下。', 'Good noon! Remember to stretch and take a breather.');
        case 'afternoon':
            return t(lang, '下午好呀，有需要我帮忙盯着的事项尽管交代。', '下午好呀，有需要我幫忙盯著的事項儘管交代。', 'Good afternoon! Let me keep watch on your tasks.');
        case 'evening':
            return t(lang, '晚上好，辛苦一天了，摸摸头充个电吧。', '晚上好，辛苦一天了，摸摸頭充個電吧。', 'Good evening! Thanks for your hard work today.');
        case 'late_night_close':
            return t(lang, '夜深啦，老搭档也要注意休息，我会一直陪着你。', '夜深啦，老搭檔也要注意休息，我會一直陪著你。', 'It is getting late—take care of yourself, I am right here with you.');
        case 'late_night':
        default:
            return t(lang, '夜深了，早点休息哦，我帮你守着桌面。', '夜深了，早點休息哦，我幫你守著桌面。', 'Late night already—get some rest while I watch the desk.');
    }
}

function careActionLabel(lang: Lang, action: string): string {
    switch (action) {
        case 'pet':
            return t(lang, '抚摸', '撫摸', 'Pet');
        case 'feed':
            return t(lang, '喂零食', '餵零食', 'Feed');
        case 'play':
            return t(lang, '陪她玩', '陪她玩', 'Play');
        case 'nap':
            return t(lang, '小憩', '小憩', 'Nap');
        default:
            return action;
    }
}

function careActionIcon(action: string): string {
    switch (action) {
        case 'pet':
            return '♡';
        case 'feed':
            return '✦';
        case 'play':
            return '♪';
        case 'nap':
            return '☾';
        default:
            return '•';
    }
}

function milestoneLabel(lang: Lang, key: string): string {
    switch (key) {
        case 'first_care':
            return t(lang, '初次互动', '初次互動', 'First Care');
        case 'affection_100':
            return t(lang, '默契初成', '默契初成', 'Bond Lv.2');
        case 'affection_300':
            return t(lang, '贴心伙伴', '貼心夥伴', 'Bond Lv.3');
        case 'affection_700':
            return t(lang, '亲密挚友', '親密摯友', 'Bond Lv.4');
        case 'affection_1500':
            return t(lang, '灵魂伴侣', '靈魂伴侶', 'Bond Lv.5');
        case 'streak_3':
            return t(lang, '连续陪伴 3 天', '連續陪伴 3 天', '3-Day Streak');
        case 'streak_7':
            return t(lang, '连续陪伴 7 天', '連續陪伴 7 天', '7-Day Streak');
        case 'task_helper_10':
            return t(lang, '任务小助手 ×10', '任務小助手 ×10', '10 Tasks Assisted');
        case 'care_master_25':
            return t(lang, '悉心照料 ×25', '悉心照料 ×25', '25 Care Moments');
        case 'rearing_familiar':
            return t(lang, '成长·初熟', '成長·初熟', 'Stage: Familiar');
        case 'rearing_grown':
            return t(lang, '成长·长大', '成長·長大', 'Stage: Grown');
        case 'rearing_settled':
            return t(lang, '成长·长伴', '成長·長伴', 'Stage: Settled');
        default:
            return key;
    }
}

function rearingStageLabel(lang: Lang, stageId: string): string {
    switch (stageId) {
        case 'familiar':
            return t(lang, '初熟（小老鼠挂饰）', '初熟（小老鼠掛飾）', 'Familiar (Charm)');
        case 'grown':
            return t(lang, '长大（小拖鞋）', '長大（小拖鞋）', 'Grown (Slippers)');
        case 'settled':
            return t(lang, '长伴（小老鼠伙伴）', '長伴（小老鼠夥伴）', 'Settled (Mouse Pal)');
        default:
            return t(lang, '初见阶段', '初見階段', 'New Companion');
    }
}

function formatDurationShort(lang: Lang, ms: number): string {
    if (!ms || ms <= 0) return t(lang, '不足 1 分钟', '不足 1 分鐘', '<1m');
    const totalMin = Math.floor(ms / 60_000);
    const hours = Math.floor(totalMin / 60);
    const mins = totalMin % 60;
    if (hours >= 24) {
        const days = Math.floor(hours / 24);
        const remH = hours % 24;
        return t(lang, `${days}天${remH}小时`, `${days}天${remH}小時`, `${days}d ${remH}h`);
    }
    if (hours > 0) {
        return t(lang, `${hours}小时${mins}分`, `${hours}小時${mins}分`, `${hours}h ${mins}m`);
    }
    return t(lang, `${Math.max(1, mins)}分钟`, `${Math.max(1, mins)}分鐘`, `${Math.max(1, mins)}m`);
}

export function PetCompanionNurtureCard({ packId, lang }: PetCompanionNurtureCardProps) {
    const [status, setStatus] = useState<main.PetCompanionStatus | null>(null);
    const [busyAction, setBusyAction] = useState<string>('');
    const [feedback, setFeedback] = useState<string>('');
    const feedbackTimerRef = useRef<number | undefined>(undefined);
    const reqSeqRef = useRef(0);
    const mountedRef = useRef(true);

    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            if (feedbackTimerRef.current) window.clearTimeout(feedbackTimerRef.current);
        };
    }, []);

    const loadStatus = useCallback(async () => {
        const seq = ++reqSeqRef.current;
        try {
            const next = await GetPetCompanionStatus(packId);
            if (mountedRef.current && seq === reqSeqRef.current && next && next.pack_id) {
                setStatus(next);
            }
        } catch {
            // Optional in older or browser-only test environments.
        }
    }, [packId]);

    useEffect(() => {
        setFeedback('');
        void loadStatus();
    }, [loadStatus]);

    useEffect(() => {
        let off: (() => void) | undefined;
        try {
            const unsub = EventsOn('pet:companion-updated', (payload: unknown) => {
                if (!mountedRef.current || !payload || typeof payload !== 'object') return;
                const next = main.PetCompanionStatus.createFrom(payload);
                if (!next.pack_id || next.pack_id === packId) {
                    reqSeqRef.current++;
                    setStatus(next);
                }
            });
            off = typeof unsub === 'function' ? unsub : undefined;
        } catch {
            // Ignore when Wails runtime events are unavailable.
        }
        return () => {
            off?.();
        };
    }, [packId]);

    // Tick down active care cooldowns locally each second so buttons re-enable smoothly.
    const hasCooldown = !!status?.actions?.some((a) => a.cooldown_remain_sec > 0);
    useEffect(() => {
        if (!hasCooldown) return;
        const timer = window.setInterval(() => {
            setStatus((current) => {
                if (!current?.actions?.length) return current;
                let changed = false;
                const nextActions = current.actions.map((a) => {
                    if (a.cooldown_remain_sec <= 0) return a;
                    changed = true;
                    const rem = Math.max(0, a.cooldown_remain_sec - 1);
                    const needsEnergy = a.action === 'play' && current.energy_score < 20;
                    if (rem === 0) {
                        const lowEnergy = a.reason === 'low_energy' || needsEnergy;
                        return {
                            ...a,
                            cooldown_remain_sec: 0,
                            available: !lowEnergy,
                            reason: lowEnergy ? 'low_energy' : '',
                        };
                    }
                    return {
                        ...a,
                        cooldown_remain_sec: rem,
                        available: false,
                    };
                });
                if (!changed) return current;
                return { ...current, actions: nextActions };
            });
        }, 1000);
        return () => window.clearInterval(timer);
    }, [hasCooldown]);

    const showFeedback = useCallback((msg: string) => {
        setFeedback(msg);
        if (feedbackTimerRef.current) window.clearTimeout(feedbackTimerRef.current);
        feedbackTimerRef.current = window.setTimeout(() => {
            if (mountedRef.current) setFeedback('');
            feedbackTimerRef.current = undefined;
        }, 3200);
    }, []);

    const handleCare = useCallback(async (action: string) => {
        if (busyAction) return;
        const seq = reqSeqRef.current;
        setBusyAction(action);
        try {
            const res = await PerformPetCareAction(action);
            if (!mountedRef.current || seq !== reqSeqRef.current) return;
            if (res?.status?.pack_id && res.status.pack_id === packId) {
                setStatus(res.status);
            }
            if (res?.ok) {
                if (res.leveled_up) {
                    showFeedback(t(lang, `羁绊升级至 Lv.${res.new_bond_level}！+${res.delta_xp} 好感`, `羈絆升級至 Lv.${res.new_bond_level}！+${res.delta_xp} 好感`, `Bond Lv.${res.new_bond_level}! +${res.delta_xp} XP`));
                } else if (res.unlocked_milestone) {
                    showFeedback(t(lang, `解锁成就「${milestoneLabel(lang, res.unlocked_milestone)}」· +${res.delta_xp} 好感`, `解鎖成就「${milestoneLabel(lang, res.unlocked_milestone)}」· +${res.delta_xp} 好感`, `Unlocked "${milestoneLabel(lang, res.unlocked_milestone)}" · +${res.delta_xp} XP`));
                } else {
                    const moodPart = res.delta_mood > 0 ? t(lang, `心情 +${res.delta_mood}`, `心情 +${res.delta_mood}`, `Mood +${res.delta_mood}`) : '';
                    const energyPart = res.delta_energy > 0
                        ? t(lang, `活力 +${res.delta_energy}`, `活力 +${res.delta_energy}`, `Energy +${res.delta_energy}`)
                        : res.delta_energy < 0
                            ? t(lang, `活力 ${res.delta_energy}`, `活力 ${res.delta_energy}`, `Energy ${res.delta_energy}`)
                            : '';
                    const parts = [`+${res.delta_xp} XP`, moodPart, energyPart].filter(Boolean);
                    showFeedback(parts.join(' · '));
                }
            } else if (res?.message === 'low_energy') {
                showFeedback(t(lang, '活力不足啦，先小憩一下或喂点零食吧～', '活力不足啦，先小憩一下或餵點零食吧～', 'Low energy—let her nap or eat first!'));
            } else if (res?.message === 'cooldown' && res.cooldown_remain_sec) {
                showFeedback(t(lang, `稍等 ${res.cooldown_remain_sec} 秒再互动哦`, `稍等 ${res.cooldown_remain_sec} 秒再互動哦`, `Ready again in ${res.cooldown_remain_sec}s`));
            }
        } catch {
            // Keep UI resilient if binding fails.
        } finally {
            if (mountedRef.current) setBusyAction('');
        }
    }, [busyAction, lang, showFeedback]);

    if (!status) {
        return null;
    }

    const isMaxBond = status.bond_level >= 5;
    const span = Math.max(1, status.next_level_xp - status.level_floor_xp);
    const xpPct = isMaxBond
        ? 100
        : Math.max(0, Math.min(100, Math.round(((status.affection_xp - status.level_floor_xp) / span) * 100)));

    return (
        <div className="pet-nurture-card" aria-label={t(lang, '陪伴与养成', '陪伴與養成', 'Companionship & Nurturing')}>
            <div className="pet-nurture-header">
                <div className="pet-nurture-bond">
                    <span className="pet-nurture-level-badge">Lv.{status.bond_level}</span>
                    <strong>{bondTitle(lang, status.bond_key)}</strong>
                    <span className="pet-nurture-mood-pill">{moodLabel(lang, status.mood_tag)}</span>
                </div>
                <span className="pet-nurture-streak">
                    {status.streak_days > 0
                        ? t(lang, `连续陪伴 ${status.streak_days} 天`, `連續陪伴 ${status.streak_days} 天`, `${status.streak_days}d streak`)
                        : t(lang, '今日待互动', '今日待互動', 'Ready to bond')}
                </span>
            </div>

            <p className="pet-nurture-greeting">{greetingLine(lang, status.greeting)}</p>

            <div className="pet-nurture-xp-row">
                <div className="pet-nurture-bar-label">
                    <span>{t(lang, '亲密度', '親密度', 'Affection')}</span>
                    <span>{isMaxBond ? `${status.affection_xp} XP · MAX` : `${status.affection_xp} / ${status.next_level_xp} XP`}</span>
                </div>
                <div className="pet-nurture-bar-track" role="progressbar" aria-valuenow={xpPct} aria-valuemin={0} aria-valuemax={100}>
                    <div className="pet-nurture-bar-fill pet-nurture-bar-fill--xp" style={{ width: `${xpPct}%` }} />
                </div>
            </div>

            <div className="pet-nurture-meters">
                <div className="pet-nurture-meter">
                    <div className="pet-nurture-bar-label">
                        <span>{t(lang, '心情', '心情', 'Mood')}</span>
                        <span>{status.mood_score}%</span>
                    </div>
                    <div className="pet-nurture-bar-track">
                        <div className="pet-nurture-bar-fill pet-nurture-bar-fill--mood" style={{ width: `${status.mood_score}%` }} />
                    </div>
                </div>
                <div className="pet-nurture-meter">
                    <div className="pet-nurture-bar-label">
                        <span>{t(lang, '活力', '活力', 'Energy')}</span>
                        <span>{status.energy_score}%</span>
                    </div>
                    <div className="pet-nurture-bar-track">
                        <div className="pet-nurture-bar-fill pet-nurture-bar-fill--energy" style={{ width: `${status.energy_score}%` }} />
                    </div>
                </div>
            </div>

            <div className="pet-nurture-actions" role="group" aria-label={t(lang, '互动养成操作', '互動養成操作', 'Care interactions')}>
                {(status.actions || []).map((act) => {
                    const disabled = !act.available || busyAction !== '';
                    return (
                        <button
                            key={act.action}
                            type="button"
                            className="pet-nurture-action-btn"
                            disabled={disabled}
                            onClick={() => void handleCare(act.action)}
                            title={
                                act.reason === 'low_energy'
                                    ? t(lang, '活力不足，请先小憩或喂食', '活力不足，請先小憩或餵食', 'Low energy—nap or feed first')
                                    : undefined
                            }
                        >
                            <span className="pet-nurture-action-icon" aria-hidden="true">{careActionIcon(act.action)}</span>
                            <span>{careActionLabel(lang, act.action)}</span>
                            {act.cooldown_remain_sec > 0 ? (
                                <small>{act.cooldown_remain_sec}s</small>
                            ) : null}
                        </button>
                    );
                })}
            </div>

            {feedback ? (
                <div className="pet-nurture-feedback" role="status" aria-live="polite">
                    {feedback}
                </div>
            ) : null}

            <div className="pet-nurture-foot-meta">
                <span>
                    {t(lang, '成长：', '成長：', 'Stage: ')}
                    {rearingStageLabel(lang, status.rearing_stage_id)}
                    {status.rearing_loaded_ms > 0
                        ? ` · ${t(lang, '已陪伴', '已陪伴', 'Together')} ${formatDurationShort(lang, status.rearing_loaded_ms)}`
                        : ''}
                </span>
                {status.task_assist_count > 0 ? (
                    <span>{t(lang, `协办任务 ${status.task_assist_count} 次`, `協辦任務 ${status.task_assist_count} 次`, `${status.task_assist_count} tasks assisted`)}</span>
                ) : null}
            </div>

            {status.milestones && status.milestones.length > 0 ? (
                <div className="pet-nurture-milestones" aria-label={t(lang, '已解锁成就', '已解鎖成就', 'Unlocked milestones')}>
                    {status.milestones.slice(-5).map((m) => (
                        <span key={m.key} className="pet-nurture-milestone-pill">
                            {milestoneLabel(lang, m.key)}
                        </span>
                    ))}
                </div>
            ) : null}

            {status.perf && (status.perf.frame_count > 0 || status.perf.spring_active_bones > 0) ? (
                <div className="pet-nurture-perf">
                    <span>
                        {t(lang, '渲染引擎：', '渲染引擎：', 'Engine: ')}
                        {status.perf.mode || 'character-v3'}
                        {status.perf.avg_render_ms > 0
                            ? ` · ${status.perf.avg_render_ms.toFixed(2)}${t(lang, ' ms/帧', ' ms/幀', ' ms/frame')}`
                            : ''}
                        {status.perf.target_fps > 0 ? ` · ${status.perf.target_fps} FPS` : ''}
                        {status.perf.spring_active_bones > 0
                            ? t(lang, ` · ${status.perf.spring_active_bones} 根物理弹簧`, ` · ${status.perf.spring_active_bones} 根物理彈簧`, ` · ${status.perf.spring_active_bones} springs`)
                            : ''}
                    </span>
                </div>
            ) : null}
        </div>
    );
}
