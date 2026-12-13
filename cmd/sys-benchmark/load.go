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
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/elasticsearch"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/etcd"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/flink"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/nats"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/ray"
)

var flinkID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func load(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: sys-benchmark load <elasticsearch|etcd|flink|ray|nats> [options]")
	}
	kind := args[0]
	flags := flag.NewFlagSet("load "+kind, flag.ContinueOnError)
	var endpoint, output, operation, jobID string
	var seconds, concurrency, keys, size int
	flags.StringVar(&endpoint, "url", "", "business endpoint including scheme and port")
	flags.StringVar(&output, "output", "", "absolute path of raw JSON measurement")
	flags.IntVar(&seconds, "duration", 60, "business measurement duration in seconds")
	switch kind {
	case "elasticsearch", "etcd", "nats":
		flags.IntVar(&concurrency, "concurrency", 8, "concurrent closed-loop workers")
		flags.IntVar(&size, "payload-size", 256, "prepared value or message size in bytes")
		if kind != "nats" {
			flags.IntVar(&keys, "keys", 10000, "fixed prepared key/document count")
		}
		if kind == "etcd" {
			flags.StringVar(&operation, "operation", "get", "get (linearizable) or put")
		}
	case "flink":
		flags.StringVar(&jobID, "job-id", "", "running Flink job ID")
	case "ray":
	default:
		return fmt.Errorf("unknown loadgen %q", kind)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || seconds < 1 || seconds > 86400 || !filepath.IsAbs(output) {
		return fmt.Errorf("duration must be 1..86400 seconds, output absolute, and no positional arguments")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Hostname() == "" || parsed.Port() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
		return fmt.Errorf("url must be a plain service endpoint with explicit port")
	}
	if kind == "nats" && parsed.Scheme != "nats" || kind != "nats" && parsed.Scheme != "http" {
		return fmt.Errorf("invalid URL scheme for %s", kind)
	}
	if kind == "elasticsearch" || kind == "etcd" || kind == "nats" {
		if concurrency < 1 || concurrency > 1024 || size < 16 || size > 65536 {
			return fmt.Errorf("concurrency must be 1..1024 and payload-size 16..65536")
		}
		if kind != "nats" && (keys < 1000 || keys > 1000000 || int64(keys)*int64(size) > 1<<30) {
			return fmt.Errorf("dataset requires 1000..1000000 keys and at most 1 GiB")
		}
	}
	if kind == "flink" && !flinkID.MatchString(jobID) {
		return fmt.Errorf("invalid Flink job ID")
	}
	if _, err = os.Lstat(output); !os.IsNotExist(err) {
		return fmt.Errorf("output must not already exist: %s", output)
	}
	if err = os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second+90*time.Second)
	defer cancel()
	var measured measurement.Reading
	duration := time.Duration(seconds) * time.Second
	switch kind {
	case "elasticsearch":
		measured, err = elasticsearch.Load(bounded, endpoint, duration, concurrency, keys)
	case "etcd":
		measured, err = etcd.Load(bounded, endpoint, operation, duration, concurrency, keys, size)
	case "nats":
		measured, err = nats.Load(bounded, endpoint, duration, concurrency, size)
	case "flink":
		measured, err = flink.Load(bounded, endpoint, jobID, output, duration)
	case "ray":
		measured, err = ray.Load(bounded, endpoint, output, duration)
	}
	if err != nil {
		return err
	}
	return measurement.Save(output, measured)
}
