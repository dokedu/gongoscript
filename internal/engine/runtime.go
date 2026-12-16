package engine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"
)

var (
	ErrInstructionLimit = errors.New("instruction limit exceeded")
	ErrHeapLimit        = errors.New("heap allocation budget exceeded")
	ErrHostLimit        = errors.New("host call limit exceeded")
	ErrDepthLimit       = errors.New("call depth limit exceeded")
	ErrSuspended        = errors.New("program suspended")
	ErrUnsafeSuspend    = errors.New("pending host call is not idempotent")
	ErrSnapshot         = errors.New("invalid or incompatible snapshot")
	ErrFinished         = errors.New("program already run")
)

type Options struct{ StandardGlobals, AwaitHostPromises bool }

// Limits bounds each program. MaxHeapBytes is a cumulative VM allocation budget.
type Limits struct {
	MaxInstructions, MaxHeapBytes, MaxCallDepth, MaxHostCalls int
	Timeout                                                   time.Duration
}

func (l Limits) defaults() Limits {
	if l.MaxInstructions <= 0 {
		l.MaxInstructions = 1_000_000
	}
	if l.MaxHeapBytes <= 0 {
		l.MaxHeapBytes = 32 << 20
	}
	if l.MaxCallDepth <= 0 {
		l.MaxCallDepth = 256
	}
	if l.MaxHostCalls <= 0 {
		l.MaxHostCalls = 1024
	}
	return l
}

type Result struct {
	Value any
	Logs  []string
}

// Host exposes a function to scripts. Async calls return promises. Idempotent
// calls can be retried after suspension with the same CallKey.
type Host struct {
	Fn                func(context.Context, []any) (any, error)
	Async, Idempotent bool
	External          bool
	Namespace         *Namespace
}

type pending struct {
	Root              string
	Path              []string
	Idempotent, Async bool
	Name              string
	ID, Promise       int
	Args              []byte
}

type completion struct {
	id  int
	val any
	err error
}

type request struct{ reply chan response }
type response struct {
	snap *Snapshot
	err  error
}

type Program struct {
	vm       *machine
	started  atomic.Bool
	requests chan request
	finished chan struct{}
}

type key struct{}

func CallKey(ctx context.Context) string { s, _ := ctx.Value(key{}).(string); return s }
func (s *Script) Program(limits Limits, hosts map[string]Host, options Options, image Bootstrap) (*Program, error) {
	m := &machine{code: s.code, limits: limits.defaults(), hosts: hosts, state: &state{Options: options, Source: s.source, ID: rand.Text(), Heap: []*object{nil}}}
	if err := m.bootstrap(image); err != nil {
		m.arena.close()
		return nil, err
	}
	return wrap(m), nil
}

// Execute has no external suspension handle, so arithmetic batches can
// run to a cancellation check rather than stopping at each snapshot poll.
func (s *Script) Execute(ctx context.Context, limits Limits, hosts map[string]Host, options Options, image Bootstrap) (Result, error) {
	if len(hosts) == 0 && (s.kernels != nil || s.builders != nil) {
		// Keep a single deadline if a guard sends us back to Program.Run.
		if limits.Timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, limits.Timeout)
			defer cancel()
			limits.Timeout = 0
		}
		if r, ok := s.tryScalar(ctx, limits, image); ok {
			return r, nil
		}
	}
	p, err := s.Program(limits, hosts, options, image)
	if err != nil {
		return Result{}, err
	}
	p.vm.direct = true
	return p.Run(ctx)
}

func wrap(m *machine) *Program {
	return &Program{vm: m, requests: make(chan request), finished: make(chan struct{})}
}

func trap(err *error) {
	if e := recover(); e != nil {
		switch x := e.(type) {
		case thrown:
			*err = errors.New(x.v.text())
		case error:
			*err = x
		default:
			*err = fmt.Errorf("vm: %v", x)
		}
	}
}

// Suspend requests a snapshot at the next instruction boundary. If a pending
// call cannot be retried, Suspend returns ErrUnsafeSuspend and execution continues.
func (p *Program) Suspend(ctx context.Context) (*Snapshot, error) {
	r := request{make(chan response, 1)}
	select {
	case p.requests <- r:
	case <-p.finished:
		return nil, ErrFinished
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	res := <-r.reply
	return res.snap, res.err
}

func (m *machine) suspend(r request) bool {
	for _, c := range m.Pending {
		if !c.Idempotent {
			r.reply <- response{err: ErrUnsafeSuspend}
			return false
		}
	}
	s, err := m.snapshot()
	r.reply <- response{s, err}
	return err == nil
}

func invoke(ctx context.Context, h Host, args []any, id int, ch chan<- completion) {
	c := completion{id: id}
	defer func() {
		if e := recover(); e != nil {
			c.err = fmt.Errorf("host panic: %v", e)
		}
		select {
		case ch <- c:
		case <-ctx.Done():
		}
	}()
	c.val, c.err = h.Fn(ctx, args)
}

func (m *machine) complete(c completion) {
	for i, call := range m.Pending {
		if call.ID != c.id {
			continue
		}
		m.Pending = slices.Delete(m.Pending, i, i+1)
		if c.err != nil {
			m.settle(call.Promise, m.exception("Error", c.err.Error(), "HostFailure"), true)
		} else {
			m.settle(call.Promise, m.fromHost(c.val), false)
		}
		return
	}
}

// Run executes this program once. Successful suspension returns ErrSuspended.
func (p *Program) Run(ctx context.Context) (Result, error) {
	return p.run(ctx, nil, nil)
}

func (p *Program) run(ctx context.Context, out *Outcome, resolutions []Resolution) (result Result, err error) {
	if !p.started.CompareAndSwap(false, true) {
		return result, ErrFinished
	}
	defer close(p.finished)
	defer trap(&err)
	m := p.vm

	defer func() {
		p.vm = nil
		m.dispatch = nil
		result.Logs = m.Logs
		if m.Session == nil {
			m.state = nil
			m.arena.close()
		}
	}()
	var cancel context.CancelFunc
	if m.limits.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, m.limits.Timeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	ch := make(chan completion, 16)
	m.dispatch = func(c pending, h Host) {
		if h.External {
			if out == nil {
				panic(ErrExternal)
			}
			return
		}
		var args []any
		if err := json.Unmarshal(c.Args, &args); err != nil {
			panic(err)
		}
		callCtx := context.WithValue(ctx, key{}, m.callID(c.ID))
		go invoke(callCtx, h, args, c.ID, ch)
		// Local computations in a workflow complete in call order. Never
		// serialize a live Go invocation or let scheduling decide event order.
		if out != nil {
			select {
			case done := <-ch:
				m.complete(done)
			case <-ctx.Done():
				panic(ctx.Err())
			}
		}
	}
	if err = ctx.Err(); err != nil {
		return
	}
	if out != nil {
		if err = m.applyResolutions(resolutions); err != nil {
			return
		}
	} else {
		for _, call := range m.Pending {
			h := m.hosts[call.Name]
			if call.Root != "" {
				h, err = m.hosts[call.Root].Namespace.resolve(call.Path)
				if err != nil {
					return result, err
				}
				if !h.Idempotent || h.Async != call.Async {
					return result, ErrUnsafeSuspend
				}
			}
			m.dispatch(call, h)
		}
	}
	cancelled := ctx.Done()
	// A session must finish detached host calls and runnable reactions before
	// returning to the caller. Never dispatch them again in the next cell.
	draining := false
	for !m.done || m.Session != nil {
		if m.done {
			// Only mark the VM done during result conversion. Reactions can
			// still call hosts, which use different data conversion rules.
			draining, m.done = true, false
		}
		if err = ctx.Err(); err != nil {
			return
		}
		if m.ready() {
			if m.Instructions%128 == 0 || len(m.Pending) != 0 {
				select {
				case r := <-p.requests:
					if m.suspend(r) {
						return result, ErrSuspended
					}
					continue
				case c := <-ch:
					m.complete(c)
					continue
				default:
				}
			}
			if err = m.runBatch(cancelled, false); err != nil {
				return
			}
		} else {
			if len(m.Pending) == 0 {
				if draining {
					m.done = true
					break
				}
				return result, &Failure{"ExecutionFailure", "unresolved promise cycle"}
			}
			if out != nil {
				snap, e := m.snapshot()
				if e != nil {
					return result, e
				}
				out.Status = Suspended
				out.Snapshot = snap.data
				out.Requests, err = m.requests()
				return result, err
			}
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			case r := <-p.requests:
				if m.suspend(r) {
					return result, ErrSuspended
				}
			case c := <-ch:
				m.complete(c)
			}
		}
	}
	return Result{Value: m.export(m.result, 0), Logs: m.Logs}, nil
}
