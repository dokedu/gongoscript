package gongoscript_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	g "github.com/dokedu/gongoscript"
)

func TestCompiledIsolation(t *testing.T) {
	rt := g.New()
	const src = `let a = []; Array.prototype.flag = (Array.prototype.flag || 0) + 1; a.push(41); return a[0]+Array.prototype.flag`
	script, err := rt.Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	// An explicitly retained script must survive cache churn.
	for i := range 90 {
		if _, err := rt.Compile(fmt.Sprintf("return %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			c := script
			if i%2 == 0 {
				var err error
				if c, err = rt.Compile(src); err != nil {
					t.Error(err)
					return
				}
			}
			result, err := c.Execute(t.Context())
			if err != nil || result.Value != float64(42) {
				t.Errorf("got %v, %v", result.Value, err)
			}
		})
	}
	wg.Wait()
}

func TestCompiledLimits(t *testing.T) {
	rt := g.New(g.WithLimits(g.Limits{MaxInstructions: 10000}))
	if _, err := rt.Compile("let ="); err == nil {
		t.Fatal("expected syntax error")
	}
	script, err := rt.Compile("while(true){}")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := script.Execute(t.Context()); !errors.Is(err, g.ErrInstructionLimit) {
			t.Fatalf("expected instruction limit, got %v", err)
		}
	}
}

func TestNoFilesystem(t *testing.T) {
	for _, rt := range []*g.Runtime{g.New(), g.New(g.WithStandardGlobals())} {
		result, err := rt.Execute(t.Context(), `return typeof fs === "undefined" && typeof process === "undefined" && typeof Bun === "undefined" && typeof Deno === "undefined"`)
		if err != nil || result.Value != true {
			t.Fatalf("unexpected ambient globals: %+v, %v", result, err)
		}
		for _, name := range []string{"fs", "fs/promises", "node:fs", "node:fs/promises"} {
			for _, loader := range []string{"require", "import"} {
				src := fmt.Sprintf("return typeof (await %s(%q))", loader, name)
				if _, err := rt.Compile(src); err != nil {
					t.Fatal(err)
				}
				if r, err := rt.Execute(t.Context(), src); err == nil {
					t.Errorf("%s unexpectedly resolved: %+v", src, r)
				}
			}
		}
	}
}

func TestCompiledHostIsolation(t *testing.T) {
	const source = `return await tools.id()`
	var wg sync.WaitGroup
	for i := range 8 {
		rt := g.New(g.WithFunction("tools.id", func(context.Context, []any) (any, error) { return i, nil }))
		script, err := rt.Compile(source)
		if err != nil {
			t.Fatal(err)
		}
		for range 4 {
			wg.Go(func() {
				r, err := script.Execute(t.Context())
				if err != nil || r.Value != float64(i) {
					t.Errorf("runtime %d: %+v, %v", i, r, err)
				}
			})
		}
	}
	wg.Wait()
}

func TestEscapingArrowScope(t *testing.T) {
	r, err := g.New().Execute(t.Context(), `
		const make = x => { let n = x; return () => ++n }
		const a = make(9), b = make(21)
		const add = n => n+1
		for (let i=0;i<100;i++) add(i)
		return a() + b() + a()
	`)
	if err != nil || r.Value != float64(43) {
		t.Fatalf("got %+v, %v", r, err)
	}
}
func BenchmarkCompiled(b *testing.B) {
	c, err := g.New().Compile(`return [1,2,3,4].map(x=>x*x).reduce((a,b)=>a+b,0)`)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		r, err := c.Execute(b.Context())
		if err != nil || r.Value != float64(30) {
			b.Fatal(r, err)
		}
	}
}
