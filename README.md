# pipetime

A small command-line tool that reads a JSON file of CI jobs and reports
**where the pipelines spend their time**.

The report answers four questions, one numbered section each:

1. How long did each pipeline take, and each stage within it?
2. Which were the 5 slowest jobs across all pipelines?
3. Which jobs failed, and which failed first and then passed on retry?
4. Which stage would gain the most from being made faster, and why?

```
$ pipetime testdata/sample.json
PIPELINE TIME REPORT
4 pipelines (3 success, 1 failed) · 1h23m20s total wall time · 3m18s waiting between stages
Speed up first: stage "test" (67.2% of all pipeline time). See section 4.

WHERE THE TIME GOES (all pipelines)
  STAGE      SHARE                        TOTAL   AVG     MAX     RUNS
  build      ████░░░░░░░░░░░░░░░░  21.6%  18m00s  4m30s   5m10s   4
  test       █████████████░░░░░░░  67.2%  56m02s  14m01s  19m50s  4
  deploy     █░░░░░░░░░░░░░░░░░░░  7.2%   6m00s   2m00s   2m30s   3
  (waiting)  █░░░░░░░░░░░░░░░░░░░  4.0%   3m18s   -       -       -

1. PIPELINE AND STAGE DURATIONS

Pipeline 1001 · success · 21m00s · started 2026-12-01 10:00:00 UTC
  STAGE   STATUS   START     WAIT  DURATION  SHARE  BOTTLENECK         ITS TIME
  build   success  10:00:00  -     4m30s     21.4%  compile            4m30s
  test    success  10:04:40  10s   14m32s    69.2%  integration-tests  14m30s
  deploy  success  10:19:30  18s   1m30s     7.1%   deploy-staging     1m30s
...

2. SLOWEST JOBS (top 5)
  #  JOB                            PIPELINE  STAGE  DURATION  STATUS   STARTED
  1  integration-tests              1001      test   14m30s    success  2026-12-01 10:04:42
  2  integration-tests (attempt 2)  1004      test   14m00s    success  2026-12-01 13:10:20
  3  integration-tests              1003      test   13m55s    success  2026-12-01 12:06:05
  4  unit-tests                     1001      test   8m00s     success  2026-12-01 10:04:40
  5  unit-tests                     1002      test   7m40s     success  2026-12-01 11:05:20

3. FAILED AND RETRIED JOBS

Failed (did not pass):
  JOB                PIPELINE  STAGE  ATTEMPTS  FINAL STATUS  TIME IN FAILED RUNS
  integration-tests  1002      test   1         failed        6m40s

Failed first, passed on retry:
  JOB                PIPELINE  STAGE  ATTEMPTS  TIME IN FAILED RUNS  DELAY CAUSED
  integration-tests  1004      test   2         5m30s                5m48s

4. STAGE TO SPEED UP FIRST: test
  - It takes 56m02s, 67.2% of all pipeline time: the largest share of any stage (next is
    "build" at 21.6%).
  - It ran in 4 of 4 pipelines, 14m01s on average. Stages run one after another, so
    every second saved here comes straight off the pipeline's duration.
  - integration-tests was the last job to finish in 3 of those 4 runs, so it decides how
    long the stage takes. Speeding up that job alone would save up to 25m22s in total
    (8m27s per run on average) before another job becomes the limit.
  - 1 job in this stage failed and only passed on retry, delaying the stage by 5m48s;
    fixing those flaky failures would recover that time as well.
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
| `--top N` | `5` | how many of the slowest jobs to list (`0` = all) |

Flags may go before or after the file name. Use `-` to read from stdin:

```sh
pipetime --format json testdata/sample.json | jq '.recommendation.reasons'
cat jobs.json | pipetime -
```

**Exit codes:** `0` success · `1` input file missing, unreadable or invalid ·
`2` wrong command-line usage. The report goes to stdout; errors go to stderr.

The JSON output has the same content, with durations in seconds:
`stages` (overview), `pipelines` (1), `slowest_jobs` (2), `failed_jobs` (3)
and `recommendation` (4, including the `reasons` as sentences).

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
| `pipeline_id` | string or number | yes | Jobs with the same ID belong to one pipeline (numbers are accepted, as in GitLab) |
| `name` | string | yes | Job name |
| `stage` | string | yes | Jobs with the same stage in a pipeline run in parallel |
| `status` | string | yes | One of the statuses below |
| `started_at` | RFC 3339 time or `null` | see below | Any timezone offset is accepted |
| `finished_at` | RFC 3339 time or `null` | see below | Must not be before `started_at` |

| Status | Timestamps |
|---|---|
| `success`, `failed` | both required |
| `running` | `started_at` required, `finished_at` must be `null` |
| `canceled`, `skipped` | optional (a job may be cancelled before or after starting) |
| `created`, `pending`, `preparing`, `waiting_for_resource`, `scheduled`, `manual` | `finished_at` must be `null`: the job has not run yet |

The last row covers GitLab's not-yet-run statuses, so a real export (e.g. with
a `manual` deploy job) loads without editing. These jobs have no timing; a
stage containing only such jobs shows their status, e.g. `manual`.

**Retries** need no extra field: a retry is another entry with the same
`pipeline_id`, `stage` and `name`. Attempts are ordered by `started_at`, and
the last attempt decides the job's outcome.

### Validation

If the file can't be read or contains anything the tool doesn't understand,
it prints **what is wrong and where** to stderr and exits with code `1`.
Every invalid job is listed in one run, not just the first:

```
$ pipetime broken.json
pipetime: broken.json: line 2: jobs[0] (pipeline "1", job "a"): finished_at (2026-01-01T10:01:00Z) is before started_at (2026-01-01T10:05:00Z)
line 3: jobs[1] (pipeline "", job "b"): pipeline_id is required
line 4: jobs[2] (pipeline "1", job "c"): unknown status "done" (want one of: success, failed, ...)
```

| Problem | Example message |
|---|---|
| File missing or unreadable | `open jobs.json: no such file or directory` |
| JSON syntax error | `invalid JSON at line 4, column 40: invalid character '"' after object key:value pair` |
| Not an array | `expected a JSON array of jobs, got object` |
| Missing field | `line 3: jobs[1] (...): status is required` |
| Wrong type | `line 3: jobs[1] (...): name: must be a string, got number` |
| Bad timestamp | `line 3: jobs[1] (...): started_at: "10:00" is not an RFC 3339 time (e.g. 2026-12-01T10:00:00Z)` |
| Impossible times | `line 2: jobs[0] (...): finished_at (...) is before started_at (...)` |
| Unknown status | `line 4: jobs[2] (...): unknown status "done" (want one of: ...)` |

`line N` is the line where that job's `{` starts; `jobs[i]` is its 0-based
position in the array.

[`testdata/sample.json`](testdata/sample.json) contains four pipelines:

| Pipeline | Scenario |
|---|---|
| 1001 | Clean run |
| 1002 | `integration-tests` fails, so `deploy` is skipped (`null` timestamps) |
| 1003 | A 2-minute queue gap before the test stage |
| 1004 | `integration-tests` fails, is retried and passes (a flaky job) |

## How the numbers are calculated

The model, as given: **jobs in a stage run in parallel; stages run one after another.**

**Section 1: durations**

- **Stage order** is the order in which stages *started* (earliest job start),
  not the order in the file. Stages where no job ran are listed last.
- **Stage duration** = latest job finish − earliest job start in that stage,
  including every attempt (a retry takes real time). Job durations are *not*
  summed, since parallel jobs overlap.
- **Wait** = gap between the end of one stage and the start of the next:
  queueing for a runner, an approval, etc. It is kept separate so a slow
  stage and a stage that was simply waiting are not confused.
- **Pipeline duration** = first stage start → last stage end. It always
  equals the sum of its stage durations plus its waits.
- **Bottleneck** = the job run in a stage that *finished last*, i.e. the one
  that held the stage open.
- **Status**: a stage's status comes from each job's *final* attempt, so a
  job that failed and passed on retry counts as success. Statuses roll up as
  running > failed > canceled > success > skipped.

**Section 2: slowest jobs.** Every individual job run across all pipelines,
by duration. Each retry attempt is its own run and is labelled
`(attempt N)`.

**Section 3: failures.** Every job with at least one `failed` attempt, split by
the outcome of its final attempt:

- *Failed (did not pass)*: the final attempt did not succeed.
- *Failed first, passed on retry*: the final attempt succeeded. **Delay caused**
  = start of the final attempt − start of the first attempt, i.e. how much later
  the job finished than it would have without the failure.

**Section 4: stage to speed up first.** The stage with the **most total
duration across all pipelines**. Stages run one after another, so every second
taken out of any stage comes straight off the pipeline's duration; the stage
that takes the most time therefore has the most to give. The reasons given:

- its share of all pipeline time, compared with the next-biggest stage;
- how many pipelines it ran in, and its average duration;
- the job that was most often its bottleneck, and how much that job alone
  could save. Per stage run, this is the gap between the bottleneck's finish
  and the latest finish of any *other* job, because past that point the next
  job becomes the limit;
- any delay in that stage caused by retries of flaky jobs.

The `(waiting)` row in the overview plus every stage's share add up to 100%.

## Assumptions and limitations

- **Overlapping stages** (e.g. GitLab `needs:` / DAG pipelines) break the
  sequential-stage model. A negative gap is counted as zero wait; the
  pipeline's duration stays correct, but its stage durations may add up to
  more than it.
- **Unfinished jobs** (`running`, or `canceled` without `finished_at`) have no
  measurable duration and are left out of all timing. Their status still
  counts towards the stage and pipeline status.
- **Retries are matched by name.** Two different jobs with the same name in
  the same stage and pipeline would be treated as attempts of one job.
- The recommendation ranks stages by total time. It doesn't know how *hard*
  each stage is to speed up, so treat it as where to look first.
- Durations are shown rounded to the second; JSON output keeps full precision.
- Only the statuses listed above are accepted. GitHub Actions' `cancelled`
  spelling is not, so a GitHub export would need normalising first.
- The input is read into memory in one go; a week of pipelines is well within
  that, but multi-gigabyte exports are not the target.

## Project layout

```
cmd/pipetime/        CLI: flags, file/stdin input, exit codes
internal/model/      Job type, JSON loading and validation
internal/analysis/   pipelines/stages, durations, slowest runs, failures, recommendation
internal/report/     text and JSON rendering (no calculations)
testdata/            sample input
```

Data flows in one direction: `model.Load` → `analysis.Analyze` → `report.Render`.

## Tests

```sh
go test ./...
```

- `internal/analysis` checks every number (durations, waits, bottlenecks,
  slowest runs, failures, retry delay, recommendation) against values worked
  out by hand from the sample, and that shuffling the input changes nothing.
- `internal/report` compares the full text report with a golden file. After an
  intentional output change, regenerate it and review the diff:
  `go test ./internal/report -update && git diff`.
- `internal/model` covers every validation error, including the line and
  column of syntax errors and GitLab-style input (numeric IDs, `manual` jobs).
- `cmd/pipetime` runs the CLI in-process, covering formats, flags, stdin and
  error exit codes.
