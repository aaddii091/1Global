package analysis

import (
	"math/rand/v2"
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
	}
	want := []struct {
		id, status, wall, busy, wait string
		stages                       []stage
	}{
		{"1001", "success", "21m", "20m32s", "28s", []stage{
			{"build", "success", "4m30s", "0s", "compile"},
			{"test", "success", "14m32s", "10s", "integration-tests"},
			{"deploy", "success", "1m30s", "18s", "deploy-staging"},
		}},
		{"1002", "failed", "13m", "12m50s", "10s", []stage{
			{"build", "success", "5m10s", "0s", "compile"},
			// unit-tests finished last (11:13:00) even though integration-tests failed earlier.
			{"test", "failed", "7m40s", "10s", "unit-tests"},
			{"deploy", "skipped", "0s", "0s", ""},
		}},
		{"1003", "success", "22m40s", "20m30s", "2m10s", []stage{
			{"build", "success", "4m", "0s", "compile"},
			{"test", "success", "14m", "2m", "integration-tests"}, // the 2-minute queue gap
			{"deploy", "success", "2m30s", "10s", "deploy-staging"},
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
		}
	}

	// Parallelism: in 1001's test stage, 22m30s of job time fit into 14m32s.
	if got := r.Pipelines[0].Stages[1].JobTime; got != dur("22m30s") {
		t.Errorf("1001 test JobTime = %v, want 22m30s", got)
	}
}

func TestSampleAggregates(t *testing.T) {
	r := Analyze(loadSample(t))

	if r.TotalWall != dur("56m40s") || r.TotalWait != dur("2m48s") {
		t.Errorf("totals = wall %v wait %v, want 56m40s and 2m48s", r.TotalWall, r.TotalWait)
	}

	want := []StageSummary{
		{Name: "build", Runs: 3, Total: dur("13m40s"), Max: dur("5m10s"), Wait: 0},
		{Name: "test", Runs: 3, Total: dur("36m12s"), Avg: dur("12m4s"), Max: dur("14m32s"), Wait: dur("2m20s")},
		{Name: "deploy", Runs: 2, Total: dur("4m"), Avg: dur("2m"), Max: dur("2m30s"), Wait: dur("28s")},
	}
	if len(r.Stages) != len(want) {
		t.Fatalf("got %d stage summaries, want %d", len(r.Stages), len(want))
	}
	for i, w := range want {
		g := r.Stages[i]
		// build's average (13m40s / 3) isn't a round number, so only check it where it is.
		if g.Name != w.Name || g.Runs != w.Runs || g.Total != w.Total || g.Max != w.Max || g.Wait != w.Wait || (w.Avg != 0 && g.Avg != w.Avg) {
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

	// integration-tests uses the most total job time and was the bottleneck twice.
	top := r.Jobs[0]
	if top.Name != "integration-tests" || top.Runs != 3 || top.Total != dur("35m5s") || top.Bottlenecks != 2 {
		t.Errorf("top job = %+v, want integration-tests, 3 runs, 35m5s, 2 bottlenecks", top)
	}
}

// The file's job order must not matter: stage order comes from timestamps.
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
				if g.Name != w.Name || g.Wall != w.Wall || g.Wait != w.Wait {
					t.Fatalf("pipeline %s stage %d differs after shuffle: %s/%v vs %s/%v",
						want.Pipelines[i].ID, k, g.Name, g.Wall, w.Name, w.Wall)
				}
			}
		}
	}
}

func TestPipelineThatNeverRan(t *testing.T) {
	jobs := []model.Job{{PipelineID: "9", Name: "a", Stage: "build", Status: model.StatusSkipped}}
	r := Analyze(jobs)
	p := r.Pipelines[0]
	if p.Wall != 0 || p.Status != model.StatusSkipped || p.Stages[0].Ran() || p.Stages[0].Bottleneck != nil {
		t.Errorf("never-run pipeline = %+v, want zero timing and skipped status", p)
	}
	if r.Stages[0].Runs != 0 || r.Stages[0].Share != 0 {
		t.Errorf("stage summary = %+v, want 0 runs and 0 share", r.Stages[0])
	}
}
