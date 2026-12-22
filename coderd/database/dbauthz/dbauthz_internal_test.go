package dbauthz

import (
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/rbac"
)

// TestQuerierForTxSetsEveryField fails when a querier field is added without
// forTx deciding whether transactions share or reset it.
func TestQuerierForTxSetsEveryField(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	parent := &querier{
		db:                     dbmock.NewMockStore(ctrl),
		auth:                   rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
		log:                    slogtest.Make(t, nil),
		acs:                    &atomic.Pointer[AccessControlStore]{},
		txChatIdentities:       newChatIdentityCache(),
		readOnlyRepeatableRead: true,
	}
	got := reflect.ValueOf(parent.forTx(dbmock.NewMockStore(ctrl), nil)).Elem()
	for i := range got.NumField() {
		require.False(t, got.Field(i).IsZero(),
			"querier.%s is zero after forTx; set it in forTx and in this test's parent",
			got.Type().Field(i).Name)
	}
}
