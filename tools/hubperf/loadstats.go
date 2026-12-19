package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type latencyReservoir struct {
	limit  int
	seen   int64
	values []float64
	rng    *rand.Rand
}

func newLatencyReservoir(limit int, seed int64) *latencyReservoir {
	if limit < 1 {
		limit = 1
	}
	return &latencyReservoir{limit: limit, values: make([]float64, 0, limit), rng: rand.New(rand.NewSource(seed))}
}

func (r *latencyReservoir) add(v float64) {
	r.seen++
	if len(r.values) < r.limit {
		r.values = append(r.values, v)
		return
	}
	idx := r.rng.Int63n(r.seen)
	if idx < int64(r.limit) {
		r.values[idx] = v
	}
}

func (r *latencyReservoir) samples() []float64 {
	out := make([]float64, len(r.values))
	copy(out, r.values)
	return out
}

type workerOutcome struct {
	total   int64
	errors  int64
	bytes   int64
	status  map[string]int64
	latency *latencyReservoir
}

func newWorkerOutcome(seed int64, sampleLimit int) *workerOutcome {
	return &workerOutcome{status: map[string]int64{}, latency: newLatencyReservoir(sampleLimit, seed)}
}

type latencySummary struct {
	P50  float64 `json:"p50_ms"`
	P95  float64 `json:"p95_ms"`
	P99  float64 `json:"p99_ms"`
	Max  float64 `json:"max_ms"`
	Mean float64 `json:"mean_ms"`
}

func summarizeLatencies(values []float64) latencySummary {
	if len(values) == 0 {
		return latencySummary{}
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	quantile := func(q float64) float64 {
		if len(sorted) == 1 {
			return sorted[0]
		}
		pos := q * float64(len(sorted)-1)
		lo := int(math.Floor(pos))
		hi := int(math.Ceil(pos))
		if lo == hi {
			return sorted[lo]
		}
		frac := pos - float64(lo)
		return sorted[lo] + (sorted[hi]-sorted[lo])*frac
	}
	round := func(v float64) float64 { return math.Round(v*1000) / 1000 }
	return latencySummary{
		P50:  round(quantile(0.50)),
		P95:  round(quantile(0.95)),
		P99:  round(quantile(0.99)),
		Max:  round(sorted[len(sorted)-1]),
		Mean: round(sum / float64(len(sorted))),
	}
}

type loadSummary struct {
	Mode        string             `json:"mode"`
	Name        string             `json:"name,omitempty"`
	DurationMs  float64            `json:"duration_ms"`
	Concurrency int                `json:"concurrency"`
	Total       int64              `json:"total"`
	Errors      int64              `json:"errors"`
	ErrorRate   float64            `json:"error_rate"`
	RPS         float64            `json:"rps"`
	BytesRead   int64              `json:"bytes_read"`
	StatusCodes map[string]int64   `json:"status_codes,omitempty"`
	Latency     latencySummary     `json:"latency"`
	Thresholds  map[string]float64 `json:"thresholds,omitempty"`
	Passed      bool               `json:"passed"`
	Notes       []string           `json:"notes,omitempty"`
}

type loadThresholds struct {
	MaxErrorRate float64
	MaxP99MS     float64
	MinRPS       float64
}

func finalizeLoadSummary(mode, name string, elapsedSec float64, concurrency int, outcomes []*workerOutcome, th loadThresholds, notes []string) *loadSummary {
	s := &loadSummary{Mode: mode, Name: name, Concurrency: concurrency, StatusCodes: map[string]int64{}, Passed: true}
	if elapsedSec <= 0 {
		elapsedSec = 0.001
	}
	s.DurationMs = math.Round(elapsedSec*1000*100) / 100
	var allLatencies []float64
	for _, o := range outcomes {
		if o == nil {
			continue
		}
		s.Total += o.total
		s.Errors += o.errors
		s.BytesRead += o.bytes
		for code, n := range o.status {
			s.StatusCodes[code] += n
		}
		allLatencies = append(allLatencies, o.latency.samples()...)
	}
	if s.Total > 0 {
		s.ErrorRate = math.Round(float64(s.Errors)/float64(s.Total)*1e6) / 1e6
		s.RPS = math.Round(float64(s.Total)/elapsedSec*100) / 100
	}
	s.Latency = summarizeLatencies(allLatencies)
	s.Thresholds = map[string]float64{
		"max_error_rate": th.MaxErrorRate,
		"max_p99_ms":     th.MaxP99MS,
		"min_rps":        th.MinRPS,
	}
	if th.MaxErrorRate > 0 && s.ErrorRate > th.MaxErrorRate {
		s.Passed = false
		notes = append(notes, fmt.Sprintf("error_rate %.6f exceeds max %.6f", s.ErrorRate, th.MaxErrorRate))
	}
	if th.MaxP99MS > 0 && s.Latency.P99 > th.MaxP99MS {
		s.Passed = false
		notes = append(notes, fmt.Sprintf("p99 %.3fms exceeds max %.3fms", s.Latency.P99, th.MaxP99MS))
	}
	if th.MinRPS > 0 && s.RPS < th.MinRPS {
		s.Passed = false
		notes = append(notes, fmt.Sprintf("rps %.2f below min %.2f", s.RPS, th.MinRPS))
	}
	s.Notes = notes
	return s
}

func printLoadSummary(s *loadSummary) {
	fmt.Printf("%s: total=%d errors=%d error_rate=%.6f rps=%.2f p50=%.3fms p95=%.3fms p99=%.3fms max=%.3fms passed=%v\n",
		s.Mode, s.Total, s.Errors, s.ErrorRate, s.RPS, s.Latency.P50, s.Latency.P95, s.Latency.P99, s.Latency.Max, s.Passed)
	if len(s.StatusCodes) > 0 {
		codes := make([]string, 0, len(s.StatusCodes))
		for code := range s.StatusCodes {
			codes = append(codes, code)
		}
		sort.Strings(codes)
		parts := make([]string, 0, len(codes))
		for _, code := range codes {
			parts = append(parts, code+"="+strconv.FormatInt(s.StatusCodes[code], 10))
		}
		fmt.Printf("status_codes: %s\n", strings.Join(parts, " "))
	}
	for _, note := range s.Notes {
		fmt.Printf("note: %s\n", note)
	}
}

var envPlaceholderRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)}`)

func expandEnvPlaceholders(input string) (string, error) {
	var missing []string
	seenMissing := map[string]struct{}{}
	out := envPlaceholderRe.ReplaceAllStringFunc(input, func(match string) string {
		name := envPlaceholderRe.FindStringSubmatch(match)[1]
		value, ok := os.LookupEnv(name)
		if !ok {
			if _, seen := seenMissing[name]; !seen {
				seenMissing[name] = struct{}{}
				missing = append(missing, name)
			}
			return ""
		}
		return value
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("environment variable(s) not set: %s", strings.Join(missing, ", "))
	}
	return out, nil
}
