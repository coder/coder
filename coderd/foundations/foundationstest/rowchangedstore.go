package foundationstest

import (
	"context"
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
)

// RowChangedStore is a store that changes the row of a foundation once, from
// outside any transaction, right before the first share lock on it after Arm.
// A start in a repeatable read transaction then finds the row changed.
type RowChangedStore struct {
	database.Store
	// outer is the store outside any transaction.
	outer database.Store
	// armed is shared by the copies that InTx makes.
	armed *atomic.Bool
}

// NewRowChangedStore returns a RowChangedStore over db.
func NewRowChangedStore(db database.Store) *RowChangedStore {
	return &RowChangedStore{Store: db, outer: db, armed: &atomic.Bool{}}
}

// Arm makes the next share lock on a foundation's row change the row first.
func (s *RowChangedStore) Arm() {
	s.armed.Store(true)
}

// Armed reports whether no share lock changed the row since Arm.
func (s *RowChangedStore) Armed() bool {
	return s.armed.Load()
}

func (s *RowChangedStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&RowChangedStore{Store: tx, outer: s.outer, armed: s.armed})
	}, opts)
}

func (s *RowChangedStore) GetFoundationByIDForShare(ctx context.Context, id uuid.UUID) (database.Foundation, error) {
	if s.armed.CompareAndSwap(true, false) {
		_, err := s.outer.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
			ID:                           id,
			PreventDestroyWithWorkspaces: false,
			UpdatedAt:                    dbtime.Now(),
		})
		if err != nil {
			return database.Foundation{}, err
		}
	}
	return s.Store.GetFoundationByIDForShare(ctx, id)
}
