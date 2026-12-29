package config

import (
	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

type Config struct {
	Server struct {
		ListenHost    string `yaml:"listen_host"`
		ListenPort    int    `yaml:"listen_port"`
		PublicBaseURL string `yaml:"public_base_url"`
	} `yaml:"server"`

	Database struct {
		Driver                  string `yaml:"driver"`
		DSN                     string `yaml:"dsn"`
		WAL                     bool   `yaml:"wal"`
		BusyTimeoutMS           int    `yaml:"busy_timeout_ms"`
		MaxReadOpenConns        int    `yaml:"max_read_open_conns"`
		MaxReadIdleConns        int    `yaml:"max_read_idle_conns"`
		ReportReadOpenConns     int    `yaml:"report_read_open_conns"`
		ReportReadIdleConns     int    `yaml:"report_read_idle_conns"`
		MaxWriteOpenConns       int    `yaml:"max_write_open_conns"`
		MaxWriteIdleConns       int    `yaml:"max_write_idle_conns"`
		BatchFlushMS            int    `yaml:"batch_flush_ms"`
		BatchMaxSize            int    `yaml:"batch_max_size"`
		BatchQueueSize          int    `yaml:"batch_queue_size"`
		CacheSizeKB             int    `yaml:"cache_size_kb"`
		MmapSizeBytes           int64  `yaml:"mmap_size_bytes"`
		CheckpointIntervalSec   int    `yaml:"checkpoint_interval_sec"`
		CheckpointTruncateEvery int    `yaml:"checkpoint_truncate_every"`
		CoalesceFlushMS         int    `yaml:"coalesce_flush_ms"`
		CoalesceMaxBatch        int    `yaml:"coalesce_max_batch"`
		AutoVacuum              string `yaml:"auto_vacuum"`
		IncrementalVacuumPages  int    `yaml:"incremental_vacuum_pages"`
	} `yaml:"database"`

	Identity struct {
		EnrollmentMode  string `yaml:"enrollment_mode"`
		AllowSelfEnroll bool   `yaml:"allow_self_enroll"`
	} `yaml:"identity"`

	Center struct {
		Enabled  bool     `yaml:"enabled"`
		BaseURL  string   `yaml:"base_url"`
		BaseURLs []string `yaml:"base_urls"`
		// InstallationID is generated once on first Hub Center registration and
		// kept in config.yaml so a rebuilt local database still represents the
		// same Hub installation.
		InstallationID string `yaml:"installation_id"`
		// OwnerEmail is recovery metadata only. It is not an authenticator.
		OwnerEmail string `yaml:"owner_email"`
		// RecoverySecret is the current Hub credential copied outside the local
		// database. It proves possession of the existing Hub registration before
		// Hub Center will rotate that registration after a database rebuild.
		RecoverySecret       string `yaml:"recovery_secret"`
		RegisterOnStartup    bool   `yaml:"register_on_startup"`
		HeartbeatIntervalSec int    `yaml:"heartbeat_interval_sec"`
	} `yaml:"center"`

	Hub struct {
		Name                  string   `yaml:"name"`
		Description           string   `yaml:"description"`
		Visibility            string   `yaml:"visibility"`
		CorporateEmailDomain  string   `yaml:"corporate_email_domain"`
		CorporateEmailDomains []string `yaml:"corporate_email_domains"`
		AcceptPublicSignup    bool     `yaml:"accept_public_signup"`
	} `yaml:"hub"`

	Feishu struct {
		Enabled   bool   `yaml:"enabled"`
		AppID     string `yaml:"app_id"`
		AppSecret string `yaml:"app_secret"`
	} `yaml:"feishu"`

	Mail struct {
		Enabled    bool   `yaml:"enabled"`
		Provider   string `yaml:"provider"`
		SMTPHost   string `yaml:"smtp_host"`
		SMTPPort   int    `yaml:"smtp_port"`
		Encryption string `yaml:"smtp_encryption"`
		Username   string `yaml:"smtp_username"`
		Password   string `yaml:"smtp_password"`
		FromName   string `yaml:"from_name"`
		FromEmail  string `yaml:"from_email"`
	} `yaml:"mail"`

	Logging struct {
		Level string `yaml:"level"`
		Dir   string `yaml:"dir"`
	} `yaml:"logging"`

	// DigitalAssets seeds enterprise digital asset libraries (Hub admin + client sync).
	// Process-level enabled is only the default when a tenant has no saved setting;
	// tenant admins can toggle under System Settings (persisted in system_settings).
	DigitalAssets struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"digital_assets"`

	ContentAudit struct {
		ProgramPath    string `yaml:"program_path"`
		TimeoutSeconds int    `yaml:"timeout_seconds"`
		TimeoutPolicy  string `yaml:"timeout_policy"` // "block" or "pass"
	} `yaml:"content_audit"`

	// TLS enables HTTPS/WSS on the same listen port (default 9399).
	// When enabled with auto_generate, Hub creates a self-signed certificate
	// on first start. Clients must use https:// URLs and set MACLAW_HUB_CA_FILE
	// to a PEM CA/certificate they explicitly trust.
	//
	// If you later add nginx reverse proxy, set enabled=false and configure nginx:
	//
	//   server {
	//       listen 443 ssl;
	//       ssl_certificate     /path/to/cert.pem;
	//       ssl_certificate_key /path/to/key.pem;
	//
	//       location / {
	//           proxy_pass http://127.0.0.1:9399;
	//           proxy_http_version 1.1;
	//           proxy_set_header Upgrade $http_upgrade;
	//           proxy_set_header Connection "upgrade";
	//           proxy_set_header Host $host;
	//           proxy_set_header X-Real-IP $remote_addr;
	//           proxy_read_timeout 3600s;   # WebSocket long-lived connections
	//           proxy_send_timeout 3600s;
	//       }
	//   }
	TLS struct {
		Enabled      bool   `yaml:"enabled"`
		CertFile     string `yaml:"cert_file"`
		KeyFile      string `yaml:"key_file"`
		AutoGenerate bool   `yaml:"auto_generate"` // generate self-signed cert if cert/key missing
	} `yaml:"tls"`

	// Backup holds the minimal settings used by the one-shot
	// `hub backup create` archive primitive. Continuous scheduling is left to
	// the deployment (external cron invoking `backup create`).
	Backup struct {
		OutputDir   string `yaml:"output_dir"`
		IncludeLogs bool   `yaml:"include_logs"`
	} `yaml:"backup"`

	// Replica identifies this Hub process among optional tenant-head replicas.
	// Empty NodeID is treated as "local". Peers are other Hub processes of the
	// same install. SharedSecret authenticates replica artifact push.
	Replica struct {
		NodeID       string        `yaml:"node_id"`
		SharedSecret string        `yaml:"shared_secret"`
		Peers        []ReplicaPeer `yaml:"peers"`
	} `yaml:"replica"`

	// Cluster configures the unified Hub redundancy & horizontal scaling substrate
	// (corelib/cluster: Shard x Replica topology, CDC replication, Quorum Leases,
	// SoftState/TopicRelay mesh, BlobStore, and multi-domain HubCenter binding).
	Cluster cluster.Config `yaml:"cluster"`
}

type ReplicaPeer struct {
	ID  string `yaml:"id"`
	URL string `yaml:"url"`
}

func Default() *Config {
	cfg := &Config{}
	cfg.Server.ListenHost = "0.0.0.0"
	cfg.Server.ListenPort = 9399

	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = "./data/maclaw-hub.db"
	cfg.Database.WAL = true
	cfg.Database.BusyTimeoutMS = 10000
	cfg.Database.MaxReadOpenConns = 16
	cfg.Database.MaxReadIdleConns = 8
	// Reports/exports get their own small read-only pool so a heavy
	// aggregation cannot pin every shared reader.
	cfg.Database.ReportReadOpenConns = 4
	cfg.Database.ReportReadIdleConns = 2
	cfg.Database.MaxWriteOpenConns = 1
	cfg.Database.MaxWriteIdleConns = 1
	cfg.Database.BatchFlushMS = 100
	cfg.Database.BatchMaxSize = 128
	cfg.Database.BatchQueueSize = 4096
	cfg.Database.CacheSizeKB = 32768
	cfg.Database.MmapSizeBytes = 268435456
	cfg.Database.CheckpointIntervalSec = 60
	cfg.Database.CheckpointTruncateEvery = 10
	cfg.Database.CoalesceFlushMS = 5000
	cfg.Database.CoalesceMaxBatch = 512
	cfg.Database.AutoVacuum = "incremental"
	cfg.Database.IncrementalVacuumPages = 128

	cfg.Identity.EnrollmentMode = "open"
	cfg.Identity.AllowSelfEnroll = true

	cfg.Center.Enabled = true
	cfg.Center.BaseURL = remote.DefaultRemoteHubCenterURLs[0]
	cfg.Center.RegisterOnStartup = true
	cfg.Center.HeartbeatIntervalSec = 30

	cfg.Hub.Name = "MaClaw Hub"
	cfg.Hub.Description = "Self-hosted MaClaw remote hub"
	cfg.Hub.Visibility = "private"

	cfg.Mail.Provider = "smtp"
	cfg.Mail.Encryption = "auto"
	cfg.Mail.FromName = "MaClaw Hub"

	cfg.Logging.Level = "info"
	cfg.Logging.Dir = "./data/logs"

	cfg.ContentAudit.TimeoutSeconds = 30
	cfg.ContentAudit.TimeoutPolicy = "block"

	cfg.TLS.Enabled = false
	cfg.TLS.CertFile = "./data/tls/hub.crt"
	cfg.TLS.KeyFile = "./data/tls/hub.key"
	cfg.TLS.AutoGenerate = true

	cfg.Backup.OutputDir = "./data/backups"

	return cfg
}
