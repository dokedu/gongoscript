package gongoscript

import "github.com/dokedu/gongoscript/internal/engine"

type (
	Status         = engine.Status
	Outcome        = engine.Outcome
	SessionOptions = engine.SessionOptions
	Request        = engine.Request
	Resolution     = engine.Resolution
	StateInfo      = engine.StateInfo
)

const (
	Idle      = engine.Idle
	Completed = engine.Completed
	Suspended = engine.Suspended
	Failed    = engine.Failed
)

var (
	ErrNotSuspended = engine.ErrNotSuspended
	ErrExternal     = engine.ErrExternal
	ErrResolution   = engine.ErrResolution
	ErrClock        = engine.ErrClock
)

// WithExternal declares a promise-returning capability. Only the application
// can fulfill it, by passing a Resolution to ResumeWith.
func WithExternal(name string) Option {
	return WithHost(name, Host{External: true, Async: true})
}
