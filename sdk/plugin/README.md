# Go plugin SDK

## Optional navigation icons

Icons are ordinary metadata, not a grant or opt-in capability. Leave `Icon` nil
to keep the puzzle icon. A document-indexing workspace can select a bundled
Bootstrap icon without serving any bytes:

```go
description.Icon = &plugin.IconDescriptor{Bootstrap: "journal-text"}
```

Use bare names, not `bi-` class names. Unknown names fall back to puzzle.
An unrelated equipment-maintenance workspace can embed its own monochrome SVG:

```go
//go:embed assets/wrench.svg
var assets embed.FS

// In the plugin's description constructor:
description.Icon = &plugin.IconDescriptor{Path: "assets/wrench.svg"}

// In the existing handler dispatcher:
if call.Capability == "asset" {
    return plugin.AssetHandler(description, assets)(ctx, call, emit)
}
```

Import `embed` for `embed.FS`. Do not add `asset` to `Capabilities` or add grants.
The host automatically negotiates the standard asset method for an SVG icon.
`AssetHandler` reads only the exact declared path, capped at 64 KiB, and validates
the SVG. It works with an embedded filesystem, independent of the process working
directory. The path must be relative, slash-separated ASCII, with a `.svg` suffix
and no empty, `.` or `..` segments, URLs, backslashes or percent escapes.

Safe icons use `svg`, `g`, `path`, `circle`, `rect`, `ellipse`, `line`, `polyline`,
`polygon`, `title` and `desc`. Basic geometry, `viewBox`, `fill="none"`,
`stroke="currentColor"`, numeric stroke widths, line caps/joins, fill rules,
opacity and numeric transforms are supported. Remove XML declarations, editor
namespaces, styles, classes, events, links, references and embedded images. The
browser uses an alpha mask colored with `currentColor`, not inline SVG markup.
Missing, invalid or failed assets retain puzzle. Existing page/UI permissions and
installation approval still apply, but icons require no additional permission.

The SDK is the Go module `github.com/ocman/ocman/sdk`, nested in this
repository's `sdk/` directory. Add it to a plugin with the default Go proxy and
checksum database; no `replace`, `GOPRIVATE` or vendoring is needed:

```sh
go get github.com/ocman/ocman/sdk@latest
```

Import `github.com/ocman/ocman/sdk/plugin` and, from tests,
`github.com/ocman/ocman/sdk/plugin/conformance`. The module requires Go 1.25 or
newer and depends only on the standard library. It does not pull in the ocman
application module.

`plugin` aliases the canonical DTOs, codecs and stream validator in
[`github.com/ocman/ocman/sdk/protocol`](../protocol/README.md). The ocman host
imports that package too, so there is one wire definition.

## Versioning

The SDK is versioned separately from ocman, with tags prefixed `sdk/`
(`sdk/v0.1.0`, `sdk/v0.2.0`, ...). The Go toolchain resolves them as module
versions `v0.1.0`, `v0.2.0`, and so on. Plain `vX.Y.Z` tags release the ocman
application and never change the SDK version.

- CI tags a new version on `main` whenever non-Markdown files under `sdk/`
  change (`scripts/sdk-next-tag.sh`). The first tag is `sdk/v0.1.0`.
- Before v1, a `feat` commit or a breaking Go API change bumps the minor.
  Any other change bumps the patch.
- From v1, breaking Go API changes need a new `/v2` module path.
- Wire compatibility does not depend on SDK versions. The handshake negotiates
  protocol and capability versions as described in the protocol contract, so an
  SDK release does not need a matching ocman release.

To tag manually (for example, when CI cannot), tag the commit on `main` and
push the tag to Forgejo. The GitHub mirror then carries it to the Go proxy:

```sh
git tag -a -m "SDK v0.1.0" sdk/v0.1.0 <commit>
git push origin sdk/v0.1.0
```

The SDK is optional. Any language can read and write NDJSON according to the
[protocol contract](../protocol/README.md). `action.v1` is unary;
streaming is available to separately negotiated capabilities. `pane.v1` is also
unary: declare owner-local `Panes`, request `PaneProjectGrant`, and use
`PaneHandler` to return a validated `PaneTree`. The bundled
[Beads plugin](../../examples/ocman-plugin-beads/main.go) is a working example.

## Executable lifecycle

Build the working example and run the SDK tests from the `sdk/` directory.
Root `go test ./...` does not include the nested module:

```sh
cd sdk
go build -o /tmp/ocman-plugin-fixture ./examples/ocman-plugin-fixture
go test ./...
```

An executable accepts exactly one argument, `describe` or `serve`, and reads
`OCMAN_PLUGIN_TOKEN`. Pass these to `plugin.Run` with the description, stdin,
stdout and handler. See [the example](../examples/ocman-plugin-fixture/main.go).
Use stderr for diagnostics. Never print logs or launch tokens to stdout.

`Run` emits the token-bound description in either mode. Describe exits immediately.
Serve validates the host's negotiated versions before dispatching calls. It owns
and closes the supplied pipes, including on cancellation. Pipe `Close` methods
must unblock pending I/O. The helper does not supervise or restart processes.

In serve mode, call `ReadConfiguration` before `Run` to read the fd-3 launch
payload: `Values` holds every declared setting as raw JSON, and `Catalog` the
host-injected agent and model snapshot for plugins that declared `WantsCatalog`
alongside their required `project` setting. The catalog is nil when the host
omitted it (no project configured, or no reachable local instance).

Handlers receive the operation ID and absolute deadline through `Call`, plus a
context cancelled on deadline, cancel frame, shutdown or connection termination.
Handlers must honor that context. They may execute concurrently up to the declared
limit. Use `emit` sequentially and only before returning. The SDK assigns chunk
sequences and emits one terminal result. Shutdown abandons calls without further
output. The host still enforces its deadline and process-kill grace period if a
handler ignores cancellation.

Return `plugin.Failure(plugin.ErrorConflict)` or another documented category for
a normalized error. Context errors map to `cancelled` or `deadline_exceeded`.
Other errors become `internal`; diagnostic text never enters a result.

`ActionHandler` dispatches declared actions, rejects undeclared context fields,
and validates the closed action-result union. It accepts additive invocation
fields, but action results intentionally reject unknown fields. The host owns
approval, current grants, confirmation and deduplication. Requested grants are
declarations, never approval; plugins receive only the minimized context.

`RunWithEvents` is `Run` plus a plugin-initiated event source, for capabilities
whose inbound direction is not a response to a host call. Events for a capability
the host did not negotiate are dropped rather than failing the process; a closed
channel is not an error. `ConversationHandler` serves `conversation.v1` reply
calls and `NewConversationMessage` builds a validated inbound message event;
`SessionHandler` serves `session.v1` completed-turn calls. `NewSessionRun(operationID, params)`
builds a validated inbound run call. Send it with `RunWithRequests` using a
`Request{Call: call, Replies: make(chan Result, 1)}`. The channel receives the
correlated immediate `{sessionId}` or error; completion arrives separately.
Host and plugin request IDs use independent sequences. Completion consumers
must durably deduplicate operation IDs across retries and process restarts.
Declare `ErrorSessionCapability` (session 1.11) to learn about failed turns:
`SessionCompleted.Error` then holds one display line with the reason, and `Text`
holds any partial reply or is empty. Check `Error` before using `Text`.
With an older version a turn that fails without text is never delivered.
Declare `ReasoningSessionCapability` (session 1.12) to choose a run's reasoning
effort with `SessionRunParams.Reasoning`, together with `Model`.
Declare `ActivitySessionCapability` (session 1.13) and use `ActivitySessionHandler`
to also learn which tools a turn uses, for requests with `Stream` set.
See
[the Slack plugin](../../examples/ocman-plugin-slack/main.go) for both directions.

## Managed project sessions

Declare `ManagedSessionCapability` (session 1.10) to run on a branch with
`SessionRunParams.Worktree`, pin `PermissionRules` for one run, and supervise
runs with `NewSessionStatus`, `NewSessionAbort` and `NewSessionRespond`. Request
only the grants you use: `SessionWorktreeGrant`, `SessionRulesGrant`,
`SessionControlGrant` and `SessionPermissionsGrant`. Name a run by the operation
ID you gave `NewSessionRun`. Send the calls through `RunWithRequests`; a status
result decodes into `SessionStatus`. A call over the 1 MiB frame limit gets a
local `invalid_argument` result without closing the stream. See the
[wire contract](../protocol/README.md#managed-project-runs-minor-10).

## Navigation badges

Add `plugin.NavBadgeCapability` to `Description.Capabilities` and
`plugin.NavBadgeGrant` (`nav.badge`) to `Description.RequestedGrants`. Once the
owner approves the grant, the serve backend can update its existing workspace
link even when no plugin UI is mounted. This works with `page.v1` and with a
hub-local `ui.v1` index. It does not create a link or change where it opens.

Build an event with `plugin.NewNavBadge` and send it on the backend event
channel passed to `plugin.RunWithEvents` or `plugin.RunWithRequests`:

```go
plugin.NewNavBadge(plugin.NavBadge{Kind: plugin.NavBadgeDot})
plugin.NewNavBadge(plugin.NavBadge{Kind: plugin.NavBadgeCount, Count: 7})
plugin.NewNavBadge(plugin.NavBadge{Kind: plugin.NavBadgeClear})
```

Handle the constructor's error before enqueueing the event. Each event
replaces the previous state; counts are absolute, not increments. Use
`NavBadgeClear`, not a zero count, to remove it. Valid counts are 1 through
`plugin.NavBadgeMaxCount` (999,999). Navigation displays `99+` above 99.
Publish the initial state once the backend knows it, then publish on changes.
The SDK drops events if the capability was not negotiated (older host or
missing grant). Ocman holds the badge only for the current serve connection;
after restart, the new backend must confirm state again before publishing.

### Wiring the recorder

Use the backend's confirmed live-capture state as the source of truth. Emit a
dot only after capture is confirmed active. Clear on stop, failure, or loss of
confirmation, including a disconnect from the capture service. A start request,
pending or scheduled capture, and post-processing should not show a dot. On
serve startup, default to no badge until live capture is confirmed. Use no
count, meeting ID, title, participant, transcript, or other meeting content.
None of this depends on visiting the recorder page or on its entry redirect.

## Toast notices

Add `plugin.NoticeCapability` to `Description.Capabilities` and
`plugin.NoticeGrant` (`notice.toast`) to `Description.RequestedGrants`. Once
the owner approves the grant, the serve backend can show persistent toasts on
every ocman page, even when no plugin UI is mounted.

Build a snapshot of all currently active notices with `plugin.NewNotices` and
send it on the backend event channel passed to `plugin.RunWithEvents` or
`plugin.RunWithRequests`:

```go
event, err := plugin.NewNotices(plugin.Notice{
	ID:        "recording-42",
	Tone:      plugin.NoticeToneWarning,
	Title:     "Recording meeting",
	Body:      "Audio from this Mac is being captured.",
	StartedAt: started.UnixMilli(),
	Actions:   []plugin.NoticeAction{{ActionID: "stop-recording"}},
})
// Later, to remove every notice:
event, err = plugin.NewNotices()
```

Handle the constructor's error before enqueueing the event. Each event
replaces every notice the plugin published before; there is no add, update or
remove event. The rules are:

- At most `plugin.NoticeMaxNotices` (3) notices with distinct lowercase IDs.
- `Tone` is `info`, `warning` or `critical`.
- `Title` is required plain text of up to 80 characters. `Body` is optional,
  up to 240 characters. Neither may contain line breaks, `<`, `>` or `://`.
  The host renders both as text, never as HTML, markdown or links.
- `StartedAt` is optional Unix milliseconds, up to
  `plugin.NoticeMaxStartedAt` (the end of year 9999). The toast shows the
  elapsed time.
- `Actions` lists up to two action IDs the plugin declared through `action.v1`.
  The host shows each declared label and runs the action through the action
  broker, with its confirmation and operation-ID deduplication. Only granted
  actions with placement `global` appear, because a toast has no project,
  session or workspace context. Other references are dropped without hiding the
  notice. Global actions run on the hub, so notices from remote owners show text
  only. A `global` action also appears in the command palette.

Users can dismiss a toast in their browser. It stays hidden while its ID is
active and shows again if the plugin publishes the ID after clearing it. Use a
new ID for a new occurrence, such as one per recording.

Set `Placement` to `plugin.NoticePlacementHeader` to show the notice as a pill
at the right of the app header instead. A header pill cannot be dismissed, so it
stays until the plugin clears it. Clicking it opens the plugin's in-app
`HeaderPopover` export when its UI is available on the hub. Without one, ocman
shows the title, body, elapsed time and declared actions. Header pills use the
same snapshot, actions and text rules as toasts.

`HeaderPopover` receives `noticeId`, `onClose` and `trigger`: what opened it,
`click`, `shortcut` or `hover`. Export `headerPopoverOnHover = true` next to it to
also open it while the pointer rests on the pill. Then it must not act by itself
while `trigger` is `hover`. `trigger` changes to `click` or `shortcut` when the
user then clicks the pill or presses its shortcut, which also keeps the popover
open. Older hosts pass no `trigger` and never open a popover on hover.

Hosts released before header pills reject a snapshot that contains a `placement`
key, even `toast`, and drop every notice in it. Omit `Placement` until the host
version that supports it is installed; the default is a toast.

A header notice can set `Shortcut`, such as `Alt+Shift+KeyH`, to open its pill
from the keyboard on every page. It is `Alt+`, optionally `Shift+`, then a
physical key code (`KeyboardEvent.code`): a letter, digit, function key, `Space`
or punctuation key. Let the user choose it. Ocman's own shortcuts win when both
use the same keys, and shortcuts of remote owners are ignored. Put
`data-shortcut-recorder` on the control that records a new shortcut, so the
current one does not run while that control has focus. A `keydown` listener on
`window` in the capture phase sees keys ocman already uses with
`defaultPrevented` set. As with `Placement`, older hosts drop every notice in a
snapshot with a `shortcut` key, so omit it when the user chose none.

The SDK drops events if the capability was not negotiated (older host or
missing grant). Ocman holds the notices only for the current serve connection.
Process exit, restart, disable and grant revocation clear them. After a
restart, the new backend must publish its state again.

### Recorder stop toast

Declare a `global` command-palette action, for example `stop-recording` with
label `Stop recording` and a confirmation. Publish the notice only after live
capture is confirmed active, with `StartedAt` set to the capture start. Publish
an empty snapshot on stop, failure or loss of confirmation. On serve startup,
publish nothing until capture is confirmed. Keep meeting titles, participants
and transcript text out of the notice.

## Microphone use

A plugin that opens a microphone can tell other plugins, so that one watching
for microphone activity does not mistake it for something else. Add
`plugin.MicrophoneCapability` to `Description.Capabilities`, and request
`plugin.MicrophoneClaimGrant` to publish, `plugin.MicrophoneReadGrant` to read,
or both.

```go
event, err := plugin.NewMicrophoneClaim(plugin.MicrophoneViaBrowser)
// Later, when the microphone closes:
event, err = plugin.NewMicrophoneClaim(plugin.MicrophoneViaNone)
```

Send the events like notices. A claim expires after `plugin.MicrophoneClaimTTL`
(30 seconds), so send it again while the microphone stays open. Use
`MicrophoneViaBrowser` for a browser tab and `MicrophoneViaNative` for your own
process or helper: the operating system attributes them to different apps.

To read, send `plugin.NewMicrophoneStatus(operationID)` through
`RunWithRequests` and decode the result into `plugin.MicrophoneStatus`. It lists
the other plugins on the same ocman machine. An older host or a missing grant
gives an error result; treat that as "unknown" and carry on without it.

While a claim lasts, ocman also shows the plugin's own header notices with
a dot and an animated border, so the user can see that the microphone is in use.
The popover then starts with "Microphone in use", also above your `HeaderPopover`.

A claim is information, not a lock. Two plugins can use the microphone at once,
and each decides for itself how to react. A browser claim does not say which
computer the browser runs on.

## In-app UI

`ui.v1` lets a plugin ship a routed React index built with
[`@ocman/plugin-vite`](../plugin-vite/README.md) and
[`@ocman/plugin-ui`](../plugin-ui/README.md). Declare `UICapability`, owner scope
and `UIAppGrant`. Set `Description.UI` with `NewUIDescriptor(sdkRange, bundles...)`
and serve calls with `UIHandler(description, call, bundles...)`. Pass the same
bundles to both: the descriptor binds their checksums into approval, and the
handler streams them in bounded chunks. `call` receives the plugin-defined method
name and raw JSON params. Return `Failure(ErrorNotFound)` for unknown methods.
`conformance.RunUI` checks the whole contract. See the
[catalog example](../../examples/ocman-plugin-catalog/main.go).

## Agent tools

`tool.v1` lets agents call a plugin's tools through ocman's MCP endpoint.
Declare `ToolCapability`, owner scope, `ToolAgentGrant` and `Description.Tools`,
then serve them with `ToolHandler(map[string]ToolFunc{...})`. A plugin may
declare several tools, or build one tool with `NewOperationTool`, which
dispatches named operations behind a built-in, grant-filtered `help`.
`conformance.RunTools` checks the contract. See
[Plugin agent tools](../../docs/features/plugin-agent-tools.md) and the
[examples](../examples/agenttools/agenttools.go).

## Host-rendered workspaces

Plugins have one navigation entry per owner, named by `Description.Name`.
Declared root pages become host-generated tabs named by `PageDescriptor.Label`.
The plugin does not implement tab markup or navigation routing.

Declare `PageTableCapability` for page 1.4 to use `summary` and `severity` displays.
`PageSummary{Label: "Race condition", Description: "src/model.go:12"}` renders
a two-line cell. Optional `Count` shows an additional-item badge. A summary in
the first column links its name to details. Severity values are lowercase
`critical`, `high`, `medium`, `low`, `info` or `unknown`. Earlier negotiated minors
must receive text cells instead.

Set `PageCollection{DetailPresentation: "drawer"}` to show item details in the
host's right drawer while retaining the list and pagination. The host performs
an owner-qualified read with the row's opaque item ID and renders the returned
`PageDetail` properties. No plugin UI code is needed. Configuration rows carrying
`ProjectID` retain navigation behavior. Omit this preference on older minors.

Declare `PageModelCapability` for page 1.3 to use `PageField{Type: "model"}`.
The host renders its native searchable model picker from the owner's platform
catalogs without requiring a project. Values are platform-qualified model
references, with an empty string selecting the default. Older hosts reject the
new field rather than rendering it as free text.

Independent plugin workspaces use collection item IDs, not project identities.
For bounded plugin-owned tools in a private session, see
[plugin session tools](../../docs/features/session-tools.md). Declare
`ToolSessionCapability` and obtain `SessionToolsGrant`; the host denies native
tools and routes only the supplied catalog back through `SessionToolHandler`.
Workspace actions declare placement `plugin` with the `context.workspace` grant.
Model-only sessions use `PluginSessionCapability`, `SessionPluginGrant`, and
`SessionRunParams{WorkspaceID: id, NoTools: true}`. The host chooses a private
per-workspace directory; project IDs, subpaths and enabled tools are refused.
Background runs set `Archived: true` and declare `ArchivedSessionCapability`
(session 1.3); the session is created archived. `NewSessionRun` marks 1.3 as
the minimum, and an older negotiated version gets a local `invalid_argument`.

For grouping a workspace run under its source project, declare
`AssociatedSessionCapability` and add `SessionAssociateGrant`. Set
`AssociatedProjectID` alongside `WorkspaceID`; unlike `ProjectID`, this does not
select an execution directory or grant file access. Keep the existing `NoTools`
or `ReadOnly` policy. The association is durable per workspace directory, so use
a separate workspace or prepared-source subpath for each project. See
[session 1.6](../protocol/README.md#project-association-minor-6) for the contract.

For plugin-local storage and a single homepage read without project discovery,
use `PluginPageCapability` for page 1.2, request `PagePluginGrant`, and declare
`PageDescriptor{Scope: "plugin"}`. The homepage request has no project identity.
Explicit project IDs still receive owner-local authorization. Collection rows
can carry `ProjectID` to link to a scoped editor. Session and action grants are
unchanged. The contribution guide explains the compatibility and trust rules.

For forms, lists, item details and submit-time validation, declare
`PageContributionCapability` for page 1.1. The full supported contract and
getting-started example are in the [contribution guide](../../docs/features/plugin-contributions.md)
and [workspace example](../../examples/ocman-plugin-workspaces).

Declare `PageCapability`, request `PageProjectGrant`, and add `PageDescriptor`
entries to expose typed project workspaces in navigation. Dispatch page calls to
`PageHandler`. The host checks the executing owner's project identity and grants;
the plugin receives `PageRequest` with a project ID, revision and optional values.
Return `PageDocument` with bounded `PageField` schemas, sanitized values and a
pane tree; return an empty slice, not null, when a page only shows results.
Validate all saves, compare revisions and use atomic private writes.
Never return stored passwords. Field type `secret` renders write-only password
input, but the plugin must remove persisted secrets from response values itself.

## Conformance tests for external plugins

For project-scoped model work, declare `ProjectSessionCapability`, request
`SessionRunGrant` and `SessionProjectGrant`, and use `RunWithRequests`.
`NewSessionRun` marks session 1.1 as the minimum when `ProjectID` or `NoTools`
is set. `RunWithRequests` uses the exact negotiated wire version when admitting
each call. If only 1.0 was negotiated, extension fields receive a local
`invalid_argument` result without closing the stream.
The owner resolves the project ID; no global project setting or provider keys
are needed. Empty model/agent selections use the host defaults. `NoTools` pins
all-tools-denied rules before queueing. Handle `SessionCompleted.Usage` as
optional observed consumption, never assume absent metadata means zero cost.
From session 1.11, treat a completion with `Error` as a failed run even when it
has `Text`.

Import `github.com/ocman/ocman/sdk/plugin/conformance` from a Go test package.
The executable being tested can be written in any language. Supply deterministic,
side-effect-free calls through `conformance.Cases`:

- `Success`: an action.v1 call returning a valid unary result.
- `Wait`: a call that waits for its deadline or cancellation.
- `Error` and `ErrorCategory`: a call returning the specified normalized error.
- `Stream`: an optional non-action call producing chunks followed by a result.

```go
func TestPlugin(t *testing.T) {
    conformance.Run(t, "/absolute/path/to/ocman-plugin-example", cases)
    conformance.RunActionGrants(t, "/absolute/path/to/ocman-plugin-example",
        plugin.ActionInvocation{
            ActionID: "session",
            Context: plugin.ActionContext{SessionID: "ses-1", OwnerID: "local"},
        })
}
```

`Run` verifies describe/serve identity and launch binding, negotiation and rejected
offers, additive fields, framing and stream order, expired and elapsed deadlines,
cancellation, normalized errors and shutdown with work in flight. Each subprocess
has a five-second test timeout and a minimal environment.

`RunActionGrants` uses the real host broker to verify denied admission, granted
dispatch, context minimization, deduplication and revoked cached results. Select
an action with nonempty required grants and valid context for its placement.
Include extra context fields to exercise minimization. Confirmation-required
actions are supported. No grant approval is sent over the wire.

`RunConversationGrants` covers `conversation.v1`: the declaration contract, a
denied and then granted reply dispatch through the real host broker, and denial
of an inbound message naming a project other than the configured one. Pass the
project directory the test configuration approves.

`RunSessionGrants` covers `session.v1`: the declaration contract, a denied and
then granted run dispatch through the real host broker, denial of traversal and
absolute subpaths, closed-parameter enforcement, and the completed call
reaching the plugin exactly once with its stable operation id. Pass the
project directory the test configuration approves.

The fixture's additional `fixture.v1` capability offers `stream`, `wait` and
`error` solely for testing. Production plugins do not need that capability.
The integration test also discovers the built fixture and launches it through
the real host process supervisor. Neither the SDK nor the fixture implements
service integrations, installation, registries, updates or reattachment.
