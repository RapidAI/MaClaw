package profiletest

// 本地起一份**真画像 Hub**，给跨端端到端用例用。
//
// 画像的跨端用例以前都对着**假 Hub**：httptest 里手写一个处理器，回什么由自己
// 说了算 —— 认证、租户隔离、目录权限这三件事一件都没验过（假 Hub 不认证、
// 不分租户、也不落目录）。这一份不是假的：真的处理器、真的身份服务
// （真的 viewer token 认证）、真的租户键、真的落盘目录。
//
// 它是**测试用的接线**，不是产品路径：产品代码里画像接口由 hub 的 router 注册
// （hub/internal/httpapi/router.go 的那五条），这里把同样的五条接起来给测试
// 用。放在 hub/ 下面是因为那五个处理器在 hub/internal 里（internal 包只能被
// 同一棵子树引用）。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/app"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/config"
	"github.com/RapidAI/CodeClaw/hub/internal/httpapi"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

// Hub 是本地起的一份真画像 Hub。
type Hub struct {
	// Handler 是那五条画像路由（与 hub 真实路由表一致）。
	Handler http.Handler
	// BaseDir 是画像文档的落盘根目录。
	BaseDir string
	// DBPath 是账号库（sqlite）的位置。
	DBPath string
	// BaseURL 是真进程模式下的监听地址（真的 socket，不是 httptest 包一层）。
	// 手接模式（Start）下是空的 —— 那一份没有监听地址，只有 Handler。
	BaseURL string

	store  *store.Store
	closer func()

	// 真进程模式下的那几样。
	identity *auth.IdentityService
	tenants  store.TenantRepository
	app      *app.App
	server   *http.Server
	listener net.Listener
}

// Start 起一份本地画像 Hub。
//
// baseDir 是画像文档的落盘根目录，dbDir 是账号库的落盘目录（可以与 baseDir
// 同一个）。起不来就返回错误 —— 测试里静默起不来比报错更坏。
func Start(baseDir string, dbDir string) (*Hub, error) {
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dbDir, "hub-profile-test.db")
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:               dbPath,
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("new provider: %w", err)
	}
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		_ = provider.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	st := sqlite.NewStore(provider)
	identity := auth.NewIdentityService(st.Users, st.Enrollments, st.EmailBlocks, st.Machines, st.ViewerTokens, st.LoginTokens, st.System, nil, "open", true, nil, "http://127.0.0.1:8080")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/profile/status", httpapi.ProfileStatusHandler(identity, baseDir))
	mux.HandleFunc("PUT /api/profile", httpapi.UploadProfileHandler(identity, baseDir))
	mux.HandleFunc("GET /api/profile", httpapi.DownloadProfileHandler(identity, baseDir))
	mux.HandleFunc("DELETE /api/profile", httpapi.DeleteProfileHandler(identity, baseDir))
	mux.HandleFunc("POST /api/profile/budget", httpapi.ClaimProfileModelCallHandler(identity, baseDir))
	return &Hub{
		Handler: mux,
		BaseDir: baseDir,
		DBPath:  dbPath,
		store:   st,
		closer:  func() { _ = provider.Close() },
	}, nil
}

// StartProcess 起一份**真的 Hub 进程**。
//
// 跟 Start（手接五条路由）差在哪：手接那一份**绕过了 hub 的路由表** ——
// router.go 里那五条画像路由要是改了路径，手接那一份照绿（它自己注册了自己
// 那五条），产品却已经坏了：客户端打过去是 404。
//
// 这一份走的是全链路：真的配置文件（config.Load）→ 真的 Bootstrap
// （app.Bootstrap）→ 真的路由表（hub/internal/httpapi 的 mux）→ 真的监听一个
// socket。画像文档因此落在**真布局**里：<数据目录>/profile-sync/_email/…
//
// dataDir 是这份 Hub 的数据目录（配置、sqlite、落盘的画像文档都在里面）。
func StartProcess(dataDir string) (*Hub, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "hub.db")
	configPath := filepath.Join(dataDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte(profileProcessConfig(dbPath)), 0o644); err != nil {
		return nil, fmt.Errorf("write hub config: %w", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("load hub config: %w", err)
	}
	hubApp, err := app.Bootstrap(cfg, configPath)
	if err != nil {
		return nil, fmt.Errorf("bootstrap hub: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = hubApp.Provider.Close()
		return nil, fmt.Errorf("listen: %w", err)
	}
	server := &http.Server{Handler: hubApp.HTTPHandler}
	go func() { _ = server.Serve(listener) }()
	return &Hub{
		Handler:  hubApp.HTTPHandler,
		BaseDir:  filepath.Join(dataDir, "profile-sync"),
		DBPath:   dbPath,
		BaseURL:  "http://" + listener.Addr().String(),
		identity: hubApp.IdentityService,
		tenants:  sqlite.NewStore(hubApp.Provider).Tenants,
		app:      hubApp,
		server:   server,
		listener: listener,
	}, nil
}

// profileProcessConfig 是真进程模式用的那份配置。
//
// 三处是刻意的：数据库指到数据目录（画像文档因此落在 <数据目录>/profile-sync，
// 跟生产一模一样）；HubCenter 关掉（测试里不许有网络，注册与探测都别跑）；
// 邮件与飞书关掉（收不到也不该发）。
func profileProcessConfig(dbPath string) string {
	return "server:\n" +
		"  listen_host: 127.0.0.1\n" +
		"  listen_port: 0\n" +
		"  public_base_url: http://127.0.0.1:0\n" +
		"database:\n" +
		"  driver: sqlite\n" +
		"  dsn: " + filepath.ToSlash(dbPath) + "\n" +
		"center:\n" +
		"  enabled: false\n" +
		"  base_url: \"\"\n" +
		"  base_urls: []\n" +
		"  register_on_startup: false\n" +
		"mail:\n" +
		"  enabled: false\n" +
		"feishu:\n" +
		"  enabled: false\n"
}

// ensureTenant 让租户在（真身份服务签 token 前要查租户是不是活的）。
func (h *Hub) ensureTenant(ctx context.Context, tenantID string) error {
	if h == nil || h.tenants == nil {
		return nil
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	existing, err := h.tenants.GetByID(ctx, tenantID)
	if err != nil {
		return err
	}
	if existing != nil {
		return nil
	}
	now := time.Now().UTC()
	return h.tenants.Create(ctx, &store.Tenant{
		ID:        tenantID,
		Slug:      tenantID,
		Name:      tenantID,
		Status:    "active",
		CreatedAt: now,
		UpdatedAt: now,
	})
}

// Close 收掉本地服务（关掉 sqlite 连接）。
func (h *Hub) Close() {
	if h == nil {
		return
	}
	if h.server != nil {
		_ = h.server.Close()
	}
	if h.listener != nil {
		_ = h.listener.Close()
	}
	if h.app != nil && h.app.Provider != nil {
		_ = h.app.Provider.Close()
	}
	if h.closer != nil {
		h.closer()
	}
}

// IssueViewerToken 造一个账号（租户 + email）并签发它的 viewer token。
//
// 签的是**真的** token：后面客户端带来的 Authorization 头会被真的身份服务
// 验一遍（验不过就是 401）。
func (h *Hub) IssueViewerToken(tenantID string, email string) (string, error) {
	if h == nil {
		return "", fmt.Errorf("hub is not started")
	}
	ctx := context.Background()
	if h.identity != nil {
		// 真身份服务那一条：租户先在（签 token 前它要查租户是不是活的），
		// 账号走真的建号路径，token 走真的铸造路径（hashToken + 30 天有效期）。
		//
		// 手接模式（Start）那边是直接往库里写一行 token —— 那是**假的**签发：
		// 生产的 token 是身份服务铸的（有哈希、有过期、有租户归属），
		// 手写的那行只能证明「有一行 token 能过认证」，证不了「身份服务会
		// 这样铸」。
		if err := h.ensureTenant(ctx, tenantID); err != nil {
			return "", fmt.Errorf("ensure tenant: %w", err)
		}
		account, err := h.identity.ManualBindForTenant(ctx, tenantID, email)
		if err != nil {
			return "", fmt.Errorf("create user: %w", err)
		}
		raw, err := h.identity.IssueViewerTokenForUser(ctx, account.ID)
		if err != nil {
			return "", fmt.Errorf("issue viewer token: %w", err)
		}
		return raw, nil
	}
	if h.store == nil {
		return "", fmt.Errorf("hub is not started")
	}
	now := time.Now().UTC()
	account := &store.User{
		ID:               "user_profile_" + tenantID + "_" + email,
		TenantID:         tenantID,
		Email:            email,
		SN:               "SN-profile-" + tenantID + "-" + email,
		Status:           "active",
		EnrollmentStatus: "approved",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := h.store.Users.Create(ctx, account); err != nil {
		return "", fmt.Errorf("create user: %w", err)
	}
	raw := "viewer-token-" + tenantID + "-" + email
	sum := sha256.Sum256([]byte(raw))
	if err := h.store.ViewerTokens.Create(ctx, &store.ViewerToken{
		ID:        "vt_" + tenantID + "_" + email,
		TenantID:  account.TenantID,
		UserID:    account.ID,
		TokenHash: hex.EncodeToString(sum[:]),
		ExpiresAt: now.Add(time.Hour),
		CreatedAt: now,
	}); err != nil {
		return "", fmt.Errorf("create viewer token: %w", err)
	}
	return raw, nil
}

// DocumentPaths 列出云端落盘的全部画像文档（每个账号每个 scope 一份）。
//
// 测试用它看「谁的那份落到了哪里」—— 目录权限与租户隔离这两件事都在路径里。
func (h *Hub) DocumentPaths() ([]string, error) {
	root := filepath.Join(h.BaseDir, "_email")
	matches, err := filepath.Glob(filepath.Join(root, "*", "*", "document.json"))
	if err != nil {
		return nil, err
	}
	return matches, nil
}
