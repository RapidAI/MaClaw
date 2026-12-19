package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type scenarioRequest struct {
	Name     string            `json:"name,omitempty"`
	Weight   int               `json:"weight,omitempty"`
	Method   string            `json:"method,omitempty"`
	Path     string            `json:"path,omitempty"`
	URL      string            `json:"url,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Body     string            `json:"body,omitempty"`
	BodyFile string            `json:"body_file,omitempty"`
}

type loadScenario struct {
	Name     string            `json:"name"`
	BaseURL  string            `json:"base_url,omitempty"`
	Requests []scenarioRequest `json:"requests"`
	dir      string
}

type preparedRequest struct {
	name    string
	method  string
	url     string
	headers map[string]string
	body    []byte
	weight  int
}

func loadScenarioFile(path string) (*loadScenario, []*preparedRequest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var sc loadScenario
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil, nil, fmt.Errorf("decode scenario: %w", err)
	}
	sc.dir = filepath.Dir(path)
	return &sc, nil, nil
}

func prepareRequests(sc *loadScenario, baseURLOverride string) ([]*preparedRequest, error) {
	if sc == nil || len(sc.Requests) == 0 {
		return nil, errors.New("scenario has no requests")
	}
	base := strings.TrimRight(strings.TrimSpace(baseURLOverride), "/")
	if base == "" {
		expanded, err := expandEnvPlaceholders(strings.TrimSpace(sc.BaseURL))
		if err != nil {
			return nil, err
		}
		base = strings.TrimRight(expanded, "/")
	}
	out := make([]*preparedRequest, 0, len(sc.Requests))
	scenarioDir := sc.dir
	if scenarioDir == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			scenarioDir = wd
		}
	}
	for i := range sc.Requests {
		spec := sc.Requests[i]
		method := strings.ToUpper(strings.TrimSpace(spec.Method))
		if method == "" {
			method = http.MethodGet
		}
		rawURL := strings.TrimSpace(spec.URL)
		if rawURL == "" {
			rawURL = strings.TrimSpace(spec.Path)
		}
		expandedURL, err := expandEnvPlaceholders(rawURL)
		if err != nil {
			return nil, fmt.Errorf("request %d url: %w", i, err)
		}
		if expandedURL == "" {
			return nil, fmt.Errorf("request %d has no url/path", i)
		}
		if !strings.HasPrefix(expandedURL, "http://") && !strings.HasPrefix(expandedURL, "https://") {
			if base == "" {
				return nil, fmt.Errorf("request %d uses path %q but no base URL is configured", i, expandedURL)
			}
			if !strings.HasPrefix(expandedURL, "/") {
				expandedURL = "/" + expandedURL
			}
			expandedURL = base + expandedURL
		}
		headers := map[string]string{}
		for k, v := range spec.Headers {
			expanded, err := expandEnvPlaceholders(v)
			if err != nil {
				return nil, fmt.Errorf("request %d header %s: %w", i, k, err)
			}
			headers[k] = expanded
		}
		var body []byte
		if strings.TrimSpace(spec.BodyFile) != "" {
			bodyPath := strings.TrimSpace(spec.BodyFile)
			if !filepath.IsAbs(bodyPath) && scenarioDir != "" {
				bodyPath = filepath.Join(scenarioDir, bodyPath)
			}
			data, err := os.ReadFile(bodyPath)
			if err != nil {
				return nil, fmt.Errorf("request %d body_file: %w", i, err)
			}
			expanded, err := expandEnvPlaceholders(string(data))
			if err != nil {
				return nil, fmt.Errorf("request %d body_file: %w", i, err)
			}
			body = []byte(expanded)
		} else if spec.Body != "" {
			expanded, err := expandEnvPlaceholders(spec.Body)
			if err != nil {
				return nil, fmt.Errorf("request %d body: %w", i, err)
			}
			body = []byte(expanded)
		}
		weight := spec.Weight
		if weight <= 0 {
			weight = 1
		}
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			name = method + " " + expandedURL
		}
		out = append(out, &preparedRequest{name: name, method: method, url: expandedURL, headers: headers, body: body, weight: weight})
	}
	return out, nil
}

func runLoadGen(args []string) error {
	fs := newFlagSet("loadgen")
	scenarioPath := fs.String("scenario", "", "scenario JSON file")
	baseURL := fs.String("base-url", "", "override scenario base_url")
	concurrency := fs.Int("concurrency", 16, "concurrent workers")
	durationArg := fs.String("duration", "30s", "measurement duration (Go duration syntax)")
	warmupArg := fs.String("warmup", "0s", "warmup duration before measurement")
	requestLimit := fs.Int64("requests", 0, "stop after N measured requests (0 = duration only)")
	timeoutArg := fs.String("timeout", "30s", "per-request timeout")
	reportPath := fs.String("report", "", "write JSON report to this file")
	maxErrorRate := fs.Float64("max-error-rate", 0, "fail when error rate exceeds this fraction (0 disables)")
	maxP99MS := fs.Float64("max-p99-ms", 0, "fail when p99 latency exceeds this value (0 disables)")
	minRPS := fs.Float64("min-rps", 0, "fail when throughput is below this value (0 disables)")
	sampleLimit := fs.Int("samples", 50000, "total latency samples retained for percentiles")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*scenarioPath) == "" {
		return errors.New("-scenario is required")
	}
	if *concurrency < 1 {
		return errors.New("-concurrency must be >= 1")
	}
	duration, err := time.ParseDuration(*durationArg)
	if err != nil || duration <= 0 {
		return fmt.Errorf("invalid -duration %q", *durationArg)
	}
	warmup, err := time.ParseDuration(*warmupArg)
	if err != nil || warmup < 0 {
		return fmt.Errorf("invalid -warmup %q", *warmupArg)
	}
	requestTimeout, err := time.ParseDuration(*timeoutArg)
	if err != nil || requestTimeout <= 0 {
		return fmt.Errorf("invalid -timeout %q", *timeoutArg)
	}
	sc, _, err := loadScenarioFile(*scenarioPath)
	if err != nil {
		return err
	}
	requests, err := prepareRequests(sc, *baseURL)
	if err != nil {
		return err
	}
	cumulative := make([]int, len(requests))
	totalWeight := 0
	for i, req := range requests {
		totalWeight += req.weight
		cumulative[i] = totalWeight
	}
	perWorkerSamples := *sampleLimit / *concurrency
	if perWorkerSamples < 256 {
		perWorkerSamples = 256
	}
	transport := &http.Transport{
		MaxIdleConns:        *concurrency * 4,
		MaxIdleConnsPerHost: *concurrency * 2,
		IdleConnTimeout:     90 * time.Second,
	}
	client := &http.Client{Transport: transport, Timeout: requestTimeout}
	defer transport.CloseIdleConnections()

	runPhase := func(ctx context.Context, limit int64) []*workerOutcome {
		var issued atomic.Int64
		stopCh := make(chan struct{})
		var stopOnce sync.Once
		stop := func() { stopOnce.Do(func() { close(stopCh) }) }
		outcomes := make([]*workerOutcome, *concurrency)
		var wg sync.WaitGroup
		for workerID := 0; workerID < *concurrency; workerID++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				outcome := newWorkerOutcome(int64(id+1)*7919+1, perWorkerSamples)
				outcomes[id] = outcome
				rng := rand.New(rand.NewSource(int64(id+1)*104729 + 17))
				for {
					if ctx.Err() != nil {
						return
					}
					select {
					case <-stopCh:
						return
					default:
					}
					if limit > 0 && issued.Add(1) > limit {
						stop()
						return
					}
					idx := rng.Intn(totalWeight)
					var req *preparedRequest
					for i, cw := range cumulative {
						if idx < cw {
							req = requests[i]
							break
						}
					}
					if req == nil {
						continue
					}
					bodyReader := io.Reader(nil)
					if len(req.body) > 0 {
						bodyReader = bytes.NewReader(req.body)
					}
					httpReq, reqErr := http.NewRequestWithContext(ctx, req.method, req.url, bodyReader)
					if reqErr != nil {
						outcome.total++
						outcome.errors++
						continue
					}
					for k, v := range req.headers {
						httpReq.Header.Set(k, v)
					}
					start := time.Now()
					resp, doErr := client.Do(httpReq)
					if doErr != nil {
						// The phase context owns the warmup/measurement window: a
						// request still in flight when the deadline expires is
						// canceled by that deadline (DeadlineExceeded, not
						// Canceled). Drop it instead of counting a server error,
						// matching wsload's phase-end handling. A client timeout
						// while the phase context is still live still counts.
						if ctx.Err() != nil {
							return
						}
						outcome.total++
						outcome.errors++
						outcome.latency.add(float64(time.Since(start).Microseconds()) / 1000)
						continue
					}
					n, copyErr := io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if copyErr != nil && ctx.Err() != nil {
						// The phase deadline cut the body read short; same rule as
						// an aborted dial above: not a completed request, not an error.
						return
					}
					elapsedMS := float64(time.Since(start).Microseconds()) / 1000
					outcome.total++
					outcome.bytes += n
					outcome.latency.add(elapsedMS)
					code := fmt.Sprintf("%d", resp.StatusCode)
					outcome.status[code]++
					if copyErr != nil || resp.StatusCode >= 400 {
						outcome.errors++
					}
				}
			}(workerID)
		}
		wg.Wait()
		return outcomes
	}

	if warmup > 0 {
		warmCtx, warmCancel := context.WithTimeout(context.Background(), warmup)
		_ = runPhase(warmCtx, 0)
		warmCancel()
	}
	measureCtx, measureCancel := context.WithTimeout(context.Background(), duration)
	started := time.Now()
	outcomes := runPhase(measureCtx, *requestLimit)
	elapsed := time.Since(started)
	measureCancel()
	summary := finalizeLoadSummary("loadgen", sc.Name, elapsed.Seconds(), *concurrency, outcomes, loadThresholds{
		MaxErrorRate: *maxErrorRate,
		MaxP99MS:     *maxP99MS,
		MinRPS:       *minRPS,
	}, nil)
	if err := writeJSONFile(*reportPath, summary); err != nil {
		return err
	}
	printLoadSummary(summary)
	if !summary.Passed {
		return errors.New("loadgen thresholds not met")
	}
	return nil
}
