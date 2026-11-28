package report

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestParseSample(t *testing.T) {
	f, err := os.Open("../testdata/sample.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	jobs, err := Parse(f)
	if err != nil {
		t.Fatalf("sample should be valid: %v", err)
	}
	if len(jobs) != 22 {
		t.Fatalf("got %d jobs, want 22", len(jobs))
	}
	if jobs[0].Line != 2 {
		t.Errorf("first job line = %d, want 2", jobs[0].Line)
	}
}

const okJob = `{"id": 1, "pipeline_id": 7, "name": "compile", "stage": "build", "status": "success",
 "started_at": "2026-11-23T09:00:00Z", "finished_at": "2026-11-23T09:03:00Z"}`

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string // every string must appear in the error
	}{
		{"empty file", ``, []string{"unexpected end of file"}},
		{"not an array", `{"jobs": []}`, []string{"expected a JSON array"}},
		{"empty array", `[]`, []string{"no jobs"}},
		{"broken json", "[\n" + okJob + ",\n {\"id\": }\n]", []string{"line 4", "column 7", "invalid JSON"}},
		{"missing field", `[{"pipeline_id": 7, "name": "a", "status": "success",
			"started_at": "2026-11-23T09:00:00Z", "finished_at": "2026-11-23T09:01:00Z"}]`,
			[]string{"job #1", `missing field "stage"`}},
		{"empty field", `[{"pipeline_id": 7, "name": " ", "stage": "build", "status": "success",
			"started_at": "2026-11-23T09:00:00Z", "finished_at": "2026-11-23T09:01:00Z"}]`,
			[]string{`field "name" is empty`}},
		{"wrong type", `[{"pipeline_id": "seven", "name": "a", "stage": "build", "status": "success",
			"started_at": "2026-11-23T09:00:00Z", "finished_at": "2026-11-23T09:01:00Z"}]`,
			[]string{`field "pipeline_id" has the wrong type`}},
		{"unknown status", `[{"pipeline_id": 7, "name": "a", "stage": "build", "status": "passed",
			"started_at": "2026-11-23T09:00:00Z", "finished_at": "2026-11-23T09:01:00Z"}]`,
			[]string{`unknown status "passed"`}},
		{"bad time", `[{"pipeline_id": 7, "name": "a", "stage": "build", "status": "success",
			"started_at": "yesterday", "finished_at": "2026-11-23T09:01:00Z"}]`,
			[]string{`"started_at"`, "RFC 3339"}},
		{"finished before started", "[\n" + okJob + ",\n" + `{"id": 2, "pipeline_id": 7, "name": "a", "stage": "build", "status": "success",
			"started_at": "2026-11-23T09:05:00Z", "finished_at": "2026-11-23T09:01:00Z"}]`,
			[]string{"job #2 (id 2)", "line 4", "is before started_at"}},
		{"element is not an object", `[42]`, []string{"job #1", "expected a JSON object"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tt.input))
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("want *ValidationError, got %v", err)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}

func TestParseReportsAllProblems(t *testing.T) {
	input := `[
 {"pipeline_id": 7, "name": "a", "status": "success", "started_at": "2026-11-23T09:00:00Z", "finished_at": "2026-11-23T09:01:00Z"},
 {"pipeline_id": 7, "name": "b", "stage": "x", "status": "nope", "started_at": "2026-11-23T09:00:00Z", "finished_at": "2026-11-23T09:01:00Z"}
]`
	_, err := Parse(strings.NewReader(input))
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) != 2 {
		t.Fatalf("want 2 problems, got %v", err)
	}
}
