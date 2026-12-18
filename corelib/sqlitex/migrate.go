package sqlitex

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Migration is one schema version. Provide Statements (executed in order) or
// Up (custom Go migration); both run inside one immediate transaction.
type Migration struct {
	Version    int
	Name       string
	Statements []string
	Up         func(ctx context.Context, tx *sql.Tx) error
}

const defaultMigrationTable = "sqlitex_schema_migrations"

// RunMigrations applies every migration whose version is not recorded yet,
// in ascending version order, each in its own WithImmediateTx. It returns
// nil when all migrations are already applied. The table name is validated
// as a SQL identifier.
func RunMigrations(ctx context.Context, db *sql.DB, table string, migrations []Migration) error {
	if db == nil {
		return fmt.Errorf("sqlitex: nil database")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	table = strings.TrimSpace(table)
	if table == "" {
		table = defaultMigrationTable
	}
	if !validSQLIdentifier(table) {
		return fmt.Errorf("sqlitex: invalid migration table %q", table)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+table+` (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("sqlitex: create migration table: %w", err)
	}
	ordered := make([]Migration, 0, len(migrations))
	seen := map[int]bool{}
	for _, m := range migrations {
		if m.Version <= 0 {
			return fmt.Errorf("sqlitex: migration version must be positive: %q", m.Name)
		}
		if seen[m.Version] {
			return fmt.Errorf("sqlitex: duplicate migration version %d", m.Version)
		}
		seen[m.Version] = true
		ordered = append(ordered, m)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Version < ordered[j].Version })
	for _, m := range ordered {
		var exists int
		err := db.QueryRowContext(ctx, "SELECT COUNT(1) FROM "+table+" WHERE version = ?", m.Version).Scan(&exists)
		if err != nil {
			return fmt.Errorf("sqlitex: check migration %d: %w", m.Version, err)
		}
		if exists > 0 {
			continue
		}
		migration := m
		err = WithImmediateTx(ctx, db, func(tx *sql.Tx) error {
			for _, stmt := range migration.Statements {
				if strings.TrimSpace(stmt) == "" {
					continue
				}
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("migration %d (%s): %w", migration.Version, migration.Name, err)
				}
			}
			if migration.Up != nil {
				if err := migration.Up(ctx, tx); err != nil {
					return fmt.Errorf("migration %d (%s): %w", migration.Version, migration.Name, err)
				}
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO "+table+" (version, name, applied_at) VALUES (?, ?, ?)",
				migration.Version, migration.Name, time.Now().UTC().Format(time.RFC3339Nano))
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func validSQLIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b == '_' || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9' && i > 0) {
			continue
		}
		return false
	}
	return true
}
