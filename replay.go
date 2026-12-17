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
	Options SessionOptions
	Steps   []ReplayStep
}

// ReplayStep records either a new cell (Source) or an ordered resolution batch.
type ReplayStep struct {
	Source    *string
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
func (r *Runtime) Record(ctx context.Context, source string, opts SessionOptions) (*Recorder, error) {
	if opts.RunID == "" || !utf8.ValidString(opts.RunID) {
		return nil, fmt.Errorf("%w: require a nonempty UTF-8 run ID", ErrReplay)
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
	// Start with a new session. Later transitions restore the committed
	// checkpoint, so an error cannot partially change the recording.
	rec := &Recorder{rt: &rt, history: History{Options: opts}}
	if _, err := rec.Eval(ctx, source); err != nil {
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

// Eval records another cell after the previous cell has finished.
func (rec *Recorder) Eval(ctx context.Context, source string) (Outcome, error) {
	if !utf8.ValidString(source) {
		return Outcome{}, ErrReplay
	}
	now := rec.history.Options.UnixMilli
	if n := len(rec.history.Steps); n > 0 {
		now = rec.history.Steps[n-1].UnixMilli
	}
	return rec.transition(ctx, ReplayStep{Source: &source, UnixMilli: now})
}

// Save returns a private copy of the last committed session checkpoint.
func (rec *Recorder) Save() []byte { return slices.Clone(rec.snapshot) }

func (rec *Recorder) transition(ctx context.Context, step ReplayStep) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	var session *Session
	var err error
	if rec.snapshot == nil {
		session = rec.rt.SessionWith(rec.history.Options)
	} else {
		session, err = rec.rt.RestoreSession(rec.snapshot)
		if err != nil {
			return Outcome{}, err
		}
	}
	var out Outcome
	if step.Source != nil {
		out, err = session.Eval(ctx, *step.Source)
	} else {
		out, err = session.ResumeAt(ctx, step.UnixMilli, step.Batch)
	}
	if err != nil {
		return Outcome{}, err
	}
	snapshot, err := session.Save()
	if err != nil {
		return Outcome{}, err
	}
	step.Outcome, err = replayCopy(out)
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: outcome: %v", ErrReplay, err)
	}
	rec.history.Steps = append(rec.history.Steps, step)
	rec.snapshot = snapshot
	return out, nil
}

// History returns a detached copy suitable for json.Marshal.
func (rec *Recorder) History() History {
	h, _ := replayCopy(rec.history) // Only normalized JSON values are committed.
	return h
}

func (rec *Recorder) last() Outcome {
	return rec.history.Steps[len(rec.history.Steps)-1].Outcome
}

// Outcome returns a detached copy of the last transition.
func (rec *Recorder) Outcome() Outcome {
	out, _ := replayCopy(rec.last())
	return out
}

// ResumeAt records one ordered batch. A Go error leaves the recorder intact;
// a script failure ends the current cell.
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
	return rec.transition(ctx, ReplayStep{UnixMilli: unixMilli, Batch: input})
}

// Replay re-executes a history and verifies each observable outcome.
// Continue the reconstructed session with Eval or ResumeAt.
func (r *Runtime) Replay(ctx context.Context, h History) (*Recorder, error) {
	return r.replay(ctx, h, h.Options.RunID)
}

// Branch verifies the prefix through an idle or suspended revision (first is 1)
// under a new, caller-supplied unique ID. Use the returned request IDs for
// all resolutions. No subsequent parent steps are read.
func (r *Runtime) Branch(ctx context.Context, h History, revision uint64, runID string) (*Recorder, error) {
	if revision == 0 || revision > uint64(len(h.Steps)) || runID == h.Options.RunID {
		return nil, fmt.Errorf("%w: require an existing revision and distinct run ID", ErrReplay)
	}
	h.Steps = h.Steps[:revision]
	return r.replay(ctx, h, runID)
}

func (r *Runtime) replay(ctx context.Context, h History, runID string) (*Recorder, error) {
	if len(h.Steps) == 0 || h.Options.RunID == "" || !utf8.ValidString(h.Options.RunID) || h.Steps[0].Source == nil || len(h.Steps[0].Batch) != 0 || h.Steps[0].UnixMilli != h.Options.UnixMilli {
		return nil, fmt.Errorf("%w: invalid start", ErrReplay)
	}
	opts := h.Options
	opts.RunID = runID
	rec, err := r.Record(ctx, *h.Steps[0].Source, opts)
	if err != nil {
		return nil, err
	}
	for i, step := range h.Steps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if step.Outcome.RunID != h.Options.RunID {
			return nil, fmt.Errorf("%w at revision %d: unexpected identity", ErrDiverged, i+1)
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
			if step.Source != nil && (len(step.Batch) != 0 || step.UnixMilli != h.Steps[i-1].UnixMilli) {
				return nil, ErrReplay
			}
			if _, err := rec.transition(ctx, step); err != nil {
				if errors.Is(err, ErrResolution) || errors.Is(err, ErrClock) || errors.Is(err, ErrNotSuspended) || errors.Is(err, ErrSuspended) {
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
