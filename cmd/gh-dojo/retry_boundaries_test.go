package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/Trum-ok/gh-dojo/internal/config"
	"github.com/Trum-ok/gh-dojo/internal/render"
	"github.com/Trum-ok/gh-dojo/internal/workflow"
)

// retryBoard keeps confirmed effects visible on subsequent reads, including
// the child summaries returned with parents. The outage lasts until retry.
type retryBoard struct {
	*fakeBackend
	writes, stopAfter int
}

func (b *retryBoard) Apply(_ context.Context, p *workflow.Plan) ([]workflow.Op, error) {
	n := p.Issue.Number
	for i, op := range p.Ops {
		if b.writes == b.stopAfter {
			return p.Ops[:i], render.Network("connection reset")
		}
		is := b.issues[n]
		switch op := op.(type) {
		case workflow.SetStatus:
			setStatus(b.issues, n, op.To, is.Closed)
		case workflow.Close:
			setStatus(b.issues, n, is.Status, true)
		case workflow.AddComment:
			is.Comments = append(is.Comments, workflow.Comment{Body: op.Text(), ViewerDidAuthor: true})
			b.issues[n] = is
		case workflow.AddBlockedBy:
			is.ByIssues = slices.Clone(is.ByIssues)
			for j, by := range is.ByIssues {
				if by.Ref == op.Ref {
					is.ByIssues[j].Blocks = true
				}
			}
			b.issues[n] = is
		default:
			panic(fmt.Sprintf("unexpected write %T", op))
		}
		b.writes++
		if b.writes == b.stopAfter {
			// A response confirming the entire plan with an error is
			// only a warning. Further writes still fail during the outage.
			return p.Ops[:i+1], render.Network("connection reset")
		}
	}
	return p.Ops, nil
}

func newRetryBoard(release bool) *retryBoard {
	m := epic(nil)
	for n := range m {
		setStatus(m, n, "Ready", false)
	}
	setStatus(m, 41, "Done", true)
	if release {
		setStatus(m, 31, "Done", true)
		m[43] = workflow.Issue{Number: 43, OnBoard: true, Status: "Done", Closed: true}
	}
	for _, n := range []int{31, 42} {
		is := m[n]
		if !is.Closed {
			is.ByIssues = []workflow.ByIssue{{Ref: "#7"}, {Ref: "#8"}}
			m[n] = is
		}
	}
	return &retryBoard{fakeBackend: &fakeBackend{issues: m}, stopAfter: -1}
}

func (b *retryBoard) run(t *testing.T, args []string, want render.Code) []verbIssueJSON {
	t.Helper()
	if args[0] == "release" {
		withApp(t, verbFixture("release_shop"))
	}
	saved := newBackend
	defer func() { newBackend = saved }()
	newBackend = func(*config.Config) (Backend, error) { return b, nil }
	var stdout, stderr bytes.Buffer
	if code := run(newRootCmd, args, &stdout, &stderr); code != want {
		t.Fatalf("exit %d, want %d\n%s%s", code, want, stdout.String(), stderr.String())
	}
	var res struct{ Issues, Parents []verbIssueJSON }
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	return append(res.Issues, res.Parents...)
}

func TestRetryBoundaries(t *testing.T) {
	withConfig(t, rollupConfig+`
[verbs.ship]
when = "Released"
from = ["Ready"]
to = "Done"
blockers = "link"
comment = "Shipped after {by}."
close = "completed"
`)
	var batchState map[int]workflow.Issue
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"batch", []string{"ship", "31", "42"}},
		{"reverse", []string{"ship", "42", "31"}},
		{"release", []string{"release", "HEAD", "--since", "abc1234", "--verb", "ship"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := tc.args[0] == "release"
			args := append(tc.args, "--by", "7,8", "--json")
			ref := newRetryBoard(release)
			dry := ref.run(t, append(args, "--dry-run"), render.ExitOK)
			if ref.writes != 0 {
				t.Fatal("dry run wrote to board")
			}
			live := ref.run(t, args, render.ExitOK)
			if len(dry) != len(live) {
				t.Fatalf("dry run reported %d items, applied %d", len(dry), len(live))
			}
			for i, d := range dry {
				if d.Number != live[i].Number || !reflect.DeepEqual(d.Planned, live[i].Applied) {
					t.Fatalf("#%d dry run %+v, applied %+v", d.Number, d.Planned, live[i])
				}
			}
			for _, n := range []int{30, 31, 40, 42} {
				is := ref.issues[n]
				if !is.Closed || is.Status != "Done" {
					t.Fatalf("#%d did not finish", n)
				}
				if n == 42 || n == 31 && !release {
					if len(is.Comments) != 1 || len(is.ByIssues) != 2 || !is.ByIssues[0].Blocks || !is.ByIssues[1].Blocks {
						t.Fatalf("#%d missing links or comment", n)
					}
				}
			}
			if !release {
				if batchState != nil && !reflect.DeepEqual(ref.issues, batchState) {
					t.Fatal("batch order changed final state")
				}
				batchState = ref.issues
			}
			for cut := 0; cut <= ref.writes; cut++ {
				t.Run(fmt.Sprintf("after_%d", cut), func(t *testing.T) {
					b := newRetryBoard(release)
					b.stopAfter = cut
					want := render.ExitPartial
					switch cut {
					case 0:
						want = render.ExitNetwork
					case ref.writes:
						want = render.ExitOK
					}
					b.run(t, args, want)
					if b.writes != cut {
						t.Fatalf("confirmed %d, want %d", b.writes, cut)
					}
					b.stopAfter = -1
					b.run(t, args, render.ExitOK)
					if !reflect.DeepEqual(b.issues, ref.issues) || b.writes != ref.writes {
						t.Fatalf("retry took %d total writes, uninterrupted %d; got %+v, want %+v", b.writes, ref.writes, b.issues, ref.issues)
					}
					b.run(t, args, render.ExitOK)
					if b.writes != ref.writes {
						t.Fatal("repeat wrote to board")
					}
				})
			}
		})
	}
}
