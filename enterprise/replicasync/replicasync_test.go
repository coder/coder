package replicasync_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/nats"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/replicasync"
	"github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

func TestReplica(t *testing.T) {
	t.Parallel()
	t.Run("CreateOnNew", func(t *testing.T) {
		// This ensures that a new replica is created on New.
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		closeChan := make(chan struct{}, 1)
		cancel, err := pubsub.Subscribe(replicasync.PubsubEvent, func(ctx context.Context, message []byte) {
			select {
			case closeChan <- struct{}{}:
			default:
			}
		})
		require.NoError(t, err)
		defer cancel()
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, nil)
		require.NoError(t, err)
		<-closeChan
		_ = server.Close()
		require.NoError(t, err)
	})
	t.Run("ConnectsToPeerReplica", func(t *testing.T) {
		// Ensures that the replica reports a successful status for
		// accessing all of its peers.
		t.Parallel()
		dh := &derpyHandler{}
		defer dh.requireOnlyDERPPaths(t)
		srv := httptest.NewServer(dh)
		defer srv.Close()
		db, pubsub := dbtestutil.NewDB(t)
		peer, err := db.InsertReplica(context.Background(), database.InsertReplicaParams{
			ID:           uuid.New(),
			CreatedAt:    dbtime.Now(),
			StartedAt:    dbtime.Now(),
			UpdatedAt:    dbtime.Now(),
			Hostname:     "something",
			RelayAddress: srv.URL,
			Primary:      true,
		})
		require.NoError(t, err)
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress: "http://169.254.169.254",
		})
		require.NoError(t, err)
		defer server.Close()

		require.Len(t, server.DERPReplicasThisRegion(), 1)
		require.Equal(t, peer.ID, server.DERPReplicasThisRegion()[0].ID)
		require.Empty(t, server.Self().Error)
		_ = server.Close()
	})
	t.Run("ConnectsToPeerReplicaTLS", func(t *testing.T) {
		// Ensures that the replica reports a successful status for
		// accessing all of its peers.
		t.Parallel()
		rawCert := testutil.GenerateTLSCertificate(t, "hello.org")
		certificate, err := x509.ParseCertificate(rawCert.Certificate[0])
		require.NoError(t, err)
		pool := x509.NewCertPool()
		pool.AddCert(certificate)
		// nolint:gosec
		tlsConfig := &tls.Config{
			Certificates: []tls.Certificate{rawCert},
			ServerName:   "hello.org",
			RootCAs:      pool,
		}
		dh := &derpyHandler{}
		defer dh.requireOnlyDERPPaths(t)
		srv := httptest.NewUnstartedServer(dh)
		srv.TLS = tlsConfig
		srv.StartTLS()
		defer srv.Close()
		db, pubsub := dbtestutil.NewDB(t)
		peer, err := db.InsertReplica(context.Background(), database.InsertReplicaParams{
			ID:           uuid.New(),
			CreatedAt:    dbtime.Now(),
			StartedAt:    dbtime.Now(),
			UpdatedAt:    dbtime.Now(),
			Hostname:     "something",
			RelayAddress: srv.URL,
			Primary:      true,
		})
		require.NoError(t, err)
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress: "http://169.254.169.254",
			TLSConfig:    tlsConfig,
		})
		require.NoError(t, err)
		defer server.Close()

		require.Len(t, server.DERPReplicasThisRegion(), 1)
		require.Equal(t, peer.ID, server.DERPReplicasThisRegion()[0].ID)
		require.Empty(t, server.Self().Error)
		_ = server.Close()
	})
	t.Run("ConnectsToFakePeerWithError", func(t *testing.T) {
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		peer, err := db.InsertReplica(context.Background(), database.InsertReplicaParams{
			ID:        uuid.New(),
			CreatedAt: dbtime.Now().Add(time.Minute),
			StartedAt: dbtime.Now().Add(time.Minute),
			UpdatedAt: dbtime.Now().Add(time.Minute),
			Hostname:  "something",
			// Fake address to dial!
			RelayAddress: "http://127.0.0.1:1",
			Primary:      true,
		})
		require.NoError(t, err)
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			PeerTimeout:  1 * time.Millisecond,
			RelayAddress: "http://127.0.0.1:1",
		})
		require.NoError(t, err)
		defer server.Close()

		require.Len(t, server.DERPReplicasThisRegion(), 1)
		require.Equal(t, peer.ID, server.DERPReplicasThisRegion()[0].ID)
		require.NotEmpty(t, server.Self().Error)
		require.Contains(t, server.Self().Error, "Failed to dial peers")
		_ = server.Close()
	})
	t.Run("RefreshOnPublish", func(t *testing.T) {
		// Refresh when a new replica appears!
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, nil)
		require.NoError(t, err)
		defer server.Close()
		dh := &derpyHandler{}
		defer dh.requireOnlyDERPPaths(t)
		srv := httptest.NewServer(dh)
		defer srv.Close()
		peer, err := db.InsertReplica(ctx, database.InsertReplicaParams{
			ID:           uuid.New(),
			RelayAddress: srv.URL,
			UpdatedAt:    dbtime.Now(),
			Primary:      true,
		})
		require.NoError(t, err)
		// Publish multiple times to ensure it can handle that case.
		err = pubsub.Publish(replicasync.PubsubEvent, []byte(peer.ID.String()))
		require.NoError(t, err)
		err = pubsub.Publish(replicasync.PubsubEvent, []byte(peer.ID.String()))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return len(server.DERPReplicasThisRegion()) == 1
		}, testutil.WaitShort, testutil.IntervalFast)
		_ = server.Close()
	})
	t.Run("DeletesOld", func(t *testing.T) {
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		_, err := db.InsertReplica(context.Background(), database.InsertReplicaParams{
			ID:        uuid.New(),
			UpdatedAt: dbtime.Now().Add(-time.Hour),
			Primary:   true,
		})
		require.NoError(t, err)
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress:    "google.com",
			CleanupInterval: time.Millisecond,
		})
		require.NoError(t, err)
		defer server.Close()
		require.Eventually(t, func() bool {
			return len(server.DERPReplicasThisRegion()) == 0
		}, testutil.WaitShort, testutil.IntervalFast)
	})
	t.Run("MultipleCallbacks", func(t *testing.T) {
		t.Parallel()
		dh := &derpyHandler{}
		defer dh.requireOnlyDERPPaths(t)
		srv := httptest.NewServer(dh)
		defer srv.Close()
		db, pubsub := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress: srv.URL,
		})
		require.NoError(t, err)
		defer server.Close()

		first := make(chan struct{}, 2)
		second := make(chan struct{}, 2)
		server.SetCallback("first", func() { first <- struct{}{} })
		server.SetCallback("second", func() { second <- struct{}{} })
		testutil.RequireReceive(ctx, t, first)
		testutil.RequireReceive(ctx, t, second)

		require.NoError(t, server.UpdateNow(ctx))
		testutil.RequireReceive(ctx, t, first)
		testutil.RequireReceive(ctx, t, second)
	})
	t.Run("SetCallbackReplaces", func(t *testing.T) {
		t.Parallel()
		dh := &derpyHandler{}
		defer dh.requireOnlyDERPPaths(t)
		srv := httptest.NewServer(dh)
		defer srv.Close()
		db, pubsub := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress: srv.URL,
		})
		require.NoError(t, err)
		defer server.Close()

		first := make(chan struct{}, 2)
		second := make(chan struct{}, 2)
		server.SetCallback("same", func() { first <- struct{}{} })
		testutil.RequireReceive(ctx, t, first)

		server.SetCallback("same", func() { second <- struct{}{} })
		testutil.RequireReceive(ctx, t, second)
		require.NoError(t, server.UpdateNow(ctx))
		testutil.RequireReceive(ctx, t, second)
		requireNoCallback(t, first)
	})
	t.Run("SetCallbackDeletes", func(t *testing.T) {
		t.Parallel()
		dh := &derpyHandler{}
		defer dh.requireOnlyDERPPaths(t)
		srv := httptest.NewServer(dh)
		defer srv.Close()
		db, pubsub := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress: srv.URL,
		})
		require.NoError(t, err)
		defer server.Close()

		called := make(chan struct{}, 2)
		server.SetCallback("same", func() { called <- struct{}{} })
		testutil.RequireReceive(ctx, t, called)

		server.SetCallback("same", nil)
		require.NoError(t, server.UpdateNow(ctx))
		requireNoCallback(t, called)
	})
	t.Run("FetchNATSPeers", func(t *testing.T) {
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		_, err := db.InsertReplica(ctx, database.InsertReplicaParams{
			ID:           uuid.New(),
			CreatedAt:    dbtime.Now(),
			StartedAt:    dbtime.Now(),
			UpdatedAt:    dbtime.Now(),
			RelayAddress: "https://primary-relay.example",
			Primary:      true,
			ClusterHost:  "primary.example",
			NATSPort:     6222,
		})
		require.NoError(t, err)
		_, err = db.InsertReplica(ctx, database.InsertReplicaParams{
			ID:           uuid.New(),
			CreatedAt:    dbtime.Now(),
			StartedAt:    dbtime.Now(),
			UpdatedAt:    dbtime.Now(),
			RelayAddress: "https://proxy-relay.example",
			Primary:      false,
		})
		require.NoError(t, err)
		_, err = db.InsertReplica(ctx, database.InsertReplicaParams{
			ID:        uuid.New(),
			CreatedAt: dbtime.Now(),
			StartedAt: dbtime.Now(),
			UpdatedAt: dbtime.Now(),
			Primary:   true,
		})
		require.NoError(t, err)
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress:   "https://self-relay.example",
			ClusterHost:    "self.example",
			UpdateInterval: time.Hour, // we'll explicitly trigger this
		})
		require.NoError(t, err)
		defer server.Close()
		require.ElementsMatch(t, []string{
			"nats://primary.example:6222",
		}, server.FetchNATSPeers())

		server.SetSelfNATSPort(6223)
		err = server.UpdateNow(ctx)
		require.NoError(t, err)

		require.ElementsMatch(t, []string{
			"nats://primary.example:6222",
			"nats://self.example:6223",
		}, server.FetchNATSPeers())
	})
	t.Run("IsPeerIP", func(t *testing.T) {
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		now := dbtime.Now()
		for _, r := range []struct {
			host      string
			primary   bool
			updatedAt time.Time
			stopped   bool
		}{
			// RelayAddress is unset on all of these so they aren't pinged. NATSPort
			// is unset too, as it is for a new replica.
			{host: "100.64.2.10", primary: true, updatedAt: now},
			{host: "2001:db8:0::7", primary: true, updatedAt: now},
			{host: "primary.example", primary: true, updatedAt: now},
			{host: "", primary: true, updatedAt: now},
			{host: "100.64.2.11", primary: false, updatedAt: now},
			{host: "100.64.2.12", primary: true, updatedAt: now.Add(-24 * time.Hour)},
			{host: "100.64.2.13", primary: true, updatedAt: now.Add(-time.Minute)},
			{host: "100.64.2.14", primary: true, updatedAt: now, stopped: true},
		} {
			replica, err := db.InsertReplica(ctx, database.InsertReplicaParams{
				ID:          uuid.New(),
				CreatedAt:   r.updatedAt,
				StartedAt:   r.updatedAt,
				UpdatedAt:   r.updatedAt,
				Primary:     r.primary,
				ClusterHost: r.host,
			})
			require.NoError(t, err)
			if r.stopped {
				_, err = db.UpdateReplica(ctx, database.UpdateReplicaParams{
					ID:          replica.ID,
					StartedAt:   replica.StartedAt,
					UpdatedAt:   replica.UpdatedAt,
					StoppedAt:   sql.NullTime{Time: replica.UpdatedAt, Valid: true},
					Primary:     replica.Primary,
					ClusterHost: replica.ClusterHost,
				})
				require.NoError(t, err)
			}
		}
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			ClusterHost:    "100.64.1.10",
			UpdateInterval: 5 * time.Second,
		})
		require.NoError(t, err)
		defer server.Close()

		require.True(t, server.IsPeerIP(net.ParseIP("100.64.2.10")))
		require.True(t, server.IsPeerIP(net.ParseIP("2001:db8::7")))
		require.False(t, server.IsPeerIP(net.ParseIP("100.64.2.11")), "workspace proxy")
		require.False(t, server.IsPeerIP(net.ParseIP("100.64.2.12")), "stale replica")
		require.False(t, server.IsPeerIP(net.ParseIP("100.64.1.10")), "self")
		require.False(t, server.IsPeerIP(net.ParseIP("100.64.9.9")), "unknown")
		require.False(t, server.IsPeerIP(net.ParseIP("100.64.2.14")), "stopped replica")
		require.False(t, server.IsPeerIP(nil))

		// A replica whose clock lags by a minute looks stale, so it isn't a peer
		// for anything else, but it can still join the NATS cluster.
		require.True(t, server.IsPeerIP(net.ParseIP("100.64.2.13")), "lagging clock")
		for _, replica := range server.AllPrimary() {
			require.NotEqual(t, "100.64.2.13", replica.ClusterHost)
		}
	})
	t.Run("IsPeerIPDuringDatabaseWrite", func(t *testing.T) {
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		_, err := db.InsertReplica(ctx, database.InsertReplicaParams{
			ID:          uuid.New(),
			CreatedAt:   dbtime.Now(),
			StartedAt:   dbtime.Now(),
			UpdatedAt:   dbtime.Now(),
			Primary:     true,
			ClusterHost: "100.64.2.10",
		})
		require.NoError(t, err)
		slowDB := &slowUpdateStore{Store: db, updates: make(chan chan struct{})}
		server, err := replicasync.New(ctx, testutil.Logger(t), slowDB, pubsub, &replicasync.Options{
			ClusterHost:    "100.64.1.10",
			UpdateInterval: time.Hour, // we'll explicitly trigger this
		})
		require.NoError(t, err)
		defer server.Close()

		slowDB.block.Store(true)
		updated := make(chan error, 1)
		go func() { updated <- server.UpdateNow(ctx) }()
		release := testutil.RequireReceive(ctx, t, slowDB.updates)
		slowDB.block.Store(false)

		// The manager is now stuck in UpdateReplica.
		isPeer := make(chan bool, 1)
		go func() { isPeer <- server.IsPeerIP(net.ParseIP("100.64.2.10")) }()
		select {
		case got := <-isPeer:
			assert.True(t, got)
		case <-time.After(testutil.IntervalSlow):
			assert.Fail(t, "IsPeerIP blocked on a database write")
		}

		close(release)
		require.NoError(t, testutil.RequireReceive(ctx, t, updated))
	})
	t.Run("TwentyConcurrent", func(t *testing.T) {
		// Ensures that twenty concurrent replicas can spawn and all
		// discover each other in parallel!
		t.Parallel()
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		db, pubsub := dbtestutil.NewDB(t)
		logger := testutil.Logger(t)
		dh := &derpyHandler{}
		defer dh.requireOnlyDERPPaths(t)
		srv := httptest.NewServer(dh)
		defer srv.Close()
		var wg sync.WaitGroup
		count := 20
		wg.Add(count)
		for i := 0; i < count; i++ {
			server, err := replicasync.New(ctx, logger, db, pubsub, &replicasync.Options{
				RelayAddress: srv.URL,
			})
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = server.Close()
			})
			done := false

			var m sync.Mutex
			server.SetCallback("all-primary", func() {
				m.Lock()
				defer m.Unlock()
				if len(server.AllPrimary()) != count {
					return
				}
				if done {
					return
				}
				done = true
				wg.Done()
			})
		}
		wg.Wait()
	})
	t.Run("UpsertAfterDelete", func(t *testing.T) {
		t.Parallel()
		db, pubsub := dbtestutil.NewDB(t)
		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		server, err := replicasync.New(ctx, testutil.Logger(t), db, pubsub, &replicasync.Options{
			RelayAddress:    "google.com",
			CleanupInterval: time.Millisecond,
			UpdateInterval:  time.Millisecond,
		})
		require.NoError(t, err)
		defer server.Close()
		err = db.DeleteReplicasUpdatedBefore(ctx, dbtime.Now())
		require.NoError(t, err)
		deleteTime := dbtime.Now()
		require.Eventually(t, func() bool {
			return server.Self().UpdatedAt.After(deleteTime)
		}, testutil.WaitShort, testutil.IntervalFast)
	})
}

func requireNoCallback(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
		require.FailNow(t, "unexpected callback")
	default:
	}
}

type derpyHandler struct {
	atomic.Uint32
}

func (d *derpyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/derp/latency-check" {
		w.WriteHeader(http.StatusNotFound)
		d.Add(1)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (d *derpyHandler) requireOnlyDERPPaths(t *testing.T) {
	require.Equal(t, uint32(0), d.Load())
}

// slowUpdateStore blocks UpdateReplica while block is set, until the channel it
// sends on updates is closed.
type slowUpdateStore struct {
	database.Store
	block   atomic.Bool
	updates chan chan struct{}
}

func (s *slowUpdateStore) UpdateReplica(ctx context.Context, arg database.UpdateReplicaParams) (database.Replica, error) {
	if s.block.Load() {
		release := make(chan struct{})
		select {
		case s.updates <- release:
		case <-ctx.Done():
			return database.Replica{}, ctx.Err()
		}
		select {
		case <-release:
		case <-ctx.Done():
			return database.Replica{}, ctx.Err()
		}
	}
	return s.Store.UpdateReplica(ctx, arg)
}

// TestManager_NATSClusterTLS asserts that replicas form mTLS routes when the
// live replica check is backed by replicasync and the CA comes from the
// database, as in production.
func TestManager_NATSClusterTLS(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug)
	dbgen.CryptoKey(t, db, database.CryptoKey{
		Feature:  database.CryptoKeyFeatureNATSCA,
		Sequence: 1,
		StartsAt: dbtime.Now().Add(-time.Hour),
	})

	newReplica := func(name string) *nats.Pubsub {
		logger := logger.Named(name)
		ca, err := cryptokeys.NewSigningCache(ctx, logger, &cryptokeys.DBFetcher{DB: db}, codersdk.CryptoKeyFeatureNATSCA)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ca.Close() })
		natsPubsub, err := nats.New(ctx, logger, nats.Options{
			ClusterHost:      "127.0.0.1",
			ClusterPort:      natsserver.RANDOM_PORT,
			ClusterAuthToken: "shared-token",
			ClusterCA:        cryptokeys.NoopSigningKeycache{},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = natsPubsub.Close() })
		mgr, err := replicasync.New(ctx, logger, db, ps, &replicasync.Options{
			ClusterHost:    "127.0.0.1",
			UpdateInterval: testutil.IntervalFast,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = mgr.Close() })

		natsPubsub.SetCACache(ca)
		natsPubsub.SetPeerFetcher(mgr)
		mgr.SetCallback("nats", natsPubsub.RefreshPeers)
		return natsPubsub
	}
	a := newReplica("a")
	b := newReplica("b")

	messages := make(chan []byte, 1)
	cancel, err := b.Subscribe("event", func(_ context.Context, msg []byte) {
		select {
		case messages <- msg:
		default:
		}
	})
	require.NoError(t, err)
	defer cancel()

	// Routes form asynchronously, so publish until one message crosses.
	require.Eventually(t, func() bool {
		if err := a.Publish("event", []byte("hello")); err != nil {
			return false
		}
		select {
		case msg := <-messages:
			return string(msg) == "hello"
		default:
			return false
		}
	}, testutil.WaitLong, testutil.IntervalFast)
}
