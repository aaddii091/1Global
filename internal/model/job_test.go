package model

import (
	"strings"
	"testing"
	"time"
)

func TestLoadSample(t *testing.T) {
	jobs, err := Load("../../testdata/sample.json")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(jobs) != 15 {
		t.Fatalf("got %d jobs, want 15", len(jobs))
	}

	pipelines := map[string]bool{}
	for _, j := range jobs {
		pipelines[j.PipelineID] = true
	}
	if len(pipelines) != 3 {
		t.Errorf("got %d pipelines, want 3", len(pipelines))
	}

	// The skipped deploy in pipeline 1002 has null timestamps.
	skipped := jobs[9]
	if skipped.Status != StatusSkipped || skipped.StartedAt != nil || skipped.Ran() {
		t.Errorf("jobs[9] = %+v, want a skipped job that never ran", skipped)
	}

	// compile in pipeline 1001 ran 10:00:00 -> 10:04:30.
	if got, want := jobs[0].Duration(), 4*time.Minute+30*time.Second; got != want {
		t.Errorf("compile duration = %v, want %v", got, want)
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	// valid is a correct job; each case swaps in one broken field.
	const valid = `"pipeline_id":"1","name":"a","stage":"s"`
	const times = `"started_at":"2026-01-01T10:00:00Z","finished_at":"2026-01-01T10:05:00Z"`

	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{"not JSON", `{oops`, "invalid JSON"},
		{"object instead of array", `{"jobs":[]}`, "invalid JSON"},
		{"empty array", `[]`, "no jobs"},
		{"missing pipeline_id", `[{"name":"a","stage":"s","status":"skipped"}]`, "pipeline_id is required"},
		{"missing stage", `[{"pipeline_id":"1","name":"a","status":"skipped"}]`, "stage is required"},
		{"unknown status", `[{` + valid + `,"status":"exploded",` + times + `}]`, `unknown status "exploded"`},
		{"success without times", `[{` + valid + `,"status":"success"}]`, "requires both started_at and finished_at"},
		{"running with finish", `[{` + valid + `,"status":"running",` + times + `}]`, `"running" requires`},
		{"finish without start", `[{` + valid + `,"status":"canceled","finished_at":"2026-01-01T10:00:00Z"}]`, "started_at is null"},
		{"finish before start", `[{` + valid + `,"status":"success","started_at":"2026-01-01T10:05:00Z","finished_at":"2026-01-01T10:00:00Z"}]`, "before started_at"},
		{"bad timestamp", `[{` + valid + `,"status":"success","started_at":"yesterday","finished_at":"2026-01-01T10:00:00Z"}]`, "invalid JSON"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.input))
			if err == nil {
				t.Fatalf("expected an error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseReportsAllErrors(t *testing.T) {
	input := `[
		{"pipeline_id":"1","name":"a","stage":"s","status":"bogus"},
		{"pipeline_id":"1","name":"b","stage":"s","status":"skipped"},
		{"pipeline_id":"","name":"c","stage":"s","status":"skipped"}
	]`
	_, err := Parse([]byte(input))
	if err == nil {
		t.Fatal("expected errors, got nil")
	}
	msg := err.Error()
	// jobs[0] and jobs[2] are broken; jobs[1] is fine and must not be mentioned.
	if !strings.Contains(msg, "jobs[0]") || !strings.Contains(msg, "jobs[2]") || strings.Contains(msg, "jobs[1]") {
		t.Errorf("error should name jobs[0] and jobs[2] only, got:\n%s", msg)
	}
}

func TestParseIgnoresExtraFields(t *testing.T) {
	input := `[{"pipeline_id":"1","name":"a","stage":"s","status":"skipped","runner":"linux-xl","ref":"main"}]`
	if _, err := Parse([]byte(input)); err != nil {
		t.Fatalf("extra fields should be ignored, got: %v", err)
	}
}
