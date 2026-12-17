package worker

import (
	"bytes"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"time"

	g "github.com/dokedu/gongoscript"
)

// Client starts one worker per call. Path must be absolute. Args may supply
// a trusted launcher prefix; worker flags follow it. Do not mutate the
// configuration while calls are in progress.
type Client struct {
	Path    string
	Args    []string
	Policy  Policy
	Options g.SessionOptions // initial identity, time and seed; ignored on restore
	Timeout time.Duration    // wall time per child, default five seconds
}

func (c Client) Execute(ctx context.Context, source string) (g.Result, error) {
	var result g.Result
	err := c.call(ctx, request{Op: "execute", Source: &source}, &result)
	return result, err
}

// Eval starts a session when snapshot is nil, or evaluates the next cell
// of an idle session. The returned snapshot belongs to the new revision.
func (c Client) Eval(ctx context.Context, snapshot []byte, source string) (Step, error) {
	q := request{Op: "eval", Snapshot: snapshot, Source: &source}
	if snapshot == nil {
		q.Options = &c.Options
	}
	var step Step
	err := c.call(ctx, q, &step)
	return step, err
}

// ResumeWith applies an ordered batch to a trusted snapshot.
func (c Client) ResumeWith(ctx context.Context, snapshot []byte, batch []g.Resolution) (Step, error) {
	return c.resume(ctx, snapshot, batch, nil)
}

// ResumeAt advances a trusted session's clock before applying the batch.
func (c Client) ResumeAt(ctx context.Context, snapshot []byte, unixMilli int64, batch []g.Resolution) (Step, error) {
	return c.resume(ctx, snapshot, batch, &unixMilli)
}

func (c Client) resume(ctx context.Context, snapshot []byte, batch []g.Resolution, now *int64) (Step, error) {
	var o Step
	err := c.call(ctx, request{Op: "resume", Snapshot: snapshot, Batch: batch, UnixMilli: now}, &o)
	return o, err
}

// Inspect reads a trusted snapshot in a fresh worker.
func (c Client) Inspect(ctx context.Context, snapshot []byte) (g.StateInfo, error) {
	var info g.StateInfo
	err := c.call(ctx, request{Op: "inspect", Snapshot: snapshot}, &info)
	return info, err
}

// InspectWith previews a trusted workflow in a fresh worker. Locals and
// request arguments are omitted unless explicitly requested.
func (c Client) InspectWith(ctx context.Context, snapshot []byte, opts g.InspectionOptions) (g.Inspection, error) {
	var view g.Inspection
	err := c.call(ctx, request{Op: "inspect", Snapshot: snapshot, Preview: &opts}, &view)
	return view, err
}

func (c Client) call(ctx context.Context, q request, dst any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(c.Path) {
		return errors.New("worker path must be absolute")
	}
	if len(q.Snapshot) > MaxFrameBytes || q.Source != nil && len(*q.Source) > MaxFrameBytes {
		return ErrTooLarge
	}
	data, err := encode(q)
	if err != nil {
		return err
	}
	policy, err := json.Marshal(c.Policy, jsonv1.FormatDurationAsNano(true))
	if err != nil {
		return err
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append(c.Args[:len(c.Args):len(c.Args)], "-policy", string(policy), "-timeout", timeout.String())
	cmd := exec.CommandContext(ctx, c.Path, args...)
	cmd.Env = []string{"GOMAXPROCS=1", "GOMEMLIMIT=128MiB", "GOTRACEBACK=none"}
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Stdin = bytes.NewReader(data)
	var stdout frame
	cmd.Stdout = &stdout
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if stdout.overflow || errors.Is(err, ErrTooLarge) {
		return ErrTooLarge
	}
	if err != nil {
		return fmt.Errorf("run worker: %w", err)
	}
	var reply response
	if json.Unmarshal(stdout.buf.Bytes(), &reply, json.RejectUnknownMembers(true), jsonv1.FormatDurationAsNano(true)) != nil {
		return ErrProtocol
	}
	count := 0
	for _, present := range []bool{reply.Error != nil, reply.Result != nil, reply.Outcome != nil, reply.State != nil, reply.Inspection != nil} {
		if present {
			count++
		}
	}
	if count != 1 {
		return ErrProtocol
	}
	if reply.Error != nil {
		return reply.Error
	}
	switch d := dst.(type) {
	case *g.Result:
		if reply.Result == nil {
			return ErrProtocol
		}
		*d = *reply.Result
	case *Step:
		if reply.Outcome == nil {
			return ErrProtocol
		}
		*d = *reply.Outcome
	case *g.Inspection:
		if reply.Inspection == nil {
			return ErrProtocol
		}
		*d = *reply.Inspection
	case *g.StateInfo:
		if reply.State == nil {
			return ErrProtocol
		}
		*d = *reply.State
	}
	return nil
}
