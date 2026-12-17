// Command workflow runs three cells in one session across disposable workers.
package main

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"time"

	g "github.com/dokedu/gongoscript"
	"github.com/dokedu/gongoscript/worker"
)

func main() {
	path, err := filepath.Abs("bin/gongoscript-worker")
	if err != nil {
		log.Fatal(err)
	}
	client := worker.Client{
		Path:    path,
		Options: g.SessionOptions{RunID: "demo", UnixMilli: 1700000000000},
		Policy:  worker.Policy{Externals: []string{"tools.customer", "tools.balance", "tools.approve", "tools.send"}},
	}
	// Only this application decides how to handle each request.
	replies := map[string]any{
		"tools.customer": map[string]string{"name": "Ada", "email": "ada@example.org"},
		"tools.balance":  125, "tools.approve": true, "tools.send": "receipt-1",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	now := client.Options.UnixMilli
	var snapshot []byte
	for i, source := range []string{
		`const [client,balance]=await Promise.all([tools.customer(42),tools.balance(42)]);client.name`,
		`const approved=await tools.approve(client.name,balance);approved`,
		`if(!approved)return "declined"
 const receipt=await tools.send(client.email,balance)
 return {receipt,finishedAt:Date.now()}`,
	} {
		step, err := client.Eval(ctx, snapshot, source)
		for {
			if err != nil {
				log.Fatal(err)
			}
			// In a service, commit this snapshot and any new requests atomically.
			snapshot = step.Snapshot
			fmt.Printf("cell %d, revision %d: %s (%d snapshot bytes)\n", i+1, step.Revision, step.Status, len(snapshot))
			if step.Status == g.Failed {
				log.Fatal(step.Error)
			}
			if step.Status == g.Completed {
				fmt.Println("  result:", step.Value)
				break
			}
			batch := make([]g.Resolution, 0, len(step.Requests))
			for _, req := range step.Requests {
				reply, ok := replies[req.Name]
				if !ok || req.Root != "" {
					log.Fatal("unknown tool: ", req.Name)
				}
				fmt.Printf("  %s %s %v\n", req.ID, req.Name, req.Args)
				if req.Name == "tools.approve" {
					fmt.Println("  advancing logical time by three days")
					now += (72 * time.Hour).Milliseconds()
				}
				batch = append(batch, g.Resolution{ID: req.ID, Value: reply})
			}
			step, err = client.ResumeAt(ctx, snapshot, now, batch)
		}
	}
}
