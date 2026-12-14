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

package tool

import (
	"strings"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
	"github.com/huatuo-ai/sys-benchmark/internal/tool/schbench"
)

// Describe builds the shared format contract from the resolved tool bindings.
func Describe(p config.Plan) measurement.Description {
	d := measurement.Description{
		Version:   1,
		Layout:    "application",
		Title:     "Effect of Observation on Application Performance",
		Baseline:  "Baseline",
		Candidate: "With factors",
	}

	profilers := 0
	for _, program := range p.Programs {
		if program.Load == config.LoadFactor && p.Tools[program.Name].Kind == config.ToolProfiler {
			profilers++
		}
	}
	for _, program := range p.Programs {
		identity := p.Tools[program.Name]
		if program.Load == config.LoadGenerator {
			switch identity.Kind {
			case config.ToolFio:
				d.Layout = "fio"
				d.Title = "Effect of Observation on fio I/O Performance"
				d.Legend = "QD = queue depth per job (fio iodepth)."
				for _, series := range []string{"read", "write", "trim"} {
					d.Definitions = append(d.Definitions, measurement.Definition{
						Key: measurement.MetricKey{
							Program: program.Name,
							ID:      "bandwidth",
							Series:  series,
						},
						RawName:    series + " MiB/s",
						Selector:   "throughput",
						Label:      "Throughput",
						Unit:       "MiB/s",
						Meaning:    "fio completed I/O bandwidth",
						Direction:  "higher",
						Required:   true,
						Diagnostic: false,
					})
					d.Definitions = append(d.Definitions, measurement.Definition{
						Key: measurement.MetricKey{
							Program: program.Name,
							ID:      "iops",
							Series:  series,
						},
						RawName:    series + " IOPS",
						Selector:   "iops",
						Label:      "IOPS",
						Unit:       "IOPS",
						Meaning:    "fio completed I/O operations per second",
						Direction:  "higher",
						Required:   true,
						Diagnostic: false,
					})
					d.Definitions = append(d.Definitions, measurement.Definition{
						Key: measurement.MetricKey{
							Program: program.Name,
							ID:      "completion_latency_p99",
							Series:  series,
						},
						RawName:    series + " clat P99 ms",
						Selector:   "p99",
						Label:      "P99",
						Unit:       "ms",
						Meaning:    "fio completion latency percentile 99",
						Direction:  "lower",
						Required:   false,
						Diagnostic: false,
					})
				}
				d.Dimensions = append(d.Dimensions,
					measurement.Dimension{
						Key:     "mode",
						Program: program.Name,
						Option:  "--rw",
						Label:   "I/O mode",
						Kind:    "category",
					},
					measurement.Dimension{
						Key:     "block_size",
						Program: program.Name,
						Option:  "--bs",
						Label:   "Block Size",
						Kind:    "bytes",
					},
					measurement.Dimension{
						Key:     "jobs",
						Program: program.Name,
						Option:  "--numjobs",
						Label:   "Job Count",
						Kind:    "count",
					},
					measurement.Dimension{
						Key:     "queue_depth",
						Program: program.Name,
						Option:  "--iodepth",
						Label:   "Queue Depth per Job",
						Kind:    "count",
					},
				)
				for _, axis := range []string{"block_size", "jobs", "queue_depth"} {
					d.Charts.Charts = append(d.Charts.Charts, config.ChartSpec{
						XAxis:   axis,
						Metrics: []string{"throughput", "iops", "p99"},
						Layout:  config.LayoutPanels,
					})
				}
			case config.ToolSchbench:
				d.Title = "Effect of Scheduler Observation on schbench"
				d.Definitions = append(d.Definitions,
					measurement.Definition{
						Key:       measurement.MetricKey{Program: program.Name, ID: "operation_rate"},
						RawName:   schbench.Throughput,
						Selector:  "throughput",
						Label:     "Completed request rate",
						Unit:      "requests/s",
						Meaning:   "mean completed schbench requests per second",
						Direction: "higher",
						Required:  true,
					},
					measurement.Definition{
						Key:       measurement.MetricKey{Program: program.Name, ID: "wakeup_latency_p99"},
						RawName:   schbench.WakeupP99,
						Selector:  "wakeup_p99",
						Label:     "Wakeup P99",
						Unit:      "µs",
						Meaning:   "worker wakeup latency percentile 99",
						Direction: "lower",
						Required:  true,
					},
					measurement.Definition{
						Key:       measurement.MetricKey{Program: program.Name, ID: "request_latency_p99"},
						RawName:   schbench.RequestP99,
						Selector:  "p99",
						Label:     "Request P99",
						Unit:      "ms",
						Meaning:   "worker request processing latency percentile 99",
						Direction: "lower",
						Required:  true,
					},
				)
				d.Dimensions = append(d.Dimensions, measurement.Dimension{
					Key: "workers", Program: program.Name, Option: "--threads", Label: "Workers per Message Thread", Kind: "count",
				})
			case config.ToolMemtier:
				d.Definitions = append(d.Definitions, measurement.Definition{
					Key: measurement.MetricKey{
						Program: program.Name,
						ID:      "operation_rate",
						Series:  "",
					},
					RawName:    "Redis ops/s",
					Selector:   "throughput",
					Label:      "Redis throughput",
					Unit:       "ops/s",
					Meaning:    "memtier total completed operation rate",
					Direction:  "higher",
					Required:   true,
					Diagnostic: false,
				})
				d.Definitions = append(d.Definitions, measurement.Definition{
					Key: measurement.MetricKey{
						Program: program.Name,
						ID:      "request_latency_p99",
						Series:  "",
					},
					RawName:    "Redis P99 ms",
					Selector:   "p99",
					Label:      "P99 latency",
					Unit:       "ms",
					Meaning:    "memtier client request latency percentile 99",
					Direction:  "lower",
					Required:   false,
					Diagnostic: false,
				})
				for _, axis := range []struct{ key, option, label string }{{"threads", "--threads", "Threads"}, {"clients", "--clients", "Clients per Thread"}, {"pipeline", "--pipeline", "Pipeline"}, {"data_size", "--data-size", "Data Size"}} {
					d.Dimensions = append(d.Dimensions, measurement.Dimension{
						Key:     axis.key,
						Program: program.Name,
						Option:  axis.option,
						Label:   axis.label,
						Kind:    "count",
					})
				}
			case config.ToolBenchmark:
				unit := "ops/s"
				if identity.Operation == "flink" {
					unit = "rows/s"
				}
				if identity.Operation == "ray" {
					unit = "tasks/s"
				}
				if identity.Operation == "nats" {
					unit = "messages/s"
				}
				d.Definitions = append(d.Definitions, measurement.Definition{
					Key: measurement.MetricKey{
						Program: program.Name,
						ID:      "operation_rate",
						Series:  "",
					},
					RawName:    "throughput ops/s",
					Selector:   "throughput",
					Label:      identity.Operation + " throughput",
					Unit:       unit,
					Meaning:    "verified completed business operations",
					Direction:  "higher",
					Required:   true,
					Diagnostic: false,
				})
				if identity.Operation != "flink" {
					d.Definitions = append(d.Definitions, measurement.Definition{
						Key: measurement.MetricKey{
							Program: program.Name,
							ID:      "request_latency_p99",
							Series:  "",
						},
						RawName:    "P99 ms",
						Selector:   "p99",
						Label:      "P99 latency",
						Unit:       "ms",
						Meaning:    "verified business operation latency percentile 99",
						Direction:  "lower",
						Required:   false,
						Diagnostic: false,
					})
				}
				d.Dimensions = append(d.Dimensions, measurement.Dimension{
					Key:     "concurrency",
					Program: program.Name,
					Option:  "--concurrency",
					Label:   "Concurrency",
					Kind:    "count",
				}, measurement.Dimension{
					Key:     "operation",
					Program: program.Name,
					Option:  "--operation",
					Label:   "Operation",
					Kind:    "category",
				})
			}
		}
		if program.Load == config.LoadFactor {
			if identity.Kind == config.ToolProfiler {
				prefix := ""
				if profilers > 1 {
					prefix = program.Name + "."
				}
				d.Dimensions = append(d.Dimensions, measurement.Dimension{
					Key:     prefix + "mode",
					Program: program.Name,
					Option:  "--cpu-mode",
					Label:   "CPU mode",
					Kind:    "category",
				}, measurement.Dimension{
					Key:     prefix + "language",
					Program: program.Name,
					Option:  "--language",
					Label:   "Language",
					Kind:    "category",
				}, measurement.Dimension{
					Key:     prefix + "frequency",
					Program: program.Name,
					Option:  "--freq",
					Label:   "Frequency",
					Kind:    "count",
				})
			}
			d.Definitions = append(d.Definitions, measurement.Definition{
				Key: measurement.MetricKey{
					Program: program.Name,
					ID:      "cpu_cores",
					Series:  "",
				},
				RawName:    "factor." + program.Name + " CPU cores",
				Selector:   "cpu",
				Label:      "Factor CPU",
				Unit:       "cores",
				Meaning:    "average factor CPU cores",
				Direction:  "lower",
				Required:   false,
				Diagnostic: true,
			})
			d.Definitions = append(d.Definitions, measurement.Definition{
				Key: measurement.MetricKey{
					Program: program.Name,
					ID:      "peak_rss",
					Series:  "",
				},
				RawName:    "factor." + program.Name + " peak RSS MiB",
				Selector:   "rss",
				Label:      "Factor RSS",
				Unit:       "MiB",
				Meaning:    "factor sampled peak resident memory",
				Direction:  "lower",
				Required:   false,
				Diagnostic: true,
			})
		}
	}
	if p.Method == config.MethodScrape {
		var bamai string
		for _, program := range p.Programs {
			if program.Load == config.LoadServer && p.Tools[program.Name].Kind == config.ToolBamai {
				bamai = program.Name
			}
		}
		d.Definitions = append(d.Definitions, measurement.Definition{
			Key: measurement.MetricKey{
				Program: bamai,
				ID:      "cpu_cores",
				Series:  "",
			},
			RawName:    "bamai CPU cores",
			Selector:   "cpu",
			Label:      "bamai CPU usage",
			Unit:       "cores",
			Meaning:    "average bamai CPU cores",
			Direction:  "lower",
			Required:   false,
			Diagnostic: false,
		})
		d.Definitions = append(d.Definitions, measurement.Definition{
			Key: measurement.MetricKey{
				Program: bamai,
				ID:      "peak_rss",
				Series:  "",
			},
			RawName:    "bamai peak RSS MiB",
			Selector:   "rss",
			Label:      "bamai peak RSS",
			Unit:       "MiB",
			Meaning:    "bamai sampled peak resident memory",
			Direction:  "lower",
			Required:   false,
			Diagnostic: false,
		})
		d.Title = "Effect of Metrics Scraping on Redis and bamai Performance"
		d.Baseline = "No active scraping"
		d.Candidate = "Periodic scraping"
		d.Charts.Charts = []config.ChartSpec{{
			XAxis:   "round",
			Metrics: []string{"throughput", "p99", "cpu", "rss"},
			Layout:  config.LayoutPanels,
		}}
	} else if p.Method != config.MethodFio {
		metrics := []string{"throughput", "p99"}
		if p.Business == "flink" {
			metrics = []string{"throughput"}
		}
		if p.Business == "schbench" {
			metrics = []string{"throughput", "wakeup_p99", "p99"}
		}
		d.Charts.Charts = []config.ChartSpec{{
			XAxis:   "round",
			Metrics: metrics,
			Layout:  config.LayoutPanels,
		}}
	}
	for _, program := range p.Programs {
		for _, group := range program.Matrix {
			for _, axis := range group {
				present := false
				for _, dimension := range d.Dimensions {
					if dimension.Program == program.Name && dimension.Option == axis.Option {
						present = true
						break
					}
				}
				if !present {
					key := program.Name + "." + strings.TrimPrefix(axis.Option, "--")
					d.Dimensions = append(d.Dimensions, measurement.Dimension{
						Key:     key,
						Program: program.Name,
						Option:  axis.Option,
						Label:   key,
						Kind:    "category",
					})
				}
			}
		}
	}

	return d
}
