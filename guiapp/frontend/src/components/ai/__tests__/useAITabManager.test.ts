/**
 * Property tests for useAITabManager - tab creation (Properties 1-7)
 *
 * **Validates: Requirements 1.1, 1.2, 1.3, 1.4, 2.1, 2.2, 2.3, 2.4**
 *
 * These tests validate universal correctness properties of the tab system
 * using fast-check for property-based testing.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { renderHook, act, waitFor } from "@testing-library/react";
import fc from "fast-check";
import { useAITabManager } from "../useAITabManager";
import type { AITab } from "../AITabTypes";
import { normalizeProjectSessionPath } from "../aiAssistantPanelSessionUtils";
import { ClearAIAssistantHistoryForSession, CloseAssistantTabSession, CreateProjectTabSession, LoadProjectConversationHistory, LoadProjectTabConversation, LoadProjectTabIndex, SaveProjectTabConversation } from "../../../../wailsjs/go/main/App";

vi.mock("../../../../wailsjs/runtime", () => ({
    EventsOn: vi.fn(() => vi.fn()),
    EventsOff: vi.fn(),
}));

vi.mock("../../../../wailsjs/go/main/App", () => ({
    LoadProjectTabIndex: vi.fn().mockResolvedValue([]),
    CloseAssistantTabSession: vi.fn().mockResolvedValue(undefined),
    CreateProjectTabSession: vi.fn().mockResolvedValue(undefined),
    SaveProjectTabConversation: vi.fn().mockResolvedValue(undefined),
    LoadProjectTabConversation: vi.fn().mockResolvedValue([]),
    LoadProjectConversationHistory: vi.fn().mockResolvedValue([]),
    ClearAIAssistantHistoryForSession: vi.fn().mockResolvedValue(undefined),
}));

// Arbitrary for generating valid project paths (non-empty strings)
const projectPathArb = fc.string({ minLength: 1, maxLength: 200 }).filter(s => s.trim().length > 0);
const taskTitleArb = fc.string({ minLength: 1, maxLength: 100 }).filter(s => s.trim().length > 0);

describe("useAITabManager - Property Tests for Tab Creation", () => {
    // Clear localStorage between tests to prevent cross-test pollution
    // (loadPersistedProjectTabs reads from localStorage on hook mount)
    beforeEach(() => {
        localStorage.clear();
        vi.useRealTimers();
        vi.clearAllMocks();
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([]);
        vi.mocked(CloseAssistantTabSession).mockResolvedValue(undefined as any);
        vi.mocked(CreateProjectTabSession).mockResolvedValue("已打开项目");
        vi.mocked(LoadProjectTabConversation).mockResolvedValue([]);
        vi.mocked(LoadProjectConversationHistory).mockResolvedValue([]);
        vi.mocked(SaveProjectTabConversation).mockResolvedValue(undefined as any);
    });
    /**
     * Property 1: Tab creation produces correct structure
     * createProjectTab returns a tab with type="project", correct projectPath, closable=true
     *
     * **Validates: Requirements 1.1**
     */
    describe("Property 1: Tab creation produces correct structure", () => {
        it("createProjectTab returns a tab with type='project', correct projectPath, closable=true", () => {
            fc.assert(
                fc.property(projectPathArb, taskTitleArb, (projectPath, taskTitle) => {
                    localStorage.clear();
                    const { result } = renderHook(() => useAITabManager());

                    let tab: ReturnType<typeof result.current.createProjectTab> = null;
                    act(() => {
                        tab = result.current.createProjectTab(projectPath, taskTitle);
                    });

                    expect(tab).not.toBeNull();
                    expect(tab!.type).toBe("project");
                    expect(tab!.projectPath).toBe(normalizeProjectSessionPath(projectPath));
                    expect(tab!.closable).toBe(true);
                    expect(tab!.title).toBe(taskTitle);
                    expect(tab!.id).toMatch(/^proj-[0-9a-f]{12}$/);
                }),
                { numRuns: 50 }
            );
        });
    });

    /**
     * Property 2: Tab auto-activation
     * After createProjectTab, the new tab is the active tab
     *
     * **Validates: Requirements 1.2**
     */
    describe("Property 2: Tab auto-activation", () => {
        it("after createProjectTab, the new tab is the active tab", () => {
            fc.assert(
                fc.property(projectPathArb, taskTitleArb, (projectPath, taskTitle) => {
                    localStorage.clear();
                    const { result } = renderHook(() => useAITabManager());

                    let tab: ReturnType<typeof result.current.createProjectTab> = null;
                    act(() => {
                        tab = result.current.createProjectTab(projectPath, taskTitle);
                    });

                    expect(tab).not.toBeNull();
                    expect(result.current.tabState.activeTabId).toBe(tab!.id);
                    expect(result.current.activeTab.id).toBe(tab!.id);
                }),
                { numRuns: 50 }
            );
        });
    });

    /**
     * Property 3: Tab deduplication (idempotence)
     * Calling createProjectTab twice with same projectPath returns the same tab
     * and doesn't create duplicates
     *
     * **Validates: Requirements 1.3**
     */
    describe("Property 3: Tab deduplication (idempotence)", () => {
        it("calling createProjectTab twice with same projectPath returns the same tab and doesn't create duplicates", () => {
            fc.assert(
                fc.property(projectPathArb, taskTitleArb, taskTitleArb, (projectPath, title1, title2) => {
                    localStorage.clear();
                    const { result } = renderHook(() => useAITabManager());

                    let tab1: ReturnType<typeof result.current.createProjectTab> = null;
                    let tab2: ReturnType<typeof result.current.createProjectTab> = null;

                    act(() => {
                        tab1 = result.current.createProjectTab(projectPath, title1);
                    });
                    act(() => {
                        tab2 = result.current.createProjectTab(projectPath, title2);
                    });

                    // Same tab returned (same id)
                    expect(tab1).not.toBeNull();
                    expect(tab2).not.toBeNull();
                    expect(tab1!.id).toBe(tab2!.id);

                    // No duplicates in tab list
                    const normalizedPath = normalizeProjectSessionPath(projectPath);
                    const projectTabs = result.current.tabState.tabs.filter(
                        t => t.type === "project" && t.projectPath === normalizedPath
                    );
                    expect(projectTabs.length).toBe(1);
                }),
                { numRuns: 50 }
            );
        });

        it("dedupes a path whose segment carries incidental padding", () => {
            // Regression: normalizeProjectSessionPath used to trim only the whole
            // string, so "! /" normalized to "! " (trailing space kept), while
            // re-normalizing that stored result yielded "!". Because dedup
            // compares by re-normalizing, the lookup missed and a second,
            // indistinguishable tab was created for the same project.
            expect(normalizeProjectSessionPath("! /")).toBe(normalizeProjectSessionPath("!"));

            const { result } = renderHook(() => useAITabManager());
            let first!: AITab;
            let second!: AITab;

            act(() => {
                first = result.current.createProjectTab("! /", "!")!;
            });
            act(() => {
                second = result.current.createProjectTab("! /", "!")!;
            });

            expect(first.id).toBe(second.id);
            expect(result.current.tabState.tabs.filter(t => t.type === "project")).toHaveLength(1);
        });

        it("keeps ACP mirrors distinct by owner even when their project path is shared", () => {            const { result } = renderHook(() => useAITabManager());
            const path = "D:/tasks/shared";
            act(() => {
                result.current.createProjectTab(path, "First ACP", { sessionKey: "desktop-user:acp:first" });
            });
            act(() => {
                result.current.createProjectTab(path, "Second ACP", { sessionKey: "desktop-user:acp:second" });
            });
            act(() => {
                result.current.createProjectTab(path, "First ACP", { sessionKey: "desktop-user:acp:first" });
            });

            const mirrors = result.current.tabState.tabs.filter(tab => tab.sessionKey?.startsWith("desktop-user:acp:"));
            expect(mirrors).toHaveLength(2);
            expect(mirrors[0].id).not.toBe(mirrors[1].id);
            expect(mirrors.map(tab => tab.sessionKey)).toEqual(["desktop-user:acp:first", "desktop-user:acp:second"]);
            expect(CreateProjectTabSession).not.toHaveBeenCalled();
        });

        it("registers a path-owned mirror after the task session exists", async () => {
            let resolveSession: (notice: string) => void = () => {};
            vi.mocked(CreateProjectTabSession).mockImplementation(() => new Promise(resolve => {
                resolveSession = resolve;
            }));
            const onReady = vi.fn();
            const { result } = renderHook(() => useAITabManager());
            const path = "D:/tasks/mcp-mirror";
            let tabId = "";
            act(() => {
                const tab = result.current.createProjectTab(path, "MCP", {
                    sessionKey: "desktop-user:" + path,
                    onSessionReady: onReady,
                });
                tabId = tab?.id || "";
            });
            const tab = result.current.tabState.tabs.find(item => item.id === tabId);
            expect(tab?.id.startsWith("acp-")).toBe(true);
            expect(CreateProjectTabSession).toHaveBeenCalledTimes(1);
            expect(CreateProjectTabSession).toHaveBeenCalledWith(tab?.id, tab?.projectPath);
            expect(onReady).not.toHaveBeenCalled();
            await act(async () => {
                resolveSession("已打开项目");
                await Promise.resolve();
            });
            await waitFor(() => expect(onReady).toHaveBeenCalledTimes(1));
        });

        it("deduplicates cloud tasks by workspace identity across cache paths", () => {
            const { result } = renderHook(() => useAITabManager());
            let first!: AITab;
            let second!: AITab;

            act(() => {
                first = result.current.createProjectTab(
                    "D:/cache/tenant/cws-42",
                    "Cloud task",
                    { cloudWorkspaceId: "cws-42" },
                )!;
            });
            act(() => {
                second = result.current.createProjectTab(
                    "E:/cache/tenant/cws-42",
                    "Cloud task",
                    { cloudWorkspaceId: "cws-42" },
                )!;
            });

            expect(first.id).toBe(second.id);
            expect(result.current.tabState.tabs.filter(tab => tab.type === "project")).toHaveLength(1);
            expect(second.cloudWorkspaceId).toBe("cws-42");
            expect(second.projectPath).toBe("E:/cache/tenant/cws-42");
        });

        it("derives the workspace identity from the path when the caller omits it", () => {
            const { result } = renderHook(() => useAITabManager());
            let first!: AITab;
            let second!: AITab;

            act(() => {
                first = result.current.createProjectTab("D:/cache/cloud-workspaces/tenant/cws-42", "Cloud task")!;
            });
            act(() => {
                second = result.current.createProjectTab("E:/other-cache/cloud-workspaces/tenant/cws-42", "Cloud task")!;
            });

            expect(first.id).toBe(second.id);
            expect(first.id.startsWith("cws-")).toBe(true);
            expect(result.current.tabState.tabs.filter(tab => tab.type === "project")).toHaveLength(1);
            expect(second.cloudWorkspaceId).toBe("cws-42");
            expect(second.projectPath).toBe("E:/other-cache/cloud-workspaces/tenant/cws-42");
        });

        it("keeps the live cache path during cloud activation", () => {
            const { result } = renderHook(() => useAITabManager());
            act(() => {
                result.current.createProjectTab("D:/cache/tenant/cws-42", "Cloud task", { cloudWorkspaceId: "cws-42" });
            });
            let activated!: AITab;
            act(() => {
                activated = result.current.createProjectTab("E:/stale-cache/cws-42", "Cloud task", {
                    cloudWorkspaceId: "cws-42",
                    openIntent: "activate",
                })!;
            });

            expect(activated.projectPath).toBe("D:/cache/tenant/cws-42");
            expect(result.current.tabState.tabs.filter(tab => tab.type === "project")).toHaveLength(1);
        });
    });

    /**
     * Property 4: Local tab invariant
     * The local tab is never removed or modified by project tab operations
     *
     * **Validates: Requirements 1.4**
     */
    describe("Property 4: Local tab invariant", () => {
        it("the local tab is never removed or modified by project tab operations", () => {
            fc.assert(
                fc.property(
                    fc.array(fc.tuple(projectPathArb, taskTitleArb), { minLength: 1, maxLength: 8 }),
                    (tabSpecs) => {
                        localStorage.clear();
                    const { result } = renderHook(() => useAITabManager());

                        // Create multiple project tabs
                        act(() => {
                            for (const [path, title] of tabSpecs) {
                                result.current.createProjectTab(path, title);
                            }
                        });

                        // Local tab must still exist
                        const localTab = result.current.tabState.tabs.find(t => t.id === "local");
                        expect(localTab).toBeDefined();
                        expect(localTab!.type).toBe("local");
                        expect(localTab!.closable).toBe(false);

                        // Close all project tabs
                        act(() => {
                            const projectTabs = result.current.tabState.tabs.filter(t => t.type === "project");
                            for (const tab of projectTabs) {
                                result.current.closeTab(tab.id);
                            }
                        });

                        // Local tab still exists after closing all project tabs
                        const localTabAfter = result.current.tabState.tabs.find(t => t.id === "local");
                        expect(localTabAfter).toBeDefined();
                        expect(localTabAfter!.type).toBe("local");
                        expect(localTabAfter!.closable).toBe(false);
                    }
                ),
                { numRuns: 30 }
            );
        });
    });

    /**
     * Property 5: Tab state round-trip
     * saveTabState followed by getTabState returns the same data
     *
     * **Validates: Requirements 2.1, 2.2**
     */
    describe("Property 5: Tab state round-trip", () => {
        it("saveTabState followed by getTabState returns the same data", () => {
            fc.assert(
                fc.property(
                    projectPathArb,
                    taskTitleArb,
                    fc.nat(10000),
                    fc.string(),
                    (projectPath, taskTitle, scrollTop, inputText) => {
                        localStorage.clear();
                    const { result } = renderHook(() => useAITabManager());

                        let tab: ReturnType<typeof result.current.createProjectTab> = null;
                        act(() => {
                            tab = result.current.createProjectTab(projectPath, taskTitle);
                        });

                        expect(tab).not.toBeNull();

                        // Save state
                        const stateToSave = { scrollTop, inputText };
                        act(() => {
                            result.current.saveTabState(tab!.id, stateToSave);
                        });

                        // Get state
                        const retrieved = result.current.getTabState(tab!.id);
                        expect(retrieved).toBeDefined();
                        expect(retrieved!.scrollTop).toBe(scrollTop);
                        expect(retrieved!.inputText).toBe(inputText);
                    }
                ),
                { numRuns: 50 }
            );
        });
    });

    /**
     * Property 6: Tab state isolation
     * Different tabs have independent states
     *
     * **Validates: Requirements 2.3**
     */
    describe("Property 6: Tab state isolation", () => {
        it("different tabs have independent states", () => {
            fc.assert(
                fc.property(
                    projectPathArb,
                    projectPathArb,
                    taskTitleArb,
                    taskTitleArb,
                    fc.nat(10000),
                    fc.nat(10000),
                    fc.string(),
                    fc.string(),
                    (path1, path2, title1, title2, scroll1, scroll2, input1, input2) => {
                        // Ensure paths are different
                        fc.pre(path1 !== path2);

                        localStorage.clear();
                    const { result } = renderHook(() => useAITabManager());

                        let tab1: ReturnType<typeof result.current.createProjectTab> = null;
                        let tab2: ReturnType<typeof result.current.createProjectTab> = null;

                        act(() => {
                            tab1 = result.current.createProjectTab(path1, title1);
                        });
                        act(() => {
                            tab2 = result.current.createProjectTab(path2, title2);
                        });

                        expect(tab1).not.toBeNull();
                        expect(tab2).not.toBeNull();

                        // Save different states to each tab
                        act(() => {
                            result.current.saveTabState(tab1!.id, { scrollTop: scroll1, inputText: input1 });
                            result.current.saveTabState(tab2!.id, { scrollTop: scroll2, inputText: input2 });
                        });

                        // Verify states are independent
                        const state1 = result.current.getTabState(tab1!.id);
                        const state2 = result.current.getTabState(tab2!.id);

                        expect(state1).toBeDefined();
                        expect(state2).toBeDefined();
                        expect(state1!.scrollTop).toBe(scroll1);
                        expect(state1!.inputText).toBe(input1);
                        expect(state2!.scrollTop).toBe(scroll2);
                        expect(state2!.inputText).toBe(input2);
                    }
                ),
                { numRuns: 50 }
            );
        });
    });

    /**
     * Property 7: Tab close cleanup
     * After closing a tab, it's no longer in the tab list and active falls back to local.
     * Note: Project tabs intentionally retain their cached state for quick restoration.
     *
     * **Validates: Requirements 2.4**
     */
    describe("Property 7: Tab close cleanup", () => {
        it("after closing a tab, it's no longer in the tab list and active falls back to local", () => {
            fc.assert(
                fc.property(projectPathArb, taskTitleArb, (projectPath, taskTitle) => {
                    localStorage.clear();
                    const { result } = renderHook(() => useAITabManager());

                    let tab: ReturnType<typeof result.current.createProjectTab> = null;
                    act(() => {
                        tab = result.current.createProjectTab(projectPath, taskTitle);
                    });

                    expect(tab).not.toBeNull();
                    const tabId = tab!.id;

                    // Verify tab exists
                    expect(result.current.tabState.tabs.some(t => t.id === tabId)).toBe(true);
                    expect(result.current.getTabState(tabId)).toBeDefined();

                    // Close the tab
                    act(() => {
                        result.current.closeTab(tabId);
                    });

                    // Tab is no longer in the list
                    expect(result.current.tabState.tabs.some(t => t.id === tabId)).toBe(false);

                    // Project tabs retain cached state for quick restoration (by design)
                    // so getTabState may still return a value.

                    // Active tab falls back to local
                    expect(result.current.tabState.activeTabId).toBe("local");
                }),
                { numRuns: 50 }
            );
        });
    });

    it("prunes localStorage-restored project tabs absent from the backend active index", async () => {
        localStorage.setItem("ai_assistant_project_tabs", JSON.stringify([
            { id: "proj-stale", title: "Stale task", projectPath: "D:/tasks/stale" },
            { id: "proj-active", title: "Active task", projectPath: "D:/tasks/active" },
        ]));
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-active", type: "project", title: "Active task", projectPath: "D:/tasks/active", lastActiveAt: 1, archived: false },
        ] as any);

        const { result } = renderHook(() => useAITabManager());
        expect(result.current.tabState.tabs.some(t => t.projectPath === "D:/tasks/stale")).toBe(true);

        await waitFor(() => {
            expect(result.current.tabState.tabs.some(t => t.projectPath === "D:/tasks/stale")).toBe(false);
            expect(result.current.tabState.tabs.some(t => t.projectPath === "D:/tasks/active")).toBe(true);
        });
    });

    it("updates a localStorage-restored project tab title from the backend index", async () => {
        localStorage.setItem("ai_assistant_project_tabs", JSON.stringify([
            { id: "proj-weather", title: "Task 17804916...", projectPath: "D:/tasks/weather-fork" },
        ]));
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-weather", type: "project", title: "北京天气", projectPath: "D:/tasks/weather-fork", lastActiveAt: 1, archived: false },
        ] as any);

        const { result } = renderHook(() => useAITabManager());
        expect(result.current.tabState.tabs.find(t => t.projectPath === "D:/tasks/weather-fork")?.title).toBe("Task 17804916...");

        await waitFor(() => {
            expect(result.current.tabState.tabs.find(t => t.projectPath === "D:/tasks/weather-fork")?.title).toBe("北京天气");
        });
    });

    it("rebinds a restored cloud tab to the backend cache path without duplicating it", async () => {
        localStorage.setItem("ai_assistant_project_tabs", JSON.stringify([
            { id: "cws-tab", title: "Cloud task", projectPath: "D:/old-cache/cws-42", cloudWorkspaceId: "cws-42" },
        ]));
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "backend-tab", type: "project", title: "Renamed cloud task", projectPath: "E:/new-cache/cws-42", cloudWorkspaceId: "cws-42", lastActiveAt: 1, archived: false },
        ] as any);

        const { result } = renderHook(() => useAITabManager());
        await waitFor(() => {
            const projectTabs = result.current.tabState.tabs.filter(tab => tab.type === "project");
            expect(projectTabs).toHaveLength(1);
            expect(projectTabs[0]).toMatchObject({ title: "Renamed cloud task", projectPath: "E:/new-cache/cws-42", cloudWorkspaceId: "cws-42" });
        });
    });

    it("collapses legacy duplicate cloud tabs during startup reconciliation", async () => {
        localStorage.setItem("ai_assistant_project_tabs", JSON.stringify([
            { id: "cws-old", title: "Cloud task", projectPath: "D:/old-cache/cws-42", cloudWorkspaceId: "cws-42" },
            { id: "cws-new", title: "Cloud task", projectPath: "E:/new-cache/cws-42", cloudWorkspaceId: "cws-42" },
        ]));
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "cws-old", type: "project", title: "Cloud task", projectPath: "D:/old-cache/cws-42", cloudWorkspaceId: "cws-42", archived: false },
            { id: "cws-new", type: "project", title: "Cloud task", projectPath: "E:/new-cache/cws-42", cloudWorkspaceId: "cws-42", archived: false },
        ] as any);
        const { result } = renderHook(() => useAITabManager());
        await waitFor(() => {
            expect(result.current.tabState.tabs.filter(tab => tab.type === "project")).toHaveLength(1);
        });
    });

    it("keeps backend-restored project tabs in their persisted creation order", async () => {
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-first", type: "project", title: "First", projectPath: "D:/tasks/first", lastActiveAt: 1, archived: false },
            { id: "proj-second", type: "project", title: "Second", projectPath: "D:/tasks/second", lastActiveAt: 999, archived: false },
            { id: "proj-third", type: "project", title: "Third", projectPath: "D:/tasks/third", lastActiveAt: 500, archived: false },
        ] as any);

        const { result } = renderHook(() => useAITabManager());

        await waitFor(() => {
            expect(result.current.getTabs().filter(tab => tab.type === "project").map(tab => tab.id)).toEqual([
                "proj-first",
                "proj-second",
                "proj-third",
            ]);
        });

        act(() => {
            result.current.activateTab("proj-third");
            result.current.activateTab("proj-first");
        });
        expect(result.current.getTabs().filter(tab => tab.type === "project").map(tab => tab.id)).toEqual([
            "proj-first",
            "proj-second",
            "proj-third",
        ]);
    });

    it("restores remote diagnosis metadata from the backend tab index", async () => {
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            {
                id: "proj-remote-incident",
                type: "project",
                title: "Diagnose service",
                projectPath: "D:/tasks/remote-incident",
                agentMode: "remote_coding_dev",
                remoteHost: "ops.example.test",
                remoteSafety: "diagnosis",
                lastActiveAt: 1,
                archived: false,
            },
        ] as any);

        const { result } = renderHook(() => useAITabManager());

        await waitFor(() => {
            expect(result.current.getTabs().find(tab => tab.id === "proj-remote-incident")).toMatchObject({
                agentMode: "remote_coding_dev",
                remoteHost: "ops.example.test",
                remoteSafety: "diagnosis",
            });
        });
    });

    it("does not restore transient guide receipts from persisted project tab history", async () => {
        const realMessage = { id: "assistant-1", role: "assistant", content: "继续处理", timestamp: 2 };
        const injection = { id: "injection-1", role: "user", kind: "guideInjection", content: "改为优先验证回归", timestamp: 1 };
        localStorage.setItem("ai_assistant_project_tabs", JSON.stringify([
            { id: "proj-guide", title: "Guide task", projectPath: "D:/tasks/guide" },
        ]));
        localStorage.setItem("ai_assistant_project_tab_histories", JSON.stringify({
            "proj-guide": [
                { id: "receipt-1", role: "system", kind: "guideReceipt", content: "这条补充已接上当前任务", timestamp: 1 },
                injection,
                realMessage,
            ],
        }));
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-guide", type: "project", title: "Guide task", projectPath: "D:/tasks/guide", lastActiveAt: 1, archived: false },
        ] as any);

        const { result } = renderHook(() => useAITabManager());

        expect(result.current.getTabState("proj-guide")?.history).toEqual([injection, realMessage]);
    });

    it("does not persist transient guide receipts in project tab conversation history", async () => {
        vi.useFakeTimers();
        const realMessage = { id: "assistant-1", role: "assistant", content: "继续处理", timestamp: 2 };
        const injection = { id: "injection-1", role: "user", kind: "guideInjection", content: "改为优先验证回归", timestamp: 1 };
        const { result } = renderHook(() => useAITabManager());

        let tab: ReturnType<typeof result.current.createProjectTab> = null;
        act(() => {
            tab = result.current.createProjectTab("D:/tasks/guide-save", "Guide save");
        });
        expect(tab).not.toBeNull();

        act(() => {
            result.current.saveTabState(tab!.id, {
                history: [
                    { id: "receipt-1", role: "system", kind: "guideReceipt", content: "这条补充已接上当前任务", timestamp: 1 },
                    { id: "rejection-1", role: "system", kind: "guideRejection", content: "我听到了，但这条补充暂时还没接上当前任务", timestamp: 1 },
                    injection,
                    realMessage,
                ],
            });
        });

        await act(async () => {
            vi.advanceTimersByTime(600);
            await Promise.resolve();
        });

        expect(SaveProjectTabConversation).toHaveBeenCalledWith(tab!.id, [injection, realMessage]);
    });

    it("re-serializes a tab history modified in place before saveTabState", async () => {
        vi.useFakeTimers();
        const history = [{ id: "assistant-cache", role: "assistant", content: "first", timestamp: 1 }];
        const { result } = renderHook(() => useAITabManager());
        const storageSetItem = vi.spyOn(Storage.prototype, "setItem");
        const lastStoredContent = (tabId: string) => {
            const key = "ai_assistant_project_tab_histories";
            const writes = storageSetItem.mock.calls.filter(([writtenKey, value]) => (
                writtenKey === key && typeof value === "string" && value.includes(tabId)
            ));
            if (writes.length === 0) return undefined;
            const parsed = JSON.parse(writes[writes.length - 1][1] as string);
            return parsed[tabId]?.[0]?.content;
        };

        try {
            let tab: ReturnType<typeof result.current.createProjectTab> = null;
            act(() => {
                tab = result.current.createProjectTab("D:/tasks/cache-invalidate", "Cache invalidate");
                result.current.saveTabState(tab!.id, { history });
            });
            await act(async () => {
                vi.advanceTimersByTime(600);
                await Promise.resolve();
            });
            expect(lastStoredContent(tab!.id)).toBe("first");

            history[0].content = "second";
            act(() => {
                result.current.saveTabState(tab!.id, { history });
            });
            await act(async () => {
                vi.advanceTimersByTime(600);
                await Promise.resolve();
            });
            expect(lastStoredContent(tab!.id)).toBe("second");
        } finally {
            storageSetItem.mockRestore();
        }
    });

    it("does not persist one-shot task context cards in project tab conversation history", async () => {
        vi.useFakeTimers();
        const taskContext = { id: "task-context-1", role: "system", kind: "taskContext", content: "Current task", timestamp: 1 };
        const realMessage = { id: "assistant-1", role: "assistant", content: "Ready", timestamp: 2 };
        const { result } = renderHook(() => useAITabManager());

        let tab: ReturnType<typeof result.current.createProjectTab> = null;
        act(() => {
            tab = result.current.createProjectTab("D:/tasks/task-context-save", "Task context save");
            result.current.saveTabState(tab!.id, { history: [taskContext, realMessage] });
        });

        await act(async () => {
            vi.advanceTimersByTime(600);
            await Promise.resolve();
        });

        expect(SaveProjectTabConversation).toHaveBeenCalledWith(tab!.id, [realMessage]);
    });

    it("cancels a queued history save and removes local history when a tab is cleared", async () => {
        vi.useFakeTimers();
        const history = [{ id: "old-message", role: "user", content: "must stay cleared", timestamp: 1 }];
        const { result } = renderHook(() => useAITabManager());

        let tab: ReturnType<typeof result.current.createProjectTab> = null;
        act(() => {
            tab = result.current.createProjectTab("D:/tasks/clear-queued-save", "Clear queued save");
            result.current.saveTabState(tab!.id, { history });
            result.current.clearTabConversation(tab!.id);
        });

        await act(async () => {
            vi.advanceTimersByTime(600);
            await Promise.resolve();
        });

        expect(SaveProjectTabConversation).toHaveBeenCalledWith(tab!.id, []);
        expect(SaveProjectTabConversation).not.toHaveBeenCalledWith(tab!.id, history);
        const persisted = JSON.parse(localStorage.getItem("ai_assistant_project_tab_histories") || "{}");
        expect(persisted[tab!.id]).toBeUndefined();
    });

    it("cleans transient guide receipts from backend-restored project tab history", async () => {
        const realMessage = { id: "assistant-1", role: "assistant", content: "继续处理", timestamp: 2 };
        const injection = { id: "injection-1", role: "user", kind: "guideInjection", content: "改为优先验证回归", timestamp: 1 };
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-guide-backend", type: "project", title: "Guide backend", projectPath: "D:/tasks/guide-backend", lastActiveAt: 1, archived: false },
        ] as any);
        vi.mocked(LoadProjectTabConversation).mockResolvedValue([
            { id: "receipt-1", role: "system", kind: "guideReceipt", content: "这条补充已接上当前任务", timestamp: 1 },
            { id: "rejection-1", role: "system", kind: "guideRejection", content: "我听到了，但这条补充暂时还没接上当前任务", timestamp: 1 },
            injection,
            realMessage,
        ] as any);

        const { result } = renderHook(() => useAITabManager());

        await waitFor(() => {
            expect(result.current.getTabState("proj-guide-backend")?.history).toEqual([injection, realMessage]);
            expect(SaveProjectTabConversation).toHaveBeenCalledWith("proj-guide-backend", [injection, realMessage]);
        });
        expect(LoadProjectConversationHistory).not.toHaveBeenCalled();
    });

    it("loads project memory when the startup session file is empty", async () => {
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-memory", type: "project", title: "Memory", projectPath: "D:/tasks/memory", lastActiveAt: 1, archived: false },
        ] as any);
        vi.mocked(LoadProjectTabConversation).mockResolvedValue(null as any);
        vi.mocked(LoadProjectConversationHistory).mockResolvedValue([
            { role: "user", content: "question retained by the task" },
            { role: "assistant", content: "answer restored from project memory" },
        ] as any);

        const { result } = renderHook(() => useAITabManager());

        await waitFor(() => {
            const history = (result.current.getTabState("proj-memory")?.history || []) as Array<{ content?: string }>;
            expect(history.map(message => message.content)).toEqual([
                "question retained by the task",
                "answer restored from project memory",
            ]);
        });
        expect(LoadProjectConversationHistory).toHaveBeenCalledWith("D:/tasks/memory");
    });

    it("keeps project memory that is longer than the hot window", async () => {
        const memory = Array.from({ length: 45 }, (_, index) => ({
            role: index % 2 === 0 ? "user" : "assistant",
            content: `memory-${index}`,
        }));
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-long-memory", type: "project", title: "Long memory", projectPath: "D:/tasks/long-memory", lastActiveAt: 1, archived: false },
        ] as any);
        vi.mocked(LoadProjectTabConversation).mockResolvedValue(null as any);
        vi.mocked(LoadProjectConversationHistory).mockResolvedValue(memory as any);

        const { result } = renderHook(() => useAITabManager());

        await waitFor(() => {
            const history = (result.current.getTabState("proj-long-memory")?.history || []) as Array<{ content?: string }>;
            expect(history).toHaveLength(45);
            expect(history[0]?.content).toBe("memory-0");
            expect(history[44]?.content).toBe("memory-44");
        });
        expect(SaveProjectTabConversation).not.toHaveBeenCalled();
    });

    it("loads project memory when the startup session file has no conversation", async () => {
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-receipts", type: "project", title: "Receipts", projectPath: "D:/tasks/receipts", lastActiveAt: 1, archived: false },
        ] as any);
        vi.mocked(LoadProjectTabConversation).mockResolvedValue([
            { id: "receipt-1", role: "system", kind: "guideReceipt", content: "这条补充已接上当前任务", timestamp: 1 },
            { id: "context-1", role: "system", kind: "taskContext", content: "任务上下文", timestamp: 2 },
        ] as any);
        vi.mocked(LoadProjectConversationHistory).mockResolvedValue([
            { role: "user", content: "question kept in project memory" },
            { role: "assistant", content: "answer kept in project memory" },
        ] as any);

        const { result } = renderHook(() => useAITabManager());

        await waitFor(() => {
            const history = (result.current.getTabState("proj-receipts")?.history || []) as Array<{ content?: string }>;
            expect(history.map(message => message.content)).toEqual([
                "question kept in project memory",
                "answer kept in project memory",
            ]);
        });
        expect(LoadProjectConversationHistory).toHaveBeenCalledWith("D:/tasks/receipts");
    });

    it("keeps a live row that lands while startup project memory is loading", async () => {
        let resolveHistory!: (rows: Array<{ role: string; content: string }>) => void;
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-live-memory", type: "project", title: "Live memory", projectPath: "D:/tasks/live-memory", lastActiveAt: 1, archived: false },
        ] as any);
        vi.mocked(LoadProjectTabConversation).mockResolvedValue(null as any);
        vi.mocked(LoadProjectConversationHistory).mockReturnValue(new Promise(resolve => {
            resolveHistory = resolve;
        }) as any);

        const { result } = renderHook(() => useAITabManager());
        await waitFor(() => expect(LoadProjectConversationHistory).toHaveBeenCalledWith("D:/tasks/live-memory"));
        act(() => {
            result.current.saveTabState("proj-live-memory", {
                history: [{ id: "live", role: "user", content: "new question", timestamp: 5 }],
            });
        });
        await act(async () => {
            resolveHistory([
                { role: "user", content: "stored question" },
                { role: "assistant", content: "stored answer" },
            ]);
        });

        await waitFor(() => {
            const history = (result.current.getTabState("proj-live-memory")?.history || []) as Array<{ content?: string }>;
            expect(history.map(message => message.content)).toEqual([
                "stored question",
                "stored answer",
                "new question",
            ]);
        });
    });

    it("windows a shorter backend transcript without dropping an unflushed local tail", async () => {
        const older = Array.from({ length: 45 }, (_, index) => ({
            id: `m${index}`,
            role: "user",
            content: `c${index}`,
            timestamp: index + 1,
        }));
        const unflushed = { id: "local-new", role: "user", content: "still here", timestamp: 100 };
        localStorage.setItem("ai_assistant_project_tab_histories", JSON.stringify({
            "proj-window": [...older, unflushed],
        }));
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([
            { id: "proj-window", type: "project", title: "Window", projectPath: "D:/tasks/window", lastActiveAt: 1, archived: false },
        ] as any);
        vi.mocked(LoadProjectTabConversation).mockResolvedValue(older.slice(-40) as any);

        const { result } = renderHook(() => useAITabManager());

        await waitFor(() => {
            const history = (result.current.getTabState("proj-window")?.history || []) as Array<{ id?: string }>;
            expect(history.map((message) => message.id)).toContain("local-new");
            expect(history.map((message) => message.id)).not.toContain("m0");
            expect(history).toHaveLength(40);
        });
    });

    it("keeps a freshly opened project tab when backend restore resolves late", async () => {
        let resolveIndex!: (entries: any[]) => void;
        vi.mocked(LoadProjectTabIndex).mockReturnValueOnce(new Promise(resolve => {
            resolveIndex = resolve;
        }) as any);

        const { result } = renderHook(() => useAITabManager());

        act(() => {
            result.current.createProjectTab("D:/tasks/fresh-open", "Fresh open");
        });
        expect(result.current.tabState.tabs.some(t => t.projectPath === "D:/tasks/fresh-open")).toBe(true);

        await act(async () => {
            resolveIndex([]);
        });

        await waitFor(() => {
            expect(result.current.tabState.tabs.some(t => t.projectPath === "D:/tasks/fresh-open")).toBe(true);
            expect(result.current.tabState.activeTabId).not.toBe("local");
        });
    });

    it("does not re-register a project tab session after a successful notice", async () => {
        const { result } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("D:/tasks/success-notice", "Success notice");
        });
        await waitFor(() => expect(CreateProjectTabSession).toHaveBeenCalledTimes(1));
        act(() => {
            result.current.createProjectTab("D:/tasks/success-notice", "Success notice");
        });
        expect(CreateProjectTabSession).toHaveBeenCalledTimes(1);
    });

    it("registers a project tab session again after an empty notice", async () => {
        vi.mocked(CreateProjectTabSession).mockResolvedValueOnce("" as any);
        const { result } = renderHook(() => useAITabManager());
        let tabId = "";
        act(() => {
            tabId = result.current.createProjectTab("D:/tasks/empty-notice", "Empty notice")?.id || "";
        });
        expect(tabId).toBeTruthy();
        await waitFor(() => expect(CreateProjectTabSession).toHaveBeenCalledTimes(1));
        await act(async () => {
            await result.current.waitForProjectTabSession(tabId);
        });
        vi.mocked(CreateProjectTabSession).mockResolvedValueOnce("已打开项目");
        act(() => {
            result.current.createProjectTab("D:/tasks/empty-notice", "Empty notice");
        });
        await waitFor(() => expect(CreateProjectTabSession).toHaveBeenCalledTimes(2));
    });

    it("signals that the project-tab session is ready after backend initialization", async () => {
        const onReady = vi.fn();
        const { result } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("D:/tasks/session-ready", "Session ready", { onSessionReady: onReady });
        });
        await waitFor(() => expect(onReady).toHaveBeenCalledTimes(1));
        expect(onReady.mock.calls[0][0]).toEqual(expect.objectContaining({ id: expect.stringMatching(/^proj-/) }));
    });

    it("serializes project tab reopen after pending close for the same deterministic tab", async () => {
        let resolveClose!: () => void;
        vi.mocked(CloseAssistantTabSession).mockImplementation(() => new Promise<void>(resolve => {
            resolveClose = resolve;
        }) as any);

        const { result } = renderHook(() => useAITabManager());

        act(() => {
            result.current.createProjectTab("D:/tasks/reopen-race", "Reopen race");
        });
        expect(CreateProjectTabSession).toHaveBeenCalledTimes(1);

        const tabId = result.current.tabState.tabs.find(t => t.projectPath === "D:/tasks/reopen-race")?.id;
        expect(tabId).toBeTruthy();

        act(() => {
            result.current.closeTab(tabId!);
        });
        await waitFor(() => expect(CloseAssistantTabSession).toHaveBeenCalledWith(tabId));

        act(() => {
            result.current.createProjectTab("D:/tasks/reopen-race", "Reopen race");
        });
        expect(result.current.tabState.tabs.some(t => t.projectPath === "D:/tasks/reopen-race")).toBe(true);
        expect(CreateProjectTabSession).toHaveBeenCalledTimes(1);

        await act(async () => {
            resolveClose();
            await Promise.resolve();
            await Promise.resolve();
        });

        await waitFor(() => expect(CreateProjectTabSession).toHaveBeenCalledTimes(2));
        expect(vi.mocked(CloseAssistantTabSession).mock.invocationCallOrder[0]).toBeLessThan(
            vi.mocked(CreateProjectTabSession).mock.invocationCallOrder[1],
        );
    });

    it("discards a deleted project's transient tab state without closing it again", () => {
        const { result } = renderHook(() => useAITabManager());
        const projectPath = "D:/tasks/deleted";
        let tabId = "";

        act(() => {
            const tab = result.current.createProjectTab(projectPath, "Deleted task");
            tabId = tab?.id || "";
            result.current.saveTabState(tabId, { history: [{ id: "msg-1", role: "user", content: "discard" }] });
            result.current.discardDeletedProjectTabs(projectPath);
        });

        expect(tabId).toBeTruthy();
        expect(result.current.tabState.tabs.some(tab => tab.id === tabId)).toBe(false);
        expect(result.current.getTabState(tabId)).toBeUndefined();
        expect(CloseAssistantTabSession).not.toHaveBeenCalled();
    });

    it("discards a deleted expert's open tab and cached history so reopen starts fresh", () => {
        const { result } = renderHook(() => useAITabManager());
        const expert = {
            id: "code-reviewer",
            name: "Code Reviewer",
            description: "reviews PRs",
            icon: "🧐",
            system_prompt: "review",
            tools: [] as string[],
            skills: [] as string[],
            builtin: true,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
        };
        let tabId = "";
        act(() => {
            const tab = result.current.createExpertTab(expert);
            tabId = tab?.id || "";
            result.current.saveTabState(tabId, {
                history: [{ id: "m1", role: "user", content: "old expert chat" }],
            });
        });
        expect(result.current.getTabState(tabId)?.history).toHaveLength(1);

        act(() => {
            result.current.closeTab(tabId);
        });
        // Closing keeps an orphan cache (resume-friendly). Deletion must wipe it.
        const cachedHistory = result.current.getTabState(tabId)?.history as Array<{ content?: string }> | undefined;
        expect(cachedHistory?.[0]?.content).toBe("old expert chat");

        act(() => {
            result.current.discardDeletedExpertTabs(expert.id);
        });
        expect(result.current.getTabState(tabId)).toBeUndefined();
        expect(SaveProjectTabConversation).toHaveBeenCalledWith(tabId, []);
        expect(ClearAIAssistantHistoryForSession).toHaveBeenCalledWith("desktop-user:expert:code-reviewer");

        let reopened: AITab | null = null;
        act(() => {
            reopened = result.current.createExpertTab(expert);
        });
        expect((reopened as AITab | null)?.id).toBe(tabId);
        expect(result.current.getTabState(tabId)?.history || []).toEqual([]);
    });

    it("retiring an expert task keeps the promoted backend session", () => {
        const { result } = renderHook(() => useAITabManager());
        const expert = {
            id: "code-reviewer",
            name: "Code Reviewer",
            description: "reviews PRs",
            icon: "🧐",
            system_prompt: "review",
            tools: [] as string[],
            skills: [] as string[],
            builtin: true,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
        };
        let tabId = "";
        act(() => {
            const tab = result.current.createExpertTab(expert);
            tabId = tab?.id || "";
            result.current.saveTabState(tabId, {
                history: [{ id: "m1", role: "user", content: "old expert chat" }],
            });
        });
        vi.mocked(SaveProjectTabConversation).mockClear();
        vi.mocked(ClearAIAssistantHistoryForSession).mockClear();

        act(() => {
            result.current.discardDeletedExpertTabs(expert.id, { keepBackendSession: true });
        });

        expect(result.current.getTabState(tabId)).toBeUndefined();
        // The backend promoted the next task's transcript into this session
        // key; the UI must not clear it.
        expect(SaveProjectTabConversation).not.toHaveBeenCalled();
        expect(ClearAIAssistantHistoryForSession).not.toHaveBeenCalled();
    });

    it("reopening a retired expert shows the promoted backend conversation", async () => {
        vi.mocked(LoadProjectTabConversation).mockResolvedValue([
            { id: "u1", role: "user", content: "promoted", timestamp: 1 },
            { id: "a1", role: "assistant", content: "continued", timestamp: 2 },
        ] as any);
        const { result } = renderHook(() => useAITabManager());
        const expert = {
            id: "code-reviewer",
            name: "Code Reviewer",
            description: "reviews PRs",
            icon: "🧐",
            system_prompt: "review",
            tools: [] as string[],
            skills: [] as string[],
            builtin: true,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
        };

        act(() => {
            result.current.hydrateClosedExpertTabHistory(expert.id);
        });
        await waitFor(() => {
            expect(result.current.getTabState("expert-code-reviewer")?.history).toHaveLength(2);
        });

        let tab: AITab | null = null;
        act(() => {
            tab = result.current.createExpertTab(expert);
        });
        expect((tab as AITab | null)?.id).toBe("expert-code-reviewer");
        expect(result.current.getTabState("expert-code-reviewer")?.history).toEqual([
            expect.objectContaining({ id: "u1", content: "promoted" }),
            expect.objectContaining({ id: "a1", content: "continued" }),
        ]);
    });
});

describe("useAITabManager - orphan project tab reconcile", () => {
    beforeEach(() => {
        localStorage.clear();
        vi.clearAllMocks();
        vi.useRealTimers();
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([]);
        vi.mocked(CloseAssistantTabSession).mockResolvedValue(undefined as any);
        vi.mocked(CreateProjectTabSession).mockResolvedValue("已打开项目");
        vi.mocked(LoadProjectTabConversation).mockResolvedValue([]);
        vi.mocked(LoadProjectConversationHistory).mockResolvedValue([]);
        vi.mocked(SaveProjectTabConversation).mockResolvedValue(undefined as any);
    });

    afterEach(() => {
        vi.useRealTimers();
    });

    const projectTabPaths = (result: { current: ReturnType<typeof useAITabManager> }) =>
        result.current.tabState.tabs.filter(t => t.type === "project").map(t => t.projectPath);

    it("discards a project tab no visible task row claims once the grace window passes", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("D:/work/orphan-task", "测试任务");
        });
        expect(projectTabPaths(result)).toContain("D:/work/orphan-task");

        // First sighting only marks the tab; it must survive the grace window
        // so a freshly opened tab racing the task-list refresh is never reaped.
        act(() => {
            result.current.discardOrphanProjectTabs([]);
        });
        expect(projectTabPaths(result)).toContain("D:/work/orphan-task");

        act(() => {
            vi.advanceTimersByTime(20_000);
        });
        expect(projectTabPaths(result)).not.toContain("D:/work/orphan-task");
    });

    it("keeps a project tab claimed by a visible task row", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("D:/work/kept-task", "人工智能数学基础");
        });
        act(() => {
            result.current.discardOrphanProjectTabs([
                { project_path: "D:/work/kept-task", name: "人工智能数学基础" } as any,
            ]);
        });
        act(() => {
            vi.advanceTimersByTime(60_000);
        });
        expect(projectTabPaths(result)).toContain("D:/work/kept-task");
    });

    it("forgives an orphan tab when a claiming task row arrives within the grace window", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("D:/work/late-task", "迟到的任务");
        });
        act(() => {
            result.current.discardOrphanProjectTabs([]);
        });
        act(() => {
            vi.advanceTimersByTime(5_000);
        });
        // The task list catches up before the grace window ends.
        act(() => {
            result.current.discardOrphanProjectTabs([
                { project_path: "D:/work/late-task", name: "迟到的任务" } as any,
            ]);
        });
        act(() => {
            vi.advanceTimersByTime(60_000);
        });
        expect(projectTabPaths(result)).toContain("D:/work/late-task");
    });

    it("claims a cloud cache-path tab by cloud workspace id", () => {
        vi.useFakeTimers();
        const { result } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a", "云端任务");
        });
        act(() => {
            result.current.discardOrphanProjectTabs([
                { project_path: "D:/tasks/canonical", name: "云端任务", tags: ["task_management", "cloud_workspace:cws_a"] } as any,
            ]);
        });
        act(() => {
            vi.advanceTimersByTime(60_000);
        });
        expect(projectTabPaths(result)).toContain("C:/Users/me/.maclaw/data/cloud-workspaces/tenant_default/cws_a");
    });
});

describe("useAITabManager - expert persona on a task tab", () => {
    beforeEach(() => {
        localStorage.clear();
        vi.clearAllMocks();
        vi.mocked(LoadProjectTabIndex).mockResolvedValue([]);
        vi.mocked(CreateProjectTabSession).mockResolvedValue("已打开项目" as any);
    });

    it("keeps the expert name and icon on a project tab whose title is the instruction", () => {
        const { result, unmount } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("D:/tasks/lover", "你是我的爱人", {
                expertId: "exp-lover",
                expertName: "恋爱顾问",
                expertIcon: "💌",
            });
        });
        const tab = result.current.tabState.tabs.find(item => item.type === "project");
        expect(tab).toMatchObject({
            title: "你是我的爱人",
            expertId: "exp-lover",
            expertName: "恋爱顾问",
            expertIcon: "💌",
        });
        const stored = JSON.parse(localStorage.getItem("ai_assistant_project_tabs") || "[]");
        expect(stored[0]).toMatchObject({ expertId: "exp-lover", expertName: "恋爱顾问", expertIcon: "💌" });
        unmount();
        const restored = renderHook(() => useAITabManager());
        const again = restored.result.current.tabState.tabs.find(item => item.type === "project");
        expect(again).toMatchObject({ expertName: "恋爱顾问", expertIcon: "💌", title: "你是我的爱人" });
        restored.unmount();
    });

    it("drops the previous persona when the same task tab binds a different expert", () => {
        const { result } = renderHook(() => useAITabManager());
        act(() => {
            result.current.createProjectTab("D:/tasks/lover", "你是我的爱人", {
                expertId: "exp-lover",
                expertName: "恋爱顾问",
                expertIcon: "💌",
            });
        });
        act(() => {
            result.current.createProjectTab("D:/tasks/lover", "你是我的爱人", { expertId: "exp-editor" });
        });
        const tab = result.current.tabState.tabs.find(item => item.type === "project");
        expect(tab?.expertId).toBe("exp-editor");
        expect(tab?.expertName).toBeUndefined();
        expect(tab?.expertIcon).toBeUndefined();
        expect(tab?.title).toBe("你是我的爱人");
    });

    // 启动恢复：上次开着哪个任务页签，这次启动就把它恢复成当前页签。
    // 布宝工作台的启动默认盖子靠这条「被动恢复」判定（盖子不因它退场，见
    // AGENTS.md「启动默认那一顶盖子不因被动页签恢复而退场」），所以这条
    // 行为不能悄悄改掉 —— 改了盖子就不用再挡启动那一下了。
    it("restores the persisted active project tab as the active tab at startup", () => {
        localStorage.setItem("ai_assistant_project_tabs", JSON.stringify([
            { id: "proj-restored", type: "project", title: "上次那个任务", projectPath: "D:/tasks/last" },
        ]));
        localStorage.setItem("ai_assistant_active_tab_id", "proj-restored");
        const { result } = renderHook(() => useAITabManager());
        expect(result.current.tabState.activeTabId).toBe("proj-restored");
        expect(result.current.activeTab.projectPath).toBe("D:/tasks/last");
    });
});
