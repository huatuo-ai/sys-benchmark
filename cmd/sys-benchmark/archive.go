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
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/impact"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/internal/runner"
)

func archiveCommand(ctx context.Context, args, roots []string, scenarios map[string]runner.Scenario) error {
	if len(args) < 2 {
		return fmt.Errorf("%s requires a run ID", args[0])
	}
	dir, err := runner.ArchiveDirectory(roots, args[1])
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	if args[0] == "render" {
		out := flags.String("output", "", "export directory")
		partial := flags.Bool("partial", false, "export a diagnostic snapshot")
		if err = flags.Parse(args[2:]); err != nil {
			return err
		}
		if *out == "" || flags.NArg() != 0 {
			return fmt.Errorf("render requires --output <directory>")
		}
		m, s, err := runner.Measurements(dir, *partial)
		if err != nil {
			return err
		}
		if s.Error != "" && !*partial {
			return fmt.Errorf("运行失败: %s", s.Error)
		}
		dest, err := impact.ExportDirectory(dir, *out)
		if err != nil {
			return err
		}
		return impact.Save(dir, dest, nil, m, s)
	}
	list := flags.Bool("list", false, "list cases and attempts")
	idsArg := flags.String("ids", "", "comma-separated case IDs")
	wait := flags.Bool("wait", false, "wait for the worker exit status")
	if err = flags.Parse(args[2:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected retest argument %q", flags.Arg(0))
	}
	var ids []int
	seen := make(map[int]bool)
	supplied := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "ids" {
			supplied = true
		}
	})
	if supplied {
		for _, v := range strings.Split(*idsArg, ",") {
			id, err := strconv.Atoi(v)
			if err != nil || id < 1 || seen[id] {
				return fmt.Errorf("invalid or duplicate test ID %q", v)
			}
			ids = append(ids, id)
			seen[id] = true
		}
	}
	if *list {
		if *wait || supplied {
			return fmt.Errorf("--list cannot be combined with --ids or --wait")
		}
		var m result.Manifest
		if err = result.Load(filepath.Join(dir, "manifest.json"), &m); err != nil {
			return err
		}
		l, err := runner.InspectRetests(dir, &m)
		if err != nil {
			return err
		}
		fmt.Println("ID  组合  状态  已尝试/上限  初测原因  最近复测")
		for _, c := range l.Cases {
			reason := "—"
			if len(c.Attempts) > 0 {
				a := c.Attempts[len(c.Attempts)-1]
				reason = fmt.Sprintf("%s %s %s", a.State, a.Raw, result.DescribeDeviations(a.Issues))
			}
			fmt.Printf("%d  %s  %s  %d/%d  %s  %s\n", c.ID, c.Description, c.State(l.Policy.MaxRounds), len(c.Attempts), l.Policy.MaxRounds, result.DescribeDeviations(c.Initial), reason)
		}
		return nil
	}
	if err = runner.Resume(ctx, dir, scenarios, ids, *wait); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "运行目录", dir)
	return nil
}
