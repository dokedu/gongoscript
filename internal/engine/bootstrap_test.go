package engine

import (
	"reflect"
	"testing"
)

func bootstrapProgram(source string, limits Limits, opts Options) (*Program, error) {
	code, err := compile(source)
	if err != nil {
		return nil, err
	}
	m := &machine{state: &state{Options: opts, Source: source, Heap: []*object{nil}}, code: code, limits: limits.defaults()}
	if err := m.bootstrap(NewBootstrap(opts, nil)); err != nil {
		m.arena.close()
		return nil, err
	}
	return wrap(m), nil
}

// Check every mutable object field, including descriptors and web prototypes
// that normal scripts rarely modify. New pointer fields must also be private.
func TestBootstrapIsolation(t *testing.T) {
	for _, standard := range []bool{false, true} {
		opts := Options{StandardGlobals: standard, AwaitHostPromises: true}
		p, err := bootstrapProgram(`return [21].map(x=>2*x)[0]`, Limits{}, opts)
		if err != nil {
			t.Fatal(err)
		}
		image := defaultBootstrap()
		if standard {
			image = standardBootstrap()
		}
		if image == nil || len(p.vm.Heap) != len(image.objects) {
			t.Fatal("missing prelude image")
		}
		for i, obj := range p.vm.Heap {
			if obj == &image.objects[i] {
				t.Fatalf("shared object %d", i)
			}
			a, b := reflect.ValueOf(obj).Elem(), reflect.ValueOf(&image.objects[i]).Elem()
			for j := 0; j < a.NumField(); j++ {
				field := a.Field(j)
				switch field.Kind() {
				case reflect.Map, reflect.Pointer, reflect.Slice:
					if !field.IsNil() && field.Pointer() == b.Field(j).Pointer() {
						t.Fatalf("shared heap[%d].%s", i, a.Type().Field(j).Name)
					}
				}
			}
		}
		snap, err := p.vm.snapshot()
		if err != nil {
			t.Fatal(err)
		}
		restored, err := Resume(snap.data, Limits{}, nil, opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, prog := range []*Program{p, restored} {
			result, err := prog.Run(t.Context())
			if err != nil || result.Value != float64(42) {
				t.Fatalf("result %+v, error %v", result, err)
			}
		}
	}
}

func TestBootstrapLimits(t *testing.T) {
	// Measure the exact cost independently by stepping the original path.
	m := &machine{state: &state{Heap: []*object{nil}}, limits: Limits{}.defaults()}
	defer m.arena.close()
	if err := m.init(); err != nil {
		t.Fatal(err)
	}
	initial := m.Allocated
	for m.Tasks[0].frame().PC < len(library) {
		if err := m.step(); err != nil {
			t.Fatal(err)
		}
	}
	preludeBytes := m.Allocated
	code, err := compile("return 42")
	if err != nil {
		t.Fatal(err)
	}
	m.code = code
	for !m.done {
		if err := m.step(); err != nil {
			t.Fatal(err)
		}
	}
	m.export(m.result, 0)
	for _, tc := range []struct {
		limits      Limits
		create, run error
	}{
		{Limits{MaxHeapBytes: initial - 1}, ErrHeapLimit, nil},
		{Limits{MaxHeapBytes: preludeBytes - 1}, nil, ErrHeapLimit},
		{Limits{MaxInstructions: 1, MaxHeapBytes: preludeBytes - 1}, nil, ErrInstructionLimit},
		{Limits{MaxInstructions: m.Instructions - 1}, nil, ErrInstructionLimit},
		{Limits{MaxHeapBytes: m.Allocated - 1}, nil, ErrHeapLimit},
		{Limits{MaxHeapBytes: m.Allocated, MaxInstructions: m.Instructions}, nil, nil},
	} {
		p, err := bootstrapProgram("return 42", tc.limits, Options{})
		if err != tc.create {
			t.Fatalf("%+v: creation error %v, want %v", tc.limits, err, tc.create)
		}
		if err != nil {
			continue
		}
		if _, err := p.Run(t.Context()); err != tc.run {
			t.Fatalf("%+v: run error %v, want %v", tc.limits, err, tc.run)
		}
	}
}
