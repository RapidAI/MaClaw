// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { UserDataSettingsPanel } from '../UserDataSettingsPanel';

const UserProfileSnapshot = vi.fn(async (): Promise<Record<string, unknown>> => ({}));
const ClearUserProfile = vi.fn(async (): Promise<Record<string, unknown>> => ({}));
const ResetUserProfileDimension = vi.fn(async (_dim: string): Promise<Record<string, unknown>> => ({}));
const RemoveUserProfileValue = vi.fn(async (_dim: string, _val: string): Promise<Record<string, unknown>> => ({}));
const SetUserProfileMode = vi.fn(async (_mode: string): Promise<Record<string, unknown>> => ({}));
const showConfirm = vi.fn(async (..._args: unknown[]) => true);
const openSettingsTab = vi.fn();

vi.mock("../../../../wailsjs/go/main/App", () => ({
  UserProfileSnapshot: () => UserProfileSnapshot(),
  ClearUserProfile: () => ClearUserProfile(),
  ResetUserProfileDimension: (dim: string) => ResetUserProfileDimension(dim),
  RemoveUserProfileValue: (dim: string, val: string) => RemoveUserProfileValue(dim, val),
  SetUserProfileMode: (mode: string) => SetUserProfileMode(mode),
  SelectDataDir: vi.fn(async () => ""),
  SetDataDir: vi.fn(async () => ""),
}));

vi.mock("../../CustomDialog", () => ({
  useDialog: () => ({
    showConfirm: (...args: unknown[]) => showConfirm(...args),
    showAlert: vi.fn(),
    showPrompt: vi.fn(),
  }),
}));

vi.mock("../../../utils/settingsNavigation", () => ({
  openSettingsTab: (...args: unknown[]) => openSettingsTab(...args),
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const showToastMessage = vi.fn();


function renderPanel() {
  render(
    <UserDataSettingsPanel
      lang="en"
      config={null}
      setConfig={vi.fn()}
      showToastMessage={showToastMessage}
    />
  );
}

describe("UserDataSettingsPanel", () => {
  it("lists every profile dimension the backend reports", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 1,
      expired: 0,
      dimensions: [
        {
          name: "preferred_languages",
          label: "Preferred Languages",
          value: "Go",
          values: ["Go"],
          confidence: 0.8,
          user_confirmed: true,
          expired: false,
          updated_at: "2026-12-13T04:00:00Z",
          has_value: true,
          cleared: false,
        },
        {
          name: "taboos",
          label: "Taboos",
          value: "",
          values: [],
          confidence: 0,
          user_confirmed: false,
          expired: false,
          updated_at: "",
          has_value: false,
          cleared: false,
        },
      ],
    });

    renderPanel();

    await waitFor(() => expect(screen.getByText("Preferred Languages")).toBeTruthy());
    expect(screen.getByText("Go")).toBeTruthy();
    expect(screen.getByText("Taboos")).toBeTruthy();
    expect(screen.getByText("Not learned yet")).toBeTruthy();
    // The mode is shown so a user can tell "collected but not applied" apart.
    expect(screen.getByText("Enabled")).toBeTruthy();
  });

  it("says so when nothing has been collected yet", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "shadow",
      store_path: "",
      exists: false,
      filled: 0,
      expired: 0,
      dimensions: [],
    });

    renderPanel();

    await waitFor(() => expect(screen.getByText("No profile has been collected on this machine yet.")).toBeTruthy());
    expect(screen.getByText("Shadow (recorded, not applied)")).toBeTruthy();
  });

  it("clears the profile only after the confirmation is accepted", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 1,
      expired: 0,
      dimensions: [],
    });
    showConfirm.mockResolvedValueOnce(true);

    renderPanel();

    await waitFor(() => expect(screen.getByRole("button", { name: "Clear Profile" })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Clear Profile" }));

    await waitFor(() => expect(showConfirm).toHaveBeenCalled());
    await waitFor(() => expect(ClearUserProfile).toHaveBeenCalled());
  });

  it("keeps the profile when the confirmation is declined", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 1,
      expired: 0,
      dimensions: [],
    });
    showConfirm.mockResolvedValueOnce(false);

    renderPanel();

    await waitFor(() => expect(screen.getByRole("button", { name: "Clear Profile" })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Clear Profile" }));

    await waitFor(() => expect(showConfirm).toHaveBeenCalled());
    expect(ClearUserProfile).not.toHaveBeenCalled();
  });

  it("shows why the cloud copy did not sync", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 0,
      expired: 0,
      dimensions: [],
      hub_status: "error",
      hub_error: "hub is unreachable",
    });

    renderPanel();

    await waitFor(() => expect(screen.getByText("Cloud sync did not finish: hub is unreachable")).toBeTruthy());
  });

  it("does not clear when there is no profile on this machine", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "off",
      store_path: "",
      exists: false,
      filled: 0,
      expired: 0,
      dimensions: [],
    });

    renderPanel();

    // 本机没有画像：清除按钮直接禁用，不给一次「无效的清除」。
    await waitFor(() =>
      expect((screen.getByRole("button", { name: "Clear Profile" }) as HTMLButtonElement).disabled).toBe(true),
    );
    expect(ClearUserProfile).not.toHaveBeenCalled();
  });

  it("shows stored locally as dash when store_path is populated but exists is false", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "shadow",
      store_path: "/tmp/.maclaw/data/user_model.db",
      exists: false,
      filled: 0,
      expired: 0,
      dimensions: [],
    });

    renderPanel();

    await waitFor(() => expect(screen.getByText("Stored locally")).toBeTruthy());
    const storedTerm = screen.getByText("Stored locally");
    expect(storedTerm.parentElement?.querySelector("dd")?.textContent).toBe("\u2014");
  });

  it("polls snapshot while hub_status is pending and settles when synced", async () => {
    vi.useFakeTimers();
    try {
      UserProfileSnapshot
        .mockResolvedValueOnce({
          owner_id: "desktop-user",
          mode: "on",
          store_path: "/tmp/.maclaw/user_model.db",
          exists: true,
          filled: 0,
          expired: 0,
          hub_status: "pending",
          dimensions: [],
        })
        .mockResolvedValueOnce({
          owner_id: "desktop-user",
          mode: "on",
          store_path: "/tmp/.maclaw/user_model.db",
          exists: true,
          filled: 0,
          expired: 0,
          hub_status: "synced",
          dimensions: [],
        });

      renderPanel();

      await act(async () => {
        await Promise.resolve();
      });
      expect(screen.getByText("Syncing")).toBeTruthy();

      await act(async () => {
        vi.advanceTimersByTime(1500);
        await Promise.resolve();
      });
      expect(screen.getByText("Synced")).toBeTruthy();
      expect(UserProfileSnapshot).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it("links to the other user-data stores", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 0,
      expired: 0,
      dimensions: [],
    });

    renderPanel();

    // 相关数据行现在带着一句描述（可访问名 = 名称 + 描述 + 箭头），用子串匹配。
    await waitFor(() => expect(screen.getByRole("button", { name: /Memory/ })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: /Memory/ }));
    expect(openSettingsTab).toHaveBeenCalledWith("memory");
  });

  it("resets a single dimension and removes an individual taboo value", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 2,
      expired: 0,
      dimensions: [
        {
          name: "communication_style",
          label: "Communication Style",
          value: "Concise",
          values: ["Concise"],
          multi_value: false,
          confidence: 0.9,
          user_confirmed: true,
          expired: false,
          updated_at: "2026-12-13T04:00:00Z",
          has_value: true,
          cleared: false,
        },
        {
          name: "taboos",
          label: "Taboos",
          value: "No PDF、No emoji",
          values: ["No PDF", "No emoji"],
          multi_value: true,
          confidence: 0.9,
          user_confirmed: true,
          expired: false,
          updated_at: "2026-12-13T04:00:00Z",
          has_value: true,
          cleared: false,
        },
      ],
    });
    RemoveUserProfileValue.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 2,
      expired: 0,
      dimensions: [
        {
          name: "communication_style",
          label: "Communication Style",
          value: "Concise",
          values: ["Concise"],
          multi_value: false,
          confidence: 0.9,
          user_confirmed: true,
          expired: false,
          has_value: true,
          cleared: false,
        },
        {
          name: "taboos",
          label: "Taboos",
          value: "No emoji",
          values: ["No emoji"],
          multi_value: true,
          confidence: 0.9,
          user_confirmed: true,
          expired: false,
          has_value: true,
          cleared: false,
        },
      ],
    });
    ResetUserProfileDimension.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 1,
      expired: 0,
      dimensions: [
        {
          name: "communication_style",
          label: "Communication Style",
          value: "",
          values: [],
          multi_value: false,
          confidence: 0,
          user_confirmed: false,
          expired: false,
          has_value: false,
          cleared: true,
        },
        {
          name: "taboos",
          label: "Taboos",
          value: "No emoji",
          values: ["No emoji"],
          multi_value: true,
          confidence: 0.9,
          user_confirmed: true,
          expired: false,
          has_value: true,
          cleared: false,
        },
      ],
    });

    renderPanel();

    await waitFor(() => expect(screen.getByTestId("user-profile-remove-taboos-0")).toBeTruthy());
    fireEvent.click(screen.getByTestId("user-profile-remove-taboos-0"));
    await waitFor(() => expect(RemoveUserProfileValue).toHaveBeenCalledWith("taboos", "No PDF"));
    await waitFor(() => expect(screen.queryByText("No PDF")).toBeNull());
    expect(screen.getByText("No emoji")).toBeTruthy();

    fireEvent.click(screen.getByTestId("user-profile-reset-communication_style"));
    await waitFor(() => expect(ResetUserProfileDimension).toHaveBeenCalledWith("communication_style"));
    await waitFor(() => expect(screen.getByText("Cleared")).toBeTruthy());
  });

  it("switches profile mode via SetUserProfileMode and localizes dimension labels in zh-Hans", async () => {
    UserProfileSnapshot.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "shadow",
      mode_from_env: false,
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 1,
      expired: 0,
      dimensions: [
        {
          name: "communication_style",
          label: "Communication Style",
          value: "简短",
          values: ["简短"],
          confidence: 0.8,
          user_confirmed: true,
          expired: false,
          has_value: true,
          cleared: false,
        },
      ],
    });
    SetUserProfileMode.mockResolvedValueOnce({
      owner_id: "desktop-user",
      mode: "on",
      mode_from_env: false,
      store_path: "/tmp/.maclaw/user_model.db",
      exists: true,
      filled: 1,
      expired: 0,
      dimensions: [
        {
          name: "communication_style",
          label: "Communication Style",
          value: "简短",
          values: ["简短"],
          confidence: 0.8,
          user_confirmed: true,
          expired: false,
          has_value: true,
          cleared: false,
        },
      ],
    });

    const setConfig = vi.fn();
    render(
      <UserDataSettingsPanel
        lang="zh-Hans"
        config={{ user_profile_mode: "shadow" } as any}
        setConfig={setConfig}
        showToastMessage={showToastMessage}
      />
    );

    await waitFor(() => expect(screen.getByText("沟通方式")).toBeTruthy());
    fireEvent.click(screen.getByTestId("user-profile-mode-on"));
    await waitFor(() => expect(SetUserProfileMode).toHaveBeenCalledWith("on"));
    await waitFor(() => expect(screen.getByText("已启用")).toBeTruthy());
    expect(setConfig).toHaveBeenCalledTimes(1);
    const updater = setConfig.mock.calls[0][0];
    const nextCfg = updater({ user_profile_mode: "shadow" });
    expect(nextCfg.user_profile_mode).toBe("on");
  });
});
