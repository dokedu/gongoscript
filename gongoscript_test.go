package gongoscript_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
)

func TestScripts(t *testing.T) {
	rt := g.New(g.WithFunction("tools.double", func(ctx context.Context, args []any) (any, error) { return args[0].(float64) * 2, nil }))
	for _, tc := range []struct{ name, source, want string }{
		{"host map", `return [1,2,3].map(n=>tools.double(n))`, `[2,4,6]`},
		{"closure", `function make(n){return ()=>++n} const f=make(3); return [f(),f()]`, `[4,5]`},
		{"recursion", `function fib(n){return n<2?n:fib(n-1)+fib(n-2)} return fib(10)`, `55`},
		{"array callbacks", `return [1,2,3,4].filter(x=>x%2===0).reduce((a,b)=>a+b,0)`, `6`},
		{"object", `const obj={n:3, inc(){this.n++}}; obj.inc(); return obj.n`, `4`},
		{"iteration bindings", `let f=[]; for(let i=0;i<3;i++){f.push(()=>i)} return f.map(fn=>fn())`, `[0,1,2]`},
		{"branches", `let s=0; for(const n of [1,2,3,4]){if(n===2)continue;if(n===4)break;s+=n}return s`, `4`},
		{"async", `async function f(a){return (await a)*2} return await Promise.all([1,2,3].map(f))`, `[2,4,6]`},
		{"catch", `try {await Promise.reject(new Error("no"))}catch(e){return e.message}`, `"no"`},
		{"template", "const x=2;return `value=${x+1}!`", `"value=3!"`},
		{"json", `const a=JSON.parse('{"ok":true}');return a.ok&&Math.max(3,5)`, `5`},
		{"isolation", `return [typeof process,typeof fetch,typeof require,typeof eval,typeof setTimeout,typeof Function]`, `["undefined","undefined","undefined","undefined","undefined","undefined"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := rt.Execute(t.Context(), tc.source)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(res.Value)
			if err != nil || string(b) != tc.want {
				t.Fatalf("got %s, %v; want %s", b, err, tc.want)
			}
		})
	}
}

func TestLimits(t *testing.T) {
	for _, tc := range []struct {
		source string
		limits g.Limits
		want   error
	}{
		{`while(true){}`, g.Limits{MaxInstructions: 500}, g.ErrInstructionLimit},
		{`let a="a";while(true)a+=a`, g.Limits{MaxHeapBytes: 65536}, g.ErrHeapLimit},
		{`function f(){f()}f()`, g.Limits{MaxCallDepth: 10}, g.ErrDepthLimit},
		{`foo();foo()`, g.Limits{MaxHostCalls: 1}, g.ErrHostLimit},
		{`wait()`, g.Limits{Timeout: 50 * time.Millisecond}, context.DeadlineExceeded},
	} {
		rt := g.New(g.WithLimits(tc.limits), g.WithFunction("foo", func(context.Context, []any) (any, error) { return nil, nil }), g.WithFunction("wait", func(ctx context.Context, _ []any) (any, error) { <-ctx.Done(); return nil, ctx.Err() }))
		if _, err := rt.Execute(t.Context(), tc.source); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v; want %v", tc.source, err, tc.want)
		}
	}
}

func TestInvalidSource(t *testing.T) {
	for _, s := range []string{"return (", `const a=;`, `return [1,2`, `return "x`, `break`, strings.Repeat("(", 10000)} {
		if _, err := g.New().Program(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestCrossProcessResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if path := os.Getenv("GONGO_TEST_STATE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var calls []float64
		rt := g.New(g.WithHost("fetchNumber", g.Host{Async: true, Idempotent: true, Fn: func(ctx context.Context, a []any) (any, error) {
			n := a[0].(float64)
			calls = append(calls, n)
			if n == 2 && g.CallKey(ctx) != os.Getenv("GONGO_TEST_KEY") {
				return nil, errors.New("changed invocation key")
			}
			return n * 10, nil
		}}))
		p, err := rt.Resume(data)
		if err != nil {
			t.Fatal(err)
		}
		result, err := p.Run(ctx)
		if err != nil || result.Value != float64(60) || fmt.Sprint(calls) != "[2 3]" {
			t.Fatalf("result=%v calls=%v err=%v", result, calls, err)
		}
		t.Logf("resumed in pid %d: result=%v calls=%v", os.Getpid(), result.Value, calls)
		return
	}
	started := make(chan string, 1)
	rt := g.New(g.WithHost("fetchNumber", g.Host{Async: true, Idempotent: true, Fn: func(ctx context.Context, a []any) (any, error) {
		n := a[0].(float64)
		if n == 2 {
			started <- g.CallKey(ctx)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return n * 10, nil
	}}))
	p, err := rt.Program(`
 let total=0
 const add=x=>total+=x
 for(const n of [1,2,3]) add(await fetchNumber(n))
 return total`)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := p.Run(ctx); done <- err }()
	var key string
	select {
	case key = <-started:
	case err := <-done:
		t.Fatalf("ended early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	snap, err := p.Suspend(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, g.ErrSuspended) {
		t.Fatal(err)
	}
	data, err := snap.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("suspended in pid %d: %d bytes", os.Getpid(), len(data))
	if _, err = g.New().Resume(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal("missing host accepted")
	}
	data[len(data)/2] ^= 1
	if _, err = rt.Resume(data); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal("corrupt snapshot accepted")
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCrossProcessResume$", "-test.v")
	cmd.Env = append(os.Environ(), "GONGO_TEST_STATE="+path, "GONGO_TEST_KEY="+key)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Log(string(out))
}

func TestRejectUnsafeSuspend(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	rt := g.New(g.WithFunction("write", func(ctx context.Context, a []any) (any, error) {
		close(started)
		select {
		case <-release:
			return 42, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}))
	p, err := rt.Program("return write()")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		res, err := p.Run(ctx)
		if err == nil && res.Value != float64(42) {
			err = fmt.Errorf("got %v", res.Value)
		}
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err = p.Suspend(ctx); !errors.Is(err, g.ErrUnsafeSuspend) {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRetryUsesOriginalArguments(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ready := make(chan struct{})
	runtime := func(lookup g.Host) *g.Runtime {
		return g.New(g.WithHost("lookup", lookup), g.WithHost("marker", g.Host{Idempotent: true, Fn: func(context.Context, []any) (any, error) {
			select {
			case <-ready:
			default:
				close(ready)
			}
			return nil, nil
		}}))
	}
	p, err := runtime(g.Host{Async: true, Idempotent: true, Fn: func(ctx context.Context, _ []any) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}).Program(`const input={id:1};const pending=lookup(input);input.id=2;marker();return [await pending,input.id]`)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := p.Run(ctx); done <- err }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("ended early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	snap, err := p.Suspend(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, g.ErrSuspended) {
		t.Fatal(err)
	}
	data, err := snap.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := runtime(g.Host{Async: true, Idempotent: true, Fn: func(ctx context.Context, args []any) (any, error) {
		return args[0].(map[string]any)["id"], nil
	}}).Resume(data)
	if err != nil {
		t.Fatal(err)
	}
	result, err := resumed.Run(ctx)
	if err != nil || fmt.Sprint(result.Value) != "[1 2]" {
		t.Fatalf("got %v, %v", result.Value, err)
	}
}
