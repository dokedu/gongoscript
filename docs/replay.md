# Replay a workflow

Use `Runtime.Record` when you need to reconstruct a run from its source and
tool results. For example, you can check what an invoice workflow requested
after approval, then try a different answer without sending another invoice.

```go
// ctx is a context.Context; g is github.com/dokedu/gongoscript.
rt := g.New(g.WithExternal("approve"), g.WithExternal("send"))
run, err := rt.Record(ctx, `
    if (!await approve(42)) return "denied"
    return await send(42, Date.now())
`, g.SessionOptions{RunID: "invoice-42", UnixMilli: 100, Seed: 7})
if err != nil { return err }

// Supply a recorded approval. The next request describes send(42, 200).
approval := run.Outcome().Requests[0]
_, err = run.ResumeAt(ctx, 200, []g.Resolution{{ID: approval.ID, Value: true}})
if err != nil { return err }

data, err := json.Marshal(run.History())
if err != nil { return err }
var history g.History
if err := json.Unmarshal(data, &history); err != nil { return err }

verified, err := rt.Replay(ctx, history)
if err != nil { return err }
fmt.Println(verified.Outcome().Requests[0].Name) // send

// Revision 1 is the first wait, before the approval was supplied.
fork, err := rt.Branch(ctx, history, 1, "invoice-42-review")
if err != nil { return err }
decision := fork.Outcome().Requests[0]
out, err := fork.ResumeAt(ctx, 200, []g.Resolution{{ID: decision.ID, Value: false}})
if err != nil { return err }
fmt.Println(out.Value) // denied
```

## Recording and storage

Choose a unique, stable `RunID`. The initial clock and seed are explicit
inputs; zero is valid for both. `ResumeAt` accepts a nonempty batch at the
same or a later logical time in milliseconds. Batch order matters for
`Promise.race`. Use `Resolution.Error` for a rejected tool call. A script
failure commits a `Failed` outcome. A Go error leaves the recorder at the
previous revision.

Use `run.Eval(ctx, source)` after a cell completes or fails to record more
cells in the same session. `run.Save()` returns a copy of the current checkpoint.
Use one goroutine at a time per recorder. `History()` and `Outcome()` return
detached copies. Save the history after each successful transition, before
dispatching new effects. The application owns durable storage, authorization
and deduplication by request ID. Each suspended outcome lists **all** pending
requests, including ones you may already have dispatched.

Histories contain executable source, arguments, results and logs. Keep them
in trusted storage. Resolution values use JSON semantics (numbers become
`float64`). Decode directly into `History` to preserve the `uint64` seed.
Use the same engine build, runtime options, limits and external registrations.

## Verification and branches

Recording, replay and branching accept `WithExternal` and
`WithExternalNamespace`. They reject live Go functions, namespace resolvers
and key callbacks, even on unused registrations. Only your application can
dispatch a request. Supply simulated results when exploring a branch.

`Replay` starts from source and applies each batch at its recorded time.
It compares status, run ID, revision, value, failure, logs, pending requests
and cancellations. Each revision records either a cell source or a resolution
batch. Snapshot bytes are omitted from history. A mismatch returns `ErrDiverged` with the
revision. Use `errors.Is` to check it. `ErrReplay` indicates an invalid
configuration or history. Verification cannot detect edits that produce
identical observations or authenticate a history.

`Branch` replays only the prefix through an idle or suspended revision, starting at
revision 1. Supply a globally fresh ID; the runtime checks it differs from
the parent. The fork gets its own history and request IDs, including for
pending effects. Strings inside tool arguments and results keep their
original values. Use the fork's request IDs when resuming it, or `Eval` for a new cell if idle. Replay cost
grows with the prefix length. For direct recovery from a trusted snapshot,
call `Runtime.RestoreSession`, then `Eval` or `ResumeAt` as appropriate.