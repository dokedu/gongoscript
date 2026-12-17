# Disposable workers

Each `worker.Client` call starts a process, sends one request, reads one reply
and waits for the process to exit. If the interpreter crashes, the caller gets
an error. A suspended workflow can continue in another process.

Build the worker from the same checkout as the application:

```sh
CGO_ENABLED=0 mise exec go@1.27.5 -- go build -o bin/gongoscript-worker ./cmd/gongoscript-worker
printf '%s' '{"op":"execute","source":"return 6 * 7"}' | bin/gongoscript-worker
```

## Go client

Import `github.com/dokedu/gongoscript` as `g` and
`github.com/dokedu/gongoscript/worker` as `worker`.

```go
c := worker.Client{
    Path: "/opt/gongoscript-worker",
    Options: g.SessionOptions{RunID: "order-17", UnixMilli: 1000},
    Timeout: 3 * time.Second,
    Policy: worker.Policy{
        Limits: g.Limits{MaxInstructions: 100_000, MaxHostCalls: 8},
        Externals: []string{"pause"},
        ExternalNamespaces: []string{"tools"},
    },
}

out, err := c.Eval(ctx, nil, `const item = await tools.catalog.lookup("sku-1"); item`)
if err != nil {
    return err
}
if out.Status != g.Suspended || len(out.Requests) != 1 {
    return errors.New("expected one catalog lookup")
}
req := out.Requests[0]
if req.Root != "tools" || !slices.Equal(req.Path, []string{"catalog", "lookup"}) ||
    len(req.Args) != 1 || req.Args[0] != "sku-1" {
    return errors.New("unexpected request")
}
// Supply an example answer. Check tenant permissions before accessing real data.
done, err := c.ResumeWith(ctx, out.Snapshot, []g.Resolution{{ID: req.ID, Value: "in stock"}})
if err != nil {
    return err
}
if done.Status != g.Completed {
    return fmt.Errorf("unexpected workflow status: %v", done.Status)
}
fmt.Println(done.Value)
next, err := c.Eval(ctx, done.Snapshot, `item.toUpperCase()`)
if err != nil { return err }
fmt.Println(next.Value) // IN STOCK
```

`Execute` returns a `g.Result`. Use `Eval(ctx, nil, source)` to start a session.
`Eval(ctx, snapshot, source)` runs another cell in a saved idle session.
Both evaluation and resume return a `worker.Step` with a snapshot, even
after completion or a script failure. Only the first cell uses `Client.Options`. `ResumeWith` applies a batch in order; `ResumeAt` also advances
logical time. `Inspect(ctx, snapshot)` returns `g.StateInfo`, including bindings. Use `InspectWith(ctx, snapshot, opts)` for bounded stack and value previews.
A workflow script failure can return `g.Failed` with `Outcome.Error` and a nil Go error.
Use `errors.Is` for VM limits, snapshot and resolution errors, context errors,
`worker.ErrProtocol` and `worker.ErrTooLarge`. `errors.As` recovers
`*g.Failure` for execution failures and `*exec.ExitError` for child exits.

Keep the command, arguments, policy and workflow identity under application
control. The worker exposes no filesystem API or local host callbacks.
An individual external has an empty `Root`; match its exact `Name`. A namespace
allows requests for **any** path under its root. Compare `Root` and every
`Path` element: `tools.a.b()` and `tools["a.b"]()` share a display name.
Validate arguments and authorize each effect. Request IDs are for correlation.

**Only inspect or resume trusted snapshots.** Bind each to its owner, run,
revision, worker version and policy in trusted storage. Protect confidentiality
and integrity; the checksum does not authenticate a snapshot. Never forward a
user-supplied protocol envelope to the worker. Construct the request in the
application and accept only the script source from an untrusted author.

## Wire format

Send one UTF-8 JSON object and close stdin. Each direction allows 16 MiB,
including whitespace and base64 expansion. Duplicate keys, unknown fields and
trailing values are errors. Nested fields use Go names; snapshots are standard
base64 strings. Use JSON-compatible values. Numbers in interface values decode
as `float64`.

| `op` | Fields | Reply key |
| --- | --- | --- |
| `execute` | `source` | `result` |
| `eval` | `source`, optional `options` (`RunID`, `UnixMilli`, `Seed`) for a new session or `snapshot` for an idle one | `outcome` |
| `resume` | `snapshot`, `batch` (entries with `ID` and `Value` or `Error`), optional `unixMilli` | `outcome` |
| `inspect` | `snapshot` | `state` |
| `inspect` | `snapshot`, `preview` ([inspection options](inspection.md)) | `inspection` |

The alternative reply is `{"error":{"code":"protocol","message":"invalid worker message"}}`;
script errors may include `kind`. A valid error reply exits zero. Discard stdout
on nonzero exit. The standalone command takes `-timeout 5s` and
`-policy '{"Externals":["pause"],"ExternalNamespaces":["tools"],"Limits":{"MaxHostCalls":8}}'`.
`Limits.Timeout` is in nanoseconds. Arguments may be visible to other users
and must fit OS command-line limits. Keep secrets out of them.

## Process and OS limits

The client uses an absolute executable path, passes only Go runtime settings
(`GOMAXPROCS=1`, memory target and traceback setting,
plus any OS-required variables), and discards stderr. Direct shell invocation
inherits the shell environment. The client kills the direct child on context
cancellation or timeout (default five seconds), with a 250 ms pipe cleanup
delay. The timeout covers the child, excluding parent JSON processing. The
command also runs its own timeout watchdog. A launcher must arrange for its
descendants to die with it.

The worker sets a 16 MiB Go stack limit per goroutine and a **soft** 128 MiB
Go memory target. VM allocation accounting and wire byte limits do not bound
RSS or JSON working memory. Limit concurrent calls and use OS memory and CPU
controls. By default the child runs with the caller's OS identity, working
directory, filesystem and network access. Process separation alone cannot
contain native code execution or prevent host-wide resource exhaustion.

### Optional Linux confinement

For a static Linux worker, a host with unprivileged user namespaces can use
Bubblewrap and util-linux `prlimit` as a launcher. Set these fields on the
client above; the client appends the worker flags.

```go
c.Path = "/usr/bin/prlimit"
c.Args = []string{
    "--cpu=2:2", "--core=0:0", "--", "/usr/bin/bwrap",
    "--unshare-all", "--die-with-parent", "--new-session",
    "--ro-bind", "/opt/gongoscript-worker", "/worker",
    "--chdir", "/", "--remount-ro", "/", "--", "/worker",
}
```

This gives the worker a separate network namespace, a read-only root with
only the worker mounted, and a two-second CPU limit per process. Run as an
unprivileged account. For a hard aggregate memory limit, place the launcher
in a dedicated cgroup v2 with `memory.max` (for example `268435456`),
`memory.swap.max=0` and `pids.max` set before starting the worker. The
example does not configure a cgroup or filter system calls. Check the mounts,
namespace support and resource limits on the deployment host before use.