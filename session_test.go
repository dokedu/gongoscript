package gongoscript_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
)

func cell(t *testing.T, s *g.Session, src string, want any) g.Outcome {
	t.Helper()
	got, err := s.Eval(t.Context(), src)
	if err != nil || got.Status != g.Completed || !reflect.DeepEqual(got.Value, want) {
		t.Fatalf("%s: got %#v, %v; want %#v", src, got, err, want)
	}
	return got
}

func TestSession(t *testing.T) {
	rt := g.New()
	s := rt.Session()
	cell(t, s, `let x = 1; const data = [x]; const add = n => { x += n; data.push(x); return x }`, nil)
	cell(t, s, `function later() { return add(y) }`, nil)
	cell(t, s, `const y = 4; console.log("once"); later()`, 5.)
	if got := cell(t, s, `{ let z = 10; } data`, []any{1., 5.}); len(got.Logs) != 0 {
		t.Fatal(got.Logs)
	}
	want := []g.Binding{{Name: "x", Type: "number"}, {Name: "data", Type: "array(2)"}, {Name: "add", Type: "function"}, {Name: "later", Type: "function"}, {Name: "y", Type: "number"}}
	if !slices.Equal(s.Bindings(), want) {
		t.Fatal(s.Bindings())
	}
	cell(t, rt.Session(), `typeof x`, "undefined")
	cell(t, s, `return later()`, 9.)
	cell(t, s, `const [a,b] = data; var c = 9; let d = 10; const e = null; x++`, 9.)
	if len(s.Bindings()) != 10 {
		t.Fatal(s.Bindings())
	}
	cell(t, s, `x + a + b + c + d`, 35.)
}

func TestSessionRestart(t *testing.T) {
	var calls []string
	runtime := func() *g.Runtime {
		return g.New(g.WithNamespace("tools", g.Namespace{Resolve: func(path []string) (g.Host, error) {
			if !slices.Equal(path, []string{"math", "next"}) {
				return g.Host{}, errors.New("bad path")
			}
			return g.Host{Async: true, Fn: func(ctx context.Context, _ []any) (any, error) {
				calls = append(calls, g.CallKey(ctx))
				return len(calls), nil
			}}, nil
		}}))
	}
	s := runtime().Session()
	cell(t, s, `const next = tools.math.next; const first = await next()`, nil)
	cell(t, s, `const make = n => () => ++n; const inc = make(first); const get = async () => inc() + await next()`, nil)
	cell(t, s, `inc()`, 2.)
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := runtime().RestoreSession(data)
	if err != nil {
		t.Fatal(err)
	}
	cell(t, restored, `await get()`, 5.)
	cell(t, restored, `get()`, 7.)
	if len(calls) != 3 || calls[1] == calls[2] {
		t.Fatal(calls)
	}
	cell(t, s, `inc()`, 3.)
	cell(t, restored, `inc()`, 5.)
	if _, err := runtime().Resume(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
	if _, err := g.New().RestoreSession(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 1
	if _, err := runtime().RestoreSession(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
}

func TestSessionErrors(t *testing.T) {
	s := g.New(g.WithLimits(g.Limits{MaxInstructions: 10000, MaxHostCalls: 1}), g.WithFunction("ping", func(context.Context, []any) (any, error) { return 1, nil })).Session()
	cell(t, s, `let x = 1; const y = 2`, nil)
	for _, src := range []string{`let = ;`, `x++; throw "oops"`, `y = 3`, `function y() {}`, `let x = 10`, `unknown()`} {
		if out, err := s.Eval(t.Context(), src); err == nil && (out.Status != g.Failed || out.Error == nil) {
			t.Fatal(src)
		}
	}
	for src, want := range map[string]error{`while(true){}`: g.ErrInstructionLimit, `ping(); ping()`: g.ErrHostLimit} {
		if _, err := s.Eval(t.Context(), src); !errors.Is(err, want) {
			t.Fatalf("%s: %v", src, err)
		}
		cell(t, s, `x + y + ping()`, 5.)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Eval(ctx, `x++`); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cell(t, s, `x`, 2.)
	tiny := g.New(g.WithLimits(g.Limits{MaxHeapBytes: 1})).Session()
	if _, err := tiny.Eval(t.Context(), "1"); !errors.Is(err, g.ErrHeapLimit) {
		t.Fatal(err)
	}
}

func TestSessionPending(t *testing.T) {
	var s *g.Session
	s = g.New(g.WithHost("work", g.Host{Async: true, Fn: func(ctx context.Context, _ []any) (any, error) {
		if _, err := s.Save(); !errors.Is(err, g.ErrSessionBusy) {
			return nil, errors.New("saved while busy")
		}
		return 42, nil
	}})).Session()
	cell(t, s, `const job = work()`, nil)
	cell(t, s, `await job`, 42.)
}
func TestSessionInterruptedHost(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := make(chan struct{}, 2)
	rt := g.New(g.WithHost("stop", g.Host{Async: true, Fn: func(ctx context.Context, _ []any) (any, error) {
		calls <- struct{}{}
		cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}}))
	s := rt.Session()
	if _, err := s.Eval(ctx, "let x = 1; const task = stop(); await task"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	s, err = rt.RestoreSession(data)
	if err != nil {
		t.Fatal(err)
	}
	cell(t, s, "++x", 2.)
	if len(calls) != 1 {
		t.Fatal("interrupted call replayed")
	}
}

func TestSessionHeapBudget(t *testing.T) {
	rt := g.New(g.WithLimits(g.Limits{MaxHeapBytes: 1 << 20}))
	s := rt.Session()
	cell(t, s, "const key = 123", nil)
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.New(g.WithLimits(g.Limits{MaxHeapBytes: 1})).RestoreSession(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
	s, err = rt.RestoreSession(data)
	if err != nil {
		t.Fatal(err)
	}
	for range 32 {
		_, err = s.Eval(t.Context(), "key"+strings.Repeat(" ", 64000))
		if errors.Is(err, g.ErrHeapLimit) {
			return
		}
	}
	t.Fatal("session exceeded cumulative allocation budget")
}

func TestSessionAcrossTurns(t *testing.T) {
	ctx := t.Context()
	rt := g.New(g.WithExternalNamespace("tools"), g.WithLimits(g.Limits{MaxHostCalls: 1}))
	s := rt.SessionWith(g.SessionOptions{RunID: "chat", Seed: 7, UnixMilli: 100})
	cell(t, s, `async function get(id) {
  return await tools.lookup(id)
}
let sum=0`, nil)
	first, err := s.Eval(ctx, `const user=await get(42);sum+=user.points;user.name`)
	if err != nil || first.Status != g.Suspended || first.Revision != 2 || first.Requests[0].ID != "chat:1" {
		t.Fatal(first, err)
	}
	first.Requests[0].Path[0] = "tamper"
	if _, err = s.Eval(ctx, "sum++"); !errors.Is(err, g.ErrSuspended) {
		t.Fatal(err)
	}
	s = restoreCell(t, rt, saveCell(t, s))
	state, err := s.Inspect()
	if err != nil || state.Status != g.Suspended || state.Requests[0].Path[0] != "lookup" || state.Revision != 2 {
		t.Fatal(state, err)
	}
	view, err := s.InspectWith(g.InspectionOptions{})
	if err != nil || view.Location.Cell != 1 || view.Location.Line != 2 || view.Tasks[1].Stack[0].Cell != 2 {
		t.Fatal(view, err)
	}
	got, err := s.ResumeAt(ctx, 200, []g.Resolution{{ID: "chat:1", Value: map[string]any{"name": "Ada", "points": 10}}})
	if err != nil || got.Status != g.Completed || got.Value != "Ada" || got.Revision != 3 {
		t.Fatal(got, err)
	}
	s = restoreCell(t, rt, saveCell(t, s))
	idle, err := s.Inspect()
	if err != nil || idle.Status != g.Idle || len(idle.Requests) != 0 || idle.UnixMilli != 200 || len(idle.Bindings) != 3 {
		t.Fatal(idle, err)
	}
	if _, err = s.ResumeWith(ctx, []g.Resolution{{ID: "chat:1"}}); !errors.Is(err, g.ErrNotSuspended) {
		t.Fatal(err)
	}
	sent, err := s.Eval(ctx, `const answer=await tools.send(user.name,sum,Date.now());answer`)
	if err != nil || sent.Status != g.Suspended || sent.Requests[0].ID != "chat:2" || !reflect.DeepEqual(sent.Requests[0].Args, []any{"Ada", 10., 200.}) {
		t.Fatal(sent, err)
	}
	if _, err = s.ResumeWith(ctx, []g.Resolution{{ID: "chat:1"}}); !errors.Is(err, g.ErrResolution) {
		t.Fatal(err)
	}
	got, err = s.ResumeWith(ctx, []g.Resolution{{ID: "chat:2", Value: "sent"}})
	if err != nil || got.Value != "sent" || got.Revision != 5 {
		t.Fatal(got, err)
	}
	cell(t, s, `[user.name,answer,sum]`, []any{"Ada", "sent", 10.})
}

func TestSessionResolutionAtomicity(t *testing.T) {
	ctx := t.Context()
	rt := g.New(g.WithExternal("ask"))
	s := rt.Session()
	out, err := s.Eval(ctx, `let count=0; const data=await Promise.all([ask(1),ask(2)]);count++;data`)
	if err != nil || out.Status != g.Suspended {
		t.Fatal(out, err)
	}
	a, b := out.Requests[0].ID, out.Requests[1].ID
	before, err := s.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []g.Resolution{{ID: a}, {ID: "unknown"}, {ID: b, Value: make(chan int)}} {
		_, err = s.ResumeAt(ctx, 25, []g.Resolution{{ID: a, Value: map[string]int{"x": 3}}, bad})
		if !errors.Is(err, g.ErrResolution) {
			t.Fatal(err)
		}
		info, e := s.Inspect()
		if e != nil || !reflect.DeepEqual(before, info) {
			t.Fatal(info, e)
		}
	}
	part, err := s.ResumeWith(ctx, []g.Resolution{{ID: b, Value: "b"}})
	if err != nil || part.Status != g.Suspended || len(part.Requests) != 1 || part.Requests[0].ID != a {
		t.Fatal(part, err)
	}
	s = restoreCell(t, rt, saveCell(t, s))
	done, err := s.ResumeWith(ctx, []g.Resolution{{ID: a, Value: "a"}})
	if err != nil || !reflect.DeepEqual(done.Value, []any{"a", "b"}) {
		t.Fatal(done, err)
	}
	cell(t, s, "count", 1.)
}

func TestSessionAfterFailedCell(t *testing.T) {
	rt := g.New(g.WithExternal("work"))
	s := rt.Session()
	first, err := s.Eval(t.Context(), `let x=7; await work()`)
	if err != nil || first.Status != g.Suspended {
		t.Fatal(first, err)
	}
	failed, err := s.ResumeWith(t.Context(), []g.Resolution{{ID: first.Requests[0].ID, Error: &g.Failure{Message: "denied"}}})
	if err != nil || failed.Status != g.Failed || failed.Error.Message != "denied" {
		t.Fatal(failed, err)
	}
	cell(t, restoreCell(t, rt, saveCell(t, s)), "++x", 8.)
}

func TestSessionLocalAndExternal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	other := make(chan struct{})
	rt := g.New(g.WithExternal("approve"), g.WithHost("local", g.Host{Async: true, Fn: func(ctx context.Context, args []any) (any, error) {
		if args[0] == float64(1) {
			select {
			case <-other:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		} else {
			close(other)
		}
		return args[0], nil
	}}))
	s := rt.SessionWith(g.SessionOptions{RunID: "mixed"})
	out, err := s.Eval(ctx, `const first=local(1),second=local(2);const ok=await approve();[ok,await first,await second]`)
	if err != nil || out.Status != g.Suspended || len(out.Requests) != 1 || out.Requests[0].ID != "mixed:3" {
		t.Fatal(out, err)
	}
	s = restoreCell(t, rt, saveCell(t, s))
	done, err := s.ResumeWith(ctx, []g.Resolution{{ID: out.Requests[0].ID, Value: true}})
	if err != nil || !reflect.DeepEqual(done.Value, []any{true, 1., 2.}) {
		t.Fatal(done, err)
	}
}
