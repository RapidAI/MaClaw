package botmgmt

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRoomAttentionMentionsAndAlreadyAnswered(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	name := "项目群"
	room, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Name: &name, Members: []string{"主", "A", "B"}})
	if err != nil || len(room.Members) != 3 {
		t.Fatalf("room = %+v %v", room, err)
	}
	// No mention: only the main bot (attention all by default) hears it.
	_, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, "今天进度怎么样？")
	if err != nil || len(woken) != 1 || woken[0] != "bot_main" {
		t.Fatalf("woken = %v %v", woken, err)
	}
	// A mention wakes only the named bot.
	_, woken, _ = svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, "@A 稿子写到哪了")
	if len(woken) != 1 || woken[0] != "bot_a" {
		t.Fatalf("mention woken = %v", woken)
	}
	box, _ := svc.BotMailbox(ctx, "tenant-a", "alice", "bot_a", nil, false)
	if len(box) != 1 || !strings.Contains(box[0].Text, "action=say room="+room.ID) || !strings.Contains(box[0].Text, "今天进度怎么样") {
		t.Fatalf("mail = %+v", box)
	}
	// Attention all on B: both hear the next message, and the hint names the other.
	if _, err := svc.SaveRoom(ctx, "tenant-a", "alice", room.ID, RoomInput{Attention: map[string]string{"B": "all", "主": "off"}}); err != nil {
		t.Fatal(err)
	}
	_, woken, _ = svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, "大家有什么问题")
	if len(woken) != 1 || woken[0] != "bot_b" {
		t.Fatalf("attention woken = %v", woken)
	}
	first, err := svc.SayFromInstance(ctx, "tenant-a", "alice", "inst_b", room.ID, "我这边没有问题，封面已经做好。", "")
	if err != nil || len(first.AnsweredBy) != 0 {
		t.Fatalf("first say %+v %v", first, err)
	}
	second, err := svc.SayFromInstance(ctx, "tenant-a", "alice", "inst_a", room.ID, "我还差结尾一段。", "")
	if err != nil || len(second.AnsweredBy) != 1 || second.AnsweredBy[0] != "bot_b" {
		t.Fatalf("second say %+v %v", second, err)
	}
	var said *AlreadySaidError
	if _, err := svc.SayFromInstance(ctx, "tenant-a", "alice", "inst_main", room.ID, "我这边没有问题，封面已经做好", ""); !errors.As(err, &said) {
		t.Fatalf("repeat err = %v", err)
	}
	items, _ := svc.ListSaid(ctx, "tenant-a", "alice", room.ID)
	if len(items) != 5 {
		t.Fatalf("transcript = %d", len(items))
	}
	if _, err := svc.SayFromInstance(ctx, "tenant-a", "alice", "inst_a", "room_nope", "x", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown room err = %v", err)
	}
	if err := svc.DeleteRoom(ctx, "tenant-a", "alice", room.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSingleRoomIDKeepsOneRoomAndDropsTwo(t *testing.T) {
	one := "[群聊 / room room_a 「项目群」] 用户说 / the person said: 你好呀\n回复用 action=say room=room_a。"
	if got := singleRoomID(one + "\n" + one); got != "room_a" {
		t.Fatalf("same room = %q", got)
	}
	two := one + "\n[群聊 / room room_b 「另一个」] 用户说 / the person said: 在吗"
	if got := singleRoomID(two); got != "" {
		t.Fatalf("two rooms = %q", got)
	}
	if got := singleRoomID("没有房间标记"); got != "" {
		t.Fatalf("none = %q", got)
	}
}

// Several listeners still get the note-level "stay quiet when you have
// nothing new" line. The dispatch lead does not: the only listener of a
// greeting has no other place the room can see a reply.
func TestSeveralListenersMayStayQuietButTheOnlyListenerMayNot(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	name := "项目群"
	room, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{
		Name:      &name,
		Members:   []string{"主", "A"},
		Attention: map[string]string{"主": "all", "A": "all"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, "你好呀"); err != nil || len(woken) != 2 {
		t.Fatalf("woken = %v %v", woken, err)
	}
	box, err := svc.BotMailbox(ctx, "tenant-a", "alice", "bot_main", nil, false)
	if err != nil || len(box) != 1 || !strings.Contains(box[0].Text, "没有新内容就保持沉默") {
		t.Fatalf("shared hearing = %+v %v", box, err)
	}
	only := roomWakeContent([]BotCrossNote{{Text: "[群聊 / room " + room.ID + " 「项目群」] 用户说 / the person said: 你好呀\n回复用 action=say room=" + room.ID + "。"}})
	if strings.Contains(only, "不要调用 say") || strings.Contains(only, "保持沉默") || !strings.Contains(only, "对下面每一条调用一次 action=say") {
		t.Fatalf("only listener = %q", only)
	}
}

func TestRoomMentionAllWakesEveryMember(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	name := "全员群"
	room, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{
		Name:      &name,
		Members:   []string{"主", "A", "B"},
		Attention: map[string]string{"主": "all", "A": "mentions", "B": "off"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// @all wakes every member, including mentions-only and off.
	for _, text := range []string{"@all 明天维护", "＠ALL 收到请回复", "@all明天关机", "你好@all", "(@all)", "@alloy @all"} {
		_, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, text)
		if err != nil || len(woken) != 3 {
			t.Fatalf("text=%q woken=%v err=%v", text, woken, err)
		}
	}
	// Email-like tokens and longer words must not wake everyone.
	// (The fixture has a bot literally named "A", so existing substring matching
	// on "@a" still wakes only bot_a, never all 3 members.)
	for _, text := range []string{"foo@all 测试", "a.@all 测试", "@all-team 测试", "@alloy 测试"} {
		_, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, text)
		if err != nil || len(woken) != 1 || woken[0] != "bot_a" {
			t.Fatalf("text=%q woken=%v err=%v", text, woken, err)
		}
	}
}

func TestRoomsKillSwitchAndValidation(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	if _, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Members: []string{"nobody"}}); !errors.Is(err, ErrNoSuchBot) {
		t.Fatalf("err = %v", err)
	}
	if _, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Members: []string{"A"}, Attention: map[string]string{"A": "loud"}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v", err)
	}
	t.Setenv("MACLAW_BOT_ROOMS", "off")
	if _, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Members: []string{"A"}}); err == nil {
		t.Fatal("rooms while off")
	}
}
