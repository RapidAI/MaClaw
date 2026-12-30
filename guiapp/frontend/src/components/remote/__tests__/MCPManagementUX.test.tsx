// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { MCPManagementPanel } from "../MCPManagementPanel";
import {
    CheckMCPServerHealth,
    GetHubCapability,
    GetHubMCPHubSecrets,
    GetHubMCPSecretBindings,
    GetHubMCPSecretRequirements,
    GetHubRecommendedCapabilities,
    GetLocalMCPServerStatuses,
    GetMCPServerTools,
    InstallHubCapability,
    ListHubCapabilities,
    ListLocalMCPServers,
    ListMCPServers,
    LoadConfig,
    ProbeMCPServers,
    RegisterLocalMCPServer,
    RequestHubCapabilityInstallIntent,
    SyncHubManagedCapabilities,
    SyncLocalMCPServers,
    UpdateLocalMCPServer,
} from "../../../../wailsjs/go/main/App";

vi.mock("../../../../wailsjs/go/main/App", () => ({
    CheckMCPServerHealth: vi.fn(),
    GetHubCapability: vi.fn(),
    GetHubMCPHubSecrets: vi.fn(),
    GetHubMCPSecretBindings: vi.fn(),
    GetHubMCPSecretRequirements: vi.fn(),
    GetHubRecommendedCapabilities: vi.fn(),
    GetLocalMCPServerStatuses: vi.fn(),
    GetMCPPrompt: vi.fn().mockResolvedValue({ server_id: "", name: "", messages: [], text: "" }),
    GetMCPServerTools: vi.fn(),
    InstallHubCapability: vi.fn(),
    ListHubCapabilities: vi.fn(),
    ListLocalMCPServers: vi.fn(),
    ListMCPPrompts: vi.fn().mockResolvedValue([]),
    ListMCPResources: vi.fn().mockResolvedValue({ server_id: "", resources: [], resource_templates: [] }),
    ListMCPServers: vi.fn(),
    ListMCPTools: vi.fn().mockResolvedValue([]),
    LoadConfig: vi.fn(),
    ProbeMCPServers: vi.fn(),
    ReadMCPResource: vi.fn().mockResolvedValue({ server_id: "", uri: "", contents: [], text: "" }),
    RegisterLocalMCPServer: vi.fn(),
    RegisterMCPServer: vi.fn(),
    RequestHubCapabilityInstallIntent: vi.fn(),
    RetryMCPRuntimeSync: vi.fn(),
    SaveHubMCPHubSecret: vi.fn(),
    SaveHubMCPSecretBinding: vi.fn(),
    SetLocalMCPAutoStart: vi.fn(),
    SyncHubManagedCapabilities: vi.fn(),
    SyncLocalMCPServers: vi.fn(),
    UnregisterLocalMCPServer: vi.fn(),
    UnregisterMCPServer: vi.fn(),
    UpdateLocalMCPServer: vi.fn(),
    UpdateMCPServer: vi.fn(),
}));

const translate = (key: string) => key;

describe("MCPManagementPanel UX workflows", () => {
    beforeEach(() => {
        vi.clearAllMocks();
        vi.mocked(ListMCPServers).mockResolvedValue([
            {
                id: "srv-healthy",
                name: "GitHub Cloud",
                endpoint_url: "https://mcp.github.example/v1",
                auth_type: "bearer",
                auth_configured: true,
                health_status: "healthy",
                fail_count: 0,
                last_check: "2026-12-18T10:00:00Z",
                source: "manual",
                created_at: "2026-12-01T00:00:00Z",
                updated_at: "2026-12-18T10:00:00Z",
            },
            {
                id: "srv-secret",
                name: "Jira Cloud",
                endpoint_url: "https://mcp.jira.example/sse",
                auth_type: "api_key",
                auth_configured: false,
                health_status: "unknown",
                fail_count: 2,
                last_error: "401 unauthorized",
                capability: {
                    capability_id: "jira-mcp",
                    version_key: "1.0.0",
                },
                source: "marketplace",
                created_at: "2026-12-01T00:00:00Z",
                updated_at: "2026-12-18T10:00:00Z",
            },
        ] as any);
        vi.mocked(ListLocalMCPServers).mockResolvedValue([
            {
                id: "loc-1",
                name: "Filesystem Local",
                command: "npx",
                args: ["-y", "@modelcontextprotocol/server-filesystem", "/workspace"],
                env: { NODE_ENV: "production", LOG_LEVEL: "info" },
                disabled: false,
                auto_start: true,
            },
            {
                id: "loc-2",
                name: "SQLite Local",
                command: "uvx",
                args: ["mcp-server-sqlite"],
                env: {},
                disabled: true,
                auto_start: false,
            },
        ] as any);
        vi.mocked(GetLocalMCPServerStatuses).mockResolvedValue({
            "loc-1": { running: true, tool_count: 6, pid: 4321 },
            "loc-2": { running: false, tool_count: 0 },
        } as any);
        vi.mocked(GetMCPServerTools).mockResolvedValue([
            { name: "list_issues", description: "List repository issues" },
            { name: "create_issue", description: "Create a new issue" },
            { name: "search_code", description: "Search source code" },
            { name: "get_pull_request", description: "Fetch pull request details" },
            { name: "list_commits", description: "List recent commits" },
            { name: "get_file_contents", description: "Read file content" },
            { name: "create_branch", description: "Create a git branch" },
        ] as any);
        vi.mocked(GetHubRecommendedCapabilities).mockResolvedValue([] as any);
        vi.mocked(ListHubCapabilities).mockResolvedValue([
            {
                id: "cap-1",
                capability_type: "mcp",
                capability_id: "linear-mcp",
                display_name: "Linear MCP",
                version: "1.2.0",
                source: "hub",
                pricing: "free",
                status: "published",
                description: "Manage Linear issues and cycles",
                created_at: "2026-12-01T00:00:00Z",
                updated_at: "2026-12-18T00:00:00Z",
            },
            {
                id: "cap-2",
                capability_type: "mcp",
                capability_id: "notion-mcp",
                display_name: "Notion MCP",
                version: "2.0.1",
                source: "hubcenter",
                pricing: "paid",
                status: "published",
                description: "Search and edit Notion pages",
                created_at: "2026-12-01T00:00:00Z",
                updated_at: "2026-12-18T00:00:00Z",
            },
        ] as any);
        vi.mocked(CheckMCPServerHealth).mockResolvedValue(undefined as any);
        vi.mocked(LoadConfig).mockResolvedValue({} as any);
        vi.mocked(ProbeMCPServers).mockResolvedValue(undefined as any);
        vi.mocked(SyncHubManagedCapabilities).mockResolvedValue(undefined as any);
        vi.mocked(InstallHubCapability).mockResolvedValue(undefined as any);
        vi.mocked(RequestHubCapabilityInstallIntent).mockResolvedValue(undefined as any);
        vi.mocked(GetHubMCPHubSecrets).mockResolvedValue([] as any);
        vi.mocked(GetHubMCPSecretBindings).mockResolvedValue([] as any);
        vi.mocked(GetHubMCPSecretRequirements).mockImplementation(async (capabilityId: string) => {
            if (capabilityId === "jira-mcp") {
                return [{ name: "jira_api_token", required: true, storage_policy: "either" }] as any;
            }
            return [] as any;
        });
        vi.mocked(GetHubCapability).mockResolvedValue(null as any);
        vi.mocked(UpdateLocalMCPServer).mockResolvedValue(undefined as any);
        vi.mocked(RegisterLocalMCPServer).mockResolvedValue(undefined as any);
    });

    it("filters local MCP servers by search and status, and toggles enabled state without syncing all servers", async () => {
        render(<MCPManagementPanel translate={translate} />);

        await waitFor(() => expect(screen.getByText("GitHub Cloud")).toBeTruthy());
        fireEvent.click(screen.getByRole("tab", { name: /mcpTabLocal/i }));

        await waitFor(() => expect(screen.getByText("Filesystem Local")).toBeTruthy());
        expect(screen.getByText("SQLite Local")).toBeTruthy();

        // Status filter: disabled shows only SQLite Local
        fireEvent.click(screen.getByRole("button", { name: /^mcpFilterDisabled\b/i }));
        expect(screen.queryByText("Filesystem Local")).toBeNull();
        expect(screen.getByText("SQLite Local")).toBeTruthy();

        // Reset filter to all, then search by command token
        fireEvent.click(screen.getByRole("button", { name: /^mcpFilterAll\b/i }));
        const searchInput = screen.getByPlaceholderText("mcpSearchLocalPlaceholder");
        fireEvent.change(searchInput, { target: { value: "uvx" } });
        expect(screen.getByText("SQLite Local")).toBeTruthy();
        expect(screen.queryByText("Filesystem Local")).toBeNull();

        // Toggle switch on SQLite Local calls UpdateLocalMCPServer (not SyncLocalMCPServers)
        fireEvent.click(screen.getByRole("switch", { name: /mcpToggleAriaLabel/i }));
        await waitFor(() => {
            expect(UpdateLocalMCPServer).toHaveBeenCalledWith(
                expect.objectContaining({
                    id: "loc-2",
                    disabled: false,
                }),
            );
        });
        expect(SyncLocalMCPServers).not.toHaveBeenCalled();

        // Manual refresh button reloads statuses
        const statusCallsBefore = vi.mocked(GetLocalMCPServerStatuses).mock.calls.length;
        fireEvent.click(screen.getByRole("button", { name: "mcpRefreshStatus" }));
        await waitFor(() => {
            expect(vi.mocked(GetLocalMCPServerStatuses).mock.calls.length).toBeGreaterThan(statusCallsBefore);
        });
    });

    it("shows remote endpoint URL directly, filters by health/needs_secret, and supports tool search", async () => {
        render(<MCPManagementPanel translate={translate} />);

        await waitFor(() => expect(screen.getByText("GitHub Cloud")).toBeTruthy());
        // Endpoint URL is directly visible (no hover-only hiding)
        expect(screen.getByText("https://mcp.github.example/v1")).toBeTruthy();
        expect(screen.getByText("https://mcp.jira.example/sse")).toBeTruthy();

        // Wait for needs_secret filter pill to appear once secret requirements resolve
        const secretFilterBtn = await screen.findByRole("button", { name: /^mcpFilterNeedsSecret\b/i });
        fireEvent.click(secretFilterBtn);
        expect(screen.queryByText("GitHub Cloud")).toBeNull();
        expect(screen.getByText("Jira Cloud")).toBeTruthy();

        // Back to all and search by URL substring
        fireEvent.click(screen.getByRole("button", { name: /^mcpFilterAll\b/i }));
        const searchInput = screen.getByPlaceholderText("mcpSearchRemotePlaceholder");
        fireEvent.change(searchInput, { target: { value: "github.example" } });
        expect(screen.getByText("GitHub Cloud")).toBeTruthy();
        expect(screen.queryByText("Jira Cloud")).toBeNull();

        // Expand tools and filter via tool search box (>6 tools triggers search box)
        fireEvent.click(screen.getByRole("button", { name: /mcpTools/i }));
        await waitFor(() => expect(screen.getByText("list_issues")).toBeTruthy());
        const toolSearch = screen.getByPlaceholderText("mcpToolSearchPlaceholder");
        fireEvent.change(toolSearch, { target: { value: "branch" } });
        expect(screen.getByText("create_branch")).toBeTruthy();
        expect(screen.queryByText("list_issues")).toBeNull();
    });

    it("previews detected servers, inserts example, and formats JSON in the local JSON import modal", async () => {
        render(<MCPManagementPanel translate={translate} />);

        await waitFor(() => expect(screen.getByText("GitHub Cloud")).toBeTruthy());
        fireEvent.click(screen.getByRole("tab", { name: /mcpTabLocal/i }));
        await waitFor(() => expect(screen.getByText("Filesystem Local")).toBeTruthy());

        fireEvent.click(screen.getByRole("button", { name: "mcpImportJson" }));
        const textarea = await screen.findByPlaceholderText("mcpImportJsonPlaceholder");

        // Fill example populates textarea and shows live detected preview
        fireEvent.click(screen.getByRole("button", { name: "mcpJsonFillExample" }));
        expect((textarea as HTMLTextAreaElement).value).toContain("mcpServers");
        expect(screen.getByText(/mcpJsonDetected/i)).toBeTruthy();

        // Submit imports without auto_start and without calling SyncLocalMCPServers
        fireEvent.click(screen.getByRole("button", { name: "mcpImport" }));
        await waitFor(() => {
            expect(RegisterLocalMCPServer).toHaveBeenCalledWith(
                expect.objectContaining({
                    auto_start: false,
                }),
            );
        });
        expect(SyncLocalMCPServers).not.toHaveBeenCalled();
    });

    it("renders structured marketplace cards and supports expanding beyond 8 entries", async () => {
        const manyCaps = Array.from({ length: 10 }, (_, idx) => ({
            id: `cap-${idx}`,
            capability_type: "mcp",
            capability_id: `market-cap-${idx + 1}`,
            display_name: `Market Cap ${idx + 1}`,
            current_version_key: `1.0.${idx}`,
            source: "hub",
            status: "published",
            description: `Capability description ${idx + 1}`,
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-18T00:00:00Z",
        }));
        vi.mocked(ListHubCapabilities).mockResolvedValue(manyCaps as any);

        render(<MCPManagementPanel translate={translate} />);
        await waitFor(() => expect(screen.getByText("GitHub Cloud")).toBeTruthy());

        fireEvent.click(screen.getByRole("tab", { name: /mcpTabMarketplace/i }));
        await waitFor(() => expect(screen.getByText("Market Cap 1")).toBeTruthy());
        // Initially capped at 8
        expect(screen.getByText("Market Cap 8")).toBeTruthy();
        expect(screen.queryByText("Market Cap 9")).toBeNull();

        // Clicking Show More reveals the rest
        fireEvent.click(screen.getByRole("button", { name: /mcpMarketplaceShowMore/i }));
        expect(screen.getByText("Market Cap 9")).toBeTruthy();
        expect(screen.getByText("Market Cap 10")).toBeTruthy();
    });

    it("closes the JSON import modal on Escape without importing anything", async () => {
        render(<MCPManagementPanel translate={translate} />);

        await waitFor(() => expect(screen.getByText("GitHub Cloud")).toBeTruthy());
        fireEvent.click(screen.getByRole("tab", { name: /mcpTabLocal/i }));
        await waitFor(() => expect(screen.getByText("Filesystem Local")).toBeTruthy());

        fireEvent.click(screen.getByRole("button", { name: "mcpImportJson" }));
        await screen.findByRole("dialog", { name: "mcpImportJsonTitle" });
        fireEvent.keyDown(window, { key: "Escape" });

        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
        expect(RegisterLocalMCPServer).not.toHaveBeenCalled();
    });

    it("offers a one-click reset when a search leaves no remote servers", async () => {
        render(<MCPManagementPanel translate={translate} />);

        await waitFor(() => expect(screen.getByText("GitHub Cloud")).toBeTruthy());
        const searchInput = screen.getByPlaceholderText("mcpSearchRemotePlaceholder");
        fireEvent.change(searchInput, { target: { value: "no-such-server" } });
        expect(screen.getByText("mcpNoMatchingServers")).toBeTruthy();

        fireEvent.click(screen.getByRole("button", { name: "mcpResetFilters" }));
        expect(screen.queryByText("mcpNoMatchingServers")).toBeNull();
        expect(screen.getByText("GitHub Cloud")).toBeTruthy();
        expect((searchInput as HTMLInputElement).value).toBe("");
    });
});
