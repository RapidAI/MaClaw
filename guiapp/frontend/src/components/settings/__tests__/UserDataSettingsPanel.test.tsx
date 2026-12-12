// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { UserDataSettingsPanel } from '../UserDataSettingsPanel';

const UserProfileSnapshot = vi.fn(async (): Promise<Record<string, unknown>> => ({}));
const ClearUserProfile = vi.fn(async (): Promise<Record<string, unknown>> => ({}));
const showConfirm = vi.fn(async (..._args: unknown[]) => true);
const openSettingsTab = vi.fn();

vi.mock("../../../../wailsjs/go/main/App", () => ({
  UserProfileSnapshot: () => UserProfileSnapshot(),
  ClearUserProfile: () => ClearUserProfile(),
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

    await waitFor(() => expect(screen.getByRole("button", { name: "Clear Profile" })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Clear Profile" }));

    await waitFor(() => expect(showToastMessage).toHaveBeenCalled());
    expect(ClearUserProfile).not.toHaveBeenCalled();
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

    await waitFor(() => expect(screen.getByRole("button", { name: "Memory" })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Memory" }));
    expect(openSettingsTab).toHaveBeenCalledWith("memory");
  });
});
