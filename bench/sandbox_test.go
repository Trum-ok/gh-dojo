package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCleanupIsolatedJobs(t *testing.T) {
	s := sandbox{owner: "owner", name: "repo", project: 6}
	job, err := s.job()
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.job()
	if err != nil {
		t.Fatal(err)
	}
	job.filed = job.run.Tag() + "New"
	seed := job.run.Tag() + "Seed"
	if err := job.run.Record(s.repo(), 1, "seed", seed); err != nil {
		t.Fatal(err)
	}
	var deleted []string
	job.gql = func(q string, v map[string]any, out any) error {
		switch {
		case strings.Contains(q, "deleteIssue"):
			deleted = append(deleted, v["i"].(string))
			return nil
		case strings.Contains(q, "issues(first:"):
			return json.Unmarshal(fmt.Appendf(nil, `{"repository":{"issues":{"nodes":[
 {"number":1,"id":"seed","title":%q},
 {"number":2,"id":"filed","title":%q},
 {"number":3,"id":"other","title":%q},
 {"number":4,"id":"unrelated","title":"bench-other"},
 {"number":5,"id":"suffix","title":%q}
 ]}}}`, seed, job.filed, other.run.Tag()+"New", job.filed+" notes"), out)
		default:
			n := v["n"].(int)
			if n != 1 && n != 2 {
				t.Fatalf("unexpected candidate %d", n)
			}
			return json.Unmarshal(fmt.Appendf(nil, `{"repository":{"issue":{"id":%q,"title":%q,"viewerDidAuthor":true}}}`, []string{"seed", "filed"}[n-1], []string{seed, job.filed}[n-1]), out)
		}
	}
	if err := job.cleanup(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(deleted, []string{"seed", "filed"}) {
		t.Fatalf("deleted %v", deleted)
	}
}

func TestAmbiguousFiling(t *testing.T) {
	job, err := (sandbox{owner: "owner", name: "repo", project: 6}).job()
	if err != nil {
		t.Fatal(err)
	}
	job.filed = job.run.Tag() + "New"
	job.gql = func(q string, v map[string]any, out any) error {
		if !strings.Contains(q, "issues(first:") {
			t.Fatalf("unexpected request %s", q)
		}
		return json.Unmarshal(fmt.Appendf(nil, `{"repository":{"issues":{"nodes":[
 {"number":1,"id":"one","title":%q},
 {"number":2,"id":"two","title":%q}
 ]}}}`, job.filed, job.filed), out)
	}
	if err := job.cleanup(); err == nil {
		t.Fatal("ambiguous filing accepted")
	}
}

func TestInvalidSandbox(t *testing.T) {
	for _, tc := range []struct {
		repo    string
		project int
	}{{"owner/repo", 0}, {"owner/", 6}} {
		if _, err := newSandbox(tc.repo, tc.project); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
	if err := run([]string{"sweep"}); err == nil {
		t.Fatal("unsafe sweep accepted")
	}
}
