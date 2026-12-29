package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

const (
	iosSimTargetKind     = "ios_simulator"
	iosSimSessionUser    = "ios-simulator"
	iosSimSessionPrefix  = "sim:"
	iosSimCheckTimeout   = 8 * time.Second
	iosSimCaptureTimeout = 12 * time.Second
	iosSimGestureTimeout = 8 * time.Second
)

// iosSimCheck is the tools-page fact for a booted iOS Simulator. It never
// starts a device, captures a physical iPhone, or installs an app.
// Devices are every Booted iOS simulator. A single one is selected
// automatically; more than one stays unselected until the person picks a UDID.
// Shutdown is the name list of devices that are not running, for the hint
// only. Inspect never boots them.
type iosSimCheck struct {
	Available bool
	UDID      string
	Name      string
	Runtime   string
	Reason    string
	Gesture   bool
	Devices   []iosSimDevice
	Shutdown  []string
}

type iosSimDevice struct {
	UDID    string
	Name    string
	Runtime string
	State   string
}

type iosSimRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

type iosSimDevicesJSON struct {
	Devices map[string][]struct {
		UDID  string `json:"udid"`
		Name  string `json:"name"`
		State string `json:"state"`
	} `json:"devices"`
}

func (s *desktopEnvService) iosSim() iosSimCheck {
	if s == nil {
		return iosSimCheck{Reason: "iOS Simulator is unavailable"}
	}
	s.mu.Lock()
	run := s.simRun
	goos := s.simGOOS
	s.mu.Unlock()
	if run == nil {
		run = runXcrun
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	return inspectIOSSimulator(context.Background(), goos, run)
}

func inspectIOSSimulator(ctx context.Context, goos string, run iosSimRunner) iosSimCheck {
	if run == nil {
		run = runXcrun
	}
	if goos != "darwin" {
		return iosSimCheck{Reason: "iOS Simulator is only available on macOS"}
	}
	if _, err := run(ctx, "xcrun", "simctl", "help"); err != nil {
		return iosSimCheck{Reason: "Xcode command line tools are missing (xcrun simctl)"}
	}
	raw, err := run(ctx, "xcrun", "simctl", "list", "devices", "available", "-j")
	if err != nil {
		return iosSimCheck{Reason: "cannot list booted iOS Simulators"}
	}
	booted, shutdown := splitIOSSims(raw)
	if len(booted) == 0 {
		return iosSimCheck{Reason: shutdownSimReason(shutdown), Shutdown: shutdown}
	}
	check := iosSimCheck{Available: true, Devices: booted, Shutdown: shutdown}
	if len(booted) == 1 {
		check.UDID = booted[0].UDID
		check.Name = booted[0].Name
		check.Runtime = booted[0].Runtime
	} else {
		check.Reason = "choose a booted iOS Simulator"
	}
	if _, err := run(ctx, "xcrun", "simctl", "help", "sendEvent"); err != nil {
		check.Gesture = false
		return check
	}
	check.Gesture = true
	return check
}

func firstBootedIOSSim(raw []byte) (iosSimDevice, bool) {
	booted, _ := splitIOSSims(raw)
	if len(booted) == 0 {
		return iosSimDevice{}, false
	}
	return booted[0], true
}

func splitIOSSims(raw []byte) (booted []iosSimDevice, shutdown []string) {
	var parsed iosSimDevicesJSON
	if json.Unmarshal(raw, &parsed) != nil {
		return nil, nil
	}
	booted = make([]iosSimDevice, 0, 2)
	shutdown = make([]string, 0)
	for runtimeName, devices := range parsed.Devices {
		if !iosSimRuntime(runtimeName) {
			continue
		}
		label := iosSimRuntimeLabel(runtimeName)
		for _, device := range devices {
			udid := strings.TrimSpace(device.UDID)
			name := strings.TrimSpace(device.Name)
			if !iosSimUDID(udid) || name == "" {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(device.State), "Booted") {
				booted = append(booted, iosSimDevice{
					UDID:    udid,
					Name:    name,
					Runtime: label,
					State:   "Booted",
				})
				continue
			}
			shutdown = append(shutdown, name+" ("+label+")")
		}
	}
	sort.Slice(booted, func(i, j int) bool { return booted[i].UDID < booted[j].UDID })
	sort.Strings(shutdown)
	return booted, shutdown
}

func simDevicesJSON(devices []iosSimDevice) []DesktopEnvSimDevice {
	if len(devices) == 0 {
		return nil
	}
	out := make([]DesktopEnvSimDevice, 0, len(devices))
	for _, device := range devices {
		out = append(out, DesktopEnvSimDevice{UDID: device.UDID, Name: device.Name, Runtime: device.Runtime})
	}
	return out
}

func shutdownSimReason(names []string) string {
	if len(names) == 0 {
		return "no booted iOS Simulator; start one in Simulator.app"
	}
	shown := names
	if len(shown) > 8 {
		shown = shown[:8]
	}
	return "no booted iOS Simulator; start one in Simulator.app: " + strings.Join(shown, ", ")
}

func iosSimRuntime(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "ios") && !strings.Contains(lower, "watchos") && !strings.Contains(lower, "tvos")
}

func iosSimRuntimeLabel(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndex(name, "."); i >= 0 && i+1 < len(name) {
		return name[i+1:]
	}
	return name
}

func iosSimUDID(udid string) bool {
	parts := strings.Split(udid, "-")
	if len(parts) != 5 {
		return false
	}
	want := []int{8, 4, 4, 4, 12}
	for i, part := range parts {
		if len(part) != want[i] {
			return false
		}
		for _, r := range part {
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
				return false
			}
		}
	}
	return true
}

func iosSimSessionID(udid string) string {
	return iosSimSessionPrefix + strings.TrimSpace(udid)
}

// prepareIOSSimulator locks the booted simulator for bot. It does not boot a
// device. A bot that already holds another interactive session gets
// ErrSessionBusy and must release that hold first.
func (s *desktopEnvService) prepareIOSSimulator(account, botID string) (iosSimCheck, desktopenv.Hold, bool, error) {
	check := s.iosSim()
	if !check.Available {
		reason := check.Reason
		if reason == "" {
			reason = "iOS Simulator is unavailable"
		}
		return check, desktopenv.Hold{}, false, errors.New(reason)
	}
	if s == nil || s.lock == nil {
		return check, desktopenv.Hold{}, false, errors.New("desktop environment is unavailable")
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = "local"
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		botID = "viewer"
	}
	sessionID := iosSimSessionID(check.UDID)
	hold, granted, err := s.lock.Acquire(account, iosSimSessionUser, sessionID, botID)
	if err != nil {
		return check, desktopenv.Hold{}, false, err
	}
	if !granted {
		hold, _ = s.lock.Holder(account, iosSimSessionUser, sessionID)
		return check, hold, false, nil
	}
	return check, hold, true, nil
}

func (s *desktopEnvService) simHeldBy(account, botID, udid string) bool {
	if s == nil || s.lock == nil || !iosSimUDID(udid) || strings.TrimSpace(botID) == "" {
		return false
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = "local"
	}
	holder, held := s.lock.Holder(account, iosSimSessionUser, iosSimSessionID(udid))
	return held && holder.BotID == strings.TrimSpace(botID)
}

func (s *desktopEnvService) simHeldBot(botID, udid string) bool {
	if s == nil || s.lock == nil || !iosSimUDID(udid) {
		return false
	}
	botID = strings.TrimSpace(botID)
	want := iosSimSessionID(udid)
	for _, hold := range s.lock.Holds() {
		if hold.BotID == botID && hold.User == iosSimSessionUser && hold.Session == want {
			return true
		}
	}
	return false
}

func (s *desktopEnvService) captureIOSSim(ctx context.Context, udid string) ([]byte, error) {
	if !iosSimUDID(udid) {
		return nil, errors.New("ios simulator udid is invalid")
	}
	dir, err := os.MkdirTemp("", "maclaw-ios-sim-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "frame.png")
	run := s.simRunner()
	ctx, cancel := context.WithTimeout(ctx, iosSimCaptureTimeout)
	defer cancel()
	if _, err := run(ctx, "xcrun", "simctl", "io", udid, "screenshot", path); err != nil {
		return nil, fmt.Errorf("ios simulator screenshot failed: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, errors.New("ios simulator screenshot is not a png")
	}
	return raw, nil
}

func (s *desktopEnvService) gestureIOSSim(ctx context.Context, udid string, args []string) error {
	if !iosSimUDID(udid) {
		return errors.New("ios simulator udid is invalid")
	}
	cmd, err := iosSimGestureArgs(udid, args)
	if err != nil {
		return err
	}
	run := s.simRunner()
	ctx, cancel := context.WithTimeout(ctx, iosSimGestureTimeout)
	defer cancel()
	if _, err := run(ctx, cmd[0], cmd[1:]...); err != nil {
		return fmt.Errorf("ios simulator gesture failed: %w", err)
	}
	return nil
}

// iosSimGestureArgs builds xcrun simctl sendEvent. simctl has no documented
// touch subcommand on older Xcode; callers must check Gesture before sending.
func iosSimGestureArgs(udid string, args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, errors.New("empty input")
	}
	base := []string{"xcrun", "simctl", "sendEvent", udid}
	switch args[0] {
	case "click":
		if len(args) < 3 {
			return nil, errors.New("click requires x y")
		}
		return append(base, "tap", strconv.Itoa(atoiArg(args, 1)), strconv.Itoa(atoiArg(args, 2))), nil
	case "scroll":
		if len(args) < 4 {
			return nil, errors.New("scroll requires x y dy")
		}
		x, y, dy := atoiArg(args, 1), atoiArg(args, 2), atoiArg(args, 3)
		return append(base, "swipe", strconv.Itoa(x), strconv.Itoa(y), strconv.Itoa(x), strconv.Itoa(y-dy)), nil
	case "swipe":
		if len(args) < 5 {
			return nil, errors.New("swipe requires x1 y1 x2 y2")
		}
		return append(base, "swipe",
			strconv.Itoa(atoiArg(args, 1)), strconv.Itoa(atoiArg(args, 2)),
			strconv.Itoa(atoiArg(args, 3)), strconv.Itoa(atoiArg(args, 4))), nil
	default:
		return nil, fmt.Errorf("unsupported ios simulator input %q", args[0])
	}
}

func (s *desktopEnvService) simRunner() iosSimRunner {
	if s == nil {
		return runXcrun
	}
	s.mu.Lock()
	run := s.simRun
	s.mu.Unlock()
	if run == nil {
		return runXcrun
	}
	return run
}

func runXcrun(ctx context.Context, name string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, iosSimCheckTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.Bytes(), nil
}

func desktopEnvTarget(explicit string, r *http.Request) string {
	target := strings.TrimSpace(explicit)
	if target == "" && r != nil && r.URL != nil {
		target = r.URL.Query().Get("target")
	}
	if target == "" && r != nil && r.Body != nil && r.Method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err == nil {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var in struct {
				Target string `json:"target"`
			}
			_ = json.Unmarshal(raw, &in)
			target = in.Target
		}
	}
	return strings.ToLower(strings.TrimSpace(target))
}

func (s *desktopEnvService) frameTicketItem(r *http.Request) (frameTicket, bool) {
	if s == nil || r == nil || r.URL == nil {
		return frameTicket{}, false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "frame" {
		return frameTicket{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.tickets[parts[3]]
	if !ok || !time.Now().Before(item.Until) {
		return frameTicket{}, false
	}
	return item, true
}

// simulatorNote is the tools-page line. A usable simulator stays quiet unless
// the current simctl cannot inject gestures.
func simulatorNote(check iosSimCheck) string {
	if len(check.Devices) > 1 && strings.TrimSpace(check.UDID) == "" {
		return "choose a booted iOS Simulator"
	}
	if check.Available && check.Gesture {
		return ""
	}
	if check.Available {
		return "Screenshot only; this simctl cannot inject gestures."
	}
	return strings.TrimSpace(check.Reason)
}

func (s *desktopEnvService) writeIOSSimSession(w http.ResponseWriter, account, botID string) {
	check, hold, granted, err := s.prepareIOSSimulator(account, botID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if account == "" {
		account = "local"
	}
	s.mu.Lock()
	addr := ""
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	s.mu.Unlock()
	novnc := ""
	if granted && addr != "" {
		ticket := s.mintFrameTicketFor(iosSimTargetKind, check.UDID, botID)
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + ticket + "/view.html"
	}
	writeDesktopJSON(w, map[string]any{
		"display":       check.UDID,
		"novnc_url":     novnc,
		"desktop_state": stateOf(granted),
		"desktop_type":  iosSimTargetKind,
		"occupied":      !granted,
		"holder":        hold.BotID,
		"queue":         s.lock.QueueDepth(account, iosSimSessionUser, iosSimSessionID(check.UDID)),
		"device_name":   check.Name,
		"runtime":       check.Runtime,
		"gesture":       check.Gesture,
		"reason":        simulatorNote(check),
	})
}

func (s *desktopEnvService) writeIOSSimView(w http.ResponseWriter, account, botID string) {
	check := s.iosSim()
	if account == "" {
		account = "local"
	}
	held := check.Available && s.simHeldBy(account, botID, check.UDID)
	holder := desktopenv.Hold{}
	queue := 0
	if check.Available && s.lock != nil {
		holder, _ = s.lock.Holder(account, iosSimSessionUser, iosSimSessionID(check.UDID))
		queue = s.lock.QueueDepth(account, iosSimSessionUser, iosSimSessionID(check.UDID))
	}
	s.mu.Lock()
	addr := ""
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	s.mu.Unlock()
	novnc := ""
	if held && addr != "" {
		ticket := s.mintFrameTicketFor(iosSimTargetKind, check.UDID, botID)
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + ticket + "/view.html?view_only=1"
	}
	state := "unavailable"
	if check.Available {
		state = stateOf(held)
	}
	writeDesktopJSON(w, map[string]any{
		"display":       check.UDID,
		"novnc_url":     novnc,
		"desktop_state": state,
		"desktop_type":  iosSimTargetKind,
		"occupied":      held,
		"holder":        holder.BotID,
		"queue":         queue,
		"device_name":   check.Name,
		"reason":        simulatorNote(check),
		"gesture":       check.Gesture,
	})
}

func (s *desktopEnvService) writeIOSSimPNG(w http.ResponseWriter, r *http.Request, ticketUDID string) {
	userID, botID := "", ""
	if r != nil && r.URL != nil {
		userID = r.URL.Query().Get("user_id")
		botID = r.URL.Query().Get("bot_id")
	}
	if r != nil && r.Body != nil && r.Method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			http.Error(w, "invalid screenshot request", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var in struct {
			UserID string `json:"user_id"`
			BotID  string `json:"bot_id"`
		}
		_ = json.Unmarshal(raw, &in)
		if in.UserID != "" {
			userID = in.UserID
		}
		if in.BotID != "" {
			botID = in.BotID
		}
	}
	account, bot := "", ""
	if s != nil {
		account, bot = s.sessionIdentity(userID, botID, headerBot(r))
	}
	udid := strings.TrimSpace(ticketUDID)
	if udid == "" {
		udid = s.iosSim().UDID
	}
	ticketOK := false
	if item, ok := s.frameTicketItem(r); ok && item.Target == iosSimTargetKind {
		if item.UDID != "" {
			udid = item.UDID
		}
		ticketOK = item.BotID != "" && s.simHeldBot(item.BotID, udid)
	}
	if !ticketOK && !s.simHeldBy(account, bot, udid) && !s.simHeldBot(bot, udid) {
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	png, err := s.captureIOSSim(ctx, udid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
	s.slideFrameTicket(r)
}

func (s *desktopEnvService) writeIOSSimGesture(w http.ResponseWriter, r *http.Request, account, botID string, args []string) {
	check := s.iosSim()
	if !check.Available {
		http.Error(w, firstNonEmpty(check.Reason, "iOS Simulator is unavailable"), http.StatusConflict)
		return
	}
	if !check.Gesture {
		http.Error(w, simulatorNote(check), http.StatusConflict)
		return
	}
	if !s.simHeldBy(account, botID, check.UDID) && !s.simHeldBot(botID, check.UDID) {
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	if err := s.gestureIOSSim(ctx, check.UDID, args); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	s.slideFrameTicket(r)
	writeDesktopJSON(w, map[string]string{"output": "ok"})
}

func (s *desktopEnvService) writeIOSSimTicketInput(w http.ResponseWriter, r *http.Request, item frameTicket) {
	var in struct {
		Action string `json:"action"`
		X      int    `json:"x"`
		Y      int    `json:"y"`
		DY     int    `json:"dy"`
	}
	if r == nil || json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	args := []string{in.Action, strconv.Itoa(in.X), strconv.Itoa(in.Y)}
	if in.Action == "scroll" {
		args = append(args, strconv.Itoa(in.DY))
	}
	account := ""
	if s != nil {
		account = s.account()
	}
	s.writeIOSSimGesture(w, r, account, item.BotID, args)
}

func headerBot(r *http.Request) string {
	if r == nil {
		return ""
	}
	return r.Header.Get("X-Bot-Id")
}

func iosSimViewerHTML() string {
	return `<!doctype html>
<html lang="zh"><head><meta charset="utf-8"><title>iOS Simulator</title>
<style>html,body{margin:0;height:100%;background:#111;color:#eee}body{display:flex;align-items:center;justify-content:center}img{max-width:100%;max-height:100%;touch-action:none;display:none}img.on{display:block}p{position:fixed;left:8px;bottom:8px;margin:0;font:13px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif;color:#9aa4b2}</style>
</head><body><img id="frame" alt="iOS Simulator"><p id="note">正在获取画面…</p><script>
const img=document.getElementById('frame'), note=document.getElementById('note');
const watch=new URLSearchParams(location.search).get('view_only')==='1';
let press=null, url='';
function point(ev){const b=img.getBoundingClientRect();return {x:Math.round((ev.clientX-b.left)*(img.naturalWidth/b.width)),y:Math.round((ev.clientY-b.top)*(img.naturalHeight/b.height))};}
async function send(body){const res=await fetch('input',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});if(!res.ok)note.textContent=await res.text();}
if(!watch){
img.addEventListener('pointerdown',ev=>{if(img.naturalWidth)press=point(ev);});
img.addEventListener('pointerup',ev=>{if(!press)return;const end=point(ev),start=press;press=null;const dx=end.x-start.x,dy=end.y-start.y;if(dx*dx+dy*dy<144)send({action:'click',x:start.x,y:start.y});else send({action:'scroll',x:start.x,y:start.y,dy:start.y-end.y});});
}
async function tick(){try{const res=await fetch('frame.png?ts='+Date.now());if(!res.ok){note.textContent=await res.text();return;}const blob=await res.blob();const next=URL.createObjectURL(blob);img.onload=()=>{if(url)URL.revokeObjectURL(url);url=next;img.classList.add('on');};img.src=next;note.textContent='';}catch(err){note.textContent=String(err);}}
(function loop(){tick().finally(()=>setTimeout(loop,500));})();
</script></body></html>`
}

// Daniel's computer-tab entry points. They keep the booted-device screenshot
// and gesture calls, and share the independent ios-simulator occupancy so a
// simulator hold does not block or get blocked by the OS console.
func (s *desktopEnvService) refreshSimCheck() iosSimCheck {
	return s.simCheckFor("")
}

// simCheckFor inspects without booting. udid selects one Booted device when
// several are up. An empty udid keeps the automatic single-device choice and
// refuses to invent one when more than one is Booted.
func (s *desktopEnvService) simCheckFor(udid string) iosSimCheck {
	if s == nil {
		return iosSimCheck{Reason: "iOS Simulator is unavailable"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), iosSimCheckTimeout)
	defer cancel()
	check := inspectIOSSimulator(ctx, s.simGOOSOrHost(), s.simRunner())
	return selectIOSSim(check, udid)
}

func selectIOSSim(check iosSimCheck, udid string) iosSimCheck {
	udid = strings.TrimSpace(udid)
	if udid == "" || len(check.Devices) == 0 {
		return check
	}
	if !iosSimUDID(udid) {
		check.Available = false
		check.UDID = ""
		check.Reason = "ios simulator udid is invalid"
		return check
	}
	for _, device := range check.Devices {
		if device.UDID != udid {
			continue
		}
		check.Available = true
		check.UDID = device.UDID
		check.Name = device.Name
		check.Runtime = device.Runtime
		if check.Reason == "choose a booted iOS Simulator" {
			check.Reason = ""
		}
		return check
	}
	check.Available = false
	check.UDID = ""
	check.Reason = "selected iOS Simulator is not booted"
	return check
}

func (s *desktopEnvService) simGOOSOrHost() string {
	if s == nil {
		return runtime.GOOS
	}
	s.mu.Lock()
	goos := s.simGOOS
	s.mu.Unlock()
	if goos == "" {
		return runtime.GOOS
	}
	return goos
}

func (s *desktopEnvService) holdSimulator(account, botID, udid string) (desktopenv.Hold, bool, error) {
	if s == nil || s.lock == nil {
		return desktopenv.Hold{}, false, errors.New("desktop environment is unavailable")
	}
	if !iosSimUDID(udid) {
		return desktopenv.Hold{}, false, errors.New("ios simulator udid is invalid")
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = "local"
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return desktopenv.Hold{}, false, errors.New("bot id is required")
	}
	want := iosSimSessionID(udid)
	if other, ok := s.lock.BotHold(botID); ok && (other.User != iosSimSessionUser || other.Session != want) {
		// One bot holds one target. Drop the previous seat, then take this
		// simulator. The two are never held together. releaseBot also
		// forgets a console seat nobody holds, so the next bot can attach
		// instead of queueing behind a book entry that outlived the hold.
		if _, released := s.releaseBot(botID); !released {
			return desktopenv.Hold{}, false, desktopenv.ErrSessionBusy
		}
	}
	return s.lock.Acquire(account, iosSimSessionUser, want, botID)
}

// releaseSimulator drops this bot's iOS Simulator hold. A host-desktop hold
// is left alone. Called when the computer tab leaves the simulator target.
func (s *desktopEnvService) releaseSimulator(botID string) (desktopenv.Hold, bool) {
	if s == nil || s.lock == nil {
		return desktopenv.Hold{}, false
	}
	botID = strings.TrimSpace(botID)
	hold, ok := s.lock.BotHold(botID)
	if !ok || hold.User != iosSimSessionUser {
		return desktopenv.Hold{}, false
	}
	return s.lock.Release(botID)
}

func captureIOSSimulator(ctx context.Context, run iosSimRunner, udid string) ([]byte, int, int, error) {
	raw, err := captureIOSSimWith(ctx, run, udid)
	if err != nil {
		return nil, 0, 0, err
	}
	w, h := pngSize(raw)
	return raw, w, h, nil
}

func pngSize(raw []byte) (int, int) {
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func captureIOSSimWith(ctx context.Context, run iosSimRunner, udid string) ([]byte, error) {
	if run == nil {
		return nil, errors.New("simctl host is unavailable")
	}
	if !iosSimUDID(udid) {
		return nil, errors.New("ios simulator udid is invalid")
	}
	dir, err := os.MkdirTemp("", "maclaw-ios-sim-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "frame.png")
	ctx, cancel := context.WithTimeout(ctx, iosSimCaptureTimeout)
	defer cancel()
	if _, err := run(ctx, "xcrun", "simctl", "io", udid, "screenshot", path); err != nil {
		return nil, fmt.Errorf("ios simulator screenshot failed: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, errors.New("ios simulator screenshot is not a png")
	}
	return raw, nil
}

func tapIOSSimulator(ctx context.Context, run iosSimRunner, udid string, x, y int) error {
	return gestureIOSSimWith(ctx, run, udid, []string{"click", strconv.Itoa(x), strconv.Itoa(y)})
}

func swipeIOSSimulator(ctx context.Context, run iosSimRunner, udid string, x1, y1, x2, y2 int) error {
	return gestureIOSSimWith(ctx, run, udid, []string{
		"swipe",
		strconv.Itoa(x1), strconv.Itoa(y1),
		strconv.Itoa(x2), strconv.Itoa(y2),
	})
}

func gestureIOSSimWith(ctx context.Context, run iosSimRunner, udid string, args []string) error {
	if run == nil {
		return errors.New("simctl host is unavailable")
	}
	if !iosSimUDID(udid) {
		return errors.New("ios simulator udid is invalid")
	}
	cmd, err := iosSimGestureArgs(udid, args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, iosSimGestureTimeout)
	defer cancel()
	if _, err := run(ctx, cmd[0], cmd[1:]...); err != nil {
		return fmt.Errorf("ios simulator gesture failed: %w", err)
	}
	return nil
}
