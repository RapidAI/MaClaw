import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { MCPResourcePickerModal } from "../MCPResourcePickerModal";
import { MCPPromptPickerModal } from "../MCPPromptPickerModal";
import type { Theme } from "../aiAssistantPanelTheme";

const mockListAllMCPResources = vi.fn();
const mockReadMCPResource = vi.fn();
const mockListAllMCPPrompts = vi.fn();
const mockGetMCPPrompt = vi.fn();

vi.mock("../../../../wailsjs/go/main/App", () => ({
    ListAllMCPResources: (...args: unknown[]) => mockListAllMCPResources(...args),
    ReadMCPResource: (...args: unknown[]) => mockReadMCPResource(...args),
    ListAllMCPPrompts: (...args: unknown[]) => mockListAllMCPPrompts(...args),
    GetMCPPrompt: (...args: unknown[]) => mockGetMCPPrompt(...args),
}));

const theme = {
    text: "#111",
    textMuted: "#666",
    btnColor: "#2f5f98",
    fieldBg: "#fff",
    fieldBorder: "#ddd",
    inputBarBg: "#f8fafc",
    inputBarBorder: "#e2e8f0",
    bg: "#fff",
    codeBlockBg: "#f1f5f9",
    errorText: "#b91c1c",
    errorBg: "#fee2e2",
} as Theme;

describe("MCPResourcePickerModal", () => {
    beforeEach(() => {
        vi.clearAllMocks();
    });

    it("loads resources, previews content, and attaches a selected resource", async () => {
        mockListAllMCPResources.mockResolvedValue([
            {
                server_id: "local-1",
                server_name: "Docs Server",
                source: "local",
                resources: [
                    { uri: "docs://guide", name: "User Guide", description: "Main guide", mime_type: "text/markdown" },
                ],
                resource_templates: [],
            },
        ]);
        mockReadMCPResource.mockResolvedValue({
            server_id: "local-1",
            uri: "docs://guide",
            text: "# Hello",
            contents: [{ uri: "docs://guide", mime_type: "text/markdown", text: "# Hello" }],
        });

        const onSelect = vi.fn();
        const onClose = vi.fn();
        render(
            <MCPResourcePickerModal
                open={true}
                lang="zh-Hans"
                theme={theme}
                themeMode="light"
                onClose={onClose}
                onSelect={onSelect}
            />,
        );

        expect(await screen.findByText("User Guide")).toBeTruthy();

        fireEvent.click(screen.getByRole("button", { name: "预览" }));
        await waitFor(() => expect(mockReadMCPResource).toHaveBeenCalledWith("local-1", "docs://guide"));
        expect(await screen.findByText("# Hello")).toBeTruthy();

        fireEvent.click(screen.getByTestId("mcp-attach-resource-docs://guide"));
        expect(onSelect).toHaveBeenCalledWith({
            server_id: "local-1",
            server_name: "Docs Server",
            uri: "docs://guide",
            name: "User Guide",
            mime_type: "text/markdown",
        });
        expect(onClose).toHaveBeenCalled();
    });
});

describe("MCPPromptPickerModal", () => {
    beforeEach(() => {
        vi.clearAllMocks();
    });

    it("fills prompt arguments, expands prompt text, and collects embedded resources", async () => {
        mockListAllMCPPrompts.mockResolvedValue([
            {
                server_id: "remote-1",
                server_name: "Code Review",
                source: "remote",
                prompts: [
                    {
                        name: "review_pr",
                        description: "Review a pull request",
                        arguments: [{ name: "pr", description: "PR number", required: true }],
                    },
                ],
            },
        ]);
        mockGetMCPPrompt.mockResolvedValue({
            server_id: "remote-1",
            name: "review_pr",
            text: "Review PR #42",
            messages: [
                { role: "user", text: "Review PR #42" },
                {
                    role: "user",
                    embedded_resource: { uri: "gh://pr/42/diff", mime_type: "text/plain" },
                },
            ],
        });

        const onApplyPrompt = vi.fn();
        const onClose = vi.fn();
        render(
            <MCPPromptPickerModal
                open={true}
                lang="zh-Hans"
                theme={theme}
                themeMode="light"
                onClose={onClose}
                onApplyPrompt={onApplyPrompt}
            />,
        );

        expect(await screen.findByText("review_pr")).toBeTruthy();
        fireEvent.click(screen.getByTestId("mcp-prompt-item-review_pr"));

        const argInput = screen.getByTestId("mcp-prompt-arg-pr");
        fireEvent.change(argInput, { target: { value: "42" } });
        fireEvent.click(screen.getByTestId("mcp-prompt-insert-submit"));

        await waitFor(() =>
            expect(mockGetMCPPrompt).toHaveBeenCalledWith("remote-1", "review_pr", { pr: "42" }),
        );
        expect(onApplyPrompt).toHaveBeenCalledWith("Review PR #42", [
            { server_id: "remote-1", server_name: "Code Review", uri: "gh://pr/42/diff", name: "gh://pr/42/diff", mime_type: "text/plain" },
        ]);
        expect(onClose).toHaveBeenCalled();
    });
});
