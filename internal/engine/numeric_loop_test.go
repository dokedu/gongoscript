package engine

import "testing"

// Single stepping follows the original bytecode. Compare both the numeric
// result and the exact charge, including a partial final loop iteration.
func TestNumericLoops(t *testing.T) {
	for _, source := range []string{
		`let x=0; for(let i=0;i<513;i++) x=(x*3+i)%197; return x`,
		`let x=0; for(let i=100;i>=0;--i) x+=i/2; return x`,
		`let a=1,b=1,i=0; while(i<=300){a+=b; b=a-b; i++} return b`,
		`let x=0; for(let i=1;i>0;i=i/2) x++; return x`,
		`let x=""; for(let i=0;i<20;i++) x+=i; return x`,
		`let x=0; for(let i=0;i<100;i++) x+=i; return x`,
	} {
		run := func(single bool, limit int) (value, int, error) {
			p, err := bootstrapProgram(source, Limits{MaxInstructions: limit}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			m := p.vm
			defer m.arena.close()
			for !m.done {
				if err := m.runBatch(nil, single); err != nil {
					return value{}, m.Instructions, err
				}
			}
			return m.result, m.Instructions, nil
		}
		want, cost, err := run(true, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got, n, err := run(false, cost); err != nil || got != want || n != cost {
			t.Errorf("%s: got %v in %d (%v), want %v in %d", source, got, n, err, want, cost)
		}
		if _, n, err := run(false, cost-13); err != ErrInstructionLimit || n != cost-13 {
			t.Errorf("%s: expected limit at %d, got %v at %d", source, cost-13, err, n)
		}
	}
}
