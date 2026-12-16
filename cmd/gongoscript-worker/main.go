// Command gongoscript-worker consumes one JSON request on stdin.
package main

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"time"

	"github.com/dokedu/gongoscript/worker"
)

func main() {
	policy := flag.String("policy", "{}", "trusted JSON worker policy")
	timeout := flag.Duration("timeout", 5*time.Second, "wall time including input and output")
	flag.Parse()
	var p worker.Policy
	if flag.NArg() != 0 || *timeout <= 0 || json.Unmarshal([]byte(*policy), &p, json.RejectUnknownMembers(true), jsonv1.FormatDurationAsNano(true)) != nil {
		fmt.Fprintln(os.Stderr, "invalid worker configuration")
		os.Exit(2)
	}
	// Backstop for direct invocation. The parent enforces an independent deadline.
	time.AfterFunc(*timeout, func() { os.Exit(124) })
	debug.SetMemoryLimit(128 << 20)
	debug.SetMaxStack(16 << 20)
	if err := worker.ServeOnce(context.Background(), os.Stdin, os.Stdout, p); err != nil {
		os.Exit(1)
	}
}
