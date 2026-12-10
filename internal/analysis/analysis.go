// Package analysis turns a flat list of jobs into a timing breakdown: where
// each pipeline spent its wall-clock time, stage by stage, and where all
// pipelines spend their time in aggregate.
//
// The execution model it assumes (from the input spec):
//   - jobs in the same stage run in parallel, so a stage lasts from its
//     earliest job start to its latest job finish;
//   - stages run one after another, so their order is the order in which
//     they started, and any gap between two stages is time spent waiting
//     (queueing for a runner, approvals, etc.).
package analysis

import (
	"cmp"
	"slices"
	"time"

	"pipetime/internal/model"
)

// Report is the full result of an analysis.
type Report struct {
	Pipelines []PipelineReport // ordered by start time
	Stages    []StageSummary   // aggregate per stage name, in pipeline order
	Jobs      []JobSummary     // aggregate per (stage, job name), most total time first
	TotalWall time.Duration    // sum of every pipeline's wall time
	TotalWait time.Duration    // sum of every gap between stages
}

// PipelineReport is the timing of one pipeline.
type PipelineReport struct {
	ID         string
	Status     model.Status // combined status of its jobs
	Start, End time.Time    // zero if no job ran
	Wall       time.Duration
	Busy       time.Duration // time with at least one stage running (sum of stage walls)
	Wait       time.Duration // time between stages (sum of stage waits)
	Stages     []StageReport // in execution order; stages that never ran come last
}

// StageReport is the timing of one stage within one pipeline.
type StageReport struct {
	Name       string
	Status     model.Status
	Start, End time.Time     // zero if no job in the stage ran
	Wall       time.Duration // End - Start: how long the pipeline was in this stage
	Wait       time.Duration // gap between the previous stage's end and this stage's start
	JobTime    time.Duration // sum of job durations; JobTime > Wall means parallelism helped
	Jobs       []model.Job
	Bottleneck *model.Job // the job that finished last, i.e. the one that held the stage open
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

// JobSummary aggregates one job (identified by stage + name) across pipelines.
type JobSummary struct {
	Stage, Name string
	Runs        int
	Total       time.Duration
	Avg         time.Duration
	Max         time.Duration
	Bottlenecks int // how many pipelines this job was its stage's bottleneck in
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
	r.Jobs = summarizeJobs(r.Pipelines)
	return r
}

// analyzePipeline builds the stage-by-stage breakdown of a single pipeline.
func analyzePipeline(id string, jobs []model.Job) PipelineReport {
	p := PipelineReport{ID: id, Status: combinedStatus(jobs)}

	names, byStage := groupBy(jobs, func(j model.Job) string { return j.Stage })
	for _, name := range names {
		p.Stages = append(p.Stages, analyzeStage(name, byStage[name]))
	}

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

// analyzeStage measures one stage: its window and which job held it open.
func analyzeStage(name string, jobs []model.Job) StageReport {
	s := StageReport{Name: name, Status: combinedStatus(jobs), Jobs: jobs}
	for i := range s.Jobs {
		j := &s.Jobs[i]
		if !j.Ran() {
			continue
		}
		s.JobTime += j.Duration()
		if s.Start.IsZero() || j.StartedAt.Before(s.Start) {
			s.Start = *j.StartedAt
		}
		// The bottleneck is the job that finished last; on a tie, the longer
		// one (it started earlier, so it was in the way for longer).
		if s.Bottleneck == nil || j.FinishedAt.After(s.End) ||
			(j.FinishedAt.Equal(s.End) && j.Duration() > s.Bottleneck.Duration()) {
			s.End = *j.FinishedAt
			s.Bottleneck = j
		}
	}
	if s.Ran() {
		s.Wall = s.End.Sub(s.Start)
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

// summarizeJobs aggregates jobs across pipelines, most total time first.
func summarizeJobs(pipelines []PipelineReport) []JobSummary {
	type key struct{ stage, name string }
	byKey := map[key]*JobSummary{}
	for _, p := range pipelines {
		for _, s := range p.Stages {
			for i := range s.Jobs {
				j := &s.Jobs[i]
				if !j.Ran() {
					continue
				}
				k := key{j.Stage, j.Name}
				sum, ok := byKey[k]
				if !ok {
					sum = &JobSummary{Stage: j.Stage, Name: j.Name}
					byKey[k] = sum
				}
				sum.Runs++
				sum.Total += j.Duration()
				sum.Max = max(sum.Max, j.Duration())
				if j == s.Bottleneck { // same element, so pointer equality is exact
					sum.Bottlenecks++
				}
			}
		}
	}

	out := make([]JobSummary, 0, len(byKey))
	for _, sum := range byKey {
		sum.Avg = sum.Total / time.Duration(sum.Runs)
		out = append(out, *sum)
	}
	// Maps iterate in random order, so the sort must be fully deterministic.
	slices.SortFunc(out, func(a, b JobSummary) int {
		return cmp.Or(
			cmp.Compare(b.Total, a.Total), // descending
			cmp.Compare(a.Stage, b.Stage),
			cmp.Compare(a.Name, b.Name),
		)
	})
	return out
}

// combinedStatus rolls job statuses up into one, most significant first:
// running > failed > canceled > success > skipped.
func combinedStatus(jobs []model.Job) model.Status {
	rank := map[model.Status]int{
		model.StatusSkipped:  0,
		model.StatusSuccess:  1,
		model.StatusCanceled: 2,
		model.StatusFailed:   3,
		model.StatusRunning:  4,
	}
	best := model.StatusSkipped
	for _, j := range jobs {
		if rank[j.Status] > rank[best] {
			best = j.Status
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
