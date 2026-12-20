package main

import (
	"encoding/json"
	"testing"
)

func TestRejectTruncatedComments(t *testing.T) {
	var n stateNode
	if err := json.Unmarshal([]byte(`{"number":17,"comments":{"nodes":[{"body":"Started."}],"pageInfo":{"hasNextPage":true}}}`), &n); err != nil {
		t.Fatal(err)
	}
	s := &sandbox{}
	if _, err := s.toState(n); err == nil {
		t.Fatal("accepted a partial comment list")
	}
	n.Comments.PageInfo.HasNextPage = false
	st, err := s.toState(n)
	if err != nil || len(st.Comments) != 1 || st.Comments[0] != "Started." {
		t.Fatalf("complete snapshot: %+v, %v", st, err)
	}
}
