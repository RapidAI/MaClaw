package toolresult

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func buildReplayBuildLog() string {
	var b strings.Builder
	for i := 0; i < 2600; i++ {
		if i == 1420 {
			b.WriteString("=== RUN   TestWorkerPoolShutdown\n")
			b.WriteString("    worker_pool.go:218: panic: runtime error: send on closed channel during graceful drain\n")
			b.WriteString("    context deadline exceeded after 30s waiting for flush queue\n")
			b.WriteString("--- FAIL: TestWorkerPoolShutdown (30.01s)\n")
			continue
		}
		if i == 2110 {
			b.WriteString("WARN retry backoff attempt=3 module=syncer err=\"connection reset by peer\"\n")
			continue
		}
		fmt.Fprintf(&b, "INFO  [%04d] task scheduler heartbeat active=12 queued=3 mem=412MB\n", i)
	}
	return b.String()
}

func buildReplayMarkdownDoc() string {
	var b strings.Builder
	b.WriteString("# Platform Operations Guide\n\n")
	for i := 0; i < 220; i++ {
		fmt.Fprintf(&b, "## Section %d Overview\n\nStandard operational guidance and baseline checks for service tier %d.\n\n", i, i)
		if i == 147 {
			b.WriteString("## Deployment\n\n### Windows Service Recovery\n\n")
			b.WriteString("Before restarting the Windows daemon, verify the WebView2 marker cooldown and clear stale locks.\n")
			b.WriteString("```powershell\nGet-Service MaClawSvc | Restart-Service -Force\n# check exit status\n```\n\n")
		}
	}
	return b.String()
}

func buildReplayJSONPayload() string {
	var b strings.Builder
	b.WriteString(`{"records":[`)
	for i := 0; i < 1500; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		if i == 987 {
			b.WriteString(`{"id":"ord-987","status":"failed","region":"ap-east","error":"database timeout while committing invoice batch"}`)
			continue
		}
		fmt.Fprintf(&b, `{"id":"ord-%d","status":"ok","region":"us-west","note":"settled normally"}`, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

func buildReplayMixedCJK() string {
	var b strings.Builder
	for i := 0; i < 2000; i++ {
		if i == 1130 {
			b.WriteString("ERROR guiapp/skydive_asr.go:142 语音识别模型下载失败：默认下载地址不可用，且 Hub URL 未配置\n")
			continue
		}
		if i == 1765 {
			b.WriteString("INFO  guiapp/context_compressor.go:88 上下文压缩触发阈值 50%，准备生成无损检查点句柄\n")
			continue
		}
		fmt.Fprintf(&b, "DEBUG [%04d] 系统状态正常，当前活跃会话数 4，等待下一条指令\n", i)
	}
	return b.String()
}

func TestReplayBenchmarkMetrics(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name    string
		tool    string
		content string
		query   string
	}{
		{"build_log_multi_term", "bash", buildReplayBuildLog(), "TestWorkerPoolShutdown closed channel deadline"},
		{"markdown_section", "web_fetch", buildReplayMarkdownDoc(), "Windows daemon WebView2 cooldown"},
		{"json_deep_error", "bash", buildReplayJSONPayload(), "ord-987 invoice timeout"},
		{"mixed_cjk_path", "bash", buildReplayMixedCJK(), "skydive_asr 语音识别 Hub 未配置"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ResetCompressionStats()
			proj, err := Project(ProjectOptions{
				ToolName:   tc.tool,
				SessionKey: "bench",
				Content:    tc.content,
				Root:       root,
			})
			if err != nil {
				t.Fatal(err)
			}
			if proj.Handle == nil {
				t.Fatalf("expected spill for %s (len=%d)", tc.name, len(tc.content))
			}
			start := time.Now()
			res, err := Read(ReadOptions{
				ID:         proj.Handle.ID,
				SessionKey: "bench",
				Root:       root,
				Query:      tc.query,
			})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			st := GetCompressionStats()
			t.Logf("case=%s orig=%dB preview=%dB returned=%dB matches=%d zero_hits=%d elapsed=%v",
				tc.name, len(tc.content), len(proj.Preview), res.ReturnedBytes, res.Matches, st.SearchZeroHits, elapsed)
		})
	}
}
