// Package fixture tracks sandbox issues for a single test or benchmark job.
package fixture

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/Trum-ok/gh-dojo/internal/issue"
)

// Run lives only for this job. A killed job leaves issues for manual review.
type Run struct {
	repo    issue.Repo
	tag     string
	created []record
}

type record struct {
	number    int
	id, title string
}

func New(repo string, project int, prefix string) (*Run, error) {
	r, err := issue.ParseRepo(repo)
	if err != nil {
		return nil, err
	}
	if project <= 0 {
		return nil, fmt.Errorf("invalid project number %d", project)
	}
	return &Run{repo: r, tag: prefix + rand.Text() + ": "}, nil
}

// Tag is unique even across machines, simultaneous jobs and workflow retries.
func (r *Run) Tag() string { return r.tag }

// Record remembers a creation response. gh dojo new returns only the
// repository and number; in that case resolve the node ID at cleanup.
func (r *Run) Record(repo string, number int, id, title string) error {
	if repo != r.repo.String() || number <= 0 || r.tag == "" || !strings.HasPrefix(title, r.tag) {
		return fmt.Errorf("unexpected fixture %s#%d %q", repo, number, title)
	}
	r.created = append(r.created, record{number, id, title})
	return nil
}

type Query func(string, map[string]any, any) error

// Cleanup reads back only recorded numbers. Check the exact run-specific
// title, author and (when available) node ID before deleting by ID.
func (r *Run) Cleanup(do Query) error {
	var errs []error
	for _, rec := range r.created {
		if err := r.remove(do, rec); err != nil {
			errs = append(errs, fmt.Errorf("cleanup %s#%d: %w", r.repo, rec.number, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Run) remove(do Query, rec record) error {
	var out struct {
		Repository struct {
			Issue struct {
				ID, Title       string
				ViewerDidAuthor bool
			}
		}
	}
	err := do(`query($o: String!, $r: String!, $n: Int!) {
 repository(owner: $o, name: $r) { issue(number: $n) { id title viewerDidAuthor } }
 }`, map[string]any{"o": r.repo.Owner, "r": r.repo.Name, "n": rec.number}, &out)
	if err != nil {
		return err
	}
	i := out.Repository.Issue
	if i.ID == "" || (rec.id != "" && rec.id != i.ID) || i.Title != rec.title || !i.ViewerDidAuthor {
		return fmt.Errorf("cannot verify ownership of %q", rec.title)
	}
	return do(`mutation($i: ID!) { deleteIssue(input: {issueId: $i}) { clientMutationId } }`, map[string]any{"i": i.ID}, nil)
}
