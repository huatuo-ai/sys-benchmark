# sys-benchmark

`sys-benchmark` measures the overhead of Huatuo on Linux by running the same
workload with and without observability enabled. It reports the impact of I/O
tracing, CPU profiling, scheduler observation, and metrics scraping.

Build with Go 1.24 or later and Make, then list the available commands.

```bash
make build
./sys-benchmark --help
```

- [Configure and run a benchmark](docs/usage.md)
- [Example configurations](configs/)
- [Retest cases and generate charts](docs/retest.md)

Scheduler benchmarks require the `.conf` profiles alongside their YAML files in
`configs/`. Copy the referenced profiles too when moving a configuration.
