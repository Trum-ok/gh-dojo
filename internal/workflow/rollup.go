package workflow

import (
	"slices"

	"github.com/Trum-ok/gh-dojo/internal/config"
)

// SubIssue is a sub-issue of a parent as the parent rollup reads it.
type SubIssue struct {
	Ref string // "#12", or "owner/repo#12" outside the default repository
	// OnBoard and Status are its place on the board, as Issue's; Status is
	// ignored when OnBoard is false. StatusUnknown says the place could
	// not be read.
	OnBoard       bool
	Status        string
	StatusUnknown bool
	Closed        bool
	// StateReason is why a closed one was closed, as Issue.StateReason:
	// config.CloseCompleted, CloseNotPlanned, CloseDuplicate, or "" when
	// unknown, which counts as completed.
	StateReason string
}

// counted reports whether the sub-issue counts for its parent: one closed
// as not planned or a duplicate is work that will not be done.
func (s SubIssue) counted() bool {
	return !s.Closed || s.StateReason != config.CloseNotPlanned && s.StateReason != config.CloseDuplicate
}

// RollupNote says why the rollup leaves a parent as it is.
type RollupNote string

// The reasons Rollup leaves a parent alone. Only RollupUnread is worth
// telling the user: the others are the rule.
const (
	RollupNone       RollupNote = ""
	RollupNoChildren RollupNote = "no sub-issue counts"
	RollupNotStarted RollupNote = "no sub-issue has started"
	RollupUnread     RollupNote = "not all of its sub-issues could be read"
)

// Rollup is the status a parent's sub-issues give it ([parents] rollup),
// or "" with why the parent is left as it is:
//
//  1. Every counted sub-issue resolved: the earliest of their statuses in
//     the order of statuses.resolved. A sub-issue is resolved in a status
//     of statuses.resolved, or closed as completed; one closed but in no
//     resolved status (not on the board, closed outside gh-dojo) counts as
//     the last status of statuses.resolved.
//  2. Otherwise, one of them started: parents.active. A sub-issue has not
//     started while it is in statuses.initial or parents.idle, has no
//     status or is not on the board; any other status counts as started.
//  3. Otherwise none: a parent nobody started stays where it is.
//
// Sub-issues closed as not planned or a duplicate are not counted; with
// none left, the parent is left alone too. So it is when a sub-issue was
// not read (unread, or an open one whose place is unknown): a status
// computed from part of them may be wrong.
func (e *Engine) Rollup(subs []SubIssue, unread int) (string, RollupNote) {
	if unread > 0 {
		return "", RollupUnread
	}
	last := len(e.Resolved) - 1
	earliest, counted := -1, 0
	allResolved, started := true, false
	for _, s := range subs {
		if !s.counted() {
			continue
		}
		counted++
		status := s.Status
		if !s.OnBoard {
			status = ""
		}
		at := -1
		switch {
		case s.StatusUnknown && !s.Closed:
			return "", RollupUnread
		case !s.StatusUnknown && status != "" && config.HasStatus(e.Resolved, status):
			at = slices.IndexFunc(e.Resolved, func(r string) bool { return config.SameStatus(r, status) })
		case s.Closed:
			at = last
		}
		if at < 0 {
			allResolved = false
		} else if earliest < 0 || at < earliest {
			earliest = at
		}
		if at >= 0 || status != "" && !config.SameStatus(status, e.Initial) && !config.HasStatus(e.Parents.Idle, status) {
			started = true
		}
	}
	switch {
	case counted == 0:
		return "", RollupNoChildren
	case allResolved && earliest >= 0:
		return e.Resolved[earliest], RollupNone
	case started:
		return e.Parents.Active, RollupNone
	}
	return "", RollupNotStarted
}

// RollupName is the name of the rollup's own verb, as plans name it.
const RollupName = "rollup"

// RollupVerb is the verb that moves a parent to status: none of a verb's
// own effects (no assignee, comment, checks), only the status, closing as
// completed for a final one, and the sprint as the config's verb moving an
// issue to status sets it, when exactly one does.
func (e *Engine) RollupVerb(status string) config.Verb {
	v := config.Verb{Name: RollupName, To: status, Rollup: true}
	if config.HasStatus(e.Final, status) {
		v.Close = config.CloseCompleted
	}
	var match []config.Verb
	for _, cv := range e.Verbs {
		if cv.To != "" && config.SameStatus(cv.To, status) {
			match = append(match, cv)
		}
	}
	if len(match) == 1 {
		v.Iteration, v.IterationStatus = match[0].Iteration, match[0].IterationStatus
	}
	return v
}

// ReadVerb is the verb to read a parent with for the rollup: its
// sub-issues all, each with why it was closed.
func ReadVerb() config.Verb { return config.Verb{Name: RollupName, Rollup: true} }
