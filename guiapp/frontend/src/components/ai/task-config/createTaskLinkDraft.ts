import type { CreateTaskLink } from "../../../utils/createTaskLink";
import { defaultTaskDraft, withRemoteWorkspace, withTaskPlace, withTaskType, type TaskDraft } from "./taskDraft";

/** Draft a banner create-task link starts. Local coding is not built here. */
export function draftFromCreateTaskLink(link: CreateTaskLink): TaskDraft {
    let draft = withTaskType(defaultTaskDraft(), link.type);
    if (link.place === "cloud") return withTaskPlace(draft, "cloud");
    if (link.place === "remote") {
        draft = withTaskType(draft, "coding");
        return withRemoteWorkspace(draft, {
            host: link.host,
            port: link.port,
            user: link.user,
            password: link.password,
            workDir: link.workDir,
        });
    }
    return withTaskPlace(draft, "local");
}
