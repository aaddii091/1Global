// Package report renders an analysis.Report for humans and machines. It does
// no calculation of its own beyond formatting: every number it prints comes
// straight from the analysis package.
package report

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"pipetime/internal/analysis"
	"pipetime/internal/model"
)

// Options controls what the report includes.
type Options struct {
	TopJobs int // how many of the slowest jobs to list; <= 0 means all
}

const (
	barWidth  = 20
	wrapWidth = 88 // line width for the recommendation's prose
)

// Render writes the plain-text report to w. Its numbered sections follow the
// exercise requirements:
//
//  1. duration of each pipeline and each stage within it
//  2. the slowest jobs across all pipelines
//  3. jobs that failed, and jobs that failed first and passed on retry
//  4. the stage that would gain the most from being made faster, and why
//
// Everything is built in memory first and written in one call, so there is a
// single error to check and w never receives a half-written report.
func Render(w io.Writer, r analysis.Report, opts Options) error {
	var b strings.Builder
	writeHeader(&b, r)
	writeTimeShare(&b, r)
	writePipelines(&b, r)
	writeSlowest(&b, r, opts.TopJobs)
	writeFailures(&b, r)
	writeRecommendation(&b, r)
	_, err := io.WriteString(w, b.String())
	return err
}

func writeHeader(b *strings.Builder, r analysis.Report) {
	fmt.Fprintln(b, "PIPELINE TIME REPORT")
	fmt.Fprintf(b, "%s (%s) · %s total wall time · %s waiting between stages\n",
		plural(len(r.Pipelines), "pipeline"), statusCounts(r.Pipelines), fmtDur(r.TotalWall), fmtDur(r.TotalWait))
	if rec := r.Recommendation; rec != nil {
		fmt.Fprintf(b, "Speed up first: stage %q (%s of all pipeline time). See section 4.\n",
			rec.Stage.Name, pct(rec.Stage.Share))
	}
}

// writeTimeShare is the overview: each stage's share of all pipeline time,
// plus a "(waiting)" row so the shares add up to 100%.
func writeTimeShare(b *strings.Builder, r analysis.Report) {
	fmt.Fprintln(b, "\nWHERE THE TIME GOES (all pipelines)")
	tw := newTable(b)
	fmt.Fprintln(tw, "  STAGE\tSHARE\t\tTOTAL\tAVG\tMAX\tRUNS")
	for _, s := range r.Stages {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%d\n",
			s.Name, bar(s.Share), pct(s.Share), fmtDur(s.Total), fmtDur(s.Avg), fmtDur(s.Max), s.Runs)
	}
	if r.TotalWait > 0 {
		share := float64(r.TotalWait) / float64(r.TotalWall)
		fmt.Fprintf(tw, "  (waiting)\t%s\t%s\t%s\t-\t-\t-\n", bar(share), pct(share), fmtDur(r.TotalWait))
	}
	tw.Flush()
}

// Section 1.
func writePipelines(b *strings.Builder, r analysis.Report) {
	fmt.Fprintln(b, "\n1. PIPELINE AND STAGE DURATIONS")
	for _, p := range r.Pipelines {
		if p.Start.IsZero() {
			fmt.Fprintf(b, "\nPipeline %s · %s · did not run\n", p.ID, p.Status)
			continue
		}
		fmt.Fprintf(b, "\nPipeline %s · %s · %s · started %s\n",
			p.ID, p.Status, fmtDur(p.Wall), p.Start.Format("2006-01-02 15:04:05 MST"))

		tw := newTable(b)
		fmt.Fprintln(tw, "  STAGE\tSTATUS\tSTART\tWAIT\tDURATION\tSHARE\tBOTTLENECK\tITS TIME")
		for _, s := range p.Stages {
			if !s.Ran() {
				fmt.Fprintf(tw, "  %s\t%s\t-\t-\t-\t-\t-\t-\n", s.Name, s.Status)
				continue
			}
			share := float64(s.Wall) / float64(p.Wall)
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				s.Name, s.Status, s.Start.Format("15:04:05"), fmtDurOrDash(s.Wait), fmtDur(s.Wall),
				pct(share), runName(*s.Bottleneck), fmtDur(s.Bottleneck.Duration()))
		}
		tw.Flush()
	}
}

// Section 2.
func writeSlowest(b *strings.Builder, r analysis.Report, top int) {
	runs := r.SlowestJobs
	title := "2. SLOWEST JOBS (all)"
	if top > 0 {
		title = fmt.Sprintf("2. SLOWEST JOBS (top %d)", top)
		runs = runs[:min(top, len(runs))]
	}
	fmt.Fprintf(b, "\n%s\n", title)
	if len(runs) == 0 {
		fmt.Fprintln(b, "  No job ran.")
		return
	}
	tw := newTable(b)
	fmt.Fprintln(tw, "  #\tJOB\tPIPELINE\tSTAGE\tDURATION\tSTATUS\tSTARTED")
	for i, j := range runs {
		fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\t%s\n",
			i+1, runName(j), j.PipelineID, j.Stage, fmtDur(j.Duration()), j.Status, j.StartedAt.Format("2006-01-02 15:04:05"))
	}
	tw.Flush()
}

// Section 3: split into jobs that ended failed and jobs a retry rescued.
func writeFailures(b *strings.Builder, r analysis.Report) {
	var failed, flaky []analysis.FailedJob
	for _, f := range r.Failures {
		if f.PassedOnRetry {
			flaky = append(flaky, f)
		} else {
			failed = append(failed, f)
		}
	}

	fmt.Fprintln(b, "\n3. FAILED AND RETRIED JOBS")
	fmt.Fprintln(b, "\nFailed (did not pass):")
	if len(failed) == 0 {
		fmt.Fprintln(b, "  none")
	} else {
		tw := newTable(b)
		fmt.Fprintln(tw, "  JOB\tPIPELINE\tSTAGE\tATTEMPTS\tFINAL STATUS\tTIME IN FAILED RUNS")
		for _, f := range failed {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%s\t%s\n",
				f.Name, f.PipelineID, f.Stage, f.Attempts, f.FinalStatus, fmtDur(f.FailedTime))
		}
		tw.Flush()
	}

	fmt.Fprintln(b, "\nFailed first, passed on retry:")
	if len(flaky) == 0 {
		fmt.Fprintln(b, "  none")
	} else {
		tw := newTable(b)
		fmt.Fprintln(tw, "  JOB\tPIPELINE\tSTAGE\tATTEMPTS\tTIME IN FAILED RUNS\tDELAY CAUSED")
		for _, f := range flaky {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%s\t%s\n",
				f.Name, f.PipelineID, f.Stage, f.Attempts, fmtDur(f.FailedTime), fmtDur(f.RetryDelay))
		}
		tw.Flush()
	}
}

// Section 4.
func writeRecommendation(b *strings.Builder, r analysis.Report) {
	rec := r.Recommendation
	if rec == nil {
		fmt.Fprintln(b, "\n4. STAGE TO SPEED UP FIRST")
		fmt.Fprintln(b, "  No stage ran, so there is nothing to recommend.")
		return
	}
	fmt.Fprintf(b, "\n4. STAGE TO SPEED UP FIRST: %s\n", rec.Stage.Name)
	for _, reason := range Reasons(*rec) {
		fmt.Fprintln(b, wrap(reason, "  - ", "    ", wrapWidth))
	}
}

// Reasons explains a recommendation in plain sentences. Both the text and
// JSON output use it, so the explanation is written in exactly one place.
func Reasons(rec analysis.Recommendation) []string {
	s := rec.Stage
	var out []string

	first := fmt.Sprintf("It takes %s, %s of all pipeline time: the largest share of any stage", fmtDur(s.Total), pct(s.Share))
	if rec.RunnerUp != nil {
		first += fmt.Sprintf(" (next is %q at %s)", rec.RunnerUp.Name, pct(rec.RunnerUp.Share))
	}
	out = append(out, first+".")

	out = append(out, fmt.Sprintf(
		"It ran in %d of %d pipelines, %s on average. Stages run one after another, so every second saved here comes straight off the pipeline's duration.",
		s.Runs, rec.Pipelines, fmtDur(s.Avg)))

	if rec.BottleneckRuns > 0 {
		out = append(out, fmt.Sprintf(
			"%s was the last job to finish in %d of those %d runs, so it decides how long the stage takes. Speeding up that job alone would save up to %s in total (%s per run on average) before another job becomes the limit.",
			rec.BottleneckJob, rec.BottleneckRuns, s.Runs, fmtDur(rec.BottleneckSaving),
			fmtDur(rec.BottleneckSaving/time.Duration(rec.BottleneckRuns))))
	}

	if rec.Retries > 0 {
		out = append(out, fmt.Sprintf(
			"%s in this stage failed and only passed on retry, delaying the stage by %s; fixing those flaky failures would recover that time as well.",
			plural(rec.Retries, "job"), fmtDur(rec.RetryDelay)))
	}
	return out
}

// runName labels a run, marking retries: "integration-tests (attempt 2)".
func runName(j analysis.JobRun) string {
	if j.Attempt > 1 {
		return fmt.Sprintf("%s (attempt %d)", j.Name, j.Attempt)
	}
	return j.Name
}

// newTable returns a tabwriter that aligns tab-separated cells into columns
// with two spaces between them.
func newTable(b *strings.Builder) *tabwriter.Writer {
	return tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
}

// statusCounts summarises pipeline outcomes, e.g. "2 success, 1 failed".
func statusCounts(ps []analysis.PipelineReport) string {
	counts := map[model.Status]int{}
	for _, p := range ps {
		counts[p.Status]++
	}
	// Common statuses in a fixed order, then any others (manual, pending...)
	// alphabetically, so output is deterministic and nothing is left out.
	order := []model.Status{model.StatusSuccess, model.StatusFailed, model.StatusCanceled, model.StatusRunning, model.StatusSkipped}
	var others []model.Status
	for s := range counts {
		if !slices.Contains(order, s) {
			others = append(others, s)
		}
	}
	slices.Sort(others)
	var parts []string
	for _, s := range append(order, others...) {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
		}
	}
	return strings.Join(parts, ", ")
}

// fmtDur prints a duration rounded to the second: "45s", "4m30s", "1h02m03s".
// time.Duration.String would print averages like "4m33.333333333s".
func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d / time.Hour)
	m := int(d % time.Hour / time.Minute)
	s := int(d % time.Minute / time.Second)
	switch {
	case h > 0:
		return fmt.Sprintf("%dh%02dm%02ds", h, m, s)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func fmtDurOrDash(d time.Duration) string {
	if d == 0 {
		return "-"
	}
	return fmtDur(d)
}

// plural formats a count with its noun: "1 pipeline", "4 pipelines".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func pct(f float64) string { return fmt.Sprintf("%.1f%%", f*100) }

// bar draws f (0..1) as a fixed-width bar, e.g. "█████░░░░░░░░░░░░░░░".
func bar(f float64) string {
	filled := int(math.Round(f * barWidth))
	filled = min(max(filled, 0), barWidth)
	return strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)
}

// wrap word-wraps text to width, starting with first and indenting following
// lines with rest (e.g. a bullet and its hanging indent).
func wrap(text, first, rest string, width int) string {
	var lines []string
	line, empty := first, true // empty: no word on the current line yet
	for _, word := range strings.Fields(text) {
		if !empty && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			lines = append(lines, line)
			line, empty = rest, true
		}
		if !empty {
			line += " "
		}
		line += word
		empty = false
	}
	return strings.Join(append(lines, line), "\n")
}
