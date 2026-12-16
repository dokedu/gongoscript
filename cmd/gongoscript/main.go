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
	expr := flag.String("e", "", "execute source instead of reading a file or stdin")
	timeout := flag.Duration("timeout", 5*time.Second, "execution timeout")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, "Usage: gongoscript [-e source | file.js]"); flag.PrintDefaults() }
	flag.Parse()
	inline := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "e" {
			inline = true
		}
	})
	if flag.NArg() > 1 || flag.NArg() > 0 && inline {
		flag.Usage()
		return fmt.Errorf("invalid arguments")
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
	rt := gongoscript.New(gongoscript.WithLimits(gongoscript.Limits{Timeout: *timeout}))
	result, err := rt.Execute(ctx, source)
	if err != nil {
		return err
	}
	for _, line := range result.Logs {
		fmt.Fprintln(os.Stderr, line)
	}
	return json.NewEncoder(os.Stdout).Encode(result.Value)
}
