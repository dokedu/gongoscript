package engine

import "testing"

func TestDispatchInstructionBoundaries(t *testing.T) {
	pc := len(library)
	job := &task{Frames: []frame{{PC: pc}}}
	m := &machine{
		state:  &state{Tasks: []*task{job}},
		code:   []instruction{{op: opJump, arg: pc}},
		limits: Limits{MaxInstructions: 133},
	}
	if err := m.step(); err != nil || m.Instructions != 1 {
		t.Fatalf("single step: instructions=%d err=%v", m.Instructions, err)
	}
	if err := m.runBatch(nil, false); err != nil || m.Instructions != 128 {
		t.Fatalf("suspension poll: instructions=%d err=%v", m.Instructions, err)
	}
	if err := m.runBatch(nil, false); err != ErrInstructionLimit || m.Instructions != 133 {
		t.Fatalf("limit: instructions=%d err=%v", m.Instructions, err)
	}
}

func TestDispatchCatchAfterTaskSwitch(t *testing.T) {
	code, err := compile(`
		async function child() {
			await 0;
			try { return missingName; } catch (e) { return 42; }
		}
		return await child();
	`)
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{code: code, limits: Limits{}.defaults(), state: &state{Heap: []*object{nil}}}
	if err := m.init(); err != nil {
		t.Fatal(err)
	}
	r, err := wrap(m).Run(t.Context())
	if err != nil || r.Value != float64(42) {
		t.Fatalf("result=%v err=%v", r, err)
	}
}
