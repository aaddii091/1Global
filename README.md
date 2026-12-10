# pipetime

A small command-line tool that reads a JSON file of CI jobs and reports
**where the pipelines spend their time**: which stages dominate, how much
time is lost waiting between stages, and which jobs are the bottlenecks.

```
$ pipetime --top 3 testdata/sample.json
PIPELINE TIME REPORT
3 pipelines (2 success, 1 failed) · 56m40s total wall time · 2m48s waiting between stages
Most time is spent in stage "test": 63.9% of all pipeline time.

WHERE THE TIME GOES (all pipelines)
STAGE      SHARE                        TOTAL   AVG     MAX     RUNS
build      █████░░░░░░░░░░░░░░░  24.1%  13m40s  4m33s   5m10s   3
test       █████████████░░░░░░░  63.9%  36m12s  12m04s  14m32s  3
deploy     █░░░░░░░░░░░░░░░░░░░  7.1%   4m00s   2m00s   2m30s   2
(waiting)  █░░░░░░░░░░░░░░░░░░░  4.9%   2m48s   -       -       -

TOP 3 JOBS BY TOTAL TIME
JOB                STAGE  TOTAL   AVG     MAX     RUNS  BOTTLENECK
integration-tests  test   35m05s  11m42s  14m30s  3     2 of 3
unit-tests         test   23m10s  7m43s   8m00s   3     1 of 3
compile            build  13m40s  4m33s   5m10s   3     3 of 3

PIPELINE 1001 · success · 21m00s · started 2026-12-01 10:00:00 UTC
  STAGE   STATUS   START     WAIT  WALL    SHARE  BOTTLENECK
  build   success  10:00:00  -     4m30s   21.4%  compile (4m30s)
  test    success  10:04:40  10s   14m32s  69.2%  integration-tests (14m30s)
  deploy  success  10:19:30  18s   1m30s   7.1%   deploy-staging (1m30s)
...
```

The full expected output for the sample is in
[`internal/report/testdata/sample.golden`](internal/report/testdata/sample.golden).

## Build and run

Requires Go 1.22 or newer. No third-party dependencies.

```sh
go build -o bin/pipetime ./cmd/pipetime
./bin/pipetime testdata/sample.json

# or without building a binary
go run ./cmd/pipetime testdata/sample.json
```

### Usage

```
pipetime [flags] <jobs.json | ->
```

| Flag | Default | Meaning |
|---|---|---|
| `--format` | `text` | `text` for the human report, `json` for machine-readable output |
| `--top N` | `10` | how many jobs to list in the jobs table (`0` = all) |

Flags may go before or after the file name. Use `-` to read from stdin:

```sh
pipetime --format json testdata/sample.json | jq '.stages[] | {name, share}'
cat jobs.json | pipetime -
```

**Exit codes:** `0` success · `1` input file missing, unreadable or invalid ·
`2` wrong command-line usage. The report goes to stdout; errors go to stderr.

## Input format

A JSON array of jobs. Jobs may appear in any order; extra fields are ignored.

```json
[
  {
    "pipeline_id": "1001",
    "name": "compile",
    "stage": "build",
    "status": "success",
    "started_at": "2026-12-01T10:00:00Z",
    "finished_at": "2026-12-01T10:04:30Z"
  }
]
```

| Field | Type | Required | Notes |
|---|---|---|---|
| `pipeline_id` | string | yes | Jobs with the same ID belong to one pipeline |
| `name` | string | yes | Job name; jobs are matched across pipelines by `stage` + `name` |
| `stage` | string | yes | Jobs with the same stage in a pipeline run in parallel |
| `status` | string | yes | One of the statuses below |
| `started_at` | RFC 3339 time or `null` | see below | Any timezone offset is accepted |
| `finished_at` | RFC 3339 time or `null` | see below | Must not be before `started_at` |

| Status | Timestamps |
|---|---|
| `success`, `failed` | both required |
| `running` | `started_at` required, `finished_at` must be `null` |
| `canceled`, `skipped` | optional (a job may be cancelled before or after starting) |

Invalid input is rejected with every problem listed at once, e.g.
`jobs[3] (pipeline "1001", job "lint"): finished_at is before started_at`.

[`testdata/sample.json`](testdata/sample.json) contains three pipelines:
a clean run (1001), a failed test stage with a skipped deploy (1002), and a
run with a 2-minute queue gap before the test stage (1003).

## How the numbers are calculated

The model, as given: **jobs in a stage run in parallel; stages run one after another.**

- **Stage order** is the order in which stages *started* (earliest job start),
  not the order in the file. Stages where no job ran are listed last.
- **Stage wall time** = latest job finish − earliest job start in that stage.
  Job durations are *not* summed, since parallel jobs overlap.
- **Wait** = gap between the end of one stage and the start of the next.
  This is queueing time (waiting for a runner, an approval, etc.), and it is
  reported separately so a slow stage and a stage that was simply waiting
  are not confused.
- **Pipeline wall time** = first stage start → last stage end. It always equals
  the sum of its stage wall times plus its waits.
- **Bottleneck** = the job in a stage that *finished last*, i.e. the job that
  held the stage open. Speeding up any other job in that stage would not
  shorten the pipeline. In the jobs table, `BOTTLENECK 2 of 3` means the job
  was its stage's bottleneck in 2 of the 3 pipelines it ran in; `0 of N`
  means optimising it would not help.
- **Share** = time ÷ total wall time of all pipelines. The stage rows plus
  the `(waiting)` row add up to 100%.
- In the **stages table**, `TOTAL` is wall time spent in that stage. In the
  **jobs table**, `TOTAL` is the sum of that job's own run times. Because
  jobs in a stage overlap, job totals within a stage can exceed the stage total.
- **Pipeline status** is the most significant job status:
  running > failed > canceled > success > skipped.

## Assumptions and limitations

- **Overlapping stages** (e.g. GitLab `needs:` / DAG pipelines) break the
  sequential-stage model. A negative gap is counted as zero wait; the
  pipeline's wall time stays correct, but its stage times may add up to more
  than its wall time.
- **Unfinished jobs** (`running`, or `canceled` without `finished_at`) have no
  measurable duration and are left out of all timing. Their status still
  counts towards the stage and pipeline status.
- Durations are shown rounded to the second; JSON output keeps full precision.
- Only the statuses listed above are accepted. GitHub Actions' `cancelled`
  spelling is not, so a GitHub export would need normalising first.
- Stage names are matched exactly (case-sensitive) across pipelines.

## Project layout

```
cmd/pipetime/        CLI: flags, file/stdin input, exit codes
internal/model/      Job type, JSON loading and validation
internal/analysis/   grouping into pipelines/stages and all timing calculations
internal/report/     text and JSON rendering (no calculations)
testdata/            sample input
```

Data flows in one direction: `model.Load` → `analysis.Analyze` → `report.Render`.

## Tests

```sh
go test ./...
```

- `internal/analysis` checks every number against values worked out by hand
  from the sample, and that shuffling the input does not change the result.
- `internal/report` compares the full text report with a golden file. After an
  intentional output change, regenerate it and review the diff:
  `go test ./internal/report -update && git diff`.
- `cmd/pipetime` runs the CLI in-process, covering formats, flags, stdin and
  error exit codes.
