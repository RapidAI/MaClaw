import { describe, expect, it } from "vitest";
import { parseCreateTaskLink } from "./createTaskLink";

const remote = "maclaw://nav/create-task?cmd=fix+it&dir=%2Fsrv%2Fapp&host=10.0.0.8&pass=p%40ss&place=remote&port=22&type=coding&user=root";

describe("parseCreateTaskLink", () => {
    it("reads the canonical local and remote links", () => {
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=hello+world&place=local&type=chat")).toMatchObject({
            place: "local",
            type: "chat",
            command: "hello world",
        });
        expect(parseCreateTaskLink("maclaw://nav/create-task?type=CHAT&place=LOCAL&cmd=hello+world")?.place).toBe("local");
        expect(parseCreateTaskLink(remote)).toMatchObject({
            place: "remote",
            type: "coding",
            command: "fix it",
            host: "10.0.0.8",
            port: 22,
            user: "root",
            password: "p@ss",
            workDir: "/srv/app",
        });
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=%E4%BD%A0%E5%A5%BD&place=cloud&type=coding")).toMatchObject({
            place: "cloud",
            type: "coding",
            command: "你好",
        });
        expect(parseCreateTaskLink("MACLAW://NAV/create-task?PLACE=local&TYPE=chat&CMD=AbC")?.command).toBe("AbC");
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=a%2Ab&place=local&type=chat")?.command).toBe("a*b");
        const padded = "maclaw://nav/create-task?user=root&type=coding&port=022&place=remote&pass=p%40ss&host=10.0.0.8&dir=%2Fsrv%2Fapp&cmd=fix+it";
        expect(parseCreateTaskLink(padded)?.port).toBe(22);
    });

    it("rejects a bare id and a link the server would refuse", () => {
        expect(parseCreateTaskLink("maclaw://nav/create-task")).toBeNull();
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=hi&place=local&type=chat&extra=1")).toBeNull();
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=hi&cmd=again&place=local&type=chat")).toBeNull();
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=hi&place=remote&type=chat&host=10.0.0.8&port=22&user=root&pass=a&dir=/srv")).toBeNull();
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=hi&place=local&type=chat&host=10.0.0.8")).toBeNull();
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=hello%0Aworld&place=local&type=chat")).toBeNull();
        expect(parseCreateTaskLink("maclaw://nav/create-task?cmd=hi&place=remote&type=coding&host=10.0.0.8&port=%2B22&user=root&pass=a&dir=/srv")).toBeNull();
        expect(parseCreateTaskLink("maclaw://user:secret@nav/create-task?cmd=hi&place=local&type=chat")).toBeNull();
    });
});
