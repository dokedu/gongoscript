package gongoscript_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	g "github.com/dokedu/gongoscript"
)

// The orchestrator is the only component allowed to dispatch effects.
// Inspection, replay and what-if branches must stay on the VM side.
func TestWorkflowEffectBoundary(t *testing.T) {
	ctx := t.Context()
	var dispatched []string
	authorize := func(next g.Handler) g.Handler {
		return func(ctx context.Context, c g.Call) (any, error) {
			if c.Root != "tools" || !slices.Equal(c.Path, []string{"invoice", "approve"}) {
				return nil, errors.New("denied")
			}
			return next(ctx, c)
		}
	}
	handle := g.NewRequestHandler(func(_ context.Context, c g.Call) (any, error) {
		dispatched = append(dispatched, c.ID)
		return true, nil
	}, authorize)
	rt := g.New(g.WithExternalNamespace("tools"))
	run, err := rt.Record(ctx, `const approve=tools.invoice.approve
 if(!await approve(42)) return "declined"
 try {await tools["invoice.approve"](42)} catch(e){return e.message}`,
		g.SessionOptions{RunID: "original"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		out := run.Outcome()
		if out.Status != g.Suspended || len(out.Requests) != 1 {
			t.Fatal(out.Status, out.Error)
		}
		view, err := restoreCell(t, rt, run.Save()).InspectWith(g.InspectionOptions{})
		if err != nil || len(view.Requests) != 1 || view.Requests[0].ArgsJSON != "" || view.Requests[0].ID != out.Requests[0].ID {
			t.Fatal(view, err)
		}
		req := out.Requests[0]
		val, dispatchErr := handle(ctx, req)
		res := g.Resolution{ID: req.ID, Value: val}
		if dispatchErr != nil {
			res.Error = &g.Failure{Kind: "Denied", Message: dispatchErr.Error()}
		}
		if _, err := run.ResumeAt(ctx, int64(i), []g.Resolution{res}); err != nil {
			t.Fatal(err)
		}
	}
	history := run.History()
	verified, err := rt.Replay(ctx, history)
	if err != nil {
		t.Fatal(err)
	}
	if got := verified.Outcome(); got.Status != g.Completed || got.Value != "denied" {
		t.Fatal(got.Status, got.Value)
	}
	fork, err := rt.Branch(ctx, history, 1, "alternative")
	if err != nil {
		t.Fatal(err)
	}
	req := fork.Outcome().Requests[0]
	done, err := fork.ResumeAt(ctx, 1, []g.Resolution{{ID: req.ID, Value: false}})
	if err != nil || done.Value != "declined" || !slices.Equal(dispatched, []string{"original:1"}) {
		t.Fatal(done.Value, err, dispatched)
	}
}
