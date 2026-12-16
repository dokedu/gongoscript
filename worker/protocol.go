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

type request struct {
	Preview   *g.InspectionOptions `json:"preview,omitzero"`
	Op        string               `json:"op"`
	Source    *string              `json:"source,omitzero"`
	Options   *g.WorkflowOptions   `json:"options,omitzero"`
	Snapshot  []byte               `json:"snapshot,omitzero"`
	Batch     []g.Resolution       `json:"batch,omitzero"`
	UnixMilli *int64               `json:"unixMilli,omitzero"`
}

type response struct {
	Inspection *g.Inspection `json:"inspection,omitzero"`
	Result     *g.Result     `json:"result,omitzero"`
	Outcome    *g.Outcome    `json:"outcome,omitzero"`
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
	"external": g.ErrExternal, "suspended": g.ErrSuspended, "unsafe": g.ErrUnsafeSuspend,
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
	var out response
	var err error
	if q.Preview != nil && q.Op != "inspect" {
		return failure(ErrProtocol)
	}
	switch {
	case q.Op == "execute" && q.Source != nil && q.Snapshot == nil && q.Options == nil && q.Batch == nil && q.UnixMilli == nil:
		var result g.Result
		result, err = r.Execute(ctx, *q.Source)
		out.Result = &result
	case q.Op == "start" && q.Source != nil && q.Snapshot == nil && q.Batch == nil && q.UnixMilli == nil:
		var opts g.WorkflowOptions
		if q.Options != nil {
			opts = *q.Options
		}
		var o g.Outcome
		o, err = r.StartWith(ctx, *q.Source, opts)
		out.Outcome = &o
	case q.Op == "resume" && q.Source == nil && q.Options == nil && q.Snapshot != nil:
		var o g.Outcome
		if q.UnixMilli != nil {
			o, err = r.ResumeAt(ctx, q.Snapshot, *q.UnixMilli, q.Batch)
		} else {
			o, err = r.ResumeWith(ctx, q.Snapshot, q.Batch)
		}
		out.Outcome = &o
	case q.Op == "inspect" && q.Source == nil && q.Snapshot != nil && q.Options == nil && q.Batch == nil && q.UnixMilli == nil:
		if q.Preview != nil {
			var inspection g.Inspection
			inspection, err = r.InspectWith(q.Snapshot, *q.Preview)
			out.Inspection = &inspection
			break
		}
		var info g.StateInfo
		info, err = r.Inspect(q.Snapshot)
		out.State = &info
	default:
		return failure(ErrProtocol)
	}
	if err != nil {
		return failure(err)
	}
	return out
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
