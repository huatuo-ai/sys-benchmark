# Run a benchmark

## Configure the host

Install the workload tools and Huatuo artifacts used by your configuration.
Tracing requires BPF permissions. For Docker workloads, pull the configured
images before starting the run.

For a first I/O tracing run, install fio and copy the example from the repository
root. The example requires four available logical CPUs.

```bash
cp -n configs/benchmark.storage.iotracing.mini.yaml bench.yaml
```

Edit these settings in `bench.yaml`.

| Setting | Purpose |
| --- | --- |
| `environment.evaluated_tool_dir` | Installation or build directory of the tool whose overhead you are measuring. For Huatuo, this directory contains `bin/iotracing` and `bpf/iotracing.o`. Relative paths resolve from the config file's directory. |
| `environment.work_dir` | Stores run artifacts under `runs/<run-id>/`, including logs and the final report. |
| fio's `--directory` argument | Selects the test disk. For `--directory=/mnt/nvme1/{fio_dir}`, fio reads from `/mnt/nvme1/fio/read` and writes to `/mnt/nvme1/fio/write`. Start with an absent or empty `fio/` directory on that disk. |

The runner prepares and cleans up fio files and detects their device for tracing.
The bare `--directory={fio_dir}` form uses `runtime/fio/` inside the run directory.

Use `{evaluated_tool_dir}` in executable paths and arguments. Older configs and
archives also accept `huatuo_dir` and `{huatuo_dir}`. The runner expands
`{program_cpus}` from each program's `cpus` (defaulting to all CPUs allowed for
the process), and `{warmup_seconds}` and `{duration_seconds}` from the benchmark's
`warmup` and `duration`.

## Run and check progress

```bash
sudo ./sys-benchmark run iotracing --config bench.yaml
sudo ./sys-benchmark status --config bench.yaml
```

Once `run` prints the run ID and results directory, you can disconnect from SSH.
Use `status <run-id>` with the same config to inspect that run. Omit the benchmark
name from `run` to run all entries in config order. The batch holds the host lock
across runs and cancels queued entries if a benchmark fails.

## View the report

Open `<work_dir>/runs/<run-id>/report.md` after a successful run. To export it
to `export/report.md`, replace `RUN_ID` with the ID printed at startup.

```bash
sudo ./sys-benchmark status --impact-report RUN_ID --config bench.yaml --output ./export
```

Omit `--output` to print Markdown to standard output. See the
[retest guide](retest.md) for reviewing flagged cases and generating charts.

## Scheduler workloads

For a 16-CPU host, use the [Redis configuration](../configs/benchmark.cpu.scheduler.16-cpus.yaml)
for `cpu.scheduler` or the [schbench configuration](../configs/benchmark.cpu.scheduler.schbench.16-cpus.yaml)
for `cpu.scheduler.schbench`. Adjust each program's `cpus` for your host.

The scheduler profiles live in `configs/` and are shared by the YAML examples.
`--config-dir={config_dir}` resolves to the YAML file's directory, and `--config`
selects a profile from that directory. Copy the referenced `.conf` files too when
moving a YAML file, or point `--config-dir` to their absolute directory. Profiles
are read from disk; editing one does not require rebuilding `sys-benchmark`.

The schbench workload measures worker wakeup latency, request processing latency,
and throughput. Install [schbench](https://github.com/masoncl/schbench) with
`--json` support on the runner's `PATH`. The sched-blame and combined profiles
read the node's enabled `[Pod.KubeletSync]` settings from
`<evaluated_tool_dir>/conf/huatuo-bamai.conf` for container discovery.
The runner adds those settings to a copy under `{runtime_dir}` without modifying
the source profile. The configuration actually used by the observer is archived
as `scheduler.conf` in its raw evidence directory.
