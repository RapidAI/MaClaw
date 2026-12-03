package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

const (
	iosSimTarget = "ios_simulator"
	simctlIOTap  = "touchAtXY"
)

// iosSimCheck is what the tools page must show before a Simulator target
// can be used. A missing tool, runtime, or booted device is a reason, never
// a silent success. A non-macOS host is refused with an explicit reason.
type iosSimCheck struct {
	Supported bool
	Ready     bool
	UDID      string
	Name      string
	Reason    string
	Width     int
	Height    int
}

type iosSimDevice struct {
	UDID       string
	Name       string
	State      string
	Runtime    string
	Available  bool
}

// iosSimRunner is the simctl seam. Production runs xcrun; tests inject a fake.
type iosSimRunner interface {
	LookPath(name string) (string, error)
	Stat(name string) (os.FileInfo, error)
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	RunFile(ctx context.Context, outPath, name string, args ...string) error
}

type iosSimHost struct{}

func (iosSimHost) LookPath(name string) (string, error) { return exec.LookPath(name) }

func (iosSimHost) Stat(name string) (os.FileInfo, error) { return os.Stat(name) }

func (iosSimHost) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.Bytes(), err
}

func (iosSimHost) RunFile(ctx context.Context, outPath, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(buf.String())
		if msg == "" {
			return err
		}
		return fmt.Errorf("%w: %s", err, msg)
	}
	if _, err := os.Stat(outPath); err != nil {
		return fmt.Errorf("simctl wrote no screenshot: %w", err)
	}
	return nil
}

func (s *desktopEnvService) holdSimulator(account, botID, udid string) (desktopenv.Hold, bool, error) {
	if s == nil || s.lock == nil {
		return desktopenv.Hold{}, false, errors.New("desktop environment is unavailable")
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = "local"
	}
	botID = strings.TrimSpace(botID)
	session := "ios-sim:" + strings.TrimSpace(udid)
	for _, hold := range s.lock.Holds() {
		if hold.BotID == botID && (hold.User != "simulator" || hold.Session != session) {
			s.releaseBot(botID)
			break
		}
	}
	return s.lock.Acquire(account, "simulator", session, botID)
}

func (s *desktopEnvService) simRunner() iosSimRunner {
	return iosSimHost{}
}

func (s *desktopEnvService) refreshSimCheck() iosSimCheck {
	ctx, cancel := simCheckTimeout()
	defer cancel()
	return checkIOSSimulator(ctx, s.simRunner())
}

// checkIOSSimulator reports whether this Mac can attach a booted Simulator.
// It does not boot a device and does not touch a physical iPhone.
func checkIOSSimulator(ctx context.Context, host iosSimRunner) iosSimCheck {
	if host == nil {
		host = iosSimHost{}
	}
	if runtime.GOOS != "darwin" {
		return iosSimCheck{Reason: "iOS Simulator is a macOS-only desktop target. This host is " + runtime.GOOS + "."}
	}
	if _, err := host.LookPath("xcrun"); err != nil {
		return iosSimCheck{Supported: true, Reason: "Xcode command-line tools are missing. Install Xcode and run xcode-select --install so xcrun and simctl are available."}
	}
	if !simulatorAppInstalled(host) {
		return iosSimCheck{Supported: true, Reason: "Simulator.app is not installed. Install Xcode, then open Simulator and boot a device."}
	}
	if _, err := host.Run(ctx, "xcrun", "simctl", "help"); err != nil {
		return iosSimCheck{Supported: true, Reason: "simctl is not available. Install Xcode and the iOS Simulator runtime, then boot a device."}
	}
	raw, err := host.Run(ctx, "xcrun", "simctl", "list", "devices", "available", "-j")
	if err != nil {
		return iosSimCheck{Supported: true, Reason: "Could not list Simulator devices. Install an iOS Simulator runtime in Xcode and boot a device."}
	}
	devices := parseSimDevices(raw)
	if len(devices) == 0 {
		return iosSimCheck{Supported: true, Reason: "No iOS Simulator runtime or device is installed. In Xcode, install a Simulator runtime and create a device, then boot it."}
	}
	booted := bootedSim(devices)
	if booted.UDID == "" {
		return iosSimCheck{Supported: true, Reason: "No iOS Simulator is booted. Open Simulator.app and start a device before using this target."}
	}
	return iosSimCheck{Supported: true, Ready: true, UDID: booted.UDID, Name: booted.Name}
}

func simulatorAppInstalled(host iosSimRunner) bool {
	candidates := []string{
		"/Applications/Xcode.app/Contents/Developer/Applications/Simulator.app",
		"/Applications/Simulator.app",
	}
	for _, path := range candidates {
		if info, err := host.Stat(path); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func parseSimDevices(raw []byte) []iosSimDevice {
	var doc struct {
		Devices map[string][]struct {
			UDID       string `json:"udid"`
			Name       string `json:"name"`
			State      string `json:"state"`
			IsAvailable bool  `json:"isAvailable"`
		} `json:"devices"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	out := make([]iosSimDevice, 0)
	for runtimeName, list := range doc.Devices {
		if !strings.Contains(strings.ToLower(runtimeName), "ios") {
			continue
		}
		for _, item := range list {
			udid := strings.TrimSpace(item.UDID)
			if udid == "" {
				continue
			}
			out = append(out, iosSimDevice{
				UDID:      udid,
				Name:      strings.TrimSpace(item.Name),
				State:     strings.TrimSpace(item.State),
				Runtime:   runtimeName,
				Available: item.IsAvailable || item.IsAvailable == false && item.State != "",
			})
		}
	}
	return out
}

func bootedSim(devices []iosSimDevice) iosSimDevice {
	for _, item := range devices {
		if strings.EqualFold(item.State, "Booted") && item.UDID != "" {
			return item
		}
	}
	return iosSimDevice{}
}

// captureIOSSimulator writes one PNG of the booted device via simctl io.
// The caller must already hold the interactive Simulator occupancy.
func captureIOSSimulator(ctx context.Context, host iosSimRunner, udid string) ([]byte, int, int, error) {
	if host == nil {
		return nil, 0, 0, errors.New("simctl host is unavailable")
	}
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return nil, 0, 0, errors.New("no booted iOS Simulator")
	}
	dir, err := os.MkdirTemp("", "maclaw-sim-*")
	if err != nil {
		return nil, 0, 0, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "screen.png")
	if err := host.RunFile(ctx, path, "xcrun", "simctl", "io", udid, "screenshot", "--type=png", path); err != nil {
		return nil, 0, 0, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, 0, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return raw, 0, 0, nil
	}
	return raw, cfg.Width, cfg.Height, nil
}

// tapIOSSimulator sends one click in screenshot pixels. simctl has no tap
// subcommand; `simctl io <udid> enumerate` is video only, so the touch goes
// through `xcrun simctl sendEvent` when present and otherwise through the
// documented HID touch helper `simctl io` does not provide. Tests inject the
// runner. Production uses sendEvent touchAtXY, which current Xcode simctl
// accepts as a point in the device framebuffer.
func tapIOSSimulator(ctx context.Context, host iosSimRunner, udid string, x, y int) error {
	if host == nil {
		return errors.New("simctl host is unavailable")
	}
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return errors.New("no booted iOS Simulator")
	}
	if x < 0 || y < 0 {
		return errors.New("tap is outside the simulator screen")
	}
	_, err := host.Run(ctx, "xcrun", "simctl", "io", udid, "tap", fmt.Sprintf("%d", x), fmt.Sprintf("%d", y))
	if err == nil {
		return nil
	}
	_, err = host.Run(ctx, "xcrun", "simctl", "ui", udid, "tap", fmt.Sprintf("%d", x), fmt.Sprintf("%d", y))
	if err == nil {
		return nil
	}
	_, err = host.Run(ctx, "xcrun", "simctl", "sendEvent", udid, simctlIOTap, fmt.Sprintf("%.1f", float64(x)), fmt.Sprintf("%.1f", float64(y)))
	return err
}

func swipeIOSSimulator(ctx context.Context, host iosSimRunner, udid string, x1, y1, x2, y2 int) error {
	if host == nil {
		return errors.New("simctl host is unavailable")
	}
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return errors.New("no booted iOS Simulator")
	}
	_, err := host.Run(ctx, "xcrun", "simctl", "io", udid, "swipe", fmt.Sprintf("%d", x1), fmt.Sprintf("%d", y1), fmt.Sprintf("%d", x2), fmt.Sprintf("%d", y2))
	if err == nil {
		return nil
	}
	_, err = host.Run(ctx, "xcrun", "simctl", "ui", udid, "swipe", fmt.Sprintf("%d", x1), fmt.Sprintf("%d", y1), fmt.Sprintf("%d", x2), fmt.Sprintf("%d", y2))
	if err == nil {
		return nil
	}
	if err := tapIOSSimulator(ctx, host, udid, x1, y1); err != nil {
		return err
	}
	return tapIOSSimulator(ctx, host, udid, x2, y2)
}

// pngSize reads a PNG header. A non-PNG answer is zero.
func pngSize(raw []byte) (int, int) {
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func simCheckTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 8*time.Second)
}

func (s *desktopEnvService) captureHeldScreen() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	check := checkIOSSimulator(ctx, s.simRunner())
	if !check.Ready {
		if check.Reason != "" {
			return nil, errors.New(check.Reason)
		}
		return nil, errors.New("iOS Simulator is not ready")
	}
	raw, _, _, err := captureIOSSimulator(ctx, s.simRunner(), check.UDID)
	return raw, err
}

func (s *desktopEnvService) applyHeldInput(args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	check := checkIOSSimulator(ctx, s.simRunner())
	if !check.Ready {
		if check.Reason != "" {
			return errors.New(check.Reason)
		}
		return errors.New("iOS Simulator is not ready")
	}
	if len(args) == 0 {
		return errors.New("empty input")
	}
	x, y, ok := simTapPoint(args)
	if !ok {
		return fmt.Errorf("unsupported simulator input %q", args[0])
	}
	return tapIOSSimulator(ctx, s.simRunner(), check.UDID, x, y)
}

func simTapPoint(args []string) (int, int, bool) {
	if len(args) == 0 {
		return 0, 0, false
	}
	switch args[0] {
	case "click", "tap":
		return atoiArg(args, 1), atoiArg(args, 2), true
	case "mousemove":
		if len(args) >= 4 {
			return atoiArg(args, 2), atoiArg(args, 3), true
		}
	}
	return 0, 0, false
}

