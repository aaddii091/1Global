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

type jsonReport struct {
	TotalWallSeconds float64        `json:"total_wall_seconds"`
	TotalWaitSeconds float64        `json:"total_wait_seconds"`
	Stages           []jsonStageSum `json:"stages"`
	Jobs             []jsonJobSum   `json:"jobs"`
	Pipelines        []jsonPipeline `json:"pipelines"`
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

type jsonJobSum struct {
	Stage        string  `json:"stage"`
	Name         string  `json:"name"`
	Runs         int     `json:"runs"`
	TotalSeconds float64 `json:"total_seconds"`
	AvgSeconds   float64 `json:"avg_seconds"`
	MaxSeconds   float64 `json:"max_seconds"`
	Bottlenecks  int     `json:"bottlenecks"`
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
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	StartedAt   *time.Time `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at"`
	WallSeconds float64    `json:"wall_seconds"`
	WaitSeconds float64    `json:"wait_seconds"`
	JobSeconds  float64    `json:"job_seconds"`
	Bottleneck  *string    `json:"bottleneck"`
}

// RenderJSON writes the report as indented JSON.
func RenderJSON(w io.Writer, r analysis.Report, opts Options) error {
	out := jsonReport{
		TotalWallSeconds: r.TotalWall.Seconds(),
		TotalWaitSeconds: r.TotalWait.Seconds(),
		// Non-nil empty slices encode as [] rather than null.
		Stages:    []jsonStageSum{},
		Jobs:      []jsonJobSum{},
		Pipelines: []jsonPipeline{},
	}
	for _, s := range r.Stages {
		out.Stages = append(out.Stages, jsonStageSum{
			Name: s.Name, Runs: s.Runs, Share: s.Share,
			TotalSeconds: s.Total.Seconds(), AvgSeconds: s.Avg.Seconds(),
			MaxSeconds: s.Max.Seconds(), WaitSeconds: s.Wait.Seconds(),
		})
	}
	jobs := r.Jobs
	if opts.TopJobs > 0 && opts.TopJobs < len(jobs) {
		jobs = jobs[:opts.TopJobs]
	}
	for _, j := range jobs {
		out.Jobs = append(out.Jobs, jsonJobSum{
			Stage: j.Stage, Name: j.Name, Runs: j.Runs, Bottlenecks: j.Bottlenecks,
			TotalSeconds: j.Total.Seconds(), AvgSeconds: j.Avg.Seconds(), MaxSeconds: j.Max.Seconds(),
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
				WallSeconds: s.Wall.Seconds(), WaitSeconds: s.Wait.Seconds(), JobSeconds: s.JobTime.Seconds(),
			}
			if s.Bottleneck != nil {
				js.Bottleneck = &s.Bottleneck.Name
			}
			jp.Stages = append(jp.Stages, js)
		}
		out.Pipelines = append(out.Pipelines, jp)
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
