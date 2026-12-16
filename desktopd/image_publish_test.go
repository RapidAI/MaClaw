package desktopd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopImageWorkflowPublishesCurrentImage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "desktop-image.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{
		"ghcr.io/rapidai/maclaw-gui",
		"desktopd/image/Dockerfile.v2",
		"packages: write",
		"secrets.GITHUB_TOKEN",
		"workflow_dispatch:",
		"maclaw-gui-v*",
		"IMAGE: ${{ env.IMAGE }}",
		"provenance: false",
		"sbom: false",
		"type=raw,value=2",
		"type=raw,value=latest",
		"aquasecurity/trivy-action",
		"scanners: secret",
		`command -v atril >/dev/null && command -v galculator >/dev/null && command -v zip >/dev/null && command -v 7z >/dev/null`,
		`grep -qx "application/pdf=atril.desktop" /etc/xdg/mimeapps.list`,
		`grep -qx "application/pdf=atril.desktop" /etc/skel/.config/mimeapps.list`,
		`grep -qx "application/pdf=atril.desktop" /home/desktop/.config/mimeapps.list`,
		`test -f /usr/share/themes/MaClaw-Frost/xfwm4/themerc`,
		`grep -qx "active_text_color=#1d1d1f" /usr/share/themes/MaClaw-Frost/xfwm4/themerc`,
		`grep -q "\"HideRestoreDialogEnabled\": true" /etc/chromium/policies/managed/maclaw-agent.json`,
		"command -v xfce4-screenshooter >/dev/null && command -v mpv >/dev/null && command -v pdftotext >/dev/null && command -v pdfinfo >/dev/null",
		"command -v unrar >/dev/null || command -v unrar-free >/dev/null",
		`grep -q "AudioVideo" /usr/share/applications/mpv.desktop`,
		"APP_MENU_FREQUENT_IDS",
		`grep -q "wall=[$]W/maclaw-soft-25[.]jpg" /usr/bin/maclaw-theme-variant`,
		"maclaw-soft-25.jpg",
		".convert(chr(82)+chr(71)+chr(66))",
		"first == chr(24120)+chr(29992)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("desktop-image.yml missing %q", want)
		}
	}
	if strings.Contains(text, "password: ${{ secrets.") && !strings.Contains(text, "password: ${{ secrets.GITHUB_TOKEN }}") {
		t.Fatalf("workflow must log in with GITHUB_TOKEN only, not a stored secret")
	}
	on := text[strings.Index(text, "\non:"):]
	on = on[:strings.Index(on, "\npermissions:")]
	if !strings.Contains(on, "\n    tags:\n") || !strings.Contains(on, "maclaw-gui-v*") {
		t.Fatalf("image release tags should still start this workflow:\n%s", on)
	}
	if strings.Contains(text, `sh -c ". /etc/chromium.d`) || strings.Contains(text, "x-scheme-handler/https=chromium.desktop") || strings.Contains(text, "python3 -c '") {
		t.Fatalf("contract check still has a nested quote or expects a file the image does not write")
	}
}

// dockerfileSplitInstruction applies the legacy/buildx line split: a newline
// ends an instruction even inside quotes, and only a trailing backslash joins
// the next line. It returns the first line that is not a real instruction.
func dockerfileSplitInstruction(text string) string {
	known := map[string]bool{
		"FROM": true, "RUN": true, "CMD": true, "LABEL": true, "EXPOSE": true,
		"ENV": true, "ADD": true, "COPY": true, "ENTRYPOINT": true, "VOLUME": true,
		"USER": true, "WORKDIR": true, "ARG": true, "ONBUILD": true, "STOPSIGNAL": true,
		"HEALTHCHECK": true, "SHELL": true, "MAINTAINER": true,
	}
	var b strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		b.WriteString(line)
		if strings.HasSuffix(strings.TrimRight(line, " \t"), "\\") {
			b.WriteByte(' ')
			continue
		}
		joined := strings.TrimSpace(b.String())
		b.Reset()
		word := strings.ToUpper(strings.Fields(joined)[0])
		if !known[word] {
			return word + ": " + joined
		}
	}
	return ""
}

func TestFrostWindowThemeIsGeneratedFromArc(t *testing.T) {
	xml, err := os.ReadFile("image/theme/xfwm4.xml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(xml), `value="MaClaw-Frost"`) || strings.Contains(string(xml), `value="Arc"`) {
		t.Fatal("xfwm4.xml theme is not MaClaw-Frost")
	}
	variant, err := os.ReadFile("image/theme/maclaw-theme-variant.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(variant)
	if strings.Count(text, "wm=MaClaw-Frost") != 6 || !strings.Contains(text, "wm=Arc-Dark") {
		t.Fatalf("light variants must use MaClaw-Frost and dark must stay Arc-Dark: %s", text)
	}
	docker, err := os.ReadFile("image/Dockerfile.v2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(docker), "COPY theme/write_xfwm4_frost.py /usr/lib/maclaw/write_xfwm4_frost.py") {
		t.Fatal("Dockerfile.v2 does not generate MaClaw-Frost from the build context")
	}
	script, err := os.ReadFile("image/theme/write_xfwm4_frost.py")
	if err != nil {
		t.Fatal(err)
	}
	src := string(script)
	for _, want := range []string{"/usr/share/themes/Arc/xfwm4", "/usr/share/themes/MaClaw-Frost/xfwm4", `ACTIVE_TEXT = "#1d1d1f"`, "close-active.png", "(10, 132, 255)"} {
		if !strings.Contains(src, want) {
			t.Fatalf("frost generator lost %q", want)
		}
	}
	dir := t.TempDir()
	arc := filepath.Join(dir, "Arc", "xfwm4")
	if err := os.MkdirAll(arc, 0o755); err != nil {
		t.Fatal(err)
	}
	themerc := "button_offset=2\nactive_text_color=#70788d\ninactive_text_color=#979dac\nactive_text_shadow_color=#e7e8eb\nframe_border_top=4\n"
	if err := os.WriteFile(filepath.Join(arc, "themerc"), []byte(themerc), 0o644); err != nil {
		t.Fatal(err)
	}
	// Arc title fill #e7e8eb plus the red close glyph. A hand-built PNG would
	// need a valid CRC, so the fixture is written by the same stdlib the image has.
	fixture := exec.Command("python", "-c", `
import struct, sys, zlib
def chunk(tag, payload):
    return struct.pack(">I", len(payload)) + tag + payload + struct.pack(">I", zlib.crc32(tag + payload) & 0xffffffff)
row = b"\x00" + bytes((231, 232, 235, 255, 244, 96, 103, 255))
png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 2, 1, 8, 6, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(row)) + chunk(b"IEND", b"")
open(sys.argv[1], "wb").write(png)
open(sys.argv[2], "wb").write(png)
`, filepath.Join(arc, "title-1-active.png"), filepath.Join(arc, "close-active.png"))
	if raw, err := fixture.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v\n%s", err, raw)
	}
	dest := filepath.Join(dir, "MaClaw-Frost", "xfwm4")
	cmd := exec.Command("python", "image/theme/write_xfwm4_frost.py", arc, dest)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generator failed: %v\n%s", err, raw)
	}
	got, err := os.ReadFile(filepath.Join(dest, "themerc"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "active_text_color=#1d1d1f") || !strings.Contains(string(got), "button_offset=2") || strings.Contains(string(got), "#70788d") {
		t.Fatalf("themerc was not recolored: %s", got)
	}
	painted, err := os.ReadFile(filepath.Join(dest, "title-1-active.png"))
	if err != nil || len(painted) < 8 || string(painted[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("title bar was not rewritten as a PNG")
	}
	again := exec.Command("python", "image/theme/write_xfwm4_frost.py", arc, dest)
	if raw, err = again.CombinedOutput(); err != nil {
		t.Fatalf("generator is not repeatable: %v\n%s", err, raw)
	}
}

func TestDockerfileWallpaperScriptParsesOnLegacyAndBuildx(t *testing.T) {
	body, err := os.ReadFile("image/Dockerfile.v2")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Contains(text, "python3 -c 'import struct,zlib") {
		t.Fatalf("Dockerfile.v2 still embeds the multiline wallpaper generator")
	}
	if bad := dockerfileSplitInstruction(text); bad != "" {
		t.Fatalf("Dockerfile.v2 still has a line the legacy parser treats as an instruction: %s", bad)
	}
	if !strings.Contains(text, "COPY theme/write_gray_gradient.py /usr/lib/maclaw/write_gray_gradient.py") {
		t.Fatalf("Dockerfile.v2 does not copy the wallpaper generator")
	}
	script, err := os.ReadFile("image/theme/write_gray_gradient.py")
	if err != nil {
		t.Fatal(err)
	}
	src := string(script)
	for _, want := range []string{"(x + y) / den", "238, 242, 247", "197, 206, 217", "gray-gradient.png"} {
		if !strings.Contains(src, want) {
			t.Fatalf("wallpaper generator lost the diagonal: %q", want)
		}
	}
	if strings.Contains(src, "Image.rotate") || strings.Contains(src, "-rotate") || strings.Contains(src, "-crop") {
		t.Fatalf("wallpaper generator rotates or crops")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "gray-gradient.png")
	cmd := exec.Command("python", "image/theme/write_gray_gradient.py", out)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generator failed: %v\n%s", err, raw)
	}
	png, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(png) < 1000 || string(png[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("generator did not write a PNG, size=%d", len(png))
	}
	// A smooth gradient compresses far below the raw 6.9MB, so check the
	// IHDR size and the uncompressed corner pixels, not the file size.
	probe := exec.Command("python", "-c", `
import pathlib, struct, sys, zlib
b = pathlib.Path(sys.argv[1]).read_bytes()
w, h = struct.unpack(">II", b[16:24])
assert b[12:16] == b"IHDR" and (w, h) == (1920, 1200), (w, h)
i = 8
parts = []
while i + 8 <= len(b):
    n = struct.unpack(">I", b[i:i+4])[0]
    tag = b[i+4:i+8]
    if tag == b"IDAT":
        parts.append(b[i+8:i+8+n])
    i += 12 + n
raw = zlib.decompress(b"".join(parts))
row = 1 + w * 3
assert raw[1:4] == bytes((238, 242, 247)), raw[1:4]
last = raw[(h - 1) * row + 1 + (w - 1) * 3:][:3]
assert last == bytes((197, 206, 217)), last
`, out)
	if raw, err = probe.CombinedOutput(); err != nil {
		t.Fatalf("wallpaper corners are not the gray-blue diagonal: %v %s", err, raw)
	}
}
