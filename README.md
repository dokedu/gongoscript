# gongoscript

Gongoscript runs a JavaScript subset in Go. It uses only the standard library.
Scripts can call functions you register. They have no built-in access to files,
the network, processes or timers.

## Run a script

```sh
mise install
mise run test
mise run build
./bin/gongoscript -e 'return [1, 2, 3].map(n => n * 2)'
# [2,4,6]
```

Pass a file path or pipe source to stdin. Use `return` for the JSON result on
stdout. Console messages go to stderr. The CLI timeout defaults to 5 seconds.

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

## Suspend and resume

1. Compile with `rt.Program(source)` and start `p.Run(ctx)` in a goroutine.
2. Call `p.Suspend(ctx)` while it runs. On success, `Run` returns `ErrSuspended`.
   Save the bytes from `snapshot.MarshalBinary()`.
3. In the same build with matching host registrations, call `rt.Resume(data)`,
   then `Run(ctx)` on the returned program.

A pending call blocks suspension unless you mark it `Idempotent`. In that case
Gongoscript cancels its context and retries it on resume. Use `CallKey(ctx)` to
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
| `mise run fuzz` | Run two bounded Go fuzz campaigns, five seconds each |
| `mise run bench` | Measure compilation and execution together, including allocations |

The regression baseline covers all 447 programs in the pinned Psychoscript
corpus. The strict run on macOS matched all 445 applicable cases. Upstream
marks two floating-point cases as Linux-only. The runner honors that tag.
The separate Test262 sample covers 11 expressions.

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

See [test data](testdata/README.md) for the comparison rules and how to
protect a newly matching case from regressions.
