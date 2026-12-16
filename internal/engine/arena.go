//go:build !goexperiment.arenas

package engine

// Objects never move while the VM holds pointers into their block. The heap
// index owns the full blocks; only the unused tail needs to live here.
type objectArena struct{ tail []object }

func (a *objectArena) next() *object {
	if len(a.tail) == 0 {
		a.tail = make([]object, 32)
	}
	obj := &a.tail[0]
	a.tail = a.tail[1:]
	return obj
}

func (a *objectArena) close() { a.tail = nil }
