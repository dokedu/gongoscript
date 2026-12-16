# Host middleware

`WithMiddleware` wraps local Go functions. Put the outermost handler first.
For example, `logCall` below sees both successful calls and denials:

```go
func logCall(next g.Handler) g.Handler {
    return func(ctx context.Context, call g.Call) (any, error) {
        start := time.Now()
        value, err := next(ctx, call)
        log.Printf("%s %s took %s (failed=%t)", call.ID, call.Name, time.Since(start), err != nil)
        return value, err
    }
}

func allowSearch(next g.Handler) g.Handler {
    return func(ctx context.Context, call g.Call) (any, error) {
        if call.Root != "tools" || !slices.Equal(call.Path, []string{"issues", "search"}) {
            return nil, errors.New("permission denied")
        }
        return next(ctx, call)
    }
}

func searchRuntime(tools g.Namespace) *g.Runtime {
    return g.New(
        g.WithMiddleware(logCall, allowSearch),
        g.WithNamespace("tools", tools),
    )
}
```

`New` builds one chain after applying all options. Repeated `WithMiddleware`
options append to the chain in order. Hosts registered before and after the
option use the same handlers. Calls can overlap across runs and within one run,
so protect any shared state.

## What reaches the chain

- `WithFunction` and `WithHost` use the full registered `Name`, even for
  dotted names. `Root` and `Path` are empty.
- `WithNamespace` uses the full registered `Root` and the exact property keys
  in `Path`. `tools.issues.search()` and `tools["issues.search"]()` have the
  same display `Name` but different paths. The example allows only the first.
  Property reads, `Keys`, and `Resolve` run outside the chain. Keep resolvers
  free of effects: middleware can block the resolved function, but resolution
  has already happened.
- `WithExternal` and `WithExternalNamespace` produce requests. They bypass
  runtime middleware entirely.

Pass the received `call` to `next`. You can edit or replace `call.Args` without
changing the script's objects. Treat the other fields as read-only. Derive any
new context from `ctx` to preserve cancellation, deadlines and `g.CallKey(ctx)`.
Return without calling `next` to deny a call or serve a cached result. A local
error throws in JavaScript for a synchronous host and rejects the promise for
an async host. The script can see the error message.

For a local host, `call.ID` is `g.CallKey(ctx)`. If a suspended idempotent
call retries, the restoring runtime runs its chain again with the original
arguments and the same key. Snapshots store neither callbacks nor middleware
state. Make the whole chain safe to retry. Keep local workflow computations
deterministic when replay matters.

## Handle external requests in the trusted application

Use `NewRequestHandler` to build a separate chain. Only your application
invokes it. For example, given an outstanding `req` from `WithExternalNamespace("tools")`
and a trusted `dispatch` of type `g.Handler`:

```go
handle := g.NewRequestHandler(dispatch, logCall, allowSearch)
value, err := handle(ctx, req)
resolution := g.Resolution{ID: req.ID}
if err != nil {
    resolution.Error = &g.Failure{Kind: "HostFailure", Message: "search unavailable"}
} else {
    resolution.Value = value
}
```

The handler receives the application's context, a copy of the request path
and JSON arguments, and `call.External == true`. Use `call.ID` (`req.ID`) to
deduplicate effects. The application chooses when to persist the result and
pass the resolution to `ResumeWith`. A later suspended outcome can list the
same outstanding request again.
