package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	g "github.com/dokedu/gongoscript"
)

//go:embed harness.js
var harness string
var prelude = strings.ReplaceAll(harness, "\n", " ") + "\n"

type outcome struct {
	File       string
	Groups     map[string]string
	Negative   string `json:",omitempty"`
	Async      bool   `json:",omitempty"`
	Status     string
	Diagnostic string `json:",omitempty"`
}

func newRuntime() *g.Runtime {
	return g.New(g.WithStandardGlobals(), g.WithLimits(g.Limits{Timeout: 5 * time.Second, MaxInstructions: 150_000_000, MaxHeapBytes: 256 << 20, MaxCallDepth: 10_000}))
}

func runCase(rt *g.Runtime, c fixture, sources map[string]string) (o outcome) {
	o = outcome{File: c.path, Groups: c.groups, Async: slices.Contains(c.meta.flags, "async")}
	defer func() {
		if e := recover(); e != nil {
			o.Status = "panic"
			o.Diagnostic = fmt.Sprint(e)
		}
	}()
	var src strings.Builder
	src.WriteString(prelude)
	for _, file := range c.meta.includes {
		if s, ok := sources[file]; ok {
			src.WriteString(s + "\n")
		}
	}
	src.WriteString(c.source)
	if o.Async {
		src.WriteString(`
for (let i = 0; i < 100; i++) await null;
if (!$262done) throw new Error("$DONE was never called");
if ($262error !== undefined) throw new Error("$DONE: " + String($262error));`)
	}
	src.WriteString("\nvoid 0")
	script, err := rt.Compile(src.String())
	var failure *g.Failure
	if err != nil {
		o.Status = "compile"
		if strings.HasPrefix(err.Error(), "line ") || errors.As(err, &failure) && failure.Kind == "ParseError" {
			o.Status = "parse"
		}
	} else {
		_, err = script.Execute(context.Background())
		var internal runtime.Error
		switch {
		case err == nil:
			o.Status = "pass"
		case errors.As(err, &internal):
			o.Status = "internal"
		case errors.As(err, &failure):
			o.Status = failure.Kind
			if strings.HasPrefix(err.Error(), "assert:") {
				o.Status = "assert"
			}
			if strings.HasPrefix(err.Error(), "$DONE") {
				o.Status = "async"
			}
		case errors.Is(err, g.ErrHeapLimit), errors.Is(err, g.ErrInstructionLimit), errors.Is(err, g.ErrDepthLimit), errors.Is(err, context.DeadlineExceeded):
			o.Status = "limit"
		default:
			o.Status = "internal"
		}
	}
	if err != nil {
		o.Diagnostic = err.Error()
	}
	if c.meta.phase != "" {
		o.Negative = c.meta.phase + " " + c.meta.expected
		// Match run.ts's loose negatives, retaining the actual failure for audit.
		switch {
		case err == nil:
			o.Status = "unexpected completion"
			o.Diagnostic = "expected " + o.Negative
		case o.Status == "parse" || c.meta.phase == "runtime" && failure != nil && o.Status != "async":
			o.Diagnostic = o.Status + ": " + o.Diagnostic
			o.Status = "pass"
		}
	}
	return o
}
