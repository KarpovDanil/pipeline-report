// Package report reads CI job exports and computes where pipelines spend their time.
package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Job is one attempt of a CI job. A retried job appears as several Jobs with
// the same pipeline ID and name.
type Job struct {
	ID         int64 // optional in the input; 0 when absent
	PipelineID int64
	Name       string
	Stage      string
	Status     string // success, failed or canceled
	StartedAt  time.Time
	FinishedAt time.Time
	// Optional fields. FailureReason uses GitLab's values (script_failure,
	// runner_system_failure, ...); User is who started the attempt.
	FailureReason string
	User          string
	Line          int // line in the input file where the job starts
}

// Duration is how long the attempt ran.
func (j Job) Duration() time.Duration { return j.FinishedAt.Sub(j.StartedAt) }

// Problem is one thing wrong with the input, with its location.
type Problem struct {
	Line  int   // 0 when the location is the whole file
	Index int   // position of the job in the list, starting at 1; 0 when not about a job
	JobID int64 // 0 when unknown
	Msg   string
}

func (p Problem) String() string {
	var where []string
	if p.Line > 0 {
		where = append(where, fmt.Sprintf("line %d", p.Line))
	}
	if p.Index > 0 {
		job := fmt.Sprintf("job #%d", p.Index)
		if p.JobID != 0 {
			job += fmt.Sprintf(" (id %d)", p.JobID)
		}
		where = append(where, job)
	}
	if len(where) == 0 {
		return p.Msg
	}
	return strings.Join(where, ", ") + ": " + p.Msg
}

// ValidationError lists every problem found in the input, not only the first.
type ValidationError struct{ Problems []Problem }

func (e *ValidationError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.String()
	}
	return strings.Join(lines, "\n")
}

var validStatuses = map[string]bool{"success": true, "failed": true, "canceled": true}

// rawJob uses pointers so a missing field can be told apart from a zero value.
type rawJob struct {
	ID         *int64  `json:"id"`
	PipelineID *int64  `json:"pipeline_id"`
	Name       *string `json:"name"`
	Stage      *string `json:"stage"`
	Status     *string `json:"status"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`

	FailureReason *string `json:"failure_reason"`
	User          *string `json:"user"`
}

// Parse reads a JSON array of jobs. It returns a *ValidationError describing
// every problem it finds, or another error if the input cannot be read.
func Parse(r io.Reader) ([]Job, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, single(syntaxProblem(data, err))
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, single(Problem{Line: 1, Msg: "expected a JSON array of jobs at the top level"})
	}

	var jobs []Job
	var problems []Problem
	for i := 1; dec.More(); i++ {
		line := lineAt(data, nextValueOffset(data, dec.InputOffset()))
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, single(syntaxProblem(data, err))
		}
		job, probs := parseJob(raw, i, line)
		problems = append(problems, probs...)
		if len(probs) == 0 {
			jobs = append(jobs, job)
		}
	}
	if _, err := dec.Token(); err != nil { // closing ']'
		return nil, single(syntaxProblem(data, err))
	}

	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	if len(jobs) == 0 {
		return nil, single(Problem{Msg: "the file contains no jobs"})
	}
	return jobs, nil
}

func parseJob(raw json.RawMessage, index, line int) (Job, []Problem) {
	var r rawJob
	var probs []Problem
	add := func(id int64, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Index: index, JobID: id, Msg: fmt.Sprintf(format, args...)})
	}

	if err := json.Unmarshal(raw, &r); err != nil {
		var te *json.UnmarshalTypeError
		switch {
		case errors.As(err, &te) && te.Field != "":
			add(0, "field %q has the wrong type: expected %s, got JSON %s", te.Field, te.Type, te.Value)
		case errors.As(err, &te):
			add(0, "expected a JSON object, got JSON %s", te.Value)
		default:
			add(0, "%v", err)
		}
		return Job{}, probs
	}

	var j Job
	if r.ID != nil {
		j.ID = *r.ID
	}
	j.Line = line
	if r.FailureReason != nil {
		j.FailureReason = strings.TrimSpace(*r.FailureReason)
	}
	if r.User != nil {
		j.User = strings.TrimSpace(*r.User)
	}

	if r.PipelineID == nil {
		add(j.ID, `missing field "pipeline_id"`)
	} else {
		j.PipelineID = *r.PipelineID
	}
	for _, f := range []struct {
		name string
		val  *string
		dst  *string
	}{{"name", r.Name, &j.Name}, {"stage", r.Stage, &j.Stage}, {"status", r.Status, &j.Status}} {
		switch {
		case f.val == nil:
			add(j.ID, "missing field %q", f.name)
		case strings.TrimSpace(*f.val) == "":
			add(j.ID, "field %q is empty", f.name)
		default:
			*f.dst = *f.val
		}
	}
	if j.Status != "" && !validStatuses[j.Status] {
		add(j.ID, `unknown status %q (expected "success", "failed" or "canceled")`, j.Status)
	}

	start, okStart := parseTime(r.StartedAt, "started_at", func(m string) { add(j.ID, "%s", m) })
	end, okEnd := parseTime(r.FinishedAt, "finished_at", func(m string) { add(j.ID, "%s", m) })
	if okStart && okEnd && end.Before(start) {
		add(j.ID, "finished_at %s is before started_at %s", *r.FinishedAt, *r.StartedAt)
	}
	j.StartedAt, j.FinishedAt = start, end
	return j, probs
}

func parseTime(v *string, field string, report func(string)) (time.Time, bool) {
	if v == nil {
		report(fmt.Sprintf("missing field %q", field))
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, *v)
	if err != nil {
		report(fmt.Sprintf("field %q: %q is not an RFC 3339 time (e.g. 2026-11-23T09:00:00Z)", field, *v))
		return time.Time{}, false
	}
	return t, true
}

func single(p Problem) error { return &ValidationError{Problems: []Problem{p}} }

func syntaxProblem(data []byte, err error) Problem {
	var se *json.SyntaxError
	if errors.As(err, &se) {
		line, col := lineCol(data, se.Offset)
		return Problem{Line: line, Msg: fmt.Sprintf("invalid JSON at column %d: %v", col, se)}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return Problem{Msg: "invalid JSON: unexpected end of file"}
	}
	return Problem{Msg: fmt.Sprintf("invalid JSON: %v", err)}
}

// nextValueOffset skips whitespace and the comma between array elements.
func nextValueOffset(data []byte, off int64) int64 {
	for off < int64(len(data)) && strings.ContainsRune(" \t\r\n,", rune(data[off])) {
		off++
	}
	return off
}

func lineAt(data []byte, off int64) int {
	line, _ := lineCol(data, off)
	return line
}

func lineCol(data []byte, off int64) (int, int) {
	if off > int64(len(data)) {
		off = int64(len(data))
	}
	before := data[:off]
	line := bytes.Count(before, []byte("\n")) + 1
	col := int(off) - bytes.LastIndexByte(before, '\n')
	return line, col
}
