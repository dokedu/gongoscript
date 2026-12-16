// Package gongoscript executes a resumable JavaScript subset with explicit host capabilities.
package gongoscript

import (
	"context"

	"github.com/dokedu/gongoscript/internal/engine"
)

type (
	Limits   = engine.Limits
	Result   = engine.Result
	Snapshot = engine.Snapshot
	Program  = engine.Program
	Host     = engine.Host
	Failure  = engine.Failure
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
)

type Runtime struct {
	options engine.Options
	limits  Limits
	hosts   map[string]Host
}

type Option func(*Runtime)

func New(opts ...Option) *Runtime {
	rt := &Runtime{hosts: map[string]Host{}}
	for _, opt := range opts {
		opt(rt)
	}
	return rt
}

// WithStandardGlobals enables Psychoscript globals and circular assignment
// checks. The module loader only exposes built-ins. Function rejects dynamic code.
func WithStandardGlobals() Option { return func(r *Runtime) { r.options.StandardGlobals = true } }

// WithAwaitHostPromises resolves promises nested inside host arguments.
func WithAwaitHostPromises() Option { return func(r *Runtime) { r.options.AwaitHostPromises = true } }
func WithLimits(l Limits) Option    { return func(r *Runtime) { r.limits = l } }

// WithHost registers a capability. Dotted names create nested namespaces.
func WithHost(name string, h Host) Option { return func(r *Runtime) { r.hosts[name] = h } }
func WithFunction(name string, fn func(context.Context, []any) (any, error)) Option {
	return WithHost(name, Host{Fn: fn})
}

// CallKey is stable across retries of an idempotent host call.
func CallKey(ctx context.Context) string { return engine.CallKey(ctx) }
func (r *Runtime) Program(source string) (*Program, error) {
	return engine.NewProgram(source, r.limits, r.hosts, r.options)
}

func (r *Runtime) Execute(ctx context.Context, source string) (Result, error) {
	p, err := r.Program(source)
	if err != nil {
		return Result{}, err
	}
	return p.Run(ctx)
}

// Resume restores a snapshot from trusted storage using the same build and host bindings.
func (r *Runtime) Resume(data []byte) (*Program, error) {
	return engine.Resume(data, r.limits, r.hosts, r.options)
}
