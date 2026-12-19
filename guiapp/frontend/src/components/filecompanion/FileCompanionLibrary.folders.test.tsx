// @vitest-environment jsdom
import { act, cleanup, createEvent, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DialogProvider } from "../CustomDialog";
import { resetCloudDriveSystemIconCacheForTests } from "../layout/cloudDriveSystemIcons";
import { CompanionLibraryView, CompanionPlaceDialog, companionLibraryDocTitle } from "./FileCompanionLibrary";

const listLibrary = vi.fn();
const listCatalog = vi.fn();
const createFolder = vi.fn();
const renameFolder = vi.fn();
const deleteFolder = vi.fn();
const moveItem = vi.fn();
const setDefault = vi.fn();
const folderForPath = vi.fn();
const chooseFiles = vi.fn();

vi.mock("../../../wailsjs/go/main/App", () => ({
    AddFileCompanionGroupMember: vi.fn(),
    CreateFileCompanionGroup: vi.fn(),
    ImportFileCompanionShare: vi.fn(),
    DeleteFileCompanionGroup: vi.fn(),
    DeleteFileCompanionProject: vi.fn(),
    DeleteFileCompanionShare: vi.fn(),
    LeaveFileCompanionGroup: vi.fn(),
    ListFileCompanionGroups: vi.fn(),
    ListFileCompanionLibrary: (...args: unknown[]) => listLibrary(...args),
    ListFileCompanionCatalog: (...args: unknown[]) => listCatalog(...args),
    CreateFileCompanionFolder: (...args: unknown[]) => createFolder(...args),
    RenameFileCompanionFolder: (...args: unknown[]) => renameFolder(...args),
    DeleteFileCompanionFolder: (...args: unknown[]) => deleteFolder(...args),
    MoveFileCompanionLibraryItem: (...args: unknown[]) => moveItem(...args),
    SetFileCompanionDefaultFolder: (...args: unknown[]) => setDefault(...args),
    FileCompanionFolderForPath: (...args: unknown[]) => folderForPath(...args),
    RemoveFileCompanionGroupMember: vi.fn(),
    ShareFileCompanionDocument: vi.fn(),
    ShowItemInFolder: vi.fn(),
    SyncFileCompanionShare: vi.fn(),
    UpdateFileCompanionGroup: vi.fn(),
    UpdateFileCompanionShare: vi.fn(),
    TransferFileCompanionShareHost: vi.fn(),
    RevokeFileCompanionShareHost: vi.fn(),
    FileCompanionExportProject: vi.fn(),
    ChooseFileCompanionFiles: (...args: unknown[]) => chooseFiles(...args),
}));

vi.mock("../../../wailsjs/runtime", () => ({
    EventsOn: vi.fn(() => () => undefined),
    EventsOff: vi.fn(),
}));

const papers = [
    { id: "local:a", name: "alpha.md", path: "C:/notes/alpha.md", source: "local", openedAt: "2026-10-25T00:00:00Z", size: 12 },
    { id: "local:b", name: "beta.md", path: "C:/notes/beta.md", source: "local", openedAt: "2026-10-25T00:00:00Z", size: 8 },
];

function renderLibrary(items: ReadonlyArray<Record<string, unknown>> = papers) {
    listLibrary.mockResolvedValue({ items, notice: "" });
    return render(
        <DialogProvider>
            <CompanionLibraryView
                lang="zh-Hans"
                activePath=""
                showToast={() => undefined}
                onOpen={() => undefined}
                onExit={() => undefined}
                onShareProject={() => undefined}
                onEditShare={() => undefined}
                onImportLink={() => undefined}
            />
        </DialogProvider>,
    );
}

afterEach(() => {
    cleanup();
    resetCloudDriveSystemIconCacheForTests();
    delete (window as unknown as { go?: unknown }).go;
    listLibrary.mockReset();
    listCatalog.mockReset();
    createFolder.mockReset();
    renameFolder.mockReset();
    deleteFolder.mockReset();
    moveItem.mockReset();
    setDefault.mockReset();
    folderForPath.mockReset();
    chooseFiles.mockReset();
});

describe("companion library folders and file-name filter", () => {
    it("filters the list by file name and clears it", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [], placements: {} });
        renderLibrary();
        await screen.findByTestId("file-companion-library-card-local:a");
        expect(screen.getByTestId("file-companion-library-card-local:b")).toBeTruthy();
        fireEvent.change(screen.getByTestId("file-companion-library-filter"), { target: { value: "alpha" } });
        expect(screen.getByTestId("file-companion-library-card-local:a")).toBeTruthy();
        expect(screen.queryByTestId("file-companion-library-card-local:b")).toBeNull();
        expect(screen.getByTestId("file-companion-library-filter-count").textContent).toContain("1");
        fireEvent.click(screen.getByTestId("file-companion-library-filter-clear"));
        expect(screen.getByTestId("file-companion-library-card-local:b")).toBeTruthy();
    });

    it("filters the filename list to local or cloud projects", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [], placements: {} });
        renderLibrary([
            ...papers,
            { id: "cloud:c", name: "cloud.pdf", path: "C:/notes/cloud.pdf", source: "cloud", openedAt: "2026-10-25T00:00:00Z", size: 20 },
        ]);
        await screen.findByTestId("file-companion-library-card-local:a");
        expect(screen.getByTestId("file-companion-library-card-cloud:c")).toBeTruthy();
        expect(screen.getByTestId("file-companion-library-source-all").getAttribute("aria-pressed")).toBe("true");
        expect(screen.getByTestId("file-companion-library-source-local").textContent).toBe("本地");
        expect(screen.getByTestId("file-companion-library-source-cloud").textContent).toBe("云端");

        fireEvent.click(screen.getByTestId("file-companion-library-source-local"));
        expect(screen.getByTestId("file-companion-library-card-local:a")).toBeTruthy();
        expect(screen.queryByTestId("file-companion-library-cloud")).toBeNull();
        expect(screen.queryByTestId("file-companion-library-card-cloud:c")).toBeNull();

        fireEvent.click(screen.getByTestId("file-companion-library-source-cloud"));
        expect(screen.queryByTestId("file-companion-library-local")).toBeNull();
        expect(screen.getByTestId("file-companion-library-card-cloud:c")).toBeTruthy();

        fireEvent.change(screen.getByTestId("file-companion-library-filter"), { target: { value: "alpha" } });
        expect(screen.getByTestId("file-companion-library-filter-empty").textContent).toContain("没有匹配的文件");

        fireEvent.click(screen.getByTestId("file-companion-library-source-all"));
        expect(screen.getByTestId("file-companion-library-card-local:a")).toBeTruthy();
        expect(screen.queryByTestId("file-companion-library-card-cloud:c")).toBeNull();
    });

    it("does not call a folder empty when it only holds the other source", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:cloud:c": "fld_paper" },
        });
        renderLibrary([
            ...papers,
            { id: "cloud:c", name: "cloud.pdf", path: "C:/notes/cloud.pdf", source: "cloud", openedAt: "2026-10-25T00:00:00Z", size: 20 },
        ]);
        await screen.findByTestId("file-companion-folder-fld_paper");
        fireEvent.click(screen.getByTestId("file-companion-folder-fld_paper"));
        expect(screen.getByTestId("file-companion-library-card-cloud:c")).toBeTruthy();
        fireEvent.click(screen.getByTestId("file-companion-library-source-local"));
        expect(screen.getByTestId("file-companion-library-filter-empty").textContent).toContain("没有匹配的文件");
        expect(screen.queryByText("这个文件夹里还没有文档")).toBeNull();
    });

    it("shows one folder level and the documents placed in it", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:a": "fld_paper" },
        });
        renderLibrary();
        await screen.findByTestId("file-companion-folder-fld_paper");
        expect(screen.getByTestId("file-companion-folder-all").textContent).toContain("全部");
        fireEvent.click(screen.getByTestId("file-companion-folder-fld_paper"));
        expect(screen.getByTestId("file-companion-library-card-local:a")).toBeTruthy();
        expect(screen.queryByTestId("file-companion-library-card-local:b")).toBeNull();
        fireEvent.click(screen.getByTestId("file-companion-folder-none"));
        expect(screen.queryByTestId("file-companion-library-card-local:a")).toBeNull();
        expect(screen.getByTestId("file-companion-library-card-local:b")).toBeTruthy();
        fireEvent.click(screen.getByTestId("file-companion-folder-all"));
        expect(screen.getByTestId("file-companion-library-card-local:a")).toBeTruthy();
        expect(screen.getByTestId("file-companion-library-card-local:b")).toBeTruthy();
    });

    it("asks before deleting a folder that still holds documents", async () => {
        listCatalog.mockResolvedValue({
            rev: 3,
            folders: [
                { id: "fld_paper", name: "论文" },
                { id: "fld_notes", name: "笔记" },
            ],
            placements: { "item:local:a": "fld_paper" },
        });
        deleteFolder.mockResolvedValue({
            rev: 4,
            folders: [{ id: "fld_notes", name: "笔记" }],
            placements: { "item:local:a": "fld_notes" },
        });
        renderLibrary();
        await screen.findByTestId("file-companion-folder-delete-fld_paper");
        fireEvent.click(screen.getByTestId("file-companion-folder-delete-fld_paper"));
        const prompt = await screen.findByTestId("file-companion-folder-delete");
        expect(prompt.textContent).toContain("论文");
        expect(prompt.textContent).toContain("合并到其他文件夹");
        expect(prompt.textContent).toContain("删除这些文档");
        expect(screen.queryByText("本机文档会清除伴读数据。你的云端分享会取消，文档回到未分类。收到的分享会从列表移除。")).toBeNull();
        expect(screen.getByTestId("file-companion-folder-delete-confirm").classList.contains("file-companion-folder-danger")).toBe(false);
        expect(deleteFolder).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId("file-companion-folder-delete-cancel"));
        await waitFor(() => expect(screen.queryByTestId("file-companion-folder-delete")).toBeNull());
        expect(deleteFolder).not.toHaveBeenCalled();

        fireEvent.click(screen.getByTestId("file-companion-folder-delete-fld_paper"));
        await screen.findByTestId("file-companion-folder-delete");
        fireEvent.change(screen.getByTestId("file-companion-folder-delete-target"), { target: { value: "fld_notes" } });
        fireEvent.click(screen.getByTestId("file-companion-folder-delete-confirm"));
        await waitFor(() => expect(deleteFolder).toHaveBeenCalledWith("fld_paper", "merge", "fld_notes"));
    });

    it("selects a folder after creating it and refuses a reserved name", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [], placements: {} });
        createFolder.mockResolvedValue({ rev: 2, folders: [{ id: "fld_new", name: "论文" }], placements: {} });
        renderLibrary();
        await screen.findByTestId("file-companion-folder-all");
        fireEvent.change(screen.getByTestId("file-companion-folder-name"), { target: { value: "未分类" } });
        fireEvent.click(screen.getByTestId("file-companion-folder-add"));
        expect(createFolder).not.toHaveBeenCalled();
        fireEvent.change(screen.getByTestId("file-companion-folder-name"), { target: { value: "论文" } });
        fireEvent.click(screen.getByTestId("file-companion-folder-add"));
        await waitFor(() => expect(createFolder).toHaveBeenCalledWith("论文"));
        const created = await screen.findByTestId("file-companion-folder-fld_new");
        expect(created.closest("[role=treeitem]")?.getAttribute("aria-selected")).toBe("true");
    });

    it("removes the documents when that choice is confirmed", async () => {
        listCatalog.mockResolvedValue({
            rev: 3,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:a": "fld_paper" },
        });
        deleteFolder.mockResolvedValue({ rev: 4, folders: [], placements: {} });
        renderLibrary();
        await screen.findByTestId("file-companion-folder-delete-fld_paper");
        fireEvent.click(screen.getByTestId("file-companion-folder-delete-fld_paper"));
        await screen.findByTestId("file-companion-folder-delete");
        expect(screen.getByText("本机文档会清除伴读数据。你的云端分享会取消，文档回到未分类。收到的分享会从列表移除。")).toBeTruthy();
        expect(screen.getByTestId("file-companion-folder-delete-confirm").classList.contains("file-companion-folder-danger")).toBe(true);
        fireEvent.click(screen.getByTestId("file-companion-folder-delete-remove"));
        fireEvent.click(screen.getByTestId("file-companion-folder-delete-confirm"));
        await waitFor(() => expect(deleteFolder).toHaveBeenCalledWith("fld_paper", "remove", ""));
    });

    it("escape while renaming leaves the library open", async () => {
        const onExit = vi.fn();
        listCatalog.mockResolvedValue({ rev: 1, folders: [{ id: "fld_paper", name: "论文" }], placements: {} });
        listLibrary.mockResolvedValue({ items: papers, notice: "" });
        render(
            <DialogProvider>
                <CompanionLibraryView
                    lang="zh-Hans"
                    activePath=""
                    showToast={() => undefined}
                    onOpen={() => undefined}
                    onExit={onExit}
                    onShareProject={() => undefined}
                    onEditShare={() => undefined}
                    onImportLink={() => undefined}
                />
            </DialogProvider>,
        );
        fireEvent.click(await screen.findByTestId("file-companion-folder-rename-fld_paper"));
        const input = await screen.findByTestId("file-companion-folder-rename-input-fld_paper");
        fireEvent.keyDown(input, { key: "Escape" });
        expect(screen.queryByTestId("file-companion-folder-rename-input-fld_paper")).toBeNull();
        expect(onExit).not.toHaveBeenCalled();
    });

    it("blur while renaming cancels without saving", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [{ id: "fld_paper", name: "论文" }], placements: {} });
        renderLibrary();
        fireEvent.click(await screen.findByTestId("file-companion-folder-rename-fld_paper"));
        const input = await screen.findByTestId("file-companion-folder-rename-input-fld_paper");
        fireEvent.change(input, { target: { value: "改名" } });
        fireEvent.blur(input);
        expect(screen.queryByTestId("file-companion-folder-rename-input-fld_paper")).toBeNull();
        expect(renameFolder).not.toHaveBeenCalled();
    });

    it("saves a rename from the folder button", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [{ id: "fld_paper", name: "论文" }], placements: {} });
        renameFolder.mockResolvedValue({ rev: 2, folders: [{ id: "fld_paper", name: "新名字" }], placements: {} });
        renderLibrary();
        fireEvent.click(await screen.findByTestId("file-companion-folder-rename-fld_paper"));
        const input = await screen.findByTestId("file-companion-folder-rename-input-fld_paper");
        fireEvent.change(input, { target: { value: "新名字" } });
        const button = screen.getByTestId("file-companion-folder-rename-fld_paper");
        expect(button.textContent).toBe("保存");
        fireEvent.mouseDown(button);
        fireEvent.click(button);
        await waitFor(() => expect(renameFolder).toHaveBeenCalledWith("fld_paper", "新名字"));
    });

    it("keeps a new folder when an older catalog list returns", async () => {
        let resolveList: (value: unknown) => void = () => undefined;
        listCatalog.mockReturnValue(new Promise((resolve) => {
            resolveList = resolve;
        }));
        createFolder.mockResolvedValue({ rev: 2, folders: [{ id: "fld_new", name: "论文" }], placements: {} });
        renderLibrary();
        await screen.findByTestId("file-companion-folder-name");
        fireEvent.change(screen.getByTestId("file-companion-folder-name"), { target: { value: "论文" } });
        fireEvent.click(screen.getByTestId("file-companion-folder-add"));
        expect(await screen.findByTestId("file-companion-folder-fld_new")).toBeTruthy();
        await act(async () => {
            resolveList({ rev: 0, folders: [], placements: {} });
        });
        expect(screen.getByTestId("file-companion-folder-fld_new")).toBeTruthy();
    });

    it("deletes an empty folder only after confirmation", async () => {
        listCatalog.mockResolvedValue({
            rev: 5,
            folders: [{ id: "fld_empty", name: "空文件夹" }],
            placements: {},
        });
        deleteFolder.mockResolvedValue({ rev: 6, folders: [], placements: {} });
        renderLibrary();
        await screen.findByTestId("file-companion-folder-delete-fld_empty");
        fireEvent.click(screen.getByTestId("file-companion-folder-delete-fld_empty"));
        const confirm = await screen.findByRole("dialog", { name: "删除文件夹" });
        expect(confirm.textContent).toContain("空文件夹");
        expect(deleteFolder).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole("button", { name: "取消" }));
        await waitFor(() => expect(screen.queryByRole("dialog", { name: "删除文件夹" })).toBeNull());
        expect(deleteFolder).not.toHaveBeenCalled();
    });

    it("keeps the folder name field focused when the document list arrives", async () => {
        let resolveLibrary: (value: unknown) => void = () => undefined;
        listLibrary.mockReturnValue(new Promise((resolve) => {
            resolveLibrary = resolve;
        }));
        listCatalog.mockResolvedValue({ rev: 0, folders: [], placements: {} });
        render(
            <DialogProvider>
                <CompanionLibraryView
                    lang="zh-Hans"
                    activePath=""
                    showToast={() => undefined}
                    onOpen={() => undefined}
                    onExit={() => undefined}
                    onShareProject={() => undefined}
                    onEditShare={() => undefined}
                    onImportLink={() => undefined}
                />
            </DialogProvider>,
        );
        const name = await screen.findByTestId("file-companion-folder-name");
        name.focus();
        await act(async () => {
            resolveLibrary({ items: papers, notice: "" });
        });
        await screen.findByTestId("file-companion-library-card-local:a");
        expect(document.activeElement).toBe(name);
    });

    it("drops a document onto a folder and onto 未分类", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:a": "fld_paper" },
        });
        moveItem.mockResolvedValue({
            rev: 3,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:a": "fld_paper", "item:local:b": "fld_paper" },
        });
        renderLibrary();
        const card = await screen.findByTestId("file-companion-library-card-local:b");
        const handle = screen.getByTestId("file-companion-library-drag-local:b");
        const meta = screen.getByTestId("file-companion-library-meta-local:b");
        expect(card.hasAttribute("draggable")).toBe(false);
        expect(handle.getAttribute("draggable")).toBeNull();
        expect(handle.getAttribute("title")).toBe("拖到左侧文件夹以分类");
        expect(meta.getAttribute("draggable")).not.toBe("true");
        expect(screen.getByTestId("file-companion-library-item-local:b").hasAttribute("draggable")).toBe(false);

        // The drag arms only after the pointer crosses the threshold.
        fireEvent.pointerDown(handle, { button: 0, pointerId: 1, clientX: 40, clientY: 100 });
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 42, clientY: 102 });
        expect(card.getAttribute("data-dragging")).toBeNull();
        expect(card.style.contentVisibility).toBe("");
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 70, clientY: 128 });
        expect(card.getAttribute("data-dragging")).toBe("true");
        expect(card.style.contentVisibility).toBe("visible");
        expect(document.querySelector(".file-companion-library-dialog")?.getAttribute("data-library-drag")).toBe("true");

        const paper = folderRow("file-companion-folder-fld_paper");
        fireEvent.pointerMove(paper, { pointerId: 1, clientX: 30, clientY: 20 });
        expect(paper.getAttribute("data-drop")).toBe("over");
        fireEvent.pointerUp(paper, { pointerId: 1, clientX: 30, clientY: 20 });
        await waitFor(() => expect(moveItem).toHaveBeenCalledWith("local:b", "C:/notes/beta.md", "fld_paper"));
        expect(paper.getAttribute("data-drop")).toBeNull();
        expect(card.style.contentVisibility).toBe("");
        expect(card.getAttribute("data-dragging")).toBeNull();
        expect(document.querySelector(".file-companion-library-dialog")?.hasAttribute("data-library-drag")).toBe(false);

        moveItem.mockClear();
        moveItem.mockResolvedValue({
            rev: 4,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:b": "fld_paper" },
        });
        const handleA = screen.getByTestId("file-companion-library-drag-local:a");
        fireEvent.pointerDown(handleA, { button: 0, pointerId: 2, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(handleA, { pointerId: 2, clientX: 40, clientY: 40 });
        expect(screen.getByTestId("file-companion-library-card-local:a").getAttribute("data-dragging")).toBe("true");
        const none = folderRow("file-companion-folder-none");
        fireEvent.pointerMove(none, { pointerId: 2, clientX: 30, clientY: 30 });
        expect(none.getAttribute("data-drop")).toBe("over");
        fireEvent.pointerUp(none, { pointerId: 2, clientX: 30, clientY: 30 });
        await waitFor(() => expect(moveItem).toHaveBeenCalledWith("local:a", "C:/notes/alpha.md", ""));
    });

    it("does not drop onto 全部, the current folder, or the title", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:a": "fld_paper" },
        });
        renderLibrary();
        await screen.findByTestId("file-companion-library-drag-local:a");

        // The current folder is refused so the row does not light up.
        fireEvent.pointerDown(screen.getByTestId("file-companion-library-drag-local:a"), { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId("file-companion-library-drag-local:a"), { pointerId: 1, clientX: 40, clientY: 40 });
        const paper = folderRow("file-companion-folder-fld_paper");
        fireEvent.pointerMove(paper, { pointerId: 1, clientX: 30, clientY: 20 });
        expect(paper.getAttribute("data-drop")).toBeNull();
        fireEvent.pointerUp(paper, { pointerId: 1, clientX: 30, clientY: 20 });
        expect(moveItem).not.toHaveBeenCalled();

        // 全部 is not a drop target.
        fireEvent.pointerDown(screen.getByTestId("file-companion-library-drag-local:a"), { button: 0, pointerId: 2, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId("file-companion-library-drag-local:a"), { pointerId: 2, clientX: 40, clientY: 40 });
        const all = folderRow("file-companion-folder-all");
        fireEvent.pointerMove(all, { pointerId: 2, clientX: 30, clientY: 20 });
        fireEvent.pointerUp(all, { pointerId: 2, clientX: 30, clientY: 20 });
        expect(all.getAttribute("data-drop")).toBeNull();
        expect(moveItem).not.toHaveBeenCalled();

        // Only the handle arms a drag; the title and action buttons never do.
        fireEvent.pointerDown(screen.getByTestId("file-companion-library-item-local:b"), { button: 0, pointerId: 3, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId("file-companion-library-item-local:b"), { pointerId: 3, clientX: 40, clientY: 40 });
        fireEvent.pointerDown(screen.getByTestId("file-companion-library-delete-local:b"), { button: 0, pointerId: 4, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId("file-companion-library-delete-local:b"), { pointerId: 4, clientX: 40, clientY: 40 });
        expect(screen.getByTestId("file-companion-library-card-local:b").getAttribute("data-dragging")).toBeNull();
    });

    it("does not react to a pointer drag over text fields", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
        });
        renderLibrary();
        const handle = await screen.findByTestId("file-companion-library-drag-local:b");
        fireEvent.pointerDown(handle, { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 40, clientY: 40 });
        const filter = screen.getByTestId("file-companion-library-filter") as HTMLInputElement;
        fireEvent.pointerMove(filter, { pointerId: 1, clientX: 60, clientY: 60 });
        expect(filter.value).toBe("");
        expect(document.querySelector('[data-drop="over"]')).toBeNull();
        fireEvent.pointerUp(filter, { pointerId: 1, clientX: 60, clientY: 60 });
        expect(moveItem).not.toHaveBeenCalled();
        const name = screen.getByTestId("file-companion-folder-name") as HTMLInputElement;
        expect(name.value).toBe("");
        expect(moveItem).not.toHaveBeenCalled();
    });

    it("hides the drag handle when there is no folder to drop on", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [], placements: {} });
        renderLibrary();
        const card = await screen.findByTestId("file-companion-library-card-local:a");
        expect(card.hasAttribute("draggable")).toBe(false);
        expect(screen.queryByTestId("file-companion-library-drag-local:a")).toBeNull();
        expect(screen.getByTestId("file-companion-library-meta-local:a").getAttribute("draggable")).not.toBe("true");
    });

    it("scrolls the folder rail when a drag sits on its edge", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
        });
        renderLibrary();
        const handle = await screen.findByTestId("file-companion-library-drag-local:b");
        const rail = screen.getByTestId("file-companion-library-folders");
        vi.spyOn(rail, "scrollHeight", "get").mockReturnValue(400);
        vi.spyOn(rail, "clientHeight", "get").mockReturnValue(100);
        rail.getBoundingClientRect = () => ({ top: 0, bottom: 100, left: 0, right: 80, width: 80, height: 100, x: 0, y: 0, toJSON: () => ({}) });
        rail.scrollTop = 20;
        fireEvent.pointerDown(handle, { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 40, clientY: 40 });
        const paper = folderRow("file-companion-folder-fld_paper");
        pointerMoveAt(paper, 90);
        expect(rail.scrollTop).toBe(20);
        pointerMoveAt(rail, 96);
        expect(rail.scrollTop).toBe(28);
        pointerMoveAt(rail, 4);
        expect(rail.scrollTop).toBe(20);
        fireEvent.pointerUp(rail, { pointerId: 1, clientX: 30, clientY: 96 });
        rail.scrollTop = 20;
        pointerMoveAt(rail, 96);
        expect(rail.scrollTop).toBe(20);
    });

    it("files a document when dragend arrives before the drop", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
        });
        moveItem.mockResolvedValue({
            rev: 3,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:b": "fld_paper" },
        });
        renderLibrary();
        await screen.findByTestId("file-companion-library-drag-local:b");
        // A pointer drag commits on release; a release outside a folder row
        // cancels without filing anything.
        fireEvent.pointerDown(screen.getByTestId("file-companion-library-drag-local:b"), { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(screen.getByTestId("file-companion-library-drag-local:b"), { pointerId: 1, clientX: 40, clientY: 40 });
        fireEvent.pointerUp(folderRow("file-companion-folder-fld_paper"), { pointerId: 1, clientX: 30, clientY: 20 });
        await waitFor(() => expect(moveItem).toHaveBeenCalledWith("local:b", "C:/notes/beta.md", "fld_paper"));
    });

    it("clears a library drag when the window loses focus", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
        });
        renderLibrary();
        const handle = await screen.findByTestId("file-companion-library-drag-local:b");
        const card = screen.getByTestId("file-companion-library-card-local:b");
        fireEvent.pointerDown(handle, { button: 0, pointerId: 1, clientX: 8, clientY: 8 });
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 40, clientY: 40 });
        expect(card.style.contentVisibility).toBe("visible");
        window.dispatchEvent(new Event("blur"));
        expect(card.style.contentVisibility).toBe("");
        expect(document.querySelector(".file-companion-library-dialog")?.hasAttribute("data-library-drag")).toBe(false);
    });

    it("marks a folder as the default category", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
        });
        setDefault.mockResolvedValue({
            rev: 3,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
            defaultId: "fld_paper",
        });
        renderLibrary();
        await screen.findByTestId("file-companion-folder-fld_paper");
        expect(screen.getByTestId("file-companion-folder-default-none").textContent).toBe("默认");
        fireEvent.click(screen.getByTestId("file-companion-folder-default-fld_paper"));
        await waitFor(() => expect(setDefault).toHaveBeenCalledWith("fld_paper"));
        expect(screen.getByTestId("file-companion-folder-default-fld_paper").textContent).toBe("默认");
        expect(screen.getByTestId("file-companion-folder-default-none").textContent).toBe("设为默认");
    });

    it("refreshes an open library after the place dialog moves a document", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
        });
        moveItem.mockResolvedValue({
            rev: 3,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:a": "fld_paper" },
        });
        renderLibrary();
        fireEvent.click(await screen.findByTestId("file-companion-folder-fld_paper"));
        expect(screen.queryByTestId("file-companion-library-card-local:a")).toBeNull();
        listCatalog.mockResolvedValue({
            rev: 3,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: { "item:local:a": "fld_paper" },
        });
        render(
            <CompanionPlaceDialog path="C:/notes/alpha.md" onClose={() => undefined} />,
        );
        const paper = await screen.findByTestId("file-companion-place-fld_paper");
        fireEvent.click(paper);
        fireEvent.click(screen.getByTestId("file-companion-place-confirm"));
        await waitFor(() => expect(moveItem).toHaveBeenCalledWith("", "C:/notes/alpha.md", "fld_paper"));
        await screen.findByTestId("file-companion-library-card-local:a");
    });

    it("picks local files with 打开文档 and reloads the list without leaving 文档管理", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [], placements: {} });
        const onAddLocal = vi.fn(async () => undefined);
        const onOpen = vi.fn();
        chooseFiles.mockResolvedValue(["C:/notes/gamma.md", "C:/notes/delta.md"]);
        listLibrary.mockResolvedValue({ items: papers, notice: "" });
        render(
            <DialogProvider>
                <CompanionLibraryView
                    lang="zh-Hans"
                    activePath=""
                    showToast={() => undefined}
                    onOpen={onOpen}
                    onAddLocal={onAddLocal}
                    onExit={() => undefined}
                    onShareProject={() => undefined}
                    onEditShare={() => undefined}
                    onImportLink={() => undefined}
                />
            </DialogProvider>,
        );
        await screen.findByTestId("file-companion-library-card-local:a");
        const calls = listLibrary.mock.calls.length;
        fireEvent.click(screen.getByTestId("file-companion-library-open-local"));
        await waitFor(() => expect(onAddLocal).toHaveBeenCalledTimes(2));
        expect(onAddLocal).toHaveBeenNthCalledWith(1, "C:/notes/gamma.md");
        expect(onAddLocal).toHaveBeenNthCalledWith(2, "C:/notes/delta.md");
        // Adding stays in 文档管理: rows come from a fresh list, not onOpen.
        expect(onOpen).not.toHaveBeenCalled();
        await waitFor(() => expect(listLibrary.mock.calls.length).toBeGreaterThan(calls));
        expect(screen.getByTestId("file-companion-library-panel")).toBeTruthy();
    });
});

describe("CompanionPlaceDialog", () => {
    it("preselects the default category and leaves the file uncategorized on cancel", async () => {
        listCatalog.mockResolvedValue({
            rev: 2,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
            defaultId: "fld_paper",
        });
        const onClose = vi.fn();
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" onClose={onClose} />);
        expect(await screen.findByTestId("file-companion-place-name")).toHaveProperty("textContent", "2510.16079.pdf");
        await waitFor(() => expect((screen.getByTestId("file-companion-place-fld_paper") as HTMLInputElement).checked).toBe(true));
        fireEvent.click(screen.getByTestId("file-companion-place-cancel"));
        expect(onClose).toHaveBeenCalledOnce();
        expect(moveItem).not.toHaveBeenCalled();
    });

    it("does not move the file until the folder list has loaded", async () => {
        let release: (value: unknown) => void = () => undefined;
        const gate = new Promise((resolve) => { release = resolve; });
        listCatalog.mockReturnValue(gate);
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" onClose={() => undefined} />);
        const confirm = screen.getByTestId("file-companion-place-confirm");
        expect((confirm as HTMLButtonElement).disabled).toBe(true);
        expect(screen.queryByRole("radiogroup")).toBeNull();
        fireEvent.click(confirm);
        const form = confirm.closest("form");
        if (!form) throw new Error("missing place form");
        fireEvent.submit(form);
        expect(moveItem).not.toHaveBeenCalled();
        await act(async () => {
            release({
                rev: 2,
                folders: [{ id: "fld_paper", name: "论文" }],
                placements: {},
                defaultId: "fld_paper",
            });
        });
        await waitFor(() => expect((screen.getByTestId("file-companion-place-fld_paper") as HTMLInputElement).checked).toBe(true));
        expect((screen.getByTestId("file-companion-place-confirm") as HTMLButtonElement).disabled).toBe(false);
        expect(document.activeElement).toBe(screen.getByTestId("file-companion-place-fld_paper"));
        screen.getByTestId("file-companion-place-confirm").focus();
        fireEvent.keyDown(window, { key: "Tab" });
        expect(document.activeElement).toBe(screen.getByRole("radio", { name: "未分类" }));
        fireEvent.click(screen.getByTestId("file-companion-place-confirm"));
        await waitFor(() => expect(moveItem).toHaveBeenCalledWith("", "C:/papers/2510.16079.pdf", "fld_paper"));
    });

    it("offers the folder the file is already in, not the default", async () => {
        listCatalog.mockResolvedValue({
            rev: 4,
            folders: [
                { id: "fld_paper", name: "论文" },
                { id: "fld_notes", name: "笔记" },
            ],
            placements: { "path:c:\\papers\\2510.16079.pdf": "fld_notes" },
            defaultId: "fld_paper",
        });
        const onClose = vi.fn();
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" name="2510.16079.PDF" onClose={onClose} />);
        expect(await screen.findByTestId("file-companion-place-name")).toHaveProperty("textContent", "2510.16079.PDF");
        await waitFor(() => expect((screen.getByTestId("file-companion-place-fld_notes") as HTMLInputElement).checked).toBe(true));
        expect((screen.getByTestId("file-companion-place-fld_paper") as HTMLInputElement).checked).toBe(false);
        expect(screen.getByText("取消后这篇文档仍留在「笔记」。")).toBeTruthy();
        fireEvent.click(screen.getByTestId("file-companion-place-cancel"));
        expect(onClose).toHaveBeenCalledOnce();
        expect(moveItem).not.toHaveBeenCalled();
        cleanup();
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" onClose={() => undefined} />);
        await waitFor(() => expect((screen.getByTestId("file-companion-place-fld_notes") as HTMLInputElement).checked).toBe(true));
        fireEvent.click(screen.getByTestId("file-companion-place-confirm"));
        await waitFor(() => expect(moveItem).toHaveBeenCalledWith("", "C:/papers/2510.16079.pdf", "fld_notes"));
    });

    it("does not inherit a sibling path key when this row is uncategorized", async () => {
        listCatalog.mockResolvedValue({
            rev: 5,
            folders: [
                { id: "fld_paper", name: "论文" },
                { id: "fld_notes", name: "笔记" },
            ],
            placements: { "path:c:\\papers\\2510.16079.pdf": "fld_notes" },
            defaultId: "fld_paper",
        });
        folderForPath.mockResolvedValue("");
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" onClose={() => undefined} />);
        await waitFor(() => expect((screen.getByTestId("file-companion-place-fld_paper") as HTMLInputElement).checked).toBe(true));
        expect((screen.getByTestId("file-companion-place-fld_notes") as HTMLInputElement).checked).toBe(false);
        expect(screen.getByText("取消后这篇文档留在未分类。")).toBeTruthy();
        expect(folderForPath).toHaveBeenCalledWith("C:/papers/2510.16079.pdf");
    });

    it("does not file the document when the folder list cannot be read", async () => {
        listCatalog.mockRejectedValue(new Error("文档列表无法读取"));
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" onClose={() => undefined} />);
        expect(await screen.findByText("文档列表无法读取")).toBeTruthy();
        expect(screen.queryByText("正在读取…")).toBeNull();
        expect(screen.queryByRole("radiogroup")).toBeNull();
        expect(screen.queryByText("取消后这篇文档留在未分类。")).toBeNull();
        const confirm = screen.getByTestId("file-companion-place-confirm");
        expect((confirm as HTMLButtonElement).disabled).toBe(true);
        fireEvent.click(confirm);
        const form = confirm.closest("form");
        if (!form) throw new Error("missing place form");
        fireEvent.submit(form);
        expect(moveItem).not.toHaveBeenCalled();
    });

    it("does not claim the file is uncategorized when its folder cannot be read", async () => {
        listCatalog.mockResolvedValue({
            rev: 7,
            folders: [
                { id: "fld_paper", name: "论文" },
                { id: "fld_notes", name: "笔记" },
            ],
            placements: { "path:c:\\papers\\2510.16079.pdf": "fld_notes" },
            defaultId: "fld_paper",
        });
        folderForPath.mockRejectedValue(new Error("文档列表无法读取"));
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" onClose={() => undefined} />);
        await waitFor(() => expect((screen.getByTestId("file-companion-place-fld_paper") as HTMLInputElement).checked).toBe(true));
        expect((screen.getByTestId("file-companion-place-fld_notes") as HTMLInputElement).checked).toBe(false);
        expect(screen.getByText("文档列表无法读取")).toBeTruthy();
        expect(screen.queryByText("取消后这篇文档留在未分类。")).toBeNull();
        expect(screen.queryByText("取消后这篇文档仍留在「笔记」。")).toBeNull();
        expect((screen.getByTestId("file-companion-place-confirm") as HTMLButtonElement).disabled).toBe(false);
    });

    it("offers the row folder when the path key is absent", async () => {
        listCatalog.mockResolvedValue({
            rev: 6,
            folders: [
                { id: "fld_paper", name: "论文" },
                { id: "fld_notes", name: "笔记" },
            ],
            placements: {},
            defaultId: "fld_paper",
        });
        folderForPath.mockResolvedValue("fld_notes");
        render(<CompanionPlaceDialog path="C:/papers/2510.16079.pdf" onClose={() => undefined} />);
        await waitFor(() => expect((screen.getByTestId("file-companion-place-fld_notes") as HTMLInputElement).checked).toBe(true));
        expect(screen.getByText("取消后这篇文档仍留在「笔记」。")).toBeTruthy();
    });

    it("shows the document title on one line under the filename", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [], placements: {} });
        const longTitle = "Attention Is All You Need and then a second sentence that the card must keep on a single line";
        renderLibrary([
            { ...papers[0], title: `${longTitle}\nmore` },
            { ...papers[1], title: "beta.md" },
            { id: "local:c", name: "gamma.pdf", path: "C:/notes/gamma.pdf", source: "local", openedAt: "2026-10-25T00:00:00Z", size: 4, title: "gamma" },
        ]);
        const line = await screen.findByTestId("file-companion-library-doctitle-local:a");
        expect(line.textContent).toBe(`${longTitle} more`);
        expect(line.tagName).toBe("P");
        expect(line.getAttribute("draggable")).toBeNull();
        expect(line.closest(".file-companion-project-meta")).toBeNull();
        expect(screen.getByTestId("file-companion-library-item-local:a").textContent).toBe("alpha.md");
        expect(screen.queryByTestId("file-companion-library-doctitle-local:b")).toBeNull();
        expect(screen.queryByTestId("file-companion-library-doctitle-local:c")).toBeNull();
        expect(companionLibraryDocTitle({ name: "alpha.md", title: longTitle })).toBe(longTitle);
    });

    it("gives the card title the whole row and keeps badges and actions below it", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [{ id: "fld_paper", name: "论文" }], placements: {} });
        renderLibrary([{ ...papers[0], name: "alpha.pdf", path: "C:/notes/alpha.pdf", title: "Attention Is All You Need" }]);
        const card = await screen.findByTestId("file-companion-library-card-local:a");
        const main = card.querySelector(".file-companion-project-main");
        expect(main).toBeTruthy();
        expect(main!.contains(screen.getByTestId("file-companion-library-item-local:a"))).toBe(true);
        // The identity block spans every column, so the document title keeps
        // the full inner width and stays one line, ellipsising instead.
        const docTitle = screen.getByTestId("file-companion-library-doctitle-local:a");
        expect(main!.contains(docTitle)).toBe(true);
        expect(docTitle.getAttribute("title")).toBe("Attention Is All You Need");
        // The badges and the toolbar are the card's last row. As columns they
        // split the width with the title and ellipsized the document name.
        const meta = screen.getByTestId("file-companion-library-meta-local:a");
        expect(main!.contains(meta)).toBe(false);
        expect(meta.parentElement).toBe(card);
        expect(card.querySelector(".file-companion-project-actions")!.parentElement).toBe(card);
        // The tile shares the footer row rather than the title's row: beside
        // the identity it cost 26px of height for the same title width.
        const tile = card.querySelector(".file-companion-project-kind")!;
        expect(main!.contains(tile)).toBe(false);
        expect(tile.getAttribute("data-kind")).toBe("pdf");
        expect(tile.textContent).toBe("PDF");
        expect(card.querySelector(".file-companion-project-kind-img")).toBeNull();
        expect(screen.getByTestId("file-companion-library-delete-local:a").getAttribute("data-tone")).toBe("danger");
        // 本机 is the source badge's job; the facts line carries weight and date.
        expect(meta.textContent).toContain("12 B · 打开于 2026-10-25");
        expect(meta.textContent!.match(/本机/g)).toHaveLength(1);
    });

    it("hides a document title that only repeats the filename", async () => {
        listCatalog.mockResolvedValue({ rev: 1, folders: [{ id: "fld_paper", name: "论文" }], placements: {} });
        renderLibrary([{ ...papers[0], title: "alpha.md" }]);
        const card = await screen.findByTestId("file-companion-library-card-local:a");
        expect(screen.queryByTestId("file-companion-library-doctitle-local:a")).toBeNull();
        // The card keeps the same two rows; only the title line is omitted.
        const main = card.querySelector(".file-companion-project-main")!;
        expect(main.contains(screen.getByTestId("file-companion-library-item-local:a"))).toBe(true);
        expect(screen.getByTestId("file-companion-library-meta-local:a").parentElement).toBe(card);
    });

    it("puts the operating-system file icon in front of the card", async () => {
        const icon = "data:image/png;base64,aaaa";
        const lookup = vi.fn(async (path: string) => (path === "file.pdf" ? icon : ""));
        (window as unknown as { go: { main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: typeof lookup } } } }).go = {
            main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: lookup } },
        };
        listCatalog.mockResolvedValue({ rev: 0, folders: [], placements: {} });
        renderLibrary([{ ...papers[0], name: "alpha.pdf", path: "C:/notes/alpha.pdf" }]);
        const card = await screen.findByTestId("file-companion-library-card-local:a");
        const tile = card.querySelector(".file-companion-project-kind");
        await waitFor(() => expect(tile!.querySelector("img")?.getAttribute("src")).toBe(icon));
        expect(tile!.classList.contains("file-companion-project-kind--os")).toBe(true);
        expect(tile!.textContent).toBe("");
        expect(lookup).toHaveBeenCalledWith("file.pdf");
    });

    it("asks once for one file type and keeps letters when the system has no icon", async () => {
        const icon = "data:image/png;base64,bbbb";
        const lookup = vi.fn(async (path: string) => (path === "file.pdf" ? icon : ""));
        (window as unknown as { go: { main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: typeof lookup } } } }).go = {
            main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: lookup } },
        };
        listCatalog.mockResolvedValue({ rev: 0, folders: [], placements: {} });
        renderLibrary([
            { ...papers[0], name: "alpha.pdf", path: "C:/notes/alpha.pdf" },
            { ...papers[1], id: "local:b", name: "beta.pdf", path: "C:/notes/beta.pdf" },
            { id: "local:c", name: "notes.unknownext", path: "C:/notes/notes.unknownext", source: "local", openedAt: "2026-10-25T00:00:00Z", size: 4 },
        ]);
        const pdfs = await screen.findAllByTestId(/file-companion-library-card-local:[ab]/);
        await waitFor(() => {
            for (const card of pdfs) {
                expect(card.querySelector(".file-companion-project-kind-img")?.getAttribute("src")).toBe(icon);
            }
        });
        expect(lookup.mock.calls.filter((call) => call[0] === "file.pdf")).toHaveLength(1);
        const plain = screen.getByTestId("file-companion-library-card-local:c").querySelector(".file-companion-project-kind");
        await waitFor(() => expect(lookup.mock.calls.some((call) => call[0] === "file.unknownext")).toBe(true));
        expect(plain!.textContent).toBe("UNKNO");
        expect(plain!.querySelector("img")).toBeNull();
    });

    it("uses the system icon after one failed lookup", async () => {
        const icon = "data:image/png;base64,cccc";
        let attempts = 0;
        const lookup = vi.fn(async () => {
            attempts += 1;
            if (attempts === 1) throw new Error("shell busy");
            return icon;
        });
        (window as unknown as { go: { main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: typeof lookup } } } }).go = {
            main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: lookup } },
        };
        listCatalog.mockResolvedValue({ rev: 0, folders: [], placements: {} });
        renderLibrary([{ ...papers[0], name: "alpha.pdf", path: "C:/notes/alpha.pdf" }]);
        const card = await screen.findByTestId("file-companion-library-card-local:a");
        await waitFor(() => expect(card.querySelector(".file-companion-project-kind-img")?.getAttribute("src")).toBe(icon));
        expect(lookup).toHaveBeenCalledTimes(2);
    });

    it("does not ask the system about a date or a dotfile", async () => {
        const lookup = vi.fn(async (path: string) => (path === "file.pdf" ? "data:image/png;base64,aaaa" : ""));
        (window as unknown as { go: { main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: typeof lookup } } } }).go = {
            main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: lookup } },
        };
        listCatalog.mockResolvedValue({ rev: 0, folders: [], placements: {} });
        renderLibrary([
            { ...papers[0], name: "alpha.pdf", path: "C:/notes/alpha.pdf" },
            { id: "local:c", name: "2026.10.05 纪要", path: "C:/notes/memo", source: "local", openedAt: "2026-10-25T00:00:00Z", size: 4 },
            { id: "local:d", name: ".gitignore", path: "C:/notes/.gitignore", source: "local", openedAt: "2026-10-25T00:00:00Z", size: 4 },
        ]);
        await waitFor(() => expect(lookup).toHaveBeenCalledWith("file.pdf"));
        expect(lookup.mock.calls.map((call) => call[0])).toEqual(["file.pdf"]);
        expect(screen.getByTestId("file-companion-library-card-local:c").querySelector(".file-companion-project-kind")!.textContent).toBe("05 纪要");
        expect(screen.getByTestId("file-companion-library-card-local:d").querySelector(".file-companion-project-kind")!.textContent).toBe("GITIG");
    });

    it("stops asking when the system keeps failing", async () => {
        const lookup = vi.fn(async () => { throw new Error("no icon mechanism"); });
        (window as unknown as { go: { main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: typeof lookup } } } }).go = {
            main: { App: { AIAssistantFileTypeIconDataURLIfAssociated: lookup } },
        };
        listCatalog.mockResolvedValue({ rev: 0, folders: [], placements: {} });
        renderLibrary([{ ...papers[0], name: "alpha.pdf", path: "C:/notes/alpha.pdf" }]);
        await waitFor(() => expect(lookup).toHaveBeenCalledTimes(3));
        await act(async () => { await Promise.resolve(); });
        expect(lookup).toHaveBeenCalledTimes(3);
        expect(screen.getByTestId("file-companion-library-card-local:a").querySelector(".file-companion-project-kind")!.textContent).toBe("PDF");
    });

    it("does not add or remove layout messages when a background sync settles", async () => {
        const token = "cd_0123456789abcdef0123456789abcdef";
        const item = { id: token, token, name: "shared.pdf", path: "C:/notes/shared.pdf", source: "cloud", shareUrl: `https://hub.example/s/${token}`, mine: true, permanent: true };
        const view = (listedSnapshot: unknown) => (
            <DialogProvider>
                <CompanionLibraryView
                    lang="zh-Hans"
                    activePath=""
                    showToast={() => undefined}
                    onOpen={() => undefined}
                    onExit={() => undefined}
                    onShareProject={() => undefined}
                    onEditShare={() => undefined}
                    onImportLink={() => undefined}
                    listedSnapshot={listedSnapshot}
                />
            </DialogProvider>
        );
        const { rerender } = render(view({ items: [item], notice: "", syncing: true, syncGen: 1 }));
        const card = await screen.findByTestId(`file-companion-library-card-${token}`);
        const localEmpty = screen.getByText("还没有本机项目 — 打开或导入一个文档开始");
        expect(screen.queryByText("正在同步云端分享")).toBeNull();
        rerender(view({ items: [item], notice: "", syncing: false, syncGen: 2 }));
        expect(screen.getByTestId(`file-companion-library-card-${token}`)).toBe(card);
        expect(screen.getByText("还没有本机项目 — 打开或导入一个文档开始")).toBe(localEmpty);
        expect(screen.queryByText("正在同步云端分享")).toBeNull();
    });

    it("opens a document from the card surface and leaves action controls alone", async () => {
        listCatalog.mockResolvedValue({
            rev: 1,
            folders: [{ id: "fld_paper", name: "论文" }],
            placements: {},
        });
        const onOpen = vi.fn();
        const onImportLink = vi.fn();
        const onShareProject = vi.fn();
        listLibrary.mockResolvedValue({
            items: [
                { ...papers[0], title: "Alpha notes" },
                papers[1],
                { id: "cloud:pending", name: "pending.pdf", path: "", source: "cloud", shareUrl: "https://hub.example/s/1", openedAt: "2026-10-25T00:00:00Z", size: 4 },
                { id: "cloud:live", name: "live.pdf", path: "C:/notes/live.pdf", source: "cloud", shareUrl: "https://hub.example/s/live", openedAt: "2026-10-25T00:00:00Z", size: 8, title: "A shared paper" },
            ],
            notice: "",
        });
        render(
            <DialogProvider>
                <CompanionLibraryView
                    lang="zh-Hans"
                    activePath=""
                    showToast={() => undefined}
                    onOpen={onOpen}
                    onExit={() => undefined}
                    onShareProject={onShareProject}
                    onEditShare={() => undefined}
                    onImportLink={onImportLink}
                />
            </DialogProvider>,
        );
        const card = await screen.findByTestId("file-companion-library-card-local:a");
        fireEvent.click(screen.getByTestId("file-companion-library-drag-local:a"));
        expect(onOpen).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId("file-companion-library-meta-local:a"));
        fireEvent.click(screen.getByTestId("file-companion-library-doctitle-local:a"));
        fireEvent.click(card);
        fireEvent.click(screen.getByTestId("file-companion-library-item-local:a"));
        expect(onOpen).toHaveBeenCalledTimes(4);
        expect(onOpen).toHaveBeenCalledWith("C:/notes/alpha.md");
        expect(screen.getByTestId("file-companion-library-meta-local:a").getAttribute("draggable")).not.toBe("true");
        expect(screen.getByTestId("file-companion-library-item-local:a").getAttribute("title")).toBe("打开 alpha.md");

        onOpen.mockClear();
        fireEvent.click(screen.getByTestId("file-companion-library-share-action-local:a"));
        fireEvent.click(screen.getByTestId("file-companion-library-export-local:a"));
        fireEvent.click(screen.getByTestId("file-companion-library-move-local:a"));
        fireEvent.click(screen.getByTestId("file-companion-library-shared-mark-cloud:live"));
        expect(onShareProject).toHaveBeenCalledWith("C:/notes/alpha.md");
        expect(onOpen).not.toHaveBeenCalled();

        expect(screen.queryByTestId("file-companion-library-url-cloud:live")).toBeNull();
        fireEvent.click(screen.getByTestId("file-companion-library-view-shares-cloud:live"));
        const url = screen.getByTestId("file-companion-view-share-url-cloud:live");
        expect(url.textContent).toBe("https://hub.example/s/live");
        fireEvent.click(url);
        expect(onOpen).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId("file-companion-view-shares-close"));
        fireEvent.click(screen.getByTestId("file-companion-library-doctitle-cloud:live"));
        expect(onOpen).toHaveBeenCalledTimes(1);
        expect(onOpen).toHaveBeenCalledWith("C:/notes/live.pdf");

        fireEvent.click(screen.getByTestId("file-companion-library-meta-cloud:pending"));
        expect(onImportLink).toHaveBeenCalledWith("https://hub.example/s/1");
        expect(onOpen).toHaveBeenCalledTimes(1);
    });
});

function folderRow(testId: string): HTMLElement {
    const node = screen.getByTestId(testId).closest("[role=treeitem]");
    if (!(node instanceof HTMLElement)) throw new Error("missing folder row");
    return node;
}

function pointerMoveAt(node: HTMLElement, clientY: number) {
    const event = createEvent.pointerMove(node, { clientY, pointerId: 1 });
    Object.defineProperty(event, "clientY", { configurable: true, value: clientY });
    fireEvent(node, event);
}
