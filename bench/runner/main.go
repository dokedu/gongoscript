package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"slices"
	"time"

	g "github.com/dokedu/gongoscript"
)

type job struct {
	name  string
	count int
	want  float64
}

func read(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	return data
}

func measure(rt *g.Runtime, j job) float64 {
	source := string(read(j.name + ".js"))
	i := 0
	run := func() {
		src := source
		if j.name == "fresh" {
			i++
			src = fmt.Sprintf("%s\n// %d", source, i)
		}
		result, err := rt.Execute(context.Background(), src)
		if err != nil {
			log.Fatalf("%s: %v", j.name, err)
		}
		if result.Value != j.want {
			log.Fatalf("%s: got %v, want %v", j.name, result.Value, j.want)
		}
	}
	for range max(3, j.count/3) {
		run()
	}
	var samples [5]float64
	for batch := range samples {
		start := time.Now()
		for range j.count {
			run()
		}
		samples[batch] = float64(time.Since(start)) / 1000 / float64(j.count)
	}
	slices.Sort(samples[:])
	return samples[2]
}

func external(jobs []job, command string, args ...string) []float64 {
	fmt.Fprintln(os.Stderr, "Running", command)
	cmd := exec.Command(command, args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		log.Fatalf("%s: %v", command, err)
	}
	r := bytes.NewReader(out)
	medians := make([]float64, len(jobs))
	for i, j := range jobs {
		var samples [5]float64
		for k := range samples {
			var name string
			if _, err := fmt.Fscan(r, &name, &samples[k]); err != nil || name != j.name || !(samples[k] > 0) || math.IsInf(samples[k], 0) {
				log.Fatalf("%s: invalid or missing sample for %s: %s", command, j.name, out)
			}
		}
		slices.Sort(samples[:])
		medians[i] = samples[2]
	}
	if len(bytes.TrimSpace(out[len(out)-r.Len():])) != 0 {
		log.Fatalf("%s: extra output", command)
	}
	return medians
}

func main() {
	log.SetFlags(0)
	var jobs []job
	input := bytes.NewReader(read("jobs.tsv"))
	for {
		var j job
		n, err := fmt.Fscan(input, &j.name, &j.count, &j.want)
		if n == 0 && err == io.EOF {
			break
		}
		if err != nil || j.count <= 0 {
			log.Fatal("invalid jobs.tsv")
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		log.Fatal("empty jobs.tsv")
	}

	fmt.Fprintln(os.Stderr, "Running Gongoscript")
	rt := g.New(g.WithLimits(g.Limits{MaxInstructions: 150_000_000, MaxHeapBytes: 2 << 30}))
	results := make([]float64, len(jobs))
	for i, j := range jobs {
		results[i] = measure(rt, j)
	}
	columns := [][]float64{results}
	header := fmt.Sprintf("%-20s%12s", "Workload", "Go")
	if len(os.Args) == 1 {
		columns = append(columns, external(jobs, "bun", "compare.mjs"), external(jobs, "node", "compare.mjs"), external(jobs, "./target/release/examples/compare"))
		header += fmt.Sprintf("%12s%12s%12s", "TS/Bun", "TS/Node", "Rust")
	}
	fmt.Println("Median microseconds per execution (5 batches)")
	fmt.Println(header)
	for i, j := range jobs {
		fmt.Printf("%-20s", j.name)
		for _, col := range columns {
			fmt.Printf("%12.2f", col[i])
		}
		fmt.Println()
	}
}
