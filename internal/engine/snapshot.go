package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"

	"github.com/dokedu/gongoscript/internal"
)

type Snapshot struct{ data []byte }

func (s *Snapshot) MarshalBinary() ([]byte, error) { return bytes.Clone(s.data), nil }
func signature(hosts map[string]Host) []byte {
	h := sha256.New()
	h.Write(internal.BuildID)
	for _, k := range names(hosts) {
		v := hosts[k]
		fmt.Fprintf(h, "%q:%t:%t:%t:%t:%t;", k, v.Async, v.Idempotent, v.External, v.Namespace != nil, v.Namespace != nil && v.Namespace.Keys != nil)
	}
	return h.Sum(nil)
}

func (m *machine) snapshot() (*Snapshot, error) {
	if err := m.checkSnapshotSize(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Write(signature(m.hosts))
	if err := gob.NewEncoder(&buf).Encode(m.snapshotState()); err != nil {
		return nil, err
	}
	hash := sha256.Sum256(buf.Bytes())
	buf.Write(hash[:])
	return &Snapshot{buf.Bytes()}, nil
}

// A workflow snapshot stores only modified built-ins followed by the user
// heap. This keeps all reference indices stable, including closures. The
// signature pins both the bootstrap code and ordered host registrations.
func (m *machine) snapshotState() *state {
	if m.Workflow == nil || m.image == nil {
		return m.state
	}
	s, w := *m.state, *m.Workflow
	s.Workflow = &w
	w.Base = len(m.image.objects)
	s.Heap = make([]*object, 0, len(m.Heap)-w.Base)
	for i := range m.image.objects {
		if !sameBuiltin(m.Heap[i], &m.image.objects[i]) {
			w.Changed = append(w.Changed, i)
			s.Heap = append(s.Heap, m.Heap[i])
		}
	}
	s.Heap = append(s.Heap, m.Heap[w.Base:]...)
	return &s
}

func sameBuiltin(a, b *object) bool {
	// NaN on the global object and Number would otherwise make even an
	// untouched image compare unequal. Compare numbers by their bits.
	if (a.Props == nil) != (b.Props == nil) || !maps.EqualFunc(a.Props, b.Props, func(x, y value) bool {
		return x.K == y.K && x.S == y.S && x.R == y.R && math.Float64bits(x.N) == math.Float64bits(y.N)
	}) {
		return false
	}
	x, y := *a, *b
	x.Props, y.Props = nil, nil
	return reflect.DeepEqual(&x, &y)
}

// Resume accepts trusted storage only. The checksum detects corruption, not forgery.
func Resume(data []byte, limits Limits, hosts map[string]Host, options Options) (*Program, error) {
	return restore(data, limits, hosts, options, nil)
}

func restore(data []byte, limits Limits, hosts map[string]Host, options Options, image Bootstrap) (*Program, error) {
	limits = limits.defaults()
	s, err := decodeSnapshot(data, limits, hosts, options, image != nil)
	if err != nil {
		return nil, err
	}
	if s.Session != nil {
		return nil, ErrSnapshot
	}
	code, err := compile(s.Source)
	if err != nil {
		return nil, ErrSnapshot
	}
	m := &machine{state: s, code: code, limits: limits, hosts: hosts}
	if w := s.Workflow; w != nil && w.Base > 0 {
		if image == nil || image() == nil || len(image().objects) != w.Base || len(s.Heap) < len(w.Changed) {
			return nil, ErrSnapshot
		}
		// Recreate private built-ins, then overlay the saved objects by index.
		// Never write into the shared bootstrap image.
		m.state = &state{Options: options}
		if err = m.bootstrap(image); err != nil || len(m.Heap) != w.Base {
			m.arena.close()
			return nil, ErrSnapshot
		}
		for i, index := range w.Changed {
			if index < 0 || index >= w.Base {
				m.arena.close()
				return nil, ErrSnapshot
			}
			m.Heap[index] = s.Heap[i]
		}
		s.Heap = append(m.Heap, s.Heap[len(w.Changed):]...)
		w.Base, w.Changed = 0, nil
		m.state = s
	}
	return wrap(m), nil
}

func decodeSnapshot(data []byte, limits Limits, hosts map[string]Host, options Options, durable bool) (*state, error) {
	if len(data) < 64 || !bytes.Equal(data[:32], signature(hosts)) {
		return nil, ErrSnapshot
	}
	body := data[:len(data)-32]
	hash := sha256.Sum256(body)
	if !bytes.Equal(hash[:], data[len(body):]) {
		return nil, ErrSnapshot
	}
	s := new(state)
	if err := gob.NewDecoder(bytes.NewReader(body[32:])).Decode(s); err != nil {
		return nil, ErrSnapshot
	}
	if (s.Workflow != nil) != durable || s.Options != options || s.Allocated > limits.MaxHeapBytes || s.Instructions > limits.MaxInstructions || s.Calls > limits.MaxHostCalls {
		return nil, ErrSnapshot
	}
	for _, t := range s.Tasks {
		if len(t.Frames) > 5*limits.MaxCallDepth+64 {
			return nil, ErrSnapshot
		}
		for _, f := range t.Frames {
			if f.Depth > limits.MaxCallDepth {
				return nil, ErrSnapshot
			}
		}
	}
	return s, nil
}

func names(hosts map[string]Host) []string {
	keys := make([]string, 0, len(hosts))
	for k := range hosts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Gob encodes repeated strings by value. Bound the total before encoding so
// a large string referenced by many array elements cannot inflate a snapshot.
func (m *machine) checkSnapshotSize() error {
	remaining := (64 << 20) - len(m.Source) - len(m.ID)
	if m.Session != nil {
		for _, source := range m.Session.Sources {
			remaining -= len(source) + 16
		}
	}
	for _, call := range m.Pending {
		remaining -= len(call.Args) + len(call.Name) + len(call.Root)
		for _, part := range call.Path {
			remaining -= len(part) + 16
		}
	}
	for _, msg := range m.Logs {
		remaining -= len(msg)
	}
	count := func(v value) { remaining -= len(v.S) + len(v.K) + 16 }
	for _, obj := range m.Heap {
		remaining -= len(obj.Name)
		if obj.Class == slotClass {
			for _, k := range obj.Keys {
				remaining -= 2 * len(k)
			}
		}
		for _, v := range obj.Items {
			count(v)
		}
		for k, v := range obj.Props {
			remaining -= 2 * len(k)
			count(v)
		}
		count(obj.Result)
	}
	for _, t := range m.Tasks {
		for _, v := range t.Stack {
			count(v)
		}
		count(t.Saved)
	}
	if remaining < 0 {
		return fmt.Errorf("snapshot value budget exceeded")
	}
	return nil
}
