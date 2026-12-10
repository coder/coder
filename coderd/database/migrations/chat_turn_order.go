package migrations

import (
	"context"
	"database/sql"
	"database/sql/driver"

	"golang.org/x/xerrors"
)

func chatTurnOrderPending(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (bool, error) {
	var pending bool
	err := q.QueryRowContext(ctx, `SELECT to_regclass('migration_000656_pending') IS NOT NULL`).Scan(&pending)
	return pending, err
}

// finishChatTurnOrder runs only after the schema transaction has committed.
// The marker survives crashes, including a crash after the version was saved.
func finishChatTurnOrder(db *sql.DB) error {
	ctx := context.Background()
	pending, err := chatTurnOrderPending(ctx, db)
	if err != nil || !pending {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Use the schema migrator's advisory lock on a dedicated session: concurrent
	// replicas and down migrations must not race the separately committed steps.
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, lockID); err != nil {
		return err
	}
	defer func() {
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, lockID); err != nil {
			// Never return a possibly locked session to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	pending, err = chatTurnOrderPending(ctx, conn)
	if err != nil || !pending {
		return err
	}

	// Walk the primary key once. Recheck the sentinel on the UPDATE as well:
	// a turn started after batch selection must keep its real timestamp.
	var cursor sql.NullString
	for {
		var next sql.NullString
		err := conn.QueryRowContext(ctx, `
   WITH batch AS MATERIALIZED (
    SELECT id FROM chats
    WHERE ($1::uuid IS NULL OR id > $1) AND turn_started_at = '0001-01-01 00:00:00+00'
    ORDER BY id LIMIT 500
   ), updated AS (
    UPDATE chats c SET turn_started_at = COALESCE((
     SELECT MAX(cm.created_at) FROM chat_messages cm
     WHERE cm.chat_id = c.id AND cm.role = 'user' AND NOT cm.deleted
    ), c.created_at)
    FROM batch WHERE c.id = batch.id AND c.turn_started_at = '0001-01-01 00:00:00+00'
   ) SELECT (SELECT id FROM batch ORDER BY id DESC LIMIT 1)`, cursor).Scan(&next)
		if err != nil {
			return xerrors.Errorf("backfill chat turn order: %w", err)
		}
		if !next.Valid {
			break
		}
		cursor = next
	}
	// An interrupted CREATE INDEX CONCURRENTLY can leave an invalid index;
	// IF NOT EXISTS alone would silently accept it on the next attempt.
	var valid sql.NullBool
	if err := conn.QueryRowContext(ctx, `SELECT (SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass('idx_chats_owner_root_turn_order'))`).Scan(&valid); err != nil {
		return err
	}
	if valid.Valid && !valid.Bool {
		if _, err := conn.ExecContext(ctx, `DROP INDEX CONCURRENTLY idx_chats_owner_root_turn_order`); err != nil {
			return err
		}
	}
	if !valid.Bool {
		if _, err := conn.ExecContext(ctx, `CREATE INDEX CONCURRENTLY idx_chats_owner_root_turn_order ON chats (
   owner_id, archived, (CASE WHEN pin_order > 0 THEN 1 ELSE 0 END) DESC,
   (-pin_order) DESC, turn_started_at DESC, id DESC
  ) WHERE parent_chat_id IS NULL`); err != nil {
			return xerrors.Errorf("build chat turn order index: %w", err)
		}
	}
	_, err = conn.ExecContext(ctx, `DROP TABLE migration_000656_pending`)
	return err
}
