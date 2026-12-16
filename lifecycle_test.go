package gongoscript_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
)

// Stop at the nth call. This is a handshake, not a timing-based guess at a VM safe point.
func checkpoint(t *testing.T, ctx context.Context, source string, n int, async bool) []byte {
	t.Helper()
	started := make(chan struct{})
	var calls atomic.Int32
	rt := g.New(g.WithHost("step", g.Host{Async: async, Idempotent: true, Fn: func(ctx context.Context, a []any) (any, error) {
		if int(calls.Add(1)) == n {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return a[0], nil
	}}))
	p, err := rt.Program(source)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := p.Run(ctx); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("ended before checkpoint: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	s, err := p.Suspend(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, g.ErrSuspended) {
		t.Fatal(err)
	}
	if _, err = p.Run(ctx); !errors.Is(err, g.ErrFinished) {
		t.Fatalf("ran suspended program twice: %v", err)
	}
	data, err := s.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestResumeEquivalence(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		calls        int
		async        bool
		want         string
	}{
		{"callbacks", `return [1,2,3].map(x=>10+step(x)*2).reduce((a,b)=>a+b,0)`, 3, false, "42"},
		{"frames", `function f(n){if(n===0)return step(1);return n*f(n-1)}return f(6)`, 1, false, "720"},
		{"object identity", `let x={n:1};x.self=x;const a=x;x.n+=step(4);return a.self.n`, 1, false, "5"},
		{"closures", `let n=1;const next=()=>n+=step(n);next();next();return next()`, 3, false, "8"},
		{"async catch", `async function f(){let x=await step(7);throw x}try{await f()}catch(e){return e+2}`, 1, true, "9"},
		{"logs", `console.log("start");for(const i of [1,2,3])console.log(await step(i));return "done"`, 3, true, "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			restore := g.New(g.WithHost("step", g.Host{Async: tc.async, Idempotent: true, Fn: func(_ context.Context, a []any) (any, error) { return a[0], nil }}))
			expected, err := restore.Execute(ctx, tc.source)
			if err != nil || fmt.Sprint(expected.Value) != tc.want {
				t.Fatalf("uninterrupted run: %+v, %v", expected, err)
			}
			if tc.name == "logs" && !slices.Equal(expected.Logs, []string{"start", "1", "2", "3"}) {
				t.Fatal(expected.Logs)
			}
			for i := 1; i <= tc.calls; i++ {
				data := checkpoint(t, ctx, tc.source, i, tc.async)
				p, err := restore.Resume(data)
				if err != nil {
					t.Fatal(err)
				}
				got, err := p.Run(ctx)
				if err != nil || !reflect.DeepEqual(got, expected) {
					t.Fatalf("checkpoint %d: %+v, %v; want %+v", i, got, err, expected)
				}
			}
		})
	}
}

func TestSnapshotValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	data := checkpoint(t, ctx, `return await step(3)`, 1, true)
	h := g.Host{Async: true, Idempotent: true, Fn: func(context.Context, []any) (any, error) { return nil, nil }}
	rt := g.New(g.WithHost("step", h))
	for _, i := range []int{0, 1, 31, 32, 63, 64, len(data) / 2, len(data) - 1} {
		if _, err := rt.Resume(data[:i]); !errors.Is(err, g.ErrSnapshot) {
			t.Fatalf("truncation at %d: %v", i, err)
		}
		bad := slices.Clone(data)
		bad[i] ^= 0x40
		if _, err := rt.Resume(bad); !errors.Is(err, g.ErrSnapshot) {
			t.Fatalf("corruption at %d: %v", i, err)
		}
	}
	if _, err := g.New(g.WithHost("step", h), g.WithLimits(g.Limits{MaxInstructions: 1})).Resume(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatalf("lost instruction budget: %v", err)
	}
	h.Idempotent = false
	if _, err := g.New(g.WithHost("step", h)).Resume(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatalf("changed retry policy: %v", err)
	}
}

func TestConcurrentHostOrdering(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	started := make(chan int, 3)
	finished := make(chan int, 3)
	release := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	rt := g.New(g.WithHost("work", g.Host{Async: true, Fn: func(ctx context.Context, a []any) (any, error) {
		i := int(a[0].(float64))
		started <- i
		select {
		case <-release[i]:
			finished <- i
			return i, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}))
	done := make(chan error, 1)
	go func() {
		r, e := rt.Execute(ctx, `return await Promise.all([0,1,2].map(n=>work(n)))`)
		if e == nil && fmt.Sprint(r.Value) != "[0 1 2]" {
			e = fmt.Errorf("wrong order: %v", r.Value)
		}
		done <- e
	}()
	for range 3 {
		select {
		case <-started:
		case e := <-done:
			t.Fatalf("ended early: %v", e)
		case <-ctx.Done():
			t.Fatal("host calls did not overlap")
		}
	}
	for _, i := range []int{2, 0, 1} {
		close(release[i])
		select {
		case j := <-finished:
			if j != i {
				t.Fatalf("released %d, got %d", i, j)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func TestCancellationReachesHost(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, stopped := make(chan struct{}), make(chan struct{})
	rt := g.New(g.WithFunction("block", func(ctx context.Context, _ []any) (any, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return nil, ctx.Err()
	}))
	done := make(chan error, 1)
	go func() { _, e := rt.Execute(ctx, "block()"); done <- e }()
	timeout := time.After(3 * time.Second)
	select {
	case <-started:
	case <-timeout:
		t.Fatal("host not called")
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-timeout:
		t.Fatal("program did not stop")
	}
	select {
	case <-stopped:
	case <-timeout:
		t.Fatal("host not cancelled")
	}
}

func TestRuntimeIsolation(t *testing.T) {
	rt := g.New()
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			r, err := rt.Execute(t.Context(), fmt.Sprintf(`let privateValue=%d;console.log(privateValue);return privateValue`, i))
			if err != nil || r.Value != float64(i) || !slices.Equal(r.Logs, []string{fmt.Sprint(i)}) {
				t.Errorf("run %d: %+v %v", i, r, err)
			}
		})
	}
	wg.Wait()
}

func BenchmarkExecute(b *testing.B) {
	rt := g.New()
	b.ReportAllocs()
	for b.Loop() {
		r, err := rt.Execute(b.Context(), `return [1,2,3,4].map(x=>x*x).reduce((a,b)=>a+b,0)`)
		if err != nil || r.Value != float64(30) {
			b.Fatal(r, err)
		}
	}
}

func BenchmarkObjectBatch(b *testing.B) {
	rt := g.New()
	b.ReportAllocs()
	for b.Loop() {
		r, err := rt.Execute(b.Context(), `let rows=[]; for (let i=0;i<2000;i++) rows.push({i}); return rows.length`)
		if err != nil || r.Value != float64(2000) {
			b.Fatal(r, err)
		}
	}
}
