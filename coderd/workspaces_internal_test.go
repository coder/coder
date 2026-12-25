package coderd

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/sync/semaphore"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
)

func TestWorkspaceCreateTxCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		db := dbmock.NewMockStore(gomock.NewController(t))
		api := &API{Options: &Options{Database: db}, workspaceCreateSlots: semaphore.NewWeighted(1)}
		db.EXPECT().InTx(gomock.Any(), nil).DoAndReturn(func(fn func(database.Store) error, _ *database.TxOptions) error {
			return fn(db)
		}).Times(2)
		started, release := make(chan struct{}), make(chan struct{})
		first := make(chan error, 1)
		go func() {
			first <- api.workspaceCreateTx(t.Context(), func(database.Store) error {
				close(started)
				<-release
				return context.Canceled
			})
		}()
		<-started
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		second := make(chan error, 1)
		noop := func(database.Store) error { return nil }
		go func() { second <- api.workspaceCreateTx(ctx, noop) }()
		synctest.Wait()
		cancel()
		err := <-second
		close(release)
		require.ErrorIs(t, <-first, context.Canceled)
		require.ErrorIs(t, err, context.Canceled)
		require.NoError(t, api.workspaceCreateTx(t.Context(), noop))
	})
}

func TestNormalizeUsageAppName(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		appName string
		want    string
	}{
		{"Empty", "", ""},
		{"Whitespace", "   \t\n ", ""},
		{"NullBytes", "\x00\x00", ""},
		// Control characters carry no name, so they must read as an absent
		// app name rather than a session under the unknown family.
		{"ControlOnly", "\x1b\x07\x01", ""},
		{"ControlAndWhitespace", " \x1b \x07\t", ""},
		{"EscapeSequenceKeepsPrintableText", "\x1b[31m", "[31m"},
		{"Normalized", "Some-Future-IDE", "some_future_ide"},
		{"ControlStripped", "cur\x1bsor", "cursor"},
		{"LongWhitespace", strings.Repeat(" ", 300), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, normalizeUsageAppName(tc.appName))
		})
	}
}
