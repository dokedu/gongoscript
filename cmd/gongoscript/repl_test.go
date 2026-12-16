package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	g "github.com/dokedu/gongoscript"
)

func TestREPL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved session.gongo")
	var out, stderr bytes.Buffer
	run := func(restore, input string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if err := repl(g.New(), restore, strings.NewReader(input), &out, &stderr); err != nil {
			t.Fatal(err)
		}
	}
	run("", `const x =
21
function double(n) {
  return n * 2
}
const items = [
  "}", /* ignored [
   */ double(x)
]
.bindings
.save `+path+`
.exit
throw "not reached"
`)
	if stderr.Len() != 0 || !strings.Contains(out.String(), "... ") || !strings.Contains(out.String(), "array(2)") || !strings.Contains(out.String(), "Session saved.") {
		t.Fatalf("%q %q", out.String(), stderr.String())
	}
	run(path, "let = ;\nthrow \"oops\"\nconsole.log(x)\ndouble(x)\nnull\n.exit\n")
	if !strings.Contains(stderr.String(), "oops") || !strings.Contains(stderr.String(), "21") || !strings.Contains(out.String(), "> 42\n> null\n") {
		t.Fatalf("%q %q", out.String(), stderr.String())
	}
}

func TestREPLInput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if interactive(r) {
		t.Fatal("pipe treated as a terminal")
	}
	var out, stderr bytes.Buffer
	err = repl(g.New(), "", strings.NewReader("`hello\nworld`\n1 +\n2\nconst x = (\n"), &out, &stderr)
	if err == nil || !strings.Contains(out.String(), `"hello\nworld"`) || !strings.Contains(out.String(), "... 3\n") || stderr.Len() != 0 {
		t.Fatalf("%q %q %v", out.String(), stderr.String(), err)
	}
}
