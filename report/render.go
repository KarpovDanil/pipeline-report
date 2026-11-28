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

	p("SLOWER THAN USUAL (successful runs at least %.1fx the job's median; jobs with %d+ runs)\n", SlowFactor, MinSamples)
	if len(rep.Outliers) == 0 {
		p("none\n")
	} else {
		p("DURATION\tMEDIAN\tRATIO\tPIPELINE\tSTAGE\tJOB\n")
	}
	for _, o := range rep.Outliers {
		p("%s\t%s\t%.1fx\t%d\t%s\t%s\n", dur(o.Job.Duration()), dur(o.Median), o.Ratio, o.Job.PipelineID, o.Job.Stage, o.Job.Name)
	}
	p("\n")

	p("FAILED JOBS (final attempt failed)\n")
	if len(rep.Failed) == 0 {
		p("none\n")
	}
	for _, h := range rep.Failed {
		p("pipeline %d\t%s\t%s\t%s\t%s\n", h.PipelineID, h.Stage, h.Name, attempts(len(h.Attempts)), describe(h))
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
		p("pipeline %d\t%s\t%s\t%s\t%s spent on failed attempts\t%s\n",
			h.PipelineID, h.Stage, h.Name, attempts(len(h.Attempts)), dur(lost), describe(h))
	}
	p("\n")

	p("RETRIES AND MACHINE TIME\n")
	wasted := rep.FlakyCost + rep.FutileCost
	p("Agents ran for %s in total; %s (%s) went to attempts that did not decide the result:\n",
		dur(rep.MachineTime), dur(wasted), percent(wasted, rep.MachineTime))
	p("  failed, then passed on retry\t%s\ttime of the failed attempts (%s)\n",
		dur(rep.FlakyCost), plural(len(rep.PassedOnRetry), "job"))
	p("  retried, still failed\t%s\ttime of the repeat attempts (%s)\n",
		dur(rep.FutileCost), plural(countRetried(rep.Failed), "job"))
	p("\n")

	p("FAILED ATTEMPTS BY REASON\n")
	if len(rep.Reasons) == 0 {
		p("none\n")
	} else {
		p("REASON\tKIND\tATTEMPTS\tTIME\tRETRIED\tPASSED ON NEXT TRY\n")
	}
	missing := 0
	for _, r := range rep.Reasons {
		name := r.Reason
		if name == "" {
			name = "(not in export)"
			missing = r.Attempts
		}
		p("%s\t%s\t%d\t%s\t%d\t%d\n", name, r.Kind, r.Attempts, dur(r.Time), r.Retried, r.PassedNext)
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
	if rep.RetriedCodeFailures > 0 || missing > 0 {
		fmt.Fprintf(w, "\nRETRY POLICY\n")
	}
	if rep.RetriedCodeFailures > 0 {
		fmt.Fprintf(w, "%s followed a script_failure, i.e. a failing test or build step, not the infrastructure.\n",
			plural(rep.RetriedCodeFailures, "retry"))
		fmt.Fprintf(w, "If it passes on retry, the test is flaky: fix or quarantine it. If it fails again, the retry only cost agent time.\n")
		fmt.Fprintf(w, "Limit automatic retries to infrastructure failures, e.g. in .gitlab-ci.yml:\n")
		fmt.Fprintf(w, "  retry:\n    max: 2\n    when: [runner_system_failure, stuck_or_timeout_failure, api_failure]\n")
	}
	if missing > 0 {
		fmt.Fprintf(w, "%s %s no failure_reason. Add it to the export to tell infrastructure problems from failing tests.\n",
			plural(missing, "failed attempt"), map[bool]string{true: "has", false: "have"}[missing == 1])
	}
	return nil
}

// describe lists the failure reasons of a job's failed attempts and who
// started the final attempt, when the export has that information.
func describe(h JobHistory) string {
	var reasons []string
	seen := map[string]bool{}
	for _, a := range h.Attempts {
		if a.Status == "failed" && a.FailureReason != "" && !seen[a.FailureReason] {
			seen[a.FailureReason] = true
			reasons = append(reasons, a.FailureReason)
		}
	}
	var parts []string
	if len(reasons) > 0 {
		parts = append(parts, "reason: "+strings.Join(reasons, ", "))
	}
	if u := h.Final().User; u != "" && len(h.Attempts) > 1 {
		parts = append(parts, "retried by "+u)
	}
	return strings.Join(parts, "; ")
}

func countRetried(hs []JobHistory) int {
	n := 0
	for _, h := range hs {
		if len(h.Attempts) > 1 {
			n++
		}
	}
	return n
}

func percent(part, whole time.Duration) string {
	if whole == 0 {
		return "0%"
	}
	return fmt.Sprintf("%.0f%%", float64(part)/float64(whole)*100)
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
