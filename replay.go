package gongoscript

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	ErrReplay   = errors.New("invalid replay configuration or history")
	ErrDiverged = errors.New("workflow replay diverged")
)

// History is a JSON-serializable workflow recording. Treat it as trusted,
// sensitive data: it contains executable source and external tool results.
type History struct {
	Source  string
	Options WorkflowOptions
	Steps   []ReplayStep
}

// ReplayStep records one committed revision. The start has no resolutions.
// Outcome contains all observable fields, with Snapshot always nil.
type ReplayStep struct {
	UnixMilli int64
	Batch     []Resolution
	Outcome   Outcome
}

// Recorder owns a workflow's current checkpoint and verified history.
// Use it sequentially. History and Outcome return independent copies.
type Recorder struct {
	rt       *Runtime
	history  History
	snapshot []byte
}

// Record starts a workflow with an explicit RunID. Zero is a valid seed.
// Only external capabilities without Go callbacks are permitted.
func (r *Runtime) Record(ctx context.Context, source string, opts WorkflowOptions) (*Recorder, error) {
	if opts.RunID == "" || !utf8.ValidString(opts.RunID) || !utf8.ValidString(source) {
		return nil, fmt.Errorf("%w: require a nonempty run ID and valid UTF-8", ErrReplay)
	}
	// Isolate even the namespace pointers: a caller may retain and mutate
	// the Namespace passed to WithHost after recording starts.
	rt := *r
	rt.hosts = make(map[string]Host, len(r.hosts))
	for name, h := range r.hosts {
		if !h.External || h.Fn != nil || h.Namespace != nil && (h.Namespace.Resolve != nil || h.Namespace.Keys != nil) {
			return nil, fmt.Errorf("%w: %q is not a pure external capability", ErrReplay, name)
		}
		if h.Namespace != nil {
			h.Namespace = &Namespace{}
		}
		rt.hosts[name] = h
	}
	out, err := rt.StartWith(ctx, source, opts)
	if err != nil {
		return nil, err
	}
	rec := &Recorder{rt: &rt, history: History{Source: source, Options: opts}}
	if err := rec.commit(opts.UnixMilli, nil, out); err != nil {
		return nil, err
	}
	return rec, nil
}

// Normalize values before execution so the VM gets the same JSON numbers
// and object representation before and after a history round trip.
func replayCopy[T any](v T) (T, error) {
	var copy T
	b, err := json.Marshal(v)
	if err != nil {
		return copy, err
	}
	err = json.Unmarshal(b, &copy)
	return copy, err
}

func (rec *Recorder) commit(now int64, batch []Resolution, out Outcome) error {
	if out.Status == Suspended {
		info, err := rec.rt.Inspect(out.Snapshot)
		if err != nil {
			return err
		}
		if info.RunID != out.RunID || info.Revision != out.Revision || info.UnixMilli != now || !reflect.DeepEqual(info.Requests, out.Requests) {
			return fmt.Errorf("%w: inconsistent checkpoint at revision %d", ErrDiverged, out.Revision)
		}
	}
	snapshot := out.Snapshot
	out.Snapshot = nil
	saved, err := replayCopy(out)
	if err != nil {
		return fmt.Errorf("%w: outcome: %v", ErrReplay, err)
	}
	rec.history.Steps = append(rec.history.Steps, ReplayStep{UnixMilli: now, Batch: batch, Outcome: saved})
	rec.snapshot = snapshot
	return nil
}

// History returns a detached copy suitable for json.Marshal.
func (rec *Recorder) History() History {
	h, _ := replayCopy(rec.history) // Only normalized JSON values are committed.
	return h
}

func (rec *Recorder) last() Outcome {
	return rec.history.Steps[len(rec.history.Steps)-1].Outcome
}

// Outcome returns the current result, including a fresh copy of the
// resumable snapshot when suspended.
func (rec *Recorder) Outcome() Outcome {
	out, _ := replayCopy(rec.last())
	out.Snapshot = slices.Clone(rec.snapshot)
	return out
}

// ResumeAt records one ordered batch. A Go error leaves the recorder intact;
// a script failure is a committed terminal outcome.
func (rec *Recorder) ResumeAt(ctx context.Context, unixMilli int64, batch []Resolution) (Outcome, error) {
	for _, res := range batch {
		if res.Error != nil && res.Value != nil {
			return Outcome{}, ErrResolution
		}
	}
	input, err := replayCopy(batch)
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: %v", ErrResolution, err)
	}
	out, err := rec.resumeAt(ctx, unixMilli, input)
	out.Snapshot = slices.Clone(out.Snapshot)
	return out, err
}

// The batch is already detached and normalized. The recorder owns the
// returned snapshot; only copy it when returning it to a caller.
func (rec *Recorder) resumeAt(ctx context.Context, unixMilli int64, input []Resolution) (Outcome, error) {
	if rec.last().Status != Suspended {
		return Outcome{}, ErrFinished
	}
	out, err := rec.rt.ResumeAt(ctx, rec.snapshot, unixMilli, input)
	if err != nil {
		return Outcome{}, err
	}
	if err := rec.commit(unixMilli, input, out); err != nil {
		return Outcome{}, err
	}
	return out, nil
}

// Replay re-executes a history and verifies each observable outcome.
// A suspended result can be continued with Recorder.ResumeAt.
func (r *Runtime) Replay(ctx context.Context, h History) (*Recorder, error) {
	return r.replay(ctx, h, h.Options.RunID)
}

// Branch verifies the prefix through a suspended revision (start is 1)
// under a new, caller-supplied unique ID. Use the returned request IDs for
// all resolutions. No subsequent parent steps are read.
func (r *Runtime) Branch(ctx context.Context, h History, revision uint64, runID string) (*Recorder, error) {
	if revision == 0 || revision > uint64(len(h.Steps)) || runID == h.Options.RunID || h.Steps[revision-1].Outcome.Status != Suspended {
		return nil, fmt.Errorf("%w: require a suspended revision and distinct run ID", ErrReplay)
	}
	h.Steps = h.Steps[:revision]
	return r.replay(ctx, h, runID)
}

func (r *Runtime) replay(ctx context.Context, h History, runID string) (*Recorder, error) {
	if len(h.Steps) == 0 || h.Options.RunID == "" || !utf8.ValidString(h.Options.RunID) || len(h.Steps[0].Batch) != 0 || h.Steps[0].UnixMilli != h.Options.UnixMilli {
		return nil, fmt.Errorf("%w: invalid start", ErrReplay)
	}
	opts := h.Options
	opts.RunID = runID
	rec, err := r.Record(ctx, h.Source, opts)
	if err != nil {
		return nil, err
	}
	for i, step := range h.Steps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(step.Outcome.Snapshot) != 0 || step.Outcome.RunID != h.Options.RunID {
			return nil, fmt.Errorf("%w at revision %d: unexpected snapshot or identity", ErrDiverged, i+1)
		}
		step, err = replayCopy(step)
		if err != nil {
			return nil, fmt.Errorf("%w at revision %d: %v", ErrReplay, i+1, err)
		}
		if runID != h.Options.RunID {
			if err := step.rekey(runID); err != nil {
				return nil, fmt.Errorf("%w at revision %d", err, i+1)
			}
		}
		if i > 0 {
			if _, err := rec.resumeAt(ctx, step.UnixMilli, step.Batch); err != nil {
				if errors.Is(err, ErrResolution) || errors.Is(err, ErrClock) || errors.Is(err, ErrFinished) {
					return nil, fmt.Errorf("%w at revision %d: %w", ErrDiverged, i+1, err)
				}
				return nil, err
			}
		}
		if !reflect.DeepEqual(rec.last(), step.Outcome) {
			return nil, fmt.Errorf("%w at revision %d: outcome mismatch", ErrDiverged, i+1)
		}
	}
	return rec, nil
}

// Only rewrite protocol IDs. Strings in arguments and results are user data.
func (step *ReplayStep) rekey(runID string) error {
	old := step.Outcome.RunID + ":"
	replace := func(id *string) bool {
		suffix, ok := strings.CutPrefix(*id, old)
		if ok {
			*id = runID + ":" + suffix
		}
		return ok
	}
	for i := range step.Batch {
		if !replace(&step.Batch[i].ID) {
			return ErrDiverged
		}
	}
	for i := range step.Outcome.Requests {
		if !replace(&step.Outcome.Requests[i].ID) {
			return ErrDiverged
		}
	}
	for i := range step.Outcome.Cancelled {
		if !replace(&step.Outcome.Cancelled[i]) {
			return ErrDiverged
		}
	}
	step.Outcome.RunID = runID
	return nil
}
