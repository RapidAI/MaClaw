package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type benchMetricValues struct {
	nsPerOp     []float64
	bytesPerOp  []float64
	allocsPerOp []float64
}

type benchResult struct {
	name        string
	packagePath string
	samples     map[string]*benchMetricValues
}

type benchCollection struct {
	order []string
	byKey map[string]*benchResult
}

var benchLineRe = regexp.MustCompile("^(Benchmark[^\\s]+)\\s+(\\d+)\\s+([0-9.]+)\\s+ns/op(?:\\s+[0-9.]+\\s+MB/s)?(?:\\s+([0-9.]+)\\s+B/op)?(?:\\s+([0-9.]+)\\s+allocs/op)?")

func normalizeBenchName(raw string) string {
	// go test prints the GOMAXPROCS suffix (for example -16); strip it so a
	// baseline captured on a machine with a different core count still matches.
	i := strings.LastIndex(raw, "-")
	if i > 0 && i < len(raw)-1 {
		if _, err := strconv.Atoi(raw[i+1:]); err == nil {
			return raw[:i]
		}
	}
	return raw
}

func parseBenchOutput(data string) (*benchCollection, error) {
	col := &benchCollection{byKey: map[string]*benchResult{}}
	scanner := bufio.NewScanner(strings.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	currentPkg := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "pkg:") {
			currentPkg = strings.TrimSpace(strings.TrimPrefix(line, "pkg:"))
			continue
		}
		if strings.HasPrefix(line, "goos:") || strings.HasPrefix(line, "goarch:") ||
			strings.HasPrefix(line, "cpu:") || strings.HasPrefix(line, "PASS") ||
			strings.HasPrefix(line, "ok ") || strings.HasPrefix(line, "FAIL") {
			continue
		}
		m := benchLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := normalizeBenchName(m[1])
		key := name
		if currentPkg != "" {
			key = currentPkg + "::" + name
		}
		res := col.byKey[key]
		if res == nil {
			res = &benchResult{name: name, packagePath: currentPkg, samples: map[string]*benchMetricValues{}}
			col.byKey[key] = res
			col.order = append(col.order, key)
		}
		vals := res.samples[name]
		if vals == nil {
			vals = &benchMetricValues{}
			res.samples[name] = vals
		}
		ns, err := strconv.ParseFloat(m[3], 64)
		if err != nil {
			return nil, fmt.Errorf("parse ns/op in %q: %w", line, err)
		}
		vals.nsPerOp = append(vals.nsPerOp, ns)
		if m[4] != "" {
			if b, err := strconv.ParseFloat(m[4], 64); err == nil {
				vals.bytesPerOp = append(vals.bytesPerOp, b)
			}
		}
		if m[5] != "" {
			if a, err := strconv.ParseFloat(m[5], 64); err == nil {
				vals.allocsPerOp = append(vals.allocsPerOp, a)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(col.order) == 0 {
		return nil, errors.New("no benchmark result lines found")
	}
	return col, nil
}

type benchLimit struct {
	NsPerOpMaxRegressPct     *float64 `json:"ns_per_op_max_regress_pct,omitempty"`
	BytesPerOpMaxRegressPct  *float64 `json:"bytes_per_op_max_regress_pct,omitempty"`
	AllocsPerOpMaxRegressPct *float64 `json:"allocs_per_op_max_regress_pct,omitempty"`
	MinAbsNsPerOp            float64  `json:"min_abs_ns_per_op,omitempty"`
	MinAbsBytesPerOp         float64  `json:"min_abs_bytes_per_op,omitempty"`
	MinAbsAllocsPerOp        float64  `json:"min_abs_allocs_per_op,omitempty"`
}

type gateThresholds struct {
	Default    benchLimit            `json:"default"`
	Benchmarks map[string]benchLimit `json:"benchmarks,omitempty"`
	Ignore     []string              `json:"ignore,omitempty"`
}

type gateComparison struct {
	Benchmark string  `json:"benchmark"`
	Package   string  `json:"package,omitempty"`
	Metric    string  `json:"metric"`
	Baseline  float64 `json:"baseline"`
	Current   float64 `json:"current"`
	DeltaPct  float64 `json:"delta_pct"`
	LimitPct  float64 `json:"limit_pct"`
	Status    string  `json:"status"`
	Source    string  `json:"source,omitempty"`
	Reason    string  `json:"reason,omitempty"`
}

type gateReport struct {
	BaselineFile  string           `json:"baseline_file"`
	CurrentFile   string           `json:"current_file"`
	BenchstatCSV  string           `json:"benchstat_csv,omitempty"`
	Comparisons   []gateComparison `json:"comparisons"`
	Regressions   int              `json:"regressions"`
	Missing       []string         `json:"missing,omitempty"`
	NewBenchmarks []string         `json:"new_benchmarks,omitempty"`
	Passed        bool             `json:"passed"`
}

// benchstatRow is one row of `benchstat -format csv` output for a single
// benchmark and metric. Samples is parsed from the trailing `n=...` field;
// benchstat cannot declare a significant difference with fewer than four
// samples, so the gate falls back to medians in that case.
type benchstatRow struct {
	Base        float64
	Current     float64
	DeltaPct    float64
	Significant bool
	Samples     int
	PValue      string
	RawVs       string
}

type benchstatTable struct {
	rows map[string]map[string]benchstatRow
}

var benchstatSamplesRe = regexp.MustCompile(`n=(\d+)`)

// parseBenchstatCSV parses the CSV tables emitted by `benchstat -format csv`.
// Rows are keyed by package path plus the normalized benchmark name.
func parseBenchstatCSV(data string) (*benchstatTable, error) {
	table := &benchstatTable{rows: map[string]map[string]benchstatRow{}}
	scanner := bufio.NewScanner(strings.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	currentPkg := ""
	currentMetric := ""
	rowCount := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "pkg:") {
			currentPkg = strings.TrimSpace(strings.TrimPrefix(line, "pkg:"))
			continue
		}
		if strings.HasPrefix(line, "goos:") || strings.HasPrefix(line, "goarch:") ||
			strings.HasPrefix(line, "cpu:") || strings.HasPrefix(line, "goas:") {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) >= 6 && strings.TrimSpace(fields[0]) == "" {
			switch strings.TrimSpace(fields[1]) {
			case "sec/op":
				currentMetric = "ns/op"
			case "B/op":
				currentMetric = "B/op"
			case "allocs/op":
				currentMetric = "allocs/op"
			default:
				currentMetric = ""
			}
			continue
		}
		if currentMetric == "" || len(fields) < 6 {
			continue
		}
		rawName := strings.TrimSpace(fields[0])
		if rawName == "" || rawName == "geomean" {
			continue
		}
		base, err1 := strconv.ParseFloat(strings.TrimSpace(fields[1]), 64)
		cur, err2 := strconv.ParseFloat(strings.TrimSpace(fields[3]), 64)
		if err1 != nil || err2 != nil {
			continue
		}
		if currentMetric == "ns/op" {
			base *= 1e9
			cur *= 1e9
		}
		vs := strings.TrimSpace(fields[5])
		row := benchstatRow{Base: base, Current: cur, RawVs: vs}
		if vs != "~" {
			if pct, pctErr := strconv.ParseFloat(strings.TrimSuffix(vs, "%"), 64); pctErr == nil {
				row.DeltaPct = pct
				row.Significant = true
			}
		}
		if len(fields) >= 7 {
			row.PValue = strings.TrimSpace(fields[6])
			if m := benchstatSamplesRe.FindStringSubmatch(row.PValue); m != nil {
				if n, nErr := strconv.Atoi(m[1]); nErr == nil {
					row.Samples = n
				}
			}
		}
		name := normalizeBenchName(rawName)
		if !strings.HasPrefix(name, "Benchmark") {
			name = "Benchmark" + name
		}
		key := name
		if currentPkg != "" {
			key = currentPkg + "::" + name
		}
		if table.rows[key] == nil {
			table.rows[key] = map[string]benchstatRow{}
		}
		table.rows[key][currentMetric] = row
		rowCount++
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if rowCount == 0 {
		return nil, errors.New("no benchstat rows found in CSV")
	}
	return table, nil
}

func (t *benchstatTable) lookup(pkg, name, metric string) (benchstatRow, bool) {
	if t == nil {
		return benchstatRow{}, false
	}
	key := name
	if pkg != "" {
		key = pkg + "::" + name
	}
	if rows, ok := t.rows[key]; ok {
		if row, ok := rows[metric]; ok {
			return row, true
		}
	}
	var found benchstatRow
	hits := 0
	for k, rows := range t.rows {
		parts := strings.SplitN(k, "::", 2)
		if parts[len(parts)-1] != name {
			continue
		}
		if row, ok := rows[metric]; ok {
			found = row
			hits++
		}
	}
	if hits == 1 {
		return found, true
	}
	return benchstatRow{}, false
}

// compareMetricForGate uses benchstat's statistical verdict when a matching
// row with at least four samples is available, and falls back to the median
// comparison otherwise.
func compareMetricForGate(bench, pkg, metric string, base, cur, limitPct, minAbs float64, bs *benchstatTable) gateComparison {
	if bs == nil {
		return compareMetric(bench, pkg, metric, base, cur, limitPct, minAbs)
	}
	row, ok := bs.lookup(pkg, bench, metric)
	if !ok || row.Samples < 4 {
		cmp := compareMetric(bench, pkg, metric, base, cur, limitPct, minAbs)
		cmp.Source = "median-fallback"
		return cmp
	}
	cmp := compareMetric(bench, pkg, metric, row.Base, row.Current, limitPct, minAbs)
	cmp.Source = "benchstat"
	cmp.DeltaPct = math.Round(row.DeltaPct*100) / 100
	if !row.Significant {
		cmp.Status = "ok"
		cmp.Reason = fmt.Sprintf("benchstat: no significant change (%s)", row.PValue)
		return cmp
	}
	if row.Current > row.Base && (row.Current-row.Base) > minAbs && cmp.DeltaPct > limitPct {
		cmp.Status = "regressed"
		cmp.Reason = fmt.Sprintf("benchstat +%.2f%% exceeds limit %.2f%% (abs delta %.2f, %s)", cmp.DeltaPct, limitPct, row.Current-row.Base, row.PValue)
		return cmp
	}
	cmp.Status = "ok"
	cmp.Reason = fmt.Sprintf("benchstat within limit (%.2f%%, %s)", cmp.DeltaPct, row.PValue)
	return cmp
}

func floatPtr(v float64) *float64 { return &v }

func defaultGateThresholds() gateThresholds {
	return gateThresholds{
		Default: benchLimit{
			NsPerOpMaxRegressPct:     floatPtr(15),
			BytesPerOpMaxRegressPct:  floatPtr(15),
			AllocsPerOpMaxRegressPct: floatPtr(10),
		},
	}
}

func loadGateThresholds(path string) (gateThresholds, error) {
	th := defaultGateThresholds()
	if strings.TrimSpace(path) == "" {
		return th, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return th, err
	}
	if err := json.Unmarshal(data, &th); err != nil {
		return th, fmt.Errorf("decode thresholds: %w", err)
	}
	return th, nil
}

func limitFor(th gateThresholds, name string) benchLimit {
	if per, ok := th.Benchmarks[name]; ok {
		merged := th.Default
		if per.NsPerOpMaxRegressPct != nil {
			merged.NsPerOpMaxRegressPct = per.NsPerOpMaxRegressPct
		}
		if per.BytesPerOpMaxRegressPct != nil {
			merged.BytesPerOpMaxRegressPct = per.BytesPerOpMaxRegressPct
		}
		if per.AllocsPerOpMaxRegressPct != nil {
			merged.AllocsPerOpMaxRegressPct = per.AllocsPerOpMaxRegressPct
		}
		if per.MinAbsNsPerOp > 0 {
			merged.MinAbsNsPerOp = per.MinAbsNsPerOp
		}
		if per.MinAbsBytesPerOp > 0 {
			merged.MinAbsBytesPerOp = per.MinAbsBytesPerOp
		}
		if per.MinAbsAllocsPerOp > 0 {
			merged.MinAbsAllocsPerOp = per.MinAbsAllocsPerOp
		}
		return merged
	}
	return th.Default
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func metricLimit(limit *float64, defaultPct float64) float64 {
	if limit != nil {
		return *limit
	}
	return defaultPct
}

func compareMetric(bench, pkg, metric string, base, cur float64, limitPct, minAbs float64) gateComparison {
	c := gateComparison{
		Benchmark: bench,
		Package:   pkg,
		Metric:    metric,
		Baseline:  base,
		Current:   cur,
		LimitPct:  limitPct,
		Status:    "ok",
	}
	if base > 0 {
		c.DeltaPct = ((cur - base) / base) * 100
	} else if cur > 0 {
		c.DeltaPct = 100
	}
	c.DeltaPct = math.Round(c.DeltaPct*100) / 100
	regressed := cur > base && (cur-base) > minAbs && (base <= 0 || c.DeltaPct > limitPct)
	if regressed {
		c.Status = "regressed"
		c.Reason = fmt.Sprintf("+%.2f%% exceeds limit %.2f%% (abs delta %.2f)", c.DeltaPct, limitPct, cur-base)
	}
	return c
}

func runBenchGate(args []string) error {
	fs := newFlagSet("benchgate")
	baselinePath := fs.String("baseline", "", "baseline go test -bench output file")
	currentPath := fs.String("current", "", "current go test -bench output file")
	thresholdsPath := fs.String("thresholds", "", "optional thresholds JSON file")
	benchstatCSVPath := fs.String("benchstat-csv", "", "optional benchstat -format csv output for statistical comparison")
	jsonOut := fs.Bool("json", false, "print JSON report")
	allowMissing := fs.Bool("allow-missing", false, "do not fail when a baseline benchmark is absent from current output")
	reportPath := fs.String("report", "", "optional JSON report output file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*baselinePath) == "" || strings.TrimSpace(*currentPath) == "" {
		return errors.New("-baseline and -current are required")
	}
	baseData, err := os.ReadFile(*baselinePath)
	if err != nil {
		return err
	}
	curData, err := os.ReadFile(*currentPath)
	if err != nil {
		return err
	}
	base, err := parseBenchOutput(string(baseData))
	if err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	cur, err := parseBenchOutput(string(curData))
	if err != nil {
		return fmt.Errorf("current: %w", err)
	}
	th, err := loadGateThresholds(*thresholdsPath)
	if err != nil {
		return err
	}
	var benchstat *benchstatTable
	if strings.TrimSpace(*benchstatCSVPath) != "" {
		bsData, bsErr := os.ReadFile(*benchstatCSVPath)
		if bsErr != nil {
			return bsErr
		}
		benchstat, bsErr = parseBenchstatCSV(string(bsData))
		if bsErr != nil {
			return fmt.Errorf("benchstat csv: %w", bsErr)
		}
	}
	ignore := map[string]struct{}{}
	for _, name := range th.Ignore {
		ignore[strings.TrimSpace(name)] = struct{}{}
	}
	report := gateReport{BaselineFile: *baselinePath, CurrentFile: *currentPath}
	if benchstat != nil {
		report.BenchstatCSV = *benchstatCSVPath
	}
	for _, key := range base.order {
		b := base.byKey[key]
		if _, skip := ignore[b.name]; skip {
			continue
		}
		c, ok := cur.byKey[key]
		if !ok {
			// Fall back to a unique benchmark-name match when one side omitted
			// the package header.
			var matches []*benchResult
			for _, ck := range cur.order {
				if cur.byKey[ck].name == b.name {
					matches = append(matches, cur.byKey[ck])
				}
			}
			if len(matches) == 1 {
				c = matches[0]
				ok = true
			}
		}
		if !ok {
			report.Missing = append(report.Missing, key)
			if !*allowMissing {
				report.Regressions++
				report.Comparisons = append(report.Comparisons, gateComparison{
					Benchmark: b.name, Package: b.packagePath, Metric: "missing", Status: "regressed",
					Reason: "benchmark missing from current output",
				})
			}
			continue
		}
		lim := limitFor(th, b.name)
		bs := b.samples[b.name]
		cs := c.samples[c.name]
		if bs == nil || cs == nil {
			continue
		}
		if len(bs.nsPerOp) > 0 && len(cs.nsPerOp) > 0 {
			cmp := compareMetricForGate(b.name, b.packagePath, "ns/op", median(bs.nsPerOp), median(cs.nsPerOp),
				metricLimit(lim.NsPerOpMaxRegressPct, 15), lim.MinAbsNsPerOp, benchstat)
			report.Comparisons = append(report.Comparisons, cmp)
			if cmp.Status == "regressed" {
				report.Regressions++
			}
		}
		if len(bs.bytesPerOp) > 0 && len(cs.bytesPerOp) > 0 {
			cmp := compareMetricForGate(b.name, b.packagePath, "B/op", median(bs.bytesPerOp), median(cs.bytesPerOp),
				metricLimit(lim.BytesPerOpMaxRegressPct, 15), lim.MinAbsBytesPerOp, benchstat)
			report.Comparisons = append(report.Comparisons, cmp)
			if cmp.Status == "regressed" {
				report.Regressions++
			}
		}
		if len(bs.allocsPerOp) > 0 && len(cs.allocsPerOp) > 0 {
			cmp := compareMetricForGate(b.name, b.packagePath, "allocs/op", median(bs.allocsPerOp), median(cs.allocsPerOp),
				metricLimit(lim.AllocsPerOpMaxRegressPct, 10), lim.MinAbsAllocsPerOp, benchstat)
			report.Comparisons = append(report.Comparisons, cmp)
			if cmp.Status == "regressed" {
				report.Regressions++
			}
		}
	}
	for _, key := range cur.order {
		if _, ok := base.byKey[key]; !ok {
			report.NewBenchmarks = append(report.NewBenchmarks, key)
		}
	}
	report.Passed = report.Regressions == 0
	if err := writeJSONFile(*reportPath, &report); err != nil {
		return err
	}
	if *jsonOut {
		data, err := json.MarshalIndent(&report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
	} else {
		fmt.Printf("%-52s %-10s %14s %14s %10s %8s %s\n", "BENCHMARK", "METRIC", "BASELINE", "CURRENT", "DELTA", "LIMIT", "STATUS")
		for _, c := range report.Comparisons {
			status := "ok"
			if c.Status != "ok" {
				status = "REGRESSED"
			}
			if c.Metric == "missing" {
				fmt.Printf("%-52s %-10s %14s %14s %10s %8s %s\n", c.Benchmark, c.Metric, "-", "-", "-", "-", status)
				continue
			}
			fmt.Printf("%-52s %-10s %14.2f %14.2f %+9.2f%% %7.1f%% %s\n", c.Benchmark, c.Metric, c.Baseline, c.Current, c.DeltaPct, c.LimitPct, status)
		}
		fmt.Printf("benchgate: passed=%v regressions=%d comparisons=%d missing=%d new=%d\n",
			report.Passed, report.Regressions, len(report.Comparisons), len(report.Missing), len(report.NewBenchmarks))
	}
	if !report.Passed {
		return fmt.Errorf("%d benchmark regression(s) detected", report.Regressions)
	}
	return nil
}
