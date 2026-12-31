// @vitest-environment jsdom
import { StrictMode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

const getState = vi.fn();
const saveProfiles = vi.fn();
const testProfile = vi.fn();
const fetchProfileModels = vi.fn();
const eventsOn = vi.fn();
const eventsOff = vi.fn();

vi.mock("../../../../wailsjs/go/main/App", () => ({
    GetMaclawLLMProfilePanelState: (...args: unknown[]) => getState(...args),
    SaveMaclawLLMProfiles: (...args: unknown[]) => saveProfiles(...args),
    TestMaclawLLMProfile: (...args: unknown[]) => testProfile(...args),
    FetchMaclawLLMProfileModels: (...args: unknown[]) => fetchProfileModels(...args),
}));

vi.mock("../../../../wailsjs/runtime", () => ({
    EventsOn: (...args: unknown[]) => eventsOn(...args),
    EventsOff: (...args: unknown[]) => eventsOff(...args),
}));

import { ASSIGNMENT_AUTO_SAVE_DELAY_MS, LLMProfileAssignments, captionModelMissingVision, modelVisionStatus } from "../LLMProfileAssignments";
import type { AgentProviderSwitchTarget } from "../agentProviderSwitchOffer";

const state = {
    providers: [
        { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, connection_test_passed: true },
        { id: "coding", name: "DeepSeek", model: "deepseek-coder", models: ["deepseek-coder"], supports_vision: false, connection_test_passed: true },
    ],
    profiles: {
        version: 1,
        assistant: { provider_id: "assistant", model: "gpt-5" },
        coding: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false },
    },
    assistant: { profile: "assistant", provider_id: "assistant", provider_name: "OpenAI", model: "gpt-5", health: "configured" },
    coding: { profile: "coding", provider_id: "coding", provider_name: "DeepSeek", model: "deepseek-coder", health: "configured" },
    revision: "rev-1",
};

const followingState = {
    ...state,
    profiles: {
        ...state.profiles,
        coding: { inherit_assistant: true },
    },
    coding: { ...state.assistant, profile: "coding", inherit_assistant: true },
};

// Edits persist themselves after the auto-save idle window; there is no save
// button. Tests either advance the fake timer past the window (fast,
// deterministic) or sleep past it when the test orchestrates real timers.
async function advanceAutoSaveWindow() {
    await act(async () => { await vi.advanceTimersByTimeAsync(ASSIGNMENT_AUTO_SAVE_DELAY_MS + 50); });
}

async function awaitAutoSaveWindow() {
    await act(async () => { await new Promise(resolve => setTimeout(resolve, ASSIGNMENT_AUTO_SAVE_DELAY_MS + 80)); });
}

// Flush the initial panel read (and any directly chained reads) without
// advancing the auto-save timer.
async function settle() {
    await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
    });
}

function openTab(name: "Core" | "Extensions" | "Bubao" | "Cloud") {
    fireEvent.click(screen.getByRole("tab", { name }));
}

// A panel state that mirrors what the auto-save writes: post-save reloads
// keep the user's pick instead of reverting to the initial snapshot. Use it
// in tests whose draft edit must survive its own auto-save (probe tests that
// then operate on the persisted pick). Untyped like the vi.fn() mocks it
// feeds — the fixtures carry optional Provider fields the narrow `state`
// literal does not declare.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
function usePersistingPanelState(base: any) {
    let current = base;
    getState.mockImplementation(async () => current);
    saveProfiles.mockImplementation(async (payload: any) => {
        current = { ...current, profiles: payload, revision: `${current.revision}+saved` };
    });
}

describe("LLMProfileAssignments", () => {
    beforeEach(() => {
        getState.mockReset();
        saveProfiles.mockReset();
        testProfile.mockReset();
        fetchProfileModels.mockReset();
        fetchProfileModels.mockResolvedValue([]);
        eventsOn.mockReset();
        eventsOff.mockReset();
    });

    it("does not render a duplicate provider-management action", async () => {
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("heading", { name: "Model assignments" });
        expect(screen.queryByRole("button", { name: "Manage providers" })).toBeNull();
    });

    it("renders a description action after the assignment help text", async () => {
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" descriptionAction={<button type="button">Import other agents</button>} />);

        const help = await screen.findByText("Providers that passed a connection test, plus the provider currently in use. Connections and credentials are managed separately.");
        const action = screen.getByRole("button", { name: "Import other agents" });
        expect(help.contains(action)).toBe(false);
        expect(help.compareDocumentPosition(action) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    });

    it("keeps the description action available while assignments are loading", () => {
        getState.mockReturnValue(new Promise(() => {}));
        render(<LLMProfileAssignments lang="en" descriptionAction={<button type="button">Import other agents</button>} />);

        const section = screen.getByRole("region", { name: "Model assignments" });
        expect(screen.getByRole("button", { name: "Import other agents" })).toBeTruthy();
        expect(screen.getByRole("status").textContent).toBe("Loading model assignments…");
        expect(section.getAttribute("aria-busy")).toBeNull();
    });

    it("keeps the description action available when assignments fail to load", async () => {
        getState.mockRejectedValue(new Error("unavailable"));
        render(<LLMProfileAssignments lang="en" descriptionAction={<button type="button">Import other agents</button>} />);

        expect((await screen.findByRole("alert")).textContent).toBe("Error: unavailable");
        expect(screen.getByRole("button", { name: "Import other agents" })).toBeTruthy();
    });

    it("lists persisted and live provider models in the assignment picker", async () => {
        fetchProfileModels.mockImplementation(async (providerID: string) => {
            if (providerID === "assistant") return [{ id: "gpt-5-nano" }];
            if (providerID === "coding") return [{ id: "deepseek-chat" }];
            return [];
        });
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("heading", { name: "Model assignments" });
        await waitFor(() => expect(fetchProfileModels).toHaveBeenCalledWith("assistant"));
        const optionValues = (id: string) => Array.from(document.getElementById(id)?.querySelectorAll("[data-value]") || []).map((node) => node.getAttribute("data-value"));
        const openList = (id: string) => {
            const toggle = document.querySelector<HTMLButtonElement>(`button[aria-controls="${id}"]`);
            expect(toggle).toBeTruthy();
            if (toggle?.getAttribute("aria-expanded") !== "true") fireEvent.click(toggle!);
        };
        openList("assistant-profile-models");
        await waitFor(() => expect(optionValues("assistant-profile-models")).toEqual(expect.arrayContaining(["gpt-5", "gpt-5-mini", "gpt-5-nano"])));
        openList("coding-profile-models");
        await waitFor(() => expect(optionValues("coding-profile-models")).toEqual(expect.arrayContaining(["deepseek-coder", "deepseek-chat"])));
    });

    it("switches the assistant to the saved provider, focuses the model, and auto-saves that draft", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            const scrollIntoView = vi.spyOn(HTMLElement.prototype, "scrollIntoView").mockImplementation(() => {});
            getState.mockResolvedValue(state);
            saveProfiles.mockResolvedValue(undefined);
            const request: AgentProviderSwitchTarget = { providerName: "DeepSeek", token: 1 };
            try {
                render(<LLMProfileAssignments lang="en" agentProviderSwitch={request} />);
                await settle();

                const provider = screen.getByLabelText("Chat provider") as HTMLSelectElement;
                expect(provider.value).toBe("coding");
                const model = screen.getByLabelText("Chat model") as HTMLInputElement;
                expect(model.value).toBe("deepseek-coder");
                expect(screen.getByTestId("assistant-provider-switch-hint").textContent).toContain("DeepSeek");
                expect(screen.getByTestId("assistant-provider-switch-hint").textContent).toContain("will apply automatically");
                // The handoff focuses the model from a 0ms timer; run it.
                await act(async () => { await vi.advanceTimersByTimeAsync(60); });
                expect(document.activeElement).toBe(model);
                expect(scrollIntoView.mock.instances).toContain(model);
                expect(scrollIntoView).toHaveBeenCalledWith({ block: "center" });
                expect(scrollIntoView.mock.instances.some(node => node instanceof HTMLElement && node.id === "llm-assistant-provider-switch")).toBe(false);
            } finally {
                scrollIntoView.mockRestore();
            }

            await advanceAutoSaveWindow();
            expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                assistant: expect.objectContaining({ provider_id: "coding", model: "deepseek-coder" }),
            }), "rev-1");
            await settle();
            expect(screen.queryByTestId("assistant-provider-switch-hint")).toBeNull();
        } finally {
            vi.useRealTimers();
        }
    });

    it("focuses the model again after StrictMode clears the first timer", async () => {
        getState.mockResolvedValue(state);
        render(
            <StrictMode>
                <LLMProfileAssignments lang="en" agentProviderSwitch={{ providerName: "DeepSeek", model: "deepseek-v4-flash", token: 3 }} />
            </StrictMode>,
        );

        const model = await screen.findByLabelText("Chat model") as HTMLInputElement;
        await waitFor(() => expect(model.value).toBe("deepseek-v4-flash"));
        await waitFor(() => expect(document.activeElement).toBe(model));
        expect((screen.getByLabelText("Chat provider") as HTMLSelectElement).value).toBe("coding");
    });

    it("does not pull focus back to the model when a later directory refresh arrives", async () => {
        // The auto-save request stays in flight, so the handoff draft is still
        // dirty when the refresh lands: the read must adopt the new directory
        // without reverting the draft or moving the user's caret.
        getState.mockResolvedValueOnce(state).mockResolvedValueOnce({
            ...state,
            providers: [...state.providers, { id: "extra", name: "Extra", model: "x", models: ["x"], connection_test_passed: true }],
        });
        saveProfiles.mockReturnValue(new Promise(() => {}));
        const request: AgentProviderSwitchTarget = { providerName: "DeepSeek", model: "deepseek-v4-flash", token: 8 };
        const view = render(<LLMProfileAssignments lang="en" providerListRevision={0} agentProviderSwitch={request} />);
        const model = await screen.findByLabelText("Chat model") as HTMLInputElement;
        await waitFor(() => expect(document.activeElement).toBe(model));
        // Let the handoff draft's auto-save request leave and hang in flight,
        // so the refresh below lands while a save is pending.
        await awaitAutoSaveWindow();
        const provider = screen.getByLabelText("Chat provider") as HTMLSelectElement;
        await act(async () => { provider.focus(); });
        expect(document.activeElement).toBe(provider);

        view.rerender(<LLMProfileAssignments lang="en" providerListRevision={1} agentProviderSwitch={request} />);
        await waitFor(() => expect(getState).toHaveBeenCalledTimes(2));
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 80)); });
        expect(document.activeElement).toBe(provider);
        expect(model.value).toBe("deepseek-v4-flash");
    });

    it("applies the model that just passed Test and Save instead of the stale directory model", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            getState.mockResolvedValue(state);
            saveProfiles.mockResolvedValue(undefined);
            render(<LLMProfileAssignments lang="en" agentProviderSwitch={{ providerName: "DeepSeek", model: "deepseek-v4-flash", token: 7 }} />);
            await settle();

            const provider = screen.getByLabelText("Chat provider") as HTMLSelectElement;
            expect(provider.value).toBe("coding");
            const model = screen.getByLabelText("Chat model") as HTMLInputElement;
            expect(model.value).toBe("deepseek-v4-flash");
            expect((screen.getByLabelText("Review model") as HTMLInputElement).value).toBe("deepseek-coder");
            const toggle = document.querySelector<HTMLButtonElement>('button[aria-controls="assistant-profile-models"]');
            if (toggle?.getAttribute("aria-expanded") !== "true") fireEvent.click(toggle!);
            const optionValues = () => Array.from(document.getElementById("assistant-profile-models")?.querySelectorAll("[data-value]") || []).map(node => node.getAttribute("data-value"));
            expect(optionValues()[0]).toBe("deepseek-v4-flash");
            expect(optionValues()).toEqual(expect.arrayContaining(["deepseek-v4-flash", "deepseek-coder"]));

            await advanceAutoSaveWindow();
            expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                assistant: expect.objectContaining({ provider_id: "coding", model: "deepseek-v4-flash" }),
                coding: expect.objectContaining({ provider_id: "coding", model: "deepseek-coder" }),
            }), "rev-1");
        } finally {
            vi.useRealTimers();
        }
    });

    it("follows the model the user picks and auto-saves it from the hint next to that field", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            getState.mockResolvedValue(state);
            saveProfiles.mockResolvedValue(undefined);
            render(<LLMProfileAssignments lang="en" agentProviderSwitch={{ providerName: "DeepSeek", model: "deepseek-v4-flash", token: 12 }} />);
            await settle();

            const hint = screen.getByTestId("assistant-provider-switch-hint");
            await waitFor(() => expect(hint.textContent).toContain("deepseek-v4-flash"));
            const statusText = () => hint.querySelector("[role='status']")?.textContent || "";
            const announced = statusText();
            expect(announced).toContain("will apply automatically");
            expect(announced).not.toContain("deepseek-v4-flash");
            fireEvent.change(screen.getByLabelText("Chat model"), { target: { value: "deepseek-coder" } });
            expect(statusText()).toBe(announced);
            expect(hint.textContent).toContain("deepseek-coder");
            expect(hint.textContent).not.toContain("deepseek-v4-flash");

            await advanceAutoSaveWindow();
            expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                assistant: expect.objectContaining({ provider_id: "coding", model: "deepseek-coder" }),
            }), "rev-1");
        } finally {
            vi.useRealTimers();
        }
    });

    it("hides the switch hint after the assistant draft matches the saved assignment again", async () => {
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" agentProviderSwitch={{ providerName: "DeepSeek", model: "deepseek-v4-flash", token: 14 }} />);
        await screen.findByTestId("assistant-provider-switch-hint");

        fireEvent.change(screen.getByLabelText("Chat provider"), { target: { value: "assistant" } });
        expect(screen.queryByTestId("assistant-provider-switch-hint")).toBeNull();

        fireEvent.change(screen.getByLabelText("Caption provider"), { target: { value: "coding" } });
        expect(screen.queryByTestId("assistant-provider-switch-hint")).toBeNull();
        // The draft is still unsaved: the quiet footer reports the auto-save.
        expect(document.querySelector(".llm-profile-footer__status")?.textContent).toBe("Changes save automatically");
    });

    it("does not show bot role rows on the LLM Config assignments panel", async () => {
        getState.mockResolvedValue({
            ...state,
            foreground: { model: "gpt-5", inherit_hub: true, provider_id: "assistant", provider_name: "OpenAI", configured: true },
        });
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("heading", { name: "Model assignments" });
        expect(screen.getByText("Chat Agent")).toBeTruthy();
        expect(screen.getByText("Coding Agent")).toBeTruthy();
        expect(screen.getByText("Caption model")).toBeTruthy();
        expect(screen.queryByRole("checkbox", { name: "Foreground follows Hub" })).toBeNull();
        expect(screen.queryByRole("checkbox", { name: "Background follows Hub" })).toBeNull();
        expect(screen.queryByRole("checkbox", { name: "Computer use follows Hub" })).toBeNull();
        expect(screen.queryByRole("checkbox", { name: "Grounding model not used" })).toBeNull();
        expect(screen.queryByTestId("bot-role-assignments")).toBeNull();
    });

    it("lets a later directory refresh replace a handoff that did not change the draft", async () => {
        const already = {
            ...state,
            profiles: {
                ...state.profiles,
                assistant: { provider_id: "coding", model: "deepseek-coder" },
            },
            assistant: { profile: "assistant", provider_id: "coding", provider_name: "DeepSeek", model: "deepseek-coder", health: "configured" },
        };
        const refreshed = {
            ...already,
            profiles: {
                ...already.profiles,
                assistant: { provider_id: "coding", model: "deepseek-chat" },
            },
            assistant: { ...already.assistant, model: "deepseek-chat" },
        };
        getState.mockResolvedValueOnce(already).mockResolvedValue(refreshed);
        const view = render(<LLMProfileAssignments lang="en" providerListRevision={0} agentProviderSwitch={{ providerName: "DeepSeek", model: "deepseek-coder", token: 9 }} />);

        await waitFor(() => expect((screen.getByLabelText("Chat model") as HTMLInputElement).value).toBe("deepseek-coder"));
        expect(screen.queryByTestId("assistant-provider-switch-hint")).toBeNull();
        // The handoff matches the saved assignment: nothing is dirty, so the
        // auto-save footer strip is not rendered at all.
        expect(document.querySelector(".llm-profile-footer")).toBeNull();

        view.rerender(<LLMProfileAssignments lang="en" providerListRevision={1} agentProviderSwitch={{ providerName: "DeepSeek", model: "deepseek-coder", token: 9 }} />);
        await waitFor(() => expect((screen.getByLabelText("Chat model") as HTMLInputElement).value).toBe("deepseek-chat"));
    });

    it("keeps the handoff draft when a profile reload started before the switch returns", async () => {
        let resolveReload: (value: unknown) => void = () => {};
        getState.mockResolvedValueOnce(state).mockImplementationOnce(() => new Promise(resolve => {
            resolveReload = resolve;
        }));
        let onProfiles: ((payload?: { changed?: string }) => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: (payload?: { changed?: string }) => void) => {
            if (name === "llm-profiles-changed") onProfiles = handler;
            return () => {};
        });
        const view = render(<LLMProfileAssignments lang="en" />);
        await screen.findByLabelText("Chat provider");

        act(() => { onProfiles?.({ changed: "profiles" }); });
        expect(await screen.findByText("Loading model assignments…")).toBeTruthy();
        view.rerender(<LLMProfileAssignments lang="en" agentProviderSwitch={{ providerName: "DeepSeek", model: "deepseek-v4-flash", token: 11 }} />);
        await act(async () => { resolveReload(state); });

        const model = await screen.findByLabelText("Chat model") as HTMLInputElement;
        await waitFor(() => expect(model.value).toBe("deepseek-v4-flash"));
        expect((screen.getByLabelText("Chat provider") as HTMLSelectElement).value).toBe("coding");
    });

    it("waits until the saved provider is in the assignment list before switching", async () => {
        getState
            .mockResolvedValueOnce({ ...state, providers: [state.providers[0]] })
            .mockResolvedValueOnce(state);
        const view = render(<LLMProfileAssignments lang="en" providerListRevision={0} agentProviderSwitch={{ providerName: "DeepSeek", token: 4 }} />);

        const provider = await screen.findByLabelText("Chat provider") as HTMLSelectElement;
        expect(provider.value).toBe("assistant");
        expect(screen.queryByTestId("assistant-provider-switch-hint")).toBeNull();

        view.rerender(<LLMProfileAssignments lang="en" providerListRevision={1} agentProviderSwitch={{ providerName: "DeepSeek", token: 4 }} />);
        await waitFor(() => expect(provider.value).toBe("coding"));
        expect(screen.getByTestId("assistant-provider-switch-hint").textContent).toContain("DeepSeek");
    });

    it("keeps the provider's saved model when its live catalog starts with default-model", async () => {
        fetchProfileModels.mockImplementation(async (providerID: string) => {
            if (providerID === "workbuddy") {
                return [{ id: "default-model" }, { id: "deepseek-v4.1-flash" }, { id: "gpt-5.4" }];
            }
            return [];
        });
        getState.mockResolvedValue({
            ...state,
            providers: [
                ...state.providers,
                {
                    id: "workbuddy",
                    name: "WorkBuddy",
                    model: "deepseek-v4.1-flash",
                    models: ["deepseek-v4.1-flash", "gpt-5.4"],
                    connection_test_passed: true,
                },
            ],
            profiles: {
                ...state.profiles,
                assistant: { provider_id: "workbuddy", model: "deepseek-v4.1-flash" },
            },
        });
        render(<LLMProfileAssignments lang="en" />);
        const provider = await screen.findByLabelText("Chat provider") as HTMLSelectElement;
        await waitFor(() => expect(fetchProfileModels).toHaveBeenCalledWith("workbuddy"));
        fireEvent.change(provider, { target: { value: "assistant" } });
        fireEvent.change(provider, { target: { value: "workbuddy" } });
        expect((screen.getByLabelText("Chat model") as HTMLInputElement).value).toBe("deepseek-v4.1-flash");
    });

    it("lists every model from the dropdown button and filters only after typing", async () => {
        getState.mockResolvedValue({
            ...state,
            providers: [{
                id: "assistant",
                name: "WorkBuddy",
                model: "default-model",
                models: ["default-model", "gpt-5.4", "glm-5.3"],
                supports_vision: true,
                connection_test_passed: true,
            }],
            profiles: {
                ...state.profiles,
                assistant: { provider_id: "assistant", model: "default-model" },
            },
        });
        render(<LLMProfileAssignments lang="en" />);

        const input = await screen.findByLabelText("Chat model") as HTMLInputElement;
        expect(input.value).toBe("default-model");
        const optionValues = () => Array.from(document.getElementById("assistant-profile-models")?.querySelectorAll("[data-value]") || []).map((node) => node.getAttribute("data-value"));
        const toggle = () => document.querySelector<HTMLButtonElement>('button[aria-controls="assistant-profile-models"]')!;
        fireEvent.click(toggle());
        fireEvent.change(input, { target: { value: "default-model" } });
        expect(optionValues()).toEqual(["default-model", "gpt-5.4", "glm-5.3"]);

        fireEvent.change(input, { target: { value: "glm" } });
        expect(optionValues()).toEqual(["glm-5.3"]);

        fireEvent.click(screen.getByRole("option", { name: "glm-5.3" }));
        expect(input.value).toBe("glm-5.3");
        expect(document.getElementById("assistant-profile-models")).toBeNull();

        fireEvent.click(toggle());
        expect(optionValues()).toEqual(["default-model", "gpt-5.4", "glm-5.3"]);
    });

    it("renders only the connection-tested providers returned by the assignment API", async () => {
        getState.mockResolvedValue({
            ...state,
            providers: [state.providers[0]],
        });
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("heading", { name: "Model assignments" });
        const options = Array.from((screen.getByLabelText("Chat provider") as HTMLSelectElement).options).map(option => option.text);
        expect(options).toEqual(["Select provider", "OpenAI"]);
        expect(screen.getByText("Providers that passed a connection test, plus the provider currently in use. Connections and credentials are managed separately.")).toBeTruthy();
    });

    it("explains how to make providers available when none have passed a test", async () => {
        getState.mockResolvedValue({ ...state, providers: [] });
        render(<LLMProfileAssignments lang="en" />);

        expect((await screen.findByText("No eligible providers yet. Test and save a provider in Provider management, or keep using the current chat provider.")).textContent).toBeTruthy();
    });

    it("refreshes the eligible provider directory after Provider management confirms a test without discarding a draft", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            getState
                .mockResolvedValueOnce({ ...state, providers: [state.providers[0]] })
                .mockResolvedValueOnce({ ...state, revision: "rev-after-test" })
                // The auto-save reloads the authoritative snapshot once more;
                // retain the new revision in this response so the test
                // exercises a complete successful save rather than falling
                // through to an empty mock.
                .mockResolvedValueOnce({ ...state, revision: "rev-after-test" });
            saveProfiles.mockResolvedValue(undefined);
            const view = render(<LLMProfileAssignments lang="en" providerListRevision={0} />);
            await settle();

            fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
            view.rerender(<LLMProfileAssignments lang="en" providerListRevision={1} />);
            await settle();
            expect(getState).toHaveBeenCalledTimes(2);
            expect(Array.from((screen.getByLabelText("Chat provider") as HTMLSelectElement).options).map(option => option.text))
                .toEqual(["Select provider", "OpenAI", "DeepSeek"]);
            expect((screen.getByLabelText("Review provider") as HTMLSelectElement).value).toBe("assistant");
            expect(saveProfiles).not.toHaveBeenCalled();

            await advanceAutoSaveWindow();
            expect(saveProfiles).toHaveBeenCalledWith(expect.anything(), "rev-after-test");
        } finally {
            vi.useRealTimers();
        }
    });

    it("keeps coding independent and sends the profile revision on save", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            getState.mockResolvedValue(state);
            saveProfiles.mockResolvedValue(undefined);
            render(<LLMProfileAssignments lang="en" />);
            await settle();

            fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
            await advanceAutoSaveWindow();

            expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                coding: expect.objectContaining({ provider_id: "assistant", model: "gpt-5", inherit_assistant: false }),
            }), "rev-1");
        } finally {
            vi.useRealTimers();
        }
    });

    it("hides coding selectors while coding follows the chat agent and keeps the saved review pin", async () => {
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" />);
        const follow = await screen.findByRole("checkbox", { name: "Follow Chat Agent" });
        expect((follow as HTMLInputElement).checked).toBe(true);
        // 编码 follows the chat agent; the saved 审查 pin stays independent.
        // The Skydive follow row renders the same effective line, so the
        // count is two (coding + skydive).
        expect(screen.queryByLabelText("Coding provider")).toBeNull();
        expect((screen.getByLabelText("Review provider") as HTMLSelectElement).value).toBe("coding");
        expect(screen.getAllByText("Effective now: OpenAI · gpt-5").length).toBe(2);
        fireEvent.change(screen.getByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        expect(screen.getAllByText("Effective after save: OpenAI · gpt-5-mini")[0]).toBeTruthy();
        fireEvent.click(follow);
        // Unchecking reveals selectors seeded from the pair that was effective.
        expect((screen.getByLabelText("Coding provider") as HTMLSelectElement).value).toBe("assistant");
        expect((screen.getByLabelText("Coding model") as HTMLInputElement).value).toBe("gpt-5-mini");
        fireEvent.click(follow);
        // Re-checking follows again without erasing the review pin.
        expect(screen.queryByLabelText("Coding provider")).toBeNull();
        expect((screen.getByLabelText("Review provider") as HTMLSelectElement).value).toBe("coding");
    });

    it("distinguishes the current inherited choice from an unsaved follow preview", async () => {
        getState.mockResolvedValue(followingState);
        render(<LLMProfileAssignments lang="en" />);

        expect(await screen.findAllByText("Effective now: OpenAI · gpt-5")).toBeTruthy();
        fireEvent.change(screen.getByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        expect(screen.getAllByText("Effective after save: OpenAI · gpt-5-mini")[0]).toBeTruthy();
    });

    it("tests the unsaved profile draft without persisting it", async () => {
        usePersistingPanelState(state);
        testProfile.mockResolvedValue({ profile: "coding", health: "unavailable", reason_code: "authentication_failed" });
        render(<LLMProfileAssignments lang="en" />);

        // The review pick persists itself via auto-save first; the probe below
        // must not be what writes it.
        fireEvent.change(await screen.findByLabelText("Review provider"), { target: { value: "assistant" } });
        await awaitAutoSaveWindow();
        expect(saveProfiles).toHaveBeenCalledTimes(1);
        fireEvent.click(screen.getAllByRole("button", { name: "Test connection" })[1]);

        await waitFor(() => expect(testProfile).toHaveBeenCalledWith("coding", "assistant", "gpt-5"));
        expect(saveProfiles).toHaveBeenCalledTimes(1);
        expect(screen.getByText("Unavailable")).toBeTruthy();
    });

    it("clears a stale connection result when its draft selection changes", async () => {
        getState.mockResolvedValue(state);
        testProfile.mockResolvedValue({ profile: "assistant", health: "configured" });
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.click((await screen.findAllByRole("button", { name: "Test connection" }))[0]);
        expect(await screen.findByText("Connected")).toBeTruthy();

        fireEvent.change(screen.getByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        expect(screen.queryByText("Connected")).toBeNull();
    });

    it("does not apply a late probe result after its draft has changed", async () => {
        let resolveProbe: ((value: unknown) => void) | undefined;
        getState.mockResolvedValue(state);
        testProfile.mockImplementation(() => new Promise(resolve => { resolveProbe = resolve; }));
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.click((await screen.findAllByRole("button", { name: "Test connection" }))[0]);
        fireEvent.change(screen.getByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        await act(async () => { resolveProbe?.({ profile: "assistant", health: "configured" }); });

        expect(screen.queryByText("Connected")).toBeNull();
    });

    it("leaves the loading state when the panel read itself refreshes providers", async () => {
        let resolveInitial: ((value: typeof state) => void) | undefined;
        let onProfilesChanged: ((payload?: { changed?: string }) => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: (payload?: { changed?: string }) => void) => {
            if (name === "llm-profiles-changed") onProfilesChanged = handler;
            return vi.fn();
        });
        getState
            .mockImplementationOnce(() => new Promise(resolve => { resolveInitial = resolve; }))
            .mockResolvedValueOnce(state);
        render(<LLMProfileAssignments lang="en" />);

        expect(screen.getByText("Loading model assignments…")).toBeTruthy();
        act(() => { onProfilesChanged?.({ changed: "hub-provider" }); });
        await act(async () => { await Promise.resolve(); });
        await act(async () => { resolveInitial?.(state); });

        expect(await screen.findByRole("heading", { name: "Model assignments" })).toBeTruthy();
        expect(screen.queryByText("Loading model assignments…")).toBeNull();
    });

    it("keeps the newest profile snapshot when overlapping reloads finish out of order", async () => {
        let resolveInitial: ((value: typeof state) => void) | undefined;
        let resolveRefresh: ((value: typeof state) => void) | undefined;
        let onProfilesChanged: (() => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: () => void) => {
            if (name === "llm-profiles-changed") onProfilesChanged = handler;
            return vi.fn();
        });
        getState
            .mockImplementationOnce(() => new Promise(resolve => { resolveInitial = resolve; }))
            .mockImplementationOnce(() => new Promise(resolve => { resolveRefresh = resolve; }))
            .mockResolvedValue({ ...state, revision: "rev-2" });
        render(<LLMProfileAssignments lang="en" />);

        act(() => { onProfilesChanged?.(); });
        await waitFor(() => expect(getState).toHaveBeenCalledTimes(2));
        await act(async () => { resolveRefresh?.({ ...state, revision: "rev-2" }); });
        expect(await screen.findByRole("heading", { name: "Model assignments" })).toBeTruthy();
        await act(async () => { resolveInitial?.({ ...state, revision: "rev-1", profiles: { ...state.profiles, assistant: { provider_id: "assistant", model: "stale-model" } } }); });

        fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
        await awaitAutoSaveWindow();
        await waitFor(() => expect(saveProfiles).toHaveBeenCalledWith(expect.anything(), "rev-2"));
    });

    it("keeps an unsaved draft when another entry changes profiles and offers a refresh", async () => {
        let onProfilesChanged: (() => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: () => void) => {
            if (name === "llm-profiles-changed") onProfilesChanged = handler;
            return vi.fn();
        });
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Review provider"), { target: { value: "assistant" } });
        act(() => { onProfilesChanged?.(); });

        expect(screen.getByText("Model assignments changed elsewhere. Refresh before saving.")).toBeTruthy();
        expect((screen.getByLabelText("Review provider") as HTMLSelectElement).value).toBe("assistant");
        fireEvent.click(screen.getByRole("button", { name: "Refresh draft" }));
        await waitFor(() => expect(getState).toHaveBeenCalledTimes(2));
        expect((screen.getByLabelText("Review provider") as HTMLSelectElement).value).toBe("coding");
    });

    it("updates provider maintenance events without treating them as assignment conflicts", async () => {
        let onProfilesChanged: ((payload?: { changed?: string }) => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: (payload?: { changed?: string }) => void) => {
            if (name === "llm-profiles-changed") onProfilesChanged = handler;
            return vi.fn();
        });
        getState
            .mockResolvedValueOnce({ ...state, providers: [state.providers[0]] })
            .mockResolvedValueOnce(state);
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Review provider"), { target: { value: "assistant" } });
        act(() => { onProfilesChanged?.({ changed: "providers" }); });

        await waitFor(() => expect(getState).toHaveBeenCalledTimes(2));
        expect(screen.queryByText("Model assignments changed elsewhere. Refresh before saving.")).toBeNull();
        expect((screen.getByLabelText("Review provider") as HTMLSelectElement).value).toBe("assistant");
        expect(Array.from((screen.getByLabelText("Chat provider") as HTMLSelectElement).options).map(option => option.text))
            .toEqual(["Select provider", "OpenAI", "DeepSeek"]);
    });

    it("coalesces the Test & Save callback and provider event into one refresh", async () => {
        let onProfilesChanged: ((payload?: { changed?: string }) => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: (payload?: { changed?: string }) => void) => {
            if (name === "llm-profiles-changed") onProfilesChanged = handler;
            return vi.fn();
        });
        getState
            .mockResolvedValueOnce({ ...state, providers: [state.providers[0]] })
            .mockResolvedValueOnce(state);
        const view = render(<LLMProfileAssignments lang="en" providerListRevision={0} />);

        await screen.findByRole("heading", { name: "Model assignments" });
        act(() => {
            view.rerender(<LLMProfileAssignments lang="en" providerListRevision={1} />);
            onProfilesChanged?.({ changed: "providers" });
        });

        await waitFor(() => expect(getState).toHaveBeenCalledTimes(2));
    });

    it("re-reads eligibility when another provider update arrives during a refresh", async () => {
        let onProfilesChanged: ((payload?: { changed?: string }) => void) | undefined;
        let resolveFirstRefresh: ((value: typeof state) => void) | undefined;
        let resolveSecondRefresh: ((value: typeof state) => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: (payload?: { changed?: string }) => void) => {
            if (name === "llm-profiles-changed") onProfilesChanged = handler;
            return vi.fn();
        });
        getState
            .mockResolvedValueOnce(state)
            .mockImplementationOnce(() => new Promise(resolve => { resolveFirstRefresh = resolve; }))
            .mockImplementationOnce(() => new Promise(resolve => { resolveSecondRefresh = resolve; }))
            .mockResolvedValue({ ...state, revision: "rev-3" });
        saveProfiles.mockResolvedValue(undefined);
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("heading", { name: "Model assignments" });
        act(() => { onProfilesChanged?.({ changed: "providers" }); });
        await waitFor(() => expect(getState).toHaveBeenCalledTimes(2));
        act(() => { onProfilesChanged?.({ changed: "providers" }); });
        expect(getState).toHaveBeenCalledTimes(2);

        await act(async () => { resolveFirstRefresh?.({ ...state, revision: "rev-2" }); });
        await waitFor(() => expect(getState).toHaveBeenCalledTimes(3));
        await act(async () => { resolveSecondRefresh?.({ ...state, revision: "rev-3" }); });

        fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
        await awaitAutoSaveWindow();
        await waitFor(() => expect(saveProfiles).toHaveBeenCalledWith(expect.anything(), "rev-3"));
    });

    it("keeps a provider maintenance refresh from replacing a later profile change", async () => {
        let onProfilesChanged: ((payload?: { changed?: string }) => void) | undefined;
        let resolveProfileRefresh: ((value: typeof state) => void) | undefined;
        eventsOn.mockImplementation((name: string, handler: (payload?: { changed?: string }) => void) => {
            if (name === "llm-profiles-changed") onProfilesChanged = handler;
            return vi.fn();
        });
        getState
            .mockResolvedValueOnce(state)
            .mockImplementationOnce(() => new Promise(resolve => { resolveProfileRefresh = resolve; }))
            .mockResolvedValue({ ...state, revision: "rev-2" });
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("heading", { name: "Model assignments" });
        act(() => { onProfilesChanged?.({ changed: "providers" }); });
        act(() => { onProfilesChanged?.({ changed: "profiles" }); });
        await waitFor(() => expect(getState).toHaveBeenCalledTimes(2));

        await act(async () => { resolveProfileRefresh?.({ ...state, revision: "rev-2" }); });

        fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
        await awaitAutoSaveWindow();
        await waitFor(() => expect(saveProfiles).toHaveBeenCalledWith(expect.anything(), "rev-2"));
    });

    it("saves an optional caption model independently of assistant and coding", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            getState.mockResolvedValue(state);
            saveProfiles.mockResolvedValue(undefined);
            render(<LLMProfileAssignments lang="en" />);
            await settle();

            fireEvent.change(screen.getByLabelText("Caption provider"), { target: { value: "assistant" } });
            await advanceAutoSaveWindow();

            expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                caption: expect.objectContaining({ provider_id: "assistant", model: "gpt-5" }),
                coding: expect.objectContaining({ provider_id: "coding" }),
            }), "rev-1");
        } finally {
            vi.useRealTimers();
        }
    });

    it("warns when the caption provider is not marked vision-capable", async () => {
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Caption provider"), { target: { value: "coding" } });
        expect(screen.getByText("This model was not marked vision-capable. Captioning unlabeled boxes needs a vision model.")).toBeTruthy();
    });

    it("warns when the caption model is not in the provider vision list", async () => {
        getState.mockResolvedValue({
            ...state,
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, vision_models: ["gpt-5"], connection_test_passed: true },
                { id: "coding", name: "DeepSeek", model: "deepseek-coder", models: ["deepseek-coder"], supports_vision: false, connection_test_passed: true },
            ],
        });
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("tab", { name: "Extensions" });
        openTab("Extensions");
        fireEvent.change(screen.getByLabelText("Caption provider"), { target: { value: "assistant" } });
        fireEvent.change(screen.getByLabelText("Caption model"), { target: { value: "gpt-5-mini" } });
        expect(screen.getByText("This model's image support has not been tested. Captioning unlabeled boxes needs a vision model.")).toBeTruthy();
        expect(screen.getAllByRole("button", { name: "Test connection and image support" }).length).toBeGreaterThan(0);
    });

    it("tests image support for an untested assigned model without saving the assignment", async () => {
        const base = {
            ...state,
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, vision_models: ["gpt-5"], vision_tested_models: ["gpt-5"], connection_test_passed: true },
                state.providers[1],
            ],
        };
        usePersistingPanelState(base);
        testProfile.mockResolvedValue({ profile: "assistant", health: "configured", supports_vision: true, vision_probe_status: "supported" });
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        expect(screen.getByText("Vision support: not tested")).toBeTruthy();
        // The model pick persists itself first; the probe below must not be
        // what writes the assignment.
        await awaitAutoSaveWindow();
        expect(saveProfiles).toHaveBeenCalledTimes(1);
        fireEvent.click(screen.getByRole("button", { name: "Test connection and image support" }));

        await waitFor(() => expect(testProfile).toHaveBeenCalledWith("assistant", "assistant", "gpt-5-mini"));
        expect(saveProfiles).toHaveBeenCalledTimes(1);
        expect(screen.getByText("Connected")).toBeTruthy();
        expect(screen.getByText("Vision support: enabled")).toBeTruthy();
        expect(screen.queryByText("Vision support: not tested")).toBeNull();
        expect(screen.queryByRole("button", { name: "Test connection and image support" })).toBeNull();
    });

    it("accepts Wails PascalCase vision fields from an assignment probe", async () => {
        usePersistingPanelState({
            ...state,
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, vision_models: ["gpt-5"], vision_tested_models: ["gpt-5"], connection_test_passed: true },
                state.providers[1],
            ],
        });
        testProfile.mockResolvedValue({ profile: "assistant", health: "configured", SupportsVision: true, VisionProbeStatus: "supported" });
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        await awaitAutoSaveWindow();
        fireEvent.click(screen.getByRole("button", { name: "Test connection and image support" }));

        expect(await screen.findByText("Vision support: enabled")).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Test connection and image support" })).toBeNull();
    });

    it("keeps image testing available when a vision result cannot be saved", async () => {
        usePersistingPanelState({
            ...state,
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, vision_models: ["gpt-5"], vision_tested_models: ["gpt-5"], connection_test_passed: true },
                state.providers[1],
            ],
        });
        testProfile.mockResolvedValue({
            profile: "assistant",
            health: "configured",
            supports_vision: true,
            vision_probe_status: "supported",
            vision_persist_failed: true,
        });
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        await awaitAutoSaveWindow();
        fireEvent.click(screen.getByRole("button", { name: "Test connection and image support" }));

        expect(await screen.findByText("The image-support result could not be saved. Test it again.")).toBeTruthy();
        expect(screen.getByRole("button", { name: "Test connection and image support" })).toBeTruthy();
        expect(screen.getByText("Vision support: not confirmed; please retry")).toBeTruthy();
        expect(screen.queryByText("Vision support: enabled")).toBeNull();
    });

    it("rewrites the assignment draft to the probed model ID", async () => {
        usePersistingPanelState({
            ...state,
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, vision_models: ["gpt-5"], vision_tested_models: ["gpt-5"], connection_test_passed: true },
                state.providers[1],
            ],
        });
        testProfile.mockResolvedValue({
            profile: "assistant",
            health: "configured",
            supports_vision: true,
            vision_probe_status: "supported",
            provider_id: "assistant",
            model: "canonical-mini",
        });
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        await awaitAutoSaveWindow();
        fireEvent.click(screen.getByRole("button", { name: "Test connection and image support" }));

        await waitFor(() => expect((screen.getByLabelText("Chat model") as HTMLInputElement).value).toBe("canonical-mini"));
        expect(screen.getByText("Vision support: enabled")).toBeTruthy();
    });

    it("records an unsupported assignment vision result without treating it as capable", async () => {
        usePersistingPanelState({
            ...state,
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, vision_models: ["gpt-5"], vision_tested_models: ["gpt-5"], connection_test_passed: true },
                state.providers[1],
            ],
        });
        testProfile.mockResolvedValue({ profile: "assistant", health: "configured", supports_vision: false, vision_probe_status: "unsupported" });
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        await awaitAutoSaveWindow();
        fireEvent.click(screen.getByRole("button", { name: "Test connection and image support" }));

        await waitFor(() => expect(screen.queryByRole("button", { name: "Test connection and image support" })).toBeNull());
        expect(screen.getAllByText("Vision support: disabled").length).toBeGreaterThan(0);
        fireEvent.change(screen.getByLabelText("Caption provider"), { target: { value: "assistant" } });
        fireEvent.change(screen.getByLabelText("Caption model"), { target: { value: "gpt-5-mini" } });
        expect(screen.getByText("This model was not marked vision-capable. Captioning unlabeled boxes needs a vision model.")).toBeTruthy();
    });

    it("does not keep a stale inconclusive vision result after the same model is confirmed", async () => {
        usePersistingPanelState({
            ...state,
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5", "gpt-5-mini"], supports_vision: true, vision_models: ["gpt-5"], vision_tested_models: ["gpt-5"], connection_test_passed: true },
                state.providers[1],
            ],
        });
        testProfile
            .mockResolvedValueOnce({ profile: "caption", health: "configured", vision_probe_status: "inconclusive" })
            .mockResolvedValueOnce({ profile: "assistant", health: "configured", supports_vision: true, vision_probe_status: "supported", model: "gpt-5-mini" });
        render(<LLMProfileAssignments lang="en" />);

        fireEvent.change(await screen.findByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
        await awaitAutoSaveWindow();
        fireEvent.change(screen.getByLabelText("Caption provider"), { target: { value: "assistant" } });
        fireEvent.change(screen.getByLabelText("Caption model"), { target: { value: "gpt-5-mini" } });
        // The caption edits arm their own auto-save; let it save and reload
        // before the probes run. Otherwise the post-save read can land between
        // the assistant probe click and its resolution, invalidate the probe
        // generation (discarding the supported result), and strand the
        // "Vision support: enabled" assertion below.
        await awaitAutoSaveWindow();
        const visionButtons = screen.getAllByRole("button", { name: "Test connection and image support" });
        fireEvent.click(visionButtons[visionButtons.length - 1]);
        expect(await screen.findByText("Vision support: not confirmed; please retry")).toBeTruthy();

        fireEvent.click(screen.getAllByRole("button", { name: "Test connection and image support" })[0]);
        await waitFor(() => expect(screen.queryByText("Vision support: not confirmed; please retry")).toBeNull());
        expect(screen.getAllByText("Vision support: enabled").length).toBeGreaterThan(0);
    });

    it("keeps MaClaw Official model names on auto/low/mid/high when the live catalog changes", async () => {
        fetchProfileModels.mockResolvedValue([
            { id: "DeepSeek-V4-Flash" },
            { id: "official-mid" },
            { id: "gpt-4o" },
        ]);
        getState.mockResolvedValue({
            ...state,
            providers: [
                { id: "hub", name: "MaClaw Official", model: "official-mid", models: ["DeepSeek-V4-Flash"], is_hub_service: true, connection_test_passed: true },
            ],
            profiles: {
                version: 1,
                assistant: { provider_id: "hub", model: "official-mid" },
                coding: { inherit_assistant: true },
            },
            assistant: { profile: "assistant", provider_id: "hub", provider_name: "MaClaw Official", model: "official-mid", health: "configured" },
            coding: { profile: "coding", inherit_assistant: true, provider_id: "hub", model: "official-mid", health: "configured" },
        });
        render(<LLMProfileAssignments lang="zh-Hans" />);

        const input = await screen.findByLabelText("会话 Agent 模型") as HTMLInputElement;
        expect(input.value).toBe("mid");
        await waitFor(() => expect(fetchProfileModels).toHaveBeenCalledWith("hub"));
        const toggle = document.querySelector<HTMLButtonElement>('button[aria-controls="assistant-profile-models"]');
        expect(toggle).toBeTruthy();
        fireEvent.click(toggle!);
        const optionValues = () => Array.from(document.getElementById("assistant-profile-models")?.querySelectorAll("[data-value]") || []).map((node) => node.getAttribute("data-value"));
        await waitFor(() => expect(optionValues()).toEqual(["auto", "low", "mid", "high"]));
        // Coding + the Skydive follow row: both show the assistant's alias.
        expect(screen.getAllByText(/MaClaw Official · mid/).length).toBe(3);
    });

    it("does not offer an image probe for Hub-managed models", async () => {
        getState.mockResolvedValue({
            ...state,
            providers: [
                { id: "hub", name: "MaClaw Official", model: "hub-model", models: ["hub-model"], is_hub_service: true, connection_test_passed: true },
            ],
            profiles: {
                version: 1,
                assistant: { provider_id: "hub", model: "hub-model" },
                coding: { inherit_assistant: true },
            },
            assistant: { profile: "assistant", provider_id: "hub", provider_name: "MaClaw Official", model: "hub-model", health: "configured" },
            coding: { profile: "coding", inherit_assistant: true, provider_id: "hub", model: "hub-model", health: "configured" },
        });
        render(<LLMProfileAssignments lang="en" />);

        await screen.findByRole("heading", { name: "Model assignments" });
        expect(screen.queryByRole("button", { name: "Test connection and image support" })).toBeNull();
        expect(screen.getAllByRole("button", { name: "Test connection" }).length).toBeGreaterThan(0);
        expect(screen.getAllByText("Vision support: not verified locally").length).toBeGreaterThan(0);
        expect(screen.queryByText("Vision support: not tested")).toBeNull();

        fireEvent.change(screen.getByLabelText("Caption provider"), { target: { value: "hub" } });
        expect(screen.getByText("Hub models are not image-tested here. Captioning unlabeled boxes needs a vision model.")).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Test connection and image support" })).toBeNull();
    });

    it("does not render bot role rows in model assignments", async () => {
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" section="roles" />);
        await screen.findByRole("heading", { name: "Model assignments" });
        expect(screen.queryByRole("checkbox", { name: "Foreground follows Hub" })).toBeNull();
        expect(screen.getByText("Chat Agent")).toBeTruthy();
    });

    describe("cloud rows", () => {
        // The local 审查 row and the cloud 审查 row now share the visible
        // "Same as coding" label, so band-scoped queries keep them apart.
        const cloudBand = (title: string) => {
            const section = screen.getByText(title, { selector: "strong" }).closest("section");
            if (!section) throw new Error(`missing ${title} band`);
            return within(section as HTMLElement);
        };
        // A Hub-service row exists only in the cloud fixtures: adding it to the
        // shared base state would change the provider option lists every other
        // test asserts on.
        const cloudState = {
            ...state,
            providers: [
                ...state.providers,
                { id: "hub", name: "WorkBuddy CN", model: "hy4flash-free", models: ["hy4flash-free"], is_hub_service: true, connection_test_passed: true },
            ],
        };
        const cloudCustom = {
            ...cloudState,
            profiles: {
                ...cloudState.profiles,
                cloud_chat: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false },
            },
        };
        const cloudFollowing = {
            ...cloudState,
            profiles: {
                ...cloudState.profiles,
                cloud_chat: { inherit_assistant: true },
            },
        };

        it("hides the cloud bands while the tenant switch is off", async () => {
            getState.mockResolvedValue(cloudCustom);
            render(<LLMProfileAssignments lang="en" />);
            await screen.findByRole("heading", { name: "Model assignments" });
            expect(screen.queryByText("Cloud chat", { selector: "strong" })).toBeNull();
            expect(screen.queryByText("Cloud coding", { selector: "strong" })).toBeNull();
            expect(screen.getAllByRole("checkbox", { name: "Follow Chat Agent" })).toHaveLength(1);
        });

        it("defaults never-configured cloud rows to follow without materializing them on save", async () => {
            vi.useFakeTimers({ shouldAdvanceTime: true });
            try {
                getState.mockResolvedValue(cloudState);
                saveProfiles.mockResolvedValue(undefined);
                render(<LLMProfileAssignments lang="en" showCloudAgent />);
                await settle();

                openTab("Cloud");
                expect(screen.getByText("Cloud chat", { selector: "strong" })).toBeTruthy();
                expect(screen.getByText("Cloud coding", { selector: "strong" })).toBeTruthy();
                // Absent from the snapshot = the follow state: every follow control
                // renders checked and the previews are already effective.
                expect((screen.getByRole("checkbox", { name: "Follow Chat Agent" }) as HTMLInputElement).checked).toBe(true);
                const codingBand = cloudBand("Cloud coding");
                expect((codingBand.getByRole("checkbox", { name: "Same as cloud chat" }) as HTMLInputElement).checked).toBe(true);
                expect((codingBand.getByRole("checkbox", { name: "Same as coding" }) as HTMLInputElement).checked).toBe(true);
                // 4 follow rows (local coding + three cloud kinds) plus the
                // Skydive follow row remain mounted across tabs.
                expect(screen.getAllByText("Effective now: OpenAI · gpt-5").length).toBe(5);
                expect(screen.queryByLabelText("Cloud chat provider")).toBeNull();
                expect(screen.queryByLabelText("Cloud coding provider")).toBeNull();
                expect(screen.queryByLabelText("Cloud coding review provider")).toBeNull();

                // An unrelated save must not materialize any cloud row as an
                // explicit pin.
                openTab("Core");
                fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
                await advanceAutoSaveWindow();
                expect(saveProfiles).toHaveBeenCalled();
                const payload = saveProfiles.mock.calls[0][0] as { cloud_chat?: unknown; cloud_coding_review?: unknown; cloud_coding_implement?: unknown };
                expect(payload.cloud_chat).toBeUndefined();
                expect(payload.cloud_coding_review).toBeUndefined();
                expect(payload.cloud_coding_implement).toBeUndefined();
            } finally {
                vi.useRealTimers();
            }
        });

        it("unchecking the chat row seeds the assistant and offers MaClaw official without Hub-service rows", async () => {
            getState.mockResolvedValue(cloudState);
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByRole("tab", { name: "Cloud" });
            openTab("Cloud");
            fireEvent.click(screen.getByRole("checkbox", { name: "Follow Chat Agent" }));
            const providerSelect = screen.getByLabelText("Cloud chat provider") as HTMLSelectElement;
            // Unchecked follow seeds from the assistant draft, like the coding row.
            expect(providerSelect.value).toBe("assistant");
            const optionTexts = Array.from(providerSelect.options).map(option => option.text);
            expect(optionTexts).toEqual(["MaClaw official", "OpenAI", "DeepSeek"]);
            expect((screen.getByLabelText("Cloud chat model") as HTMLInputElement).value).toBe("gpt-5");

            fireEvent.click(screen.getByRole("checkbox", { name: "Follow Chat Agent" }));
            expect(screen.queryByLabelText("Cloud chat provider")).toBeNull();
            // Re-checking returns to follow; against a never-saved row that is
            // already the effective default, so the preview is not pending.
            expect(screen.getAllByText("Effective now: OpenAI · gpt-5")[0]).toBeTruthy();
        });

        it("unchecking the cloud review row seeds the coding chain pair", async () => {
            getState.mockResolvedValue(cloudState);
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByRole("tab", { name: "Cloud" });
            openTab("Cloud");
            expect(screen.getByText("Cloud coding", { selector: "strong" })).toBeTruthy();
            fireEvent.click(cloudBand("Cloud coding").getByRole("checkbox", { name: "Same as coding" }));
            const providerSelect = screen.getByLabelText("Cloud coding review provider") as HTMLSelectElement;
            // 编码 follows the chat agent here, so the review seed is the coding
            // row's own pair (the assistant pair).
            expect(providerSelect.value).toBe("assistant");
            expect((screen.getByLabelText("Cloud coding review model") as HTMLInputElement).value).toBe("gpt-5");

            fireEvent.click(cloudBand("Cloud coding").getByRole("checkbox", { name: "Same as coding" }));
            expect(screen.queryByLabelText("Cloud coding review provider")).toBeNull();
        });

        it("unchecking the cloud coding row seeds the chat chain pair", async () => {
            getState.mockResolvedValue(cloudState);
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByRole("tab", { name: "Cloud" });
            openTab("Cloud");
            fireEvent.click(screen.getByRole("checkbox", { name: "Same as cloud chat" }));
            expect((screen.getByLabelText("Cloud coding provider") as HTMLSelectElement).value).toBe("assistant");
            expect((screen.getByLabelText("Cloud coding model") as HTMLInputElement).value).toBe("gpt-5");
        });

        it("leaves the official pin when the assistant itself is a Hub service", async () => {
            const hubAssistant = {
                ...cloudState,
                profiles: {
                    ...cloudState.profiles,
                    assistant: { provider_id: "hub", model: "hy4flash-free" },
                },
            };
            getState.mockResolvedValue(hubAssistant);
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByRole("tab", { name: "Cloud" });
            openTab("Cloud");
            fireEvent.click(screen.getByRole("checkbox", { name: "Follow Chat Agent" }));
            const providerSelect = screen.getByLabelText("Cloud chat provider") as HTMLSelectElement;
            // The assistant pick is filtered out of the cloud select, so the
            // uncheck falls back to the official pin instead of seeding it.
            expect(providerSelect.value).toBe("");
            expect(Array.from(providerSelect.options).map(option => option.text)).toEqual(["MaClaw official", "OpenAI", "DeepSeek"]);
            expect(screen.queryByText("已删除的服务商")).toBeNull();
        });

        it("keeps a saved custom cloud chat pick in its own selectors", async () => {
            getState.mockResolvedValue(cloudCustom);
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByRole("tab", { name: "Cloud" });
            openTab("Cloud");
            expect((screen.getByLabelText("Cloud chat provider") as HTMLSelectElement).value).toBe("coding");
            expect((screen.getByLabelText("Cloud chat model") as HTMLInputElement).value).toBe("deepseek-coder");
            // The follow checkbox stays unchecked for an explicit pick.
            expect((screen.getByRole("checkbox", { name: "Follow Chat Agent" }) as HTMLInputElement).checked).toBe(false);
        });

        it("saves an explicit cloud chat pick with the profile revision", async () => {
            vi.useFakeTimers({ shouldAdvanceTime: true });
            try {
                getState.mockResolvedValue(cloudState);
                saveProfiles.mockResolvedValue(undefined);
                render(<LLMProfileAssignments lang="en" showCloudAgent />);
                await settle();

                openTab("Cloud");
                fireEvent.click(screen.getByRole("checkbox", { name: "Follow Chat Agent" }));
                fireEvent.change(screen.getByLabelText("Cloud chat provider"), { target: { value: "coding" } });
                await advanceAutoSaveWindow();
                expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                    cloud_chat: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false },
                }), "rev-1");
            } finally {
                vi.useRealTimers();
            }
        });

        it("distinguishes the effective follow default from an unsaved flip", async () => {
            getState.mockResolvedValue(cloudFollowing);
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            expect(await screen.findAllByText("Effective now: OpenAI · gpt-5")).toBeTruthy();
            fireEvent.change(screen.getByLabelText("Chat model"), { target: { value: "gpt-5-mini" } });
            // The whole chain follows the assistant: the local coding row,
            // every cloud row, and the Skydive follow row preview flip with it.
            expect(screen.getAllByText("Effective after save: OpenAI · gpt-5-mini").length).toBe(5);
        });

        it("warns when cloud review and coding are the same model and switches review to a different one in one click", async () => {
            getState.mockResolvedValue(cloudState);
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByRole("tab", { name: "Cloud" });
            openTab("Cloud");
            expect(screen.getByText("Cloud coding", { selector: "strong" })).toBeTruthy();
            const band = cloudBand("Cloud coding");
            const hint = "Cloud review and coding use the same model: review cannot add an independent view.";
            expect(band.getByText(hint)).toBeTruthy();

            fireEvent.click(band.getByRole("button", { name: "Switch review model" }));

            // The review row stops following and lands on the next listed
            // model of the coding provider, so the hint clears.
            expect((screen.getByLabelText("Cloud coding review model") as HTMLInputElement).value).toBe("gpt-5-mini");
            expect((band.getByRole("checkbox", { name: "Same as coding" }) as HTMLInputElement).checked).toBe(false);
            expect(band.queryByText(hint)).toBeNull();
        });

        it("keeps the cloud same-model hint when a pinned review model differs only by case", async () => {
            getState.mockResolvedValue({
                ...cloudState,
                profiles: {
                    ...cloudState.profiles,
                    cloud_coding_implement: { provider_id: "assistant", model: "gpt-5", inherit_assistant: false },
                    cloud_coding_review: { provider_id: "assistant", model: "GPT-5", inherit_assistant: false },
                },
            });
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByText("Cloud coding", { selector: "strong" });
            const band = cloudBand("Cloud coding");
            expect(band.getByText("Cloud review and coding use the same model: review cannot add an independent view.")).toBeTruthy();
        });

        it("hides the cloud same-model hint when review pins a different model", async () => {
            getState.mockResolvedValue({
                ...cloudState,
                profiles: {
                    ...cloudState.profiles,
                    cloud_coding_implement: { provider_id: "assistant", model: "gpt-5", inherit_assistant: false },
                    cloud_coding_review: { provider_id: "assistant", model: "gpt-5-mini", inherit_assistant: false },
                },
            });
            render(<LLMProfileAssignments lang="en" showCloudAgent />);

            await screen.findByText("Cloud coding", { selector: "strong" });
            const band = cloudBand("Cloud coding");
            expect(band.queryByText("Cloud review and coding use the same model: review cannot add an independent view.")).toBeNull();
            expect(band.queryByRole("button", { name: "Switch review model" })).toBeNull();
        });
    });

    it("renders a migrated legacy coding pick as the primary 编码 model with review following it", async () => {
        // A review-first config reaches the panel already migrated: the old
        // 审查 pick moved into coding_implement and review follows it again.
        getState.mockResolvedValue({
            ...state,
            profiles: {
                ...state.profiles,
                version: 2,
                coding: { inherit_assistant: true },
                coding_implement: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false },
            },
        });
        render(<LLMProfileAssignments lang="en" />);

        const card = await screen.findByRole("region", { name: "Model assignments" });
        const codingFollow = screen.getByRole("checkbox", { name: "Follow Chat Agent" }) as HTMLInputElement;
        expect(codingFollow.checked).toBe(false);
        expect((screen.getByLabelText("Coding provider") as HTMLSelectElement).value).toBe("coding");
        expect((screen.getByLabelText("Coding model") as HTMLInputElement).value).toBe("deepseek-coder");
        const reviewFollow = screen.getByRole("checkbox", { name: "Same as coding" }) as HTMLInputElement;
        expect(reviewFollow.checked).toBe(true);
        expect(screen.queryByLabelText("Review provider")).toBeNull();
        expect(screen.getAllByText("Effective now: DeepSeek · deepseek-coder").length).toBe(1);
        expect(card.textContent).toContain("Review");
        expect(card.textContent).toContain("Coding");
        expect(document.querySelectorAll(".llm-config-card").length).toBe(1);
        expect(screen.getAllByText("Coding Agent").length).toBe(1);
    });

    it("stores a coding model only when it differs from the effective chat agent", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            getState.mockResolvedValue(state);
            saveProfiles.mockResolvedValue(undefined);
            render(<LLMProfileAssignments lang="en" />);
            await settle();

            fireEvent.click(screen.getByRole("checkbox", { name: "Follow Chat Agent" }));
            expect((screen.getByLabelText("Coding provider") as HTMLSelectElement).value).toBe("assistant");
            // Picking the pair the row already follows keeps it following.
            fireEvent.change(screen.getByLabelText("Coding model"), { target: { value: "gpt-5-mini" } });
            fireEvent.change(screen.getByLabelText("Coding model"), { target: { value: "gpt-5" } });
            expect((screen.getByRole("checkbox", { name: "Follow Chat Agent" }) as HTMLInputElement).checked).toBe(true);
            // The row ended up matching the chat agent again: nothing is dirty,
            // so no auto-save footer strip appears and nothing is written.
            expect(document.querySelector(".llm-profile-footer")).toBeNull();

            // A different pair is a real pin; review keeps its own pick.
            fireEvent.click(screen.getByRole("checkbox", { name: "Follow Chat Agent" }));
            fireEvent.change(screen.getByLabelText("Coding provider"), { target: { value: "coding" } });
            await advanceAutoSaveWindow();
            expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                coding: expect.objectContaining({ provider_id: "coding", model: "deepseek-coder", inherit_assistant: false }),
                coding_implement: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false },
            }), "rev-1");
        } finally {
            vi.useRealTimers();
        }
    });

    it("matches backend vision-model rules for caption warnings", () => {
        expect(captionModelMissingVision({ id: "p", name: "P", supports_vision: true, model: "gpt-5" }, "gpt-5")).toBe(false);
        expect(captionModelMissingVision({ id: "p", name: "P", supports_vision: true, model: "" }, "llava")).toBe(true);
        expect(captionModelMissingVision({ id: "p", name: "P", supports_vision: true, vision_models: ["llava"] }, "LLAVA")).toBe(false);
        expect(captionModelMissingVision({ id: "p", name: "P", supports_vision: false }, "deepseek-coder")).toBe(true);
        expect(modelVisionStatus({ id: "p", name: "P", supports_vision: true, vision_models: ["gpt-5"], vision_tested_models: ["gpt-5"], connection_test_passed: true, model: "gpt-5" }, "gpt-5-mini")).toBe("untested");
        expect(modelVisionStatus({ id: "p", name: "P", supports_vision: false, vision_tested_models: ["text-only"], connection_test_passed: true, model: "gpt-5" }, "text-only")).toBe("unsupported");
        expect(modelVisionStatus({ id: "hub", name: "Hub", is_hub_service: true, connection_test_passed: true, model: "hub-model" }, "hub-model")).toBe("untested");
    });

    describe("manual model-catalog refresh", () => {
        const optionValues = (id: string) => Array.from(document.getElementById(id)?.querySelectorAll("[data-value]") || []).map((node) => node.getAttribute("data-value"));
        const openList = (id: string) => {
            const toggle = document.querySelector<HTMLButtonElement>(`button[aria-controls="${id}"]`);
            expect(toggle).toBeTruthy();
            if (toggle?.getAttribute("aria-expanded") !== "true") fireEvent.click(toggle!);
        };
        const assistantBand = () => screen.getByText("Chat Agent").closest("section") as HTMLElement;
        const refreshButton = () => within(assistantBand()).getByRole("button", { name: "Refresh model list" });

        it("re-fetches the selected provider's live catalog and merges it into the model list", async () => {
            // The mount hydration serves nothing; only the manual refresh does.
            let manualArmed = false;
            fetchProfileModels.mockImplementation(async (providerID: string) => {
                if (providerID !== "assistant") return [];
                return manualArmed ? [{ id: "gpt-5-nano-refreshed" }] : [];
            });
            getState.mockResolvedValue(state);
            render(<LLMProfileAssignments lang="en" />);

            await screen.findByRole("heading", { name: "Model assignments" });
            await waitFor(() => expect(fetchProfileModels).toHaveBeenCalledWith("assistant"));
            openList("assistant-profile-models");
            expect(optionValues("assistant-profile-models")).not.toContain("gpt-5-nano-refreshed");

            manualArmed = true;
            fireEvent.click(refreshButton());
            await waitFor(() => expect(optionValues("assistant-profile-models")).toContain("gpt-5-nano-refreshed"));
            // A successful refresh leaves no one-line status behind.
            expect(document.querySelector(".llm-profile-catalog-status")).toBeNull();
        });

        it("reports the failure and keeps the previous list when refresh errors", async () => {
            let failRefresh = false;
            fetchProfileModels.mockImplementation(async (providerID: string) => {
                if (providerID !== "assistant") return [];
                if (failRefresh) throw new Error("endpoint down");
                return [{ id: "gpt-5-nano" }];
            });
            getState.mockResolvedValue(state);
            render(<LLMProfileAssignments lang="en" />);

            await screen.findByRole("heading", { name: "Model assignments" });
            await waitFor(() => expect(fetchProfileModels).toHaveBeenCalledWith("assistant"));

            failRefresh = true;
            fireEvent.click(refreshButton());
            const alert = await screen.findByRole("alert");
            expect(alert.textContent).toContain("Refresh failed:");
            expect(alert.textContent).toContain("endpoint down");
            // The persisted catalog stays selectable after a failed refresh.
            openList("assistant-profile-models");
            expect(optionValues("assistant-profile-models")).toContain("gpt-5-nano");
        });

        it("redacts secret-shaped fragments from the refresh failure message", async () => {
            let failRefresh = false;
            fetchProfileModels.mockImplementation(async (providerID: string) => {
                if (providerID !== "assistant") return [];
                if (failRefresh) throw new Error('server returned HTTP 500: invalid api_key=sk-secret123456');
                return [{ id: "gpt-5-nano" }];
            });
            getState.mockResolvedValue(state);
            render(<LLMProfileAssignments lang="en" />);

            await screen.findByRole("heading", { name: "Model assignments" });
            await waitFor(() => expect(fetchProfileModels).toHaveBeenCalledWith("assistant"));

            failRefresh = true;
            fireEvent.click(refreshButton());
            const alert = await screen.findByRole("alert");
            expect(alert.textContent).toContain("Refresh failed:");
            expect(alert.textContent).toContain("[redacted]");
            expect(alert.textContent).not.toContain("sk-secret123456");
        });

        it("says the list is unchanged when the provider returns no models", async () => {
            let armEmpty = false;
            fetchProfileModels.mockImplementation(async (providerID: string) => {
                if (providerID !== "assistant") return [];
                return armEmpty ? [] : [{ id: "gpt-5-nano" }];
            });
            getState.mockResolvedValue(state);
            render(<LLMProfileAssignments lang="en" />);

            await screen.findByRole("heading", { name: "Model assignments" });
            await waitFor(() => expect(fetchProfileModels).toHaveBeenCalledWith("assistant"));

            armEmpty = true;
            fireEvent.click(refreshButton());
            await screen.findByText("The provider returned no models; the list is unchanged.");
            // An empty result does not wipe the catalog the hydration fetched.
            openList("assistant-profile-models");
            expect(optionValues("assistant-profile-models")).toContain("gpt-5-nano");
        });

        it("hides the refresh button for hub service providers and unset providers", async () => {
            const hubState = {
                ...state,
                providers: [{ id: "hub", name: "MaClaw official", is_hub_service: true, connection_test_passed: true }],
                profiles: {
                    ...state.profiles,
                    assistant: { provider_id: "hub", model: "auto" },
                    coding: { inherit_assistant: true },
                },
            };
            fetchProfileModels.mockResolvedValue([]);
            getState.mockResolvedValue(hubState);
            render(<LLMProfileAssignments lang="en" />);

            await screen.findByRole("heading", { name: "Model assignments" });
            // MaClaw Official's aliases are fixed; no live catalog to refresh.
            expect(screen.queryByRole("button", { name: "Refresh model list" })).toBeNull();

            // Unsetting the chat provider removes the button with the catalog target.
            fireEvent.change(screen.getByLabelText("Chat provider"), { target: { value: "" } });
            expect(screen.queryByRole("button", { name: "Refresh model list" })).toBeNull();
        });
    });

    describe("Skydive row", () => {
        it("renders the row following the chat agent and omits an untouched row from saves", async () => {
            vi.useFakeTimers({ shouldAdvanceTime: true });
            try {
                getState.mockResolvedValue(state);
                saveProfiles.mockResolvedValue(undefined);
                render(<LLMProfileAssignments lang="en" />);
                await settle();

                openTab("Extensions");
                const band = screen.getByTestId("skydive-model-assignment");
                expect((within(band).getByRole("checkbox") as HTMLInputElement).checked).toBe(true);
                expect(within(band).getByText("Effective now: OpenAI · gpt-5")).toBeTruthy();

                // Editing another row auto-saves without materializing the
                // untouched follow row.
                openTab("Core");
                fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
                await advanceAutoSaveWindow();

                const payload = saveProfiles.mock.calls[0][0] as { skydive?: unknown };
                expect(payload.skydive).toBeUndefined();
            } finally { vi.useRealTimers(); }
        });

        it("pins the row from the chat pair when follow is unchecked", async () => {
            vi.useFakeTimers({ shouldAdvanceTime: true });
            try {
                getState.mockResolvedValue(state);
                saveProfiles.mockResolvedValue(undefined);
                render(<LLMProfileAssignments lang="en" />);
                await settle();

                openTab("Extensions");
                const band = screen.getByTestId("skydive-model-assignment");
                fireEvent.click(within(band).getByRole("checkbox"));
                await advanceAutoSaveWindow();

                expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                    skydive: { provider_id: "assistant", model: "gpt-5", inherit_assistant: false },
                }), "rev-1");
            } finally { vi.useRealTimers(); }
        });

        it("renders a pinned row with its own selectors and collapses re-checked follow", async () => {
            vi.useFakeTimers({ shouldAdvanceTime: true });
            try {
                getState.mockResolvedValue({
                    ...state,
                    profiles: { ...state.profiles, skydive: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false } },
                });
                saveProfiles.mockResolvedValue(undefined);
                render(<LLMProfileAssignments lang="en" />);
                await settle();

                openTab("Extensions");
                const band = screen.getByTestId("skydive-model-assignment");
                expect((within(band).getByRole("checkbox") as HTMLInputElement).checked).toBe(false);
                expect(within(band).getByLabelText("Skydive provider")).toBeTruthy();
                expect(within(band).getByLabelText("Skydive model")).toBeTruthy();

                fireEvent.click(within(band).getByRole("checkbox"));
                await advanceAutoSaveWindow();
                expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                    skydive: { inherit_assistant: true },
                }), "rev-1");
            } finally { vi.useRealTimers(); }
        });
    });

    describe("MBot model row", () => {
        const state = {
            providers: [
                { id: "assistant", name: "OpenAI", model: "gpt-5", models: ["gpt-5"], connection_test_passed: true },
                { id: "coding", name: "DeepSeek", model: "deepseek-coder", models: ["deepseek-coder"], connection_test_passed: true },
            ],
            profiles: {
                version: 2,
                assistant: { provider_id: "assistant", model: "gpt-5" },
                coding: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false },
                caption: {},
            },
            assistant: { provider_id: "assistant", provider_name: "OpenAI", model: "gpt-5" },
            coding: { provider_id: "assistant", provider_name: "OpenAI", model: "gpt-5", inherit_assistant: true },
            revision: "rev-1",
        };

        it("is hidden when showMBot is false", async () => {
            getState.mockResolvedValue(state);
            render(<LLMProfileAssignments lang="en" />);
            await settle();
            expect(screen.queryByTestId("mbot-model-assignment")).toBeNull();
        });

        it("follows the local chat agent by default without materializing a row on save", async () => {
            vi.useFakeTimers({ shouldAdvanceTime: true });
            try {
                getState.mockResolvedValue(state);
                saveProfiles.mockResolvedValue(undefined);
                render(<LLMProfileAssignments lang="en" showMBot />);
                await settle();

                openTab("Extensions");
                const band = screen.getByTestId("mbot-model-assignment");
                expect((within(band).getByRole("checkbox") as HTMLInputElement).checked).toBe(true);
                expect(within(band).getByText("Effective now: OpenAI · gpt-5")).toBeTruthy();

                openTab("Core");
                fireEvent.change(screen.getByLabelText("Review provider"), { target: { value: "assistant" } });
                await advanceAutoSaveWindow();

                const payload = saveProfiles.mock.calls[0][0] as { mbot?: unknown };
                expect(payload.mbot).toBeUndefined();
            } finally { vi.useRealTimers(); }
        });

        it("pins the row when follow is unchecked and collapses it back on re-check", async () => {
            vi.useFakeTimers({ shouldAdvanceTime: true });
            try {
                getState.mockResolvedValue({
                    ...state,
                    profiles: { ...state.profiles, mbot: { provider_id: "coding", model: "deepseek-coder", inherit_assistant: false } },
                });
                saveProfiles.mockResolvedValue(undefined);
                render(<LLMProfileAssignments lang="en" showMBot />);
                await settle();

                openTab("Extensions");
                const band = screen.getByTestId("mbot-model-assignment");
                expect((within(band).getByRole("checkbox") as HTMLInputElement).checked).toBe(false);
                expect(within(band).getByLabelText("MBot provider")).toBeTruthy();
                expect(within(band).getByLabelText("MBot model")).toBeTruthy();

                fireEvent.click(within(band).getByRole("checkbox"));
                await advanceAutoSaveWindow();
                expect(saveProfiles).toHaveBeenCalledWith(expect.objectContaining({
                    mbot: { inherit_assistant: true },
                }), "rev-1");
            } finally { vi.useRealTimers(); }
        });
    });

    it("groups assignment modules into horizontal tabs with keyboard navigation", async () => {
        getState.mockResolvedValue(state);
        render(<LLMProfileAssignments lang="en" showCloudAgent />);

        const coreTab = await screen.findByRole("tab", { name: "Core" });
        const extTab = screen.getByRole("tab", { name: "Extensions" });
        const bubaoTab = screen.getByRole("tab", { name: "Bubao" });
        const cloudTab = screen.getByRole("tab", { name: "Cloud" });
        expect(coreTab.getAttribute("aria-selected")).toBe("true");
        expect(extTab.getAttribute("aria-selected")).toBe("false");
        expect(bubaoTab.getAttribute("aria-selected")).toBe("false");
        expect(cloudTab.getAttribute("aria-selected")).toBe("false");

        fireEvent.keyDown(coreTab, { key: "ArrowRight" });
        expect(extTab.getAttribute("aria-selected")).toBe("true");
        expect(screen.getByTestId("skydive-model-assignment").closest("[role='tabpanel']")?.hasAttribute("hidden")).toBe(false);

        fireEvent.keyDown(extTab, { key: "ArrowLeft" });
        expect(coreTab.getAttribute("aria-selected")).toBe("true");

        fireEvent.keyDown(coreTab, { key: "End" });
        expect(cloudTab.getAttribute("aria-selected")).toBe("true");

        fireEvent.keyDown(cloudTab, { key: "Home" });
        expect(coreTab.getAttribute("aria-selected")).toBe("true");
    });

    it("switches back to the Core tab when applying an agentProviderSwitch from another tab", async () => {
        getState.mockResolvedValue(state);
        const { rerender } = render(<LLMProfileAssignments lang="en" showCloudAgent />);

        await screen.findByRole("tab", { name: "Extensions" });
        openTab("Extensions");
        expect(screen.getByRole("tab", { name: "Extensions" }).getAttribute("aria-selected")).toBe("true");

        rerender(
            <LLMProfileAssignments
                lang="en"
                showCloudAgent
                agentProviderSwitch={{ token: 1, providerName: "DeepSeek", model: "deepseek-coder" }}
            />,
        );

        await waitFor(() => {
            expect(screen.getByRole("tab", { name: "Core" }).getAttribute("aria-selected")).toBe("true");
        });
    });
});
