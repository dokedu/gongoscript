package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
)

var ErrSessionBusy = errors.New("session is busy")

type sessionState struct {
	Env     int
	Sources []string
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

func NewSession(limits Limits, hosts map[string]Host, options Options, image Bootstrap) *Session {
	m := &machine{limits: limits.defaults(), hosts: hosts, state: &state{Options: options, Heap: []*object{nil}}}
	s := &Session{vm: m}
	s.initErr = m.initSession(image)
	if s.initErr != nil {
		m.arena.close()
	}
	return s
}

func (m *machine) initSession(image Bootstrap) (err error) {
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
	m.Session = &sessionState{Env: m.Tasks[0].frame().Env}
	m.Tasks = nil
	m.Instructions = 0
	return nil
}

// Source positions are local to the defining cell, even for old closures.
func (m *machine) sourceAt(pc int) string {
	if m.Session == nil {
		return m.Source
	}
	i := sort.Search(len(m.cellEnds), func(i int) bool { return m.cellEnds[i] > pc })
	return m.Session.Sources[i]
}

func (m *machine) appendCode(code []instruction) {
	m.code = append(m.code, code...)
	m.cellEnds = append(m.cellEnds, len(library)+len(m.code))
}

// Eval returns the last expression or explicit return. Runtime failures leave
// completed mutations in place. Instruction, host and timeout limits restart
// each cell; the allocation budget includes retained source and bytecode.
func (s *Session) Eval(ctx context.Context, source string) (Result, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return Result{}, ErrSessionBusy
	}
	defer s.busy.Store(false)
	if s.initErr != nil {
		return Result{}, s.initErr
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	m := s.vm
	base := len(library) + len(m.code)
	if len(source) <= 1<<20 {
		source = strings.Clone(source)
	}
	code, err := compileAt(source, base)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	// Like heap objects, instructions have a fixed logical allocation cost.
	const instructionBytes = 192
	cost := len(source) + instructionBytes*len(code)
	if cost > m.limits.MaxHeapBytes-m.Allocated {
		return Result{}, ErrHeapLimit
	}
	m.charge(cost)
	m.Session.Sources = append(m.Session.Sources, source)
	m.appendCode(code)
	env := m.Session.Env
	m.Tasks = append(m.Tasks, &task{Frames: []frame{{PC: base, Env: env, Local: env}}})
	m.ID = rand.Text()
	m.done, m.result = false, value{}
	result, err := wrap(m).Run(ctx)
	// Never carry an interrupted stack or a Go invocation into another cell.
	if err != nil {
		tasks := m.Tasks
		m.Tasks = nil
		for _, t := range tasks {
			if t.Promise != 0 {
				m.settle(t.Promise, str("cell interrupted"), true)
			}
		}
	}
	for _, call := range m.Pending {
		m.settle(call.Promise, str("cell interrupted"), true)
	}
	m.Pending, m.Deferred, m.Logs = nil, nil, nil
	m.Instructions, m.Calls = 0, 0
	return result, err
}

// LastType distinguishes undefined from null even though both export as nil.
func (s *Session) LastType() string {
	if !s.busy.CompareAndSwap(false, true) {
		return ""
	}
	defer s.busy.Store(false)
	return s.vm.describe(s.vm.result)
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

// Bindings returns top-level declarations in binding order while idle.
func (s *Session) Bindings() []Binding {
	if !s.busy.CompareAndSwap(false, true) {
		return nil
	}
	defer s.busy.Store(false)
	if s.initErr != nil {
		return nil
	}
	m := s.vm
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

// Save serializes an idle session for trusted storage.
func (s *Session) Save() ([]byte, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return nil, ErrSessionBusy
	}
	defer s.busy.Store(false)
	if s.initErr != nil {
		return nil, s.initErr
	}
	snap, err := s.vm.snapshot()
	if err != nil {
		return nil, err
	}
	return snap.data, nil
}

// RestoreSession rebuilds instruction addresses without evaluating any cell.
func RestoreSession(data []byte, limits Limits, hosts map[string]Host, options Options) (*Session, error) {
	limits = limits.defaults()
	state, err := decodeSnapshot(data, limits, hosts, options, false)
	if err != nil || state.Session == nil || state.Session.Env <= 1 || state.Session.Env >= len(state.Heap) || len(state.Pending) != 0 {
		return nil, ErrSnapshot
	}
	m := &machine{limits: limits, hosts: hosts, state: state}
	for _, source := range state.Session.Sources {
		code, err := compileAt(source, len(library)+len(m.code))
		if err != nil {
			return nil, ErrSnapshot
		}
		m.appendCode(code)
	}
	return &Session{vm: m}, nil
}
