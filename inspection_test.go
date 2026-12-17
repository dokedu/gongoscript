package gongoscript_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"unicode/utf8"

	g "github.com/dokedu/gongoscript"
)

func inspectionValue(t *testing.T, values []g.ValuePreview, name string) g.ValuePreview {
	t.Helper()
	for _, v := range values {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("no %q in %+v", name, values)
	return g.ValuePreview{}
}

func TestInspectWithNestedWait(t *testing.T) {
	rt := g.New(g.WithExternal("approve"), g.WithLimits(g.Limits{MaxHostCalls: 7}))
	o := workflow(t, rt, `async function inner(order) {
  const total = order.price + 2;
  const decision = approve(total, "private");
  return await decision;
}
async function outer() {
  return await inner({price:40});
}
await outer()`, 1)
	info, err := restoreCell(t, rt, o.Snapshot).InspectWith(g.InspectionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(info)
	if bytes.Contains(b, []byte("private")) || info.Requests[0].ArgsJSON != "" || info.Tasks[0].Stack[0].Locals != nil {
		t.Fatalf("default disclosure: %s", b)
	}
	info, err = restoreCell(t, rt, o.Snapshot).InspectWith(g.InspectionOptions{IncludeLocals: true, IncludeArguments: true})
	if err != nil {
		t.Fatal(err)
	}
	old, err := restoreCell(t, rt, o.Snapshot).Inspect()
	if err != nil || info.Status != g.Suspended || info.Limits.MaxHostCalls != 7 || info.Calls != 1 || info.Instructions != old.Instructions || info.Allocated != old.Allocated || info.Truncated || info.TaskCount != 3 || info.RequestCount != 1 {
		t.Fatalf("%+v %v", info, err)
	}
	req := info.Requests[0]
	if req.ID != o.Requests[0].ID || req.ArgsJSON != `[42,"private"]` || req.Name != "approve" || req.Promise == 0 {
		t.Fatal(req)
	}
	wait := req.Promise
	for j, name := range []string{"inner", "outer", "<main>"} {
		task := info.Tasks[j]
		if task.Wait != wait || len(task.Stack) != 1 || task.Stack[0].Function != name || task.Stack[0].Line != []int{4, 7, 9}[j] {
			t.Fatalf("%+v", info)
		}
		wait = task.Promise
	}
	if wait != 0 || info.Location != (g.InspectionLocation{Cell: 1, Line: 4, Column: 10}) {
		t.Fatalf("%+v", info)
	}
	locals := info.Tasks[0].Stack[0].Locals
	if inspectionValue(t, locals, "total").Text != "42" || inspectionValue(t, inspectionValue(t, locals, "order").Children, "price").Text != "40" || inspectionValue(t, locals, "decision").Promise != req.Promise {
		t.Fatal(locals)
	}
}

func TestInspectWithNoEvaluation(t *testing.T) {
	rt := g.New(g.WithExternal("pause"), g.WithFunction("trap", func(context.Context, []any) (any, error) { t.Error("called host"); return nil, nil }))
	o := workflow(t, rt, `let count=0;
 const obj={get secret(){count++; trap(); throw 1},toJSON(){trap()}, toString(){trap()}};
 obj.self=obj;
 const builtin=Math;
 Math.extra=17;
 await pause();
 count + Math.extra`, 1)
	original := bytes.Clone(o.Snapshot)
	opts := g.InspectionOptions{IncludeLocals: true, MaxEntries: 64}
	info, err := restoreCell(t, rt, o.Snapshot).InspectWith(opts)
	if err != nil {
		t.Fatal(err)
	}
	locals := info.Tasks[0].Stack[0].Locals
	obj := inspectionValue(t, locals, "obj")
	if inspectionValue(t, inspectionValue(t, locals, "builtin").Children, "extra").Text != "17" {
		t.Fatal("missing builtin overlay")
	}
	if inspectionValue(t, obj.Children, "secret").Kind != "accessor" || !inspectionValue(t, obj.Children, "self").Cycle {
		t.Fatal(obj)
	}
	obj.Children[0].Kind = "changed"
	again, err := restoreCell(t, rt, o.Snapshot).InspectWith(opts)
	if err != nil || !bytes.Equal(original, o.Snapshot) || inspectionValue(t, again.Tasks[0].Stack[0].Locals, "obj").Children[0].Kind == "changed" {
		t.Fatal("inspection was not isolated", err)
	}
	done, err := restoreCell(t, rt, o.Snapshot).ResumeWith(t.Context(), []g.Resolution{{ID: o.Requests[0].ID}})
	if err != nil || done.Value != float64(17) {
		t.Fatal(done, err)
	}
	if _, err := g.New().RestoreSession(o.Snapshot); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
	original[0] ^= 1
	if _, err := rt.RestoreSession(original); !errors.Is(err, g.ErrSnapshot) {
		t.Fatal(err)
	}
}

func TestInspectWithBounds(t *testing.T) {
	rt := g.New(g.WithExternal("wait"))
	o := workflow(t, rt, `const big="😀".repeat(12000);
 const many=[1,2,3,4,5,6];
 const deep={a:{b:{c:1}}};
 wait(big); await wait(2)`, 2)
	opts := g.InspectionOptions{IncludeLocals: true, IncludeArguments: true, MaxRequests: 1, MaxEntries: 2, MaxDepth: 1, MaxStringBytes: 9}
	info, err := restoreCell(t, rt, o.Snapshot).InspectWith(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Truncated || info.RequestCount != 2 || len(info.Requests) != 1 || !info.Requests[0].Truncated || len(info.Requests[0].ArgsJSON) > 9 || !utf8.ValidString(info.Requests[0].ArgsJSON) {
		t.Fatal(info)
	}
	locals := info.Tasks[0].Stack[0].Locals
	big := inspectionValue(t, locals, "big")
	many := inspectionValue(t, locals, "many")
	deep := inspectionValue(t, locals, "deep")
	if !big.Truncated || big.Text != "😀😀" || len(many.Children) != 2 || !many.Truncated || !deep.Children[0].Truncated || len(deep.Children[0].Children) != 0 {
		t.Fatal(locals)
	}
	opts.MaxValues = 3
	info, err = restoreCell(t, rt, o.Snapshot).InspectWith(opts)
	if err != nil {
		t.Fatal(err)
	}
	frame := info.Tasks[0].Stack[0]
	if !frame.Truncated || len(frame.Locals) != 2 || len(frame.Locals[1].Children) != 1 {
		t.Fatal(frame)
	}
}

func TestInspectWithFrameLimits(t *testing.T) {
	rt := g.New(g.WithExternal("pause"))
	o := workflow(t, rt, `const captured="outside";
 async function f(x=27) {
   const y=captured;
   { const y="inside"; /*😀*/ await pause(); }
 }
 await f()`, 1)
	info, err := restoreCell(t, rt, o.Snapshot).InspectWith(g.InspectionOptions{IncludeLocals: true, MaxFrames: 1})
	if err != nil {
		t.Fatal(err)
	}
	frame := info.Tasks[0].Stack[0]
	if !info.Truncated || len(info.Tasks) != 2 || len(info.Tasks[1].Stack) != 0 || frame.Column != 31 || inspectionValue(t, frame.Locals, "x").Text != "27" || inspectionValue(t, frame.Locals, "y").Text != "inside" {
		t.Fatalf("%+v", info)
	}
	for _, v := range frame.Locals {
		if v.Name == "captured" {
			t.Fatal("included captured scope")
		}
	}
	limited, err := restoreCell(t, rt, o.Snapshot).InspectWith(g.InspectionOptions{IncludeLocals: true, MaxTasks: 1, MaxLocals: 1})
	if err != nil || !limited.Truncated || len(limited.Tasks) != 1 || len(limited.Tasks[0].Stack[0].Locals) != 1 || limited.Requests[0].ArgsJSON != "" {
		t.Fatal(limited, err)
	}
}
