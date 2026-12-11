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
	if len(jobs) != 21 {
		t.Fatalf("got %d jobs, want 21", len(jobs))
	}

	pipelines := map[string]bool{}
	for _, j := range jobs {
		pipelines[j.PipelineID] = true
	}
	if len(pipelines) != 4 {
		t.Errorf("got %d pipelines, want 4", len(pipelines))
	}

	// A retry is simply a second entry for the same pipeline, stage and job.
	if a, b := jobs[18], jobs[19]; a.PipelineID != b.PipelineID || a.Name != b.Name || a.Status != StatusFailed || b.Status != StatusSuccess {
		t.Errorf("jobs[18..19] should be a failed attempt and its successful retry, got %+v / %+v", a, b)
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
		// Whole-document problems: say where.
		{"not JSON", `{oops`, "invalid JSON at line 1, column 2"},
		{"empty file", ``, "invalid JSON at line 1"},
		{"object instead of array", `{"jobs":[]}`, "expected a JSON array of jobs, got object"},
		{"empty array", `[]`, "no jobs"},
		{"element not an object", `[42]`, "line 1: jobs[0] (pipeline \"\", job \"\"): expected a job object, got number"},

		// Missing fields.
		{"missing pipeline_id", `[{"name":"a","stage":"s","status":"skipped"}]`, "pipeline_id is required"},
		{"missing stage", `[{"pipeline_id":"1","name":"a","status":"skipped"}]`, "stage is required"},
		{"missing status", `[{` + valid + `,` + times + `}]`, "status is required"},

		// Wrong types: the message names the field.
		{"name is a number", `[{"pipeline_id":"1","name":7,"stage":"s","status":"skipped"}]`, "name: must be a string, got number"},
		{"pipeline_id is a boolean", `[{"pipeline_id":true,"name":"a","stage":"s","status":"skipped"}]`, "pipeline_id: must be a string or a number, got boolean"},
		{"bad timestamp", `[{` + valid + `,"status":"success","started_at":"yesterday","finished_at":"2026-01-01T10:00:00Z"}]`,
			`started_at: "yesterday" is not an RFC 3339 time`},
		{"timestamp is a number", `[{` + valid + `,"status":"success","started_at":1700000000,"finished_at":"2026-01-01T10:00:00Z"}]`,
			"started_at: must be an RFC 3339 time string or null, got number"},

		// Impossible or inconsistent values.
		{"unknown status", `[{` + valid + `,"status":"exploded",` + times + `}]`, `unknown status "exploded" (want one of: success, failed`},
		{"success without times", `[{` + valid + `,"status":"success"}]`, "requires both started_at and finished_at"},
		{"running with finish", `[{` + valid + `,"status":"running",` + times + `}]`, `"running" requires`},
		{"manual with finish", `[{` + valid + `,"status":"manual",` + times + `}]`, `"manual" means the job has not finished`},
		{"finish without start", `[{` + valid + `,"status":"canceled","finished_at":"2026-01-01T10:00:00Z"}]`, "started_at is null"},
		{"finish before start", `[{` + valid + `,"status":"success","started_at":"2026-01-01T10:05:00Z","finished_at":"2026-01-01T10:00:00Z"}]`,
			"finished_at (2026-01-01T10:00:00Z) is before started_at (2026-01-01T10:05:00Z)"},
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
	// jobs[0] (line 2) and jobs[2] (line 4) are broken; jobs[1] is fine and must not be mentioned.
	if !strings.Contains(msg, "line 2: jobs[0]") || !strings.Contains(msg, "line 4: jobs[2]") || strings.Contains(msg, "jobs[1]") {
		t.Errorf("error should name line 2 / jobs[0] and line 4 / jobs[2] only, got:\n%s", msg)
	}
}

// A syntax error deep in the file points at the exact line and column.
func TestParseSyntaxErrorLocation(t *testing.T) {
	input := "[\n" +
		`  {"pipeline_id":"1","name":"a","stage":"s","status":"skipped"},` + "\n" +
		`  {"pipeline_id":"1" "name":"b","stage":"s","status":"skipped"}` + "\n" + // missing comma
		"]\n"
	_, err := Parse([]byte(input))
	if err == nil || !strings.Contains(err.Error(), "invalid JSON at line 3, column 22") {
		t.Errorf("want a syntax error at line 3, column 22 (the stray quote), got: %v", err)
	}
}

// Line numbers come from where each job starts, whatever the layout.
func TestParseLineNumbers(t *testing.T) {
	input := "[\n\n" +
		`  {"pipeline_id":"1","name":"a","stage":"s","status":"skipped"},` + "\n" +
		"  {\n    \"pipeline_id\": \"1\",\n    \"name\": \"b\",\n    \"stage\": \"s\",\n    \"status\": \"nope\"\n  }\n]"
	_, err := Parse([]byte(input))
	if err == nil || !strings.Contains(err.Error(), `line 4: jobs[1] (pipeline "1", job "b")`) {
		t.Errorf("want the error on line 4 (where jobs[1] starts), got: %v", err)
	}
}

// GitLab-style exports: numeric IDs and not-yet-run statuses are accepted.
func TestParseGitLabStyle(t *testing.T) {
	input := `[
		{"pipeline_id": 1001, "name":"a","stage":"s","status":"success","started_at":"2026-01-01T10:00:00.123Z","finished_at":"2026-01-01T10:01:00Z"},
		{"pipeline_id": 1001, "name":"deploy","stage":"d","status":"manual","started_at":null,"finished_at":null},
		{"pipeline_id": 1001, "name":"b","stage":"s","status":"pending"},
		{"pipeline_id": 1001, "name":"c","stage":"s","status":"created"}
	]`
	jobs, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("GitLab-style input should be accepted, got: %v", err)
	}
	if jobs[0].PipelineID != "1001" {
		t.Errorf("numeric pipeline_id parsed as %q, want \"1001\"", jobs[0].PipelineID)
	}
	if !jobs[1].Status.NotStarted() || jobs[1].Ran() {
		t.Errorf("manual job should be not-started and have no timing, got %+v", jobs[1])
	}
}

func TestParseIgnoresExtraFields(t *testing.T) {
	input := `[{"pipeline_id":"1","name":"a","stage":"s","status":"skipped","runner":"linux-xl","ref":"main"}]`
	if _, err := Parse([]byte(input)); err != nil {
		t.Fatalf("extra fields should be ignored, got: %v", err)
	}
}
