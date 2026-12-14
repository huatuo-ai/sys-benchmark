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

Update `environment.huatuo_dir`, `environment.work_dir`, and each program's `cpus`
in `bench.yaml` to match your host. Other test configurations are available in
[configs](configs/).

Start a test using its name from `benchmarks[].name`, then check its background
progress:

```bash
sudo ./sys-benchmark run iotracing --config bench.yaml
sudo ./sys-benchmark status --config bench.yaml
```

When the run finishes, open `<work_dir>/runs/<run-id>/report.md` to view the report.
Use the run ID returned at startup to export it:

```bash
read -r -p 'Run ID: ' run_id
sudo ./sys-benchmark status --impact-report "$run_id" --config bench.yaml --output ./export
```

The exported report is saved to `export/report.md`. Omit `--output` to print
Markdown to standard output.
