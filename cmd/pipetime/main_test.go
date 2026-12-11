package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const sample = "../../testdata/sample.json"

// runCLI calls run like a shell would and captures everything it prints.
func runCLI(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestTextReport(t *testing.T) {
	code, out, errOut := runCLI(t, "", sample)
	if code != exitOK || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	// The report package's golden test covers the full text; here we only
	// check the wiring produced it.
	if !strings.HasPrefix(out, "PIPELINE TIME REPORT\n") || !strings.Contains(out, "Pipeline 1003") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestJSONReport(t *testing.T) {
	code, out, _ := runCLI(t, "", "--format", "json", sample)
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		TotalWallSeconds float64 `json:"total_wall_seconds"`
		Pipelines        []struct {
			ID     string `json:"id"`
			Stages []struct {
				Name       string  `json:"name"`
				Bottleneck *string `json:"bottleneck"`
			} `json:"stages"`
		} `json:"pipelines"`
		SlowestJobs []json.RawMessage `json:"slowest_jobs"`
		FailedJobs  []struct {
			PipelineID    string `json:"pipeline_id"`
			PassedOnRetry bool   `json:"passed_on_retry"`
		} `json:"failed_jobs"`
		Recommendation struct {
			Stage   string   `json:"stage"`
			Reasons []string `json:"reasons"`
		} `json:"recommendation"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, out)
	}
	if got.TotalWallSeconds != 5000 || len(got.Pipelines) != 4 {
		t.Errorf("total_wall_seconds=%v pipelines=%d, want 5000 and 4", got.TotalWallSeconds, len(got.Pipelines))
	}
	// 1002's skipped deploy has no bottleneck → JSON null.
	if b := got.Pipelines[1].Stages[2].Bottleneck; b != nil {
		t.Errorf("skipped stage bottleneck = %q, want null", *b)
	}
	// One section per requirement: 5 slowest (the default), the failures, the recommendation.
	if len(got.SlowestJobs) != 5 {
		t.Errorf("slowest_jobs has %d entries, want 5 by default", len(got.SlowestJobs))
	}
	if len(got.FailedJobs) != 2 || got.FailedJobs[0].PassedOnRetry || !got.FailedJobs[1].PassedOnRetry {
		t.Errorf("failed_jobs = %+v, want 1002 failed then 1004 passed on retry", got.FailedJobs)
	}
	if got.Recommendation.Stage != "test" || len(got.Recommendation.Reasons) == 0 {
		t.Errorf("recommendation = %+v, want stage test with reasons", got.Recommendation)
	}
}

func TestTopLimitsJobs(t *testing.T) {
	_, out, _ := runCLI(t, "", "--top", "2", sample)
	// Section 2 sits between its heading and section 3's heading.
	start, end := strings.Index(out, "2. SLOWEST JOBS (top 2)"), strings.Index(out, "3. FAILED")
	if start < 0 || end < start {
		t.Fatalf("section 2 not found:\n%s", out)
	}
	section := strings.Split(strings.TrimSpace(out[start:end]), "\n")
	// heading + column header + 2 rows; the 2nd row is 1004's retry.
	if len(section) != 4 || !strings.Contains(section[3], "(attempt 2)") {
		t.Errorf("--top 2 should list only 2 jobs:\n%s", out)
	}
}

func TestFlagsAfterFile(t *testing.T) {
	code, out, _ := runCLI(t, "", sample, "--format", "json")
	if code != exitOK || !strings.HasPrefix(out, "{") {
		t.Errorf("flags after the file should work: exit %d, output starts %q", code, out[:min(20, len(out))])
	}
}

func TestStdin(t *testing.T) {
	data, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI(t, string(data), "-")
	if code != exitOK || !strings.Contains(out, "4 pipelines") {
		t.Errorf("reading from stdin: exit %d\n%s", code, out)
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name      string
		stdin     string
		args      []string
		wantCode  int
		wantInErr string
	}{
		{"no file", "", nil, exitUsage, "expected exactly one input file, got 0"},
		{"two files", "", []string{sample, sample}, exitUsage, "got 2"},
		{"unknown flag", "", []string{"--nope", sample}, exitUsage, "flag provided but not defined"},
		{"bad format", "", []string{"--format", "xml", sample}, exitUsage, `unknown --format "xml"`},
		{"negative top", "", []string{"--top", "-1", sample}, exitUsage, "--top must be 0 or more"},
		{"missing file", "", []string{"does-not-exist.json"}, exitError, "no such file"},
		{"invalid stdin", `[{"pipeline_id":"1"}]`, []string{"-"}, exitError, "stdin: line 1: jobs[0]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI(t, tc.stdin, tc.args...)
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d", code, tc.wantCode)
			}
			if !strings.Contains(errOut, tc.wantInErr) {
				t.Errorf("stderr %q does not contain %q", errOut, tc.wantInErr)
			}
			if out != "" {
				t.Errorf("nothing should go to stdout on error, got %q", out)
			}
		})
	}
}

func TestHelp(t *testing.T) {
	code, _, errOut := runCLI(t, "", "-h")
	if code != exitOK || !strings.Contains(errOut, "Usage: pipetime") {
		t.Errorf("-h: exit %d, stderr %q", code, errOut)
	}
}
