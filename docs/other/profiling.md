---
title: Profiling
weight: 8
---

## Capture Go profiles from a running backend

macOS `sample` loses most Go call stacks. To see which ocman functions use CPU
or memory, start ocman with a loopback profile listener. It is off by default:

```sh
ocman -pprof-addr 127.0.0.1:6060
# or, for example with a dev target or a login item:
OCMAN_PPROF_ADDR=127.0.0.1:6060 ocman
```

`startup.pprof-addr` in the [configuration file](../configuration/file.md) works
too. The setting is read at startup, so enabling it needs a restart. The log then
shows `Go profile listener started`. If the port is in use, or
is the one configured for the dashboard, MCP or (outside desktop mode) remote
access, ocman logs a warning and runs without profiling.

For an idle CPU profile, close dashboards and let ingestion settle first. Then
record at least a minute, because an idle process yields few samples:

```sh
curl -fsS -o idle-cpu.pprof 'http://127.0.0.1:6060/debug/pprof/profile?seconds=60'
go tool pprof -top idle-cpu.pprof         # functions by their own CPU
go tool pprof -top -cum idle-cpu.pprof    # functions including their callees
go tool pprof -peek 'pread|Pread' idle-cpu.pprof  # callers of file reads
go tool pprof -http=127.0.0.1:0 idle-cpu.pprof    # flame graph in a browser
```

The `Total samples` percentage in the header is the average use of one core.
`go tool pprof` can also fetch a profile itself:

```sh
go tool pprof -top 'http://127.0.0.1:6060/debug/pprof/profile?seconds=60'
```

| Path under `/debug/pprof/` | Contents |
|---|---|
| `profile?seconds=N` | CPU, 30 seconds by default and 300 at most. One capture at a time. |
| `heap` | Live memory as of the last garbage collection. |
| `allocs` | All allocations since startup. |
| `goroutine` | Goroutine stacks; add `?debug=2` for readable text. |

To see what an idle process allocates, take two snapshots and compare them:

```sh
curl -fsS -o before.pprof http://127.0.0.1:6060/debug/pprof/allocs
sleep 60
curl -fsS -o after.pprof http://127.0.0.1:6060/debug/pprof/allocs
go tool pprof -top -sample_index=alloc_space -base before.pprof after.pprof
```

The listener accepts only loopback addresses and is separate from the dashboard,
MCP and remote-access listeners. It rejects requests made by web pages and
unknown `Host` names. It has no password, so any user on the machine can read
profiles, which reveal function names and build paths. Turn it off when you are
done and do not put a proxy in front of it. The command line and environment are
not served. Mutex and block profiling stay off because they slow every lock.

### Memory outside the Go heap

SQLite allocates through `modernc.org/memory`, which Go profiles do not show. On
macOS, compare the whole process with Go's own share to see how much is left:

```sh
pid=$(lsof -tnP -iTCP:6060 -sTCP:LISTEN)
footprint -p "$pid" | head -3
curl -fsS 'http://127.0.0.1:6060/debug/pprof/heap?debug=1' | grep -E '# (Sys|HeapReleased) ='
```

`Sys` minus `HeapReleased` belongs to Go. Most of the rest is SQLite, mainly page
caches: each connection keeps up to its own `cache_size`. Expect this to grow
after a start until the caches are full.

On January 2, 2027 a process of 1.1 GB had roughly 600 MB outside Go. A
disposable program ran ocman's own pools and queries against a 1.8 GB synthetic
history. Memory levelled off once the caches were full, so this was not a leak,
but `modernc.org/memory` v1.12.1 inflated it in two ways. It rounded every 4 KiB
page plus its bookkeeping up to 8 KiB, and on macOS it never returned freed
memory to the system. v1.13.2 fixes both. Same work, Apple silicon:

| Footprint | v1.12.1 | v1.13.2 |
|---|---:|---:|
| Full caches, 52,274 cached pages in both | 551 MB | 345 MB |
| Connections recycled every 5 s, most memory free | 393 MB | 106 MB |

With v1.12.1, changing one setting at a time gave 544 MB as the baseline, 205 MB
with 4 MB caches instead of 16 MB, 329 MB with at most two connections per pool,
and 546 MB with temporary storage in files. `soft_heap_limit` had no effect.
Those settings were left as they are.

## Mobile conversation open

Run the dedicated cold-open benchmark against the regular production build,
not the React profiling build used by the interaction benchmark. Save the
baseline bundle before editing so the same benchmark can exercise both builds.

```sh
# On the baseline worktree, then on the candidate worktree:
cd frontend
pnpm install --frozen-lockfile
pnpm build

# In the candidate frontend, point OPEN_DIST at each build's static directory:
OPEN_DIST=/path/to/baseline/internal/webui/static PERF_LABEL=baseline \
  pnpm exec playwright test -c playwright.open.config.ts
PERF_LABEL=candidate pnpm exec playwright test -c playwright.open.config.ts
node perf/compare-open.mjs ../tmp/perf/{baseline,candidate}.json
```

The benchmark serves the built files and synthetic API responses over a
loopback HTTP server. No Ocman backend, agent or database runs. Chromium
emulates a Pixel 7 at 4× CPU slowdown, 150 ms latency, 1.6 Mbit/s down and
0.75 Mbit/s up. Each trial starts in a fresh browser context with service
workers blocked. The Home trial opens `/` on mobile and taps a real session
link as soon as it is actionable; it does not wait for background preloads.
The fixtures contain 12 or 150 messages with prose, Markdown, code and
tool output. The API fixture respects the real client's history page size.

Content time ends at the first animation frame in which the latest fixture
answer is visible inside the thread viewport. Composer time ends when the
real textarea is visible and editable. The benchmark then checks that it
accepts a reply, keeps focus and offers an enabled Send button. Neither a
skeleton nor a session title counts as conversation content.

The JSON records resource timings. Byte totals use the browser's transfer
sizes (gzip body plus HTTP overhead) for completed requests through the later
of content and composer readiness. The Home column counts requests completed
before the tap; the remaining columns separate frontend and API bytes after
the tap (or from navigation in the direct trial). These are not whole-page
byte totals: they exclude streaming responses and requests still in flight.
Set `OPEN_RUNS` to change the default seven trials per case. Add
`OPEN_PROFILE=1 OPEN_RUNS=1` for separate CPU profiles in `tmp/perf/`.

Against `10443c502`, the baseline waterfall waited for auth before requesting
the conversation code, then waited for that code before requesting history.
Mounting already-collapsed edit rows also downloaded about 140 kB of diff
code. Loading a diff only on expansion removed that work. Direct conversation
URLs now start downloading route code alongside draft hydration and auth;
the route's data requests still wait for auth. The transcript and composer
still use the same route and live session state.

In the 150-message direct case, the diff-only build moved first content to
5.74 s (three trials). Warming the route moved the history request about
0.2 s earlier. The auth response itself completed later in the throttled
trace while sharing the link with route downloads. This is a measurement of
opening an accessible conversation, not time to the login screen.

Seven production-build trials per case on an Apple M4 Max and Chromium
156.0.8078.4 gave these medians. Both builds were based on `10443c502`,
before the follow-up was rebased onto newer main:

| Open | First readable content | Editable composer |
| --- | ---: | ---: |
| Direct, 12 messages | 6.48 s → 5.32 s | 5.63 s → 5.32 s |
| Direct, 150 messages | 6.57 s → 5.58 s | 5.81 s → 5.58 s |
| From Home, 12 messages | 3.74 s → 2.81 s | 2.83 s → 2.81 s |
| From Home, 150 messages | 3.93 s → 3.07 s | 3.12 s → 3.08 s |

| Open | Frontend transfer | API transfer |
| --- | ---: | ---: |
| Direct, 12 messages | 865 → 705 kB | 11.4 → 10.1 kB |
| Direct, 150 messages | 865 → 705 kB | 15.1 → 14.1 kB |
| From Home, 12 messages | 516 → 356 kB | 6.5 → 6.8 kB |
| From Home, 150 messages | 516 → 356 kB | 10.1 → 10.1 kB |

Home transferred about 389–391 kB before the tap on both builds. The
50% timing goal was not met: the direct opens improved by 15–18% and the
Home taps by 22–25%. The app entry and conversation JavaScript still
dominate the cold path. The smaller API byte totals on some cases reflect
the earlier measurement cutoff, not smaller history responses.

## Draft list and archived setup reads, January 1, 2027

Each visible dashboard lists drafts every five seconds. The list read the
submitted request of every finished draft, attachments included, and then
dropped it. On one daily-driver database that was 54 MB of requests in 1,097
finished drafts per poll. SQL now omits those columns; the response is the same.

`ArchivedSetupIDs` runs for every sidebar page. SQLite drove it from the archive,
so it read every archived session even with no setup in flight. It now starts
from the drafts and reads the archive only when one is in flight.

Apple M4 Max, temporary databases, `-benchtime=1s`, one run each while other
work was running on the machine:

| Read | Data | Before | After |
|---|---|---:|---:|
| Draft list | 1,100 finished drafts of 49 kB | 50.6 ms, 110 MB | 14.8 ms, 1.5 MB |
| Archived setups | 1,100 drafts, 24,000 archived | 7.7 ms | 0.19 ms |

With one setup in flight, the archived setup read still scans the archive: about
5 ms for 24,000 archived sessions and 0.3 ms for 1,000 in a later run.

The remaining list time is probably SQLite stepping over the large requests to
reach the columns stored after them. Cost and plan tests failed before the change.
These are read timings, not a measured backend CPU reduction.

```sh
go test ./internal/sessionlifecycle -run 'TestDraftList|TestArchivedSetup' -count=1
go test ./internal/sessionlifecycle -run '^$' -bench 'DraftList|ArchivedSetupIDs'
```

## Claude session ownership lookups, January 1, 2027

`readOwnedSession` read and decoded all of `claude-sessions.json` to find one
session. The sidebar worker does this for every observed Claude session twice a
second, and session listings do it once per row, so the cost grew with every
session ocman ever launched.

A lookup now compares the file with the last decoded copy and decodes it only
when the content differs. It still reads the whole file, because reused inodes
and coarse mtimes can hide another supervisor's write.

Apple M4 Max, 1,365 synthetic sessions, `-benchtime=1s`, one run each while
other work was running on the machine:

| Lookup in unchanged ownership | Before | After |
|---|---:|---:|
| Time | 923 µs | 43 µs |
| Allocated | 892 KB, 4,156 allocs | 249 B, 3 allocs |

The allocation test failed before the change, with 1,525 allocations per lookup
for 500 sessions. These are lookup timings, not a measured backend CPU
reduction.

```sh
go test ./internal/platforms/claude/provider -run 'TestOwnedLookup' -count=1
go test ./internal/platforms/claude/provider -run '^$' -bench '^BenchmarkOwnedProjectRoot$'
```

## Sidebar flags read by shown row, December 23, 2026

`state.DB.SidebarFlags` read every row of `seen_session`, `archived_session`,
`pinned_session` and `archived_project` to decorate at most a few hundred rows.
It ran for each sidebar page, `/api/sessions/notify` read and Web Push snapshot
with a remote owner or a switched conversation, and for each running count with
a remote owner. The cost grew with every session ever seen or archived.

Fixes:

- `SidebarSticky` first reads only the pinned and snoozed identities, which
  owners need before they build a page. Migration v142 appends a partial index
  on active snoozes, because they share `archived_session` with every archive.
- `SidebarFlags` now takes the identities of the returned rows and their
  projects, and seeks each by primary key in one statement. It runs after the
  owners answer and before the `since` filter, which depends on the flags.
- The running count reads only the sticky identities; it never used the rest.

Apple M4 Max, production driver, temporary databases, one fake remote owner
returning 500 rows that all have seen and archive flags. Base and candidate
binaries ran alternately, five times each at `-benchtime=60x`; other work was
running on the machine. Medians:

| Read | History (seen / archived) | Before | After |
|---|---:|---:|---:|
| 500-row page | 6,054 / 19,451 | 21.7 ms, 12.5 MB, 307k allocs | 9.3 ms, 1.2 MB, 13.6k allocs |
| 500-row page | none | 1.05 ms, 1,465 allocs | 2.00 ms, 2,083 allocs |
| Running count | 6,054 / 19,451 | 14.5 ms, 11.7 MB, 306k allocs | 0.020 ms, 6 KB, 95 allocs |
| Running count | none | 0.029 ms, 140 allocs | 0.020 ms, 95 allocs |

A page over an empty history costs about 1 ms more, for passing 500 keys to
SQLite. In a CPU profile of the candidate page with history, the flag read was
12% of samples. `ArchivedSetupIDs`, a separate read that still scans
`archived_session`, was 48% and is unchanged here. These are read timings with
no real owner query, not a measured backend CPU reduction.

The cost test failed before the change: with 5,000 seen and 5,000 archived rows,
a one-row page went from 378 to 120,016 allocations and the running count from
69 to 119,700. Plan tests require the primary-key seeks and the snooze index,
with and without planner statistics.

```sh
go test ./internal/state -run 'TestSidebarFlag|TestSnoozedSessionIndex' -count=1
go test ./internal/server -run 'TestSidebar(RemoteFlags|RemoteConversation|FlagCost)' -count=1
go test ./internal/state -run '^$' -bench '^BenchmarkSidebarPreferences$' -benchtime=300x -count=5
go test ./internal/server -run '^$' -bench '^BenchmarkSidebarRemoteFlags$' -benchtime=60x -count=5
```

## Change outbox watermark read and pruning, December 4, 2026

`change_outbox` grew forever and had no index beyond its AUTOINCREMENT
sequence. The projects-index invalidation watermark (`statev2.ProjectVersion`)
was a sequence-desc scan that stopped at the first row of the reading owner,
so an owner whose own traffic stopped walked every newer interleaved row of
every other owner. The read gates the durable projects cache, and a
mismatch reruns the per-session `Projects()` aggregate.

Fixes:

- Migration v27 appends `change_outbox(instance_id, sequence)`. The owner
  reader now takes the maximum of each owned instance's newest row - one
  covering-index seek per instance - instead of scanning shared history. The
  plan test locks `SEARCH c USING COVERING INDEX change_outbox_instance` and
  rejects the table scan and the temporary sorter.
- The scheduled raw-retention worker also prunes the outbox. A row is
  deletable only while its own instance has a strictly higher row, so the
  newest row per instance, per owner and global survive; `ProjectVersion`
  for any owner is unchanged by pruning (either still the same value, or a
  still-correct higher one). Deletion runs oldest-first at 5,000 rows per
  `DELETE` and four statements per pass, yielding between statements when
  ingestion holds the writer. A failed pass reports through
  `module.ReportError`, so the Background task receipt fails with it.

Apple M4 Max, production driver, temporary WAL databases, interleaved runs
at `-benchtime=200x -count=3` (drain: `-benchtime=1x`). Fixture: 8 owners x
4 instances, interleaved outbox rows, watermark read for the owner whose
traffic stopped at 10% of the stream:

| Outbox rows | Lagging-owner watermark read | Prune drain | Caught-up pass |
|---:|---:|---:|---:|
| 50,000 | 12.9–13.1 ms → 16.3–18.0 µs | ~110 ms (first pass) | 39.9–41.5 µs |
| 200,000 | 53.0–54.7 ms → 16.8–18.9 µs | ~456 ms (first pass) | 39.4–40.6 µs |

The read is now instance-sized rather than traffic-sized; before, it scaled
linearly with total outbox rows. Drain numbers cover the full first catch-up
(49,968 and 199,968 prunable rows at ~2.2 µs per row across 10–40
separately journalled statements); a running server removes at most 20,000
rows per 5-minute pass. These are read timings and sweep costs, not a
measured backend CPU reduction. The plan test failed before the migration,
and retention tests pin the per-owner watermark invariant, the per-statement
budget, single-row and empty no-ops, and invalidation by a fresh commit.

```sh
go test ./internal/statev2 -run 'TestProjectVersionSeeks|TestOutbox' -count=1
go test ./internal/statev2 -run '^$' -bench '^BenchmarkProjectVersionRead$' -benchtime=200x -count=3
go test ./internal/statev2 -run '^$' -bench 'BenchmarkOutboxPrune/.*caught-up' -benchtime=200x -count=3
go test ./internal/statev2 -run '^$' -bench 'BenchmarkOutboxPrune/.*-drain' -benchtime=1x -count=3
```

## Codex history poll, January 2, 2027

A `codex app-server` child used about 20% of a core while idle: 2.3–2.6
CPU-seconds every 30 seconds. Each history poll listed every thread to compare
versions. `thread/list` returns 25 threads by default and 100 at most, and
sorted by update time it walks and stats every rollout file for each page. The
cost was therefore the number of pages times the number of files.

Codex CLI 0.180.0 with a temporary home of 2,700 active and 300 archived
synthetic threads, Apple M4 Max. CPU is that of the app-server process, averaged
over 2 complete listings and 20 idle polls:

| Listing | Requests | App-server CPU | Response |
|---|---:|---:|---:|
| Every poll, before | 120 | 1.97 s | 3.01 MB |
| Idle poll, after | 2 | 0.026 s | 0.05 MB |
| Complete, every ten minutes, after | 30 | 1.21 s | 3.00 MB |

That is about 236 CPU-seconds an hour before and 10 after, calculated from these
figures. In ocman, against a fake app-server whose own work is included, a
complete listing of 3,000 threads allocates 13.6 MB and an idle poll 0.41 MB.
The live backend has not been measured again.

```sh
go test ./internal/platforms/codex/provider -run 'Inventory|Timestamp|Paging|Polling' -count=1
go test ./internal/platforms/codex/provider -run '^$' -bench '^BenchmarkHistoryInventory$' -benchtime=1s -count=3
```

## Projects index refresh, January 2, 2027

With a dashboard open and agents working, `statev2.(*DB).Projects` took 10.4%
of the backend's CPU samples in a 40-second profile. Each refresh looked up
every session and counted its messages. Every history commit made the snapshot
outdated, and every changed snapshot sent `ocman.projects.changed`, which made
the browser read again and start the next refresh.

Fixes:

- Migration v37 stores the message count in `analytics_session`, next to the
  other session totals. The query takes its totals from those
  rows, without reading message facts. The migration changes
  an existing table, so the first start after the upgrade backs up
  `state_conv.db` first.
- A read that finds newer history starts a refresh at most every 10 seconds,
  with one trailing refresh. Before, 20 commits with a read after each caused
  21 refreshes; now they cause one and a trailing one.

Apple M4 Max, production driver, temporary WAL database with 40,000 sessions in
2,000 directories and 1.12 million messages, on a machine that was also running
other work:

| Query | Time |
|---|---:|
| Counts facts, joins `session` | 194–542 ms |
| Sums `analytics_hour` (not used) | 217–230 ms |
| Sums `analytics_session` | 23–26 ms |

The old query varied a lot with the load on the machine. On the quietest run it
took 194 ms against 23 ms, about 8 times as long. These are query timings, not a
measured reduction of backend CPU.

```sh
go test ./internal/server -run 'TestProjects(Refresh|Changed|Trailing|Interval)' -count=1
go test ./internal/statev2 -run '^$' -bench '^BenchmarkProjects$' -benchtime=20x
```

## Session-list routine and Factory overlays, December 4, 2026

Every polled list, notify, remote-list, detail and idle-project read rebuilt
the routine and Factory session overlays: `RoutineSessions` and
`FactorySessions` scanned every retained `routine_run` and `factory_attempt`
row — both append-only by trigger — to tag the handful of rows the caller
had, and the code's own comment flagged the full scan.

Fixes:

- Migration v137 appends partial indexes
  (`routine_run_session_overlay_idx` on `(platform, session_id, created_at)`,
  `factory_attempt_session_overlay_idx` on `(session_platform, session_id,
  created_at, id)`). Unlinked and `existing`-mode runs, and attempts without
  a session, stay out of the indexes entirely. The routine key stops at
  `created_at` so the implicit rowid tail reproduces the winner order exactly
  (ties resolve to the later insertion); the attempt key adds its `id`
  tiebreaker.
- `RoutineSessionsFor`/`FactorySessionsFor` probe only the identities the
  caller shows — page sessions and parents under both the route platform and
  the folded state platform, passed as one `json_each` parameter — and pick
  the winning run/attempt per identity **inside SQLite**: a backward
  index walk with `ORDER BY created_at DESC, row|id DESC LIMIT 1` and a rowid
  join that reads that one row. A reused session with a month of five-minute
  runs costs one seek and one row, not its whole history. The result is the
  old map restricted to those keys; whole-inventory readers (startup
  provenance migration, legacy catalogue) keep the full functions.
- Run/attempt precedence per session (newest `created_at`, then `rowid`/`id`)
  was previously the implicit sorter order of the `ORDER BY` scan; it is now
  explicit in both paths, so bounded and full reads provably agree on ties.

Apple M4 Max, production driver, disposable migrated databases: 20,000 runs
+ 20,000 attempts over 10,000 sessions, plus a skewed hot session with 8,640
runs and 4,320 Factory attempts (a month of five-minute reuse), 50-key page,
`-benchtime=30x -count=3`, medians. The identity-probe-with-Go-fold column is
the first version of this change; it bounds which keys are read but still
returns every historical row of a reused session and folds the winner in Go:

| Overlay read (50-key page) | Full-map read (head) | Probe + Go fold | Winner in SQLite (final) |
|---:|---:|---:|---:|
| Routine, flat history | 18.7–19.9 ms, 256k allocs | 0.151–0.160 ms | 0.136–0.147 ms, ~400 allocs |
| Routine, page includes hot session | — | 4.23–4.26 ms, 87k allocs | 0.137 ms, ~400 allocs |
| Factory, flat history | 7.5–7.6 ms, 159k allocs | 0.118–0.121 ms | 0.126–0.130 ms, ~340 allocs |
| Factory, page includes hot session | — | 1.97–2.03 ms, 39k allocs | 0.122–0.127 ms, ~340 allocs |

(Before v137, the same full-map reads were unindexed table scans: 10.5–15.1
ms and 8.0–8.2 ms on the flat 20k-row fixture.)

The polled list paths now pay about 0.27 ms of overlay SQL instead of the
full-history scan, independent of retained history *and of per-session reuse
depth*. The full-map reads remain for whole inventories (about 18.9 ms and
7.5 ms on this fixture). Those timings are the 50-key microbenchmark, not a
measured request: production probe sets scale with it — the session list
tags every row it returns (up to two keys per session, route plus folded
platform), notification polling probes its rows under a 500-row limit, and
the remote inventory path probes each adapter's returned rows. The compact
sidebar endpoint is not an overlay read path; its owner-side sidebar rows
carry the associations already. What the fix guarantees is per-request work
proportional to the
keys, with constant per-key cost regardless of history depth. Plan tests run
the production SQL constants and assert keyed `SEARCH` through the overlay
index plus `INTEGER PRIMARY KEY` row fetch and no sorter; they failed on the
base revision (`SCAN routine_run`, `SCAN r`). Parity tests compare the
bounded map against the full map for probed keys across mixed fixtures
(exclusions, platform variants, multi-run precedence, created_at ties).
Skipped here: the analytics overview's `count(*) GROUP BY` reads are only
fetched when a dashboard opens (no poll), so their counter rollups or
`(state)`-covering indexes stay a follow-up rather than paying write-side
index cost for an unproven path.

```sh
go test ./internal/state -run 'TestSessionOverlay|TestFactorySessionsMaps|TestRoutineSessions' -count=1
go test ./internal/state -run '^$' -bench '^BenchmarkSessionOverlayReads$' -benchtime=30x -count=3
```

## Permission-growth wait indexes, December 4, 2026

`permission_lifecycle` and `agent_user_wait` grow with every permission
request and every user wait. The platform-filtered agent-waits read had no
usable platform+time index: it fell to the primary key's platform prefix and
filtered every retained row of that platform in software. The unprojected
stats read was already seekable through the v132
`permission_lifecycle_requested` index and is unchanged here.

Fix: appended indexes `permission_lifecycle (platform, requested_at)` and
`agent_user_wait (platform, started_at)` (v138). Full, not partial: the
windowed reads must also see pending rows. The plan test fails on any `SCAN`
of either table or on either index losing its place in the plan, so the
reads stay seekable as the tables and planner move.

Apple M4 Max, production driver, temporary databases, a 60k-row two-year
lifecycle fixture with one matching resolved wait each (the 30-day window
holds about 2,500 rows), medians of interleaved `-count` runs:

| Read | Base | This change |
|---|---:|---:|
| Stats read, 30-day window | 1.94–2.01 ms | 1.81–1.96 ms (unchanged, already indexed) |
| Agent-waits read, 30-day window | 19.2–19.3 ms | 19.1–21.1 ms |

The waits timing is flat on this single-platform fixture because the query
bounds the wait's *start* only at the report end, while the report start
filters the *resolution* time: the platform+started_at seek still walks
every row of the platform started before the report end, including rows
older than the window. What changes is the access path - the read is pinned
to an index range, excludes other platforms' rows, and cannot regress to a
table scan. The unbounded growth itself needs retention, which is deferred
with a measured motivation: the same waits read drops to 5.34–5.38 ms once
the tables hold only the last 90 days (about 72% below base), and one
budgeted 10k-row prune pass over the two-year backlog measured 94.5–96.7 ms
and converges in about six passes. Review of the first retention attempt
showed it must not simply delete terminal rows older than a cutoff: the
dashboard's `All time` window (`frontend/src/pages/dashboard/AnalyticsFilters.tsx`)
and `days=0` API reads are unbounded, `SessionPermissionHistory` reports a
pruned outcome as `pending`, and resolution-only wait records have a zero
start. The follow-up issue carries the retention contract to design before
any delete path ships.

```sh
go test ./internal/state -run 'TestAgentUserWaitsPlan|TestPermissionWaitIndexesMigration' -count=1
go test ./internal/state -run '^$' -bench 'BenchmarkPermissionGrowthReads' -benchtime=50x -count=5
```


## Idle-project sweep on the sidebar projection, December 4, 2026

The idle-project sweep ran every minute and scaled with the total session
count: one full platform listing (transcript enumeration plus a supervisor
status overlay per attached project), a `git` membership probe per distinct
session directory, and one `ListQueuedMessages` query per member session under
an idle-eligible root. Most passes decide about a handful of managed roots while
paying for every session on the machine.

Fix: candidates now come from the compact sidebar projection the browser
already maintains (`platforms.SidebarReader`; one local SQL read, statuses
already settled), so the sweep never calls `platform.Sessions`. Membership
probes are cached per `(platform, directory)` for 30 minutes - successes only;
misses and errors re-probe every pass - and the stop callback still resolves
everything fresh. The per-session queue probes became one `QueuedMessageCounts`
read driven by `json_each` over the candidate keys, searching
`idx_queued_message_session` per key. A pass with no session under any managed
root stretches the next tick exponentially to a 10-minute cap; work, timers,
uncertainty or a settings change resets it to one minute, so an eligible root
is first observed at most one cap late and a timed root is still culled within
one base tick of its deadline. A parity test replays the shipped algorithm over
a mixed fixture (folded worktrees, deleted checkouts resolved through history,
waiting subagents, queued prompts, routine claims) and asserts identical
grace-timer state and cull ticks.

Apple M4 Max, temporary databases. Medians of three runs while local checks
were also running:

| Measure | Before | After |
|---|---|---:|
| Sweep pass, 2k sessions / 300 roots / 3 managed roots (listing faked as a slice, probes as pure path folds) | 3.56 ms, 22.2k allocs | 3.87 ms, 21.4k allocs |
| Queue probe for 2,000 candidate keys (sparse queue) | 50.4 ms, 146k allocs | 3.02 ms, 110 allocs |

The small-fixture sweep allocated less but did not run faster in this run.
It replaces the transcript listing with a slice return and `git` probes with
pure path folds, so it does not measure the cost of either operation in
production. The listing is gone, and successful membership probes are reused
for 30 minutes. Once the interval reaches its cap, passes without candidates
go from 60 per hour to 6.

```sh
go test ./internal/idleprojects -run '^$' -bench BenchmarkSweepPass -benchmem -benchtime=300x -count=3
go test ./internal/state -run '^$' -bench BenchmarkQueuedMessageCounts -benchmem -benchtime=200x -count=3
go test ./internal/idleprojects -run 'TestParity|TestTick|TestProbeCache|TestSweepNeverLists' -count=1
go test ./internal/state -run TestQueuedMessageCounts -count=1
```


## Incremental sidebar attention, December 4, 2026

The stream commit still rebuilt sidebar attention over every retained message
whenever a batch changed one message envelope: a `LEFT JOIN` with
`json_extract` over the whole session, on the single writer connection with
`synchronous=FULL`. That made a one-message append quadratic per long turn,
the linear step left by the November 16 analytics note.

Fix: `ApplyStream` now folds the batch's contribution into the stored row.
The batch's aggregate contribution - the same CASE expressions and filters as
the rebuild, read by message identity through a `CROSS JOIN`-pinned
`json_each` driver - is captured before the upsert and compared with the
post-upsert value. The aggregate is a maximum, so when the contribution only
increased and the stored maxima are not stale - detected through the touched
messages' old contribution - `max(stored, new)` equals a full rebuild.
Shrinks (hidden, removed, summary-flagged or corrected messages), removals in
the batch, and stale or missing rows route to the full rebuild; snapshot
commits and the migration repairs are unchanged. The before-or-after
comparison costs three identity-proportional statements and replaces one
history-proportional scan.

Apple M4 Max, production driver, temporary WAL databases with
`synchronous=FULL`, interleaved passes at `-benchtime=30x -count=3`, medians
of p50 / p95 commit times:

| Retained messages | Commit case | Before | After |
|---:|---|---:|---:|
| 1,000 | Part-only update | 0.30 / 0.54 ms | 0.33 / 0.54 ms |
| 1,000 | Unchanged envelope | 0.67 / 1.04 ms | 0.67 / 0.96 ms |
| 1,000 | Changed session timestamp | 0.88 / 1.24 ms | 0.80 / 1.25 ms |
| 1,000 | One appended message | 5.41 / 6.00 ms | 4.50 / 5.09 ms |
| 1,000 | One changed message envelope | 5.33 / 5.78 ms | 4.49 / 4.90 ms |
| 4,000 | Part-only update | 0.29 / 0.64 ms | 0.28 / 0.58 ms |
| 4,000 | Unchanged envelope | 0.63 / 1.04 ms | 0.62 / 1.04 ms |
| 4,000 | Changed session timestamp | 0.75 / 1.20 ms | 0.75 / 1.20 ms |
| 4,000 | One appended message | 17.67 / 19.05 ms | 14.67 / 15.30 ms |
| 4,000 | One changed message envelope | 17.77 / 18.81 ms | 14.39 / 14.91 ms |

Attention work on the fast path is now batch-sized rather than
history-sized: the plan test asserts the fold statement seeks
`sqlite_autoindex_message_1` by message identity instead of walking the
conversation index, and trigger tests show fold-path commits never write the
attention row through the rebuild statement. These are commit
timings, not a measured backend CPU reduction. The remaining ~14 ms at 4,000
messages is still linear and no longer attention: it is the compact sidebar
row rebuild's session-wide last-message reads, position assignment and the
message-comparison reads - the next known linear step. Parity tests compare
every batch shape (appends, hour-bucket moves, envelope churn, removals,
role switches, net-increase batches) against a forced full rebuild.

```sh
go test ./internal/statev2 -run 'TestStreamAttention|TestSidebarAttentionPlan' -count=1
go test ./internal/statev2 -run '^$' -bench '^BenchmarkStreamAttentionCommit$' -benchtime=30x -count=3
```

## Producer cost per streamed event, December 3, 2026

Token-granularity `ocman.session.activity` events each ran the full
broadcast pipeline even with zero browsers connected: a catalogue identity
read (two SQL queries), two JSON re-marshals, a history hint and the hub
fan-out. Non-activity events bumped the snapshot-cache version one per
event, which kept sidebar and notify ETags cold during any burst, and the
revalidation then rebuilt the body before comparing its ETag.

Fixes:

- Activity broadcasts debounce latest-wins per session to one publication
  per 300 ms window; the window close runs the normal publication path
  exactly once, so revision stamping, identity resolution and fan-out
  happen per window, not per token. Terminal activity types
  (`session.idle`, `session.error`, `session.deleted`) and events without
  a session ID publish immediately. Shutdown drops pending windows, joins
  an in-flight publication, and post-stop events fall through to normal
  publication.
- Sidebar-streaming invalidations (`ocman.session.changed`, sidebar
  callbacks) accumulate in a 300 ms window and become visible to the
  first reader after it, so a burst costs one cold cache; a due bump is
  never extended by later events. Events that make clients recheck right
  away (idle/seen, permission and question lifecycle, inbox/settings/
  projects changes) and committed HTTP mutations still fence synchronously
  and subsume any pending bump. A revalidating poll whose ETag names the
  warm body is answered with 304 without recomputing it.

Apple M4 Max, temporary migrated databases, interleaved runs at
`-benchtime=20000x -count=3` (revalidation: `20000x`):

| Per-event cost | Before | After (ingest) | After (window close) |
|---|---:|---:|---:|
| Activity event, idle | 31.1–31.5 µs, 12.1 kB, 198 allocs | 0.49–0.52 µs, 288 B, 8 allocs | 7.8–7.9 µs, 3.2 kB, 68 allocs |
| Activity event, 50 browser streams | 33.1–33.7 µs, 12.1 kB, 198 allocs | 0.49–0.52 µs, 288 B, 8 allocs | 10.1–11.0 µs, 3.2 kB, 68 allocs |
| Snapshot revalidation after one event | 12.7–14.0 µs, 14.3 kB, 33 allocs | — | 1.7–1.7 µs, 7.0 kB, 26 allocs |

Per 1,000 streamed events for one session the ingest work drops from
about 31–34 ms and 12 MB to about 0.5 ms and 0.3 MB, plus one pipeline
publication per 300 ms window. The window-close bench publishes on a
server without a catalogue database; a real close still pays the identity
SQL once per window, like any other session event publication.
Regression tests (burst coalescing to one latest-wins broadcast, one cold
cache per window, synchronous attention fences versus coalesced ones,
immediate terminal edges, shutdown drop-and-join, ETag skip) observed the
burst reproducers failing on the base revision (200 deliveries; 10 extra
rebuilds; rebuild-on-revalidation) before the fix. Identity reads are
still uncached: the debounce reduced the activity rate to one per session
per window, so the remaining lookup cache was split out as a follow-up.

```sh
go test ./internal/server -run 'TestSessionActivity|TestEventInvalidationsCoalesce|TestSnapshotETagSkips|TestSnapshotMutationFence|TestImmediateInvalidateSubsumes|TestDueInvalidation' -count=1
go test ./internal/server -run '^$' -bench 'BenchmarkSessionActivity|BenchmarkSnapshotEventRevalidation' -benchtime=20000x -count=3
```

## Bounded sidebar and identity reads, November 16, 2026

Two sidebar reads scaled with retained history rather than with the rows they
returned. Measured on a live-shaped disposable fixture: 20,000 sessions ten
minutes apart, 90% archived.

- **The session-page sidebar read every retained session.** It requested
  `limit=0`. The time window hides only archived sessions that are unchanged
  since archiving, so every unarchived session matched regardless of age. The
  read ran on reconnect, on the three-minute poll and after change events
  the client cannot patch in place.
- **A single-session read walked the whole history.** It reused the paged
  statement, whose `CROSS JOIN` pins the global recency index. Without that
  pin, SQLite still started from every catalogue row of the owner. These
  reads serve the server's per-session change flush and the client's lookups
  after a turn completes.

Fixes:

- The session page requests `limit=500&sticky=1`. A sticky first page adds
  every older row that must stay visible: pinned, snoozed, busy, background
  work, pending prompts with their bubbled ancestors, and requested IDs. Those
  rows come from sparse sources and are read by identity. PR watches and
  pending deliveries are application work the sidebar SQL cannot see. The
  process holding them passes their sessions as `StickyIDs`: the hub for its
  local page, and each remote owner for its own page. Unlike requested IDs,
  sticky IDs never bypass directory, origin, time-window or visibility
  filters. Older unarchived sessions beyond the newest 500 no longer appear;
  the open session is still fetched by ID. Remote owners that predate `Sticky`
  return their plain page.
- Single and sticky rows start at their catalogue identity, with the join
  order pinned from the requested IDs.

Apple M4 Max, production driver, three runs:

| Read | Before | After |
|---|---:|---:|
| Session-page sidebar | 120–132 ms, 2,407 rows | 14.2–14.7 ms, 518 rows |
| Single session | 14.6–15.7 ms | 1.7–2.2 ms |

The sticky page is a plain 500-row page (10.7–11.2 ms) plus the sticky query
(3.4–3.7 ms). These are read timings, not a measured backend CPU reduction.

A parity test compares sticky pages with the unbounded inventory across six
owner, platform and source scopes, SQL and live-snapshot observations, time
windows, filters and requested IDs. The single-session plan test and the
sticky parity test failed before the change, as did the server and client
request tests.

Open question: about 88% of the unbounded read went to page reads that a
larger page cache, memory-mapped I/O, in-memory temporary storage and a
shared read transaction did not reduce. The cause is not yet understood.

```sh
go test ./internal/sidebar -run 'TestSticky|TestIdentityReads|TestDirectoryPages' -count=1
go test ./internal/sidebar -run '^$' -bench '^BenchmarkSidebarIdentityReads$' -benchtime=20x -count=3
```

## Per-commit analytics rebuild, November 16, 2026

The local backend averaged about 100% of one core over 30 s, with peaks of
260–340%. Bursts began within a second of session events: a session was
created, a prompt was sent or a turn completed. Between events it used 0–38%,
with dashboards open. OS samples put about 80% of on-CPU leaves in SQLite
execution and page I/O. They could not attribute callers, because `sample`
truncates most Go stacks.

A disposable reproduction found the per-event cost in `statev2.DB.Commit`.
Every journaled history read commits a partial batch, and each commit rebuilt
the whole session's analytics summary. That made a one-message append scale
with retained history. The rebuild inserted one fact per message. Each insert
wrote its statement journal to a temporary file, and these writes took about
two thirds of the rebuild's CPU.

Two changes:

- Partial commits refresh only the messages and parts they touch, as
  `ApplyStream` already did. Authoritative snapshots still rebuild, because
  they can drop records. A parity test compares partial commits with a full
  rebuild after appends, edits that move hour buckets, part-only changes and
  metadata-only batches.
- The writer connection uses `temp_store(MEMORY)`. This holds statement
  journals, temporary tables and sorter spills only while a transaction is
  open. Committed history stays in the synchronous WAL. A crash test kills a
  child process while uncommitted pages sit in the WAL. Committed history
  survived, the open transaction left no rows and `integrity_check` passed.

Apple M4 Max, production driver, one appended message, interleaved runs:

| Retained messages | Before | After |
|---:|---:|---:|
| 200 | 5.5 ms | 2.1 ms |
| 1,000 | 57–64 ms | 4.9–6.3 ms |
| 4,000 | 269–272 ms | 16.0–16.6 ms |

These are commit timings, not a measured backend CPU reduction. Live session
lengths were not measured. The remaining linear step refreshes sidebar
attention over every message in the session; it costs about 8 ms at 4,000
messages.

The partial-commit and writer-pragma tests failed before the changes. The
parity and crash tests also pass on the old code, since they guard properties
that must not regress.

```sh
go test ./internal/statev2 -run 'TestPartialCommit|TestCompleteCommitRebuilds|TestWriterKeepsDurable|TestCrashKeeps' -count=1
go test ./internal/statev2 -run '^$' -bench '^BenchmarkPartialCommit$' -benchtime=30x
```

## Directory-filtered pages, November 8, 2026

Spike-triggered OS samples still included sidebar reads and SQLite execution.
They do not establish that a directory query caused a particular CPU peak.
An isolated reproduction did confirm that a bounded page for an older directory
walked the global recency index through unrelated retained history.

Bounded directory pages now use an explicit directory equality and the appended
`(directory, updated_at DESC, id)` index. Both are needed: either alone retained
the global scan. Global pages and unbounded inventories keep their existing paths.

Paired Apple M4 Max measurements alternate query order on the same disposable
production-driver fixture: 100 old directory sessions, 50 requested rows and
37 live observations. Three one-second runs per size:

| Retained sessions | Global scan | Directory seek |
|---:|---:|---:|
| 1,000 | 2.63–2.66 ms | 2.27–2.30 ms |
| 20,000 | 13.63–13.67 ms | 2.41–2.43 ms |

This is about 82% less query time at 20,000 sessions, not a measured backend CPU
reduction. Query-plan and migration regressions failed before the fix. Parity
tests compare full rows and ordering across owner/platform scopes, live and
durable state, visibility, origin filters and pagination.

```sh
go test ./internal/sidebar ./internal/statev2 -run 'TestDirectory|TestSidebarDirectory|TestSessionStatement'
go test ./internal/sidebar -run '^$' -bench '^BenchmarkSidebarDirectoryPage$' -benchtime=1s -count=3
```

## Cross-platform ingestion wakeups, November 7, 2026

On Linux, the live backend idled at 1–5% of one core, with spikes up to 36%.
It had written 16 GB in 12 hours. Its log showed up to 315
`conversation history repair failed` warnings per minute while
`~/.claude/projects` was briefly missing. The binary was stripped and ptrace
was blocked, so no stacks were captured. The cause was found by reading the
code and confirmed with regression tests.

- The OpenCode watcher broadcast `ocman.session.activity` for every message
  or part event without a `platform`. Ingestion treats a missing platform as
  "wake every source", so each streamed OpenCode part also woke the Claude Code
  journal worker.
- The journal worker did not know that OpenCode session ID. That made it run a
  full pass, loading every stored session and listing every Claude transcript.
  Each wake also reset the failure backoff, so a missing source retried on every
  token.

Fixes: the activity event now carries `platform: opencode`. The journal worker
drops unforced hints for sessions it has never stored, because hook records
announce new sessions. Only forced repairs reset its backoff. Tests: 50 foreign
hints caused 50 inventories before the fix and none after. 200 hints against a
failing source caused 199 failed repairs before and at most 6 after.

Each misrouted hint cost at least one Claude transcript inventory. The
benchmark below excludes `store.Sessions` and the comparison loop, so it is a
lower bound. On an i7-12700K, with three two-second runs per size:

| Transcripts | Per inventory | Allocations |
|---:|---:|---:|
| 100 | 2.3–3.1 ms | 3,775 |
| 1,000 | 23–26 ms | 32,798 |
| 10,000 | 132–177 ms | 321,025 |

The live log recorded up to 315 failed passes per minute, about 5 per second,
during OpenCode streaming. At that rate, the removed work is roughly 1% of one
core at 100 transcripts and 12% at 1,000. At 10,000 it is 65–90%, until the
coalesced wake channel caps it at about one core. This machine had a single
transcript, so its live saving is negligible. These are projections, not
before/after process measurements.

```sh
go test ./internal/conversationingest -run 'TestJournalMode' -count=1
go test ./internal/autoapprove -run TestSessionDataBroadcastsActivity -count=1
go test ./internal/platforms/claude/provider -run '^$' -bench '^BenchmarkHistoryInventory$' -benchtime=2s -count=3
```

## Follow-up CPU and spike captures, November 7, 2026

Read-only sampling of the local backend confirmed that high CPU remains after
the sidebar query fixes below. The running binary reported clean revision
`0c0bcf71576310fc994d74776a54b25722d9f135`, which includes those fixes.
No backend was restarted, no development server was started against live data,
and no live database was changed by this investigation.

CPU was calculated from differences in the backend PID's cumulative CPU time,
not `ps %cpu`, which is a decaying average. Agent and plugin subprocesses are
excluded. On macOS, 100% is one core.

| Existing dashboard activity | Duration | Average CPU | 95th percentile | Highest interval |
|---|---:|---:|---:|---:|
| Initial observation | 91.16 s | 59.44% | 145.07% | 161.80% |
| Spike-triggered observation | about 122 s | 51.75% | not calculated | 190.64% |

Intervals were approximately one second. The second average is the arithmetic
mean of interval percentages. These are observed, uncontrolled workloads, not
no-client idle measurements or a before/after comparison. The initial window
overlapped OS stack sampling, which has overhead. The second window also
overlapped local tests and benchmarks, so machine contention can affect it.
Halving the initial average would mean 29.72%, but that target has **not** been
demonstrated.

### What was captured during spikes

A 15-second OS stack sample and a denser 30-second sample were followed by
three 10-second samples triggered when an interval exceeded 100% CPU. Their
trigger intervals measured 106.39%, 186.84% and 103.44% CPU. Captures start after
the trigger interval, so they may miss the exact highest instant. These samples
repeatedly included:

- Sidebar HTTP reads through `sidebar.Reader.SessionsFor`.
- `state.DB.SidebarFlags`, including reads from the PR-watch overlay.
- Conversation ingestion through `importSession`, `statev2.DB.Commit` and
  `applyContent`, plus inventory and binding reads.
- Background snapshots through `sessioncatalog.Store.BackgroundLifecycles`.

Several kinds of work overlap in the spike windows. OS sampling includes
sleeping and blocked threads and does not reliably unwind every Go stack, so
stack counts are not percentages of CPU. These captures identify work to
reproduce, not an exact allocation of each peak's CPU or proof that one query
caused the entire peak. Open PR #1367 already addresses shared live session
reads; this follow-up does not duplicate that work.

### Reproduced background lifecycle scan

The production query plan started at the owner/source catalogue index and
looked up lifecycle overrides for every retained session. This happened even
when the override table was empty. Runtime background snapshots call this query.

The fix pins the sparse override table as the driving table using `CROSS JOIN`,
then looks up each catalogue row by identity. Owner, platform, source and purge
predicates are unchanged. There is no cache, delayed invalidation or migration.

Apple M4 Max, production Go SQLite driver, disposable migrated databases, two
one-second benchmark runs per case:

| Retained sessions | Overrides | Before | After |
|---|---:|---:|---:|
| 1,000 | 0 | 219–221 µs | 15–16 µs |
| 1,000 | 37 | 259–260 µs | 53–54 µs |
| 20,000 | 0 | 4.68–4.75 ms | 14.6–14.7 µs |
| 20,000 | 37 | 5.15–5.36 ms | 55.8–57.2 µs |

The 20,000-session query is about 99% faster, and no longer scales with retained
history when overrides stay sparse. This is **not** a 99% backend CPU reduction.
The query-plan regression test failed before the fix and passed afterward.
Behavior tests cover multiple tasks, replacement, source/owner/platform
isolation, purged sessions, missing sources and closed-store errors.

```sh
go test ./internal/sessioncatalog -run '^TestBackgroundLifecycle' -count=1
go test ./internal/sessioncatalog -run '^$' -bench '^BenchmarkBackgroundLifecycles$' -benchtime=1s -count=3
# Optional isolated Go CPU profile; setup is included, so inspect call stacks too.
go test ./internal/sessioncatalog -run '^$' -bench '^BenchmarkBackgroundLifecycles/history20000/overrides37$' -benchtime=5s -cpuprofile=cpu.pprof -o catalog.test
go tool pprof -top catalog.test cpu.pprof
```

### Remaining work for the 50% target

Deploy the fix, then repeat whole-process CPU captures under matching client
counts, retained-history size and ingestion event rates. Measure no-client idle,
quiet dashboards and active streaming separately. Keep benchmark/test runs out
of the measurement window. Do not compare uncontrolled activity before and
after and attribute all differences to this change.

The remaining measured candidates are repeated sidebar/display-flag reads and
ingestion bursts. Reproduce their costs independently before changing them.
If OS stacks cannot separate them, use the opt-in, loopback-only
[Go profile listener](#capture-go-profiles-from-a-running-backend).

## Earlier backend CPU investigation, November 2026

The running backend reproduced 45–47% CPU in two-second windows and averaged
31% over a separate ten-second window. These are ocman's own process costs,
not its agent subprocesses. On macOS, 100% means one CPU core. The captures did
not reproduce the reported 150% peak or establish a no-client idle baseline.

Read-only process samples repeatedly reached `sidebarSessionRows` and
`sidebar.Reader.SessionsFor`, through sidebar and notification HTTP requests.
Aggregate-only, read-only database inspection found 16,816 catalogue rows,
20,577 sidebar rows, 308 halt settings, 4,771 seen flags and 37 live observations.
No development server or migration ran against those live databases.

Two query plans did unnecessary history-sized work:

- Bounded pages joined the catalogue inventory and sorted all eligible rows
  before applying `LIMIT`. A global recency index and fixed driving join order
  let pages stop after enough eligible rows. Filters still precede the limit.
- Halt propagation visited every catalogue row to discover sparse halt settings.
  It now starts at an indexed setting-prefix range, then looks up canonical or
  legacy native identities before walking their source-scoped ancestors.

Unbounded inventory reads retain planner-selected join order. The new recency
index is an appended history migration; it does not rewrite conversation data.

### Repeatable query measurements

Apple M4 Max, production Go SQLite driver, disposable migrated databases,
10,000 sessions. The polling fixture has 37 live observations, 308 halt settings
and 4,771 seen flags. Paired reads alternate order on the same fixture.

| Workload | Before | After |
|---|---:|---:|
| 50-row page, no observations or halts, three runs | 34.7–35.6 ms | 1.70–1.71 ms |
| 50-row polling page with sparse live state, three paired runs | 61.3–61.5 ms | 4.23–4.31 ms |
| 500-row polling page with sparse live state, three paired runs | 68.8–69.4 ms | 6.93–7.07 ms |

The first workload includes `SessionsFor` decoding. Paired polling workloads
use identical generic row draining on both queries. These are query timings,
not a claimed 90–95% reduction in total backend CPU. The baseline page CPU
profile attributed about 90% of samples cumulatively to SQLite's VM.

```sh
go test ./internal/sidebar -run 'TestSidebar(PageStreamsRecency|HaltSeedUsesSparseLookups)|TestSparseHaltsMatchCatalogueWalk'
go test ./internal/sidebar -run '^$' -bench '^BenchmarkSidebar(PageRead|Polling)$' -benchtime=2s -count=3
```

The query-plan regression tests were observed failing before their fixes.
Behavior comparisons cover publication/purge fences, archived/deleted/child
visibility, sparse pins and explicit inclusions, filtering, pagination, legacy
halt keys and recursive cycles. An upgrade test checks index creation without
losing stored sidebar history.

### Expected operating profile and remaining validation

Treat these as provisional acceptance budgets, not measurements already met:

- Settled backend with no clients, ingestion or foreground work should be near
  idle, targeting less than 1% of one core over a minute.
- One quiet dashboard over roughly 20,000 retained sessions should target less
  than 5% of one core over a minute. Historical session count should not multiply
  every small page read's work.
- Active streaming must be measured separately at a recorded event rate and
  concurrency. Record CPU per event and allocations, not just short peaks, and
  exclude agent/model inference processes from ocman's budget.

The live process was not restarted or replaced during this investigation.
Re-measure its CPU after deploying the change, with the same dashboard and
session activity, then separately measure no-client idle and active streaming.
Further captured work included historical display flags and background lifecycle
snapshots; their residual contribution has not been isolated or fixed here.
Do not declare the reported peak resolved from query benchmarks alone.

## Earlier OpenCode-only investigation

The remainder is a historical performance investigation, including measurements
and a backlog from an earlier OpenCode-only implementation. Polling cadences, source
locations and lsof-based discovery below describe that snapshot, not the current
runtime. Current ownership and data flows are documented in
[Architecture](architecture.md), including compact stored sidebar queries,
retained history and managed-inventory runtime lookup.

The starting symptom: the frontend occasionally feels stuck, and it wasn't
clear whether slow API calls or the UI itself caused it.

## Phase 1: reconnaissance findings (OpenCode-only)

The investigated deployment ran only the OpenCode adapter
(`-platforms opencode`). Findings below assume that configuration. Current
defaults enable OpenCode and Claude Code; Codex is opt-in.

### Polling map (steady state, idle session)

When a user is on the `SessionDetail` page, these all run
simultaneously:

| # | Source                                 | Cadence            | Notes                                              |
|---|----------------------------------------|--------------------|----------------------------------------------------|
| 1 | `App.tsx` → `useFaviconNotify`         | 10 s               | `GET /api/sessions/notify`                         |
| 2 | `App.tsx` → `useBellNotify`            | 10 s               | Independent poller hitting the same endpoint       |
| 3 | Activity → `ResourceViewer` uptime    | 5 s while visible  | `GET /api/system/stats`                            |
| 4 | `App.tsx` → `useMemoryMonitor`         | 30 s               | Local-only, fine                                   |
| 5 | `App.tsx` → `usePerformanceCleanup`    | 60 s (dev)         | Local-only, fine                                   |
| 6 | `SessionDetail` line ~1078             | 5 s                | Sidebar `recentSessions` refresh                   |
| 7 | `SessionDetail` line ~1752             | 10 s               | Fallback `GET /api/session/{id}` when SSE drops    |
| 8 | `SessionDetail` line ~2416             | 2 s                | While a Task tool is running                       |
| 9 | `SessionDetail` line ~2523             | 1 s                | Recompute live tokens/sec                          |
| 10| `SessionDetail` line ~579              | **0 ms** (≈250 Hz) | Polls Zustand for the palette command              |
| 11| `SessionDetail` SSE                    | streaming          | `GET /api/session/{id}/stream`                     |

On the dashboard:

| # | Source                  | Cadence | Notes                                                       |
|---|-------------------------|---------|-------------------------------------------------------------|
| 12| `Dashboard.tsx` line 132| 5 s     | `GET /api/sessions` (full fan-out + git status, all the time) |
|   | + 1-5 above             |         |                                                             |

### Top suspects

The list is ordered by likelihood × impact for an OpenCode-only
deployment. The numeric IDs (S1, S2, …) are referenced from the
Phase 3 task list further down.

#### S1: `setInterval(..., 0)` in `SessionDetail.tsx:579`

```ts
useEffect(() => {
  const interval = setInterval(() => {
    const cmd = useUiStore.getState().paletteCommand;
    if (!cmd || cmd.kind !== 'scoped') return;
    ...
  }, 0);
  return () => clearInterval(interval);
}, [tmux, archiveSession, createSession, navigate]);
```

`setInterval(0)` clamps to ≈4 ms per the HTML spec, so this fires
~250 times per second forever, just to read a Zustand store. The
dependency array also includes `tmux` (which probably changes on
parent re-renders), so the interval is also re-created frequently.

This is the strongest candidate for the "stuck" feeling. It can
saturate the event loop on a busy machine and fight against React
scheduling. Suggested fix: convert to a `useUiStore.subscribe`
selector or a normal `useEffect` keyed on `paletteCommand`.

#### S2: `/api/sessions` cost on a 5 s loop

Per request, `handleSessions` does:

1. `db.GetSessions`: one SQLite query, indexed reads, fast.
2. `discoverOpenCodePorts`: runs `lsof` on macOS/Linux. **3 s TTL
   cache**, so the dashboard's 5 s poll cadence means roughly every
   *other* request shells out. macOS `lsof` invocations are
   non-trivial (~30-150 ms) and fork a process.
3. `collectPendingPromptsByDir(ports)`: HTTP probes to every running
   OpenCode instance.
4. `applyGitInfo`: up to 8 parallel `git status` per unique dir,
   30 s TTL. With many sessions across many repos, every 30 s = burst
   of fork/exec.
5. SQLite reads in `applySessionState` (archived/seen).

The dominant cost on the steady-state path is **lsof + per-port HTTP
probes + git**, none of which are about the database. Worth
verifying with the timing middleware before optimising.

#### S3: `SessionDetail.tsx` size and render fan-out

3102 lines, many `useEffect` chains, no obvious virtualization on
`parts`. SSE event firehose during a busy turn could be triggering
large re-renders. `useInfiniteRows.ts` exists but I haven't traced
where it's wired.

#### S4: duplicate `/api/sessions/notify` pollers (favicon + bell)

`useFaviconNotify` and `useBellNotify` independently call
`api.sessionsNotify` every 10 s with identical params. Free
request-coalescing if combined into one shared store subscription.

#### S5: dashboard polls while hidden

`SessionDetail`'s sidebar refresh pauses on `document.hidden`, but
`Dashboard.tsx:130-134` keeps polling regardless. Background tabs
keep flogging the backend.

### Things that are already good

- `apiStore` request-status tracking is well-structured (single
  source of truth).
- `internal/git` (status lookup) has a per-dir 30 s cache, an 8-worker bound, a 2 s
  timeout, and dedups by dir within a request.
- `SessionDetail`'s sidebar refresh pauses on `document.hidden`.
- SSE path exists; the 10 s fallback only fires when SSE is broken.
- Session-detail cache in `apiStore` (3-entry LRU) makes back-nav
  instant.
- `useMemoryMonitor` + `usePerformanceCleanup` already exist, and
  their comments document past memory-pressure history.

## Phase 2: instrumentation (landed)

Three independent, low-risk additions, each on its own commit:

| Commit  | Subject                                                              |
|---------|----------------------------------------------------------------------|
| dc57a65 | `feat: Log per-request HTTP timing as structured logrus events`     |
| 7bca3ae | `feat: Track main-thread long tasks and surface in footer stats`    |
| 93db4f6 | `feat: Buffer recent API call timings under window.__ocmanPerf`     |

### What landed

**A. Backend request-timing middleware**
(`internal/server/middleware.go`)

- Wraps the mux. Logs `method`, `path`, `status`, `duration_ms`.
- INFO when `duration ≥ 250 ms`, DEBUG otherwise.
- Skips SSE (`/api/session/{id}/stream`) and the recursive
  `/api/debug/log` sink.

**B. Frontend long-task observer**
(`frontend/src/lib/useLongTaskMonitor.ts`)

- `PerformanceObserver({ entryTypes: ['longtask'] })`, counts
  main-thread blocks > 50 ms.
- Footer shows `lt: N / Xms`; amber at `maxMs ≥ 100 ms`, red at
  `maxMs ≥ 250 ms`.
- Safari (no longtask support) is a clean no-op.

**C. Frontend fetch timing ring buffer**
(`frontend/src/lib/perfRing.ts` + `api.ts` wrap)

- Last 100 calls kept in memory with normalized URL templates
  (so all `/api/session/abc.../info` aggregate as
  `/api/session/:id/info`).
- Devtools handles:
  ```js
  __ocmanPerf.summary()              // pathTemplate × percentiles
  __ocmanPerf.entries()              // chronological list
  __ocmanPerf.clear()                // reset before reproducing a stall
  console.table(__ocmanPerf.summary())
  ```

### How to use it

When the UI next feels stuck:

1. **Watch the footer.** A red `lt: N / Xms` value confirms the
   problem is main-thread blocking, not API latency. Strong signal
   for S1 / S3.
2. **Open devtools and run**
   `console.table(__ocmanPerf.summary())`. The summary is sorted by
   max latency descending. Look for endpoints with high `p95Ms` or
   `maxMs`. `/api/sessions` consistently > 200 ms ⇒ S2 confirmed.
   Everything < 50 ms ⇒ the frontend is the problem.
3. **Tail server logs** (e.g. `tmp/air.log`) for
   `level=info msg="http request"` lines. The `duration_ms` field
   tells you what the *server* was doing during a perceived stall.

### What's intentionally not measured

- Inline `fetch()` calls in `api.ts` aren't instrumented
  (createSession, sendMessage, archiveSession, etc.).
  Those are user-initiated POSTs; `perfRing` focuses on the
  polling-driven GETs that we suspect drive the stuckness.
- No persistence. Closing the tab loses the ring.
- No alerting; the footer color tiers are the only UI signal.

## Phase 2.5: measurement results

A representative `__ocmanPerf.summary()` snapshot, taken after ≈3
minutes of "sit on dashboard, click a session, look at it":

| pathTemplate                          | count | avgMs | p50Ms | p95Ms | maxMs | err |
|---------------------------------------|-------|-------|-------|-------|-------|-----|
| `/api/session/:id/models`             | 3     | 2287  | 2948  | 2948  | 2948  | 0   |
| `/api/session/:id/info`               | 1     | 1876  | 1876  | 1876  | 1876  | 0   |
| `/api/git/diff`                       | 1     | 1875  | 1875  | 1875  | 1875  | 0   |
| `/api/session/:id/changes`            | 1     | 1872  | 1872  | 1872  | 1872  | 0   |
| `/api/sessions/notify`                | 21    | 293   | 266   | 310   | 1854  | 0   |
| `/api/session/:id/commands`           | 2     | 1341  | 1345  | 1345  | 1345  | 0   |
| `/api/session/:id`                    | 3     | 842   | 1157  | 1345  | 1345  | 1   |
| `/api/sessions`                       | 37    | 198   | 128   | 522   | 1340  | 0   |
| `/api/session/:id/agents`             | 1     | 965   | 965   | 965   | 965   | 0   |
| `/api/session/:id/permissions`        | 1     | 758   | 758   | 758   | 758   | 0   |
| `/api/session/:id/questions`          | 1     | 758   | 758   | 758   | 758   | 0   |
| `/api/tmux/sessions`                  | 4     | 30    | 45    | 47    | 47    | 0   |
| `/api/system/stats`                   | 20    | 11    | 8     | 38    | 38    | 0   |
| `/api/projects`                       | 2     | 11    | 12    | 12    | 12    | 0   |

The frontend `lt:` counter did *not* turn red during this session.

### What the data overturned

- **S1 was wrong.** Long-task counter stayed quiet, so the
  `setInterval(0)` palette poller is not the cause of perceived
  stalls. Still worth fixing for cleanliness, but it's not the
  bottleneck.
- **The bottleneck is the OpenCode HTTP proxy.** Every per-session
  call that fans out to the running OpenCode instance lands in the
  750 ms to 2.95 s range. `/api/system/stats` (38 ms) and
  `/api/projects` (12 ms) confirm the Go process is fine when it
  doesn't talk upstream.
- **`/api/sessions` p95 522 ms / max 1340 ms is real** and matches S2:
  the lsof + per-port pending-prompts fan-out path. Average is fine
  because the 3 s lsof cache hides most calls; the tail is ugly
  because cache expiry forces a synchronous fan-out.
- **`/api/session/:id/changes` at 1.87 s is a mystery.** That handler
  is a pure DB walk over parts; no HTTP. Either contention with a
  sibling endpoint, or a missing index, or just a single noisy sample
  (count = 1).

### Code-side findings (independent of timing)

These came out of reading the proxy code paths after seeing the
numbers. Each one is referenced from a B-task below.

1. **Catalog endpoints (`/agent`, `/command`, `/provider`) are
   uncached.** Configuration data that changes rarely is re-fetched
   on every call. **B1.**
2. **`SessionInfo` makes 4 upstream HTTP calls per request:**
   `/mcp`, `/lsp`, `/provider` in parallel, then `/session/{id}/message`
   sequentially after the parallel block. The 4th can join the wait
   group. **B2.**
3. **Lsof discovery has TTL but no singleflight.** A cold mount fires
   5+ endpoints simultaneously; the first does lsof while the others
   block on the mutex. `golang.org/x/sync/singleflight` would coalesce
   them. **B3.**
4. **`/api/session/:id` proxies to OpenCode by default.** The DB has
   the same data and SSE pushes the live deltas. The live HTTP path
   exists for token/cost freshness during an active turn, but it
   costs 1.34 s p95 on every session refresh. **B4.**
5. **`/api/sessions` re-queries `/permission` and `/question` per
   running OpenCode every 5 s.** No cache, even though the SSE stream
   already pushes these for the connected session. **B6.**
6. **`/api/session/:id/changes` cost is unexplained.** Single sample,
   pure DB walk. Needs a server-side timing split before we know
   whether to fix anything. **B5.**

## Phase 2.6: diagnostic patterns (lessons learned)

These are heuristics for diagnosing future regressions. They came
out of chasing the wrong thing once and not wanting to do it again.

### `/api/system/stats` is the canary

`/api/system/stats` does pure local work. It reads
`runtime.MemStats` and a few uptime values. There is no path in
that handler that can take more than single-digit milliseconds
under any realistic load.

If `__ocmanPerf.summary()` shows `/api/system/stats` slow
**alongside** other endpoints, the **Go process itself is being
blocked**. Causes that fit this pattern:

- Upstream OpenCode is hung, and ocman has many goroutines piled up
  waiting on it (network resource pressure, GC roots).
- A goroutine is spinning at 100% CPU, starving the scheduler.
- The OS is paging hard (memory pressure), so even pure-Go work
  takes seconds.

**Do not start optimising ocman code based on this signal.** Check
upstream and the system first:

```sh
# Is OpenCode itself slow? (Replace 4096 with your actual port.)
time curl -s http://127.0.0.1:4096/permission > /dev/null

# How many running OpenCode instances?
lsof -iTCP -sTCP:LISTEN -P -n | grep opencode

# Is one ocman goroutine pegging a CPU?
ps -o pid,pcpu,pmem,etime,command -p "$(pgrep -f 'tmp/ocman' | head -1)"
```

If `/api/system/stats` is fast (single-digit ms) but other
endpoints are slow, *that's* when ocman code is at fault and
optimisation work makes sense.

### Idle vs. active comparison

The most reliable comparison is **two `__ocmanPerf` snapshots from
the same dashboard layout**: one with the tab idle for ≥ 30 seconds,
one after a few minutes of normal use. The idle snapshot isolates
ocman's polling cost; the active snapshot adds the per-session
catalog and proxy paths. Comparing them tells you which side
regressions live on.

## Phase 3: backend optimization plan

Tasks are keyed `B1`…`B7`. Each is independent; any subset can be
shipped. The order below is impact-first within reasonable risk.
**Re-run `__ocmanPerf.summary()` after each landed task** to confirm
the next one is still worth doing.

### Status

| Task | Status        | Commit                                                              |
|------|---------------|----------------------------------------------------------------------|
| B5   | landed | `feat: Log per-operation timing for SessionChanges DB calls`        |
| B1   | landed | `feat: Cache OpenCode catalog endpoints with 30s TTL and singleflight` |
| B3   | landed | `feat: Singleflight OpenCode port discovery to coalesce concurrent lsof` |
| B2   | landed | `perf: Run liveTokensAndCost in the SessionInfo parallel fan-out`   |
| B6   | landed (+timeout) | `fix: Cap pending-prompt fetch at 500ms…` + `perf: Cache pending-prompt fetches per port with 3s TTL` |
| B4   | deferred | Needs DB-vs-live freshness verification (see open questions)        |
| B7   | deferred | Only if measurements still show unexplained Go-side latency         |

The B6 work landed in two commits because the canary pattern above
turned up something else: a hung OpenCode instance was dragging every
dashboard request past 10 s through the shared 10 s HTTP timeout. The
fix is a tight 500 ms per-call timeout *plus* the planned 3 s TTL
cache. Together, one slow instance no longer blocks the dashboard
fan-out, and the cache window amortises the steady-state poll cost.

### B5: instrument `/api/session/:id/changes` (do first, lowest risk)

The 1.87 s sample is unexplained. Before touching anything, split
that endpoint's timing into "DB" vs "everything else" so we know
whether it's a real bottleneck or a single noisy sample.

- File: `internal/server/handlers.go` (handler) and a thin
  `time.Since` wrapper around the DB call inside the OpenCode
  adapter's `SessionChanges` method.
- Acceptance: log line includes `db_ms`, `total_ms` for that
  endpoint at INFO level when total exceeds the slow threshold.
- Risk: zero (instrumentation only).
- Effort: 30 min.

### B1: cache `/agent`, `/command`, `/provider` per (port, endpoint)

These are configuration data; OpenCode itself rebuilds them rarely.
A 30-second TTL cache eliminates the bulk of the per-session-page
load cost.

- File: `internal/platforms/opencode/provider/client.go`, where a
  `getJSONCached(port, path, ttl)` helper goes.
- Wire into `AgentCatalog`, `SlashCommands`, and `fetchOpenCodeProviders`.
  The latter is shared by `SessionModels` and `SessionInfo`, so
  both endpoints benefit.
- TTL: start at 30 s; expose as a constant for easy tuning.
- Acceptance: re-running the same `__ocmanPerf` flow shows
  `/api/session/:id/{models,agents,commands}` p95 < 100 ms after
  the first cache miss.
- Risk: low. Stale config for ≤ TTL. Worst case: user changes
  agents.json and waits 30 s to see it.
- Effort: 2-3 hours including TTL/race tests.

### B3: singleflight the lsof port discovery

When five endpoints fire on a SessionDetail mount, only the first
should pay for lsof. Today they all serialize on a `sync.Mutex` and
take turns observing the same answer.

- File: `internal/platforms/opencode/provider/client.go`
- Add `golang.org/x/sync/singleflight.Group` around the uncached
  path. Keep the TTL cache as the fast path.
- Acceptance: a synthetic test that fires N concurrent
  `discoverOpenCodePorts` from a cold cache observes exactly one
  uncached call.
- Risk: low. Standard library pattern.
- Effort: 1 h including the test.

### B2: fold `liveTokensAndCost` into the SessionInfo parallel fan-out

`SessionInfo` currently runs three calls in parallel, then a fourth
sequentially. Move all four into the same wait group.

- File: `internal/platforms/opencode/provider/info.go`
- Acceptance: `/api/session/:id/info` p95 drops to roughly
  `max(individual upstream call)` instead of
  `sum(parallel block) + liveTokensAndCost`.
- Risk: trivial. The four calls are independent; nothing in
  `liveTokensAndCost` depends on `mcp` / `lsp` / `provider` results.
- Effort: 30 min.

### B4: stop preferring live over DB for `/api/session/:id` (proposal, needs verification)

`fetchSessionFromOpenCode` proxies two upstream calls (`/session/{id}`
and `/session/{id}/message`) on every refresh, even though the DB
has the same data and SSE delivers the live deltas. Cost: 1.34 s
p95 per refresh.

**Open question before implementing:** how stale is the DB during
an active turn? OpenCode's persistence cadence is one INSERT per
streamed delta, so it should be ≤ 1 s behind. Need to confirm by
diffing the DB rollup against `liveTokensAndCost` while a session
is generating.

- Files: `internal/platforms/opencode/provider/operations.go`, possibly a
  query-flag plumbed through `platforms.Platform.Session`.
- Acceptance: `/api/session/:id` p95 < 100 ms in normal use; explicit
  refresh button still hits the live path; tokens/cost in the
  Composer don't visibly lag during a turn (manual verification).
- Risk: medium. The reason live-by-default exists is composer
  freshness; we'd need to confirm SSE-driven updates fully replace
  it.
- Effort: 2-3 h, mostly verification.

### B6: cache pending prompts per port

`/api/sessions` and `/api/sessions/notify` both fan out to every
running OpenCode for `/permission` and `/question` on every call.
A 3-second TTL (matching the lsof cache) eliminates ~60-80% of
those calls.

- File: `internal/platforms/opencode/provider/client.go`
  (`fetchPendingPrompts`).
- Acceptance: `/api/sessions` p95 drops below 200 ms; max latency
  no longer spikes at TTL boundaries the way it does today.
- Risk: low. Stale prompt state for ≤ 3 s; the SSE stream still
  pushes real-time updates to any connected SessionDetail.
- Effort: 1 h.

### B7: add backend pprof endpoint

Done. See
[Capture Go profiles from a running backend](#capture-go-profiles-from-a-running-backend).
Lock contention profiling is not included.

## Frontend cleanup (lower priority)

The original Phase 1 frontend suspects (S1, S4, S5) are not the
cause of perceived stalls per the measurement, but they're still
worth fixing for cleanliness and to reduce backend load. Suggested
order if/when we come back to them:

- **F1 (= old S5).** Pause Dashboard polling on `document.hidden`.
  30 min, very low risk. Reduces idle traffic on background tabs.
- **F2 (= old S4).** Coalesce favicon + bell pollers into one
  shared `/api/sessions/notify` poll. 2 h, low risk. Halves the
  dashboard-adjacent backend pressure.
- **F3 (= old S1).** Replace the `setInterval(0)` palette
  dispatcher with `useUiStore.subscribe`. 1-2 h, low risk.
  Cleanliness fix; not on the perf hot path.

These are deliberately not in the B-numbered list because the
backend wins are larger and unblock more user pain.

## Interaction measurement (frontend)

Opt-in client metrics for interaction latency, which matters more than
initial load. Off by default; when off, each hook point does one cached
boolean check.

**Enable:** open any page with `?debug`, or run
`localStorage.setItem('ocman:perf', '1')` and reload. Use the
localStorage flag when measuring a session page: `?debug` also turns on
the SSE debug overlay, which adds its own cost.

**Read** from the devtools console:

```js
__ocmanPerf.metrics()       // p50/p95/max/count per metric and label
__ocmanPerf.resetMetrics()  // start fresh before reproducing something
console.table(__ocmanPerf.entries())  // API calls, now with serverTiming
```

`metrics()` reports:

- `interaction`: Event Timing durations (16 ms threshold), keyed by
  `pointer|keyboard:<label>`. The label is the nearest `data-perf`
  attribute: `session-row`, `tool-call`, `composer`, `composer-send`,
  `palette`, `panel-tab`, or `palette-open` for the palette hotkeys.
- `loaf`: long-animation-frame duration and blocking time. `topLoafScripts`
  lists the scripts that took the most time.
- `sse.batch`: reducer time, events, messages and parts per SSE batch.
  `sse.commit` is the time from flush to React commit.
- `render`: React Profiler `actualDuration` for `SessionPage`, `Thread`,
  `SessionSidebar` and `RightPanel`. Production bundles report it only
  when built with `OCMAN_PROFILE=1`.
- `switch`: time from a session switch to the first frame after the new
  thread renders, labelled `hit` or `miss` depending on the session cache.
- `counters`: commit counts and `countRender` counts per component.

When the tab is hidden, the summary is sent to `POST /api/debug/log` and
written to the backend log as `[ocman:perf] summary`. Entries come from
PerformanceObservers, so `usePerformanceCleanup` clearing the performance
buffer does not lose them.

**Bench** (`frontend/perf/`, separate from the e2e suite):

```sh
cd frontend
pnpm perf                                  # profiling build + all scenarios
PERF_SCENARIOS=stream,switch PERF_LABEL=x pnpm exec playwright test -c playwright.perf.config.ts
PERF_DIST=perf/dist-base ...               # serve another build, e.g. a baseline
PERF_CPUPROFILE=1 ...                      # also save a .cpuprofile per scenario
node perf/compare.mjs ../tmp/perf/a1.json,../tmp/perf/a2.json ../tmp/perf/b1.json,../tmp/perf/b2.json
```

It serves the bundle on port 8338 with every `/api` route mocked and no
backend. It replaces `EventSource` with an in-page replay at a fixed rate
and applies a 4x CPU throttle. The fixtures are large: 150 messages, 300
tool calls including 75 edit diffs, 200 sidebar sessions, a 9 kB streamed
markdown answer and a running subagent. The scenarios are stream, type
while streaming, expand tool calls, scroll, switch sessions (cache hit and
miss), idle, and stream with a subagent. Results are written to
`tmp/perf/<label>.json`.

On a loaded machine, compare interleaved A/B runs: pass comma-separated
runs to `compare.mjs`, and it prints the median of each cell.

Findings that are easy to miss:

- assistant-ui drops its conversion cache whenever the `convertMessage`
  function changes identity. Keep it module-level.
- `rehype-highlight` builds a lowlight instance with ~37 languages every
  time it is attached, and react-markdown attaches plugins on every
  render. Keep one shared transformer.
- `content-visibility: auto` on message rows cut streaming blocking time
  by ~70%. It was not adopted because jump-to-message computes offsets from
  estimated row heights and missed its target by ~3600 px. Revisit only
  with a scroll-to-target that re-aligns after rows render.

## Open questions / things to revisit

- **Does B4 actually break composer freshness?** Needs a controlled
  test: open a session, send a prompt, watch the cost number.
  Verify that the DB-only path stays within ≤1 s of the live path.
- **What's the actual story on `/api/session/:id/changes`?** B5's
  instrumentation now logs `parts_ms` and `session_ms` separately
  whenever the operation exceeds 200 ms. Next time the endpoint
  shows up slow in `__ocmanPerf`, grep the server log for
  `op=session_changes` and look at the field breakdown. That
  tells us whether it's the parts query, the session metadata
  fetch, or the in-memory aggregation.
- **Connection reuse to OpenCode:** the upstream `http.Client` has
  no custom transport. Default `http.DefaultTransport` should reuse
  loopback connections, but the latencies were too high for warm
  reuse during the original measurements. After B1/B2/B3/B6 most
  per-call latency is now upstream-bounded, so this is less
  pressing. Revisit only if measurements show OpenCode itself
  responding instantly while ocman still reports proxy latency.

## Reference: relevant files

### Backend
- `internal/server/server.go`: mux assembly, middleware wiring.
- `internal/server/middleware.go`: request-timing logger.
- `internal/server/handlers.go`: `/api/sessions`, `/api/sessions/notify`,
  `applyGitInfo`.
- `internal/platforms/opencode/provider/adapter.go`: Sessions(), port discovery.
- `internal/platforms/opencode/provider/client.go`: upstream HTTP helpers
  (`getJSON`, lsof discovery, prompt fetch). Where B1/B3/B6 land.
- `internal/platforms/opencode/provider/operations.go`: per-session catalog
  methods (`AgentCatalog`, `SlashCommands`, `SessionModels`,
  `Session`). Where B4 lands.
- `internal/platforms/opencode/provider/info.go`: `SessionInfo` parallel
  fan-out. Where B2 lands.
- `internal/git/info.go`: git status cache (30 s TTL).

### Frontend
- `frontend/src/App.tsx`: top-level pollers and dev handles.
- `frontend/src/pages/Dashboard.tsx`: 5 s `/api/sessions` poller.
- `frontend/src/pages/SessionDetail.tsx`: the polling jungle.
- `frontend/src/lib/api.ts`: `fetchJSON` / `postJSON` (instrumented).
- `frontend/src/lib/perfRing.ts`: perf ring buffer.
- `frontend/src/lib/perfMonitor.ts`: interaction metrics (`__ocmanPerf.metrics()`).
- `frontend/perf/`: interaction bench (`pnpm perf`).
- `frontend/src/lib/useLongTaskMonitor.ts`: long-task observer.
- `frontend/src/components/ResourceViewer.tsx`: process resources and backend uptime in Activity.
