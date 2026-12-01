package workflow

import (
	"testing"

	"github.com/Trum-ok/gh-dojo/internal/config"
)

// rollupEngine is the kanban preset's engine with the rollup on; idle
// adds Inbox, which kanban has no verb for.
func rollupEngine(t *testing.T) *Engine {
	t.Helper()
	c, err := config.Parse([]byte(testConfig+"\n[parents]\nrollup = true\nactive = \"In progress\"\nidle = [\"Inbox\"]\n"), "dojo.toml")
	if err != nil {
		t.Fatal(err)
	}
	return New(c)
}

// sub is an open sub-issue in status on the board; "" is not on the
// board.
func sub(status string) SubIssue { return SubIssue{Ref: "#1", OnBoard: status != "", Status: status} }

// closedSub is a sub-issue closed for reason in status.
func closedSub(status, reason string) SubIssue {
	s := sub(status)
	s.Closed, s.StateReason = true, reason
	return s
}

func TestRollup(t *testing.T) {
	e := rollupEngine(t)
	unknown := sub("In progress")
	unknown.StatusUnknown = true
	closedUnknown := closedSub("", config.CloseCompleted)
	closedUnknown.StatusUnknown = true
	tests := []struct {
		name   string
		subs   []SubIssue
		unread int
		want   string
		note   RollupNote
	}{
		{"none", nil, 0, "", RollupNoChildren},
		{"all backlog", []SubIssue{sub("Backlog"), sub("Backlog")}, 0, "", RollupNotStarted},
		{"no status and not on the board", []SubIssue{sub(""), {Ref: "#2", OnBoard: true}}, 0, "", RollupNotStarted},
		{"idle is not started", []SubIssue{sub("Inbox"), sub("Backlog")}, 0, "", RollupNotStarted},
		{"first started", []SubIssue{sub("In progress"), sub("Backlog")}, 0, "In progress", RollupNone},
		{"waiting counts as started", []SubIssue{sub("Waiting"), sub("Backlog")}, 0, "In progress", RollupNone},
		{"one ready, one backlog", []SubIssue{sub("Ready"), sub("Backlog")}, 0, "In progress", RollupNone},
		{"ready and done: the earliest", []SubIssue{sub("Ready"), sub("Done")}, 0, "Ready", RollupNone},
		{"all done", []SubIssue{sub("Done"), closedSub("Done", config.CloseCompleted)}, 0, "Done", RollupNone},
		{"case of the status", []SubIssue{sub("ready"), sub("READY")}, 0, "Ready", RollupNone},
		{"closed off the board counts as the last", []SubIssue{closedSub("", config.CloseCompleted), sub("Ready")}, 0, "Ready", RollupNone},
		{"closed in progress counts as the last", []SubIssue{closedSub("In progress", "")}, 0, "Done", RollupNone},
		{"not planned not counted", []SubIssue{closedSub("Backlog", config.CloseNotPlanned), sub("Ready")}, 0, "Ready", RollupNone},
		{"duplicate not counted", []SubIssue{closedSub("", config.CloseDuplicate), sub("Done")}, 0, "Done", RollupNone},
		{"only not planned", []SubIssue{closedSub("Backlog", config.CloseNotPlanned)}, 0, "", RollupNoChildren},
		{"a new open child of a ready parent", []SubIssue{sub("Ready"), sub("Ready"), sub("Backlog")}, 0, "In progress", RollupNone},
		{"unread", []SubIssue{sub("Ready")}, 1, "", RollupUnread},
		{"open status unknown", []SubIssue{unknown, sub("Ready")}, 0, "", RollupUnread},
		{"closed status unknown is resolved", []SubIssue{closedUnknown, sub("Ready")}, 0, "Ready", RollupNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, note := e.Rollup(tt.subs, tt.unread)
			if got != tt.want || note != tt.note {
				t.Errorf("Rollup = %q, %q; want %q, %q", got, note, tt.want, tt.note)
			}
		})
	}
}

func TestRollupVerb(t *testing.T) {
	e := rollupEngine(t)
	if v := e.RollupVerb("Done"); v.To != "Done" || v.Close != config.CloseCompleted || !v.Rollup ||
		v.Comment != "" || v.Assign != "" || len(v.From) > 0 || v.ChecksSubIssues() || v.ChecksBlockers() {
		t.Errorf("RollupVerb(Done) = %+v, want only Done and closing as completed", v)
	}
	if v := e.RollupVerb("In progress"); v.Close != "" || v.Iteration != "" {
		t.Errorf("RollupVerb(In progress) = %+v, want no close and no sprint", v)
	}

	c, err := config.Parse([]byte(`
version = 1
preset = "kanban"

[board]
owner = "acme"
project = 3

[fields]
sprint = "Sprint"

[verbs.start]
iteration = "current"

[verbs.done]
iteration = "by_status_date:Ready"

[parents]
rollup = true
active = "In progress"
`), "dojo.toml")
	if err != nil {
		t.Fatal(err)
	}
	e = New(c)
	if v := e.RollupVerb("In progress"); v.Iteration != config.IterationCurrent {
		t.Errorf("RollupVerb(In progress).Iteration = %q, want start's %q", v.Iteration, config.IterationCurrent)
	}
	if v := e.RollupVerb("Done"); v.Iteration != config.IterationByStatusDate || v.IterationStatus != "Ready" {
		t.Errorf("RollupVerb(Done) sprint = %q %q, want done's", v.Iteration, v.IterationStatus)
	}
	// Two verbs to one status leave the sprint alone: which one's rule
	// would be a guess.
	c.Verbs = append(c.Verbs, config.Verb{Name: "again", To: "In progress", Iteration: config.IterationClear})
	if v := New(c).RollupVerb("In progress"); v.Iteration != "" {
		t.Errorf("RollupVerb with two verbs to In progress: Iteration = %q, want none", v.Iteration)
	}
}

func TestRollupPlan(t *testing.T) {
	e := rollupEngine(t)
	is := Issue{Number: 331, Title: "Export", OnBoard: true, Status: "Backlog",
		Assignees: []string{"bob"}, Comments: nil}
	p, err := e.Plan(e.RollupVerb("In progress"), is, Args{})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Confirm(); got != "#331 Backlog → In progress" {
		t.Errorf("Confirm = %q", got)
	}
	// Closing: the parent goes to Done and is closed as completed.
	is.Status = "Ready"
	p, err = e.Plan(e.RollupVerb("Done"), is, Args{})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Confirm(); got != "#331 Ready → Done, closed as completed" {
		t.Errorf("Confirm = %q", got)
	}
	// Already there: nothing to do.
	is.Status = "In progress"
	p, err = e.Plan(e.RollupVerb("In progress"), is, Args{})
	if err != nil || !p.Empty() {
		t.Errorf("Plan at target = %+v, %v; want empty", p, err)
	}
}
