//go:build windows

package guiapp

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WebView2 process-tree sampling.
//
// The earlier "WebView2 uses 148% CPU" measurement was wrong because it summed
// every msedgewebview2.exe on the machine, which also includes Windows Search
// and Widgets. WebView2 hosts are ordinary child processes of this executable,
// so the tree rooted at our own PID is the only set that belongs to MaClaw.
//
// Two numbers are produced per sample:
//   - cpu: total CPU seconds consumed by the tree, and the rate since the
//     previous sample (the useful signal for "is it busy while idle").
//   - mem: summed working set, which is what a low-memory machine runs out of.
//
// The walk uses Toolhelp for the PID/parent map (cheap, one syscall) and then
// opens each WebView2 child for CPU/memory counters. Failures are tolerated:
// a process may exit between the snapshot and OpenProcess, and losing one
// sample must never disturb the app.

// Sampling walks the whole process table (one Toolhelp snapshot plus a
// name copy per process), so the cadence costs real CPU on a busy machine.
// 90s keeps the diagnostic — the WebView2 growth figure and the OOM hunt
// that produced it — while sampling a third as often. The growth threshold
// below is a per-window delta, so a slower window does not change which
// growths are reported, only how often.
const perfSampleInterval = 90 * time.Second

// perfWebviewProcessNames are the child process images that belong to the
// WebView2 runtime. Anything else parented to us (helper binaries, sidecars)
// is excluded so the figure stays comparable across builds.
var perfWebviewProcessNames = map[string]struct{}{
	"msedgewebview2.exe": {},
}

type perfProcSample struct {
	pid     uint32
	name    string
	cpuSec  float64
	workSet uint64
}

var (
	perfSamplerOnce sync.Once
	perfSamplerStop atomic.Bool

	perfSampleMu       sync.Mutex
	perfLastSampleAt   time.Time
	perfLastWebviewCPU float64
	perfLastWebviewMem uint64
	perfLastSelfMem    uint64
)

// perfGrowthDetailMB triggers a per-PID dump without =verbose when the tree
// balloons inside one window. The flat aggregate line says SOMETHING grew —
// the 11-24 OOM was a cross-origin OOPIF renderer climbing ~290MB per 30s
// window — but cannot say which of the ~8 children did it, and the frontend
// sampler's performance.memory only sees the top frame.
const perfGrowthDetailMB = 128

// startPerfSampler begins periodic sampling of this process and its WebView2
// children. It is safe to call once at startup; repeated calls are no-ops.
func startPerfSampler() {
	if !perfProbeEnabled() {
		return
	}
	perfSamplerOnce.Do(func() {
		go perfSampleLoop()
	})
}

func perfSelfWorkingSetMiB() int64 {
	ws, err := perfProcessWorkingSet(uint32(windows.GetCurrentProcessId()))
	if err != nil {
		return -1
	}
	return int64(ws / 1048576)
}

func stopPerfSampler() {
	perfSamplerStop.Store(true)
}

func perfSampleLoop() {
	// First sample establishes the CPU baseline; the rate is only meaningful
	// from the second sample onward.
	perfTakeSample(true)
	ticker := time.NewTicker(perfSampleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-perfShutdownCh:
			return
		case <-ticker.C:
			if perfSamplerStop.Load() {
				return
			}
			perfTakeSample(false)
		}
	}
}

// perfTakeSample records one sample and logs the delta since the previous one.
func perfTakeSample(baseline bool) {
	rows, selfCPU, selfMem, err := perfSampleProcessTree()
	if err != nil {
		if perfProbeVerboseEnabled() {
			log.Printf("[perf] sample_error=%v", err)
		}
		return
	}
	now := time.Now()

	var webviewCPU float64
	var webviewMem uint64
	for _, row := range rows {
		webviewCPU += row.cpuSec
		webviewMem += row.workSet
	}

	perfSampleMu.Lock()
	prevAt := perfLastSampleAt
	prevWebviewCPU := perfLastWebviewCPU
	prevWebviewMem := perfLastWebviewMem
	prevSelfMem := perfLastSelfMem
	perfLastSampleAt = now
	perfLastWebviewCPU = webviewCPU
	perfLastWebviewMem = webviewMem
	perfLastSelfMem = selfMem
	perfSampleMu.Unlock()

	if baseline || prevAt.IsZero() {
		log.Printf("[perf] sample baseline webview_procs=%d webview_cpu_s=%.2f webview_mem_mb=%d self_cpu_s=%.2f self_mem_mb=%d",
			len(rows), webviewCPU, webviewMem/1048576, selfCPU, selfMem/1048576)
		return
	}

	wall := now.Sub(prevAt).Seconds()
	if wall <= 0 {
		return
	}
	// CPU percent is normalized to one core, matching how Task Manager's
	// "CPU" column reads for a single process.
	webviewPct := (webviewCPU - prevWebviewCPU) / wall * 100
	log.Printf("[perf] sample webview_procs=%d webview_cpu_pct=%.1f webview_mem_mb=%d self_cpu_s=%.2f self_mem_mb=%d window_s=%.0f",
		len(rows), webviewPct, webviewMem/1048576, selfCPU, selfMem/1048576, wall)

	if perfProbeVerboseEnabled() {
		logPerfSampleDetail(rows)
	} else if webviewMem > prevWebviewMem && webviewMem-prevWebviewMem > perfGrowthDetailMB*1048576 {
		log.Printf("[perf] sample growth +%d MB in %.0fs; per-process detail:",
			(webviewMem-prevWebviewMem)/1048576, wall)
		logPerfSampleDetail(rows)
	}
	// A Go-side balloon gets its own line — no per-PID breakdown exists for
	// the host, but naming which side of the boundary grew is what the
	// aggregate webview figure cannot say.
	if selfMem > prevSelfMem && selfMem-prevSelfMem > perfGrowthDetailMB*1048576 {
		if shouldCollectMemoryDiagnostics() {
			log.Printf("[perf] sample self-growth +%d MB in %.0fs (self_mem_mb=%d)",
				(selfMem-prevSelfMem)/1048576, wall, selfMem/1048576)
			logMemoryDiagnosticsSnapshot("self-growth")
		} else {
			log.Printf("[perf] sample self-growth +%d MB in %.0fs (self_mem_mb=%d); enable General Settings -> Memory diagnostics or MACLAW_HEAP_PROFILE=1 to dump the heap",
				(selfMem-prevSelfMem)/1048576, wall, selfMem/1048576)
		}
	}
}

func logPerfSampleDetail(rows []perfProcSample) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].cpuSec > rows[j].cpuSec })
	for _, row := range rows {
		log.Printf("[perf] sample_proc pid=%d name=%s cpu_s=%.2f mem_mb=%d",
			row.pid, row.name, row.cpuSec, row.workSet/1048576)
	}
}

// perfSampleProcessTree returns WebView2 child samples plus this process's own
// cumulative CPU seconds and working set.
func perfSampleProcessTree() ([]perfProcSample, float64, uint64, error) {
	snapshot, err := perfParentMap()
	if err != nil {
		return nil, 0, 0, err
	}
	parents := snapshot.parents
	selfPID := uint32(windows.GetCurrentProcessId())
	selfCPU, err := perfProcessCPUSeconds(selfPID)
	if err != nil {
		// Not fatal: the WebView figure is the one being investigated.
		selfCPU = 0
	}
	selfMem, err := perfProcessWorkingSet(selfPID)
	if err != nil {
		selfMem = 0
	}

	// Collect descendants iteratively so a deep tree (WebView2 nests utility
	// processes under the browser process) is fully covered.
	children := make(map[uint32][]uint32, len(parents))
	for pid, ppid := range parents {
		children[ppid] = append(children[ppid], pid)
	}
	queue := append([]uint32(nil), children[selfPID]...)
	seen := make(map[uint32]struct{}, len(queue))
	rows := make([]perfProcSample, 0, len(queue))
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		name := snapshot.names[pid]
		if _, isWebview := perfWebviewProcessNames[strings.ToLower(name)]; isWebview {
			cpu, cpuErr := perfProcessCPUSeconds(pid)
			mem, memErr := perfProcessWorkingSet(pid)
			if cpuErr == nil || memErr == nil {
				rows = append(rows, perfProcSample{pid: pid, name: name, cpuSec: cpu, workSet: mem})
			}
		}
		queue = append(queue, children[pid]...)
	}
	return rows, selfCPU, selfMem, nil
}

// perfProcSnapshot is one Toolhelp snapshot: PID to parent PID, plus the image
// name for each PID. Names are captured from the same snapshot rather than a
// long-lived cache, because Windows reuses PIDs and a stale mapping could make a
// recycled PID look like a WebView2 process.
type perfProcSnapshot struct {
	parents map[uint32]uint32
	names   map[uint32]string
}

func perfParentMap() (perfProcSnapshot, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return perfProcSnapshot{}, err
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return perfProcSnapshot{}, err
	}
	out := perfProcSnapshot{
		parents: make(map[uint32]uint32, 256),
		names:   make(map[uint32]string, 256),
	}
	for {
		out.parents[entry.ProcessID] = entry.ParentProcessID
		out.names[entry.ProcessID] = windows.UTF16ToString(entry.ExeFile[:])
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out, nil
}

// perfProcessCPUSeconds returns cumulative CPU time for a process. Requires
// PROCESS_QUERY_LIMITED_INFORMATION, which works for same-user processes
// without elevation.
func perfProcessCPUSeconds(pid uint32) (float64, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(handle)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	k := float64(kernel.HighDateTime)*4294967296 + float64(kernel.LowDateTime)
	u := float64(user.HighDateTime)*4294967296 + float64(user.LowDateTime)
	// FILETIME counts 100ns intervals.
	return (k + u) / 1e7, nil
}

// PROCESS_MEMORY_COUNTERS mirrors the Win32 struct used by
// GetProcessMemoryInfo. x/sys/windows does not expose it, so the layout is
// declared here; the field order and sizes match psapi.h exactly.
type perfProcessMemoryCounters struct {
	cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

var (
	perfPSAPIDLL               = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfoRW = perfPSAPIDLL.NewProc("GetProcessMemoryInfo")
)

func perfProcessWorkingSet(pid uint32) (uint64, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(handle)
	var counters perfProcessMemoryCounters
	counters.cb = uint32(unsafe.Sizeof(counters))
	ret, _, callErr := procGetProcessMemoryInfoRW.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&counters)),
		uintptr(counters.cb),
	)
	if ret == 0 {
		return 0, fmt.Errorf("GetProcessMemoryInfo: %w", callErr)
	}
	return uint64(counters.WorkingSetSize), nil
}
