// Package gongoscript executes a resumable JavaScript subset with explicit host capabilities.
package gongoscript

import (
	"context"

	"github.com/dokedu/gongoscript/internal/engine"
)

type (
	Limits    = engine.Limits
	Result    = engine.Result
	Snapshot  = engine.Snapshot
	Program   = engine.Program
	Session   = engine.Session
	Binding   = engine.Binding
	Host      = engine.Host
	Namespace = engine.Namespace
	Failure   = engine.Failure
)

var (
	ErrSuspended        = engine.ErrSuspended
	ErrUnsafeSuspend    = engine.ErrUnsafeSuspend
	ErrSnapshot         = engine.ErrSnapshot
	ErrInstructionLimit = engine.ErrInstructionLimit
	ErrHeapLimit        = engine.ErrHeapLimit
	ErrDepthLimit       = engine.ErrDepthLimit
	ErrHostLimit        = engine.ErrHostLimit
	ErrFinished         = engine.ErrFinished
	ErrSessionBusy      = engine.ErrSessionBusy
)

type Runtime struct {
	cache      *engine.Cache
	bootstrap  engine.Bootstrap
	options    engine.Options
	limits     Limits
	hosts      map[string]Host
	middleware []Middleware
}

type Option func(*Runtime)

func New(opts ...Option) *Runtime {
	rt := &Runtime{cache: new(engine.Cache), hosts: map[string]Host{}}
	for _, opt := range opts {
		opt(rt)
	}
	rt.wrapHosts()
	rt.bootstrap = engine.NewBootstrap(rt.options, rt.hosts)
	return rt
}

// WithStandardGlobals enables Psychoscript globals and circular assignment
// checks. The module loader only exposes built-ins. Function rejects dynamic code.
func WithStandardGlobals() Option { return func(r *Runtime) { r.options.StandardGlobals = true } }

// WithAwaitHostPromises resolves promises nested inside host arguments.
func WithAwaitHostPromises() Option { return func(r *Runtime) { r.options.AwaitHostPromises = true } }
func WithLimits(l Limits) Option    { return func(r *Runtime) { r.limits = l } }

// WithNamespace binds a lazy catalog. Reading a path never resolves a tool.
func WithNamespace(name string, ns Namespace) Option {
	return WithHost(name, Host{Namespace: &ns})
}

// WithExternalNamespace emits workflow requests for arbitrary paths below name.
// Authorize the exact Request.Root and Request.Path in the application.
func WithExternalNamespace(name string) Option {
	return WithHost(name, Host{Namespace: &Namespace{}, External: true, Async: true})
}

// WithHost registers a capability. Dotted names create nested namespaces.
func WithHost(name string, h Host) Option { return func(r *Runtime) { r.hosts[name] = h } }
func WithFunction(name string, fn func(context.Context, []any) (any, error)) Option {
	return WithHost(name, Host{Fn: fn})
}

// CallKey is stable across retries of an idempotent host call.
func CallKey(ctx context.Context) string { return engine.CallKey(ctx) }

// Compiled is reusable across goroutines. Each run has its own globals and limits.
type Compiled struct {
	rt     *Runtime
	script *engine.Script
}

// Compile parses source without starting a VM. A Compiled retains its runtime's host bindings.
func (r *Runtime) Compile(source string) (*Compiled, error) {
	s, err := r.cache.Compile(source)
	if err != nil {
		return nil, err
	}
	return &Compiled{r, s}, nil
}

// Program creates a fresh, suspendable execution.
func (c *Compiled) Program() (*Program, error) {
	return c.script.Program(c.rt.limits, c.rt.hosts, c.rt.options, c.rt.bootstrap)
}

// Execute runs the compiled script in a fresh VM.
func (c *Compiled) Execute(ctx context.Context) (Result, error) {
	return c.script.Execute(ctx, c.rt.limits, c.rt.hosts, c.rt.options, c.rt.bootstrap)
}

func (r *Runtime) Program(source string) (*Program, error) {
	c, err := r.Compile(source)
	if err != nil {
		return nil, err
	}
	return c.Program()
}

func (r *Runtime) Execute(ctx context.Context, source string) (Result, error) {
	p, err := r.Compile(source)
	if err != nil {
		return Result{}, err
	}
	return p.Execute(ctx)
}

// Resume restores a snapshot from trusted storage using the same build and host bindings.
func (r *Runtime) Resume(data []byte) (*Program, error) {
	return engine.Resume(data, r.limits, r.hosts, r.options)
}

// Session creates an isolated, sequential JavaScript session.
func (r *Runtime) Session() *Session {
	return r.SessionWith(SessionOptions{})
}

// SessionWith sets the identity, logical clock and random seed for all cells.
func (r *Runtime) SessionWith(opts SessionOptions) *Session {
	return engine.NewSession(r.limits, r.hosts, r.options, r.bootstrap, opts)
}

// RestoreSession loads trusted bytes produced by Session.Save with the same
// build, runtime options and host registrations.
func (r *Runtime) RestoreSession(data []byte) (*Session, error) {
	return engine.RestoreSession(data, r.limits, r.hosts, r.options, r.bootstrap)
}
