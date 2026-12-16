package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const cardStoreOrdersKeepLimit = 500

// cardStoreOrderTimeLayout is fixed width so stored timestamps sort in the
// same order as the instants they describe.
const cardStoreOrderTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// cardStoreOrderColumns are the columns of one order row. tenant_id is the
// partition key and is kept out of this list; order_tenant_id preserves the
// value the order itself carried in its JSON document.
var cardStoreOrderColumns = []string{
	"order_no",
	"order_tenant_id",
	"user_id",
	"product_id",
	"product_label",
	"email",
	"secondary_email",
	"amount",
	"status",
	"payment_mode",
	"pay_type",
	"pay_channel",
	"pay_channel_label",
	"payee",
	"pay_code",
	"pay_qr_url",
	"pay_deep_link",
	"pay_instruction",
	"payment_id",
	"pay_url",
	"payment_msg",
	"actual_pay_amount",
	"pay_time",
	"platform_order_no",
	"channel_order_no",
	"trade_type",
	"card_id",
	"encrypted_code",
	"mail_status",
	"mail_error",
	"auto_redeemed_at",
	"auto_redeem_error",
	"admin_approve_token_hash",
	"admin_delete_token_hash",
	"opened_payment_at",
	"reminder_mail_status",
	"reminder_mail_error",
	"reminder_mail_sent_at",
	"reviewed_by",
	"reviewed_at",
	"review_note",
	"paid_at",
	"created_at",
	"updated_at",
}

var (
	cardStoreOrderColumnList = strings.Join(cardStoreOrderColumns, ", ")
	cardStoreOrderSelectSQL  = "SELECT " + cardStoreOrderColumnList + " FROM card_store_orders"
	cardStoreOrderUpsertSQL  = buildCardStoreOrderUpsertSQL(false)
	cardStoreOrderImportSQL  = buildCardStoreOrderUpsertSQL(true)
)

func buildCardStoreOrderUpsertSQL(onlyIfNewer bool) string {
	columns := append([]string{"tenant_id"}, cardStoreOrderColumns...)
	placeholders := make([]string, len(columns))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	updates := make([]string, 0, len(cardStoreOrderColumns)-1)
	for _, column := range cardStoreOrderColumns {
		if column == "order_no" {
			continue
		}
		updates = append(updates, column+" = excluded."+column)
	}
	query := "INSERT INTO card_store_orders (" + strings.Join(columns, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") +
		") ON CONFLICT(tenant_id, order_no) DO UPDATE SET " + strings.Join(updates, ", ")
	if onlyIfNewer {
		// A legacy document that shows up after the table was already in use
		// must not overwrite a newer row.
		query += " WHERE excluded.updated_at > card_store_orders.updated_at"
	}
	return query
}

func cardStoreOrderTimeString(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(cardStoreOrderTimeLayout)
}

func parseCardStoreOrderTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}

func cardStoreOrderUpsertArgs(tenantID string, order store.CardStoreOrder) []any {
	return []any{
		normalizeTenantID(tenantID),
		strings.TrimSpace(order.OrderNo),
		order.TenantID,
		order.UserID,
		order.ProductID,
		order.ProductLabel,
		order.Email,
		order.SecondaryEmail,
		order.Amount,
		order.Status,
		order.PaymentMode,
		order.PayType,
		order.PayChannel,
		order.PayChannelLabel,
		order.Payee,
		order.PayCode,
		order.PayQRURL,
		order.PayDeepLink,
		order.PayInstruction,
		order.PaymentID,
		order.PayURL,
		order.PaymentMsg,
		order.ActualPayAmount,
		order.PayTime,
		order.PlatformOrderNo,
		order.ChannelOrderNo,
		order.TradeType,
		order.CardID,
		order.EncryptedCode,
		order.MailStatus,
		order.MailError,
		cardStoreOrderTimeString(order.AutoRedeemedAt),
		order.AutoRedeemError,
		order.AdminApproveTokenHash,
		order.AdminDeleteTokenHash,
		cardStoreOrderTimeString(order.OpenedPaymentAt),
		order.ReminderMailStatus,
		order.ReminderMailError,
		cardStoreOrderTimeString(order.ReminderMailSentAt),
		order.ReviewedBy,
		cardStoreOrderTimeString(order.ReviewedAt),
		order.ReviewNote,
		cardStoreOrderTimeString(order.PaidAt),
		cardStoreOrderTimeString(order.CreatedAt),
		cardStoreOrderTimeString(order.UpdatedAt),
	}
}

type cardStoreOrderScanner interface {
	Scan(dest ...any) error
}

func scanCardStoreOrder(scanner cardStoreOrderScanner) (store.CardStoreOrder, error) {
	var (
		order                                           store.CardStoreOrder
		autoRedeemedAt, openedPaymentAt, reminderSentAt string
		reviewedAt, paidAt, createdAt, updatedAt        string
	)
	err := scanner.Scan(
		&order.OrderNo,
		&order.TenantID,
		&order.UserID,
		&order.ProductID,
		&order.ProductLabel,
		&order.Email,
		&order.SecondaryEmail,
		&order.Amount,
		&order.Status,
		&order.PaymentMode,
		&order.PayType,
		&order.PayChannel,
		&order.PayChannelLabel,
		&order.Payee,
		&order.PayCode,
		&order.PayQRURL,
		&order.PayDeepLink,
		&order.PayInstruction,
		&order.PaymentID,
		&order.PayURL,
		&order.PaymentMsg,
		&order.ActualPayAmount,
		&order.PayTime,
		&order.PlatformOrderNo,
		&order.ChannelOrderNo,
		&order.TradeType,
		&order.CardID,
		&order.EncryptedCode,
		&order.MailStatus,
		&order.MailError,
		&autoRedeemedAt,
		&order.AutoRedeemError,
		&order.AdminApproveTokenHash,
		&order.AdminDeleteTokenHash,
		&openedPaymentAt,
		&order.ReminderMailStatus,
		&order.ReminderMailError,
		&reminderSentAt,
		&order.ReviewedBy,
		&reviewedAt,
		&order.ReviewNote,
		&paidAt,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return store.CardStoreOrder{}, err
	}
	order.AutoRedeemedAt = parseCardStoreOrderTime(autoRedeemedAt)
	order.OpenedPaymentAt = parseCardStoreOrderTime(openedPaymentAt)
	order.ReminderMailSentAt = parseCardStoreOrderTime(reminderSentAt)
	order.ReviewedAt = parseCardStoreOrderTime(reviewedAt)
	order.PaidAt = parseCardStoreOrderTime(paidAt)
	order.CreatedAt = parseCardStoreOrderTime(createdAt)
	order.UpdatedAt = parseCardStoreOrderTime(updatedAt)
	return order, nil
}

type cardStoreOrderRepo struct {
	db, readDB *sql.DB
}

// NewCardStoreOrderRepository returns the SQLite-backed card-store order store.
func NewCardStoreOrderRepository(db, readDB *sql.DB) store.CardStoreOrderRepository {
	if readDB == nil {
		readDB = db
	}
	return &cardStoreOrderRepo{db: db, readDB: readDB}
}

func (r *cardStoreOrderRepo) ListCardStoreOrders(ctx context.Context, tenantID string) ([]store.CardStoreOrder, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("card store order repository is not available")
	}
	rows, err := r.readDB.QueryContext(ctx,
		cardStoreOrderSelectSQL+" WHERE tenant_id = ? ORDER BY created_at DESC, seq ASC LIMIT ?",
		normalizeTenantID(tenantID),
		cardStoreOrdersKeepLimit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.CardStoreOrder
	for rows.Next() {
		order, err := scanCardStoreOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, order)
	}
	return out, rows.Err()
}

func (r *cardStoreOrderRepo) GetCardStoreOrder(ctx context.Context, tenantID, orderNo string) (store.CardStoreOrder, bool, error) {
	if r == nil || r.readDB == nil {
		return store.CardStoreOrder{}, false, errors.New("card store order repository is not available")
	}
	row := r.readDB.QueryRowContext(ctx,
		cardStoreOrderSelectSQL+" WHERE tenant_id = ? AND order_no = ?",
		normalizeTenantID(tenantID),
		strings.TrimSpace(orderNo),
	)
	order, err := scanCardStoreOrder(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.CardStoreOrder{}, false, nil
		}
		return store.CardStoreOrder{}, false, err
	}
	return order, true, nil
}

func (r *cardStoreOrderRepo) CardStorePayCodeExists(ctx context.Context, tenantID, payCode string, excludedStatuses []string) (bool, error) {
	if r == nil || r.readDB == nil {
		return false, errors.New("card store order repository is not available")
	}
	payCode = strings.TrimSpace(payCode)
	if payCode == "" {
		return false, nil
	}
	query := "SELECT 1 FROM card_store_orders WHERE tenant_id = ? AND TRIM(pay_code) COLLATE NOCASE = ?"
	args := []any{normalizeTenantID(tenantID), payCode}
	statuses := make([]string, 0, len(excludedStatuses))
	for _, status := range excludedStatuses {
		status = strings.ToLower(strings.TrimSpace(status))
		if status != "" {
			statuses = append(statuses, status)
		}
	}
	if len(statuses) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(statuses)), ", ")
		query += " AND LOWER(TRIM(status)) NOT IN (" + placeholders + ")"
		for _, status := range statuses {
			args = append(args, status)
		}
	}
	query += " LIMIT 1"
	var one int
	err := r.readDB.QueryRowContext(ctx, query, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *cardStoreOrderRepo) UpsertCardStoreOrder(ctx context.Context, tenantID string, order store.CardStoreOrder) error {
	if r == nil || r.db == nil {
		return errors.New("card store order repository is not available")
	}
	if strings.TrimSpace(order.OrderNo) == "" {
		return errors.New("order_no is required")
	}
	tenantID = normalizeTenantID(tenantID)
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if _, err := conn.ExecContext(ctx, cardStoreOrderUpsertSQL, cardStoreOrderUpsertArgs(tenantID, order)...); err != nil {
		return err
	}
	if err := pruneCardStoreOrders(ctx, conn, tenantID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func (r *cardStoreOrderRepo) DeleteCardStoreOrder(ctx context.Context, tenantID, orderNo string) error {
	if r == nil || r.db == nil {
		return errors.New("card store order repository is not available")
	}
	_, err := execSQLiteWithBusyRetry(ctx, r.db,
		"DELETE FROM card_store_orders WHERE tenant_id = ? AND order_no = ?",
		normalizeTenantID(tenantID),
		strings.TrimSpace(orderNo),
	)
	return err
}

func (r *cardStoreOrderRepo) ImportCardStoreOrders(ctx context.Context, tenantID, sourceKey string, orders []store.CardStoreOrder) error {
	if r == nil || r.db == nil {
		return errors.New("card store order repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for _, order := range orders {
		if strings.TrimSpace(order.OrderNo) == "" {
			continue
		}
		if _, err := conn.ExecContext(ctx, cardStoreOrderImportSQL, cardStoreOrderUpsertArgs(tenantID, order)...); err != nil {
			return err
		}
	}
	if err := pruneCardStoreOrders(ctx, conn, tenantID); err != nil {
		return err
	}
	if strings.TrimSpace(sourceKey) != "" {
		if _, err := conn.ExecContext(ctx, "DELETE FROM system_settings WHERE key = ?", sourceKey); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func pruneCardStoreOrders(ctx context.Context, conn *sql.Conn, tenantID string) error {
	_, err := conn.ExecContext(ctx,
		"DELETE FROM card_store_orders WHERE tenant_id = ? AND seq NOT IN ("+
			"SELECT seq FROM card_store_orders WHERE tenant_id = ? ORDER BY created_at DESC, seq ASC LIMIT ?)",
		tenantID,
		tenantID,
		cardStoreOrdersKeepLimit,
	)
	return err
}
