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
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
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

	store  *store.Store
	closer func()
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

// Close 收掉本地服务（关掉 sqlite 连接）。
func (h *Hub) Close() {
	if h == nil || h.closer == nil {
		return
	}
	h.closer()
}

// IssueViewerToken 造一个账号（租户 + email）并签发它的 viewer token。
//
// 签的是**真的** token：后面客户端带来的 Authorization 头会被真的身份服务
// 验一遍（验不过就是 401）。
func (h *Hub) IssueViewerToken(tenantID string, email string) (string, error) {
	if h == nil || h.store == nil {
		return "", fmt.Errorf("hub is not started")
	}
	ctx := context.Background()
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
