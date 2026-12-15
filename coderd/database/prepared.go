package database

import (
	"context"
	"database/sql"
	"sync/atomic"
)

// WithPreparedAuthReads reuses statements for frequent authenticated requests
// in test databases. The statements live as long as the test's connection pool.
func WithPreparedAuthReads() func(*sqlQuerier) {
	return func(q *sqlQuerier) {
		// InTx installs its own DBTX, so it never uses pool statements.
		q.db = &preparedAuthReads{
			DBTX: q.db,
			statements: map[string]*atomic.Pointer[sql.Stmt]{
				getAPIKeyByID:                 {},
				getAuthorizationUserRoles:     {},
				customRoles:                   {},
				getUserByID:                   {},
				getOrganizationIDsByMemberIDs: {},
			},
		}
	}
}

type preparedAuthReads struct {
	DBTX
	statements map[string]*atomic.Pointer[sql.Stmt]
}

func (db *preparedAuthReads) statement(ctx context.Context, query string) *sql.Stmt {
	slot := db.statements[query]
	if slot == nil {
		return nil
	}
	if stmt := slot.Load(); stmt != nil {
		return stmt
	}

	// Never wait on another request's context. If preparation fails, use
	// the original query path (including Scan's deferred errors) this time.
	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil
	}
	if !slot.CompareAndSwap(nil, stmt) {
		_ = stmt.Close()
		return slot.Load()
	}
	return stmt
}

func (db *preparedAuthReads) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if stmt := db.statement(ctx, query); stmt != nil {
		return stmt.QueryRowContext(ctx, args...)
	}
	return db.DBTX.QueryRowContext(ctx, query, args...)
}

func (db *preparedAuthReads) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if stmt := db.statement(ctx, query); stmt != nil {
		return stmt.QueryContext(ctx, args...)
	}
	return db.DBTX.QueryContext(ctx, query, args...)
}
