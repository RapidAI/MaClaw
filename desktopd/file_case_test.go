package desktopd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os/exec"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Section 4.2. The control plane asks the in-container file service to read,
// write, list, and return bytes. Offline: no browser, no docker run.
func TestDesktopBotFileCases(t *testing.T) {
	t.Run("file_service_inside_the_container", func(t *testing.T) {
		supervisor, err := os.ReadFile("image/desktop_supervisor.py")
		if err != nil {
			t.Fatal(err)
		}
		text := string(supervisor)
		if !strings.Contains(text, `server.bind(("0.0.0.0", listen_port))`) {
			t.Fatal("in-container gate bind changed")
		}
		if strings.Count(text, "18000 +") != 1 || strings.Contains(text, "18000+") {
			t.Fatal("chrome port formula moved")
		}
		if !strings.Contains(text, "payload = read_deliverable(path, limit)") || !strings.Contains(text, "os.O_NOFOLLOW") {
			t.Fatal("desktop-file link must read through O_NOFOLLOW")
		}

		name := containerName("tenant", "alice")
		var commands [][]string
		var stdin string
		root := t.TempDir()
		svc := &Service{
			ComputerDir: root,
			RunCommand: func(_ context.Context, in io.Reader, args ...string) (string, int, error) {
				commands = append(commands, append([]string(nil), args...))
				if in != nil {
					raw, _ := io.ReadAll(in)
					stdin = string(raw)
				}
				joined := strings.Join(args, " ")
				switch {
				case strings.Contains(joined, " file read "):
					return "hello\n", 0, nil
				case strings.Contains(joined, " file bytes "):
					return base64.StdEncoding.EncodeToString([]byte("%PDF")), 0, nil
				case strings.Contains(joined, " file list "):
					return "total 1\n-rw-r--r-- notes.txt\n", 0, nil
				case strings.Contains(joined, " /desktop_supervisor.py command "):
					return "hi\n", 0, nil
				default:
					return "", 0, nil
				}
			},
		}

		wrote, err := svc.WriteFile(context.Background(), "tenant", "alice", "~/Desktop/a.c", "int main(){}\n")
		if err != nil || !strings.Contains(wrote, "/home/desktop/Desktop/a.c") || stdin != "int main(){}\n" {
			t.Fatalf("write=%q stdin=%q err=%v", wrote, stdin, err)
		}
		assertFileServiceCall(t, commands[0], name, "write", "/home/desktop/Desktop/a.c", 0)

		read, err := svc.ReadFile(context.Background(), "tenant", "alice", "/root/Desktop/a.c")
		if err != nil || read != "hello\n" {
			t.Fatalf("read=%q err=%v", read, err)
		}
		assertFileServiceCall(t, commands[1], name, "read", "/root/Desktop/a.c", desktop.FileReadMax+1)

		listed, err := svc.ListFile(context.Background(), "tenant", "alice", "notes.txt")
		if err != nil || !strings.Contains(listed, "/home/desktop/notes.txt") || !strings.Contains(listed, "notes.txt") {
			t.Fatalf("list=%q err=%v", listed, err)
		}
		assertFileServiceCall(t, commands[2], name, "list", "/home/desktop/notes.txt", 0)

		encoded := base64.StdEncoding.EncodeToString([]byte("%PDF"))
		gotBytes, err := svc.ReadBytes(context.Background(), "tenant", "alice", "~/Desktop/北京天气.pdf")
		if err != nil || gotBytes != encoded {
			t.Fatalf("bytes=%q err=%v", gotBytes, err)
		}
		assertFileServiceCall(t, commands[3], name, "bytes", "/home/desktop/Desktop/北京天气.pdf", desktop.FileBytesMax+1)

		stdin = ""
		edited, err := svc.EditFile(context.Background(), "tenant", "alice", "~/Desktop/a.c", "hello", "hello!")
		if err != nil || !strings.Contains(edited, "/home/desktop/Desktop/a.c") || stdin != "hello!\n" {
			t.Fatalf("edit=%q stdin=%q err=%v", edited, stdin, err)
		}
		assertFileServiceCall(t, commands[4], name, "read", "/home/desktop/Desktop/a.c", desktop.FileContentMax+1)
		assertFileServiceCall(t, commands[5], name, "write", "/home/desktop/Desktop/a.c", 0)

		bash, err := svc.Bash(context.Background(), "tenant", "alice", "echo hi")
		if err != nil || bash != "hi" {
			t.Fatalf("bash=%q err=%v", bash, err)
		}
		bashArgs := strings.Join(commands[6], " ")
		if !strings.Contains(bashArgs, " /desktop_supervisor.py command ") || strings.Contains(bashArgs, " file ") {
			t.Fatalf("bash was sent to the file service: %s", bashArgs)
		}

		before := len(commands)
		if _, err := svc.WriteFile(context.Background(), "tenant", "alice", `C:\Windows\a.c`, "x"); err == nil || len(commands) != before {
			t.Fatalf("host path calls=%d err=%v", len(commands)-before, err)
		}
		for _, args := range commands {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, " rm ") || strings.Contains(joined, " run ") || strings.Contains(joined, " commit ") {
				t.Fatalf("file service rebuilt the container: %s", joined)
			}
		}

		meta, err := svc.ReadComputerMeta("tenant", "alice")
		if err != nil || meta.LastActivity == "" || meta.Generation != 0 || meta.SnapshotID != "" {
			t.Fatalf("meta=%+v err=%v", meta, err)
		}
		raw, err := os.ReadFile(metaPath(t, root))
		if err != nil || strings.Contains(string(raw), "token") {
			t.Fatalf("meta file=%q err=%v", raw, err)
		}

		out := runSupervisorPython(t, `
def walk(path, links, dirs, reals):
    def is_link(cur):
        return cur in links
    def exists(cur):
        return True
    def realpath(cur):
        return reals.get(cur, cur)
    def is_dir(cur):
        return cur in dirs
    try:
        got = sup._walk_deliverable(path, is_link, exists, realpath, is_dir)
    except ValueError as exc:
        return "no " + str(exc)
    return got
home = "/home/desktop"
work = home + "/work/a.txt"
print("plain " + walk(work, set(), set(), {}))
print("file-link " + walk(work, {work}, set(), {work: "/etc/passwd"}))
hop = home + "/work/hop"
escaped = hop + "/secret.txt"
print("dir-link " + walk(escaped, {hop}, {hop}, {hop: "/tmp", escaped: "/tmp/secret.txt"}))
print("outside " + walk("/etc/passwd", set(), set(), {}))
print("hidden " + walk(home + "/work/.secret/a.txt", set(), set(), {}))
print("desktop " + walk(home + "/Desktop/shot.png", set(), set(), {}))
print("downloads " + walk(home + "/Downloads/a.bin", set(), set(), {}))
print("home-link " + walk(work, {home}, set(), {home: "/tmp/elsewhere"}))
print("dotdot " + walk(home + "/work/../Downloads/a.bin", set(), set(), {}))
print("final-escape " + walk(work, set(), set(), {work: "/etc/passwd"}))
print("root-only " + walk(home + "/work", set(), {home + "/work"}, {}))
print("prefix-parent " + walk(work, set(), set(), {home: "/home/desk"}))
print("root-parent " + walk(work, set(), set(), {home: "/"}))
`)
		for _, want := range []string{
			"plain /home/desktop/work/a.txt",
			"file-link no",
			"dir-link no",
			"outside no",
			"hidden no",
			"desktop /home/desktop/Desktop/shot.png",
			"downloads no",
			"home-link no",
			"dotdot no",
			"final-escape no",
			"root-only no",
			"prefix-parent no",
			"root-parent no",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("deliverable walk missing %q\n%s", want, out)
			}
		}
		if runtime.GOOS == "windows" {
			// The remainder creates a symlink and an AF_UNIX X socket under /tmp.
			return
		}

		out = runSupervisorPython(t, `
dest = (tmp / "desk" / "sub" / "a.c").as_posix()
sup.file_write(dest, b"int main(){}\n")
class Chunks:
    def __init__(self):
        self.left = [b"ab", b"c"]
    def read(self, n):
        if not self.left:
            return b""
        return self.left.pop(0)
stream = (tmp / "desk" / "stream.bin").as_posix()
sup.file_write(stream, Chunks())
print("stream " + open(stream, "rb").read().decode())
print("home " + sup.container_path("~/Desktop/a.c"))
print("rel " + sup.container_path("notes.txt"))
print("root " + sup.container_path("/root/Desktop/a.c"))
print("dot " + sup.container_path("../etc/passwd"))
try:
    sup.container_path("C:\\Windows\\a.c")
    print("host accepted")
except ValueError:
    print("host rejected")
print("list " + " ".join(sup.file_list_command("/home/desktop")))
print("bad-op " + str(sup.run_file(["py", "file", "nope", "/home/desktop/a.c"])))
print("bad-path " + str(sup.run_file(["py", "file", "read", "C:\\Windows\\a.c", "4"])))
print("short " + str(sup.run_file(["py", "file", "list"])))
print("cut " + sup.file_read(dest, 4).decode())
print("body " + sup.file_read(dest, 20).decode())
print("b64 " + sup.file_bytes(dest, 20).decode())
home = tmp / "fetchhome"
work = home / "work"
work.mkdir(parents=True)
(work / "ok.txt").write_bytes(b"ok")
secret = tmp / "secret.txt"
secret.write_bytes(b"nope")
link = work / "link"
link.symlink_to(secret)
sup.FILE_HOME = home.as_posix()
downloads = home / "Downloads"
downloads.mkdir()
(downloads / "a.bin").write_bytes(b"down")
tmpf = tmp / "tmpfile.bin"
tmpf.write_bytes(b"temp")
print("bytes-dl " + str(sup.run_file(["py", "file", "bytes", (downloads / "a.bin").as_posix(), "10"])))
print("bytes-tmp " + str(sup.run_file(["py", "file", "bytes", tmpf.as_posix(), "10"])))
print("bytes-symlink " + str(sup.run_file(["py", "file", "bytes", link.as_posix(), "10"])))
print("link-dl " + str(sup.run_file(["py", "file", "link", (downloads / "a.bin").as_posix(), "10"])))
print("link-tmp " + str(sup.run_file(["py", "file", "link", tmpf.as_posix(), "10"])))
print("link-symlink " + str(sup.run_file(["py", "file", "link", link.as_posix(), "10"])))
print("link-kept " + str(sup.run_file(["py", "file", "link", (work / "ok.txt").as_posix(), "10"])))
outside = tmp / "outside-secret.txt"
outside.write_bytes(b"secret-bytes")
hop = work / "hop"
hop.symlink_to(tmp, target_is_directory=True)
print("link-dir " + str(sup.run_file(["py", "file", "link", (hop / "outside-secret.txt").as_posix(), "20"])))
nested = work / "nested"
nested.mkdir()
(nested / "keep.txt").write_bytes(b"kept")
print("link-nested " + str(sup.run_file(["py", "file", "link", (nested / "keep.txt").as_posix(), "10"])))
print("link-dot " + str(sup.run_file(["py", "file", "link", (work / ".hidden.txt").as_posix(), "10"])))
(work / ".hidden.txt").write_bytes(b"hid")
print("link-hidden " + str(sup.run_file(["py", "file", "link", (work / ".hidden.txt").as_posix(), "10"])))
print("parent " + ("1" if (tmp / "desk" / "sub" / "a.c").is_file() else "0"))
print("registry " + ("1" if (sup.ROOT / "registry.json").exists() else "0"))
watch = sup.SentinelDisplay()
client = __import__("socket").socket(__import__("socket").AF_UNIX, __import__("socket").SOCK_STREAM)
client.connect("/tmp/.X11-unix/X%d" % watch.number)
client.close()
import time
time.sleep(0.3)
watch.close()
watch.write("tok")
print("hit " + str(sup.read_sentinel("tok").get("x_client")))
num = watch.number
sock_path = "/tmp/.X11-unix/X%d" % num
open(sock_path, "w").close()
__import__("os").makedirs(sup.SENTINEL_DIR, exist_ok=True)
open(sup.SENTINEL_DIR + "/display-%d.pid" % num, "w").write("999999")
again = sup.SentinelDisplay()
print("reclaim " + str(again.number == num))
again.close()
`)
		for _, want := range []string{
			"home /home/desktop/Desktop/a.c",
			"rel /home/desktop/notes.txt",
			"root /root/Desktop/a.c",
			"dot /home/etc/passwd",
			"host rejected",
			"list ls -la -- /home/desktop",
			"bad-op 2",
			"bad-path 2",
			"short 2",
			"cut int ",
			"body int main(){}\n",
			"stream abc",
			"b64 " + base64.StdEncoding.EncodeToString([]byte("int main(){}\n")),
			"parent 1",
			"registry 0",
			"bytes-dl 0",
			"bytes-tmp 0",
			"bytes-symlink 0",
			"link-dl 2",
			"link-tmp 2",
			"link-symlink 2",
			"link-kept 0",
			"link-dir 2",
			"link-nested 0",
			"link-dot 2",
			"link-hidden 2",
			"hit True",
			"reclaim True",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("supervisor missing %q\n%s", want, out)
			}
		}
	})
}

func TestOfficeCompatFontMapping(t *testing.T) {
	supervisor, err := os.ReadFile("image/desktop_supervisor.py")
	if err != nil {
		t.Fatal(err)
	}
	text := string(supervisor)
	for _, want := range []string{
		`("SimSun", ("Noto Serif CJK SC", "Noto Sans CJK SC"))`,
		`("微软雅黑", ("Noto Sans CJK SC", "Noto Serif CJK SC"))`,
		`("Arial", ("Liberation Sans",))`,
		`/org.openoffice.VCL/FontSubstitutions/zh-CN/`,
		`oor:name="SubstFonts"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("font mapping missing %s", want)
		}
	}
	serif := strings.Index(text, `"SimSun"`)
	sans := strings.Index(text, `"SimHei"`)
	latin := strings.Index(text, `"Arial"`)
	if serif < 0 || sans < serif || latin < sans {
		t.Fatal("font fallback order is not serif, sans, then latin")
	}

	start := strings.Index(text, "OFFICE_COMPAT_MARKER = ")
	end := strings.Index(text, "\ndef ensure_office_compat(")
	if start < 0 || end < start {
		t.Fatal("office compat helpers moved")
	}
	probe := text[start:end] + "\nimport json, sys\nraw = sys.stdin.buffer.read(256 << 10)\ntry:\n    body, changed = office_compat_body(raw.decode('utf-8'))\nexcept UnicodeError:\n    body, changed = office_compat_body('')\nagain, again_changed = office_compat_body(body)\nsys.stdout.buffer.write(json.dumps({'body': body, 'changed': changed, 'stable': again == body and not again_changed}).encode('utf-8'))\n"
	run := func(body string) (string, bool) {
		t.Helper()
		cmd := exec.Command("python3", "-c", probe)
		cmd.Stdin = strings.NewReader(body)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct {
			Body    string `json:"body"`
			Changed bool   `json:"changed"`
			Stable  bool   `json:"stable"`
		}
		if err := json.Unmarshal(out, &decoded); err != nil || !decoded.Stable {
			t.Fatalf("compat body is not idempotent: %s", out)
		}
		return decoded.Body, decoded.Changed
	}

	first, changed := run("")
	if !changed || !strings.Contains(first, "<?xml") || !strings.Contains(first, "</oor:items>") {
		t.Fatalf("empty profile changed=%v body=%q", changed, first)
	}
	if strings.Count(first, "<!-- maclaw-cjk-compat -->") != 1 || strings.Count(first, "<!-- /maclaw-cjk-compat -->") != 1 {
		t.Fatal("marker is not a single closed block")
	}
	if _, changed = run(first); changed {
		t.Fatal("repeat must be a no-op")
	}

	user := `<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<oor:items xmlns:oor="http://openoffice.org/2001/registry">` +
		`<item oor:path="/org.openoffice.Office.Common/Misc"><prop oor:name="Theme" oor:op="fuse"><value>user-theme</value></prop></item>` +
		`<item oor:path="/org.openoffice.VCL/FontSubstitutions/zh-CN/SimSun"><prop oor:name="SubstFonts" oor:op="fuse"><value>User Serif</value></prop></item>` +
		`</oor:items>` + "\n"
	merged, changed := run(user)
	if !changed || !strings.Contains(merged, "user-theme") || !strings.Contains(merged, "User Serif") {
		t.Fatalf("user settings were not kept changed=%v body=%q", changed, merged)
	}
	if strings.Index(merged, "user-theme") > strings.Index(merged, "maclaw-cjk-compat") {
		t.Fatal("user item was moved behind the compat block")
	}
	simsun := strings.Index(merged, "zh-CN/SimSun")
	if simsun < 0 || strings.Contains(merged[simsun:], "Noto Serif CJK SC") && strings.Index(merged[simsun:], "Noto Serif CJK SC") < strings.Index(merged[simsun:], "</item>") {
		t.Fatal("an existing SimSun substitution was overwritten")
	}
	if !strings.Contains(merged, "zh-CN/微软雅黑") {
		t.Fatal("an unmapped face was not added")
	}
	if _, changed = run(merged); changed {
		t.Fatal("merged profile changed again")
	}

	broken := `<oor:items><item oor:path="/org.openoffice.Office.Common/Misc">`
	rebuilt, changed := run(broken)
	if !changed || strings.Contains(rebuilt, "/org.openoffice.Office.Common/Misc") || !strings.HasPrefix(rebuilt, "<?xml") {
		t.Fatalf("broken xml was spliced changed=%v body=%q", changed, rebuilt)
	}
}

func assertFileServiceCall(t *testing.T, args []string, container, op, path string, limit int) {
	t.Helper()
	joined := strings.Join(args, "\x00")
	want := []string{"exec"}
	if op == "write" {
		want = append(want, "-i")
	}
	want = append(want, container, "python3", "/desktop_supervisor.py", "file", op, path)
	if limit > 0 {
		want = append(want, strconv.Itoa(limit))
	}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("file %s args=%v", op, args)
	}
	for _, arg := range args {
		switch arg {
		case "sh", "bash", "head", "ls", "base64", "xdotool", "cat":
			t.Fatalf("host built %s into %s", arg, joined)
		}
	}
}

func metaPath(t *testing.T, root string) string {
	t.Helper()
	key, err := desktop.UserKey("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "computers", "tenant", key, "meta.json")
}
