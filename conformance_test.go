package gongoscript_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	g "github.com/dokedu/gongoscript"
)

const corpus = "testdata/psychoscript"
const corpusDigest = "a591be344649f3efc4b2ac398f4c7bf7483436c03b11c7ff4424e21ee345056a"

type referenceCase struct {
	Bindings          map[string]any `json:"bindings"`
	Limits, Translate json.RawMessage
	OK                *bool           `json:"ok"`
	Value             json.RawMessage `json:"value"`
	Kind              string          `json:"kind"`
	Logs              []string        `json:"logs"`
	Metadata          json.RawMessage `json:"metadata"`
}

type comparison struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Check the complete upstream corpus before running any scripts.
func fixtures(t *testing.T) map[string][]byte {
	t.Helper()
	h := sha256.New()
	files := map[string][]byte{}
	for _, ext := range []string{".js", ".json"} {
		paths, err := filepath.Glob(filepath.Join(corpus, "cases", "*"+ext))
		if err != nil || len(paths) != 447 {
			t.Fatalf("expected 447 %s files, got %d: %v", ext, len(paths), err)
		}
		for _, p := range paths {
			data := readFixture(t, p)
			files[filepath.Base(p)] = data
			h.Write(data)
		}
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != corpusDigest {
		t.Fatal("upstream fixtures changed; verify against the pinned revision")
	}
	return files
}

// Match the host bindings in rust/conformance/reference.ts.
func referenceHosts() []g.Option {
	async := func(name string, fn func(context.Context, []any) (any, error)) g.Option {
		return g.WithHost("tools."+name, g.Host{Async: true, Fn: fn})
	}
	opts := []g.Option{
		async("echo", func(_ context.Context, a []any) (any, error) {
			if len(a) > 0 {
				if obj, ok := a[0].(map[string]any); ok {
					return obj["id"], nil
				}
			}
			return nil, nil
		}),
		async("fail", func(context.Context, []any) (any, error) { return nil, errors.New("boom") }),
		async("git.status", func(context.Context, []any) (any, error) { return map[string]any{"branch": "main", "dirty": true}, nil }),
		g.WithFunction("tools.upload", func(_ context.Context, a []any) (any, error) {
			if len(a) == 0 {
				return nil, errors.New("missing upload")
			}
			if obj, ok := a[0].(map[string]any); ok {
				if bytes, ok := obj["$bytes"].([]any); ok {
					sum := 0
					for _, x := range bytes {
						sum += int(x.(float64))
					}
					return sum % 1000003, nil
				}
			}
			input, ok := a[0].([]any)
			if !ok {
				return nil, errors.New("expected numeric array")
			}
			sum := 0
			for _, v := range input {
				n, ok := v.(float64)
				if !ok {
					return nil, errors.New("expected number")
				}
				bits := math.Float32bits(float32(n))
				for shift := 0; shift < 32; shift += 8 {
					sum += int(byte(bits >> shift))
				}
			}
			return sum % 1000003, nil
		}),
	}
	return opts
}

var platformTag = regexp.MustCompile(`(?m)^// @platform "([^"]+)"`)

func compareProgram(ctx context.Context, rt *g.Runtime, source string, w referenceCase) (string, string) {
	if m := platformTag.FindStringSubmatch(source); m != nil && m[1] != runtime.GOOS {
		return "other-platform", m[1]
	}
	if len(w.Translate) > 0 {
		var options struct{ Functions, Promises string }
		if err := json.Unmarshal(w.Translate, &options); err != nil || options.Functions != "drop" || options.Promises != "await" {
			return "unsupported-options", "unknown host translation"
		}
		rt = referenceRuntime(g.WithAwaitHostPromises())
	}
	if len(w.Limits) > 0 {
		return "unsupported-options", "translation or limit configuration not implemented"
	}
	// Use lexical declarations for the upstream program's JSON input bindings.
	var names []string
	for k := range w.Bindings {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		b, _ := json.Marshal(w.Bindings[k])
		source = "const " + k + " = " + string(b) + ";\n" + source
	}
	p, err := rt.Program(source)
	if err != nil {
		var failure *g.Failure
		if !*w.OK && w.Kind == "ParseError" && len(w.Logs) == 0 && (strings.HasPrefix(err.Error(), "line ") || errors.As(err, &failure) && failure.Kind == "ParseError") {
			return "match", ""
		}
		return "compile", err.Error()
	}
	result, err := p.Run(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, g.ErrInstructionLimit) || errors.Is(err, g.ErrHeapLimit) || errors.Is(err, g.ErrHostLimit) || errors.Is(err, g.ErrDepthLimit) {
			return "limit", err.Error()
		}
		if !*w.OK && w.Kind != "ParseError" {
			var failure *g.Failure
			if errors.As(err, &failure) {
				if failure.Kind != w.Kind {
					return "error-kind", fmt.Sprintf("want %s, got %s: %v", w.Kind, failure.Kind, err)
				}
				if !slices.Equal(result.Logs, w.Logs) {
					return "logs", fmt.Sprintf("want %q, got %q", w.Logs, result.Logs)
				}
				return "match", ""
			}
			return "unverified-error", fmt.Sprintf("want %s, got untyped error %q", w.Kind, err)
		}
		return "runtime", err.Error()
	}
	if !*w.OK {
		return "missing-error", "expected " + w.Kind + ", got success"
	}
	if !slices.Equal(result.Logs, w.Logs) {
		return "logs", fmt.Sprintf("want %q, got %q", w.Logs, result.Logs)
	}
	var expected any
	if err := json.Unmarshal(w.Value, &expected); err != nil {
		panic(err)
	}
	if !reflect.DeepEqual(expected, result.Value) {
		actual, _ := json.Marshal(result.Value)
		return "value", fmt.Sprintf("want %s, got %s", w.Value, actual)
	}
	return "match", ""
}

// The upstream corpus includes million-iteration benchmarks and probes the
// exact 10,000-frame depth limit. Embedders keep the smaller default budgets.
func referenceRuntime(options ...g.Option) *g.Runtime {
	opts := append(referenceHosts(), g.WithStandardGlobals(), g.WithLimits(g.Limits{Timeout: 30 * time.Second, MaxInstructions: 150_000_000, MaxHeapBytes: 2 << 30, MaxCallDepth: 10_000}))
	return g.New(append(opts, options...)...)
}
func TestPsychoscript(t *testing.T) {
	files := fixtures(t)
	mode := os.Getenv("GONGO_CONFORMANCE")
	if mode != "" && mode != "report" && mode != "strict" {
		t.Fatalf("unknown conformance mode: %s", mode)
	}
	rt := referenceRuntime()
	var names []string
	for k := range files {
		if strings.HasSuffix(k, ".js") {
			names = append(names, strings.TrimSuffix(k, ".js"))
		}
	}
	slices.Sort(names)
	var results []comparison
	counts := map[string]int{}
	var matches []string
	for _, name := range names {
		var w referenceCase
		dec := json.NewDecoder(bytes.NewReader(files[name+".json"]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&w); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if w.OK == nil || w.Logs == nil || string(w.Metadata) != "null" || (*w.OK && len(w.Value) == 0) || (!*w.OK && w.Kind == "") {
			t.Fatalf("invalid oracle: %s", name)
		}
		status, detail := compareProgram(t.Context(), rt, string(files[name+".js"]), w)
		if len(detail) > 2000 {
			detail = detail[:2000] + "..."
		}
		results = append(results, comparison{name, status, detail})
		counts[status]++
		if status == "match" {
			matches = append(matches, name)
		}
	}
	total := len(results) - counts["other-platform"]
	t.Logf("Psychoscript: %d/%d applicable match (%.1f%%), %d total; %v", len(matches), total, 100*float64(len(matches))/float64(total), len(results), counts)
	if mode != "" {
		data, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile("conformance-report.json", append(data, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
		t.Log("details: conformance-report.json")
	}
	baseline := strings.Fields(string(readFixture(t, filepath.Join(corpus, "passing.txt"))))
	if len(baseline) == 0 || !slices.IsSorted(baseline) {
		t.Fatal("missing or unsorted regression baseline")
	}
	for _, name := range baseline {
		if !slices.Contains(names, name) {
			t.Errorf("unknown case in regression baseline: %s", name)
		}
	}
	for _, r := range results {
		if r.Status == "other-platform" {
			continue
		}
		known := slices.Contains(baseline, r.Name)
		if r.Status != "match" && (mode == "strict" || known) {
			t.Errorf("%s [%s]: %.240s", r.Name, r.Status, r.Detail)
		}
		if r.Status == "match" && !known {
			t.Logf("new match: %s", r.Name)
		}
	}
}
