package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/dokedu/gongoscript"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "gongoscript:", err)
		os.Exit(1)
	}
}

func run() error {
	restore := flag.String("restore", "", "open a saved interactive session")
	expr := flag.String("e", "", "execute source instead of reading a file or stdin")
	timeout := flag.Duration("timeout", 5*time.Second, "execution timeout")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gongoscript [-e source | file.js | --restore session.gongo]")
		flag.PrintDefaults()
	}
	flag.Parse()
	inline, restoring := false, false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "e" {
			inline = true
		} else if f.Name == "restore" {
			restoring = true
		}
	})
	if flag.NArg() > 1 || flag.NArg() > 0 && inline || restoring && (inline || flag.NArg() != 0 || *restore == "") {
		flag.Usage()
		return fmt.Errorf("invalid arguments")
	}
	rt := gongoscript.New(gongoscript.WithLimits(gongoscript.Limits{Timeout: *timeout}))
	if restoring || !inline && flag.NArg() == 0 && interactive(os.Stdin) {
		return repl(rt, *restore, os.Stdin, os.Stdout, os.Stderr)
	}
	source := *expr
	if !inline {
		f := os.Stdin
		if flag.NArg() == 1 && flag.Arg(0) != "-" {
			var err error
			f, err = os.Open(flag.Arg(0))
			if err != nil {
				return err
			}
			defer f.Close()
		}
		data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
		if err != nil {
			return err
		}
		source = string(data)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	result, err := rt.Execute(ctx, source)
	if err != nil {
		return err
	}
	for _, line := range result.Logs {
		fmt.Fprintln(os.Stderr, line)
	}
	return json.NewEncoder(os.Stdout).Encode(result.Value)
}
