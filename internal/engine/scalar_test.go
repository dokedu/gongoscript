package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// Program.Run uses the suspendable interpreter. Compare it with the direct
// path and probe the exact allocation and instruction boundaries it measured.
func TestScalarExecution(t *testing.T) {
	for _, src := range []string{
		`const mul=(a,b)=>a*b; return mul(3,4)`,
		`const choose=x=>x<=3 ? x/2 : x-1; return choose(3)`,
		`const factorial=n=>n>1?n*factorial(n-1):1; return factorial(9)`,
		`const sum=n=>n<1?0:n+sum(n-1);return sum(35)`,
		`const tree=n=>n<2?n:tree(n-1)+tree(n-2);return tree(10)`,
		`return [9,8,7].map((n,i)=>n-i).map(x=>x%3).reduce((a,b)=>a+b)`,
		`return [1,2,3].map(x=>x>=2?x*x:x).reduce((a,b)=>a/b,3)`,
		`return [].reduce((a,b)=>a*b,42)`,
		`const zero=x=>x/0;return zero(1)`,
		`let out=[];for(let i=11;i>0;i--)out.push({a:5,b:i});return out[5].b`,
		`const rows=[];let x=2;for(let i=0;i<513;i++){x+=i;rows.push({x,i})}return rows[512].x`,
		`const rows=[];for(let i=0;i<0;i++)rows.push({i});return rows.length`,
	} {
		t.Run(src, func(t *testing.T) {
			c := new(Cache)
			s, err := c.Compile(src)
			if err != nil {
				t.Fatal(err)
			}
			p, err := s.Program(Limits{}, nil, Options{}, defaultBootstrap)
			if err != nil {
				t.Fatal(err)
			}
			state := p.vm.state
			want, err := p.Run(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			got, ok := s.tryScalar(t.Context(), Limits{}, defaultBootstrap)
			if !ok || !reflect.DeepEqual(got, want) {
				t.Fatalf("direct %+v (%v), interpreter %+v", got, ok, want)
			}
			for _, test := range []struct {
				l    Limits
				want error
			}{
				{Limits{MaxInstructions: state.Instructions - 1}, ErrInstructionLimit},
				{Limits{MaxHeapBytes: state.Allocated - 1}, ErrHeapLimit},
				{Limits{MaxHeapBytes: state.Allocated, MaxInstructions: state.Instructions}, nil},
			} {
				r, err := s.Execute(t.Context(), test.l, nil, Options{}, defaultBootstrap)
				if !errors.Is(err, test.want) || err == nil && !reflect.DeepEqual(r, want) {
					t.Errorf("limits %+v: got %+v %v, want %v", test.l, r, err, test.want)
				}
			}
		})
	}
}

func TestScalarFallback(t *testing.T) {
	for _, src := range []string{
		`const f=x=>x+x;return f("a")`,
		`const f=x=>x+1;return f()`,
		`const f=x=>x+1;return [f(3),f(5)]`,
		`const f=x=>x+1;console.log(f(2));return f(3)`,
		`const f=x=>x+1;Array.prototype.map=()=>[17];return [3].map(f)[0]`,
		`let a=[];for(let i=0;i<10;i++)a.push({i});return a[1]`,
		`const rows=[];for(let i=0;i<13;i++)rows.push({i});rows[5].i=99;return rows[5].i`,
		`const rows=[];for(let i=0;i<3;i++)rows.push({i});return rows.map(x=>x.i)`,
		`const f=x=>x>0?f(x-1):0;return f(40)`,
	} {
		l := Limits{MaxCallDepth: 15}
		s, err := new(Cache).Compile(src)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.Program(l, nil, Options{}, defaultBootstrap)
		if err != nil {
			t.Fatal(err)
		}
		want, e := p.Run(t.Context())
		got, err := s.Execute(t.Context(), l, nil, Options{}, defaultBootstrap)
		if !reflect.DeepEqual(got, want) || fmt.Sprint(e) != fmt.Sprint(err) {
			t.Errorf("%s: got %+v %v, want %+v %v", src, got, err, want, e)
		}
	}
}

func TestScalarCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s, err := new(Cache).Compile(`const f=x=>x+1; return f(1)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Execute(ctx, Limits{}, nil, Options{}, defaultBootstrap); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// Compare arithmetic dispatch, branches, and packed field reads with the
// regular interpreter. Bound generated recursion and allocations independently.
func FuzzScalar(f *testing.F) {
	f.Add(uint8(2), uint8(12), uint8(3), uint8(0))
	f.Add(uint8(0), uint8(0), uint8(0), uint8(1))
	f.Add(uint8(20), uint8(2), uint8(23), uint8(2))
	f.Fuzz(func(t *testing.T, a, b, c, mode uint8) {
		var src string
		switch mode % 3 {
		case 0:
			op := []string{"+", "-", "*", "/", "%"}[a%5]
			cmp := []string{"<", ">", "<=", ">="}[b%4]
			src = fmt.Sprintf(`return [%d,%d,%d].map((x,i)=>x%s%d?x%si:i%sx).reduce((a,b)=>a+b,0)`, a, b, c, cmp, b, op, op)
		case 1:
			src = fmt.Sprintf(`const f=n=>n<1?%d:(n+f(n-1))%%%d; return f(%d)`, a, b, c%20)
		case 2:
			src = fmt.Sprintf(`const rows=[];let x=%d;for(let i=0;i<%d;i++){x+=i;rows.push({i,x})}return rows[%d].x`, a, int(b)+1, int(c)%(int(b)+1))
		}
		s, err := new(Cache).Compile(src)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := s.tryScalar(t.Context(), Limits{}, defaultBootstrap)
		if !ok {
			t.Fatalf("missed scalar path: %s", src)
		}
		p, err := s.Program(Limits{}, nil, Options{}, defaultBootstrap)
		if err != nil {
			t.Fatal(err)
		}
		want, err := p.Run(t.Context())
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: direct %+v, interpreter %+v %v", src, got, want, err)
		}
	})
}
