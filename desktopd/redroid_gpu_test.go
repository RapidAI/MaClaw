package desktopd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

type fakeGPUDirEntry struct {
	name string
	dir  bool
}

func (e fakeGPUDirEntry) Name() string               { return e.name }
func (e fakeGPUDirEntry) IsDir() bool                { return e.dir }
func (e fakeGPUDirEntry) Type() fs.FileMode          { return 0 }
func (e fakeGPUDirEntry) Info() (fs.FileInfo, error) { return nil, errors.New("unused") }

type fakeGPUInfo struct {
	name string
	mode fs.FileMode
	dir  bool
}

func (i fakeGPUInfo) Name() string       { return i.name }
func (i fakeGPUInfo) Size() int64        { return 0 }
func (i fakeGPUInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeGPUInfo) ModTime() time.Time { return time.Time{} }
func (i fakeGPUInfo) IsDir() bool        { return i.dir }
func (i fakeGPUInfo) Sys() any           { return nil }

func gpuProbe(goos string, env map[string]string, nodes map[string]fs.FileInfo, readErr, statErr error) redroidGPUProbe {
	return redroidGPUProbe{
		GOOS: goos,
		Getenv: func(key string) (string, bool) {
			if env == nil {
				return "", false
			}
			value, ok := env[key]
			return value, ok
		},
		ReadDir: func(dir string) ([]fs.DirEntry, error) {
			if dir != redroidDRIDir {
				return nil, os.ErrNotExist
			}
			if readErr != nil {
				return nil, readErr
			}
			out := make([]fs.DirEntry, 0, len(nodes))
			for path := range nodes {
				name := path
				if i := len(redroidDRIDir) + 1; len(path) > i && path[:i] == redroidDRIDir+"/" {
					name = path[i:]
				}
				out = append(out, fakeGPUDirEntry{name: name})
			}
			return out, nil
		},
		Stat: func(path string) (fs.FileInfo, error) {
			info, ok := nodes[path]
			if !ok {
				if statErr != nil {
					return nil, statErr
				}
				return nil, os.ErrNotExist
			}
			return info, nil
		},
		Open: func(path string) error {
			if _, ok := nodes[path]; !ok {
				return os.ErrNotExist
			}
			return nil
		},
	}
}

func TestDetectRedroidGPUHostWhenRenderNodeExists(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/card0":      fakeGPUInfo{name: "card0", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
		t.Fatalf("choice %+v, want host renderD128", got)
	}
}

func TestDetectRedroidGPURequiresLinuxCharDeviceBits(t *testing.T) {
	// A mock that only sets ModeCharDevice is not what Linux Lstat returns
	// for S_IFCHR. Detection must ignore it and keep looking.
	bare := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeCharDevice | 0o660},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, bare, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want host renderD129 after skipping bare ModeCharDevice", got)
	}

	onlyBare := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeCharDevice | 0o660},
	}
	got, err = detectRedroidGPU(gpuProbe("linux", nil, onlyBare, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want guest when the only node lacks ModeDevice", got)
	}
}

func TestDetectRedroidGPUSkipsSymlinkEvenWithDeviceBits(t *testing.T) {
	// Lstat reports a symlink as ModeSymlink, even when the name looks like
	// a render node and the link target would be a character device. The
	// probe must not follow it, and must not treat those extra device bits
	// as a usable node.
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeSymlink | os.ModeDevice | os.ModeCharDevice | 0o777},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want host renderD129 after skipping the symlink", got)
	}
}

func TestDetectRedroidGPUSkipsNonCharacterNodes(t *testing.T) {
	// Linux Lstat never reports a character device as ModeCharDevice alone.
	// A usable mock carries ModeDevice|ModeCharDevice. The other type bits
	// are what a block device, directory, pipe, or socket would report, and
	// detection must skip each of them for the real render node.
	real := fakeGPUInfo{name: "renderD136", mode: os.ModeDevice | os.ModeCharDevice | 0o660}
	if got := real.Mode() & os.ModeType; got != os.ModeDevice|os.ModeCharDevice {
		t.Fatalf("usable mock type bits = %v, want ModeDevice|ModeCharDevice", got)
	}
	cases := []struct {
		name string
		mode fs.FileMode
		dir  bool
	}{
		{"block device", os.ModeDevice | 0o660, false},
		{"directory", os.ModeDir | 0o755, true},
		{"pipe", os.ModeNamedPipe | 0o660, false},
		{"socket", os.ModeSocket | 0o660, false},
	}
	for _, tc := range cases {
		nodes := map[string]fs.FileInfo{
			"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: tc.mode, dir: tc.dir},
			"/dev/dri/renderD136": real,
		}
		got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD136" {
			t.Fatalf("%s choice %+v, want host renderD136", tc.name, got)
		}
	}
}

func TestDetectRedroidGPUGuestWithoutNodeOnLinuxOrWindows(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		got, err := detectRedroidGPU(gpuProbe(goos, nil, nil, os.ErrNotExist, nil))
		if err != nil {
			t.Fatalf("%s: %v", goos, err)
		}
		if got.Mode != redroidGPUModeGuest || got.Node != "" {
			t.Fatalf("%s choice %+v, want guest", goos, got)
		}
	}
}

func TestDetectRedroidGPUIgnoresWindowsEvenIfNodeIsInjected(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("windows", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("windows choice %+v, want guest without reading a node", got)
	}
}

func TestDetectRedroidGPUOverrideBeatsPlatform(t *testing.T) {
	cases := []struct {
		goos string
		raw  string
		want string
	}{
		{"linux", "guest", redroidGPUModeGuest},
		{"linux", " AUTO ", redroidGPUModeGuest},
	}
	for _, tc := range cases {
		env := map[string]string{redroidGPUModeEnv: tc.raw}
		got, err := detectRedroidGPU(gpuProbe(tc.goos, env, nil, os.ErrNotExist, nil))
		if err != nil {
			t.Fatalf("%s %q: %v", tc.goos, tc.raw, err)
		}
		if got.Mode != tc.want || got.Node != "" {
			t.Fatalf("%s %q choice %+v, want %s", tc.goos, tc.raw, got, tc.want)
		}
	}
}

func TestDetectRedroidGPURejectsUnknownOverride(t *testing.T) {
	env := map[string]string{redroidGPUModeEnv: "swiftshader"}
	got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
		return detectRedroidGPU(gpuProbe("linux", env, nil, nil, nil))
	})
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want guest after an illegal mode with no node", got)
	}
	if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "falling back to auto detection") || !strings.Contains(logs, redroidGPUModeEnv) {
		t.Fatalf("illegal mode log = %q", logs)
	}
}

func TestRedroidGPUUsableNodeAcceptsLinuxCharDevice(t *testing.T) {
	// os.Lstat reports S_IFCHR as ModeDevice|ModeCharDevice. The mock must
	// carry that pair itself; Mode() does not fill in a missing bit.
	linuxChar := fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice | 0o660}
	if got := linuxChar.Mode() & os.ModeType; got != os.ModeDevice|os.ModeCharDevice {
		t.Fatalf("mock type bits = %v, want ModeDevice|ModeCharDevice", got)
	}
	if !redroidGPUUsableNode(linuxChar) {
		t.Fatal("linux S_IFCHR (ModeDevice|ModeCharDevice) was rejected")
	}
	bare := fakeGPUInfo{name: "renderD128", mode: os.ModeCharDevice | 0o660}
	if redroidGPUUsableNode(bare) {
		t.Fatal("bare ModeCharDevice is not a Linux character device and was accepted")
	}
	rejected := []struct {
		name string
		info fs.FileInfo
	}{
		{"nil", nil},
		{"symlink", fakeGPUInfo{name: "renderD128", mode: os.ModeSymlink | os.ModeDevice | os.ModeCharDevice | 0o777}},
		{"symlink over device bits", fakeGPUInfo{name: "renderD128", mode: os.ModeSymlink | os.ModeDevice | os.ModeCharDevice}},
		{"block", fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | 0o660}},
		{"file", fakeGPUInfo{name: "renderD128", mode: 0o644}},
		{"directory", fakeGPUInfo{name: "renderD128", mode: os.ModeDir | 0o755, dir: true}},
		{"pipe", fakeGPUInfo{name: "renderD128", mode: os.ModeNamedPipe | 0o660}},
		{"socket", fakeGPUInfo{name: "renderD128", mode: os.ModeSocket | 0o660}},
		{"device and pipe", fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice | os.ModeNamedPipe}},
	}
	for _, tc := range rejected {
		if redroidGPUUsableNode(tc.info) {
			t.Fatalf("%s was accepted", tc.name)
		}
	}
}

func TestDetectRedroidGPUSkipsFileThatOnlyLooksLikeANode(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: 0o644},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD12":  fakeGPUInfo{name: "renderD12", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want host renderD129", got)
	}
}

func TestDetectRedroidGPUReadErrorIsNotGuest(t *testing.T) {
	got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
		return detectRedroidGPU(gpuProbe("linux", nil, nil, errors.New("permission denied"), nil))
	})
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want warned guest, not a refused open", got)
	}
	if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "falling back to guest") || !strings.Contains(logs, "permission denied") {
		t.Fatalf("read error log = %q", logs)
	}
}

func TestDetectRedroidGPUOnlyRenderD129(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/card1":      fakeGPUInfo{name: "card1", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want host renderD129", got)
	}
}

func TestDetectRedroidGPUPicksLowestRenderNodeNumber(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD130": fakeGPUInfo{name: "renderD130", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Node != "/dev/dri/renderD128" {
		t.Fatalf("choice %+v, want the lowest render node", got)
	}
}

func TestDetectRedroidGPUGuestWhenNoRenderNodeRemains(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/card0":      fakeGPUInfo{name: "card0", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/controlD64": fakeGPUInfo{name: "controlD64", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD12":  fakeGPUInfo{name: "renderD12", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want guest", got)
	}
}

func TestDetectRedroidGPUNonLinuxFallsBackToGuest(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	for _, goos := range []string{"windows", "darwin", "freebsd"} {
		got, err := detectRedroidGPU(gpuProbe(goos, nil, nodes, nil, nil))
		if err != nil {
			t.Fatalf("%s: %v", goos, err)
		}
		if got.Mode != redroidGPUModeGuest || got.Node != "" {
			t.Fatalf("%s choice %+v, want guest", goos, got)
		}
	}
}

func TestDetectRedroidGPUForcedGuestIgnoresNode(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	env := map[string]string{redroidGPUModeEnv: "guest", redroidGPUNodeEnv: "/dev/dri/renderD128"}
	got, err := detectRedroidGPU(gpuProbe("linux", env, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want guest without a node", got)
	}
}

func TestDetectRedroidGPUForcedHostUsesCustomNode(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	env := map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/dev/dri/renderD129"}
	got, err := detectRedroidGPU(gpuProbe("linux", env, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want the custom node", got)
	}
}

func TestDetectRedroidGPUForcedHostWithoutCustomNodeDetects(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	env := map[string]string{redroidGPUModeEnv: "host"}
	got, err := detectRedroidGPU(gpuProbe("windows", env, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want detected host node", got)
	}
}

func TestDetectRedroidGPUSkipsStatUnavailableNode(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
		"/dev/dri/renderD129": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	for _, statErr := range []error{
		&os.PathError{Op: "lstat", Path: "/dev/dri/renderD128", Err: syscall.EBUSY},
		&os.PathError{Op: "lstat", Path: "/dev/dri/renderD128", Err: syscall.ENODEV},
		&os.PathError{Op: "lstat", Path: "/dev/dri/renderD128", Err: syscall.ENXIO},
		&os.PathError{Op: "lstat", Path: "/dev/dri/renderD128", Err: syscall.ELOOP},
	} {
		probe := gpuProbe("linux", nil, nodes, nil, nil)
		probe.Stat = func(path string) (fs.FileInfo, error) {
			if path == "/dev/dri/renderD128" {
				return nil, statErr
			}
			info, ok := nodes[path]
			if !ok {
				return nil, os.ErrNotExist
			}
			return info, nil
		}
		got, err := detectRedroidGPU(probe)
		if err != nil {
			t.Fatalf("stat %v: %v", statErr, err)
		}
		if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
			t.Fatalf("stat %v choice %+v, want renderD129", statErr, got)
		}
	}
}

func TestDetectRedroidGPUSkipsBusyNode(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
		"/dev/dri/renderD129": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	for _, openErr := range []error{syscall.EBUSY, syscall.ENODEV, syscall.ENXIO, syscall.ELOOP} {
		probe := gpuProbe("linux", nil, nodes, nil, nil)
		probe.Open = func(path string) error {
			if path == "/dev/dri/renderD128" {
				return &os.PathError{Op: "open", Path: path, Err: openErr}
			}
			return nil
		}
		got, err := detectRedroidGPU(probe)
		if err != nil {
			t.Fatalf("open %v: %v", openErr, err)
		}
		if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
			t.Fatalf("open %v choice %+v, want renderD129", openErr, got)
		}
	}
}

func TestDetectRedroidGPUOpenIOErrorStopsScan(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
		"/dev/dri/renderD129": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	probe.Open = func(path string) error {
		if path == "/dev/dri/renderD128" {
			return &os.PathError{Op: "open", Path: path, Err: syscall.EIO}
		}
		return nil
	}

	got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
		return detectRedroidGPU(probe)
	})
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want guest; an I/O error must stop the scan instead of using renderD129", got)
	}
	if !strings.Contains(logs, "renderD128") || !strings.Contains(logs, "input/output error") || !strings.Contains(logs, "falling back to guest") {
		t.Fatalf("I/O scan log = %q", logs)
	}
	if strings.Count(logs, "selected guest; render node scan failed: ") != 1 || !strings.Contains(logs, "input/output error") {
		t.Fatalf("selection log dropped the scan error:\n%s", logs)
	}
}

func TestDetectRedroidGPUSkipsUnopenableNode(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
		"/dev/dri/renderD129": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	probe.Open = func(path string) error {
		if path == "/dev/dri/renderD128" {
			return os.ErrPermission
		}
		return nil
	}

	got, err := detectRedroidGPU(probe)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("unopenable lowest node = %+v, want renderD129", got)
	}
}

func TestDetectRedroidGPUForcedNodeMustBeOpenable(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD129": fakeGPUInfo{mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	for _, openErr := range []error{os.ErrPermission, syscall.EBUSY, syscall.ENODEV, syscall.ENXIO, syscall.ELOOP} {
		probe := gpuProbe("linux", map[string]string{
			redroidGPUModeEnv: redroidGPUModeHost,
			redroidGPUNodeEnv: "/dev/dri/renderD129",
		}, nodes, nil, nil)
		probe.Open = func(string) error { return openErr }

		got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
			return detectRedroidGPU(probe)
		})
		if got.Mode != redroidGPUModeGuest || got.Node != "" || !got.Forced {
			t.Fatalf("open %v choice %+v, want forced guest when the named node cannot be opened", openErr, got)
		}
		if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "falling back to guest") || !strings.Contains(logs, redroidGPUNodeEnv) || !strings.Contains(logs, openErr.Error()) {
			t.Fatalf("open %v unopenable forced node log = %q", openErr, logs)
		}
	}
}

func TestDetectRedroidGPURejectsIllegalModeAndNode(t *testing.T) {
	char := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/tmp/renderD128":     fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	file := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: 0o644},
	}
	cases := []struct {
		name  string
		env   map[string]string
		nodes map[string]fs.FileInfo
		mode  string
		node  string
		want  string
	}{
		{"mode", map[string]string{redroidGPUModeEnv: "swiftshader"}, char, redroidGPUModeHost, "/dev/dri/renderD128", "falling back to auto detection"},
		{"outside dri", map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/tmp/renderD128"}, char, redroidGPUModeGuest, "", "falling back to guest"},
		{"parent", map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/dev/dri/../dri/renderD128"}, char, redroidGPUModeGuest, "", "falling back to guest"},
		{"card", map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/dev/dri/card0"}, char, redroidGPUModeGuest, "", "falling back to guest"},
		{"not a device", map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/dev/dri/renderD128"}, file, redroidGPUModeGuest, "", "falling back to guest"},
	}
	for _, tc := range cases {
		got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
			return detectRedroidGPU(gpuProbe("linux", tc.env, tc.nodes, nil, nil))
		})
		if got.Mode != tc.mode || got.Node != tc.node {
			t.Fatalf("%s choice %+v, want %s %q", tc.name, got, tc.mode, tc.node)
		}
		if !strings.Contains(logs, "WARN") || !strings.Contains(logs, tc.want) {
			t.Fatalf("%s log = %q", tc.name, logs)
		}
	}
}

func TestRedroidGPUDockerArgs(t *testing.T) {
	host, err := redroidGPUDockerArgs(redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(host, " ") != "--device /dev/dri/renderD128:/dev/dri/renderD128 androidboot.redroid_gpu_mode=host androidboot.redroid_gpu_node=/dev/dri/renderD128" {
		t.Fatalf("host args %v", host)
	}
	other, err := redroidGPUDockerArgs(redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD129"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(other, " ") != "--device /dev/dri/renderD129:/dev/dri/renderD129 androidboot.redroid_gpu_mode=host androidboot.redroid_gpu_node=/dev/dri/renderD129" {
		t.Fatalf("non-default node args %v", other)
	}
	if strings.Contains(strings.Join(other, " "), "renderD128") {
		t.Fatalf("renderD129 was rewritten to renderD128: %v", other)
	}
	guest, err := redroidGPUDockerArgs(redroidGPUChoice{Mode: redroidGPUModeGuest})
	if err != nil {
		t.Fatal(err)
	}
	if len(guest) != 0 {
		t.Fatalf("guest args %v, want none", guest)
	}
	if _, err := redroidGPUDockerArgs(redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/card0"}); err == nil {
		t.Fatal("card node accepted as a device")
	}
	if _, err := redroidGPUDockerArgs(redroidGPUChoice{Mode: redroidGPUModeAuto}); err == nil {
		t.Fatal("unresolved auto accepted")
	}
}

func TestApplyRedroidGPUArgsAssemblesDeviceAndKeepsExistingSpec(t *testing.T) {
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: "tenant", DesktopUser: desktop.BotDesktopUser("alice", "bot_1"),
		DesktopType: "android_phone",
	})
	if err != nil {
		t.Fatal(err)
	}
	base, err := desktop.RedroidRunArgs(resolved, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := applyRedroidGPUArgs(base, resolved.Spec.Image, redroidGPUChoice{
		Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128",
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, " ")
	for _, want := range []string{
		"--device /dev/dri/renderD128:/dev/dri/renderD128",
		"androidboot.redroid_gpu_mode=host",
		"androidboot.redroid_gpu_node=/dev/dri/renderD128",
		"--privileged",
		"--volume " + resolved.Volume + ":/data",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "androidboot.redroid_gpu_mode=guest") {
		t.Fatalf("guest mode was left in place: %s", joined)
	}
	imageAt := indexArg(got, resolved.Spec.Image)
	deviceAt := indexArg(got, "--device")
	if deviceAt < 0 || imageAt < 0 || deviceAt > imageAt || got[deviceAt+1] != "/dev/dri/renderD128:/dev/dri/renderD128" {
		t.Fatalf("device is not before the image: %v", got)
	}

	again, err := applyRedroidGPUArgs(got, resolved.Spec.Image, redroidGPUChoice{
		Mode: redroidGPUModeHost, Node: "/dev/dri/renderD129",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(again, " ") != joined {
		t.Fatalf("existing gpu spec was rewritten: %s", strings.Join(again, " "))
	}
	for _, lookalike := range []string{
		"androidboot.redroid_gpu_mode=hostility",
		"androidboot.redroid_gpu_mode=host=extra",
	} {
		planted := append([]string{}, base...)
		for i, arg := range planted {
			if arg == "androidboot.redroid_gpu_mode=guest" {
				planted[i] = lookalike
			}
		}
		fixed, err := applyRedroidGPUArgs(planted, resolved.Spec.Image, redroidGPUChoice{
			Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128",
		})
		if err != nil {
			t.Fatalf("%s: %v", lookalike, err)
		}
		if !strings.Contains(strings.Join(fixed, " "), "androidboot.redroid_gpu_mode=host ") || strings.Contains(strings.Join(fixed, " "), lookalike) {
			t.Fatalf("%s was treated as an already-applied host spec: %s", lookalike, strings.Join(fixed, " "))
		}
	}

	guest, err := applyRedroidGPUArgs(base, resolved.Spec.Image, redroidGPUChoice{Mode: redroidGPUModeGuest})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(guest, " ") != strings.Join(base, " ") {
		t.Fatalf("guest changed an existing argv")
	}
}

func TestRunRedroidPassesDetectedGPUToDocker(t *testing.T) {
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: "tenant", DesktopUser: desktop.BotDesktopUser("alice", "bot_1"),
		DesktopType: "android_phone", Image: "maclaw-redroid:12",
	})
	if err != nil {
		t.Fatal(err)
	}
	withBinderMount(t)
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	var got []string
	svc := &Service{
		redroidGPU: &probe,
		Run: func(_ context.Context, args ...string) (string, error) {
			got = append([]string{}, args...)
			return "redroid-id", nil
		},
	}
	if err := svc.runRedroid(context.Background(), resolved); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, " ")
	for _, want := range []string{
		"--device /dev/dri/renderD128:/dev/dri/renderD128",
		"androidboot.redroid_gpu_mode=host",
		"androidboot.redroid_gpu_node=/dev/dri/renderD128",
		desktop.RedroidGPUModeLabel + "=host",
		desktop.RedroidGPUNodeLabel + "=/dev/dri/renderD128",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("docker args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "androidboot.redroid_gpu_mode=guest") {
		t.Fatalf("guest mode reached docker: %s", joined)
	}

	// An integrated GPU that is not renderD128 must stay on the selected node.
	igpu := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	forced := gpuProbe("linux", map[string]string{
		redroidGPUModeEnv: redroidGPUModeHost,
		redroidGPUNodeEnv: "/dev/dri/renderD129",
	}, igpu, nil, nil)
	svc.redroidGPU = &forced
	got = nil
	if err := svc.runRedroid(context.Background(), resolved); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(got, " ")
	for _, want := range []string{
		"--device /dev/dri/renderD129:/dev/dri/renderD129",
		"androidboot.redroid_gpu_mode=host",
		"androidboot.redroid_gpu_node=/dev/dri/renderD129",
		desktop.RedroidGPUNodeLabel + "=/dev/dri/renderD129",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("igpu docker args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "renderD128") || strings.Contains(joined, "androidboot.redroid_gpu_mode=guest") {
		t.Fatalf("igpu node was rewritten: %s", joined)
	}

	guestProbe := gpuProbe("windows", nil, nodes, nil, nil)
	svc.redroidGPU = &guestProbe
	got = nil
	if err := svc.runRedroid(context.Background(), resolved); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(got, " ")
	if strings.Contains(joined, "--device") || !strings.Contains(joined, "androidboot.redroid_gpu_mode=guest") {
		t.Fatalf("guest docker args %s", joined)
	}
	if !strings.Contains(joined, desktop.RedroidGPUModeLabel+"=guest") {
		t.Fatalf("guest label missing: %s", joined)
	}
}

func TestOpenRedroidRecreatesWhenHostGPUAppears(t *testing.T) {
	spec := Spec{
		TenantID: "tenant", UserID: "alice", BotID: "bot_1",
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
	}
	resolved, err := desktop.NormalizeRedroidSpec(redroidSpecOf(spec))
	if err != nil {
		t.Fatal(err)
	}
	withBinderMount(t)
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	var dockerCalls []string
	svc := &Service{
		redroidGPU:      &probe,
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
		Run: func(_ context.Context, args ...string) (string, error) {
			dockerCalls = append(dockerCalls, strings.Join(args, " "))
			if len(args) > 0 && args[0] == "inspect" && args[len(args)-1] == resolved.Container {
				// A container created before host detection: no GPU labels,
				// which this path treats as guest.
				return "true|" + resolved.Spec.Image + "|" + string(resolved.Kind) + "|" +
					string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort), nil
			}
			if len(args) > 0 && args[0] == "image" {
				return "sha256:redroid", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "already connected to " + args[2], nil
			}
			return "", nil
		},
	}
	if _, err := svc.openRedroidSession(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(dockerCalls, "\n")
	if !strings.Contains(joined, "rm -f") || !strings.Contains(joined, "run -d") {
		t.Fatalf("guest container was not recreated for a host GPU:\n%s", joined)
	}
	if !strings.Contains(joined, "androidboot.redroid_gpu_mode=host") || !strings.Contains(joined, "--device /dev/dri/renderD128:/dev/dri/renderD128") {
		t.Fatalf("recreate did not pass the host node:\n%s", joined)
	}

	dockerCalls = nil
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		dockerCalls = append(dockerCalls, strings.Join(args, " "))
		if len(args) > 0 && args[0] == "inspect" && args[len(args)-1] == resolved.Container {
			return "true|" + resolved.Spec.Image + "|" + string(resolved.Kind) + "|" +
				string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort) + "|host|/dev/dri/renderD128", nil
		}
		return "", nil
	}
	if _, err := svc.openRedroidSession(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(dockerCalls, "\n")
	if strings.Contains(joined, "rm -f") || strings.Contains(joined, "run -d") {
		t.Fatalf("matching host GPU recreated the container:\n%s", joined)
	}
	if strings.Contains(joined, "volume rm") {
		t.Fatalf("data volume was removed:\n%s", joined)
	}
}

func TestRedroidGPURecreateReasonComparesRecordedSpec(t *testing.T) {
	host := redroidState{Exists: true, GPUMode: "host", GPUNode: "/dev/dri/renderD128"}
	guest := redroidState{Exists: true, GPUMode: "guest"}
	unlabeled := redroidState{Exists: true}
	staleGuest := redroidState{Exists: true, GPUMode: "guest", GPUNode: "/dev/dri/renderD129"}
	blankHost := redroidState{Exists: true, GPUMode: "host", GPUNode: "<no value>"}

	if got := redroidGPURecreateReason(host, redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128"}); got != "" {
		t.Fatalf("matching host spec recreated: %q", got)
	}
	if got := redroidGPURecreateReason(guest, redroidGPUChoice{Mode: redroidGPUModeGuest}); got != "" {
		t.Fatalf("matching guest spec recreated: %q", got)
	}
	if got := redroidGPURecreateReason(unlabeled, redroidGPUChoice{Mode: redroidGPUModeGuest}); got != "" {
		t.Fatalf("unlabeled guest was treated as a mode change: %q", got)
	}
	if got := redroidGPURecreateReason(staleGuest, redroidGPUChoice{Mode: redroidGPUModeGuest}); got != "" {
		t.Fatalf("guest label with a leftover node recreated: %q", got)
	}
	if got := redroidGPURecreateReason(redroidState{}, redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128"}); got != "" {
		t.Fatalf("missing container was a recreate: %q", got)
	}

	if got := redroidGPURecreateReason(guest, redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128"}); !strings.Contains(got, "gpu mode changed from guest to host") {
		t.Fatalf("guest to host: %q", got)
	}
	if got := redroidGPURecreateReason(unlabeled, redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD129"}); !strings.Contains(got, "guest to host") {
		t.Fatalf("unlabeled guest to host: %q", got)
	}
	if got := redroidGPURecreateReason(host, redroidGPUChoice{Mode: redroidGPUModeGuest, Forced: true}); !strings.Contains(got, "gpu mode changed from host to guest") {
		t.Fatalf("forced guest did not replace host: %q", got)
	}
	if got := redroidGPURecreateReason(blankHost, redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128", StickyNode: true}); !strings.Contains(got, "gpu node changed") {
		t.Fatalf("blank host node was not replaced: %q", got)
	}
	sticky := redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD129", Forced: true, StickyNode: true}
	if got := redroidGPURecreateReason(host, sticky); !strings.Contains(got, "renderD128") || !strings.Contains(got, "renderD129") {
		t.Fatalf("forced node change: %q", got)
	}

	// A probe that names another node, or that briefly cannot open the
	// recorded one, must not delete the container. The next open can see
	// the first node again, and recreating both ways is the loop.
	flicker := redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD129"}
	if got := redroidGPURecreateReason(host, flicker); got != "" {
		t.Fatalf("automatic node flicker recreated: %q", got)
	}
	if got := redroidGPURecreateReason(host, redroidGPUChoice{Mode: redroidGPUModeGuest}); got != "" {
		t.Fatalf("automatic guest fallback deleted a host container: %q", got)
	}
	back := redroidGPURecreateReason(host, flicker)
	again := redroidGPURecreateReason(redroidState{Exists: true, GPUMode: "host", GPUNode: "/dev/dri/renderD129"}, redroidGPUChoice{Mode: redroidGPUModeHost, Node: "/dev/dri/renderD128"})
	if back != "" || again != "" {
		t.Fatalf("node flicker loops: %q then %q", back, again)
	}
}

func TestOpenRedroidDoesNotRecreateOnGPUProbeFlicker(t *testing.T) {
	spec := Spec{
		TenantID: "tenant", UserID: "alice", BotID: "bot_1",
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
	}
	resolved, err := desktop.NormalizeRedroidSpec(redroidSpecOf(spec))
	if err != nil {
		t.Fatal(err)
	}
	withBinderMount(t)
	inspect := "true|" + resolved.Spec.Image + "|" + string(resolved.Kind) + "|" +
		string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort) + "|host|/dev/dri/renderD128"
	probe := gpuProbe("linux", nil, map[string]fs.FileInfo{
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}, nil, nil)
	var dockerCalls []string
	svc := &Service{
		redroidGPU:      &probe,
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
		Run: func(_ context.Context, args ...string) (string, error) {
			dockerCalls = append(dockerCalls, strings.Join(args, " "))
			if len(args) > 0 && args[0] == "inspect" && args[len(args)-1] == resolved.Container {
				return inspect, nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "already connected to " + args[2], nil
			}
			return "", nil
		},
	}
	if _, err := svc.openRedroidSession(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(dockerCalls, "\n")
	if strings.Contains(joined, "rm -f") || strings.Contains(joined, "run -d") || strings.Contains(joined, "volume rm") {
		t.Fatalf("probe flicker removed the container or its volume:\n%s", joined)
	}

	dockerCalls = nil
	forced := gpuProbe("linux", map[string]string{
		redroidGPUModeEnv: redroidGPUModeHost,
		redroidGPUNodeEnv: "/dev/dri/renderD129",
	}, map[string]fs.FileInfo{
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}, nil, nil)
	svc.redroidGPU = &forced
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		dockerCalls = append(dockerCalls, strings.Join(args, " "))
		if len(args) > 0 && args[0] == "inspect" && args[len(args)-1] == resolved.Container {
			return inspect, nil
		}
		if len(args) > 0 && args[0] == "image" {
			return "sha256:redroid", nil
		}
		return "", nil
	}
	if _, err := svc.openRedroidSession(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(dockerCalls, "\n")
	if !strings.Contains(joined, "rm -f "+resolved.Container) || !strings.Contains(joined, "androidboot.redroid_gpu_node=/dev/dri/renderD129") {
		t.Fatalf("forced node change did not recreate onto renderD129:\n%s", joined)
	}
	if strings.Contains(joined, "volume rm") {
		t.Fatalf("forced recreate removed the data volume:\n%s", joined)
	}
}

func withBinderMount(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mounts")
	if err := os.WriteFile(path, []byte("none "+binderFSPath+" binder rw 0 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := binderFSMountsFile
	binderFSMountsFile = path
	t.Cleanup(func() { binderFSMountsFile = prev })
}

func indexArg(args []string, want string) int {
	for i, arg := range args {
		if arg == want {
			return i
		}
	}
	return -1
}

func TestRedroidGPURenderNodeName(t *testing.T) {
	for _, name := range []string{"renderD128", "renderD129", "renderD136", "renderD1000"} {
		if !redroidGPURenderNodeName(name) {
			t.Fatalf("%s rejected", name)
		}
	}
	for _, name := range []string{"card0", "renderD12", "renderD", "renderD0128", "renderD128a", "controlD64"} {
		if redroidGPURenderNodeName(name) {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestDetectRedroidGPUFallsBackByNumberAcrossVendors(t *testing.T) {
	// renderD1000 sorts before renderD128 as text. Intel, AMD, and other
	// DRM nodes must be ordered by minor number, and a missing or
	// unreadable preferred node falls through to the next higher one.
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD136":  fakeGPUInfo{name: "renderD136", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD130":  fakeGPUInfo{name: "renderD130", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129":  fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD1000": fakeGPUInfo{name: "renderD1000", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/card0":       fakeGPUInfo{name: "card0", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want numeric minimum renderD129", got)
	}

	delete(nodes, "/dev/dri/renderD129")
	nodes["/dev/dri/renderD128"] = fakeGPUInfo{name: "renderD128", mode: os.ModeSymlink | 0o777}
	got, err = detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD130" {
		t.Fatalf("choice %+v, want fallback past symlink renderD128", got)
	}
}

func TestDetectRedroidGPUSkipsUnreadableNode(t *testing.T) {
	probe := gpuProbe("linux", nil, map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}, nil, nil)
	stat := probe.Stat
	probe.Stat = func(path string) (fs.FileInfo, error) {
		if path == "/dev/dri/renderD128" {
			return nil, os.ErrPermission
		}
		return stat(path)
	}
	got, err := detectRedroidGPU(probe)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want fallback after permission error", got)
	}
}

func TestDetectRedroidGPUEnvCaseAndIllegalValues(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD136": fakeGPUInfo{name: "renderD136", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnv: " Host ",
		redroidGPUNodeEnv: " /dev/dri/renderD136 ",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD136" {
		t.Fatalf("choice %+v, want trimmed host override", got)
	}
	for _, raw := range []string{"HOSTX", "auto-host", "render"} {
		got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
			return detectRedroidGPU(gpuProbe("linux", map[string]string{redroidGPUModeEnv: raw}, nodes, nil, nil))
		})
		if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
			t.Fatalf("mode %q choice %+v, want auto host after the warning", raw, got)
		}
		if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "falling back to auto detection") {
			t.Fatalf("mode %q log = %q", raw, logs)
		}
	}
	for _, raw := range []string{"/dev/dri/renderD0128", "/dev/dri/renderD128\x00", "/dev/dri/./renderD128", "renderD128"} {
		env := map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: raw}
		got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
			return detectRedroidGPU(gpuProbe("linux", env, nodes, nil, nil))
		})
		if got.Mode != redroidGPUModeGuest || got.Node != "" {
			t.Fatalf("node %q choice %+v, want warned guest fallback", raw, got)
		}
		if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "falling back to guest") || !strings.Contains(logs, redroidGPUNodeEnv) {
			t.Fatalf("node %q log = %q", raw, logs)
		}
	}
}

func TestDetectRedroidGPUAliasFallsBackWhenPrimaryUnset(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnvAlias: "host",
		redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("choice %+v, want alias host renderD129", got)
	}

	got, err = detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnvAlias: "guest",
		redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want alias guest without a node", got)
	}
}

func TestDetectRedroidGPUPrimaryBeatsAlias(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	// A set primary wins even when blank or illegal. Mode and node are
	// independent, so a set primary mode does not hide an alias node.
	got, err := detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnv:      "guest",
		redroidGPUModeEnvAlias: "host",
		redroidGPUNodeEnv:      "/dev/dri/renderD128",
		redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want primary guest over alias host", got)
	}

	got, err = detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnv:      "host",
		redroidGPUModeEnvAlias: "guest",
		redroidGPUNodeEnv:      "/dev/dri/renderD128",
		redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
		t.Fatalf("choice %+v, want primary node over alias node", got)
	}

	got, err = detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnv:      "",
		redroidGPUModeEnvAlias: "guest",
		redroidGPUNodeEnv:      "",
		redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
		t.Fatalf("choice %+v, want blank primary to detect, not the alias", got)
	}
}

func TestDetectRedroidGPUAliasErrorNamesTheAlias(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
		return detectRedroidGPU(gpuProbe("linux", map[string]string{
			redroidGPUModeEnvAlias: "swiftshader",
		}, nodes, nil, nil))
	})
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
		t.Fatalf("alias mode choice %+v, want auto host after the warning", got)
	}
	if !strings.Contains(logs, "WARN") || !strings.Contains(logs, redroidGPUModeEnvAlias) || strings.Contains(logs, redroidGPUModeEnv+"=") {
		t.Fatalf("alias mode log = %q", logs)
	}
	got, logs = captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
		return detectRedroidGPU(gpuProbe("linux", map[string]string{
			redroidGPUModeEnvAlias: "host",
			redroidGPUNodeEnvAlias: "/tmp/renderD128",
		}, nodes, nil, nil))
	})
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("alias node choice %+v, want warned guest fallback", got)
	}
	if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "falling back to guest") || !strings.Contains(logs, redroidGPUNodeEnvAlias) || strings.Contains(logs, redroidGPUNodeEnv+"=") {
		t.Fatalf("alias node log = %q", logs)
	}
}

func TestDetectRedroidGPUForcedOpenErrorStaysInSelectionLog(t *testing.T) {
	node := "/dev/dri/renderD129"
	cases := []struct {
		name string
		err  error
	}{
		{"permission", os.ErrPermission},
		{"busy", syscall.EBUSY},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nodes := map[string]fs.FileInfo{
				node: fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
			}
			probe := gpuProbe("linux", map[string]string{
				redroidGPUModeEnv: "host",
				redroidGPUNodeEnv: node,
			}, nodes, nil, nil)
			probe.Open = func(path string) error {
				if path == node {
					return tc.err
				}
				return os.ErrNotExist
			}
			got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
				return detectRedroidGPU(probe)
			})
			if got.Mode != redroidGPUModeGuest || got.Node != "" || !got.Forced || got.StickyNode {
				t.Fatalf("choice %+v, want forced guest without a sticky node", got)
			}
			want := tc.err.Error()
			if strings.Count(logs, "WARN") != 1 || !strings.Contains(logs, want) || !strings.Contains(logs, "falling back to guest") {
				t.Fatalf("warn log = %q, want one line containing %q", logs, want)
			}
			if strings.Count(logs, "selected guest; forced host has no usable node: ") != 1 || !strings.Contains(logs, want) {
				t.Fatalf("selection log dropped the open error:\n%s", logs)
			}
		})
	}
}

func TestDetectRedroidGPUForcedHostWithoutNodeFallsBackToGuest(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		info fs.FileInfo
	}{
		{"no node", map[string]string{redroidGPUModeEnv: "host"}, nil},
		{"missing", map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/dev/dri/renderD129"}, nil},
		{"symlink", map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/dev/dri/renderD129"}, fakeGPUInfo{name: "renderD129", mode: os.ModeSymlink | os.ModeDevice | os.ModeCharDevice}},
		{"not a device", map[string]string{redroidGPUModeEnv: "host", redroidGPUNodeEnv: "/dev/dri/renderD129"}, fakeGPUInfo{name: "renderD129", mode: 0o644}},
	}
	for _, tc := range cases {
		var nodes map[string]fs.FileInfo
		if tc.info != nil {
			nodes = map[string]fs.FileInfo{"/dev/dri/renderD129": tc.info}
		}
		got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
			return detectRedroidGPU(gpuProbe("linux", tc.env, nodes, os.ErrNotExist, nil))
		})
		if got.Mode != redroidGPUModeGuest || got.Node != "" {
			t.Fatalf("%s choice %+v, want guest", tc.name, got)
		}
		if !strings.Contains(logs, "WARN") || !strings.Contains(logs, "falling back to guest") {
			t.Fatalf("%s log = %q", tc.name, logs)
		}
	}
}

func captureRedroidGPULogs(t *testing.T, fn func() (redroidGPUChoice, error)) (redroidGPUChoice, string) {
	t.Helper()
	// Each assertion wants the first emission of its own line. Production
	// still prints a given line once per process; this reset only isolates
	// tests that share that process.
	redroidGPUForgetSeen()
	redroidGPUForgetCache()
	t.Cleanup(func() {
		redroidGPUForgetSeen()
		redroidGPUForgetCache()
	})
	var buf bytes.Buffer
	stop := redroidGPUCaptureNotes(&buf)
	t.Cleanup(stop)
	got, err := fn()
	if err != nil {
		t.Fatalf("gpu detection returned %v; a bad override must not fail container startup", err)
	}
	return got, buf.String()
}

func TestDetectRedroidGPULogsOncePerResult(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	redroidGPUForgetSeen()
	redroidGPUForgetCache()
	t.Cleanup(func() {
		redroidGPUForgetSeen()
		redroidGPUForgetCache()
	})

	var buf bytes.Buffer
	stop := redroidGPUCaptureNotes(&buf)
	t.Cleanup(stop)

	hostProbe := gpuProbe("linux", nil, nodes, nil, nil)
	for i := 0; i < 3; i++ {
		got, err := detectRedroidGPU(hostProbe)
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
			t.Fatalf("host probe %d choice %+v", i, got)
		}
	}
	logs := buf.String()
	wantHost := "[desktopd] redroid gpu: selected host node /dev/dri/renderD128; detected host render node"
	if strings.Count(logs, wantHost) != 1 {
		t.Fatalf("host selection logged %d times, want 1:\n%s", strings.Count(logs, wantHost), logs)
	}

	buf.Reset()
	aliasProbe := gpuProbe("linux", map[string]string{
		redroidGPUModeEnvAlias: "guest",
	}, nodes, nil, nil)
	for i := 0; i < 3; i++ {
		got, err := detectRedroidGPU(aliasProbe)
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode != redroidGPUModeGuest || !got.Forced {
			t.Fatalf("alias probe %d choice %+v, want forced guest", i, got)
		}
	}
	logs = buf.String()
	wantAlias := "[desktopd] redroid gpu: " + redroidGPUModeEnv + " is unset; using alias " + redroidGPUModeEnvAlias
	wantGuest := "[desktopd] redroid gpu: selected guest; forced guest (" + redroidGPUModeEnvAlias + ")"
	if strings.Count(logs, wantAlias) != 1 {
		t.Fatalf("alias hint logged %d times, want 1:\n%s", strings.Count(logs, wantAlias), logs)
	}
	if strings.Count(logs, wantGuest) != 1 {
		t.Fatalf("guest selection logged %d times, want 1:\n%s", strings.Count(logs, wantGuest), logs)
	}

	buf.Reset()
	fallbackProbe := gpuProbe("linux", map[string]string{
		redroidGPUModeEnv: "host",
		redroidGPUNodeEnv: "/tmp/renderD128",
	}, nodes, nil, nil)
	for i := 0; i < 3; i++ {
		got, err := detectRedroidGPU(fallbackProbe)
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode != redroidGPUModeGuest || got.Node != "" {
			t.Fatalf("fallback probe %d choice %+v, want guest", i, got)
		}
	}
	logs = buf.String()
	if strings.Count(logs, "WARN") != 1 || strings.Count(logs, "falling back to guest") != 1 {
		t.Fatalf("fallback warning logged more than once:\n%s", logs)
	}
	if strings.Count(logs, "selected guest; forced host has no usable node: "+redroidGPUNodeEnv+"="+`"`+"/tmp/renderD128"+`"`+": host render node must be an absolute path under /dev/dri") != 1 {
		t.Fatalf("fallback selection logged more than once:\n%s", logs)
	}
	if strings.Count(logs, "\n") > 2 {
		t.Fatalf("fallback produced extra lines:\n%s", logs)
	}
}

func TestDetectRedroidGPUDoesNotShareClosureCache(t *testing.T) {
	host := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	none := map[string]fs.FileInfo{}
	redroidGPUForgetCache()
	t.Cleanup(redroidGPUForgetCache)

	first, err := detectRedroidGPU(gpuProbe("linux", nil, host, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	second, err := detectRedroidGPU(gpuProbe("linux", nil, none, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if first.Mode != redroidGPUModeHost || first.Node != "/dev/dri/renderD128" {
		t.Fatalf("first choice %+v, want host renderD128", first)
	}
	if second.Mode != redroidGPUModeGuest || second.Node != "" {
		t.Fatalf("second choice %+v, want guest; a different closure must not reuse the first result", second)
	}
}

func TestDetectRedroidGPUCachesResultUntilTTL(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	var reads atomic.Int32
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	baseRead := probe.ReadDir
	probe.ReadDir = func(dir string) ([]fs.DirEntry, error) {
		reads.Add(1)
		return baseRead(dir)
	}
	redroidGPUForgetCache()
	t.Cleanup(redroidGPUForgetCache)
	clock := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	redroidGPUShared.mu.Lock()
	prevNow := redroidGPUShared.now
	redroidGPUShared.now = func() time.Time { return clock }
	redroidGPUShared.mu.Unlock()
	t.Cleanup(func() {
		redroidGPUShared.mu.Lock()
		redroidGPUShared.now = prevNow
		redroidGPUShared.mu.Unlock()
	})

	svc := &Service{redroidGPU: &probe}
	first, err := svc.detectRedroidGPU()
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.detectRedroidGPU()
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("cached choice %+v, first %+v", second, first)
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("cached probe read /dev/dri %d times, want 1", got)
	}

	clock = clock.Add(redroidGPUCacheTTL + time.Millisecond)
	if _, err := svc.detectRedroidGPU(); err != nil {
		t.Fatal(err)
	}
	if got := reads.Load(); got != 2 {
		t.Fatalf("expired probe read /dev/dri %d times, want 2", got)
	}
}

func TestDetectRedroidGPUConcurrentProbeSharesOneScan(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}
	var reads atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	baseRead := probe.ReadDir
	probe.ReadDir = func(dir string) ([]fs.DirEntry, error) {
		reads.Add(1)
		once.Do(func() { close(started) })
		<-release
		return baseRead(dir)
	}
	redroidGPUForgetCache()
	redroidGPUForgetSeen()
	t.Cleanup(func() {
		redroidGPUForgetCache()
		redroidGPUForgetSeen()
	})

	var buf bytes.Buffer
	stop := redroidGPUCaptureNotes(&buf)
	t.Cleanup(stop)

	svc := &Service{redroidGPU: &probe}
	const n = 8
	errc := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := svc.detectRedroidGPU()
			if err != nil {
				errc <- err
				return
			}
			if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
				errc <- fmt.Errorf("choice %+v", got)
			}
		}()
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not start")
	}
	// Let the other callers join the in-flight probe before it finishes.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Error(err)
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("concurrent probe scanned /dev/dri %d times, want 1", got)
	}
	want := "[desktopd] redroid gpu: selected host node /dev/dri/renderD128; detected host render node"
	if strings.Count(buf.String(), want) != 1 {
		t.Fatalf("concurrent selection logged %d times, want 1:\n%s", strings.Count(buf.String(), want), buf.String())
	}
}

func TestDetectRedroidGPUIntelRenderD128(t *testing.T) {
	// Intel iGPU publishes renderD128. card0 and controlD64 sit beside it
	// and must not be selected, and a later AMD-style node must not win
	// while 128 is usable.
	nodes := map[string]fs.FileInfo{
		"/dev/dri/card0":      fakeGPUInfo{name: "card0", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/controlD64": fakeGPUInfo{name: "controlD64", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice | 0o660},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" || got.Forced || got.StickyNode {
		t.Fatalf("choice %+v, want automatic Intel host renderD128", got)
	}
}

func TestDetectRedroidGPUAMDRenderD129(t *testing.T) {
	// AMD and other integrated GPUs publish renderD129 when renderD128 is
	// absent, a symlink, not a character device, or not openable. The
	// display nodes next to it are not a fallback.
	nodes := map[string]fs.FileInfo{
		"/dev/dri/card0":      fakeGPUInfo{name: "card0", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/card1":      fakeGPUInfo{name: "card1", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeSymlink | 0o777},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("symlink renderD128 choice %+v, want AMD host renderD129", got)
	}

	nodes["/dev/dri/renderD128"] = fakeGPUInfo{name: "renderD128", mode: 0o644}
	got, err = detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("file renderD128 choice %+v, want AMD host renderD129", got)
	}

	nodes["/dev/dri/renderD128"] = fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice | 0o660}
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	probe.Open = func(path string) error {
		if path == "/dev/dri/renderD128" {
			return os.ErrPermission
		}
		return nil
	}
	got, err = detectRedroidGPU(probe)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" {
		t.Fatalf("unreadable renderD128 choice %+v, want AMD host renderD129", got)
	}
}

func TestDetectRedroidGPUSortsMultipleNodesByDRMNumber(t *testing.T) {
	// Text order puts renderD1000 before renderD128 and renderD99 after
	// renderD129. DRM minor order is the opposite, and a name below 128
	// is not a render node at all.
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD1000": fakeGPUInfo{name: "renderD1000", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD99":   fakeGPUInfo{name: "renderD99", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129":  fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD128":  fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD130":  fakeGPUInfo{name: "renderD130", mode: os.ModeDevice | os.ModeCharDevice},
	}
	got, err := detectRedroidGPU(gpuProbe("linux", nil, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" {
		t.Fatalf("choice %+v, want numeric minimum renderD128", got)
	}
	if redroidGPURenderNodeName("renderD99") || redroidGPURenderNodeName("renderD0128") || redroidGPURenderNodeName("renderD-128") {
		t.Fatalf("a minor below 128, a leading zero, or a sign was accepted as a render node")
	}
}

func TestDetectRedroidGPUScanSkipsUnsafeNodes(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128":    fakeGPUInfo{name: "renderD128", mode: os.ModeSymlink | 0o777},
		"/dev/dri/../renderD129": fakeGPUInfo{name: "../renderD129", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129/x":  fakeGPUInfo{name: "renderD129/x", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD130":    fakeGPUInfo{name: "renderD130", mode: 0o644},
		"/dev/dri/renderD136":    fakeGPUInfo{name: "renderD136", mode: os.ModeDevice | os.ModeCharDevice | 0o660},
	}
	probe := gpuProbe("linux", nil, nodes, nil, nil)
	baseStat := probe.Stat
	probe.Stat = func(path string) (fs.FileInfo, error) {
		if path == "/dev/dri/renderD136" {
			return nil, os.ErrPermission
		}
		return baseStat(path)
	}
	got, err := detectRedroidGPU(probe)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeGuest || got.Node != "" {
		t.Fatalf("choice %+v, want guest after symlink, traversal, file, and permission skips", got)
	}
}

func TestDetectRedroidGPUForcedNodeRejectsTraversalSymlinkAndNonDevice(t *testing.T) {
	char := fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice | 0o660}
	cases := []struct {
		name string
		node string
		info fs.FileInfo
		open error
		stat error
		want string
	}{
		{"parent", "/dev/dri/../dri/renderD128", char, nil, nil, "falling back to guest"},
		{"dot", "/dev/dri/./renderD128", char, nil, nil, "falling back to guest"},
		{"nul", "/dev/dri/renderD128\x00", char, nil, nil, "falling back to guest"},
		{"outside", "/tmp/renderD128", char, nil, nil, "falling back to guest"},
		{"relative", "renderD128", char, nil, nil, "falling back to guest"},
		{"leading zero", "/dev/dri/renderD0128", char, nil, nil, "falling back to guest"},
		{"below 128", "/dev/dri/renderD127", char, nil, nil, "falling back to guest"},
		{"symlink", "/dev/dri/renderD129", fakeGPUInfo{name: "renderD129", mode: os.ModeSymlink | os.ModeDevice | os.ModeCharDevice}, nil, nil, "falling back to guest"},
		{"block", "/dev/dri/renderD129", fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | 0o660}, nil, nil, "falling back to guest"},
		{"file", "/dev/dri/renderD129", fakeGPUInfo{name: "renderD129", mode: 0o644}, nil, nil, "falling back to guest"},
		{"directory", "/dev/dri/renderD129", fakeGPUInfo{name: "renderD129", mode: os.ModeDir | 0o755, dir: true}, nil, nil, "falling back to guest"},
		{"pipe", "/dev/dri/renderD129", fakeGPUInfo{name: "renderD129", mode: os.ModeNamedPipe | 0o660}, nil, nil, "falling back to guest"},
		{"socket", "/dev/dri/renderD129", fakeGPUInfo{name: "renderD129", mode: os.ModeSocket | 0o660}, nil, nil, "falling back to guest"},
		{"permission", "/dev/dri/renderD129", char, os.ErrPermission, nil, "falling back to guest"},
		{"missing", "/dev/dri/renderD129", nil, nil, os.ErrNotExist, "falling back to guest"},
	}
	for _, tc := range cases {
		var nodes map[string]fs.FileInfo
		if tc.info != nil {
			nodes = map[string]fs.FileInfo{tc.node: tc.info}
		}
		probe := gpuProbe("linux", map[string]string{
			redroidGPUModeEnv: "host",
			redroidGPUNodeEnv: tc.node,
		}, nodes, nil, tc.stat)
		if tc.open != nil {
			probe.Open = func(string) error { return tc.open }
		}
		got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
			return detectRedroidGPU(probe)
		})
		if got.Mode != redroidGPUModeGuest || got.Node != "" {
			t.Fatalf("%s choice %+v, want guest", tc.name, got)
		}
		if !strings.Contains(logs, "WARN") || !strings.Contains(logs, tc.want) || !strings.Contains(logs, redroidGPUNodeEnv) {
			t.Fatalf("%s log = %q", tc.name, logs)
		}
	}
}

func TestDetectRedroidGPUPrimaryAndAliasAreIndependent(t *testing.T) {
	nodes := map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}
	// A set primary mode does not hide an unset primary node, so the node
	// alias still names the AMD node. The reverse is also true: a set
	// primary node is not replaced when only the mode comes from the alias.
	got, err := detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnv:      "host",
		redroidGPUModeEnvAlias: "guest",
		redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD129" || !got.StickyNode {
		t.Fatalf("choice %+v, want primary host with alias node renderD129", got)
	}

	got, err = detectRedroidGPU(gpuProbe("linux", map[string]string{
		redroidGPUModeEnvAlias: "host",
		redroidGPUNodeEnv:      "/dev/dri/renderD128",
		redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
	}, nodes, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" || !got.StickyNode {
		t.Fatalf("choice %+v, want alias host with primary node renderD128", got)
	}

	// A blank primary is set. It must not be filled from the alias, and an
	// illegal primary must not be repaired by a legal alias either.
	got, logs := captureRedroidGPULogs(t, func() (redroidGPUChoice, error) {
		return detectRedroidGPU(gpuProbe("linux", map[string]string{
			redroidGPUModeEnv:      "swiftshader",
			redroidGPUModeEnvAlias: "guest",
			redroidGPUNodeEnv:      "/dev/dri/../dri/renderD129",
			redroidGPUNodeEnvAlias: "/dev/dri/renderD129",
		}, nodes, nil, nil))
	})
	if got.Mode != redroidGPUModeHost || got.Node != "/dev/dri/renderD128" || got.StickyNode {
		t.Fatalf("choice %+v, want auto host after ignored alias repair", got)
	}
	if !strings.Contains(logs, "falling back to auto detection") || strings.Contains(logs, "using alias") {
		t.Fatalf("illegal primary log = %q", logs)
	}
}

func TestOpenRedroidDoesNotRecreateWhenProbeSwapsNodes(t *testing.T) {
	spec := Spec{
		TenantID: "tenant", UserID: "alice", BotID: "bot_1",
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
	}
	resolved, err := desktop.NormalizeRedroidSpec(redroidSpecOf(spec))
	if err != nil {
		t.Fatal(err)
	}
	withBinderMount(t)
	inspect := func(node string) string {
		return "true|" + resolved.Spec.Image + "|" + string(resolved.Kind) + "|" +
			string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort) + "|host|" + node
	}
	var dockerCalls []string
	open := func(probe redroidGPUProbe, recorded string) {
		t.Helper()
		dockerCalls = nil
		svc := &Service{
			redroidGPU:      &probe,
			fdroidHook:      func(int) {},
			adbKeyboardHook: func(int) {},
			browserHook:     func(int) {},
			Run: func(_ context.Context, args ...string) (string, error) {
				dockerCalls = append(dockerCalls, strings.Join(args, " "))
				if len(args) > 0 && args[0] == "inspect" && args[len(args)-1] == resolved.Container {
					return inspect(recorded), nil
				}
				return "", nil
			},
			RunHost: func(_ context.Context, args ...string) (string, error) {
				if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
					return "already connected to " + args[2], nil
				}
				return "", nil
			},
		}
		if _, err := svc.openRedroidSession(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
	}
	assertKept := func(label string) {
		t.Helper()
		joined := strings.Join(dockerCalls, "\n")
		if strings.Contains(joined, "rm -f") || strings.Contains(joined, "run -d") || strings.Contains(joined, "volume rm") {
			t.Fatalf("%s recreated the container or removed its volume:\n%s", label, joined)
		}
	}

	intel := gpuProbe("linux", nil, map[string]fs.FileInfo{
		"/dev/dri/renderD128": fakeGPUInfo{name: "renderD128", mode: os.ModeDevice | os.ModeCharDevice},
	}, nil, nil)
	amd := gpuProbe("linux", nil, map[string]fs.FileInfo{
		"/dev/dri/renderD129": fakeGPUInfo{name: "renderD129", mode: os.ModeDevice | os.ModeCharDevice},
	}, nil, nil)
	none := gpuProbe("linux", nil, nil, os.ErrNotExist, nil)

	open(amd, "/dev/dri/renderD128")
	assertKept("probe moved from renderD128 to renderD129")
	open(intel, "/dev/dri/renderD129")
	assertKept("probe moved back from renderD129 to renderD128")
	open(none, "/dev/dri/renderD128")
	assertKept("probe fell back to guest")
	open(intel, "/dev/dri/renderD128")
	assertKept("probe recovered the recorded Intel node")
}
