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
