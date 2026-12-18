package guiapp

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Upload limits shared with HubCenter. Variables (not constants) so tests can
// lower them without generating 100 MB of diagnostics.
var (
	bugReportArchiveLimitBytes int64 = 100 << 20
	bugReportTrimBudgetBytes   int64 = 95 << 20
	bugReportUploadLimitBytes  int64 = 120 << 20
)

const (
	bugReportTrimManifestName       = "diagnostics-trim.txt"
	bugReportTrimManifestReserve    = 4096
	bugReportTrimMaxRebuildAttempts = 8
)

type bugReportDiagUnitKind int

const (
	bugReportUnitWholeFile bugReportDiagUnitKind = iota
	bugReportUnitLogRecord
	bugReportUnitTrajectoryEntry
)

type bugReportLogRecord struct {
	start, end int64
	ts         time.Time
	compressed int64
}

type bugReportTrajectoryEntryMeta struct {
	ts         time.Time
	rawSize    int64
	compressed int64
}

type bugReportDiagUnit struct {
	ts         time.Time
	fileIdx    int
	kind       bugReportDiagUnitKind
	index      int
	start, end int64
	rawSize    int64
	compressed int64
}

type bugReportDiagFile struct {
	zipPath  string
	fullPath string
	source   string
	modTime  time.Time
	size     int64
	kind     bugReportDiagUnitKind
	records  []bugReportLogRecord
	entries  []bugReportTrajectoryEntryMeta
	unitIdxs []int
}

type bugReportTrimPlan struct {
	keep      []bool
	tailLimit []int64
	cutoff    time.Time
	useCutoff bool
	fallback  bool
	tailCount int
}

func newBugReportTrimPlan(n int) *bugReportTrimPlan {
	return &bugReportTrimPlan{keep: make([]bool, n), tailLimit: make([]int64, n)}
}

type bugReportCountingWriter struct{ n int64 }

func (c *bugReportCountingWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

type bugReportDeflateEstimator struct {
	cw bugReportCountingWriter
	zw *flate.Writer
}

func newBugReportDeflateEstimator() *bugReportDeflateEstimator {
	e := &bugReportDeflateEstimator{}
	zw, err := flate.NewWriter(&e.cw, flate.DefaultCompression)
	if err == nil {
		e.zw = zw
	}
	return e
}

func (e *bugReportDeflateEstimator) size(data []byte) int64 {
	if len(data) == 0 {
		return 0
	}
	if e == nil || e.zw == nil || len(data) <= 1024 {
		// Small records are estimated at their raw size: this is a safe
		// upper bound and avoids spinning up deflate for every log line.
		return int64(len(data))
	}
	e.cw.n = 0
	e.zw.Reset(&e.cw)
	_, _ = e.zw.Write(data)
	_ = e.zw.Close()
	return e.cw.n
}

func bugReportEstimateDeflatedSize(data []byte) int64 {
	return newBugReportDeflateEstimator().size(data)
}

func bugReportParseAnyTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05.000", "2006-01-02 15:04:05", "2006/01/02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func bugReportTimestampBoundary(line []byte, idx int) bool {
	if idx >= len(line) {
		return true
	}
	c := line[idx]
	return c < '0' || c > '9'
}

// bugReportLineTimestamp parses the leading timestamp of one log line. It
// recognizes Go's log.LstdFlags prefix, RFC3339 tokens, and JSON lines carrying
// a time/timestamp field.
func bugReportLineTimestamp(line []byte) (time.Time, bool) {
	line = bytes.TrimPrefix(line, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimLeft(line, " 	")
	if len(trimmed) == 0 {
		return time.Time{}, false
	}
	if len(trimmed) >= 19 {
		if t, err := time.ParseInLocation("2006/01/02 15:04:05", string(trimmed[:19]), time.Local); err == nil && bugReportTimestampBoundary(trimmed, 19) {
			return t, true
		}
	}
	if len(trimmed) >= 23 {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05.000", string(trimmed[:23]), time.Local); err == nil && bugReportTimestampBoundary(trimmed, 23) {
			return t, true
		}
	}
	if len(trimmed) >= 19 {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", string(trimmed[:19]), time.Local); err == nil && bugReportTimestampBoundary(trimmed, 19) {
			return t, true
		}
	}
	token := trimmed
	if tokenEnd := bytes.IndexAny(trimmed, " \t\r\n"); tokenEnd >= 0 {
		token = trimmed[:tokenEnd]
	}
	if len(token) >= 20 && bytes.IndexByte(token, 'T') > 0 {
		if t, err := time.Parse(time.RFC3339Nano, string(token)); err == nil {
			return t, true
		}
	}
	if trimmed[0] == '{' {
		var obj struct {
			Time      string `json:"time"`
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(trimmed, &obj) == nil {
			for _, raw := range []string{obj.Time, obj.Timestamp} {
				if t, ok := bugReportParseAnyTime(raw); ok {
					return t, true
				}
			}
		}
	}
	return time.Time{}, false
}

// bugReportParseLogRecords splits log bytes into timestamped records. A record
// starts at a timestamped line and includes following continuation lines; any
// lines before the first timestamped line are attached to the first record.
// It returns nil when the file has no recognizable timestamp at all.
func bugReportParseLogRecords(data []byte) []bugReportLogRecord {
	var records []bugReportLogRecord
	var curStart int64
	var curTS time.Time
	haveCur := false
	pos := int64(0)
	total := int64(len(data))
	for pos < total {
		nl := bytes.IndexByte(data[pos:], '\n')
		lineEnd := total
		if nl >= 0 {
			lineEnd = pos + int64(nl) + 1
		}
		if ts, ok := bugReportLineTimestamp(data[pos:lineEnd]); ok {
			if !haveCur {
				haveCur = true
				curStart = 0
				curTS = ts
			} else {
				records = append(records, bugReportLogRecord{start: curStart, end: pos, ts: curTS})
				curStart = pos
				curTS = ts
			}
		}
		pos = lineEnd
	}
	if haveCur {
		records = append(records, bugReportLogRecord{start: curStart, end: total, ts: curTS})
	}
	return records
}

func bugReportTrajectoryFallbackTime(fields map[string]json.RawMessage, baseName string, modTime time.Time) time.Time {
	parseField := func(name string) (time.Time, bool) {
		raw, ok := fields[name]
		if !ok {
			return time.Time{}, false
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return time.Time{}, false
		}
		return bugReportParseAnyTime(s)
	}
	if t, ok := parseField("start_time"); ok {
		return t
	}
	if t, ok := parseField("end_time"); ok {
		return t
	}
	if len(baseName) >= 19 {
		if t, err := time.ParseInLocation("2006-01-02_15-04-05", baseName[:19], time.Local); err == nil {
			return t
		}
	}
	return modTime
}

func bugReportReadDiagnosticFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// analyzeBugReportDiagnostics walks logs/ and trajectories/ with the same skip
// rules as archive creation and turns their contents into time-ordered units.
func analyzeBugReportDiagnostics(baseDir string) ([]*bugReportDiagFile, []bugReportDiagUnit, error) {
	var files []*bugReportDiagFile
	var units []bugReportDiagUnit
	estimator := newBugReportDeflateEstimator()
	for _, root := range []string{"logs", "trajectories"} {
		rootDir := filepath.Join(baseDir, root)
		baseInfo, statErr := os.Lstat(rootDir)
		if statErr != nil {
			if !os.IsNotExist(statErr) {
				log.Printf("[bug-report] skipping unreadable %s directory %s: %v", root, rootDir, statErr)
			}
			continue
		}
		if baseInfo.Mode()&os.ModeSymlink != 0 {
			log.Printf("[bug-report] skipping symbolic-link diagnostic root: %s", rootDir)
			continue
		}
		if !baseInfo.IsDir() {
			log.Printf("[bug-report] skipping %s because it is not a directory: %s", root, rootDir)
			continue
		}
		if err := filepath.Walk(rootDir, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				if os.IsPermission(walkErr) {
					log.Printf("[bug-report] skipping inaccessible diagnostic path %s: %v", path, walkErr)
					return nil
				}
				return walkErr
			}
			if info == nil || info.IsDir() {
				return nil
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(baseDir, path)
			if err != nil {
				return err
			}
			data, err := bugReportReadDiagnosticFile(path)
			if err != nil {
				if os.IsPermission(err) || os.IsNotExist(err) {
					log.Printf("[bug-report] skipping unreadable diagnostic file %s: %v", path, err)
					return nil
				}
				return err
			}
			f := &bugReportDiagFile{
				zipPath:  filepath.ToSlash(rel),
				fullPath: path,
				source:   root,
				modTime:  info.ModTime(),
				size:     int64(len(data)),
			}
			addUnit := func(u bugReportDiagUnit) {
				u.fileIdx = len(files)
				f.unitIdxs = append(f.unitIdxs, len(units))
				units = append(units, u)
			}
			if root == "logs" {
				records := bugReportParseLogRecords(data)
				if len(records) == 0 {
					f.kind = bugReportUnitWholeFile
					addUnit(bugReportDiagUnit{
						ts:         info.ModTime(),
						kind:       bugReportUnitWholeFile,
						start:      0,
						end:        int64(len(data)),
						rawSize:    int64(len(data)),
						compressed: estimator.size(data),
					})
				} else {
					f.kind = bugReportUnitLogRecord
					f.records = records
					for i := range f.records {
						r := &f.records[i]
						r.compressed = estimator.size(data[r.start:r.end])
						addUnit(bugReportDiagUnit{
							ts:         r.ts,
							kind:       bugReportUnitLogRecord,
							index:      i,
							start:      r.start,
							end:        r.end,
							rawSize:    r.end - r.start,
							compressed: r.compressed,
						})
					}
				}
			} else {
				var fields map[string]json.RawMessage
				fallbackTs := info.ModTime()
				if json.Unmarshal(data, &fields) == nil {
					fallbackTs = bugReportTrajectoryFallbackTime(fields, filepath.Base(path), info.ModTime())
					var rawEntries []json.RawMessage
					if rawField, ok := fields["entries"]; ok && json.Unmarshal(rawField, &rawEntries) == nil && len(rawEntries) > 0 {
						f.kind = bugReportUnitTrajectoryEntry
						for i, raw := range rawEntries {
							var hdr struct {
								Timestamp string `json:"timestamp"`
							}
							_ = json.Unmarshal(raw, &hdr)
							ts, ok := bugReportParseAnyTime(hdr.Timestamp)
							if !ok {
								ts = fallbackTs
							}
							meta := bugReportTrajectoryEntryMeta{
								ts:         ts,
								rawSize:    int64(len(raw)),
								compressed: estimator.size(raw),
							}
							f.entries = append(f.entries, meta)
							addUnit(bugReportDiagUnit{
								ts:         ts,
								kind:       bugReportUnitTrajectoryEntry,
								index:      i,
								rawSize:    meta.rawSize,
								compressed: meta.compressed,
							})
						}
					}
				}
				if len(f.unitIdxs) == 0 {
					f.kind = bugReportUnitWholeFile
					addUnit(bugReportDiagUnit{
						ts:         fallbackTs,
						kind:       bugReportUnitWholeFile,
						start:      0,
						end:        int64(len(data)),
						rawSize:    int64(len(data)),
						compressed: estimator.size(data),
					})
				}
			}
			files = append(files, f)
			return nil
		}); err != nil && !os.IsNotExist(err) && !os.IsPermission(err) {
			return nil, nil, err
		}
	}
	return files, units, nil
}

func bugReportUnitOrderNewestFirst(units []bugReportDiagUnit) []int {
	order := make([]int, len(units))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		ua, ub := &units[order[a]], &units[order[b]]
		if !ua.ts.Equal(ub.ts) {
			return ua.ts.After(ub.ts)
		}
		if ua.fileIdx != ub.fileIdx {
			return ua.fileIdx < ub.fileIdx
		}
		return ua.index < ub.index
	})
	return order
}

// chooseBugReportCutoff fills the budget newest-first and returns the oldest
// accepted timestamp. Every unit with ts >= cutoff is kept for both logs and
// trajectories; ties are accepted as a whole group.
func chooseBugReportCutoff(units []bugReportDiagUnit, budget int64) (time.Time, bool) {
	order := bugReportUnitOrderNewestFirst(units)
	var used int64
	var lastTS time.Time
	accepted := 0
	for i := 0; i < len(order); {
		ts := units[order[i]].ts
		j := i
		var groupCost int64
		for j < len(order) && units[order[j]].ts.Equal(ts) {
			groupCost += units[order[j]].compressed
			j++
		}
		if accepted > 0 && used+groupCost > budget {
			break
		}
		used += groupCost
		lastTS = ts
		accepted += j - i
		i = j
	}
	if accepted == 0 {
		return time.Time{}, false
	}
	return lastTS, true
}

// advanceBugReportCutoff raises cutoff far enough to drop about excess bytes,
// always keeping the newest timestamp group intact for the fallback path.
func advanceBugReportCutoff(units []bugReportDiagUnit, cutoff time.Time, excess int64) (time.Time, bool) {
	type group struct {
		ts   time.Time
		cost int64
	}
	byKey := map[int64]int{}
	var groups []group
	for i := range units {
		u := &units[i]
		if u.ts.Before(cutoff) {
			continue
		}
		key := u.ts.UnixNano()
		if idx, ok := byKey[key]; ok {
			groups[idx].cost += u.compressed
		} else {
			byKey[key] = len(groups)
			groups = append(groups, group{ts: u.ts, cost: u.compressed})
		}
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].ts.Before(groups[j].ts) })
	if len(groups) <= 1 {
		return time.Time{}, false
	}
	if excess < 0 {
		excess = 0
	}
	var dropped int64
	idx := 0
	for idx < len(groups)-1 {
		dropped += groups[idx].cost
		idx++
		if dropped >= excess {
			break
		}
	}
	if idx >= len(groups) {
		return time.Time{}, false
	}
	return groups[idx].ts, true
}

func bugReportPlanFromCutoff(units []bugReportDiagUnit, cutoff time.Time) *bugReportTrimPlan {
	plan := newBugReportTrimPlan(len(units))
	plan.cutoff = cutoff
	plan.useCutoff = true
	for i := range units {
		plan.keep[i] = !units[i].ts.Before(cutoff)
	}
	return plan
}

// buildFallbackBugReportPlan keeps newest units one by one. If the newest
// remaining raw unit cannot fit, a log record or whole file is tail-truncated;
// trajectory entries cannot be cut in half and are skipped.
func buildFallbackBugReportPlan(units []bugReportDiagUnit, budget int64) *bugReportTrimPlan {
	plan := newBugReportTrimPlan(len(units))
	plan.fallback = true
	remaining := budget
	for _, idx := range bugReportUnitOrderNewestFirst(units) {
		if remaining <= 0 {
			break
		}
		u := &units[idx]
		if u.compressed <= remaining {
			plan.keep[idx] = true
			remaining -= u.compressed
			continue
		}
		if (u.kind == bugReportUnitLogRecord || u.kind == bugReportUnitWholeFile) && u.rawSize > 0 {
			ratio := float64(u.compressed) / float64(u.rawSize)
			if ratio < 0.02 {
				ratio = 0.02
			}
			tailRaw := int64(float64(remaining) / ratio * 0.85)
			if tailRaw > u.rawSize {
				tailRaw = u.rawSize
			}
			if tailRaw > 0 {
				plan.keep[idx] = true
				plan.tailLimit[idx] = tailRaw
				plan.tailCount++
			}
			break
		}
	}
	return plan
}

func bugReportPlanKeepsAny(plan *bugReportTrimPlan) bool {
	if plan == nil {
		return false
	}
	for _, keep := range plan.keep {
		if keep {
			return true
		}
	}
	return false
}

func bugReportFileSelectedUnits(f *bugReportDiagFile, plan *bugReportTrimPlan) []int {
	var selected []int
	for _, ui := range f.unitIdxs {
		if ui < len(plan.keep) && plan.keep[ui] {
			selected = append(selected, ui)
		}
	}
	return selected
}

func bugReportTrimManifest(plan *bugReportTrimPlan, units []bugReportDiagUnit, files []*bugReportDiagFile, originalSize, budget int64) []byte {
	var logTotal, logKept, trajTotal, trajKept, untimedTotal, untimedKept int
	var keptBytes, droppedBytes int64
	for i := range units {
		u := &units[i]
		kept := plan.keep[i]
		size := u.rawSize
		if kept && plan.tailLimit[i] > 0 && plan.tailLimit[i] < size {
			size = plan.tailLimit[i]
		}
		if kept {
			keptBytes += size
			droppedBytes += u.rawSize - size
		} else {
			droppedBytes += u.rawSize
		}
		switch u.kind {
		case bugReportUnitLogRecord:
			logTotal++
			if kept {
				logKept++
			}
		case bugReportUnitTrajectoryEntry:
			trajTotal++
			if kept {
				trajKept++
			}
		case bugReportUnitWholeFile:
			untimedTotal++
			if kept {
				untimedKept++
			}
		}
	}
	keptFiles, droppedFiles := 0, 0
	for _, f := range files {
		if len(bugReportFileSelectedUnits(f, plan)) > 0 {
			keptFiles++
		} else {
			droppedFiles++
		}
	}
	mode := "time-cutoff"
	if plan.fallback {
		mode = "fallback-newest-first"
	}
	if len(files) > 0 && keptFiles == 0 {
		mode = "root-files-only"
	}
	var b strings.Builder
	b.WriteString("# MaClaw diagnostics trim notice\n")
	fmt.Fprintf(&b, "reason: compressed diagnostics archive exceeded the upload limit (%d bytes); trim target %d bytes\n", bugReportArchiveLimitBytes, budget)
	fmt.Fprintf(&b, "original_archive_bytes: %d\n", originalSize)
	fmt.Fprintf(&b, "mode: %s\n", mode)
	if plan.useCutoff && !plan.cutoff.IsZero() {
		fmt.Fprintf(&b, "cutoff_time: %s\n", plan.cutoff.Format(time.RFC3339Nano))
	}
	fmt.Fprintf(&b, "logs: records_total=%d records_kept=%d records_dropped=%d\n", logTotal, logKept, logTotal-logKept)
	fmt.Fprintf(&b, "trajectories: entries_total=%d entries_kept=%d entries_dropped=%d\n", trajTotal, trajKept, trajTotal-trajKept)
	fmt.Fprintf(&b, "untimed_files: total=%d kept=%d dropped=%d\n", untimedTotal, untimedKept, untimedTotal-untimedKept)
	fmt.Fprintf(&b, "diagnostic_files: kept=%d dropped=%d\n", keptFiles, droppedFiles)
	fmt.Fprintf(&b, "diagnostic_bytes: kept=%d dropped=%d\n", keptBytes, droppedBytes)
	if plan.tailCount > 0 {
		fmt.Fprintf(&b, "tail_truncated_units: %d\n", plan.tailCount)
	}
	return []byte(b.String())
}

func bugReportTrimBudgetForScreenshots(screenshots []string) int64 {
	budget := bugReportTrimBudgetBytes
	if budget > bugReportArchiveLimitBytes {
		budget = bugReportArchiveLimitBytes
	}
	var shotBytes int64
	for _, path := range normalizeBugReportScreenshotPaths(screenshots) {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			shotBytes += info.Size()
		}
	}
	available := bugReportUploadLimitBytes - shotBytes - (1 << 20)
	if available < budget {
		budget = available
	}
	return budget
}

func copyBugReportFileRange(w io.Writer, src *os.File, start, end, tailLimit int64) error {
	if end <= start {
		return nil
	}
	ringStart := start
	if tailLimit > 0 && tailLimit < end-start {
		ringStart = end - tailLimit
	}
	if ringStart > start {
		// Drop a partial leading line only when the tail started mid-line and
		// at least one whole line follows it.
		var prev [1]byte
		if _, err := src.ReadAt(prev[:], ringStart-1); err != nil || prev[0] != '\n' {
			data, err := io.ReadAll(io.NewSectionReader(src, ringStart, end-ringStart))
			if err != nil {
				return err
			}
			if i := bytes.IndexByte(data, '\n'); i >= 0 && i+1 < len(data) {
				data = data[i+1:]
			}
			if len(data) == 0 {
				return nil
			}
			_, err = w.Write(data)
			return err
		}
	}
	if _, err := src.Seek(ringStart, io.SeekStart); err != nil {
		return err
	}
	_, err := io.Copy(w, io.LimitReader(src, end-ringStart))
	return err
}

func rebuildTrimmedTrajectoryJSON(data []byte, metas []bugReportTrajectoryEntryMeta, keep map[int]bool) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal(fields["entries"], &rawEntries); err != nil {
		return nil, err
	}
	if len(rawEntries) != len(metas) {
		return nil, fmt.Errorf("trajectory entry count changed: %d != %d", len(rawEntries), len(metas))
	}
	kept := make([]json.RawMessage, 0, len(rawEntries))
	for i, raw := range rawEntries {
		if keep[i] {
			kept = append(kept, raw)
		}
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	fields["entries"] = encoded
	return json.MarshalIndent(fields, "", "  ")
}

func writeTrimmedBugReportArchive(zipPath string, roots []bugReportRootFile, files []*bugReportDiagFile, units []bugReportDiagUnit, plan *bugReportTrimPlan, manifest []byte) (includedFiles int, err error) {
	out, err := os.Create(zipPath)
	if err != nil {
		return 0, err
	}
	zw := zip.NewWriter(out)
	archiveClosed, outputClosed, keepArchive := false, false, false
	defer func() {
		if !archiveClosed {
			_ = zw.Close()
		}
		if !outputClosed {
			_ = out.Close()
		}
		if !keepArchive {
			_ = os.Remove(zipPath)
		}
	}()
	for _, f := range files {
		selected := bugReportFileSelectedUnits(f, plan)
		if len(selected) == 0 {
			continue
		}
		switch f.kind {
		case bugReportUnitLogRecord:
			src, openErr := os.Open(f.fullPath)
			if openErr != nil {
				if os.IsPermission(openErr) || os.IsNotExist(openErr) {
					log.Printf("[bug-report] skipping unreadable diagnostic file %s: %v", f.fullPath, openErr)
					continue
				}
				return 0, openErr
			}
			w, createErr := zw.Create(f.zipPath)
			if createErr != nil {
				_ = src.Close()
				return 0, createErr
			}
			copyErr := error(nil)
			for _, ui := range selected {
				u := units[ui]
				if copyErr = copyBugReportFileRange(w, src, u.start, u.end, plan.tailLimit[ui]); copyErr != nil {
					break
				}
			}
			_ = src.Close()
			if copyErr != nil {
				return 0, copyErr
			}
			includedFiles++
		case bugReportUnitTrajectoryEntry:
			allSelected := len(selected) == len(f.entries)
			hasTail := false
			for _, ui := range selected {
				if plan.tailLimit[ui] > 0 {
					hasTail = true
					break
				}
			}
			if allSelected && !hasTail {
				src, openErr := os.Open(f.fullPath)
				if openErr != nil {
					if os.IsPermission(openErr) || os.IsNotExist(openErr) {
						log.Printf("[bug-report] skipping unreadable diagnostic file %s: %v", f.fullPath, openErr)
						continue
					}
					return 0, openErr
				}
				w, createErr := zw.Create(f.zipPath)
				if createErr != nil {
					_ = src.Close()
					return 0, createErr
				}
				_, copyErr := io.Copy(w, src)
				_ = src.Close()
				if copyErr != nil {
					return 0, copyErr
				}
				includedFiles++
				continue
			}
			data, readErr := os.ReadFile(f.fullPath)
			if readErr != nil {
				if os.IsPermission(readErr) || os.IsNotExist(readErr) {
					log.Printf("[bug-report] skipping unreadable diagnostic file %s: %v", f.fullPath, readErr)
					continue
				}
				return 0, readErr
			}
			keepSet := make(map[int]bool)
			for _, ui := range selected {
				keepSet[units[ui].index] = true
			}
			rebuilt, rebuildErr := rebuildTrimmedTrajectoryJSON(data, f.entries, keepSet)
			if rebuildErr != nil {
				log.Printf("[bug-report] trim trajectory %s: %v; keeping original", f.fullPath, rebuildErr)
				rebuilt = data
			}
			w, createErr := zw.Create(f.zipPath)
			if createErr != nil {
				return 0, createErr
			}
			if _, writeErr := w.Write(rebuilt); writeErr != nil {
				return 0, writeErr
			}
			includedFiles++
		case bugReportUnitWholeFile:
			ui := selected[0]
			u := units[ui]
			src, openErr := os.Open(f.fullPath)
			if openErr != nil {
				if os.IsPermission(openErr) || os.IsNotExist(openErr) {
					log.Printf("[bug-report] skipping unreadable diagnostic file %s: %v", f.fullPath, openErr)
					continue
				}
				return 0, openErr
			}
			w, createErr := zw.Create(f.zipPath)
			if createErr != nil {
				_ = src.Close()
				return 0, createErr
			}
			copyErr := copyBugReportFileRange(w, src, u.start, u.end, plan.tailLimit[ui])
			_ = src.Close()
			if copyErr != nil {
				return 0, copyErr
			}
			includedFiles++
		}
	}
	for _, entry := range roots {
		if err := writeBugReportZipRoot(zw, entry.name, entry.data); err != nil {
			return 0, err
		}
		includedFiles++
	}
	if len(manifest) > 0 {
		if err := writeBugReportZipRoot(zw, bugReportTrimManifestName, manifest); err != nil {
			return 0, err
		}
		includedFiles++
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	archiveClosed = true
	if err := out.Close(); err != nil {
		return 0, err
	}
	outputClosed = true
	keepArchive = true
	return includedFiles, nil
}

// createBugReportArchive builds the untrimmed diagnostics ZIP exactly as
// before. It only removes its partial output when it returns an error.
func (a *App) createBugReportArchive(zipPath string, roots []bugReportRootFile, includeDiagnostics bool) (includedFiles int, err error) {
	out, err := os.Create(zipPath)
	if err != nil {
		return 0, err
	}
	zw := zip.NewWriter(out)
	keepArchive, archiveClosed, outputClosed := false, false, false
	defer func() {
		if !archiveClosed {
			_ = zw.Close()
		}
		if !outputClosed {
			_ = out.Close()
		}
		if !keepArchive {
			_ = os.Remove(zipPath)
		}
	}()
	// A feature request still gets bugreports.txt. It does not walk logs
	// or trajectories, so those directories stay on disk.
	if includeDiagnostics {
		for _, root := range []string{"logs", "trajectories"} {
			base := filepath.Join(a.getMaclawBaseDir(), root)
			baseInfo, statErr := os.Lstat(base)
			if statErr != nil {
				if !os.IsNotExist(statErr) {
					log.Printf("[bug-report] skipping unreadable %s directory %s: %v", root, base, statErr)
				}
				continue
			}
			if baseInfo.Mode()&os.ModeSymlink != 0 {
				log.Printf("[bug-report] skipping symbolic-link diagnostic root: %s", base)
				continue
			}
			if !baseInfo.IsDir() {
				log.Printf("[bug-report] skipping %s because it is not a directory: %s", root, base)
				continue
			}
			if err := filepath.Walk(base, func(path string, info os.FileInfo, walkErr error) error {
				if walkErr != nil {
					if os.IsPermission(walkErr) {
						log.Printf("[bug-report] skipping inaccessible diagnostic path %s: %v", path, walkErr)
						return nil
					}
					return walkErr
				}
				if info == nil || info.IsDir() {
					return nil
				}
				// Diagnostics directories are user-writable. Do not follow symlinks
				// or read devices/FIFOs, which could leak data outside ~/.maclaw or
				// block archive creation indefinitely.
				if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
					return nil
				}
				rel, err := filepath.Rel(a.getMaclawBaseDir(), path)
				if err != nil {
					return err
				}
				in, err := os.Open(path)
				if err != nil {
					if os.IsPermission(err) {
						log.Printf("[bug-report] skipping unreadable diagnostic file %s: %v", path, err)
						return nil
					}
					return err
				}
				w, err := zw.Create(filepath.ToSlash(rel))
				if err != nil {
					_ = in.Close()
					return err
				}
				_, err = io.Copy(w, in)
				closeErr := in.Close()
				if err == nil {
					includedFiles++
				}
				if err == nil {
					err = closeErr
				}
				return err
			}); err != nil && !os.IsNotExist(err) && !os.IsPermission(err) {
				return 0, err
			}
		}
	}
	for _, entry := range roots {
		if err := writeBugReportZipRoot(zw, entry.name, entry.data); err != nil {
			return 0, err
		}
		includedFiles++
	}
	if includedFiles == 0 {
		return 0, fmt.Errorf("no diagnostic files found; enable problem reporting and reproduce the issue before submitting")
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	archiveClosed = true
	if err := out.Close(); err != nil {
		return 0, err
	}
	outputClosed = true
	keepArchive = true
	return includedFiles, nil
}

// rebuildTrimmedBugReportArchive replaces an oversized archive at zipPath with
// one whose old logs and trajectory entries are dropped at the same cutoff T.
// If no time cutoff fits, it falls back to newest-first unit selection with
// single-unit tail truncation, and finally to an archive holding only the root
// files plus a trim manifest.
func (a *App) rebuildTrimmedBugReportArchive(zipPath string, roots []bugReportRootFile, screenshots []string) (int, error) {
	base := a.getMaclawBaseDir()
	files, units, err := analyzeBugReportDiagnostics(base)
	if err != nil {
		return 0, err
	}
	origInfo, err := os.Stat(zipPath)
	if err != nil {
		return 0, err
	}
	originalSize := origInfo.Size()
	budget := bugReportTrimBudgetForScreenshots(screenshots)
	budgetLabel := budget
	if budgetLabel <= 0 {
		budgetLabel = bugReportTrimBudgetBytes
	}
	var rootBytes int64
	for _, entry := range roots {
		rootBytes += int64(len(entry.data))
	}
	contentBudget := budget - rootBytes - bugReportTrimManifestReserve

	tryPlan := func(plan *bugReportTrimPlan) (int, int64, error) {
		manifest := bugReportTrimManifest(plan, units, files, originalSize, budgetLabel)
		_ = os.Remove(zipPath)
		included, err := writeTrimmedBugReportArchive(zipPath, roots, files, units, plan, manifest)
		if err != nil {
			_ = os.Remove(zipPath)
			return 0, 0, err
		}
		info, err := os.Stat(zipPath)
		if err != nil {
			_ = os.Remove(zipPath)
			return 0, 0, err
		}
		return included, info.Size(), nil
	}
	rootOnly := func() (int, error) {
		plan := newBugReportTrimPlan(len(units))
		plan.fallback = true
		manifest := bugReportTrimManifest(plan, units, files, originalSize, budgetLabel)
		_ = os.Remove(zipPath)
		included, err := writeTrimmedBugReportArchive(zipPath, roots, files, units, plan, manifest)
		if err != nil {
			_ = os.Remove(zipPath)
			return 0, err
		}
		info, err := os.Stat(zipPath)
		if err != nil {
			_ = os.Remove(zipPath)
			return 0, err
		}
		if info.Size() > bugReportArchiveLimitBytes {
			_ = os.Remove(zipPath)
			return 0, fmt.Errorf("diagnostics archive exceeds the 100 MB upload limit even after trimming: root files alone are too large")
		}
		return included, nil
	}
	if contentBudget <= 0 {
		return rootOnly()
	}
	if len(units) > 0 {
		if cutoff, ok := chooseBugReportCutoff(units, contentBudget); ok {
			plan := bugReportPlanFromCutoff(units, cutoff)
			for attempt := 0; attempt < bugReportTrimMaxRebuildAttempts; attempt++ {
				included, size, err := tryPlan(plan)
				if err != nil {
					return 0, err
				}
				if size <= budget {
					return included, nil
				}
				next, ok := advanceBugReportCutoff(units, plan.cutoff, size-budget)
				if !ok {
					break
				}
				plan = bugReportPlanFromCutoff(units, next)
			}
		}
		fbBudget := contentBudget
		for attempt := 0; attempt < bugReportTrimMaxRebuildAttempts; attempt++ {
			fbPlan := buildFallbackBugReportPlan(units, fbBudget)
			if !bugReportPlanKeepsAny(fbPlan) {
				break
			}
			included, size, err := tryPlan(fbPlan)
			if err != nil {
				return 0, err
			}
			if size <= budget {
				return included, nil
			}
			ratio := float64(budget) / float64(size)
			if ratio <= 0 || ratio >= 1 {
				ratio = 0.5
			}
			nextBudget := int64(float64(fbBudget) * ratio * 0.9)
			if nextBudget >= fbBudget {
				nextBudget = fbBudget * 8 / 10
			}
			if nextBudget <= 0 {
				break
			}
			fbBudget = nextBudget
		}
	}
	return rootOnly()
}
