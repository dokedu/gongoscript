package gongoscript_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
)

// Keep comparisons in the VM: JSON would lose negative zero and NaN.
func TestTest262Expressions(t *testing.T) {
	const harness = `
let checked=0
const assert={sameValue(actual, expected, message){
 const same = actual === expected
   ? (actual !== 0 || 1/actual === 1/expected)
   : (actual !== actual && expected !== expected)
 if(!same) throw new Error(message || "SameValue failed")
 checked++
}}
`
	paths, err := filepath.Glob("testdata/test262/*/*.js")
	if err != nil || len(paths) != 11 {
		t.Fatalf("expected 11 Test262 fixtures, got %d: %v", len(paths), err)
	}
	for _, p := range paths {
		t.Run(strings.TrimPrefix(p, "testdata/test262/"), func(t *testing.T) {
			source := string(readFixture(t, p))
			r, err := g.New().Execute(t.Context(), harness+source+"\nreturn checked")
			want := strings.Count(source, "assert.sameValue(")
			if err != nil || want == 0 || r.Value != float64(want) {
				t.Fatalf("ran %v/%d assertions: %v", r.Value, want, err)
			}
		})
	}
}

// Arbitrary scripts may fail, but internal Go errors and invalid boundary values are bugs.
func FuzzExecute(f *testing.F) {
	for _, s := range []string{"", "return 1", "return [1,2].map(n=>n+1)", "let a={};a.self=a;return a", "return await Promise.resolve(3)", "return `x=${1+2}`", "try{throw 0}catch(e){return e}", "return '", "while(true){}", "return (()=>1)()"} {
		f.Add(s)
	}
	rt := g.New(g.WithLimits(g.Limits{MaxInstructions: 5000, MaxHeapBytes: 256 << 10, MaxCallDepth: 32, Timeout: 100 * time.Millisecond}))
	f.Fuzz(func(t *testing.T, source string) {
		if len(source) > 4096 {
			return
		}
		result, err := rt.Execute(t.Context(), source)
		var internal runtime.Error
		if errors.As(err, &internal) {
			t.Fatalf("internal VM error: %v", err)
		}
		if err != nil {
			return
		}
		if _, err := json.Marshal(result); err != nil {
			t.Fatalf("invalid result: %v", err)
		}
	})
}

// The expected value comes from independent integer arithmetic; these inputs
// stay within the range of exact JS numbers.
func FuzzArithmetic(f *testing.F) {
	f.Add(int16(-7), int16(9), int16(2))
	f.Add(int16(32767), int16(-32768), int16(0))
	rt := g.New()
	f.Fuzz(func(t *testing.T, a, b, c int16) {
		source := fmt.Sprintf("let x = %d; x += %d * %d; return x", a, b, c)
		r, err := rt.Execute(t.Context(), source)
		want := float64(int64(a) + int64(b)*int64(c))
		if err != nil || r.Value != want {
			t.Fatalf("%s: got %v, %v; want %v", source, r.Value, err, want)
		}
	})
}
