package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// writeReport turns results.jsonl into results.md: one line per task, agent
// and mode, then the same for each group of tasks and for all tasks together.
func writeReport(dir string) error {
	f, err := os.Open(filepath.Join(dir, "results.jsonl"))
	if err != nil {
		return err
	}
	defer f.Close()
	var results []result
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 16<<20)
	for scanner.Scan() {
		var r result
		if err := json.Unmarshal(scanner.Bytes(), &r); err == nil {
			results = append(results, r)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}

	groupOf := map[string]string{}
	if root, err := benchRoot(); err == nil {
		if tasks, err := loadTasks(root); err == nil {
			for _, t := range tasks {
				groupOf[t.ID] = t.Group + " tasks"
			}
		}
	}
	// rank puts single tasks first, then the groups, then all tasks.
	rank := func(task string) int {
		switch {
		case task == "all tasks":
			return 2
		case strings.HasSuffix(task, " tasks"):
			return 1
		}
		return 0
	}

	type key struct{ task, agent, mode string }
	groups := map[key][]result{}
	var keys []key
	for _, r := range results {
		ks := []key{{r.Task, r.Agent, r.Mode}, {"all tasks", r.Agent, r.Mode}}
		if g := groupOf[r.Task]; g != "" {
			ks = append(ks, key{g, r.Agent, r.Mode})
		}
		for _, k := range ks {
			if _, ok := groups[k]; !ok {
				keys = append(keys, k)
			}
			groups[k] = append(groups[k], r)
		}
	}
	slices.SortFunc(keys, func(a, b key) int {
		if ra, rb := rank(a.task), rank(b.task); ra != rb {
			return ra - rb
		}
		return strings.Compare(a.task+a.agent+a.mode, b.task+b.agent+b.mode)
	})

	var b strings.Builder
	b.WriteString("# Benchmark results\n\n")
	fmt.Fprintf(&b, "%d runs. Each value is the median over the runs; solved counts runs that pass the app's full test suite and the reproducer.\n\n", len(results))
	b.WriteString("| Task | Agent | Mode | Solved | Tokens | Tool calls | trafficmcp calls | Time |\n")
	b.WriteString("|---|---|---|---|---:|---:|---:|---:|\n")
	for _, k := range keys {
		rs := groups[k]
		solved := 0
		var tokens, tools, proxy, secs []float64
		for _, r := range rs {
			if r.Solved {
				solved++
			}
			tokens = append(tokens, float64(r.TotalTokens))
			tools = append(tools, float64(r.ToolCalls))
			proxy = append(proxy, float64(r.ProxyCalls))
			secs = append(secs, r.Seconds)
		}
		task := k.task
		if rank(task) > 0 {
			task = "**" + task + "**"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %d/%d | %s | %.0f | %.0f | %s |\n",
			task, k.agent, k.mode, solved, len(rs), thousands(median(tokens)), median(tools), median(proxy), duration(median(secs)))
	}
	b.WriteString("\nTraffic tasks are bugs in how a program deals with a service, which the HTTP traffic shows directly; hidden-cause tasks are such bugs that the report, the program's output and its code say nothing about; control tasks do not need the traffic. ")
	b.WriteString("Tokens include prompt-cache reads and writes. Raw numbers per run are in results.jsonl; each run's prompt and agent log are in logs/.\n")
	return os.WriteFile(filepath.Join(dir, "results.md"), []byte(b.String()), 0o644)
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func thousands(x float64) string {
	if x >= 1000 {
		return fmt.Sprintf("%.1fk", x/1000)
	}
	return fmt.Sprintf("%.0f", x)
}

func duration(secs float64) string {
	if secs >= 60 {
		return fmt.Sprintf("%dm%02ds", int(secs)/60, int(secs)%60)
	}
	return fmt.Sprintf("%.0fs", secs)
}
