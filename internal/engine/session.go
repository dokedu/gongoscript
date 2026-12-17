package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
)

var ErrSessionBusy = errors.New("session is busy")

type sessionState struct {
	Base             int
	Changed          []int
	UnixMilli        int64
	Random, Revision uint64
	CallBase         int
	Env              int
	Sources          []string
}

// Session runs one cell at a time in a private lexical environment.
// Use the methods sequentially. Eval and Save reject overlapping calls.
type Session struct {
	busy    atomic.Bool
	vm      *machine
	initErr error
}

// Binding describes a declaration without exporting its value or invoking getters.
type Binding struct {
	Name string
	Type string
}

func NewSession(limits Limits, hosts map[string]Host, options Options, image Bootstrap, opts SessionOptions) *Session {
	m := &machine{limits: limits.defaults(), hosts: hosts, state: &state{Options: options, Heap: []*object{nil}}}
	s := &Session{vm: m}
	if !validMillis(opts.UnixMilli) {
		s.initErr = ErrClock
		return s
	}
	m.ID = opts.RunID
	if m.ID == "" {
		m.ID = rand.Text()
	}
	s.initErr = m.initSession(image, opts)
	if s.initErr != nil {
		m.arena.close()
	}
	return s
}

func (m *machine) initSession(image Bootstrap, opts SessionOptions) (err error) {
	defer trap(&err)
	if err = m.bootstrap(image); err != nil {
		return err
	}
	// Tight limits can force the same unaccelerated startup as Program.
	for m.Tasks[0].frame().PC < len(library) {
		if err = m.step(); err != nil {
			return err
		}
	}
	m.Session = &sessionState{UnixMilli: opts.UnixMilli, Random: opts.Seed, Env: m.Tasks[0].frame().Env}
	m.Tasks = nil
	m.Instructions = 0
	return nil
}

// Source positions are local to the defining cell, even for old closures.
func (m *machine) sourceAt(pc int) string {
	if m.Session == nil {
		return m.Source
	}
	return m.Session.Sources[m.cellIndex(pc)]
}

func (m *machine) cellIndex(pc int) int {
	return sort.Search(len(m.cellEnds), func(i int) bool { return m.cellEnds[i] > pc })
}

func (m *machine) appendCode(code []instruction) {
	m.code = append(m.code, code...)
	m.cellEnds = append(m.cellEnds, len(library)+len(m.code))
}

// Eval starts a cell and runs until it returns, fails or blocks on an external call.
// A suspended cell must be resumed before evaluating another. Runtime failures leave
// completed mutations in place. Instruction, host and timeout limits restart
// each cell; the allocation budget includes retained source and bytecode.
func (s *Session) Eval(ctx context.Context, source string) (Outcome, error) {
	if err := s.acquire(); err != nil {
		return Outcome{}, err
	}
	defer s.busy.Store(false)
	if len(s.vm.Pending) != 0 {
		return Outcome{}, ErrSuspended
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	m := s.vm
	base := len(library) + len(m.code)
	if len(source) <= 1<<20 {
		source = strings.Clone(source)
	}
	code, err := compileAt(source, base)
	if err != nil {
		return Outcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	// Like heap objects, instructions have a fixed logical allocation cost.
	const instructionBytes = 192
	cost := len(source) + instructionBytes*len(code)
	if cost > m.limits.MaxHeapBytes-m.Allocated {
		return Outcome{}, ErrHeapLimit
	}
	m.charge(cost)
	m.Session.Sources = append(m.Session.Sources, source)
	m.appendCode(code)
	env := m.Session.Env
	m.Tasks = append(m.Tasks, &task{Frames: []frame{{PC: base, Env: env, Local: env}}})
	m.Session.CallBase += m.Calls
	m.Instructions, m.Calls = 0, 0
	m.done, m.result = false, value{}
	return m.advance(ctx)
}

// ResumeWith settles an ordered, nonempty subset of outstanding requests.
func (s *Session) ResumeWith(ctx context.Context, batch []Resolution) (Outcome, error) {
	return s.resume(ctx, nil, batch)
}

// ResumeAt advances logical time before the cell continues.
func (s *Session) ResumeAt(ctx context.Context, unixMilli int64, batch []Resolution) (Outcome, error) {
	return s.resume(ctx, &unixMilli, batch)
}

func (s *Session) resume(ctx context.Context, now *int64, batch []Resolution) (Outcome, error) {
	if err := s.acquire(); err != nil {
		return Outcome{}, err
	}
	defer s.busy.Store(false)
	m := s.vm
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if len(m.Pending) == 0 {
		return Outcome{}, ErrNotSuspended
	}
	if now != nil && (!validMillis(*now) || *now < m.Session.UnixMilli) {
		return Outcome{}, ErrClock
	}
	if err := m.applyResolutions(batch); err != nil {
		return Outcome{}, err
	}
	if now != nil {
		m.Session.UnixMilli = *now
	}
	return m.advance(ctx)
}

func (m *machine) advance(ctx context.Context) (Outcome, error) {
	m.Session.Revision++
	result, err := m.run(ctx, nil)
	out := Outcome{RunID: m.ID, Revision: m.Session.Revision, Logs: slices.Clone(result.Logs)}
	if err == nil && !m.done {
		out.Status = Suspended
		out.Requests, err = m.requests()
		return out, err
	}
	// No detached task may run in a later cell. Reject retained promises so
	// a subsequent await observes cancellation instead of waiting forever.
	tasks := m.Tasks
	m.Tasks = nil
	for _, t := range tasks {
		if t.Promise != 0 {
			m.settle(t.Promise, str("cell interrupted"), true)
		}
	}
	for _, c := range m.Pending {
		out.Cancelled = append(out.Cancelled, m.callID(c.ID))
		m.settle(c.Promise, str("cell interrupted"), true)
	}
	m.Pending, m.Deferred, m.Logs = nil, nil, nil
	if err != nil {
		if !errors.As(err, &out.Error) {
			return Outcome{}, err
		}
		out.Status = Failed
	} else {
		out.Status = Completed
		out.Value = result.Value
		out.Type = m.describe(m.result)
	}
	return out, nil
}

func (s *Session) acquire() error {
	if s.initErr != nil {
		return s.initErr
	}
	if !s.busy.CompareAndSwap(false, true) {
		return ErrSessionBusy
	}
	return nil
}

func (m *machine) describe(v value) string {
	switch v.K {
	case "array":
		return fmt.Sprintf("array(%d)", m.Heap[v.R].arrayLen())
	case "null", "promise", "generator":
		return v.K
	}
	return unary("typeof", v).S
}

// Bindings returns top-level declarations in binding order between transitions.
func (s *Session) Bindings() []Binding {
	if s.acquire() != nil {
		return nil
	}
	defer s.busy.Store(false)
	return s.vm.bindings()
}

func (m *machine) bindings() []Binding {
	var bindings []Binding
	o := m.Heap[m.Session.Env]
	for i, name := range o.Keys {
		if strings.HasPrefix(name, "#") {
			continue
		}
		v := o.Props[name]
		if o.Props == nil {
			v = o.Items[i]
		}
		bindings = append(bindings, Binding{name, m.describe(v)})
	}
	return bindings
}

// Save serializes an idle or suspended session for trusted storage.
func (s *Session) Save() ([]byte, error) {
	if err := s.acquire(); err != nil {
		return nil, err
	}
	defer s.busy.Store(false)
	snap, err := s.vm.snapshot()
	if err != nil {
		return nil, err
	}
	return snap.data, nil
}

// RestoreSession rebuilds instruction addresses without evaluating any cell.
func RestoreSession(data []byte, limits Limits, hosts map[string]Host, options Options, image Bootstrap) (*Session, error) {
	limits = limits.defaults()
	state, err := decodeSnapshot(data, limits, hosts, options, true)
	if err != nil {
		return nil, err
	}
	m := &machine{limits: limits, hosts: hosts, state: state}
	if err = m.restoreImage(image); err != nil {
		m.arena.close()
		return nil, err
	}
	if state.Session.Env <= 1 || state.Session.Env >= len(state.Heap) || (len(state.Tasks) > 0) != (len(state.Pending) > 0) {
		m.arena.close()
		return nil, ErrSnapshot
	}
	for _, source := range state.Session.Sources {
		code, err := compileAt(source, len(library)+len(m.code))
		if err != nil {
			m.arena.close()
			return nil, ErrSnapshot
		}
		m.appendCode(code)
	}
	return &Session{vm: m}, nil
}
