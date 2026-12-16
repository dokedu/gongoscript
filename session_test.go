package gongoscript_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	g "github.com/dokedu/gongoscript"
)

func cell(t *testing.T, s *g.Session, src string, want any) g.Result {
	t.Helper()
	got, err := s.Eval(t.Context(), src)
	if err != nil || !reflect.DeepEqual(got.Value, want) {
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
		if _, err := s.Eval(t.Context(), src); err == nil {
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
