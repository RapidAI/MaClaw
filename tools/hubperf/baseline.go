package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const maintenanceLogMarker = "[hubcenter][db] maintenance "
const maxMaintenanceSamples = 1000

var maintenanceLineRe = regexp.MustCompile(`file_bytes=(\d+) wal_bytes=(\d+) freelist_pages=(\d+) auto_vacuum=(\S+) pending_ops=(\d+) ack_known=(true|false) ack_seq=(\d+) free_bytes=(\d+) conversion=(.*)$`)

type profileArtifact struct {
	Service string `json:"service"`
	Kind    string `json:"kind"`
	URL     string `json:"url"`
	File    string `json:"file,omitempty"`
	Bytes   int64  `json:"bytes"`
	Error   string `json:"error,omitempty"`
}

type sqliteFileSizes struct {
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	Bytes     int64  `json:"bytes"`
	WALExists bool   `json:"wal_exists"`
	WALBytes  int64  `json:"wal_bytes"`
	SHMExists bool   `json:"shm_exists"`
	SHMBytes  int64  `json:"shm_bytes"`
}

type processMetric struct {
	PID           int    `json:"pid"`
	Source        string `json:"source"`
	RSSBytes      int64  `json:"rss_bytes,omitempty"`
	PeakRSSBytes  int64  `json:"peak_rss_bytes,omitempty"`
	PrivateBytes  int64  `json:"private_bytes,omitempty"`
	Threads       int    `json:"threads,omitempty"`
	GoMaxProcsEnv string `json:"gomaxprocs_env,omitempty"`
	Error         string `json:"error,omitempty"`
}

type maintenanceSample struct {
	Timestamp     string `json:"timestamp,omitempty"`
	FileBytes     int64  `json:"file_bytes"`
	WALBytes      int64  `json:"wal_bytes"`
	FreelistPages int64  `json:"freelist_pages"`
	AutoVacuum    string `json:"auto_vacuum,omitempty"`
	PendingOps    int64  `json:"pending_ops"`
	AckKnown      bool   `json:"ack_known"`
	AckSeq        int64  `json:"ack_seq"`
	FreeBytes     int64  `json:"free_bytes"`
	Conversion    string `json:"conversion,omitempty"`
}

type maintenanceReport struct {
	LogPath          string              `json:"log_path"`
	RawLinesFile     string              `json:"raw_lines_file,omitempty"`
	MatchedLines     int                 `json:"matched_lines"`
	ParsedSamples    int                 `json:"parsed_samples"`
	MalformedLines   int                 `json:"malformed_lines"`
	SamplesTruncated bool                `json:"samples_truncated,omitempty"`
	First            *maintenanceSample  `json:"first,omitempty"`
	Last             *maintenanceSample  `json:"last,omitempty"`
	Samples          []maintenanceSample `json:"samples,omitempty"`
}

type baselineReport struct {
	CapturedAt     string                     `json:"captured_at"`
	Hostname       string                     `json:"hostname,omitempty"`
	OS             string                     `json:"os"`
	Arch           string                     `json:"arch"`
	NumCPU         int                        `json:"num_cpu"`
	ProfileSeconds int                        `json:"profile_seconds"`
	OutDir         string                     `json:"out_dir"`
	Profiles       []profileArtifact          `json:"profiles"`
	Processes      map[string]processMetric   `json:"processes,omitempty"`
	Databases      map[string]sqliteFileSizes `json:"databases,omitempty"`
	Maintenance    *maintenanceReport         `json:"maintenance,omitempty"`
	Errors         []string                   `json:"errors,omitempty"`
	Notes          []string                   `json:"notes,omitempty"`
}

func runBaseline(args []string) error {
	fs := newFlagSet("baseline")
	outDirFlag := fs.String("out", "baseline-capture", "output directory for profiles and baseline report")
	hubPprof := fs.String("hub-pprof", "http://127.0.0.1:6060", "hub pprof base URL")
	hcPprof := fs.String("hubcenter-pprof", "http://127.0.0.1:6061", "hubcenter pprof base URL")
	profileSeconds := fs.Int("profile-seconds", 30, "CPU profile sampling seconds")
	hubDB := fs.String("hub-db", "", "hub SQLite database path (also measures -wal/-shm)")
	hcDB := fs.String("hubcenter-db", "", "hubcenter SQLite database path (also measures -wal/-shm)")
	hcLog := fs.String("hubcenter-log", "", "hubcenter log file path to extract maintenance lines")
	hubPID := fs.Int("hub-pid", 0, "hub process id for RSS/threads sampling")
	hcPID := fs.Int("hubcenter-pid", 0, "hubcenter process id for RSS/threads sampling")
	skipProfiles := fs.Bool("skip-profiles", false, "skip pprof downloads")
	skipHub := fs.Bool("skip-hub", false, "skip hub pprof collection")
	skipHC := fs.Bool("skip-hubcenter", false, "skip hubcenter pprof collection")
	strict := fs.Bool("strict", false, "return an error when any requested artifact failed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	outDir := strings.TrimSpace(*outDirFlag)
	if outDir == "" {
		return errors.New("-out is required")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	report := baselineReport{
		CapturedAt:     time.Now().UTC().Format(time.RFC3339),
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		NumCPU:         runtime.NumCPU(),
		ProfileSeconds: *profileSeconds,
		OutDir:         outDir,
		Profiles:       []profileArtifact{},
	}
	if host, err := os.Hostname(); err == nil {
		report.Hostname = host
	}
	report.Notes = append(report.Notes, "Target process GOMAXPROCS is recorded from /proc/<pid>/environ on Linux when present; otherwise the Go default equals host NumCPU (record the operator override manually if set by a service manager).")
	report.Notes = append(report.Notes, "On Windows, RSS is WorkingSet64 and includes resident memory-mapped pages (for example a local embedding-model GGUF mmap in hubcenter); compare it with the heap profile before attributing the working set to the Go heap.")
	if !*skipProfiles {
		if *profileSeconds <= 0 {
			return fmt.Errorf("invalid -profile-seconds %d", *profileSeconds)
		}
		client := &http.Client{Timeout: time.Duration(*profileSeconds+60) * time.Second}
		type profileSpec struct {
			kind     string
			endpoint string
			suffix   string
			query    string
		}
		specs := []profileSpec{
			{kind: "cpu", endpoint: "profile", suffix: "cpu.pb.gz", query: fmt.Sprintf("seconds=%d", *profileSeconds)},
			{kind: "heap", endpoint: "heap", suffix: "heap.pb.gz"},
			{kind: "allocs", endpoint: "allocs", suffix: "allocs.pb.gz"},
			{kind: "goroutine", endpoint: "goroutine", suffix: "goroutine.txt", query: "debug=2"},
		}
		services := []struct {
			name string
			base string
			skip bool
		}{
			{name: "hub", base: strings.TrimSpace(*hubPprof), skip: *skipHub},
			{name: "hubcenter", base: strings.TrimSpace(*hcPprof), skip: *skipHC},
		}
		for _, svc := range services {
			if svc.skip {
				continue
			}
			for _, spec := range specs {
				a, err := collectProfileArtifact(client, svc.name, spec.kind, spec.endpoint, spec.suffix, svc.base, spec.query, outDir)
				report.Profiles = append(report.Profiles, a)
				if err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("%s %s: %v", svc.name, spec.kind, err))
				}
			}
		}
	}
	if dbPath := strings.TrimSpace(*hubDB); dbPath != "" {
		if report.Databases == nil {
			report.Databases = map[string]sqliteFileSizes{}
		}
		report.Databases["hub"] = collectSQLiteFiles(dbPath)
	}
	if dbPath := strings.TrimSpace(*hcDB); dbPath != "" {
		if report.Databases == nil {
			report.Databases = map[string]sqliteFileSizes{}
		}
		report.Databases["hubcenter"] = collectSQLiteFiles(dbPath)
	}
	if *hubPID > 0 {
		if report.Processes == nil {
			report.Processes = map[string]processMetric{}
		}
		pm := collectProcessMetrics(*hubPID)
		report.Processes["hub"] = pm
		if pm.Error != "" {
			report.Errors = append(report.Errors, "hub process: "+pm.Error)
		}
	}
	if *hcPID > 0 {
		if report.Processes == nil {
			report.Processes = map[string]processMetric{}
		}
		pm := collectProcessMetrics(*hcPID)
		report.Processes["hubcenter"] = pm
		if pm.Error != "" {
			report.Errors = append(report.Errors, "hubcenter process: "+pm.Error)
		}
	}
	if logPath := strings.TrimSpace(*hcLog); logPath != "" {
		m, err := collectMaintenanceLog(logPath, outDir)
		if err != nil {
			report.Errors = append(report.Errors, "hubcenter log: "+err.Error())
		} else {
			report.Maintenance = m
		}
	}
	reportPath := filepath.Join(outDir, "baseline-report.json")
	if err := writeJSONFile(reportPath, report); err != nil {
		return err
	}
	summaryPath := filepath.Join(outDir, "baseline-summary.md")
	if err := os.WriteFile(summaryPath, []byte(renderBaselineSummary(report)), 0o644); err != nil {
		return err
	}
	fmt.Printf("baseline: profiles=%d errors=%d report=%s summary=%s\n", len(report.Profiles), len(report.Errors), reportPath, summaryPath)
	if *strict && len(report.Errors) > 0 {
		return fmt.Errorf("%d baseline collection error(s)", len(report.Errors))
	}
	return nil
}

func collectProfileArtifact(client *http.Client, service, kind, endpoint, suffix, baseURL, query, outDir string) (profileArtifact, error) {
	artifact := profileArtifact{Service: service, Kind: kind}
	if strings.TrimSpace(baseURL) == "" {
		artifact.Error = "pprof base URL is empty"
		return artifact, errors.New(artifact.Error)
	}
	url := strings.TrimRight(baseURL, "/") + "/debug/pprof/" + endpoint
	if query != "" {
		url += "?" + query
	}
	artifact.URL = url
	fileName := service + "-" + suffix
	filePath := filepath.Join(outDir, fileName)
	resp, err := client.Get(url)
	if err != nil {
		artifact.Error = err.Error()
		return artifact, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		artifact.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		_, _ = io.Copy(io.Discard, resp.Body)
		return artifact, errors.New(artifact.Error)
	}
	f, err := os.Create(filePath)
	if err != nil {
		artifact.Error = err.Error()
		return artifact, err
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	artifact.Bytes = n
	if copyErr != nil {
		artifact.Error = copyErr.Error()
		return artifact, copyErr
	}
	if closeErr != nil {
		artifact.Error = closeErr.Error()
		return artifact, closeErr
	}
	artifact.File = fileName
	return artifact, nil
}

func collectSQLiteFiles(path string) sqliteFileSizes {
	out := sqliteFileSizes{Path: path}
	statFile := func(p string) (bool, int64) {
		fi, err := os.Stat(p)
		if err != nil {
			return false, 0
		}
		return true, fi.Size()
	}
	out.Exists, out.Bytes = statFile(path)
	out.WALExists, out.WALBytes = statFile(path + "-wal")
	out.SHMExists, out.SHMBytes = statFile(path + "-shm")
	return out
}

func collectProcessMetrics(pid int) processMetric {
	pm := processMetric{PID: pid, Source: runtime.GOOS}
	if pid <= 0 {
		pm.Error = "pid not provided"
		return pm
	}
	switch runtime.GOOS {
	case "linux":
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
		if err != nil {
			pm.Error = err.Error()
			return pm
		}
		rssKB, peakKB, threads, err := parseProcStatus(string(data))
		if err != nil {
			pm.Error = err.Error()
			return pm
		}
		pm.RSSBytes = rssKB * 1024
		pm.PeakRSSBytes = peakKB * 1024
		pm.Threads = threads
		if env, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid)); err == nil {
			for _, kv := range strings.Split(string(env), "\x00") {
				if strings.HasPrefix(kv, "GOMAXPROCS=") {
					pm.GoMaxProcsEnv = strings.TrimPrefix(kv, "GOMAXPROCS=")
				}
			}
		}
	case "windows":
		ps := fmt.Sprintf("$p = Get-Process -Id %d -ErrorAction Stop; Write-Output ('{0},{1},{2},{3}' -f $p.WorkingSet64,$p.PeakWorkingSet64,$p.PrivateMemorySize64,$p.Threads.Count)", pid)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Output()
		if err != nil {
			pm.Error = err.Error()
			return pm
		}
		rss, peak, priv, threads, parseErr := parseWindowsProcessMetrics(string(out))
		if parseErr != nil {
			pm.Error = parseErr.Error()
			return pm
		}
		pm.Source = "powershell"
		pm.RSSBytes = rss
		pm.PeakRSSBytes = peak
		pm.PrivateBytes = priv
		pm.Threads = threads
	default:
		pm.Error = "process metrics unsupported on " + runtime.GOOS
	}
	return pm
}

// parseWindowsProcessMetrics parses "WorkingSet64,PeakWorkingSet64,PrivateMemorySize64,Threads".
func parseWindowsProcessMetrics(out string) (rss, peak, priv int64, threads int, err error) {
	trimmed := strings.TrimSpace(out)
	parts := strings.Split(trimmed, ",")
	if len(parts) != 4 {
		return 0, 0, 0, 0, fmt.Errorf("unexpected process metric output %q", trimmed)
	}
	rss, err1 := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	peak, err2 := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	priv, err3 := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
	threads, err4 := strconv.Atoi(strings.TrimSpace(parts[3]))
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return 0, 0, 0, 0, fmt.Errorf("parse process metrics %q failed", trimmed)
	}
	return rss, peak, priv, threads, nil
}

func parseProcStatus(status string) (rssKB, peakKB int64, threads int, err error) {
	foundRSS := false
	scanner := bufio.NewScanner(strings.NewReader(status))
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "VmRSS:":
			v, parseErr := strconv.ParseInt(fields[1], 10, 64)
			if parseErr != nil {
				return 0, 0, 0, fmt.Errorf("parse VmRSS: %w", parseErr)
			}
			rssKB = v
			foundRSS = true
		case "VmHWM:":
			v, parseErr := strconv.ParseInt(fields[1], 10, 64)
			if parseErr != nil {
				return 0, 0, 0, fmt.Errorf("parse VmHWM: %w", parseErr)
			}
			peakKB = v
		case "Threads:":
			v, parseErr := strconv.Atoi(fields[1])
			if parseErr != nil {
				return 0, 0, 0, fmt.Errorf("parse Threads: %w", parseErr)
			}
			threads = v
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, 0, 0, err
	}
	if !foundRSS {
		return 0, 0, 0, errors.New("VmRSS not found in /proc status")
	}
	return rssKB, peakKB, threads, nil
}

func parseMaintenanceLine(line string) (maintenanceSample, bool) {
	idx := strings.Index(line, maintenanceLogMarker)
	if idx < 0 {
		return maintenanceSample{}, false
	}
	m := maintenanceLineRe.FindStringSubmatch(strings.TrimSpace(line[idx+len(maintenanceLogMarker):]))
	if m == nil {
		return maintenanceSample{}, false
	}
	fileBytes, err1 := strconv.ParseInt(m[1], 10, 64)
	walBytes, err2 := strconv.ParseInt(m[2], 10, 64)
	freelist, err3 := strconv.ParseInt(m[3], 10, 64)
	pendingOps, err4 := strconv.ParseInt(m[5], 10, 64)
	ackSeq, err5 := strconv.ParseInt(m[7], 10, 64)
	freeBytes, err6 := strconv.ParseInt(m[8], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil {
		return maintenanceSample{}, false
	}
	return maintenanceSample{
		Timestamp:     strings.TrimSpace(line[:idx]),
		FileBytes:     fileBytes,
		WALBytes:      walBytes,
		FreelistPages: freelist,
		AutoVacuum:    m[4],
		PendingOps:    pendingOps,
		AckKnown:      m[6] == "true",
		AckSeq:        ackSeq,
		FreeBytes:     freeBytes,
		Conversion:    strings.TrimSpace(m[9]),
	}, true
}

func collectMaintenanceLog(logPath, outDir string) (*maintenanceReport, error) {
	f, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rep := &maintenanceReport{LogPath: logPath}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var raw []string
	var samples []maintenanceSample
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.Contains(line, maintenanceLogMarker) {
			continue
		}
		rep.MatchedLines++
		raw = append(raw, line)
		sample, ok := parseMaintenanceLine(line)
		if !ok {
			rep.MalformedLines++
			continue
		}
		samples = append(samples, sample)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	rep.ParsedSamples = len(samples)
	if len(samples) > 0 {
		first := samples[0]
		last := samples[len(samples)-1]
		rep.First = &first
		rep.Last = &last
		if len(samples) > maxMaintenanceSamples {
			samples = samples[len(samples)-maxMaintenanceSamples:]
			rep.SamplesTruncated = true
		}
		rep.Samples = samples
	}
	if len(raw) > 0 {
		rawPath := filepath.Join(outDir, "hubcenter-maintenance.log")
		if err := os.WriteFile(rawPath, []byte(strings.Join(raw, "\n")+"\n"), 0o644); err != nil {
			return nil, err
		}
		rep.RawLinesFile = rawPath
	}
	return rep, nil
}

func renderBaselineSummary(r baselineReport) string {
	var b strings.Builder
	b.WriteString("# Hub / HubCenter baseline capture\n\n")
	fmt.Fprintf(&b, "- Captured at: %s\n", r.CapturedAt)
	fmt.Fprintf(&b, "- Host: %s (%s/%s, NumCPU=%d)\n", r.Hostname, r.OS, r.Arch, r.NumCPU)
	fmt.Fprintf(&b, "- Profile seconds: %d\n", r.ProfileSeconds)
	fmt.Fprintf(&b, "- Output directory: %s\n\n", r.OutDir)
	b.WriteString("## Profiles\n\n")
	if len(r.Profiles) == 0 {
		b.WriteString("_No pprof artifacts requested._\n\n")
	} else {
		b.WriteString("| Service | Kind | File | Bytes | Error |\n|---|---|---|---:|---|\n")
		for _, p := range r.Profiles {
			fmt.Fprintf(&b, "| %s | %s | %s | %d | %s |\n", p.Service, p.Kind, p.File, p.Bytes, p.Error)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Processes\n\n")
	if len(r.Processes) == 0 {
		b.WriteString("_No process ids supplied._\n\n")
	} else {
		b.WriteString("| Service | PID | RSS bytes | Peak RSS bytes | Private bytes | Threads | GOMAXPROCS env | Error |\n|---|---:|---:|---:|---:|---:|---|---|\n")
		for _, name := range []string{"hub", "hubcenter"} {
			pm, ok := r.Processes[name]
			if !ok {
				continue
			}
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %d | %s | %s |\n", name, pm.PID, pm.RSSBytes, pm.PeakRSSBytes, pm.PrivateBytes, pm.Threads, pm.GoMaxProcsEnv, pm.Error)
		}
		b.WriteString("\n")
	}
	b.WriteString("## SQLite files\n\n")
	if len(r.Databases) == 0 {
		b.WriteString("_No database paths supplied._\n\n")
	} else {
		b.WriteString("| Service | DB bytes | WAL bytes | SHM bytes | Path |\n|---|---:|---:|---:|---|\n")
		for _, name := range []string{"hub", "hubcenter"} {
			db, ok := r.Databases[name]
			if !ok {
				continue
			}
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %s |\n", name, db.Bytes, db.WALBytes, db.SHMBytes, db.Path)
		}
		b.WriteString("\n")
	}
	b.WriteString("## HubCenter maintenance log\n\n")
	if r.Maintenance == nil {
		b.WriteString("_No maintenance log supplied._\n\n")
	} else {
		m := r.Maintenance
		fmt.Fprintf(&b, "- Log: %s\n- Matched lines: %d\n- Parsed samples: %d\n- Malformed lines: %d\n", m.LogPath, m.MatchedLines, m.ParsedSamples, m.MalformedLines)
		if m.RawLinesFile != "" {
			fmt.Fprintf(&b, "- Raw maintenance lines: %s\n", m.RawLinesFile)
		}
		if m.First != nil && m.Last != nil {
			fmt.Fprintf(&b, "- First: file_bytes=%d wal_bytes=%d freelist_pages=%d pending_ops=%d\n", m.First.FileBytes, m.First.WALBytes, m.First.FreelistPages, m.First.PendingOps)
			fmt.Fprintf(&b, "- Last: file_bytes=%d wal_bytes=%d freelist_pages=%d pending_ops=%d\n", m.Last.FileBytes, m.Last.WALBytes, m.Last.FreelistPages, m.Last.PendingOps)
		}
		b.WriteString("\n")
	}
	if len(r.Errors) > 0 {
		b.WriteString("## Errors\n\n")
		for _, e := range r.Errors {
			fmt.Fprintf(&b, "- %s\n", e)
		}
		b.WriteString("\n")
	}
	if len(r.Notes) > 0 {
		b.WriteString("## Notes\n\n")
		for _, n := range r.Notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
	}
	return b.String()
}
