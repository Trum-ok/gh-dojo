package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Trum-ok/gh-dojo/internal/render"
	"github.com/Trum-ok/gh-dojo/internal/workflow"
)

func TestReleaseParentRecovery(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			withConfig(t, rollupConfig)
			withApp(t, verbFixture("release_shop"))
			f := &fakeBackend{issues: epic(func(m map[int]workflow.Issue) {
				setStatus(m, 30, "In progress", false)
				setStatus(m, 40, "Ready", false)
				setStatus(m, 41, "Done", true)
				setStatus(m, 42, "Ready", false)
				m[43] = workflow.Issue{Number: 43, OnBoard: true, Status: "Ready"}
			}), applyErrs: map[int]error{40: render.Network("connection reset")}}
			withBackend(t, f)
			args := []string{"release", "HEAD", "--since", "abc1234", "--verb", "done", "--exclude", "43"}
			if format == "json" {
				args = append(args, "--json")
			}
			invoke := func(want render.Code, attempts, written int) string {
				t.Helper()
				f.attempts, f.applied = 0, nil
				var out, stderr bytes.Buffer
				code := run(newRootCmd, args, &out, &stderr)
				if code != want || f.attempts != attempts || (written == 0 && len(f.applied) != 0) ||
					(written != 0 && (len(f.applied) != 1 || f.applied[0].Issue.Number != written || f.applied[0].Target != "Done")) {
					t.Fatalf("exit %d, attempts %d, applied %v\n%s%s", code, f.attempts, f.applied, &out, &stderr)
				}
				return out.String()
			}
			invoke(render.ExitPartial, 2, 42)
			// The next read sees the confirmed child write only.
			setStatus(f.issues, 42, "Done", true)
			f.applyErrs = nil
			out := invoke(render.ExitOK, 1, 40)
			if format == "json" {
				var result releaseResult
				if err := json.Unmarshal([]byte(out), &result); err != nil {
					t.Fatal(err)
				}
				if len(result.Issues) != 0 || result.Summary.Total != 0 ||
					len(result.Parents) != 1 || result.Parents[0].Number != 40 || result.Parents[0].Outcome != outcomeApplied ||
					len(result.Skipped) != 3 || result.Skipped[0].Reason != skipExcluded || result.Skipped[2].Reason != skipClosed {
					t.Errorf("unexpected recovery result: %s", out)
				}
			} else if !strings.Contains(out, "already closed: #42 (Done)") || !strings.Contains(out, "excluded: #43") ||
				!strings.Contains(out, "#40 Ready → Done, closed as completed (parent of #42)") {
				t.Errorf("unexpected recovery output: %s", out)
			}
			setStatus(f.issues, 40, "Done", true)
			invoke(render.ExitOK, 0, 0)
		})
	}
}

// An excluded issue is also off limits when reached through a closed child.
func TestReleaseRecoveryExcludedParent(t *testing.T) {
	withConfig(t, rollupConfig)
	withApp(t, verbFixture("release_shop"))
	f := &fakeBackend{issues: map[int]workflow.Issue{
		42: {Number: 42, Parent: "acme/shop#43", OnBoard: true, Status: "Done", Closed: true},
		43: {Number: 43, OnBoard: true, Status: "Ready", SubIssues: []workflow.SubIssue{
			{Ref: "#42", OnBoard: true, Status: "Done", Closed: true},
		}},
	}}
	withBackend(t, f)
	code, out := runOut("release", "HEAD", "--since", "abc1234", "--verb", "done", "--exclude", "43")
	if code != render.ExitOK || f.attempts != 0 {
		t.Fatalf("attempts %d\n%s", f.attempts, out)
	}
}
