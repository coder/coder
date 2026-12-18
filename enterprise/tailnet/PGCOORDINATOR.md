# PostgreSQL coordinator peer update delivery

This note explains how the PostgreSQL-backed coordinator (pgcoord) delivers peer updates to a connected peer, what went wrong under scale test load, and what three commits on `scale/50k-cumulative` change. It is written for engineers who review or extend [pgcoord.go](./pgcoord.go) and [connio.go](./connio.go).

| Commit       | Layer      | Change                                                                                   |
|--------------|------------|------------------------------------------------------------------------------------------|
| `6776b4e40c` | Accounting | The mapper records a peer as sent only after the response queue accepts its chunk.       |
| `2891897bf4` | Liveness   | A full queue schedules another attempt without requiring a new mapping event.            |
| `1259e54039` | Load       | `proto.Node.Equal` uses protobuf semantic equality instead of comparing marshaled bytes. |

The first two fixes keep the mapper from forgetting rejected changes. The third removes a major source of unnecessary traffic. Reducing traffic cannot correct the accounting if a queue does fill, and retrying alone does not reduce the size of the updates.

## Delivery path

Line links point at the current tree and can drift.

1. **Peer request.** An agent or client sends `UpdateSelf` on its coordinate stream. [`connIO.handleRequest`](./connio.go#L141) turns it into a binding on the binder channel. Tunnel requests go to the tunneler, which writes the tunnel and publishes `tailnet_tunnel_update`.
2. **Binder.** [`storeBinding`](./pgcoord.go#L654) drops no-op updates with [`nodesEqual`](./pgcoord.go#L685), which ignores `AsOf`. A worker [upserts the peer row and publishes `tailnet_peer_update`](./pgcoord.go#L608).
3. **Querier, peer stage.** Every coordinator replica receives the event in [`listenPeer`](./pgcoord.go#L1357). [`peerUpdateWorker`](./pgcoord.go#L1113) batches up to 50 peers, runs `GetTailnetTunnelPeerIDsBatch` and queues mapping work for each tunnel peer with a mapper on this replica. Tunnel events skip this stage and go straight to the mapping queue in [`listenTunnel`](./pgcoord.go#L1384). The [work queue](./pgcoord.go#L1578) collapses duplicate pending keys.
4. **Querier, mapping stage.** [`mappingWorker`](./pgcoord.go#L1137) batches up to 50 keys and [`mappingQuery`](./pgcoord.go#L1188) runs `GetTailnetTunnelPeerBindingsBatch`. Each mapper then receives a **full snapshot** of every peer it shares a tunnel with. That send blocks the shared worker until the mapper takes it, so the mapper must never block.
5. **Mapper.** There is one goroutine per connection, in [`mapper.run`](./pgcoord.go#L761). [`bestMappings`](./pgcoord.go#L859) keeps mappings from healthy coordinators and picks the best one per peer. [`bestToUpdate`](./pgcoord.go#L883) diffs that set against `m.sent` and emits `new`, `update`, `lost`, `found` or `disconnected` entries. [`Chunked`](../../tailnet/proto/response.go#L11) splits the result into responses of at most 1,024 entries. Heartbeat changes trigger the same diff through [`updateAll`](./pgcoord.go#L1481).
6. **connIO.** [`Enqueue`](./connio.go#L270) does a non-blocking send into the connection's response channel. The channel holds 512 responses ([`ResponseBufferSize`](../../tailnet/coordinator.go#L26)), counted by message, not bytes.
7. **Proxy stream.** Each workspace proxy replica connects to [`/api/v2/workspaceproxies/me/coordinate`](../coderd/workspaceproxycoordinate.go#L22) and is served as one multi-agent peer. [`communicator.loopResp`](../../tailnet/service.go#L297) sends one response at a time over that single dRPC stream. A slow stream can therefore delay updates for many agents at once.

`READY_FOR_HANDSHAKE` messages take a separate path, from [`listenReadyForHandshake`](./pgcoord.go#L1415) straight to `Enqueue`. They do not go through the mapper.

## Worked example

A proxy replica P has tunnels to 1,300 agents, and P's mapper has already sent all of them. A new terminal session makes P add a tunnel to agent X.

1. The tunnel event queues mapping work for P. The mapping query returns 1,301 rows, and P's mapper receives them as a snapshot.
2. `bestToUpdate` compares the 1,300 unchanged nodes with `m.sent` and finds X missing from it. The correct diff has one `new` entry.
3. If the queue accepts the response, X is recorded in `m.sent`. If it is full, the failure handling below applies.

**Coalescing.** Agent A was sent at version v1. The queue then fills, and versions v2 and v3 arrive and are rejected. The next attempt diffs the latest snapshot against v1 and sends a single `update` carrying v3, so v2 is never sent. If A is removed while the queue is full, the next attempt sends one `disconnected` entry. If A changes and then returns to v1, nothing is sent, because the net state did not change.

## Accepted is not delivered

`m.sent` means "accepted into this connection's 512-slot buffer". It does not mean the proxy received or applied the update, because the protocol has no acknowledgement. If the connection closes while responses are buffered, those responses are dropped with the channel. On reconnect, a new mapper starts with an empty `m.sent` and compares it with the current snapshot once the tunnels are restored. Proxy-side node handling, WireGuard handshakes and DERP relaying are outside this path.

## Failure semantics

| `Enqueue` result                   | Meaning                         | Mapper action                                                                   |
|------------------------------------|---------------------------------|---------------------------------------------------------------------------------|
| `nil`                              | Chunk accepted                  | Record the chunk's peers in `m.sent`, then try the next chunk.                  |
| `ErrWouldBlock`                    | Queue full                      | Stop at this chunk and keep the rest unsent. Schedule a retry (`2891897bf4`).   |
| `connIO closed` or a context error | The connection is shutting down | Stop at this chunk and cancel any retry. A reconnect starts with a full resync. |

With partial acceptance, if chunk 1 of 2 is accepted and chunk 2 is rejected, only chunk 1's peers are recorded. The next attempt recomputes the diff, so it resends only what is still missing. Updates are per peer and hold the latest state, so the order of retried chunks does not matter.

How the code behaved before each fix:

- **Before `6776b4e40c`.** `bestToUpdate` wrote `m.sent` for every peer before any enqueue, and a rejected chunk ended the loop. Rejected changes counted as sent, so later diffs never included them. The loss lasted until that peer changed again or the connection reset.
- **After `6776b4e40c`, before `2891897bf4`.** Rejected changes stayed unsent, but the mapper only woke for a new snapshot or a heartbeat change. If nothing else arrived, the last rejected update stayed missing indefinitely.
- **After `2891897bf4`.** A full queue arms a timer, so the change is resent after the queue drains even when no new snapshot arrives.

## Retry, backoff and state

The mapper keeps two fields: `retry`, a `*quartz.Timer` that is nil when no retry is pending, and `retryDelay`, which is zero when everything has been accepted. The clock comes from the heartbeats object ([`newMapper`](./pgcoord.go#L743)).

| Event                                   | Action                                                                                    |
|-----------------------------------------|-------------------------------------------------------------------------------------------|
| Full queue, no timer pending            | Arm a timer at `retryDelay` (50 ms the first time), then double the delay, capped at 1 s. |
| Full queue, timer already pending       | Keep the existing timer. The delay does not grow.                                         |
| New snapshot or heartbeat while pending | Try right away from that snapshot. Add no timer.                                          |
| Timer fires                             | Recompute from [`getLatestMapping`](./connio.go#L260) and diff against `m.sent`.          |
| Every chunk accepted                    | Log once at info if an episode was active, then [`stopRetry`](./pgcoord.go#L847).         |
| Diff is empty                           | `stopRetry`, since nothing is outstanding.                                                |
| Closed connection or context error      | `stopRetry`.                                                                              |
| Mapper exits                            | A deferred `stopRetry` runs.                                                              |

While the queue stays full, retries come after 50, 100, 200, 400 and 800 ms, then every 1 s. These properties follow from the code:

- **No busy loop.** At most one timer is pending, and it waits at least 50 ms.
- **No wait for a free queue slot.** The mapper handles the timer in its own `select`. A querier worker can still wait for the mapper to finish computing a diff, but not for a slow proxy to drain its queue.
- **Bounded timer delay, not bounded delivery time.** The timer waits at most 1 s. Scheduling, computing the diff, queueing and transport can take longer. A full queue can reject the next attempt too.
- **Logging.** There is one warning (`response queue full, retrying peer updates with backoff`, with `unqueued_peer_updates`) per full-queue episode per connection. Repeats log at debug. A successful retry logs recovery at info. An empty diff clears the retry without that line.
- **Cost.** Each retry rebuilds the full diff for that connection, with work proportional to its tunnel peers. At the backoff cap, the timer triggers about once per second. New snapshots and heartbeat changes can trigger additional attempts at any time.

## Root amplifier: map order and semantic equality

Before `1259e54039`, [`Node.Equal`](../../tailnet/proto/compare.go#L6) marshaled both nodes and compared the bytes. Go protobuf marshaling does not promise a stable map entry order unless deterministic mode is set. `Node.DerpLatency` is a `map<string, double>`, and every snapshot unmarshals fresh nodes from the database. So an unchanged peer with two or more latency entries could compare unequal, and the mapper resent it with reason `update`.

The binder had already filtered no-ops with `gProto.Equal` in `nodesEqual`, so the database held stable rows. The mapper could reintroduce false changes on each comparison. `1259e54039` switches `Node.Equal` to `gProto.Equal`, which compares map contents regardless of order. The mapper does not ignore `AsOf`, but it does not need to: the binder skips writes that differ only in `AsOf`, so unchanged rows keep the same value.

The extra work multiplies. Tunnel and node changes can trigger a full snapshot for the proxy's mapper, even though the work queue coalesces pending keys. Before the equality fix, a snapshot could cause the mapper to resend a fraction of all existing peers, and each response has to cross one stream to the proxy. The checkpoint's comparator replay estimates the effect: for 1,300 unchanged peers with three latency keys plus one addition, the old comparator produced 527.7 spurious entries on average (189.4 KB), and protobuf equality produced zero (0.36 KB). Faster ramps produce more snapshots per second, and more existing peers make each one larger. A recomputed retry diff also carried the spurious entries, which fits Run 015's 189 to 579 pending updates per warning.

## Ramp speed and region

This section is reasoning that fits the evidence, not a measured causal chain.

- **Ramp speed.** A 4-minute mixed ramp spreads 60,003 stream starts over 4 minutes, about 250 per second on average. A 12-minute ramp averages about 83 per second. New proxy tunnels drive snapshot queries, and each snapshot grows with the peers already connected. With the same accounting and retry fixes, failures fell from 218 (Run 015, 4 minutes) to 14 (Run 016, 12 minutes). That is consistent with load that depends on rate. Pacing alone does not prove the mechanism.
- **Region.** A longer network round trip between a regional proxy and the primary coordinator could lower the throughput of a flow-controlled stream. If so, a replica on that path could fall behind first. Sending responses serially does not imply one round trip per response. Failures were concentrated in Asia in Runs 014, 015 and 016. All ten Asia DERP servers reported no queue drops during Run 015's warning window, which argues against DERP relay saturation.
- **Caveats.** Neither stream throughput nor round trip time was measured per proxy. Replica placement and other regional differences were not controlled. The checkpoint does not identify all 13 peers that warned in Run 015.

## Why the earlier fixes were not enough alone

- `6776b4e40c` fixed the accounting, but a retry still needed another event. Run 014 still logged 1,000 queue-full warnings and lost 490 streams.
- `2891897bf4` scheduled further attempts, but spurious diffs still competed for queue space. A resend could still miss the 60 s terminal deadline. Run 015 lost 218 streams with 1,678 warnings.
- `1259e54039` removed the amplifier, and Run 026 passed. The first two fixes are still required for a genuinely full queue, such as a slow consumer or real churn. Without them, the loss and stranding defects remain.
- `64b5c5a3bd` bounds the terminal probe's agent dial. It fixes a race in the probe, but it cannot deliver a peer the proxy never learned about.

## Evidence

### Local regression tests

Each test was run against the code before and after its fix.

| Test                                                                       | Before                                                | After                    |
|----------------------------------------------------------------------------|-------------------------------------------------------|--------------------------|
| `TestMapperResendsUnqueuedPeerUpdates` ([test](./mapper_internal_test.go)) | Fails at `330da94307`: all five subtests              | Passes from `6776b4e40c` |
| `TestMapperRetriesUnqueuedPeerUpdates` ([test](./mapper_internal_test.go)) | Fails at `81f26c5931`: no retry timer is ever created | Passes from `2891897bf4` |
| `TestNodeEqualDERPLatency` ([test](../../tailnet/proto/compare_test.go))   | Fails at `2891897bf4`: `unchanged peer 0`             | Passes from `1259e54039` |

A temporary behavioral check at `64b5c5a3bd` (not committed) filled the queue, sent one snapshot and drained the queue. The update was still missing 5 s later. The comparator replay figures above come from the campaign checkpoint and were not rerun for this note.

Commands for the current tree. The pgcoord tests in this package use a PostgreSQL test database through `dbtestutil`.

```sh
go test ./enterprise/tailnet/ -run 'TestMapper' -count=1
go test -race ./enterprise/tailnet/ -run 'TestMapper' -count=20
go test ./tailnet/proto/ -run 'TestNodeEqualDERPLatency' -count=1
go test -race ./enterprise/tailnet/... ./tailnet/proto/... -count=1
```

To replay the failures from the repository root, extract snapshots into fresh temporary directories and overlay only the regression tests. The three test commands should fail on the indicated assertions. Remove the temporary directories after inspection.

```sh
before_accounting=$(mktemp -d)
git archive 330da94307 | tar -x -C "$before_accounting"
git archive 6776b4e40c enterprise/tailnet/mapper_internal_test.go | tar -x -C "$before_accounting"
(cd "$before_accounting" && go test ./enterprise/tailnet -run TestMapperResendsUnqueuedPeerUpdates -count=1)

before_retry=$(mktemp -d)
git archive 81f26c5931 | tar -x -C "$before_retry"
git archive 2891897bf4 enterprise/tailnet/mapper_internal_test.go | tar -x -C "$before_retry"
git archive 1259e54039 tailnet/proto/compare_test.go | tar -x -C "$before_retry"
(cd "$before_retry" && go test ./enterprise/tailnet -run TestMapperRetriesUnqueuedPeerUpdates -count=1)
(cd "$before_retry" && go test ./tailnet/proto -run TestNodeEqualDERPLatency -count=1)
```

### Live scale runs

All four runs used 20,001 real workspaces and 60,003 mixed streams across three regions. Each terminal had a 60 s deadline. The numbers come from the scale campaign's recovery checkpoint and run ledger, which are kept outside this repository.

| Run | Ramp   | Primary build | Proxy build  | Streams passed    | Coordinator signal                                                                                                                                                             |
|-----|--------|---------------|--------------|-------------------|--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| 014 | 4 min  | `64b5c5a3bd`  | `64b5c5a3bd` | 59,513 (490 lost) | 1,000 queue-full warnings. Asia: 247 app HTTP 502s, 243 terminals unreachable (221 `no_handshake`, 22 `handshake_ok`).                                                         |
| 015 | 4 min  | `2891897bf4`  | `64b5c5a3bd` | 59,785 (218 lost) | 1,678 warnings for 13 peers from 18:54 to 19:01 UTC, 189 to 579 pending each. Asia lost 103 apps and 108 terminals, the US lost 1 app and 5 terminals, Europe lost 1 terminal. |
| 016 | 12 min | `2891897bf4`  | `64b5c5a3bd` | 59,989 (14 lost)  | 6 Asia app failures and 8 Asia terminals, with 8 `no_handshake` after 60 s.                                                                                                    |
| 026 | 4 min  | `1259e54039`  | `1259e54039` | 60,003 (0 lost)   | No queue-full or unreachable events in the ramp, and no deadline, capacity or pacing change.                                                                                   |

`64b5c5a3bd` already includes `6776b4e40c`. The comparison in this deployment happens on the primary coordinator, not on the regional proxy. The [in-memory coordinator](../../tailnet/peer.go#L107) also uses `proto.Node.Equal`. Do not compare warning counts directly between Runs 014 and 015: the retry change also changed the logging policy from individual enqueue failures to full-queue episodes.

## Limitations

- **No controlled comparison.** Run 026 was a fresh deployment with one build everywhere, not a randomized comparison against its parent. It is strong evidence of coordinator overload, not proof that every historical failure took this path.
- **Unexplained failures.** The 22 `handshake_ok` terminals and the 247 HTTP 502s in Run 014 were not traced individually. `no_handshake` means the proxy knew the peer but had not completed a WireGuard handshake. It does not say when the agent learned about the proxy, when either side applied the configuration, or whether relay packets arrived.
- **Slow consumers stay connected.** The retry mechanism does not close a connection just because its queue stays full. It keeps trying while there is a pending diff and the mapper remains active.
- **Response count, not bytes.** The queue limit counts responses, not bytes, so one large response uses the same slot as a small one.
- **`READY_FOR_HANDSHAKE` can be dropped.** It is still dropped silently when the queue is full. For peers marked as tunnel destinations, [the fallback timer](../../tailnet/configmaps.go#L757) is 5 s. That does not mean every proxy dial waits on this timer. No failure has been linked to a missing readiness message.
- **No 50k result.** There is no result at 50,000 workspaces.
