package report

import (
	"sort"
	"time"
)

// StageRun is one stage inside one pipeline.
type StageRun struct {
	Name     string
	Start    time.Time
	End      time.Time
	Duration time.Duration // wall clock: first job start to last job finish, retries included
	Last     Job           // the job that finished last, i.e. the one the stage waited for
}

// PipelineRun is one pipeline with its stages in execution order.
type PipelineRun struct {
	ID       int64
	Status   string
	Start    time.Time
	End      time.Time
	Duration time.Duration
	Stages   []StageRun

	histories []JobHistory
}

// JobHistory is every attempt of one job (same pipeline, same name), oldest first.
type JobHistory struct {
	PipelineID int64
	Name       string
	Stage      string
	Attempts   []Job
}

// Final is the last attempt, which decides the job's result.
func (h JobHistory) Final() Job { return h.Attempts[len(h.Attempts)-1] }

// StageSummary aggregates one stage name across all pipelines.
type StageSummary struct {
	Name      string
	Total     time.Duration // sum of the stage's wall-clock time over all pipelines
	Pipelines int           // pipelines that ran this stage
	Share     float64       // Total / sum of all pipeline durations
	// LastJob is the job that most often finished last in this stage,
	// LastCount how many times it did.
	LastJob   string
	LastCount int
}

// Average is the mean stage time per pipeline that ran it.
func (s StageSummary) Average() time.Duration {
	if s.Pipelines == 0 {
		return 0
	}
	return s.Total / time.Duration(s.Pipelines)
}

// Failure kinds, derived from GitLab's failure_reason values.
const (
	KindInfra   = "infrastructure"
	KindCode    = "code or test"
	KindOther   = "other"
	KindUnknown = "unknown"
)

var infraReasons = map[string]bool{
	"runner_system_failure":    true,
	"stuck_or_timeout_failure": true,
	"api_failure":              true,
	"scheduler_failure":        true,
	"data_integrity_failure":   true,
	"runner_unsupported":       true,
}

// FailureKind classifies a failure_reason. An empty reason is "unknown".
func FailureKind(reason string) string {
	switch {
	case reason == "":
		return KindUnknown
	case reason == "script_failure":
		return KindCode
	case infraReasons[reason]:
		return KindInfra
	default:
		return KindOther
	}
}

// ReasonStat aggregates failed attempts with the same failure_reason.
type ReasonStat struct {
	Reason     string // "" when the export has no failure_reason
	Kind       string
	Attempts   int           // failed attempts with this reason
	Time       time.Duration // machine time of those attempts
	Retried    int           // how many of them were followed by another attempt
	PassedNext int           // how many of those retries succeeded
}

// Outlier is a successful run that took much longer than usual for that job.
type Outlier struct {
	Job     Job
	Median  time.Duration // median of the job's successful runs across pipelines
	Ratio   float64       // Job.Duration() / Median
	Samples int           // number of successful runs the median is based on
}

const (
	// SlowFactor: a run is flagged when it takes at least this many times the median.
	SlowFactor = 1.5
	// MinSamples: fewer runs than this give no reliable "usual" duration.
	MinSamples = 3
)

// Report holds everything the text output needs.
type Report struct {
	Jobs          int
	Pipelines     []PipelineRun
	TotalTime     time.Duration // sum of pipeline durations
	Slowest       []Job
	Outliers      []Outlier      // sorted by Ratio, largest first
	Failed        []JobHistory   // final attempt failed
	PassedOnRetry []JobHistory   // an earlier attempt failed, the final one succeeded
	Stages        []StageSummary // sorted by Total, largest first

	MachineTime time.Duration // sum of all attempts' durations
	// FlakyCost is the time of failed attempts that were followed by a success.
	FlakyCost time.Duration
	// FutileCost is the time of repeat attempts of jobs that still failed:
	// the retries changed nothing.
	FutileCost time.Duration
	Reasons    []ReasonStat // sorted by Time, largest first
	// RetriedCodeFailures counts retries that followed a script_failure.
	RetriedCodeFailures int
}

// Analyze computes the report. top is how many slowest jobs to list.
func Analyze(jobs []Job, top int) Report {
	rep := Report{Jobs: len(jobs)}

	byPipeline := map[int64][]Job{}
	for _, j := range jobs {
		byPipeline[j.PipelineID] = append(byPipeline[j.PipelineID], j)
	}
	ids := make([]int64, 0, len(byPipeline))
	for id := range byPipeline {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })

	stageTotals := map[string]*StageSummary{}
	lastJobCounts := map[string]map[string]int{}

	for _, id := range ids {
		pjobs := byPipeline[id]
		histories := histories(pjobs)
		p := buildPipeline(id, pjobs, histories)
		p.histories = histories
		rep.Pipelines = append(rep.Pipelines, p)
		rep.TotalTime += p.Duration

		for _, h := range histories {
			final := h.Final()
			switch {
			case final.Status == "failed":
				rep.Failed = append(rep.Failed, h)
			case final.Status == "success" && hasFailure(h.Attempts[:len(h.Attempts)-1]):
				rep.PassedOnRetry = append(rep.PassedOnRetry, h)
			}
		}

		for _, s := range p.Stages {
			sum := stageTotals[s.Name]
			if sum == nil {
				sum = &StageSummary{Name: s.Name}
				stageTotals[s.Name] = sum
				lastJobCounts[s.Name] = map[string]int{}
			}
			sum.Total += s.Duration
			sum.Pipelines++
			lastJobCounts[s.Name][s.Last.Name]++
		}
	}

	for name, sum := range stageTotals {
		if rep.TotalTime > 0 {
			sum.Share = float64(sum.Total) / float64(rep.TotalTime)
		}
		sum.LastJob, sum.LastCount = mostCommon(lastJobCounts[name])
		rep.Stages = append(rep.Stages, *sum)
	}
	sort.Slice(rep.Stages, func(a, b int) bool {
		if rep.Stages[a].Total != rep.Stages[b].Total {
			return rep.Stages[a].Total > rep.Stages[b].Total
		}
		return rep.Stages[a].Name < rep.Stages[b].Name
	})

	rep.Slowest = slowest(jobs, top)
	rep.Outliers = outliers(jobs)
	addRetryCost(&rep)
	return rep
}

func addRetryCost(rep *Report) {
	reasons := map[string]*ReasonStat{}
	visit := func(h JobHistory) {
		for i, a := range h.Attempts {
			rep.MachineTime += a.Duration()
			if a.Status != "failed" {
				continue
			}
			rs := reasons[a.FailureReason]
			if rs == nil {
				rs = &ReasonStat{Reason: a.FailureReason, Kind: FailureKind(a.FailureReason)}
				reasons[a.FailureReason] = rs
			}
			rs.Attempts++
			rs.Time += a.Duration()
			if i+1 < len(h.Attempts) {
				rs.Retried++
				if h.Attempts[i+1].Status == "success" {
					rs.PassedNext++
				}
				if rs.Kind == KindCode {
					rep.RetriedCodeFailures++
				}
			}
		}
		final := h.Final()
		switch final.Status {
		case "success":
			for _, a := range h.Attempts[:len(h.Attempts)-1] {
				if a.Status == "failed" {
					rep.FlakyCost += a.Duration()
				}
			}
		case "failed":
			for _, a := range h.Attempts[1:] {
				rep.FutileCost += a.Duration()
			}
		}
	}
	for _, p := range rep.Pipelines {
		for _, h := range p.histories {
			visit(h)
		}
	}
	for _, rs := range reasons {
		rep.Reasons = append(rep.Reasons, *rs)
	}
	sort.Slice(rep.Reasons, func(a, b int) bool {
		if rep.Reasons[a].Time != rep.Reasons[b].Time {
			return rep.Reasons[a].Time > rep.Reasons[b].Time
		}
		return rep.Reasons[a].Reason < rep.Reasons[b].Reason
	})
}

// histories groups attempts of the same job and orders them by start time.
func histories(jobs []Job) []JobHistory {
	idx := map[string]int{}
	var out []JobHistory
	for _, j := range jobs {
		i, ok := idx[j.Name]
		if !ok {
			i = len(out)
			idx[j.Name] = i
			out = append(out, JobHistory{PipelineID: j.PipelineID, Name: j.Name, Stage: j.Stage})
		}
		out[i].Attempts = append(out[i].Attempts, j)
	}
	for i := range out {
		a := out[i].Attempts
		sort.SliceStable(a, func(x, y int) bool { return a[x].StartedAt.Before(a[y].StartedAt) })
	}
	sort.Slice(out, func(a, b int) bool {
		return out[a].Attempts[0].StartedAt.Before(out[b].Attempts[0].StartedAt)
	})
	return out
}

func buildPipeline(id int64, jobs []Job, hs []JobHistory) PipelineRun {
	p := PipelineRun{ID: id, Start: jobs[0].StartedAt, End: jobs[0].FinishedAt}
	stages := map[string]*StageRun{}
	for _, j := range jobs {
		if j.StartedAt.Before(p.Start) {
			p.Start = j.StartedAt
		}
		if j.FinishedAt.After(p.End) {
			p.End = j.FinishedAt
		}
		s := stages[j.Stage]
		if s == nil {
			s = &StageRun{Name: j.Stage, Start: j.StartedAt, End: j.FinishedAt, Last: j}
			stages[j.Stage] = s
		}
		if j.StartedAt.Before(s.Start) {
			s.Start = j.StartedAt
		}
		if j.FinishedAt.After(s.End) {
			s.End = j.FinishedAt
			s.Last = j
		}
	}
	p.Duration = p.End.Sub(p.Start)
	for _, s := range stages {
		s.Duration = s.End.Sub(s.Start)
		p.Stages = append(p.Stages, *s)
	}
	// Stages run one after another, so their order is the order they started in.
	sort.Slice(p.Stages, func(a, b int) bool {
		if !p.Stages[a].Start.Equal(p.Stages[b].Start) {
			return p.Stages[a].Start.Before(p.Stages[b].Start)
		}
		return p.Stages[a].Name < p.Stages[b].Name
	})

	p.Status = "success"
	for _, h := range hs {
		switch h.Final().Status {
		case "failed":
			p.Status = "failed"
		case "canceled":
			if p.Status == "success" {
				p.Status = "canceled"
			}
		}
	}
	return p
}

func hasFailure(jobs []Job) bool {
	for _, j := range jobs {
		if j.Status == "failed" {
			return true
		}
	}
	return false
}

func slowest(jobs []Job, n int) []Job {
	s := append([]Job(nil), jobs...)
	sort.SliceStable(s, func(a, b int) bool { return s[a].Duration() > s[b].Duration() })
	if n < len(s) {
		s = s[:n]
	}
	return s
}

func mostCommon(counts map[string]int) (string, int) {
	best, n := "", 0
	for name, c := range counts {
		if c > n || (c == n && name < best) {
			best, n = name, c
		}
	}
	return best, n
}

// outliers compares each successful run with the median of the same job's
// successful runs. Failed attempts are left out: they stop at a random point.
// The median is used instead of the mean so one slow run does not hide itself.
func outliers(jobs []Job) []Outlier {
	runs := map[string][]Job{}
	for _, j := range jobs {
		if j.Status == "success" {
			runs[j.Name] = append(runs[j.Name], j)
		}
	}
	var out []Outlier
	for _, rs := range runs {
		if len(rs) < MinSamples {
			continue
		}
		ds := make([]time.Duration, len(rs))
		for i, r := range rs {
			ds[i] = r.Duration()
		}
		m := median(ds)
		if m <= 0 {
			continue
		}
		for _, r := range rs {
			if ratio := float64(r.Duration()) / float64(m); ratio >= SlowFactor {
				out = append(out, Outlier{Job: r, Median: m, Ratio: ratio, Samples: len(rs)})
			}
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Ratio != out[b].Ratio {
			return out[a].Ratio > out[b].Ratio
		}
		return out[a].Job.PipelineID < out[b].Job.PipelineID
	})
	return out
}

func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(a, b int) bool { return s[a] < s[b] })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}
