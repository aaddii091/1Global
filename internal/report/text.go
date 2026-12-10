// Package report renders an analysis.Report for humans. It does no
// calculation of its own beyond formatting: every number it prints comes
// straight from the analysis package.
package report

import (
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"
	"time"

	"pipetime/internal/analysis"
	"pipetime/internal/model"
)

// Options controls what the report includes.
type Options struct {
	TopJobs int // how many jobs to list in the jobs table; <= 0 means all
}

const barWidth = 20

// Render writes the plain-text report to w.
//
// Everything is built in memory first and written in one call, so there is a
// single error to check and w never receives a half-written report.
func Render(w io.Writer, r analysis.Report, opts Options) error {
	var b strings.Builder
	writeHeader(&b, r)
	writeStages(&b, r)
	writeJobs(&b, r, opts.TopJobs)
	writePipelines(&b, r)
	_, err := io.WriteString(w, b.String())
	return err
}

func writeHeader(b *strings.Builder, r analysis.Report) {
	fmt.Fprintln(b, "PIPELINE TIME REPORT")
	fmt.Fprintf(b, "%d pipelines (%s) · %s total wall time · %s waiting between stages\n",
		len(r.Pipelines), statusCounts(r.Pipelines), fmtDur(r.TotalWall), fmtDur(r.TotalWait))

	// One-line answer to "where does the time go?"
	var top *analysis.StageSummary
	for i := range r.Stages {
		if top == nil || r.Stages[i].Total > top.Total {
			top = &r.Stages[i]
		}
	}
	if top != nil && top.Total > 0 {
		fmt.Fprintf(b, "Most time is spent in stage %q: %s of all pipeline time.\n", top.Name, pct(top.Share))
	}
}

// writeStages is the headline table: each stage's share of all pipeline time,
// plus a "(waiting)" row so the shares add up to 100%.
func writeStages(b *strings.Builder, r analysis.Report) {
	fmt.Fprintln(b, "\nWHERE THE TIME GOES (all pipelines)")
	tw := newTable(b)
	fmt.Fprintln(tw, "STAGE\tSHARE\t\tTOTAL\tAVG\tMAX\tRUNS")
	for _, s := range r.Stages {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\n",
			s.Name, bar(s.Share), pct(s.Share), fmtDur(s.Total), fmtDur(s.Avg), fmtDur(s.Max), s.Runs)
	}
	if r.TotalWait > 0 {
		share := float64(r.TotalWait) / float64(r.TotalWall)
		fmt.Fprintf(tw, "(waiting)\t%s\t%s\t%s\t-\t-\t-\n", bar(share), pct(share), fmtDur(r.TotalWait))
	}
	tw.Flush()
}

func writeJobs(b *strings.Builder, r analysis.Report, top int) {
	jobs := r.Jobs
	title := "JOBS BY TOTAL TIME"
	if top > 0 && top < len(jobs) {
		jobs = jobs[:top]
		title = fmt.Sprintf("TOP %d JOBS BY TOTAL TIME", top)
	}
	fmt.Fprintf(b, "\n%s\n", title)
	tw := newTable(b)
	fmt.Fprintln(tw, "JOB\tSTAGE\tTOTAL\tAVG\tMAX\tRUNS\tBOTTLENECK")
	for _, j := range jobs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d of %d\n",
			j.Name, j.Stage, fmtDur(j.Total), fmtDur(j.Avg), fmtDur(j.Max), j.Runs, j.Bottlenecks, j.Runs)
	}
	tw.Flush()
}

func writePipelines(b *strings.Builder, r analysis.Report) {
	for _, p := range r.Pipelines {
		if p.Start.IsZero() {
			fmt.Fprintf(b, "\nPIPELINE %s · %s · did not run\n", p.ID, p.Status)
			continue
		}
		fmt.Fprintf(b, "\nPIPELINE %s · %s · %s · started %s\n",
			p.ID, p.Status, fmtDur(p.Wall), p.Start.Format("2006-01-02 15:04:05 MST"))

		tw := newTable(b)
		fmt.Fprintln(tw, "  STAGE\tSTATUS\tSTART\tWAIT\tWALL\tSHARE\tBOTTLENECK")
		for _, s := range p.Stages {
			if !s.Ran() {
				fmt.Fprintf(tw, "  %s\t%s\t-\t-\t-\t-\t-\n", s.Name, s.Status)
				continue
			}
			share := float64(s.Wall) / float64(p.Wall)
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s (%s)\n",
				s.Name, s.Status, s.Start.Format("15:04:05"), fmtDurOrDash(s.Wait), fmtDur(s.Wall),
				pct(share), s.Bottleneck.Name, fmtDur(s.Bottleneck.Duration()))
		}
		tw.Flush()
	}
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
	// Fixed order so output is deterministic.
	order := []model.Status{model.StatusSuccess, model.StatusFailed, model.StatusCanceled, model.StatusRunning, model.StatusSkipped}
	var parts []string
	for _, s := range order {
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

func pct(f float64) string { return fmt.Sprintf("%.1f%%", f*100) }

// bar draws f (0..1) as a fixed-width bar, e.g. "█████░░░░░░░░░░░░░░░".
func bar(f float64) string {
	filled := int(math.Round(f * barWidth))
	filled = min(max(filled, 0), barWidth)
	return strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)
}
