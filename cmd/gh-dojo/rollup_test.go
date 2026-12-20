package main

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cli/go-gh/v2/pkg/api"

	"github.com/Trum-ok/gh-dojo/internal/board"
	"github.com/Trum-ok/gh-dojo/internal/config"
	"github.com/Trum-ok/gh-dojo/internal/issue"
	"github.com/Trum-ok/gh-dojo/internal/newissue"
	"github.com/Trum-ok/gh-dojo/internal/render"
	"github.com/Trum-ok/gh-dojo/internal/testutil"
	"github.com/Trum-ok/gh-dojo/internal/workflow"
)

// rollupConfig is verbsConfig with the parent rollup on.
const rollupConfig = verbsConfig + `
[parents]
rollup = true
active = "In progress"
`

// ReadParents returns the open issues of acme/shop on the board with
// sub-issues, as gh dojo parents reads them (parentLister).
func (f *fakeBackend) ReadParents(context.Context) ([]board.Item, error) {
	var out []board.Item
	for _, n := range slices.Sorted(maps.Keys(f.issues)) {
		is := f.issues[n]
		if is.OnBoard && !is.Closed && len(is.SubIssues) > 0 {
			out = append(out, board.Item{Type: board.ContentIssue, Status: is.Status, Repo: fakeRepo.String(),
				Number: n, Title: is.Title, State: "OPEN", SubIssues: len(is.SubIssues)})
		}
	}
	return out, nil
}

// epic is acme/shop's tree of issues: #30 "Payments" has #40 "Checkout"
// and #31; #40 has #41 and #42. Every one is in Backlog; change moves
// them.
func epic(change func(map[int]workflow.Issue)) map[int]workflow.Issue {
	subs := func(refs ...string) []workflow.SubIssue {
		var out []workflow.SubIssue
		for _, r := range refs {
			out = append(out, workflow.SubIssue{Ref: r, OnBoard: true, Status: "Backlog"})
		}
		return out
	}
	m := map[int]workflow.Issue{
		30: {Number: 30, Title: "Payments", OnBoard: true, Status: "Backlog", SubIssues: subs("#40", "#31")},
		31: {Number: 31, Title: "Refunds", OnBoard: true, Status: "Backlog", Parent: "acme/shop#30"},
		40: {Number: 40, Title: "Checkout", OnBoard: true, Status: "Backlog", SubIssues: subs("#41", "#42"), Parent: "acme/shop#30"},
		41: {Number: 41, Title: "Cart page", OnBoard: true, Status: "Backlog", Parent: "acme/shop#40"},
		42: {Number: 42, Title: "Fix login redirect", OnBoard: true, Status: "Backlog", Parent: "acme/shop#40"},
	}
	if change != nil {
		change(m)
	}
	return m
}

// setStatus moves issue n and its line in its parent's sub-issues to
// status; closed closes both as completed.
func setStatus(m map[int]workflow.Issue, n int, status string, closed bool) {
	is := m[n]
	is.Status, is.Closed = status, closed
	if closed {
		is.StateReason = config.CloseCompleted
	}
	m[n] = is
	if is.Parent == "" {
		return
	}
	ref, _ := issue.ParseRef(is.Parent, fakeRepo)
	p := m[ref.Number]
	p.SubIssues = slices.Clone(p.SubIssues)
	for i := range p.SubIssues {
		if p.SubIssues[i].Ref == is.Name() {
			p.SubIssues[i].Status, p.SubIssues[i].Closed, p.SubIssues[i].StateReason = status, closed, is.StateReason
		}
	}
	m[ref.Number] = p
}

// TestRollupVerbs: with [parents] rollup, a verb moves the parents of the
// issues it changed, up the chain.
func TestRollupVerbs(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		args    []string
		change  func(map[int]workflow.Issue)
		errs    map[int]error
		code    render.Code
		applied []int // the issues written, in order
	}{
		// The first sub-issue started: #40 and #30 above it go to In
		// progress, one line each.
		{"start_first", rollupConfig, []string{"start", "41"}, nil, nil, render.ExitOK, []int{41, 40, 30}},
		{"start_first_dry_run", rollupConfig, []string{"start", "41", "--dry-run"}, nil, nil, render.ExitOK, nil},
		{"start_first_json", rollupConfig, []string{"start", "41", "--json"}, nil, nil, render.ExitOK, []int{41, 40, 30}},
		{"start_first_dry_run_json", rollupConfig, []string{"start", "41", "--dry-run", "--json"}, nil, nil, render.ExitOK, nil},
		// The rollup off: only the issue moves.
		{"off", verbsConfig, []string{"start", "41"}, nil, nil, render.ExitOK, []int{41}},
		// Two sub-issues of one parent in one batch: the parent is read
		// and moved once, naming both.
		{"batch", rollupConfig, []string{"start", "41", "42"}, nil, nil, render.ExitOK, []int{41, 42, 40, 30}},
		// A parent the batch runs its verb on is left to it.
		{"parent_in_run", rollupConfig, []string{"start", "40", "41"}, nil, nil, render.ExitOK, []int{40, 41, 30}},
		// Ready and Done: the earliest of statuses.resolved. #30 is in
		// progress already: unchanged, not printed.
		{"ready_with_done", rollupConfig, []string{"ready", "41"}, func(m map[int]workflow.Issue) {
			setStatus(m, 41, "In progress", false)
			setStatus(m, 42, "Done", true)
			setStatus(m, 40, "In progress", false)
			setStatus(m, 30, "In progress", false)
		}, nil, render.ExitOK, []int{41, 40}},
		// The last sub-issue done closes the parent as completed.
		{"done_last", rollupConfig, []string{"done", "41"}, func(m map[int]workflow.Issue) {
			setStatus(m, 41, "Ready", false)
			setStatus(m, 42, "Done", true)
			setStatus(m, 40, "Ready", false)
			setStatus(m, 30, "In progress", false)
		}, nil, render.ExitOK, []int{41, 40}},
		// A sub-issue moved back: a Ready parent goes back to In progress.
		{"back_to_active", rollupConfig, []string{"park", "41"}, func(m map[int]workflow.Issue) {
			setStatus(m, 41, "Ready", false)
			setStatus(m, 42, "Ready", false)
			setStatus(m, 40, "Ready", false)
			setStatus(m, 30, "In progress", false)
		}, nil, render.ExitOK, []int{41, 40}},
		// A closed parent is not reopened: a warning, and nothing above it.
		{"closed_parent", rollupConfig, []string{"start", "41"}, func(m map[int]workflow.Issue) {
			setStatus(m, 40, "Done", true)
		}, nil, render.ExitOK, []int{41}},
		// Sub-issues not read: the parent is left as it is, with a warning.
		{"unread", rollupConfig, []string{"start", "41"}, func(m map[int]workflow.Issue) {
			p := m[40]
			p.UnreadSubIssues = 1
			m[40] = p
		}, nil, render.ExitOK, []int{41}},
		// The parent's write fails after the issue's: exit code 5, and the
		// same command again finishes it.
		{"parent_fails", rollupConfig, []string{"start", "41"}, nil,
			map[int]error{40: render.Network("connection reset")}, render.ExitPartial, []int{41}},
		{"parent_fails_json", rollupConfig, []string{"start", "41", "--json"}, nil,
			map[int]error{40: render.Network("connection reset")}, render.ExitPartial, []int{41}},
		// An auth error stops the batch: no parent is read, the re-run
		// finishes them.
		{"batch_stopped", rollupConfig, []string{"start", "40", "41", "42"}, nil,
			map[int]error{41: render.Network("GitHub rejected the token (HTTP 401)").WithFix(render.AuthFix).
				WithCause(&api.HTTPError{StatusCode: http.StatusUnauthorized})}, render.ExitPartial, []int{40}},
		// The re-run: #41 is in place, the parent still moves.
		{"parent_rerun", rollupConfig, []string{"start", "41"}, func(m map[int]workflow.Issue) {
			setStatus(m, 41, "In progress", false)
		}, nil, render.ExitOK, []int{40, 30}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withConfig(t, tt.config)
			f := &fakeBackend{issues: epic(tt.change), applyErrs: tt.errs}
			withBackend(t, f)
			code, out := runOut(tt.args...)
			if code != tt.code {
				t.Errorf("exit code = %d, want %d\n%s", code, tt.code, out)
			}
			var applied []int
			for _, p := range f.applied {
				applied = append(applied, p.Issue.Number)
			}
			if !slices.Equal(applied, tt.applied) {
				t.Errorf("applied %v, want %v\n%s", applied, tt.applied, out)
			}
			testutil.Golden(t, "rollup/"+tt.name, out)
		})
	}
}

// TestRollupRelease: a release that moves #41 to Done moves #40 too, and
// the warning about issues in Ready it does not include leaves #40 out.
func TestRollupRelease(t *testing.T) {
	withConfig(t, rollupConfig)
	withApp(t, verbFixture("release_shop"))
	f := &fakeBackend{issues: epic(func(m map[int]workflow.Issue) {
		// release_shop's commits name #42 and #43: #42 is the last open
		// sub-issue of #40; #43, closed in Done, is left out.
		m[43] = workflow.Issue{Number: 43, Title: "Speed up checkout", OnBoard: true, Status: "Done", Closed: true}
		setStatus(m, 41, "Done", true)
		setStatus(m, 42, "Ready", false)
		setStatus(m, 40, "Ready", false)
		setStatus(m, 30, "In progress", false)
	})}
	withBackend(t, f)
	code, out := runOut("release", "HEAD", "--since", "abc1234", "--verb", "done")
	if code != render.ExitOK {
		t.Errorf("exit code = %d\n%s", code, out)
	}
	testutil.Golden(t, "rollup/release", out)
}

// TestParentsCommand: gh dojo parents lists the parents out of line,
// --fix moves them and the parents above.
func TestParentsCommand(t *testing.T) {
	// #41 started outside gh dojo: #40 and #30 are out of line.
	drift := func(m map[int]workflow.Issue) { setStatus(m, 41, "In progress", false) }
	tests := []struct {
		name    string
		config  string
		args    []string
		change  func(map[int]workflow.Issue)
		code    render.Code
		applied []int
	}{
		{"parents", rollupConfig, nil, drift, render.ExitOK, nil},
		{"parents_json", rollupConfig, []string{"--json"}, drift, render.ExitOK, nil},
		{"parents_in_line", rollupConfig, nil, nil, render.ExitOK, nil},
		// --fix moves #30 first (board order), from what it read: #40
		// still in Backlog, so #30 stays; then #40, and #30 again above it.
		{"parents_fix", rollupConfig, []string{"--fix"}, drift, render.ExitOK, []int{40, 30}},
		{"parents_fix_dry_run", rollupConfig, []string{"--fix", "--dry-run"}, drift, render.ExitOK, nil},
		{"parents_fix_json", rollupConfig, []string{"--fix", "--json"}, drift, render.ExitOK, []int{40, 30}},
		// #31 started too: #30 is out of line on its own, and again above
		// #40; it is planned once, after #40.
		{"parents_fix_twice", rollupConfig, []string{"--fix", "--dry-run"}, func(m map[int]workflow.Issue) {
			drift(m)
			setStatus(m, 31, "In progress", false)
		}, render.ExitOK, nil},
		{"parents_dry_run_alone", rollupConfig, []string{"--dry-run"}, drift, render.ExitUsage, nil},
		{"parents_off", verbsConfig, nil, drift, render.ExitUsage, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withConfig(t, tt.config)
			f := &fakeBackend{issues: epic(tt.change)}
			withBackend(t, f)
			code, out := runOut(append([]string{"parents"}, tt.args...)...)
			if code != tt.code {
				t.Errorf("exit code = %d, want %d\n%s", code, tt.code, out)
			}
			var applied []int
			for _, p := range f.applied {
				applied = append(applied, p.Issue.Number)
			}
			if !slices.Equal(applied, tt.applied) {
				t.Errorf("applied %v, want %v\n%s", applied, tt.applied, out)
			}
			testutil.Golden(t, "rollup/"+tt.name, out)
		})
	}
}

// TestNewChild: an issue new creates under a parent counts as open in
// the status it is set to, or the initial one.
func TestNewChild(t *testing.T) {
	cfg, err := config.Parse([]byte(rollupConfig), "dojo.toml")
	if err != nil {
		t.Fatal(err)
	}
	parent := issue.Ref{Number: 40}
	is := &newissue.Issue{Repo: fakeRepo, Def: fakeRepo, Parent: &parent}
	c, ok := newChild(is, cfg)
	if !ok || c.parent != "acme/shop#40" || c.sub.Ref != "the new issue" || c.sub.Status != "Backlog" || !c.sub.OnBoard || c.sub.Closed {
		t.Errorf("newChild before create = %+v, %v", c, ok)
	}
	is.Number, is.Status = 44, "In progress"
	if c, ok = newChild(is, cfg); !ok || c.sub.Ref != "#44" || c.sub.Status != "In progress" {
		t.Errorf("newChild = %+v, %v", c, ok)
	}
	is.Parent = nil
	if _, ok := newChild(is, cfg); ok {
		t.Error("newChild without a parent is ok")
	}
	cfg.Parents.Rollup = false
	is.Parent = &parent
	if _, ok := newChild(is, cfg); ok {
		t.Error("newChild with the rollup off is ok")
	}
}

// The fake keeps returning the original sub-issues after writes. Both
// branches must contribute to #30 before it is planned, even in a dry run.
func TestRollupMixedDepth(t *testing.T) {
	for _, order := range [][]string{{"31", "41"}, {"41", "31"}} {
		for _, dry := range []bool{false, true} {
			args := append([]string{"done", "--json"}, order...)
			if dry {
				args = append(args, "--dry-run")
			}
			t.Run(strings.Join(args, "_"), func(t *testing.T) {
				withConfig(t, rollupConfig)
				f := &fakeBackend{issues: epic(func(m map[int]workflow.Issue) {
					for _, n := range []int{30, 31, 40, 41} {
						setStatus(m, n, "Ready", false)
					}
					setStatus(m, 42, "Done", true)
				})}
				withBackend(t, f)
				var stdout, stderr bytes.Buffer
				code := run(newRootCmd, args, &stdout, &stderr)
				var result verbResult
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || code != render.ExitOK || len(result.Parents) != 2 {
					t.Fatalf("exit %d, decode %v\n%s%s", code, err, &stdout, &stderr)
				}
				for i, n := range []int{40, 30} {
					parent := result.Parents[i]
					ops := parent.Applied
					if dry {
						ops = parent.Planned
					}
					if parent.Number != n || len(ops) != 2 || ops[0].Op != "set_status" || ops[0].To != "Done" || ops[1].Op != "close" {
						t.Errorf("want #%d to move to Done and close, got %s", n, &stdout)
					}
				}
				if !slices.Equal(result.Parents[1].Of, []string{"acme/shop#31", "acme/shop#40"}) {
					t.Errorf("unexpected contributors to #30: %v", result.Parents[1].Of)
				}
				if dry && f.attempts != 0 || !dry && f.attempts != 4 {
					t.Errorf("unexpected write count %d", f.attempts)
				}
			})
		}
	}
}
