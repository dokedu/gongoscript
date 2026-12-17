package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

type Status string

const (
	Idle      Status = "idle"
	Completed Status = "completed"
	Suspended Status = "suspended"
	Failed    Status = "failed"
)

var (
	ErrNotSuspended = errors.New("no suspended cell")
	ErrExternal     = errors.New("external calls require a session")
	ErrResolution   = errors.New("invalid workflow resolution")
	ErrClock        = errors.New("invalid workflow time")
)

// SessionOptions fixes the inputs needed to replay a run. An empty RunID
// generates a fresh identity. UnixMilli and Seed default to zero.
type SessionOptions struct {
	RunID     string
	UnixMilli int64
	Seed      uint64
}

// Request describes an outstanding external effect, never a Go callback.
type Request struct {
	ID   string
	Name string // Display label. Use Root and Path for namespace authorization.
	Root string // Registered namespace, empty for an individual external.
	Path []string
	Args []any
}

// Resolution supplies either a JSON-compatible value (nil means null) or a rejection.
type Resolution struct {
	ID    string
	Value any
	Error *Failure
}

// Outcome describes one transition. Call Session.Save to persist its state.
type Outcome struct {
	Status    Status
	RunID     string
	Revision  uint64
	Value     any
	Error     *Failure
	Logs      []string
	Type      string // JavaScript result type for completed cells.
	Requests  []Request
	Cancelled []string
}

// StateInfo describes an idle or suspended session between transitions.
type StateInfo struct {
	Status                         Status
	Bindings                       []Binding
	RunID                          string
	Revision                       uint64
	UnixMilli                      int64
	Instructions, Allocated, Calls int
	Requests                       []Request
}

func (m *machine) nowMillis() float64 {
	if m.Session != nil {
		return float64(m.Session.UnixMilli)
	}
	return float64(time.Now().UnixMilli())
}

// SplitMix64 for repeatable Math.random, never for cryptographic use.
func (w *sessionState) random() float64 {
	w.Random += 0x9e3779b97f4a7c15
	z := w.Random
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return float64((z^(z>>31))>>11) * 0x1p-53
}

func (s *state) callID(id int) string {
	if s.Session != nil {
		id += s.Session.CallBase
	}
	return s.ID + ":" + strconv.Itoa(id)
}

func (s *state) requests() ([]Request, error) {
	out := make([]Request, 0, len(s.Pending))
	for _, c := range s.Pending {
		var args []any
		if err := json.Unmarshal(c.Args, &args); err != nil {
			return nil, ErrSnapshot
		}
		out = append(out, Request{ID: s.callID(c.ID), Name: c.Name, Root: c.Root, Path: slices.Clone(c.Path), Args: args})
	}
	return out, nil
}

// Validate and import every resolution before settling any promise. Roll
// back staged allocations on malformed batches so the same cell can retry.
func (m *machine) applyResolutions(batch []Resolution) (err error) {
	if len(batch) == 0 || len(batch) > len(m.Pending) {
		return ErrResolution
	}
	unresolved := make(map[string]int, len(m.Pending))
	for _, c := range m.Pending {
		unresolved[m.callID(c.ID)] = c.Promise
	}
	type settlement struct {
		promise int
		result  value
		reject  bool
	}
	staged := make([]settlement, 0, len(batch))
	heap, allocated := m.Heap, m.Allocated
	defer func() {
		if err != nil {
			m.Heap, m.Allocated = heap, allocated
		}
	}()
	defer trap(&err)
	for _, r := range batch {
		promise, ok := unresolved[r.ID]
		if !ok || r.Error != nil && r.Value != nil {
			return fmt.Errorf("%w: %q", ErrResolution, r.ID)
		}
		delete(unresolved, r.ID)
		var result value
		if r.Error != nil {
			name := r.Error.Kind
			if name == "" {
				name = "Error"
			}
			m.charge(len(name) + len(r.Error.Message))
			result = m.exception("Error", r.Error.Message, "HostFailure")
			m.Heap[result.R].Props["name"] = str(name)
		} else {
			data, e := json.Marshal(r.Value)
			if e != nil {
				return fmt.Errorf("%w: %v", ErrResolution, e)
			}
			m.charge(len(data))
			var decoded any
			if e = json.Unmarshal(data, &decoded); e != nil {
				return fmt.Errorf("%w: %v", ErrResolution, e)
			}
			result = m.importData(decoded, 0)
		}
		staged = append(staged, settlement{promise, result, r.Error != nil})
	}
	for _, item := range staged {
		m.settle(item.promise, item.result, item.reject)
	}
	m.Pending = slices.DeleteFunc(m.Pending, func(c pending) bool { _, keep := unresolved[m.callID(c.ID)]; return !keep })
	return nil
}

func validMillis(t int64) bool { return t >= -8640000000000000 && t <= 8640000000000000 }

func (s *state) status() Status {
	if len(s.Pending) > 0 {
		return Suspended
	}
	return Idle
}

// Inspect reports session metadata and detached outstanding requests.
func (s *Session) Inspect() (StateInfo, error) {
	if err := s.acquire(); err != nil {
		return StateInfo{}, err
	}
	defer s.busy.Store(false)
	m := s.vm
	requests, err := m.requests()
	if err != nil {
		return StateInfo{}, err
	}
	return StateInfo{
		Status: m.status(), RunID: m.ID, Revision: m.Session.Revision, UnixMilli: m.Session.UnixMilli,
		Instructions: m.Instructions, Allocated: m.Allocated, Calls: m.Calls,
		Requests: requests, Bindings: m.bindings(),
	}, nil
}
