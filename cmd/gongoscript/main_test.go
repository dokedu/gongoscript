package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dokedu/gongoscript"
)

// Use the test binary as the CLI so flag parsing, exit status, stdin and the
// separation between console output and the result are exercised together.
func TestCLI(t *testing.T) {
	if os.Getenv("GONGO_CLI_CHILD") == "1" {
		for i, arg := range os.Args {
			if arg == "--" {
				os.Args = append([]string{"gongoscript"}, os.Args[i+1:]...)
				main()
				os.Exit(0)
			}
		}
		os.Exit(2)
	}
	file := filepath.Join(t.TempDir(), "example.js")
	if err := os.WriteFile(file, []byte(`return {answer:42}`), 0600); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(t.TempDir(), "counter.gongo")
	if err := repl(gongoscript.New(), "", strings.NewReader("let x = 41\n.save "+saved+"\n.exit\n"), &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                   string
		args                   []string
		stdin, out, diagnostic string
		fail                   bool
	}{
		{"restore", []string{"--restore", saved}, "++x\n.exit\n", "Gongoscript — interactive JavaScript\n> 42\n> ", "", false},
		{"restore and file", []string{"--restore", saved, file}, "", "", "Usage:", true},
		{"explicit stdin", []string{"-"}, "null", "null\n", "", false},
		{"empty inline", []string{"-e", ""}, "throw 1", "null\n", "", false},
		{"file", []string{file}, "", "{\"answer\":42}\n", "", false},
		{"pipe", nil, `return [1,2].map(n=>n+1)`, "[2,3]\n", "", false},
		{"inline", []string{"-e", `console.log("hi");return 1`}, "", "1\n", "hi\n", false},
		{"syntax error", []string{"-e", "return ("}, "", "", "line 1", true},
		{"runtime error", []string{"-e", `throw "oops"`}, "", "", "oops", true},
		{"invalid arguments", []string{"-e", "return 1", file}, "", "", "Usage:", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"-test.run=^TestCLI$", "--"}, tc.args...)
			cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
			cmd.Env = append(os.Environ(), "GONGO_CLI_CHILD=1")
			cmd.Stdin = strings.NewReader(tc.stdin)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if (err != nil) != tc.fail || string(out) != tc.out || !strings.Contains(stderr.String(), tc.diagnostic) {
				t.Fatalf("stdout=%q stderr=%q err=%v", out, stderr.String(), err)
			}
		})
	}
}
