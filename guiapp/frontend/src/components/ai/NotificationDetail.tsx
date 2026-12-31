import React, { useEffect, useRef, useState } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { BrowserOpenURL } from "../../../wailsjs/runtime";
import type { AdminNotification } from "./useNotifications";
import { companionHostTransferToken, companionShareToken, isCompanionGroupDigestNotice } from "./AssistantTitleBarNotifications.companionShare";
import { localizeText } from "../../i18n";
import { respondAgentShareRequest } from "../../utils/agentShareApi";
import { pickNotificationText } from "../../i18n/notificationLocale";
import { tailText } from "../../i18n/mnTail";
import { listBotCollabBots, respondBotCollabInvite, type BotCollabBotOption } from "./BotCollabInvites";
import { BOT_COLLAB_MESSAGE_SOURCE, BOT_COLLAB_RESULT_SOURCE, openBotCollabChat } from "../bots/collab/botCollabChat";
import { NotificationActionBar } from "./NotificationActionBar";
import { isSpecializedActionSource, type NotificationActionSpec } from "./notificationActions";

function noticeErrorText(err: unknown, fallback: string): string {
  const raw = err instanceof Error
    ? err.message
    : typeof err === "string"
      ? err
      : err && typeof err === "object" && "message" in err
        ? String((err as { message?: unknown }).message || "")
        : "";
  return raw.trim() || fallback;
}

// ---------------------------------------------------------------------------
// Props
// ---------------------------------------------------------------------------

export interface NotificationDetailProps {
  notification: AdminNotification;
  onBack: () => void;
  onClose?: () => void;
  lang?: string;
  /** Unified cross-client action callback for declarative Hub actions. */
  onNotificationAction?: (notificationId: string, action: NotificationActionSpec, params?: Record<string, unknown>) => Promise<unknown> | void;
  onGroupInviteAction?: (groupId: string, action: "accept" | "decline" | "ignore") => void;
  groupInviteBusy?: boolean;
  groupInviteHold?: string;
  groupInviteActionError?: string;
  groupInviteError?: string;
  /** Opens the share delivered by this notice in the companion reader. */
  onShareOpen?: (token: string) => void;
  /** Opens the companion's 文档管理 for a group join digest's 确认. */
  onDigestOpen?: () => void;
  shareOpenBusy?: boolean;
  shareOpenError?: string;
  /** Accepts or declines a pending host transfer for this share. */
  onHostTransfer?: (token: string, decision: "accept" | "decline") => void;
  hostTransferBusy?: boolean;
  hostTransferError?: string;
  onRemoteControl?: (grantId: string, action: "accept" | "decline" | "ignore" | "end", permission?: "view" | "operate") => void;
  remoteControlBusy?: boolean;
  remoteControlError?: string;
  /** The invite action that already succeeded for this notice's grant. */
  remoteControlDecided?: string;
}

// ---------------------------------------------------------------------------
// Category display. Colors live in CSS (notification-cat--*) so the pill
// follows the active theme like every other status chip in the app.
// ---------------------------------------------------------------------------

const CATEGORY_LABELS: Record<AdminNotification["category"], { en: string; zh: string }> = {
  system_announcement: { en: "System Announcement", zh: "系统公告" },
  feature_update: { en: "Feature Update", zh: "功能更新" },
  security_alert: { en: "Security Alert", zh: "安全警报" },
  maintenance: { en: "Maintenance", zh: "运维通知" },
  custom: { en: "Custom", zh: "自定义" },
};

const REMARK_PLUGINS = [remarkGfm];

// ---------------------------------------------------------------------------
// NotificationDetail component
//
// Renders the full notification content as sanitized Markdown with a sticky
// bottom action dock so confirmation/response controls stay immediately
// accessible even on long notices.
// ---------------------------------------------------------------------------

export const NotificationDetail: React.FC<NotificationDetailProps> = React.memo(({
  notification,
  onBack,
  onClose,
  lang,
  onNotificationAction,
  onGroupInviteAction,
  groupInviteBusy = false,
  groupInviteHold = "",
  groupInviteActionError = "",
  groupInviteError = "",
  onShareOpen,
  onDigestOpen,
  shareOpenBusy = false,
  shareOpenError = "",
  onHostTransfer,
  hostTransferBusy = false,
  hostTransferError = "",
  onRemoteControl,
  remoteControlBusy = false,
  remoteControlError = "",
  remoteControlDecided = "",
}) => {
  const catLabel = CATEGORY_LABELS[notification.category] || CATEGORY_LABELS.custom;
  const shareToken = companionShareToken(notification);
  const hostTransferToken = companionHostTransferToken(notification);
  const isGroupDigest = isCompanionGroupDigestNotice(notification);
  const botCollabInviteId = notification.botCollabInviteId || "";
  const botCollabAcceptedResult = notification.source === BOT_COLLAB_RESULT_SOURCE
    && /已接受|accepted/i.test(`${notification.title} ${notification.content}`);
  const botCollabChatOpenable = notification.source === BOT_COLLAB_MESSAGE_SOURCE || botCollabAcceptedResult;
  const [collabPickerOpen, setCollabPickerOpen] = useState(false);
  const [collabBots, setCollabBots] = useState<BotCollabBotOption[]>([]);
  const [collabPicked, setCollabPicked] = useState<Record<string, boolean>>({});
  const [collabAllowDelegate, setCollabAllowDelegate] = useState(true);
  const [collabBusy, setCollabBusy] = useState(false);
  const [collabError, setCollabError] = useState("");
  const [collabDecided, setCollabDecided] = useState("");
  useEffect(() => {
    setCollabPickerOpen(false);
    setCollabBots([]);
    setCollabPicked({});
    setCollabAllowDelegate(true);
    setCollabBusy(false);
    setCollabError("");
    setCollabDecided("");
  }, [notification.id]);
  const decideBotCollab = async (action: "accept" | "reject" | "ignore", botIds: string[] = [], permissions: string[] = ["send", "delegate"]) => {
    if (!botCollabInviteId || collabBusy) return;
    setCollabBusy(true);
    setCollabError("");
    try {
      await respondBotCollabInvite(botCollabInviteId, action, botIds, permissions);
      setCollabDecided(action);
      setCollabPickerOpen(false);
    } catch (err) {
      setCollabError(noticeErrorText(err, localizeText(lang, "Couldn't handle this invitation", "暂时无法处理协作邀请", "暫時無法處理協作邀請")));
    } finally {
      setCollabBusy(false);
    }
  };
  const openBotCollabPicker = async () => {
    if (!botCollabInviteId || collabBusy) return;
    setCollabBusy(true);
    setCollabError("");
    setCollabPicked({});
    setCollabAllowDelegate(true);
    try {
      const bots = await listBotCollabBots();
      if (!bots.length) {
        setCollabError(localizeText(lang, "You have no MBot yet. Add one in MBot first.", "你还没有 MBot，请先在 MBot 中添加机器人。", "你還沒有 MBot，請先在 MBot 中新增機器人。"));
        return;
      }
      setCollabBots(bots);
      setCollabPickerOpen(true);
    } catch (err) {
      setCollabError(noticeErrorText(err, localizeText(lang, "Couldn't load your MBots", "读取你的 MBot 列表失败", "讀取你的 MBot 列表失敗")));
    } finally {
      setCollabBusy(false);
    }
  };
  const confirmBotCollab = () => {
    const ids = collabBots.filter((bot) => collabPicked[bot.id]).map((bot) => bot.id);
    if (!ids.length) {
      setCollabError(localizeText(lang, "Choose at least one MBot", "请至少选择一个参与协作的 MBot", "請至少選擇一個參與協作的 MBot"));
      return;
    }
    const permissions = collabAllowDelegate ? ["send", "delegate"] : ["send"];
    void decideBotCollab("accept", ids, permissions);
  };

  const formattedDate = formatDate(notification.created_at, lang);
  const text = pickNotificationText(lang, notification);
  const titleText = (text.title || "").trim();
  const bodyText = (text.content || "").trim();
  const hasDistinctBody = Boolean(bodyText) && bodyText !== titleText;

  const activeNotificationIdRef = useRef(notification.id);
  activeNotificationIdRef.current = notification.id;
  const [agentShareBusy, setAgentShareBusy] = useState(false);
  const [agentShareDecided, setAgentShareDecided] = useState<string>("");
  const [agentShareError, setAgentShareError] = useState<string>("");
  useEffect(() => {
    setAgentShareBusy(false);
    setAgentShareDecided("");
    setAgentShareError("");
  }, [notification.id]);
  const agentShareId = notification.source === "agent_share_request" && notification.source_id
    ? notification.source_id.split(":")[0]
    : "";
  const handleAgentShareDecision = async (action: "accept" | "reject" | "ignore") => {
    if (!agentShareId || agentShareBusy) return;
    const reqNotifId = notification.id;
    setAgentShareBusy(true);
    setAgentShareError("");
    try {
      await respondAgentShareRequest(agentShareId, action);
      if (activeNotificationIdRef.current === reqNotifId) {
        setAgentShareDecided(action);
      }
    } catch (err: any) {
      if (activeNotificationIdRef.current === reqNotifId) {
        setAgentShareError(err?.message || String(err));
      }
    } finally {
      if (activeNotificationIdRef.current === reqNotifId) {
        setAgentShareBusy(false);
      }
    }
  };

  const settledActionId = notification.action_state?.status === "completed" ? notification.action_state.action_id : "";
  const effectiveRemoteDecided = remoteControlDecided || settledActionId;
  const effectiveAgentShareDecided = agentShareDecided || settledActionId;

  const hasDeclarativeActions = !isSpecializedActionSource(notification)
    && ((notification.actions?.length ?? 0) > 0 || notification.action_state?.status === "completed");

  const hasRemoteControlInvite = notification.source === "remote_control_invite" && Boolean(notification.source_id) && Boolean(onRemoteControl);
  const hasRemoteControlNotice = notification.source === "remote_control_notice" && Boolean(notification.source_id) && Boolean(onRemoteControl);

  const hasDockContent = Boolean(
    botCollabChatOpenable
    || (notification.groupInviteId && (onGroupInviteAction || groupInviteHold || groupInviteActionError.trim() || groupInviteError))
    || botCollabInviteId
    || (isGroupDigest && (onDigestOpen || shareOpenError.trim()))
    || (shareToken && (onShareOpen || shareOpenError.trim()))
    || (hostTransferToken && (onHostTransfer || hostTransferError.trim()))
    || hasRemoteControlInvite
    || hasRemoteControlNotice
    || remoteControlError?.trim()
    || agentShareId
    || agentShareError.trim()
    || hasDeclarativeActions,
  );

  return (
    <div
      data-testid="notification-detail"
      className="ndet-root"
    >
      {/* Header with back button */}
      <div className="ndet-head">
        <button
          type="button"
          data-testid="notification-detail-back"
          onClick={onBack}
          className="ndet-back"
          aria-label={localizeText(lang, "Back to list", "返回列表", "返回列表")}
        >
          <svg className="ndet-back-arrow" viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M10 3.5 5.5 8 10 12.5" />
          </svg>
          <span>{localizeText(lang, "Back", "返回", "返回")}</span>
        </button>
        {onClose && (
          <button
            type="button"
            data-testid="notification-detail-close"
            onClick={onClose}
            className="ndet-close"
            aria-label={localizeText(lang, "Close", "关闭", "關閉")}
          >
            <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
              <path d="M4 4l8 8M12 4l-8 8" />
            </svg>
          </button>
        )}
      </div>

      {/* Scrollable reading area */}
      <div className="ndet-content">
        {/* Title */}
        <h3 className="ndet-title">
          {titleText}
        </h3>

        {/* Meta row: category + priority + date */}
        <div className="ndet-meta">
          <span className={`ndet-cat notification-cat--${notification.category}`}>
            {tailText(lang ?? "", catLabel.en, catLabel.zh)}
          </span>

          {notification.priority !== "normal" && (
            <span className={`ndet-priority ndet-priority--${notification.priority}`}>
              {notification.priority === "urgent"
                ? localizeText(lang, "Urgent", "紧急", "緊急")
                : localizeText(lang, "Important", "重要", "重要")}
            </span>
          )}

          <span className="ndet-date">
            {formattedDate}
          </span>
        </div>

        {(notification.groupInviteId || shareToken || hostTransferToken || isGroupDigest) && bodyText ? (
          <div data-testid="notification-detail-content" className="ndet-invite-body">
            {bodyText}
          </div>
        ) : hasDistinctBody ? (
          <div
            data-testid="notification-detail-content"
            className="notification-markdown-content"
          >
            <ReactMarkdown
              remarkPlugins={REMARK_PLUGINS}
              components={markdownComponents}
            >
              {bodyText}
            </ReactMarkdown>
          </div>
        ) : !bodyText ? (
          <div
            data-testid="notification-detail-content"
            className="ndet-empty"
          >
            {localizeText(lang, "No additional details.", "没有更多正文。", "沒有更多正文。")}
          </div>
        ) : null}
      </div>

      {/* Sticky bottom action dock — keeps decision controls immediately reachable */}
      {hasDockContent ? (
        <div className="ndet-action-dock" data-testid="notification-detail-action-dock">
          {botCollabChatOpenable ? (
            <div className="ndet-invite-actions" data-testid="notification-bot-collab-chat-actions">
              <button
                type="button"
                className="ndet-invite-accept"
                data-testid="notification-bot-collab-open-chat"
                onClick={() => openBotCollabChat()}
              >
                {localizeText(lang, "Open collaboration chat", "打开协作会话", "開啟協作會話")}
              </button>
            </div>
          ) : null}
          {notification.groupInviteId && onGroupInviteAction ? (
            <div className="ndet-invite-actions">
              <button
                type="button"
                className="ndet-invite-accept"
                data-testid="notification-group-invite-accept"
                disabled={groupInviteBusy}
                aria-busy={groupInviteBusy}
                onClick={() => onGroupInviteAction(notification.groupInviteId || "", "accept")}
              >
                {localizeText(lang, "Accept", "接受", "接受")}
              </button>
              <button
                type="button"
                className="ndet-invite-decline"
                data-testid="notification-group-invite-decline"
                disabled={groupInviteBusy}
                aria-busy={groupInviteBusy}
                onClick={() => onGroupInviteAction(notification.groupInviteId || "", "decline")}
              >
                {localizeText(lang, "Decline", "拒绝", "拒絕")}
              </button>
              <button
                type="button"
                className="ndet-invite-ignore"
                data-testid="notification-group-invite-ignore"
                disabled={groupInviteBusy}
                aria-busy={groupInviteBusy}
                onClick={() => onGroupInviteAction(notification.groupInviteId || "", "ignore")}
              >
                {localizeText(lang, "Ignore", "忽略", "忽略")}
              </button>
            </div>
          ) : null}
          {notification.groupInviteId && groupInviteHold ? (
            <p className="ndet-invite-note" data-testid="notification-group-invite-hold" role="status">{groupInviteHold}</p>
          ) : null}
          {notification.groupInviteId && groupInviteActionError.trim() ? (
            <p className="ndet-invite-error" data-testid="notification-group-invite-action-error" role="status">{groupInviteActionError.trim()}</p>
          ) : null}
          {notification.groupInviteId && groupInviteError ? (
            <p className="ndet-invite-error" data-testid="notification-group-invite-error" role="status">{groupInviteError}</p>
          ) : null}
          {botCollabInviteId ? (
            <div className="ndet-invite-actions" data-testid="notification-bot-collab-actions">
              {!collabPickerOpen && !collabDecided ? (
                <>
                  <button
                    type="button"
                    className="ndet-invite-accept"
                    data-testid="notification-bot-collab-accept"
                    disabled={collabBusy}
                    aria-busy={collabBusy}
                    onClick={() => { void openBotCollabPicker(); }}
                  >
                    {localizeText(lang, "Accept", "接受", "接受")}
                  </button>
                  <button
                    type="button"
                    className="ndet-invite-decline"
                    data-testid="notification-bot-collab-reject"
                    disabled={collabBusy}
                    onClick={() => { void decideBotCollab("reject"); }}
                  >
                    {localizeText(lang, "Decline", "拒绝", "拒絕")}
                  </button>
                  <button
                    type="button"
                    className="ndet-invite-ignore"
                    data-testid="notification-bot-collab-ignore"
                    disabled={collabBusy}
                    onClick={() => { void decideBotCollab("ignore"); }}
                  >
                    {localizeText(lang, "Ignore", "忽略", "忽略")}
                  </button>
                </>
              ) : null}
              {collabPickerOpen ? (
                <div className="ndet-collab-picker" data-testid="notification-bot-collab-picker">
                  <p className="ndet-invite-note">
                    {localizeText(lang, "Choose which MBots may collaborate:", "选择参与协作的 MBot：", "選擇參與協作的 MBot：")}
                  </p>
                  <div className="ndet-collab-bot-list">
                    {collabBots.map((bot) => (
                      <label key={bot.id} className="ndet-collab-bot-row">
                        <input
                          type="checkbox"
                          checked={Boolean(collabPicked[bot.id])}
                          onChange={(event) => {
                            const checked = event.target.checked;
                            setCollabPicked((prev) => ({ ...prev, [bot.id]: checked }));
                          }}
                        />
                        <span>{bot.name}</span>
                      </label>
                    ))}
                  </div>
                  <p className="ndet-invite-note">
                    {localizeText(lang, "Collaboration permissions (at least one required):", "协作权限（至少选一项，会话为必选）：", "協作權限（至少選一項，會話為必選）：")}
                  </p>
                  <div className="ndet-collab-bot-list" data-testid="notification-bot-collab-perms">
                    <label className="ndet-collab-bot-row">
                      <input
                        type="checkbox"
                        data-testid="notification-bot-collab-perm-all"
                        checked={collabAllowDelegate}
                        onChange={(event) => setCollabAllowDelegate(event.target.checked)}
                      />
                      <span>{localizeText(lang, "Select all", "全选", "全選")}</span>
                    </label>
                    <label className="ndet-collab-bot-row">
                      <input
                        type="checkbox"
                        data-testid="notification-bot-collab-perm-send"
                        checked
                        disabled
                      />
                      <span>{localizeText(lang, "Messaging (required)", "会话 / 消息（必选）", "會話 / 訊息（必選）")}</span>
                    </label>
                    <label className="ndet-collab-bot-row">
                      <input
                        type="checkbox"
                        data-testid="notification-bot-collab-perm-delegate"
                        checked={collabAllowDelegate}
                        onChange={(event) => setCollabAllowDelegate(event.target.checked)}
                      />
                      <span>{localizeText(lang, "Delegate actions (optional, default on)", "代理 / 委派动作（可选，默认勾选）", "代理 / 委派動作（可選，預設勾選）")}</span>
                    </label>
                  </div>
                  <div className="ndet-invite-actions">
                    <button
                      type="button"
                      className="ndet-invite-accept"
                      data-testid="notification-bot-collab-confirm"
                      disabled={collabBusy}
                      onClick={confirmBotCollab}
                    >
                      {localizeText(lang, "Confirm", "确认协作", "確認協作")}
                    </button>
                    <button
                      type="button"
                      className="ndet-invite-ignore"
                      disabled={collabBusy}
                      onClick={() => { setCollabPickerOpen(false); setCollabError(""); }}
                    >
                      {localizeText(lang, "Cancel", "取消", "取消")}
                    </button>
                  </div>
                </div>
              ) : null}
              {collabDecided ? (
                <p className="ndet-invite-decided" data-testid="notification-bot-collab-decided" role="status">
                  {collabDecided === "accept"
                    ? localizeText(lang, "Collaboration accepted", "已接受协作", "已接受協作")
                    : collabDecided === "reject"
                      ? localizeText(lang, "Invitation declined", "已拒绝协作邀请", "已拒絕協作邀請")
                      : localizeText(lang, "Invitation ignored", "已忽略协作邀请", "已忽略協作邀請")}
                </p>
              ) : null}
              {collabError ? (
                <p className="ndet-invite-error" data-testid="notification-bot-collab-error" role="status">{collabError}</p>
              ) : null}
            </div>
          ) : null}
          {isGroupDigest && onDigestOpen ? (
            <div className="ndet-invite-actions">
              <button
                type="button"
                className="ndet-invite-accept"
                data-testid="notification-digest-open"
                disabled={shareOpenBusy}
                aria-busy={shareOpenBusy}
                onClick={() => onDigestOpen?.()}
              >
                {shareOpenBusy
                  ? localizeText(lang, "Opening…", "打开中…", "開啟中…")
                  : localizeText(lang, "Confirm", "确认", "確認")}
              </button>
            </div>
          ) : null}
          {isGroupDigest && shareOpenError.trim() ? (
            <p className="ndet-invite-error" data-testid="notification-share-error" role="alert">{shareOpenError.trim()}</p>
          ) : null}
          {shareToken && onShareOpen ? (
            <div className="ndet-invite-actions">
              <button
                type="button"
                className="ndet-invite-accept"
                data-testid="notification-share-open"
                disabled={shareOpenBusy}
                aria-busy={shareOpenBusy}
                onClick={() => onShareOpen?.(shareToken)}
              >
                {shareOpenBusy
                  ? localizeText(lang, "Opening…", "打开中…", "開啟中…")
                  : localizeText(lang, "Open", "打开", "開啟")}
              </button>
            </div>
          ) : null}
          {shareToken && shareOpenError.trim() ? (
            <p className="ndet-invite-error" data-testid="notification-share-error" role="alert">{shareOpenError.trim()}</p>
          ) : null}
          {hostTransferToken && onHostTransfer ? (
            <div className="ndet-invite-actions">
              <button
                type="button"
                className="ndet-invite-accept"
                data-testid="notification-host-transfer-accept"
                disabled={hostTransferBusy}
                aria-busy={hostTransferBusy}
                onClick={() => onHostTransfer(hostTransferToken, "accept")}
              >
                {localizeText(lang, "Accept", "接受", "接受")}
              </button>
              <button
                type="button"
                className="ndet-invite-decline"
                data-testid="notification-host-transfer-decline"
                disabled={hostTransferBusy}
                aria-busy={hostTransferBusy}
                onClick={() => onHostTransfer(hostTransferToken, "decline")}
              >
                {localizeText(lang, "Decline", "拒绝", "拒絕")}
              </button>
            </div>
          ) : null}
          {hostTransferToken && hostTransferError.trim() ? (
            <p className="ndet-invite-error" data-testid="notification-host-transfer-error" role="alert">{hostTransferError.trim()}</p>
          ) : null}
          {hasRemoteControlInvite && onRemoteControl ? (
            effectiveRemoteDecided ? (
              <p className="ndet-invite-decided" data-testid="notification-remote-decided" role="status">
                {effectiveRemoteDecided === "accept"
                  ? localizeText(lang, "Accepted", "已接受", "已接受")
                  : effectiveRemoteDecided === "decline" || effectiveRemoteDecided === "reject"
                    ? localizeText(lang, "Declined", "已拒绝", "已拒絕")
                    : localizeText(lang, "Ignored", "已忽略", "已忽略")}
              </p>
            ) : (
              <div className="ndet-invite-actions">
                <button type="button" className="ndet-invite-accept" data-testid="notification-remote-accept-view" disabled={remoteControlBusy} onClick={() => onRemoteControl(notification.source_id || "", "accept", "view")}>{localizeText(lang, "Approve (View)", "通过（仅查看）", "通過（僅查看）")}</button>
                <button type="button" className="ndet-invite-accept" data-testid="notification-remote-accept" disabled={remoteControlBusy} onClick={() => onRemoteControl(notification.source_id || "", "accept", "operate")}>{localizeText(lang, "Approve (Control)", "通过（全功能控制）", "通過（全功能控制）")}</button>
                <button type="button" className="ndet-invite-decline" data-testid="notification-remote-decline" disabled={remoteControlBusy} onClick={() => onRemoteControl(notification.source_id || "", "decline")}>{localizeText(lang, "Decline", "拒绝", "拒絕")}</button>
                <button type="button" className="ndet-invite-ignore" data-testid="notification-remote-ignore" disabled={remoteControlBusy} onClick={() => onRemoteControl(notification.source_id || "", "ignore")}>{localizeText(lang, "Ignore", "忽略", "忽略")}</button>
              </div>
            )
          ) : null}
          {hasRemoteControlNotice && onRemoteControl ? (
            effectiveRemoteDecided ? (
              <p className="ndet-invite-decided" data-testid="notification-remote-decided" role="status">
                {localizeText(lang, "Remote control ended", "已结束远控", "已結束遠控")}
              </p>
            ) : (
              <div className="ndet-invite-actions">
                <button type="button" className="ndet-invite-danger" data-testid="notification-remote-end" disabled={remoteControlBusy} onClick={() => onRemoteControl(notification.source_id || "", "end")}>{localizeText(lang, "End remote control", "结束远控", "結束遠控")}</button>
              </div>
            )
          ) : null}
          {remoteControlError?.trim() ? (
            <p className="ndet-invite-error" data-testid="notification-remote-error" role="alert">{remoteControlError.trim()}</p>
          ) : null}
          {agentShareId ? (
            effectiveAgentShareDecided ? (
              <p className="ndet-invite-decided" data-testid="notification-agentshare-decided" role="status">
                {effectiveAgentShareDecided === "accept"
                  ? localizeText(lang, "Accepted — configure models in Settings → Agent Share", "已接受，请前往「设置 → Agent Share」配置本地服务商与模型", "已接受，請前往「設定 → Agent Share」配置本地服務商與模型")
                  : effectiveAgentShareDecided === "reject" || effectiveAgentShareDecided === "decline"
                    ? localizeText(lang, "Rejected", "已拒绝", "已拒絕")
                    : localizeText(lang, "Ignored", "已忽略", "已忽略")}
              </p>
            ) : (
              <div className="ndet-invite-actions">
                <button type="button" className="ndet-invite-accept" data-testid="notification-agentshare-accept" disabled={agentShareBusy} onClick={() => { void handleAgentShareDecision("accept"); }}>{localizeText(lang, "Accept", "接受", "接受")}</button>
                <button type="button" className="ndet-invite-decline" data-testid="notification-agentshare-reject" disabled={agentShareBusy} onClick={() => { void handleAgentShareDecision("reject"); }}>{localizeText(lang, "Reject", "拒绝", "拒絕")}</button>
                <button type="button" className="ndet-invite-ignore" data-testid="notification-agentshare-ignore" disabled={agentShareBusy} onClick={() => { void handleAgentShareDecision("ignore"); }}>{localizeText(lang, "Ignore", "忽略", "忽略")}</button>
              </div>
            )
          ) : null}
          {agentShareError.trim() ? (
            <p className="ndet-invite-error" data-testid="notification-agentshare-error" role="alert">{agentShareError.trim()}</p>
          ) : null}
          {hasDeclarativeActions ? (
            <NotificationActionBar
              notificationId={notification.id}
              actions={notification.actions ?? []}
              actionState={notification.action_state}
              lang={lang}
              onExecute={async (action) => {
                if (!onNotificationAction) return;
                await onNotificationAction(notification.id, action);
              }}
            />
          ) : null}
        </div>
      ) : null}
    </div>
  );
});
NotificationDetail.displayName = "NotificationDetail";

// ---------------------------------------------------------------------------
// Markdown components. Every element is styled by the ndet-* classes in
// 90-im-channels-markdown.css, so announcements inherit the app typography
// and repaint correctly when the theme changes.
// ---------------------------------------------------------------------------

const markdownComponents = {
  // Links open externally
  a: ({ href, children }: any) => {
    const safeHref = typeof href === "string" && /^(https?:\/\/|mailto:)/i.test(href) ? href : "";
    if (!safeHref) {
      return <span>{children}</span>;
    }
    return (
      <a
        href={safeHref}
        className="ndet-link"
        onClick={(event) => {
          event.preventDefault();
          BrowserOpenURL(safeHref);
        }}
      >
        {children}
      </a>
    );
  },
  // Do not fetch remote images from announcement markdown.
  img: ({ alt }: any) =>
    alt ? <span className="ndet-img-alt">[{alt}]</span> : null,
  // Code. Keep the language-* class react-markdown supplies with fenced blocks.
  code: ({ inline, className, children, ...props }: any) => {
    const merged = `${inline ? "ndet-code" : "ndet-codeblock"}${className ? ` ${className}` : ""}`;
    return (
      <code {...props} className={merged}>
        {children}
      </code>
    );
  },
  // Block quotes
  blockquote: ({ children, ...props }: any) => (
    <blockquote {...props} className="ndet-quote">
      {children}
    </blockquote>
  ),
  // Headings
  h1: ({ children, ...props }: any) => (
    <h1 {...props} className="ndet-h1">{children}</h1>
  ),
  h2: ({ children, ...props }: any) => (
    <h2 {...props} className="ndet-h2">{children}</h2>
  ),
  h3: ({ children, ...props }: any) => (
    <h3 {...props} className="ndet-h3">{children}</h3>
  ),
  // Paragraphs
  p: ({ children, ...props }: any) => (
    <p {...props} className="ndet-p">
      {children}
    </p>
  ),
  // Lists
  ul: ({ children, ...props }: any) => (
    <ul {...props} className="ndet-list">
      {children}
    </ul>
  ),
  ol: ({ children, ...props }: any) => (
    <ol {...props} className="ndet-list">
      {children}
    </ol>
  ),
  li: ({ children, ...props }: any) => (
    <li {...props} className="ndet-li">
      {children}
    </li>
  ),
  // Tables (GFM)
  table: ({ children, ...props }: any) => (
    <div className="ndet-table-scroll">
      <table {...props} className="ndet-table">
        {children}
      </table>
    </div>
  ),
  th: ({ children, ...props }: any) => (
    <th {...props} className="ndet-th">
      {children}
    </th>
  ),
  td: ({ children, ...props }: any) => (
    <td {...props} className="ndet-td">
      {children}
    </td>
  ),
  // Horizontal rules
  hr: (props: any) => (
    <hr {...props} className="ndet-hr" />
  ),
};

// ---------------------------------------------------------------------------
// Date formatting helper
// ---------------------------------------------------------------------------

const notificationDetailEnDateFormatter = new Intl.DateTimeFormat("en", {
  year: "numeric",
  month: "short",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
});

function formatDate(isoString: string, lang?: string): string {
  const date = new Date(isoString);
  if (isNaN(date.getTime())) return isoString;

  if (lang?.startsWith("zh")) {
    return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, "0")}-${String(date.getDate()).padStart(2, "0")} ${String(date.getHours()).padStart(2, "0")}:${String(date.getMinutes()).padStart(2, "0")}`;
  }

  return notificationDetailEnDateFormatter.format(date);
}

export default NotificationDetail;
