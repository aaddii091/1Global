package report

import (
	"encoding/json"
	"io"
	"time"

	"pipetime/internal/analysis"
)

// The JSON output uses its own types rather than encoding analysis.Report
// directly. That keeps the output a stable, documented contract (snake_case
// keys, durations in seconds) that doesn't change whenever an internal struct
// does. time.Duration would otherwise encode as raw nanoseconds.
//
// The top-level keys mirror the text report's sections:
// pipelines (1), slowest_jobs (2), failed_jobs (3), recommendation (4).

type jsonReport struct {
	TotalWallSeconds float64             `json:"total_wall_seconds"`
	TotalWaitSeconds float64             `json:"total_wait_seconds"`
	Stages           []jsonStageSum      `json:"stages"`
	Pipelines        []jsonPipeline      `json:"pipelines"`
	SlowestJobs      []jsonJobRun        `json:"slowest_jobs"`
	FailedJobs       []jsonFailedJob     `json:"failed_jobs"`
	Recommendation   *jsonRecommendation `json:"recommendation"`
}

type jsonStageSum struct {
	Name         string  `json:"name"`
	Runs         int     `json:"runs"`
	TotalSeconds float64 `json:"total_seconds"`
	AvgSeconds   float64 `json:"avg_seconds"`
	MaxSeconds   float64 `json:"max_seconds"`
	WaitSeconds  float64 `json:"wait_seconds"`
	Share        float64 `json:"share"`
}

type jsonPipeline struct {
	ID          string      `json:"id"`
	Status      string      `json:"status"`
	StartedAt   *time.Time  `json:"started_at"`
	FinishedAt  *time.Time  `json:"finished_at"`
	WallSeconds float64     `json:"wall_seconds"`
	BusySeconds float64     `json:"busy_seconds"`
	WaitSeconds float64     `json:"wait_seconds"`
	Stages      []jsonStage `json:"stages"`
}

type jsonStage struct {
	Name         string     `json:"name"`
	Status       string     `json:"status"`
	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	WallSeconds  float64    `json:"wall_seconds"`
	WaitSeconds  float64    `json:"wait_seconds"`
	JobSeconds   float64    `json:"job_seconds"`
	Bottleneck   *string    `json:"bottleneck"`
	SlackSeconds float64    `json:"slack_seconds"`
}

type jsonJobRun struct {
	PipelineID      string     `json:"pipeline_id"`
	Stage           string     `json:"stage"`
	Name            string     `json:"name"`
	Attempt         int        `json:"attempt"`
	Status          string     `json:"status"`
	StartedAt       *time.Time `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at"`
	DurationSeconds float64    `json:"duration_seconds"`
}

type jsonFailedJob struct {
	PipelineID        string  `json:"pipeline_id"`
	Stage             string  `json:"stage"`
	Name              string  `json:"name"`
	Attempts          int     `json:"attempts"`
	FailedAttempts    int     `json:"failed_attempts"`
	FinalStatus       string  `json:"final_status"`
	PassedOnRetry     bool    `json:"passed_on_retry"`
	FailedRunSeconds  float64 `json:"failed_run_seconds"`
	RetryDelaySeconds float64 `json:"retry_delay_seconds"`
}

type jsonRecommendation struct {
	Stage                   string   `json:"stage"`
	TotalSeconds            float64  `json:"total_seconds"`
	Share                   float64  `json:"share"`
	BottleneckJob           string   `json:"bottleneck_job"`
	BottleneckRuns          int      `json:"bottleneck_runs"`
	BottleneckSavingSeconds float64  `json:"bottleneck_saving_seconds"`
	Retries                 int      `json:"retries"`
	RetryDelaySeconds       float64  `json:"retry_delay_seconds"`
	Reasons                 []string `json:"reasons"`
}

// RenderJSON writes the report as indented JSON.
func RenderJSON(w io.Writer, r analysis.Report, opts Options) error {
	out := jsonReport{
		TotalWallSeconds: r.TotalWall.Seconds(),
		TotalWaitSeconds: r.TotalWait.Seconds(),
		// Non-nil empty slices encode as [] rather than null.
		Stages:      []jsonStageSum{},
		Pipelines:   []jsonPipeline{},
		SlowestJobs: []jsonJobRun{},
		FailedJobs:  []jsonFailedJob{},
	}
	for _, s := range r.Stages {
		out.Stages = append(out.Stages, jsonStageSum{
			Name: s.Name, Runs: s.Runs, Share: s.Share,
			TotalSeconds: s.Total.Seconds(), AvgSeconds: s.Avg.Seconds(),
			MaxSeconds: s.Max.Seconds(), WaitSeconds: s.Wait.Seconds(),
		})
	}

	for _, p := range r.Pipelines {
		jp := jsonPipeline{
			ID: p.ID, Status: string(p.Status),
			StartedAt: timePtr(p.Start), FinishedAt: timePtr(p.End),
			WallSeconds: p.Wall.Seconds(), BusySeconds: p.Busy.Seconds(), WaitSeconds: p.Wait.Seconds(),
			Stages: []jsonStage{},
		}
		for _, s := range p.Stages {
			js := jsonStage{
				Name: s.Name, Status: string(s.Status),
				StartedAt: timePtr(s.Start), FinishedAt: timePtr(s.End),
				WallSeconds: s.Wall.Seconds(), WaitSeconds: s.Wait.Seconds(),
				JobSeconds: s.JobTime.Seconds(), SlackSeconds: s.Slack.Seconds(),
			}
			if s.Bottleneck != nil {
				js.Bottleneck = &s.Bottleneck.Name
			}
			jp.Stages = append(jp.Stages, js)
		}
		out.Pipelines = append(out.Pipelines, jp)
	}

	runs := r.SlowestJobs
	if opts.TopJobs > 0 {
		runs = runs[:min(opts.TopJobs, len(runs))]
	}
	for _, j := range runs {
		out.SlowestJobs = append(out.SlowestJobs, jsonJobRun{
			PipelineID: j.PipelineID, Stage: j.Stage, Name: j.Name, Attempt: j.Attempt,
			Status: string(j.Status), StartedAt: j.StartedAt, FinishedAt: j.FinishedAt,
			DurationSeconds: j.Duration().Seconds(),
		})
	}

	for _, f := range r.Failures {
		out.FailedJobs = append(out.FailedJobs, jsonFailedJob{
			PipelineID: f.PipelineID, Stage: f.Stage, Name: f.Name,
			Attempts: f.Attempts, FailedAttempts: f.FailedAttempts,
			FinalStatus: string(f.FinalStatus), PassedOnRetry: f.PassedOnRetry,
			FailedRunSeconds: f.FailedTime.Seconds(), RetryDelaySeconds: f.RetryDelay.Seconds(),
		})
	}

	if rec := r.Recommendation; rec != nil {
		out.Recommendation = &jsonRecommendation{
			Stage: rec.Stage.Name, TotalSeconds: rec.Stage.Total.Seconds(), Share: rec.Stage.Share,
			BottleneckJob: rec.BottleneckJob, BottleneckRuns: rec.BottleneckRuns,
			BottleneckSavingSeconds: rec.BottleneckSaving.Seconds(),
			Retries:                 rec.Retries, RetryDelaySeconds: rec.RetryDelay.Seconds(),
			Reasons: Reasons(*rec),
		}
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// timePtr turns the zero time (stage or pipeline never ran) into JSON null.
func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
