import { beforeEach, describe, expect, it } from "vitest";
import {
    chatTurnBookmarksVersion,
    isChatTurnBookmarked,
    reloadChatTurnBookmarksForTests,
    resetChatTurnBookmarksForTests,
    subscribeChatTurnBookmarks,
    toggleChatTurnBookmark,
} from "./chatTurnBookmarks";

describe("chatTurnBookmarks", () => {
    beforeEach(() => {
        resetChatTurnBookmarksForTests();
    });

    it("toggles a bookmark per session key and notifies subscribers", () => {
        let version = chatTurnBookmarksVersion();
        const unsubscribe = subscribeChatTurnBookmarks(() => {
            version = chatTurnBookmarksVersion();
        });
        expect(isChatTurnBookmarked("desktop-user", "t1")).toBe(false);
        toggleChatTurnBookmark("desktop-user", "t1");
        expect(isChatTurnBookmarked("desktop-user", "t1")).toBe(true);
        expect(version).toBe(chatTurnBookmarksVersion());
        // The same id in another session stays independent.
        expect(isChatTurnBookmarked("tab:proj", "t1")).toBe(false);
        toggleChatTurnBookmark("desktop-user", "t1");
        expect(isChatTurnBookmarked("desktop-user", "t1")).toBe(false);
        unsubscribe();
    });

    it("persists to localStorage and survives a reload", () => {
        toggleChatTurnBookmark("desktop-user", "t1");
        toggleChatTurnBookmark("desktop-user", "t2");
        expect(JSON.parse(localStorage.getItem("maclaw:chat-turn-bookmarks.v1") || "{}")).toEqual({
            "desktop-user|t1": expect.any(Number),
            "desktop-user|t2": expect.any(Number),
        });
        // Simulate an app restart: memory re-reads the persisted rows.
        reloadChatTurnBookmarksForTests();
        expect(isChatTurnBookmarked("desktop-user", "t1")).toBe(true);
        expect(isChatTurnBookmarked("desktop-user", "t2")).toBe(true);
        resetChatTurnBookmarksForTests();
        expect(isChatTurnBookmarked("desktop-user", "t1")).toBe(false);
        expect(localStorage.getItem("maclaw:chat-turn-bookmarks.v1")).toBeNull();
    });

    it("ignores corrupt stored state", () => {
        localStorage.setItem("maclaw:chat-turn-bookmarks.v1", "{not json");
        expect(() => reloadChatTurnBookmarksForTests()).not.toThrow();
        expect(isChatTurnBookmarked("desktop-user", "t1")).toBe(false);
        localStorage.setItem("maclaw:chat-turn-bookmarks.v1", JSON.stringify({ "desktop-user|t1": "not-a-number", "desktop-user|t2": 5 }));
        reloadChatTurnBookmarksForTests();
        expect(isChatTurnBookmarked("desktop-user", "t1")).toBe(false);
        expect(isChatTurnBookmarked("desktop-user", "t2")).toBe(true);
        resetChatTurnBookmarksForTests();
    });
});
