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

func failedWith(j Job, reason string) Job { j.FailureReason = reason; return j }

func TestRetryCostAndReasons(t *testing.T) {
	rep := Analyze([]Job{
		// flaky test: 2m failed, then passed
		failedWith(job(1, "flaky", "test", "failed", 0, 2), "script_failure"),
		job(1, "flaky", "test", "success", 3, 5),
		// real bug: 1m failed, retry 1m failed again
		failedWith(job(1, "broken", "test", "failed", 0, 1), "script_failure"),
		failedWith(job(1, "broken", "test", "failed", 2, 3), "script_failure"),
		// agent lost: 1m failed, retry passed
		failedWith(job(1, "lint", "build", "failed", 0, 1), "runner_system_failure"),
		job(1, "lint", "build", "success", 1, 2),
		// failure without a reason and no retry
		job(1, "other", "test", "failed", 0, 4),
	}, 5)

	if rep.MachineTime != 12*time.Minute {
		t.Errorf("machine time = %v, want 12m", rep.MachineTime)
	}
	if rep.FlakyCost != 3*time.Minute { // flaky 2m + lint 1m
		t.Errorf("flaky cost = %v, want 3m", rep.FlakyCost)
	}
	if rep.FutileCost != time.Minute { // broken's second attempt
		t.Errorf("futile cost = %v, want 1m", rep.FutileCost)
	}
	if rep.RetriedCodeFailures != 2 {
		t.Errorf("retried code failures = %d, want 2", rep.RetriedCodeFailures)
	}

	got := map[string]ReasonStat{}
	for _, r := range rep.Reasons {
		got[r.Reason] = r
	}
	if r := got["script_failure"]; r.Kind != KindCode || r.Attempts != 3 || r.Retried != 2 || r.PassedNext != 1 {
		t.Errorf("script_failure = %+v", r)
	}
	if r := got["runner_system_failure"]; r.Kind != KindInfra || r.Attempts != 1 || r.PassedNext != 1 {
		t.Errorf("runner_system_failure = %+v", r)
	}
	if r := got[""]; r.Kind != KindUnknown || r.Attempts != 1 || r.Retried != 0 {
		t.Errorf("missing reason = %+v", r)
	}
}

func TestFailureKind(t *testing.T) {
	for reason, want := range map[string]string{
		"script_failure":             KindCode,
		"runner_system_failure":      KindInfra,
		"stuck_or_timeout_failure":   KindInfra,
		"missing_dependency_failure": KindOther,
		"":                           KindUnknown,
	} {
		if got := FailureKind(reason); got != want {
			t.Errorf("FailureKind(%q) = %q, want %q", reason, got, want)
		}
	}
}

func TestOutliers(t *testing.T) {
	rep := Analyze([]Job{
		job(1, "compile", "build", "success", 0, 3),
		job(2, "compile", "build", "success", 10, 13),
		job(3, "compile", "build", "success", 20, 24),
		job(4, "compile", "build", "success", 30, 39), // 9m, median 3.5m
		job(4, "compile", "build", "failed", 40, 60),  // failed runs are ignored
		job(1, "e2e", "test", "success", 3, 13),       // only 2 runs: no baseline
		job(2, "e2e", "test", "success", 13, 43),
	}, 5)

	if len(rep.Outliers) != 1 {
		t.Fatalf("outliers = %+v, want only compile in pipeline 4", rep.Outliers)
	}
	o := rep.Outliers[0]
	if o.Job.PipelineID != 4 || o.Median != 210*time.Second || o.Samples != 4 {
		t.Errorf("outlier = %+v, want pipeline 4, median 3m30s, 4 samples", o)
	}
}

func TestMedian(t *testing.T) {
	if m := median([]time.Duration{3, 1, 2}); m != 2 {
		t.Errorf("odd median = %v, want 2", m)
	}
	if m := median([]time.Duration{4, 1, 3, 2}); m != 2 {
		t.Errorf("even median = %v, want 2 (2.5 truncated)", m)
	}
}
