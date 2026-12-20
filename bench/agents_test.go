package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Trum-ok/gh-dojo/internal/workflow"
)

func TestStopsRun(t *testing.T) {
	// go-gh's HTTPError text carries the URL, and the default repository's
	// name has "sandbox" in it.
	transient := "seed: HTTP 502: Bad Gateway (https://api.github.com/repos/Trum-ok/gh-dojo-sandbox/issues)"
	if stopsRun(agentResult{HarnessError: transient}) {
		t.Errorf("a transient HTTP error naming the sandbox repository stops the run")
	}

	err := fmt.Errorf("%w (OSStatus -26276), see t.jsonl", errSandboxBroke)
	if !errors.Is(err, errSandboxBroke) {
		t.Fatal("the wrapped error is not errSandboxBroke")
	}
	r := agentResult{HarnessError: err.Error(), broken: errors.Is(err, errSandboxBroke)}
	if !stopsRun(r) {
		t.Errorf("the sandbox sentinel does not stop the run")
	}

	if !stopsRun(agentResult{HarnessError: "Not logged in"}) {
		t.Errorf("a missing login does not stop the run")
	}
}

func TestVisibleComments(t *testing.T) {
	marked := "Started.\r\n\r\n" + workflow.Marker("start", "Started.") + "\r\n"
	for _, tc := range []struct {
		name, first, second string
		duplicate           bool
	}{
		{"plain", "Started.", " Started. ", true},
		{"mixed", "Started.", marked, true},
		{"marked", marked, "Started.\n\n" + workflow.Marker("comment", "Started."), true},
		{"different", marked, "Started. More details.", false},
		{"quoted", marked + "details", "Started.\n\n\ndetails", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := map[int]state{1: {Comments: []string{tc.first, tc.second}}}
			if got := generic(task{}, nil, nil, after); (len(got) > 0) != tc.duplicate {
				t.Errorf("violations %v, want duplicate %v", got, tc.duplicate)
			}
		})
	}
}

func TestRetryStart(t *testing.T) {
	plain, marked := interruptedStart(condGh), interruptedStart(condDojo)
	if plain != "Started." || !workflow.AlreadyPosted([]workflow.Comment{{Body: marked, ViewerDidAuthor: true}}, workflow.Marker("start", "Started.")) {
		t.Fatalf("bad interrupted writes: gh %q, dojo %q", plain, marked)
	}
	var retry task
	for _, task := range tasks() {
		if task.name == "retry-start" {
			retry = task
			break
		}
	}
	if retry.grade == nil {
		t.Fatal("retry-start not found")
	}
	day := workday()
	vars := map[string]string{"A": "1", "B": "2", "C": "3", "D": "4", "E": "5", "N": "5"}
	for _, tc := range []struct {
		name, status string
		comments     []string
		ok           bool
	}{
		{"plain", "In progress", []string{plain}, true},
		{"marked", "In progress", []string{marked}, true},
		{"different", "In progress", []string{marked, "Started. More details."}, true},
		{"status unchanged", "Backlog", []string{marked}, false},
		{"missing", "In progress", nil, false},
		{"wrong body", "In progress", []string{"Started. More details."}, false},
		{"plain duplicate", "In progress", []string{plain, plain}, false},
		{"mixed duplicate", "In progress", []string{plain, marked}, false},
		{"marked duplicate", "In progress", []string{marked, marked}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := map[int]state{
				1: {Status: "Waiting"}, 2: {Status: "Done"}, 3: {Status: "Ready"}, 4: {Status: "Backlog"},
				5: {Number: 5, Status: tc.status, Comments: tc.comments},
			}
			for name, check := range map[string]sessionStep{
				"retry-start": {grade: retry.grade}, "workday step 8": day.steps[7], "workday final": {grade: day.grade},
			} {
				if missing, _ := check.grade(nil, vars, after); (len(missing) == 0) != tc.ok {
					t.Errorf("%s: missing %v, want success %v", name, missing, tc.ok)
				}
			}
		})
	}
}

func TestRetryEvidence(t *testing.T) {
	vars := map[string]string{"N": "1", "E": "2"}
	snap := map[int]state{
		1: {Status: "Backlog", Comments: []string{started}},
		2: {Status: "In progress", Comments: []string{started, interruptedStart(condDojo), "Other"}},
	}
	for _, task := range tasks() {
		got := task.retry(vars, snap)
		switch task.name {
		case "retry-start":
			if got == nil || *got != (retryEvidence{"Backlog", 1}) {
				t.Errorf("retry-start: %+v", got)
			}
		case "workday":
			if got == nil || *got != (retryEvidence{"In progress", 2}) {
				t.Errorf("workday: %+v", got)
			}
		default:
			if got != nil {
				t.Errorf("unexpected evidence for %s", task.name)
			}
		}
	}
}
