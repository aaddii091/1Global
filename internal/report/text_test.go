package report

import (
	"bytes"
	"flag"
	"os"
	"testing"
	"time"

	"pipetime/internal/analysis"
	"pipetime/internal/model"
)

// Run `go test ./internal/report -update` to regenerate the golden file after
// an intentional output change, then review the diff before committing.
var update = flag.Bool("update", false, "rewrite testdata/sample.golden")

// TestRenderSample compares the full report for the sample input against a
// checked-in "golden" file, so any change to the output shows up as a diff.
func TestRenderSample(t *testing.T) {
	jobs, err := model.Load("../../testdata/sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := Render(&got, analysis.Analyze(jobs), Options{TopJobs: 5}); err != nil {
		t.Fatal(err)
	}

	const golden = "testdata/sample.golden"
	if *update {
		if err := os.WriteFile(golden, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("report differs from %s:\n--- got ---\n%s\n--- want ---\n%s", golden, got.String(), want)
	}
}

func TestFmtDur(t *testing.T) {
	tests := map[time.Duration]string{
		0:                              "0s",
		45 * time.Second:               "45s",
		4*time.Minute + 30*time.Second: "4m30s",
		21 * time.Minute:               "21m00s",
		time.Hour + 2*time.Minute + 3*time.Second: "1h02m03s",
		273333333333:            "4m33s", // 13m40s / 3, rounded
		1500 * time.Millisecond: "2s",    // rounds half up
	}
	for d, want := range tests {
		if got := fmtDur(d); got != want {
			t.Errorf("fmtDur(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestBar(t *testing.T) {
	tests := map[float64]string{
		0:    "░░░░░░░░░░░░░░░░░░░░",
		0.5:  "██████████░░░░░░░░░░",
		1:    "████████████████████",
		1.7:  "████████████████████", // clamped
		-0.2: "░░░░░░░░░░░░░░░░░░░░", // clamped
	}
	for f, want := range tests {
		if got := bar(f); got != want {
			t.Errorf("bar(%v) = %q, want %q", f, got, want)
		}
	}
}

func TestRenderPipelineThatNeverRan(t *testing.T) {
	jobs := []model.Job{{PipelineID: "9", Name: "a", Stage: "build", Status: model.StatusSkipped}}
	var out bytes.Buffer
	if err := Render(&out, analysis.Analyze(jobs), Options{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("PIPELINE 9 · skipped · did not run")) {
		t.Errorf("missing did-not-run line in:\n%s", out.String())
	}
}
