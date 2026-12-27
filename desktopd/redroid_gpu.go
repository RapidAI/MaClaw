package desktopd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// redroid GPU modes match androidboot.redroid_gpu_mode. host uses the
// host render node; guest is software rendering and is what redroid uses
// when no host GPU is visible. auto is accepted only as an explicit
// override: this package resolves auto itself so a container does not
// boot into a mode the host cannot back.
const (
	redroidGPUModeHost  = "host"
	redroidGPUModeGuest = "guest"
	redroidGPUModeAuto  = "auto"

	// redroidGPUModeEnv forces the mode. Empty means detect.
	// MACLAW_REDROID_GPU_MODE is the primary name. A set primary, including
	// a blank or illegal value, is never replaced by the alias.
	redroidGPUModeEnv = "MACLAW_REDROID_GPU_MODE"
	// redroidGPUModeEnvAlias is read only when the primary mode variable is
	// unset. It is not written, and it does not override a set primary.
	redroidGPUModeEnvAlias = "DESKTOPD_REDROID_GPU_MODE"
	// redroidGPUNodeEnv names the render node a forced host mode opens.
	// Empty means detect. A guest override ignores it. Same priority as
	// the mode variable: primary, then the DESKTOPD_ alias.
	redroidGPUNodeEnv = "MACLAW_REDROID_GPU_NODE"
	// redroidGPUNodeEnvAlias is read only when MACLAW_REDROID_GPU_NODE is
	// unset. Mode and node are independent, so a set mode does not hide
	// an alias node, and a set node does not hide an alias mode.
	redroidGPUNodeEnvAlias = "DESKTOPD_REDROID_GPU_NODE"
	// redroidDRIDir is the host DRM directory a Linux GPU exposes.
	redroidDRIDir = "/dev/dri"
	// redroidGPUCacheTTL is how long one probe result is reused. Open,
	// check, and a second probe in the same window share that result
	// instead of racing on the render node. A forced mode change, a
	// different injected probe, or an expired entry probes again.
	redroidGPUCacheTTL = 2 * time.Second
)

// redroidGPUChoice is the mode a new redroid container should boot with
// and, when host rendering is selected, the render node that backs it.
// Forced is true when the operator set host or guest, including a host
// force that had to fall back to guest. StickyNode is true only when
// that force also named a render node. An automatic probe never sets
// either flag: a different detected node, or a probe that briefly cannot
// open the node, must not delete a container that already matches.
type redroidGPUChoice struct {
	Mode       string
	Node       string
	Forced     bool
	StickyNode bool
}

// redroidGPUProbe is the host surface GPU detection reads. Tests inject
// a filesystem, a stat, an environment, and a platform so the same cases
// run on Windows and Linux.
type redroidGPUProbe struct {
	GOOS    string
	Getenv  func(string) (string, bool)
	ReadDir func(string) ([]fs.DirEntry, error)
	Stat    func(string) (fs.FileInfo, error)
	// Open reports whether this process can open the node read-write.
	// A character-device mode bit is not that check: render nodes are
	// typically crw-rw---- root:render, so a process outside the group
	// can lstat a node it cannot hand to the container.
	Open func(string) error
}

// redroidGPUGuestProbe is the mode a test pins when the fixture does not
// describe a host GPU. An open on a Linux builder that really has a render
// node would otherwise treat a pre-label container as stale and recreate it.
func redroidGPUGuestProbe() *redroidGPUProbe {
	probe := redroidGPUProbe{
		GOOS:   "linux",
		Getenv: func(string) (string, bool) { return "", false },
		ReadDir: func(string) ([]fs.DirEntry, error) {
			return nil, os.ErrNotExist
		},
		Stat: func(string) (fs.FileInfo, error) {
			return nil, os.ErrNotExist
		},
		Open: func(string) error {
			return os.ErrNotExist
		},
	}
	return &probe
}

// detectRedroidGPU reads the host (or the injected probe) and returns the
// mode a new container should boot with. A nil service reads this host.
// The result is cached for redroidGPUCacheTTL so concurrent opens share
// one probe instead of opening the render node together.
func (s *Service) detectRedroidGPU() (redroidGPUChoice, error) {
	probe := hostRedroidGPUProbe()
	if s != nil && s.redroidGPU != nil {
		probe = *s.redroidGPU
	}
	return detectRedroidGPUCached(probe)
}

// redroidGPUCacheEntry is one completed probe. err is kept so a failed
// probe is not retried by every concurrent caller inside the TTL. probe
// is the value that produced the result: a different injected filesystem,
// even with the same override, must not reuse it.
type redroidGPUCacheEntry struct {
	probe  redroidGPUProbe
	choice redroidGPUChoice
	err    error
	until  time.Time
}

// redroidGPUInflight is a probe another caller is already running. Waiters
// block on done instead of opening the render node a second time. The
// probe itself runs without redroidGPUState.mu: redroidGPUNote takes that
// lock, so holding it across detectRedroidGPU would deadlock.
type redroidGPUInflight struct {
	probe  redroidGPUProbe
	done   chan struct{}
	choice redroidGPUChoice
	err    error
}

// redroidGPUState guards the probe cache, the in-flight set, and the
// log-dedupe set. All three are process-wide. The lock is not held while
// a probe reads the filesystem or while log.Printf runs.
type redroidGPUState struct {
	mu sync.Mutex
	// logMu serializes the notice writer. mu is not held across log.Printf
	// or a test buffer write: a probe takes mu, and a bytes.Buffer is not
	// safe for concurrent Fprintln of two different lines.
	logMu    sync.Mutex
	now      func() time.Time
	cache    map[redroidGPUCacheKey]redroidGPUCacheEntry
	inflight map[redroidGPUCacheKey]*redroidGPUInflight
	seen     map[string]struct{}
	// logf is the notice writer. Nil uses log.Printf. Tests set a buffer
	// writer so they do not call log.SetOutput, which races other tests
	// that also write the process logger under -race.
	logf func(string)
}

var redroidGPUShared = &redroidGPUState{
	now:      time.Now,
	cache:    map[redroidGPUCacheKey]redroidGPUCacheEntry{},
	inflight: map[redroidGPUCacheKey]*redroidGPUInflight{},
	seen:     map[string]struct{}{},
}

// redroidGPUCacheKey is the operator override this probe would read, the
// platform, and the identity of the hooks that read the filesystem.
// Closure code addresses are not that identity: two gpuProbe calls compile
// to the same function body and would otherwise share a result while their
// captured node maps differ. LookupEnv is read again on the next miss, so
// an environment change is visible after redroidGPUCacheTTL.
type redroidGPUCacheKey struct {
	goos    string
	modeSet bool
	mode    string
	modeSrc string
	nodeSet bool
	node    string
	nodeSrc string
	getenv  reflect.Value
	readDir reflect.Value
	stat    reflect.Value
	open    reflect.Value
}

func redroidGPUProbeKey(p redroidGPUProbe) redroidGPUCacheKey {
	mode, modeSet, modeSrc := redroidGPULookupEnv(p.Getenv, redroidGPUModeEnv, redroidGPUModeEnvAlias)
	node, nodeSet, nodeSrc := redroidGPULookupEnv(p.Getenv, redroidGPUNodeEnv, redroidGPUNodeEnvAlias)
	return redroidGPUCacheKey{
		goos:    p.GOOS,
		modeSet: modeSet,
		mode:    mode,
		modeSrc: modeSrc,
		nodeSet: nodeSet,
		node:    node,
		nodeSrc: nodeSrc,
		getenv:  funcIdentity(p.Getenv),
		readDir: funcIdentity(p.ReadDir),
		stat:    funcIdentity(p.Stat),
		open:    funcIdentity(p.Open),
	}
}

// detectRedroidGPUCached returns a fresh probe result, or the one stored
// for this probe while it is still inside redroidGPUCacheTTL. Concurrent
// callers for the same key share one in-flight probe, so two opens do not
// both open the render node. A different filesystem under the same key
// does not join that probe and does not reuse its result.
func detectRedroidGPUCached(p redroidGPUProbe) (redroidGPUChoice, error) {
	st := redroidGPUShared
	key := redroidGPUProbeKey(p)
	for {
		st.mu.Lock()
		now := st.now()
		if hit, ok := st.cache[key]; ok && redroidGPUSameProbe(hit.probe, p) && !now.After(hit.until) {
			st.mu.Unlock()
			return hit.choice, hit.err
		}
		if flight, ok := st.inflight[key]; ok && redroidGPUSameProbe(flight.probe, p) {
			st.mu.Unlock()
			<-flight.done
			// choice and err are published under the same lock that
			// closes done. Reading them after the receive, still under
			// that lock, is what keeps a waiter off the writer's store.
			st.mu.Lock()
			choice, err := flight.choice, flight.err
			st.mu.Unlock()
			return choice, err
		}
		flight := &redroidGPUInflight{probe: p, done: make(chan struct{})}
		st.inflight[key] = flight
		st.mu.Unlock()

		choice, err := detectRedroidGPU(p)

		st.mu.Lock()
		flight.choice = choice
		flight.err = err
		// A forget between start and finish must not republish a result
		// the test just dropped, and must not close a replacement flight.
		if st.inflight[key] == flight {
			delete(st.inflight, key)
			st.cache[key] = redroidGPUCacheEntry{
				probe:  p,
				choice: choice,
				err:    err,
				until:  st.now().Add(redroidGPUCacheTTL),
			}
		}
		close(flight.done)
		st.mu.Unlock()
		return choice, err
	}
}

// redroidGPUSameProbe reports whether two probes are the same detection
// surface. Closure identity covers the injected filesystem; a matching
// cache key already covers the override those functions returned.
func redroidGPUSameProbe(a, b redroidGPUProbe) bool {
	return a.GOOS == b.GOOS &&
		sameFunc(a.Getenv, b.Getenv) &&
		sameFunc(a.ReadDir, b.ReadDir) &&
		sameFunc(a.Stat, b.Stat) &&
		sameFunc(a.Open, b.Open)
}

func sameFunc(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return funcIdentity(a) == funcIdentity(b)
}

// funcIdentity is the closure value, not its code address. reflect.Value.Pointer
// returns the shared function body, so two gpuProbe closures compare equal
// even when they close over different node maps. A nil func is zero.
func funcIdentity(fn any) reflect.Value {
	if fn == nil {
		return reflect.Value{}
	}
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func || v.IsNil() {
		return reflect.Value{}
	}
	return v
}

// redroidGPUForgetCache drops cached probe results. Tests call it so a
// later case does not reuse a result recorded under the same hooks.
func redroidGPUForgetCache() {
	st := redroidGPUShared
	st.mu.Lock()
	defer st.mu.Unlock()
	st.cache = map[redroidGPUCacheKey]redroidGPUCacheEntry{}
	st.inflight = map[redroidGPUCacheKey]*redroidGPUInflight{}
}

func hostRedroidGPUProbe() redroidGPUProbe {
	return redroidGPUProbe{
		GOOS:    runtime.GOOS,
		Getenv:  os.LookupEnv,
		ReadDir: os.ReadDir,
		// Lstat, not Stat: a symlink named renderD128 must not be followed
		// into another device or a file outside /dev/dri.
		Stat: os.Lstat,
		Open: redroidGPUOpenNode,
	}
}

// redroidGPUOpenNode confirms the process can open the node the way
// redroid will. The descriptor is closed immediately; no ioctl or mmap.
// On Linux the open refuses to follow a symlink that appeared between
// Lstat and OpenFile.
func redroidGPUOpenNode(path string) error {
	f, err := redroidGPUOpenFile(path)
	if err != nil {
		return err
	}
	return f.Close()
}

// detectRedroidGPU chooses host rendering only when this host exposes a
// DRM render node. Anything else, including Windows and a Linux host
// whose /dev/dri has no render node, stays on guest so a container is
// never pointed at a GPU it cannot open.
//
// A forced host that cannot be backed, and an illegal forced node, fall
// back to guest with a warning. An illegal mode value is warned and
// treated as auto, so a usable node is not discarded. Returning an error
// here becomes ErrDocker in openRedroidUnlocked and runRedroid, which
// refuses the container and can look like desktopd failed to start.
func detectRedroidGPU(p redroidGPUProbe) (redroidGPUChoice, error) {
	mode, forced, modeSource, err := redroidGPUModeOverride(p)
	if err != nil {
		redroidGPUNote("WARN " + err.Error() + "; falling back to auto detection")
		mode, forced, modeSource = "", false, ""
	}
	if forced && mode == redroidGPUModeGuest {
		// Guest does not open a render node. Returning before the scan
		// keeps a forced software mode off a busy or missing /dev/dri,
		// and the ignored node variable is not turned into a warning.
		choice := redroidGPUChoice{Mode: redroidGPUModeGuest, Forced: true}
		redroidGPUNoteChoice(choice, modeSource, "forced guest")
		return choice, nil
	}
	// auto asks this package to resolve the mode. Leaving the token as
	// auto would hand docker an argv this helper cannot turn into a
	// device, so the container would never be created.
	if forced && mode == redroidGPUModeHost {
		choice, err := redroidGPUForcedHost(p, modeSource)
		if err != nil {
			redroidGPUNote("WARN " + err.Error() + "; falling back to guest")
			// Forced stays set so a later open can leave a host container
			// that this force cannot back. StickyNode stays clear: the
			// named node was not usable, so it is not a node change.
			// The original error stays in the selection line. A permission,
			// EBUSY, or missing-node failure otherwise collapses into one
			// fixed phrase and the operator cannot tell them apart.
			choice = redroidGPUChoice{Mode: redroidGPUModeGuest, Forced: true}
			redroidGPUNoteChoice(choice, modeSource, "forced host has no usable node: "+err.Error())
			return choice, nil
		}
		choice.Forced = true
		redroidGPUNoteChoice(choice, modeSource, "forced host")
		return choice, nil
	}
	if !redroidGPUHostPlatform(p.GOOS) {
		choice := redroidGPUChoice{Mode: redroidGPUModeGuest}
		redroidGPUNoteChoice(choice, "", "host GPU is only probed on linux")
		return choice, nil
	}
	node, err := redroidGPURenderNode(p)
	if err != nil {
		redroidGPUNote("WARN " + err.Error() + "; falling back to guest")
		// Keep the scan error on the selection line. The WARN above is
		// deduped by the full string, and the selection line was a fixed
		// phrase, so an EIO and a later different scan failure looked the
		// same once the first warning had been seen.
		choice := redroidGPUChoice{Mode: redroidGPUModeGuest}
		redroidGPUNoteChoice(choice, "", "render node scan failed: "+err.Error())
		return choice, nil
	}
	if node == "" {
		choice := redroidGPUChoice{Mode: redroidGPUModeGuest}
		redroidGPUNoteChoice(choice, "", "no render node is visible")
		return choice, nil
	}
	choice := redroidGPUChoice{Mode: redroidGPUModeHost, Node: node}
	redroidGPUNoteChoice(choice, "", "detected host render node")
	return choice, nil
}

// redroidGPUForcedHost honors MACLAW_REDROID_GPU_MODE=host, or the
// DESKTOPD_REDROID_GPU_MODE alias when the primary name is unset.
// modeSource is that winning name. A custom node must be a render node
// and an openable character device. A missing, illegal, symlink, or
// unopenable node, and a host force with no visible node, is an error
// the caller turns into a guest fallback. It must not be passed to
// docker: that would crash the container or fail the open path.
func redroidGPUForcedHost(p redroidGPUProbe, modeSource string) (redroidGPUChoice, error) {
	if modeSource == "" {
		modeSource = redroidGPUModeEnv
	}
	node, set, nodeSource, err := redroidGPUNodeOverride(p)
	if err != nil {
		return redroidGPUChoice{}, err
	}
	if set {
		if nodeSource == "" {
			nodeSource = redroidGPUNodeEnv
		}
		if p.Stat == nil || p.Open == nil {
			return redroidGPUChoice{}, fmt.Errorf("%s=%q: gpu probe is incomplete", nodeSource, node)
		}
		info, err := p.Stat(node)
		if err != nil {
			return redroidGPUChoice{}, fmt.Errorf("%s=%q: %w", nodeSource, node, err)
		}
		if !redroidGPUUsableNode(info) {
			return redroidGPUChoice{}, fmt.Errorf("%s=%q is not a character device", nodeSource, node)
		}
		if err := p.Open(node); err != nil {
			return redroidGPUChoice{}, fmt.Errorf("%s=%q: %w", nodeSource, node, err)
		}
		return redroidGPUChoice{Mode: redroidGPUModeHost, Node: node, StickyNode: true}, nil
	}
	detected, err := redroidGPURenderNode(p)
	if err != nil {
		return redroidGPUChoice{}, fmt.Errorf("%s=host but no render node is usable: %w", modeSource, err)
	}
	if detected == "" {
		return redroidGPUChoice{}, fmt.Errorf("%s=host but no render node is visible", modeSource)
	}
	return redroidGPUChoice{Mode: redroidGPUModeHost, Node: detected}, nil
}

// redroidGPULookupEnv reads primary, then alias. A present primary wins
// even when its value is blank or illegal, so an explicit clear is not
// filled back in from DESKTOPD_REDROID_GPU_*. ok is false only when both
// names are unset. source is the name that supplied the value. Using the
// alias is logged once per process so repeated open/check/probe calls do
// not reprint the same hint.
func redroidGPULookupEnv(getenv func(string) (string, bool), primary, alias string) (value string, ok bool, source string) {
	if getenv == nil {
		return "", false, ""
	}
	if raw, found := getenv(primary); found {
		return raw, true, primary
	}
	raw, found := getenv(alias)
	if !found {
		return "", false, ""
	}
	redroidGPUNoteAlias(primary, alias)
	return raw, true, alias
}

// redroidGPUNote prints one GPU notice. The key is the whole line, so the
// same fallback, the same selected node, or the same alias hint is not
// reprinted when open, check, and probe run again. seen is guarded by
// redroidGPUShared.mu, the same lock as the probe cache. The lock is
// dropped before log.Printf: a probe never holds it, and Printf must not
// run while a waiter is trying to take it.
func redroidGPUNote(detail string) {
	line := "[desktopd] redroid gpu: " + detail
	st := redroidGPUShared
	st.mu.Lock()
	if _, loaded := st.seen[line]; loaded {
		st.mu.Unlock()
		return
	}
	write := st.logf
	st.seen[line] = struct{}{}
	st.mu.Unlock()
	st.logMu.Lock()
	defer st.logMu.Unlock()
	if write == nil {
		log.Printf("%s", line)
		return
	}
	write(line)
}

// redroidGPUCaptureNotes sends GPU notices to w until the returned
// function restores the previous writer. The restore takes the same lock
// as redroidGPUNote, so a notice cannot be delivered to a writer the test
// has already finished with.
func redroidGPUCaptureNotes(w io.Writer) func() {
	st := redroidGPUShared
	st.mu.Lock()
	prev := st.logf
	st.logf = func(line string) {
		fmt.Fprintln(w, line)
	}
	st.mu.Unlock()
	return func() {
		// logMu first, then mu. redroidGPUNote drops mu before taking
		// logMu, so this order cannot deadlock with an in-flight notice.
		st.logMu.Lock()
		st.mu.Lock()
		st.logf = prev
		st.mu.Unlock()
		st.logMu.Unlock()
	}
}

// redroidGPUForgetSeen drops remembered notice lines. Tests call it before
// asserting that a result is logged once.
func redroidGPUForgetSeen() {
	st := redroidGPUShared
	st.mu.Lock()
	defer st.mu.Unlock()
	st.seen = map[string]struct{}{}
}

func redroidGPUNoteAlias(primary, alias string) {
	redroidGPUNote(primary + " is unset; using alias " + alias + " (primary wins when set)")
}

// redroidGPUNoteChoice prints one readable line for the mode that will be
// handed to docker. A later probe with the same mode, node, and reason
// stays quiet. The node path is included only for host.
func redroidGPUNoteChoice(choice redroidGPUChoice, source, reason string) {
	var b strings.Builder
	b.WriteString("selected ")
	b.WriteString(choice.Mode)
	if choice.Mode == redroidGPUModeHost && choice.Node != "" {
		b.WriteString(" node ")
		b.WriteString(choice.Node)
	}
	if reason != "" {
		b.WriteString("; ")
		b.WriteString(reason)
	}
	if source != "" {
		b.WriteString(" (")
		b.WriteString(source)
		b.WriteString(")")
	}
	redroidGPUNote(b.String())
}

// redroidGPUModeOverride reports an explicit mode. forced is false when
// both names are unset or the winning value is blank, so detection
// continues. MACLAW_REDROID_GPU_MODE wins over DESKTOPD_REDROID_GPU_MODE.
func redroidGPUModeOverride(p redroidGPUProbe) (mode string, forced bool, source string, err error) {
	raw, ok, source := redroidGPULookupEnv(p.Getenv, redroidGPUModeEnv, redroidGPUModeEnvAlias)
	if !ok {
		return "", false, "", nil
	}
	mode = strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case "":
		return "", false, source, nil
	case redroidGPUModeHost, redroidGPUModeGuest, redroidGPUModeAuto:
		return mode, true, source, nil
	default:
		return "", true, source, fmt.Errorf("%s=%q is not host, guest, or auto", source, raw)
	}
}

// redroidGPUNodeOverride reports a custom render node. set is false when
// both names are unset or the winning value is blank, so host mode falls
// back to detection. MACLAW_REDROID_GPU_NODE wins over
// DESKTOPD_REDROID_GPU_NODE. source names the variable that supplied a
// non-empty node, so a bad alias is not reported as the primary name.
func redroidGPUNodeOverride(p redroidGPUProbe) (node string, set bool, source string, err error) {
	raw, ok, source := redroidGPULookupEnv(p.Getenv, redroidGPUNodeEnv, redroidGPUNodeEnvAlias)
	if !ok {
		return "", false, "", nil
	}
	node = strings.TrimSpace(raw)
	if node == "" {
		return "", false, source, nil
	}
	if err := redroidGPUNodePath(node); err != nil {
		return "", true, source, fmt.Errorf("%s=%q: %w", source, raw, err)
	}
	return node, true, source, nil
}

func redroidGPUNodePath(node string) error {
	return desktop.RedroidGPUNodePath(node)
}

// redroidGPUHostPlatform is the only OS whose DRM render nodes redroid
// can bind. Docker Desktop on Windows does not expose /dev/dri.
func redroidGPUHostPlatform(goos string) bool {
	return strings.EqualFold(strings.TrimSpace(goos), "linux")
}

// redroidGPURenderNode returns the first usable /dev/dri/renderD* node.
// A missing directory is "no GPU", not an error: a cloud host often has
// no DRM devices at all. A directory that exists but cannot be read is
// an error so the caller can warn. detectRedroidGPU still falls back to
// guest rather than refusing the container.
func redroidGPURenderNode(p redroidGPUProbe) (string, error) {
	if p.ReadDir == nil || p.Stat == nil || p.Open == nil {
		return "", fmt.Errorf("gpu probe is incomplete")
	}
	entries, err := p.ReadDir(redroidDRIDir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("gpu render nodes: %w", err)
	}
	// Parse each name once. The old sort compared by calling
	// redroidGPURenderNodeNumber, which parsed both sides again on every
	// comparison. A directory with card*, controlD*, and renderD* entries
	// only pays for the render nodes that will actually be opened.
	nodes := make([]redroidGPURenderCandidate, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		n, ok := redroidGPURenderNodeIndex(name)
		if !ok {
			continue
		}
		nodes = append(nodes, redroidGPURenderCandidate{name: name, n: n})
	}
	if len(nodes) > 1 {
		sort.Slice(nodes, func(i, j int) bool {
			return nodes[i].n < nodes[j].n
		})
	}
	for _, node := range nodes {
		path := redroidDRIDir + "/" + node.name
		info, err := p.Stat(path)
		if err != nil {
			// A node the process cannot stat is not usable. The next
			// higher render node may still be, so a missing, forbidden,
			// or vanished node is a fallback, not a reason to refuse
			// every GPU. A real I/O error still stops the scan.
			if redroidGPUNodeUnavailable(err) {
				continue
			}
			return "", fmt.Errorf("gpu render node %s: %w", path, err)
		}
		if !redroidGPUUsableNode(info) {
			continue
		}
		if err := p.Open(path); err != nil {
			// Mode bits can say the node is a character device while
			// this process is not in the render/video group, or while
			// another client already holds the node (EBUSY). The next
			// higher node may still be openable. A real I/O or probe
			// failure still stops the scan.
			if redroidGPUNodeUnavailable(err) {
				continue
			}
			return "", fmt.Errorf("gpu render node %s: %w", path, err)
		}
		return path, nil
	}
	return "", nil
}

// redroidGPUNodeUnavailable reports errors that mean this one render
// node cannot be used, not that GPU probing itself failed. EBUSY is a
// per-node hold. ENODEV and ENXIO mean this DRM minor has no device
// behind it. ELOOP is what Linux open(O_NOFOLLOW) returns when the name
// became a symlink between Lstat and open; that name is not a GPU, and
// the next renderD* may still open. A real I/O error is not in this set.
func redroidGPUNodeUnavailable(err error) bool {
	return os.IsNotExist(err) || os.IsPermission(err) ||
		errors.Is(err, syscall.EBUSY) ||
		errors.Is(err, syscall.ENODEV) ||
		errors.Is(err, syscall.ENXIO) ||
		errors.Is(err, syscall.ELOOP)
}

// redroidGPURenderCandidate is one renderD* name whose suffix was already
// parsed. The scan sorts these by n instead of parsing the name again.
type redroidGPURenderCandidate struct {
	name string
	n    int
}

// redroidGPURenderNodeIndex accepts renderD128 and later and returns the
// DRM minor. card* and controlD* are display nodes, not the render node
// redroid opens.
func redroidGPURenderNodeIndex(name string) (int, bool) {
	const prefix = "renderD"
	if !strings.HasPrefix(name, prefix) {
		return 0, false
	}
	n, err := redroidGPURenderSuffix(name[len(prefix):])
	if err != nil || n < 128 {
		return 0, false
	}
	return n, true
}

// redroidGPURenderNodeName accepts renderD128 and later. card* and
// controlD* are display nodes, not the render node redroid opens.
func redroidGPURenderNodeName(name string) bool {
	_, ok := redroidGPURenderNodeIndex(name)
	return ok
}

func redroidGPURenderNodeNumber(name string) int {
	n, ok := redroidGPURenderNodeIndex(name)
	if !ok {
		return 0
	}
	return n
}

func redroidGPURenderSuffix(suffix string) (int, error) {
	if suffix == "" || suffix[0] < '1' || suffix[0] > '9' {
		return 0, fmt.Errorf("render node suffix")
	}
	for _, c := range suffix {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("render node suffix")
		}
	}
	n, err := strconv.Atoi(suffix)
	if err != nil || strconv.Itoa(n) != suffix {
		return 0, fmt.Errorf("render node suffix")
	}
	return n, nil
}

// redroidGPUUsableNode requires a character device. On Linux, os.Stat/Lstat
// report S_IFCHR as os.ModeDevice|os.ModeCharDevice, so a full equality
// against os.ModeCharDevice alone rejects a real render node. A symlink,
// block device (ModeDevice without ModeCharDevice), regular file,
// directory, pipe, or socket is not a GPU node.
func redroidGPUUsableNode(info fs.FileInfo) bool {
	if info == nil || info.IsDir() {
		return false
	}
	// ModeType equality already rejects a symlink: os.ModeSymlink is one of
	// those type bits, so a link that also carries device bits cannot match
	// ModeDevice|ModeCharDevice. Lstat is what puts the symlink bit here.
	return info.Mode()&os.ModeType == os.ModeDevice|os.ModeCharDevice
}

// redroidGPUDockerArgs is the docker run fragment for one GPU choice.
// guest adds nothing: today's containers already boot with the guest
// kernel argument, and adding --device would point them at a node they
// are not using. host maps the selected node onto the same path inside
// the container and names that path for redroid, including renderD129
// and later. The returned slice is inserted before the image name.
func redroidGPUDockerArgs(choice redroidGPUChoice) ([]string, error) {
	switch choice.Mode {
	case redroidGPUModeGuest:
		if choice.Node != "" {
			return nil, fmt.Errorf("guest rendering does not take a render node")
		}
		return nil, nil
	case redroidGPUModeHost:
		if err := redroidGPUNodePath(choice.Node); err != nil {
			return nil, fmt.Errorf("host render node: %w", err)
		}
		return []string{
			"--device", choice.Node + ":" + choice.Node,
			"androidboot.redroid_gpu_mode=" + redroidGPUModeHost,
			"androidboot.redroid_gpu_node=" + choice.Node,
		}, nil
	default:
		return nil, fmt.Errorf("gpu mode %q is not host or guest", choice.Mode)
	}
}

// applyRedroidGPUArgs inserts a host GPU into an argv RedroidRunArgs
// already built. --device goes immediately before the image. The kernel
// arguments replace the guest mode that follows the image, and the node
// is named beside it. An argv that already carries a GPU device or a
// GPU node is left untouched, so a container created before this
// detection still matches the spec it was built from.
func applyRedroidGPUArgs(args []string, image string, choice redroidGPUChoice) ([]string, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return nil, fmt.Errorf("redroid image is empty")
	}
	switch choice.Mode {
	case redroidGPUModeGuest:
		if choice.Node != "" {
			return nil, fmt.Errorf("guest rendering does not take a render node")
		}
		return append([]string{}, args...), nil
	case redroidGPUModeHost:
		if err := redroidGPUNodePath(choice.Node); err != nil {
			return nil, fmt.Errorf("host render node: %w", err)
		}
	default:
		return nil, fmt.Errorf("gpu mode %q is not host or guest", choice.Mode)
	}
	if redroidGPUArgsAlreadySet(args) {
		return append([]string{}, args...), nil
	}
	at := redroidGPUImageIndex(args, image)
	if at < 0 {
		return nil, fmt.Errorf("redroid image %q is missing from docker args", image)
	}
	mode := "androidboot.redroid_gpu_mode="
	modeAt := -1
	for i := at + 1; i < len(args); i++ {
		if strings.HasPrefix(args[i], mode) {
			modeAt = i
			break
		}
	}
	if modeAt < 0 {
		return nil, fmt.Errorf("androidboot.redroid_gpu_mode is missing from docker args")
	}
	out := make([]string, 0, len(args)+3)
	out = append(out, args[:at]...)
	out = append(out, "--device", choice.Node+":"+choice.Node)
	out = append(out, args[at:modeAt]...)
	out = append(out, mode+redroidGPUModeHost, "androidboot.redroid_gpu_node="+choice.Node)
	out = append(out, args[modeAt+1:]...)
	return out, nil
}

func redroidGPUImageIndex(args []string, image string) int {
	for i, arg := range args {
		if arg == image {
			return i
		}
	}
	return -1
}

func redroidGPUArgsAlreadySet(args []string) bool {
	for i, arg := range args {
		if arg == "--device" && i+1 < len(args) && strings.HasPrefix(args[i+1], redroidDRIDir+"/") {
			return true
		}
		// The guest token is the hardcoded default RedroidRunArgs still
		// emits. It is not a GPU spec this detection already applied.
		if strings.HasPrefix(arg, "androidboot.redroid_gpu_node=") {
			return true
		}
		// Only an exact host mode counts as already applied. A prefix
		// match would treat hostility, or host=extra, as a finished GPU
		// spec and leave the argv pointing at guest.
		if arg == "androidboot.redroid_gpu_mode="+redroidGPUModeHost {
			return true
		}
	}
	return false
}
