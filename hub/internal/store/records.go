package store

import (
	"context"
	"time"
)

// CardStoreOrder is a stored card-store order. The order used to live inside
// one card_store_orders JSON document in system_settings; it is now one row in
// card_store_orders.
type CardStoreOrder struct {
	OrderNo               string    `json:"order_no"`
	TenantID              string    `json:"tenant_id,omitempty"`
	UserID                string    `json:"user_id,omitempty"`
	ProductID             string    `json:"product_id"`
	ProductLabel          string    `json:"product_label,omitempty"`
	Email                 string    `json:"email,omitempty"`
	SecondaryEmail        string    `json:"secondary_email,omitempty"`
	Amount                float64   `json:"amount"`
	Status                string    `json:"status"`
	PaymentMode           string    `json:"payment_mode,omitempty"`
	PayType               string    `json:"pay_type,omitempty"`
	PayChannel            string    `json:"pay_channel,omitempty"`
	PayChannelLabel       string    `json:"pay_channel_label,omitempty"`
	Payee                 string    `json:"payee,omitempty"`
	PayCode               string    `json:"pay_code,omitempty"`
	PayQRURL              string    `json:"pay_qr_url,omitempty"`
	PayDeepLink           string    `json:"pay_deep_link,omitempty"`
	PayInstruction        string    `json:"pay_instruction,omitempty"`
	PaymentID             string    `json:"payment_id,omitempty"`
	PayURL                string    `json:"pay_url,omitempty"`
	PaymentMsg            string    `json:"payment_msg,omitempty"`
	ActualPayAmount       string    `json:"actual_pay_amount,omitempty"`
	PayTime               string    `json:"pay_time,omitempty"`
	PlatformOrderNo       string    `json:"platform_order_no,omitempty"`
	ChannelOrderNo        string    `json:"channel_order_no,omitempty"`
	TradeType             string    `json:"trade_type,omitempty"`
	CardID                string    `json:"card_id,omitempty"`
	EncryptedCode         string    `json:"encrypted_code,omitempty"`
	MailStatus            string    `json:"mail_status,omitempty"`
	MailError             string    `json:"mail_error,omitempty"`
	AutoRedeemedAt        time.Time `json:"auto_redeemed_at,omitempty"`
	AutoRedeemError       string    `json:"auto_redeem_error,omitempty"`
	AdminApproveTokenHash string    `json:"admin_approve_token_hash,omitempty"`
	AdminDeleteTokenHash  string    `json:"admin_delete_token_hash,omitempty"`
	OpenedPaymentAt       time.Time `json:"opened_payment_at,omitempty"`
	ReminderMailStatus    string    `json:"reminder_mail_status,omitempty"`
	ReminderMailError     string    `json:"reminder_mail_error,omitempty"`
	ReminderMailSentAt    time.Time `json:"reminder_mail_sent_at,omitempty"`
	ReviewedBy            string    `json:"reviewed_by,omitempty"`
	ReviewedAt            time.Time `json:"reviewed_at,omitempty"`
	ReviewNote            string    `json:"review_note,omitempty"`
	PaidAt                time.Time `json:"paid_at,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// CardStoreOrderRepository stores card-store orders as relational rows.
type CardStoreOrderRepository interface {
	ListCardStoreOrders(ctx context.Context, tenantID string) ([]CardStoreOrder, error)
	GetCardStoreOrder(ctx context.Context, tenantID, orderNo string) (CardStoreOrder, bool, error)
	UpsertCardStoreOrder(ctx context.Context, tenantID string, order CardStoreOrder) error
	DeleteCardStoreOrder(ctx context.Context, tenantID, orderNo string) error
	// CardStorePayCodeExists reports whether an order that is not in one of
	// the excluded statuses already uses the pay code. The comparison ignores
	// case, matching the old in-memory check.
	CardStorePayCodeExists(ctx context.Context, tenantID, payCode string, excludedStatuses []string) (bool, error)
	// ImportCardStoreOrders merges a legacy JSON document into the tables and
	// removes its system_settings row in one transaction.
	ImportCardStoreOrders(ctx context.Context, tenantID, sourceKey string, orders []CardStoreOrder) error
}

// PlatformTenantDomain is one tenant domain binding of a platform provider.
type PlatformTenantDomain struct {
	TenantID          string `json:"tenant_id"`
	TenantCode        string `json:"tenant_code"`
	TenantName        string `json:"tenant_name"`
	HubTenantID       string `json:"hub_tenant_id,omitempty"`
	HubTenantCode     string `json:"hub_tenant_code,omitempty"`
	VirtualMailDomain string `json:"virtual_mail_domain"`
	Status            string `json:"status"`
}

// PlatformProviderEntry is a registered platform provider. It used to live in
// the ve_platform_provider_registry JSON document.
type PlatformProviderEntry struct {
	PlatformID            string                 `json:"platform_id"`
	PlatformName          string                 `json:"platform_name"`
	CallbackBaseURL       string                 `json:"callback_base_url"`
	PublicKeyPEM          string                 `json:"public_key"`
	PublicKeyFingerprint  string                 `json:"public_key_fingerprint"`
	VirtualMailDomain     string                 `json:"virtual_mail_domain"`
	CallbackSecret        string                 `json:"callback_secret,omitempty"`
	RegistrationStatus    string                 `json:"registration_status"`
	RegistrationRequestID string                 `json:"registration_request_id"`
	RequestedFeatures     []string               `json:"requested_features,omitempty"`
	TenantDomains         []PlatformTenantDomain `json:"tenant_domains,omitempty"`
	CreatedAt             string                 `json:"created_at,omitempty"`
	UpdatedAt             string                 `json:"updated_at,omitempty"`
}

// MacLawSrvRuntimeEntry is one registered MaClawSrv runtime endpoint.
type MacLawSrvRuntimeEntry struct {
	RuntimeID   string   `json:"runtime_id"`
	BaseURL     string   `json:"base_url"`
	AdminSecret string   `json:"admin_secret,omitempty"`
	TenantIDs   []string `json:"tenant_ids,omitempty"`
	CreatedAt   string   `json:"created_at,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
}

// PlatformRequestNonce is one signed-request nonce retained for replay
// detection.
type PlatformRequestNonce struct {
	PlatformID string
	Nonce      string
	RecordedAt time.Time
}

// PlatformRegistryRepository stores the platform provider registry, the
// MaClawSrv runtime registry and signed-request nonces as relational rows.
type PlatformRegistryRepository interface {
	LoadPlatformProviders(ctx context.Context) ([]PlatformProviderEntry, error)
	// GetPlatformProvider reads one provider (and its child rows) by id,
	// matching the id case-insensitively.
	GetPlatformProvider(ctx context.Context, platformID string) (PlatformProviderEntry, bool, error)
	SavePlatformProviders(ctx context.Context, providers []PlatformProviderEntry) error
	// CreatePlatformProviderIfAbsent inserts a provider only when no provider
	// with the same case-insensitive id exists, leaving an existing row and
	// its child rows untouched. It reports whether the row was created.
	CreatePlatformProviderIfAbsent(ctx context.Context, provider PlatformProviderEntry) (bool, error)
	// UpdatePlatformProviderTenantDomains replaces one provider's tenant
	// domains and updated_at without touching its other fields. It reports
	// whether the provider exists.
	UpdatePlatformProviderTenantDomains(ctx context.Context, platformID string, domains []PlatformTenantDomain, updatedAt string) (bool, error)
	UpsertPlatformProvider(ctx context.Context, provider PlatformProviderEntry) error
	ImportPlatformProviders(ctx context.Context, sourceKey string, providers []PlatformProviderEntry) error

	LoadMacLawSrvRuntimes(ctx context.Context) ([]MacLawSrvRuntimeEntry, error)
	SaveMacLawSrvRuntimes(ctx context.Context, runtimes []MacLawSrvRuntimeEntry) error
	UpsertMacLawSrvRuntime(ctx context.Context, runtime MacLawSrvRuntimeEntry) error
	ImportMacLawSrvRuntimes(ctx context.Context, sourceKey string, runtimes []MacLawSrvRuntimeEntry) error

	// RecordPlatformRequestNonce records a nonce for a signed request. The
	// platform id is matched case-insensitively (stored folded to lower case),
	// matching provider lookup and signature verification.
	RecordPlatformRequestNonce(ctx context.Context, platformID, nonce string, now time.Time, replayWindow time.Duration) (bool, error)
	ImportPlatformRequestNonces(ctx context.Context, sourceKey string, nonces []PlatformRequestNonce, cutoff time.Time) error
}
