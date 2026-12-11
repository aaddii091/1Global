// Package analysis turns a flat list of jobs into a timing breakdown: where
// each pipeline spent its wall-clock time, stage by stage, which jobs were
// slowest, which failed or needed a retry, and which stage is worth speeding
// up first.
//
// The execution model it assumes (from the input spec):
//   - jobs in the same stage run in parallel, so a stage lasts from its
//     earliest job start to its latest job finish;
//   - stages run one after another, so their order is the order in which
//     they started, and any gap between two stages is time spent waiting
//     (queueing for a runner, approvals, etc.);
//   - a retry is another entry with the same pipeline, stage and job name;
//     attempts are ordered by start time.
package analysis

import (
	"cmp"
	"slices"
	"time"

	"pipetime/internal/model"
)

// Report is the full result of an analysis.
type Report struct {
	Pipelines      []PipelineReport // ordered by start time
	Stages         []StageSummary   // aggregate per stage name, in pipeline order
	SlowestJobs    []JobRun         // every job run that ran, longest first
	Failures       []FailedJob      // jobs with at least one failed attempt, in pipeline order
	Recommendation *Recommendation  // nil when no stage ran
	TotalWall      time.Duration    // sum of every pipeline's wall time
	TotalWait      time.Duration    // sum of every gap between stages
}

// PipelineReport is the timing of one pipeline.
type PipelineReport struct {
	ID         string
	Status     model.Status // combined status of its stages
	Start, End time.Time    // zero if no job ran
	Wall       time.Duration
	Busy       time.Duration // time with a stage running (sum of stage walls)
	Wait       time.Duration // time between stages (sum of stage waits)
	Stages     []StageReport // in execution order; stages that never ran come last
}

// JobRun is one attempt of a job. A job that was retried has several runs.
type JobRun struct {
	model.Job      // embedded: run.Name, run.Duration() etc. work directly
	Attempt   int  // 1 for the first try, 2 for the first retry, ...
	Final     bool // the last attempt, whose status is the job's outcome
}

// StageReport is the timing of one stage within one pipeline.
type StageReport struct {
	Name       string
	Status     model.Status  // combined from each job's final attempt
	Start, End time.Time     // zero if no job in the stage ran
	Wall       time.Duration // End - Start: how long the pipeline was in this stage
	Wait       time.Duration // gap between the previous stage's end and this stage's start
	JobTime    time.Duration // sum of all run durations; JobTime > Wall means parallelism helped
	Jobs       []JobRun      // grouped by job name, attempts of a job consecutive and in order
	Bottleneck *JobRun       // the run that finished last, i.e. the one that held the stage open
	// Slack is how much shorter the stage would have been if only the
	// bottleneck's job had been faster: the gap between the bottleneck's
	// finish and the latest finish of any other job in the stage.
	Slack time.Duration
}

// Ran reports whether any job in the stage produced a measurable window.
func (s StageReport) Ran() bool { return !s.Start.IsZero() }

// StageSummary aggregates one stage name across all pipelines.
type StageSummary struct {
	Name  string
	Runs  int           // pipelines in which this stage ran
	Total time.Duration // sum of the stage's wall time
	Avg   time.Duration
	Max   time.Duration
	Wait  time.Duration // total time spent waiting before this stage started
	Share float64       // Total / Report.TotalWall
}

// FailedJob is a job (in one pipeline) with at least one failed attempt.
type FailedJob struct {
	PipelineID     string
	Stage, Name    string
	Attempts       int
	FailedAttempts int
	FinalStatus    model.Status
	PassedOnRetry  bool          // failed first, final attempt succeeded
	FailedTime     time.Duration // total duration of the failed attempts
	RetryDelay     time.Duration // final start − first start: how much later the job finished because of the retries
}

// Recommendation names the stage that would gain the most from being made
// faster, with the evidence for it.
type Recommendation struct {
	Stage            StageSummary
	RunnerUp         *StageSummary // the next-biggest stage, for comparison
	Pipelines        int           // number of pipelines analysed
	BottleneckJob    string        // the job that most often held this stage open
	BottleneckRuns   int           // stage runs in which it was the bottleneck
	BottleneckSaving time.Duration // sum of Slack over those runs
	Retries          int           // jobs in this stage that passed only on retry
	RetryDelay       time.Duration // total delay those retries caused
}

// Analyze computes the report. It does not modify jobs.
func Analyze(jobs []model.Job) Report {
	var r Report

	ids, byPipeline := groupBy(jobs, func(j model.Job) string { return j.PipelineID })
	for _, id := range ids {
		r.Pipelines = append(r.Pipelines, analyzePipeline(id, byPipeline[id]))
	}
	slices.SortStableFunc(r.Pipelines, func(a, b PipelineReport) int {
		return cmpStart(a.Start, b.Start, a.ID, b.ID)
	})

	for _, p := range r.Pipelines {
		r.TotalWall += p.Wall
		r.TotalWait += p.Wait
	}
	r.Stages = summarizeStages(r.Pipelines, r.TotalWall)
	r.SlowestJobs = slowestJobs(r.Pipelines)
	r.Failures = findFailures(r.Pipelines)
	r.Recommendation = recommend(r.Stages, r.Pipelines, r.Failures)
	return r
}

// analyzePipeline builds the stage-by-stage breakdown of a single pipeline.
func analyzePipeline(id string, jobs []model.Job) PipelineReport {
	p := PipelineReport{ID: id}

	names, byStage := groupBy(jobs, func(j model.Job) string { return j.Stage })
	var statuses []model.Status
	for _, name := range names {
		s := analyzeStage(name, byStage[name])
		p.Stages = append(p.Stages, s)
		statuses = append(statuses, s.Status)
	}
	p.Status = combinedStatus(statuses)

	// Execution order = start order. Stages that never ran have a zero Start
	// and go last; the stable sort keeps them in the order they appeared.
	slices.SortStableFunc(p.Stages, func(a, b StageReport) int {
		return cmpStart(a.Start, b.Start, "", "")
	})

	// Walk the stages in order, measuring the gap since the previous one.
	var prevEnd time.Time
	for i := range p.Stages {
		s := &p.Stages[i] // pointer, so the assignments below stick
		if !s.Ran() {
			continue
		}
		if prevEnd.IsZero() {
			p.Start = s.Start
		} else if gap := s.Start.Sub(prevEnd); gap > 0 {
			// A negative gap would mean stages overlapped, which the
			// sequential-stage model rules out; treat it as no wait.
			s.Wait = gap
		}
		if s.End.After(prevEnd) {
			prevEnd = s.End
		}
		p.Busy += s.Wall
		p.Wait += s.Wait
	}
	p.End = prevEnd
	if !p.Start.IsZero() {
		p.Wall = p.End.Sub(p.Start)
	}
	return p
}

// analyzeStage measures one stage: its window, which run held it open, and
// how much it would shrink if that job were faster.
func analyzeStage(name string, jobs []model.Job) StageReport {
	s := StageReport{Name: name}

	// Number the attempts of each job. A job's outcome is its final attempt,
	// so a failure followed by a successful retry counts as success.
	jobNames, byJob := groupBy(jobs, func(j model.Job) string { return j.Name })
	var finals []model.Status
	for _, jn := range jobNames {
		tries := byJob[jn]
		slices.SortStableFunc(tries, func(a, b model.Job) int {
			return cmpStart(startOf(a), startOf(b), "", "")
		})
		for i, j := range tries {
			s.Jobs = append(s.Jobs, JobRun{Job: j, Attempt: i + 1, Final: i == len(tries)-1})
		}
		finals = append(finals, tries[len(tries)-1].Status)
	}
	s.Status = combinedStatus(finals)

	// Every attempt took real time, so all of them count towards the window.
	for i := range s.Jobs {
		j := &s.Jobs[i]
		if !j.Ran() {
			continue
		}
		s.JobTime += j.Duration()
		if s.Start.IsZero() || j.StartedAt.Before(s.Start) {
			s.Start = *j.StartedAt
		}
		// The bottleneck is the run that finished last; on a tie, the longer
		// one (it started earlier, so it was in the way for longer).
		if s.Bottleneck == nil || j.FinishedAt.After(s.End) ||
			(j.FinishedAt.Equal(s.End) && j.Duration() > s.Bottleneck.Duration()) {
			s.End = *j.FinishedAt
			s.Bottleneck = j
		}
	}
	if !s.Ran() {
		return s
	}
	s.Wall = s.End.Sub(s.Start)

	// Slack: the stage can only shrink until the next-latest *other* job
	// finishes. If the bottleneck is the only job, the whole stage is slack.
	var otherEnd time.Time
	for _, j := range s.Jobs {
		if j.Ran() && j.Name != s.Bottleneck.Name && j.FinishedAt.After(otherEnd) {
			otherEnd = *j.FinishedAt
		}
	}
	if otherEnd.IsZero() {
		s.Slack = s.Wall
	} else {
		s.Slack = s.End.Sub(otherEnd)
	}
	return s
}

// summarizeStages aggregates stages across pipelines. Stage order is the
// order in which names first appear while walking pipelines in order.
func summarizeStages(pipelines []PipelineReport, totalWall time.Duration) []StageSummary {
	var order []string
	byName := map[string]*StageSummary{}
	for _, p := range pipelines {
		for _, s := range p.Stages {
			sum, ok := byName[s.Name]
			if !ok {
				sum = &StageSummary{Name: s.Name}
				byName[s.Name] = sum
				order = append(order, s.Name)
			}
			if !s.Ran() {
				continue
			}
			sum.Runs++
			sum.Total += s.Wall
			sum.Wait += s.Wait
			sum.Max = max(sum.Max, s.Wall)
		}
	}

	out := make([]StageSummary, 0, len(order))
	for _, name := range order {
		sum := *byName[name]
		if sum.Runs > 0 {
			sum.Avg = sum.Total / time.Duration(sum.Runs)
		}
		if totalWall > 0 {
			sum.Share = float64(sum.Total) / float64(totalWall)
		}
		out = append(out, sum)
	}
	return out
}

// slowestJobs lists every run that has a duration, longest first. Each
// attempt is its own entry: a retry is a separate run that took real time.
func slowestJobs(pipelines []PipelineReport) []JobRun {
	var runs []JobRun
	for _, p := range pipelines {
		for _, s := range p.Stages {
			for _, j := range s.Jobs {
				if j.Ran() {
					runs = append(runs, j)
				}
			}
		}
	}
	slices.SortStableFunc(runs, func(a, b JobRun) int {
		return cmp.Or(
			cmp.Compare(b.Duration(), a.Duration()), // descending
			cmp.Compare(a.PipelineID, b.PipelineID),
			cmp.Compare(a.Stage, b.Stage),
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.Attempt, b.Attempt),
		)
	})
	return runs
}

// findFailures lists every job with a failed attempt, and whether a retry
// eventually made it pass.
func findFailures(pipelines []PipelineReport) []FailedJob {
	var out []FailedJob
	for _, p := range pipelines {
		for _, s := range p.Stages {
			for _, tries := range attemptGroups(s.Jobs) {
				f := FailedJob{PipelineID: p.ID, Stage: s.Name, Name: tries[0].Name, Attempts: len(tries)}
				for _, t := range tries {
					if t.Status == model.StatusFailed {
						f.FailedAttempts++
						f.FailedTime += t.Duration()
					}
				}
				if f.FailedAttempts == 0 {
					continue
				}
				first, final := tries[0], tries[len(tries)-1]
				f.FinalStatus = final.Status
				f.PassedOnRetry = final.Status == model.StatusSuccess
				if f.PassedOnRetry && first.StartedAt != nil && final.StartedAt != nil {
					f.RetryDelay = final.StartedAt.Sub(*first.StartedAt)
				}
				out = append(out, f)
			}
		}
	}
	return out
}

// recommend picks the stage with the most total wall time. Stages run one
// after another, so time saved in any stage comes straight off pipeline
// duration; the stage that takes the most time has the most to give.
func recommend(stages []StageSummary, pipelines []PipelineReport, failures []FailedJob) *Recommendation {
	var best, second *StageSummary
	for i := range stages {
		s := &stages[i]
		switch {
		case best == nil || s.Total > best.Total:
			best, second = s, best
		case second == nil || s.Total > second.Total:
			second = s
		}
	}
	if best == nil || best.Total == 0 {
		return nil
	}
	rec := &Recommendation{Stage: *best, Pipelines: len(pipelines)}
	if second != nil && second.Total > 0 {
		ru := *second
		rec.RunnerUp = &ru
	}

	// Which job held this stage open most often, and how much faster the
	// stage would be if that job alone were faster.
	var order []string
	counts := map[string]int{}
	saving := map[string]time.Duration{}
	for _, p := range pipelines {
		for _, s := range p.Stages {
			if s.Name != best.Name || s.Bottleneck == nil {
				continue
			}
			n := s.Bottleneck.Name
			if counts[n] == 0 {
				order = append(order, n)
			}
			counts[n]++
			saving[n] += s.Slack
		}
	}
	for _, n := range order {
		if counts[n] > rec.BottleneckRuns || (counts[n] == rec.BottleneckRuns && saving[n] > rec.BottleneckSaving) {
			rec.BottleneckJob, rec.BottleneckRuns, rec.BottleneckSaving = n, counts[n], saving[n]
		}
	}

	for _, f := range failures {
		if f.Stage == best.Name && f.PassedOnRetry {
			rec.Retries++
			rec.RetryDelay += f.RetryDelay
		}
	}
	return rec
}

// attemptGroups splits a stage's runs into one slice per job. It relies on
// analyzeStage keeping the attempts of each job consecutive.
func attemptGroups(runs []JobRun) [][]JobRun {
	var groups [][]JobRun
	for i := 0; i < len(runs); {
		k := i + 1
		for k < len(runs) && runs[k].Name == runs[i].Name {
			k++
		}
		groups = append(groups, runs[i:k])
		i = k
	}
	return groups
}

// combinedStatus rolls statuses up into one, most significant first:
// running > failed > canceled > success > skipped and not-started statuses
// (manual, pending, ...). Among equals, the first one seen wins, so a stage
// holding only a manual job reads "manual".
func combinedStatus(statuses []model.Status) model.Status {
	rank := map[model.Status]int{ // statuses not listed rank 0
		model.StatusSuccess:  1,
		model.StatusCanceled: 2,
		model.StatusFailed:   3,
		model.StatusRunning:  4,
	}
	if len(statuses) == 0 {
		return model.StatusSkipped
	}
	best := statuses[0]
	for _, s := range statuses[1:] {
		if rank[s] > rank[best] {
			best = s
		}
	}
	return best
}

// groupBy splits jobs by key, returning keys in first-appearance order so
// output never depends on Go's random map iteration.
func groupBy(jobs []model.Job, key func(model.Job) string) ([]string, map[string][]model.Job) {
	var keys []string
	groups := map[string][]model.Job{}
	for _, j := range jobs {
		k := key(j)
		if _, seen := groups[k]; !seen {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], j)
	}
	return keys, groups
}

// startOf returns a job's start time, or the zero time if it never started.
func startOf(j model.Job) time.Time {
	if j.StartedAt == nil {
		return time.Time{}
	}
	return *j.StartedAt
}

// cmpStart orders by start time with zero (never started) last, then by id.
func cmpStart(a, b time.Time, idA, idB string) int {
	switch {
	case a.IsZero() && b.IsZero():
		return cmp.Compare(idA, idB)
	case a.IsZero():
		return 1
	case b.IsZero():
		return -1
	}
	return cmp.Or(a.Compare(b), cmp.Compare(idA, idB))
}
