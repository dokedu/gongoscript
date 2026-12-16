# Inspect a suspended workflow

Use `Runtime.InspectWith` to see where a workflow is waiting. Pass a trusted
`Outcome.Snapshot` from a suspended run with the same build, options and host
bindings. Completed and failed outcomes have no workflow snapshot to inspect.

```go
info, err := rt.InspectWith(out.Snapshot, gongoscript.InspectionOptions{
    MaxTasks: 8,
    MaxFrames: 16,
})
if err != nil {
    return err
}
for _, task := range info.Tasks {
    for _, frame := range task.Stack {
        fmt.Printf("%s at %d:%d (waiting on %d)\n",
            frame.Function, frame.Line, frame.Column, task.Wait)
    }
}
```

The zero options omit locals and request arguments. Run IDs, function names
and request labels still appear and can contain application data. Set
`IncludeLocals` and `IncludeArguments` independently for trusted viewers.
A local can contain the same data as a request argument.

## Reading the result

- `Tasks` follows scheduler order. Each stack starts at the innermost user
  frame. To trace an async call, match a task's `Wait` to a request's
  `Promise` or another task's `Promise`. Zero means none. IDs are local to
  the snapshot. Multiple tasks can wait on the same promise.
- `Location` is the first available user location. Frame positions use the
  last instruction's source span, usually the `await` expression. Lines and
  UTF-16 columns start at 1. Zero means unavailable. Internal library frames
  are skipped, so some stacks can be empty.
- `Instructions`, `Allocated` and `Calls` are cumulative VM counters.
  `Allocated` counts charged bytes, not live Go memory. `Limits` contains
  the inspecting runtime's effective limits.
- `Locals` lists bindings from inner scopes outward, keeping the nearest
  binding for each name. It excludes captured outer scopes, `this`, `super`
  and `arguments`. `ValuePreview.Text` holds primitive text or promise
  status. `Children` shows stored object keys or indexed array slots.
  Accessors have kind `accessor`. Cycles stop at `Cycle: true`. Prototypes,
  promise results and internal collection storage aren't expanded.
- `ArgsJSON` is a display prefix of the stored argument JSON. It can stop
  inside a token. IDs and names can also be clipped. Use `Outcome.Requests`
  or `Runtime.Inspect` for complete requests when resolving calls.

## Bounds

Nonpositive options use the defaults. Larger settings clamp to the maximum.

| Option | Default | Maximum |
| --- | ---: | ---: |
| MaxTasks | 16 | 128 |
| MaxFrames (total, including skipped frames) | 32 | 256 |
| MaxRequests | 16 | 128 |
| MaxLocals (per frame) | 16 | 128 |
| MaxEntries (per container) | 8 | 64 |
| MaxDepth (container levels) | 3 | 8 |
| MaxValues (all locals and descendants) | 128 | 1024 |
| MaxStringBytes (per label, text or argument prefix) | 256 | 4096 |

The inspector visits at most 64 lexical scopes per frame. `Truncated` on
the report signals that a bound cut off data. `TaskCount` and `RequestCount`
include omitted entries.

Inspection restores a private VM, including modified built-ins. It reads
stored values directly without advancing the workflow, invoking getters
or calling hosts. Preview bounds apply after the engine decodes the whole
snapshot and recompiles its source. They don't cap restore time or memory.
The snapshot checksum detects corruption, not forgery.