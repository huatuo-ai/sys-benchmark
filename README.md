# sys-benchmark

## Purpose

`sys-benchmark` runs paired performance tests on Linux to compare a baseline with
Huatuo observability enabled. It measures the impact of I/O tracing, CPU profiling,
scheduler observation, and metrics scraping on application workloads and generates
reports.

## Usage

You need Go 1.24 or later, Make, the workload tools and Huatuo build artifacts
required by your configuration, and permissions to run BPF programs. For Docker
workloads, pull the configured images first.

Build from the repository root and copy the minimal I/O test configuration:

```bash
make build
cp -n configs/benchmark.storage.iotracing.mini.yaml bench.yaml
```

Set `environment.evaluated_tool_dir` to the installation or build directory
of the tool whose overhead you want to measure. For the iotracing benchmark,
set it to the Huatuo directory. The program uses
`{evaluated_tool_dir}/bin/iotracing` and loads its BPF object with
`--bpf-path={evaluated_tool_dir}/bpf/iotracing.o`. Relative paths for this
directory resolve from the configuration file's directory. Older configurations
and archives can still use `huatuo_dir` and `{huatuo_dir}`.

Set `environment.work_dir` and each program's `cpus` for your host.
See the [example configurations](configs/).

For iotracing, set fio's `--directory` argument to a directory on the test
disk followed by `/{fio_dir}`. For example, `--directory=/mnt/nvme1/{fio_dir}`
uses `/mnt/nvme1/fio/read` for reads and `/mnt/nvme1/fio/write` for writes.
The runner prepares and cleans up these files and detects their device for
iotracing. Use a new or empty `fio/` subdirectory. Logs and reports go under
`<work_dir>/runs/<run-id>/`. The existing `--directory={fio_dir}` form uses
`runtime/fio/` inside the run directory.

The runner also expands `{program_cpus}` from the program's `cpus` setting
(default: all CPUs allowed for the process), and `{warmup_seconds}` and
`{duration_seconds}` from the benchmark's `warmup` and `duration`.

The 16-CPU scheduler tests have separate configurations.
[Redis](configs/benchmark.cpu.scheduler.16-cpus.yaml) runs the `cpu.scheduler`
benchmark. [schbench](configs/benchmark.cpu.scheduler.schbench.16-cpus.yaml)
runs `cpu.scheduler.schbench` to measure worker wakeup latency, request processing
latency, and throughput. Install [schbench](https://github.com/masoncl/schbench)
with `--json` support on the runner's PATH for this workload.
The sched-blame and combined profiles use the node's enabled `[Pod.KubeletSync]`
settings from `<evaluated_tool_dir>/conf/huatuo-bamai.conf` for container discovery.

Start one benchmark by name, or omit the name to run every benchmark in
configuration order. Both forms run in the background.

```bash
sudo ./sys-benchmark run iotracing --config bench.yaml
```

To run schbench and check its progress:

```bash
sudo ./sys-benchmark run --config configs/benchmark.cpu.scheduler.schbench.16-cpus.yaml
sudo ./sys-benchmark status --config configs/benchmark.cpu.scheduler.schbench.16-cpus.yaml
```

The command prints a run ID and results directory for each benchmark.
Use `status <run-id>` with the same config to inspect a specific benchmark.
The batch holds the host lock across runs. If a benchmark fails, the worker
cancels the remaining queued benchmarks.

When the run finishes, open `<work_dir>/runs/<run-id>/report.md` to view the report.
Use the run ID returned at startup to export it:

```bash
read -r -p 'Run ID: ' run_id
sudo ./sys-benchmark status --impact-report "$run_id" --config bench.yaml --output ./export
```

The exported report is saved to `export/report.md`. Omit `--output` to print
Markdown to standard output.
