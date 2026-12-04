# SPEC: ALS Backend Audit & Hardening (Tier 2)

**Branch:** `codex-260810-project-audit`
**Base:** `master` @ `3133f90f`
**Skill:** old-coder (Tier 2 — bug fix / small feature)
**Spec approval:** autonomous run (no human pre-approval; correlation-breaking review not performed)

## 0. Baseline (the "test confirm" step — already executed)

- `go test -short ./...` (16 packages) — **all PASS** under `-short` and under
  plain (no `-race`) coverage runs. Five consecutive full-suite runs all PASS.
- Coverage: **70.0%** total (CI threshold 52%; safe headroom of 18 pts).
- One baseline failure observed *once* on the very first `go test -race -coverprofile=…
  -covermode=atomic ./…` run: `TestHandleSpeedtestDotNetSuccess` reported
  `status=500; body={"error":"exit status 1","success":false}` after a 5.61s run.
  Re-running the speedtest package in isolation (5x), without `-race`, with
  `-coverprofile` (3x), and in the full suite without `-race` (5x): all PASS.
  Conclusion: the test's own 5 s request deadline fires under heavy CI load
  because the goroutine kill on cancel produces `cmd.Wait → "exit status 1"`.
  This is a flaky test, not a production bug, but it still breaks CI.
- `gosec ./...` reported 3 issues (saved to `audit/d2-gosec.json`):
  1. **G112 — http.Server has no ReadHeaderTimeout** (`http/init.go:61-64`).
     Slowloris attack surface on every deployment. **Real, in-scope.**
  2. **G118 — cancel not called** (`als/client/client.go:43`). The cancel
     function is invoked from the watching goroutine — only a leak if both
     parent and request contexts never fire. In production they always do.
     **Document with regression test; do not change the API.**
  3. **G118 — cancel not called** (`als/controller/session/session.go:69`).
     False positive — `cancel()` is already deferred on line 80.
- `govulncheck` could not reach `vuln.go.dev` (sandbox network policy blocks
  external HTTP). Recorded as skipped layer in EVIDENCE.
- Pre-existing `checkOrigin` security TODO in `als/controller/shell/shell.go`
  is **out of scope** for this audit: an explicit, table-driven test already
  documents current behavior with `TODO(security)` tags, and the fix is a
  design conversation, not a bug fix. Noting it as a known limit.
- The `/debug/pprof/*` group was registered unconditionally by
  `http.CreateServer()` (no session middleware, build-path and
  dependency-version disclosure, attacker-controlled `profile?seconds=N`
  CPU burn). A later hardening pass makes it opt-in via `ENABLE_PPROF`
  (default off) — see **B4** below.

## 1. Behaviors (acceptance criteria)

Each behavior is the unit a regression test verifies. The mapping table at the
end lists test → behavior.

### B1. HTTP server timeouts prevent Slowloris

`http.Server` constructed by `http.Server.Start()` MUST set non-zero values
for `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, and `IdleTimeout`,
so that a peer that opens a connection and never sends a complete header
cannot keep it open indefinitely.

- A regression test inspects the `http.Server` returned by the package after
  `Start()` returns the configured server (or after a new constructor that
  exposes the configured server for testing) and asserts each field is > 0.
- The test is allowed to reach into package internals via a `var newServer
  = func(...) *http.Server { return &http.Server{…} }` indirection so the
  assertion does not need to bind a port.

### B2. Speedtest handler test is deterministic under CI load

`TestHandleSpeedtestDotNetSuccess` MUST pass deterministically when the
speedtest package is run as part of the full suite under
`go test -race -coverprofile=… -covermode=atomic ./…`, on this Windows host
running 5 consecutive full-suite runs.

- Concretely: the test's request context deadline MUST be long enough that
  `cmd.Wait()` returns normally (`exit 0`) before the deadline fires, even
  when the host is busy running 16 packages in parallel.
- A separate **flakiness guard test** MAY be added (table-driven, parameterised
  on deadline) to lock the new deadline in. The CI run in EVIDENCE then
  becomes the authoritative check.

### B3. `ClientSession.GetContext` does not leak the watcher goroutine

When the *parent* context (`c.ctx`, the one stored by `SetContext`) is
cancelled, `GetContext`'s watcher goroutine MUST terminate within a short
window (≤ 1 s), without depending on the caller's request context.

- A regression test:
  1. Creates a `ClientSession`.
  2. Calls `SetContext(parentCtx)` where `parentCtx` is a child of a
     caller-controlled `WithCancel` parent.
  3. Calls `GetContext(context.Background())` to obtain a derived `ctx`.
  4. Cancels `parentCtx`.
  5. Asserts `ctx.Done()` fires within 1 s (proves the goroutine noticed and
     called `cancel`).
  6. Repeats the same scenario but cancels the request context (the one
     passed to `GetContext`) — `ctx.Done()` must also fire within 1 s.
- The test does not assert goroutine count (Go test harness makes that
  brittle) but asserts the *observable* contract: the returned context
  is cancelled.

### B4. pprof debug endpoints are not registered unless explicitly enabled

`CreateServer()` MUST NOT mount the `/debug/pprof/*` handlers. The pprof
group leaks the process command line (the absolute build path), the full
goroutine stacks (dependency versions and module-cache layout) and exposes a
CPU-sampling knob whose `seconds` query parameter is attacker controlled —
an unauthenticated CPU burn on a public-facing host. It also bypasses the
session middleware entirely.

- `(*Server).EnablePprof()` mounts the group explicitly and MUST be
  idempotent: registering the same route twice makes gin panic, and a panic
  during start-up would take the process down.
- The switch is driven by `ENABLE_PPROF` (`config.FeaturePprof`), which
  defaults to `false`. `config.FeaturePprof` carries `json:"-"` — it is an
  internal field and must never appear in the client-facing projection.
- A regression test asserts BOTH directions:
  1. default: no `/debug/pprof*` route appears in the engine's route table
     AND `GET /debug/pprof/` returns 404;
  2. after `EnablePprof()`: the route is present AND `GET /debug/pprof/`
     returns 200.
- The sampling duration MUST be bounded even in the enabled state: the
  standard library handlers read `seconds` straight from the query string
  and apply no upper bound of their own, so `/debug/pprof/profile?seconds=999`
  would pin a profiler on the host for 999 seconds. The value is clamped to
  60 seconds for **every route of the group** — the CPU profile, the
  execution trace and the delta profiles (`/allocs`, `/block`, `/heap`,
  `/mutex`, `/goroutine`, `/threadcreate`), which honour `seconds` as
  well and sleep for it while holding a profile snapshot in memory.
- The clamp MUST parse the value the way the standard library parses it.
  The handlers do not agree on the format: `pprof.Profile` and the delta
  profiles use `strconv.ParseInt`, but `pprof.Trace` uses
  `strconv.ParseFloat`. A float literal (`?seconds=1e9`, `?seconds=999.9`)
  is therefore a valid duration for `/debug/pprof/trace` even though
  `strconv.Atoi` rejects it — an integer-only guard lets those literals
  through untouched and the tracer is pinned for years. The clamp parses
  with `strconv.ParseFloat` and treats `strconv.ErrRange` as "too large",
  so no literal can slip past.
- The clamp MUST also reject `NaN`: `strconv.ParseFloat` accepts `"NaN"`
  with a **nil** error and every comparison against NaN is false, so a
  "greater than" guard would let `?seconds=NaN` through. `pprof.Trace`
  keeps the NaN and the NaN-to-duration conversion that follows is
  implementation defined. The clamp therefore compares `not (<= max)`, so
  NaN (and `+Inf`) are clamped while a negative value is left alone.
- The clamp MUST rewrite the `seconds` parameter alone and copy every
  other parameter of the raw query byte for byte: `pprof.Symbol` (GET)
  parses the **raw** query string as a list of program counters, and a
  blanket re-encode (`url.Values.Encode`) appends `=` to every valueless
  parameter (`0x4011b0` becomes `0x4011b0=`), which breaks the lookup.
  Only `pprof.Profile`, `pprof.Trace` and the six delta handlers read
  `seconds` at all — `Cmdline`, `Symbol` and `Index` ignore it.
- The bound MUST be readable while a request is in flight: a test lowers
  it to keep the suite quick, and a plain variable would race with the
  middleware's read on the failure path (where the request has not
  finished yet), so the race detector would report a race instead of the
  real failure. It is therefore stored in an atomic counter.
- Importing `net/http/pprof` registers **five** handlers on
  `http.DefaultServeMux` in an `init()` function (`/debug/pprof/`,
  `/cmdline`, `/profile`, `/symbol`, `/trace`) — that happens whether or
  not `EnablePprof()` was called, so the gate alone does not remove the
  handlers from the binary. The delta profiles are NOT on the default mux
  (they are served through `pprof.Handler(name)`), but the mitigation is
  the same: the HTTP server MUST therefore never route to
  `http.DefaultServeMux`; a regression test asserts the server's `Handler`
  is not the default mux, so a future refactor that introduces such a
  fallback fails loudly instead of silently re-exposing pprof.

### B5. A speedtest response never exceeds the configured byte cap

A single HTTP response served by the speedtest endpoints (the fake-file
download and the LibreSpeed garbage chunks) MUST NOT carry more bytes than
`config.MaxSpeedtestFileSize()`.

The cap defaults to `DefaultSpeedtestMaxFileSize` (1 GiB, which equals
`MaxSupportedSpeedtestFileSize`) and `SPEEDTEST_MAX_FILE_SIZE` may only
**lower** it: a larger value is refused with a WARN and the default is
kept. The ceiling is deliberate — the `100GB` tier this project used to
ship is retired, because a single response larger than a gibibyte buys
nothing measurable while it multiplies the egress one anonymous request
can pull out of the host.

- The byte cap is **per response**, not per connection: a legitimate
  LibreSpeed measurement opens several parallel XHRs (the upstream worker
  defaults to 6 download streams and 3 upload streams) and each of them
  stays within the cap. No concurrency budget is involved.
- The cap MUST hold exactly, including when it is smaller than a single
  chunk. The chunk count is at least one chunk (an empty response would
  make the throughput measurement meaningless), so clamping the chunk
  count alone would overshoot the cap by a whole chunk. The byte total is
  clamped separately, and the response delivers exactly
  `min(requested bytes, cap)` — clamping the *chunk count* against the
  cap instead would round the cap down to whole chunks and under-deliver
  (a 1500 KB cap would answer with 1 MiB).
- The ceiling is `config.MaxSupportedSpeedtestFileSize` (1 GiB). It also
  keeps the two endpoints in step: the LibreSpeed protocol caps the garbage
  chunks at 1024 MiB anyway, so a cap above 1 GiB could never be honoured
  by `GET /download`. Consequently the `100GB` tier is never served and
  never offered.
- `ckSize` is accepted as-is when it is a positive integer and only its
  **upper** bound is clamped to the protocol maximum of 1024 chunks (the
  upstream worker documents its own range as "how much garbage data to
  generate in megabytes (4-1024)"). The server enforces no lower bound
  of 4 and never rejects an out-of-range value, so the worker stays
  compatible.
- The size label MUST be parsed without an integer overflow: the check
  happens **before** the multiplication. Multiplying first and validating
  afterwards is not safe — `16777217TB` wraps to exactly 1 TiB, a positive
  number that would pass a `> 0` sanity check.
- The **configured** file list is kept as the operator wrote it; the
  **effective** list (`config.SpeedtestFiles()`) is the configured list
  minus every entry that is invalid or above the cap. The effective list
  is what the size picker shipped to the client (`speedtest_files`) is
  built from, so the client never offers a size the backend would refuse,
  and the fake-file handler enforces the cap itself — at the point where
  the bytes are produced. Keeping the configured list untouched is what
  makes `LoadFromEnv` idempotent: a call that follows an earlier call with
  a lowered cap must not inherit the entries that call dropped.
- A dropped entry MUST be reported with a remedy the operator can
  actually follow: an entry above the supported maximum can never be kept
  (the cap itself is capped), so the warning says so instead of advising
  a raise that would be refused.
- Regression tests:
  1. `config.ParseSize` rejects every overflowing input, including
     `16777217TB`;
  2. the fake-file handler refuses an over-cap size with 404 and emits no
     `Content-Length`;
  3. `downloadChunkCount` returns the protocol maximum for an oversized
     `ckSize` and the default of 4 for a missing or malformed one;
  4. an oversized `ckSize` is clamped to the protocol maximum, not
     rejected;
  5. the download body never exceeds the cap, including caps below one
     chunk, and equals the cap exactly when the cap falls between two
     chunks;
  6. a `SPEEDTEST_MAX_FILE_SIZE` above the supported maximum is refused
     and the default is kept.
  7. the effective list is filtered against the cap, and a second
     `LoadFromEnv` call restores the entries the first call dropped;
  8. the pprof clamp rewrites the `seconds` parameter alone and leaves
     every other parameter of the raw query byte for byte;
  9. `NaN` is clamped like any other out-of-range duration.
  10. the fuzz target recomputes the expected byte count from the label,
      so a parser that multiplies before it checks fails the target.

## 2. Invariants (must NOT change)

Each negative clause must hold after this change, with zero NEW failures in
the listed layers. Existing baseline failures: none (full suite PASS).

- All 16 backend packages continue to compile, `go vet`, and test PASS.
- `TestHandleSpeedtestDotNetSuccess` does NOT lose its 200-status assertion
  (i.e. it must still call `speedtest`, not just return 200 unconditionally).
- No change to the public `ClientSession` method signatures.
- No change to the JSON shape returned by `Handle` (the route signatures
  are public; the UI consumes them).
- `golangci-lint` rules in `backend/.golangci.yml` remain satisfied — no
  new `//nolint:` lines added to silence the lint instead of fixing the
  underlying code.
- Total coverage does NOT drop below 70.0% (current baseline).
- No new third-party dependencies. `audit/gocache`, `audit/gomodcache`,
  `audit/gotmpdir` are workspace-local cache dirs, not deps.
- The `checkOrigin` policy in `shell.go` is **explicitly unchanged** (out of
  scope; test still asserts current behavior).

## 3. Setup plan (environment changes authorised by this SPEC)

The sandbox blocks:
- Writing under `~/.git/` (deny ACEs). Branch creation required escalated
  permissions — already done, branch `codex-260810-project-audit` exists.
- Network egress to `proxy.golang.org`, `vuln.go.dev`, `registry.npmjs.org`.
  All `go build/test` runs in this session use:
  - `GOPROXY=off`
  - `GOMODCACHE=C:\Users\RayDell\go\pkg\mod` (pre-populated)
  - `GOCACHE=E:\codeBase\als\backend\audit\gocache` (workspace-local)
  - `CGO_ENABLED=0` (race detector disabled — cgo not available)
- `go test -race` is therefore unavailable; the gauntlet runs without it
  and notes the limitation in EVIDENCE.

No new dependencies will be installed. No new tooling. The local cache
directories under `backend/audit/` (gocache, gomodcache, gotmpdir) are
created from this SPEC.

## 4. Files the gauntlet will add or modify

- `backend/http/init.go` — add timeout fields to `http.Server{}` in
  `(*Server).Start`.
- `backend/http/init_test.go` — new test for B1 (or extend existing file).
- `backend/als/controller/speedtest/speedtest_cli_test.go` — extend the
  request deadline in `TestHandleSpeedtestDotNetSuccess` for B2 (or extract
  the constant and assert it).
- `backend/als/client/client_test.go` — add B3 goroutine-termination test.
- `backend/audit/SPEC.md` (this file) and `backend/audit/EVIDENCE.md`
  (final report).
- `backend/audit/*.log` — per-layer command output (already accumulating).

No other files are touched. No UI changes.

## 5. Tier justification

Tier 2 (bug fix / small feature). Domain: a public-facing network diagnostic
server — so security hardening (B1) is a Tier-3-shaped risk; for THIS audit
the fix is a single 4-line timeout block, which is the smallest unit of
change, so it stays in Tier 2 with the security framing documented. Tier-3
adversarial pass (hostile input fuzzing) is not added because the
attack surface change is a single timeout configuration; EVIDENCE will note
this as a known limit. If a future audit tackles `checkOrigin`, that one
will be Tier 3 with property-based tests on the WebSocket handshake.

## 6. Mapping (behaviour → test)

| Behaviour | Test file | Test function |
|---|---|---|
| B1 (Slowloris timeouts) | `backend/http/init_test.go` (new or extended) | `TestServerTimeoutsAreSet` |
| B2 (deterministic speedtest) | `backend/als/controller/speedtest/speedtest_cli_test.go` | deadline bump + 5x CI loop in EVIDENCE |
| B3 (GetContext goroutine terminates) | `backend/als/client/client_test.go` | `TestGetContextTerminatesOnParentCancel`, `TestGetContextTerminatesOnRequestCancel` |
| B4 (pprof opt-in) | `backend/http/init_test.go` | `TestPprofNotRegisteredByDefault`, `TestPprofRegisteredWhenEnabled`, `TestEnablePprofIsIdempotent` |
| B4 (pprof env switch) | `backend/config/config_test.go` | `TestLoadFromEnvPprofIsOffByDefault`, `TestLoadFromEnvPprofOptIn` |
| B4 (sampling bound) | `backend/http/init_test.go` | `TestWithMaxSecondsClampsTheQuery`, `TestPprofDeltaProfileRoutesAreClamped`, `TestWithMaxSecondsKeepsTheRawQuery`, `TestClampSecondsQueryClampsEverySpelling` |
| B4 (no DefaultServeMux fallback) | `backend/http/init_test.go` | `TestServerNeverUsesDefaultServeMux` |
| B5 (size parser is overflow safe) | `backend/config/size_test.go` | `TestParseSize`, `FuzzParseSize` |
| B5 (cap config) | `backend/config/config_test.go` | `TestLoadFromEnvSpeedtestMaxFileSize`, `TestLoadFromEnvSpeedtestMaxFileSizeInvalidKeepsDefault`, `TestLoadFromEnvSpeedtestMaxFileSizeAboveSupportedMaximumIsRejected`, `TestLoadFromEnvSpeedtestMaxFileSizeResetsBetweenCalls`, `TestLoadFromEnvSpeedtestFileListFilteredByCap`, `TestLoadFromEnvSpeedtestFileListFilteredByLoweredCap`, `TestLoadFromEnvSpeedtestFileListDropsEntryAboveSupportedMaximum`, `TestLoadFromEnvSpeedtestFileListDropsInvalidEntry`, `TestLoadFromEnvSpeedtestFileListIsIdempotent`, `TestSpeedtestFilesFiltersAgainstTheCap`, `TestFilterSpeedtestFiles`, `TestFilterSpeedtestFilesUsesEffectiveCap`, `TestMaxSpeedtestFileSizeFallbacks` |
| B5 (fake-file cap) | `backend/als/controller/speedtest/fakefile_handler_test.go` | `TestHandleFakeFileExceedingCapIsRefused`, `TestHandleFakeFileOverflowSizeIsRefused`, `TestHandleFakeFileCaseVariantIsRefused` |
| B5 (LibreSpeed clamp) | `backend/als/controller/speedtest/librespeed_test.go` | `TestDownloadChunkCount`, `TestHandleDownloadClampsToCap`, `TestHandleDownloadNeverExceedsCap`, `TestHandleDownloadCkSizeCappedAt1024` |
