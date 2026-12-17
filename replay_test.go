package gongoscript_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"

	g "github.com/dokedu/gongoscript"
)

func recordReplay(t *testing.T, rt *g.Runtime, src string) *g.Recorder {
	t.Helper()
	rec, err := rt.Record(t.Context(), src, g.SessionOptions{RunID: "test:run", Seed: math.MaxUint64, UnixMilli: 100})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestReplayOrderedRoundTrip(t *testing.T) {
	rt := g.New(g.WithExternalNamespace("tools"))
	rec := recordReplay(t, rt, `console.log("start");const x=await Promise.race([tools.get(Date.now(),Math.random()),tools.get(2)]);return [x,Date.now()]`)
	first := rec.Outcome()
	if len(first.Requests) != 2 || first.Requests[0].Args[0] != float64(100) {
		t.Fatal(first.Requests, first.Error)
	}
	value := map[string]any{"items": []int{42}}
	batch := []g.Resolution{{ID: first.Requests[1].ID, Value: value}, {ID: first.Requests[0].ID, Value: false}}
	rec.Save()[0] ^= 1
	first.Requests[0].Path[0] = "changed"
	done, err := rec.ResumeAt(t.Context(), 200, batch)
	if err != nil || !reflect.DeepEqual(done.Value, []any{map[string]any{"items": []any{float64(42)}}, float64(200)}) {
		t.Fatal(done.Value, err)
	}
	value["items"].([]int)[0] = 99
	batch[0].ID = "changed"
	done.Value.([]any)[0] = nil
	h := rec.History()
	h.Steps[0].Outcome.Requests[0].Args[0] = nil
	h.Steps[1].Batch[0].Value.(map[string]any)["items"] = nil
	data, err := json.Marshal(rec.History())
	if err != nil {
		t.Fatal(err)
	}
	var saved g.History
	if err = json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Options.Seed != math.MaxUint64 {
		t.Fatal("invalid serialized history")
	}
	replayed, err := rt.Replay(t.Context(), saved)
	if err != nil || !reflect.DeepEqual(replayed.History(), rec.History()) {
		t.Fatal(err)
	}
	saved.Steps[1].Batch[0].Value = nil
	if !reflect.DeepEqual(replayed.History(), rec.History()) {
		t.Fatal("replay retained input")
	}
	for _, edit := range []func([]g.ReplayStep){
		func(s []g.ReplayStep) { s[0].Outcome.Requests[0].Path[0] = "send" },
		func(s []g.ReplayStep) { s[0].Outcome.Logs[0] = "tampered" },
		func(s []g.ReplayStep) { slices.Reverse(s[1].Batch) },
		func(s []g.ReplayStep) { s[1].UnixMilli++ },
		func(s []g.ReplayStep) { s[1].Batch[0].ID = "unknown" },
	} {
		h := rec.History()
		edit(h.Steps)
		if _, err := rt.Replay(t.Context(), h); !errors.Is(err, g.ErrDiverged) {
			t.Fatal(err)
		}
	}
}

func TestReplayBranch(t *testing.T) {
	rt := g.New(g.WithExternalNamespace("tools"))
	rec := recordReplay(t, rt, `const id=await tools.load(); if(await tools.approve(id))return await tools.send(id);return "denied"`)
	ctx := t.Context()
	next, err := rec.ResumeAt(ctx, 120, []g.Resolution{{ID: "test:run:1", Value: "test:run:1"}})
	if err != nil || next.Status != g.Suspended {
		t.Fatal(err, next.Error)
	}
	rec.Save()[0] ^= 1
	done, err := rec.ResumeAt(ctx, 150, []g.Resolution{{ID: "test:run:2", Value: false}})
	if err != nil || done.Value != "denied" {
		t.Fatal(done.Value, err)
	}
	h := rec.History()
	fork, err := rt.Branch(ctx, h, 2, "alt")
	if err != nil {
		t.Fatal(err)
	}
	req := fork.Outcome().Requests[0]
	if req.ID != "alt:2" || req.Args[0] != "test:run:1" {
		t.Fatal(req)
	}
	send, err := fork.ResumeAt(ctx, 130, []g.Resolution{{ID: req.ID, Value: true}})
	if err != nil || send.Requests[0].ID != "alt:3" || send.Requests[0].Name != "tools.send" {
		t.Fatal(send.Requests, err)
	}
	if _, err := rt.Replay(ctx, fork.History()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.History(), h) {
		t.Fatal("parent history changed")
	}
	idle, err := rt.Branch(ctx, h, 3, "idle-fork")
	if err != nil {
		t.Fatal(err)
	}
	extra, err := idle.Eval(ctx, "id")
	if err != nil || extra.Value != "test:run:1" {
		t.Fatal(extra, err)
	}
	for _, n := range []uint64{0, 4} {
		if _, err := rt.Branch(ctx, h, n, "other"); !errors.Is(err, g.ErrReplay) {
			t.Fatal(err)
		}
	}
	if _, err := rt.Branch(ctx, h, 1, h.Options.RunID); !errors.Is(err, g.ErrReplay) {
		t.Fatal(err)
	}
}

func TestReplayErrors(t *testing.T) {
	rt := g.New(g.WithExternal("ask"))
	ctx := t.Context()
	if _, err := rt.Record(ctx, "return 1", g.SessionOptions{}); !errors.Is(err, g.ErrReplay) {
		t.Fatal(err)
	}
	rec := recordReplay(t, rt, "return await ask()")
	start := rec.History()
	id := rec.Outcome().Requests[0].ID
	if _, err := rec.ResumeAt(ctx, 99, []g.Resolution{{ID: id}}); !errors.Is(err, g.ErrClock) {
		t.Fatal(err)
	}
	if _, err := rec.ResumeAt(ctx, 100, []g.Resolution{{ID: id, Value: math.NaN()}}); !errors.Is(err, g.ErrResolution) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(start, rec.History()) {
		t.Fatal("failed transition was committed")
	}
	failure := &g.Failure{Kind: "Denied", Message: "no"}
	out, err := rec.ResumeAt(ctx, 101, []g.Resolution{{ID: id, Error: failure}})
	if err != nil || out.Status != g.Failed {
		t.Fatal(out.Status, err)
	}
	failure.Message = "changed"
	out.Error.Message = "changed"
	replayed, err := rt.Replay(ctx, rec.History())
	if err != nil || replayed.Outcome().Error.Message != "no" {
		t.Fatal(err)
	}
	if _, err := rec.ResumeAt(ctx, 102, nil); !errors.Is(err, g.ErrNotSuspended) {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := rt.Replay(cancelled, start); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestReplayCancellation(t *testing.T) {
	rt := g.New(g.WithExternal("get"))
	rec := recordReplay(t, rt, "return await Promise.race([get(1), get(2)])")
	restored, err := rt.Replay(t.Context(), rec.History())
	if err != nil {
		t.Fatal(err)
	}
	done, err := restored.ResumeAt(t.Context(), 100, []g.Resolution{{ID: "test:run:2", Value: true}})
	if err != nil || !slices.Equal(done.Cancelled, []string{"test:run:1"}) {
		t.Fatal(done.Cancelled, err)
	}
	h := restored.History()
	h.Steps[1].Outcome.Cancelled = nil
	if _, err := rt.Replay(t.Context(), h); !errors.Is(err, g.ErrDiverged) {
		t.Fatal(err)
	}
}

func TestReplayRejectsCallbacks(t *testing.T) {
	h := recordReplay(t, g.New(g.WithExternalNamespace("tools")), `Object.keys(tools);return await tools.ask()`).History()
	fn := func(context.Context, []any) (any, error) { t.Fatal("live callback"); return nil, nil }
	resolve := func([]string) (g.Host, error) { t.Fatal("live resolver"); return g.Host{}, nil }
	keys := func([]string) []string { t.Fatal("live keys"); return nil }
	for _, opt := range []g.Option{
		g.WithFunction("unused", fn),
		g.WithNamespace("tools", g.Namespace{Resolve: resolve}),
		g.WithHost("tools", g.Host{External: true, Async: true, Fn: fn}),
		g.WithHost("tools", g.Host{External: true, Async: true, Namespace: &g.Namespace{Keys: keys}}),
		g.WithHost("tools", g.Host{External: true, Async: true, Namespace: &g.Namespace{Resolve: resolve}}),
	} {
		rt := g.New(opt)
		if _, err := rt.Replay(t.Context(), h); !errors.Is(err, g.ErrReplay) {
			t.Fatal(err)
		}
	}
}

func TestReplayAcrossCells(t *testing.T) {
	ctx := t.Context()
	rt := g.New(g.WithExternal("ask"))
	rec := recordReplay(t, rt, `const x=await ask(1)`)
	if _, err := rec.ResumeAt(ctx, 110, []g.Resolution{{ID: "test:run:1", Value: 21}}); err != nil {
		t.Fatal(err)
	}
	wait, err := rec.Eval(ctx, `const y=await ask(x); x+y`)
	if err != nil || wait.Status != g.Suspended || wait.Requests[0].ID != "test:run:2" {
		t.Fatal(wait, err)
	}
	fork, err := rt.Branch(ctx, rec.History(), 3, "fork")
	if err != nil {
		t.Fatal(err)
	}
	done, err := fork.ResumeAt(ctx, 120, []g.Resolution{{ID: "fork:2", Value: 21}})
	if err != nil || done.Value != 42. {
		t.Fatal(done, err)
	}
	replayed, err := rt.Replay(ctx, fork.History())
	if err != nil {
		t.Fatal(err)
	}
	last, err := replayed.Eval(ctx, "x*y")
	if err != nil || last.Value != 441. || last.Revision != 5 {
		t.Fatal(last, err)
	}
}
