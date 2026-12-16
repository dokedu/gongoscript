package gongoscript_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	g "github.com/dokedu/gongoscript"
)

func workflow(t *testing.T, rt *g.Runtime, src string, n int) g.Outcome {
	t.Helper()
	o, err := rt.StartWith(t.Context(), src, g.WorkflowOptions{RunID: "demo", UnixMilli: 100, Seed: 7})
	if err != nil || o.Status != g.Suspended || len(o.Requests) != n || len(o.Snapshot) == 0 {
		t.Fatalf("start: %s %v %v %v", o.Status, o.Requests, o.Error, err)
	}
	return o
}

func TestWorkflowCrossProcess(t *testing.T) {
	rt := g.New(g.WithExternal("tools.approve"), g.WithExternal("tools.send"))
	if path := os.Getenv("GONGO_WORKFLOW_TEST_SNAPSHOT"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		info, err := rt.Inspect(data)
		if err != nil || info.RunID != "demo" || info.Revision != 1 || info.UnixMilli != 100 || info.Requests[0].Name != "tools.approve" {
			t.Fatal(info, err)
		}
		o, err := rt.ResumeAt(t.Context(), data, 300, []g.Resolution{{ID: info.Requests[0].ID, Value: true}})
		if err != nil || o.Status != g.Suspended || o.Revision != 2 || len(o.Requests) != 1 || o.Requests[0].ID != "demo:2" || o.Requests[0].Name != "tools.send" || fmt.Sprint(o.Requests[0].Args) != "[42 300]" {
			t.Fatal(err, o.Status, o.Error, o.Requests)
		}
		if err = os.WriteFile(path, o.Snapshot, 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	o := workflow(t, rt, `const invoice={id:42}; console.log("created")
 if(!await tools.approve(invoice))return "denied"
 const response=await tools.send(invoice.id,Date.now())
 return response.status`, 1)
	path := filepath.Join(t.TempDir(), "state")
	t.Logf("approval snapshot: %d bytes; request %s %v", len(o.Snapshot), o.Requests[0].ID, o.Requests[0].Args)
	if err := os.WriteFile(path, o.Snapshot, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorkflowCrossProcess$")
	cmd.Env = append(os.Environ(), "GONGO_WORKFLOW_TEST_SNAPSHOT="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	done, err := rt.ResumeWith(t.Context(), data, []g.Resolution{{ID: "demo:2", Value: map[string]string{"status": "sent"}}})
	if err != nil || done.Status != g.Completed || done.Value != "sent" || done.Revision != 3 || len(done.Snapshot) != 0 || !slices.Equal(done.Logs, []string{"created"}) {
		t.Fatal(done.Status, done.Value, done.Logs, done.Error, err)
	}
}

func TestWorkflowParallel(t *testing.T) {
	rt := g.New(g.WithExternal("get"))
	o := workflow(t, rt, `const a=get("a"),b=get("b");return await Promise.all([a,b])`, 2)
	partial, err := rt.ResumeWith(t.Context(), o.Snapshot, []g.Resolution{{ID: "demo:2", Value: 22}})
	if err != nil || partial.Status != g.Suspended || !reflect.DeepEqual(partial.Requests, o.Requests[:1]) {
		t.Fatal(partial.Status, partial.Requests, err)
	}
	done, err := rt.ResumeWith(t.Context(), partial.Snapshot, []g.Resolution{{ID: "demo:1", Value: 11}})
	if err != nil || done.Status != g.Completed || fmt.Sprint(done.Value) != "[11 22]" {
		t.Fatal(done.Status, done.Value, done.Error, err)
	}
	if _, err := rt.ResumeWith(t.Context(), partial.Snapshot, []g.Resolution{{ID: "demo:2"}}); !errors.Is(err, g.ErrResolution) {
		t.Fatal(err)
	}
}

func TestWorkflowRace(t *testing.T) {
	rt := g.New(g.WithExternal("get"))
	o := workflow(t, rt, `return await Promise.race([get(1),get(2)])`, 2)
	batch := []g.Resolution{{ID: "demo:2", Value: 22}, {ID: "demo:1", Value: 11}}
	for _, n := range []int{1, 2} {
		done, err := rt.ResumeWith(t.Context(), o.Snapshot, batch[:n])
		if err != nil || done.Status != g.Completed || done.Value != float64(22) || !slices.Equal(done.Cancelled, []string{"demo:1"}[:2-n]) {
			t.Fatal(done.Status, done.Value, done.Cancelled, done.Error, err)
		}
	}
}

func TestWorkflowReject(t *testing.T) {
	rt := g.New(g.WithExternal("get"))
	for _, caught := range []bool{false, true} {
		src := `return await get()`
		if caught {
			src = `try{await get()}catch(e){return e.name+":"+e.message}`
		}
		o := workflow(t, rt, src, 1)
		r, err := rt.ResumeWith(t.Context(), o.Snapshot, []g.Resolution{{ID: "demo:1", Error: &g.Failure{Kind: "Denied", Message: "no"}}})
		if err != nil || caught && (r.Status != g.Completed || r.Value != "Denied:no") || !caught && (r.Status != g.Failed || r.Error == nil || r.Error.Message != "no") {
			t.Fatal(err, r.Status, r.Value, r.Error)
		}
	}
}

func TestWorkflowReplay(t *testing.T) {
	rt := g.New(g.WithExternal("ask"), g.WithFunction("double", func(_ context.Context, a []any) (any, error) { return a[0].(float64) * 2, nil }))
	src := `const x=Math.random();const data=await ask(new Date().getTime(),x,double(5));return [Date.now(),x,Math.random(),Object.keys(data)]`
	o := workflow(t, rt, src, 1)
	again := workflow(t, rt, src, 1)
	if !reflect.DeepEqual(o.Requests, again.Requests) || fmt.Sprint(o.Requests[0].Args[2]) != "10" {
		t.Fatal(o.Requests, again.Requests)
	}
	var want any
	for _, data := range [][]byte{o.Snapshot, again.Snapshot, o.Snapshot} {
		done, err := rt.ResumeAt(t.Context(), data, 999, []g.Resolution{{ID: o.Requests[0].ID, Value: map[string]int{"b": 2, "a": 1}}})
		if err != nil || done.Status != g.Completed {
			t.Fatal(done.Status, done.Error, err)
		}
		v := done.Value.([]any)
		if want == nil {
			want = v
		}
		if !reflect.DeepEqual(v, want) || v[0] != float64(999) || v[1] != o.Requests[0].Args[1] || v[1] == v[2] || fmt.Sprint(v[3]) != "[a b]" {
			t.Fatal(v, want)
		}
	}
}

func TestWorkflowValidation(t *testing.T) {
	rt := g.New(g.WithExternal("get"))
	o := workflow(t, rt, `return await Promise.all([get(1),get(2)])`, 2)
	for _, batch := range [][]g.Resolution{nil, {{ID: "unknown"}}, {{ID: "demo:1"}, {ID: "demo:1"}}, {{ID: "demo:1", Value: math.NaN()}}, {{ID: "demo:1", Value: true, Error: &g.Failure{Message: "invalid"}}}} {
		if _, err := rt.ResumeWith(t.Context(), o.Snapshot, batch); !errors.Is(err, g.ErrResolution) {
			t.Fatalf("%+v: %v", batch, err)
		}
	}
	if _, err := rt.ResumeAt(t.Context(), o.Snapshot, 90, []g.Resolution{{ID: "demo:1"}}); !errors.Is(err, g.ErrClock) {
		t.Fatal(err)
	}
	if _, err := rt.Resume(o.Snapshot); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
	if _, err := rt.Execute(t.Context(), `await get()`); !errors.Is(err, g.ErrExternal) {
		t.Fatal(err)
	}
	other := g.New(g.WithHost("get", g.Host{Async: true, Fn: func(context.Context, []any) (any, error) { t.Fatal("unexpected callback"); return nil, nil }}))
	if _, err := other.Inspect(o.Snapshot); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
	o.Snapshot[len(o.Snapshot)/2] ^= 1
	if _, err := rt.Inspect(o.Snapshot); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
}

func TestWorkflowLimits(t *testing.T) {
	rt := g.New(g.WithExternal("step"), g.WithLimits(g.Limits{MaxHostCalls: 1}))
	o := workflow(t, rt, `await step();await step()`, 1)
	if _, err := rt.ResumeWith(t.Context(), o.Snapshot, []g.Resolution{{ID: "demo:1"}}); !errors.Is(err, g.ErrHostLimit) {
		t.Fatal(err)
	}
	for _, src := range []string{`return crypto.randomUUID()`, `return crypto.getRandomValues(new Uint8Array(1))`, `return await new Promise(()=>{})`} {
		o, err := rt.Start(t.Context(), src)
		if err != nil || o.Status != g.Failed {
			t.Fatal(src, err, o.Status, o.Error)
		}
	}
}

func TestWorkflowSnapshotIsolation(t *testing.T) {
	rt := g.New(g.WithStandardGlobals(), g.WithExternal("step"))
	o := workflow(t, rt, `Array.prototype.bonus=4
 const x={n:1}, y=x
 const inc=()=>++x.n
 const n=await step(inc())
 console.log("resumed",n)
 const z=await step(inc())
 return [y.n, [].bonus, n, z]`, 1)
	for _, n := range []int{4, 5} {
		r, err := rt.ResumeWith(t.Context(), o.Snapshot, []g.Resolution{{ID: "demo:1", Value: n}})
		if err != nil || r.Status != g.Suspended || fmt.Sprint(r.Requests[0].Args) != "[3]" {
			t.Fatal(r.Status, r.Error, err)
		}
		done, err := rt.ResumeWith(t.Context(), r.Snapshot, []g.Resolution{{ID: "demo:2", Value: 9}})
		if err != nil || done.Status != g.Completed || fmt.Sprint(done.Value) != fmt.Sprintf("[3 4 %d 9]", n) {
			t.Fatal(done.Status, done.Value, done.Error, err)
		}
	}
	clean, err := rt.Start(t.Context(), `return typeof [].bonus`)
	if err != nil || clean.Value != "undefined" {
		t.Fatal(clean.Value, err)
	}
}

func TestWorkflowConcurrentBranches(t *testing.T) {
	rt := g.New(g.WithExternal("step"))
	o := workflow(t, rt, `const r=await step(); return r+1`, 1)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			r, err := rt.ResumeWith(t.Context(), o.Snapshot, []g.Resolution{{ID: "demo:1", Value: i}})
			if err != nil || r.Value != float64(i+1) {
				t.Errorf("branch %d: %v %v", i, r.Value, err)
			}
		})
	}
	wg.Wait()
}

func BenchmarkWorkflow(b *testing.B) {
	rt := g.New(g.WithExternal("approve"))
	const source = `return await approve({id:42})`
	start, err := rt.Start(b.Context(), source)
	if err != nil || start.Status != g.Suspended {
		b.Fatal(start.Status, err)
	}
	batch := []g.Resolution{{ID: start.Requests[0].ID, Value: true}}
	b.Run("suspend", func(b *testing.B) {
		for b.Loop() {
			o, err := rt.Start(b.Context(), source)
			if err != nil || o.Status != g.Suspended {
				b.Fatal(o.Status, err)
			}
		}
		b.ReportMetric(float64(len(start.Snapshot)), "snapshot-B")
	})
	b.Run("resume", func(b *testing.B) {
		for b.Loop() {
			o, err := rt.ResumeWith(b.Context(), start.Snapshot, batch)
			if err != nil || o.Value != true {
				b.Fatal(o.Status, err)
			}
		}
	})
}
