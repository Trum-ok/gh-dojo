package fixture

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct {
		repo    string
		project int
	}{{"owner/", 6}, {"owner/repo/other", 6}, {"owner/repo", 0}, {"owner/repo", -1}} {
		if r, err := New(tc.repo, tc.project, "e2e: "); r != nil || err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func TestCleanup(t *testing.T) {
	const repo = "owner/repo"
	run, err := New(repo, 6, "e2e: ")
	if err != nil {
		t.Fatal(err)
	}
	other, err := New(repo, 6, "e2e: ")
	if err != nil {
		t.Fatal(err)
	}
	title := run.Tag() + "A"
	for _, tc := range []struct{ repo, title string }{{"owner/else", title}, {repo, other.Tag() + "A"}, {repo, "e2e: unrelated"}} {
		if err := run.Record(tc.repo, 1, "", tc.title); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
	for i, id := range []string{"", "changed-title", "foreign", "changed-id", "owned"} {
		if err := run.Record(repo, i+2, id, title); err != nil {
			t.Fatal(err)
		}
	}
	var deleted []string
	err = run.Cleanup(func(q string, v map[string]any, out any) error {
		if strings.Contains(q, "deleteIssue") {
			deleted = append(deleted, v["i"].(string))
			return nil
		}
		if v["o"] != "owner" || v["r"] != "repo" {
			t.Fatalf("wrong repository: %v", v)
		}
		n := v["n"].(int)
		id := map[int]string{2: "e2e", 3: "changed-title", 4: "foreign", 5: "other", 6: "owned"}[n]
		if id == "" {
			t.Fatalf("unrecorded issue #%d", n)
		}
		got := title
		if n == 3 {
			got = other.Tag() + "A"
		}
		return json.Unmarshal(fmt.Appendf(nil, `{"repository":{"issue":{"id":%q,"title":%q,"viewerDidAuthor":%t}}}`, id, got, n != 4), out)
	})
	if err == nil || !slices.Equal(deleted, []string{"e2e", "owned"}) {
		t.Fatalf("deleted %v, err %v", deleted, err)
	}
}
