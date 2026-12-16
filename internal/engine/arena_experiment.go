//go:build goexperiment.arenas

package engine

import "arena"

// Only the owning VM accesses this arena. Results and host arguments are
// exported as independent copies before the program releases it.
type objectArena struct{ region *arena.Arena }

func (a *objectArena) next() *object {
	if a.region == nil {
		a.region = arena.NewArena()
	}
	return arena.New[object](a.region)
}
func (a *objectArena) close() {
	if a.region != nil {
		a.region.Free()
		a.region = nil
	}
}
