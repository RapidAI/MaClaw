package skillmarket

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// 鈹€鈹€ PurchaseRepository implementation 鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€

func (s *Store) CreatePurchase(ctx context.Context, rec *PurchaseRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sm_purchase_records (id, hub_id, tenant_id, buyer_email, buyer_id, skill_id, purchased_version,
			purchase_type, amount_paid, platform_fee, seller_earning, seller_id,
			key_status, api_key_id, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.HubID, normalizePurchaseTenantID(rec.TenantID), rec.BuyerEmail, rec.BuyerID, rec.SkillID, rec.PurchasedVersion,
		rec.PurchaseType, rec.AmountPaid, rec.PlatformFee, rec.SellerEarning, rec.SellerID,
		rec.KeyStatus, rec.APIKeyID, rec.Status, fmtTime(rec.CreatedAt),
	)
	if err == nil {
		s.emitSync(ctx)
	}
	return err
}

func (s *Store) GetPurchaseByID(ctx context.Context, id string) (*PurchaseRecord, error) {
	return s.scanPurchase(s.readDB.QueryRowContext(ctx, `
		SELECT id, hub_id, tenant_id, buyer_email, buyer_id, skill_id, purchased_version,
			purchase_type, amount_paid, platform_fee, seller_earning, seller_id,
			key_status, api_key_id, status, created_at
		FROM sm_purchase_records WHERE id = ?`, id))
}

func (s *Store) GetLatestPurchaseByBuyerAndSkill(ctx context.Context, buyerID, skillID string) (*PurchaseRecord, error) {
	return s.scanPurchase(s.readDB.QueryRowContext(ctx, `
		SELECT id, hub_id, tenant_id, buyer_email, buyer_id, skill_id, purchased_version,
			purchase_type, amount_paid, platform_fee, seller_earning, seller_id,
			key_status, api_key_id, status, created_at
		FROM sm_purchase_records
		WHERE buyer_id = ? AND skill_id = ? AND status = 'active'
		ORDER BY purchased_version DESC
		LIMIT 1`, buyerID, skillID))
}

func (s *Store) UpdatePurchaseKeyStatus(ctx context.Context, id, keyStatus, apiKeyID string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sm_purchase_records SET key_status = ?, api_key_id = ? WHERE id = ?`,
		keyStatus, apiKeyID, id)
	if err == nil {
		s.emitSync(ctx)
	}
	return err
}

func (s *Store) MarkPurchaseRefunded(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sm_purchase_records SET status = 'refunded' WHERE id = ?`, id)
	if err == nil {
		s.emitSync(ctx)
	}
	return err
}

func (s *Store) ListPurchasesByBuyer(ctx context.Context, buyerID string, offset, limit int) ([]PurchaseRecord, int, error) {
	return s.listPurchases(ctx, "buyer_id", buyerID, offset, limit)
}

func (s *Store) ListPurchasesBySeller(ctx context.Context, sellerID string, offset, limit int) ([]PurchaseRecord, int, error) {
	return s.listPurchases(ctx, "seller_id", sellerID, offset, limit)
}

func (s *Store) ListPurchasesByTenant(ctx context.Context, hubID, tenantID, buyerEmail, skillID string, offset, limit int) ([]PurchaseRecord, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	where := "1=1"
	args := make([]any, 0, 6)
	if hubID != "" {
		where += " AND hub_id = ?"
		args = append(args, hubID)
	}
	if strings.TrimSpace(tenantID) != "" {
		if normalizePurchaseTenantID(tenantID) == "" {
			where += " AND (tenant_id = '' OR tenant_id = 'tenant_default')"
		} else {
			where += " AND tenant_id = ?"
			args = append(args, normalizePurchaseTenantID(tenantID))
		}
	}
	if buyerEmail != "" {
		where += " AND buyer_email = ?"
		args = append(args, buyerEmail)
	}
	if skillID != "" {
		where += " AND skill_id = ?"
		args = append(args, skillID)
	}
	return s.listPurchasesWhere(ctx, where, args, offset, limit)
}

func normalizePurchaseTenantID(tenantID string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "tenant_default" {
		return ""
	}
	return tenantID
}

func (s *Store) GetOldestPendingKeyPurchase(ctx context.Context, skillID string) (*PurchaseRecord, error) {
	return s.scanPurchase(s.readDB.QueryRowContext(ctx, `
		SELECT id, hub_id, tenant_id, buyer_email, buyer_id, skill_id, purchased_version,
			purchase_type, amount_paid, platform_fee, seller_earning, seller_id,
			key_status, api_key_id, status, created_at
		FROM sm_purchase_records
		WHERE skill_id = ? AND key_status = 'pending_key'
		ORDER BY created_at ASC
		LIMIT 1`, skillID))
}

// 鈹€鈹€ helpers 鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€鈹€

func (s *Store) listPurchases(ctx context.Context, col, val string, offset, limit int) ([]PurchaseRecord, int, error) {
	return s.listPurchasesWhere(ctx, col+" = ?", []any{val}, offset, limit)
}

func (s *Store) listPurchasesWhere(ctx context.Context, where string, args []any, offset, limit int) ([]PurchaseRecord, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	var total int
	countArgs := append([]any{}, args...)
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sm_purchase_records WHERE `+where, countArgs...,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, hub_id, tenant_id, buyer_email, buyer_id, skill_id, purchased_version,
			purchase_type, amount_paid, platform_fee, seller_earning, seller_id,
			key_status, api_key_id, status, created_at
		FROM sm_purchase_records
		WHERE `+where+`
		ORDER BY created_at DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []PurchaseRecord
	for rows.Next() {
		rec, err := s.scanPurchaseRow(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *rec)
	}
	return out, total, rows.Err()
}

func (s *Store) scanPurchase(row *sql.Row) (*PurchaseRecord, error) {
	var r PurchaseRecord
	var createdAt string
	err := row.Scan(
		&r.ID, &r.HubID, &r.TenantID, &r.BuyerEmail, &r.BuyerID, &r.SkillID, &r.PurchasedVersion,
		&r.PurchaseType, &r.AmountPaid, &r.PlatformFee, &r.SellerEarning, &r.SellerID,
		&r.KeyStatus, &r.APIKeyID, &r.Status, &createdAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r.CreatedAt = parseTime(createdAt)
	return &r, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanPurchaseRow(row rowScanner) (*PurchaseRecord, error) {
	var r PurchaseRecord
	var createdAt string
	err := row.Scan(
		&r.ID, &r.HubID, &r.TenantID, &r.BuyerEmail, &r.BuyerID, &r.SkillID, &r.PurchasedVersion,
		&r.PurchaseType, &r.AmountPaid, &r.PlatformFee, &r.SellerEarning, &r.SellerID,
		&r.KeyStatus, &r.APIKeyID, &r.Status, &createdAt,
	)
	if err != nil {
		return nil, err
	}
	r.CreatedAt = parseTime(createdAt)
	return &r, nil
}
