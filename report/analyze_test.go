package report

import (
	"testing"
	"time"
)

var base = time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)

// job builds a job that starts and ends the given number of minutes after base.
func job(pipeline int64, name, stage, status string, from, to int) Job {
	return Job{
		PipelineID: pipeline, Name: name, Stage: stage, Status: status,
		StartedAt:  base.Add(time.Duration(from) * time.Minute),
		FinishedAt: base.Add(time.Duration(to) * time.Minute),
	}
}

func TestStagesAreWallClockOfParallelJobs(t *testing.T) {
	rep := Analyze([]Job{
		job(1, "compile", "build", "success", 0, 3),
		job(1, "lint", "build", "success", 0, 1),
		job(1, "unit", "test", "success", 4, 6),
		job(1, "integration", "test", "success", 4, 10),
	}, 5)

	p := rep.Pipelines[0]
	if p.Duration != 10*time.Minute {
		t.Errorf("pipeline duration = %v, want 10m", p.Duration)
	}
	if len(p.Stages) != 2 || p.Stages[0].Name != "build" || p.Stages[1].Name != "test" {
		t.Fatalf("stages = %+v, want build then test", p.Stages)
	}
	if p.Stages[0].Duration != 3*time.Minute || p.Stages[1].Duration != 6*time.Minute {
		t.Errorf("stage durations = %v, %v; want 3m, 6m (parallel jobs, not their sum)",
			p.Stages[0].Duration, p.Stages[1].Duration)
	}
	if p.Stages[1].Last.Name != "integration" {
		t.Errorf("test stage waited for %q, want integration", p.Stages[1].Last.Name)
	}
}

func TestFailedAndRetried(t *testing.T) {
	rep := Analyze([]Job{
		job(1, "flaky", "test", "failed", 0, 2),
		job(1, "flaky", "test", "success", 3, 5),
		job(1, "broken", "test", "failed", 0, 1),
		job(1, "broken", "test", "failed", 2, 3),
		job(1, "fine", "test", "success", 0, 1),
		job(1, "canceled", "test", "canceled", 0, 1),
	}, 5)

	if len(rep.PassedOnRetry) != 1 || rep.PassedOnRetry[0].Name != "flaky" {
		t.Errorf("passed on retry = %+v, want [flaky]", rep.PassedOnRetry)
	}
	if len(rep.Failed) != 1 || rep.Failed[0].Name != "broken" || len(rep.Failed[0].Attempts) != 2 {
		t.Errorf("failed = %+v, want [broken with 2 attempts]", rep.Failed)
	}
	if rep.Pipelines[0].Status != "failed" {
		t.Errorf("pipeline status = %q, want failed", rep.Pipelines[0].Status)
	}
}

func TestRetryOrderComesFromStartTimeNotFileOrder(t *testing.T) {
	rep := Analyze([]Job{
		job(1, "flaky", "test", "success", 3, 5), // listed first but ran second
		job(1, "flaky", "test", "failed", 0, 2),
	}, 5)
	if len(rep.PassedOnRetry) != 1 || len(rep.Failed) != 0 {
		t.Errorf("want flaky passed on retry, got failed=%v retry=%v", rep.Failed, rep.PassedOnRetry)
	}
}

func TestSlowestAndBottleneck(t *testing.T) {
	rep := Analyze([]Job{
		job(1, "compile", "build", "success", 0, 2),
		job(1, "e2e", "test", "success", 2, 12),
		job(2, "compile", "build", "success", 20, 23),
		job(2, "e2e", "test", "success", 23, 30),
		job(2, "unit", "test", "success", 23, 25),
	}, 2)

	if len(rep.Slowest) != 2 || rep.Slowest[0].Duration() != 10*time.Minute || rep.Slowest[1].Duration() != 7*time.Minute {
		t.Errorf("slowest = %+v", rep.Slowest)
	}
	top := rep.Stages[0]
	if top.Name != "test" || top.Total != 17*time.Minute || top.LastJob != "e2e" || top.LastCount != 2 {
		t.Errorf("bottleneck = %+v, want test, 17m, e2e last in 2", top)
	}
	if rep.TotalTime != 22*time.Minute {
		t.Errorf("total = %v, want 22m", rep.TotalTime)
	}
}
