package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"sample", []string{"testdata/sample.json"}, exitOK, `SPEED UP FIRST: stage "test"`, ""},
		{"retry section", []string{"testdata/sample.json"}, exitOK, "2 retries followed a script_failure", ""},
		{"reasons", []string{"testdata/sample.json"}, exitOK, "retried by a.petrova", ""},
		{"outliers", []string{"testdata/sample.json"}, exitOK, "2.3x   1004      build  compile", ""},
		{"top flag", []string{"-top", "2", "testdata/sample.json"}, exitOK, "SLOWEST JOBS (top 2)", ""},
		{"invalid data", []string{"testdata/invalid.json"}, exitBadData, "", `line 11, job #2 (id 2): missing field "stage"`},
		{"missing file", []string{"testdata/nope.json"}, exitBadData, "", "cannot read"},
		{"no args", nil, exitUsage, "", "usage:"},
		{"bad top", []string{"-top", "0", "testdata/sample.json"}, exitUsage, "", "usage:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(tt.args, &out, &errOut)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d; stderr: %s", code, tt.wantCode, errOut.String())
			}
			if !strings.Contains(out.String(), tt.wantStdout) {
				t.Errorf("stdout does not contain %q:\n%s", tt.wantStdout, out.String())
			}
			if !strings.Contains(errOut.String(), tt.wantStderr) {
				t.Errorf("stderr does not contain %q:\n%s", tt.wantStderr, errOut.String())
			}
		})
	}
}
