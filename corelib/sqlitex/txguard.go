package sqlitex

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
)

// txResetConn records a SQLite transaction that database/sql did not finish.
//
// Raw BEGIN/COMMIT on a pooled *sql.Conn never becomes a driver.Tx, and
// modernc.org/sqlite ResetSession only rejects an interrupted connection.
// The write pool has one connection, so the next BeginTx then fails with
// "cannot start a transaction within a transaction". openTx is set when a
// transaction starts and cleared only when COMMIT or ROLLBACK succeeds, so
// a clean checkout does not pay for a ROLLBACK.
type txResetConn struct {
	driver.Conn
	openTx bool
}

var (
	_ driver.Conn               = (*txResetConn)(nil)
	_ driver.ConnBeginTx        = (*txResetConn)(nil)
	_ driver.ConnPrepareContext = (*txResetConn)(nil)
	_ driver.ExecerContext      = (*txResetConn)(nil)
	_ driver.QueryerContext     = (*txResetConn)(nil)
	_ driver.SessionResetter    = (*txResetConn)(nil)
	_ driver.Validator          = (*txResetConn)(nil)
	_ driver.Pinger             = (*txResetConn)(nil)
)

func (c *txResetConn) ResetSession(ctx context.Context) error {
	if rs, ok := c.Conn.(driver.SessionResetter); ok {
		if err := rs.ResetSession(ctx); err != nil {
			return err
		}
	}
	if !c.openTx {
		return nil
	}
	return c.rollbackAbandoned()
}

func (c *txResetConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *txResetConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *txResetConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.beginDriverTx(ctx, opts)
	if err == nil {
		c.openTx = true
		return &trackedTx{Tx: tx, conn: c}, nil
	}
	// openTx means the caller is inside a transaction this wrapper started.
	// Leave that work in place. Otherwise a failed BEGIN can still have
	// opened a transaction, or an older untracked one can still be active.
	// End it before the connection returns to the pool. Retry only when the
	// failure was the nested-transaction error the caller can survive.
	if c.openTx {
		return nil, err
	}
	if rbErr := c.rollbackAbandoned(); rbErr != nil {
		return nil, rbErr
	}
	if !sqliteErrNestedTx(err) {
		return nil, err
	}
	tx, err = c.beginDriverTx(ctx, opts)
	if err == nil {
		c.openTx = true
		return &trackedTx{Tx: tx, conn: c}, nil
	}
	// The retry can open a transaction and still fail. End it before the
	// connection is reused.
	return nil, c.releaseFailedBegin(err)
}

func (c *txResetConn) beginDriverTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	return c.Conn.Begin()
}

func (c *txResetConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return p.PrepareContext(ctx, query)
	}
	return c.Conn.Prepare(query)
}

func (c *txResetConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	execer, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	res, err := execer.ExecContext(ctx, query, args)
	// openTx means this BEGIN is nested inside a transaction the caller
	// still holds. Return that error and keep their rows. An untracked
	// failure can leave SQLite inside a transaction anyway: roll it back
	// before the connection is reused, and retry only the nested-transaction
	// case the caller can still complete.
	if err != nil && !c.openTx && sqliteTxKindOf(query) == sqliteTxBegin {
		if rbErr := c.rollbackAbandoned(); rbErr != nil {
			return nil, rbErr
		}
		if sqliteErrNestedTx(err) {
			res, err = execer.ExecContext(ctx, query, args)
			if err != nil {
				// A retried script can get past BEGIN and then fail. That
				// BEGIN has already opened a new transaction.
				return nil, c.releaseFailedBegin(err)
			}
		}
	}
	c.noteSQLTx(query, err)
	return res, err
}

func (c *txResetConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	queryer, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := queryer.QueryContext(ctx, query, args)
	if err != nil && sqliteTxKindOf(query) == sqliteTxBegin {
		if rbErr := c.endUntrackedBegin(err); rbErr != nil {
			return nil, rbErr
		}
	}
	c.noteSQLTx(query, err)
	return rows, err
}

func (c *txResetConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return driver.ErrSkip
}

func (c *txResetConn) noteSQLTx(query string, err error) {
	if err != nil {
		return
	}
	switch sqliteTxKindOf(query) {
	case sqliteTxBegin:
		c.openTx = true
	case sqliteTxEnd:
		c.openTx = false
	}
}

// trackedTx clears openTx only when the driver actually finished the
// transaction. A failed ROLLBACK leaves SQLite inside it; ResetSession then
// tries again. modernc's Commit already attempts that rollback, and a
// leftover flag costs one extra ROLLBACK on the next checkout.
type trackedTx struct {
	driver.Tx
	conn *txResetConn
}

func (t *trackedTx) Commit() error {
	err := t.Tx.Commit()
	if err == nil {
		t.conn.openTx = false
	}
	return err
}

func (t *trackedTx) Rollback() error {
	err := t.Tx.Rollback()
	if err == nil {
		t.conn.openTx = false
	}
	return err
}

type sqliteTxKind int

const (
	sqliteTxNone sqliteTxKind = iota
	sqliteTxBegin
	sqliteTxEnd
)

func sqliteTxKindOf(query string) sqliteTxKind {
	if startsWithSQLKeyword(query, "begin") {
		return sqliteTxBegin
	}
	if startsWithSQLKeyword(query, "commit") || startsWithSQLKeyword(query, "rollback") || startsWithSQLKeyword(query, "end") {
		return sqliteTxEnd
	}
	return sqliteTxNone
}

func startsWithSQLKeyword(query, word string) bool {
	i := 0
	for i < len(query) {
		switch query[i] {
		case ' ', '\n', '\t', '\r', '\f', '\v':
			i++
			continue
		}
		break
	}
	if len(query)-i < len(word) || !strings.EqualFold(query[i:i+len(word)], word) {
		return false
	}
	end := i + len(word)
	return end == len(query) || !isSQLIdent(query[end])
}

func isSQLIdent(b byte) bool {
	return b == '_' || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// releaseFailedBegin rolls back a transaction left by a BEGIN attempt that
// returned an error. A nested-transaction error after that rollback means
// the connection still cannot be reused.
func (c *txResetConn) releaseFailedBegin(err error) error {
	if err == nil {
		return nil
	}
	if rbErr := c.rollbackAbandoned(); rbErr != nil {
		return rbErr
	}
	if sqliteErrNestedTx(err) {
		return driver.ErrBadConn
	}
	return err
}

// endUntrackedBegin rolls back after a BEGIN that returned an error when
// this wrapper does not have the transaction marked open. modernc can leave
// the connection inside a transaction in that case: a script's BEGIN runs,
// then a later statement fails, or a canceled context replaces a successful
// BEGIN with ctx.Err(). The caller's error is preserved.
func (c *txResetConn) endUntrackedBegin(err error) error {
	if err == nil || c.openTx {
		return nil
	}
	return c.rollbackAbandoned()
}

// rollbackAbandoned ends a leftover SQLite transaction and clears openTx.
// The connection stays in the pool. driver.ErrBadConn means the rollback
// itself failed and database/sql must discard the connection.
func (c *txResetConn) rollbackAbandoned() error {
	if err := rollbackLeftoverSQLiteTx(c.Conn); err != nil {
		return driver.ErrBadConn
	}
	c.openTx = false
	return nil
}

// rollbackLeftoverSQLiteTx ends a transaction that was opened outside
// database/sql. ROLLBACK outside a transaction is an error and leaves
// autocommit on; any other failure means the connection cannot be reused.
func rollbackLeftoverSQLiteTx(conn driver.Conn) error {
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		return nil
	}
	_, err := execer.ExecContext(context.Background(), "ROLLBACK", nil)
	if err == nil || sqliteErrNoTransaction(err) {
		return nil
	}
	return err
}

func sqliteErrNoTransaction(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no transaction is active")
}

func sqliteErrNestedTx(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "cannot start a transaction within a transaction")
}

// rollbackRawTx ends a BEGIN issued on a pooled *sql.Conn. The caller's
// context is often already canceled, and ExecContext then returns before
// SQLite sees the statement. This pool has one write connection, so a
// skipped rollback makes the next BeginTx fail.
func rollbackRawTx(conn interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}) {
	_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
}
