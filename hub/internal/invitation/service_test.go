package invitation

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// --- in-memory mocks ---

type memInvitationCodeRepo struct {
	codes []*store.InvitationCode
}

func (m *memInvitationCodeRepo) Create(_ context.Context, item *store.InvitationCode) error {
	for _, c := range m.codes {
		if c.TenantID == item.TenantID && c.Code == item.Code {
			return errors.New("UNIQUE constraint failed")
		}
	}
	m.codes = append(m.codes, item)
	return nil
}

func (m *memInvitationCodeRepo) GetByID(_ context.Context, id string) (*store.InvitationCode, error) {
	for _, c := range m.codes {
		if c.ID == id {
			return c, nil
		}
	}
	return nil, nil
}

func (m *memInvitationCodeRepo) GetByCode(_ context.Context, code string) (*store.InvitationCode, error) {
	for _, c := range m.codes {
		if strings.EqualFold(c.Code, code) {
			return c, nil
		}
	}
	// Match the SQLite repository: a missing code is not an error.
	return nil, nil
}

func (m *memInvitationCodeRepo) GetByTenantCode(ctx context.Context, tenantID, code string) (*store.InvitationCode, error) {
	for _, c := range m.codes {
		if c.TenantID == tenantID && strings.EqualFold(c.Code, code) {
			return c, nil
		}
	}
	// Match the SQLite repository: a missing code is not an error.
	return nil, nil
}

func (m *memInvitationCodeRepo) List(_ context.Context, status string, search string) ([]*store.InvitationCode, error) {
	var result []*store.InvitationCode
	for _, c := range m.codes {
		if status != "" && c.Status != status {
			continue
		}
		if search != "" {
			found := false
			for i := 0; i <= len(c.Code)-len(search); i++ {
				if c.Code[i:i+len(search)] == search {
					found = true
					break
				}
			}
			if !found && !strings.Contains(c.UsedByEmail, search) {
				continue
			}
		}
		result = append(result, c)
	}
	return result, nil
}

func (m *memInvitationCodeRepo) ListPaged(_ context.Context, status string, search string, offset, limit int) ([]*store.InvitationCode, int, error) {
	all, err := m.List(context.Background(), status, search)
	if err != nil {
		return nil, 0, err
	}
	total := len(all)
	if offset >= total {
		return nil, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return all[offset:end], total, nil
}

func (m *memInvitationCodeRepo) ListPagedByTenant(ctx context.Context, tenantID string, status string, search string, offset, limit int) ([]*store.InvitationCode, int, error) {
	var all []*store.InvitationCode
	for _, c := range m.codes {
		if c.TenantID != tenantID {
			continue
		}
		if status != "" && c.Status != status {
			continue
		}
		if search != "" && !strings.Contains(c.Code, search) && !strings.Contains(c.UsedByEmail, search) {
			continue
		}
		all = append(all, c)
	}
	total := len(all)
	if offset >= total {
		return nil, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return all[offset:end], total, nil
}

func (m *memInvitationCodeRepo) MarkUsed(_ context.Context, id string, email string, usedAt time.Time) error {
	for _, c := range m.codes {
		if c.ID == id {
			if c.Status != "unused" {
				return errors.New("not found")
			}
			c.Status = "used"
			c.UsedByEmail = email
			c.UsedAt = &usedAt
			return nil
		}
	}
	return errors.New("not found")
}

func (m *memInvitationCodeRepo) Unbind(_ context.Context, id string) error {
	for _, c := range m.codes {
		if c.ID == id {
			c.Status = "unused"
			c.UsedByEmail = ""
			c.UsedAt = nil
			c.Exported = false
			return nil
		}
	}
	return errors.New("not found")
}

func (m *memInvitationCodeRepo) DeleteByID(_ context.Context, id string) error {
	for i, c := range m.codes {
		if c.ID == id {
			m.codes = append(m.codes[:i], m.codes[i+1:]...)
			return nil
		}
	}
	return errors.New("not found")
}

func (m *memInvitationCodeRepo) DeleteByEmail(_ context.Context, email string) (int64, error) {
	var kept []*store.InvitationCode
	var count int64
	for _, c := range m.codes {
		if c.UsedByEmail == email && c.Status == "used" {
			count++
		} else {
			kept = append(kept, c)
		}
	}
	m.codes = kept
	return count, nil
}

func (m *memInvitationCodeRepo) DeleteByTenantEmail(ctx context.Context, tenantID, email string) (int64, error) {
	var kept []*store.InvitationCode
	var count int64
	for _, c := range m.codes {
		if c.TenantID == tenantID && c.UsedByEmail == email && c.Status == "used" {
			count++
		} else {
			kept = append(kept, c)
		}
	}
	m.codes = kept
	return count, nil
}

func (m *memInvitationCodeRepo) GetByEmail(_ context.Context, email string) (*store.InvitationCode, error) {
	var latest *store.InvitationCode
	for _, c := range m.codes {
		if c.UsedByEmail == email && c.Status == "used" {
			if latest == nil || (c.UsedAt != nil && (latest.UsedAt == nil || c.UsedAt.After(*latest.UsedAt))) {
				latest = c
			}
		}
	}
	return latest, nil
}

func (m *memInvitationCodeRepo) GetByTenantEmail(ctx context.Context, tenantID, email string) (*store.InvitationCode, error) {
	var latest *store.InvitationCode
	for _, c := range m.codes {
		if c.TenantID == tenantID && c.UsedByEmail == email && c.Status == "used" {
			if latest == nil || (c.UsedAt != nil && (latest.UsedAt == nil || c.UsedAt.After(*latest.UsedAt))) {
				latest = c
			}
		}
	}
	return latest, nil
}

func (m *memInvitationCodeRepo) ListUnused(_ context.Context, exportedFilter string, vipOnly ...bool) ([]*store.InvitationCode, error) {
	filterVIP := len(vipOnly) > 0 && vipOnly[0]
	var result []*store.InvitationCode
	for _, c := range m.codes {
		if c.Status != "unused" {
			continue
		}
		if filterVIP && !c.VIP {
			continue
		}
		switch exportedFilter {
		case "exported":
			if !c.Exported {
				continue
			}
		case "all":
			// no filter
		default:
			// "unexported" or unknown defaults to unexported
			if c.Exported {
				continue
			}
		}
		result = append(result, c)
	}
	return result, nil
}

func (m *memInvitationCodeRepo) ListUnusedByTenant(ctx context.Context, tenantID, exportedFilter string, vipOnly ...bool) ([]*store.InvitationCode, error) {
	all, err := m.ListUnused(ctx, exportedFilter, vipOnly...)
	if err != nil {
		return nil, err
	}
	var out []*store.InvitationCode
	for _, c := range all {
		if c.TenantID == tenantID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memInvitationCodeRepo) MarkExported(_ context.Context, ids []string) error {
	for _, id := range ids {
		for _, c := range m.codes {
			if c.ID == id {
				c.Exported = true
			}
		}
	}
	return nil
}

type memSettingsRepo struct {
	data map[string]string
}

func newMemSettingsRepo() *memSettingsRepo {
	return &memSettingsRepo{data: make(map[string]string)}
}

func (m *memSettingsRepo) Set(_ context.Context, key, valueJSON string) error {
	m.data[key] = valueJSON
	return nil
}

func (m *memSettingsRepo) Get(_ context.Context, key string) (string, error) {
	v, ok := m.data[key]
	if !ok {
		return "", nil
	}
	return v, nil
}

// --- tests ---

var codePattern = regexp.MustCompile(`^[A-Z0-9]{10}$`)

func TestGenerateCodes_ValidCount(t *testing.T) {
	svc := NewService(&memInvitationCodeRepo{}, newMemSettingsRepo())
	ctx := context.Background()

	codes, err := svc.GenerateCodes(ctx, 5, 0, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(codes) != 5 {
		t.Fatalf("expected 5 codes, got %d", len(codes))
	}

	seen := make(map[string]bool)
	for _, c := range codes {
		if !codePattern.MatchString(c.Code) {
			t.Errorf("code %q does not match expected pattern", c.Code)
		}
		if c.Status != "unused" {
			t.Errorf("expected status 'unused', got %q", c.Status)
		}
		if seen[c.Code] {
			t.Errorf("duplicate code: %s", c.Code)
		}
		seen[c.Code] = true
	}
}

func TestGenerateCodesWithLLMGrantOptions(t *testing.T) {
	settings := newMemSettingsRepo()
	if err := llmservice.SaveRegistry(context.Background(), settings, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "coding-pro", Name: "Coding Pro"}},
	}); err != nil {
		t.Fatalf("SaveRegistry: %v", err)
	}
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, settings)

	codes, err := svc.GenerateCodesForTenantWithOptions(context.Background(), "tenant_a", GenerateCodeOptions{
		Count:                1,
		LLMServiceGroupID:    "coding-pro",
		LLMGrantDurationDays: 14,
		LLMGrantCredits:      2500,
	})
	if err != nil {
		t.Fatalf("GenerateCodesForTenantWithOptions: %v", err)
	}
	if len(codes) != 1 {
		t.Fatalf("len(codes) = %d, want 1", len(codes))
	}
	code := codes[0]
	if code.LLMServiceGroupID != "coding-pro" || code.LLMGrantDurationDays != 14 || code.LLMGrantCredits != 2500 {
		t.Fatalf("unexpected grant options: %#v", code)
	}
}

func TestGenerateCodesWithInvalidLLMGrantOptions(t *testing.T) {
	settings := newMemSettingsRepo()
	if err := llmservice.SaveRegistry(context.Background(), settings, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "coding-pro", Name: "Coding Pro"}},
	}); err != nil {
		t.Fatalf("SaveRegistry: %v", err)
	}
	svc := NewService(&memInvitationCodeRepo{}, settings)

	_, err := svc.GenerateCodesForTenantWithOptions(context.Background(), "tenant_a", GenerateCodeOptions{
		Count:                1,
		LLMServiceGroupID:    "missing",
		LLMGrantDurationDays: 14,
		LLMGrantCredits:      2500,
	})
	if !errors.Is(err, ErrInvalidLLMGrant) {
		t.Fatalf("err = %v, want ErrInvalidLLMGrant", err)
	}

	_, err = svc.GenerateCodesForTenantWithOptions(context.Background(), "tenant_a", GenerateCodeOptions{
		Count:                1,
		LLMServiceGroupID:    "coding-pro",
		LLMGrantDurationDays: 14,
		LLMGrantCredits:      math.NaN(),
	})
	if !errors.Is(err, ErrInvalidLLMGrant) {
		t.Fatalf("NaN err = %v, want ErrInvalidLLMGrant", err)
	}
}

func TestGenerateCodes_InvalidCount(t *testing.T) {
	svc := NewService(&memInvitationCodeRepo{}, newMemSettingsRepo())
	ctx := context.Background()

	for _, count := range []int{0, -1, 51, 100} {
		_, err := svc.GenerateCodes(ctx, count, 0, false)
		if !errors.Is(err, ErrInvalidCount) {
			t.Errorf("count=%d: expected ErrInvalidCount, got %v", count, err)
		}
	}
}

func TestValidateAndConsume_Success(t *testing.T) {
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, newMemSettingsRepo())
	ctx := context.Background()

	codes, err := svc.GenerateCodes(ctx, 1, 0, false)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	err = svc.ValidateAndConsume(ctx, codes[0].Code, "user@example.com")
	if err != nil {
		t.Fatalf("validate: %v", err)
	}

	// Verify it's now used
	item, _ := repo.GetByCode(ctx, codes[0].Code)
	if item.Status != "used" {
		t.Errorf("expected status 'used', got %q", item.Status)
	}
	if item.UsedByEmail != "user@example.com" {
		t.Errorf("expected email 'user@example.com', got %q", item.UsedByEmail)
	}
	if item.UsedAt == nil {
		t.Error("expected UsedAt to be set")
	}
}

func TestValidateAndConsume_AlreadyUsed(t *testing.T) {
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, newMemSettingsRepo())
	ctx := context.Background()

	codes, _ := svc.GenerateCodes(ctx, 1, 0, false)
	_ = svc.ValidateAndConsume(ctx, codes[0].Code, "first@example.com")

	err := svc.ValidateAndConsume(ctx, codes[0].Code, "second@example.com")
	if !errors.Is(err, ErrInvalidInvitationCode) {
		t.Errorf("expected ErrInvalidInvitationCode, got %v", err)
	}
}

func TestValidateAndConsume_EmptyCode(t *testing.T) {
	svc := NewService(&memInvitationCodeRepo{}, newMemSettingsRepo())
	err := svc.ValidateAndConsume(context.Background(), "", "user@example.com")
	if !errors.Is(err, ErrInvalidInvitationCode) {
		t.Errorf("expected ErrInvalidInvitationCode, got %v", err)
	}
}

func TestValidateAndConsume_NonexistentCode(t *testing.T) {
	svc := NewService(&memInvitationCodeRepo{}, newMemSettingsRepo())
	err := svc.ValidateAndConsume(context.Background(), "XXXXXXXXXX", "user@example.com")
	if !errors.Is(err, ErrInvalidInvitationCode) {
		t.Errorf("expected ErrInvalidInvitationCode, got %v", err)
	}
}

func TestAdmitsEmailForTenantDoesNotConsume(t *testing.T) {
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, newMemSettingsRepo())
	ctx := context.Background()
	codes, err := svc.GenerateCodes(ctx, 1, 0, false)
	if err != nil || len(codes) != 1 {
		t.Fatalf("generate: %v", err)
	}
	code := codes[0].Code

	admits, err := svc.AdmitsEmailForTenant(ctx, store.DefaultTenantID, code, "person@gmail.com")
	if err != nil || !admits {
		t.Fatalf("unused code admits=%v err=%v", admits, err)
	}
	item, err := repo.GetByTenantCode(ctx, store.DefaultTenantID, code)
	if err != nil || item == nil || item.Status != "unused" {
		t.Fatalf("admit consumed the code: %+v err=%v", item, err)
	}

	if err := svc.ValidateAndConsume(ctx, code, "person@gmail.com"); err != nil {
		t.Fatalf("consume: %v", err)
	}
	admits, err = svc.AdmitsEmailForTenant(ctx, store.DefaultTenantID, code, "Person@Gmail.com")
	if err != nil || !admits {
		t.Fatalf("same email re-admit=%v err=%v", admits, err)
	}
	admits, err = svc.AdmitsEmailForTenant(ctx, store.DefaultTenantID, code, "other@gmail.com")
	if err != nil || admits {
		t.Fatalf("other email admits=%v err=%v", admits, err)
	}
	admits, err = svc.AdmitsEmailForTenant(ctx, store.DefaultTenantID, "MISSINGCODE", "person@gmail.com")
	if err != nil || admits {
		t.Fatalf("missing code admits=%v err=%v", admits, err)
	}
	admits, err = svc.AdmitsEmailForTenant(ctx, store.DefaultTenantID, "  ", "person@gmail.com")
	if err != nil || admits {
		t.Fatalf("blank code admits=%v err=%v", admits, err)
	}
}

func TestInvitationCodeLookupIgnoresCaseAndTenantHint(t *testing.T) {
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, newMemSettingsRepo())
	ctx := context.Background()
	codes, err := svc.GenerateCodesForTenant(ctx, "tenant_home", 1, 0, false)
	if err != nil || len(codes) != 1 {
		t.Fatalf("generate: %v", err)
	}
	code := codes[0].Code
	lower := strings.ToLower(code)

	placed, admitted, err := svc.PlacementForEmail(ctx, "tenant_other", "  "+lower+"  ", "person@gmail.com")
	if err != nil || !admitted || placed != "tenant_home" {
		t.Fatalf("placement tenant=%q admitted=%v err=%v", placed, admitted, err)
	}
	item, err := repo.GetByTenantCode(ctx, "tenant_home", code)
	if err != nil || item == nil || item.Status != "unused" {
		t.Fatalf("placement consumed the code: %+v err=%v", item, err)
	}
	if err := svc.ValidateAndConsumeForTenant(ctx, "tenant_other", lower, "person@gmail.com"); err != nil {
		t.Fatalf("consume with a foreign tenant hint: %v", err)
	}
	item, err = repo.GetByTenantCode(ctx, "tenant_home", code)
	if err != nil || item == nil || item.Status != "used" || item.UsedByEmail != "person@gmail.com" {
		t.Fatalf("consumed row = %+v err=%v", item, err)
	}
}

func TestIsRequired_DefaultFalse(t *testing.T) {
	svc := NewService(&memInvitationCodeRepo{}, newMemSettingsRepo())
	required, err := svc.IsRequired(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if required {
		t.Error("expected default to be false")
	}
}

func TestSetRequired_RoundTrip(t *testing.T) {
	svc := NewService(&memInvitationCodeRepo{}, newMemSettingsRepo())
	ctx := context.Background()

	if err := svc.SetRequired(ctx, true); err != nil {
		t.Fatalf("set true: %v", err)
	}
	val, err := svc.IsRequired(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !val {
		t.Error("expected true after setting true")
	}

	if err := svc.SetRequired(ctx, false); err != nil {
		t.Fatalf("set false: %v", err)
	}
	val, err = svc.IsRequired(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if val {
		t.Error("expected false after setting false")
	}
}

func TestSetRequiredForTenantIsolation(t *testing.T) {
	settings := newMemSettingsRepo()
	svc := NewService(&memInvitationCodeRepo{}, settings)
	ctx := context.Background()

	if err := svc.SetRequiredForTenant(ctx, "tenant_a", true); err != nil {
		t.Fatalf("set tenant_a: %v", err)
	}
	globalRequired, err := svc.IsRequired(ctx)
	if err != nil {
		t.Fatalf("get global: %v", err)
	}
	tenantARequired, err := svc.IsRequiredForTenant(ctx, "tenant_a")
	if err != nil {
		t.Fatalf("get tenant_a: %v", err)
	}
	tenantBRequired, err := svc.IsRequiredForTenant(ctx, "tenant_b")
	if err != nil {
		t.Fatalf("get tenant_b: %v", err)
	}
	if globalRequired || !tenantARequired || tenantBRequired {
		t.Fatalf("required flags global=%t tenant_a=%t tenant_b=%t", globalRequired, tenantARequired, tenantBRequired)
	}
}

func TestDeleteCodeByEmail(t *testing.T) {
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, newMemSettingsRepo())
	ctx := context.Background()

	codes, _ := svc.GenerateCodes(ctx, 3, 0, false)
	_ = svc.ValidateAndConsume(ctx, codes[0].Code, "alice@example.com")
	_ = svc.ValidateAndConsume(ctx, codes[1].Code, "alice@example.com")
	// codes[2] stays unused

	deleted, err := svc.DeleteCodeByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if deleted != 2 {
		t.Errorf("expected 2 deleted, got %d", deleted)
	}

	// The unused code should still exist
	all, _ := svc.ListCodes(ctx, "", "")
	if len(all) != 1 {
		t.Errorf("expected 1 remaining code, got %d", len(all))
	}

	// Deleting again should return 0
	deleted, err = svc.DeleteCodeByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if deleted != 0 {
		t.Errorf("expected 0 deleted on second call, got %d", deleted)
	}

	// Empty email should return 0
	deleted, _ = svc.DeleteCodeByEmail(ctx, "")
	if deleted != 0 {
		t.Errorf("expected 0 for empty email, got %d", deleted)
	}
}

func TestGetCodeByTenantEmailCacheIsTenantScoped(t *testing.T) {
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, newMemSettingsRepo())
	ctx := context.Background()
	now := time.Now()

	repo.codes = append(repo.codes,
		&store.InvitationCode{ID: "a", TenantID: "tenant_a", Code: "AAAAAAAAAA", Status: "used", UsedByEmail: "same@example.com", UsedAt: &now, VIP: true, CreatedAt: now},
		&store.InvitationCode{ID: "b", TenantID: "tenant_b", Code: "BBBBBBBBBB", Status: "used", UsedByEmail: "same@example.com", UsedAt: &now, VIP: false, CreatedAt: now},
	)

	first, err := svc.GetCodeByTenantEmail(ctx, "tenant_a", "same@example.com")
	if err != nil {
		t.Fatalf("tenant a lookup: %v", err)
	}
	second, err := svc.GetCodeByTenantEmail(ctx, "tenant_b", "same@example.com")
	if err != nil {
		t.Fatalf("tenant b lookup: %v", err)
	}
	if first == nil || first.Code != "AAAAAAAAAA" || !first.VIP {
		t.Fatalf("unexpected tenant a code: %#v", first)
	}
	if second == nil || second.Code != "BBBBBBBBBB" || second.VIP {
		t.Fatalf("unexpected tenant b code: %#v", second)
	}
}

func TestCodeRemovalInvalidatesCachedTenantEmailLookup(t *testing.T) {
	ctx := context.Background()
	usedAt := time.Now()
	for _, tt := range []struct {
		name string
		run  func(*Service) error
	}{
		{
			name: "unbind",
			run: func(svc *Service) error {
				return svc.UnbindCode(ctx, "ic_cached")
			},
		},
		{
			name: "delete",
			run: func(svc *Service) error {
				return svc.DeleteCode(ctx, "ic_cached")
			},
		},
		{
			name: "delete_by_email",
			run: func(svc *Service) error {
				_, err := svc.DeleteCodeByTenantEmail(ctx, store.DefaultTenantID, "cached@example.com")
				return err
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &memInvitationCodeRepo{codes: []*store.InvitationCode{{
				ID:                   "ic_cached",
				TenantID:             store.DefaultTenantID,
				Code:                 "CACHED",
				Status:               "used",
				UsedByEmail:          "cached@example.com",
				UsedAt:               &usedAt,
				LLMServiceGroupID:    "invite-pro",
				LLMGrantDurationDays: 7,
				LLMGrantCredits:      10,
				CreatedAt:            usedAt,
			}}}
			svc := NewService(repo, newMemSettingsRepo())
			if got, err := svc.GetCodeByTenantEmail(ctx, store.DefaultTenantID, "cached@example.com"); err != nil || got == nil {
				t.Fatalf("prime cached lookup: code=%+v err=%v", got, err)
			}
			if err := tt.run(svc); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			got, err := svc.GetCodeByTenantEmail(ctx, store.DefaultTenantID, "cached@example.com")
			if err != nil {
				t.Fatalf("lookup after %s: %v", tt.name, err)
			}
			if got != nil {
				t.Fatalf("expected no cached code after %s, got %+v", tt.name, got)
			}
		})
	}
}

func TestListCodes(t *testing.T) {
	repo := &memInvitationCodeRepo{}
	svc := NewService(repo, newMemSettingsRepo())
	ctx := context.Background()

	codes, _ := svc.GenerateCodes(ctx, 3, 0, false)
	_ = svc.ValidateAndConsume(ctx, codes[0].Code, "user@example.com")

	all, err := svc.ListCodes(ctx, "", "")
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != 3 {
		t.Errorf("expected 3, got %d", len(all))
	}

	unused, err := svc.ListCodes(ctx, "unused", "")
	if err != nil {
		t.Fatalf("list unused: %v", err)
	}
	if len(unused) != 2 {
		t.Errorf("expected 2 unused, got %d", len(unused))
	}

	used, err := svc.ListCodes(ctx, "used", "")
	if err != nil {
		t.Fatalf("list used: %v", err)
	}
	if len(used) != 1 {
		t.Errorf("expected 1 used, got %d", len(used))
	}
}

type recordingCenterSyncer struct {
	mu           sync.Mutex
	calls        []recordedInvitationSync
	ch           chan recordedInvitationSync
	reject       bool
	fingerprint  string
	markReject   bool
	deleteReject bool
	marks        []string
	deleted      []string
}

type recordedInvitationSync struct {
	codes    []string
	tenantID string
}

func (r *recordingCenterSyncer) InvitationSyncFingerprint(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fingerprint == "" {
		return "fp", nil
	}
	return r.fingerprint, nil
}

func (r *recordingCenterSyncer) RetainInvitationCodes([]string) {}

func (r *recordingCenterSyncer) SyncInvitationCodesToCenter(_ context.Context, codes []string, tenantID string) (bool, string, error) {
	call := recordedInvitationSync{codes: append([]string(nil), codes...), tenantID: tenantID}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	reject := r.reject
	fingerprint := r.fingerprint
	r.mu.Unlock()
	if fingerprint == "" {
		fingerprint = "fp"
	}
	if r.ch != nil {
		r.ch <- call
	}
	if reject {
		return false, fingerprint, nil
	}
	return true, fingerprint, nil
}

func (r *recordingCenterSyncer) DeleteInvitationCodesFromCenter(_ context.Context, codes []string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleted = append(r.deleted, append([]string(nil), codes...)...)
	if r.deleteReject {
		return false, nil
	}
	return true, nil
}

func (r *recordingCenterSyncer) ForgetInvitationCodes([]string) {}

func (r *recordingCenterSyncer) MarkInvitationCodeUsedOnCenter(_ context.Context, code string, _ string) (bool, error) {
	r.mu.Lock()
	r.marks = append(r.marks, code)
	reject := r.markReject
	r.mu.Unlock()
	if reject {
		return false, nil
	}
	return true, nil
}

func TestGenerateCodesForTenantSyncsTenantID(t *testing.T) {
	svc := NewService(&memInvitationCodeRepo{}, newMemSettingsRepo())
	syncer := &recordingCenterSyncer{ch: make(chan recordedInvitationSync, 1)}
	svc.SetCenterSyncer(syncer)

	codes, err := svc.GenerateCodesForTenant(context.Background(), "vantagics", 1, 0, false)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	select {
	case call := <-syncer.ch:
		if call.tenantID != "vantagics" {
			t.Fatalf("sync tenant = %q, want vantagics", call.tenantID)
		}
		if len(call.codes) != 1 || call.codes[0] != codes[0].Code {
			t.Fatalf("sync codes = %#v, want %s", call.codes, codes[0].Code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("invitation code was not synced to hubcenter")
	}
}

func TestReconcileInvitationCodesGroupsEveryTenant(t *testing.T) {
	repo := &memInvitationCodeRepo{codes: []*store.InvitationCode{
		{ID: "a", TenantID: "vantagics", Code: "PNZPES758F", Status: "unused"},
		{ID: "b", TenantID: "vantagics", Code: "3NBYHZSW1N", Status: "unused"},
		{ID: "c", TenantID: store.DefaultTenantID, Code: "LSR43CEBG1", Status: "unused"},
		{ID: "d", TenantID: "vantagics", Code: "USEDCODE01", Status: "used", UsedByEmail: "used@example.com"},
	}}
	svc := NewService(repo, newMemSettingsRepo())
	syncer := &recordingCenterSyncer{}
	svc.SetCenterSyncer(syncer)

	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	syncer.mu.Lock()
	defer syncer.mu.Unlock()
	if len(syncer.calls) != 2 {
		t.Fatalf("sync calls = %d, want one batch per tenant", len(syncer.calls))
	}
	seen := map[string][]string{}
	for _, call := range syncer.calls {
		seen[call.tenantID] = call.codes
	}
	if got := seen["vantagics"]; len(got) != 2 || got[0] != "PNZPES758F" || got[1] != "3NBYHZSW1N" {
		t.Fatalf("vantagics codes = %#v", got)
	}
	if got := seen[store.DefaultTenantID]; len(got) != 1 || got[0] != "LSR43CEBG1" {
		t.Fatalf("default tenant codes = %#v", got)
	}
}

func TestReconcileInvitationCodesSkipsAcceptedCodes(t *testing.T) {
	repo := &memInvitationCodeRepo{codes: []*store.InvitationCode{
		{ID: "a", TenantID: "vantagics", Code: "PNZPES758F", Status: "unused"},
	}}
	svc := NewService(repo, newMemSettingsRepo())
	syncer := &recordingCenterSyncer{reject: true}
	svc.SetCenterSyncer(syncer)

	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile retry: %v", err)
	}
	syncer.mu.Lock()
	if len(syncer.calls) != 2 {
		t.Fatalf("unaccepted sync calls = %d, want a retry", len(syncer.calls))
	}
	syncer.calls = nil
	syncer.reject = false
	syncer.mu.Unlock()

	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile accept: %v", err)
	}
	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile steady: %v", err)
	}
	syncer.mu.Lock()
	defer syncer.mu.Unlock()
	if len(syncer.calls) != 1 {
		t.Fatalf("accepted sync calls = %d, want one push then a skip", len(syncer.calls))
	}
}

func TestReconcileInvitationCodesResendsWhenCenterSetChanges(t *testing.T) {
	repo := &memInvitationCodeRepo{codes: []*store.InvitationCode{
		{ID: "a", TenantID: "vantagics", Code: "PNZPES758F", Status: "unused"},
	}}
	svc := NewService(repo, newMemSettingsRepo())
	syncer := &recordingCenterSyncer{fingerprint: "node-a"}
	svc.SetCenterSyncer(syncer)

	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile steady: %v", err)
	}
	syncer.mu.Lock()
	syncer.fingerprint = "node-a\nnode-b"
	syncer.calls = nil
	syncer.mu.Unlock()

	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile new node: %v", err)
	}
	syncer.mu.Lock()
	defer syncer.mu.Unlock()
	if len(syncer.calls) != 1 {
		t.Fatalf("sync calls = %d, want the new center set to be filled", len(syncer.calls))
	}
}

func TestReconcileRetriesRejectedInvitationUse(t *testing.T) {
	repo := &memInvitationCodeRepo{codes: []*store.InvitationCode{
		{ID: "a", TenantID: "vantagics", Code: "PNZPES758F", Status: "unused"},
	}}
	svc := NewService(repo, newMemSettingsRepo())
	syncer := &recordingCenterSyncer{markReject: true}
	svc.SetCenterSyncer(syncer)

	if err := svc.ValidateAndConsumeForTenant(context.Background(), "vantagics", "PNZPES758F", "User@Example.com"); err != nil {
		t.Fatalf("consume: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		syncer.mu.Lock()
		marks := len(syncer.marks)
		syncer.mu.Unlock()
		if marks > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	syncer.mu.Lock()
	if len(syncer.marks) != 1 || syncer.marks[0] != "PNZPES758F" {
		got := append([]string(nil), syncer.marks...)
		syncer.mu.Unlock()
		t.Fatalf("mark calls = %#v", got)
	}
	syncer.marks = nil
	syncer.markReject = false
	syncer.mu.Unlock()

	deadline = time.Now().Add(2 * time.Second)
	for {
		if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
			t.Fatalf("reconcile retry: %v", err)
		}
		syncer.mu.Lock()
		retried := len(syncer.marks) > 0
		syncer.mu.Unlock()
		if retried || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile steady: %v", err)
	}
	syncer.mu.Lock()
	defer syncer.mu.Unlock()
	if len(syncer.marks) != 1 {
		t.Fatalf("retried mark calls = %#v, want one success then a skip", syncer.marks)
	}
}

func TestDeleteCodeRemovesCenterRouteAndIsNotRepublished(t *testing.T) {
	repo := &memInvitationCodeRepo{codes: []*store.InvitationCode{
		{ID: "a", TenantID: "vantagics", Code: "PNZPES758F", Status: "unused"},
	}}
	svc := NewService(repo, newMemSettingsRepo())
	syncer := &recordingCenterSyncer{}
	svc.SetCenterSyncer(syncer)

	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if err := svc.DeleteCode(context.Background(), "a"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		syncer.mu.Lock()
		deleted := len(syncer.deleted)
		syncer.mu.Unlock()
		svc.invitationSyncMu.Lock()
		pending := len(svc.pendingInvitationDelete)
		svc.invitationSyncMu.Unlock()
		if deleted > 0 && pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("center delete deleted=%d pending=%d", deleted, pending)
		}
		time.Sleep(10 * time.Millisecond)
	}

	syncer.mu.Lock()
	if len(syncer.deleted) != 1 || syncer.deleted[0] != "PNZPES758F" {
		got := append([]string(nil), syncer.deleted...)
		syncer.mu.Unlock()
		t.Fatalf("deleted = %#v", got)
	}
	syncer.calls = nil
	syncer.deleted = nil
	syncer.mu.Unlock()

	if err := svc.ReconcileInvitationCodes(context.Background()); err != nil {
		t.Fatalf("reconcile after delete: %v", err)
	}
	syncer.mu.Lock()
	defer syncer.mu.Unlock()
	if len(syncer.calls) != 0 || len(syncer.deleted) != 0 {
		t.Fatalf("calls=%#v deleted=%#v, deleted code was pushed again", syncer.calls, syncer.deleted)
	}
}
