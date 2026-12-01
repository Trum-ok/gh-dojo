package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Trum-ok/gh-dojo/internal/board"
	"github.com/Trum-ok/gh-dojo/internal/config"
	"github.com/Trum-ok/gh-dojo/internal/issue"
	"github.com/Trum-ok/gh-dojo/internal/render"
)

func init() { register(newParentsCmd) }

// gh dojo parents finds the parents whose status is not the one their
// sub-issues give them ([parents] rollup), and --fix moves them there. A
// parent drifts when its sub-issues changed outside gh-dojo (gh issue edit
// --parent, the board by hand) or before the rollup was turned on.
//
// Requests: the board's open issues with how many sub-issues each has
// (board.ReadParents, one per 100), then one read per parent; --fix adds
// one mutation per parent it moves, and reads the parents above a moved
// one again.

func newParentsCmd() (*cobra.Command, error) {
	var fix, dryRun bool
	cmd := &cobra.Command{
		Use:   "parents",
		Short: "Find parents whose status does not follow their sub-issues; --fix moves them",
		Long: `Find the open parents on the board whose status is not the one their
sub-issues give them under [parents] rollup in ` + config.FileName + `, and with
--fix move them there.

With the rollup on, every verb, release and new --parent moves the parents of
the issues they change. A parent drifts when its sub-issues changed outside
gh dojo, such as gh issue edit --parent or a move on the board by hand, or
before the rollup was turned on.

Without --fix it changes nothing: one line per parent out of line, then how
many parents it checked. --fix moves each one as the rollup does (the status,
closing it as completed in a final status, the sprint as the verb that moves
an issue there sets it), then the parents above it. --fix --dry-run prints the
plans. A closed parent is never reopened: it is named in a warning.`,
		Example: `  gh dojo parents
  gh dojo parents --fix
  gh dojo parents --fix --dry-run`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runParents(cmd, fix, dryRun)
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "move each parent out of line to the status its sub-issues give it")
	cmd.Flags().BoolVar(&dryRun, dryRunFlag, false, "with --fix, print the plans without changing anything")
	return cmd, nil
}

// parentLister is a Backend that reads the board's open parents: the
// GitHub one, the tests' fake.
type parentLister interface {
	// ReadParents returns the board's open issues with sub-issues, in
	// board order (board.ReadParents).
	ReadParents(ctx context.Context) ([]board.Item, error)
}

func (b *githubBackend) ReadParents(ctx context.Context) ([]board.Item, error) {
	cfg, err := b.app.Config()
	if err != nil {
		return nil, err
	}
	s, err := b.app.Schema(ctx)
	if err != nil {
		return nil, err
	}
	return board.ReadParents(ctx, b.app.Client, s, cfg.StatusField())
}

// parentsResult is the JSON of gh dojo parents.
type parentsResult struct {
	DefaultRepo *string `json:"default_repo"`
	Fix         bool    `json:"fix"`
	DryRun      bool    `json:"dry_run"`
	// Checked counts the open parents on the board read.
	Checked int `json:"checked"`
	// Parents are those out of line, a closed one left alone with a
	// warning, or a parent above one --fix moved, as a verb's (see
	// verbResult.Parents); without --fix, outcome planned.
	Parents []parentJSON `json:"parents"`
}

func runParents(cmd *cobra.Command, fix, dryRun bool) error {
	if dryRun && !fix {
		return render.Usage("--dry-run goes with --fix: without it parents changes nothing").
			WithFix("gh dojo parents --fix --dry-run")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if !cfg.Parents.Rollup {
		return cfg.Errorf("parents needs the rollup: [parents] rollup = true").
			WithFix("add [parents] with rollup = true and active = \"In progress\" to " + cfg.Display + " (gh dojo describe shows the statuses)")
	}
	be, err := newBackend(cfg)
	if err != nil {
		return err
	}
	def, err := be.Repo()
	if err != nil {
		return err
	}
	pl, ok := be.(parentLister)
	if !ok {
		return render.Internal("the backend cannot read the board's parents")
	}
	ctx := cmd.Context()
	items, err := pl.ReadParents(ctx)
	if err != nil {
		return err
	}
	ru := newRollup(cfg, be, def, !fix || dryRun, cmd.ErrOrStderr())
	quiet := jsonMode(cmd)
	w := cmd.OutOrStdout()
	var parents []*parentRun
	var ups []rollupChild
	for _, it := range items {
		ref := issue.Ref{Number: it.Number}
		if r, err := issue.ParseRepo(it.Repo); err == nil {
			ref.Repo = r
		}
		pr, up, ok := ru.one(ctx, ref.In(def).String(issue.Repo{}), nil)
		parents = append(parents, pr)
		if fix && ok && planned(pr) {
			ups = append(ups, up)
		}
	}
	if fix {
		// A parent read before one below it moved was computed from the
		// old status: the parents above each one moved are rolled up again,
		// and that later run is the one kept.
		parents = latestRuns(append(parents, ru.run(ctx, ups, nil, w, true)...))
	}
	for _, pr := range parents {
		switch {
		case !pr.moved() || quiet:
		case fix:
			ru.print(w, pr)
		default:
			printDrift(w, ru, pr)
		}
	}
	res := parentsResult{DefaultRepo: render.OrNull(def.String()), Fix: fix, DryRun: dryRun || !fix, Checked: len(items),
		Parents: toParentsJSON(parents, !fix || dryRun, def.String())}
	out := 0
	for _, p := range parents {
		if planned(p) {
			out++
		}
	}
	return emitWrite(cmd, res, func(w io.Writer) {
		fmt.Fprintln(w, parentsSummary(fix, dryRun, out, len(items)))
	}, withRollupErr(nil, parents, false), parentsWrote(parents))
}

// latestRuns keeps one run per parent: a later one with something to say
// (parentRun.moved) replaces an earlier one, moving to its place; one with
// nothing to say (the earlier run already moved the parent) is dropped.
func latestRuns(runs []*parentRun) []*parentRun {
	at := map[string]int{}
	var out []*parentRun
	for _, p := range runs {
		key := strings.ToLower(p.item.Ref.String(issue.Repo{}))
		if i, ok := at[key]; ok {
			if !p.moved() {
				continue
			}
			out[i] = nil
		}
		at[key] = len(out)
		out = append(out, p)
	}
	return slices.DeleteFunc(out, func(p *parentRun) bool { return p == nil })
}

// planned reports whether the rollup planned to move the parent, or moved
// it.
func planned(p *parentRun) bool {
	return !p.failed() && p.item.Writes != nil && !p.item.Writes.First.Empty()
}

// printDrift prints a parent out of line, without --fix: its status and
// the one its sub-issues give it; a warning goes to stderr.
//
//	#331 "Export" Backlog, its sub-issues say In progress
func printDrift(w io.Writer, ru *rollup, pr *parentRun) {
	if pr.warning != "" {
		render.Warn(ru.stderr, "%s", pr.warning)
		return
	}
	if pr.failed() || pr.item.Writes == nil {
		return
	}
	p := pr.item.Writes.First
	from := p.Issue.Status
	if !p.Issue.OnBoard || from == "" {
		from = "no status"
	}
	fmt.Fprintln(w, render.Confirm(p.Issue.Name(), p.Issue.Title, fmt.Sprintf("%s, its sub-issues say %s", from, p.Target)))
}

// parentsSummary is the last line of gh dojo parents: of the parents
// checked, how many are out of line, would move (--fix --dry-run) or
// moved (--fix); with --fix, a parent above one moved counts too.
//
//	2 of 12 parents out of line: gh dojo parents --fix moves them
func parentsSummary(fix, dry bool, out, checked int) string {
	noun := "parents"
	if checked == 1 {
		noun = "parent"
	}
	switch {
	case out == 0:
		return fmt.Sprintf("%d %s checked: each follows its sub-issues", checked, noun)
	case fix && dry:
		return fmt.Sprintf("dry run: %d %s would move, of %d checked", out, plural(out, "parent"), checked)
	case fix:
		return fmt.Sprintf("%d %s moved, of %d checked", out, plural(out, "parent"), checked)
	}
	return fmt.Sprintf("%d of %d %s out of line: gh dojo parents --fix moves them", out, checked, noun)
}

// plural is noun for one, else noun with an s.
func plural(n int, noun string) string {
	if n == 1 {
		return noun
	}
	return noun + "s"
}
