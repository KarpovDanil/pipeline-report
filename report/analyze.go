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

// Report holds everything the text output needs.
type Report struct {
	Jobs          int
	Pipelines     []PipelineRun
	TotalTime     time.Duration // sum of pipeline durations
	Slowest       []Job
	Failed        []JobHistory   // final attempt failed
	PassedOnRetry []JobHistory   // an earlier attempt failed, the final one succeeded
	Stages        []StageSummary // sorted by Total, largest first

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
	return rep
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
