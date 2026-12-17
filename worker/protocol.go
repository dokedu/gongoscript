// Package worker runs Gongoscript operations in fresh subprocesses.
// A subprocess is not an OS sandbox. See docs/workers.md for confinement.
package worker

import (
	"bytes"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"

	g "github.com/dokedu/gongoscript"
)

// MaxFrameBytes bounds each JSON message, including base64 expansion.
const MaxFrameBytes = 16 << 20

var (
	ErrTooLarge = errors.New("worker message exceeds size limit")
	ErrProtocol = errors.New("invalid worker message")
)

// Policy is trusted startup configuration, never part of a script request.
// ExternalNamespaces allows arbitrary paths under each registered root.
// Authorize each resulting request separately before performing any effect.
type Policy struct {
	Limits             g.Limits
	Externals          []string
	ExternalNamespaces []string
}

func (p Policy) runtime() (*g.Runtime, error) {
	opts := []g.Option{g.WithLimits(p.Limits)}
	seen := map[string]bool{}
	for _, name := range p.Externals {
		if name == "" || seen[name] {
			return nil, fmt.Errorf("invalid or duplicate external %q", name)
		}
		seen[name] = true
		opts = append(opts, g.WithExternal(name))
	}
	for _, name := range p.ExternalNamespaces {
		if name == "" || seen[name] {
			return nil, fmt.Errorf("invalid or duplicate namespace %q", name)
		}
		seen[name] = true
		opts = append(opts, g.WithExternalNamespace(name))
	}
	return g.New(opts...), nil
}

// Step carries the session state after a successful worker transition,
// including completed and failed cells. The worker keeps no state.
type Step struct {
	g.Outcome
	Snapshot []byte
}

type request struct {
	Preview   *g.InspectionOptions `json:"preview,omitzero"`
	Op        string               `json:"op"`
	Source    *string              `json:"source,omitzero"`
	Options   *g.SessionOptions    `json:"options,omitzero"`
	Snapshot  []byte               `json:"snapshot,omitzero"`
	Batch     []g.Resolution       `json:"batch,omitzero"`
	UnixMilli *int64               `json:"unixMilli,omitzero"`
}

type response struct {
	Inspection *g.Inspection `json:"inspection,omitzero"`
	Result     *g.Result     `json:"result,omitzero"`
	Outcome    *Step         `json:"outcome,omitzero"`
	State      *g.StateInfo  `json:"state,omitzero"`
	Error      *remoteError  `json:"error,omitzero"`
}

type remoteError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Kind    string `json:"kind,omitzero"`
}

var causes = map[string]error{
	"protocol": ErrProtocol, "size": ErrTooLarge,
	"deadline": context.DeadlineExceeded, "cancelled": context.Canceled,
	"instructions": g.ErrInstructionLimit, "heap": g.ErrHeapLimit,
	"depth": g.ErrDepthLimit, "hosts": g.ErrHostLimit,
	"snapshot": g.ErrSnapshot, "resolution": g.ErrResolution, "clock": g.ErrClock,
	"idle": g.ErrNotSuspended, "external": g.ErrExternal, "suspended": g.ErrSuspended,
}

func failure(err error) response {
	e := &remoteError{Code: "runtime", Message: err.Error()}
	var f *g.Failure
	if errors.As(err, &f) {
		e.Code, e.Kind = "script", f.Kind
	} else {
		for code, cause := range causes {
			if errors.Is(err, cause) {
				e.Code = code
				break
			}
		}
	}
	return response{Error: e}
}

func (e *remoteError) Error() string { return e.Message }
func (e *remoteError) Unwrap() error {
	if e.Code == "script" {
		return &g.Failure{Kind: e.Kind, Message: e.Message}
	}
	return causes[e.Code]
}

func (q request) run(ctx context.Context, r *g.Runtime) response {
	if q.Preview != nil && q.Op != "inspect" {
		return failure(ErrProtocol)
	}
	if q.Options != nil && (q.Op != "eval" || q.Snapshot != nil) {
		return failure(ErrProtocol)
	}
	if q.Op != "resume" && (q.Batch != nil || q.UnixMilli != nil) {
		return failure(ErrProtocol)
	}
	if q.Op == "execute" {
		if q.Source == nil || q.Snapshot != nil {
			return failure(ErrProtocol)
		}
		result, err := r.Execute(ctx, *q.Source)
		if err != nil {
			return failure(err)
		}
		return response{Result: &result}
	}
	if q.Op != "eval" && q.Op != "resume" && q.Op != "inspect" {
		return failure(ErrProtocol)
	}
	if (q.Op == "eval") != (q.Source != nil) || q.Op != "eval" && q.Snapshot == nil {
		return failure(ErrProtocol)
	}
	var session *g.Session
	var err error
	if q.Snapshot != nil {
		session, err = r.RestoreSession(q.Snapshot)
		if err != nil {
			return failure(err)
		}
	} else if q.Options != nil {
		session = r.SessionWith(*q.Options)
	} else {
		session = r.Session()
	}
	var out g.Outcome
	switch q.Op {
	case "eval":
		out, err = session.Eval(ctx, *q.Source)
	case "resume":
		if q.UnixMilli != nil {
			out, err = session.ResumeAt(ctx, *q.UnixMilli, q.Batch)
		} else {
			out, err = session.ResumeWith(ctx, q.Batch)
		}
	case "inspect":
		if q.Preview != nil {
			view, e := session.InspectWith(*q.Preview)
			if e != nil {
				return failure(e)
			}
			return response{Inspection: &view}
		}
		info, e := session.Inspect()
		if e != nil {
			return failure(e)
		}
		return response{State: &info}
	}
	if err != nil {
		return failure(err)
	}
	data, err := session.Save()
	if err != nil {
		return failure(err)
	}
	return response{Outcome: &Step{Outcome: out, Snapshot: data}}
}

type frame struct {
	buf      bytes.Buffer
	overflow bool
}

func (b *frame) Write(p []byte) (int, error) {
	if len(p) > MaxFrameBytes-b.buf.Len() {
		b.overflow = true
		return 0, ErrTooLarge
	}
	return b.buf.Write(p)
}

func encode(v any) ([]byte, error) {
	var b frame
	if err := json.MarshalWrite(&b, v, jsonv1.FormatDurationAsNano(true)); err != nil {
		return nil, err
	}
	return b.buf.Bytes(), nil
}

// ServeOnce is the executable's entry point. Only supply trusted snapshots.
// It reads through EOF, writes one reply and returns transport errors.
func ServeOnce(ctx context.Context, in io.Reader, out io.Writer, policy Policy) error {
	data, err := io.ReadAll(io.LimitReader(in, MaxFrameBytes+1))
	if err != nil {
		return err
	}
	var q request
	var reply response
	switch {
	case len(data) > MaxFrameBytes:
		reply = failure(ErrTooLarge)
	case json.Unmarshal(data, &q, json.RejectUnknownMembers(true)) != nil:
		reply = failure(ErrProtocol)
	default:
		rt, err := policy.runtime()
		if err != nil {
			reply = failure(err)
		} else {
			reply = q.run(ctx, rt)
		}
	}
	data, err = encode(reply)
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			reply = failure(ErrTooLarge)
		} else {
			reply = failure(fmt.Errorf("result is not JSON-compatible"))
		}
		data, err = encode(reply)
		if err != nil {
			return err
		}
	}
	_, err = io.Copy(out, bytes.NewReader(data))
	return err
}
