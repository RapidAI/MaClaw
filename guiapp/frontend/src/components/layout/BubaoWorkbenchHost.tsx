import { useEffect, useRef, useState } from "react";
import { EventsOn } from "../../../wailsjs/runtime";
import { EVENT_BUBAO_TASK_STATUS, EVENT_OPEN_BUBAO_WORKBENCH } from "../../constants/events";
import { useOptionalToast } from "../Toast";
import { BubaoWorkbench, type BubaoCatalogTask, type BubaoSavedPet } from "./BubaoWorkbench";
import {
    acceptStewardReport,
    applyStewardTaskStatus,
    parseStewardReport,
    stewardReportNeedsToast,
    stewardReportToastText,
    stewardReportToastType,
    stewardTaskByMBotRequest,
    type BubaoProfileRef,
    type BubaoProviderRef,
} from "./bubaoSteward";
import {
    acceptBubaoMbotReport,
    bubaoMbotReportNeedsToast,
    bubaoMbotReportSentence,
    bubaoMbotReportStatus,
    parseBubaoMbotDelivery,
    parseBubaoMbotResponse,
} from "./bubaoMbot";
import { upsertBubaoChatReport } from "./bubaoChat";
import { bumpBubaoUnread, clearBubaoUnread } from "./bubaoUnread";

interface Props {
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
    /** 启动默认盖子在布宝工作台上：挂载即打开，不再等侧边栏按钮。
     * 用户关掉之后不再自动重开 —— 「默认」只管这一次启动。 */
    defaultOpen?: boolean;
    onOpenTask: (projectPath: string) => void;
}

export function BubaoWorkbenchHost({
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
    defaultOpen = false,
    onOpenTask,
}: Props) {
    const [open, setOpen] = useState(defaultOpen);
    // 盖子默认打开时把当时的任务身份一并钉住，与事件打开路径同款。
    const [pinnedTab, setPinnedTab] = useState<string | null>(defaultOpen ? (underlyingTabId ?? null) : null);
    // 盖子开没开的同步镜像。汇报回调那一刻就要知道，不能等 effect 补：
    // 用户刚点开工作台、布宝的汇报正好这一刻到，它应该算「正在看」。
    const openRef = useRef(open);

    useEffect(() => {
        const onOpen = () => {
            openRef.current = true;
            setPinnedTab(underlyingTabId ?? null);
            setOpen(true);
            // 用户把工作台打开了：没说过的那几条这就在聊天里了，角标归零。
            clearBubaoUnread();
        };
        window.addEventListener(EVENT_OPEN_BUBAO_WORKBENCH, onOpen);
        return () => window.removeEventListener(EVENT_OPEN_BUBAO_WORKBENCH, onOpen);
    }, [underlyingTabId]);

    // 盖子一开始就是开着的（defaultOpen）：消息这就在眼前，未读归零。
    // 平时这一句是空转（应用刚起时未读本来就是 0），它守的是宿主被重挂
    // 的那一刻 —— 盖子又开了，未读却还挂着。
    useEffect(() => {
        if (openRef.current) clearBubaoUnread();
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
    useEffect(() => { langRef.current = lang; }, [lang]);
    useEffect(() => { toastRef.current = toast; }, [toast]);
    useEffect(() => {
        const off = EventsOn(EVENT_BUBAO_TASK_STATUS, (payload: unknown) => {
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
        <BubaoWorkbench
            lang={lang}
            underlyingTabId={pinnedTab}
            activeTabKey={activeTabKey}
            tasks={tasks}
            livePaths={livePaths}
            savedPet={savedPet}
            profile={profile}
            providers={providers}
            availability={availability}
            chatFontSize={chatFontSize}
            chatFontFamily={chatFontFamily}
            onOpenTask={onOpenTask}
            onClose={() => {
                // 同步翻镜像：盖子一关，这条路来的汇报就该算未读了。
                openRef.current = false;
                setOpen(false);
            }}
        />
    );
}
