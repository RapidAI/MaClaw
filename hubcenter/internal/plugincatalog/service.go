// Package plugincatalog stores and sells Go-module source zips.
// HubCenter does not compile them.
package plugincatalog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/plugin"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
)

// Advanced permission names a listing may freeze. Basic permissions are not stored.
var advancedPermissionNames = []string{
	"prompt.append",
	"tool.deny",
	"tool.rewrite_args",
	"tool.rewrite_result",
	"session.context",
	"coding.tools",
}

// CatalogItem is one visible catalog row. It has no review status and no zip bytes.
type CatalogItem struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	DisplayName         string   `json:"display_name"`
	Description         string   `json:"description"`
	Version             string   `json:"version"`
	SDKAPI              string   `json:"sdk_api"`
	Platforms           string   `json:"platforms"`
	Pricing             string   `json:"pricing"`
	Price               int64    `json:"price"`
	ApprovedPermissions []string `json:"approved_permissions"`
	Owned               bool     `json:"owned"`
}

// Submission is one review-queue row. Status stays on this row, not on the catalog.
type Submission struct {
	ID                  string   `json:"id"`
	CatalogID           string   `json:"catalog_id"`
	Name                string   `json:"name"`
	Version             string   `json:"version"`
	SubmitterUserID     string   `json:"submitter_user_id"`
	PackageSHA256       string   `json:"package_sha256"`
	PackageSignature    string   `json:"package_signature"`
	DeclaredPermissions []string `json:"declared_permissions"`
	Status              string   `json:"status"`
	ReviewNote          string   `json:"review_note"`
}

// AdminCatalogItem is one admin-visible catalog row. It never carries zip bytes.
type AdminCatalogItem struct {
	CatalogItem
	Visible          bool   `json:"visible"`
	SourceURL        string `json:"source_url,omitempty"`
	TrustLevel       string `json:"trust_level,omitempty"`
	PackageSHA256    string `json:"package_sha256,omitempty"`
	PackageSignature string `json:"package_signature,omitempty"`
}

// ErrCatalogNotFound reports a missing admin catalog row.
var ErrCatalogNotFound = errors.New("plugin catalog: not found")

// Package is a source zip plus the identity the queue shows.
type Package struct {
	Name            string
	DisplayName     string
	Description     string
	Version         string
	SDKAPI          string
	Platforms       string
	Pricing         string
	Price           int64
	SourceURL       string
	TrustLevel      string
	SHA256          string
	Signature       string
	Zip             []byte
	Permissions     []string
	SubmitterUserID string
	// Visible is the admin listing switch. Nil keeps the existing row's
	// visibility (and defaults to visible on insert).
	Visible *bool
}

// PurchaseResult is the row written before any later download.
type PurchaseResult struct {
	PurchaseID   string `json:"purchase_id"`
	PluginID     string `json:"plugin_id"`
	AmountPaid   int64  `json:"amount_paid"`
	Version      string `json:"version"`
	AlreadyOwned bool   `json:"already_owned,omitempty"`
}

// Service is the catalog, the review queue, and plugin purchases.
type Service struct {
	db      *sql.DB
	credits *skillmarket.CreditsService
}

// NewService binds the catalog to the skill-market credits ledger.
func NewService(db *sql.DB, credits *skillmarket.CreditsService) *Service {
	return &Service{db: db, credits: credits}
}

// testInsertPurchase, when set, replaces the purchase insert. Tests use it to
// fail the insert after Debit. Production leaves it nil.
var testInsertPurchase func(ctx context.Context, id string) error

// EnsureSchema creates the catalog, submission, and purchase tables.
func (s *Service) EnsureSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("plugin catalog unavailable")
	}
	for _, stmt := range schemaStatements {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// SaveCatalog writes an admin-uploaded listing. A paid label with price <= 0 fails.
func (s *Service) SaveCatalog(ctx context.Context, pkg Package, approved []string) (CatalogItem, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return CatalogItem{}, err
	}
	perms, err := normalizeAdvanced(approved)
	if err != nil {
		return CatalogItem{}, err
	}
	if err := validatePricing(pkg.Pricing, pkg.Price); err != nil {
		return CatalogItem{}, err
	}
	if strings.TrimSpace(pkg.Name) == "" || len(pkg.Zip) == 0 {
		return CatalogItem{}, errors.New("plugin catalog: name and zip are required")
	}
	pkg.SourceURL = strings.TrimSpace(pkg.SourceURL)
	if err := validatePluginSourceURL(pkg.SourceURL); err != nil {
		return CatalogItem{}, err
	}
	if err := plugin.ValidateCatalogPackageZip(pkg.Zip); err != nil {
		return CatalogItem{}, err
	}
	pkg.SHA256 = fillHash(pkg.SHA256, pkg.Zip)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	existing, _ := s.catalogIDByName(ctx, pkg.Name)
	id := existing
	if id == "" {
		id = newID()
	}
	blob, err := json.Marshal(perms)
	if err != nil {
		return CatalogItem{}, err
	}
	visible := 1
	if existing != "" {
		var currentVisible int
		if err := s.db.QueryRowContext(ctx, `SELECT visible FROM hc_plugin_catalog WHERE id=?`, id).Scan(&currentVisible); err == nil {
			visible = currentVisible
		}
	}
	if pkg.Visible != nil {
		if *pkg.Visible {
			visible = 1
		} else {
			visible = 0
		}
	}
	if existing == "" {
		_, err = s.db.ExecContext(ctx, `INSERT INTO hc_plugin_catalog (
			id, name, display_name, description, source_url, version, sdk_api, platforms, visible, trust_level,
			pricing, price, package_sha256, package_signature, package_zip, approved_permissions, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, pkg.Name, first(pkg.DisplayName, pkg.Name), pkg.Description, pkg.SourceURL, pkg.Version, first(pkg.SDKAPI, "v1"), pkg.Platforms, visible, first(pkg.TrustLevel, "community"),
			normalizePricing(pkg.Pricing), pkg.Price, pkg.SHA256, pkg.Signature, pkg.Zip, string(blob), now, now)
	} else {
		_, err = s.db.ExecContext(ctx, `UPDATE hc_plugin_catalog SET display_name=?, description=?, source_url=?, version=?, sdk_api=?, platforms=?, visible=?, trust_level=?, pricing=?, price=?, package_sha256=?, package_signature=?, package_zip=?, approved_permissions=?, updated_at=? WHERE id=?`,
			first(pkg.DisplayName, pkg.Name), pkg.Description, pkg.SourceURL, pkg.Version, first(pkg.SDKAPI, "v1"), pkg.Platforms, visible, first(pkg.TrustLevel, "community"),
			normalizePricing(pkg.Pricing), pkg.Price, pkg.SHA256, pkg.Signature, pkg.Zip, string(blob), now, id)
	}
	if err != nil {
		return CatalogItem{}, err
	}
	return s.Get(ctx, id, "")
}

// Submit stores a user package on the review queue.
// A re-upload whose advanced names are a subset of the current approval replaces the live zip.
// A newly added advanced name leaves the live zip in place and returns the submission to pending.
func (s *Service) Submit(ctx context.Context, pkg Package) (Submission, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return Submission{}, err
	}
	perms, err := normalizeAdvanced(pkg.Permissions)
	if err != nil {
		return Submission{}, err
	}
	if strings.TrimSpace(pkg.Name) == "" || len(pkg.Zip) == 0 {
		return Submission{}, errors.New("plugin submission: name and zip are required")
	}
	if err := plugin.ValidateCatalogPackageZip(pkg.Zip); err != nil {
		return Submission{}, err
	}
	pkg.SHA256 = fillHash(pkg.SHA256, pkg.Zip)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	blob, _ := json.Marshal(perms)
	catalogID, _ := s.catalogIDByName(ctx, pkg.Name)
	status := "pending"
	if catalogID != "" {
		current, err := s.approvedByID(ctx, catalogID)
		if err != nil {
			return Submission{}, err
		}
		if subset(perms, current) {
			next := intersection(current, perms)
			nextBlob, _ := json.Marshal(next)
			if _, err := s.db.ExecContext(ctx, `UPDATE hc_plugin_catalog SET version=?, package_sha256=?, package_signature=?, package_zip=?, approved_permissions=?, updated_at=? WHERE id=?`,
				pkg.Version, pkg.SHA256, pkg.Signature, pkg.Zip, string(nextBlob), now, catalogID); err != nil {
				return Submission{}, err
			}
			status = "listed"
		}
	}
	id := newID()
	_, err = s.db.ExecContext(ctx, `INSERT INTO hc_plugin_submissions (
		id, catalog_id, name, version, submitter_user_id, package_sha256, package_signature, package_zip, declared_permissions, status, review_note, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?)`,
		id, catalogID, pkg.Name, pkg.Version, pkg.SubmitterUserID, pkg.SHA256, pkg.Signature, pkg.Zip, string(blob), status, now, now)
	if err != nil {
		return Submission{}, err
	}
	return s.submission(ctx, id)
}

// Review applies list or reject. list freezes the checked advanced names and does not union them with the previous set.
// reject does not delete or hide a catalog row that is already listed.
func (s *Service) Review(ctx context.Context, submissionID, action, note string, approved []string) (Submission, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return Submission{}, err
	}
	action = strings.ToLower(strings.TrimSpace(action))
	sub, zip, err := s.submissionZip(ctx, submissionID)
	if err != nil {
		return Submission{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	switch action {
	case "reject":
		if _, err := s.db.ExecContext(ctx, `UPDATE hc_plugin_submissions SET status='rejected', review_note=?, updated_at=? WHERE id=?`, strings.TrimSpace(note), now, submissionID); err != nil {
			return Submission{}, err
		}
		return s.submission(ctx, submissionID)
	case "list":
		checked, err := normalizeAdvanced(approved)
		if err != nil {
			return Submission{}, err
		}
		if !subset(checked, sub.DeclaredPermissions) {
			return Submission{}, errors.New("plugin review: approved permission is not in the submission")
		}
		blob, _ := json.Marshal(checked)
		catalogID := sub.CatalogID
		if catalogID == "" {
			catalogID, _ = s.catalogIDByName(ctx, sub.Name)
		}
		if catalogID == "" {
			catalogID = newID()
			_, err = s.db.ExecContext(ctx, `INSERT INTO hc_plugin_catalog (
				id, name, display_name, description, source_url, version, sdk_api, platforms, visible, trust_level,
				pricing, price, package_sha256, package_signature, package_zip, approved_permissions, created_at, updated_at)
				VALUES (?, ?, ?, '', '', ?, 'v1', '', 1, 'community', 'free', 0, ?, ?, ?, ?, ?, ?)`,
				catalogID, sub.Name, sub.Name, sub.Version, sub.PackageSHA256, sub.PackageSignature, zip, string(blob), now, now)
		} else {
			_, err = s.db.ExecContext(ctx, `UPDATE hc_plugin_catalog SET version=?, package_sha256=?, package_signature=?, package_zip=?, approved_permissions=?, updated_at=? WHERE id=?`,
				sub.Version, sub.PackageSHA256, sub.PackageSignature, zip, string(blob), now, catalogID)
		}
		if err != nil {
			return Submission{}, err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE hc_plugin_submissions SET status='listed', catalog_id=?, review_note=?, updated_at=? WHERE id=?`, catalogID, strings.TrimSpace(note), now, submissionID); err != nil {
			return Submission{}, err
		}
		return s.submission(ctx, submissionID)
	default:
		return Submission{}, errors.New("plugin review: action must be list or reject")
	}
}

// List returns visible catalog rows. An empty buyerID is the anonymous list and contains only free rows.
// Zip bytes are never included. Submission status is not a field of these rows.
func (s *Service) List(ctx context.Context, buyerID string) ([]CatalogItem, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	query := `SELECT id, name, display_name, description, version, sdk_api, platforms, pricing, price, approved_permissions FROM hc_plugin_catalog WHERE visible=1`
	args := []any{}
	if strings.TrimSpace(buyerID) == "" {
		query += ` AND pricing='free'`
	}
	query += ` ORDER BY name`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var out []CatalogItem
	var scanErr error
	for rows.Next() {
		item, err := scanCatalog(rows)
		if err != nil {
			scanErr = err
			break
		}
		out = append(out, item)
	}
	if scanErr == nil {
		scanErr = rows.Err()
	}
	// Close before the owned lookups. One sqlite connection cannot serve the
	// next statement while this cursor is still open.
	closeErr := rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if buyerID != "" {
		for i := range out {
			owned, err := s.owned(ctx, out[i].ID, buyerID)
			if err != nil {
				return nil, err
			}
			out[i].Owned = owned
		}
	}
	if out == nil {
		out = []CatalogItem{}
	}
	return out, nil
}

// Get reads one catalog row without zip bytes.
func (s *Service) Get(ctx context.Context, id, buyerID string) (CatalogItem, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, name, display_name, description, version, sdk_api, platforms, pricing, price, approved_permissions FROM hc_plugin_catalog WHERE id=?`, id)
	item, err := scanCatalog(row)
	if err != nil {
		return CatalogItem{}, err
	}
	if buyerID != "" {
		item.Owned, _ = s.owned(ctx, item.ID, buyerID)
	}
	return item, nil
}

// AdminList returns every catalog row, including hidden ones, without zip bytes.
func (s *Service) AdminList(ctx context.Context) ([]AdminCatalogItem, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, display_name, description, version, sdk_api, platforms, pricing, price, approved_permissions,
		visible, source_url, trust_level, package_sha256, package_signature
		FROM hc_plugin_catalog ORDER BY updated_at DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminCatalogItem{}
	for rows.Next() {
		var item AdminCatalogItem
		var raw string
		var visible int
		if err := rows.Scan(&item.ID, &item.Name, &item.DisplayName, &item.Description, &item.Version, &item.SDKAPI, &item.Platforms, &item.Pricing, &item.Price, &raw,
			&visible, &item.SourceURL, &item.TrustLevel, &item.PackageSHA256, &item.PackageSignature); err != nil {
			return nil, err
		}
		item.ApprovedPermissions = decodePerms(raw)
		item.Visible = visible == 1
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SetVisibility hides or republishes one catalog row. Hidden rows are absent
// from the public list, purchase, and download.
func (s *Service) SetVisibility(ctx context.Context, id string, visible bool) error {
	if err := s.EnsureSchema(ctx); err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrCatalogNotFound
	}
	flag := 0
	if visible {
		flag = 1
	}
	res, err := s.db.ExecContext(ctx, `UPDATE hc_plugin_catalog SET visible=?, updated_at=? WHERE id=?`,
		flag, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrCatalogNotFound
	}
	return nil
}

func validatePluginSourceURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || strings.TrimSpace(parsed.Host) == "" {
		return errors.New("plugin catalog: source_url must be an https git URL")
	}
	return nil
}

// Purchase debits first, using a purchase id created before the debit.
// A failed insert refunds that same amount and does not write a skill-suite purchase.
func (s *Service) Purchase(ctx context.Context, userID, email, catalogID string) (PurchaseResult, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return PurchaseResult{}, err
	}
	userID = strings.TrimSpace(userID)
	catalogID = strings.TrimSpace(catalogID)
	if userID == "" || catalogID == "" {
		return PurchaseResult{}, errors.New("plugin purchase: user and catalog id are required")
	}
	var pricing, version string
	var price int64
	var visible int
	err := s.db.QueryRowContext(ctx, `SELECT pricing, price, version, visible FROM hc_plugin_catalog WHERE id=?`, catalogID).Scan(&pricing, &price, &version, &visible)
	if errors.Is(err, sql.ErrNoRows) || visible != 1 {
		return PurchaseResult{}, errors.New("plugin purchase: not found")
	}
	if err != nil {
		return PurchaseResult{}, err
	}
	if !paidPricing(pricing) {
		return PurchaseResult{}, errors.New("plugin purchase: free plugins are not purchased")
	}
	if price <= 0 {
		return PurchaseResult{}, errors.New("plugin purchase: price must be positive")
	}
	if owned, err := s.owned(ctx, catalogID, userID); err != nil {
		return PurchaseResult{}, err
	} else if owned {
		return PurchaseResult{PluginID: catalogID, AmountPaid: price, Version: version, AlreadyOwned: true}, nil
	}
	purchaseID := newID()
	if s.credits == nil {
		return PurchaseResult{}, errors.New("plugin purchase: credits unavailable")
	}
	if err := s.credits.Debit(ctx, userID, price, catalogID, purchaseID, "purchase plugin"); err != nil {
		return PurchaseResult{}, err
	}
	insertErr := s.insertPurchase(ctx, purchaseID, catalogID, userID, email, price, version)
	if insertErr != nil {
		refundErr := s.refund(ctx, userID, price, catalogID, purchaseID)
		if refundErr != nil {
			return PurchaseResult{}, fmt.Errorf("%w (refund: %v)", insertErr, refundErr)
		}
		return PurchaseResult{}, insertErr
	}
	return PurchaseResult{PurchaseID: purchaseID, PluginID: catalogID, AmountPaid: price, Version: version}, nil
}

func (s *Service) insertPurchase(ctx context.Context, id, catalogID, userID, email string, amount int64, version string) error {
	if testInsertPurchase != nil {
		return testInsertPurchase(ctx, id)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `INSERT INTO hc_plugin_purchases (id, plugin_id, buyer_id, buyer_email, amount_paid, version, status, created_at) VALUES (?, ?, ?, ?, ?, ?, 'active', ?)`,
		id, catalogID, userID, email, amount, version, now)
	return err
}

func (s *Service) refund(ctx context.Context, userID string, amount int64, catalogID, purchaseID string) error {
	// Debit reduced sm_users.credits, the spendable balance GetBalance reads.
	// Credit records a settled earning and leaves that column unchanged, so a
	// failed insert is reversed here: the same amount goes back onto credits,
	// and the ledger row's balance is that restored spendable amount.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var spendable int64
	if err := tx.QueryRowContext(ctx, `SELECT credits FROM sm_users WHERE id = ?`, userID).Scan(&spendable); err != nil {
		return err
	}
	spendable += amount
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE sm_users SET credits = ?, updated_at = ? WHERE id = ?`, spendable, now, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sm_credits_transactions (id, user_id, type, amount, balance, skill_id, purchase_id, description, created_at) VALUES (?, ?, 'refund', ?, ?, ?, ?, ?, ?)`,
		newID(), userID, amount, spendable, catalogID, purchaseID, "rollback failed plugin purchase", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) ListSubmissions(ctx context.Context) ([]Submission, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, catalog_id, name, version, submitter_user_id, package_sha256, package_signature, declared_permissions, status, review_note FROM hc_plugin_submissions ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Submission
	for rows.Next() {
		sub, err := scanSubmission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	if out == nil {
		out = []Submission{}
	}
	return out, rows.Err()
}

func (s *Service) CatalogZip(ctx context.Context, id string) ([]byte, error) {
	var zip []byte
	err := s.db.QueryRowContext(ctx, `SELECT package_zip FROM hc_plugin_catalog WHERE id=?`, id).Scan(&zip)
	return zip, err
}

// PackageDownload is the signed zip a signed-in caller may unpack.
// The list API never returns these bytes.
type PackageDownload struct {
	Zip                 []byte
	SHA256              string
	Signature           string
	ApprovedPermissions string
}

// ErrPluginDownloadDenied is a missing, hidden, anonymous, or unowned package.
var ErrPluginDownloadDenied = errors.New("plugin download denied")

// Download returns zip bytes for a visible free row or an active purchase.
// An empty buyer is denied even when the row is free. The caller must already
// have validated the skill-market session.
func (s *Service) Download(ctx context.Context, buyerID, id string) (PackageDownload, error) {
	if err := s.EnsureSchema(ctx); err != nil {
		return PackageDownload{}, err
	}
	if strings.TrimSpace(buyerID) == "" || strings.TrimSpace(id) == "" {
		return PackageDownload{}, ErrPluginDownloadDenied
	}
	var pricing, sum, signature, approved string
	var visible int
	var zip []byte
	err := s.db.QueryRowContext(ctx, `SELECT pricing, visible, package_sha256, package_signature, approved_permissions, package_zip FROM hc_plugin_catalog WHERE id=?`, id).
		Scan(&pricing, &visible, &sum, &signature, &approved, &zip)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && visible != 1) {
		return PackageDownload{}, ErrPluginDownloadDenied
	}
	if err != nil {
		return PackageDownload{}, err
	}
	if normalizePricing(pricing) != "free" {
		ok, ownErr := s.owned(ctx, id, buyerID)
		if ownErr != nil {
			return PackageDownload{}, ownErr
		}
		if !ok {
			return PackageDownload{}, ErrPluginDownloadDenied
		}
	}
	return PackageDownload{Zip: zip, SHA256: sum, Signature: signature, ApprovedPermissions: approved}, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanCatalog(row rowScanner) (CatalogItem, error) {
	var item CatalogItem
	var raw string
	if err := row.Scan(&item.ID, &item.Name, &item.DisplayName, &item.Description, &item.Version, &item.SDKAPI, &item.Platforms, &item.Pricing, &item.Price, &raw); err != nil {
		return CatalogItem{}, err
	}
	item.ApprovedPermissions = decodePerms(raw)
	return item, nil
}

func scanSubmission(row rowScanner) (Submission, error) {
	var sub Submission
	var raw string
	if err := row.Scan(&sub.ID, &sub.CatalogID, &sub.Name, &sub.Version, &sub.SubmitterUserID, &sub.PackageSHA256, &sub.PackageSignature, &raw, &sub.Status, &sub.ReviewNote); err != nil {
		return Submission{}, err
	}
	sub.DeclaredPermissions = decodePerms(raw)
	return sub, nil
}

func (s *Service) submission(ctx context.Context, id string) (Submission, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, catalog_id, name, version, submitter_user_id, package_sha256, package_signature, declared_permissions, status, review_note FROM hc_plugin_submissions WHERE id=?`, id)
	return scanSubmission(row)
}

func (s *Service) submissionZip(ctx context.Context, id string) (Submission, []byte, error) {
	var sub Submission
	var raw string
	var zip []byte
	err := s.db.QueryRowContext(ctx, `SELECT id, catalog_id, name, version, submitter_user_id, package_sha256, package_signature, declared_permissions, status, review_note, package_zip FROM hc_plugin_submissions WHERE id=?`, id).
		Scan(&sub.ID, &sub.CatalogID, &sub.Name, &sub.Version, &sub.SubmitterUserID, &sub.PackageSHA256, &sub.PackageSignature, &raw, &sub.Status, &sub.ReviewNote, &zip)
	if err != nil {
		return Submission{}, nil, err
	}
	sub.DeclaredPermissions = decodePerms(raw)
	return sub, zip, nil
}

func (s *Service) catalogIDByName(ctx context.Context, name string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM hc_plugin_catalog WHERE name=? ORDER BY updated_at DESC LIMIT 1`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *Service) approvedByID(ctx context.Context, id string) ([]string, error) {
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT approved_permissions FROM hc_plugin_catalog WHERE id=?`, id).Scan(&raw); err != nil {
		return nil, err
	}
	return decodePerms(raw), nil
}

func (s *Service) owned(ctx context.Context, catalogID, buyerID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM hc_plugin_purchases WHERE plugin_id=? AND buyer_id=? AND status='active'`, catalogID, buyerID).Scan(&n)
	return n > 0, err
}

func normalizeAdvanced(names []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !isAdvanced(name) {
			return nil, fmt.Errorf("plugin permission: %s is not an advanced permission", name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func isAdvanced(name string) bool {
	for _, allowed := range advancedPermissionNames {
		if name == allowed {
			return true
		}
	}
	return false
}

func subset(got, allowed []string) bool {
	have := map[string]bool{}
	for _, name := range allowed {
		have[name] = true
	}
	for _, name := range got {
		if !have[name] {
			return false
		}
	}
	return true
}

func intersection(left, right []string) []string {
	have := map[string]bool{}
	for _, name := range right {
		have[name] = true
	}
	var out []string
	for _, name := range left {
		if have[name] {
			out = append(out, name)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func decodePerms(raw string) []string {
	var names []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &names); err != nil || names == nil {
		return []string{}
	}
	return names
}

func paidPricing(pricing string) bool {
	switch normalizePricing(pricing) {
	case "paid", "subscription", "freemium":
		return true
	default:
		return false
	}
}

func normalizePricing(pricing string) string {
	return strings.ToLower(strings.TrimSpace(pricing))
}

func validatePricing(pricing string, price int64) error {
	switch normalizePricing(pricing) {
	case "free":
		return nil
	case "paid", "subscription", "freemium":
		if price <= 0 {
			return errors.New("plugin catalog: paid pricing requires price > 0")
		}
		return nil
	default:
		return errors.New("plugin catalog: pricing must be free, paid, subscription, or freemium")
	}
}

func fillHash(given string, zip []byte) string {
	given = strings.TrimSpace(given)
	if given != "" {
		return given
	}
	sum := sha256.Sum256(zip)
	return hex.EncodeToString(sum[:])
}

func first(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}

func newID() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS hc_plugin_catalog (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		display_name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		source_url TEXT NOT NULL DEFAULT '',
		version TEXT NOT NULL DEFAULT '',
		sdk_api TEXT NOT NULL DEFAULT 'v1',
		platforms TEXT NOT NULL DEFAULT '',
		visible INTEGER NOT NULL DEFAULT 1,
		trust_level TEXT NOT NULL DEFAULT 'community',
		pricing TEXT NOT NULL DEFAULT 'free',
		price INTEGER NOT NULL DEFAULT 0,
		package_sha256 TEXT NOT NULL DEFAULT '',
		package_signature TEXT NOT NULL DEFAULT '',
		package_zip BLOB,
		approved_permissions TEXT NOT NULL DEFAULT '[]',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS hc_plugin_submissions (
		id TEXT PRIMARY KEY,
		catalog_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		version TEXT NOT NULL DEFAULT '',
		submitter_user_id TEXT NOT NULL DEFAULT '',
		package_sha256 TEXT NOT NULL DEFAULT '',
		package_signature TEXT NOT NULL DEFAULT '',
		package_zip BLOB,
		declared_permissions TEXT NOT NULL DEFAULT '[]',
		status TEXT NOT NULL DEFAULT 'pending',
		review_note TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);`,
	`CREATE TABLE IF NOT EXISTS hc_plugin_purchases (
		id TEXT PRIMARY KEY,
		plugin_id TEXT NOT NULL,
		buyer_id TEXT NOT NULL,
		buyer_email TEXT NOT NULL,
		amount_paid INTEGER NOT NULL,
		version TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'active',
		created_at TEXT NOT NULL
	);`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_hc_plugin_purchase_active ON hc_plugin_purchases(plugin_id, buyer_id) WHERE status = 'active';`,
}
