package agentservice

import "testing"

// A handoff continuation is the host's instruction ("桌面已自动交还给你…"),
// not the person's words. Deriving the duty's title from it put that whole
// sentence in the task list; the title now comes from the label the host
// names, or from nothing at all.
func TestStampKeepsAContinuationInstructionOutOfTheTitle(t *testing.T) {
	run := Run{}
	stampBotRunIdentity(&run, map[string]string{"bot_id": "bot_4", "desktop_continuation": "1"}, "桌面已自动交还给你（对方一段时间没再操作）。先看清当前页面：")
	if run.Metadata["bot_task"] != "" {
		t.Fatalf("continuation instruction stored as the task: %#v", run.Metadata)
	}
	named := Run{}
	stampBotRunIdentity(&named, map[string]string{"bot_id": "bot_4", "desktop_continuation": "1", "bot_task": "编译 maclaw_gui_linux_purego"}, "桌面已自动交还给你（对方一段时间没再操作）。")
	if named.Metadata["bot_task"] != "编译 maclaw_gui_linux_purego" {
		t.Fatalf("label = %#v", named.Metadata)
	}
}
