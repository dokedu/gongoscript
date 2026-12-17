package gongoscript_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
)

func TestMiddlewareOrderAndArgs(t *testing.T) {
	type ctxKey struct{}
	var events []string
	layer := func(label string) g.Middleware {
		return func(next g.Handler) g.Handler {
			return func(ctx context.Context, call g.Call) (any, error) {
				events = append(events, label)
				if call.Name != "tools.echo" || call.Root != "" || len(call.Path) != 0 || call.Async || call.External || call.ID == "" || call.ID != g.CallKey(ctx) {
					return nil, fmt.Errorf("unexpected call: %+v", call)
				}
				call.Args = append(call.Args, label)
				v, err := next(context.WithValue(ctx, ctxKey{}, call.ID), call)
				events = append(events, "/"+label)
				return v, err
			}
		}
	}
	rt := g.New(g.WithMiddleware(layer("a"), layer("b")), g.WithFunction("tools.echo", func(ctx context.Context, args []any) (any, error) {
		events = append(events, "host")
		if ctx.Value(ctxKey{}) != g.CallKey(ctx) {
			return nil, errors.New("lost key")
		}
		args[0].(map[string]any)["n"] = 2
		return args, nil
	}), g.WithMiddleware(layer("c")))
	r, err := rt.Execute(t.Context(), `const obj={n:1}; return [tools.echo(obj),obj.n]`)
	if err != nil || fmt.Sprint(r.Value) != "[[map[n:2] a b c] 1]" || fmt.Sprint(events) != "[a b c host /c /b /a]" {
		t.Fatal(r, err, events)
	}
}

func TestMiddlewareBlockingAndErrors(t *testing.T) {
	guard := func(next g.Handler) g.Handler {
		return func(ctx context.Context, c g.Call) (any, error) {
			switch c.Args[0] {
			case "deny":
				return nil, errors.New("denied")
			case "mock":
				return "cached", nil
			}
			_, err := next(ctx, c)
			return nil, fmt.Errorf("wrapped: %w", err)
		}
	}
	host := func(_ context.Context, args []any) (any, error) {
		if args[0] != "fail" {
			t.Error("short circuit reached host")
		}
		return nil, errors.New("failed")
	}
	rt := g.New(g.WithFunction("syncCall", host), g.WithHost("asyncCall", g.Host{Fn: host, Async: true}), g.WithMiddleware(guard))
	r, err := rt.Execute(t.Context(), `const a=[];
try{syncCall("deny")}catch(e){a.push(e.message)}
const p=asyncCall("deny");try{await p}catch(e){a.push(e.message)}
try{await asyncCall("fail")}catch(e){a.push(e.message)}
a.push(syncCall("mock"));return a`)
	if err != nil || fmt.Sprint(r.Value) != "[denied denied wrapped: failed cached]" {
		t.Fatal(r, err)
	}
}

func TestMiddlewareNamespaceConcurrency(t *testing.T) {
	ns := g.WithNamespace("tools.api", g.Namespace{Resolve: func(path []string) (g.Host, error) {
		async := len(path) == 2
		path[0] = "changed"
		return g.Host{Async: async, Fn: func(_ context.Context, args []any) (any, error) { return args[0], nil }}, nil
	}})
	check := func(next g.Handler) g.Handler {
		return func(ctx context.Context, c g.Call) (any, error) {
			want := []string{"a", "b", "run"}
			if c.Async {
				want = []string{"a.b", "run"}
			}
			if c.Root != "tools.api" || c.Name != "tools.api.a.b.run" || !slices.Equal(c.Path, want) {
				return nil, fmt.Errorf("wrong identity: %+v", c)
			}
			c.Args = []any{fmt.Sprint(c.Args[0], len(c.Path))}
			return next(ctx, c)
		}
	}
	const src = `const f=tools.api["a.b"].run;return [await f("x"),tools.api.a.b.run("y")]`
	compiled, err := g.New(ns, g.WithMiddleware(check)).Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			r, err := compiled.Execute(t.Context())
			if err != nil || fmt.Sprint(r.Value) != "[x2 y3]" {
				t.Error(r, err)
			}
		})
	}
	wg.Wait()
	r, err := g.New(ns).Execute(t.Context(), src)
	if err != nil || fmt.Sprint(r.Value) != "[x y]" {
		t.Fatal("shared option mutated", r, err)
	}
}

func TestMiddlewareRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan string, 1)
	runtimeFor := func(label string) *g.Runtime {
		return g.New(g.WithNamespace("tools", g.Namespace{Resolve: func([]string) (g.Host, error) {
			return g.Host{Async: true, Idempotent: true, Fn: func(ctx context.Context, args []any) (any, error) {
				if label == "first" {
					started <- g.CallKey(ctx)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return g.CallKey(ctx) + fmt.Sprint(args), nil
			}}, nil
		}}), g.WithMiddleware(func(next g.Handler) g.Handler {
			return func(ctx context.Context, c g.Call) (any, error) {
				if !c.Idempotent || !c.Async || !slices.Equal(c.Path, []string{"a.b"}) || c.ID != g.CallKey(ctx) {
					return nil, errors.New("wrong retry metadata")
				}
				c.Path[0] = "changed"
				c.Args[0] = label + ":" + c.Args[0].(string)
				return next(ctx, c)
			}
		}))
	}
	p, err := runtimeFor("first").Program(`return await tools["a.b"]("original")`)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := p.Run(ctx); done <- err }()
	var key string
	select {
	case key = <-started:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	snap, err := p.Suspend(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, g.ErrSuspended) {
		t.Fatal(err)
	}
	data, err := snap.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	p2, err := runtimeFor("second").Resume(data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := p2.Run(ctx)
	if err != nil || key == "" || r.Value != key+"[second:original]" {
		t.Fatal(r, err, key)
	}
}

func TestMiddlewareExternalRequests(t *testing.T) {
	rt := g.New(g.WithExternal("tools.status"), g.WithExternalNamespace("tools.api"), g.WithMiddleware(func(g.Handler) g.Handler {
		return func(context.Context, g.Call) (any, error) {
			t.Error("external call entered runtime middleware")
			return nil, nil
		}
	}))
	out := workflow(t, rt, `return await Promise.all([tools.status(),tools.api["a.b"]({n:1}),tools.api.a.b()])`, 3)
	var effects int
	denied := errors.New("denied")
	handle := g.NewRequestHandler(func(_ context.Context, c g.Call) (any, error) {
		effects++
		return c.ID, nil
	}, func(next g.Handler) g.Handler {
		return func(ctx context.Context, c g.Call) (any, error) {
			if !c.External || !c.Async {
				t.Error("missing external metadata")
			}
			if c.Root == "tools.api" && slices.Equal(c.Path, []string{"a.b"}) {
				c.Path[0] = "changed"
				c.Args[0].(map[string]any)["n"] = 2
				return nil, denied
			}
			return next(ctx, c)
		}
	})
	var batch []g.Resolution
	for i, req := range out.Requests {
		v, err := handle(t.Context(), req)
		if i == 1 {
			if !errors.Is(err, denied) || req.Path[0] != "a.b" || req.Args[0].(map[string]any)["n"] != float64(1) {
				t.Fatal(req, err)
			}
			v = "blocked"
		} else if err != nil || v != req.ID {
			t.Fatal(v, err)
		}
		batch = append(batch, g.Resolution{ID: req.ID, Value: v})
	}
	done, err := restoreCell(t, rt, out.Snapshot).ResumeWith(t.Context(), batch)
	if err != nil || fmt.Sprint(done.Value) != "[demo:1 blocked demo:3]" || effects != 2 {
		t.Fatal(done.Value, err, effects)
	}
}
