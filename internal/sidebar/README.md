# Compact session browsing

The conversation sidebar calls `GET /api/sessions?view=sidebar`. Its local
platforms share one SQL query. The regular session API keeps its richer
accounting response for pages that explicitly need it.

The dashboard sessions list and conversation sidebar share this endpoint.
It can send gzip for large responses without changing the JSON or the page
boundary. The validator describes the same snapshot across both encodings;
no extra cache lifetime or refresh delay is introduced.

To reproduce the large-history measurements on disposable SQLite stores, build
both binaries with the same fixture and production frontend. The overlay
substitutes just the three changed production files for the baseline build:

```sh
(cd frontend && pnpm install --frozen-lockfile && pnpm build)
mkdir -p .dev/session-history
python3 - <<'PY'
import json, pathlib, subprocess
out = pathlib.Path('.dev/session-history').resolve()
replace = {}
for path in ('internal/server/http_snapshots.go', 'internal/server/sidebar_sessions.go', 'internal/sidebar/reader.go'):
    original = out / ('base-' + pathlib.Path(path).name)
    original.write_bytes(subprocess.check_output(['git', 'show', '10443c502:' + path]))
    replace[str(pathlib.Path(path).resolve())] = str(original)
(out / 'baseline.json').write_text(json.dumps({'Replace': replace}))
PY
go test -overlay="$PWD/.dev/session-history/baseline.json" -c -o .dev/session-history/before.test ./internal/server
go test -c -o .dev/session-history/after.test ./internal/server
for phase in before after; do
  python3 scripts/bench-session-history-browser.py ".dev/session-history/$phase.test" 5
done
for phase in before after after before before after; do
  GOMAXPROCS=4 /usr/bin/time -p ".dev/session-history/$phase.test" -test.run '^$' \
    -test.bench '^BenchmarkSessionHistoryPage$/^owners=[14]$/^(list|sidebar)$' \
    -test.benchmem -test.benchtime 40x -test.cpu 4
done
```

For each fixed-count run, add the reported `user` and `sys` times, then take
the median of the three totals for each phase. To compare the 50-row reads,
include `list-50` and `sidebar-50` in the benchmark filter.

The fixture uses 12,000 rows per owner, one or four isolated owners, and real
sidebar SQL and HTTP snapshot handling. Remote replies round-trip through JSON
in process; the fixture doesn't measure gRPC network latency. The browser
loads the embedded production bundle, with unrelated APIs mocked. It records
encoded list bytes and time from request start to a painted, visible row on a
390 px viewport with 4× CPU slowdown. The fixture applies 70 ms latency and
200 kB/s to the session-list response only.

Against `10443c502`, five visits per view gave these medians:

| Owners | View | First usable row | Encoded body |
| --- | --- | ---: | ---: |
| 1 | Sessions | 3,391 → 1,575 ms | 420,699 → 22,258 B |
| 1 | Sidebar | 3,161 → 1,143 ms | 427,421 → 22,684 B |
| 4 | Sessions | 3,514 → 1,369 ms | 425,423 → 21,745 B |
| 4 | Sidebar | 3,853 → 1,335 ms | 460,140 → 23,511 B |

In three alternating backend runs of 40 cold requests per case on an Apple
M4 Max, median process CPU for the combined run (including fixture setup) was
14.52 → 13.83 seconds. Allocations per cold request fell 20–27%, with allocated
bytes down 16–17% for four owners. Single-owner handler time was roughly flat;
the observed mobile gain comes mostly from transferring less data.
Reading only 50 rows was cheaper but didn't preserve the inventory used by
client-side filters, sorting, or archive navigation. The page size stays the same.

`state_conv.db` owns `session_sidebar`, updated in the ingestion transaction
after normalized messages change. It contains scalar display metadata, latest
visible message metadata, native-child visibility and project-directory scope.
It never stores a second conversation payload. The appended migration backfills
the projection without resetting history or ingestion checkpoints. The sparse
`session_sidebar_model` table, refreshed with each row, holds the latest visible
assistant model for the preview card's `lastModel`.

The read connection opens both databases read-only. It attaches the authoritative
`state.db` as `core`, joining catalogue publication/purge/source checks and user
flags directly instead of asynchronously copying them. Routine and Factory
origin fields support `origin` and `originId` filters before pagination. Seen,
pin, archive and snooze flags use indexed joins. Sidebar reads do not count unread
messages or load JSON payloads or accounting aggregates.

Bounded pages scan the global `updated_at DESC,id` index before identity joins,
so the limit stops work after enough eligible rows rather than after sorting
the complete inventory. All visibility filters still precede the limit.
Unbounded inventories retain planner-selected join order. Halt propagation starts
from indexed halt settings with separate canonical and legacy identity lookups,
then walks only their native ancestors within the source.

An owner-local module copies platform event caches into
`sidebar_session_observation`, keyed by Ocman session ID, every 500 ms. A live
native session without a catalogue binding is given an Ocman ID first. It never lists transcripts, contacts supervisors or discovers
directories. Observations carry an adapter generation and a three-second lease;
a restart, a disconnected stream or an expired lease cannot establish busy.
Only pending prompts enter the bounded, source-scoped native ancestor walk.
Background task/service counts are checkpointed in the same transaction. Known
unfinished work continues to gate completion-based archive resurfacing when the
foreground lease expires; disconnection is not task completion. Generation
checks still prevent borrowing background observations from another runtime.
Only headless streams update these counts. Lifecycle overrides are stored in
the owner-local catalogue and applied before checkpointing. Count changes notify
the browser only after the checkpoint, without emitting a foreground idle edge.

Branch observations are persisted when the owner's existing Git-info endpoint
samples a directory. Older branch responses cannot overwrite newer samples.
The sidebar renders the stored branch while fresh Git information is unavailable.

Remote owners receive the same query through the optional `SessionsReq`
sidebar payload. Existing richer RPC behavior remains unchanged when absent.
For remote rows the hub reads its display preferences in one additional metadata
query, passes pinned/snoozed identities and seen cutoffs to the owner, and applies
hub-local flags without consulting native platforms. Remote origin tags survive.
Notifications and the running count use the compact path too. Conversation
headers reuse their already-loaded metadata and totals rather than running
another platform-wide summary/enrichment pass.

Conversation and metadata readers have a separate read-only WAL pool from the
history writer, so a large ingestion transaction cannot queue an interactive
read behind its connection. Both snapshot commits and stream deltas update the
sidebar projection atomically. The appended v12 migration repairs v11 projections
that predated stream maintenance without touching history or checkpoints.
