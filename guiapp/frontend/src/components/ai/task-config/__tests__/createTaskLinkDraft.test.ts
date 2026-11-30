import { describe, expect, it } from "vitest";
import { parseCreateTaskLink } from "../../../../utils/createTaskLink";
import { codingDirectoryRequired } from "../taskDraft";
import { draftFromCreateTaskLink } from "../createTaskLinkDraft";

describe("draftFromCreateTaskLink", () => {
    it("keeps a cloud coding task on the cloud place", () => {
        const link = parseCreateTaskLink("maclaw://nav/create-task?cmd=%E4%BD%A0%E5%A5%BD&place=cloud&type=coding");
        expect(link).not.toBeNull();
        const draft = draftFromCreateTaskLink(link!);
        expect(draft.taskType).toBe("coding");
        expect(draft.place).toBe("cloud");
        expect(draft.workspace.kind).toBe("local");
        expect(codingDirectoryRequired(draft)).toBe(false);
    });

    it("puts the remote server on the SSH workspace", () => {
        const link = parseCreateTaskLink("maclaw://nav/create-task?cmd=fix+it&dir=%2Fsrv%2Fapp&host=10.0.0.8&pass=p%40ss&place=remote&port=22&type=coding&user=root");
        const draft = draftFromCreateTaskLink(link!);
        expect(draft.taskType).toBe("coding");
        expect(draft.workspace.kind).toBe("remote");
        expect(draft.workspace.remote).toMatchObject({ host: "10.0.0.8", port: 22, user: "root", password: "p@ss", workDir: "/srv/app" });
        expect(codingDirectoryRequired(draft)).toBe(false);
    });

    it("leaves a local chat on this computer", () => {
        const link = parseCreateTaskLink("maclaw://nav/create-task?cmd=hello+world&place=local&type=chat");
        const draft = draftFromCreateTaskLink(link!);
        expect(draft.taskType).toBe("chat");
        expect(draft.place).toBe("local");
        expect(draft.workspace.kind).toBe("local");
    });
});
