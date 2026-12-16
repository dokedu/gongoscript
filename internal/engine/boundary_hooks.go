package engine

import (
	"slices"
	"strings"
)

func (m *machine) initBoundary(root *object) {
	jsonObject := m.Heap[root.Props["JSON"].R]
	for _, k := range []string{"parse", "stringify"} {
		jsonObject.hidden(k, native("JSON."+k))
	}
	console := m.Heap[root.Props["console"].R]
	for _, method := range strings.Fields("log info debug warn error dir dirxml table assert trace count countReset group groupCollapsed groupEnd clear time timeLog timeEnd") {
		console.hidden(method, native("console."+method))
	}
	// State lives on the VM heap so counters and indentation survive a snapshot.
	root.put("\x00console", m.alloc("object"))
}
func (m *machine) boundaryGet(v value, k string) (value, bool) {
	if v.K == "native" && k == "length" {
		if strings.HasPrefix(v.S, "console.") {
			return num(0), true
		}
		if v.S == "JSON.parse" {
			return num(2), true
		}
		if v.S == "JSON.stringify" {
			return num(3), true
		}
	}
	return value{}, false
}
func (m *machine) boundaryBuiltin(name string, self value, args []value) (value, bool) {
	switch name {
	case "Object.keys", "Object.values", "Object.entries", "Object.assign", "Object.hasOwn":
		return m.boundaryEnumerate(name, args), true
	case "JSON.parse":
		return m.parseJSON(arg(args, 0), arg(args, 1)), true
	case "JSON.stringify":
		return m.stringifyJSON(arg(args, 0), arg(args, 1), arg(args, 2)), true
	}
	if method, ok := strings.CutPrefix(name, "console."); ok {
		m.console(method, args)
		return value{}, true
	}
	return value{}, false
}

// Use a sentinel caller frame to capture both return and throw without unwinding
// the VM instruction that requested this conversion. Keep any spawned promises
// in the runnable queue after the callback returns.
func (m *machine) boundaryCall(fn, receiver value, args ...value) value {
	var depth int
	saved := m.Tasks
	if len(saved) > 0 && len(saved[0].Frames) > 0 {
		depth = saved[0].frame().Depth
	}
	caller := frame{Depth: depth, PC: 1, Handlers: []handler{{PC: -1}}}
	t := &task{Frames: []frame{caller}, Stack: append([]value{receiver, fn}, args...)}
	m.Tasks = []*task{t}
	defer func() {
		if i := slices.Index(m.Tasks, t); i >= 0 {
			m.Tasks = slices.Delete(m.Tasks, i, i+1)
		}
		m.Tasks = append(m.Tasks, saved...)
	}()
	m.call(t, len(args))
	for len(t.Frames) > 1 {
		if !m.ready() {
			m.fail("TypeError", "Cannot suspend during data conversion.")
		}
		if err := m.step(); err != nil {
			panic(err)
		}
	}
	if t.frame().PC == -1 {
		panic(thrown{t.pop()})
	}
	if t.Wait != 0 {
		m.fail("TypeError", "Cannot suspend during data conversion.")
	}
	return t.pop()
}
