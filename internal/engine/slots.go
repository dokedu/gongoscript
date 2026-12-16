package engine

import (
	"maps"
	"slices"
	"strings"
)

// Small lexical environments use parallel Keys and Items on the heap object.
// Closures still capture its ID, and gob saves both slices. Root and class
// methods stay map-backed: builtins and super access Props directly.
const (
	maxSlots  = 8
	slotClass = "LexicalSlots"
)

// Only synchronous arrow calls that never created a nested closure or
// switched local environments may return their bindings to this free list.
// The list is private to one run and discarded on suspension. Charge the
// same logical allocation even when reusing an existing heap index.
func (m *machine) callScope(parent int) int {
	id := m.freeScope
	if id == 0 {
		return m.scope(parent)
	}
	m.charge(192)
	o := m.Heap[id]
	m.freeScope = o.Parent
	o.Parent = parent
	return id
}

func (m *machine) releaseScope(id int) {
	o := m.Heap[id]
	if o.Class != slotClass {
		return
	}
	clear(o.Keys)
	clear(o.Items)
	o.Keys = o.Keys[:0]
	o.Items = o.Items[:0]
	o.Const = nil
	o.Parent = m.freeScope
	m.freeScope = id
}

func (o *object) initCallBindings(fn *object, ins *instruction) {
	// Reserve this and arguments for ordinary calls. Keep setup bounded
	// before the VM charges for parameters.
	size := len(ins.params)
	if !strings.HasSuffix(ins.name, "arrow") {
		size += 2
	}
	if ins.binding != "" {
		size++
	}
	if fn.Home != 0 || size > maxSlots {
		o.Class = ""
		o.Keys = nil
		o.Items = nil
		o.Props = make(map[string]value)
	} else if size > cap(o.Keys) {
		o.initSlots(size)
	}
}

func (o *object) initSlots(capacity int) {
	o.Class = slotClass
	o.Keys = make([]string, 0, capacity)
	o.Items = make([]value, 0, capacity)
}

func (o *object) bind(name string, v value) {
	if o.Props != nil || o.Parent == 0 {
		o.put(name, v)
		return
	}
	if i := slices.Index(o.Keys, name); i >= 0 {
		o.Items[i] = v
		return
	}
	if len(o.Keys) == maxSlots {
		o.Props = make(map[string]value, maxSlots+1)
		for i, key := range o.Keys {
			o.Props[key] = o.Items[i]
		}
		o.Items = nil
		o.Class = ""
		o.put(name, v)
		return
	}
	if cap(o.Keys) == 0 {
		o.initSlots(1)
	}
	o.Keys = append(o.Keys, name)
	o.Items = append(o.Items, v)
}

func (o *object) hasBinding(name string) bool {
	if o.Props != nil {
		_, ok := o.Props[name]
		return ok
	}
	return slices.Contains(o.Keys, name)
}

func (m *machine) cloneScope(old *object) int {
	id := m.scope(old.Parent)
	o := m.Heap[id]
	m.charge(len(old.Keys) * 96)
	o.Class = old.Class
	o.Keys = slices.Clone(old.Keys)
	o.Items = slices.Clone(old.Items)
	o.Props = maps.Clone(old.Props)
	o.Const = maps.Clone(old.Const)
	return id
}

// Always check intervening scopes: a closure may observe new declarations.
func (m *machine) resolve(env int, name string) (*object, value, int) {
	for env != 0 {
		o := m.Heap[env]
		if o.Props != nil {
			if v, ok := o.Props[name]; ok {
				return o, v, -1
			}
		} else if i := slices.Index(o.Keys, name); i >= 0 {
			return o, o.Items[i], i
		}
		env = o.Parent
	}
	return nil, value{}, -1
}
