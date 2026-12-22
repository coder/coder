package nats

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// fakeCACache is an in-memory cryptokeys.SigningKeycache for tests. active is returned
// by SigningKey (the CA this replica mints leaves under); byID is consulted by
// VerifyingKey (the CAs this replica trusts when verifying peers).
type fakeCACache struct {
	active *cryptokeys.NATSCA
	byID   map[string]*cryptokeys.NATSCA
}

func (f *fakeCACache) SigningKey(context.Context) (string, interface{}, error) {
	if f.active == nil {
		return "", nil, cryptokeys.ErrKeyNotFound
	}
	return strconv.FormatInt(int64(f.active.Sequence), 10), f.active, nil
}

func (f *fakeCACache) VerifyingKey(_ context.Context, id string) (interface{}, error) {
	ca, ok := f.byID[id]
	if !ok {
		return nil, cryptokeys.ErrKeyNotFound
	}
	return ca, nil
}

func (*fakeCACache) Close() error { return nil }

func generateTestCA(t *testing.T, sequence int32) *cryptokeys.NATSCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(int64(sequence)),
		Subject:               pkix.Name{CommonName: "coder-nats-ca-test"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(72 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return &cryptokeys.NATSCA{Sequence: sequence, Cert: cert, Key: crypto.Signer(key)}
}

// newTLSPubsub builds a clustered pubsub whose route listener requires mTLS,
// using the supplied CA cache. ip is this node's cluster host: the route
// listener bind host and the leaf IP SAN. Peers dial each other on that host
// (clusterRouteAddress), so ip must be 127.0.0.1 for routes to form.
func newTLSPubsub(t *testing.T, ca cryptokeys.SigningKeycache, ip net.IP, sinks ...slog.Sink) *Pubsub {
	t.Helper()
	return newTestPubsub(t, Options{
		ClusterHost:       ip.String(),
		ClusterPort:       natsserver.RANDOM_PORT,
		disableCluster:    false,
		ClusterCA:         ca,
		clusterTLSTimeout: testClusterTLSTimeout,
	}, sinks...)
}

// requireRejectedWithoutRoutes waits until each expected route handshake
// rejection has been logged, then asserts that no node has a route. Waiting on
// the rejection rather than polling for a route that never appears proves the
// handshake was attempted and failed at the expected check, not that no dial
// happened.
func requireRejectedWithoutRoutes(t *testing.T, nodes []*Pubsub, rejections ...logRejection) {
	t.Helper()
	for _, r := range rejections {
		require.Eventually(t, func() bool {
			return len(r.sink.Entries(r.match)) > 0
		}, testutil.WaitLong, testutil.IntervalFast, "route handshake not rejected: %s", r.desc)
	}
	for i, ps := range nodes {
		require.Zero(t, numRoutes(t, ps), "node %d formed a route", i)
	}
}

type logRejection struct {
	desc  string
	sink  *testutil.FakeSink
	match func(slog.SinkEntry) bool
}

// clusterTLSRejection matches a cluster TLS callback warning with the given
// message whose logged error satisfies errMatch.
func clusterTLSRejection(msg string, errMatch func(error) bool) func(slog.SinkEntry) bool {
	return func(e slog.SinkEntry) bool {
		if e.Message != msg {
			return false
		}
		for _, f := range e.Fields {
			if err, ok := f.Value.(error); ok && f.Name == "error" && errMatch(err) {
				return true
			}
		}
		return false
	}
}

// routeTLSHandshakeError matches the embedded server's route TLS handshake
// error for one direction. The server prefixes the entry with the remote
// address, which is the peer's route listener only on a route this node
// dialed; an accepted route's remote is the peer's ephemeral source port.
func routeTLSHandshakeError(peer *Pubsub, dialed bool) func(slog.SinkEntry) bool {
	peerPrefix := peer.Server.ClusterAddr().String() + " - "
	return func(e slog.SinkEntry) bool {
		return slices.Contains(e.LoggerNames, "server") &&
			strings.Contains(e.Message, "TLS route handshake error") &&
			strings.HasPrefix(e.Message, peerPrefix) == dialed
	}
}

func isKeyNotFound(err error) bool { return errors.Is(err, cryptokeys.ErrKeyNotFound) }

// setLeafSAN overrides a node's leaf IP SAN after construction, for tests that
// need the minted SAN to differ from the loopback address the node binds and
// connects on (which are otherwise both the node's ClusterHost). Clearing the
// cached leaf forces the next handshake to re-mint under the new SAN.
func setLeafSAN(ps *Pubsub, ip net.IP) {
	ps.clusterTLS.mu.Lock()
	defer ps.clusterTLS.mu.Unlock()
	ps.clusterTLS.ip = ip
	ps.clusterTLS.leaf = nil
}

func numRoutes(t *testing.T, ps *Pubsub) int {
	t.Helper()
	routes, err := ps.Server.Routez(&natsserver.RoutezOptions{})
	require.NoError(t, err)
	return routes.NumRoutes
}

// TestPubsub_ClusterTLS validates that the embedded NATS server honors the
// tls.Config callbacks on cluster routes: leaves minted from the CA cache form
// a verified mesh, peers under unrelated CAs are rejected, and peers on either
// side of a CA rotation still verify each other.
func TestPubsub_ClusterTLS(t *testing.T) {
	t.Parallel()

	t.Run("Mesh", func(t *testing.T) {
		t.Parallel()

		ca := generateTestCA(t, 1)
		cache := func() *fakeCACache {
			return &fakeCACache{active: ca, byID: map[string]*cryptokeys.NATSCA{"1": ca}}
		}
		a := newTLSPubsub(t, cache(), net.IPv4(127, 0, 0, 1))
		b := newTLSPubsub(t, cache(), net.IPv4(127, 0, 0, 1))
		c := newTLSPubsub(t, cache(), net.IPv4(127, 0, 0, 1))

		addrA := clusterRouteAddress(t, a)
		addrB := clusterRouteAddress(t, b)
		addrC := clusterRouteAddress(t, c)
		// Full symmetric mesh: every node must know a peer to accept a route
		// from it (accept-side membership), so each is given the other two.
		// Drive peers through fetchers, as production does: a fetcher re-applies
		// the same peers on every refresh, so the startup refresh (which runs
		// with the boot-time noop fetcher) cannot race a manual call and wipe
		// the route/known-peer set.
		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{addrB, addrC}})
		b.SetPeerFetcher(&testPeerFetcher{addresses: []string{addrA, addrC}})
		c.SetPeerFetcher(&testPeerFetcher{addresses: []string{addrA, addrB}})

		event := "tls-mesh"
		got := make(chan []byte, 8)
		cancel, err := c.Subscribe(event, func(_ context.Context, msg []byte) { got <- msg })
		require.NoError(t, err)
		defer cancel()

		// Retry publishes until the route subscription has propagated.
		require.Eventually(t, func() bool {
			if err := b.Publish(event, []byte("hello")); err != nil {
				return false
			}
			if err := b.Flush(); err != nil {
				return false
			}
			select {
			case msg := <-got:
				return string(msg) == "hello"
			case <-time.After(testutil.IntervalMedium):
				return false
			}
		}, testutil.WaitLong, testutil.IntervalFast)
	})

	t.Run("WrongCARejected", func(t *testing.T) {
		t.Parallel()

		caX := generateTestCA(t, 1)
		caY := generateTestCA(t, 1)
		sinkA := testutil.NewFakeSink(t)
		a := newTLSPubsub(t, &fakeCACache{active: caX, byID: map[string]*cryptokeys.NATSCA{"1": caX}}, net.IPv4(127, 0, 0, 1), sinkA)
		b := newTLSPubsub(t, &fakeCACache{active: caY, byID: map[string]*cryptokeys.NATSCA{"1": caY}}, net.IPv4(127, 0, 0, 1))

		// Drive peers through a fetcher (see Mesh) so the startup noop refresh
		// cannot wipe the route before a dials.
		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, b)}})

		// Each side only trusts its own CA. Both CAs share sequence 1, so the
		// CA lookup succeeds and the chain check is what rejects: a, dialing,
		// verifies b's leaf first and finds it signed by an unknown authority.
		requireRejectedWithoutRoutes(t, []*Pubsub{a, b}, logRejection{
			desc: "a rejects b's leaf chain",
			sink: sinkA,
			match: clusterTLSRejection("verify nats cluster peer for VerifyConnection", func(err error) bool {
				var unknownAuthority x509.UnknownAuthorityError
				return errors.As(err, &unknownAuthority)
			}),
		})
	})

	t.Run("RotationOverlap", func(t *testing.T) {
		t.Parallel()

		ca1 := generateTestCA(t, 1)
		ca2 := generateTestCA(t, 2)
		bundle := map[string]*cryptokeys.NATSCA{"1": ca1, "2": ca2}
		// a still mints under the old CA; b has already rotated to the new CA.
		// Both trust both CAs, so the mesh forms across the rotation overlap.
		a := newTLSPubsub(t, &fakeCACache{active: ca1, byID: bundle}, net.IPv4(127, 0, 0, 1))
		b := newTLSPubsub(t, &fakeCACache{active: ca2, byID: bundle}, net.IPv4(127, 0, 0, 1))

		// Symmetric peers so each side accepts a route from the other, driven
		// through fetchers (see Mesh) so the startup noop refresh cannot race a
		// manual call and wipe the route/known-peer set.
		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, b)}})
		b.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, a)}})

		require.Eventually(t, func() bool {
			return numRoutes(t, a) > 0 && numRoutes(t, b) > 0
		}, testutil.WaitLong, testutil.IntervalFast)
	})

	t.Run("SANDiffersFromSourceIP", func(t *testing.T) {
		t.Parallel()

		ca := generateTestCA(t, 1)
		cache := func() *fakeCACache {
			return &fakeCACache{active: ca, byID: map[string]*cryptokeys.NATSCA{"1": ca}}
		}
		// NAT between replicas rewrites the source IP, so it does not match the
		// leaf's IP SAN. Both nodes connect from loopback with a leaf for their
		// own registered cluster host, and the routes must still form.
		ipA, ipB := net.IPv4(100, 64, 1, 10), net.IPv4(100, 64, 2, 10)
		a := newTLSPubsub(t, cache(), net.IPv4(127, 0, 0, 1))
		b := newTLSPubsub(t, cache(), net.IPv4(127, 0, 0, 1))
		setLeafSAN(a, ipA)
		setLeafSAN(b, ipB)

		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, b)}, peerIPs: []net.IP{ipB}})
		b.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, a)}, peerIPs: []net.IP{ipA}})

		require.Eventually(t, func() bool {
			return numRoutes(t, a) > 0 && numRoutes(t, b) > 0
		}, testutil.WaitLong, testutil.IntervalFast)
	})

	t.Run("UnknownReplicaRejected", func(t *testing.T) {
		t.Parallel()

		ca := generateTestCA(t, 1)
		cache := func() *fakeCACache {
			return &fakeCACache{active: ca, byID: map[string]*cryptokeys.NATSCA{"1": ca}}
		}
		// b's leaf chains to the CA, but its IP SAN is not a live replica's. b
		// trusts a, so only a's check can reject the routes, both when a dials b
		// and when b dials a.
		sinkA := testutil.NewFakeSink(t)
		a := newTLSPubsub(t, cache(), net.IPv4(127, 0, 0, 1), sinkA)
		b := newTLSPubsub(t, cache(), net.IPv4(127, 0, 0, 1))
		setLeafSAN(b, net.IPv4(10, 99, 99, 99))

		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, b)}})
		b.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, a)}})

		requireRejectedWithoutRoutes(t, []*Pubsub{a, b},
			logRejection{
				desc: "a rejects b's leaf SAN",
				sink: sinkA,
				match: clusterTLSRejection("verify nats cluster peer for VerifyConnection", func(err error) bool {
					return strings.Contains(err.Error(), "do not belong to a live replica")
				}),
			},
			logRejection{desc: "a dialing b", sink: sinkA, match: routeTLSHandshakeError(b, true)},
			logRejection{desc: "a accepting b", sink: sinkA, match: routeTLSHandshakeError(b, false)},
		)
	})

	t.Run("MixedTLSAndPlaintext", func(t *testing.T) {
		t.Parallel()

		ca := generateTestCA(t, 1)
		// a requires mTLS on its route listener; b is a plaintext node
		// (newTestPubsub leaves ClusterCA nil). Routes must not form in either
		// direction: a rollout has to enable TLS on every replica at once.
		sinkA := testutil.NewFakeSink(t)
		a := newTLSPubsub(t, &fakeCACache{active: ca, byID: map[string]*cryptokeys.NATSCA{"1": ca}}, net.IPv4(127, 0, 0, 1), sinkA)
		b := newTestPubsub(t, clusterTestOptions(t))

		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, b)}})
		b.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, a)}})

		// a fails the TLS handshake against plaintext both when dialing b and
		// when accepting b's dial.
		requireRejectedWithoutRoutes(t, []*Pubsub{a, b},
			logRejection{desc: "a dialing plaintext b", sink: sinkA, match: routeTLSHandshakeError(b, true)},
			logRejection{desc: "a accepting plaintext b", sink: sinkA, match: routeTLSHandshakeError(b, false)},
		)
	})
}

// TestPubsub_ClusterTLS_CacheSwap covers the Part C optional-mTLS model: a node
// that boots with the noop CA cache forms no route, and swapping in a real cache
// via SetCACache lets routes form over mTLS with no server restart.
func TestPubsub_ClusterTLS_CacheSwap(t *testing.T) {
	t.Parallel()

	t.Run("NoopFormsNoRoute", func(t *testing.T) {
		t.Parallel()

		ca := generateTestCA(t, 1)
		// a boots with the noop cache (production default); b has a real cache.
		// a cannot mint a leaf, so its route handshakes fail and no route forms.
		sinkA := testutil.NewFakeSink(t)
		a := newTLSPubsub(t, cryptokeys.NoopSigningKeycache{}, net.IPv4(127, 0, 0, 1), sinkA)
		b := newTLSPubsub(t, &fakeCACache{active: ca, byID: map[string]*cryptokeys.NATSCA{"1": ca}}, net.IPv4(127, 0, 0, 1))

		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, b)}})
		b.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, a)}})

		// Dialing, a cannot look up a CA to verify b's leaf; accepting, a cannot
		// mint a leaf to present.
		requireRejectedWithoutRoutes(t, []*Pubsub{a, b},
			logRejection{
				desc:  "a cannot verify b's leaf",
				sink:  sinkA,
				match: clusterTLSRejection("verify nats cluster peer for VerifyConnection", isKeyNotFound),
			},
			logRejection{
				desc:  "a cannot mint a leaf for b's dial",
				sink:  sinkA,
				match: clusterTLSRejection("get nats cluster leaf for GetCertificate", isKeyNotFound),
			},
		)
	})

	t.Run("SwapToRealFormsRoute", func(t *testing.T) {
		t.Parallel()

		ca := generateTestCA(t, 1)
		realCache := func() *fakeCACache {
			return &fakeCACache{active: ca, byID: map[string]*cryptokeys.NATSCA{"1": ca}}
		}
		// Both boot with the noop cache, then both get the real cache swapped in
		// (mirroring the enterprise HA enable path) without a server restart.
		a := newTLSPubsub(t, cryptokeys.NoopSigningKeycache{}, net.IPv4(127, 0, 0, 1))
		b := newTLSPubsub(t, cryptokeys.NoopSigningKeycache{}, net.IPv4(127, 0, 0, 1))

		// Drive peers through fetchers, as production does, rather than calling
		// setPeerAddresses directly: SetCACache and SetPeerFetcher both trigger
		// a peer refresh that reads the current fetcher, so routes converge on
		// the fetcher's addresses without racing a manual call.
		a.SetCACache(realCache())
		b.SetCACache(realCache())

		a.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, b)}})
		b.SetPeerFetcher(&testPeerFetcher{addresses: []string{clusterRouteAddress(t, a)}})

		require.Eventually(t, func() bool {
			return numRoutes(t, a) > 0 && numRoutes(t, b) > 0
		}, testutil.WaitLong, testutil.IntervalFast)
	})
}

// TestClusterTLS_verify unit-tests the verifier directly, isolating chain
// verification and the live replica check that the mesh tests exercise only
// indirectly.
func TestClusterTLS_verify(t *testing.T) {
	t.Parallel()

	ca := generateTestCA(t, 1)
	cache := &fakeCACache{active: ca, byID: map[string]*cryptokeys.NATSCA{"1": ca}}

	leafIP := net.IPv4(10, 0, 0, 5)
	newCT := func(t *testing.T, peers PeerFetcher) *clusterTLS {
		ctx := testutil.Context(t, testutil.WaitShort)
		return newClusterTLS(ctx, slogtest.Make(t, nil), nil, cache, peers, net.IPv4(10, 0, 0, 1))
	}

	// A leaf bound to leafIP, signed by the trusted CA.
	leafCert, err := mintLeaf(ca, leafIP, time.Now())
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(leafCert.Certificate[0])
	require.NoError(t, err)
	cs := tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}

	t.Run("LiveReplica", func(t *testing.T) {
		t.Parallel()
		ct := newCT(t, &testPeerFetcher{peerIPs: []net.IP{leafIP}})
		require.NoError(t, ct.verify(cs))
	})

	t.Run("UnknownReplica", func(t *testing.T) {
		t.Parallel()
		ct := newCT(t, &testPeerFetcher{peerIPs: []net.IP{net.IPv4(10, 0, 0, 6)}})
		require.ErrorContains(t, ct.verify(cs), "do not belong to a live replica")
	})

	t.Run("NoPeersFailsClosed", func(t *testing.T) {
		t.Parallel()
		require.ErrorContains(t, newCT(t, NopPeerFetcher{}).verify(cs), "do not belong to a live replica")
	})

	t.Run("SetPeerFetcher", func(t *testing.T) {
		t.Parallel()
		ct := newCT(t, NopPeerFetcher{})
		ct.setPeerFetcher(&testPeerFetcher{peerIPs: []net.IP{leafIP}})
		require.NoError(t, ct.verify(cs))
	})

	t.Run("UntrustedCARejected", func(t *testing.T) {
		t.Parallel()
		otherCA := generateTestCA(t, 9)
		strangerCert, err := mintLeaf(otherCA, leafIP, time.Now())
		require.NoError(t, err)
		stranger, err := x509.ParseCertificate(strangerCert.Certificate[0])
		require.NoError(t, err)
		ct := newCT(t, &testPeerFetcher{peerIPs: []net.IP{leafIP}})
		// The stamped sequence (9) is not in the cache, so the CA lookup fails.
		err = ct.verify(tls.ConnectionState{PeerCertificates: []*x509.Certificate{stranger}})
		require.Error(t, err)
	})
}

// TestClusterTLS_verifyPool asserts the verify-pool cache reuses a pool for a
// given CA sequence and prunes entries whose CA cert has expired, so the map
// does not grow unbounded across rotations.
func TestClusterTLS_verifyPool(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	clock := quartz.NewMock(t)
	clock.Set(time.Now())

	ca1 := generateTestCA(t, 1)
	ca2 := generateTestCA(t, 2)
	cache := &fakeCACache{byID: map[string]*cryptokeys.NATSCA{"1": ca1, "2": ca2}}
	ct := newClusterTLS(ctx, slogtest.Make(t, nil), clock, cache, NopPeerFetcher{}, net.IPv4(10, 0, 0, 1))

	// First build for seq 1 caches the pool; a second call returns the same one.
	p1 := ct.verifyPool("1", ca1.Cert)
	require.Same(t, p1, ct.verifyPool("1", ca1.Cert))
	require.Len(t, ct.verifyPools, 1)

	// Advance past ca1's NotAfter. Building a pool for a new sequence prunes the
	// now-expired seq 1 entry, leaving only seq 2.
	clock.Set(ca1.Cert.NotAfter.Add(time.Minute))
	ct.verifyPool("2", ca2.Cert)
	require.Len(t, ct.verifyPools, 1)
	_, ok := ct.verifyPools["1"]
	require.False(t, ok, "expired seq 1 pool should be pruned")
	_, ok = ct.verifyPools["2"]
	require.True(t, ok)
}

// generateTestCAWithValidity is like generateTestCA but lets a test control the
// CA certificate's NotAfter, so leaf-clamp behavior near CA expiry is testable.
func generateTestCAWithValidity(t *testing.T, sequence int32, notAfter time.Time) *cryptokeys.NATSCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(int64(sequence)),
		Subject:               pkix.Name{CommonName: "coder-nats-ca-test"},
		NotBefore:             notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return &cryptokeys.NATSCA{Sequence: sequence, Cert: cert, Key: crypto.Signer(key)}
}

// TestMintLeaf asserts a leaf's NotAfter is exactly its signing CA's NotAfter
// (a leaf carries no independent lifetime), and that minting against an
// already-expired CA fails rather than emitting a dead leaf.
func TestMintLeaf(t *testing.T) {
	t.Parallel()

	ip := net.IPv4(127, 0, 0, 1)

	t.Run("MatchesCAValidity", func(t *testing.T) {
		t.Parallel()
		now := time.Now()
		// generateTestCA mints a 72h CA; the leaf's NotAfter tracks it exactly.
		ca := generateTestCA(t, 1)
		leaf, err := mintLeaf(ca, ip, now)
		require.NoError(t, err)
		require.WithinDuration(t, ca.Cert.NotAfter, leaf.Leaf.NotAfter, time.Second)
		require.WithinDuration(t, now.Add(-clockSkewToleranceTLS), leaf.Leaf.NotBefore, time.Second)
	})

	t.Run("ErrorsWhenCAExpired", func(t *testing.T) {
		t.Parallel()
		now := time.Now()
		// CA's NotAfter is already in the past: no usable leaf can be minted.
		ca := generateTestCAWithValidity(t, 1, now.Add(-time.Minute))
		_, err := mintLeaf(ca, ip, now)
		require.Error(t, err)
		require.ErrorContains(t, err, "expired")
	})
}

// TestPubsub_ClusterTLS_RealCA stands up a three-node TLS mesh whose trust root
// is a real CA served by the cryptokeys signing cache against a real DB, then
// verifies a cross-route publish/subscribe round-trip. This exercises the
// integration seam between the cryptokeys CA cache and the nats cluster TLS
// callbacks, including the real PEM/x509 round-trip that the synthetic
// generateTestCA helper does not cover. Nodes form a direct full mesh to avoid
// depending on multi-hop route gossip.
func TestPubsub_ClusterTLS_RealCA(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	// Seed an active nats_ca crypto key, mirroring the row the key rotator
	// mints in production. The signing cache decodes the PEM secret into a
	// *cryptokeys.NATSCA the same way production reads it.
	dbgen.CryptoKey(t, db, database.CryptoKey{
		Feature:  database.CryptoKeyFeatureNATSCA,
		Sequence: 1,
		StartsAt: time.Now().UTC().Add(-time.Hour),
	})

	newNode := func() *Pubsub {
		// A real signing cache per node, as each replica builds in coderd.New.
		cache, err := cryptokeys.NewSigningCache(ctx, slogtest.Make(t, nil), &cryptokeys.DBFetcher{DB: db}, codersdk.CryptoKeyFeatureNATSCA)
		require.NoError(t, err)
		t.Cleanup(func() { _ = cache.Close() })
		// Nodes mesh on loopback, so the leaf IP SAN must be 127.0.0.1.
		return newTLSPubsub(t, cache, net.IPv4(127, 0, 0, 1))
	}

	a := newNode()
	b := newNode()
	c := newNode()

	addrA := clusterRouteAddress(t, a)
	addrB := clusterRouteAddress(t, b)
	addrC := clusterRouteAddress(t, c)
	// Drive peers through fetchers, as production does, so the startup noop
	// refresh cannot race a manual call and wipe the route/known-peer set.
	a.SetPeerFetcher(&testPeerFetcher{addresses: []string{addrB, addrC}})
	b.SetPeerFetcher(&testPeerFetcher{addresses: []string{addrA, addrC}})
	c.SetPeerFetcher(&testPeerFetcher{addresses: []string{addrA, addrB}})

	received := make(chan string, 4)
	cancelSub, err := c.Subscribe("tls-realca", func(_ context.Context, msg []byte) {
		select {
		case received <- string(msg):
		default:
		}
	})
	require.NoError(t, err)
	defer cancelSub()

	// Routes and subscription interest propagate asynchronously after the
	// servers report ready, so retry rather than gate on a one-shot check.
	require.Eventually(t, func() bool {
		if err := b.Publish("tls-realca", []byte("hello")); err != nil {
			return false
		}
		select {
		case msg := <-received:
			require.Equal(t, "hello", msg)
			return true
		case <-time.After(testutil.IntervalMedium):
			return false
		}
	}, testutil.WaitLong, testutil.IntervalFast)
}
