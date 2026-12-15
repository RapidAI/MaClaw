/**
 * The alert tones an MBot plays when it needs the person to take over.
 *
 * The list mirrors the backend preset set (guiapp/bot_notify_sound.go): a tone
 * the backend does not know falls back to the first one, so the two sides
 * never drift apart silently.
 */
export const botNotifySoundPresetIds = ['chime', 'ding', 'bell', 'alarm', 'soft'] as const;

export type BotNotifySoundPreset = typeof botNotifySoundPresetIds[number];

export function normalizeBotNotifySoundPreset(value: unknown): BotNotifySoundPreset {
    return botNotifySoundPresetIds.includes(value as BotNotifySoundPreset)
        ? value as BotNotifySoundPreset
        : 'chime';
}

function text(lang: string, en: string, zhHans: string, zhHant: string): string {
    if (lang === 'zh-Hans') return zhHans;
    if (lang === 'zh-Hant') return zhHant;
    return en;
}

/** The name the settings tab shows for one preset. */
export function botNotifySoundLabel(lang: string, preset: BotNotifySoundPreset): string {
    switch (preset) {
        case 'ding':
            return text(lang, 'Ding', '提示音', '提示音');
        case 'bell':
            return text(lang, 'Bell', '门铃', '門鈴');
        case 'alarm':
            return text(lang, 'Alarm', '警报', '警報');
        case 'soft':
            return text(lang, 'Soft chime', '轻唤', '輕喚');
        default:
            return text(lang, 'Chime', '风铃', '風鈴');
    }
}

/** One line that tells the user what the tone feels like. */
export function botNotifySoundDescription(lang: string, preset: BotNotifySoundPreset): string {
    switch (preset) {
        case 'ding':
            return text(lang, 'One clear note.', '一声清脆的提示音。', '一聲清脆的提示音。');
        case 'bell':
            return text(lang, 'Three knocks at the door.', '连响三声，像有人敲门。', '連響三聲，像有人敲門。');
        case 'alarm':
            return text(lang, 'Two urgent beeps.', '两声急促的警报。', '兩聲急促的警報。');
        case 'soft':
            return text(lang, 'Low and easy on the ears.', '低沉柔和，不吵人。', '低沉柔和，不吵人。');
        default:
            return text(lang, 'Two rising notes.', '两声轻快上行。', '兩聲輕快上行。');
    }
}
