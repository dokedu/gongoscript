// Command test262 measures Gongoscript against two pinned Psychoscript selections.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
)

const reportPath = dir + "report.json"

type report struct {
	Revision, GoVersion, Platform string
	Results                       []outcome
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("usage: test262 sync|run|report")
	}
	var r report
	switch os.Args[1] {
	case "sync":
		if _, _, err := corpus(true); err != nil {
			log.Fatal(err)
		}
		return
	case "run":
		cases, sources, err := corpus(false)
		if err != nil {
			log.Fatal(err)
		}
		r = report{revision, runtime.Version(), runtime.GOOS + "/" + runtime.GOARCH, make([]outcome, len(cases))}
		jobs := make(chan int)
		var wg sync.WaitGroup
		for range min(4, runtime.GOMAXPROCS(0)) {
			wg.Go(func() {
				rt := newRuntime()
				for i := range jobs {
					r.Results[i] = runCase(rt, cases[i], sources)
				}
			})
		}
		for i := range cases {
			if i%2000 == 0 {
				fmt.Printf("running %d/%d: %s\n", i+1, len(cases), cases[i].path)
			}
			jobs <- i
		}
		close(jobs)
		wg.Wait()
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			log.Fatal(err)
		}
		if err = os.WriteFile(reportPath+".tmp", b, 0644); err != nil {
			log.Fatal(err)
		}
		if err = os.Rename(reportPath+".tmp", reportPath); err != nil {
			log.Fatal(err)
		}
	case "report":
		b, err := os.ReadFile(reportPath)
		if err != nil {
			log.Fatal(err)
		}
		if err = json.Unmarshal(b, &r); err != nil {
			log.Fatal(err)
		}
	default:
		log.Fatal("usage: test262 sync|run|report")
	}
	summarize(r)
}

func summarize(r report) {
	fmt.Println(reportPath, r.Revision, r.GoVersion, r.Platform)
	for _, p := range pins {
		var paths strings.Builder
		var parseCases, rejected, reached, skipped int
		counts := map[string]map[string]int{"passing": {}, "skipped": {}, "all": {}}
		examples := map[string]string{}
		for _, o := range r.Results {
			group := o.Groups[p.ref]
			if group == "" {
				continue
			}
			paths.WriteString(o.File + "\n")
			if group == "skipped" {
				skipped++
			}
			if strings.HasPrefix(o.Negative, "parse ") {
				parseCases++
				if o.Status == "pass" {
					rejected++
				}
				if o.Diagnostic == "Test262: This statement should not be evaluated." {
					reached++
				}
			}
			counts[group][o.Status]++
			counts["all"][o.Status]++
			if _, ok := examples[o.Status]; !ok {
				examples[o.Status] = o.File + ": " + o.Diagnostic
			}
		}
		if skipped != p.skipped || r.Revision != revision || digest([]byte(paths.String())) != p.pathsHash {
			log.Fatal("incomplete or incompatible report")
		}
		fmt.Printf("\nPsychoscript %s\n", p.ref)
		for _, group := range []string{"passing", "skipped", "all"} {
			n := 0
			for _, v := range counts[group] {
				n += v
			}
			pass := counts[group]["pass"]
			fmt.Printf("%-8s %5d pass %5d fail / %5d (%.2f%%)\n", group, pass, n-pass, n, float64(pass)*100/float64(n))
		}
		fmt.Printf("Parse negatives: %d/%d rejected by parser, %d reached $DONOTEVALUATE\n", rejected, parseCases, reached)
		var kinds []string
		for k := range counts["all"] {
			if k != "pass" {
				kinds = append(kinds, k)
			}
		}
		slices.Sort(kinds)
		for _, k := range kinds {
			fmt.Printf("%5d %-22s (passing %d, skipped %d) e.g. %.160s\n", counts["all"][k], k, counts["passing"][k], counts["skipped"][k], examples[k])
		}
	}
}
