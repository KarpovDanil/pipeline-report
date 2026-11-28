// Command pipeline-report reads a JSON export of CI jobs and prints where the
// pipelines spend their time.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"pipeline-report/report"
)

const (
	exitOK      = 0
	exitBadData = 1 // file unreadable or invalid
	exitUsage   = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pipeline-report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	top := fs.Int("top", 5, "number of slowest jobs to list")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: pipeline-report [-top N] <jobs.json>")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 1 || *top < 1 {
		fs.Usage()
		return exitUsage
	}
	path := fs.Arg(0)

	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(stderr, "error: cannot read %s: %v\n", path, err)
		return exitBadData
	}
	defer f.Close()

	jobs, err := report.Parse(f)
	if err != nil {
		var ve *report.ValidationError
		if errors.As(err, &ve) {
			fmt.Fprintf(stderr, "error: %s is not a valid job export:\n", path)
			for _, p := range ve.Problems {
				fmt.Fprintf(stderr, "  %s: %s\n", path, p)
			}
		} else {
			fmt.Fprintf(stderr, "error: cannot read %s: %v\n", path, err)
		}
		return exitBadData
	}

	if err := report.Render(stdout, report.Analyze(jobs, *top)); err != nil {
		fmt.Fprintf(stderr, "error: writing report: %v\n", err)
		return exitBadData
	}
	return exitOK
}
