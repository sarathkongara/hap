# Bridge resilience spec — system software standard

These bridges are system software, not applications. They run unattended
for months on Nemo, in front of sleeping hubs, DHCP-moving devices,
blackholed cloud connections, and partial network failures. Every
bridge (fan, govee, ring, homeconnect, network/pxe) and the shared
hap/bridgekit library must meet this spec. A failure in any upstream
device, cloud, hub, or network path must degrade one device or one
function — never the bridge, never HomeKit, never the process.

## 1. No crash on upstream failure
- No panic, log.Fatal, or os.Exit on any network/device/cloud error,
  malformed payload, or unexpected state. Recover at goroutine
  boundaries where a panic is conceivable; log structured and continue.
- Malformed input (truncated frames, bad JSON, absurd lengths, fuzzed
  bytes) is dropped, never fatal. Length fields are bounds-checked
  before allocation.
- Startup with upstream down still serves HomeKit with last known /
  cached state; upstream joins when it appears.

## 2. Deadline on every IO
- Every dial, read, write, HTTP request, DNS/mDNS operation, subprocess,
  and channel wait has a bounded deadline/context. No unbounded
  context.Background() on a network path.
- Characteristic handlers never block on upstream: optimistic state +
  event first, confirmation on a worker channel with timeout.

## 3. Dead-peer detection (socket options)
- All TCP (dialed and accepted): SO_KEEPALIVE with short idle/interval/
  count, TCP_USER_TIMEOUT bounding unacked data, TCP_NODELAY.
  A peer that slept, moved IP, or vanished behind NAT/firewall state
  expiry is closed in seconds, not retransmit-backoff minutes.
- Application heartbeat/silence detection where the protocol has one
  (Tuya frames, SSE idle, websocket ping); silence past a bound forces
  reconnect, not indefinite waiting.

## 4. No pooled-connection wedge
- HTTP clients: HTTP/1.1 (no single HTTP/2 connection multiplexing all
  requests into a blackhole), response-header timeout, short idle
  lifetime, bounded idle pool, resilient dialer. A dead pooled
  connection is discarded and redialed automatically.

## 5. Reconnect: backoff + jitter + circuit breaker
- Every reconnect/rediscovery loop: exponential backoff with jitter,
  capped, reset only after a sustained healthy period. No busy loop,
  no fixed-interval hammering of a down service.
- Repeated failure opens a circuit breaker: stop trying for a bounded
  cool-down, serve cached state, probe once, close on success.
- Retries are bounded and idempotency-aware; superseded writes
  coalesce latest-wins instead of replaying stale commands.

## 6. Rediscovery and IP change
- Device addresses are proofs with a freshness bound, not facts.
  Stale proof, failed send, or status timeout marks the address stale
  and triggers throttled rediscovery; IP moves are logged and tracked
  by stable identity (MAC/device id/hostname), never by IP alone.
- mDNS advertises only addresses the bridge actually listens on
  (IPv4-pinned, no AAAA without a listener); listener sockets rebind
  with backoff after network reconfiguration instead of going deaf.
- Periodic rediscovery runs regardless of failures, so devices that
  appear, wake, or get LAN control enabled join without restart.

## 7. Sleep/wake and hub churn
- Hub sleep, phone absence, and secondary-hub churn must not stall
  the active hub: per-session bounded event queues with write
  deadlines, drop-and-close on a stalled session, keepalive so dead
  sessions die.
- Device sleep is a normal state: cached state served, writes queue
  or fail bounded with revert, wake triggers resync.

## 8. Partial failure degrades per-device
- One dead device/cloud endpoint never blocks other devices: concurrent
  per-device refresh, per-device workers/queues, per-device pending
  guards. Whole-bridge state is never held hostage by one upstream.

## 9. State resync without revert
- Optimistic writes are pending-guarded: stale polls/echoes cannot
  revert them; matching echo starts a grace, superseded echoes are
  ignored, genuine failure reverts with an event.
- On reconnect/rediscovery, state resyncs from upstream once, then
  events/polls maintain it. Same-value writes still reach handlers
  where current-vs-target can diverge.

## 10. Bounded resources
- Bounded goroutines (no goroutine per poll tick accumulating), bounded
  queues with drop-and-log, bounded buffers/allocations from network
  input, connection/body always closed, timers/tickers stopped.
- Leak checks: goroutine/connection counts stable across reconnect
  cycles in tests where feasible.

## 11. Health visibility
- Structured logs for: connect/disconnect/reconnect with backoff,
  rediscovery and IP moves, stale marking, circuit open/close,
  write apply/confirm/revert timings, poll failures with duration.
- A health surface (journal at minimum) distinguishes "bridge up,
  upstream down, serving cached" from "bridge wedged".

## 12. Graceful shutdown / restart recovery
- SIGTERM drains bounded, closes listeners/sessions, persists only
  intended state. Restart recovers pairing/config untouched, resyncs
  upstream, re-advertises mDNS, no manual intervention.
- Binary-only deploys: configs/pairings/state preserved, backup +
  rollback ready, one bridge restarted at a time.

## 13. Fault-injection proof
Each bridge ships tests simulating: dropped/blackholed connection,
device IP move, stale echo after optimistic write, malformed input,
upstream timeout during write, reconnect after outage, queue-full
drop. Live proof after deploy: journal + socket state + hub session,
then user phone test. Simulated failure must never toggle real
devices.

## Per-bridge gap table (2026-12-20 profile)

| Bridge | Already resilient | Gaps vs spec |
|---|---|---|
| Shared hap/bridgekit | Async writes, per-session event queues + write deadlines, IPv4-pinned mDNS, pending guard, FIFO worker | Keepalive period only (no user-timeout/probe tuning) → fixed 586667c; no shared transport/backoff → added; mDNS re-advertise on Nemo IP change not handled (bind IP fixed in config; restart required) |
| Fan (Tuya) | Reconnect backoff+jitter, heartbeat silence detection, read/write deadlines, coalescing + sequence-tagged pending guard | Device IP hardcoded in config, no rediscovery on IP move; no TCP_USER_TIMEOUT; in-flight fix awaiting Sarath retest — do not redeploy yet |
| Govee (LAN+cloud) | 60s rediscovery ticker, throttled rescan on unknown device, concurrent per-light refresh, 1s status bound, 429 retry-after | Stale IP trusted forever, status timeout did not trigger rescan, UDP listener death was permanent, cloud client default pooled transport → fixed in resilience branch |
| Ring (cloud) | HTTP/1.1 bounded transport + idle discard (PR #4), same-value passthrough, poll tickers, snapshot bound | Startup-only camera/device discovery (new camera needs restart), TCP socket options in-flight separately, websocket/location stream resilience to verify; awaiting Sarath heat retest — do not redeploy yet |
| HomeConnect (cloud) | SSE reconnect exponential backoff, 90s SSE idle bound, per-request contexts, 5xx/429/auth retry, rate limiter | Transport header timeout 30s + idle 90s + HTTP/2 pooled wedge risk, no dialer dead-peer opts, backoff without jitter → resilience branch |
| Network/PXE + Scissors | Scissors rediscovery by SSH hostname on toggle, cached IP, bounded SSH/PS/health timeouts, pending guard on refresh | Health refresh trusts cached IP only (DHCP move = tile wrong until toggle), health client default transport, SSH no ServerAlive, scan candidate verification sequential → resilience branch |
