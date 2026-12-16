package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

type Status string

const (
	Completed Status = "completed"
	Suspended Status = "suspended"
	Failed    Status = "failed"
)

var (
	ErrExternal   = errors.New("external calls require workflow execution")
	ErrResolution = errors.New("invalid workflow resolution")
	ErrClock      = errors.New("invalid workflow time")
)

// WorkflowOptions fixes the inputs needed to replay a run. An empty RunID
// generates a fresh identity. UnixMilli and Seed default to zero.
type WorkflowOptions struct {
	RunID     string
	UnixMilli int64
	Seed      uint64
}

type workflowState struct {
	Base      int
	Changed   []int
	UnixMilli int64
	Random    uint64
	Revision  uint64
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

type Outcome struct {
	Status    Status
	RunID     string
	Revision  uint64
	Value     any
	Error     *Failure
	Logs      []string
	Snapshot  []byte
	Requests  []Request
	Cancelled []string
}

type StateInfo struct {
	RunID                          string
	Revision                       uint64
	UnixMilli                      int64
	Instructions, Allocated, Calls int
	Requests                       []Request
}

func (m *machine) nowMillis() float64 {
	if m.Workflow != nil {
		return float64(m.Workflow.UnixMilli)
	}
	return float64(time.Now().UnixMilli())
}

// SplitMix64 for repeatable Math.random, never for cryptographic use.
func (w *workflowState) random() float64 {
	w.Random += 0x9e3779b97f4a7c15
	z := w.Random
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return float64((z^(z>>31))>>11) * 0x1p-53
}

func (s *state) callID(id int) string { return s.ID + ":" + strconv.Itoa(id) }

func (s *state) requests() ([]Request, error) {
	out := make([]Request, 0, len(s.Pending))
	for _, c := range s.Pending {
		var args []any
		if err := json.Unmarshal(c.Args, &args); err != nil {
			return nil, ErrSnapshot
		}
		out = append(out, Request{ID: s.callID(c.ID), Name: c.Name, Root: c.Root, Path: c.Path, Args: args})
	}
	return out, nil
}

// Resolve in caller order, not request order. No user bytecode runs until
// the whole batch has been accepted. An invalid batch discards the private VM.
func (m *machine) applyResolutions(batch []Resolution) error {
	if len(batch) == 0 {
		return nil
	}
	if len(batch) > len(m.Pending) {
		return ErrResolution
	}
	unresolved := make(map[string]int, len(m.Pending))
	for _, c := range m.Pending {
		unresolved[m.callID(c.ID)] = c.Promise
	}
	for _, r := range batch {
		promise, ok := unresolved[r.ID]
		if !ok || r.Error != nil && r.Value != nil {
			return fmt.Errorf("%w: %q", ErrResolution, r.ID)
		}
		delete(unresolved, r.ID)
		if r.Error != nil {
			name := r.Error.Kind
			if name == "" {
				name = "Error"
			}
			m.charge(len(name) + len(r.Error.Message))
			rejection := m.exception("Error", r.Error.Message, "HostFailure")
			m.Heap[rejection.R].Props["name"] = str(name)
			m.settle(promise, rejection, true)
		} else {
			data, err := json.Marshal(r.Value)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrResolution, err)
			}
			m.charge(len(data))
			var decoded any
			if err = json.Unmarshal(data, &decoded); err != nil {
				return fmt.Errorf("%w: %v", ErrResolution, err)
			}
			m.settle(promise, m.importData(decoded, 0), false)
		}
	}
	m.Pending = slices.DeleteFunc(m.Pending, func(c pending) bool { _, keep := unresolved[m.callID(c.ID)]; return !keep })
	return nil
}

func validMillis(t int64) bool { return t >= -8640000000000000 && t <= 8640000000000000 }

func Start(ctx context.Context, p *Program, opts WorkflowOptions) (Outcome, error) {
	if !validMillis(opts.UnixMilli) {
		p.vm.arena.close()
		return Outcome{}, ErrClock
	}
	s := p.vm.state
	if opts.RunID != "" {
		s.ID = opts.RunID
	}
	s.Workflow = &workflowState{UnixMilli: opts.UnixMilli, Random: opts.Seed}
	return p.advance(ctx, nil)
}

func (p *Program) advance(ctx context.Context, batch []Resolution) (Outcome, error) {
	s := p.vm.state
	s.Workflow.Revision++
	out := Outcome{RunID: s.ID, Revision: s.Workflow.Revision, Status: Completed}
	r, err := p.run(ctx, &out, batch)
	if err != nil {
		var failure *Failure
		if !errors.As(err, &failure) {
			return Outcome{}, err
		}
		out.Status = Failed
		out.Error = failure
	}
	out.Value, out.Logs = r.Value, r.Logs
	if out.Status != Suspended {
		for _, c := range s.Pending {
			out.Cancelled = append(out.Cancelled, s.callID(c.ID))
		}
	}
	return out, nil
}

func ResumeWith(ctx context.Context, data []byte, batch []Resolution, now *int64, limits Limits, hosts map[string]Host, options Options, image Bootstrap) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if image == nil {
		image = NewBootstrap(options, hosts)
	}
	if len(batch) == 0 {
		return Outcome{}, ErrResolution
	}
	p, err := restore(data, limits, hosts, options, image)
	if err != nil {
		return Outcome{}, err
	}
	w := p.vm.Workflow
	if now != nil {
		if !validMillis(*now) || *now < w.UnixMilli {
			p.vm.arena.close()
			return Outcome{}, ErrClock
		}
		w.UnixMilli = *now
	}
	return p.advance(ctx, batch)
}

func Inspect(data []byte, limits Limits, hosts map[string]Host, options Options) (StateInfo, error) {
	s, err := decodeSnapshot(data, limits.defaults(), hosts, options, true)
	if err != nil {
		return StateInfo{}, err
	}
	requests, err := s.requests()
	if err != nil {
		return StateInfo{}, err
	}
	return StateInfo{RunID: s.ID, Revision: s.Workflow.Revision, UnixMilli: s.Workflow.UnixMilli, Instructions: s.Instructions, Allocated: s.Allocated, Calls: s.Calls, Requests: requests}, nil
}
