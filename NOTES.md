# Notes

## How to run

Requires Go 1.22+, no dependencies. Full details in [README.md](README.md).

```sh
go run ./cmd/pipetime testdata/sample.json            # text report
go run ./cmd/pipetime --format json testdata/sample.json
go test ./...                                         # all tests
```

## Main steps

1. **Input format and sample first.** Defined the JSON format, then wrote `testdata/sample.json` to cover the cases that matter: a clean run, a failure that skips deploy, a queue gap between stages and (added later) a failed job that passed on retry.
2. **Built the tool one layer at a time**, each with tests and its own commit: `model` (parse and validate) → `analysis` (all calculations) → `report` (text, plus a golden-file test) → `cmd/pipetime` (flags, exit codes, JSON output) → README.
3. **Checked the result against the brief, line by line.** This found three report sections missing (the 5 slowest jobs, failed and retried jobs, and the stage to speed up). I added them.
4. **Checked the Validation clause the same way.** Errors said *what* was wrong but not *where*. Every error now gives a line, a job index and a field. Syntax errors also give a column.
5. **Reviewed the code with Go skills** from the `samber/cc-skills-golang` plugin (see below).

## Assumptions and decisions

- **Format:** a flat JSON array, modelled on the GitLab jobs API. `pipeline_id` sits at the top level and may be a string or a number. Unknown fields are ignored. GitLab's not-yet-run statuses (`manual`, `pending`, …) are accepted and have no timing.
- **Stage order** comes from start times, not from the order in the file.
- **Stage duration** runs from the earliest job start to the latest job finish, because the jobs in a stage run in parallel. Gaps between stages are reported separately as *wait*, so a slow stage isn't confused with one that was queueing.
- **Bottleneck:** the job that *finished last*, since that is the job that held the stage open.
- **Retries:** a retry is another entry with the same pipeline, stage and job name. Attempts are ordered by start time, and the final attempt decides the job's status. *Delay caused* = start of the final attempt − start of the first attempt.
- **"5 slowest jobs"** means individual runs. A retry attempt counts as its own run; nothing is added up per job name.
- **"Gain the most"** means the stage with the most total time across all pipelines. Stages run one after another, so every second saved comes straight off the pipeline. The reasons given are the stage's share of total time, its usual bottleneck, how much that job alone could save, and delay from retries.
- **Invalid input:** the whole file is rejected, with every problem listed at once, and the tool exits with `1`. Command-line mistakes exit with `2`.

## How I used AI

- I used **Claude Code** in the terminal as a pair programmer.
  - It wrote the code, tests and docs one step at a time.
  - I reviewed each step before moving on and committed it separately.
  - I also steered: I asked for the requirement checks that found the gaps above, reverted a change I didn't want, chose to batch the final fixes, and kept AI co-author lines out of commits.
- **Verification didn't rely on trusting the AI:**
  - the tests check numbers I worked out by hand from the sample;
  - a golden file pins the whole report, so any output change shows up as a diff;
  - I ran end-to-end checks on the built binary;
  - the tests also run with the race detector and on Go 1.22.
- **Go skills:** I installed the [`samber/cc-skills-golang`](https://github.com/samber/cc) plugin. The repo declares it in [`.claude/settings.json`](.claude/settings.json), and the three skills used are copied into [`.claude/skills/`](.claude/skills/) with their MIT license. I loaded `golang-cli`, `golang-error-handling` and `golang-testing` to review the code.
  - **They confirmed:** the standard `flag` package is right for a single-command tool; the exit codes, stdout/stderr split and use of `errors.Join` / `errors.As` all follow their rules.
  - **They raised five points,** listed under improvements below. **None has been applied yet.**

## What I would improve with more time (most valuable first)

1. **GitLab `needs:` (DAG) pipelines.** Find the critical path through job dependencies instead of assuming stages run strictly one after another. Many real pipelines use `needs:`.
2. **Fuzz-test the parser** (`FuzzParse`), since it reads untrusted files. Also add a golden test for the JSON output. Both came from the skills review.
3. **Summary view for large exports:** p50/p95 durations and a compact mode, so a week of hundreds of pipelines stays readable.
4. **Queue time per job**, e.g. GitLab's `queued_duration`, to separate a shortage of runners from slow jobs.
5. **Read directly from the GitLab API**, with project and date range, instead of needing an export.
6. **Small fixes from the skills review:**
   - add a `--version` flag;
   - wrap JSON syntax errors with `%w` so callers can inspect them;
   - name the subtests in `TestFmtDur` and `TestBar`.
