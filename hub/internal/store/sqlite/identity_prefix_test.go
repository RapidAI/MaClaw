package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// The hub defines exactly one account scheme, "phone:". Any other scheme
// prefix must not become an identity, because the prefix would stay inside
// the identity value and no later lookup by the bare address could reach it.
func TestNormalizeUserIdentityFromAccountRejectsUnknownScheme(t *testing.T) {
	if typ, value := normalizeUserIdentityFromAccount("phone:13800138000"); typ != "phone" || value != "13800138000" {
		t.Fatalf("phone account normalized to %q:%q", typ, value)
	}
	if typ, value := normalizeUserIdentityFromAccount("someone@example.com"); typ != "email" || value != "someone@example.com" {
		t.Fatalf("email account normalized to %q:%q", typ, value)
	}
	for _, account := range []string{
		"mail:someone@example.com",
		"MAIL:someone@example.com",
		"tel:13800138000",
		"mailto:someone@example.com",
	} {
		if typ, value := normalizeUserIdentityFromAccount(account); typ != "" || value != "" {
			t.Fatalf("account %q normalized to %q:%q, want no identity", account, typ, value)
		}
	}
}

func TestUserRepositoryCreateRejectsSchemeQualifiedAccount(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	user := &store.User{
		ID:               "u-prefixed",
		TenantID:         store.DefaultTenantID,
		Email:            "mail:someone@example.com",
		SN:               "SN-prefixed",
		Status:           "active",
		EnrollmentStatus: "approved",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := st.Users.Create(ctx, user); err == nil {
		t.Fatal("Create accepted a scheme-qualified account")
	}
	got, err := st.Users.GetByID(ctx, "u-prefixed")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got != nil {
		t.Fatalf("a rejected account must not leave a user row: %+v", got)
	}
}

// A phone account is the one scheme the hub understands and must keep
// working exactly as before.
func TestUserRepositoryCreateKeepsPhoneAccount(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	user := &store.User{
		ID:               "u-phone",
		TenantID:         store.DefaultTenantID,
		Email:            "phone:13800138000",
		SN:               "SN-phone",
		Status:           "active",
		EnrollmentStatus: "approved",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := st.Users.Create(ctx, user); err != nil {
		t.Fatalf("create: %v", err)
	}
	identity, err := st.Users.GetByTenantIdentity(ctx, store.DefaultTenantID, "phone", "13800138000")
	if err != nil || identity == nil {
		t.Fatalf("phone identity not stored: %v %+v", err, identity)
	}
}
