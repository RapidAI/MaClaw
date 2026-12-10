import { useState } from "react";
import { localizeText } from "../../i18n";
import {
    bubaoProfileCardRetired,
    bubaoProfileFreeTextOpen,
    bubaoProfileHabits,
    bubaoProfilePathTaken,
    bubaoProfileProjectId,
    bubaoProfileSummary,
    type BubaoProfileBriefing,
    type BubaoProfileSuggestion,
} from "./bubaoProfile";

/**
 * 布宝的用户画像卡：程序刚打开时摆在工作台里的一张卡。
 *
 * 形态照 MBot 那张 onboarding 卡（编号选项 + 自己写一句 + 跳过），内容
 * 不一样：上面是布宝读出来的画像，下面是从这份画像里挑出来的几件事，每
 * 一件都写清「为什么是现在」—— 那是它的依据。
 */
export function BubaoProfileCard({
    briefing,
    lang,
    onPick,
    onOther,
    onSkip,
}: {
    briefing: BubaoProfileBriefing;
    lang?: string;
    onPick: (suggestion: BubaoProfileSuggestion) => void;
    onOther: (text: string) => void;
    onSkip: () => void;
}) {
    const [typed, setTyped] = useState("");
    const summary = bubaoProfileSummary(briefing);
    const habits = bubaoProfileHabits(briefing);
    const tendency = (briefing.profile?.tendency || "").trim();
    const picked = (briefing.picked || "").trim();
    const retired = bubaoProfileCardRetired(briefing);
    const freeOpen = bubaoProfileFreeTextOpen(briefing);
    // 今天接下的那件事，标题还是这张卡上的吗？画面变了（项目变了 → 重做
    // 了一张卡）就未必是 —— 指着一张卡上没有的标题说「已经接下」，用户会
    // 以为看错了。这种时候只说「今天已经接下过一件事」。
    const pickedHere =
        picked !== "" && briefing.suggestions.some((item) => (item.title || "").trim() === picked);

    const submitOther = () => {
        const text = typed.trim();
        if (!text || !freeOpen) return;
        onOther(text);
        setTyped("");
    };

    return (
        <div className="bubao-profile-card" data-testid="bubao-profile-card">
            {briefing.greeting ? (
                <p className="bubao-profile-card__greeting" data-testid="bubao-profile-greeting">
                    {briefing.greeting}
                </p>
            ) : null}
            {summary ? (
                <p className="bubao-profile-card__summary" data-testid="bubao-profile-summary">{summary}</p>
            ) : null}
            {habits.length > 0 ? (
                <div className="bubao-profile-card__habits" data-testid="bubao-profile-habits">
                    <p className="bubao-profile-card__habits-title">
                        {localizeText(lang, "How you work", "你的工作习惯", "你的工作習慣")}
                    </p>
                    <ul className="bubao-profile-card__habit-list">
                        {habits.map((habit, index) => (
                            <li key={`${index}:${habit}`} className="bubao-profile-card__habit">
                                {habit}
                            </li>
                        ))}
                    </ul>
                </div>
            ) : null}
            {tendency ? (
                <p className="bubao-profile-card__tendency" data-testid="bubao-profile-tendency">
                    {tendency}
                </p>
            ) : null}
            <p className="bubao-profile-card__lead">
                {localizeText(
                    lang,
                    "From that profile, these are the things worth doing next:",
                    "按这份画像，我挑了这几件能省你时间的：",
                    "按這份畫像，我挑了這幾件能省你時間的：",
                )}
            </p>
            <div className="bubao-profile-card__list" role="group">
                {briefing.suggestions.map((suggestion, index) => (
                    <button
                        type="button"
                        key={`${index}:${suggestion.title}`}
                        className="bubao-profile-card__item"
                        data-testid="bubao-profile-option"
                        disabled={bubaoProfilePathTaken(
                            briefing,
                            bubaoProfileProjectId(suggestion.project_path, suggestion.project_name),
                        )}
                        onClick={() => onPick(suggestion)}
                    >
                        <span className="bubao-profile-card__num" aria-hidden="true">{index + 1}</span>
                        <span className="bubao-profile-card__body">
                            <span className="bubao-profile-card__title">{suggestion.title}</span>
                            {suggestion.why ? (
                                <span className="bubao-profile-card__why">
                                    {localizeText(lang, "Why: ", "依据：", "依據：")}
                                    {suggestion.why}
                                </span>
                            ) : null}
                        </span>
                    </button>
                ))}
            </div>
            {picked ? (
                <p className="bubao-profile-card__done" data-testid="bubao-profile-picked">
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
                <p className="bubao-profile-card__done" data-testid="bubao-profile-skipped">
                    {localizeText(
                        lang,
                        "Not now. I will keep watching your projects.",
                        "先不用了。你的项目我还盯着。",
                        "先不用了。你的專案我還盯著。",
                    )}
                </p>
            ) : null}
            <div className="bubao-profile-card__footer">
                <input
                    className="bubao-profile-card__other"
                    data-testid="bubao-profile-other"
                    value={typed}
                    placeholder={localizeText(lang, "Say what to do instead", "输入其他答案", "輸入其他答案")}
                    aria-label={localizeText(lang, "Say what to do instead", "输入其他答案", "輸入其他答案")}
                    disabled={!freeOpen}
                    onChange={event => setTyped(event.target.value)}
                    onKeyDown={event => {
                        if (event.key === "Enter") {
                            event.preventDefault();
                            submitOther();
                        }
                    }}
                />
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
