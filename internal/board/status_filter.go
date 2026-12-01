package board

import (
	"context"

	"github.com/Trum-ok/gh-dojo/internal/config"
	"github.com/Trum-ok/gh-dojo/internal/graph"
)

// ReadParents returns the board's open issues that have sub-issues, in
// board order, for gh dojo parents: GitHub filters the open issues and
// each says how many sub-issues it has, one request per 100 open issues
// (the filter has no term for "has sub-issues").
func ReadParents(ctx context.Context, q graph.Querier, s *Schema, statusField string) ([]Item, error) {
	o := ItemsOptions{SubIssues: true, Filter: Filter{FilterIssues, FilterOpen}.String()}
	items, err := ReadItemsWith(ctx, q, s, statusField, o)
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, it := range items.Items {
		if it.Type == ContentIssue && it.State == "OPEN" && it.SubIssues > 0 {
			out = append(out, it)
		}
	}
	return out, nil
}

// ReadInStatus reads the issues of the board s whose statusField is one
// of statuses (open and closed, archived items left out), in board order,
// filtered by GitHub (ReadItemsWith with Filter): ceil(matching/100)
// requests, one as a rule. A status the filter has no checked spelling
// for (see FieldTerm) reads every item instead. Only issues in exactly one
// of statuses are returned, whatever the filter matched; items the token
// cannot see are left out. Errors are ReadItemsWith's.
func ReadInStatus(ctx context.Context, q graph.Querier, s *Schema, statusField string, statuses []string) ([]Item, error) {
	if len(statuses) == 0 {
		return nil, nil
	}
	if f, err := s.Field(statusField); err == nil { // the filter gets the board's spelling
		statuses = f.Spell(statuses)
	}
	var o ItemsOptions
	if t, ok := FieldTerm(statusField, statuses, false); ok {
		o.Filter = Filter{FilterIssues, t}.String()
	}
	items, err := ReadItemsWith(ctx, q, s, statusField, o)
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, it := range items.Items {
		if it.Type == ContentIssue && config.HasStatus(statuses, it.Status) {
			out = append(out, it)
		}
	}
	return out, nil
}
