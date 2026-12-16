package engine

import (
	"bytes"
	"crypto/sha256"

	"encoding/gob"
	"fmt"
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
		fmt.Fprintf(h, "%q:%t:%t;", k, v.Async, v.Idempotent)
	}
	return h.Sum(nil)
}

func (m *machine) snapshot() (*Snapshot, error) {
	if err := m.checkSnapshotSize(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Write(signature(m.hosts))
	if err := gob.NewEncoder(&buf).Encode(m.state); err != nil {
		return nil, err
	}
	hash := sha256.Sum256(buf.Bytes())
	buf.Write(hash[:])
	return &Snapshot{buf.Bytes()}, nil
}

// Resume accepts trusted storage only. The checksum detects corruption, not forgery.
func Resume(data []byte, limits Limits, hosts map[string]Host, options Options) (*Program, error) {
	limits = limits.defaults()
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
	if s.Options != options || s.Allocated > limits.MaxHeapBytes || s.Instructions > limits.MaxInstructions || s.Calls > limits.MaxHostCalls {
		return nil, ErrSnapshot
	}
	for _, t := range s.Tasks {
		if len(t.Frames) > limits.MaxCallDepth {
			return nil, ErrSnapshot
		}
	}
	code, err := compile(s.Source)
	if err != nil {
		return nil, ErrSnapshot
	}
	return wrap(&machine{state: s, code: code, limits: limits, hosts: hosts}), nil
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
	remaining := 64 << 20
	count := func(v value) { remaining -= len(v.S) + len(v.K) + 16 }
	for _, obj := range m.Heap {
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
