package gongoscript

import (
	"context"
	"slices"
	"strings"
)

// Call describes one host invocation. For a static binding, Name is the
// registered name and Root and Path are empty. For a namespace, authorize
// Root and Path, never the dotted display Name. Treat metadata as read-only;
// middleware may replace Args before passing the call to the next handler.
type Call struct {
	ID                          string // CallKey(ctx) for local hosts, Request.ID for external requests.
	Name                        string
	Root                        string
	Path                        []string
	Args                        []any
	Async, Idempotent, External bool

	fn func(context.Context, []any) (any, error)
}

// Handler handles one call. It may be invoked concurrently.
type Handler func(context.Context, Call) (any, error)

// Middleware wraps a handler. Return without calling next to short-circuit.
type Middleware func(next Handler) Handler

// WithMiddleware wraps all local host functions, including those returned
// by namespace resolvers. The first middleware is outermost across options.
// External requests bypass this chain; see NewRequestHandler.
func WithMiddleware(middleware ...Middleware) Option {
	chain := slices.Clone(middleware)
	return func(r *Runtime) { r.middleware = append(r.middleware, chain...) }
}

func wrapHandler(next Handler, middleware []Middleware) Handler {
	for _, wrap := range slices.Backward(middleware) {
		next = wrap(next)
	}
	return next
}

func (r *Runtime) wrapHosts() {
	if len(r.middleware) == 0 {
		return
	}
	handle := wrapHandler(func(ctx context.Context, call Call) (any, error) {
		return call.fn(ctx, call.Args)
	}, r.middleware)
	for name, h := range r.hosts {
		if h.External {
			continue
		}
		if h.Namespace == nil {
			r.hosts[name] = wrapHost(h, handle, Call{Name: name})
			continue
		}
		ns := *h.Namespace
		resolve := ns.Resolve
		if resolve == nil {
			continue
		}
		ns.Resolve = func(path []string) (Host, error) {
			host, err := resolve(slices.Clone(path))
			if err != nil {
				return Host{}, err
			}
			call := Call{Name: name + "." + strings.Join(path, "."), Root: name, Path: path}
			return wrapHost(host, handle, call), nil
		}
		h.Namespace = &ns
		r.hosts[name] = h
	}
}

func wrapHost(h Host, handle Handler, metadata Call) Host {
	if h.Fn == nil {
		return h // Preserve engine validation of invalid registrations.
	}
	metadata.fn, metadata.Async, metadata.Idempotent = h.Fn, h.Async, h.Idempotent
	h.Fn = func(ctx context.Context, args []any) (any, error) {
		call := metadata
		call.ID, call.Args = CallKey(ctx), args
		return handle(ctx, call)
	}
	return h
}

// NewRequestHandler builds a separate chain for the trusted application to
// invoke explicitly on outstanding workflow requests. It neither runs the
// interpreter nor submits a Resolution. Use Call.ID for deduplication.
func NewRequestHandler(next Handler, middleware ...Middleware) func(context.Context, Request) (any, error) {
	handle := wrapHandler(next, middleware)
	return func(ctx context.Context, req Request) (any, error) {
		return handle(ctx, Call{
			ID: req.ID, Name: req.Name, Root: req.Root, Path: slices.Clone(req.Path),
			Args: cloneRequestValue(req.Args).([]any), Async: true, External: true,
		})
	}
}

// Requests contain JSON data. Isolate in-place edits from subsequent attempts.
func cloneRequestValue(value any) any {
	switch v := value.(type) {
	case []any:
		out := slices.Clone(v)
		for i, item := range v {
			out[i] = cloneRequestValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = cloneRequestValue(item)
		}
		return out
	default:
		return value
	}
}
