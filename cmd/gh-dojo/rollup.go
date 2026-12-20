package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Trum-ok/gh-dojo/internal/batch"
	"github.com/Trum-ok/gh-dojo/internal/config"
	"github.com/Trum-ok/gh-dojo/internal/issue"
	"github.com/Trum-ok/gh-dojo/internal/render"
	"github.com/Trum-ok/gh-dojo/internal/workflow"
)

// The parent rollup ([parents] rollup = true, docs/configuration.md):
// after a command changes issues, each parent of them moves to the status
// its sub-issues give it (workflow.Engine.Rollup), and so on up the chain.
//
// A parent is read once with all its sub-issues (the rollup's
// own verb, workflow.ReadVerb), then planned and applied as a verb on it:
// workflow.Engine.RollupVerb, with none of a verb's own effects. The issues
// the command changed count as the command left them, so a read that lags
// behind the writes, and a dry run, compute the same. A parent the command
// ran its verb on itself is left to that verb. Requests: one read per
// parent, and one mutation per parent that moves (two when it is not on
// the board).

// rollupChild is an issue the command changed, or found in place, as its
// parent's rollup counts it.
type rollupChild struct {
	sub    workflow.SubIssue // its state after the command; Ref names it
	parent string            // "owner/name#N"
}

// parentRun is one parent the rollup read: moved, planned, left alone
// with a warning, or failed (item.Err).
type parentRun struct {
	item *batch.Item
	of   []string // the sub-issues that moved it, as the text names them
	ofIn []string // the same, "owner/name#N", for the JSON
	// warning says why the parent is left as it is, when worth saying.
	warning string
}

// failed reports whether the parent's read, plan or write failed.
func (p *parentRun) failed() bool { return p.item.Err != nil }

// moved reports whether the rollup has something to say about the
// parent: a plan with ops, a warning or an error. A parent already where
// its sub-issues put it is not printed.
func (p *parentRun) moved() bool {
	return p.failed() || p.warning != "" || p.item.Writes != nil && (len(p.item.Writes.Done) > 0 || !p.item.Writes.First.Empty())
}

// rollup is a rollup of one command through be.
type rollup struct {
	be     Backend
	engine *workflow.Engine
	def    issue.Repo
	dry    bool
	stderr io.Writer
}

// newRollup returns the rollup of cfg, or nil when [parents] rollup is
// off.
func newRollup(cfg *config.Config, be Backend, def issue.Repo, dry bool, stderr io.Writer) *rollup {
	if !cfg.Parents.Rollup {
		return nil
	}
	return &rollup{be: be, engine: withGetenv(workflow.New(cfg)), def: def, dry: dry, stderr: stderr}
}

// childOf is the issue of it as the command leaves it, for its parent's
// rollup; ok is false when the issue failed or has no parent.
func childOf(it *batch.Item, dry bool) (rollupChild, bool) {
	if it == nil || it.Err != nil || it.Writes == nil || it.Issue == nil {
		return rollupChild{}, false
	}
	p := it.Writes.First
	if !dry {
		p = it.Writes.Applied()
	}
	return planChild(p, it.Issue)
}

// planChild is the issue of plan p, read as is, as p leaves it.
func planChild(p *workflow.Plan, is *workflow.Issue) (rollupChild, bool) {
	if is.Parent == "" {
		return rollupChild{}, false
	}
	sub := workflow.SubIssue{Ref: is.Name(), OnBoard: is.OnBoard, Status: is.Status, Closed: is.Closed, StateReason: is.StateReason}
	if !is.OnBoard {
		sub.Status = ""
	}
	if p.Target != "" {
		sub.OnBoard, sub.Status = true, p.Target
	}
	for _, op := range p.Ops {
		switch op := op.(type) {
		case workflow.AddToBoard:
			sub.OnBoard = true
		case workflow.Reopen:
			sub.Closed, sub.StateReason = false, ""
		case workflow.Close:
			sub.Closed, sub.StateReason = true, op.Reason
		}
	}
	return rollupChild{sub: sub, parent: is.Parent}, true
}

// run rolls up the parents of children, then theirs, up the chain; inRun
// are the issues the command ran its verb on ("owner/name#N"), left to it.
// It prints a line per parent that moves (a dry run's plan) on w, unless
// quiet (--json), and a warning on the rollup's stderr per parent left
// alone for a reason worth telling.
func (r *rollup) run(ctx context.Context, children []rollupChild, inRun []string, w io.Writer, quiet bool) []*parentRun {
	if r == nil {
		return nil
	}
	// Discover the affected chains before planning. A direct parent of
	// one input can be a distant ancestor of another. Count the branches
	// still due to report to it, even if a stale read omits a sub-issue.
	type node struct {
		run     *parentRun
		up      *node
		pending int
		kids    []rollupChild
	}
	by := map[string]*node{}
	for _, ref := range inRun {
		by[strings.ToLower(ref)] = nil // leave explicit parents to the verb
	}
	var nodes []*node
	parent := func(name string) *node {
		key := strings.ToLower(name)
		if n, ok := by[key]; ok {
			return n
		}
		n := &node{run: r.readParent(ctx, name)}
		by[key] = n
		nodes = append(nodes, n)
		return n
	}
	for _, c := range children {
		if n := parent(c.parent); n != nil {
			n.kids = append(n.kids, c)
		}
	}
	for i := 0; i < len(nodes); i++ { // parent can grow nodes
		n := nodes[i]
		if is := n.run.item.Issue; is != nil && is.Parent != "" {
			n.up = parent(is.Parent)
			if n.up != nil {
				n.up.pending++
			}
		}
	}

	// Run leaves first. A failed or skipped branch releases its parent
	// but does not cause a rollup on its own.
	var ready []*node
	for _, n := range nodes {
		if n.pending == 0 {
			ready = append(ready, n)
		}
	}
	var out []*parentRun
	for len(ready) > 0 {
		n := ready[0]
		ready = ready[1:]
		if len(n.kids) > 0 {
			pr, up, ok := r.applyParent(ctx, n.run, n.kids)
			out = append(out, pr)
			if pr.moved() && !quiet {
				r.print(w, pr)
			}
			if ok && n.up != nil {
				n.up.kids = append(n.up.kids, up)
			}
		}
		if n.up != nil {
			n.up.pending--
			if n.up.pending == 0 {
				ready = append(ready, n.up)
			}
		}
	}
	return out
}

// one reads and rolls up a single parent for gh dojo parents.
func (r *rollup) one(ctx context.Context, parent string, kids []rollupChild) (*parentRun, rollupChild, bool) {
	return r.applyParent(ctx, r.readParent(ctx, parent), kids)
}

func (r *rollup) readParent(ctx context.Context, parent string) *parentRun {
	ref, _ := issue.ParseRef(parent, r.def)
	pr := &parentRun{item: &batch.Item{Ref: ref.In(r.def)}}
	is, err := r.be.ReadIssue(ctx, workflow.ReadVerb(), pr.item.Ref, workflow.Args{})
	if err != nil {
		pr.item.Fail(err)
	} else {
		pr.item.Issue = &is
	}
	return pr
}

// applyParent overlays the settled children on the read, plans the
// rollup and returns its contribution to the next parent, if any.
func (r *rollup) applyParent(ctx context.Context, pr *parentRun, kids []rollupChild) (*parentRun, rollupChild, bool) {
	var up rollupChild
	for _, k := range kids {
		pr.of = append(pr.of, k.sub.Ref)
		if kr, ok := issue.ParseRef(k.sub.Ref, r.def); ok {
			pr.ofIn = append(pr.ofIn, kr.In(r.def).String(issue.Repo{}))
		}
	}
	if pr.failed() {
		return pr, up, false
	}
	is := *pr.item.Issue
	subs := withChildren(is.SubIssues, kids)
	target, note := r.engine.Rollup(subs, is.UnreadSubIssues)
	name := is.Name()
	switch {
	case note == workflow.RollupUnread:
		pr.warning = fmt.Sprintf("%s: %s, so it is left as it is", name, note)
		return pr, up, false
	case target == "":
		return pr, up, false
	case is.Closed && !(config.HasStatus(r.engine.Final, target) && is.StateReason != config.CloseNotPlanned && is.StateReason != config.CloseDuplicate):
		pr.warning = fmt.Sprintf("%s is closed; its sub-issues say %s: reopen it to have it follow them", name, target)
		return pr, up, false
	}
	v := r.engine.RollupVerb(target)
	p, err := r.engine.Plan(v, is, workflow.Args{})
	if err != nil {
		pr.item.Fail(err)
		return pr, up, false
	}
	pr.item.Writes = &batch.Writes{First: p, Stderr: r.stderr}
	for _, w := range p.Warnings {
		render.Warn(r.stderr, "%s", w)
	}
	if !r.dry && !p.Empty() {
		replan := func() (*workflow.Plan, error) {
			fresh, err := readPlan(ctx, r.be, r.engine, workflow.ReadVerb(), pr.item.Ref, workflow.Args{})
			if err != nil {
				return nil, err
			}
			return r.engine.Plan(v, fresh.Issue, workflow.Args{})
		}
		if pr.item.Err = pr.item.Writes.ApplyFresh(ctx, r.be, replan); pr.item.Err != nil {
			pr.item.Why = render.Reason(pr.item.Err)
			return pr, up, false
		}
	}
	child, ok := planChild(p, &is)
	return pr, child, ok
}

// withChildren is subs with each sub-issue the command changed as it
// left it: the read may lag behind the writes, and a dry run wrote
// nothing. A child the read missed is added.
func withChildren(subs []workflow.SubIssue, kids []rollupChild) []workflow.SubIssue {
	out := make([]workflow.SubIssue, len(subs))
	copy(out, subs)
	for _, k := range kids {
		found := false
		for i := range out {
			if strings.EqualFold(out[i].Ref, k.sub.Ref) {
				out[i], found = k.sub, true
			}
		}
		if !found {
			out = append(out, k.sub)
		}
	}
	return out
}

// print prints the parent's line: its confirmation, or its plan in a dry
// run, with the sub-issues that moved it (none for gh dojo parents); its
// warning goes to stderr. A failed parent is in the command's error
// instead.
func (r *rollup) print(w io.Writer, pr *parentRun) {
	of := ""
	if len(pr.of) > 0 {
		of = " (parent of " + strings.Join(pr.of, ", ") + ")"
	}
	switch {
	case pr.warning != "":
		render.Warn(r.stderr, "%s%s", pr.warning, of)
	case pr.failed():
	case r.dry:
		head, rest, _ := strings.Cut(pr.item.Writes.First.DryRun(), "\n")
		fmt.Fprintln(w, head+of+"\n"+rest)
	default:
		fmt.Fprintln(w, pr.item.Writes.Applied().Confirm()+of)
	}
}

// rollupErr is the error of the parents that failed, nil when none did:
// what failed and the next step. wrote says the command wrote something
// before, the issues or other parents: then it is exit code 5, and a
// re-run finishes the parent (its verb, repeated on an issue in place,
// still rolls the parent up); else the parent's own error's code.
func rollupErr(parents []*parentRun, wrote bool) *render.Error {
	var failed []*parentRun
	for _, p := range parents {
		switch {
		case p.failed():
			failed = append(failed, p)
		case p.item.Writes != nil && len(p.item.Writes.Done) > 0:
			wrote = true
		}
	}
	if len(failed) == 0 {
		return nil
	}
	var parts []string
	for _, p := range failed {
		name := p.item.Ref.String(issue.Repo{})
		if p.item.Issue != nil {
			name = p.item.Issue.Name()
		}
		parts = append(parts, fmt.Sprintf("parent %s of %s not moved: %s", name, strings.Join(p.of, ", "), render.Reason(p.item.Err)))
	}
	e := render.FromError(failed[0].item.Err)
	what := strings.Join(parts, "; ")
	if wrote {
		return render.Partial("%s; %s", what, render.RerunStep(e)).WithFix(e.Fix).WithCause(failed[0].item.Err)
	}
	out := &render.Error{Code: e.Code, What: what, Fix: e.Fix, Wait: e.Wait, Cause: failed[0].item.Err}
	if advice, ok := strings.CutPrefix(e.What, render.Reason(failed[0].item.Err)); ok {
		if _, next, found := strings.Cut(advice, "\n"); found {
			out.What += "\n" + next
		}
	}
	return out
}

// withRollupErr adds the parents' failures to err, the command's own
// error: in place of none, or after its message, keeping its code.
func withRollupErr(err error, parents []*parentRun, wrote bool) error {
	perr := rollupErr(parents, wrote)
	switch {
	case perr == nil:
		return err
	case err == nil:
		return perr
	}
	e := *render.FromError(err)
	first, rest, found := strings.Cut(e.What, "\n")
	e.What = first + "; " + perr.What
	if found {
		e.What += "\n" + rest
	}
	return &e
}

// parentsWrote reports whether the rollup wrote to a parent.
func parentsWrote(parents []*parentRun) bool {
	for _, p := range parents {
		if p.item.Wrote() {
			return true
		}
	}
	return false
}

// itemRefs are the issues of items in full, "owner/name#N".
func itemRefs(items []*batch.Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Ref.String(issue.Repo{}))
	}
	return out
}

// itemChildren are the items done and settled issues, as their parents' rollup
// counts them; none when an error stopped the run's writes (an item not
// attempted: auth, a rate limit), which the parents' reads would only
// repeat: the same command again finishes them.
func itemChildren(items []*batch.Item, dry bool, settled ...rollupChild) []rollupChild {
	if slices.ContainsFunc(items, func(it *batch.Item) bool { return it.Skipped }) {
		return nil
	}
	var out []rollupChild
	for _, it := range items {
		if c, ok := childOf(it, dry); ok {
			out = append(out, c)
		}
	}
	return append(out, settled...)
}

// parentJSON is a parent the rollup moved, planned or left alone with a
// warning, in a command's JSON: as an issue of a verb's, with the
// sub-issues that moved it.
type parentJSON struct {
	verbIssueJSON
	Of []string `json:"of"` // "owner/name#12"
}

// toParentsJSON is the JSON of the parents the rollup has something to say
// about (parentRun.moved); def is the default repository.
func toParentsJSON(parents []*parentRun, dry bool, def string) []parentJSON {
	out := []parentJSON{}
	for _, p := range parents {
		if !p.moved() {
			continue
		}
		is := toVerbIssueJSON(p.item, dry, def)
		if p.warning != "" {
			is.Outcome = outcomeUnchanged
			is.Warnings = append(is.Warnings, p.warning)
		}
		out = append(out, parentJSON{verbIssueJSON: is, Of: render.OrEmpty(p.ofIn)})
	}
	return out
}
