import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
    ACPProviderDiscoveryPicker,
    buildACPProviderFromCandidate,
    LLMConfigACPFields,
} from "../LLMConfigACPFields";
import { isACPProvider, type LLMProvider } from "../LLMConfigPanelShared";
import { isProviderShareExcluded } from "../TokenBankShareChipButton";

const { mockDiscover, mockFetchModels } = vi.hoisted(() => ({
    mockDiscover: vi.fn(),
    mockFetchModels: vi.fn(),
}));

vi.mock("../../../../wailsjs/go/main/App", () => ({
    DiscoverLocalACPProviders: mockDiscover,
    FetchProviderModels: mockFetchModels,
}));

const t = (en: string, zhHans: string) => zhHans || en;

describe("LLMConfigACPFields", () => {
    beforeEach(() => {
        mockDiscover.mockReset();
        mockFetchModels.mockReset();
    });

    it("detects ACP providers and excludes them from Token Bank sharing", () => {
        expect(isACPProvider({ protocol: "acp", url: "https://example.com" })).toBe(true);
        expect(isACPProvider({ protocol: "", url: "acp://antigravity" })).toBe(true);
        expect(isACPProvider({ protocol: "openai", url: "https://api.openai.com/v1" })).toBe(false);
        expect(isProviderShareExcluded({ name: "Antigravity ACP", protocol: "acp", url: "acp://antigravity" })).toBe(true);
    });

    it("builds unique names and URLs when adding multiple ACP providers from the same target", () => {
        const candidate = {
            id: "antigravity",
            name: "Antigravity (agy acp)",
            url: "acp://antigravity",
            command: "C:\\agy\\agy.exe",
            args: ["acp"],
            available: true,
        };
        const first = buildACPProviderFromCandidate(candidate, []);
        expect(first.name).toBe("Antigravity (agy acp)");
        expect(first.url).toBe("acp://antigravity");
        expect(first.protocol).toBe("acp");
        expect(first.key).toBe("");
        expect(first.acp_command).toBe("C:\\agy\\agy.exe");

        const second = buildACPProviderFromCandidate(candidate, [first]);
        expect(second.name).toBe("Antigravity (agy acp) 2");
        expect(second.url).toBe("acp://antigravity-2");
    });

    it("discovers local ACP interfaces and allows adding multiple", async () => {
        mockDiscover.mockResolvedValue({
            ok: true,
            candidates: [
                {
                    id: "antigravity",
                    name: "Antigravity (agy acp)",
                    url: "acp://antigravity",
                    command: "C:\\agy\\agy.exe",
                    args: ["acp"],
                    available: true,
                },
                {
                    id: "gemini",
                    name: "Gemini CLI",
                    url: "acp://gemini",
                    command: "C:\\bin\\gemini.exe",
                    args: ["--experimental-acp"],
                    available: true,
                },
            ],
        });
        const added: LLMProvider[] = [];
        render(
            <ACPProviderDiscoveryPicker
                existingProviders={[]}
                onAdd={(p) => added.push(p)}
                t={t}
            />,
        );

        fireEvent.click(screen.getByTestId("add-local-acp-provider-btn"));
        await waitFor(() => {
            expect(screen.getByTestId("local-acp-candidate-antigravity")).toBeTruthy();
            expect(screen.getByTestId("local-acp-candidate-gemini")).toBeTruthy();
        });

        fireEvent.click(screen.getByTestId("local-acp-add-gemini"));
        expect(added).toHaveLength(1);
        expect(added[0].url).toBe("acp://gemini");
        expect(added[0].protocol).toBe("acp");
        expect(added[0].acp_args).toEqual(["--experimental-acp"]);
    });

    it("updates ACP fields and supports removal", () => {
        const onChange = vi.fn();
        const onRemove = vi.fn();
        render(
            <LLMConfigACPFields
                provider={{
                    name: "Gemini CLI",
                    url: "acp://gemini",
                    key: "",
                    model: "acp",
                    protocol: "acp",
                    acp_command: "C:\\bin\\gemini.exe",
                    acp_args: ["--experimental-acp"],
                }}
                onChange={onChange}
                onRemove={onRemove}
                t={t}
            />,
        );

        fireEvent.change(screen.getByDisplayValue("Gemini CLI"), { target: { value: "Gemini ACP Work" } });
        expect(onChange).toHaveBeenCalledWith({ name: "Gemini ACP Work" });

        // Trailing newline while typing multi-line args must be preserved in the textarea.
        const argsBox = screen.getByDisplayValue("--experimental-acp") as HTMLTextAreaElement;
        fireEvent.change(argsBox, { target: { value: "--experimental-acp\n" } });
        expect(argsBox.value).toBe("--experimental-acp\n");
        expect(onChange).toHaveBeenCalledWith({ acp_args: ["--experimental-acp"] });

        fireEvent.click(screen.getByTestId("llm-config-acp-remove-btn"));
        expect(onRemove).toHaveBeenCalledTimes(1);
    });

    it("fetches Pi models and allows choosing one from the dropdown", async () => {
        mockFetchModels.mockResolvedValue([
            { id: "google-ai-ultra/gemini-4-carbon", name: "google-ai-ultra/gemini-4-carbon" },
            { id: "xai/grok-4.7", name: "xai/grok-4.7" },
        ]);
        const onChange = vi.fn();
        render(
            <LLMConfigACPFields
                provider={{
                    name: "Pi CLI",
                    url: "acp://pi",
                    key: "",
                    model: "acp",
                    protocol: "acp",
                    acp_command: "C:\\npm\\pi.cmd",
                    acp_args: ["--mode", "rpc", "--no-tools", "--no-session"],
                }}
                onChange={onChange}
                onRemove={vi.fn()}
                t={t}
            />,
        );

        fireEvent.click(screen.getByTestId("llm-config-acp-fetch-models-btn"));
        await waitFor(() => {
            expect(onChange).toHaveBeenCalledWith({
                models: ["google-ai-ultra/gemini-4-carbon", "xai/grok-4.7"],
                model: "google-ai-ultra/gemini-4-carbon",
            });
        });
    });
});
