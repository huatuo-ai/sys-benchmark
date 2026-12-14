# sys-benchmark Contributor Guidelines

`sys-benchmark` runs paired performance benchmarks on Linux. Each pair compares the same workload at baseline and with Huatuo observability enabled. Explicit user instructions in the current session take precedence over this file.

## Development and Commits

- Follow the existing CLI entry point to find the package responsible for the behavior. Reuse its implementation where applicable. Keep each commit to one logical change and follow the surrounding code style.
- Communicate clearly and concisely. Use comments to explain design decisions or constraints the code must satisfy. Error messages should identify the operation that failed and its target. Preserve the underlying error to help diagnose the failure.
- Use the project's Apache 2.0 license header in Go files. Follow the format in `cmd/sys-benchmark/main.go`. Use the current year for new files. When modifying an existing file, retain its original year and add the current year if needed.
- Use `type(scope): summary` for commit subjects. Choose `feat`, `fix`, or `refactor` as the type. Explain the reason for the change in the commit body and limit each body line to 80 characters. Omit `Co-authored-by:` trailers.

## Repository Map

| Path | Responsibility |
| --- | --- |
| `cmd/sys-benchmark/` | CLI subcommands, arguments, and exit codes |
| `internal/config/`, `configs/` | Configuration parsing, validation, and benchmark planning, plus runnable configuration examples |
| `internal/runner/` | Benchmark orchestration, run status tracking, interruption handling, and resumption |
| `internal/execution/`, `internal/host/` | Native and Docker execution, host resource detection |
| `internal/tool/` | Adapters for workloads and observability tools |
| `internal/measurement/` | Measurement archives, paired comparisons, aggregation, and review |
| `internal/document/`, `internal/chart/` | Markdown reports, SVG charts, and chart axes |
| `integration/` | Integration scripts for report generation and for checks that require a live environment |

## Reviewing Benchmark Changes

- When changing run order, workload parameters, or sampling, check the configuration, data preparation, and measurement duration on both sides of each pair. Keep the runs comparable so they can measure observability overhead. If the change itself affects measurement overhead, quantify its impact with before-and-after runs using the same configuration.
- When changing metrics or reports, verify sample pairings, units, and aggregated results against the raw samples. Once a retest passes, use that same accepted attempt for the baseline, comparison, and diagnostic data. Use the same dataset for the Markdown report and SVG charts.
- When changing execution, resumption, or archiving, check that interrupted runs clean up processes and temporary resources. Verify that existing archives remain readable and completed measurements can be reused.

## Documentation Updates

- Update `README.md` only when a change affects how people use the tool.
- When changing the configuration format, check the affected examples in `configs/`. When changing review criteria, the resumption workflow, or the conditions for publishing a report, check `docs/retest.md`.

## Testing Scope

- Add or expand unit tests, integration tests, test fixtures, or test-only dependencies only when the user explicitly requests it.
- If an interface, path, or configuration format change requires an existing test to be updated, make only the adjustments needed to preserve what it verifies. Keep its coverage unchanged.
- Use the existing formatting checks, build targets, static checks, and tests that apply to the change. When necessary, run the relevant commands to verify behavior. Report the results and identify anything left unverified.
- Do not expand the task or ask the user to undertake additional testing solely because no new tests were added.
- Benchmark scenarios, application workloads, raw measurements, and reports are product features. They fall outside the unit and integration testing restrictions above.

## Common Verification Commands

Run these commands from the repository root. See `go.mod` for the required Go version.

| Command | Purpose |
| --- | --- |
| `make build` | Build the `sys-benchmark` binary in the repository root |
| `make vet` | Run `go vet ./...` |
| `make test` | Run the existing Go tests |
| `make test-report` | Build the CLI and run `integration/test_report.sh` |
| `make check` | Run vet, the Go tests, and the report integration check before committing code |
| `git diff --check` | Check the patch for whitespace errors |

Format modified Go files with `gofmt`. For live iotracing or metrics scraping checks, use the corresponding script in `integration/` to identify the required Huatuo build artifacts, workload tools, and permissions. Run that script separately.
