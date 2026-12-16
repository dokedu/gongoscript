package gongoscript

import (
	"context"

	"github.com/dokedu/gongoscript/internal/engine"
)

type (
	Status          = engine.Status
	Outcome         = engine.Outcome
	WorkflowOptions = engine.WorkflowOptions
	Request         = engine.Request
	Resolution      = engine.Resolution
	StateInfo       = engine.StateInfo
)

const (
	Completed = engine.Completed
	Suspended = engine.Suspended
	Failed    = engine.Failed
)

var (
	ErrExternal   = engine.ErrExternal
	ErrResolution = engine.ErrResolution
	ErrClock      = engine.ErrClock
)

// WithExternal declares a promise-returning capability. Only the application
// can fulfill it, by passing a Resolution to ResumeWith.
func WithExternal(name string) Option {
	return WithHost(name, Host{External: true, Async: true})
}

// Start runs until completion, script failure or a wait on external requests.
func (r *Runtime) Start(ctx context.Context, source string) (Outcome, error) {
	return r.StartWith(ctx, source, WorkflowOptions{})
}

// StartWith supplies a stable identity, logical clock and random seed for replay.
func (r *Runtime) StartWith(ctx context.Context, source string, opts WorkflowOptions) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	p, err := r.Program(source)
	if err != nil {
		return Outcome{}, err
	}
	return engine.Start(ctx, p, opts)
}

// ResumeWith applies an ordered batch to a trusted snapshot. Requests in a
// suspended outcome are the entire outstanding set, including earlier requests.
func (r *Runtime) ResumeWith(ctx context.Context, snapshot []byte, batch []Resolution) (Outcome, error) {
	return engine.ResumeWith(ctx, snapshot, batch, nil, r.limits, r.hosts, r.options, r.bootstrap)
}

// ResumeAt advances workflow time in milliseconds before applying the batch.
func (r *Runtime) ResumeAt(ctx context.Context, snapshot []byte, unixMilli int64, batch []Resolution) (Outcome, error) {
	return engine.ResumeWith(ctx, snapshot, batch, &unixMilli, r.limits, r.hosts, r.options, r.bootstrap)
}

// Inspect reads a trusted workflow snapshot without executing the script.
func (r *Runtime) Inspect(snapshot []byte) (StateInfo, error) {
	return engine.Inspect(snapshot, r.limits, r.hosts, r.options)
}
