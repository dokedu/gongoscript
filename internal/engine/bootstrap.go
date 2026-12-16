package engine

import (
	"maps"
	"slices"
	"sync"
)

// The prelude has fixed bytecode addresses, and all object references in it
// are heap indices. Keep an immutable image at the first user instruction.
// Images containing host namespaces belong only to the registering runtime.
type bootstrapImage struct {
	objects                           []object
	entry                             frame
	instructions, allocated, keyCount int
}

var (
	defaultBootstrap  = sync.OnceValue(func() *bootstrapImage { return buildBootstrap(Options{}, nil) })
	standardBootstrap = sync.OnceValue(func() *bootstrapImage {
		return buildBootstrap(Options{StandardGlobals: true}, nil)
	})
)

type Bootstrap func() *bootstrapImage

func NewBootstrap(options Options, hosts map[string]Host) Bootstrap {
	if len(hosts) > 0 {
		return sync.OnceValue(func() *bootstrapImage { return buildBootstrap(options, hosts) })
	}
	if options.StandardGlobals {
		return standardBootstrap
	}
	return defaultBootstrap
}

func buildBootstrap(options Options, hosts map[string]Host) *bootstrapImage {
	m := &machine{state: &state{Options: options, Heap: []*object{nil}}, hosts: hosts, limits: Limits{}.defaults()}
	defer m.arena.close()
	// Fall back to the ordinary path if startup exceeds an image budget.
	var err error
	defer trap(&err)
	if err := m.init(); err != nil {
		return nil
	}
	for {
		if len(m.Tasks) != 1 || m.Tasks[0].Wait != 0 || m.Calls != 0 {
			return nil
		}
		if m.Tasks[0].frame().PC == len(library) {
			break
		}
		if err := m.step(); err != nil {
			return nil
		}
	}
	// Keep only the simple synchronous startup state. Fail closed if a
	// future prelude introduces other tasks or mutable payloads.
	t := m.Tasks[0]
	if len(t.Frames) != 1 || len(t.Stack) != 0 || len(m.Logs) != 0 || len(m.Templates) != 0 || len(m.Deferred) != 0 {
		return nil
	}
	f := t.frame()
	image := &bootstrapImage{
		objects:      make([]object, len(m.Heap)),
		entry:        frame{PC: f.PC, Env: f.Env, Local: f.Local},
		instructions: m.Instructions, allocated: m.Allocated,
	}
	for i, o := range m.Heap {
		if o.Bound != nil || o.Typed != nil || o.Collection != nil || o.Generator != nil {
			return nil
		}
		// Copy out of the temporary arena. Maps, slices and Web live on
		// the Go heap and contain no pointers back into the arena.
		image.objects[i] = *o
		image.keyCount += len(o.Keys)
	}
	return image
}

func (m *machine) bootstrap(load Bootstrap) error {
	if load == nil {
		return m.init()
	}
	image := load()
	// Let Run encounter tight limits at the original instruction, preserving
	// the distinction between initialization and execution errors.
	if image == nil || m.limits.MaxInstructions < image.instructions || m.limits.MaxHeapBytes < image.allocated {
		return m.init()
	}
	m.image = image
	m.Allocated, m.Instructions = image.allocated, image.instructions
	m.Tasks = []*task{{Frames: []frame{image.entry}}}
	m.Heap = make([]*object, len(image.objects), len(image.objects)+32)
	// One private backing array; cap each object's slice so appends
	// cannot overwrite another object's enumeration order.
	keys := make([]string, image.keyCount)
	for i := range image.objects {
		o := m.arena.next()
		m.Heap[i] = o
		*o = image.objects[i]
		o.Props = maps.Clone(o.Props)
		if o.Keys != nil {
			n := copy(keys, o.Keys)
			o.Keys, keys = keys[:n:n], keys[n:]
		}
		o.Items = slices.Clone(o.Items)
		o.Hidden = maps.Clone(o.Hidden)
		o.Const = maps.Clone(o.Const)
		o.Fixed = maps.Clone(o.Fixed)
		o.Deleted = maps.Clone(o.Deleted)
		o.Getters = maps.Clone(o.Getters)
		o.Setters = maps.Clone(o.Setters)
		if o.Web != nil {
			w := *o.Web
			w.Pairs = slices.Clone(w.Pairs)
			o.Web = &w
		}
	}
	return nil
}
