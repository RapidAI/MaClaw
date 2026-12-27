import { describe, expect, it } from "vitest";
import {
    REASONING_BODY_MIN_CHARS,
    REASONING_FOLLOWUP_MAX_CHARS,
    bodyAlreadyHasReasoning,
    cleanReasoningTrailForBody,
    contentAuditForMessage,
    liftReasoningIntoBody,
    looksLikeInternalMonologue,
    mergeReasoningIntoBody,
    parkReplacedStreamInReasoning,
    reasoningCleanedForMessage,
    replyBodyForDisplay,
    resolveVisibleAssistantReply,
    visibleAssistantReplyForMessage,
    visibleReplyForAssistantMessage,
    separateReasoningFromBody,
    shouldPromoteReasoningToBody,
    splitInlineThinkTags,
} from "./assistantReasoningBody";
import { stripCodingAgentAuditSections } from "./codingAgentUserFinish";
import { stripRolePrefixForDisplay } from "./rolePrefixDisplay";

const longReview = "Major comment: missing scratch-prompt baseline. ".repeat(20).trim();
const shortFollowUp = "评审意见上一条已给出。是否需要英文版 Reviewer Report？";
const cuisineAnswer = [
    "泸州菜和成都菜同属川菜，但风格差异挺明显：",
    "",
    "流派归属",
    "• 成都菜属川菜“上河帮”，讲究精细、调味层次多，是川菜正统的代表。",
    "• 泸州菜偏“小河帮”风格，带浓厚的江湖气息，做法更豪放。",
    "",
    "口味",
    "• 成都菜：麻辣适中，味型丰富多变，如鱼香、家常、怪味、椒麻等，讲究“一菜一格，百菜百味”。",
].join("\n");
const cuisineCot = [
    "The user is asking about the difference between Luzhou cuisine and Chengdu cuisine (both part of Sichuan cuisine). This is a general knowledge question that I can answer without tools. The system prompt says to prefer answering without tools unless live data is needed. This is a cultural/culinary knowledge question that doesn't require live data.",
    "",
    "Let me think about what I know:",
    "",
    "泸州菜 and 成都菜 are both part of 川菜.",
    "成都菜 is part of 上河帮川菜 - more refined, uses more 花椒, moderate spice.",
    "泸州菜 - Luzhou is in southern Sichuan, near the Yangtze River.",
    "I should answer concisely in Chinese. No tools needed - this is general knowledge. Keep it reasonably concise per the \"light\" profile.",
    "",
].join("\n").padEnd(REASONING_BODY_MIN_CHARS + 40, " ");

describe("splitInlineThinkTags", () => {
    const scratchpad = [
        '<think>The user wants a C++ "偷金子游戏" (steal gold game). I need to start with T1.',
        "",
        "Let me check the workspace.</think>",
        "<think>Let me check the workspace contents first.</think>",
    ].join("\n");

    it("moves a literal think block out of the coding answer", () => {
        const split = visibleAssistantReplyForMessage(scratchpad, "", { coding: true });
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("The user wants a C++");
        expect(split.reasoning).toContain("Let me check the workspace contents first.");
        expect(split.reasoning).not.toContain("<think>");
    });

    it("moves an HTML-escaped think block and keeps the answer", () => {
        const split = splitInlineThinkTags("&lt;think&gt;The user wants a plan.&lt;/think&gt;\nReady.");
        expect(split.content).toBe("\nReady.");
        expect(split.reasoning).toBe("The user wants a plan.");
    });

    it("holds a live tag fragment out of the bubble", () => {
        const split = splitInlineThinkTags("Ready <thi", true);
        expect(split.content).toBe("Ready ");
        expect(split.reasoning).toBe("");
    });

    it("keeps a trailing ampersand while the reply is live", () => {
        const split = splitInlineThinkTags("Ready &", true);
        expect(split.content).toBe("Ready &");
        expect(split.reasoning).toBe("");
    });

    it("does not let an escaped close swallow the answer", () => {
        const split = splitInlineThinkTags("<think>plan &lt;/think&gt; Ready");
        expect(split.content).toBe(" Ready");
        expect(split.reasoning).toBe("plan");
    });

    const vllmAnswer = "Need web access. Check the catalog for web tools. </think> 我先查一下可用的联网工具，然后获取北京实时天气。";
    const vllmThinkOnly = "I need the latest weather info from the web. Let me search for web tools in the catalog. </think>";

    it("peels a vLLM orphan close into reasoning and keeps the answer", () => {
        const split = splitInlineThinkTags(vllmAnswer);
        expect(split.content).toBe(" 我先查一下可用的联网工具，然后获取北京实时天气。");
        expect(split.reasoning).toBe("Need web access. Check the catalog for web tools.");
        expect(split.content).not.toContain("</think>");
        const shown = visibleAssistantReplyForMessage(vllmAnswer, "");
        expect(shown.content).toContain("我先查一下可用的联网工具");
        expect(shown.content).not.toContain("</think>");
        expect(shown.content).not.toContain("Need web access");
        expect(shown.reasoning).toContain("Need web access. Check the catalog for web tools.");
    });

    it("parks a think-only orphan close off the bubble", () => {
        const split = splitInlineThinkTags(vllmThinkOnly);
        expect(split.content).toBe("");
        expect(split.reasoning).toBe("I need the latest weather info from the web. Let me search for web tools in the catalog.");
        const shown = visibleAssistantReplyForMessage(vllmThinkOnly, "");
        expect(shown.content).toBe("");
        expect(shown.reasoning).toContain("I need the latest weather info");
    });

    it("keeps a real open after an orphan close and a later stray close", () => {
        const followed = splitInlineThinkTags("scratch </think> answer <think>more</think> tail");
        expect(followed.content).toBe(" answer  tail");
        expect(followed.reasoning).toBe("scratch\nmore");
        const stray = splitInlineThinkTags("<think>plan</think> answer </think> stays");
        expect(stray.content).toBe(" answer </think> stays");
        expect(stray.reasoning).toBe("plan");
        const second = splitInlineThinkTags("scratch </think> mid </think> end");
        expect(second.content).toBe(" mid </think> end");
        expect(second.reasoning).toBe("scratch");
    });

    it("holds a live orphan close fragment and an escaped orphan close", () => {
        const held = splitInlineThinkTags("Ready </thi", true);
        expect(held.content).toBe("Ready ");
        expect(held.reasoning).toBe("");
        const escaped = splitInlineThinkTags("plan &lt;/think&gt; Ready");
        expect(escaped.content).toBe(" Ready");
        expect(escaped.reasoning).toBe("plan");
        const ordinary = splitInlineThinkTags("see </ note");
        expect(ordinary.content).toBe("see </ note");
        expect(ordinary.reasoning).toBe("");
    });

    it("preserves literal think tags inside inline code spans and fenced code blocks", () => {
        const regression = [
            '- 贪婪解码（`--prompt "Hello" --max-tokens 16`）：CPU 与 Vulkan 输出完全一致，均为 `<think>The user says "Hello". We need to respond in a friendly manner.`。',
            "- 吞吐量基准对比（`LFM3-1.7B-Q4_K_M.gguf`）：",
            "  - CPU (AVX-512F, 16 threads)：Prefill 4 tok `79.27 tok/s`；Decode 64 tok `29.29 tok/s`。",
            "  - Vulkan (AMD Radeon 780M)：Prefill 4 tok `99.81 tok/s`；Decode 64 tok `12.82 tok/s`。",
        ].join("\n");
        const split = splitInlineThinkTags(regression);
        expect(split.content).toBe(regression);
        expect(split.reasoning).toBe("");

        // Inline code with closed think tags, orphan close, and multi-backtick spans.
        const inlineClosed = "Use `<think>reasoning</think>` or `</think>` or `` `<think>` `` in markdown.";
        expect(splitInlineThinkTags(inlineClosed)).toEqual({ content: inlineClosed, reasoning: "" });

        // Fenced code blocks (backtick and tilde) containing unclosed <think> or </think>.
        const fenced = "Example:\n```xml\n<think>literal example\n```\nAfter backtick fence.\n~~~\n</think>\n~~~\nAfter tilde fence.";
        expect(splitInlineThinkTags(fenced)).toEqual({ content: fenced, reasoning: "" });

        // Live streaming: in-progress inline code span or fenced block must not hide content.
        const liveInline = 'CPU 与 Vulkan 输出完全一致，均为 `<think>The user says "Hello"';
        expect(splitInlineThinkTags(liveInline, true)).toEqual({ content: liveInline, reasoning: "" });
        const liveFence = "```xml\n<thi";
        expect(splitInlineThinkTags(liveFence, true)).toEqual({ content: liveFence, reasoning: "" });

        // Real think tags outside code still work, including when thought contains backticks
        // or when vLLM prefill contains inline code before </think>.
        const realAfterCode = "Note `code` <think>plan with `tick`</think>Done.";
        expect(splitInlineThinkTags(realAfterCode)).toEqual({ content: "Note `code` Done.", reasoning: "plan with `tick`" });
        const vllmWithCode = "Check `foo` first.\n</think>\nFinal answer.";
        expect(splitInlineThinkTags(vllmWithCode)).toEqual({ content: "\nFinal answer.", reasoning: "Check `foo` first." });
        const vllmWithUnclosedTick = "Check `unclosed\n</think>\nFinal answer.";
        expect(splitInlineThinkTags(vllmWithUnclosedTick)).toEqual({ content: "\nFinal answer.", reasoning: "Check `unclosed" });

        // List-indented fenced code block (4 spaces) with an internal blank line.
        const indentedFence = "1. Example:\n    ```xml\n    <think>literal\n\n    more\n    ```\nDone.";
        expect(splitInlineThinkTags(indentedFence)).toEqual({ content: indentedFence, reasoning: "" });
    });

    it("keeps a reasoning-lane review with the peeled scratchpad", () => {
        const split = visibleAssistantReplyForMessage("<think>The user wants a plan.</think>", longReview);
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("Major comment");
        expect(split.reasoning).toContain("The user wants a plan.");
    });

    it("does not paint a different scratch fragment as the answer", () => {
        const lane = 'The user wants a C++ "偷金子游戏" (steal gold game). I need to start with T1.';
        const peel = "Let me check the workspace contents first.";
        const split = visibleAssistantReplyForMessage(`<think>${peel}</think>`, lane);
        expect(split.content).toBe("");
        expect(split.reasoning).toContain(lane);
        expect(split.reasoning).toContain(peel);
        expect(split.reasoning).not.toContain("<think>");
    });

    it("keeps a reasoning-lane deliverable beside the peeled scratchpad", () => {
        const split = visibleAssistantReplyForMessage(
            "<think>The user wants a plan.</think>",
            `${cuisineCot}\n${cuisineAnswer}`,
        );
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("The user wants a plan.");
        expect(split.reasoning).toContain("泸州菜和成都菜同属川菜");
        expect(split.reasoning).toContain("Let me think");
    });

    it("does not paint a Chinese plan from the reasoning lane after a think peel", () => {
        const lane = [
            'The user wants a C++ "偷金子游戏" (steal gold game). I need to start with T1 and set up the window, the player, and the coins before touching files.',
            "",
            "我先看工作区里已有的源文件，确认窗口和玩家该写在哪，然后再动手。",
        ].join("\n");
        const split = visibleAssistantReplyForMessage("<think>Let me check the workspace.</think>", lane);
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("我先看工作区");
        expect(split.reasoning).toContain("The user wants a C++");
        expect(split.reasoning).toContain("Let me check the workspace");
    });

    it("does not paint a Chinese plan as a coding answer when the body is empty", () => {
        const lane = [
            'The user wants a C++ "偷金子游戏" (steal gold game). I need to start with T1 and set up the window, the player, and the coins before touching files.',
            "",
            "我先看工作区里已有的源文件，确认窗口和玩家该写在哪，然后再动手。",
        ].join("\n");
        const split = visibleAssistantReplyForMessage("", lane, { coding: true });
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("我先看工作区");
        expect(split.reasoning).toContain("The user wants a C++");
    });

    it("does not paint a Chinese plan when coding content is only host status", () => {
        const lane = [
            'The user wants a C++ "偷金子游戏" (steal gold game). I need to start with T1 and set up the window, the player, and the coins before touching files.',
            "",
            "我先看工作区里已有的源文件，确认窗口和玩家该写在哪，然后再动手。",
        ].join("\n");
        const split = visibleAssistantReplyForMessage("• 执行环境已就绪\n• 正在分析任务并开始处理", lane, { coding: true });
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("我先看工作区");
        expect(split.reasoning).not.toContain("执行环境已就绪");
    });

    it("keeps a coding answer that follows host status", () => {
        const split = visibleAssistantReplyForMessage("• 执行环境已就绪\n已完成。", "The user wants a plan.", { coding: true });
        expect(split.content).toBe("已完成。");
        expect(split.reasoning).toContain("The user wants a plan.");
    });

    it("keeps that reasoning-lane answer out of a coding bubble", () => {
        const split = visibleAssistantReplyForMessage("<think>The user wants a plan.</think>", longReview, { coding: true });
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("The user wants a plan.");
        expect(split.reasoning).toContain("Major comment");
    });
});

describe("cleanReasoningTrailForBody", () => {
    it("drops chat status bullets before lift", () => {
        const cleaned = cleanReasoningTrailForBody(`• 已接收任务\n${longReview}`);
        expect(cleaned).toContain("missing scratch-prompt baseline");
        expect(cleaned).not.toContain("已接收任务");
    });

    it("drops Chinese host status bullets from the cuisine-task trail", () => {
        const cleaned = cleanReasoningTrailForBody(
            `• 执行环境已就绪\n• 正在分析任务并开始处理\n${cuisineCot}`,
        );
        expect(cleaned).not.toContain("执行环境已就绪");
        expect(cleaned).not.toContain("正在分析任务并开始处理");
        expect(cleaned).toContain("The user is asking");
    });
});

describe("shouldPromoteReasoningToBody", () => {
    it("does not copy the reasoning lane into an empty answer", () => {
        expect(longReview.length).toBeGreaterThanOrEqual(REASONING_BODY_MIN_CHARS);
        expect(shouldPromoteReasoningToBody("", longReview)).toBe(false);
        const review = visibleAssistantReplyForMessage("", longReview);
        expect(review.content).toBe("");
        expect(review.reasoning).toContain("Major comment");
        const scratch = [
            'The user wants a C++ "偷金子游戏" (steal gold game). I need to start with T1.',
            "",
            "Let me check the workspace contents first.",
        ].join("\n");
        const split = visibleAssistantReplyForMessage("", scratch);
        expect(split.content).toBe("");
        expect(split.reasoning).toContain("The user wants a C++");
    });

    it("does not copy a peel that is already the reasoning lane", () => {
        const scratch = "The user wants a plan.";
        const split = visibleAssistantReplyForMessage(`<think>${scratch}</think>`, scratch);
        expect(split.content).toBe("");
        expect(split.reasoning).toBe(scratch);
    });

    it("promotes a short follow-up when reasoning is the real deliverable", () => {
        expect(shouldPromoteReasoningToBody(shortFollowUp, longReview)).toBe(true);
    });

    it("leaves short thinking next to a real answer in the thinking panel", () => {
        const answer = "今天宁波晴，气温 22 到 28 度，东南风。建议出门带一件薄外套。";
        expect(shouldPromoteReasoningToBody(answer, "Checking the forecast.")).toBe(false);
    });

    it("does not promote a short reasoning-only trail", () => {
        expect(shouldPromoteReasoningToBody("", "Need to persist the report.")).toBe(false);
    });

    it("does not glue a long trail in front of an already-substantial answer", () => {
        const answer = "这是一份已经足够长的正式答复正文，不应当被思考过程覆盖。".repeat(30);
        expect(answer.length).toBeGreaterThanOrEqual(REASONING_BODY_MIN_CHARS);
        expect(shouldPromoteReasoningToBody(answer, longReview)).toBe(false);
        expect(liftReasoningIntoBody(answer, longReview)).toBe(answer);
    });

    it("does not prepend internal CoT onto a concise official answer", () => {
        expect(cuisineAnswer.length).toBeGreaterThan(REASONING_FOLLOWUP_MAX_CHARS);
        expect(cuisineAnswer.length).toBeLessThan(REASONING_BODY_MIN_CHARS);
        expect(looksLikeInternalMonologue(cuisineCot)).toBe(true);
        expect(shouldPromoteReasoningToBody(cuisineAnswer, cuisineCot)).toBe(false);
        expect(liftReasoningIntoBody(cuisineAnswer, cuisineCot)).toBe(cuisineAnswer);
    });
});

describe("mergeReasoningIntoBody", () => {
    it("returns reasoning when content is empty", () => {
        expect(mergeReasoningIntoBody("", longReview)).toBe(longReview);
    });

    it("appends a distinct follow-up after the reasoning trail", () => {
        expect(mergeReasoningIntoBody(shortFollowUp, longReview)).toBe(`${longReview}\n\n${shortFollowUp}`);
    });

    it("does not duplicate when the body already contains the trail", () => {
        const combined = `${longReview}\n\n${shortFollowUp}`;
        expect(mergeReasoningIntoBody(combined, longReview)).toBe(combined);
        expect(bodyAlreadyHasReasoning(combined, longReview)).toBe(true);
        expect(bodyAlreadyHasReasoning(longReview, longReview)).toBe(true);
    });

    it("keeps the trail when it already ends with the follow-up", () => {
        const think = `${longReview}\n\n${shortFollowUp}`;
        expect(mergeReasoningIntoBody(shortFollowUp, think)).toBe(think);
    });

    it("does not drop a polished follow-up that only appears mid-trail", () => {
        const think = `${longReview}\n请告知如何处理。\n${"more analysis. ".repeat(20).trim()}`;
        const body = "请告知如何处理。";
        expect(mergeReasoningIntoBody(body, think)).toBe(`${think}\n\n${body}`);
    });
});

describe("liftReasoningIntoBody", () => {
    it("leaves ordinary answers unchanged", () => {
        expect(liftReasoningIntoBody("It is sunny.", "Checking the forecast.")).toBe("It is sunny.");
    });

    it("lifts a long trail next to a thin follow-up", () => {
        expect(liftReasoningIntoBody(shortFollowUp, longReview)).toContain("missing scratch-prompt baseline");
        expect(liftReasoningIntoBody(shortFollowUp, longReview)).toContain("英文版 Reviewer Report");
    });
});

describe("visibleAssistantReplyForMessage", () => {
    it("keeps a tool-call turn's reasoning out of the bubble", () => {
        const thought = "直接搜索北京今天的天气，再根据结果回答。".repeat(20);
        const visible = visibleAssistantReplyForMessage("", thought, { toolCalls: true });
        expect(visible.content).toBe("");
        expect(visible.reasoning).toBe(thought);
    });

    it("keeps a preface that arrived with the tool call", () => {
        const visible = visibleAssistantReplyForMessage("我先查一下。", "直接搜索。", { toolCalls: true });
        expect(visible.content).toBe("我先查一下。");
        expect(visible.reasoning).toBe("直接搜索。");
    });

    it("drops sentinels glued between tokens before the bubble is painted", () => {
        const visible = visibleAssistantReplyForMessage("The\x01 user\x01Ma\x01Cl", "desk\x01top", { toolCalls: true });
        expect(visible.content).toBe("The userMaCl");
        expect(visible.reasoning).toBe("desktop");
    });

    it("peels a plan once the glued reasoning sentinel is gone", () => {
        const plan = "The\x01 user wants me to SSH into a Linux server and upgrade desktopd and MaClawSrv following the documentation.";
        const visible = visibleAssistantReplyForMessage(plan, "", { live: true });
        expect(visible.content).toBe("");
        expect(visible.reasoning.startsWith("The user wants")).toBe(true);
        expect(visible.reasoning.includes("\x01")).toBe(false);
    });
});

describe("resolveVisibleAssistantReply", () => {
    it("moves a hidden deliverable into the body and hides the thinking panel", () => {
        const visible = resolveVisibleAssistantReply(shortFollowUp, longReview);
        expect(visible.content).toContain("missing scratch-prompt baseline");
        expect(visible.content).toContain("英文版 Reviewer Report");
        expect(visible.reasoning).toBe("");
    });

    it("keeps live streaming in the thinking panel", () => {
        const visible = resolveVisibleAssistantReply(shortFollowUp, longReview, { live: true });
        expect(visible.content).toBe(shortFollowUp);
        expect(visible.reasoning).toBe(longReview);
    });

    it("strips leading host status from the body while a round is still live", () => {
        const visible = resolveVisibleAssistantReply(
            "• 执行环境已就绪\n今天宁波晴。",
            "Checking the forecast.",
            { live: true },
        );
        expect(visible.content).toBe("今天宁波晴。");
        expect(visible.reasoning).toBe("Checking the forecast.");
    });

    it("hides the thinking panel when the body already contains the trail", () => {
        const combined = `${longReview}\n\n${shortFollowUp}`;
        const visible = resolveVisibleAssistantReply(combined, longReview);
        expect(visible.content).toBe(combined);
        expect(visible.reasoning).toBe("");
    });

    it("leaves ordinary short CoT in the thinking panel", () => {
        const visible = resolveVisibleAssistantReply("It is sunny.", "Checking the forecast.");
        expect(visible.content).toBe("It is sunny.");
        expect(visible.reasoning).toBe("Checking the forecast.");
    });

    it("does not hide short CoT just because the answer quotes a phrase from it", () => {
        const thought = "Checking the forecast.";
        const answer = `Today is sunny. ${thought} Bring a jacket.`;
        const visible = resolveVisibleAssistantReply(answer, thought);
        expect(visible.content).toBe(answer);
        expect(visible.reasoning).toBe(thought);
    });

    it("does not hide thinking when a long trail is only quoted mid-body", () => {
        const answer = `前言。\n\n${longReview}\n\n后记。`;
        const visible = resolveVisibleAssistantReply(answer, longReview);
        expect(visible.content).toBe(answer);
        expect(visible.reasoning).toBe(longReview);
    });

    it("keeps cuisine CoT in the thinking panel and the Chinese answer in the body", () => {
        const visible = resolveVisibleAssistantReply(cuisineAnswer, cuisineCot);
        expect(visible.content).toContain("泸州菜和成都菜同属川菜");
        expect(visible.content).not.toContain("The user is asking");
        expect(visible.content).not.toContain("Let me think");
        expect(visible.reasoning).toContain("The user is asking");
        expect(visible.reasoning).toContain("Let me think");
    });

    it("peels a persisted mix of status, CoT, and official answer", () => {
        const mixed = `• 执行环境已就绪\n• 正在分析任务并开始处理\n${cuisineCot}\n${cuisineAnswer}`;
        const visible = resolveVisibleAssistantReply(mixed, `• 执行环境已就绪\n${cuisineCot}`);
        expect(visible.content.trim()).toBe(cuisineAnswer);
        expect(visible.content).not.toContain("执行环境已就绪");
        expect(visible.content).not.toContain("The user is asking");
        expect(visible.reasoning).toContain("The user is asking");
        expect(visible.reasoning).not.toContain("执行环境已就绪");
    });

    it("splits a reasoning-only monologue that already contains the official answer", () => {
        const trail = `${cuisineCot}\n${cuisineAnswer}`;
        const visible = resolveVisibleAssistantReply("", trail);
        expect(visible.content).toContain("泸州菜和成都菜同属川菜");
        expect(visible.content).not.toContain("The user is asking");
        expect(visible.reasoning).toContain("Let me think");
    });

    it("splits CoT that was dumped into content with an empty reasoning field", () => {
        const mixed = `${cuisineCot}\n${cuisineAnswer}`;
        const visible = resolveVisibleAssistantReply(mixed, "");
        expect(visible.content).toContain("泸州菜和成都菜同属川菜");
        expect(visible.content).not.toContain("The user is asking");
        expect(visible.reasoning).toContain("Let me think");
    });

    it("does not treat an early No tools needed line as the start of the official answer", () => {
        const trail = [
            "The user is asking about Luzhou vs Chengdu cuisine.",
            "No tools needed, this is already known.",
            "",
            "Let me think about river schools, spice levels, and representative dishes. ".repeat(8).trim(),
            "I should answer concisely in Chinese.",
            "",
            cuisineAnswer,
        ].join("\n");
        const visible = resolveVisibleAssistantReply("", trail);
        expect(visible.content).toBe(cuisineAnswer);
        expect(visible.reasoning).toContain("Let me think about river schools");
        expect(visible.reasoning).not.toContain("流派归属");
    });

    it("does not treat an analysis deliverable as internal monologue", () => {
        expect(looksLikeInternalMonologue("I am analyzing the architecture and the missing scratch-prompt baseline.")).toBe(false);
        expect(shouldPromoteReasoningToBody(shortFollowUp, `${longReview}\nI am analyzing the architecture.`)).toBe(true);
    });

    it("keeps a figure-planning monologue out of a short companion answer", () => {
        const plan = [
            "The user wants only Figure 3 — the embedded bitmap, not the whole page. I should try pdf_extract_images on page 6.",
            "",
            "Let me call pdf_extract_images with page=6. If extraction fails, render the page.",
            "",
            "Figure 3 is a vector graphic — can't extract as bitmap. Only option: render page 6. Let me render at 220 dpi.",
        ].join("\n").padEnd(REASONING_BODY_MIN_CHARS + 40, " ");
        const answer = "Figure 3 是矢量绘制的，无法单独抠成图片文件。下图就是 Figure 3：\n\n图2";
        expect(answer.length).toBeLessThan(REASONING_FOLLOWUP_MAX_CHARS);
        expect(looksLikeInternalMonologue(plan)).toBe(true);
        expect(shouldPromoteReasoningToBody(answer, plan)).toBe(false);
        const visible = resolveVisibleAssistantReply(answer, plan);
        expect(visible.content).toBe(answer);
        expect(visible.reasoning).toContain("The user wants only Figure 3");
        expect(visible.reasoning).toContain("Let me render at 220 dpi");
    });

    it("peels a short figure answer that starts with Figure off the plan", () => {
        const plan = [
            "The user wants only Figure 3 — the embedded bitmap, not the whole page.",
            "",
            "Let me render page 6. The tool can only produce a full page.",
        ].join("\n").padEnd(REASONING_BODY_MIN_CHARS + 40, " ");
        const answer = "Figure 3 是矢量绘制的，无法单独抠成图片文件。下图右栏就是 Figure 3：\n\n图2";
        expect(answer.length).toBeLessThan(REASONING_FOLLOWUP_MAX_CHARS);
        const visible = resolveVisibleAssistantReply(`${plan}\n\n${answer}`, "");
        expect(visible.content).toBe(answer);
        expect(visible.reasoning).toContain("The user wants only Figure 3");
        expect(visible.content).not.toContain("Let me render page 6");
    });

    it("does not cut at Chinese notes inside English CoT", () => {
        const trail = [
            "The user is asking about Luzhou vs Chengdu cuisine.",
            "",
            "泸州菜 and 成都菜 are both part of 川菜. Chengdu is 上河帮.",
            "Let me think about spice levels, river schools, and representative dishes. ".repeat(6).trim(),
            "",
            cuisineAnswer,
        ].join("\n");
        const visible = resolveVisibleAssistantReply("", trail);
        expect(visible.content).toBe(cuisineAnswer);
        expect(visible.reasoning).toContain("Let me think about spice levels");
        expect(visible.reasoning).toContain("泸州菜 and 成都菜 are both part of 川菜");
    });

    it("ignores an early I'll answer that still leaves CoT in the remainder", () => {
        const trail = [
            "The user is asking about Luzhou vs Chengdu cuisine.",
            "I'll answer once I finish thinking.",
            "",
            "Let me think about river schools, spice levels, and representative dishes. ".repeat(6).trim(),
            "",
            cuisineAnswer,
        ].join("\n");
        const visible = resolveVisibleAssistantReply("", trail);
        expect(visible.content).toBe(cuisineAnswer);
        expect(visible.reasoning).toContain("Let me think about river schools");
    });

    it("does not treat Let me write as the start of the official answer", () => {
        const trail = [
            "The user is asking me to add a file.",
            "Let me write hello.cpp.",
            "",
            "Need to check the include path, CMake target, and a smoke test. ".repeat(6).trim(),
            "",
            cuisineAnswer,
        ].join("\n");
        const visible = resolveVisibleAssistantReply("", trail);
        expect(visible.content).toBe(cuisineAnswer);
        expect(visible.reasoning).toContain("Let me write hello.cpp.");
        expect(visible.reasoning).toContain("Need to check the include path");
    });

    it("does not split an official English reply that starts with I'll answer", () => {
        const answer = [
            "I'll answer directly.",
            "",
            "Ningbo is sunny today, 22 to 28C, with a southeast breeze. Bring a light jacket if you go out after dusk, and skip the heavy coat.",
        ].join("\n");
        expect(looksLikeInternalMonologue(answer)).toBe(false);
        const visible = resolveVisibleAssistantReply(answer, "");
        expect(visible.content).toBe(answer);
        expect(visible.reasoning).toBe("");
    });

    it("does not cut at 下面给出 inside an already-Chinese official answer", () => {
        const trail = [
            "The user is asking about Luzhou vs Chengdu cuisine.",
            "Let me think about river schools and spice.",
            "I should answer concisely in Chinese.",
            "",
            cuisineAnswer,
            "",
            "下面给出代表菜：",
            "• 古蔺麻辣鸡与泸州白肉都是当地名菜，值得单独一说，不要把这行裁进思考过程。",
        ].join("\n");
        const visible = resolveVisibleAssistantReply("", trail);
        expect(visible.content.startsWith("泸州菜和成都菜同属川菜")).toBe(true);
        expect(visible.content).toContain("下面给出代表菜");
        expect(visible.reasoning).toContain("Let me think about river schools");
        expect(visible.reasoning).not.toContain("流派归属");
    });

    it("splits when the Chinese official answer starts with a markdown heading", () => {
        const headingAnswer = [
            "## 泸州菜和成都菜",
            "",
            "泸州菜偏小河帮，江湖气更重；成都菜属上河帮，调味层次更细。两者同属川菜，但风格差得很明显，不能混为一谈。代表菜也不一样：成都侧是回锅肉、麻婆豆腐，泸州侧是古蔺麻辣鸡、泸州白肉。",
        ].join("\n");
        const trail = [
            "The user is asking about Luzhou vs Chengdu cuisine.",
            "Let me think about river schools, spice levels, and representative dishes. ".repeat(4).trim(),
            "",
            headingAnswer,
        ].join("\n");
        const visible = resolveVisibleAssistantReply("", trail);
        expect(visible.content.startsWith("## 泸州菜和成都菜")).toBe(true);
        expect(visible.content).toContain("两者同属川菜");
        expect(visible.reasoning).toContain("Let me think about river schools");
        expect(visible.reasoning).not.toContain("两者同属川菜");
    });

    it("keeps a live thinking draft inside the panel instead of the answer body", () => {
        const draft = "The user is asking for today's forecast. Let me think through the snippets before answering. The dates disagree, so I should not paste the raw listing.";
        const visible = resolveVisibleAssistantReply(draft, "Checking the forecast.", { live: true });
        expect(visible.content).toBe("");
        expect(visible.reasoning).toContain("The user is asking");
        expect(visible.reasoning).toContain("Checking the forecast.");
    });

    it("peels a bulleted instruction recap off a short Chinese video answer", () => {
        const answer = "这是一个名为 [hsck123.com]2026_07_31_04_05_58.mp4 的视频文件。";
        expect(answer.length).toBeLessThan(REASONING_FOLLOWUP_MAX_CHARS);
        const plan = [
            "- User asks: \"这篇文档是什么？\" (What is this document?)",
            "- Attached file: c:\\\\users\\\\ma139\\\\downloads\\\\clip.mp4",
            "- System Prompt Instructions:",
            "  - Role: AI personal assistant.",
            "  - Specific constraint: only discuss this one file.",
            "  - Constraint: do not use tools.",
            "- The file extension is .mp4, which is a video file, not a document.",
            "",
            "- The file is clip.mp4.",
            "- It's a video file (MP4).",
            "- Concise answer. Language: Chinese. No tool use.",
            "- The user is asking what this document is.",
            "- Since the prompt has only the filename, describe the file from that name.",
        ].join("\n");
        const visible = resolveVisibleAssistantReply(`${plan}\n\n${answer}`, "");
        expect(visible.content).toBe(answer);
        expect(visible.reasoning).toContain("User asks");
        expect(visible.reasoning).toContain("System Prompt Instructions");
        expect(visible.content).not.toContain("System Prompt Instructions");
    });

    it("keeps a live answer in the bubble when it already follows the plan", () => {
        const plan = "The user is asking for the forecast. Let me think through the snippets before I answer. Several dates in the listing do not match today, so the raw page text cannot be the reply.\n\n";
        const answer = "重庆今天小雨，约 24~30℃，北风，风力不大。明天多云，约 24~31℃，北风。今起三天降雨集中在华西，外出建议带伞，并注意路面积水。空气湿度较高，体感偏闷热。";
        const visible = resolveVisibleAssistantReply(plan + answer, "", { live: true });
        expect(visible.content).toContain("重庆今天小雨");
        expect(visible.reasoning).toContain("The user is asking");
        expect(visible.reasoning).not.toContain("重庆今天小雨");
    });

    it("keeps a tool-call marker in the live answer", () => {
        const plan = "The user is asking for the forecast. Let me think through the snippets before I answer. Several dates in the listing do not match today, so the raw page text cannot be the reply.\n\n";
        const answer = "重庆今天小雨，约 24~30℃，北风，风力不大。明天多云，约 24~31℃，北风。今起三天降雨集中在华西，外出建议带伞，并注意路面积水。空气湿度较高，体感偏闷热。";
        const marked = `${plan}<!--maclaw-tool:call-1-->\n\n${answer}`;
        const visible = resolveVisibleAssistantReply(marked, "", { live: true });
        expect(visible.content).toContain("<!--maclaw-tool:call-1-->");
        expect(visible.content).toContain("重庆今天小雨");
        expect(visible.reasoning).toContain("The user is asking");
        expect(visible.reasoning).not.toContain("maclaw-tool");
        expect(visible.reasoning).not.toContain("重庆今天小雨");
    });
});

describe("parkReplacedStreamInReasoning", () => {
    it("keeps thinking that the final answer replaces", () => {
        const thinking = "The user is asking for Chongqing weather. Let me think through the search snippets and then write a short forecast.";
        const answer = "重庆今天小雨，约 24~30℃，北风。明天多云，约 24~31℃。";
        const kept = parkReplacedStreamInReasoning(thinking, answer, "• 已接收任务");
        expect(kept).toContain("The user is asking");
        expect(kept).toContain("• 已接收任务");
        expect(kept).not.toContain("24~30℃");
    });

    it("parks a monologue prefix when the answer is the streamed tail", () => {
        const thinking = "The user is asking for Chongqing weather. Let me think through the search snippets and then write a short forecast.";
        const answer = "重庆今天小雨，约 24~30℃，北风。明天多云，约 24~31℃。";
        const kept = parkReplacedStreamInReasoning(`${thinking}\n\n${answer}`, answer, "");
        expect(kept).toContain("The user is asking");
        expect(kept).not.toContain("24~30℃");
    });

    it("does not file the answer when the bubble already kept the later offer with it", () => {
        const answer = "git stash = 把当前还没提交的改动临时保存起来，让工作区变干净。常用命令包括 pop 和 apply。";
        const offer = "需要的话，我可以再展开两点：stash 冲突怎么解。";
        const streamed = `${answer}\n\n${offer}`;
        const scratch = "Let me not call tools. I'll finalize.";
        expect(parkReplacedStreamInReasoning(streamed, streamed, scratch)).toBe(scratch);
    });

    it("keeps a long working note that a short report replaces", () => {
        const note = "工作过程已经核对完指标，并把结果写进阶段记录。".repeat(4);
        const report = "第 3 步已完成并归档。";
        expect(note.length).toBeGreaterThan(report.length);
        const kept = parkReplacedStreamInReasoning(`${note}\n\n${report}`, report, "");
        expect(kept).toContain("工作过程");
        expect(kept).not.toContain("第 3 步已完成");
    });

    it("parks a short lead-in when the final answer is the longer part", () => {
        const lead = "找到了布偶猫图片资源，但是 office 工具被拒绝了，这一步先停在搜索结果上。";
        const answer = "看来生成PPT的工具当前不可用。让我为你整理一份完整的布偶宝宝5岁生日PPT内容，你可以直接复制到PowerPoint或Canva中制作。";
        expect(lead.length).toBeLessThanOrEqual(answer.length);
        const kept = parkReplacedStreamInReasoning(`${lead}\n\n${answer}`, answer, "先搜索图片资源。");
        expect(kept).toContain("布偶猫");
        expect(kept).toContain("先搜索图片资源。");
        expect(kept).not.toContain("PowerPoint");
    });

    it("does not copy the answer into the thinking panel when nothing was replaced", () => {
        const answer = "重庆今天小雨，约 24~30℃，北风。明天多云，约 24~31℃。外出建议带伞。";
        expect(parkReplacedStreamInReasoning(answer, answer, "Checking the forecast.")).toBe("Checking the forecast.");
    });

    it("does not file a rewritten forecast under thinking", () => {
        const draft = "重庆今天小雨，约 24~30℃，北风。明天多云，约 24~31℃。外出记得带伞，湿度偏高。";
        const answer = "重庆今天小雨，24~30℃。明天多云，24~31℃。建议带伞。";
        expect(parkReplacedStreamInReasoning(draft, answer, "")).toBe("");
    });

    it("keeps a short live forecast in the bubble after the plan", () => {
        const plan = "The user is asking for the forecast. Let me think through the snippets before answering.\n\n";
        const answer = "重庆今天小雨，约 24~30℃，北风不大，建议带伞。";
        const visible = resolveVisibleAssistantReply(plan + answer, "", { live: true });
        expect(visible.content).toContain("重庆今天小雨");
        expect(visible.reasoning).toContain("The user is asking");
        expect(visible.reasoning).not.toContain("建议带伞");
    });

    it("does not keep a search digest that the forecast replaces", () => {
        const digest = "根据公开检索，相关信息如下：\n\n1. 重庆-天气预报\n09/25 周五小雨 北风 30℃ 24℃。09/26 周六多云 北风 31℃ 24℃。今起三天华西有明显降雨，外出注意带伞。";
        const answer = "重庆今天小雨，约 24~30℃，北风。明天多云，约 24~31℃。";
        expect(parkReplacedStreamInReasoning(digest, answer, "")).toBe("");
    });
});

describe("separateReasoningFromBody", () => {
    it("does not lift a hidden review onto the coding-workbench body", () => {
        const separated = separateReasoningFromBody(shortFollowUp, longReview);
        expect(separated.content).toBe(shortFollowUp);
        expect(separated.reasoning).toBe(longReview);
    });

    it("keeps a mid-body quoted status line in the official answer", () => {
        const answer = `${cuisineAnswer}\n有人把“执行环境已就绪”写进了正文，这行必须保留。`;
        const separated = separateReasoningFromBody(
            `• 执行环境已就绪\n${answer}`,
            cuisineCot,
        );
        expect(separated.content).toContain("有人把“执行环境已就绪”写进了正文，这行必须保留。");
        expect(separated.content.startsWith("• 执行环境已就绪")).toBe(false);
        expect(separated.reasoning).toContain("The user is asking");
    });

    it("peels a shorter monologue prefix without waiting for a 600-char trail", () => {
        const cot = [
            "The user is asking about Luzhou vs Chengdu cuisine.",
            "Let me think about the river schools and spice levels.",
            "I should answer concisely in Chinese.",
        ].join("\n");
        expect(cot.length).toBeLessThan(REASONING_BODY_MIN_CHARS);
        const separated = separateReasoningFromBody(`${cot}\n\n${cuisineAnswer}`, cot);
        expect(separated.content).toBe(cuisineAnswer);
        expect(separated.reasoning).toBe(cot);
    });

    it("keeps the longer CoT when content holds a fuller trail than reasoning", () => {
        const shortThink = "The user is asking about cuisine.";
        const separated = separateReasoningFromBody(`${cuisineCot}\n${cuisineAnswer}`, shortThink);
        expect(separated.content).toBe(cuisineAnswer);
        expect(separated.reasoning.length).toBeGreaterThan(shortThink.length);
        expect(separated.reasoning).toContain("Let me think");
    });
});

describe("reply render cache", () => {
    const trail = [
        "• 执行环境已就绪\n",
        "The user wants a small C++ file.\n",
        "```cpp\n",
        "Tool: not a call\n",
        "```\n",
        "Browser: hidden\n",
        "int main() {}\n",
        "## 质量审计\n",
        "passed\n",
    ].join("");
    const answer = [
        "Created hello.cpp.\n",
        "```cpp\n",
        "int main() { return 0; }\n",
        "```\n",
        "Hello Tool: stay in the sentence.\n",
        "Next paragraph.\n",
        "## 验证结果\n",
        "cl passed\n",
        "Browser: do not show\n",
    ].join("");

    it("matches the full reasoning clean as the trail grows and when it is rewritten", () => {
        const id = "reply-trail-grow";
        let raw = "";
        for (let end = 1; end <= trail.length; end += 5) {
            raw = trail.slice(0, end);
            expect(reasoningCleanedForMessage(id, raw)).toBe(cleanReasoningTrailForBody(raw));
        }
        expect(reasoningCleanedForMessage(id, trail)).toBe(cleanReasoningTrailForBody(trail));
        expect(reasoningCleanedForMessage("reply-trail-other", cuisineCot)).toBe(cleanReasoningTrailForBody(cuisineCot));
    });

    it("matches the audit and role strips as the answer grows", () => {
        const id = "reply-body-grow";
        for (let end = 1; end <= answer.length; end += 4) {
            const slice = answer.slice(0, end);
            const shown = replyBodyForDisplay(id, slice);
            const audited = stripCodingAgentAuditSections(slice);
            expect(shown.audited).toBe(audited);
            expect(shown.visible).toBe(stripRolePrefixForDisplay(audited));
        }
        const rewritten = replyBodyForDisplay(id, "A different answer.");
        expect(rewritten.visible).toBe("A different answer.");
        expect(contentAuditForMessage("audit-grow", answer)).toBe(stripCodingAgentAuditSections(answer));
        expect(contentAuditForMessage("audit-grow", `${answer}\nkept`)).toBe(stripCodingAgentAuditSections(`${answer}\nkept`));
    });

    it("splits a coding reply the same way after the thought has already been cleaned", () => {
        const id = "reply-split";
        let content = "";
        for (const piece of ["Created ", "hello.cpp.", "\nIt compiles."]) {
            content += piece;
            expect(visibleReplyForAssistantMessage(id, content, trail, { coding: true })).toEqual(
                visibleAssistantReplyForMessage(content, cleanReasoningTrailForBody(trail), { coding: true }),
            );
        }
    });

    it("cleans a goal continuation header the same way on a growing thought and a full pass", () => {
        const id = "goal-header-trail";
        const header = "[系统续接][execute] 按步骤执行目标：开发 c++ 贪吃蛇游戏\n";
        let raw = "";
        for (const piece of [header, "先画窗口。"]) {
            raw += piece;
            expect(reasoningCleanedForMessage(id, raw)).toBe(cleanReasoningTrailForBody(raw));
            expect(reasoningCleanedForMessage(id, raw)).not.toContain("[系统续接]");
        }
    });

    it("hides the goal continuation header from the answer and the thinking trail", () => {
        const header = "[系统续接][execute] 按步骤执行目标：开发 c++ 贪吃蛇游戏";
        const body = "本轮只能提交步骤 4：实现绘制与界面。";
        const shown = visibleAssistantReplyForMessage(`${header}\n\n${body}`, `${header}\n先画窗口。`, { coding: true });
        expect(shown.content).toBe(body);
        expect(shown.reasoning).toBe("先画窗口。");
        expect(`${shown.content}\n${shown.reasoning}`).not.toContain("[系统续接]");
    });
});
