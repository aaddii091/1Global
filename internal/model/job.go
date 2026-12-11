// Package model defines the input format — a JSON array of CI jobs — and
// loads it from disk with validation. It knows nothing about stages running
// in parallel or in sequence; that interpretation lives in package analysis.
package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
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

	// Jobs that have not run (yet). GitLab exports contain these, e.g. a
	// deploy job waiting for someone to press "play" is "manual".
	StatusCreated            Status = "created"
	StatusPending            Status = "pending"
	StatusPreparing          Status = "preparing"
	StatusWaitingForResource Status = "waiting_for_resource"
	StatusScheduled          Status = "scheduled"
	StatusManual             Status = "manual"
)

// knownStatuses lists every accepted status, in the order error messages show them.
var knownStatuses = []Status{
	StatusSuccess, StatusFailed, StatusCanceled, StatusSkipped, StatusRunning,
	StatusCreated, StatusPending, StatusPreparing, StatusWaitingForResource, StatusScheduled, StatusManual,
}

// NotStarted reports whether s means the job is still waiting to run.
func (s Status) NotStarted() bool {
	switch s {
	case StatusCreated, StatusPending, StatusPreparing, StatusWaitingForResource, StatusScheduled, StatusManual:
		return true
	}
	return false
}

// Job is one entry of the input file, after parsing.
//
// The timestamps are pointers because "no value" is meaningful: a skipped
// job never started, and a running job has not finished.
type Job struct {
	PipelineID string
	Name       string
	Stage      string
	Status     Status
	StartedAt  *time.Time
	FinishedAt *time.Time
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
//
// Parsing happens in two passes so every error can say where it is:
//  1. the whole document must be a JSON array: syntax errors are reported
//     with a line and column;
//  2. each element is then parsed field by field: errors are reported with
//     the job's line, its index and, when known, its pipeline and name.
func Parse(data []byte) ([]Job, error) {
	var elems []json.RawMessage
	if err := json.Unmarshal(data, &elems); err != nil {
		return nil, documentError(data, err)
	}
	if len(elems) == 0 {
		return nil, errors.New("input contains no jobs")
	}
	lines := elementLines(data, len(elems))

	// Collect every problem instead of stopping at the first one, so a user
	// fixing a large file sees all mistakes in one run.
	jobs := make([]Job, 0, len(elems))
	var errs []error
	for i, raw := range elems {
		j, err := parseJob(raw)
		if err == nil {
			err = j.validate()
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("line %d: jobs[%d] (pipeline %q, job %q): %w", lines[i], i, j.PipelineID, j.Name, err))
			continue
		}
		jobs = append(jobs, j)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return jobs, nil
}

// rawJob holds each field undecoded, so each one can be checked separately.
// Fields not listed here (runner, ref, ...) are ignored, so exports from real
// CI systems can carry more data than we need.
// It also lets an error name the field that is wrong.
type rawJob struct {
	PipelineID json.RawMessage `json:"pipeline_id"`
	Name       json.RawMessage `json:"name"`
	Stage      json.RawMessage `json:"stage"`
	Status     json.RawMessage `json:"status"`
	StartedAt  json.RawMessage `json:"started_at"`
	FinishedAt json.RawMessage `json:"finished_at"`
}

// parseJob converts one array element into a Job. On error it still returns
// the fields parsed so far, so the message can name the pipeline and job.
func parseJob(raw json.RawMessage) (Job, error) {
	var j Job
	if kind := kindOf(raw); kind != "object" {
		return j, fmt.Errorf("expected a job object, got %s", kind)
	}
	var r rawJob
	if err := json.Unmarshal(raw, &r); err != nil {
		return j, err
	}

	// Identifying fields first, so later errors can name the job.
	var err error
	if j.PipelineID, err = idField("pipeline_id", r.PipelineID); err != nil {
		return j, err
	}
	if j.Name, err = stringField("name", r.Name); err != nil {
		return j, err
	}
	if j.Stage, err = stringField("stage", r.Stage); err != nil {
		return j, err
	}
	status, err := stringField("status", r.Status)
	if err != nil {
		return j, err
	}
	j.Status = Status(status)
	if j.StartedAt, err = timeField("started_at", r.StartedAt); err != nil {
		return j, err
	}
	if j.FinishedAt, err = timeField("finished_at", r.FinishedAt); err != nil {
		return j, err
	}
	return j, nil
}

// validate checks a parsed job for missing fields and impossible timestamps.
func (j Job) validate() error {
	switch {
	case j.PipelineID == "":
		return errors.New("pipeline_id is required")
	case j.Name == "":
		return errors.New("name is required")
	case j.Stage == "":
		return errors.New("stage is required")
	case j.Status == "":
		return errors.New("status is required")
	}

	switch {
	case j.Status == StatusSuccess || j.Status == StatusFailed:
		// A job that reached a final result must have run.
		if !j.Ran() {
			return fmt.Errorf("status %q requires both started_at and finished_at", j.Status)
		}
	case j.Status == StatusRunning:
		if j.StartedAt == nil || j.FinishedAt != nil {
			return errors.New(`status "running" requires started_at and a null finished_at`)
		}
	case j.Status.NotStarted():
		if j.FinishedAt != nil {
			return fmt.Errorf("status %q means the job has not finished, so finished_at must be null", j.Status)
		}
	case j.Status == StatusCanceled || j.Status == StatusSkipped:
		// May or may not have started; the consistency check below applies.
	default:
		names := make([]string, len(knownStatuses))
		for i, s := range knownStatuses {
			names[i] = string(s)
		}
		return fmt.Errorf("unknown status %q (want one of: %s)", j.Status, strings.Join(names, ", "))
	}

	if j.FinishedAt != nil && j.StartedAt == nil {
		return errors.New("finished_at is set but started_at is null")
	}
	if j.Ran() && j.FinishedAt.Before(*j.StartedAt) {
		return fmt.Errorf("finished_at (%s) is before started_at (%s)",
			j.FinishedAt.Format(time.RFC3339), j.StartedAt.Format(time.RFC3339))
	}
	return nil
}

// absent reports whether a field is missing or JSON null.
func absent(raw json.RawMessage) bool {
	return len(raw) == 0 || kindOf(raw) == "null"
}

// stringField decodes a string field. Absent fields give "", and the
// "required" checks in validate report them.
func stringField(name string, raw json.RawMessage) (string, error) {
	if absent(raw) {
		return "", nil
	}
	if kind := kindOf(raw); kind != "string" {
		return "", fmt.Errorf("%s: must be a string, got %s", name, kind)
	}
	var s string
	err := json.Unmarshal(raw, &s)
	return s, err
}

// idField accepts a string or a number, since GitLab uses numeric IDs.
func idField(name string, raw json.RawMessage) (string, error) {
	if !absent(raw) && kindOf(raw) == "number" {
		var n json.Number
		err := json.Unmarshal(raw, &n)
		return n.String(), err
	}
	s, err := stringField(name, raw)
	if err != nil {
		return "", fmt.Errorf("%s: must be a string or a number, got %s", name, kindOf(raw))
	}
	return s, nil
}

// timeField decodes an RFC 3339 timestamp; missing or null gives nil.
func timeField(name string, raw json.RawMessage) (*time.Time, error) {
	if absent(raw) {
		return nil, nil
	}
	if kind := kindOf(raw); kind != "string" {
		return nil, fmt.Errorf("%s: must be an RFC 3339 time string or null, got %s", name, kind)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, fmt.Errorf("%s: %q is not an RFC 3339 time (e.g. 2026-12-01T10:00:00Z)", name, s)
	}
	return &t, nil
}

// kindOf names the JSON type of a raw value from its first character.
func kindOf(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "nothing"
	}
	switch raw[0] {
	case '{':
		return "object"
	case '[':
		return "array"
	case '"':
		return "string"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	}
	return "number"
}

// documentError turns a whole-document decoding error into a message that
// says where the problem is.
func documentError(data []byte, err error) error {
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		// Offset counts the bytes read, including the offending one.
		return fmt.Errorf("invalid JSON at %s: %v", position(data, int(syntax.Offset)-1), syntax)
	case errors.As(err, &typ):
		return fmt.Errorf("expected a JSON array of jobs, got %s", typ.Value)
	}
	return fmt.Errorf("invalid JSON: %w", err)
}

// position converts a byte offset into "line L, column C" (both 1-based).
func position(data []byte, offset int) string {
	offset = min(max(offset, 0), len(data))
	line := 1 + bytes.Count(data[:offset], []byte("\n"))
	col := offset - bytes.LastIndexByte(data[:offset], '\n')
	return fmt.Sprintf("line %d, column %d", line, col)
}

// elementLines returns the line on which each array element starts. It runs
// only after the document is known to be valid, so it cannot fail midway.
func elementLines(data []byte, n int) []int {
	lines := make([]int, n)
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil { // the opening '['
		return lines
	}
	for i := 0; i < n && dec.More(); i++ {
		// InputOffset is just after the previous token; skip the comma and
		// whitespace to reach the element's first character.
		off := int(dec.InputOffset())
		for off < len(data) && strings.IndexByte(", \t\r\n", data[off]) >= 0 {
			off++
		}
		lines[i] = 1 + bytes.Count(data[:off], []byte("\n"))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			break
		}
	}
	return lines
}
