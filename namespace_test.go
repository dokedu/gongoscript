package gongoscript_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
)

func TestNamespaceCatalog(t *testing.T) {
	const size = 10_000
	keys := make([]string, size)
	catalog := make(map[string]g.Host, size)
	for i := range size {
		key := fmt.Sprintf("tool%d", i)
		keys[i] = key
		catalog[key] = g.Host{Fn: func(context.Context, []any) (any, error) { return i, nil }}
	}
	var lists, lookups int
	ns := g.Namespace{
		Keys: func(path []string) []string {
			lists++
			if len(path) == 0 {
				return []string{"catalog"}
			}
			if slices.Equal(path, []string{"catalog"}) {
				return keys
			}
			return nil
		},
		Resolve: func(path []string) (g.Host, error) {
			lookups++
			if len(path) == 2 && path[0] == "catalog" {
				if h, ok := catalog[path[1]]; ok {
					return h, nil
				}
			}
			return g.Host{}, errors.New("unknown tool")
		},
	}
	rt := g.New(g.WithNamespace("tools", ns))
	run := func(src, want string) {
		t.Helper()
		r, err := rt.Execute(t.Context(), src)
		if err != nil || fmt.Sprint(r.Value) != want {
			t.Fatalf("%s: got %v, %v; want %s", src, r.Value, err, want)
		}
	}
	run(`const x=tools.unknown.tool; return [typeof tools,typeof x,x===x,x===tools.unknown.tool]`, "[object function true false]")
	if lists != 0 || lookups != 0 {
		t.Fatal("property reads touched catalog", lists, lookups)
	}
	run(`const name="tool9999";const fn=tools.catalog[name];return fn()`, "9999")
	if lists != 0 || lookups != 1 {
		t.Fatal("single call should only resolve once", lists, lookups)
	}
	run(`const names=Object.keys(tools.catalog);return [Object.keys(tools)[0],names.length,names[0],names[9999]]`, "[catalog 10000 tool0 tool9999]")
	run(`let n=0;for(const k in tools.catalog)n++;return n`, "10000")
	if lists != 3 || lookups != 1 {
		t.Fatal("enumeration resolved tools", lists, lookups)
	}
	run(`try {tools.unknown.tool()}catch(e){return e.message}`, "unknown tool")
	if lookups != 2 {
		t.Fatal(lookups)
	}
	// The catalog itself must not be copied into a continuation.
	paused := workflow(t, g.New(g.WithNamespace("tools", ns), g.WithExternal("pause")), `const fn=tools.catalog.tool7777;await pause();return fn()`, 1)
	if len(paused.Snapshot) > 16<<10 || lists != 3 || lookups != 2 {
		t.Fatal(len(paused.Snapshot), lists, lookups)
	}
	done, err := restoreCell(t, g.New(g.WithNamespace("tools", ns), g.WithExternal("pause")), paused.Snapshot).ResumeWith(t.Context(), []g.Resolution{{ID: paused.Requests[0].ID}})
	if err != nil || done.Value != float64(7777) || lookups != 3 {
		t.Fatal(done.Value, err, lookups)
	}
	t.Logf("%d tools, %d snapshot bytes", size, len(paused.Snapshot))
}

func TestExternalNamespacePaths(t *testing.T) {
	rt := g.New(g.WithExternalNamespace("tools"))
	out := workflow(t, rt, `const send=tools.github.issues.create
 const x=await Promise.all([send(1),tools["github.issues"].create(2)])
 return await send(x)`, 2)
	for i, path := range [][]string{{"github", "issues", "create"}, {"github.issues", "create"}} {
		req := out.Requests[i]
		if req.Root != "tools" || req.Name != "tools.github.issues.create" || !slices.Equal(req.Path, path) || req.Args[0] != float64(i+1) {
			t.Fatal(req)
		}
	}
	out.Requests[0].Path[0] = "changed"
	info, err := restoreCell(t, rt, out.Snapshot).Inspect()
	if err != nil || info.Requests[0].Path[0] != "github" {
		t.Fatal(info, err)
	}
	if _, err := g.New(g.WithExternal("tools")).RestoreSession(out.Snapshot); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
	restored := g.New(g.WithExternalNamespace("tools"))
	session := restoreCell(t, restored, out.Snapshot)
	next, err := session.ResumeWith(t.Context(), []g.Resolution{{ID: "demo:2", Value: 22}, {ID: "demo:1", Value: 11}})
	if err != nil || next.Status != g.Suspended || len(next.Requests) != 1 || !slices.Equal(next.Requests[0].Path, info.Requests[0].Path) || fmt.Sprint(next.Requests[0].Args) != "[[11 22]]" {
		t.Fatal(err, next.Error, next.Requests)
	}
	done, err := restoreCell(t, restored, saveCell(t, session)).ResumeWith(t.Context(), []g.Resolution{{ID: "demo:3", Value: "sent"}})
	if err != nil || done.Value != "sent" {
		t.Fatal(done.Value, err)
	}
}

func TestExternalNamespaceFanout(t *testing.T) {
	const size = 10_000
	rt := g.New(g.WithExternalNamespace("tools"), g.WithLimits(g.Limits{MaxHostCalls: size, MaxInstructions: 10_000_000}))
	out := workflow(t, rt, `const tasks=[];for(let i=0;i<10000;i++)tasks.push(tools["tool"+i](i));const results=await Promise.all(tasks);return results`, size)
	batch := make([]g.Resolution, size)
	for i, r := range out.Requests {
		if r.Root != "tools" || !slices.Equal(r.Path, []string{fmt.Sprintf("tool%d", i)}) || r.Args[0] != float64(i) {
			t.Fatal(i, r)
		}
		batch[size-1-i] = g.Resolution{ID: r.ID, Value: i}
	}
	done, err := restoreCell(t, rt, out.Snapshot).ResumeWith(t.Context(), batch)
	if err != nil || done.Status != g.Completed {
		t.Fatal(err, done.Error)
	}
	values := done.Value.([]any)
	if len(values) != size {
		t.Fatal(len(values))
	}
	for i, v := range values {
		if v != float64(i) {
			t.Fatal(i, v)
		}
	}
	t.Logf("%d outstanding requests, %d snapshot bytes", size, len(out.Snapshot))
}

func TestNamespaceRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan string, 1)
	runtime := func(wait bool) *g.Runtime {
		return g.New(g.WithNamespace("tools", g.Namespace{Resolve: func(path []string) (g.Host, error) {
			if !slices.Equal(path, []string{"a.b", "run"}) {
				return g.Host{}, fmt.Errorf("wrong path: %q", path)
			}
			path[0] = "changed"
			return g.Host{Async: true, Idempotent: true, Fn: func(ctx context.Context, args []any) (any, error) {
				if wait {
					started <- g.CallKey(ctx)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return g.CallKey(ctx), nil
			}}, nil
		}}))
	}
	p, err := runtime(true).Program(`return await tools["a.b"].run()`)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { _, err := p.Run(ctx); stopped <- err }()
	var id string
	select {
	case id = <-started:
	case err := <-stopped:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	snap, err := p.Suspend(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; !errors.Is(err, g.ErrSuspended) {
		t.Fatal(err)
	}
	data, err := snap.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := runtime(false).Resume(data)
	if err != nil {
		t.Fatal(err)
	}
	result, err := resumed.Run(ctx)
	if err != nil || result.Value != id || id == "" {
		t.Fatal(result, err, id)
	}
}

func TestNamespaceLimits(t *testing.T) {
	var attempts int
	ns := g.Namespace{
		Keys:    func([]string) []string { attempts++; return []string{"a"} },
		Resolve: func([]string) (g.Host, error) { attempts++; return g.Host{}, errors.New("missing") },
	}
	rt := g.New(g.WithNamespace("tools", ns), g.WithLimits(g.Limits{MaxHostCalls: 2}))
	_, err := rt.Execute(t.Context(), `Object.keys(tools); try{tools.missing()}catch(e){} tools.third()`)
	if !errors.Is(err, g.ErrHostLimit) || attempts != 2 {
		t.Fatal(err, attempts)
	}
	// Reusing a large key should exhaust the allocation budget before building
	// a huge dotted label or dispatching an external request.
	heavy := g.New(g.WithExternalNamespace("tools"), g.WithLimits(g.Limits{MaxHeapBytes: 2 << 20}))
	_, err = heavy.Session().Eval(t.Context(), `let path=tools;const k="x".repeat(8192);for(let i=0;i<1000;i++)path=path[k];return await path()`)
	if !errors.Is(err, g.ErrHeapLimit) {
		t.Fatal(err)
	}
}

func TestNestedNamespaces(t *testing.T) {
	rt := g.New(g.WithExternalNamespace("tools.github"), g.WithExternal("tools.status"))
	o := workflow(t, rt, `const github=tools.github
 return await Promise.all([github["a.b"].call("x"),tools.status(),github.a.b.call("y")])`, 3)
	first, static, last := o.Requests[0], o.Requests[1], o.Requests[2]
	if first.Root != "tools.github" || !slices.Equal(first.Path, []string{"a.b", "call"}) ||
		static.Name != "tools.status" || static.Root != "" || len(static.Path) != 0 ||
		last.Root != "tools.github" || !slices.Equal(last.Path, []string{"a", "b", "call"}) {
		t.Fatal(o.Requests)
	}
}

func TestNamespaceReresolvesSavedFunction(t *testing.T) {
	var calls int
	rt := g.New(g.WithNamespace("tools", g.Namespace{
		Resolve: func(path []string) (g.Host, error) {
			calls++
			if !slices.Equal(path, []string{"search"}) || calls != 1 {
				return g.Host{}, errors.New("access revoked")
			}
			return g.Host{Fn: func(context.Context, []any) (any, error) { return "first", nil }}, nil
		},
	}))
	result, err := rt.Execute(t.Context(), `const f=tools.search;const a=f();try{f()}catch(e){return [a,e.message]}`)
	if err != nil || fmt.Sprint(result.Value) != "[first access revoked]" || calls != 2 {
		t.Fatal(result, err, calls)
	}
}

func TestNamespaceGuards(t *testing.T) {
	rt := g.New(g.WithExternalNamespace("tools"))
	if _, err := rt.Execute(t.Context(), `tools.any()`); !errors.Is(err, g.ErrExternal) {
		t.Fatal(err)
	}
	for _, src := range []string{`tools()`, `tools[Symbol.iterator]()`, `tools.x=1`, `Object.values(tools)`, `tools.a(tools.b)`} {
		out, err := rt.Session().Eval(t.Context(), src)
		if err != nil || out.Status != g.Failed {
			t.Fatal(src, out.Status, err)
		}
	}
	if _, err := g.New(g.WithExternalNamespace("tools"), g.WithFunction("tools.x", func(context.Context, []any) (any, error) { return nil, nil })).Program("return 1"); err == nil {
		t.Fatal("accepted conflicting bindings")
	}
	limited := g.New(g.WithExternalNamespace("tools"), g.WithLimits(g.Limits{MaxHostCalls: 1}))
	if _, err := limited.Session().Eval(t.Context(), `tools.a();tools.b()`); !errors.Is(err, g.ErrHostLimit) {
		t.Fatal(err)
	}
	translated := g.New(g.WithExternalNamespace("tools"), g.WithAwaitHostPromises())
	out := workflow(t, translated, `return await tools.call.deep(Promise.resolve(42))`, 1)
	if !slices.Equal(out.Requests[0].Path, []string{"call", "deep"}) || fmt.Sprint(out.Requests[0].Args) != "[42]" {
		t.Fatal(out.Requests)
	}
}
