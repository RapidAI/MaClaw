import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
    MCPServerCapabilitiesPanel,
    expandURITemplate,
    extractURITemplateVars,
} from "../MCPServerCapabilitiesPanel";

const mockListMCPResources = vi.fn();
const mockReadMCPResource = vi.fn();
const mockListMCPPrompts = vi.fn();
const mockGetMCPPrompt = vi.fn();

vi.mock("../../../../wailsjs/go/main/App", () => ({
    ListMCPResources: (...args: unknown[]) => mockListMCPResources(...args),
    ReadMCPResource: (...args: unknown[]) => mockReadMCPResource(...args),
    ListMCPPrompts: (...args: unknown[]) => mockListMCPPrompts(...args),
    GetMCPPrompt: (...args: unknown[]) => mockGetMCPPrompt(...args),
}));

describe("URI template helpers", () => {
    it("extracts variables and expands RFC 6570 simple placeholders", () => {
        expect(extractURITemplateVars("maclaw://task/artifact?project_path={project_path}&path={path}")).toEqual([
            "project_path",
            "path",
        ]);
        expect(
            expandURITemplate("maclaw://task/artifact?project_path={project_path}&path={path}", {
                project_path: "D:\\work\\demo",
                path: "src/main.go",
            }),
        ).toBe("maclaw://task/artifact?project_path=D%3A%5Cwork%5Cdemo&path=src%2Fmain.go");
    });

    it("expands missing variables to empty string per RFC 6570", () => {
        expect(expandURITemplate("file:///{dir}/{name}", { dir: "docs" })).toBe("file:///docs/");
    });
});

describe("MCPServerCapabilitiesPanel", () => {
    beforeEach(() => {
        vi.clearAllMocks();
    });

    it("renders Tools, Resources, and Prompts tabs and loads resources/prompts lazily", async () => {
        mockListMCPResources.mockResolvedValue({
            resources: [
                {
                    uri: "maclaw://tasks",
                    name: "Recent Tasks",
                    description: "List of recent tasks",
                    mime_type: "application/json",
                },
            ],
            resource_templates: [
                {
                    uri_template: "maclaw://task?project_path={project_path}",
                    name: "Task Detail",
                    description: "Single task detail",
                },
            ],
        });
        mockReadMCPResource.mockResolvedValue({
            server_id: "srv-1",
            uri: "maclaw://tasks",
            text: '[{"id":"t1"}]',
            contents: [{ uri: "maclaw://tasks", mime_type: "application/json", text: '[{"id":"t1"}]' }],
        });
        mockListMCPPrompts.mockResolvedValue([
            {
                name: "review_code",
                description: "Review code changes",
                arguments: [{ name: "target", description: "File or PR", required: true }],
            },
        ]);
        mockGetMCPPrompt.mockResolvedValue({
            server_id: "srv-1",
            name: "review_code",
            description: "Review prompt",
            text: "Please review main.go",
            messages: [{ role: "user", text: "Please review main.go" }],
        });

        render(
            <MCPServerCapabilitiesPanel
                serverId="srv-1"
                serverName="Test Server"
                preloadedTools={[{ name: "search_docs", description: "Search documentation", input_schema: {} }]}
                toolsLoading={false}
                translate={(k) => k}
            />,
        );

        // Tools tab is active by default
        expect(screen.getByText("search_docs")).toBeTruthy();

        // Switch to Resources tab
        fireEvent.click(screen.getByRole("tab", { name: /Resources/i }));
        await waitFor(() => expect(mockListMCPResources).toHaveBeenCalledWith("srv-1"));
        expect(await screen.findByText("Recent Tasks")).toBeTruthy();
        expect(screen.getByText("Task Detail")).toBeTruthy();

        // Preview static resource
        fireEvent.click(screen.getByRole("button", { name: /Preview/i }));
        await waitFor(() => expect(mockReadMCPResource).toHaveBeenCalledWith("srv-1", "maclaw://tasks"));
        expect(await screen.findByText('[{"id":"t1"}]')).toBeTruthy();

        // Switch to Prompts tab
        fireEvent.click(screen.getByRole("tab", { name: /Prompts/i }));
        await waitFor(() => expect(mockListMCPPrompts).toHaveBeenCalledWith("srv-1"));
        expect(await screen.findByText("review_code")).toBeTruthy();

        // Expand prompt test form and submit
        fireEvent.click(screen.getByRole("button", { name: /Test/i }));
        const input = screen.getByRole("textbox");
        fireEvent.change(input, { target: { value: "main.go" } });
        fireEvent.click(screen.getByRole("button", { name: /Expand/i }));
        await waitFor(() =>
            expect(mockGetMCPPrompt).toHaveBeenCalledWith("srv-1", "review_code", { target: "main.go" }),
        );
        expect(await screen.findByText("Please review main.go")).toBeTruthy();
    });
});
