package commands

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// RunSkillMarketAuth 执行 skillmarket 认证相关子命令。
// 从 RunSkillMarket 中路由过来。
func RunSkillMarketAuth(action string, args []string) error {
	switch action {
	case "login":
		return smAuthLogin(args)
	case "register":
		return smAuthRegister(args)
	case "lookup":
		return smAuthLookup(args)
	case "verify":
		return smAuthVerify(args)
	case "whoami":
		return smAuthWhoami(args)
	default:
		return NewUsageError("unknown skillmarket auth action: %s\nAvailable: login, register, lookup, verify, whoami", action)
	}
}

func smAuthLogin(args []string) error {
	fs := flag.NewFlagSet("skillmarket login", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	email := fs.String("email", "", "SkillMarket 账号邮箱")
	password := fs.String("password", "", "密码")
	if err := fs.Parse(args); err != nil {
		return err
	}

	emailVal := strings.TrimSpace(*email)
	if emailVal == "" {
		emailVal = resolveEmail()
	}
	if emailVal == "" {
		return fmt.Errorf("请指定 --email 参数或在配置中设置 remote_email")
	}
	if *password == "" {
		return fmt.Errorf("请指定 --password 参数")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if baseURL == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}
	client := remote.NewSkillMarketAuthClient()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result, err := client.Login(ctx, baseURL, emailVal, *password)
	if err != nil {
		return fmt.Errorf("登录失败: %w", err)
	}

	// 保存 token 到 config
	if err := saveSkillMarketToken(result.SessionToken, baseURL); err != nil {
		return fmt.Errorf("登录成功但保存 token 失败: %w", err)
	}

	Printf("登录成功！\n")
	Printf("   邮箱: %s\n", result.Email)
	Printf("   Token 已保存到配置文件\n")
	return nil
}

func smAuthRegister(args []string) error {
	fs := flag.NewFlagSet("skillmarket register", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	email := fs.String("email", "", "注册邮箱")
	password := fs.String("password", "", "密码（至少 6 位）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	emailVal := strings.TrimSpace(*email)
	if emailVal == "" {
		emailVal = resolveEmail()
	}
	if emailVal == "" {
		return fmt.Errorf("请指定 --email 参数")
	}
	if *password == "" {
		return fmt.Errorf("请指定 --password 参数（至少 6 位）")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if baseURL == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}
	client := remote.NewSkillMarketAuthClient()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := client.Register(ctx, baseURL, emailVal, *password); err != nil {
		return fmt.Errorf("注册失败: %w", err)
	}

	Printf("注册成功！激活邮件已发送到 %s\n", emailVal)
	Printf("   请检查邮箱并点击激活链接，然后使用 login 命令登录。\n")
	return nil
}

func smAuthLookup(args []string) error {
	fs := flag.NewFlagSet("skillmarket lookup", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	email := fs.String("email", "", "邮箱")
	if err := fs.Parse(args); err != nil {
		return err
	}

	emailVal := strings.TrimSpace(*email)
	if emailVal == "" {
		emailVal = resolveEmail()
	}
	if emailVal == "" {
		return fmt.Errorf("请指定 --email 参数")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if baseURL == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}
	client := remote.NewSkillMarketAuthClient()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := client.SendLookup(ctx, baseURL, emailVal); err != nil {
		return fmt.Errorf("发送验证邮件失败: %w", err)
	}

	Printf("验证邮件已发送到 %s\n", emailVal)
	Printf("   请检查邮箱，点击链接后使用 verify 命令完成登录。\n")
	return nil
}

func smAuthVerify(args []string) error {
	fs := flag.NewFlagSet("skillmarket verify", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	token := fs.String("token", "", "邮件中的验证 token")
	if err := fs.Parse(args); err != nil {
		return err
	}

	tokenVal := strings.TrimSpace(*token)
	if tokenVal == "" && len(fs.Args()) > 0 {
		tokenVal = strings.TrimSpace(fs.Args()[0])
	}
	if tokenVal == "" {
		return fmt.Errorf("请指定 --token 参数（从邮件链接中获取）")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if baseURL == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}
	client := remote.NewSkillMarketAuthClient()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result, err := client.VerifyIdentity(ctx, baseURL, tokenVal)
	if err != nil {
		return fmt.Errorf("验证失败: %w", err)
	}

	if err := saveSkillMarketToken(result.SessionToken, baseURL); err != nil {
		return fmt.Errorf("验证成功但保存 token 失败: %w", err)
	}

	Printf("验证成功！已登录为 %s\n", result.Email)
	Printf("   Token 已保存到配置文件\n")
	return nil
}

func smAuthWhoami(args []string) error {
	_ = args
	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("读取配置失败: %w", err)
	}

	token := strings.TrimSpace(cfg.SkillMarketSessionToken)
	email := strings.TrimSpace(cfg.RemoteEmail)

	if token == "" {
		Printf("未登录 SkillMarket\n")
		if email != "" {
			Printf("   配置邮箱: %s（上传时使用 email 模式）\n", email)
		}
		return nil
	}

	// Validate token
	baseURL := strings.TrimRight(strings.TrimSpace(resolveHubCenterURL()), "/")
	if baseURL == "" {
		return fmt.Errorf("HubCenter URL 未配置")
	}
	client := remote.NewSkillMarketAuthClient()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	valid, err := client.ValidateToken(ctx, baseURL, token)
	if err != nil {
		Printf(" 无法验证 token（网络错误）: %v\n", err)
		Printf("   配置邮箱: %s\n", email)
		return nil
	}

	if valid {
		Printf("已登录 SkillMarket\n")
		Printf("   邮箱: %s\n", email)
		Printf("   Token: %s（有效）\n", maskSkillMarketToken(token))
	} else {
		Printf("Token 已过期\n")
		Printf("   邮箱: %s\n", email)
		Printf("   请重新登录: maclaw-tui skillmarket login --email %s --password <密码>\n", email)
	}
	return nil
}

func maskSkillMarketToken(token string) string {
	runes := []rune(token)
	if len(runes) <= 12 {
		return "***"
	}
	return string(runes[:8]) + "..."
}

// saveSkillMarketToken persists the session token to config.json.
// Uses load-then-merge pattern to avoid overwriting concurrent config changes.
func saveSkillMarketToken(token, baseURL string) error {
	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("load config before saving token: %w", err)
		}
		cfg = corelib.AppConfig{}
	}
	cfg.SkillMarketSessionToken = strings.TrimSpace(token)
	cfg.SkillMarketSessionBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if cfg.SkillMarketSessionToken == "" {
		cfg.SkillMarketSessionBaseURL = ""
	}
	return store.SaveConfig(cfg)
}
