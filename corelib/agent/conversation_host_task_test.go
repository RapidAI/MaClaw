package agent

import (
	"encoding/json"
	"testing"
)

// The host-task mark is host metadata. It travels with the stored row so a
// mirrored transcript can tell a host task from a request, and it must never
// reach the model.
func TestConversationEntryHostTaskStaysOutOfTheModel(t *testing.T) {
	entry := ConversationEntry{Role: "user", Content: "在 root@host 上部署 MaClawSrv", HostTask: true}
	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ConversationEntry
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.HostTask {
		t.Fatalf("host task mark lost: %s", data)
	}
	message, ok := entry.ToMessage().(map[string]interface{})
	if !ok {
		t.Fatalf("ToMessage = %T", entry.ToMessage())
	}
	if _, sent := message["host_task"]; sent {
		t.Fatalf("the model saw the host task mark: %+v", message)
	}
}

// The host marks are display bookkeeping. They are stored with the row so a
// transcript can tell a host row from a request, and they must never reach
// the model.
func TestConversationEntryHostMarksStayOutOfTheModel(t *testing.T) {
	entry := ConversationEntry{
		Role:             "user",
		Content:          "开始一个新任务",
		HostTask:         true,
		HostAuthored:     true,
		HostOpensOwnTask: true,
	}
	message, ok := entry.ToMessage().(map[string]interface{})
	if !ok {
		t.Fatalf("ToMessage returned %T", entry.ToMessage())
	}
	for _, key := range []string{"host_task", "host_authored", "host_opens_own_task"} {
		if _, found := message[key]; found {
			t.Fatalf("the model message carries %s: %+v", key, message)
		}
	}
}
