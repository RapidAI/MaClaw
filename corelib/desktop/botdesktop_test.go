package desktop

import (
	"errors"
	"testing"
)

func TestBotDesktopUserRoundTrip(t *testing.T) {
	u := BotDesktopUser("alice", "bot-1")
	if u != "alice::desk::bot-1" || !ValidUserID(u) {
		t.Fatalf("desktop user %q", u)
	}
	if owner, bot := SplitDesktopUser(u); owner != "alice" || bot != "bot-1" {
		t.Fatalf("split %q %q", owner, bot)
	}
	if owner, bot := SplitDesktopUser("alice"); owner != "alice" || bot != "" {
		t.Fatalf("plain split %q %q", owner, bot)
	}
	if BotDesktopUser("alice", "") != "alice" {
		t.Fatal("empty bot must be the owner desktop")
	}
	if BotDesktopUser(u, "bot-2") != "alice::desk::bot-2" {
		t.Fatal("re-wrapping must not nest")
	}
	if owner, bot := SplitDesktopUser("alice::desk::bad id"); bot != "" || owner != "alice::desk::bad id" {
		t.Fatalf("malformed bot accepted: %q %q", owner, bot)
	}
}

func TestBotDesktopTypeAndOrientationNames(t *testing.T) {
	if BotDesktopTypeLabel("") != "linux" || BotDesktopTypeName("") != "Linux 电脑桌面" {
		t.Fatal("linux label")
	}
	if BotDesktopTypeLabel(BotDesktopTypeAndroidTablet) != "tablet" || BotDesktopTypeName(BotDesktopTypeAndroidTablet) != "Android 平板" {
		t.Fatal("tablet label")
	}
	if BotDesktopTypeLabel(BotDesktopTypeAndroidPhone) != "phone" || BotDesktopTypeName(BotDesktopTypeAndroidPhone) != "手机" {
		t.Fatal("phone label")
	}
	if BotDesktopOrientationName(BotDesktopTypeAndroidTablet, "") != "横屏" {
		t.Fatal("tablet natural is landscape")
	}
	if BotDesktopOrientationName(BotDesktopTypeAndroidPhone, "") != "竖屏" {
		t.Fatal("phone natural is portrait")
	}
	if BotDesktopOrientationName(BotDesktopTypeAndroidTablet, "portrait") != "竖屏" {
		t.Fatal("rotated tablet")
	}
	if BotDesktopOrientationName("", "landscape") != "横屏" {
		t.Fatal("linux landscape")
	}
}

func TestBotKeyBelongsToOwner(t *testing.T) {
	owner, _ := UserKey("t", "alice")
	key, err := BotKey("t", "alice", "bot-1")
	if err != nil || len(key) != 32 || key[:16] != owner || !ValidDesktopKey(key) || ValidUserKey(key) {
		t.Fatalf("bot key %q %v", key, err)
	}
	other, _ := BotKey("t", "alice", "bot-2")
	if other == key {
		t.Fatal("two bots share a key")
	}
	viaUser, _ := DesktopKey("t", BotDesktopUser("alice", "bot-1"))
	plain, _ := DesktopKey("t", "alice")
	if viaUser != key || plain != owner {
		t.Fatalf("DesktopKey %q %q", viaUser, plain)
	}
	if _, err := BotKey("t", "alice", "bad id"); err == nil {
		t.Fatal("invalid bot id accepted")
	}
}

func TestBotDesktopUserRejectsNestedAndInvalidBot(t *testing.T) {
	if got := BotDesktopUser("alice::desk::bot-1", "bot-2"); got != "alice::desk::bot-2" {
		t.Fatalf("nested owner = %q", got)
	}
	if got := BotDesktopUser("alice", "../escape"); got != "alice::desk::../escape" {
		t.Fatalf("caller must still receive the raw join, got %q", got)
	}
	if _, err := BotKey("tenant", "alice", "../escape"); err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatal("path-like bot id accepted")
	}
	if _, err := BotKey("tenant", "alice", "bot 2"); err == nil {
		t.Fatal("spaced bot id accepted")
	}
	malformed, err := DesktopKey("tenant", "alice::desk::../escape")
	if err != nil {
		t.Fatal(err)
	}
	if len(malformed) != 16 || !ValidUserKey(malformed) {
		t.Fatalf("malformed desktop user opened a bot key: %q", malformed)
	}
	owner, bot := SplitDesktopUser("alice::desk::../escape")
	if owner != "alice::desk::../escape" || bot != "" {
		t.Fatalf("malformed split = %q %q", owner, bot)
	}
}
