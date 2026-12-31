import { Suspense, lazy, useEffect, useLayoutEffect, useRef, useState } from "react";
import { BubaoConnectors, BubaoProfileBriefing, GetMaclawLLMProviders } from "../../../wailsjs/go/main/App";
import { EventsOn } from "../../../wailsjs/runtime";
import { EVENT_BUBAO_PROFILE_BRIEFING, EVENT_BUBAO_QUEUE_UPDATE, EVENT_BUBAO_TASK_STATUS, EVENT_OPEN_BUBAO_WORKBENCH } from "../../constants/events";
import type { Theme } from "../ai/aiAssistantPanelTheme";
import { useOptionalToast } from "../Toast";
import type { BubaoCatalogTask, BubaoSavedPet } from "./BubaoWorkbench";

const BubaoWorkbench = lazy(() => import("./BubaoWorkbench").then((m) => ({ default: m.BubaoWorkbench })));
import {
    acceptStewardReport,
    applyStewardQueueUpdate,
    applyStewardTaskStatus,
    parseStewardReport,
    stewardReportNeedsToast,
    stewardReportToastText,
    stewardReportToastType,
    stewardTaskByMBotRequest,
    bubaoTaskModelOptions,
    type BubaoProfileRef,
    type BubaoProviderRef,
    type BubaoTaskModelOption,
    type BubaoTaskProviderWire,
} from "./bubaoSteward";
import {
    acceptBubaoMbotReport,
    bubaoMbotReportNeedsToast,
    bubaoMbotReportSentence,
    bubaoMbotReportStatus,
    parseBubaoMbotDelivery,
    parseBubaoMbotResponse,
} from "./bubaoMbot";
import { appendBubaoBriefingMessage, hydrateBubaoChatFromBackend, upsertBubaoChatReport } from "./bubaoChat";
import { normalizeBubaoProfileBriefing } from "./bubaoProfile";
import { normalizeBubaoConnectors, type BubaoConnector } from "./bubaoSteward";
import { bumpBubaoUnread, clearBubaoUnread } from "./bubaoUnread";
import { clearBubaoReturnTask } from "./bubaoReturn";
import { noteBubaoCoverOpen } from "./bubaoCover";

interface Props {
    /** Whether the host's AI surface is currently visible. Controls whether
     * the workbench's embedded notification center handles bell events and
     * urgent toasts while the cover is open. */
    active?: boolean;
    lang?: string;
    underlyingTabId?: string | null;
    /** Live visible-tab identity key; forwarded so the cover can retire when
     * another tab activates underneath it. */
    activeTabKey?: string;
    tasks?: BubaoCatalogTask[];
    livePaths?: readonly string[];
    savedPet?: BubaoSavedPet;
    profile?: BubaoProfileRef | null;
    providers?: BubaoProviderRef[];
    availability?: string;
    /** 聊天字体设置（与 agent 轨迹同一份），转发给工作台。 */
    chatFontSize?: number;
    chatFontFamily?: string;
    /** Markdown 渲染用的主题；App 按当前明暗方案传下来，预览/测试省略时
     * 工作台按存储的外观设置自行解析。 */
    theme?: Theme;
    /** 启动界面选择 = 布宝工作台时挂载即打开，不再等侧边栏按钮；新任务
     * （默认）则不开盖子，让新任务创建页顶到最前。配置读盘可能晚于挂载
     * 才翻这个值，用户没碰过盖子时跟着它走。用户关掉之后不再自动重开 —
     * — 「默认」只管这一次启动。 */
    defaultOpen?: boolean;
    /** 工作台右上角的窗口控制对（与其它 agent 界面同款）：×＝隐藏窗口，
     * □＝最大化/还原。缺省时两个按钮都不渲染。 */
    onHideWindow?: () => void;
    onToggleMaximize?: () => void;
    maximized?: boolean;
    onOpenTask: (projectPath: string) => void;
}

export function BubaoWorkbenchHost({
    active = true,
    lang,
    underlyingTabId,
    activeTabKey,
    tasks,
    livePaths,
    savedPet,
    profile,
    providers,
    availability,
    chatFontSize,
    chatFontFamily,
    theme,
    defaultOpen = false,
    onHideWindow,
    onToggleMaximize,
    maximized,
    onOpenTask,
}: Props) {
    const [open, setOpen] = useState(defaultOpen);
    // 任务状态事件来一次，工作台的待处理条就跟着刷新一次。事件统一在宿主订
    // 阅，这里只把次数传下去，避免同一事件在两个组件各挂一份监听。
    const [pendingTick, setPendingTick] = useState(0);
    // 盖子的来路：启动默认（defaultOpen 那一顶）还是用户手势打开的。
    //
    // 启动那一顶底下压着面板自己的「恢复上次任务」：面板一挂载就把上次
    // 那个任务页签恢复成当前页签，页签身份随之一变。那是启动自己做的，
    // 不是用户点的任务 —— 盖子不能因此退场，退场了用户看到的就是某个
    // 任务的 agent 界面，而不是工作台（用户要的是「启动即工作台」）。
    //
    // 用户手势打开的盖子仍按老规矩：底下页签一变就退场（那才是用户
    // 点了一个任务、却开在盖子底下）。启动那一顶的退场改跟用户手势走：
    // 任务列表点一行（本地/远端/云端）、点数字员工、打开历史会话、开专家
    // 或项目页签，都会显式调 dismissBubaoCover。启动那一顶不跟页签身份走，
    // 不调的话会话开在盖子底下。
    //
    // 来路在一顶盖子的生命周期里是定死的：启动那一顶到关掉为止都是
    // 'startup'（中途点侧边栏按钮也不会改判 —— 用户本来就要看工作台）；
    // 关掉之后由手势打开的才是 'user'。
    const [coverOrigin, setCoverOrigin] = useState<'startup' | 'user' | null>(defaultOpen ? 'startup' : null);
    // 这件活能跑在哪些模型上。清单来自后端 —— 后端说能用的，这里才摆出来；
    // 摆不出来的那些，建任务时会被后端回落并标出来。
    const [taskProviders, setTaskProviders] = useState<BubaoTaskModelOption[]>([]);
    // 这台机器能接的连接器。拿不到就摆空清单 —— 工作台会直说还没装，
    // 不猜也不装。
    const [connectors, setConnectors] = useState<BubaoConnector[]>([]);
    // 盖子默认打开时把当时的任务身份一并钉住，与事件打开路径同款。
    const [pinnedTab, setPinnedTab] = useState<string | null>(defaultOpen ? (underlyingTabId ?? null) : null);
    // 盖子开没开的同步镜像。汇报回调那一刻就要知道，不能等 effect 补：
    // 用户刚点开工作台、布宝的汇报正好这一刻到，它应该算「正在看」。
    const openRef = useRef(open);
    // 启动默认可能晚于宿主挂载才定下来：加载壳跟着环境检查走，不跟配置
    // 读盘走，defaultOpen（启动界面选择）在配置落地那一刻才从「新任务」
    // 默认值翻到布宝工作台。用户还没碰过盖子时跟着这个迟到的默认走；
    // 用户开过或关过一次，手势说了算，默认就不再同步。
    const startupDefaultRef = useRef(defaultOpen);
    const coverTouchedRef = useRef(false);
    useEffect(() => {
        if (startupDefaultRef.current === defaultOpen) return;
        startupDefaultRef.current = defaultOpen;
        if (coverTouchedRef.current) return;
        setOpen(defaultOpen);
        setCoverOrigin(defaultOpen ? 'startup' : null);
        setPinnedTab(defaultOpen ? (underlyingTabId ?? null) : null);
        if (defaultOpen) {
            // 迟到的默认开了盖子：工作台这就在眼前，未读与「归家」一并
            // 清掉 —— 与「挂载即开」那条 effect 同一口径。
            clearBubaoUnread();
            clearBubaoReturnTask();
        }
    }, [defaultOpen, underlyingTabId]);

    useEffect(() => {
        const onOpen = () => {
            openRef.current = true;
            // 用户手势打开的盖子不再跟迟到的启动默认走。
            coverTouchedRef.current = true;
            setPinnedTab(underlyingTabId ?? null);
            // 侧边栏按钮/归家按钮打开的盖子：用户自己要看工作台，底下
            // 页签再变就是有人抢场，按老规矩退场。盖子已经开着的时候不改
            // 来路 —— 那一顶的判据是它自己怎么来的。
            setCoverOrigin(prev => (prev === null ? 'user' : prev));
            setOpen(true);
            // 用户把工作台打开了：没说过的那几条这就在聊天里了，角标归零。
            clearBubaoUnread();
            // 已经回到布宝这边了：任务顶上那条「归家」的路收起来。
            clearBubaoReturnTask();
        };
        window.addEventListener(EVENT_OPEN_BUBAO_WORKBENCH, onOpen);
        return () => window.removeEventListener(EVENT_OPEN_BUBAO_WORKBENCH, onOpen);
    }, [underlyingTabId]);

    // 盖子一开始就是开着的（defaultOpen）：消息这就在眼前，未读归零。
    // 平时这一句是空转（应用刚起时未读本来就是 0），它守的是宿主被重挂
    // 的那一刻 —— 盖子又开了，未读却还挂着。
    useEffect(() => {
        if (openRef.current) clearBubaoUnread();
        // 启动就盖在工作台上：工作台就在眼前，不存在「归家」这条路。
        if (openRef.current) clearBubaoReturnTask();
    }, []);

    // 布宝 watcher 的汇报通道。
    //
    // 后端在后台盯着布宝交待出去的任务，工作台盖着没盖着都在盯。这里只
    // 负责接住汇报：板面翻状态；工作台开着的时候布宝自己在聊天里说；
    // 没开的时候没人会看见那句话，所以补一条应用内提示。
    //
    // 这个监听挂在宿主上，不挂在工作台里：工作台是盖子，盖子关掉就没有
    // 组件了，挂在它上面的监听会跟着一起消失，汇报也就没人接了。
    const toast = useOptionalToast();
    const langRef = useRef(lang);
    const toastRef = useRef(toast);
    useEffect(() => { openRef.current = open; }, [open]);
    // 标题条跟着盖子让位：盖子开着，面板标题条（新建任务导引页同款）整条
    // 隐藏，工作台自己的标题条（布宝工作台）就是顶栏；关了恢复面板标题条。
    // 开闭状态发布到 bubaoCover（模块级，与标题条没有共同父组件）。
    // 用 useLayoutEffect：发布必须落在首帧绘制之前 —— 启动默认盖子开着
    // （defaultOpen），等普通 effect 再发布，面板标题条会先画一帧再隐藏，
    // 用户看到的就是「布宝工作台跳变成布宝管家」那一下。
    // 卸载时发 false：切走 AI 标签页宿主整个卸载，不能把「开着」留在
    // 模块状态里；回来时宿主重挂，这条 effect 会再补上真值。
    useLayoutEffect(() => {
        noteBubaoCoverOpen(open);
        return () => noteBubaoCoverOpen(false);
    }, [open]);
    useEffect(() => { langRef.current = lang; }, [lang]);
    useEffect(() => { toastRef.current = toast; }, [toast]);
    // 聊天存档水合：宿主挂载时读一次档，但只取去重键和序号 —— 上一次的
    // 对话不装回界面（启动即清屏），工作台开场只等本轮的画像卡。模块级
    // 幂等 —— 宿主随 AI 页签重挂不会重复装载，重挂时早已是水合过的状态。
    useEffect(() => {
        hydrateBubaoChatFromBackend();
    }, []);
    // 服务商清单：建任务要用的模型就在这份清单里。拿不到不挡路 ——
    // 那就每一件活都跟随默认，板面照旧。
    useEffect(() => {
        let cancelled = false;
        void (async () => {
            try {
                const data = await GetMaclawLLMProviders() as {
                    providers?: unknown;
                    Providers?: unknown;
                    current?: unknown;
                    Current?: unknown;
                } | null;
                if (cancelled) return;
                const rows = (data?.providers ?? data?.Providers);
                setTaskProviders(bubaoTaskModelOptions(
                    Array.isArray(rows) ? rows as BubaoTaskProviderWire[] : [],
                    String(data?.current ?? data?.Current ?? ""),
                ));
            } catch {
                if (!cancelled) setTaskProviders([]);
            }
        })();
        return () => { cancelled = true; };
    }, []);
    // 连接器清单：这台机器装了哪些能接的东西（本地 MCP + 能力市场装的）。
    // 拿不到不是错 —— 工作台会直说还没装。
    useEffect(() => {
        let cancelled = false;
        void (async () => {
            try {
                const rows = await BubaoConnectors();
                if (!cancelled) setConnectors(normalizeBubaoConnectors(rows));
            } catch {
                if (!cancelled) setConnectors([]);
            }
        })();
        return () => { cancelled = true; };
    }, []);
    useEffect(() => {
        const off = EventsOn(EVENT_BUBAO_TASK_STATUS, (payload: unknown) => {
            setPendingTick((n) => n + 1);
            const report = parseStewardReport(payload);
            if (!report) return;
            // 收下这条汇报，顺便问清楚它是不是新来的（同一轮同一原因只算一条）。
            const isNew = acceptStewardReport(report);
            // 盖子开着，布宝会在聊天里说这句话，就不用再敲一次门了。
            if (openRef.current) return;
            // 盖子关着：这句话用户还没看见，侧边栏布宝按钮上留一个未读角标。
            if (isNew) bumpBubaoUnread();
            if (!stewardReportNeedsToast(report.reason)) return;
            const show = toastRef.current;
            if (!show) return;
            show.showToast(
                stewardReportToastText(report, langRef.current),
                stewardReportToastType(report.reason),
            );
        });
        return () => { off?.(); };
    }, []);

    // 排队中的任务轮到执行、取消或失败（P2-1）：把板面行从合成排队路径
    // 切到真实任务路径并翻状态，排队中不再停留在列表里。
    useEffect(() => {
        const off = EventsOn(EVENT_BUBAO_QUEUE_UPDATE, (payload: unknown) => {
            if (applyStewardQueueUpdate(payload)) {
                setPendingTick((n) => n + 1);
            }
        });
        return () => { off?.(); };
    }, []);

    // 布宝开机时给的那张卡：用户画像 + 从画像里挑出来的几件可做的事。
    //
    // 后端在启动时读一遍用户的项目、算好这张卡，然后推过来。盖子关着的时候
    // 它照样推 —— 侧边栏布宝按钮上亮一个未读角标，用户点开就能看到。
    useEffect(() => {
        const off = EventsOn(EVENT_BUBAO_PROFILE_BRIEFING, (payload: unknown) => {
            const briefing = normalizeBubaoProfileBriefing(payload);
            if (!briefing) return;
            // 同一张卡只摆一次：重复推来的那张不是新闻。
            if (appendBubaoBriefingMessage(briefing) < 0) return;
            if (!openRef.current) bumpBubaoUnread();
        });
        return () => { off?.(); };
    }, []);

    // 补一次：这张卡可能算得比界面挂载还早，那次事件没人接。
    useEffect(() => {
        let cancelled = false;
        void (async () => {
            try {
                const rows = await BubaoProfileBriefing();
                if (cancelled) return;
                const briefing = normalizeBubaoProfileBriefing(rows);
                if (!briefing) return;
                if (appendBubaoBriefingMessage(briefing) < 0) return;
                if (!openRef.current) bumpBubaoUnread();
            } catch {
                // 拿不到不是错：工作台照旧。
            }
        })();
        return () => { cancelled = true; };
    }, []);

    // MBot 轮次的结果：本进程等的那一轮走 ai-assistant-response；窗口不在
    // 或进程重启时由 Hub 补发的交付走 desktop-bot-report。两条通道都按
    // request id 对到布宝派出的那一行，去重后只落一个气泡。
    useEffect(() => {
        const handle = (report: ReturnType<typeof parseBubaoMbotResponse>) => {
            if (!report) return;
            const task = stewardTaskByMBotRequest(report.requestId);
            if (!task) return;
            if (!acceptBubaoMbotReport(report)) return;
            applyStewardTaskStatus(task.id, bubaoMbotReportStatus(report));
            setPendingTick((n) => n + 1);
            const sentence = bubaoMbotReportSentence(report, task.mbotBotName || "", langRef.current);
            upsertBubaoChatReport({
                reason: report.reason,
                projectPath: "",
                key: `mbot:${report.requestId}:${report.reason}`,
                name: task.name,
                text: sentence,
                botName: task.mbotBotName,
            }, sentence);
            if (openRef.current) return;
            bumpBubaoUnread();
            if (!bubaoMbotReportNeedsToast(report)) return;
            const show = toastRef.current;
            if (!show) return;
            show.showToast(sentence, report.reason === "failed" ? "error" : "warning");
        };
        const offResponse = EventsOn("ai-assistant-response", (payload: unknown) => {
            handle(parseBubaoMbotResponse(payload));
        });
        const offDelivery = EventsOn("desktop-bot-report", (payload: unknown) => {
            handle(parseBubaoMbotDelivery(payload));
        });
        return () => {
            offResponse?.();
            offDelivery?.();
        };
    }, []);

    if (!open) return null;
    return (
        <Suspense fallback={null}>
            <BubaoWorkbench
                lang={lang}
                underlyingTabId={pinnedTab}
                activeTabKey={activeTabKey}
                tasks={tasks}
                livePaths={livePaths}
                retireOnTabChange={coverOrigin === 'user'}
                savedPet={savedPet}
                profile={profile}
                providers={providers}
                availability={availability}
                taskProviders={taskProviders}
                connectors={connectors}
                chatFontSize={chatFontSize}
                chatFontFamily={chatFontFamily}
                theme={theme}
                notificationsActive={active}
                onHideWindow={onHideWindow}
                onToggleMaximize={onToggleMaximize}
                maximized={maximized}
                pendingTick={pendingTick}
                onOpenTask={onOpenTask}
                onClose={() => {
                    // 同步翻镜像：盖子一关，这条路来的汇报就该算未读了。
                    openRef.current = false;
                    // 用户（或替用户开会的任务行点击）把盖子收起来了：迟到的
                    // 启动默认不许再把它顶回去。
                    coverTouchedRef.current = true;
                    setOpen(false);
                    // 盖子没了：下一次打开（手势）才算 'user'。
                    setCoverOrigin(null);
                }}
            />
        </Suspense>
    );
}
