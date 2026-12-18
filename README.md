# GongoScript

GongoScript is a pure Go interpreter for a subset of JavaScript. When a
script waits for an external result, you can save its state, stop the
process and resume it later in another process running the same build.

```js
const invoice = await tools.invoice(42)
if (!await tools.approve(invoice.total)) return "declined"
return await tools.send(invoice.id)
```

Your application decides which tools exist and how to handle each request.
Scripts have no built-in access to files, the network, processes or timers.
The interpreter uses only the Go standard library and runs without CGO.

**Experimental.** The API and snapshot format can change. Read the
[security guidance](SECURITY.md) before running untrusted scripts.

## Try it locally

From a checkout, install Go 1.27.5 with [mise](https://mise.jdx.dev/) and
run the [workflow example](examples/workflow/main.go):

```sh
mise install
mise exec -- go build -o bin/gongoscript-worker ./cmd/gongoscript-worker
mise exec -- go run ./examples/workflow
```

Each worker exits after one step. The parent supplies simulated tool results
and advances the clock by three days for an approval. The example runs
without persistent storage or an OS sandbox. See
[durable sessions](#durable-sessions-experimental) for the Go API.

## Run a script

```sh
mise run build
./bin/gongoscript -e 'return [1, 2, 3].map(n => n * 2)'
# [2,4,6]
```

Pass a file path or pipe source to stdin. Use `return` for the JSON result on
stdout. Console messages go to stderr. The CLI timeout defaults to 5 seconds.

## Interactive sessions

Run `./bin/gongoscript` in a terminal. The `...` prompt means the current
input needs another line. Use `-` to read stdin as one script instead.

```console
> let count = 0
undefined
> function next() {
...   return ++count
... }
undefined
> next()
1
> .bindings
count  number
next   function
> .save counter.gongo
Session saved.
> .exit
```

Run `./bin/gongoscript --restore counter.gongo` and enter `next()` to get
`2`. Only the CLI reads and writes these files.

## Embed in Go

```go
package main

import (
    "context"
    "fmt"
    "log"

    g "github.com/dokedu/gongoscript"
)

func main() {
    rt := g.New(g.WithFunction("tools.double", func(ctx context.Context, args []any) (any, error) {
        if len(args) != 1 {
            return nil, fmt.Errorf("expected one argument")
        }
        n, ok := args[0].(float64)
        if !ok {
            return nil, fmt.Errorf("expected a number")
        }
        return n * 2, nil
    }))
    result, err := rt.Execute(context.Background(), `return tools.double(21)`)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(result.Value) // 42
}
```

Host arguments and results cross the boundary as JSON-compatible copies.
Use `WithHost` with `Host{Async: true, Fn: ...}` to return a promise.

## Keep state across calls

```go
s := rt.Session()
if _, err := s.Eval(ctx, "const x = await tools.double(21)"); err != nil {
    return err
}
data, err := s.Save()
if err != nil {
    return err
}
restored, err := rt.RestoreSession(data)
if err != nil {
    return err
}
result, err := restored.Eval(ctx, "x + 1") // result.Value is 43
```

Call `Eval` sequentially and check `Outcome.Status` before using its value.
Each cell returns its last expression or explicit `return` and its own
console logs. `Bindings()` lists top-level names and
types without invoking getters. A syntax error leaves the session untouched.
If execution fails, earlier mutations and host effects still count.

Each session owns its heap. Instructions and host calls reset per cell,
not per resume. The timeout applies to each execution slice. The allocation
budget includes retained source and bytecode and lasts for the whole
session, including after restore. Start a fresh session to reclaim space.
Restore trusted snapshots with the same build, options and host
registrations. Restore recompiles the saved cells without running them.

## Reuse a script

Each runtime caches up to 64 recently used scripts, subject to source and
bytecode size limits. Use `Compile` to keep a script available even after
the cache evicts it:

```go
script, err := rt.Compile("return tools.double(21)")
if err != nil {
    return err
}
result, err := script.Execute(ctx)
```

You can call `script.Execute` concurrently. Each run gets fresh globals and
its own resource budget. Host functions must be safe for concurrent calls.
Use `script.Program()` to create a run you can suspend.

For short scripts without host functions, `Execute` can run numeric arrow
functions and dense array operations without copying the standard library.
It can also store rows with the same numeric fields in a flat array. These
optimizations cache code, never results. If a value needs ordinary object
semantics or a resource limit is close, the full interpreter runs the script
from the start. Only operations without external effects can run before
that fallback. Suspendable programs always use the full interpreter.

## Lazy tool namespaces

For a large catalog, register one namespace. Reading a property extends a
path inside the VM. Only a call asks the host to resolve it. For example,
given a `map[string]g.Host` named `catalog`:

```go
rt := g.New(g.WithNamespace("tools", g.Namespace{
    Keys: func(path []string) []string {
        if len(path) == 0 {
            return slices.Sorted(maps.Keys(catalog))
        }
        return nil
    },
    Resolve: func(path []string) (g.Host, error) {
        if len(path) == 1 {
            if tool, ok := catalog[path[0]]; ok {
                return tool, nil
            }
        }
        return g.Host{}, fmt.Errorf("unknown tool: %q", path)
    },
}))
```

`tools.tool9999()` resolves just `["tool9999"]`. `Object.keys(tools)` and
`for...in` call `Keys` without resolving any functions. Omit `Keys` to
return an empty list. A path can be saved before it exists, so check access
in `Resolve` on every call. Returning an error throws a JavaScript exception.
Both callbacks run synchronously. Keep them fast and safe for concurrent
use. An idempotent retry resolves the same path again after restoration.

For durable workflows, `g.WithExternalNamespace("tools")` needs no catalog
in the worker. Use `Eval` and `ResumeWith` as below. The script can call
any path under `tools`. **Authorize the exact `Request.Root` and
`Request.Path` before dispatch**, since `Name` is a dotted display label:

| JavaScript | Root | Path |
| --- | --- | --- |
| `tools.github.issues.create()` | `tools` | `["github", "issues", "create"]` |
| `tools["github.issues"].create()` | `tools` | `["github.issues", "create"]` |

The catalog size doesn't count toward `MaxHostCalls`. Each call attempt
and each invocation of `Keys` does. For example, the
[10,000-request test](namespace_test.go) raises the default 1,024-call
limit explicitly. Saving a tool reference stores the path, while outstanding
requests also retain their arguments.

## Durable sessions (experimental)

An idle session accepts a new cell. If that cell waits for an external
result, the same session suspends. Supply answers with `ResumeWith` or
`ResumeAt` until the cell completes or fails. You can save the session
after any of these transitions.

```go
rt := g.New(g.WithExternalNamespace("tools"))
s := rt.Session()
out, err := s.Eval(ctx, `const user = await tools.users.get(42)`)
if err != nil {
    return err
}
if out.Status != g.Suspended || len(out.Requests) != 1 {
    return fmt.Errorf("expected a lookup, got %s", out.Status)
}

// Store the checkpoint and request together. The next step can run later.
data, err := s.Save()
if err != nil {
    return err
}
restored, err := rt.RestoreSession(data)
if err != nil {
    return err
}
done, err := restored.ResumeWith(ctx, []g.Resolution{
    {ID: out.Requests[0].ID, Value: map[string]string{"name": "Ada"}},
})
if err != nil {
    return err
}
if done.Status != g.Completed {
    return fmt.Errorf("lookup did not complete: %s", done.Status)
}
next, err := restored.Eval(ctx, "user.name") // next.Value is "Ada"
```

`Eval` and `ResumeWith` return an `Outcome`. `Save` is explicit in Go.
A [worker](docs/workers.md) saves automatically because the process exits
after each operation. Its `Step` contains both the outcome and the next
snapshot. Pass that snapshot to `Eval` for a new cell or `ResumeWith` for
a blocked cell. `Execute` runs a one-off script without a session.

- `Completed` carries the return value. `Failed` carries an uncaught script
  failure. Check the Go error first for compilation, invalid input, limits,
  cancellation and snapshot errors. Logs accumulate across resumes.
- `Suspended` means no task can run until the host supplies a result.
  `Requests` includes **all outstanding requests**, in creation order.
  `s.Inspect()` shows the session status (`Idle` or `Suspended`), bindings,
  outstanding requests and counters. `Eval` returns `ErrSuspended` if a cell
  is waiting. Resuming an idle session returns `ErrNotSuspended`.
- Resolve one or more requests in the order events arrived. Each resolution
  has an ID and either a JSON-compatible value (nil means null) or an
  `Error` such as `&g.Failure{Kind: "Denied", Message: "not approved"}`.
  JavaScript can catch the rejection. Unknown and duplicate IDs reject the
  batch. The original snapshot stays reusable.
- On completion or failure, `Cancelled` lists unresolved call IDs, including
  losing races. The application owns cancellation. Await every required
  effect: a call abandoned before suspension is never dispatched.
- Use `rt.SessionWith(g.SessionOptions{RunID: id, UnixMilli: ms, Seed: seed})`
  to replay with the same inputs. Defaults are a new run ID, the Unix epoch
  and seed zero. `s.ResumeAt(ctx, ms, resolutions)` advances logical
  time monotonically. `ResumeWith` keeps it fixed. The VM persists the
  `Math.random()` stream and rejects cryptographic randomness. Request that
  externally when needed. Async Go callbacks can overlap. The VM delivers
  their results in call order and waits for local work before yielding. Use external
  requests for work that needs to survive a restart.
- Store snapshots in trusted storage. Use a unique run ID per execution,
  deduplicate effects by request ID, and compare the stored revision before
  committing a transition. Two workers can resume the same bytes. The VM
  doesn't enforce exactly-once delivery. Replaying a run reproduces logical
  events, not necessarily identical serialized bytes. Snapshots require
  the same build, options and host registrations.

### Debugging and dispatch

- [Inspection](docs/inspection.md): `InspectWith` shows where a workflow is
  waiting. Local variables and tool arguments are opt-in.
- [Disposable workers](docs/workers.md): run, inspect or resume in a fresh
  process per call. OS sandboxing requires separate configuration.
- [Middleware](docs/middleware.md): wrap local callbacks with `WithMiddleware`.
  Use `NewRequestHandler` in the trusted application to authorize external
  requests before dispatch.
- [Replay and branching](docs/replay.md): record the source and ordered
  tool results with `Record`. Use `Replay` to verify the run or `Branch` to
  try a different answer under a fresh run ID. Neither dispatches tools.

## Manually suspend a one-shot program

For interruption mid-computation, use `Program`. Its snapshots are separate
from session checkpoints.

1. Compile with `rt.Program(source)` and start `p.Run(ctx)` in a goroutine.
2. Call `p.Suspend(ctx)` while it runs. On success, `Run` returns `ErrSuspended`.
   Save the bytes from `snapshot.MarshalBinary()`.
3. In the same build with matching host registrations, call `rt.Resume(data)`,
   then `Run(ctx)` on the returned program.

A pending call blocks suspension unless you mark it `Idempotent`. In that case
GongoScript cancels its context and retries it on resume. Use `CallKey(ctx)` to
deduplicate retries. `TestCrossProcessResume` shows the full flow.

Only restore snapshots from trusted storage. They contain source and runtime
data. The checksum detects corruption but does not authenticate the sender.

## Scope

The parser and VM support closures, classes, generators, async iteration,
promises, typed arrays and host calls. The Go binary embeds the JavaScript
helpers in `internal/engine/prelude/` and compiles them once. Callbacks run in
VM frames so they can suspend and resume.

Use `g.WithStandardGlobals()` for the Psychoscript compatibility settings.
This enables circular assignment checks and a module loader for the built-in
`buffer`, `url` and `util` exports. The `Function` constructor rejects dynamic
code. Neither `require` nor `import` exposes the filesystem, including
`node:fs` and `node:fs/promises`. The benchmark driver reads its input files
outside the interpreter. Use `g.WithAwaitHostPromises()` to resolve nested promises and drop
functions when translating host arguments.

Defaults: one million instructions, a cumulative 32 MiB VM allocation budget,
256 call frames and 1,024 host calls. Configure them with `WithLimits`.
The allocation budget estimates VM work, not total process memory. Host code
must honor context cancellation. The runtime has not been audited for hostile inputs.

## Local verification

After `mise install`, all tests run offline with `CGO_ENABLED=0`. No JavaScript
runtime or external Go modules are required.

| Command | What it checks |
| --- | --- |
| `mise exec -- ./bench/run.sh --go-only` | Measure five workloads offline. See [bench](bench/README.md) for the comparison with Psychoscript. |
| `mise run check` | Vet, build, and run all regression tests, including the CLI and fuzz seeds |
| `mise run conformance` | Compare every pinned Psychoscript fixture and write `conformance-report.json` |
| `mise run strict` | Same comparison, but fail for every applicable case without a verified match |
| `mise run coverage` | Measure Go statement coverage and write `coverage.out` |
| `mise run fuzz` | Run three bounded Go fuzz campaigns, five seconds each |
| `mise run bench` | Measure compilation and execution together, including allocations |

The regression baseline covers all 447 programs in the pinned Psychoscript
corpus. The strict run on macOS matched all 445 applicable cases. Upstream
marks two floating-point cases as Linux-only. The runner honors that tag.
The offline Test262 sample covers 11 expressions. To measure broader
ECMAScript coverage, follow the [Test262 runner guide](cmd/test262/README.md).
The full run includes upstream skips and reports failures separately from
the Psychoscript regression suite.

The default allocator groups VM objects in Go-managed blocks. To test Go's
experimental arenas with the same suite, run
`GOEXPERIMENT=arenas mise exec -- go test ./...`.

To investigate a failure, look up its `name` in `conformance-report.json`.
The corresponding source and recorded result are in
`testdata/psychoscript/cases/<name>.js` and `<name>.json`. For example:

```sh
mise run conformance
cat testdata/psychoscript/cases/async-functions.{js,json}
mise exec -- go test -run TestResumeEquivalence -v .
```

See [Contributing](CONTRIBUTING.md) for pull requests. The
[fixture guide](testdata/README.md) explains the comparison rules and how
to protect a newly matching case from regressions.

## License and acknowledgments

Licensed under the [MIT License](LICENSE) by [Dokedu](https://dokedu.com).

[Psychoscript](https://github.com/anomalyco/psychoscript) by Anomaly is the
reference implementation for compatibility. Its conformance cases and
expected results retain their [MIT license](testdata/psychoscript/LICENSE).
The [Test262](https://github.com/tc39/test262) samples retain their
[BSD license](testdata/test262/LICENSE). See the [fixture guide](testdata/README.md)
for exact revisions and sources.
