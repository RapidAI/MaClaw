package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

func runWSLoad(args []string) error {
	fs := newFlagSet("wsload")
	wsURL := fs.String("url", "", "ws:// or wss:// target URL")
	concurrency := fs.Int("concurrency", 4, "concurrent websocket connections")
	durationArg := fs.String("duration", "30s", "measurement duration")
	warmupArg := fs.String("warmup", "0s", "warmup duration before measurement")
	message := fs.String("message", "", "message payload sent per interval/iteration (placeholders like ${VAR} expanded)")
	messageFile := fs.String("message-file", "", "JSON array of payloads (or plain text) sent in order per iteration; mutually exclusive with -message")
	intervalArg := fs.String("interval", "0s", "delay between iterations per connection")
	expectResponse := fs.Bool("expect-response", false, "wait for one server message after each send")
	timeoutArg := fs.String("timeout", "10s", "per-operation timeout")
	reportPath := fs.String("report", "", "write JSON report to this file")
	maxErrorRate := fs.Float64("max-error-rate", 0, "fail when error rate exceeds this fraction (0 disables)")
	maxP99MS := fs.Float64("max-p99-ms", 0, "fail when p99 latency exceeds this value (0 disables)")
	minRPS := fs.Float64("min-rps", 0, "fail when throughput is below this value (0 disables)")
	sampleLimit := fs.Int("samples", 50000, "total latency samples retained for percentiles")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := strings.TrimSpace(*wsURL)
	if target == "" {
		return errors.New("-url is required")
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
	interval, err := time.ParseDuration(*intervalArg)
	if err != nil || interval < 0 {
		return fmt.Errorf("invalid -interval %q", *intervalArg)
	}
	operationTimeout, err := time.ParseDuration(*timeoutArg)
	if err != nil || operationTimeout <= 0 {
		return fmt.Errorf("invalid -timeout %q", *timeoutArg)
	}
	messages, err := loadWSMessages(*message, *messageFile)
	if err != nil {
		return err
	}
	if len(messages) == 0 {
		return errors.New("either -message or -message-file is required")
	}
	perWorkerSamples := *sampleLimit / *concurrency
	if perWorkerSamples < 256 {
		perWorkerSamples = 256
	}
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = operationTimeout

	runPhase := func(ctx context.Context) []*workerOutcome {
		outcomes := make([]*workerOutcome, *concurrency)
		var wg sync.WaitGroup
		for workerID := 0; workerID < *concurrency; workerID++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				outcome := newWorkerOutcome(int64(id+1)*3571+11, perWorkerSamples)
				outcomes[id] = outcome
				var conn *websocket.Conn
				closeConn := func() {
					if conn != nil {
						_ = conn.Close()
						conn = nil
					}
				}
				defer closeConn()
				connect := func() error {
					closeConn()
					c, _, dialErr := dialer.DialContext(ctx, target, nil)
					if dialErr != nil {
						return dialErr
					}
					conn = c
					return nil
				}
				for ctx.Err() == nil {
					if conn == nil {
						if connErr := connect(); connErr != nil {
							if contextExpired(ctx) {
								return
							}
							outcome.total++
							outcome.errors++
							if !sleepContext(ctx, 200*time.Millisecond) {
								return
							}
							continue
						}
					}
					start := time.Now()
					_ = conn.SetWriteDeadline(operationDeadline(ctx, time.Now(), operationTimeout))
					sendErr := error(nil)
					for _, payload := range messages {
						if payload == "" {
							continue
						}
						if writeErr := conn.WriteMessage(websocket.TextMessage, []byte(payload)); writeErr != nil {
							sendErr = writeErr
							break
						}
						if *expectResponse {
							_ = conn.SetReadDeadline(operationDeadline(ctx, time.Now(), operationTimeout))
							if _, _, readErr := conn.ReadMessage(); readErr != nil {
								sendErr = readErr
								break
							}
						}
					}
					if sendErr != nil && contextExpired(ctx) {
						return
					}
					outcome.total++
					if ctx.Err() != nil {
						if sendErr != nil {
							return
						}
					} else if sendErr != nil {
						outcome.errors++
						outcome.status["error"]++
						closeConn()
						if !sleepContext(ctx, 100*time.Millisecond) {
							return
						}
						continue
					}
					outcome.status["ok"]++
					outcome.latency.add(float64(time.Since(start).Microseconds()) / 1000)
					if interval > 0 && !sleepContext(ctx, interval) {
						return
					}
				}
			}(workerID)
		}
		wg.Wait()
		return outcomes
	}

	if warmup > 0 {
		warmCtx, warmCancel := context.WithTimeout(context.Background(), warmup)
		_ = runPhase(warmCtx)
		warmCancel()
	}
	measureCtx, measureCancel := context.WithTimeout(context.Background(), duration)
	started := time.Now()
	outcomes := runPhase(measureCtx)
	elapsed := time.Since(started)
	measureCancel()
	summary := finalizeLoadSummary("wsload", target, elapsed.Seconds(), *concurrency, outcomes, loadThresholds{
		MaxErrorRate: *maxErrorRate,
		MaxP99MS:     *maxP99MS,
		MinRPS:       *minRPS,
	}, nil)
	if err := writeJSONFile(*reportPath, summary); err != nil {
		return err
	}
	printLoadSummary(summary)
	if !summary.Passed {
		return errors.New("wsload thresholds not met")
	}
	return nil
}

// loadWSMessages resolves the payload sequence for one WS iteration. A JSON
// array from -message-file (objects are re-marshaled compactly, strings are
// sent as-is) lets a connection replay a handshake and periodic frames (for
// example auth.machine followed by machine.heartbeat) in one iteration; plain
// text keeps the single-message shape of -message.
func loadWSMessages(message, messageFile string) ([]string, error) {
	message = strings.TrimSpace(message)
	messageFile = strings.TrimSpace(messageFile)
	if message != "" && messageFile != "" {
		return nil, errors.New("-message and -message-file are mutually exclusive")
	}
	if messageFile != "" {
		data, err := os.ReadFile(messageFile)
		if err != nil {
			return nil, fmt.Errorf("-message-file: %w", err)
		}
		raw := strings.TrimSpace(string(data))
		if raw == "" {
			return nil, fmt.Errorf("-message-file %q is empty", messageFile)
		}
		if strings.HasPrefix(raw, "[") {
			var entries []json.RawMessage
			if err := json.Unmarshal([]byte(raw), &entries); err != nil {
				return nil, fmt.Errorf("-message-file %q must be a JSON array or plain text: %w", messageFile, err)
			}
			out := make([]string, 0, len(entries))
			for _, entry := range entries {
				trimmed := bytes.TrimSpace(entry)
				if len(trimmed) == 0 {
					continue
				}
				var payload string
				if trimmed[0] == '"' {
					if err := json.Unmarshal(trimmed, &payload); err != nil {
						return nil, fmt.Errorf("-message-file %q entry: %w", messageFile, err)
					}
				} else {
					var compacted bytes.Buffer
					if err := json.Compact(&compacted, trimmed); err != nil {
						return nil, fmt.Errorf("-message-file %q entry: %w", messageFile, err)
					}
					payload = compacted.String()
				}
				expanded, err := expandEnvPlaceholders(payload)
				if err != nil {
					return nil, fmt.Errorf("-message-file: %w", err)
				}
				if strings.TrimSpace(expanded) == "" {
					continue
				}
				out = append(out, expanded)
			}
			if len(out) == 0 {
				return nil, fmt.Errorf("-message-file %q contains no messages", messageFile)
			}
			return out, nil
		}
		message = raw
	}
	if message == "" {
		return nil, nil
	}
	expanded, err := expandEnvPlaceholders(message)
	if err != nil {
		return nil, fmt.Errorf("-message: %w", err)
	}
	if strings.TrimSpace(expanded) == "" {
		return nil, errors.New("-message expanded to an empty payload")
	}
	return []string{expanded}, nil
}

func contextExpired(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return true
	}
	return false
}

func operationDeadline(ctx context.Context, now time.Time, timeout time.Duration) time.Time {
	deadline := now.Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		return ctxDeadline
	}
	return deadline
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
