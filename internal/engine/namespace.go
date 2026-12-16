package engine

import (
	"fmt"
	"slices"
	"strings"
)

// Namespace resolves paths relative to its registered name. Keys is optional.
// Both callbacks run synchronously and must be fast, deterministic and safe
// for concurrent use. Resolve returns a regular Host or an error to throw.
type Namespace struct {
	Keys    func(path []string) []string
	Resolve func(path []string) (Host, error)
}

// Keep the opaque host value's ordinary boundary rules. S identifies the
// registration, R links to the path node. N also distinguishes a translated
// host call (1) from an ordinary host function (0).
const (
	namespaceRoot   = -1
	namespaceMember = -2
)

func (v value) hostRoot() bool {
	return v.N == namespaceRoot || v.N == 0 && v.R != 0 && !strings.Contains(v.S, ".")
}

func (v value) lazyNamespace() bool { return v.K == "host" && v.N < 0 }

// Reads allocate one linked node, never a copy of the entire prefix.
func (m *machine) extendNamespace(v value, key string) value {
	m.charge(len(key))
	child := m.alloc("host")
	child.S, child.N = v.S, namespaceMember
	o := m.Heap[child.R]
	o.Parent, o.Name = v.R, key
	return child
}

func (m *machine) namespacePath(v value) []string {
	var path []string
	for o := m.Heap[v.R]; o.Parent != 0; o = m.Heap[o.Parent] {
		m.charge(32 + len(o.Name))
		path = append(path, o.Name)
	}
	slices.Reverse(path)
	return path
}

func (m *machine) countCall() {
	if m.Calls >= m.limits.MaxHostCalls {
		panic(ErrHostLimit)
	}
	m.Calls++
}

func (m *machine) namespaceKeys(v value) []string {
	ns := m.hosts[v.S].Namespace
	if ns.Keys == nil {
		return nil
	}
	m.countCall()
	keys := ns.Keys(m.namespacePath(v))
	m.charge(len(keys) * 24)
	for _, key := range keys {
		m.charge(len(key))
	}
	return keys
}

// A resolver must not be able to change the path saved for an idempotent retry.
func (ns *Namespace) resolve(path []string) (Host, error) {
	h, err := ns.Resolve(slices.Clone(path))
	if err != nil {
		return Host{}, err
	}
	if h.Fn == nil || h.External || h.Namespace != nil {
		return Host{}, fmt.Errorf("namespace resolver must return a host function")
	}
	return h, nil
}

func (m *machine) namespaceCall(v value, h Host) (Host, pending) {
	path := m.namespacePath(v)
	if len(path) == 0 {
		m.fail("TypeError", v.S+" is not a function.")
	}
	call := pending{Root: v.S, Path: path, Name: v.S + "." + strings.Join(path, ".")}
	if !h.External {
		var err error
		h, err = h.Namespace.resolve(path)
		if err != nil {
			m.fail("Error", err.Error())
		}
	}
	return h, call
}
