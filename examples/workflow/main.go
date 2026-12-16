// Command workflow runs an approval workflow in disposable worker processes.
// The parent is the only component that decides how to handle a request.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"time"

	g "github.com/dokedu/gongoscript"
)

const source = `
const [client, balance] = await Promise.all([
  tools.customer(42),
  tools.balance(42)
])
if (!await tools.approve(client.name, balance)) return "declined"
const receipt = await tools.send(client.email, balance)
return { receipt, finishedAt: Date.now() }
`

type event struct {
	Snapshot    []byte
	Resolutions []g.Resolution
	Now         int64
}

func worker() error {
	var e event
	if err := json.NewDecoder(os.Stdin).Decode(&e); err != nil {
		return err
	}
	rt := g.New(g.WithExternal("tools.customer"), g.WithExternal("tools.balance"),
		g.WithExternal("tools.approve"), g.WithExternal("tools.send"))
	ctx := context.Background()
	var o g.Outcome
	var err error
	if e.Snapshot == nil {
		o, err = rt.StartWith(ctx, source, g.WorkflowOptions{RunID: "demo", UnixMilli: e.Now})
	} else {
		o, err = rt.ResumeAt(ctx, e.Snapshot, e.Now, e.Resolutions)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(o)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		if err := worker(); err != nil {
			log.Fatal(err)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	// Replace these simulated responses with authorized tool execution.
	replies := map[string]any{
		"tools.customer": map[string]string{"name": "Ada", "email": "ada@example.org"},
		"tools.balance":  125, "tools.approve": true, "tools.send": "receipt-1",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e := event{Now: 1700000000000}
	for {
		input, err := json.Marshal(e)
		if err != nil {
			log.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, exe, "worker")
		cmd.Env = []string{}
		cmd.Stdin = bytes.NewReader(input)
		cmd.Stderr = os.Stderr
		data, err := cmd.Output()
		if err != nil {
			log.Fatal(err)
		}
		var o g.Outcome
		if err = json.Unmarshal(data, &o); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("worker %d exited: %s revision %d (%d snapshot bytes)\n", cmd.Process.Pid, o.Status, o.Revision, len(o.Snapshot))
		switch o.Status {
		case g.Completed:
			fmt.Println(o.Value)
			return
		case g.Failed:
			log.Fatal(o.Error)
		case g.Suspended:
			// In a service, persist the snapshot and outbox atomically before
			// dispatch. No worker needs to be alive while waiting for answers.
			e.Snapshot = o.Snapshot
			e.Resolutions = nil
			for _, req := range o.Requests {
				fmt.Printf("  %s %s %v\n", req.ID, req.Name, req.Args)
				reply, ok := replies[req.Name]
				if !ok {
					log.Fatal("unknown tool: ", req.Name)
				}
				if req.Name == "tools.approve" {
					fmt.Println("  advancing logical time by three days")
					e.Now += (72 * time.Hour).Milliseconds()
				}
				e.Resolutions = append(e.Resolutions, g.Resolution{ID: req.ID, Value: reply})
			}
		default:
			log.Fatal("unknown workflow status")
		}
	}
}
