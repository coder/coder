package reconnectingpty

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"tailscale.com/net/packet"
	"tailscale.com/wgengine/capture"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/tailnet"
)

type (
	traceKey   struct{}
	socketPair struct{ local, remote netip.AddrPort }
)

type tcpDiagnostics struct {
	network *tailnet.Conn
	flows   sync.Map // socketPair -> *tcpFlow, only for the lifetime of an accepted PTY
}

// WithTCPDiagnostics enables header-only PTY diagnostics on a dedicated scaletest agent.
// It must be called once before serving connections, on a network without another capture hook.
func WithTCPDiagnostics(ctx context.Context, network *tailnet.Conn) context.Context {
	d := &tcpDiagnostics{network: network}
	network.InstallCaptureHook(d.observe)
	return context.WithValue(ctx, traceKey{}, d)
}

// Only inspect unfragmented IPv6 TCP without extension headers. Never copy or log packet bytes.
func (d *tcpDiagnostics) observe(path capture.Path, now time.Time, p []byte, _ packet.CaptureMeta) {
	// Userspace netstack writes bypass the ordinary TUN FromLocal path.
	out := path == capture.SynthesizedToPeer || path == capture.FromLocal
	if (!out && path != capture.FromPeer) || len(p) < 60 || p[0]>>4 != 6 || p[6] != 6 || p[53]&0x04 != 0 {
		return
	}
	end := 40 + uint32(binary.BigEndian.Uint16(p[4:6]))
	off := 40 + 4*uint32(p[52]>>4)
	if off < 60 || off > end || int(end) > len(p) {
		return
	}
	src := netip.AddrPortFrom(netip.AddrFrom16([16]byte(p[8:24])), binary.BigEndian.Uint16(p[40:42]))
	dst := netip.AddrPortFrom(netip.AddrFrom16([16]byte(p[24:40])), binary.BigEndian.Uint16(p[42:44]))
	if path == capture.FromPeer {
		src, dst = dst, src
	}
	// Upgrade connections use the agent HTTP port rather than the PTY port.
	// Only sockets registered by the PTY handler are eligible.
	v, ok := d.flows.Load(socketPair{src, dst})
	if !ok {
		return
	}
	f, ok := v.(*tcpFlow)
	if !ok {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if out {
		if end == off {
			return
		}
		seq := binary.BigEndian.Uint32(p[44:48])
		next := seq + (end - off)
		if f.sent && before(seq, f.high) {
			f.overlaps++
			if f.firstOverlap.IsZero() {
				f.firstOverlap = now
			}
			f.lastOverlap = now
		}
		if !f.sent || before(f.high, next) {
			f.high = next
		}
		f.sent = true
		return
	}
	if p[53]&0x10 == 0 {
		return
	}
	ack := binary.BigEndian.Uint32(p[48:52])
	if !f.acked || before(f.ack, ack) {
		f.ack = ack
		f.lastProgress = now
		f.acked = true
	}
	f.lastAck = now
	f.zeroWindow = binary.BigEndian.Uint16(p[54:56]) == 0
}

// TCP sequence comparisons wrap at 2^32; outstanding windows are less than half that.
func before(a, b uint32) bool { return a != b && b-a < 1<<31 }

type tcpFlow struct {
	mu                                               sync.Mutex
	sent, acked, zeroWindow                          bool
	high, ack                                        uint32
	overlaps                                         int
	firstOverlap, lastOverlap, lastProgress, lastAck time.Time
	route, previous                                  string
	samples, changes                                 int
	lastChange                                       time.Time
	localEndpoints                                   []string
	lastRemoval, lastHandshake, lastDirectChange     time.Time
	lastDirect                                       string
	removals, directChanges                          int
}

func (f *tcpFlow) sample(now time.Time, route string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.samples > 0 && f.route != route {
		f.changes++
		f.previous = f.route
		f.lastChange = now
	}
	f.route = route
	f.samples++
}

// CurAddr is only populated when magicsock selects direct UDP exclusively.
// An advertised relay alone is not proof that a packet traversed it.
func (d *tcpDiagnostics) route(f *tcpFlow, remote netip.Addr) string {
	status := d.network.Status()
	if status.Self != nil {
		f.endpoints(time.Now(), status.Self.Addrs)
	}
	for key, peer := range status.Peer {
		addrs, _ := d.network.NodeAddresses(key)
		for _, a := range addrs {
			if a.Addr() != remote {
				continue
			}
			f.mu.Lock()
			if peer.LastHandshake.Unix() > 0 {
				f.lastHandshake = peer.LastHandshake
			}
			if peer.CurAddr != "" {
				if f.lastDirect != "" && f.lastDirect != peer.CurAddr {
					f.directChanges++
					f.lastDirectChange = time.Now()
				}
				f.lastDirect = peer.CurAddr
			}
			f.mu.Unlock()
			if peer.CurAddr != "" {
				return "direct"
			}
			if peer.Relay != "" && peer.Active {
				return "relay_or_mixed"
			}
			return "unknown"
		}
	}
	return "missing"
}

// Report when a previously advertised address disappears, without exporting addresses.
func (f *tcpFlow) endpoints(now time.Time, current []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, old := range f.localEndpoints {
		if !slices.Contains(current, old) {
			f.removals++
			f.lastRemoval = now
		}
	}
	f.localEndpoints = append(f.localEndpoints[:0], current...)
}

func watchTCP(ctx context.Context, conn net.Conn, logger slog.Logger) func() {
	d, ok := ctx.Value(traceKey{}).(*tcpDiagnostics)
	if !ok {
		return func() {}
	}
	l, lok := conn.LocalAddr().(*net.TCPAddr)
	r, rok := conn.RemoteAddr().(*net.TCPAddr)
	if !lok || !rok || l == nil || r == nil {
		return func() {}
	}
	key := socketPair{l.AddrPort(), r.AddrPort()}
	f := &tcpFlow{}
	d.flows.Store(key, f)
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			route := d.route(f, key.remote.Addr())
			f.sample(time.Now(), route)
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return func() {
		close(done)
		d.flows.CompareAndDelete(key, f)
		logger.Info(ctx, "scaletest PTY TCP summary", f.fields(time.Now())...)
	}
}

func (f *tcpFlow) fields(now time.Time) []slog.Field {
	f.mu.Lock()
	defer f.mu.Unlock()
	age := func(t time.Time) int64 {
		if t.IsZero() {
			return -1
		}
		return max(0, now.Sub(t).Milliseconds())
	}
	pending := int64(-1)
	if f.sent && f.acked && !before(f.high, f.ack) {
		pending = int64(f.high - f.ack)
	}
	return []slog.Field{
		slog.F("tx_overlap_segments", f.overlaps), slog.F("first_overlap_ms_ago", age(f.firstOverlap)), slog.F("last_overlap_ms_ago", age(f.lastOverlap)),
		slog.F("unacked_bytes", pending), slog.F("ack_progress_ms_ago", age(f.lastProgress)), slog.F("ack_seen_ms_ago", age(f.lastAck)), slog.F("zero_window", f.zeroWindow),
		slog.F("endpoint_removals", f.removals), slog.F("endpoint_removal_ms_ago", age(f.lastRemoval)),
		slog.F("direct_changes", f.directChanges), slog.F("direct_change_ms_ago", age(f.lastDirectChange)), slog.F("handshake_ms_ago", age(f.lastHandshake)),
		slog.F("route_samples", f.samples), slog.F("route", f.route), slog.F("previous_route", f.previous), slog.F("route_changes", f.changes), slog.F("route_change_ms_ago", age(f.lastChange)),
	}
}
