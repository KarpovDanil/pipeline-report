# pipeline-report

Reads a JSON export of CI jobs and shows where pipelines spend their time. Go 1.22+, standard library only.

```sh
go run . testdata/sample.json      # report on the sample (4 pipelines)
go run . -top 10 export.json       # 10 slowest jobs instead of 5
go run . testdata/invalid.json     # validation errors, exit code 1
go test ./...
```

Exit codes: `0` report printed, `1` file unreadable or invalid, `2` wrong usage.

**Input:** a JSON array of job attempts, modelled on the GitLab jobs API (`testdata/sample.json`). Required: `pipeline_id`, `name`, `stage`, `status` (`success`, `failed`, `canceled`), `started_at`, `finished_at` (RFC 3339). Optional: `id`, `failure_reason`, `user`. Unknown fields are ignored. Export from GitLab with `include_retried=true`.

## Main steps

1. Format and sample: a clean run, a flaky retry, an infrastructure retry, a failure, a slow build.
2. Parser that lists all problems at once, with line, job position and id.
3. Analysis, text report, table tests; then retry cost, failure reasons and slow runs.

## Decisions

- **Retries:** same `pipeline_id` and `name`, ordered by `started_at`; the last attempt decides.
- **Stage duration:** first start to last finish (jobs are parallel, not summed), retries included. Pipeline duration likewise, including queueing between stages.
- **Speed up first** the stage with the most total time: stages are sequential, so its share is the most it can save. Inside it, the job that most often finished last sets its length.
- **Slowest vs slower than usual:** the top 5 is absolute time, so it keeps showing the same long jobs ("what to optimise"). A second list flags successful runs at 1.5x or more of that job's median ("what got worse"). Median, so one slow run can't hide itself; at least 3 runs needed.
- **Waste:** failed attempts before a success, plus repeat attempts of jobs that failed anyway. The first attempt of a real failure found the bug, so it isn't waste.
- **Failure reasons:** `script_failure` is code or test; runner, timeout and API failures are infrastructure. Retrying a `script_failure` hides a flaky test or doubles the cost of a bug, so the report suggests limiting `retry:when` to infrastructure reasons.
- Jobs that never ran (skipped, manual) are rejected, not guessed.

## In production

This is a weekly review tool. Day-to-day monitoring:

- **Metrics in VictoriaMetrics.** GitLab's `/-/metrics` covers the GitLab instance itself, not job durations. GitLab Runner exports job and queue duration histograms per runner, without job names. Durations per job need an exporter fed by GitLab job webhooks (own, or the community gitlab-ci-pipelines-exporter). node_exporter on every agent gives CPU, memory, disk and network, without which infrastructure failures are hard to investigate.
- **Grafana dashboards:** pipeline and stage durations, queue time, retry rate, agent load.
- **Grafana alerts to PagerDuty** when a job runs well above its median or retries grow.
- **Retention:** GitLab's automatic pipeline cleanup and TeamCity's clean-up delete old builds, so metrics and job events are stored continuously.

## How I used AI

Claude (claude.ai) generated the code, tests, sample and a first draft of these notes from the task text. I used it to walk through the result and reviewed the report against my CI experience. What I changed:

- The first version only listed the slowest jobs, always the same long ones. I asked to compare runs with each job's usual duration, so regressions show up.
- I added retry cost and the retry-policy advice: blanket retries on test failures double agent time under load.
- I rewrote the production section: own exporter (GitLab has no per-job metrics), Grafana dashboards and PagerDuty alerts, node_exporter on agents, history kept outside GitLab.

Checks: `go test ./...`, the tool on valid and invalid input, report numbers recomputed from the sample timestamps. No instruction file was used.

## With more time (most valuable first)

1. Read the GitLab API format directly (`queued_duration`, `allow_failure`, nested `pipeline.id`, `user.username`).
2. Report queue time separately: slow pipelines often wait for runners.
3. Group by project or branch, so same-named stages in different repositories aren't added together.
4. Flake rate per job; configurable outlier threshold.
5. Machine time in money per runner type; `--format json` for dashboards.
