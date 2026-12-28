package desktop

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRedroidProfileByDeviceKind(t *testing.T) {
	tab := RedroidProfile(RedroidDeviceTablet)
	if tab.Width <= tab.Height || tab.DPI == 0 || tab.Natural != RedroidLandscape {
		t.Fatalf("tablet profile %+v", tab)
	}
	phone := RedroidProfile(RedroidDevicePhone)
	if phone.Height <= phone.Width || phone.Natural != RedroidPortrait {
		t.Fatalf("phone profile %+v", phone)
	}
}

func TestRedroidDeviceKindForDesktopType(t *testing.T) {
	kind, ok := RedroidDeviceKindForDesktopType(BotDesktopTypeAndroidTablet)
	if !ok || kind != RedroidDeviceTablet {
		t.Fatalf("tablet %v %q", ok, kind)
	}
	kind, ok = RedroidDeviceKindForDesktopType(BotDesktopTypeAndroidPhone)
	if !ok || kind != RedroidDevicePhone {
		t.Fatalf("phone %v %q", ok, kind)
	}
	if _, ok := RedroidDeviceKindForDesktopType(BotDesktopTypeLinux); ok {
		t.Fatal("linux must not be an android device")
	}
	if _, ok := RedroidDeviceKindForDesktopType("junk"); ok {
		t.Fatal("unknown kind must be false")
	}
}

func TestNormalizeRedroidOrientation(t *testing.T) {
	// Empty and natural read as the profile's natural orientation.
	got, err := NormalizeRedroidOrientation(RedroidDevicePhone, "")
	if err != nil || got != RedroidPortrait {
		t.Fatalf("phone empty -> %q %v", got, err)
	}
	got, err = NormalizeRedroidOrientation(RedroidDeviceTablet, "")
	if err != nil || got != RedroidLandscape {
		t.Fatalf("tablet empty -> %q %v", got, err)
	}
	for _, in := range []string{"portrait", "PORTRAIT", " portrait "} {
		got, err = NormalizeRedroidOrientation(RedroidDeviceTablet, in)
		if err != nil || got != RedroidPortrait {
			t.Fatalf("%q -> %q %v", in, got, err)
		}
	}
	for _, in := range []string{"landscape", "LANDSCAPE"} {
		got, err = NormalizeRedroidOrientation(RedroidDevicePhone, in)
		if err != nil || got != RedroidLandscape {
			t.Fatalf("%q -> %q %v", in, got, err)
		}
	}
	if _, err = NormalizeRedroidOrientation(RedroidDevicePhone, "junk"); err == nil {
		t.Fatal("unknown orientation accepted")
	}
}

func TestRedroidContainerAndVolumeNames(t *testing.T) {
	// owner::desk::bot1 and owner::desk::bot2 must get distinct containers.
	c1, err := RedroidContainerName("t", BotDesktopUser("alice", "bot1"))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := RedroidContainerName("t", BotDesktopUser("alice", "bot2"))
	if err != nil {
		t.Fatal(err)
	}
	if c1 == c2 {
		t.Fatal("two bots share a container name")
	}
	if !strings.HasPrefix(c1, "maclaw-redroid-") {
		t.Fatalf("name %q", c1)
	}
	v1, err := RedroidDataVolume("t", BotDesktopUser("alice", "bot1"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v1, "maclaw-redroid-data-") {
		t.Fatalf("volume %q", v1)
	}
	// An owner-only desktop user is not a redroid desktop: no bot suffix.
	if _, err := RedroidContainerName("t", "alice"); err != nil {
		t.Fatal(err)
	}
}

func TestRedroidADBHostPortIsDeterministicAndDistinct(t *testing.T) {
	p1, err := RedroidADBHostPort("t", BotDesktopUser("alice", "bot1"))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := RedroidADBHostPort("t", BotDesktopUser("alice", "bot1"))
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Fatal("port not deterministic")
	}
	if p1 < 20000 || p1 >= 60000 {
		t.Fatalf("port %d out of range", p1)
	}
	pb, err := RedroidADBHostPort("t", BotDesktopUser("alice", "bot2"))
	if err != nil {
		t.Fatal(err)
	}
	if p1 == pb {
		t.Fatal("two bots share an adb port")
	}
	if serial := RedroidADBSerial(p1); !strings.HasPrefix(serial, "127.0.0.1:") {
		t.Fatalf("serial %q", serial)
	}
}

func TestNormalizeRedroidSpec(t *testing.T) {
	spec := RedroidSpec{
		TenantID:    "t",
		DesktopUser: BotDesktopUser("alice", "bot1"),
		DesktopType: BotDesktopTypeAndroidTablet,
	}
	r, err := NormalizeRedroidSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != RedroidDeviceTablet || r.Orient != RedroidLandscape {
		t.Fatalf("kind %q orient %q", r.Kind, r.Orient)
	}
	if r.Container == "" || r.ADBPort == 0 || r.Volume == "" {
		t.Fatalf("resolved %+v", r)
	}
	if r.Spec.Image != RedroidImage {
		t.Fatalf("image %q", r.Spec.Image)
	}
	if r.BootWidth != r.Profile.Width || r.BootHeight != r.Profile.Height {
		t.Fatalf("boot %dx%d", r.BootWidth, r.BootHeight)
	}

	// Portrait override on a tablet.
	spec.Orientation = "portrait"
	r, err = NormalizeRedroidSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if r.Orient != RedroidPortrait {
		t.Fatalf("orient %q", r.Orient)
	}

	// Linux type is refused.
	spec.DesktopType = BotDesktopTypeLinux
	if _, err = NormalizeRedroidSpec(spec); err == nil {
		t.Fatal("linux desktop_type accepted")
	}

	// Owner-only desktop user is refused: redroid is always per-bot.
	spec.DesktopType = BotDesktopTypeAndroidPhone
	spec.DesktopUser = "alice"
	if _, err = NormalizeRedroidSpec(spec); err == nil {
		t.Fatal("owner-only desktop accepted")
	}
}

func TestRedroidRunArgs(t *testing.T) {
	r, err := NormalizeRedroidSpec(RedroidSpec{
		TenantID:    "t",
		DesktopUser: BotDesktopUser("alice", "bot1"),
		DesktopType: BotDesktopTypeAndroidPhone,
	})
	if err != nil {
		t.Fatal(err)
	}
	args, err := RedroidRunArgs(r, "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"run -d",
		"--name " + r.Container,
		"--privileged",
		"--volume " + r.Volume + ":/data",
		"127.0.0.1:" + strconv.Itoa(r.ADBPort) + ":5555/tcp",
		"maclaw.desktop_kind=redroid",
		"maclaw.redroid.device=phone",
		"androidboot.redroid_width=" + strconv.Itoa(r.BootWidth),
		"androidboot.redroid_height=" + strconv.Itoa(r.BootHeight),
		"androidboot.redroid_dpi=420",
		"androidboot.redroid_virtual_camera=1",
		"androidboot.redroid_gpu_mode=guest",
		RedroidGPUModeLabel + "=guest",
		RedroidImage,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "--device") || strings.Contains(joined, "androidboot.redroid_gpu_node=") {
		t.Fatalf("guest mode named a host device: %s", joined)
	}
	guest := r
	guest.GPUMode = "guest"
	guest.GPUNode = "/dev/dri/renderD129"
	guestArgs, err := RedroidRunArgs(guest, "")
	if err != nil {
		t.Fatal(err)
	}
	guestJoined := strings.Join(guestArgs, " ")
	if strings.Contains(guestJoined, "--device") || strings.Contains(guestJoined, "androidboot.redroid_gpu_node=") || strings.Contains(guestJoined, "renderD") {
		t.Fatalf("explicit guest mode named a host device: %s", guestJoined)
	}
	if !strings.Contains(guestJoined, "androidboot.redroid_gpu_mode=guest") {
		t.Fatalf("explicit guest mode missing: %s", guestJoined)
	}
	for _, banned := range []string{"--network", "--cap-drop", "--pids-limit", "--userns"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("empty network contains %s: %s", banned, joined)
		}
	}

	r.Network = "maclaw-redroid"
	args, err = RedroidRunArgs(r, "")
	if err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "--network maclaw-redroid") {
		t.Fatalf("network missing: %s", joined)
	}
	for _, want := range []string{
		"--sysctl net.ipv6.conf.all.disable_ipv6=1",
		"--sysctl net.ipv6.conf.default.disable_ipv6=1",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	for _, banned := range []string{"--cap-drop", "--pids-limit", "--userns"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("redroid network contains %s: %s", banned, joined)
		}
	}
}

func TestRedroidSetOrientationADBArgs(t *testing.T) {
	// Phone, portrait: natural rotation 0, geometry is 1080x2400.
	cmds := RedroidSetOrientationADBArgs(23456, RedroidDevicePhone, RedroidPortrait)
	if len(cmds) != 4 {
		t.Fatalf("want 4 cmds, got %d", len(cmds))
	}
	joined := make([]string, len(cmds))
	for i, c := range cmds {
		joined[i] = strings.Join(c, " ")
		if !strings.HasPrefix(joined[i], "adb -s 127.0.0.1:23456 ") {
			t.Fatalf("cmd %d missing serial: %q", i, joined[i])
		}
	}
	if !strings.Contains(joined[0], "wm size 1080x2400") {
		t.Fatalf("size cmd %q", joined[0])
	}
	if !strings.Contains(joined[1], "wm density 420") {
		t.Fatalf("density cmd %q", joined[1])
	}
	if !strings.Contains(joined[2], "accelerometer_rotation 0") {
		t.Fatalf("accel cmd %q", joined[2])
	}
	if !strings.Contains(joined[3], "user_rotation 0") {
		t.Fatalf("rotation cmd %q", joined[3])
	}

	// Tablet, landscape is the natural orientation; portrait is rotation 1
	// with swapped geometry 1200x1920.
	cmds = RedroidSetOrientationADBArgs(23456, RedroidDeviceTablet, RedroidPortrait)
	joined[0] = strings.Join(cmds[0], " ")
	joined[3] = strings.Join(cmds[3], " ")
	if !strings.Contains(joined[0], "wm size 1200x1920") {
		t.Fatalf("tablet portrait size %q", joined[0])
	}
	if !strings.Contains(joined[3], "user_rotation 1") {
		t.Fatalf("tablet portrait rotation %q", joined[3])
	}
	w, h := RedroidFrame(RedroidDeviceTablet, RedroidPortrait)
	if w != 1200 || h != 1920 {
		t.Fatalf("tablet portrait frame %dx%d", w, h)
	}
	if RedroidOrientationOfRotation(RedroidDeviceTablet, 1) != RedroidPortrait {
		t.Fatal("rotation 1 of a landscape tablet is portrait")
	}
	if RedroidOrientationOfRotation(RedroidDevicePhone, 0) != RedroidPortrait {
		t.Fatal("rotation 0 of a phone stays portrait")
	}
}

func TestRedroidDisableCachedAppsFreezerADBArgs(t *testing.T) {
	cmds := RedroidDisableCachedAppsFreezerADBArgs(23456)
	if len(cmds) != 2 {
		t.Fatalf("want 2 cmds, got %d", len(cmds))
	}
	joined := make([]string, len(cmds))
	for i, c := range cmds {
		joined[i] = strings.Join(c, " ")
		if !strings.HasPrefix(joined[i], "adb -s 127.0.0.1:23456 shell ") {
			t.Fatalf("cmd %d missing serial: %q", i, joined[i])
		}
	}
	if joined[0] != "adb -s 127.0.0.1:23456 shell settings put global cached_apps_freezer disabled" {
		t.Fatalf("settings cmd %q", joined[0])
	}
	if joined[1] != "adb -s 127.0.0.1:23456 shell device_config put activity_manager use_freezer false" {
		t.Fatalf("device_config cmd %q", joined[1])
	}
	// A second call is the same argv. The writes are puts, so re-running
	// them on an already-configured container is idempotent.
	again := RedroidDisableCachedAppsFreezerADBArgs(23456)
	if strings.Join(again[0], " ") != joined[0] || strings.Join(again[1], " ") != joined[1] {
		t.Fatal("freezer argv is not stable across calls")
	}
}

func TestRedroidADBArgsPrefixSerial(t *testing.T) {
	got := RedroidADBArgs(22222, "shell", "wm", "size")
	if len(got) != 6 || got[0] != "adb" || got[1] != "-s" || got[2] != "127.0.0.1:22222" {
		t.Fatalf("args %v", got)
	}
	if got := RedroidADBConnectArgs(22222); strings.Join(got, " ") != "adb connect 127.0.0.1:22222" {
		t.Fatalf("connect %v", got)
	}
	if got := RedroidADBDisconnectArgs(22222); strings.Join(got, " ") != "adb disconnect 127.0.0.1:22222" {
		t.Fatalf("disconnect %v", got)
	}
	if !ValidRedroidADBSerial("127.0.0.1:22222") {
		t.Fatal("serial rejected")
	}
	if ValidRedroidADBSerial("bad serial") {
		t.Fatal("bad serial accepted")
	}
}

func TestRedroidVirtualCameraPushArgs(t *testing.T) {
	args, err := RedroidVirtualCameraPushArgs("maclaw-redroid-abc", `C:\tmp\frame.jpg`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(args, " ") != "cp C:\\tmp\\frame.jpg maclaw-redroid-abc:"+RedroidVirtualCameraPath {
		t.Fatalf("push %v", args)
	}
	if _, err := RedroidVirtualCameraPushArgs("-bad", "frame.jpg"); err == nil {
		t.Fatal("bad container accepted")
	}
	got := RedroidScreencapArgs(22222)
	if strings.Join(got, " ") != "adb -s 127.0.0.1:22222 exec-out screencap -p" {
		t.Fatalf("screencap %v", got)
	}
}

func TestRedroidOpenBudgetOutlastsFirstBoot(t *testing.T) {
	if RedroidFirstBootWait < 3*time.Minute {
		t.Fatalf("first boot wait %s is shorter than redroidBootWait", RedroidFirstBootWait)
	}
	if RedroidOpenBudget <= RedroidFirstBootWait {
		t.Fatalf("open budget %s has no slack over %s", RedroidOpenBudget, RedroidFirstBootWait)
	}
}
