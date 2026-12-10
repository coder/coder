package chatd_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	osschatd "github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/codersdk"
	entchatd "github.com/coder/coder/v2/enterprise/coderd/x/chatd"
	"github.com/coder/websocket"
)

func TestStreamPartsDialer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status int
		want   bool
	}{
		{http.StatusUnauthorized, true},
		{http.StatusForbidden, true},
		{http.StatusInternalServerError, false},
		{http.StatusBadGateway, false},
		{0, false},
	} {
		require.Equal(t, tc.want, (&entchatd.RelayDialError{HTTPStatus: tc.status, Err: context.Canceled}).IsUnrecoverable())
	}

	chatID, workerID, replicaID := uuid.New(), uuid.New(), uuid.New()
	received := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v2/chats/"+chatID.String()+"/stream/parts", r.URL.Path)
		require.Empty(t, r.URL.RawQuery)
		received <- r.Header.Clone()
		conn, err := websocket.Accept(rw, r, nil)
		require.NoError(t, err)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(srv.Close)

	dialer := entchatd.NewStreamPartsDialer(entchatd.StreamPartsDialerConfig{
		ResolveReplicaAddress: func(_ context.Context, got uuid.UUID) (string, bool) {
			require.Equal(t, workerID, got)
			return srv.URL, true
		},
		ReplicaHTTPClient: srv.Client(),
		ReplicaIDFn:       func() uuid.UUID { return replicaID },
	})
	sess, err := dialer(context.Background(), osschatd.StreamPartsDialInput{
		ChatID: chatID, WorkerID: workerID,
		RequestHeader: http.Header{codersdk.SessionTokenHeader: {"session-token"}},
	})
	require.NoError(t, err)
	require.NoError(t, sess.Close())
	hdr := <-received
	require.Equal(t, "session-token", hdr.Get(codersdk.SessionTokenHeader))
	require.Equal(t, replicaID.String(), hdr.Get(entchatd.RelaySourceHeader))

	errSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		http.Error(rw, "nope", http.StatusUnauthorized)
	}))
	t.Cleanup(errSrv.Close)
	errDialer := entchatd.NewStreamPartsDialer(entchatd.StreamPartsDialerConfig{
		ResolveReplicaAddress: func(context.Context, uuid.UUID) (string, bool) { return errSrv.URL, true },
		ReplicaHTTPClient:     errSrv.Client(),
		ReplicaIDFn:           uuid.New,
	})
	sess, err = errDialer(context.Background(), osschatd.StreamPartsDialInput{ChatID: chatID, WorkerID: workerID})
	require.Nil(t, sess)
	var dialErr *entchatd.RelayDialError
	require.ErrorAs(t, err, &dialErr)
	require.Equal(t, http.StatusUnauthorized, dialErr.HTTPStatus)
	require.True(t, dialErr.IsUnrecoverable())
}
