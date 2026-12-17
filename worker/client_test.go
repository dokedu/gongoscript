package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
	"github.com/dokedu/gongoscript/worker"
)

func TestWorker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", path, "../cmd/gongoscript-worker")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, data)
	}
	c := worker.Client{Path: path}
	ctx := t.Context()
	t.Run("execute", func(t *testing.T) {
		r, err := c.Execute(ctx, `console.log("hello"); return 6*7`)
		if err != nil || r.Value != float64(42) || len(r.Logs) != 1 {
			t.Fatal(r, err)
		}
		_, err = c.Execute(ctx, `throw new Error("broken")`)
		var failure *g.Failure
		if !errors.As(err, &failure) || !strings.Contains(failure.Message, "broken") {
			t.Fatal(err)
		}
		limited := c
		limited.Policy.Limits.MaxInstructions = 1000
		if _, err := limited.Execute(ctx, `while(true){}`); !errors.Is(err, g.ErrInstructionLimit) {
			t.Fatal(err)
		}
	})
	t.Run("workflow", func(t *testing.T) {
		w := c
		w.Policy = worker.Policy{Externals: []string{"pause"}, ExternalNamespaces: []string{"tools"}}
		w.Options = g.SessionOptions{RunID: "demo", UnixMilli: 12}
		o, err := w.Eval(ctx, nil, `const r=await Promise.all([tools.a.b(1),tools["a.b"](2)]); return await pause(r)`)
		if err != nil || o.Status != g.Suspended || len(o.Requests) != 2 {
			t.Fatal(o.Error, err)
		}
		a, b := o.Requests[0], o.Requests[1]
		if a.Root != "tools" || b.Root != "tools" || a.Name != b.Name || !slices.Equal(a.Path, []string{"a", "b"}) || !slices.Equal(b.Path, []string{"a.b"}) {
			t.Fatal(o.Requests)
		}
		w.Policy.Limits.Timeout = time.Second
		view, err := w.InspectWith(ctx, o.Snapshot, g.InspectionOptions{MaxRequests: 1})
		if err != nil || view.RequestCount != 2 || len(view.Requests) != 1 || !view.Truncated || view.Requests[0].ArgsJSON != "" || view.Limits.Timeout != time.Second {
			t.Fatal(view, err)
		}
		info, err := w.Inspect(ctx, o.Snapshot)
		if err != nil || info.UnixMilli != 12 || info.RunID != "demo" || !reflect.DeepEqual(info.Requests, o.Requests) {
			t.Fatal(info, err)
		}
		if _, err := c.Inspect(ctx, o.Snapshot); !errors.Is(err, g.ErrSnapshot) {
			t.Fatal(err)
		}
		batch := []g.Resolution{{ID: b.ID, Value: 22}, {ID: a.ID, Value: 11}}
		if _, err := w.ResumeAt(ctx, o.Snapshot, 10, batch); !errors.Is(err, g.ErrClock) {
			t.Fatal(err)
		}
		next, err := w.ResumeAt(ctx, o.Snapshot, 15, batch)
		if err != nil || len(next.Requests) != 1 || next.Requests[0].Name != "pause" || !reflect.DeepEqual(next.Requests[0].Args, []any{[]any{float64(11), float64(22)}}) {
			t.Fatal(next.Requests, err)
		}
		if _, err := w.ResumeWith(ctx, next.Snapshot, batch); !errors.Is(err, g.ErrResolution) {
			t.Fatal(err)
		}
		id := next.Requests[0].ID
		done, err := w.ResumeWith(ctx, next.Snapshot, []g.Resolution{{ID: id, Value: "ok"}})
		if err != nil || done.Status != g.Completed || done.Value != "ok" {
			t.Fatal(done, err)
		}
		again, err := w.Eval(ctx, done.Snapshot, `const z=await tools.more(r); z+r[1]`)
		if err != nil || again.Status != g.Suspended || again.Requests[0].ID != "demo:4" || again.Revision != 4 {
			t.Fatal(again.Status, again.Error, err)
		}
		if _, err := w.Eval(ctx, again.Snapshot, "42"); !errors.Is(err, g.ErrSuspended) {
			t.Fatal(err)
		}
		final, err := w.ResumeWith(ctx, again.Snapshot, []g.Resolution{{ID: again.Requests[0].ID, Value: 20}})
		if err != nil || final.Value != float64(42) {
			t.Fatal(final.Value, err)
		}
		last, err := w.Eval(ctx, final.Snapshot, "z")
		if err != nil || last.Value != float64(20) {
			t.Fatal(last.Value, err)
		}
		failed, err := w.ResumeWith(ctx, next.Snapshot, []g.Resolution{{ID: id, Error: &g.Failure{Message: "denied"}}})
		if err != nil || failed.Status != g.Failed || failed.Error == nil {
			t.Fatal(failed, err)
		}
	})
	t.Run("strict input", func(t *testing.T) {
		for _, input := range []string{
			`{"op":"execute","source":"return 1","Limits":{"MaxInstructions":9999999}}`,
			`{"op":"eval","source":"await evil()","Externals":["evil"]}`,
			`{"op":"eval","op":"execute","source":""}`,
			`{"op":"execute","source":""} {}`,
			`{"op":"inspect","source":"return 1"}`,
			`{"op":"execute","source":"return 1","preview":{}}`,
		} {
			cmd := exec.CommandContext(ctx, path)
			cmd.Stdin = strings.NewReader(input)
			out, err := cmd.Output()
			var reply struct{ Error struct{ Code string } }
			if err != nil || json.Unmarshal(out, &reply) != nil || reply.Error.Code != "protocol" {
				t.Fatalf("%s: %s %v", input, out, err)
			}
		}
	})
	t.Run("bounds", func(t *testing.T) {
		if _, err := c.Execute(ctx, strings.Repeat("\n", worker.MaxFrameBytes/2)); !errors.Is(err, worker.ErrTooLarge) {
			t.Fatal(err)
		}
		// Repeated references produce a large wire result from a small program.
		if _, err := c.Execute(ctx, `const s="x".repeat(1024*1024); return [s,s,s,s,s,s,s,s,s,s,s,s,s,s,s,s,s]`); !errors.Is(err, worker.ErrTooLarge) {
			t.Fatal(err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		slow := c
		slow.Timeout = 50 * time.Millisecond
		slow.Policy.Limits.MaxInstructions = 2_000_000_000
		if _, err := slow.Execute(ctx, `while(true){}`); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if _, err := c.Execute(ctx, `return 1`); err != nil {
			t.Fatal(err)
		}
	})
}

// Use the test binary as a child that ignores the worker's own safeguards.
func TestChildBoundary(t *testing.T) {
	if i := slices.Index(os.Args, "--worker-test"); i >= 0 {
		switch os.Args[i+1] {
		case "env":
			if os.Getenv("WORKER_TEST_SECRET") != "" {
				os.Exit(1)
			}
			os.Stdout.WriteString(`{"result":{"Value":true}}`)
		case "overflow":
			chunk := make([]byte, 64<<10)
			for n := 0; n <= worker.MaxFrameBytes; n += len(chunk) {
				os.Stdout.Write(chunk)
			}
		case "crash":
			os.Exit(3)
		}
		os.Exit(0)
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORKER_TEST_SECRET", "private")
	run := func(mode string) (g.Result, error) {
		c := worker.Client{Path: path, Args: []string{"-test.run=^TestChildBoundary$", "--", "--worker-test", mode}}
		return c.Execute(t.Context(), "")
	}
	if got, err := run("env"); err != nil || got.Value != true {
		t.Fatal(got, err)
	}
	if _, err := run("overflow"); !errors.Is(err, worker.ErrTooLarge) {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if _, err := run("crash"); !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatal(err)
	}
}
