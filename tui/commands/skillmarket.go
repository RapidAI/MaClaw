package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// RunCapabilityMarket 执行 capabilitymarket 子命令（capability market 的主入口）。
// "skillmarket" 保留为向后兼容的别名。
func RunCapabilityMarket(args []string) error {
	return RunSkillMarket(args)
}

// RunSkillMarket 执行 skillmarket/capabilitymarket 子命令。
// 注意："skillmarket" 是 "capabilitymarket" 的向后兼容别名。
func RunSkillMarket(args []string) error {
	if len(args) == 0 {
		return NewUsageError("usage: maclaw-tui capabilitymarket <search|submit|status|account|login|register|lookup|verify|whoami>\n  (alias: maclaw-tui skillmarket)")
	}
	switch args[0] {
	case "search":
		return smSearch(args[1:])
	case "submit":
		return smSubmit(args[1:])
	case "status":
		return smStatus(args[1:])
	case "account":
		return smAccount(args[1:])
	case "login", "register", "lookup", "verify", "whoami":
		return RunSkillMarketAuth(args[0], args[1:])
	default:
		return NewUsageError("unknown capability market action: %s", args[0])
	}
}

// resolveHubCenterURL resolves the HubCenter URL with multi-node failover.
// This is the single entry point for all CLI commands that need HubCenter access
// (skillmarket, gossip, etc.). It performs discovery + probe and persists the
// successful selection for subsequent calls.
//
// This delegates to the shared ResolveHubCenterWithFailover() for failover logic.
func resolveHubCenterURL() string {
	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return ""
	}

	hubURL := cfg.SkillMarketBaseURL(remote.DefaultRemoteHubCenterURL)

	// Use the shared failover logic from skill_search_api.go.
	// This ensures all CLI commands use the same singleton cache and persister.
	return ResolveHubCenterWithFailover(cfg, hubURL, nil, nil)
}

func resolveEmail() string {
	store := NewFileConfigStore(ResolveDataDir())
	cfg, _ := store.LoadConfig()
	return strings.TrimSpace(cfg.RemoteEmail)
}

// smSearch 搜索 SkillMarket。
func smSearch(args []string) error {
	fs := flag.NewFlagSet("skillmarket search", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	jsonOut := fs.Bool("json", false, "JSON 格式输出")
	topN := fs.Int("top", 20, "返回数量")
	if err := fs.Parse(args); err != nil {
		return err
	}

	limit := *topN
	if limit <= 0 {
		limit = 20
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	base := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if base == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}

	endpoint := fmt.Sprintf("%s/api/v1/skillmarket/search?q=%s&top_n=%d", base, url.QueryEscape(query), limit)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("搜索 Capability Market 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Capability Market 返回 HTTP %d", resp.StatusCode)
	}

	var result struct {
		Results []struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Price       int     `json:"price"`
			AvgRating   float64 `json:"avg_rating"`
			Downloads   int     `json:"downloads"`
			Author      string  `json:"author"`
		} `json:"results"`
		Total int `json:"total"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return fmt.Errorf("解析结果失败: %w", err)
	}

	if *jsonOut {
		return PrintJSON(result)
	}

	if len(result.Results) == 0 {
		Println("未找到匹配的 Skill。")
		return nil
	}

	Printf("Capability Market 搜索结果 — 共 %d 个\n\n", result.Total)
	Printf("%-24s %-6s %-5s %-8s %-12s %s\n", "ID", "PRICE", "RATE", "DOWNLOADS", "AUTHOR", "NAME")
	Println(strings.Repeat("-", 90))
	for _, s := range result.Results {
		price := "free"
		if s.Price > 0 {
			price = fmt.Sprintf("%d", s.Price)
		}
		rating := fmt.Sprintf("%.1f", s.AvgRating)
		Printf("%-24s %-6s %-5s %-8d %-12s %s\n",
			TruncateDisplay(s.ID, 24),
			price,
			rating,
			s.Downloads,
			TruncateDisplay(s.Author, 12),
			TruncateDisplay(s.Name, 30))
	}
	return nil
}

// smSubmit 提交 Skill zip 到 SkillMarket。
func smSubmit(args []string) error {
	fs := flag.NewFlagSet("skillmarket submit", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	email := fs.String("email", "", "提交者邮箱（默认从配置读取）")
	jsonOut := fs.Bool("json", false, "JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return NewUsageError("usage: capabilitymarket submit <skill.zip> [--email <email>]")
	}
	zipPath := fs.Arg(0)

	emailVal := strings.TrimSpace(*email)
	if emailVal == "" {
		emailVal = resolveEmail()
	}
	if emailVal == "" {
		return fmt.Errorf("邮箱未配置，请使用 --email 参数或在配置中设置 remote_email")
	}

	base := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if base == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}

	f, err := os.Open(zipPath)
	if err != nil {
		return fmt.Errorf("打开文件失败: %w", err)
	}
	defer f.Close()
	const maxSubmitZipBytes = 64 << 20
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("读取文件信息失败: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("提交路径是目录而非 ZIP 文件: %s", zipPath)
	}
	if info.Size() > maxSubmitZipBytes {
		return fmt.Errorf("ZIP 文件过大 (%d bytes)，上限为 %d bytes", info.Size(), maxSubmitZipBytes)
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("zip", filepath.Base(zipPath))
	if err != nil {
		return err
	}
	if _, err := io.Copy(fw, io.LimitReader(f, maxSubmitZipBytes+1)); err != nil {
		return err
	}
	if err := w.WriteField("email", emailVal); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/skills/submit", &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("提交失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("提交失败 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result struct {
		SubmissionID string `json:"submission_id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return err
	}

	if *jsonOut {
		return PrintJSON(result)
	}
	Printf("提交成功，submission_id: %s\n", result.SubmissionID)
	Println("  使用 capabilitymarket status <submission_id> 查看审核状态")
	return nil
}

// smStatus 查询提交状态。
func smStatus(args []string) error {
	fs := flag.NewFlagSet("skillmarket status", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	jsonOut := fs.Bool("json", false, "JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return NewUsageError("usage: capabilitymarket status <submission-id>")
	}
	submissionID := strings.TrimSpace(fs.Arg(0))
	if submissionID == "" {
		return NewUsageError("usage: capabilitymarket status <submission-id>")
	}

	base := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if base == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}
	endpoint := base + "/api/v1/skill-submissions/" + url.PathEscape(submissionID)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("查询失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("查询状态失败 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result struct {
		Status   string `json:"status"`
		ErrorMsg string `json:"error_msg"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return err
	}

	if *jsonOut {
		return PrintJSON(result)
	}
	Printf("提交 %s 状态: %s\n", submissionID, result.Status)
	if result.ErrorMsg != "" {
		Printf("  错误: %s\n", result.ErrorMsg)
	}
	return nil
}

// smAccount 查看 SkillMarket 账户信息。
func smAccount(args []string) error {
	fs := flag.NewFlagSet("skillmarket account", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	email := fs.String("email", "", "邮箱（默认从配置读取）")
	jsonOut := fs.Bool("json", false, "JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	emailVal := strings.TrimSpace(*email)
	if emailVal == "" {
		emailVal = resolveEmail()
	}
	if emailVal == "" {
		return fmt.Errorf("邮箱未配置，请使用 --email 参数或在配置中设置 remote_email")
	}

	base := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if base == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}
	endpoint := base + "/api/v1/account/" + url.PathEscape(emailVal)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	token := ""
	if cfg, loadErr := NewFileConfigStore(ResolveDataDir()).LoadConfig(); loadErr == nil {
		token = strings.TrimSpace(cfg.SkillMarketSessionToken)
	}
	if token == "" {
		return fmt.Errorf("请先登录 SkillMarket（skillmarket login）")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("查询账户失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("查询账户失败 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var info struct {
		ID                string `json:"id"`
		Email             string `json:"email"`
		Status            string `json:"status"`
		Credits           int64  `json:"credits"`
		SettledCredits    int64  `json:"settled_credits"`
		PendingSettlement int64  `json:"pending_settlement"`
		VoucherCount      int    `json:"voucher_count"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return err
	}

	if *jsonOut {
		return PrintJSON(info)
	}
	Printf("Capability Market 账户: %s\n", info.Email)
	Printf("  状态:     %s\n", info.Status)
	Printf("  积分:     %d\n", info.Credits)
	Printf("  已结算:   %d\n", info.SettledCredits)
	Printf("  待结算:   %d\n", info.PendingSettlement)
	Printf("  优惠券:   %d\n", info.VoucherCount)
	return nil
}
