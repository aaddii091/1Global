// Package model defines the input format — a JSON array of CI jobs — and
// loads it from disk with validation. It knows nothing about stages running
// in parallel or in sequence; that interpretation lives in package analysis.
package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Status is the final (or current) state of a job.
type Status string

const (
	StatusSuccess  Status = "success"
	StatusFailed   Status = "failed"
	StatusCanceled Status = "canceled"
	StatusSkipped  Status = "skipped"
	StatusRunning  Status = "running"
)

// Job is one entry of the input file. Extra JSON fields are ignored, so
// exports from real CI systems can carry more data than we need.
//
// The timestamps are pointers because JSON null is meaningful: a skipped job
// never started, and a running job has not finished.
type Job struct {
	PipelineID string     `json:"pipeline_id"`
	Name       string     `json:"name"`
	Stage      string     `json:"stage"`
	Status     Status     `json:"status"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// Ran reports whether the job has both timestamps, i.e. it occupied a
// time window that can be measured.
func (j Job) Ran() bool {
	return j.StartedAt != nil && j.FinishedAt != nil
}

// Duration is how long the job ran. It is zero for jobs that did not run.
func (j Job) Duration() time.Duration {
	if !j.Ran() {
		return 0
	}
	return j.FinishedAt.Sub(*j.StartedAt)
}

// Load reads and validates the job file at path.
func Load(path string) ([]Job, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	jobs, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return jobs, nil
}

// Parse decodes and validates raw JSON. It is separate from Load so tests can
// feed it inline JSON without touching the filesystem.
func Parse(data []byte) ([]Job, error) {
	var jobs []Job
	if err := json.Unmarshal(data, &jobs); err != nil {
		return nil, fmt.Errorf("invalid JSON (expected an array of jobs): %w", err)
	}
	if len(jobs) == 0 {
		return nil, errors.New("input contains no jobs")
	}

	// Collect every problem instead of stopping at the first one, so a user
	// fixing a large file sees all mistakes in one run.
	var errs []error
	for i, j := range jobs {
		if err := j.validate(); err != nil {
			errs = append(errs, fmt.Errorf("jobs[%d] (pipeline %q, job %q): %w", i, j.PipelineID, j.Name, err))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return jobs, nil
}

// validate checks a single job for missing fields and impossible timestamps.
func (j Job) validate() error {
	switch {
	case j.PipelineID == "":
		return errors.New("pipeline_id is required")
	case j.Name == "":
		return errors.New("name is required")
	case j.Stage == "":
		return errors.New("stage is required")
	}

	switch j.Status {
	case StatusSuccess, StatusFailed:
		// A job that reached a final result must have run.
		if !j.Ran() {
			return fmt.Errorf("status %q requires both started_at and finished_at", j.Status)
		}
	case StatusRunning:
		if j.StartedAt == nil || j.FinishedAt != nil {
			return errors.New(`status "running" requires started_at and a null finished_at`)
		}
	case StatusCanceled, StatusSkipped:
		// May or may not have started; the consistency check below applies.
	default:
		return fmt.Errorf("unknown status %q (want success, failed, canceled, skipped or running)", j.Status)
	}

	if j.FinishedAt != nil && j.StartedAt == nil {
		return errors.New("finished_at is set but started_at is null")
	}
	if j.Ran() && j.FinishedAt.Before(*j.StartedAt) {
		return errors.New("finished_at is before started_at")
	}
	return nil
}
