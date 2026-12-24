import type { AdminNotification } from "./useNotifications";
import { botCollabNoticeInviteID } from "./BotCollabInvites";
import { groupInviteGroupID } from "./AssistantTitleBarNotifications.groupInvite";

/**
 * Fold the actionable invite rows (reading-group and bot-collaboration) into
 * the hub notification feed: a hub notice is redundant only while its invite
 * row is on screen, and the badge counts each invitation once across both
 * sources.
 */
export function foldInviteNotifications(
    notifications: AdminNotification[],
    groupInvites: AdminNotification[],
    botCollabNotices: AdminNotification[],
) {
    const shownGroups = new Set(groupInvites.map((invite) => invite.groupInviteId || ""));
    const shownCollabs = new Set(botCollabNotices.map((notice) => notice.botCollabInviteId || ""));
    const hubNotifications: AdminNotification[] = [];
    for (const notice of notifications) {
        const groupID = groupInviteGroupID(notice);
        if (groupID && shownGroups.has(groupID)) continue;
        const collabID = botCollabNoticeInviteID(notice);
        if (collabID && shownCollabs.has(collabID)) continue;
        if (groupID) hubNotifications.push({ ...notice, groupInviteId: groupID });
        else if (collabID) hubNotifications.push({ ...notice, botCollabInviteId: collabID });
        else hubNotifications.push(notice);
    }
    const groups = new Set<string>();
    for (const invite of groupInvites) {
        if (invite.groupInviteId) groups.add(invite.groupInviteId);
    }
    for (const invite of botCollabNotices) {
        if (invite.botCollabInviteId) groups.add("collab:" + invite.botCollabInviteId);
    }
    for (const notice of notifications) {
        const groupID = groupInviteGroupID(notice);
        if (groupID) groups.add(groupID);
        const collabID = botCollabNoticeInviteID(notice);
        if (collabID) groups.add("collab:" + collabID);
    }
    const hubUnreadCount = hubNotifications.filter(
        (notice) => !notice.is_read && !groupInviteGroupID(notice) && !botCollabNoticeInviteID(notice),
    ).length;
    return { hubNotifications, inviteCount: groups.size, hubUnreadCount };
}

export function mergeInviteRows(
    groupInvites: AdminNotification[],
    botCollabNotices: AdminNotification[],
    hubNotifications: AdminNotification[],
): AdminNotification[] {
    return [...groupInvites, ...botCollabNotices, ...hubNotifications];
}
