package analysis

import (
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"pipetime/internal/model"
)

func dur(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		panic(err)
	}
	return d
}

func loadSample(t *testing.T) []model.Job {
	t.Helper()
	jobs, err := model.Load("../../testdata/sample.json")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return jobs
}

// TestSamplePipelines checks every per-pipeline number against the values
// worked out by hand from testdata/sample.json.
func TestSamplePipelines(t *testing.T) {
	r := Analyze(loadSample(t))

	type stage struct {
		name, status, wall, wait, bottleneck string
		slack                                string // "" = not checked
	}
	want := []struct {
		id, status, wall, busy, wait string
		stages                       []stage
	}{
		{"1001", "success", "21m", "20m32s", "28s", []stage{
			{"build", "success", "4m30s", "0s", "compile", "3m10s"},
			{"test", "success", "14m32s", "10s", "integration-tests", "6m32s"},
			{"deploy", "success", "1m30s", "18s", "deploy-staging", "1m30s"}, // only job → whole stage
		}},
		{"1002", "failed", "13m", "12m50s", "10s", []stage{
			{"build", "success", "5m10s", "0s", "compile", ""},
			// unit-tests finished last (11:13:00) even though integration-tests failed earlier.
			{"test", "failed", "7m40s", "10s", "unit-tests", "55s"},
			{"deploy", "skipped", "0s", "0s", "", "0s"},
		}},
		{"1003", "success", "22m40s", "20m30s", "2m10s", []stage{
			{"build", "success", "4m", "0s", "compile", ""},
			{"test", "success", "14m", "2m", "integration-tests", "6m30s"}, // the 2-minute queue gap
			{"deploy", "success", "2m30s", "10s", "deploy-staging", ""},
		}},
		// integration-tests failed, was retried and passed: the stage and the
		// pipeline count as success, but the retry stretched the stage.
		{"1004", "success", "26m40s", "26m10s", "30s", []stage{
			{"build", "success", "4m20s", "0s", "compile", ""},
			{"test", "success", "19m50s", "10s", "integration-tests", "12m20s"},
			{"deploy", "success", "2m", "20s", "deploy-staging", ""},
		}},
	}

	if len(r.Pipelines) != len(want) {
		t.Fatalf("got %d pipelines, want %d", len(r.Pipelines), len(want))
	}
	for i, w := range want {
		p := r.Pipelines[i]
		if p.ID != w.id || string(p.Status) != w.status || p.Wall != dur(w.wall) || p.Busy != dur(w.busy) || p.Wait != dur(w.wait) {
			t.Errorf("pipeline %d = {%s %s wall=%v busy=%v wait=%v}, want {%s %s wall=%s busy=%s wait=%s}",
				i, p.ID, p.Status, p.Wall, p.Busy, p.Wait, w.id, w.status, w.wall, w.busy, w.wait)
		}
		if len(p.Stages) != len(w.stages) {
			t.Fatalf("pipeline %s: got %d stages, want %d", p.ID, len(p.Stages), len(w.stages))
		}
		for k, ws := range w.stages {
			s := p.Stages[k]
			bottleneck := ""
			if s.Bottleneck != nil {
				bottleneck = s.Bottleneck.Name
			}
			if s.Name != ws.name || string(s.Status) != ws.status || s.Wall != dur(ws.wall) || s.Wait != dur(ws.wait) || bottleneck != ws.bottleneck {
				t.Errorf("pipeline %s stage %d = {%s %s wall=%v wait=%v bottleneck=%q}, want {%s %s wall=%s wait=%s bottleneck=%q}",
					p.ID, k, s.Name, s.Status, s.Wall, s.Wait, bottleneck, ws.name, ws.status, ws.wall, ws.wait, ws.bottleneck)
			}
			if ws.slack != "" && s.Slack != dur(ws.slack) {
				t.Errorf("pipeline %s stage %s slack = %v, want %s", p.ID, s.Name, s.Slack, ws.slack)
			}
		}
	}

	// Parallelism: in 1001's test stage, 22m30s of job time fit into 14m32s.
	if got := r.Pipelines[0].Stages[1].JobTime; got != dur("22m30s") {
		t.Errorf("1001 test JobTime = %v, want 22m30s", got)
	}
	// 1004's retried job: the bottleneck is attempt 2, the final one.
	if b := r.Pipelines[3].Stages[1].Bottleneck; b.Attempt != 2 || !b.Final {
		t.Errorf("1004 test bottleneck = attempt %d final=%v, want attempt 2, final", b.Attempt, b.Final)
	}
}

func TestSampleAggregates(t *testing.T) {
	r := Analyze(loadSample(t))

	if r.TotalWall != dur("1h23m20s") || r.TotalWait != dur("3m18s") {
		t.Errorf("totals = wall %v wait %v, want 1h23m20s and 3m18s", r.TotalWall, r.TotalWait)
	}

	want := []StageSummary{
		{Name: "build", Runs: 4, Total: dur("18m"), Avg: dur("4m30s"), Max: dur("5m10s"), Wait: 0},
		{Name: "test", Runs: 4, Total: dur("56m2s"), Avg: dur("14m0.5s"), Max: dur("19m50s"), Wait: dur("2m30s")},
		{Name: "deploy", Runs: 3, Total: dur("6m"), Avg: dur("2m"), Max: dur("2m30s"), Wait: dur("48s")},
	}
	if len(r.Stages) != len(want) {
		t.Fatalf("got %d stage summaries, want %d", len(r.Stages), len(want))
	}
	for i, w := range want {
		g := r.Stages[i]
		if g.Name != w.Name || g.Runs != w.Runs || g.Total != w.Total || g.Avg != w.Avg || g.Max != w.Max || g.Wait != w.Wait {
			t.Errorf("stage summary %d = %+v, want %+v", i, g, w)
		}
	}

	// Every second is accounted for: stage time + waiting = total wall time.
	var sum time.Duration
	for _, s := range r.Stages {
		sum += s.Total
	}
	if sum+r.TotalWait != r.TotalWall {
		t.Errorf("stages (%v) + wait (%v) != wall (%v)", sum, r.TotalWait, r.TotalWall)
	}
}

func TestSlowestJobs(t *testing.T) {
	r := Analyze(loadSample(t))
	want := []struct {
		pipeline, name string
		attempt        int
		duration       string
	}{
		{"1001", "integration-tests", 1, "14m30s"},
		{"1004", "integration-tests", 2, "14m"}, // the retry, not the failed attempt
		{"1003", "integration-tests", 1, "13m55s"},
		{"1001", "unit-tests", 1, "8m"},
		{"1002", "unit-tests", 1, "7m40s"},
	}
	// 21 jobs, minus the skipped deploy in 1002 that never ran.
	if len(r.SlowestJobs) != 20 {
		t.Errorf("got %d runs, want 20", len(r.SlowestJobs))
	}
	for i, w := range want {
		g := r.SlowestJobs[i]
		if g.PipelineID != w.pipeline || g.Name != w.name || g.Attempt != w.attempt || g.Duration() != dur(w.duration) {
			t.Errorf("slowest #%d = %s/%s attempt %d %v, want %s/%s attempt %d %s",
				i+1, g.PipelineID, g.Name, g.Attempt, g.Duration(), w.pipeline, w.name, w.attempt, w.duration)
		}
	}
}

func TestFailures(t *testing.T) {
	r := Analyze(loadSample(t))
	want := []FailedJob{
		{PipelineID: "1002", Stage: "test", Name: "integration-tests", Attempts: 1, FailedAttempts: 1,
			FinalStatus: model.StatusFailed, FailedTime: dur("6m40s")},
		// Failed 13:04:32, retried 13:10:20: the job finished 5m48s later than it could have.
		{PipelineID: "1004", Stage: "test", Name: "integration-tests", Attempts: 2, FailedAttempts: 1,
			FinalStatus: model.StatusSuccess, PassedOnRetry: true, FailedTime: dur("5m30s"), RetryDelay: dur("5m48s")},
	}
	if !reflect.DeepEqual(r.Failures, want) {
		t.Errorf("failures =\n%+v\nwant\n%+v", r.Failures, want)
	}
}

func TestRecommendation(t *testing.T) {
	rec := Analyze(loadSample(t)).Recommendation
	if rec == nil {
		t.Fatal("no recommendation")
	}
	if rec.Stage.Name != "test" || rec.RunnerUp == nil || rec.RunnerUp.Name != "build" || rec.Pipelines != 4 {
		t.Errorf("stage=%s runner-up=%v pipelines=%d, want test, build, 4", rec.Stage.Name, rec.RunnerUp, rec.Pipelines)
	}
	// integration-tests held test open in 1001, 1003 and 1004.
	// Slack: 6m32s + 6m30s + 12m20s = 25m22s.
	if rec.BottleneckJob != "integration-tests" || rec.BottleneckRuns != 3 || rec.BottleneckSaving != dur("25m22s") {
		t.Errorf("bottleneck = %s in %d runs saving %v, want integration-tests, 3, 25m22s",
			rec.BottleneckJob, rec.BottleneckRuns, rec.BottleneckSaving)
	}
	if rec.Retries != 1 || rec.RetryDelay != dur("5m48s") {
		t.Errorf("retries = %d delay %v, want 1 and 5m48s", rec.Retries, rec.RetryDelay)
	}
}

// The file's job order must not matter: stage and attempt order come from timestamps.
func TestInputOrderDoesNotMatter(t *testing.T) {
	jobs := loadSample(t)
	want := Analyze(jobs)

	rng := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		shuffled := append([]model.Job(nil), jobs...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		got := Analyze(shuffled)

		if got.TotalWall != want.TotalWall || got.TotalWait != want.TotalWait {
			t.Fatalf("totals changed after shuffle")
		}
		for i := range want.Pipelines {
			for k := range want.Pipelines[i].Stages {
				g, w := got.Pipelines[i].Stages[k], want.Pipelines[i].Stages[k]
				if g.Name != w.Name || g.Wall != w.Wall || g.Wait != w.Wait || g.Slack != w.Slack {
					t.Fatalf("pipeline %s stage %d differs after shuffle", want.Pipelines[i].ID, k)
				}
			}
		}
		if !reflect.DeepEqual(got.Failures, want.Failures) || !reflect.DeepEqual(got.Recommendation, want.Recommendation) {
			t.Fatalf("failures or recommendation changed after shuffle")
		}
	}
}

// Not-started jobs (GitLab "manual", "pending") have no timing and don't
// turn a successful pipeline into anything else.
func TestManualAndPendingJobs(t *testing.T) {
	at := func(s string) *time.Time { tm, _ := time.Parse(time.RFC3339, s); return &tm }
	jobs := []model.Job{
		{PipelineID: "1", Name: "build", Stage: "build", Status: model.StatusSuccess, StartedAt: at("2026-01-01T10:00:00Z"), FinishedAt: at("2026-01-01T10:05:00Z")},
		{PipelineID: "1", Name: "docs", Stage: "build", Status: model.StatusPending},
		{PipelineID: "1", Name: "deploy-prod", Stage: "deploy", Status: model.StatusManual},
	}
	p := Analyze(jobs).Pipelines[0]
	if p.Status != model.StatusSuccess || p.Wall != dur("5m") {
		t.Errorf("pipeline = %s %v, want success 5m", p.Status, p.Wall)
	}
	if s := p.Stages[1]; s.Name != "deploy" || s.Status != model.StatusManual || s.Ran() {
		t.Errorf("deploy stage = %s %s ran=%v, want deploy, manual, not run", s.Name, s.Status, s.Ran())
	}
}

func TestPipelineThatNeverRan(t *testing.T) {
	jobs := []model.Job{{PipelineID: "9", Name: "a", Stage: "build", Status: model.StatusSkipped}}
	r := Analyze(jobs)
	p := r.Pipelines[0]
	if p.Wall != 0 || p.Status != model.StatusSkipped || p.Stages[0].Ran() || p.Stages[0].Bottleneck != nil {
		t.Errorf("never-run pipeline = %+v, want zero timing and skipped status", p)
	}
	if r.Stages[0].Runs != 0 || r.Stages[0].Share != 0 || len(r.SlowestJobs) != 0 || r.Recommendation != nil {
		t.Errorf("want no runs, no slowest jobs and no recommendation, got %+v", r)
	}
}
