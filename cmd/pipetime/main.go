// Command pipetime reads a JSON file of CI jobs and reports where the
// pipelines spend their time.
//
//	pipetime [--top N] [--format text|json] <jobs.json | ->
//
// This file only wires the packages together:
//
//	model.Load  →  analysis.Analyze  →  report.Render / report.RenderJSON
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"pipetime/internal/analysis"
	"pipetime/internal/model"
	"pipetime/internal/report"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1 // the input could not be read or is invalid
	exitUsage = 2 // the command line was wrong (same convention as the flag package)
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run is main without the process-level side effects: it takes its arguments
// and streams as parameters and returns an exit code, so tests can call it.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pipetime", flag.ContinueOnError)
	fs.SetOutput(stderr)
	top := fs.Int("top", 10, "number of jobs to list in the jobs table (0 = all)")
	format := fs.String("format", "text", "output format: text or json")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: pipetime [flags] <jobs.json>")
		fmt.Fprintln(stderr, "\nReports where CI pipelines spend their time. Use - to read from stdin.")
		fmt.Fprintln(stderr, "\nFlags:")
		fs.PrintDefaults()
	}

	positional, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK // -h / --help: usage was already printed
	}
	if err != nil {
		return exitUsage // the flag package already printed the error and usage
	}
	if len(positional) != 1 {
		fmt.Fprintf(stderr, "pipetime: expected exactly one input file, got %d\n\n", len(positional))
		fs.Usage()
		return exitUsage
	}
	if *top < 0 {
		fmt.Fprintln(stderr, "pipetime: --top must be 0 or more")
		return exitUsage
	}
	render := report.Render
	switch *format {
	case "text":
	case "json":
		render = report.RenderJSON
	default:
		fmt.Fprintf(stderr, "pipetime: unknown --format %q (want text or json)\n", *format)
		return exitUsage
	}

	jobs, err := load(positional[0], stdin)
	if err != nil {
		fmt.Fprintf(stderr, "pipetime: %v\n", err)
		return exitError
	}
	if err := render(stdout, analysis.Analyze(jobs), report.Options{TopJobs: *top}); err != nil {
		fmt.Fprintf(stderr, "pipetime: writing report: %v\n", err)
		return exitError
	}
	return exitOK
}

// load reads jobs from a file, or from stdin when path is "-".
func load(path string, stdin io.Reader) ([]model.Job, error) {
	if path != "-" {
		return model.Load(path)
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return nil, fmt.Errorf("reading stdin: %w", err)
	}
	jobs, err := model.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("stdin: %w", err)
	}
	return jobs, nil
}

// parseInterspersed lets flags appear before or after the file name.
// The standard flag package stops at the first non-flag argument, so
// `pipetime sample.json --top 3` would otherwise treat --top as a file.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}
