package report

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

// Render writes the report as plain text.
func Render(w io.Writer, rep Report) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	p := func(format string, args ...any) { fmt.Fprintf(tw, format, args...) }

	p("Pipeline report: %d pipelines, %d jobs, %s total pipeline time\n\n",
		len(rep.Pipelines), rep.Jobs, dur(rep.TotalTime))

	p("PIPELINES AND STAGES\n")
	for _, pl := range rep.Pipelines {
		p("pipeline %d\t%s\t%s\n", pl.ID, dur(pl.Duration), pl.Status)
		for _, s := range pl.Stages {
			p("  %s\t%s\twaited for %s (%s)\n", s.Name, dur(s.Duration), s.Last.Name, dur(s.Last.Duration()))
		}
	}
	p("\n")

	p("SLOWEST JOBS (top %d)\n", len(rep.Slowest))
	p("DURATION\tPIPELINE\tSTAGE\tJOB\tSTATUS\n")
	for _, j := range rep.Slowest {
		p("%s\t%d\t%s\t%s\t%s\n", dur(j.Duration()), j.PipelineID, j.Stage, j.Name, j.Status)
	}
	p("\n")

	p("FAILED JOBS (final attempt failed)\n")
	if len(rep.Failed) == 0 {
		p("none\n")
	}
	for _, h := range rep.Failed {
		p("pipeline %d\t%s\t%s\t%s\n", h.PipelineID, h.Stage, h.Name, attempts(len(h.Attempts)))
	}
	p("\n")

	p("PASSED ON RETRY (failed first, then succeeded)\n")
	if len(rep.PassedOnRetry) == 0 {
		p("none\n")
	}
	for _, h := range rep.PassedOnRetry {
		var lost time.Duration
		for _, a := range h.Attempts[:len(h.Attempts)-1] {
			lost += a.Duration()
		}
		p("pipeline %d\t%s\t%s\t%s\t%s spent on failed attempts\n",
			h.PipelineID, h.Stage, h.Name, attempts(len(h.Attempts)), dur(lost))
	}
	p("\n")

	p("TIME BY STAGE (all pipelines)\n")
	p("STAGE\tTOTAL\tSHARE\tAVG PER PIPELINE\tPIPELINES\n")
	for _, s := range rep.Stages {
		p("%s\t%s\t%.0f%%\t%s\t%d\n", s.Name, dur(s.Total), s.Share*100, dur(s.Average()), s.Pipelines)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	if len(rep.Stages) > 0 {
		s := rep.Stages[0]
		fmt.Fprintf(w, "\nSPEED UP FIRST: stage %q\n", s.Name)
		fmt.Fprintf(w, "It takes %.0f%% of all pipeline time (%s of %s, %s on average in %d pipelines).\n",
			s.Share*100, dur(s.Total), dur(rep.TotalTime), dur(s.Average()), s.Pipelines)
		fmt.Fprintf(w, "Stages run one after another, so every minute saved here is a minute saved on the pipeline.\n")
		fmt.Fprintf(w, "Jobs inside a stage run in parallel, so the stage lasts as long as its slowest job:\n")
		fmt.Fprintf(w, "%q finished last in %d of %d pipelines. Start with that job.\n", s.LastJob, s.LastCount, s.Pipelines)
		if lost, n := retryCost(rep.PassedOnRetry, s.Name); n > 0 {
			fmt.Fprintf(w, "Flaky jobs in this stage also cost %s in failed attempts before passing on retry (%s).\n", dur(lost), plural(n, "job"))
		}
	}
	return nil
}

// retryCost sums the failed attempts of jobs in stage that later passed.
func retryCost(hs []JobHistory, stage string) (time.Duration, int) {
	var lost time.Duration
	n := 0
	for _, h := range hs {
		if h.Stage != stage {
			continue
		}
		n++
		for _, a := range h.Attempts[:len(h.Attempts)-1] {
			lost += a.Duration()
		}
	}
	return lost, n
}

func dur(d time.Duration) string { return d.Round(time.Second).String() }

func attempts(n int) string { return plural(n, "attempt") }

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	if strings.HasSuffix(word, "y") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(word, "y"))
	}
	return fmt.Sprintf("%d %ss", n, word)
}
