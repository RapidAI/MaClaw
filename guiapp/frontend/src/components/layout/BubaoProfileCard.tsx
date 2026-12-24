import { memo, useState, type ReactNode } from "react";
import { localizeText } from "../../i18n";
import {
    bubaoProfileCardRetired,
    bubaoProfileFreeTextOpen,
    bubaoProfileHabits,
    bubaoProfilePathTaken,
    bubaoProfileProjectId,
    bubaoProfileScenarioLabel,
    bubaoProfileScenarios,
    bubaoProfileSummary,
    type BubaoProfileBriefing,
    type BubaoProfileSuggestion,
} from "./bubaoProfile";

/**
 * 布宝的用户画像卡：程序刚打开时摆在工作台里的一张卡。
 *
 * 形态是「观察 + 建议」两段：上面是布宝读出来的画像（开场白、项目摘要、
 * 工作习惯、办事倾向），下面是从这份画像里挑出来的几件事。每一条带一个
 * 按建议类别挑的小图标（定时 / 接着做 / 收尾 / 看产出 …）和一句
 * 「为什么是现在」—— 那是它的依据。
 */

/** 卡内小图标：口径与工作台其它内联图标一致（24 视窗、stroke 2、currentColor）。 */
function ProfileGlyph({ children, size = 14 }: { children: ReactNode; size?: number }) {
    return (
        <svg
            width={size}
            height={size}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            focusable="false"
        >
            {children}
        </svg>
    );
}

const profileSparklesIcon = (
    <>
        <path d="M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .963L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z" />
        <path d="M20 3v4" />
        <path d="M22 5h-4" />
        <path d="M4 17v2" />
        <path d="M5 18H3" />
    </>
);

const profileFolderIcon = <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />;
const profileActivityIcon = <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />;
const profileLeadIcon = (
    <>
        <polyline points="15 10 20 15 15 20" />
        <path d="M4 4v7a4 4 0 0 0 4 4h12" />
    </>
);
const profileCheckIcon = (
    <>
        <circle cx="12" cy="12" r="10" />
        <path d="m9 12 2 2 4-4" />
    </>
);
const profileGoIcon = <polyline points="9 18 15 12 9 6" />;
const profileScheduleIcon = (
    <>
        <circle cx="12" cy="12" r="10" />
        <polyline points="12 6 12 12 16 14" />
    </>
);
const profileFinishIcon = (
    <>
        <path d="M4 15s1-1 4-1 5 2 8 2 4-1 4-1V3s-1-1-4-1-5 2-8 2-4 1-4 1z" />
        <line x1="4" y1="22" x2="4" y2="15" />
    </>
);
const profileEyeIcon = (
    <>
        <path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z" />
        <circle cx="12" cy="12" r="3" />
    </>
);
const profileZapIcon = <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />;
const profileRepeatIcon = (
    <>
        <path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8" />
        <path d="M21 3v5h-5" />
    </>
);
const profilePenIcon = (
    <>
        <path d="M17 3a2.85 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z" />
        <path d="m15 5 4 4" />
    </>
);
const profileNewsIcon = (
    <>
        <path d="M4 22h16a2 2 0 0 0 2-2V4a2 2 0 0 0-2-2H8a2 2 0 0 0-2 2v16a2 2 0 0 1-2 2Zm0 0a2 2 0 0 1-2-2v-9h2" />
        <path d="M18 14h-8" />
        <path d="M15 18h-5" />
        <path d="M10 6h8v4h-8V6Z" />
    </>
);

/** 建议的类别小图标：口径与后端 bubaoProfileClass* 常量一致，认不出就用火花。 */
function profileSuggestionIcon(suggestion: BubaoProfileSuggestion): ReactNode {
    switch ((suggestion.class || "").trim()) {
        case "schedule": // 排成定时任务
            return profileScheduleIcon;
        case "finish": // 把没做完的接着做完
            return profileFinishIcon;
        case "closeout": // 收尾归档
            return profileCheckIcon;
        case "visible-result": // 把已有的成果摆出来
            return profileEyeIcon;
        case "recent-visible": // 最近有产出可看
            return profileFolderIcon;
        case "content-piece": // 内容创作
            return profilePenIcon;
        case "news-brief": // 新闻简报
            return profileNewsIcon;
        default:
            return profileZapIcon;
    }
}

/**
 * 建议 chip 的色调：接着做完 / 收尾归档这两类讲的是「把事情结掉」，
 * 用成功绿点出进展；其余保持主题蓝，不抢成功的语义。
 */
function profileSuggestionIconTone(suggestion: BubaoProfileSuggestion): "ok" | null {
    switch ((suggestion.class || "").trim()) {
        case "finish":
        case "closeout":
            return "ok";
        default:
            return null;
    }
}

/** 场景 chip 的小图标：与建议类别同一套图形语言，认不出就用火花。 */
function profileScenarioIcon(id: string): ReactNode {
    switch ((id || "").trim()) {
        case "schedule":
            return profileScheduleIcon;
        case "finish":
            return profileFinishIcon;
        case "closeout":
            return profileLeadIcon;
        case "visible-result":
            return profileEyeIcon;
        case "recent-visible":
            return profileRepeatIcon;
        case "content-piece":
            return profilePenIcon;
        case "news-brief":
            return profileNewsIcon;
        default:
            return profileSparklesIcon;
    }
}

function BubaoProfileCardImpl({
    briefing,
    lang,
    onPick,
    onOther,
    onSkip,
    onSwitchClass,
}: {
    briefing: BubaoProfileBriefing;
    lang?: string;
    onPick: (suggestion: BubaoProfileSuggestion) => void;
    onOther: (text: string) => void;
    onSkip: () => void;
    onSwitchClass?: (cls: string) => void | Promise<void>;
}) {
    const [typed, setTyped] = useState("");
    const [habitsCollapsed, setHabitsCollapsed] = useState(false);
    const summary = bubaoProfileSummary(briefing, lang);
    const habits = bubaoProfileHabits(briefing);
    const tendency = (briefing.profile?.tendency || "").trim();
    const greeting = (briefing.greeting || "").trim();
    const picked = (briefing.picked || "").trim();
    const retired = bubaoProfileCardRetired(briefing);
    const freeTextOpen = bubaoProfileFreeTextOpen(briefing);
    // 今天接下的那件事，标题还是这张卡上的吗？画面变了（项目变了 → 重做
    // 了一张卡）就未必是 —— 指着一张卡上没有的标题说「已经接下」，用户会
    // 以为看错了。这种时候只说「今天已经接下过一件事」。
    const pickedHere =
        picked !== "" && briefing.suggestions.some((item) => (item.title || "").trim() === picked);
    const scenarios = bubaoProfileScenarios(briefing);
    const activeClass = (briefing.active_class || briefing.suggestions[0]?.class || "").trim();
    const isFallback = !!briefing.fallback;
    const hasSuggestions = briefing.suggestions.length > 0;

    const submitOther = () => {
        const text = typed.trim();
        if (!text || !freeTextOpen) return;
        onOther(text);
        setTyped("");
    };

    return (
        <div className="bubao-profile-card" data-testid="bubao-profile-card">
            {greeting || summary ? (
                <div className="bubao-profile-card__head">
                    <span className="bubao-profile-card__badge" aria-hidden="true">
                        <ProfileGlyph size={15}>{profileSparklesIcon}</ProfileGlyph>
                    </span>
                    <div className="bubao-profile-card__head-text">
                        {greeting ? (
                            <p className="bubao-profile-card__greeting" data-testid="bubao-profile-greeting">
                                {greeting}
                            </p>
                        ) : null}
                        {summary ? (
                            <p className="bubao-profile-card__summary" data-testid="bubao-profile-summary">
                                <span className="bubao-profile-card__meta-icon" aria-hidden="true">
                                    <ProfileGlyph size={12}>{profileFolderIcon}</ProfileGlyph>
                                </span>
                                <span className="bubao-profile-card__summary-text">{summary}</span>
                            </p>
                        ) : null}
                    </div>
                </div>
            ) : null}
            {habits.length > 0 ? (
                <div className={`bubao-profile-card__habits${habitsCollapsed ? " is-collapsed" : ""}`} data-testid="bubao-profile-habits">
                    <button
                        type="button"
                        className="bubao-profile-card__habits-head"
                        aria-expanded={!habitsCollapsed}
                        onClick={() => setHabitsCollapsed((v) => !v)}
                    >
                        <span className="bubao-profile-card__habits-title">
                            <span className="bubao-profile-card__habits-icon" aria-hidden="true">
                                <ProfileGlyph size={12}>{profileActivityIcon}</ProfileGlyph>
                            </span>
                            {localizeText(lang, "How you work", "你的工作习惯", "你的工作習慣")}
                        </span>
                        <span className="bubao-profile-card__habits-chevron" aria-hidden="true">
                            <ProfileGlyph size={13}>
                                <polyline points={habitsCollapsed ? "6 9 12 15 18 9" : "18 15 12 9 6 15"} />
                            </ProfileGlyph>
                        </span>
                    </button>
                    {!habitsCollapsed && (
                        <>
                            <ul className="bubao-profile-card__habit-list">
                                {habits.map((habit, index) => (
                                    <li key={`${index}:${habit}`} className="bubao-profile-card__habit">
                                        {habit}
                                    </li>
                                ))}
                            </ul>
                            {tendency ? (
                                <p className="bubao-profile-card__tendency" data-testid="bubao-profile-tendency">
                                    {tendency}
                                </p>
                            ) : null}
                        </>
                    )}
                </div>
            ) : tendency ? (
                <p className="bubao-profile-card__tendency" data-testid="bubao-profile-tendency">
                    {tendency}
                </p>
            ) : null}
            {!isFallback && scenarios.length > 1 ? (
                <div className="bubao-profile-card__scenarios" data-testid="bubao-profile-scenarios">
                    <span className="bubao-profile-card__scenarios-label">
                        {localizeText(lang, "Switch direction:", "换个方向：", "換個方向：")}
                    </span>
                    {scenarios.map((id) => {
                        const active = id === activeClass;
                        return (
                            <button
                                type="button"
                                key={id}
                                className={`bubao-profile-card__scenario${active ? " is-active" : ""}`}
                                data-testid={`bubao-profile-scenario-${id}`}
                                aria-pressed={active}
                                disabled={active || !onSwitchClass}
                                onClick={() => onSwitchClass?.(id)}
                            >
                                <span className="bubao-profile-card__scenario-icon" aria-hidden="true">
                                    <ProfileGlyph size={12}>{profileScenarioIcon(id)}</ProfileGlyph>
                                </span>
                                {bubaoProfileScenarioLabel(id, lang)}
                            </button>
                        );
                    })}
                </div>
            ) : null}
            {hasSuggestions ? (
                <p className="bubao-profile-card__lead">
                    <span className="bubao-profile-card__lead-icon" aria-hidden="true">
                        <ProfileGlyph size={13}>{profileLeadIcon}</ProfileGlyph>
                    </span>
                    {isFallback
                        ? localizeText(
                              lang,
                              "I have not found any projects yet. Pick one to put in the draft — edit it before sending:",
                              "还没读到你的项目。先挑一个填进草稿，改好再发：",
                              "還沒讀到你的專案。先挑一個填進草稿，改好再發：",
                          )
                        : localizeText(
                              lang,
                              "From that profile, these are the things worth doing next:",
                              "按这份画像，我挑了这几件能省你时间的：",
                              "按這份畫像，我挑了這幾件能省你時間的：",
                          )}
                </p>
            ) : (
                <p className="bubao-profile-card__empty" data-testid="bubao-profile-empty-class">
                    {localizeText(
                        lang,
                        "There is nothing eligible for this direction right now.",
                        "这一类眼下没有合格项目。",
                        "這一類眼下沒有合格項目。",
                    )}
                </p>
            )}
            <div className="bubao-profile-card__list" role="group">
                {briefing.suggestions.map((suggestion, index) => {
                    const iconTone = profileSuggestionIconTone(suggestion);
                    return (
                        <button
                            type="button"
                            key={`${index}:${suggestion.title}`}
                            className="bubao-profile-card__item"
                            data-testid="bubao-profile-option"
                            disabled={
                                isFallback
                                    ? retired || !!briefing.skipped
                                    : bubaoProfilePathTaken(
                                          briefing,
                                          bubaoProfileProjectId(suggestion.project_path, suggestion.project_name),
                                      )
                            }
                            onClick={() => onPick(suggestion)}
                        >
                            <span
                                className={`bubao-profile-card__item-icon${iconTone ? ` bubao-profile-card__item-icon--${iconTone}` : ""}`}
                                aria-hidden="true"
                            >
                                <ProfileGlyph size={14}>{profileSuggestionIcon(suggestion)}</ProfileGlyph>
                            </span>
                            <span className="bubao-profile-card__body">
                                <span className="bubao-profile-card__title">{suggestion.title}</span>
                                {suggestion.why ? (
                                    <span className="bubao-profile-card__why">
                                        {localizeText(lang, "Why: ", "依据：", "依據：")}
                                        {suggestion.why}
                                    </span>
                                ) : null}
                            </span>
                            <span className="bubao-profile-card__go" aria-hidden="true">
                                <ProfileGlyph size={15}>{profileGoIcon}</ProfileGlyph>
                            </span>
                        </button>
                    );
                })}
            </div>
            {picked ? (
                <p className="bubao-profile-card__done" data-testid="bubao-profile-picked">
                    <span className="bubao-profile-card__done-icon" aria-hidden="true">
                        <ProfileGlyph size={13}>{profileCheckIcon}</ProfileGlyph>
                    </span>
                    {pickedHere
                        ? localizeText(
                              lang,
                              `Took it on: ${picked}`,
                              `已经接下：${picked}`,
                              `已經接下：${picked}`,
                          )
                        : localizeText(
                              lang,
                              "You already took one on today.",
                              "今天已经接下过一件事。",
                              "今天已經接下過一件事。",
                          )}
                </p>
            ) : null}
            {briefing.skipped ? (
                <p className="bubao-profile-card__done bubao-profile-card__done--quiet" data-testid="bubao-profile-skipped">
                    {localizeText(
                        lang,
                        "Not now. I will keep watching your projects.",
                        "先不用了。你的项目我还盯着。",
                        "先不用了。你的專案我還盯著。",
                    )}
                </p>
            ) : null}
            <div className="bubao-profile-card__footer">
                {isFallback ? null : (
                    <input
                        className="bubao-profile-card__other"
                        data-testid="bubao-profile-other"
                        value={typed}
                        placeholder={localizeText(lang, "Say what to do instead", "输入其他答案", "輸入其他答案")}
                        aria-label={localizeText(lang, "Say what to do instead", "输入其他答案", "輸入其他答案")}
                        disabled={!freeTextOpen}
                        onChange={event => setTyped(event.target.value)}
                        onKeyDown={event => {
                            if (event.nativeEvent.isComposing) return;
                            if (event.key === "Enter") {
                                event.preventDefault();
                                submitOther();
                            }
                        }}
                    />
                )}
                <button
                    type="button"
                    className="bubao-profile-card__skip"
                    data-testid="bubao-profile-skip"
                    disabled={retired}
                    onClick={onSkip}
                >
                    {localizeText(lang, "Skip", "跳过", "跳過")}
                </button>
            </div>
        </div>
    );
}

export const BubaoProfileCard = memo(BubaoProfileCardImpl);
