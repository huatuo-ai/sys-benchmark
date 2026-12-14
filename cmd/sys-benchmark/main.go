// Copyright 2026 The HuaTuo Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/document"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/runner"
	"github.com/huatuo-ai/sys-benchmark/internal/tool"
)

const (
	runUsage    = "sys-benchmark run [<benchmark>] [--charts <file>]"
	statusUsage = "sys-benchmark status [<run-id>]\n" +
		"sys-benchmark status --impact-report <run-id> [--output <dir> [--charts <file>]]"
	retestUsage = "sys-benchmark retest <run-id> --list\n" +
		"sys-benchmark retest <run-id> [--ids <id,...>] [--wait]"
	renderUsage = "sys-benchmark render <run-id> --output <dir> [--partial]"
	loadUsage   = "sys-benchmark load <elasticsearch|etcd|flink|ray|nats> [options]"
	configHelp  = "Use --config <file> to select a config (default: ./bench.yaml)."
	usage       = runUsage + "\n" + statusUsage + "\n" + retestUsage + "\n" + renderUsage + "\n" + loadUsage +
		"\n\nRun starts benchmarks in the background. Omit the name to run all in config order.\n" + configHelp
)

func commandHelp(command string) error {
	switch command {
	case "run":
		fmt.Println(runUsage + "\nStart a named benchmark or run all benchmarks in config order in the background.")
	case "status":
		fmt.Println(statusUsage + "\nShow progress or export a report.")
	case "retest":
		fmt.Println(retestUsage + "\nList or rerun flagged cases. Use --wait for the exit status.")
	case "render":
		fmt.Println(renderUsage + "\nExport an archived report. Use --partial for an incomplete run.")
	case "load":
		fmt.Println(loadUsage + "\nUse <workload> --help for options.")
		return nil
	default:
		return fmt.Errorf("unknown command %q\n%s", command, usage)
	}
	fmt.Println(configHelp)
	return nil
}

func run(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "help" {
		return commandHelp(args[1])
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Println(usage)
		return nil
	}
	if args[0] == "load" {
		return load(ctx, args[1:])
	}
	if args[0] == "_worker" && len(args) >= 2 {
		return runner.Worker(ctx, args[1:2], args[2:])
	}
	if args[0] == "_batch" && len(args) >= 2 {
		return runner.Worker(ctx, args[1:], nil)
	}
	if args[0] != "run" && args[0] != "status" && args[0] != "retest" && args[0] != "render" {
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
	configPath, args, err := configurationArgs(args)
	if err != nil {
		return err
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		return commandHelp(args[0])
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if args[0] == "run" {
		return runBenchmarks(ctx, cfg, args[1:])
	}
	roots := []string{}
	if cfg.Environment.WorkDir != "" {
		roots = append(roots, filepath.Join(cfg.Environment.WorkDir, "runs"))
	}
	if cfg.Environment.ResultsDir != "" && (len(roots) == 0 || roots[0] != cfg.Environment.ResultsDir) {
		roots = append(roots, cfg.Environment.ResultsDir)
	}
	if args[0] == "retest" || args[0] == "render" {
		return archiveCommand(ctx, args, roots)
	}
	var id string
	offline := len(args) >= 3 && args[1] == "--impact-report"
	switch {
	case offline:
		id = args[2]
	case len(args) == 2 && args[1] != "--impact-report":
		id = args[1]
	case len(args) == 1:
	default:
		return fmt.Errorf("usage: sys-benchmark status [<run-id> | --impact-report <run-id>]")
	}
	if offline {
		if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
			return fmt.Errorf("invalid run id %q", id)
		}
		archiveDir, err := runner.ArchiveDirectory(roots, id)
		if err != nil {
			return err
		}
		output, requested, err := chartOptions(args[3:], true)
		if err != nil {
			return err
		}
		archive, err := runner.Measurements(archiveDir, false)
		if err != nil {
			return err
		}
		if output != "" {
			return document.Export(archive, output, requested)
		}
		return document.Write(os.Stdout, archive)
	}
	dir, s, err := runner.FindInRoots(roots, id)
	if err != nil {
		return err
	}
	workload, err := workloadLabel(dir, s)
	if err != nil {
		return err
	}
	fmt.Printf("RunID:      %s\nBenchmark:  %s\n", s.ID, s.Scenario)
	if s.State == "queued" || s.State == "canceled" {
		fmt.Printf("Status:     %s | %s\n", s.State, s.Phase)
		return nil
	}
	end := s.Updated
	if s.State == "running" {
		end = time.Now()
	}
	planned := s.PlannedPairs
	if planned == 0 && (s.Skipped < s.Cases || s.Cases == 0) {
		planned = s.Rounds * max(s.Cases, 1)
	}
	fmt.Printf("Status:     %s (%s)", s.State, end.Sub(s.Started).Round(time.Second))
	if s.Phase != "" {
		fmt.Printf(" | %s", s.Phase)
	}
	fmt.Printf(" | round %d/%d", s.Round, s.Rounds)
	if s.Group != "" {
		fmt.Printf(" (%s)", s.Group)
	}
	if s.Cases > 0 {
		fmt.Printf(" | test %d/%d (done %d, skip %d)", s.Case, s.Cases, s.Completed, s.Skipped)
	}
	fmt.Printf(" | pairs %d/%d\n", s.ValidPairs, planned)
	if workload != "" {
		fmt.Printf("Workload:   %s\n", workload)
	}
	if s.Cleanup != "" {
		fmt.Printf("Cleanup:    %s\n", s.Cleanup)
	}
	if s.Error != "" {
		fmt.Printf("Error:      %s\n", s.Error)
	}
	fmt.Printf("Log:        %s\n", filepath.Join(dir, "worker.log"))
	if _, err = os.Stat(filepath.Join(dir, measurement.RetestFile)); err == nil {
		fmt.Printf("Retest log: %s\n", filepath.Join(dir, measurement.RetestFile))
	}
	if _, err = os.Stat(filepath.Join(dir, "report.md")); err == nil && s.State == "completed" {
		fmt.Printf("Report:     %s\n", filepath.Join(dir, "report.md"))
	}
	return nil
}

func runBenchmarks(ctx context.Context, cfg config.Config, args []string) error {
	entries := cfg.Benchmarks
	if entries == nil {
		entries = cfg.Scenarios
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		entries = []config.Benchmark{{Name: args[0]}}
		args = args[1:]
	}
	_, requested, err := chartOptions(args, false)
	if err != nil {
		return err
	}
	var runs []runner.BenchmarkRun
	for _, entry := range entries {
		plan, err := runner.Resolve(cfg, entry.Name)
		if err != nil {
			return fmt.Errorf("resolve benchmark %q: %w", entry.Name, err)
		}
		charts, err := document.ResolveCharts(&plan, requested, tool.Describe(plan))
		if err != nil {
			return fmt.Errorf("resolve charts for %q: %w", entry.Name, err)
		}
		runs = append(runs, runner.BenchmarkRun{Plan: plan, Charts: charts})
	}
	dirs, err := runner.Start(ctx, runs)
	if err != nil {
		return err
	}
	for i, dir := range dirs {
		if len(dirs) > 1 {
			fmt.Println("Benchmark:", runs[i].Plan.Name)
		}
		fmt.Printf("Run ID: %s\nResults: %s\n", filepath.Base(dir), dir)
	}
	return nil
}

func chartOptions(args []string, offline bool) (string, *config.ChartConfig, error) {
	flags := flag.NewFlagSet("charts", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var output, path string
	flags.StringVar(&path, "charts", "", "chart configuration file")
	if offline {
		flags.StringVar(&output, "output", "", "export directory")
	}
	if err := flags.Parse(args); err != nil {
		return "", nil, err
	}
	if flags.NArg() != 0 {
		return "", nil, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	var emptyFlag string
	flags.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" {
			emptyFlag = f.Name
		}
	})
	if emptyFlag != "" {
		return "", nil, fmt.Errorf("--%s requires a nonempty path", emptyFlag)
	}
	if path == "" {
		return output, nil, nil
	}
	if offline && output == "" {
		return "", nil, fmt.Errorf("--charts requires --output for offline export")
	}

	cfg, err := config.LoadCharts(path)
	return output, cfg, err
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func configurationArgs(args []string) (string, []string, error) {
	path := "bench.yaml"
	var filtered []string
	seen := false
	for i := 0; i < len(args); i++ {
		value, joined := strings.CutPrefix(args[i], "--config=")
		if !joined && args[i] != "--config" {
			filtered = append(filtered, args[i])
			continue
		}
		if seen {
			return "", nil, fmt.Errorf("--config may only be specified once")
		}
		seen = true
		if !joined {
			i++
			if i >= len(args) {
				return "", nil, fmt.Errorf("--config requires a path")
			}
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "--") {
			return "", nil, fmt.Errorf("--config requires a nonempty path")
		}
		path = value
	}
	return path, filtered, nil
}
